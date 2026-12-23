package attachments

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// incomingDir is the staging directory under the application data
// directory. Like everything there outside the task's own inbox, neither
// executor's AI can read it.
const incomingDir = "incoming"

// StageJob is an inbound message's attachments before the message is
// routed: its task, and so its number, may not exist yet.
type StageJob struct {
	Channel   im.ID
	ChatID    string
	MessageID string
	Refs      []im.Attachment
}

// Staged is what Stage kept.
type Staged struct {
	// Manifest goes on the round (task.MessageInput.Attachments); Receive
	// and Discard read it. Empty when the message had no attachments.
	Manifest string
	// Refused are the files not taken, to tell the owner.
	Refused []Refusal
}

// manifest is the round's record of its attachments (round.attachments).
type manifest struct {
	MessageID string  `json:"message_id,omitempty"`
	Staging   string  `json:"staging,omitempty"` // directory name under incoming/
	Files     []entry `json:"files"`
}

type entry struct {
	Kind        string `json:"kind"`
	Name        string `json:"name,omitempty"`
	ResourceKey string `json:"resource_key,omitempty"`
	Size        int64  `json:"size,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Staged      string `json:"staged,omitempty"` // file name in the staging directory
	Refused     string `json:"refused,omitempty"`
}

func decode(s string) (manifest, error) {
	var m manifest
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return manifest{}, fmt.Errorf("attachments: manifest: %w", err)
	}
	return m, nil
}

// stagingPath is incoming/<name>, or "" when name is not one Stage makes.
func (s *Service) stagingPath(name string) string {
	if len(name) != 32 || strings.Trim(name, "0123456789abcdef") != "" {
		return ""
	}
	return filepath.Join(s.cfg.AppData, incomingDir, name)
}

// Stage downloads the message's attachments into a new staging directory,
// each within its platform limit (a size the platform reports over the
// limit is not downloaded at all). Files that cannot be had are refused:
// over the limit, no permission (Lark without im:resource), not given by
// the platform or a failed download. It never fails as a whole; refusals
// are in the manifest too, and Receive records them.
func (s *Service) Stage(ctx context.Context, job StageJob) Staged {
	if len(job.Refs) == 0 {
		return Staged{}
	}
	m := manifest{MessageID: job.MessageID}
	limits := LimitsFor(job.Channel)
	files := s.files(job.Channel)
	var dir string
	var out Staged
	for i, ref := range job.Refs {
		e := entry{Kind: normKind(ref.Kind), Name: ref.Name, ResourceKey: ref.ResourceKey, Size: ref.Size}
		limit := limits.of(e.Kind)
		switch {
		case files == nil:
			e.Refused = ReasonUnavailable
		case ref.Size > limit:
			e.Refused = ReasonTooLarge
		case dir == "":
			name, err := newStaging(filepath.Join(s.cfg.AppData, incomingDir))
			if err != nil {
				s.logf("attachments: staging: %v", err)
				e.Refused = ReasonFailed
				break
			}
			m.Staging, dir = name, filepath.Join(s.cfg.AppData, incomingDir, name)
		}
		if e.Refused == "" {
			e.Staged = strconv.Itoa(i + 1)
			e.Size, e.SHA256, e.Refused = s.download(ctx, files, im.FileRequest{ChatID: job.ChatID, MessageID: job.MessageID,
				Attachment: ref}, filepath.Join(dir, e.Staged), limit)
			if e.Refused != "" {
				e.Staged = ""
			}
		}
		if e.Refused != "" {
			out.Refused = append(out.Refused, Refusal{Name: ref.Name, Kind: e.Kind, Reason: e.Refused})
		}
		m.Files = append(m.Files, e)
	}
	if dir != "" && !anyStaged(m) {
		os.Remove(dir)
		m.Staging = ""
	}
	b, _ := json.Marshal(m)
	out.Manifest = string(b)
	return out
}

func anyStaged(m manifest) bool {
	for _, e := range m.Files {
		if e.Staged != "" {
			return true
		}
	}
	return false
}

// newStaging makes incoming/<random>/, private to the user.
func newStaging(root string) (string, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	name := hex.EncodeToString(b)
	return name, os.Mkdir(filepath.Join(root, name), 0o700)
}

// download writes one attachment to path, at most limit bytes. It returns
// the size and SHA-256, or the reason it was refused.
func (s *Service) download(ctx context.Context, files im.Files, req im.FileRequest, path string, limit int64) (int64, string, string) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	rc, err := files.Download(ctx, req)
	switch {
	case errors.Is(err, im.ErrNoFilePermission):
		return 0, "", ReasonNoPermission
	case errors.Is(err, im.ErrFileUnavailable):
		return 0, "", ReasonUnavailable
	case err != nil:
		s.logf("attachments: download failed: %T", err)
		return 0, "", ReasonFailed
	}
	defer rc.Close()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		s.logf("attachments: staging file: %v", err)
		return 0, "", ReasonFailed
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(rc, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err == nil && n > limit:
		os.Remove(path)
		return 0, "", ReasonTooLarge
	case err != nil:
		os.Remove(path)
		s.logf("attachments: download interrupted: %T", err)
		return 0, "", ReasonFailed
	}
	return n, hex.EncodeToString(h.Sum(nil)), ""
}

// Discard removes what Stage kept for a message that made no round (a
// redelivery, intake or line paused, an error).
func (s *Service) Discard(manifest string) {
	if manifest == "" {
		return
	}
	m, err := decode(manifest)
	if err != nil || m.Staging == "" {
		return
	}
	if dir := s.stagingPath(m.Staging); dir != "" {
		os.RemoveAll(dir)
	}
}

// ReceiveJob is a round about to start whose message had attachments.
type ReceiveJob struct {
	Channel  im.ID
	TaskID   int64
	Number   int64
	RoundID  int64
	Inbox    string // inbox/<n>/, already made (0700)
	Manifest string // round.attachments
}

// Received is the round's attachments: the files saved in the inbox, in
// the message's order, and the ones not received.
type Received struct {
	Files   []File
	Refused []Refusal
}

// Receive moves the round's staged files into the task's inbox as
// <round>-<seq>-<safe name>, records every attachment (saved or refused)
// with its file_received audit in one transaction, and removes the
// staging directory. A round already received (a replay, a fresh session
// after a lost resume) gets its records back without anything moved.
func (s *Service) Receive(ctx context.Context, job ReceiveJob) (Received, error) {
	if job.Manifest == "" {
		return Received{}, nil
	}
	if !filepath.IsAbs(job.Inbox) || job.TaskID == 0 || job.RoundID == 0 {
		return Received{}, errors.New("attachments: receive needs the task, the round and an absolute inbox")
	}
	have, err := s.cfg.Store.Attachments(ctx, job.RoundID, task.AttachmentIn)
	if err != nil {
		return Received{}, err
	}
	if len(have) > 0 {
		return s.received(job, have), nil
	}
	m, err := decode(job.Manifest)
	if err != nil {
		return Received{}, err
	}
	staging := s.stagingPath(m.Staging)
	var recs []task.AttachmentRecord
	for i, e := range m.Files {
		rec := task.AttachmentRecord{TaskID: job.TaskID, RoundID: job.RoundID, Direction: task.AttachmentIn, Kind: e.Kind,
			ResourceID: e.ResourceKey, Size: e.Size, SHA256: e.SHA256, State: task.AttachmentRefused, Reason: e.Refused}
		if e.Refused == "" {
			name := fmt.Sprintf("%d-%d-%s", job.RoundID, i+1, SafeName(e.Name, e.Kind))
			if reason := s.move(staging, e, filepath.Join(job.Inbox, name)); reason != "" {
				rec.Reason = reason
			} else {
				rec.State, rec.RelPath = task.AttachmentSaved, name
			}
		}
		recs = append(recs, rec)
	}
	if err := s.cfg.Store.RecordAttachments(ctx, recs); err != nil {
		return Received{}, err
	}
	if staging != "" {
		os.RemoveAll(staging)
	}
	return s.received(job, recs), nil
}

// move renames a staged file to dst. A staged file already gone is fine
// when dst has its content: an earlier Receive moved it and stopped before
// recording (a restart).
func (s *Service) move(staging string, e entry, dst string) string {
	if staging == "" || e.Staged == "" || strings.ContainsAny(e.Staged, `/\`) {
		return ReasonLost
	}
	err := os.Rename(filepath.Join(staging, e.Staged), dst)
	if err == nil {
		return ""
	}
	if errors.Is(err, fs.ErrNotExist) && e.SHA256 != "" && sha256Of(dst) == e.SHA256 {
		return ""
	}
	if !errors.Is(err, fs.ErrNotExist) {
		s.logf("attachments: move to the inbox: %v", err)
		return ReasonFailed
	}
	return ReasonLost
}

func sha256Of(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// received turns the round's records into the result, names from the
// manifest (the records keep none).
func (s *Service) received(job ReceiveJob, recs []task.AttachmentRecord) Received {
	m, _ := decode(job.Manifest)
	var out Received
	for i, r := range recs {
		name := ""
		if i < len(m.Files) {
			name = m.Files[i].Name
		}
		if r.State == task.AttachmentSaved {
			out.Files = append(out.Files, File{Path: filepath.Join(job.Inbox, r.RelPath), Kind: r.Kind, Name: name})
		} else {
			out.Refused = append(out.Refused, Refusal{Name: name, Kind: r.Kind, Reason: r.Reason})
		}
	}
	return out
}

// CleanupStaging removes staging directories older than StagingRetention:
// a message whose round never started, or a crash between Stage and the
// round's record. It returns how many it removed.
func (s *Service) CleanupStaging(now time.Time) (int, error) {
	root := filepath.Join(s.cfg.AppData, incomingDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, e := range entries {
		dir := s.stagingPath(e.Name())
		if dir == "" {
			continue
		}
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || now.Sub(fi.ModTime()) <= StagingRetention {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// LocalFile is a file the owner gave on this Mac (the console's 对话):
// its name, kind (image or file) and content.
type LocalFile struct {
	Name string
	Kind string
	Data []byte
}

// StageLocal keeps files the console uploaded the way Stage keeps a
// message's: in a new staging directory, with the same manifest, so
// Receive moves them into the task's inbox when the round starts. Files
// over the Lark limits are refused, as on the phone.
func (s *Service) StageLocal(files []LocalFile) Staged {
	if len(files) == 0 {
		return Staged{}
	}
	m := manifest{}
	limits := LimitsFor("lark")
	var dir string
	var out Staged
	for i, f := range files {
		e := entry{Kind: normKind(f.Kind), Name: f.Name, Size: int64(len(f.Data))}
		switch {
		case e.Size > limits.of(e.Kind):
			e.Refused = ReasonTooLarge
		case dir == "":
			name, err := newStaging(filepath.Join(s.cfg.AppData, incomingDir))
			if err != nil {
				s.logf("attachments: staging: %v", err)
				e.Refused = ReasonFailed
				break
			}
			m.Staging, dir = name, filepath.Join(s.cfg.AppData, incomingDir, name)
		}
		if e.Refused == "" {
			e.Staged = strconv.Itoa(i + 1)
			if err := os.WriteFile(filepath.Join(dir, e.Staged), f.Data, 0o600); err != nil {
				s.logf("attachments: staging a console file: %v", err)
				e.Refused, e.Staged = ReasonFailed, ""
			} else {
				sum := sha256.Sum256(f.Data)
				e.SHA256 = hex.EncodeToString(sum[:])
			}
		}
		if e.Refused != "" {
			out.Refused = append(out.Refused, Refusal{Name: f.Name, Kind: e.Kind, Reason: e.Refused})
		}
		m.Files = append(m.Files, e)
	}
	if dir != "" && !anyStaged(m) {
		os.Remove(dir)
		m.Staging = ""
	}
	b, _ := json.Marshal(m)
	out.Manifest = string(b)
	return out
}
