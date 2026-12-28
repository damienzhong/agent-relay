package setup

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/team"
)

// teamButlerAPI is the team's butler (v26 16a): GET ?team= is its model,
// its latest recommendations and its week; POST op ask (a sentence to
// recommend for: one read-only turn of the model, in the background),
// decide (就这么办, 我来配, 先不办) and set (its tool and model).
const teamButlerAPI = "/api/console/teams/butler"

// ButlerView is the page's answer.
type ButlerView struct {
	Tool   string `json:"tool"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Auto: it follows the best model on this Mac (默认用最好的).
	Auto bool `json:"auto"`
	// Label names the model in full (Claude Opus 5.5), Short on the tag.
	Label string          `json:"label"`
	Short string          `json:"short"`
	Recs  []team.Rec      `json:"recs"`
	Week  team.ButlerWeek `json:"week"`
	// Tools are the tools connected on this Mac.
	Tools []string `json:"tools"`
	// Now is this Mac's time (ms), for the seconds a recommendation thinks.
	Now int64 `json:"now"`
	// Notes are what the butler did and asked in the last 18 hours (and
	// the asks still open), with the owner's questions and its answers.
	Notes []team.BNote `json:"notes"`
	// Talk is the conversation of the task asked for (?task=): what was
	// asked on its page and recommended from it.
	Talk *team.Talk `json:"talk,omitempty"`
}

// butlerRunner is the team runner's recommendation and answer turns.
type butlerRunner interface {
	Recommend(id int64) bool
	Answer(id int64) bool
}

// connectedTools are the tools that passed the login check, best first.
func (s *Service) connectedTools(ctx context.Context) []string {
	out := []string{}
	for _, t := range []string{Claude, Kiro, Codex} {
		var on bool
		if s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executor_profile WHERE executor=? AND login_state='passed')`, t).Scan(&on) == nil && on {
			out = append(out, t)
		}
	}
	return out
}

var verRE = regexp.MustCompile(`\d+`)

// newer says whether model id a has a higher version than b.
func newer(a, b string) bool {
	x, y := verRE.FindAllString(a, -1), verRE.FindAllString(b, -1)
	for i := 0; i < len(x) && i < len(y); i++ {
		p, _ := strconv.Atoi(x[i])
		q, _ := strconv.Atoi(y[i])
		if p != q && p < 1000 && q < 1000 { // a date is not a version
			return p > q
		}
	}
	return len(x) > len(y)
}

// kiroModels are the Kiro models known here: the account's list when it
// was read, and the ones members already use.
func (s *Service) kiroModels(ctx context.Context) []string {
	seen := map[string]bool{}
	var out []string
	s.mu.Lock()
	for _, l := range s.models {
		for _, m := range l {
			if !seen[m.ID] {
				seen[m.ID] = true
				out = append(out, m.ID)
			}
		}
	}
	s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT model FROM team_member WHERE tool='kiro' AND model<>''")
	if err == nil {
		for rows.Next() {
			var m string
			if rows.Scan(&m) == nil && !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
		rows.Close()
	}
	sort.Strings(out)
	return out
}

// ButlerModels are the models this Mac has, by tool, from the lists
// already read (Kiro's account list and the members' own, Claude Code's
// and Codex's last lists): what the butler picks each member's model from.
// It never starts a CLI.
func (s *Service) ButlerModels(ctx context.Context) map[string][]string {
	out := map[string][]string{Kiro: s.kiroModels(ctx)}
	s.mu.Lock()
	for _, t := range []string{Claude, Codex} {
		for _, m := range s.tools[t].list {
			if m.ID != "" {
				out[t] = append(out[t], m.ID)
			}
		}
	}
	s.mu.Unlock()
	return out
}

// bestButler is the best model on this Mac: Claude Code's Opus, else
// Kiro's newest Opus (its default when none is known), else Codex
// thinking deep.
func (s *Service) bestButler(ctx context.Context, tools []string) team.Butler {
	for _, t := range tools {
		switch t {
		case Claude:
			return team.Butler{Tool: Claude, Model: "opus"}
		case Kiro:
			best := ""
			for _, m := range s.kiroModels(ctx) {
				if strings.Contains(strings.ToLower(m), "opus") && (best == "" || newer(m, best)) {
					best = m
				}
			}
			return team.Butler{Tool: Kiro, Model: best}
		case Codex:
			return team.Butler{Tool: Codex, Effort: "high"}
		}
	}
	return team.Butler{}
}

// butlerLabel names b's model: in full and on the tag.
func butlerLabel(b team.Butler) (string, string) {
	m := strings.ToLower(b.Model)
	for _, k := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(m, k) {
			name := "Claude " + strings.ToUpper(k[:1]) + k[1:]
			if v := verRE.FindAllString(b.Model, -1); len(v) > 0 && len(v[0]) < 4 {
				name += " " + strings.Join(filterVer(v), ".")
			}
			return name, strings.ToUpper(k[:1]) + k[1:]
		}
	}
	if b.Model != "" {
		return b.Model, b.Model
	}
	if b.Tool == "" {
		return "还没有连好的工具", "未连接"
	}
	return displayName(b.Tool) + " 默认模型", displayName(b.Tool)
}

