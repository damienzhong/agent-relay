package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/gitrepo"
	"agentrelay/internal/task"
	"agentrelay/internal/team"
)

// Collaboration tasks (AI 团队 → 协作任务). Everything here is local: files
// in the team's handoff folder, SQLite, and read-only git calls. No AI is
// started here and no model is chosen: a task in 自动开始 is dispatched by
// the team runner (internal/teamrun), woken after the actions below.

const teamWorkAPI = "/api/console/teams/work"

// TeamRunner is the team runner as the console uses it.
type TeamRunner interface {
	Wake()
	Stop(task int64) bool
	Running(task int64) bool
}

// SetTeamRunner connects the team runner (built after the service).
func (s *Service) SetTeamRunner(r TeamRunner) {
	s.mu.Lock()
	s.teamRunner = r
	s.mu.Unlock()
}

// WakeTeam tells the team runner to look for work (a decision on the
// phone may have made a step ready).
func (s *Service) WakeTeam() {
	if r := s.runner(); r != nil {
		r.Wake()
	}
}

func (s *Service) runner() TeamRunner {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.teamRunner
}

// TeamEnv is a team's task environment, for the team runner.
func (s *Service) TeamEnv(ctx context.Context, id int64) (team.Env, error) {
	t, err := s.teamRow(ctx, id)
	if err != nil {
		return team.Env{}, err
	}
	return s.workEnv(t), nil
}

// KiroSession finds Kiro session id of project for the team runner before
// it continues one: the folder the session was opened on (the project, or
// a folder that contains it), false when there is no such session.
func (s *Service) KiroSession(project, id string) (string, bool) {
	a, err := s.kiroSessions().TeamSession(s.sessionFolders(project), id)
	if err != nil {
		return "", false
	}
	return a.WorkspacePaths[0], true
}

// OwnFolder is where AgentRelay opens a member's new 专属会话 for
// project: the folder of the owner's latest Kiro IDE window when that
// window is a folder containing the project (Kiro IDE lists only the
// sessions of the window's own folder, ~/.kiro/session-index/<its hash>),
// and the same folders a bound session may be opened on
// (team.SessionFolders: not the home, a system or data folder); else the
// project itself.
func (s *Service) OwnFolder(project string) string {
	ok := map[string]bool{}
	for _, f := range s.sessionFolders(project) {
		ok[f] = true
	}
	var best string
	var at time.Time
	dir := filepath.Join(s.cfg.Home, "Library", "Application Support", "Kiro", "User", "workspaceStorage")
	ideWorkspaces(dir, func(path, _ string, t time.Time) {
		if real, err := filepath.EvalSymlinks(path); err == nil && ok[real] && real != project && t.After(at) {
			best, at = real, t
		}
	})
	if best == "" {
		return project
	}
	// The project's own window, newer, wins: the owner works there.
	ideWorkspaces(dir, func(path, _ string, t time.Time) {
		if real, err := filepath.EvalSymlinks(path); err == nil && real == project && t.After(at) {
			best, at = project, t
		}
	})
	return best
}

