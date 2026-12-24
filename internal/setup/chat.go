package setup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentrelay/internal/attachments"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/policy"
	"agentrelay/internal/redact"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
	"agentrelay/internal/team"
)

// 对话 (v7 第 2 步): the console's conversations. Sending goes through the
// scheduler as a phone message does; the lists read the task store and the
// owner's Kiro IDE sessions. GET /api/console/chats lists, ?task= opens
// one, ?session= reads an IDE session; POST sends.
const chatAPI = "/api/console/chats"

// RoundSteps are the steps of a round going on (scheduler.Scheduler):
// the conversation page shows them as the phone card does (最近步骤).
type RoundSteps interface {
	RoundSteps(id int64) ([]string, int)
}

// ConsoleChat sends a console message (scheduler.Scheduler.SendConsole).
type ConsoleChat interface {
	SendConsole(ctx context.Context, bindingID int64, m scheduler.ConsoleMessage) (scheduler.ConsoleSent, error)
}

// ConsoleIDE is the owner's Kiro IDE sessions for 对话 (idesessions.Service).
type ConsoleIDE interface {
	ConsoleSessions(ctx context.Context) ([]idesessions.ConsoleSession, error)
	ConsoleTurns(ctx context.Context, id string) (idesessions.ConsoleSession, []idesessions.Turn, error)
	ConsoleUse(ctx context.Context, bindingID int64, id, dedupKey string) (int64, string, error)
}

// SetIDE sets the IDE sessions 对话 lists, once they exist.
func (s *Service) SetIDE(ide ConsoleIDE) {
	s.mu.Lock()
	s.ide = ide
	s.mu.Unlock()
}

// maxChats is how many conversations 对话 lists.
const maxChats = 300

// ChatItem is a conversation in 对话's list.
type ChatItem struct {
	TaskID      int64  `json:"task_id"`
	Number      int64  `json:"number"`
	Title       string `json:"title"`
	WorkspaceID int64  `json:"workspace_id"`
	Workspace   string `json:"workspace"`
	Path        string `json:"path"`
	Executor    string `json:"executor"`
	Imported    bool   `json:"imported,omitempty"` // taken over from an IDE session
	State       string `json:"state"`
	Reason      string `json:"reason,omitempty"`
	Stopping    bool   `json:"stopping,omitempty"`
	Started     int64  `json:"started"`
	Last        int64  `json:"last"`
	// Handed is the AI team's task the conversation was handed to (T-n).
	Handed string `json:"handed,omitempty"`
	// Wait says what the conversation waits on the owner for (the rule of
	// the action it asks about), for the list's line under the title.
	Wait string `json:"wait,omitempty"`
}

// IDEItem is a Kiro IDE session 对话 lists (not taken over yet).
type IDEItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	WorkspaceID int64  `json:"workspace_id"`
	Workspace   string `json:"workspace"`
	Updated     int64  `json:"updated"`
	IDEOpen     bool   `json:"ide_open,omitempty"`
}

// ChatPlace is a workspace a new conversation may start in.
type ChatPlace struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Executor string `json:"executor"`
	Path     string `json:"path"`
}

// ChatList is 对话's list.
type ChatList struct {
	Chats    []ChatItem  `json:"chats"`
	Sessions []IDEItem   `json:"sessions"`
	Places   []ChatPlace `json:"places"`
	// Current is the chat's current workspace, the picker's default.
	Current   int64 `json:"current"`
	AutoModel bool  `json:"auto_model"`
	CanSend   bool  `json:"can_send"`
}