func filterVer(v []string) []string {
	var out []string
	for _, x := range v {
		if len(x) >= 4 {
			break
		}
		out = append(out, x)
	}
	return out
}

// butlerOf is team's butler as it runs now.
func (s *Service) butlerOf(ctx context.Context, teamID int64) (team.Butler, bool, []string, error) {
	b, err := team.ButlerOf(ctx, s.db, teamID)
	if err != nil {
		return b, false, nil, err
	}
	tools := s.connectedTools(ctx)
	if b.Tool != "" {
		return b, false, tools, nil
	}
	best := s.bestButler(ctx, tools)
	best.Team = teamID
	return best, true, tools, nil
}

func (s *Service) butlerView(ctx context.Context, teamID int64) (ButlerView, error) {
	if err := team.StaleRecs(ctx, s.db, teamID, s.now()); err != nil {
		return ButlerView{}, err
	}
	if err := team.StaleQAs(ctx, s.db, teamID, s.now()); err != nil {
		return ButlerView{}, err
	}
	b, auto, tools, err := s.butlerOf(ctx, teamID)
	if err != nil {
		return ButlerView{}, err
	}
	v := ButlerView{Tool: b.Tool, Model: b.Model, Effort: b.Effort, Auto: auto, Tools: tools, Now: s.now().UnixMilli()}
	v.Label, v.Short = butlerLabel(b)
	if v.Recs, err = team.Recs(ctx, s.db, teamID, 6); err != nil {
		return v, err
	}
	if v.Week, err = team.Week(ctx, s.db, teamID, s.now().Add(-7*24*time.Hour)); err != nil {
		return v, err
	}
	v.Notes, err = team.Notes(ctx, s.db, teamID, s.now().Add(-18*time.Hour))
	return v, err
}