type workRequest struct {
	Op     string       `json:"op"`
	Team   int64        `json:"team"`
	Module int64        `json:"module"`
	File   string       `json:"file"`
	Intake *team.Intake `json:"intake"`
	Action *team.Action `json:"action"`
	// 验证已有成果: the branch to list, the commit to show, the commit
	// picked with its goal.
	Branch string             `json:"branch"`
	Commit string             `json:"commit"`
	Pick   *team.CommitIntake `json:"pick"`
	// 交给 AI 团队: the need, and a decision on a design version.
	Need   *team.NeedIntake `json:"need"`
	Decide *team.Decide     `json:"decide"`
	// 成品预览与体验送测 (P2.3.3): a mark on a product version's picture,
	// and the owner's decision on a product version.
	Mark *team.MarkIn `json:"mark"`
	// P2.3.4: the owner's choice on a 需要决定 problem, and 交给研发处理,
	// 安排补验 or 重新核对 on the test loop.
	Choose *team.Choose  `json:"choose"`
	Loop   *team.LoopAct `json:"loop"`
	// P3: the team's release program, a release plan, an approval and an
	// action on a release (the console is the owner's).
	ReleaseConfig *releaseConfigIn `json:"release_config"`
	ReleasePlan   *team.PlanIn     `json:"release_plan"`
	ReleaseOK     *team.Approve    `json:"release_ok"`
	ReleaseAct    *team.ReleaseAct `json:"release_act"`
	ReleaseItems  *team.ItemsIn    `json:"release_items"`
	// 查看新增改动: the commits and files from the assessed base to the
	// main branch's new HEAD (read-only, local git).
	ReleaseChanges *team.Moved  `json:"release_changes"`
	Product        *team.Decide `json:"product"`
}

type workCheck struct {
	Label string `json:"label"`
	OK    bool   `json:"ok"`
	Text  string `json:"text"`
}

type workPreview struct {
	File      string        `json:"file"`
	SHA       string        `json:"sha256"`
	Size      int           `json:"size"`
	Note      team.Note     `json:"note"`
	Local     bool          `json:"local"`
	Members   []team.Member `json:"members"`
	Duplicate *team.Work    `json:"duplicate,omitempty"`
	// Cancelled is the latest cancelled task of this acceptance (0 none):
	// creating again makes a new task that names it.
	Cancelled  int64       `json:"cancelled"`
	Checks     []workCheck `json:"checks"`
	Handoff    string      `json:"handoff"`
	VersionTip string      `json:"version_tip"`
}

func (s *Server) teamWork(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var out any
	var err error
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		tid, _ := strconv.ParseInt(q.Get("team"), 10, 64)
		if q.Has("task") {
			id, _ := strconv.ParseInt(q.Get("task"), 10, 64)
			out, err = s.svc.workDetail(ctx, tid, id)
		} else {
			out, err = s.svc.workList(ctx, tid)
		}
	case http.MethodPost:
		var req workRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, team.MaxInput+(64<<10)))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "请检查填写的内容和长度。"})
			return
		}
		out, err = s.svc.workPost(ctx, req)
	}
	s.teamAnswer(w, out, err)
}

// teamAnswer writes a result, a refusal the owner can act on, or a short
// message with the cause in the log.
func (s *Server) teamAnswer(w http.ResponseWriter, out any, err error) {
	if err == nil {
		writeJSON(w, 200, out)
		return
	}
	var bad team.Invalid
	if errors.As(err, &bad) {
		code := 400
		if bad == team.Conflict {
			code = 409
		}
		writeJSON(w, code, map[string]string{"error": string(bad)})
		return
	}
	var file team.ErrFile
	if errors.As(err, &file) {
		writeJSON(w, 400, map[string]string{"error": string(file)})
		return
	}
	s.svc.logf("teams: %v", err)
	writeJSON(w, 500, map[string]string{"error": "无法完成操作，请检查目录和本机存储后重试。"})
}

type teamRow struct {
	ID               int64
	Project, Handoff string
}

func (s *Service) teamRow(ctx context.Context, id int64) (teamRow, error) {
	t := teamRow{ID: id}
	err := s.db.QueryRowContext(ctx, "SELECT project,handoff FROM ai_team WHERE id=?", id).Scan(&t.Project, &t.Handoff)
	if errors.Is(err, sql.ErrNoRows) {
		return t, team.Invalid("找不到这个团队，请刷新。")
	}
	return t, err
}

// places are what a handoff folder of a project keeps out of.
func (s *Service) places(project string) team.Places {
	home := s.cfg.Home
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	return team.Places{Home: home, Project: project, Data: s.cfg.DataDir}
}

