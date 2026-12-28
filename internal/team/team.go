// Package team manages local AI team configuration. It has no executor,
// scheduler, approval or model client. Empty Session reserves a new private
// session for the member's first task, never the tool's "latest" session.
package team

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Team struct {
	ID       int64  `json:"id"`
	Revision int64  `json:"revision"`
	Name     string `json:"name"`
	Project  string `json:"project"`
	Handoff  string `json:"handoff"`
	// IDEVisible: the owner wants to watch the work in the IDE as it goes;
	// tasks are then handed over by hand only (an instruction to copy),
	// never dispatched by AgentRelay in the background.
	IDEVisible bool `json:"ide_visible"`
	// Gates: which checkpoints wait for the owner.
	Gates   Gates    `json:"gates"`
	Modules []Module `json:"modules"`
	// Long: the long-term goal of a long-term team (长期团队); nil for a
	// team with none.
	Long *Long `json:"long,omitempty"`
	// CreatedAt: when the team was made (ms); 0 for an older team with no
	// task to date it by.
	CreatedAt int64 `json:"created_at,omitempty"`
	// FlowPrefs (你换过的会记住): the flow to pick first for words the
	// console would pick a flow for, when the owner changed that pick to
	// the same other flow on the team's last two such needs.
	FlowPrefs map[string]string `json:"flow_prefs,omitempty"`
	// HandoffProblem is set by the console when a saved handoff folder no
	// longer qualifies.
	HandoffProblem string `json:"handoff_problem,omitempty"`
}

// Gates are the checkpoints a team's needs stop at for the owner (关口开关).
// Plan: the product member hands in the plan alone first and draws the
// designs only after the owner approves it. Design: a delivered design
// waits for the owner; off, it is approved by itself and goes to the dev
// member (recorded in the handoff log).
//
// Release (发布前要我看): off, a need assessed 建议上线 is merged into main
// and tagged by itself, never packaged or deployed (those the owner
// always ticks). 合进 main 前问我 follows it.
type Gates struct {
	Plan    bool `json:"plan"`
	Design  bool `json:"design"`
	Release bool `json:"release"`
}

type Module struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
}

type Member struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Deliverable string `json:"deliverable"`
	Prompt      string `json:"prompt"`
	Tool        string `json:"tool"`
	Session     string `json:"session"`
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	// Whole Kiro credits or tokens for other tools. Zero means unset.
	PerTask int `json:"per_task"`
	Daily   int `json:"daily"`
	// Today is what a custom model member used today, in tokens (shown on
	// its card, 第 6 版 03); read for the page only, never saved.
	Today int64 `json:"today,omitempty"`
}

// WriteArea is a logical destination inside an isolated workspace. Callers
// must still enforce filesystem isolation. Neither prompts nor clients can
// supply arbitrary paths or grant push/merge privileges.
func WriteArea(role string) string {
	switch role {
	case "product":
		return "design"
	case "dev":
		return "implementation"
	case "qa", "research", "ops":
		return "reports"
	case "custom":
		return "deliverables"
	}
	return ""
}

type Change struct {
	Action     string   `json:"action"`
	TeamID     int64    `json:"team"`
	Revision   int64    `json:"revision"`
	ModuleID   int64    `json:"module"`
	Name       string   `json:"name"`
	Project    string   `json:"project"`
	Handoff    string   `json:"handoff"`
	ModuleName string   `json:"module_name"`
	Members    []Member `json:"members"`
	Member     Member   `json:"member"`
	// AddProject (create): Project may be a folder inside an added folder
	// that is not added yet; it is added as a project first, as 「连接」
	// adds one.
	AddProject bool `json:"add_project,omitempty"`
	// IDEVisible (create, edit): see Team.IDEVisible.
	IDEVisible bool `json:"ide_visible,omitempty"`
	// AutoHandoff (create): with no Handoff, the console prepares the
	// project's own handoff folder outside the project.
	AutoHandoff bool `json:"auto_handoff,omitempty"`
	// Gates (edit): the new checkpoints; nil leaves them as they are.
	Gates *Gates `json:"gates,omitempty"`
	// Long (edit, long): the long-term goal and its checks; nil leaves
	// them as they are, an empty goal removes them.
	Long *Long `json:"long,omitempty"`
	// Rules (create): the project facts and rules the owner ticked after
	// the project was read (新建团队读项目).
	Rules []Rule `json:"rules,omitempty"`
	// Needs (create): the work in progress the owner ticked; each becomes
	// a need draft for the new team's product member (not sent: nothing
	// starts until the owner sends it).
	Needs []string `json:"needs,omitempty"`
}