type butlerPost struct {
	Op      string `json:"op"`
	Team    int64  `json:"team"`
	Goal    string `json:"goal"`
	Request string `json:"request"`
	Rec     int64  `json:"rec"`
	State   string `json:"state"`
	Flow    string `json:"flow"`
	Task    int64  `json:"task"`
	Tool    string `json:"tool"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Note    int64  `json:"note"`
	Choice  int    `json:"choice"`
	// About is the task the sentence is said about (its page, v28 18a).
	About int64 `json:"about"`
	// Forget: for op forget, true to stop looking at rec, false to look again.
	Forget bool `json:"forget"`
}

// SayAnswer is what the butler made of a sentence: a question answered
// (Note) or work recommended (Rec).
type SayAnswer struct {
	Kind string      `json:"kind"` // qa, rec, fb
	Note *team.BNote `json:"note,omitempty"`
	Rec  *team.Rec   `json:"rec,omitempty"`
	// Text: what was done (fb: the sentence went to the member as feedback).
	Text string `json:"text,omitempty"`
}

// butlerSay is a sentence to the butler: a question is answered (from the
// records, else by the model), anything else is work to recommend for.
// asQ forces one way (the quick asks are questions; 当成要做的事 is work).
func (s *Service) butlerSay(ctx context.Context, in butlerPost, source string, asQ *bool) (SayAnswer, error) {
	q := team.IsQuestion(in.Goal)
	if asQ != nil {
		q = *asQ
	}
	if !q {
		r, err := s.butlerAsk(ctx, in)
		if err == nil && in.About > 0 && r.From == 0 {
			if err = team.RecFromTask(ctx, s.db, r.ID, in.About); err == nil {
				r.From = in.About
			}
		}
		if err == nil && source == "phone" && r.Source != "phone" {
			if err = team.RecFromPhone(ctx, s.db, r.ID); err == nil {
				r.Source = "phone"
				if r.State == "ready" { // decided at once (no runner): post it now
					r, err = team.RecByID(ctx, s.db, r.ID)
				}
			}
		}
		return SayAnswer{Kind: "rec", Rec: &r}, err
	}
	b, _, _, err := s.butlerOf(ctx, in.Team)
	if err != nil {
		return SayAnswer{}, err
	}
	env, err := s.TeamEnv(ctx, in.Team)
	if err != nil {
		return SayAnswer{}, err
	}
	n, existing, err := team.AskQuestion(ctx, s.db, env, in.Team, in.Goal, in.Request, source, b, s.now())
	if err == nil && !existing && in.About > 0 {
		if err = team.NoteForTask(ctx, s.db, n.ID, in.About); err == nil {
			n.Task = in.About
		}
	}
	if err != nil || existing || n.State != "thinking" {
		return SayAnswer{Kind: "qa", Note: &n}, err
	}
	run, _ := s.runner().(butlerRunner)
	if run == nil || !run.Answer(n.ID) {
		n, err = team.EndQA(ctx, s.db, n.ID, team.Ended{Error: "AgentRelay 的派活还没准备好"}, "", s.now())
	}
	return SayAnswer{Kind: "qa", Note: &n}, err
}

func (s *Service) butlerAsk(ctx context.Context, in butlerPost) (team.Rec, error) {
	b, _, _, err := s.butlerOf(ctx, in.Team)
	if err != nil {
		return team.Rec{}, err
	}
	r, existing, err := team.AskButler(ctx, s.db, in.Team, in.Goal, in.Request, b, s.now())
	if err != nil || existing {
		return r, err
	}
	run, _ := s.runner().(butlerRunner)
	if run == nil || !run.Recommend(r.ID) {
		return team.EndRec(ctx, s.db, r.ID, team.Ended{Error: "AgentRelay 的派活还没准备好"}, "", s.now())
	}
	return r, nil
}

func (s *Server) teamButler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		id, _ := strconv.ParseInt(r.URL.Query().Get("team"), 10, 64)
		if id <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		v, err := s.svc.butlerView(ctx, id)
		if task, _ := strconv.ParseInt(r.URL.Query().Get("task"), 10, 64); err == nil && task > 0 {
			var talk team.Talk
			if talk, err = team.TalkOf(ctx, s.svc.db, id, task); err == nil {
				v.Talk = &talk
			}
		}
		s.teamAnswer(w, v, err)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	var in butlerPost
	if err := readJSON(w, r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
		return
	}
	switch in.Op {
	case "ask":
		v, err := s.svc.butlerAsk(ctx, in)
		s.teamAnswer(w, v, err)
	case "tsay":
		// 任务详情页里补的一句 (v28 18a): a question goes to the butler about
		// the task; anything else is feedback on a version waiting for the
		// owner (改了代码、设计稿), else the butler recommends what to do next.
		v, err := s.svc.taskSay(ctx, in)
		s.teamAnswer(w, v, err)
	case "say", "q", "work":
		var asQ *bool
		if in.Op != "say" {
			v := in.Op == "q"
			asQ = &v
		}
		v, err := s.svc.butlerSay(ctx, in, "console", asQ)
		s.teamAnswer(w, v, err)
	case "choose":
		note, err := team.NoteByID(ctx, s.svc.db, in.Note)
		if err != nil {
			s.teamAnswer(w, nil, err)
			return
		}
		env, err := s.svc.TeamEnv(ctx, note.Team)
		if err != nil {
			s.teamAnswer(w, nil, err)
			return
		}
		n, text, err := team.ChooseNote(ctx, s.svc.db, env, in.Note, in.Choice, in.Request, s.svc.now())
		if err == nil {
			s.svc.WakeTeam()
			if note.State == "open" {
				text += s.svc.readNext(ctx, env, note, in.Choice, "console")
			}
		}
		s.teamAnswer(w, map[string]any{"note": n, "text": text}, err)
	case "decide":
		v, err := team.DecideRec(ctx, s.svc.db, in.Rec, in.State, in.Flow, in.Task, s.svc.now())
		s.teamAnswer(w, v, err)
	case "forget":
		v, err := team.ForgetRec(ctx, s.svc.db, in.Rec, in.Forget)
		s.teamAnswer(w, v, err)
	case "forgetprefs":
		err := team.ForgetPrefs(ctx, s.svc.db, in.Team)
		s.teamAnswer(w, map[string]bool{"ok": err == nil}, err)
	case "set":
		err := team.SetButler(ctx, s.svc.db, team.Butler{Team: in.Team, Tool: in.Tool, Model: in.Model, Effort: in.Effort}, s.svc.now())
		if err != nil {
			s.teamAnswer(w, nil, err)
			return
		}
		v, err := s.svc.butlerView(ctx, in.Team)
		s.teamAnswer(w, v, err)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
	}
}

func ptr[T any](v T) *T { return &v }

// readNext is what follows a way chosen on a read-only answer's ask: the
// butler recommends who does it (a recommendation from the phone posts its
// card when it is ready). It says so in a sentence ("" when nothing
// follows).
func (s *Service) readNext(ctx context.Context, env team.Env, n team.BNote, choice int, source string) string {
	goal := team.ReadGoal(ctx, s.db, env, n, choice)
	if goal == "" {
		return ""
	}
	if _, err := s.butlerSay(ctx, butlerPost{Team: n.Team, Goal: goal, Request: "readgo-" + strconv.FormatInt(n.ID, 10), About: n.Task}, source, ptr(false)); err != nil {
		s.logf("butler read next %d: %v", n.ID, err)
		return "\n管家没能接着推荐，回到电脑在工作台跟它说一句。"
	}
	if source == "phone" {
		return "\n想好了谁来做，我发卡片给你。"
	}
	return "管家接着推荐谁来做。"
}

// taskSay is a sentence said on task in.About's page (v28 18a).
func (s *Service) taskSay(ctx context.Context, in butlerPost) (SayAnswer, error) {
	in.Goal = strings.TrimSpace(in.Goal)
	if in.Goal == "" {
		return SayAnswer{}, team.Invalid("先写一句。")
	}
	env, err := s.TeamEnv(ctx, in.Team)
	if err != nil {
		return SayAnswer{}, err
	}
	w, err := team.GetWork(ctx, s.db, in.Team, in.About, env.Handoff)
	if err != nil {
		return SayAnswer{}, err
	}
	if !team.IsQuestion(in.Goal) && w.State == "pending" && w.Step != nil && w.Step.State == "reported" {
		switch w.Delivered {
		case "code":
			if n := len(w.Products); n > 0 {
				d, err := team.DecideProduct(ctx, s.db, env, in.Team, team.Decide{Task: w.ID, Step: w.Products[n-1].Step, Kind: "revise", Text: in.Goal, Request: in.Request, Channel: "console"})
				if err == nil && d.Done {
					s.WakeTeam()
				}
				return SayAnswer{Kind: "fb", Text: d.Text}, err
			}
		case "design":
			if n := len(w.Designs); n > 0 && w.Designs[n-1].Kind != "question" {
				d, err := team.DecideDesign(ctx, s.db, env, in.Team, team.Decide{Task: w.ID, Step: w.Designs[n-1].Step, Kind: "revise", Text: in.Goal, Request: in.Request, Channel: "console"})
				if err == nil && d.Done {
					s.WakeTeam()
				}
				return SayAnswer{Kind: "fb", Text: d.Text}, err
			}
		}
	}
	if !team.IsQuestion(in.Goal) {
		// Work about this task: said with what it is about.
		in.Goal = team.TaskGoal(w, in.Goal)
	}
	return s.butlerSay(ctx, in, "console", nil)
}