func (s *Service) workEnv(t teamRow) team.Env {
	return team.Env{Handoff: t.Handoff, Places: s.places(t.Project), Now: s.now, Member: s.memberProblem, Export: s.exporter(t.Project), Head: s.head(t.Project), Heads: s.heads(t.Project),
		Isolation: s.isolation, Quota: s.cfg.Quota}
}

// isolation says why a member's tool cannot be trusted to keep a fix to
// its copy (P2.3.4): the executor's real run check (its guard stopping
// writes outside the folders allowed) has not passed. It reads the record
// only and never starts a CLI.
func (s *Service) isolation(ctx context.Context, m team.Member) string {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executor_profile WHERE executor=? AND login_state='passed'
 AND (plain_run_check='passed' OR git_run_check='passed'))`, m.Tool).Scan(&ok)
	if err != nil || !ok {
		return "这台 Mac 上 " + map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code"}[m.Tool] + " 的写目录隔离还没有经过真实运行检查"
	}
	return ""
}

// memberProblem is a member's live configuration check: a Kiro model
// missing from the account's current model list. An unknown list is not
// a refusal. It reads caches only and never starts a CLI.
func (s *Service) memberProblem(ctx context.Context, m team.Member) string {
	if m.Tool != Kiro || m.Model == "" {
		return ""
	}
	var profile int64
	_ = s.db.QueryRowContext(ctx, `SELECT e.id FROM executor_profile e JOIN setup_profile p ON p.executor_profile_id=e.id
  WHERE p.effective=1 AND e.executor='kiro' AND e.login_state='passed' ORDER BY p.binding_id LIMIT 1`).Scan(&profile)
	s.mu.Lock()
	models := s.models[strconv.FormatInt(profile, 10)]
	s.mu.Unlock()
	if len(models) > 0 && !slices.ContainsFunc(models, func(v Model) bool { return v.ID == m.Model }) {
		return "「" + m.Name + "」要用的模型「" + m.Model + "」不在当前 Kiro 模型列表里，请在成员配置里重选模型，或交活时换一个。"
	}
	return ""
}

// commit resolves a version in the project's own repository: a short
// commit becomes the full one when unique. found is false when the project
// is not a git repository or does not have it; the remote is never asked.
func (s *Service) commit(ctx context.Context, project, v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || len(v) < 7 || strings.Trim(v, "0123456789abcdef") != "" {
		return v, false
	}
	git, ok := s.findGit(ctx)
	if !ok {
		return v, false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := gitrepo.Repo{Dir: project, Git: git}.Output(ctx, "rev-parse", "--verify", "--quiet", v+"^{commit}")
	if err != nil || len(out) != 40 || !strings.HasPrefix(out, v) {
		return v, false
	}
	return out, true
}

// teamDigestAPI is the overview's AI teams: every team with its modules
// and its tasks still going, or ended today (GET).
const teamDigestAPI = "/api/console/teams/digest"

// TeamDigest is one team on the overview.
type TeamDigest struct {
	ID         int64       `json:"id"`
	Name       string      `json:"name"`
	Project    string      `json:"project"`
	IDEVisible bool        `json:"ide_visible"`
	Modules    []string    `json:"modules"`
	Works      []team.Work `json:"works"`
	// Events are the team's latest handoff records (交接记录), newest
	// first; Handoffs how many dispatches it made today.
	Events   []TeamEvent `json:"events"`
	Handoffs int         `json:"handoffs"`
	// Chats are the latest conversations in the team's project folder
	// (这个项目里的对话).
	Chats []ChatItem `json:"chats"`
}

// TeamEvent is a line of a team's 交接记录.
type TeamEvent struct {
	At    int64  `json:"at"`
	Work  int64  `json:"work"`
	Code  string `json:"code"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
}

// Bounds of the team page's side lists.
const (
	maxTeamEvents = 8
	maxTeamChats  = 5
)

