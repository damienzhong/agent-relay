package custom

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentrelay/internal/custommodel"
)

// stored is one message of a session file. Images are kept as paths, never
// their content (design 「会话」: 存路径，不存图片内容).
type stored struct {
	Role       string                 `json:"role"`
	Content    string                 `json:"content,omitempty"`
	Reasoning  string                 `json:"reasoning_content,omitempty"`
	ToolCalls  []custommodel.ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string                 `json:"tool_call_id,omitempty"`
	ImagePaths []string               `json:"image_paths,omitempty"`
}

// session is one conversation, kept in <Sessions>/<ID>.json.
type session struct {
	ID       string   `json:"id"`
	Messages []stored `json:"messages"`
	path     string
	tmp      string // where converted images go for a moment
}

var sessionIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// openSession loads the session id, or starts a new one when id is "".
func openSession(dir, id string) (*session, error) {
	if dir == "" {
		return nil, errors.New("custom: no sessions directory")
	}
	if id == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		id = hex.EncodeToString(b)
		return &session{ID: id, path: filepath.Join(dir, id+".json")}, nil
	}
	if !sessionIDRE.MatchString(id) {
		return nil, errors.New("custom: bad session id")
	}
	s := &session{path: filepath.Join(dir, id+".json")}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, err
	}
	s.ID = id
	s.answerDangling()
	return s, nil
}

// interrupted answers a tool call the last run never got to: AgentRelay
// quit or restarted inside a batch of calls.
const interrupted = "没执行：上次做到这里中途停下了（AgentRelay 退出或重启）。"

// answerDangling gives every tool call without a tool message one, right
// after the batch's answered calls. The providers refuse a conversation
// with an unanswered call (HTTP 400), so without this the session could
// never go on.
func (s *session) answerDangling() {
	var out []stored
	for i := 0; i < len(s.Messages); i++ {
		m := s.Messages[i]
		out = append(out, m)
		if m.Role != "assistant" || len(m.ToolCalls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for i+1 < len(s.Messages) && s.Messages[i+1].Role == "tool" {
			i++
			answered[s.Messages[i].ToolCallID] = true
			out = append(out, s.Messages[i])
		}
		for _, tc := range m.ToolCalls {
			if !answered[tc.ID] {
				out = append(out, stored{Role: "tool", ToolCallID: tc.ID, Content: interrupted})
			}
		}
	}
	s.Messages = out
}

func (s *session) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Image limits of a request (DeepSeek's: one picture at most 32 MiB).
const maxImage = 32 << 20

var imageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

// Economy mode (design 「经济模式」): tool results of the rounds before the
// last keptRounds are cut to their start when longer than earlyResult;
// the session file keeps them whole.
const (
	keptRounds  = 2
	earlyResult = 600
	earlyHead   = 200
)

// wire is the conversation as sent. Only the last user message's images
// go as pictures, and only to a model that sees images; everywhere else
// they are paths in the text. With economy, early tool results are cut.
func (s *session) wire(images, economy bool) []custommodel.Message {
	last := -1
	var users []int
	for i, m := range s.Messages {
		if m.Role == "user" {
			last = i
			users = append(users, i)
		}
	}
	early := -1 // messages before this index belong to early rounds
	if economy && len(users) > keptRounds {
		early = users[len(users)-keptRounds]
	}
	out := make([]custommodel.Message, 0, len(s.Messages))
	for i, m := range s.Messages {
		w := custommodel.Message{Role: m.Role, Content: m.Content, Reasoning: m.Reasoning, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID}
		if m.Role == "tool" && i < early && len(m.Content) > earlyResult {
			head := m.Content[:earlyHead]
			for len(head) > 0 && !utf8.ValidString(head) {
				head = head[:len(head)-1]
			}
			w.Content = head + fmt.Sprintf("\n…（较早的工具结果，原文 %d 字节已省略；需要时重新读取或重跑）", len(m.Content))
		}
		if len(m.ImagePaths) > 0 {
			var paths []string
			for _, p := range m.ImagePaths {
				if url := dataURL(p, s.tmp); images && i == last && url != "" {
					w.Images = append(w.Images, url)
				} else {
					paths = append(paths, p)
				}
			}
			if len(paths) > 0 {
				w.Content += "\n（图片在：" + joinPaths(paths) + "，需要时用 read_file 读）"
			}
		}
		out = append(out, w)
	}
	return out
}

func joinPaths(ps []string) string {
	b, _ := json.Marshal(ps)
	return string(b)
}

// Image limits of DeepSeek's (design 「图片」): one picture at most 32 MiB
// and 8192 pixels a side.
const maxSide = 8192

// dataURL reads an image as a data URL. A format the API does not take
// (HEIC) or a picture too big is converted to a JPEG with sips first, in
// tmp; "" when that fails too (it goes as a path then).
func dataURL(path, tmp string) string {
	if u := rawDataURL(path); u != "" {
		return u
	}
	out, err := convertImage(path, tmp)
	if err != nil {
		return ""
	}
	defer os.Remove(out)
	return rawDataURL(out)
}

func rawDataURL(path string) string {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() > maxImage {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	typ := http.DetectContentType(b)
	if !imageTypes[typ] || tooWide(path) {
		return ""
	}
	return "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// tooWide reports whether a side is over maxSide (sips reads the size).
func tooWide(path string) bool {
	out, err := exec.Command("/usr/bin/sips", "-g", "pixelWidth", "-g", "pixelHeight", path).Output()
	if err != nil {
		return false
	}
	for _, f := range strings.Fields(string(out)) {
		if n, err := strconv.Atoi(f); err == nil && n > maxSide {
			return true
		}
	}
	return false
}

// convertImage writes path as a JPEG of at most maxSide pixels a side.
func convertImage(path, tmp string) (string, error) {
	f, err := os.CreateTemp(tmp, "agentrelay-image-*.jpg")
	if err != nil {
		return "", err
	}
	f.Close()
	cmd := exec.Command("/usr/bin/sips", "-s", "format", "jpeg", "-s", "formatOptions", "80", "-Z", strconv.Itoa(maxSide), path, "--out", f.Name())
	if out, err := cmd.CombinedOutput(); err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("sips: %v: %s", err, out)
	}
	return f.Name(), nil
}