// ChatMessage is one message of an open conversation. An AI answer is
// split into its conclusion (Text) and the part under 「## 证据」 (Detail).
type ChatMessage struct {
	Round    int64           `json:"round,omitempty"`
	Role     string          `json:"role"`
	Source   string          `json:"source,omitempty"`
	Text     string          `json:"text"`
	Detail   string          `json:"detail,omitempty"`
	State    string          `json:"state,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Evidence json.RawMessage `json:"evidence,omitempty"`
	At       int64           `json:"at"`
	Earlier  bool            `json:"earlier,omitempty"`
	// Plan: this answer is a proposal to hand the job to an AI team.
	Plan *ChatPlan `json:"plan,omitempty"`
}

// ChatLive is the round still going in an open conversation.
type ChatLive struct {
	State      string `json:"state"`
	Started    int64  `json:"started"`
	Stopping   bool   `json:"stopping,omitempty"`
	ApprovalID int64  `json:"approval_id,omitempty"`
	RuleTitle  string `json:"rule_title,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Proxied    bool   `json:"proxied,omitempty"`
	// Steps are the round's last steps, newest last (screened); StepCount
	// all it took.
	Steps     []string `json:"steps,omitempty"`
	StepCount int      `json:"step_count,omitempty"`
}

// ChatView is an open conversation.
type ChatView struct {
	Chat     ChatItem      `json:"chat"`
	Messages []ChatMessage `json:"messages"`
	Live     *ChatLive     `json:"live,omitempty"`
}

// IDEView is an IDE session opened read only.
type IDEView struct {
	Session IDEItem       `json:"session"`
	Turns   []ChatMessage `json:"turns"`
}

// chatSend is POST /api/console/chats.
type chatSend struct {
	Key         string     `json:"key"`
	TaskID      int64      `json:"task_id"`
	WorkspaceID int64      `json:"workspace_id"`
	Session     string     `json:"session"`
	Text        string     `json:"text"`
	Files       []chatFile `json:"files"`
}

type chatFile struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // image or file
	Data string `json:"data"` // base64
}

// Bounds of a console message: its text (runes), its files, and the body.
const (
	maxChatText  = 20000
	maxChatFiles = 9
	maxChatBody  = 40 << 20
)

var evidenceRE = regexp.MustCompile(`(?m)^\s*(#{1,4}\s*证据\s*[:：]?\s*|\*\*证据\*\*\s*[:：]?\s*)$`)

// splitAnswer is an answer's conclusion and its 「## 证据」 part.
func splitAnswer(text string) (string, string) {
	loc := evidenceRE.FindStringIndex(text)
	if loc == nil || strings.TrimSpace(text[:loc[0]]) == "" {
		return text, ""
	}
	return strings.TrimSpace(text[:loc[0]]), strings.TrimSpace(text[loc[1]:])
}

func (s *Server) chats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var out any
	var err error
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		switch {
		case q.Has("task"):
			id, _ := strconv.ParseInt(q.Get("task"), 10, 64)
			out, err = s.svc.chatView(ctx, id)
		case q.Has("session"):
			out, err = s.svc.ideView(ctx, q.Get("session"))
		default:
			out, err = s.svc.chatList(ctx)
		}
	case http.MethodPost:
		var in chatSend
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxChatBody))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有发出去：内容太大或者格式不对。文件加起来不要超过 30 MB。"})
			return
		}
		out, err = s.svc.chatSend(ctx, in)
	}
	if errors.Is(err, idesessions.ErrNoSession) {
		err = task.ErrNotFound
	}
	s.chatAnswer(w, out, err)
}

func chatItem(c task.Conversation) ChatItem {
	return ChatItem{TaskID: c.TaskID, Number: c.Number, Title: chatTitle(c.Title), WorkspaceID: c.WorkspaceID, Workspace: c.Workspace,
		Path: c.WorkspaceAt, Executor: string(c.Executor), Imported: c.Source == "session_import", State: c.State, Reason: c.Reason,
		Stopping: c.Stopping, Started: c.Started.UnixMilli(), Last: c.Last.UnixMilli(), Handed: handedCode(c.HandedWork)}
}

// chatWait is what a conversation waits on the owner for: the action an
// approval holds, or the computer. "" when it does not wait.
func (s *Service) chatWait(ctx context.Context, c task.Conversation) string {
	switch c.State {
	case "needs_owner":
		return "要你回到电脑前"
	case "waiting_approval":
		_, live, err := s.tasks.ConvMessages(ctx, c.TaskID)
		if err != nil || live == nil || live.ApprovalID == 0 {
			return "要你点头"
		}
		return "要你点头：" + policy.RuleTitle(live.RuleID)
	}
	return ""
}

func handedCode(id int64) string {
	if id == 0 {
		return ""
	}
	return team.Code(id)
}

