package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 调研整理 (v27 17a, research): a research member reads the code, the
// documents and whatever the owner's words name, and delivers a report
// (结论, a table, the options it did not take). It works in an isolated
// copy like a developer, only reads, and the owner reads the conclusion:
// there is no tester, no assessment and nothing merged into main. 收下
// closes the need and keeps the report in the project's docs/调研/.

// FlowAnswer (管家直接答) is the butler answering by itself in its
// read-only turn: no task, no member.
const FlowAnswer = "answer"

// research: a need of 调研整理.
func research(w *Work) bool { return w.NeedFlow == NeedResearch }

// alone: a need with no tester, where the owner looks at what the one
// member delivered (一个人干, 调研整理).
func alone(w *Work) bool { return solo(w) || research(w) }

// RoleModel is the model and effort picked for one role of a task. Empty
// fields keep the member's own.
type RoleModel struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

var taskRoles = map[string]bool{"product": true, "dev": true, "qa": true, "research": true}

// modelsJSON checks the models picked for a task and writes them for
// team_task.member_models ("" when none).
func modelsJSON(in map[string]RoleModel) (string, error) {
	out := map[string]RoleModel{}
	for role, m := range in {
		m.Model, m.Effort = strings.TrimSpace(m.Model), strings.TrimSpace(m.Effort)
		if !taskRoles[role] {
			return "", Invalid("请求无效，请刷新页面后重试。")
		}
		if m.Model != "" && !modelIDRE.MatchString(m.Model) || m.Effort != "" && !modelIDRE.MatchString(m.Effort) {
			return "", Invalid("模型 ID 的写法不对，请重新选择。")
		}
		if m.Model != "" || m.Effort != "" {
			out[role] = m
		}
	}
	if len(out) == 0 {
		return "", nil
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}

// taskModel is the model task picked for role (zero when none).
func taskModel(ctx context.Context, q querier, task int64, role string) (RoleModel, error) {
	var raw string
	if err := q.QueryRowContext(ctx, "SELECT member_models FROM team_task WHERE id=?", task).Scan(&raw); err != nil || raw == "" {
		return RoleModel{}, err
	}
	var all map[string]RoleModel
	if json.Unmarshal([]byte(raw), &all) != nil {
		return RoleModel{}, nil
	}
	return all[role], nil
}

// memberCheck is env.Member for m as it runs task: with the model the
// task picked for its role ("" when usable, or with no check).
func memberCheck(ctx context.Context, q querier, env Env, task int64, m Member) string {
	if env.Member == nil {
		return ""
	}
	rm, err := taskModel(ctx, q, task, m.Role)
	if err != nil {
		return err.Error()
	}
	return env.Member(ctx, withModel(m, rm))
}

// withModel is m running with the model picked for its task: a picked
// model replaces the member's and its effort; an effort alone keeps the
// member's model. Kiro takes an effort only with a model.
func withModel(m Member, rm RoleModel) Member {
	switch {
	case rm.Model != "":
		m.Model, m.Effort = rm.Model, rm.Effort
	case rm.Effort != "":
		m.Effort = rm.Effort
	}
	if m.Tool == "kiro" && m.Model == "" {
		m.Effort = ""
	}
	return m
}

// reportBody is a research report without its header lines (任务、步骤 …):
// from its first section on.
func reportBody(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if i := strings.Index(text, "\n## "); i >= 0 {
		return strings.TrimSpace(text[i+1:]) + "\n"
	}
	return strings.TrimSpace(text) + "\n"
}

// keepReport saves a research report in the project's docs/调研/ as
// <T-x> <title>.md, never over a file that is there (a number is added).
// It returns the path relative to the project.
func keepReport(project string, w *Work, text string) (string, error) {
	if project == "" || !filepath.IsAbs(project) {
		return "", fmt.Errorf("no project")
	}
	dir := filepath.Join(project, "docs", "调研")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := Code(w.ID) + " " + strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '-'
		}
		return r
	}, clipRunes(oneLine(w.Title), 30))
	for i := 1; i < 100; i++ {
		file := name + ".md"
		if i > 1 {
			file = fmt.Sprintf("%s (%d).md", name, i)
		}
		path := filepath.Join(dir, file)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(text)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
			return "", err
		}
		return filepath.Join("docs", "调研", file), nil
	}
	return "", fmt.Errorf("too many reports named %s", name)
}

// researchDone is the owner taking the report of a research need (收下):
// the decision is recorded on this version, the report is kept in the
// project's docs/调研/ and the need ends. Nothing is tested or merged.
func researchDone(ctx context.Context, db *sql.DB, env Env, w *Work, d Decide, round int, cur *Product) (Decided, error) {
	var project string
	if err := db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", w.TeamID).Scan(&project); err != nil {
		return Decided{}, err
	}
	kept := ""
	rel, err := filepath.Rel(env.Handoff, cur.Path)
	if err == nil {
		var raw []byte
		if rel, raw, _, err = ReadFile(env.Handoff, rel); err == nil {
			kept, err = keepReport(project, w, reportBody(string(raw)))
		}
	}
	text := fmt.Sprintf("你在%s收下了调研报告第 %d 版，需求结束。", channelNames[d.Channel], round)
	if err == nil {
		text += "报告存进了项目的 " + kept + "（没有提交，要不要进 git 由你定）。"
	} else {
		text += "报告没能存进项目的 docs/调研/（" + clip(err.Error(), 80) + "），交接文件夹里的原文还在。"
	}
	text += "只读调研：没有改项目文件，没有测试，也没有合进 main。"
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, d.Step, "approve", d.Channel, d.Request, "report:"+rel, kept, "", "", now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			t, _, err := productDecided(ctx, db, d.Step, round, round)
			return Decided{Text: t, Latest: round}, err
		}
		return Decided{}, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='closed',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='pending'", now, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Decided{}, Conflict
	}
	if err := event(ctx, tx, w.ID, d.Step, 0, "passed", d.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	return Decided{Done: true, Text: text, Latest: round}, nil
}
