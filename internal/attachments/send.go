package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// The markers of a line that asks AgentRelay to send a file (design「附件」).
const (
	markImage = "【图片】"
	markFile  = "【文件】"
)

// Request is one file a reply asks to send.
type Request struct {
	Kind string // image or file
	Path string // as written, trimmed
}

// Extract takes the lines that consist of 【图片】/path or 【文件】/path out
// of reply. rest is the reply without them; the card shows rest.
func Extract(reply string) (rest string, reqs []Request) {
	lines := strings.Split(reply, "\n")
	kept := lines[:0]
	for _, l := range lines {
		t := strings.TrimSpace(l)
		kind := ""
		switch {
		case strings.HasPrefix(t, markImage):
			kind, t = im.AttachmentImage, t[len(markImage):]
		case strings.HasPrefix(t, markFile):
			kind, t = im.AttachmentFile, t[len(markFile):]
		}
		if t = strings.TrimSpace(t); kind == "" || t == "" {
			kept = append(kept, l)
			continue
		}
		reqs = append(reqs, Request{Kind: kind, Path: t})
	}
	if len(reqs) == 0 {
		return reply, nil
	}
	return strings.TrimRight(strings.Join(kept, "\n"), "\n"), reqs
}

// SendJob is a done round's reply.
type SendJob struct {
	Channel     im.ID
	ChatID      string
	TaskID      int64
	Number      int64
	RoundID     int64
	Workspace   string   // the task's own workspace (its primary folder)
	MoreFolders []string // the workspace's other folders
	Inbox       string   // inbox/<n>/
	// ReplyTo is the platform message of the round's task card, so the
	// files go under it; "" sends them as new messages.
	ReplyTo string
	Reply   string
}

// SendResult is what became of the files the reply named.
type SendResult struct {
	Reply   string    // the reply without the lines that named files
	Sent    []File    // in the reply's order
	NotSent []Refusal // the card lists them as「没有发送：<文件名>：<原因>」
}

// Send sends the files job.Reply names, after the checks of design「附件」,
// as replies under the task card, and records each one (sent or refused)
// with file_sent. The caller runs it when the task's round has ended; other
// tasks may still change the workspace, and every file is checked again
// through its O_NOFOLLOW descriptor.
func (s *Service) Send(ctx context.Context, job SendJob) (SendResult, error) {
	rest, reqs := Extract(job.Reply)
	out := SendResult{Reply: rest}
	if len(reqs) == 0 {
		return out, nil
	}
	limits := LimitsFor(job.Channel)
	files := s.files(job.Channel)
	var roots []root
	cands := []root{{dir: job.Workspace, label: "workspace"}}
	for _, f := range job.MoreFolders {
		cands = append(cands, root{dir: f, label: "workspace"})
	}
	cands = append(cands, root{dir: job.Inbox, label: "inbox"})
	if s.cfg.Shots != "" {
		cands = append(cands, root{dir: s.cfg.Shots, label: "wt"})
	}
	for _, r := range cands {
		if r.dir != "" && filepath.IsAbs(r.dir) && filepath.Clean(r.dir) == r.dir {
			roots = append(roots, r)
		}
	}
	var recs []task.AttachmentRecord
	for i, q := range reqs {
		name := filepath.Base(q.Path)
		rec := task.AttachmentRecord{TaskID: job.TaskID, RoundID: job.RoundID, Direction: task.AttachmentOut, Kind: q.Kind,
			State: task.AttachmentRefused}
		var data []byte
		switch {
		case i >= MaxSendPerRound:
			rec.Reason = ReasonTooMany
		case files == nil:
			rec.Reason = ReasonUnavailable
		default:
			data, rec.RelPath, rec.Reason = s.check(q.Path, roots, limits.of(q.Kind))
		}
		if rec.Reason == "" {
			sum := sha256.Sum256(data)
			rec.Size, rec.SHA256 = int64(len(data)), hex.EncodeToString(sum[:])
			ref, err := files.SendFile(ctx, im.FileMessage{ChatID: job.ChatID, ReplyTo: job.ReplyTo, Kind: q.Kind,
				Name: SafeName(name, q.Kind), Data: data})
			if err != nil {
				s.logf("attachments: send for #%d failed: %T", job.Number, err)
				rec.Reason = ReasonUploadFailed
			} else {
				rec.State, rec.ResourceID = task.AttachmentSent, ref.ID
			}
		}
		if rec.Reason != "" {
			out.NotSent = append(out.NotSent, Refusal{Name: name, Kind: q.Kind, Reason: rec.Reason})
		} else {
			out.Sent = append(out.Sent, File{Path: q.Path, Kind: q.Kind, Name: name})
		}
		recs = append(recs, rec)
	}
	return out, s.cfg.Store.RecordAttachments(ctx, recs)
}