// chatTitle is a title: the first line, at most 80 runes.
func chatTitle(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if utf8.RuneCountInString(s) > 80 {
		s = string([]rune(s)[:80]) + "…"
	}
	return s
}

func (s *Service) chatList(ctx context.Context) (ChatList, error) {
	out := ChatList{Chats: []ChatItem{}, Sessions: []IDEItem{}, Places: []ChatPlace{}, AutoModel: !s.Settings().NoAutoModel}
	cs, err := s.tasks.Conversations(ctx, maxChats)
	if err != nil {
		return out, err
	}
	for _, c := range cs {
		it := chatItem(c)
		it.Wait = s.chatWait(ctx, c)
		out.Chats = append(out.Chats, it)
	}
	for _, exec := range Executors {
		ws, err := s.Workspaces(ctx, exec)
		if err != nil {
			return out, err
		}
		for _, w := range ws {
			p := ChatPlace{ID: w.ID, Name: w.Name, Executor: exec}
			if len(w.Folders) > 0 {
				p.Path = w.Folders[0].Path
			}
			out.Places = append(out.Places, p)
		}
	}
	bind := s.Settings().NotifyBinding
	if bind != 0 {
		if c, err := s.tasks.Chat(ctx, bind); err == nil {
			out.Current = c.CurrentWorkspaceID
		}
	}
	s.mu.Lock()
	ide, b := s.ide, s.cfg.Console
	s.mu.Unlock()
	_, out.CanSend = b.(ConsoleChat)
	out.CanSend = out.CanSend && bind != 0
	if ide != nil {
		ss, err := ide.ConsoleSessions(ctx)
		if err != nil {
			s.logf("chats: IDE sessions: %v", err) // the conversations still show
		}
		for _, x := range ss {
			out.Sessions = append(out.Sessions, IDEItem{ID: x.ID, Title: chatTitle(x.Title), WorkspaceID: x.WorkspaceID, Workspace: x.Workspace,
				Updated: x.Updated.UnixMilli(), IDEOpen: x.IDEOpen})
		}
	}
	return out, nil
}

func (s *Service) chatView(ctx context.Context, taskID int64) (ChatView, error) {
	c, err := s.tasks.Conversation(ctx, taskID)
	if err != nil {
		return ChatView{}, err
	}
	ms, live, err := s.tasks.ConvMessages(ctx, taskID)
	if err != nil {
		return ChatView{}, err
	}
	out := ChatView{Chat: chatItem(c), Messages: []ChatMessage{}}
	plans, err := s.chatPlans(ctx, c)
	if err != nil {
		return ChatView{}, err
	}
	for _, m := range ms {
		cm := ChatMessage{Round: m.RoundID, Role: m.Role, Source: m.Source, Text: m.Text, State: m.State, Reason: m.Reason, At: m.At.UnixMilli(), Earlier: m.Earlier}
		if m.Role == "ai" {
			cm.Text, cm.Detail = splitAnswer(m.Text)
		}
		if m.Role == "ai" {
			cm.Plan = plans[m.RoundID]
		}
		if m.Evidence != "" && json.Valid([]byte(m.Evidence)) {
			cm.Evidence = json.RawMessage(m.Evidence)
		}
		out.Messages = append(out.Messages, cm)
	}
	if live != nil {
		out.Live = &ChatLive{State: live.State, Started: live.Started.UnixMilli(), Stopping: live.Stopping, ApprovalID: live.ApprovalID,
			Summary: live.Summary, Proxied: live.Proxied}
		if live.ApprovalID != 0 {
			out.Live.RuleTitle = policy.RuleTitle(live.RuleID)
		}
		s.mu.Lock()
		rs, ok := s.cfg.Console.(RoundSteps)
		s.mu.Unlock()
		if ok {
			steps, n := rs.RoundSteps(live.RoundID)
			for _, st := range steps {
				if st = oneLine(redact.Screen(st), 120); st != "" {
					out.Live.Steps = append(out.Live.Steps, st)
				}
			}
			out.Live.StepCount = n
		}
	}
	return out, nil
}

