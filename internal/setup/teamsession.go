package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/idesessions"
	"agentrelay/internal/redact"
	"agentrelay/internal/task"
	"agentrelay/internal/team"
)

// 进入成员会话 (v7 10-session, 第 6 步): watching one member of an AI
// team. GET /api/console/teams/session?member= reads what it works on, how
// its last dispatch went and its session's latest turns. Reading never
// sends anything to the member.
const teamSessionAPI = "/api/console/teams/session"

// MemberSession is a member as 进入成员会话 shows it.
type MemberSession struct {
	Member struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Role   string `json:"role"`
		Tool   string `json:"tool"`
		Team   string `json:"team"`
		TeamID int64  `json:"team_id"`
		Module string `json:"module"`
	} `json:"member"`
	// Session is the session it works in, Bound whether it was taken over
	// from the owner's Kiro IDE (收编) rather than made by AgentRelay.
	Session string `json:"session,omitempty"`
	Bound   bool   `json:"bound,omitempty"`
	// Run is its latest dispatch, Running whether it still goes on.
	Run     *MemberRun `json:"run,omitempty"`
	Running bool       `json:"running,omitempty"`
	// Turns are the session's latest exchanges, oldest first; Unread says
	// why there are none to show ("" when they are shown or the member has
	// no session yet).
	Turns  []ChatMessage `json:"turns"`
	Unread string        `json:"unread,omitempty"`
	// Other is a check (定期检查) or a retro (复盘) it did after its latest
	// dispatch: the session shown is that one's.
	Other *MemberOther `json:"other,omitempty"`
	// Asides are what the owner said to it here (插一句话), oldest first:
	// waiting for its next dispatch, or carried by one.
	Asides []team.Aside `json:"asides"`
}

// asideSend is POST /api/console/teams/session: 插一句话.
type asideSend struct {
	Member int64  `json:"member"`
	Text   string `json:"text"`
	Key    string `json:"key"`
}

// maxAsides is how many asides 进入成员会话 shows.
const maxAsides = 30

// MemberOther is a check or a retro a member did in a session of its own.
type MemberOther struct {
	Kind    string `json:"kind"` // check, retro
	Title   string `json:"title"`
	Started int64  `json:"started"`
	Running bool   `json:"running,omitempty"`
}

// MemberRun is one dispatch of a member.
type MemberRun struct {
	TaskID  int64   `json:"task_id"`
	Code    string  `json:"code"`
	Title   string  `json:"title"`
	State   string  `json:"state"`
	Step    string  `json:"step,omitempty"` // its last step (screened)
	Started int64   `json:"started,omitempty"`
	Last    int64   `json:"last,omitempty"`
	Ended   int64   `json:"ended,omitempty"`
	Outcome string  `json:"outcome,omitempty"`
	Credits float64 `json:"credits,omitempty"`
}

func (s *Server) teamSession(w http.ResponseWriter, r *http.Request) {
	var id int64
	switch r.Method {
	case http.MethodGet:
		id, _ = strconv.ParseInt(r.URL.Query().Get("member"), 10, 64)
	case http.MethodPost:
		var in asideSend
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有发出去：内容太长或者格式不对。"})
			return
		}
		if err := team.AddAside(r.Context(), s.svc.db, in.Member, in.Text, in.Key, s.svc.now()); err != nil {
			s.chatAnswer(w, nil, err)
			return
		}
		id = in.Member
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	out, err := s.svc.memberSession(r.Context(), id)
	if errors.Is(err, task.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "找不到这位成员了，刷新一下再试。"})
		return
	}
	s.chatAnswer(w, out, err)
}

// maxMemberTurns bounds the exchanges shown.
const maxMemberTurns = 20

