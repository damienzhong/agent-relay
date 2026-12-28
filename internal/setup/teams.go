package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/team"
)

type candidate struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Updated int64  `json:"updated"`
	Block   string `json:"block"`
	Owner   int64  `json:"owner"`
	// Parent is the name of the folder that contains the project when the
	// session was opened there (the IDE window is a bigger folder), ""
	// when it was opened on the project itself.
	Parent string `json:"parent,omitempty"`
	// IDE: the Kiro IDE holds the session but it is idle; a dispatch takes
	// it over from the IDE.
	IDE bool `json:"ide,omitempty"`
}

func (s *Server) teams(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var out any
	var err error
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Has("sessions") {
			out, err = s.svc.teamSessions(ctx, r.URL.Query().Get("sessions"))
		} else if r.URL.Query().Has("stats") {
			var id int64
			if id, err = strconv.ParseInt(r.URL.Query().Get("stats"), 10, 64); err != nil {
				err = team.Invalid("请刷新后重试。")
			} else {
				out, err = team.StatsOf(ctx, s.svc.db, id, s.svc.now())
			}
		} else if r.URL.Query().Has("handoff_for") {
			out, err = s.svc.handoffFor(ctx, r.URL.Query().Get("handoff_for"))
		} else {
			var ts []team.Team
			ts, err = team.List(ctx, s.svc.db)
			for i := range ts {
				if ts[i].Handoff != "" {
					// A folder configured before the stricter rule stays
					// saved; reads and writes pause until it is chosen again.
					ts[i].HandoffProblem = team.HandoffProblem(ts[i].Handoff, s.svc.places(ts[i].Project))
				}
				s.svc.memberToday(ctx, &ts[i])
				if l := ts[i].Long; l != nil {
					if at, kind := l.NextCheck(time.Now()); kind != "" {
						l.Next, l.NextKind = at.UnixMilli(), kind
					}
				}
			}
			out = ts
		}
	case http.MethodPost:
		var c team.Change
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "请检查配置字段和输入长度。"})
			return
		}
		var id int64
		id, err = s.svc.changeTeam(ctx, c)
		out = map[string]int64{"id": id}
	}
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
	s.svc.logf("teams: %v", err)
	writeJSON(w, 500, map[string]string{"error": "无法完成操作，请检查目录和本机存储后重试。"})
}

type teamReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Only a live folder admitted through the existing workspace flow is a
// project. Recording a handoff location does not grant any filesystem rights.
func teamProject(ctx context.Context, q teamReader, path, tool string) error {
	if !filepath.IsAbs(path) {
		return team.Invalid("请从已配置的项目目录中选择。")
	}
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_root r JOIN workspace w ON r.workspace_id=w.id
 WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND r.real_path=? AND (?='' OR w.executor=?))`, path, tool, tool).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return team.Invalid("请先在「连接」中为所选工具添加这个项目目录。")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || path != real {
		return team.Invalid("项目目录已移动，请在「连接」里重新核对。")
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return team.Invalid("找不到项目目录，请检查后重试。")
	}
	return nil
}

// addTeamProject adds path, a folder inside a folder already added and not
// added itself, as a project for each AI helper whose workspace holds
// that folder: the same checks and records as adding it in 「连接」. A
// folder already added is left as it is. It returns the real path.
func (s *Service) addTeamProject(ctx context.Context, path string) (string, error) {
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(s.cfg.Home, path[2:])
	}
	if !filepath.IsAbs(path) {
		return "", team.Invalid("项目目录请填写完整路径。")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", team.Invalid("找不到这个文件夹，请检查路径。")
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", team.Invalid("项目目录要是一个文件夹。")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT w.executor, r.real_path FROM workspace_root r JOIN workspace w ON r.workspace_id=w.id
 WHERE w.removed_at IS NULL AND r.removed_at IS NULL`)
	if err != nil {
		return "", err
	}
	added := map[string]bool{} // executors that have it already
	var execs []string
	for rows.Next() {
		var exec, root string
		if err := rows.Scan(&exec, &root); err != nil {
			rows.Close()
			return "", err
		}
		switch rel, err := filepath.Rel(root, real); {
		case err != nil:
		case rel == ".":
			added[exec] = true
		case filepath.IsLocal(rel):
			if slices.Contains(strings.Split(rel, string(filepath.Separator)), ".git") {
				continue
			}
			if !slices.Contains(execs, exec) {
				execs = append(execs, exec)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(execs) == 0 && len(added) == 0 {
		// A folder the owner chose in the folder panel is added for every
		// AI helper that has a workspace, as 「连接」 would add it.
		if !s.wasPicked(real) {
			return "", team.Invalid("只能选已添加的文件夹，或它里面的子文件夹。别的位置请点「选择文件夹…」在窗口里选，或先在「连接」里添加。")
		}
		if execs, err = s.helpers(ctx); err != nil {
			return "", err
		}
		if len(execs) == 0 {
			return "", team.Invalid("还没有连好任何 AI 助手。请先在「连接」里接一个，再建团队。")
		}
	}
	for _, exec := range execs {
		if added[exec] {
			continue
		}
		f, err := s.AnalyseFolder(ctx, real, exec, 0)
		if err != nil {
			return "", team.Invalid("没能检查这个文件夹：" + err.Error())
		}
		if bad := f.Result.Failure(); bad != nil {
			return "", team.Invalid("这个文件夹没通过检查，请在「连接」里添加它看具体原因。")
		}
		name := f.Name
		for i := 2; f.Taken && i < 100; i++ {
			name = fmt.Sprintf("%s-%d", f.Name, i)
			if f.Taken, err = nameTaken(ctx, s.db, exec, name, 0); err != nil {
				return "", err
			}
		}
		if _, err := s.AddFolder(ctx, f, name, ""); err != nil {
			var we ErrWorkspace
			if errors.As(err, &we) {
				return "", team.Invalid("没能把它添加为项目：" + we.Reason + "。请在「连接」里添加它。")
			}
			return "", err
		}
	}
	return real, nil
}

// teamHandoff checks a handoff folder when it is configured; the same rule
// runs again before every read or write (team.Env.Folder).
func (s *Service) teamHandoff(ctx context.Context, c team.Change) (string, error) {
	h := strings.TrimSpace(c.Handoff)
	if h == "" {
		return "", nil
	}
	if strings.HasPrefix(h, "~/") {
		h = filepath.Join(s.cfg.Home, h[2:])
	}
	if !filepath.IsAbs(h) {
		return "", team.Invalid("交接目录请填写完整路径，或留空。")
	}
	real, err := filepath.EvalSymlinks(h)
	if err != nil {
		return "", team.Invalid("找不到交接目录，请填写已有文件夹的路径，或留空。")
	}
	// The project is immutable. Edits never take its path from the browser.
	project := c.Project
	if c.Action == "edit" {
		err = s.db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", c.TeamID).Scan(&project)
		if errors.Is(err, sql.ErrNoRows) {
			return "", team.Conflict
		}
		if err != nil {
			return "", err
		}
	}
	if p := team.HandoffProblem(real, s.places(project)); p != "" {
		return "", team.Invalid(p + "请另选一个项目之外的专用文件夹，或留空。")
	}
	return real, nil
}

func (s *Service) changeTeam(ctx context.Context, c team.Change) (int64, error) {
	if c.Action == "create" || c.Action == "edit" {
		h, err := s.teamHandoff(ctx, c)
		if err != nil {
			return 0, err
		}
		c.Handoff = h
	}
	if c.Action == "create" {
		if c.AddProject {
			if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.ModuleName) == "" {
				return 0, team.Invalid("请填写团队名称和首个模块。")
			}
			p, err := s.addTeamProject(ctx, c.Project)
			if err != nil {
				return 0, err
			}
			c.Project = p
		}
		if err := teamProject(ctx, s.db, c.Project, ""); err != nil {
			return 0, err
		}
		if c.Handoff == "" && c.AutoHandoff {
			// The project's own folder outside it, made now: creating the
			// team saves the configuration and this folder, nothing else.
			if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.ModuleName) == "" {
				return 0, team.Invalid("请填写团队名称和首个模块。")
			}
			h, err := s.prepareHandoff(ctx, c.Project)
			if err != nil {
				return 0, err
			}
			c.Handoff = h
		}
	}
	if len(c.Needs) > 5 {
		return 0, team.Invalid("进行中的工作一次最多接 5 件。")
	}
	id, err := team.Apply(ctx, s.db, c, s.checkBinding)
	if err == nil && c.Long != nil {
		s.WakeTeam() // the next check of a long-term team moved
	}
	if err == nil && c.Action == "create" && len(c.Needs) > 0 {
		s.carryNeeds(ctx, id, c.Needs)
	}
	return id, err
}

// carryNeeds makes the work in progress the owner ticked into need
// drafts of the new team (接着做勾选的): drafts, so no model is called
// until the owner sends one. One that cannot be made is logged and left.
func (s *Service) carryNeeds(ctx context.Context, teamID int64, goals []string) {
	ts, err := team.List(ctx, s.db)
	if err != nil {
		s.logf("carry needs: %v", err)
		return
	}
	var mod, pm int64
	for _, t := range ts {
		if t.ID != teamID {
			continue
		}
		for _, m := range t.Modules {
			for _, a := range m.Members {
				if a.Role == "product" && pm == 0 {
					mod, pm = m.ID, a.ID
				}
			}
		}
	}
	if pm == 0 {
		return // no product member: nothing to take a need
	}
	env, err := s.TeamEnv(ctx, teamID)
	if err != nil {
		s.logf("carry needs: env: %v", err)
		return
	}
	for i, g := range goals {
		key := fmt.Sprintf("carry-%d-%d-%d", teamID, i, s.now().UnixNano())
		if _, _, err := team.CreateNeed(ctx, s.db, env, team.NeedIntake{TeamID: teamID, ModuleID: mod, MemberID: pm, Goal: g, Draft: true, Request: key}); err != nil {
			s.logf("carry needs: %v", err)
		}
	}
}

