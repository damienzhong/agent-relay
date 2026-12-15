package idesessions

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Layout of a Kiro sessions directory (verification/task-1-v4.md P35, and
// the old bridge's use of Kiro IDE's): sessions/<SHA-256 of the cwd's real
// path, first 16 hex digits>/<session ID>/ holding session.json (title,
// workspacePaths) and messages.jsonl. It has to be checked again when the
// IDE changes versions.
const (
	sessionFile  = "session.json"
	messagesFile = "messages.jsonl"
)

const (
	maxSessionJSON = 1 << 20  // session.json read at most
	tailBytes      = 4 << 20  // the end of messages.jsonl that is searched
	maxCopy        = 1 << 30  // a session directory larger than this is not copied
	maxLine        = 16 << 20 // one messages.jsonl line read at most
)

// idPattern is what a session ID may look like (the same plain value the
// Kiro executor accepts for --resume-id); anything else is no session.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ideSessionID finds a Kiro IDE session ID in a hook's raw input, as the
// old bridge does.
var ideSessionID = regexp.MustCompile(`sess_[0-9a-f-]{36}`)

// ErrNoSession means no session with that ID or for that folder exists.
var ErrNoSession = errors.New("idesessions: no such session")

// HashDir is the directory name Kiro gives the sessions of a working
// directory: the first 16 hex digits of the SHA-256 of its real path.
func HashDir(realPath string) string {
	sum := sha256.Sum256([]byte(realPath))
	return hex.EncodeToString(sum[:])[:16]
}

// KiroStore reads one sessions directory (the owner's ~/.kiro/sessions or
// AgentRelay's own KIRO_HOME/sessions). It never writes there.
type KiroStore struct {
	Root string
}

// KiroSession is one session directory.
type KiroSession struct {
	ID             string
	Dir            string
	Title          string
	WorkspacePaths []string
	Updated        time.Time // messages.jsonl's modification time, else session.json's
	Model          string    // session.json's modelId: the model the session runs on, "" when unknown
	Effort         string    // session.json's effortLevel, "" when unknown
	// Modified is session.json's lastModifiedAt, Kiro IDE's order; Updated
	// when it has none.
	Modified time.Time
	// Step: a workflow step's session (_meta.kiro.workflow), which Kiro
	// IDE lists under its workflow, not among the sessions.
	Step bool
}

// All lists every readable session, newest first. Entries that are not
// plain directories with a session.json are skipped.
func (k KiroStore) All() ([]KiroSession, error) {
	hashes, err := os.ReadDir(k.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []KiroSession
	for _, h := range hashes {
		if !h.IsDir() { // DirEntry types come from lstat: links are not followed
			continue
		}
		entries, err := os.ReadDir(filepath.Join(k.Root, h.Name()))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || !idPattern.MatchString(e.Name()) {
				continue
			}
			if s, err := readSession(filepath.Join(k.Root, h.Name(), e.Name())); err == nil {
				out = append(out, s)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out, nil
}

// Find returns the session with ID id, the newest when several hash
// directories have one; ErrNoSession when there is none.
func (k KiroStore) Find(id string) (KiroSession, error) {
	if !idPattern.MatchString(id) {
		return KiroSession{}, ErrNoSession
	}
	hashes, err := os.ReadDir(k.Root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return KiroSession{}, err
	}
	var best KiroSession
	found := false
	for _, h := range hashes {
		if !h.IsDir() {
			continue
		}
		dir := filepath.Join(k.Root, h.Name(), id)
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			continue
		}
		s, err := readSession(dir)
		if err != nil {
			continue
		}
		if !found || s.Updated.After(best.Updated) {
			best, found = s, true
		}
	}
	if !found {
		return KiroSession{}, ErrNoSession
	}
	return best, nil
}

// Has reports whether a directory for session id exists under any hash
// directory, readable or not.
func (k KiroStore) Has(id string) bool {
	hashes, err := os.ReadDir(k.Root)
	if err != nil {
		return false
	}
	for _, h := range hashes {
		if _, err := os.Lstat(filepath.Join(k.Root, h.Name(), id)); err == nil {
			return true
		}
	}
	return false
}

// readSession reads dir/session.json without following links.
func readSession(dir string) (KiroSession, error) {
	path := filepath.Join(dir, sessionFile)
	data, fi, err := readRegular(path, maxSessionJSON)
	if err != nil {
		return KiroSession{}, err
	}
	var meta struct {
		Title          string   `json:"title"`
		WorkspacePaths []string `json:"workspacePaths"`
		ModelID        string   `json:"modelId"`
		EffortLevel    string   `json:"effortLevel"`
		LastModifiedAt string   `json:"lastModifiedAt"`
		Meta           struct {
			Kiro struct {
				Workflow json.RawMessage `json:"workflow"`
			} `json:"kiro"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return KiroSession{}, fmt.Errorf("idesessions: %s: %w", sessionFile, err)
	}
	s := KiroSession{ID: filepath.Base(dir), Dir: dir, Title: strings.TrimSpace(meta.Title), Updated: fi.ModTime(),
		Model: strings.TrimSpace(meta.ModelID), Effort: strings.TrimSpace(meta.EffortLevel)}
	for _, p := range meta.WorkspacePaths {
		if filepath.IsAbs(p) {
			s.WorkspacePaths = append(s.WorkspacePaths, filepath.Clean(p))
		}
	}
	if mi, err := os.Lstat(filepath.Join(dir, messagesFile)); err == nil && mi.Mode().IsRegular() {
		s.Updated = mi.ModTime()
	}
	s.Modified = s.Updated
	if t, err := time.Parse(time.RFC3339Nano, meta.LastModifiedAt); err == nil {
		s.Modified = t
	}
	if w := strings.TrimSpace(string(meta.Meta.Kiro.Workflow)); w != "" && w != "null" {
		s.Step = true
	}
	return s, nil
}

// readRegular reads at most limit bytes of a regular file that is not a
// link.
func readRegular(path string, limit int64) ([]byte, os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("idesessions: %s is not a regular file", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	return data, fi, err
}

// Turn is one exchange of a session: the owner's text and the assistant's
// replies, without tool calls or their output.
type Turn struct {
	User      string
	Assistant string
	// Last is the assistant's last message of the exchange: its answer,
	// without the notes it wrote on the way.
	Last string
}

// entry is one messages.jsonl line, reduced to its role and text.
type entry struct {
	role string // "user" or "assistant"; "" for anything else
	text string
	// ctx is a session_metadata contextUsage line's usagePercentage (the
	// IDE's Context Usage), with role "".
	ctx *float64
}

// parseEntry reads a line of messages.jsonl. The old bridge reads the
// assistant's replies as payload.type "assistant" with operationType
// "Say"; the owner's messages are taken as payload.type "user" with
// operationType "Say" or none (tool results and other operations are
// left out). Unknown shapes give an empty entry.
func parseEntry(line []byte) entry {
	var obj struct {
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(line, &obj) != nil {
		return entry{}
	}
	body := []byte(obj.Payload)
	if len(body) == 0 {
		body = line
	}
	var p struct {
		Type          string          `json:"type"`
		OperationType *string         `json:"operationType"`
		Content       json.RawMessage `json:"content"`
		Key           string          `json:"key"`
		Value         struct {
			UsagePercentage *float64 `json:"usagePercentage"`
		} `json:"value"`
	}
	if json.Unmarshal(body, &p) != nil {
		return entry{}
	}
	if p.Type == "session_metadata" && p.Key == "contextUsage" && p.Value.UsagePercentage != nil {
		if v := *p.Value.UsagePercentage; v >= 0 && v <= 100 {
			return entry{ctx: &v}
		}
		return entry{}
	}
	op := ""
	if p.OperationType != nil {
		op = *p.OperationType
	}
	var role string
	switch {
	case p.Type == "assistant" && op == "Say":
		role = "assistant"
	case p.Type == "user" && (op == "Say" || op == ""):
		role = "user"
	default:
		return entry{}
	}
	return entry{role: role, text: contentText(p.Content)}
}

// contentText is the text of a content field: a string, or a list of
// parts with "text".
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var texts []string
	for _, part := range parts {
		if (part.Type == "" || part.Type == "text") && strings.TrimSpace(part.Text) != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.TrimSpace(strings.Join(texts, "\n"))
}

// tail returns the entries in the last tailBytes of messages.jsonl, in
// file order. A first line cut by the start of the tail is dropped.
func (s KiroSession) tail() ([]entry, error) {
	path := filepath.Join(s.Dir, messagesFile)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("idesessions: %s is not a regular file", messagesFile)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Lines that begin before the window are dropped: reading from the
	// byte before it, the first segment is such a line (or empty).
	start, first := fi.Size()-tailBytes, false
	if start > 0 {
		start, first = start-1, true
	} else {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(f, 64<<10)
	var out []entry
	for {
		line, err := readLine(r)
		if len(line) > 0 && !first {
			if e := parseEntry(line); e.role != "" || e.ctx != nil {
				out = append(out, e)
			}
		}
		first = false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
	}
}

// readLine returns the next line without its end; an overlong line comes
// back empty.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	long := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !long {
			if len(buf)+len(chunk) > maxLine {
				long, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if long {
			return nil, err
		}
		return bytes.TrimRight(buf, "\r\n"), err
	}
}

// LastReply is the session's last assistant reply ("Say" with text), ""
// when there is none.
func (s KiroSession) LastReply() (string, error) {
	entries, err := s.tail()
	if err != nil {
		return "", err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].role == "assistant" && entries[i].text != "" {
			return entries[i].text, nil
		}
	}
	return "", nil
}

// ContextPct is the session's latest context usage in percent (Kiro
// IDE's Context Usage, session_metadata contextUsage); ok is false when
// the end of messages.jsonl has none.
func (s KiroSession) ContextPct() (pct float64, ok bool) {
	entries, err := s.tail()
	if err != nil {
		return 0, false
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].ctx != nil {
			return *entries[i].ctx, true
		}
	}
	return 0, false
}

// LastTurns returns the last n exchanges, oldest first. An exchange starts
// with the owner's message; replies before the first one form an exchange
// without it.
func (s KiroSession) LastTurns(n int) ([]Turn, error) {
	entries, err := s.tail()
	if err != nil {
		return nil, err
	}
	var turns []Turn
	for _, e := range entries {
		if e.text == "" {
			continue
		}
		if e.role == "user" || len(turns) == 0 {
			turns = append(turns, Turn{})
		}
		t := &turns[len(turns)-1]
		if e.role == "user" {
			t.User = e.text
		} else if t.Last = e.text; t.Assistant == "" {
			t.Assistant = e.text
		} else {
			t.Assistant += "\n\n" + e.text
		}
	}
	if len(turns) > n {
		turns = turns[len(turns)-n:]
	}
	return turns, nil
}

var errTooLarge = errors.New("idesessions: session directory too large to copy")

// copyTree copies the directories and regular files of src into dst
// (which must not exist), without following links; links and special
// files are left out. Files are private to the owner.
func copyTree(src, dst string) error {
	var total int64
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.Mkdir(target, 0o700)
		case d.Type().IsRegular():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if total += fi.Size(); total > maxCopy {
				return errTooLarge
			}
			return copyFile(path, target)
		}
		return nil // a link or a special file
	})
}

func copyFile(src, dst string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("idesessions: %s changed while copying", filepath.Base(src))
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// Keep the times: Kiro sorts sessions by them.
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}