func (s *Service) memberSession(ctx context.Context, id int64) (MemberSession, error) {
	var out MemberSession
	var bound, own string
	m := &out.Member
	err := s.db.QueryRowContext(ctx, `SELECT tm.id, tm.name, tm.role, tm.tool, tm.session_id, tm.own_session, t.name, t.id, md.name
		FROM team_member tm JOIN team_module md ON md.id = tm.module_id JOIN ai_team t ON t.id = md.team_id WHERE tm.id = ?`, id).
		Scan(&m.ID, &m.Name, &m.Role, &m.Tool, &bound, &own, &m.Team, &m.TeamID, &m.Module)
	if errors.Is(err, sql.ErrNoRows) {
		return out, task.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	out.Turns = []ChatMessage{}
	if out.Asides, err = team.Asides(ctx, s.db, id, maxAsides); err != nil {
		return out, err
	}
	if out.Asides == nil {
		out.Asides = []team.Aside{}
	}
	run, runSession, err := lastMemberRun(ctx, s.db, id)
	if err != nil {
		return out, err
	}
	out.Run = run
	out.Running = run != nil && (run.State == "recorded" || run.State == "sent")
	var since int64
	if run != nil {
		since = run.Started
	}
	other, otherSession, err := lastMemberOther(ctx, s.db, id, since)
	if err != nil {
		return out, err
	}
	out.Other = other
	out.Running = out.Running || other != nil && other.Running
	switch {
	case bound != "":
		out.Session, out.Bound = bound, true
	case otherSession != "":
		out.Session = otherSession
	case runSession != "":
		out.Session = runSession
	default:
		out.Session = own
	}
	if out.Session == "" {
		return out, nil
	}
	var turns []idesessions.Turn
	switch m.Tool {
	case "codex":
		turns, err = idesessions.CodexTurns(s.codexHomes(ctx), out.Session)
	case "claude":
		turns, err = idesessions.ClaudeTurns(s.claudeHome(), out.Session)
	default:
		s.mu.Lock()
		ide := s.ide
		s.mu.Unlock()
		if ide == nil {
			out.Unread = "后台还没准备好，过一会儿再看。"
			return out, nil
		}
		_, turns, err = ide.ConsoleTurns(ctx, out.Session)
	}
	if err != nil {
		s.logf("team session: member %d: %v", id, err)
		out.Unread = "读不出这个会话，可能还没写下第一轮，或者已经被删掉了。"
		return out, nil
	}
	if len(turns) > maxMemberTurns {
		turns = turns[len(turns)-maxMemberTurns:]
	}
	for _, t := range turns {
		if u := strings.TrimSpace(t.User); u != "" {
			out.Turns = append(out.Turns, ChatMessage{Role: "owner", Text: redact.Screen(u)})
		}
		if a := strings.TrimSpace(t.Last); a != "" {
			text, detail := splitAnswer(redact.Screen(a))
			out.Turns = append(out.Turns, ChatMessage{Role: "ai", Text: text, Detail: detail})
		}
	}
	return out, nil
}

// codexHomes are the CODEX_HOME folders a team member's Codex thread may
// be kept under: each Codex profile's, then the shared ~/.codex.
func (s *Service) codexHomes(ctx context.Context) []string {
	var homes []string
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT home_dir FROM executor_profile WHERE executor='codex' AND home_dir<>''")
	if err == nil {
		for rows.Next() {
			var h string
			if rows.Scan(&h) == nil {
				homes = append(homes, h)
			}
		}
		rows.Close()
	}
	return append(homes, s.codexHome())
}

// lastMemberOther is the latest check or retro member did in a session
// that started after since (its latest dispatch), with that session; nil
// when there is none.
func lastMemberOther(ctx context.Context, db *sql.DB, member, since int64) (*MemberOther, string, error) {
	var o MemberOther
	var session, state, kind string
	var due int64
	err := db.QueryRowContext(ctx, `SELECT kind, due_at, started_at, session_id, state, 'check' FROM team_check WHERE member_id = ? AND session_id <> '' AND started_at > ?
		UNION ALL SELECT '', task_id, started_at, session_id, state, 'retro' FROM team_retro WHERE member_id = ? AND session_id <> '' AND started_at > ?
		ORDER BY 3 DESC LIMIT 1`, member, since, member, since).Scan(&kind, &due, &o.Started, &session, &state, &o.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	o.Running = state == "running"
	if o.Kind == "check" {
		o.Title = map[string]string{"daily": "每日检查", "weekly": "每周小结"}[kind] + " · " + time.UnixMilli(due).Format("01-02 15:04")
	} else {
		var title string
		_ = db.QueryRowContext(ctx, "SELECT title FROM team_task WHERE id = ?", due).Scan(&title)
		o.Title = "复盘 " + team.Code(due) + " " + title
	}
	return &o, session, nil
}

// lastMemberRun is a member's latest dispatch and the session it ran in;
// nil when it never had one.
func lastMemberRun(ctx context.Context, db *sql.DB, member int64) (*MemberRun, string, error) {
	var r MemberRun
	var session string
	err := db.QueryRowContext(ctx, `SELECT r.task_id, t.title, r.state, r.last_step, r.started_at, r.last_at, r.ended_at, r.outcome, r.credits, r.session_id
		FROM team_run r JOIN team_task t ON t.id = r.task_id WHERE r.member_id = ? ORDER BY r.id DESC LIMIT 1`, member).
		Scan(&r.TaskID, &r.Title, &r.State, &r.Step, &r.Started, &r.Last, &r.Ended, &r.Outcome, &r.Credits, &session)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	r.Code = team.Code(r.TaskID)
	r.Step = oneLine(redact.Screen(r.Step), 160)
	return &r, session, nil
}

// MemberPhone is a member's session as a phone card (team-v10 ⑲): what it
// works on, its last step and its session's latest answers, first lines
// only; full is the latest answer whole (看全文). Read only.
func (s *Service) MemberPhone(ctx context.Context, member int64, full bool) (title, text string, running bool, err error) {
	v, err := s.memberSession(ctx, member)
	if err != nil {
		return "", "", false, err
	}
	m := v.Member
	title = m.Name + " 的会话"
	var b strings.Builder
	state := "空闲"
	if v.Running {
		state = "正在做"
	}
	fmt.Fprintf(&b, "**%s · %s** · %s · %s\n", m.Team, m.Module, state, s.now().Format("15:04"))
	if full {
		for i := len(v.Turns) - 1; i >= 0; i-- {
			if t := v.Turns[i]; t.Role == "ai" {
				b.WriteString(clipRunes(t.Text, 3000))
				b.WriteString("\n更早的内容回到电脑在团队「成员 → 看会话」里看。")
				return title, b.String(), v.Running, nil
			}
		}
		b.WriteString(firstNonEmpty(v.Unread, "这个会话还没有它的回复。"))
		return title, b.String(), v.Running, nil
	}
	if o := v.Other; o != nil {
		fmt.Fprintf(&b, "**最近一次%s**：%s\n", map[string]string{"check": "检查", "retro": "复盘"}[o.Kind], o.Title)
	}
	if r := v.Run; r != nil {
		fmt.Fprintf(&b, "**手上的活**：%s %s（%s）\n", r.Code, r.Title, map[string]string{"recorded": "正在准备开始", "sent": "正在做", "ended": "做完了这一步", "not_sent": "没有发出去", "unclear": "结果不明", "stopped": "停下了"}[r.State])
		if r.Step != "" {
			fmt.Fprintf(&b, "**上一步**：%s\n", r.Step)
		}
	}
	var last []string
	for _, t := range v.Turns {
		if t.Role == "ai" {
			first, _, _ := strings.Cut(strings.TrimSpace(t.Text), "\n")
			last = append(last, "· "+clipRunes(strings.TrimLeft(first, "#* "), 80))
		}
	}
	if len(last) > 3 {
		last = last[len(last)-3:]
	}
	switch {
	case len(last) > 0:
		b.WriteString("**最近几轮**\n" + strings.Join(last, "\n") + "\n")
	case v.Unread != "":
		b.WriteString(v.Unread + "\n")
	default:
		b.WriteString("它还没有开始过，派活后这里会有它的会话。\n")
	}
	b.WriteString("长按这张卡片回复，就是插一句话给它；「暂停」「取消」这些照常本地办。")
	return title, b.String(), v.Running, nil
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