// busyErr refuses removing what an active collaboration task still holds.
func busyErr(code string, err error, what string) error {
	if err != nil {
		return err
	}
	return Invalid("协作任务 " + code + " 还没有结束，不能" + what + "。请先在「协作任务」里暂停并取消它，或处理完再试；历史记录会保留。")
}

type Invalid string

func (e Invalid) Error() string { return string(e) }

const Conflict Invalid = "配置已变化，请重新加载团队后再试。"

// CheckBinding rechecks external state on save, under the same write
// transaction as the unique session reservation. It must not launch a CLI.
type CheckBinding func(context.Context, *sql.Tx, string, Member) error

func List(ctx context.Context, db *sql.DB) ([]Team, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.revision,t.name,t.project,t.handoff,t.ide_visible,t.gate_plan,t.gate_design,t.gate_release,t.created_at,
 COALESCE(m.id,0),COALESCE(m.name,''),COALESCE(a.id,0),COALESCE(a.name,''),
 COALESCE(a.role,''),COALESCE(a.deliverable,''),COALESCE(a.prompt,''),COALESCE(a.tool,''),
 COALESCE(a.session_id,''),COALESCE(a.model,''),COALESCE(a.effort,''),COALESCE(a.per_task,0),COALESCE(a.daily,0)
 FROM ai_team t LEFT JOIN team_module m ON m.team_id=t.id LEFT JOIN team_member a ON a.module_id=m.id
 ORDER BY t.id,m.id,a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Team{}
	for rows.Next() {
		var t Team
		var m Module
		var a Member
		if err := rows.Scan(&t.ID, &t.Revision, &t.Name, &t.Project, &t.Handoff, &t.IDEVisible, &t.Gates.Plan, &t.Gates.Design, &t.Gates.Release, &t.CreatedAt, &m.ID, &m.Name, &a.ID, &a.Name, &a.Role, &a.Deliverable, &a.Prompt, &a.Tool, &a.Session, &a.Model, &a.Effort, &a.PerTask, &a.Daily); err != nil {
			return nil, err
		}
		if len(result) == 0 || result[len(result)-1].ID != t.ID {
			result = append(result, t)
		}
		if m.ID == 0 {
			continue
		}
		last := &result[len(result)-1]
		i := len(last.Modules) - 1
		if i < 0 || last.Modules[i].ID != m.ID {
			m.Members = []Member{}
			last.Modules = append(last.Modules, m)
			i++
		}
		if a.ID != 0 {
			last.Modules[i].Members = append(last.Modules[i].Members, a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ls, err := longs(ctx, db)
	if err != nil {
		return nil, err
	}
	prefs, err := flowPrefs(ctx, db)
	if err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Long = ls[result[i].ID]
		result[i].FlowPrefs = prefs[result[i].ID]
	}
	return result, nil
}

// flowPrefs are every team's FlowPrefs: for each flow the console picked
// from the words, the flow the owner changed it to on both of the last two
// needs it picked that flow for.
func flowPrefs(ctx context.Context, db *sql.DB) (map[int64]map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT team_id,need_guess,need_flow FROM team_task WHERE source_kind='need' AND need_guess<>'' AND id>(SELECT prefs_after FROM ai_team WHERE ai_team.id=team_task.team_id) ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct {
		team  int64
		guess string
	}
	last := map[key][]string{}
	for rows.Next() {
		var k key
		var flow string
		if err := rows.Scan(&k.team, &k.guess, &flow); err != nil {
			return nil, err
		}
		if len(last[k]) < 2 {
			last[k] = append(last[k], flow)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[int64]map[string]string{}
	for k, fs := range last {
		if len(fs) == 2 && fs[0] == fs[1] && fs[0] != k.guess {
			if out[k.team] == nil {
				out[k.team] = map[string]string{}
			}
			out[k.team][k.guess] = fs[0]
		}
	}
	return out, nil
}

func label(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 64 && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Apply modifies one team at its expected revision. The first module and
// template members commit atomically. IDs are never reused after removal.
func Apply(ctx context.Context, db *sql.DB, c Change, check CheckBinding) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	c.Name = strings.TrimSpace(c.Name)
	c.ModuleName = strings.TrimSpace(c.ModuleName)
	err = apply(ctx, tx, &c, check)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			if strings.Contains(err.Error(), "session_id") {
				return 0, Invalid("会话已被其他成员绑定，请换一个会话。")
			}
			return 0, Invalid("名称已被使用，请换一个名称。")
		}
		return 0, err
	}
	return c.TeamID, tx.Commit()
}

func apply(ctx context.Context, tx *sql.Tx, c *Change, check CheckBinding) error {
	if (c.Action == "create" || c.Action == "edit") && !label(c.Name) {
		return Invalid("请填写团队名称，最多 64 个字。")
	}
	exec := func(q string, args ...any) error {
		r, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return Conflict
		}
		return nil
	}
	if c.Action == "create" {
		if c.Project == "" {
			return Invalid("请选择项目目录。")
		}
		rules, err := cleanRules(c.Rules)
		if err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, "INSERT INTO ai_team(name,project,handoff,ide_visible,created_at) VALUES(?,?,?,?,?)", c.Name, c.Project, c.Handoff, c.IDEVisible, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		if c.TeamID, err = r.LastInsertId(); err != nil {
			return err
		}
		if err := saveRules(ctx, tx, c.TeamID, rules); err != nil {
			return err
		}
	} else {
		if err := exec("UPDATE ai_team SET revision=revision+1 WHERE id=? AND revision=?", c.TeamID, c.Revision); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", c.TeamID).Scan(&c.Project); err != nil {
			return err
		}
	}
	switch c.Action {
	case "long":
		// 暂停、继续 and the goal alone, from the team's page.
		if c.Long == nil {
			return Invalid("请填写长期目标。")
		}
		return setLong(ctx, tx, c.TeamID, *c.Long, time.Now().UnixMilli())
	case "edit":
		if c.Long != nil {
			if err := setLong(ctx, tx, c.TeamID, *c.Long, time.Now().UnixMilli()); err != nil {
				return err
			}
		}
		if c.Gates != nil {
			if err := exec("UPDATE ai_team SET gate_plan=?,gate_design=?,gate_release=? WHERE id=?", c.Gates.Plan, c.Gates.Design, c.Gates.Release, c.TeamID); err != nil {
				return err
			}
		}
		return exec("UPDATE ai_team SET name=?,handoff=?,ide_visible=? WHERE id=?", c.Name, c.Handoff, c.IDEVisible, c.TeamID)
	case "delete":
		if code, err := activeWork(ctx, tx, "t.team_id=?", c.TeamID); err != nil || code != "" {
			return busyErr(code, err, "删除团队")
		}
		return exec("DELETE FROM ai_team WHERE id=?", c.TeamID)
	case "create", "addModule", "renameModule":
		if !label(c.ModuleName) {
			return Invalid("请填写模块名称，最多 64 个字。")
		}
		if c.Action == "renameModule" {
			return exec("UPDATE team_module SET name=? WHERE id=? AND team_id=?", c.ModuleName, c.ModuleID, c.TeamID)
		}
		r, err := tx.ExecContext(ctx, "INSERT INTO team_module(team_id,name) VALUES(?,?)", c.TeamID, c.ModuleName)
		if err != nil {
			return err
		}
		if c.ModuleID, err = r.LastInsertId(); err != nil {
			return err
		}
		for _, a := range c.Members {
			if a.ID != 0 || a.Session != "" {
				return Invalid("模板只能创建新的专属会话。")
			}
			if err := save(ctx, tx, c.Project, c.ModuleID, a, check); err != nil {
				return err
			}
		}
		return nil
	case "deleteModule":
		if code, err := activeWork(ctx, tx, "t.module_id=?", c.ModuleID); err != nil || code != "" {
			return busyErr(code, err, "删除模块")
		}
		return exec(`DELETE FROM team_module WHERE id=? AND team_id=? AND
   EXISTS(SELECT 1 FROM team_module WHERE team_id=? AND id<>?)`, c.ModuleID, c.TeamID, c.TeamID, c.ModuleID)
	case "hire":
		// 招人 (v22 13p-team): the members a task needs, hired together
		// into the module; each gets its own session at its first task.
		var found bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM team_module WHERE id=? AND team_id=?)", c.ModuleID, c.TeamID).Scan(&found); err != nil {
			return err
		}
		if !found {
			return Conflict
		}
		if len(c.Members) == 0 || len(c.Members) > 8 {
			return Invalid("一次招 1 到 8 位成员。")
		}
		for _, a := range c.Members {
			if a.ID != 0 || a.Session != "" {
				return Invalid("招来的成员只能用新的专属会话。")
			}
			if err := save(ctx, tx, c.Project, c.ModuleID, a, check); err != nil {
				return err
			}
		}
		return nil
	case "save", "remove":
		var found bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM team_module WHERE id=? AND team_id=?)", c.ModuleID, c.TeamID).Scan(&found); err != nil {
			return err
		}
		if !found {
			return Conflict
		}
		if c.Action == "remove" {
			if code, err := activeWork(ctx, tx, "s.member_id=?", c.Member.ID); err != nil || code != "" {
				return busyErr(code, err, "移除成员")
			}
			return exec("DELETE FROM team_member WHERE id=? AND module_id=?", c.Member.ID, c.ModuleID)
		}
		if err := save(ctx, tx, c.Project, c.ModuleID, c.Member, check); err != nil {
			return err
		}
		if c.Member.ID > 0 {
			// A changed reviewer must not carry on from the old snapshot.
			a, err := memberIn(ctx, tx, c.TeamID, c.ModuleID, c.Member.ID)
			if err != nil || a == nil {
				return err
			}
			return pauseForMember(ctx, tx, *a, time.Now().UnixMilli())
		}
		return nil
	}
	return Invalid("无法识别这项操作。")
}