// root is a directory files may be sent from.
type root struct {
	dir   string
	label string // the record's path prefix: workspace or inbox
}

// check applies the checks of design「附件」to path and returns the file's
// content, its recorded path (<label>/<path under the root>) or the reason
// it is refused:
//   - absolute, and inside a root once cleaned;
//   - every component from the root down is not a symbolic link (lstat),
//     and the last one is a regular file within limit;
//   - the name is not a credential file's;
//   - opened with O_NOFOLLOW component by component from the root, the
//     descriptor is the file lstat saw;
//   - text content passes the credential screening.
func (s *Service) check(path string, roots []root, limit int64) ([]byte, string, string) {
	if !filepath.IsAbs(path) {
		return nil, "", ReasonNotAbsolute
	}
	clean := filepath.Clean(path)
	var r root
	var rel string
	for _, c := range roots {
		if strings.HasPrefix(clean, c.dir+"/") {
			r, rel = c, strings.TrimPrefix(clean, c.dir+"/")
			break
		}
	}
	if rel == "" {
		return nil, "", ReasonOutside
	}
	parts := strings.Split(rel, "/")
	cur := r.dir
	var last os.FileInfo
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			cur = filepath.Join(cur, parts[i])
		}
		fi, err := os.Lstat(cur)
		switch {
		case err != nil:
			return nil, "", ReasonMissing
		case fi.Mode()&os.ModeSymlink != 0:
			return nil, "", ReasonSymlink
		case i < len(parts)-1 && !fi.IsDir():
			return nil, "", ReasonNotRegular
		}
		last = fi
	}
	switch {
	case !last.Mode().IsRegular():
		return nil, "", ReasonNotRegular
	case last.Size() > limit:
		return nil, "", ReasonTooLarge
	case CredentialName(parts[len(parts)-1]):
		return nil, "", ReasonCredentialName
	}
	data, reason := readChecked(r.dir, parts, last, limit)
	if reason != "" {
		return nil, "", reason
	}
	if isText(data) {
		switch {
		case s.cfg.Screen == nil:
			return nil, "", ReasonNoScreen
		case s.cfg.Screen(string(data)):
			return nil, "", ReasonCredentialContent
		}
	}
	return data, r.label + "/" + rel, ""
}

const (
	dirFlags  = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	readFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
)

// readChecked opens root/parts... one component at a time without
// following a symbolic link (a directory swapped for a link fails with
// ELOOP), checks that the descriptor is the regular file want describes
// and reads at most limit bytes from it.
func readChecked(rootDir string, parts []string, want os.FileInfo, limit int64) ([]byte, string) {
	fd, err := unix.Open(rootDir, dirFlags, 0)
	if err != nil {
		return nil, ReasonChanged
	}
	for _, p := range parts[:len(parts)-1] {
		next, err := unix.Openat(fd, p, dirFlags, 0)
		if err != nil {
			reason := refusedAt(fd, p)
			unix.Close(fd)
			return nil, reason
		}
		unix.Close(fd)
		fd = next
	}
	name := parts[len(parts)-1]
	ffd, err := unix.Openat(fd, name, readFlags, 0)
	if err != nil {
		reason := refusedAt(fd, name)
		unix.Close(fd)
		return nil, reason
	}
	unix.Close(fd)
	f := os.NewFile(uintptr(ffd), parts[len(parts)-1])
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !os.SameFile(fi, want) {
		return nil, ReasonChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, ReasonChanged
	case int64(len(data)) > limit:
		return nil, ReasonTooLarge
	}
	return data, ""
}

// refusedAt says why name in dir could not be opened without following
// links after the checks passed: it is a symbolic link now (O_NOFOLLOW
// gives ELOOP, or ENOTDIR with O_DIRECTORY), or it changed otherwise.
func refusedAt(dirfd int, name string) string {
	var st unix.Stat_t
	if unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
		return ReasonSymlink
	}
	return ReasonChanged
}

// isText: no NUL byte and valid UTF-8 in the first 8000 bytes (a rune cut
// at that boundary is fine). Binary files are judged by their name only.
func isText(b []byte) bool {
	head := b
	if len(head) > 8000 {
		head = head[:8000]
		for i := 0; i < utf8.UTFMax-1 && !utf8.Valid(head); i++ {
			head = head[:len(head)-1]
		}
	}
	return bytes.IndexByte(head, 0) < 0 && utf8.Valid(head)
}