func (s *Service) ideView(ctx context.Context, id string) (IDEView, error) {
	s.mu.Lock()
	ide := s.ide
	s.mu.Unlock()
	if ide == nil {
		return IDEView{}, task.ErrNotFound
	}
	ks, turns, err := ide.ConsoleTurns(ctx, id)
	if err != nil {
		return IDEView{}, err
	}
	out := IDEView{Session: IDEItem{ID: ks.ID, Title: chatTitle(ks.Title), Updated: ks.Updated.UnixMilli()}, Turns: []ChatMessage{}}
	for _, t := range turns {
		if strings.TrimSpace(t.User) != "" {
			out.Turns = append(out.Turns, ChatMessage{Role: "owner", Text: t.User})
		}
		if a := strings.TrimSpace(t.Last); a != "" {
			text, detail := splitAnswer(a)
			out.Turns = append(out.Turns, ChatMessage{Role: "ai", Text: text, Detail: detail})
		}
	}
	return out, nil
}

// chatResult is what POST /api/console/chats answers.
type chatResult struct {
	TaskID  int64    `json:"task_id"`
	Number  int64    `json:"number"`
	Refused []string `json:"refused,omitempty"` // files not taken, with why
}

func (s *Service) chatSend(ctx context.Context, in chatSend) (chatResult, error) {
	s.mu.Lock()
	b, ide := s.cfg.Console, s.ide
	s.mu.Unlock()
	cc, ok := b.(ConsoleChat)
	bind := s.Settings().NotifyBinding
	if !ok || bind == 0 {
		return chatResult{}, scheduler.ConsoleRefused("后台还没有准备好，等几秒再发。")
	}
	in.Key = strings.TrimSpace(in.Key)
	if in.Key == "" || len(in.Key) > 64 {
		return chatResult{}, scheduler.ConsoleRefused("没有发出去，刷新页面再试一次。")
	}
	text := strings.TrimSpace(in.Text)
	if utf8.RuneCountInString(text) > maxChatText {
		return chatResult{}, scheduler.ConsoleRefused("这段话太长了，超过 2 万字。长的内容存成文件发过来。")
	}
	if len(in.Files) > maxChatFiles {
		return chatResult{}, scheduler.ConsoleRefused("一次最多发 9 个文件。")
	}
	m := scheduler.ConsoleMessage{Key: in.Key, TaskID: in.TaskID, WorkspaceID: in.WorkspaceID, Text: text}
	for _, f := range in.Files {
		data, err := base64.StdEncoding.DecodeString(f.Data)
		name := strings.TrimSpace(f.Name)
		if err != nil || name == "" {
			return chatResult{}, scheduler.ConsoleRefused("有个文件没读出来，重新选一次再发。")
		}
		kind := "file"
		if f.Kind == "image" {
			kind = "image"
		}
		m.Files = append(m.Files, attachments.LocalFile{Name: name, Kind: kind, Data: data})
	}
	if in.Session != "" && in.TaskID == 0 {
		if ide == nil {
			return chatResult{}, scheduler.ConsoleRefused("这台 Mac 上现在接不了 IDE 会话，开一个新对话吧。")
		}
		id, why, err := ide.ConsoleUse(ctx, bind, in.Session, "console-use:"+in.Key)
		if err != nil {
			return chatResult{}, err
		}
		if id == 0 {
			if why == "" || strings.Contains(why, "/list") {
				why = "找不到这个会话了，可能在 IDE 里删掉了。开一个新对话吧。"
			}
			return chatResult{}, scheduler.ConsoleRefused(why)
		}
		m.TaskID = id
	}
	if m.TaskID != 0 {
		// A conversation goes on in its own chat (a second line's task
		// is not the notification chat's).
		if t, err := s.tasks.Task(ctx, m.TaskID); err == nil {
			bind = t.BindingID
		}
	}
	sent, err := cc.SendConsole(ctx, bind, m)
	if err != nil {
		return chatResult{}, err
	}
	out := chatResult{TaskID: sent.TaskID, Number: sent.Number}
	for _, r := range sent.Refused {
		out.Refused = append(out.Refused, r.Name+"（"+attachments.ReasonText(r.Reason)+"）")
	}
	return out, nil
}