// sessionFolders are the folders a session bound for project may be
// opened on: the project, or a folder that contains it (not the home, the
// root or a system folder).
func (s *Service) sessionFolders(project string) []string {
	return team.SessionFolders(project, s.places(project))
}

func (s *Service) kiroSessions() idesessions.KiroStore {
	return idesessions.KiroStore{Root: filepath.Join(s.cfg.Home, ".kiro", "sessions")}
}

func (s *Service) teamSessions(ctx context.Context, path string) ([]candidate, error) {
	if err := teamProject(ctx, s.db, path, Kiro); err != nil {
		return nil, err
	}
	k := s.kiroSessions()
	sessions, err := k.TeamSessions(s.sessionFolders(path))
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT session_id,id FROM team_member WHERE session_id<>''
 UNION ALL SELECT session_id,-1 FROM task WHERE executor='kiro' AND session_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[string]int64{}
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		// An ordinary task's session stays blocked even if a member row
		// also names it; row order of the union is not defined.
		if owners[id] >= 0 {
			owners[id] = n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := []candidate{}
	for _, a := range sessions {
		c := candidate{ID: a.ID, Title: a.Title, Model: a.Model, Effort: a.Effort, Updated: a.Updated.UnixMilli(), Owner: owners[a.ID]}
		if f := a.WorkspacePaths[0]; f != path {
			c.Parent = filepath.Base(f)
		}
		switch k.TeamUse(a, s.now()) {
		case idesessions.TeamBlocked:
			c.Block = "正在使用或状态待确认"
		case idesessions.TeamIDEIdle:
			c.IDE = true
		}
		if c.Owner < 0 {
			c.Block = "已关联普通任务"
		}
		result = append(result, c)
	}
	return result, nil
}

func (s *Service) checkBinding(ctx context.Context, tx *sql.Tx, project string, m team.Member) error {
	if err := teamProject(ctx, tx, project, ""); err != nil {
		return err
	}
	if m.Model != "" && !executor.ValidModel(m.Model) {
		return team.Invalid("模型 ID 格式有误，请重新选择。")
	}
	if m.Tool != Kiro {
		return s.checkEffort(m)
	}
	if m.Effort != "" && !slices.Contains(Efforts, m.Effort) {
		return team.Invalid("请重新选择思考强度。")
	}
	if m.Model != "" {
		var profile int64
		err := tx.QueryRowContext(ctx, `SELECT e.id FROM executor_profile e JOIN setup_profile p ON p.executor_profile_id=e.id
  WHERE p.effective=1 AND e.executor='kiro' AND e.login_state='passed' ORDER BY p.binding_id LIMIT 1`).Scan(&profile)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		s.mu.Lock()
		models := s.models[strconv.FormatInt(profile, 10)]
		s.mu.Unlock()
		if profile == 0 || !slices.ContainsFunc(models, func(v Model) bool { return v.ID == m.Model }) {
			return team.Invalid("当前 Kiro 模型列表里找不到该模型，请刷新后重选。")
		}
	}
	if m.Session == "" {
		return nil
	}
	if err := teamProject(ctx, tx, project, Kiro); err != nil {
		return err
	}
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task WHERE executor='kiro' AND session_id=?)`, m.Session).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return team.Invalid("该会话已关联普通任务，请换一个会话。")
	}
	k := s.kiroSessions()
	a, err := k.TeamSession(s.sessionFolders(project), m.Session)
	if err == nil && k.AvailableForTeam(a, s.now()) {
		return nil
	}
	return team.Invalid("会话不存在、正在使用或状态无法确认。请刷新会话或选择专属会话。")
}

// memberToday fills in the tokens each custom model member used today.
func (s *Service) memberToday(ctx context.Context, t *team.Team) {
	y, m, d := s.now().Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, s.now().Location()).UnixMilli()
	for i := range t.Modules {
		for k := range t.Modules[i].Members {
			a := &t.Modules[i].Members[k]
			if a.Tool != "custom" {
				continue
			}
			var used float64
			_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND tool='custom' AND created_at>=?`, a.ID, start).Scan(&used)
			a.Today = int64(used)
		}
	}
}