// teamExtras reads a team's 交接记录, today's handoffs and the project's
// conversations.
func (s *Service) teamExtras(ctx context.Context, d *TeamDigest, day int64, convs []task.Conversation) error {
	rows, err := s.db.QueryContext(ctx, `SELECT e.at, e.task_id, t.title, e.kind, e.text FROM team_event e JOIN team_task t ON t.id = e.task_id
		WHERE t.team_id = ? ORDER BY e.id DESC LIMIT ?`, d.ID, maxTeamEvents)
	if err != nil {
		return err
	}
	for rows.Next() {
		var e TeamEvent
		if err := rows.Scan(&e.At, &e.Work, &e.Title, &e.Kind, &e.Text); err != nil {
			rows.Close()
			return err
		}
		e.Code = team.Code(e.Work)
		d.Events = append(d.Events, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_run r JOIN team_task t ON t.id = r.task_id WHERE t.team_id = ? AND r.created_at >= ?`,
		d.ID, day).Scan(&d.Handoffs); err != nil {
		return err
	}
	for _, c := range convs {
		if len(d.Chats) == maxTeamChats {
			break
		}
		if c.WorkspaceAt == d.Project {
			d.Chats = append(d.Chats, chatItem(c))
		}
	}
	return nil
}

// teamDigest reads the overview's teams. A task cancelled, or closed
// before today, is left out; the list reads what 协作任务 reads.
func (s *Service) teamDigest(ctx context.Context) ([]TeamDigest, error) {
	ts, err := team.List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	now := s.now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	convs, err := s.tasks.Conversations(ctx, 200)
	if err != nil {
		return nil, err
	}
	out := []TeamDigest{}
	for _, t := range ts {
		d := TeamDigest{ID: t.ID, Name: t.Name, Project: t.Project, IDEVisible: t.IDEVisible, Modules: []string{}, Works: []team.Work{},
			Events: []TeamEvent{}, Chats: []ChatItem{}}
		if err := s.teamExtras(ctx, &d, day, convs); err != nil {
			return nil, err
		}
		for _, m := range t.Modules {
			d.Modules = append(d.Modules, m.Name)
		}
		ws, err := s.workList(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		for _, w := range ws.([]team.Work) {
			if w.State == "cancelled" || w.State == "closed" && w.Updated < day {
				continue
			}
			d.Works = append(d.Works, w)
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *Service) workList(ctx context.Context, tid int64) (any, error) {
	t, err := s.teamRow(ctx, tid)
	if err != nil {
		return nil, err
	}
	handoff := t.Handoff
	if team.HandoffProblem(handoff, s.places(t.Project)) != "" {
		handoff = "" // as workDetail: nothing is read from a folder that no longer qualifies
	}
	return team.ListWork(ctx, s.db, tid, handoff)
}

func (s *Service) workDetail(ctx context.Context, tid, id int64) (any, error) {
	t, err := s.teamRow(ctx, tid)
	if err != nil {
		return nil, err
	}
	handoff := t.Handoff
	if team.HandoffProblem(handoff, s.places(t.Project)) != "" {
		handoff = "" // no paths into a folder that no longer qualifies
	}
	w, err := team.GetWork(ctx, s.db, tid, id, handoff)
	if err == nil && w.Run != nil && w.Run.Tool == Kiro && w.Run.Session != "" {
		if f, ok := s.KiroSession(t.Project, w.Run.Session); ok {
			w.Run.Folder = f
		}
	}
	return w, err
}

func (s *Service) qaMembers(ctx context.Context, tid, mid int64) ([]team.Member, error) {
	teams, err := team.List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := []team.Member{}
	for _, t := range teams {
		for _, m := range t.Modules {
			if t.ID == tid && m.ID == mid {
				for _, a := range m.Members {
					if a.Role == "qa" {
						out = append(out, a)
					}
				}
				return out, nil
			}
		}
	}
	return nil, team.Invalid("找不到这个模块，请刷新。")
}

func (s *Service) workPost(ctx context.Context, req workRequest) (any, error) {
	t, err := s.teamRow(ctx, req.Team)
	if err != nil {
		return nil, err
	}
	env := s.workEnv(t)
	switch req.Op {
	case "preview":
		return s.workPreview(ctx, t, env, req)
	case "commits":
		return s.commits(ctx, t, req.Branch)
	case "show":
		return s.showCommit(ctx, t, req.Commit)
	case "info":
		return s.intakeInfo(ctx, t, req.Module)
	case "pick":
		if req.Pick == nil {
			return nil, team.Invalid("请先选一个提交，写下想验收什么。")
		}
		return s.createCommit(ctx, t, env, req.Module, *req.Pick)
	case "create":
		if req.Intake == nil {
			return nil, team.Invalid("请先读取并核对送验单。")
		}
		in := *req.Intake
		in.TeamID, in.ModuleID = t.ID, req.Module
		if _, err := s.qaMembers(ctx, t.ID, req.Module); err != nil {
			return nil, err
		}
		if in.Version != "" {
			full, ok := s.commit(ctx, t.Project, in.Version)
			in.Version, in.Local = full, ok
		}
		id, existing, err := team.Create(ctx, s.db, env, in, func() (string, []byte, string, error) { return team.ReadFile(t.Handoff, in.File) })
		if err != nil {
			return nil, err
		}
		if r := s.runner(); r != nil && !existing {
			r.Wake()
		}
		return map[string]any{"id": id, "existing": existing}, nil
	case "need":
		if req.Need == nil {
			return nil, team.Invalid("请写一句想让团队完成什么。")
		}
		return s.createNeed(ctx, t, env, req.Module, *req.Need)
	case "decide":
		if req.Decide == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		return s.decideDesign(ctx, t, env, *req.Decide)
	case "choose":
		if req.Choose == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		c := *req.Choose
		c.Channel = "console"
		r, err := team.DecideIssue(ctx, s.db, env, t.ID, c)
		if err == nil && r.Done {
			s.WakeTeam()
		}
		return r, err
	case "release_config":
		if req.ReleaseConfig == nil {
			c, err := team.ReleaseConfigOf(ctx, s.db, t.ID)
			return map[string]any{"config": c}, err
		}
		c, err := team.SetReleaseConfig(ctx, s.db, env, t.ID, req.ReleaseConfig.Program, req.ReleaseConfig.Envs)
		return map[string]any{"config": c}, err
	case "release_changes":
		if req.ReleaseChanges == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		return s.releaseChanges(ctx, t, *req.ReleaseChanges)
	case "release_plan":
		if req.ReleasePlan == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		r, err := team.PlanRelease(ctx, s.db, env, t.ID, *req.ReleasePlan)
		if err == nil && r.Release != nil {
			s.WakeTeam() // its notice card
		}
		return r, err
	case "release_ok":
		if req.ReleaseOK == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		a := *req.ReleaseOK
		a.Owner, a.Channel = true, "console"
		r, err := team.ApproveRelease(ctx, s.db, env, t.ID, a)
		s.WakeTeam()
		return r, err
	case "release_items":
		if req.ReleaseItems == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		in := *req.ReleaseItems
		in.Owner = true
		r, err := team.SetReleaseItems(ctx, s.db, env, t.ID, in)
		if err == nil && r.Done {
			s.WakeTeam()
		}
		return r, err
	case "release_act":
		if req.ReleaseAct == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		a := *req.ReleaseAct
		a.Owner, a.Channel = true, "console"
		var r team.Decided
		var err error
		if a.Kind == "cancel" {
			r, err = team.CancelRelease(ctx, s.db, env, t.ID, a.Release, a.Request)
		} else {
			r, err = team.ActRelease(ctx, s.db, env, t.ID, a)
		}
		s.WakeTeam()
		return r, err
	case "loop":
		if req.Loop == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		a := *req.Loop
		a.Channel = "console"
		r, err := team.ActLoop(ctx, s.db, env, t.ID, a)
		if err == nil && r.Done {
			s.WakeTeam()
		}
		return r, err
	case "mark":
		if req.Mark == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		id, err := team.SaveMark(ctx, s.db, env, t.ID, *req.Mark)
		if err != nil {
			return nil, err
		}
		return map[string]int64{"id": id}, nil
	case "product":
		if req.Product == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		d := *req.Product
		d.Channel = "console"
		r, err := team.DecideProduct(ctx, s.db, env, t.ID, d)
		if err != nil {
			return nil, err
		}
		if r.Done {
			s.WakeTeam()
		}
		return r, nil
	case "act":
		if req.Action == nil {
			return nil, team.Invalid("无法识别这项操作。")
		}
		if err := team.Act(ctx, s.db, env, t.ID, *req.Action); err != nil {
			return nil, err
		}
		s.afterAct(ctx, env, t.ID, req.Action.Task, req.Action.Kind)
		return map[string]int64{"id": req.Action.Task}, nil
	}
	return nil, team.Invalid("无法识别这项操作。")
}

// afterAct tells the team runner: an action that may make the task start
// wakes it; 停止 and 取消 interrupt a dispatch. A dispatch the database
// still holds but no process here runs (lost) is recorded as 待核对.
func (s *Service) afterAct(ctx context.Context, env team.Env, tid, task int64, kind string) {
	r := s.runner()
	switch kind {
	case "confirm", "recheck", "resume", "dispatch", "retry":
		if r != nil {
			r.Wake()
		}
	case "stop", "cancel":
		if r != nil && r.Stop(task) {
			return
		}
		w, err := team.GetWork(ctx, s.db, tid, task, "")
		if err != nil {
			return
		}
		if w.Run != nil && (w.Run.State == "recorded" || w.Run.State == "sent") {
			if _, err := team.End(ctx, s.db, env, w.Run.ID, team.Ending{Kind: "unclear", Code: "lost", Reason: "AgentRelay 里已经没有这次执行的进程"}); err != nil {
				s.logf("teams: lost run %d: %v", w.Run.ID, err)
			}
		}
	}
}

// workPreview reads the chosen note (only that file, never the folder)
// and lists what the owner must confirm. It writes nothing.
func (s *Service) workPreview(ctx context.Context, t teamRow, env team.Env, req workRequest) (any, error) {
	if err := env.Folder(); err != nil {
		return nil, err
	}
	members, err := s.qaMembers(ctx, t.ID, req.Module)
	if err != nil {
		return nil, err
	}
	rel, b, sum, err := team.ReadFile(t.Handoff, req.File)
	if err != nil {
		return nil, err
	}
	p := workPreview{File: rel, SHA: sum, Size: len(b), Note: team.ParseNote(string(b)), Members: members, Handoff: t.Handoff}
	if p.Note.Version != "" {
		full, ok := s.commit(ctx, t.Project, p.Note.Version)
		switch {
		case ok && full != p.Note.Version:
			p.Note.Version, p.VersionTip = full, "已从项目的本地仓库补全完整提交号，远端版本待核对。"
			p.Note.Missing = slices.DeleteFunc(p.Note.Missing, func(v string) bool { return v == "送验版本" })
		case ok:
			p.VersionTip = "本地仓库已找到这个提交，远端版本待核对。"
		case len(p.Note.Version) != 40 && len(p.Note.Version) != 64:
			p.VersionTip = "送验单里只有短提交号，本地仓库也找不到完整的。请补全 40 位提交号，或留空改用送验单内容摘要。"
		default:
			p.VersionTip = "版本待核对：本地仓库里没有找到这个提交。"
		}
		p.Local = ok
	} else {
		p.VersionTip = "送验单没有写提交号。可以手动填写，或留空改用送验单内容摘要作为版本。"
	}
	p.Checks = append(p.Checks, workCheck{"交接目录", true, "项目外的专用目录"},
		workCheck{"送验单", true, "只读读取，原文件保持原状"})
	if len(members) == 0 {
		p.Checks = append(p.Checks, workCheck{"独立验收成员", false, "这个模块还没有独立验收成员"})
	} else {
		p.Checks = append(p.Checks, workCheck{"独立验收成员", true, strconv.Itoa(len(members)) + " 位可选"})
	}
	if p.Note.Source != "" && p.Note.Round > 0 && p.Note.Basis != "" {
		v := p.Note.Version
		if v == "" || (len(v) != 40 && len(v) != 64) {
			v = "sha256:" + sum
		}
		key := team.Dedupe(t.ID, req.Module, p.Note.Source, v, p.Note.Basis, p.Note.Round)
		var id, cancelled int64
		if err := s.db.QueryRowContext(ctx, "SELECT id FROM team_task WHERE dedupe=? AND state<>'cancelled'", key).Scan(&id); err == nil {
			if d, err := team.GetWork(ctx, s.db, t.ID, id, ""); err == nil {
				d.Events, d.Artifacts = []team.Event{}, []team.Artifact{}
				p.Duplicate = d
			}
		}
		_ = s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM team_task WHERE dedupe=? AND state='cancelled'", key).Scan(&cancelled)
		p.Cancelled = cancelled
	}
	if p.Duplicate != nil {
		p.Checks = append(p.Checks, workCheck{"重复送验", false, "这个版本已送验过：" + p.Duplicate.Code})
	} else if p.Cancelled != 0 {
		p.Checks = append(p.Checks, workCheck{"重复送验", true, "之前的 " + team.Code(p.Cancelled) + " 已取消，确认后新建任务"})
	} else {
		p.Checks = append(p.Checks, workCheck{"重复送验", true, "未发现"})
	}
	return p, nil
}

// releaseConfigIn is the release program the owner types in 团队设置.
type releaseConfigIn struct {
	Program string            `json:"program"`
	Envs    []team.ReleaseEnv `json:"envs"`
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// releaseChanges lists what the main branch gained after the assessed
// base: the commits from..to and the files they change, from the local
// git, read-only. A commit not in the local repository is said so.
func (s *Service) releaseChanges(ctx context.Context, t teamRow, m team.Moved) (any, error) {
	if !fullCommit.MatchString(m.From) || !fullCommit.MatchString(m.To) {
		return nil, team.Invalid("提交编号无效，请刷新。")
	}
	out := map[string]any{"from": m.From, "to": m.To, "commits": []string{}, "files": []string{}}
	r, ok := s.repo(ctx, t.Project)
	if !ok {
		out["problem"] = "这个项目不是 git 仓库（或这台 Mac 没有 git），读不到新增的改动。"
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, c := range []string{m.From, m.To} {
		if _, err := r.Output(ctx, "cat-file", "-e", c+"^{commit}"); err != nil {
			out["problem"] = "本机仓库里还没有提交 " + c[:7] + "，先在项目里拉取主分支，再回来查看新增改动。"
			return out, nil
		}
	}
	lines := func(args ...string) []string {
		b, err := r.Output(ctx, args...)
		if err != nil {
			return nil
		}
		var l []string
		for _, x := range strings.Split(strings.TrimSpace(b), "\n") {
			if x = strings.TrimSpace(x); x != "" && len(l) < 200 {
				l = append(l, strings.ToValidUTF8(x, ""))
			}
		}
		return l
	}
	if c := lines("log", "--no-color", "--format=%h %s", "-n", "50", m.From+".."+m.To); c != nil {
		out["commits"] = c
	}
	if f := lines("diff", "--no-color", "--name-status", m.From, m.To, "--"); f != nil {
		out["files"] = f
	}
	return out, nil
}