func save(ctx context.Context, tx *sql.Tx, project string, module int64, a Member, check CheckBinding) error {
	a.Name = strings.TrimSpace(a.Name)
	a.Prompt = strings.TrimSpace(a.Prompt)
	a.Deliverable = strings.TrimSpace(a.Deliverable)
	if !label(a.Name) || WriteArea(a.Role) == "" {
		return Invalid("请检查角色和成员名称，名称最多 64 个字。")
	}
	if a.Prompt == "" || utf8.RuneCountInString(a.Prompt) > 4000 || a.Deliverable == "" || utf8.RuneCountInString(a.Deliverable) > 200 {
		return Invalid("请填写交付物和角色提示词，分别不超过 200 和 4000 个字。")
	}
	if a.PerTask < 0 || a.Daily < 0 || a.PerTask > 1000000000 || a.Daily > 1000000000 || (a.Daily > 0 && a.PerTask > a.Daily) {
		return Invalid("预算请填非负整数，单任务上限不能超过每日上限。")
	}
	if a.Tool != "kiro" && a.Tool != "codex" && a.Tool != "claude" && a.Tool != "custom" {
		return Invalid("请重新选择 AI 工具。")
	}
	// A custom model member stores the model's internal ID (第 6 版: 保存后
	// 存的是内部编号); its effort follows the model's unless set here.
	if a.Tool == "custom" && a.Model == "" {
		return Invalid("请在「你加的模型」里选一个名字。")
	}
	// A report names its reviewer with the marks around it taken off
	// (bare): 「_qa_」 and 「qa」 in one module could not be told apart.
	if bare(a.Name) == "" {
		return Invalid("成员名称不能只有符号，请换一个名字。")
	}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM team_member WHERE module_id=? AND id<>?", module, a.ID)
	if err != nil {
		return err
	}
	var clash string
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			rows.Close()
			return err
		}
		if !strings.EqualFold(other, a.Name) && strings.EqualFold(bare(other), bare(a.Name)) {
			clash = other
		}
	}
	rows.Close()
	if clash != "" {
		return Invalid("这个模块里已有成员「" + clash + "」，去掉两端的 _、* 等符号后和「" + a.Name + "」同名，报告里分不清是谁。请换一个名字。")
	}
	if a.Tool != "kiro" && a.Session != "" {
		return Invalid("只有 Kiro 能绑定已有会话，请改用专属会话。")
	}
	if a.Tool == "kiro" && a.Model == "" && a.Effort != "" {
		return Invalid("Kiro 要先指定模型，才能选思考强度。")
	}
	if a.Tool == "custom" && a.Model == "" {
		return Invalid("先在「你加的模型」里选一个名字。")
	}
	if a.Session != "" && a.ID > 0 {
		var changed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM team_member
          WHERE id=? AND module_id=? AND session_id=? AND role<>?)`, a.ID, module, a.Session, a.Role).Scan(&changed); err != nil {
			return err
		}
		if changed {
			return Invalid("更换角色模板时请使用独立会话，避免沿用原角色的上下文。")
		}
	}
	if check == nil {
		return errors.New("team: missing binding check")
	}
	if err := check(ctx, tx, project, a); err != nil {
		return err
	}
	args := []any{a.Name, a.Role, a.Deliverable, a.Prompt, a.Tool, a.Session, a.Model, a.Effort, a.PerTask, a.Daily, module}
	if a.ID == 0 {
		_, err := tx.ExecContext(ctx, `INSERT INTO team_member(name,role,deliverable,prompt,tool,session_id,model,effort,per_task,daily,module_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, args...)
		return err
	}
	// The session AgentRelay made for the member stays only while the tool
	// and role stay and no session is bound (SQLite reads the old row).
	r, err := tx.ExecContext(ctx, `UPDATE team_member SET own_session=CASE WHEN tool=? AND role=? AND ?='' THEN own_session ELSE '' END,
 name=?,role=?,deliverable=?,prompt=?,tool=?,session_id=?,model=?,effort=?,per_task=?,daily=? WHERE module_id=? AND id=?`, append(append([]any{a.Tool, a.Role, a.Session}, args...), a.ID)...)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return Conflict
	}
	return err
}
