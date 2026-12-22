package setup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/gitrepo"
	"agentrelay/internal/team"
)

// 验证已有成果 (P2.3.1): the owner picks a local commit of the team's
// project and writes one sentence of what to check. Everything here reads
// the project's own repository with AgentRelay's hardened git calls, never
// changes it (no checkout, no index write), and starts no AI.

const teamUploadAPI = "/api/console/teams/upload"

// handoffRoot is where AgentRelay prepares a project's own handoff folder
// when the owner did not choose one: ~/AgentRelay/handoff/<project>.
func (s *Service) handoffRoot() string { return filepath.Join(s.cfg.Home, "AgentRelay", "handoff") }

var folderNameRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// plannedHandoff is the handoff folder a new team of project gets: a
// handoff folder another team of the project already uses and that still
// qualifies, an existing <parent>/.kiro-out/<name>-handoff, else a new
// folder under handoffRoot named after the project (made on create).
// reused is true for an existing folder.
func (s *Service) plannedHandoff(ctx context.Context, project string) (string, bool, error) {
	places := s.places(project)
	rows, err := s.db.QueryContext(ctx, "SELECT handoff FROM ai_team WHERE project=? AND handoff<>'' ORDER BY id", project)
	if err != nil {
		return "", false, err
	}
	var used []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return "", false, err
		}
		used = append(used, h)
	}
	rows.Close()
	for _, h := range used {
		if team.HandoffProblem(h, places) == "" {
			return h, true, nil
		}
	}
	base := filepath.Base(project)
	for _, n := range []string{base, strings.ReplaceAll(base, "-", "")} {
		h := filepath.Join(filepath.Dir(project), ".kiro-out", n+"-handoff")
		if team.HandoffProblem(h, places) == "" {
			return h, true, nil
		}
	}
	name := strings.Trim(folderNameRE.ReplaceAllString(base, "-"), "-.")
	if name == "" {
		name = "project"
	}
	for i := 1; i < 100; i++ {
		h := filepath.Join(s.handoffRoot(), name)
		if i > 1 {
			h += "-" + strconv.Itoa(i)
		}
		var other bool
		if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ai_team WHERE handoff=? AND project<>?)", h, project).Scan(&other); err != nil {
			return "", false, err
		}
		if other {
			continue
		}
		if _, err := os.Lstat(h); err == nil {
			if team.HandoffProblem(h, places) != "" {
				continue
			}
			return h, true, nil
		}
		return h, false, nil
	}
	return "", false, team.Invalid("没能为这个项目准备交接目录，请在「高级设置」里自己选一个。")
}

// prepareHandoff makes the planned handoff folder of project (0700) and
// checks it like one the owner chose.
func (s *Service) prepareHandoff(ctx context.Context, project string) (string, error) {
	h, reused, err := s.plannedHandoff(ctx, project)
	if err != nil {
		return "", err
	}
	if !reused {
		if err := os.MkdirAll(h, 0o700); err != nil {
			return "", team.Invalid("没能建交接目录 " + h + "：" + err.Error() + "。请在「高级设置」里另选一个文件夹。")
		}
	}
	if p := team.HandoffProblem(h, s.places(project)); p != "" {
		return "", team.Invalid(p + "请在「高级设置」里另选一个项目之外的文件夹。")
	}
	return h, nil
}

// repo is the team's project as a hardened git repository; false when the
// project has no git or this Mac has no git.
func (s *Service) repo(ctx context.Context, project string) (gitrepo.Repo, bool) {
	git, ok := s.findGit(ctx)
	if !ok {
		return gitrepo.Repo{}, false
	}
	r := gitrepo.Repo{Dir: project, Git: git}
	if r.Check() != nil {
		return gitrepo.Repo{}, false
	}
	return r, true
}

// exporter writes commit of project as a tar stream (git archive); nil
// when it cannot.
func (s *Service) exporter(project string) func(context.Context, string, io.Writer) error {
	return func(ctx context.Context, commit string, w io.Writer) error {
		r, ok := s.repo(ctx, project)
		if !ok {
			return errors.New("项目不是 git 仓库，或这台 Mac 没有 git")
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		cmd := r.Command(ctx, false, []string{gitrepo.NoIndex}, "archive", "--format=tar", commit)
		var stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = w, &stderr
		if err := cmd.Run(); err != nil {
			s.logf("teams: git archive %s: %v: %s", commit, err, strings.TrimSpace(stderr.String()))
			return errors.New("git 没能导出这个提交")
		}
		return nil
	}
}

type commitItem struct {
	Commit  string `json:"commit"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
	At      int64  `json:"at"`
}

type commitList struct {
	// Git is false when the project is not a git repository (or git is
	// missing); Problem says what to do then.
	Git      bool         `json:"git"`
	Problem  string       `json:"problem,omitempty"`
	Branches []string     `json:"branches"`
	Branch   string       `json:"branch"`  // the branch listed
	Current  string       `json:"current"` // the branch checked out ("" detached)
	Commits  []commitItem `json:"commits"`
	// Dirty are files of the work tree not committed (at most 200 named);
	// DirtyCount is all of them.
	Dirty      []string `json:"dirty"`
	DirtyCount int      `json:"dirty_count"`
}

const maxCommits = 20

// commits lists the branches of the team's project and the latest
// commits of one (the checked-out branch by default), with the files not
// committed. Read only.
func (s *Service) commits(ctx context.Context, t teamRow, branch string) (any, error) {
	out := commitList{Branches: []string{}, Commits: []commitItem{}, Dirty: []string{}}
	r, ok := s.repo(ctx, t.Project)
	if !ok {
		out.Problem = "这个项目不是 git 仓库（或这台 Mac 没有 git），没有本地提交可选。可以改用「导入送验单」。"
		return out, nil
	}
	out.Git = true
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if b, err := r.CurrentBranch(ctx); err == nil {
		out.Current = b
	}
	refs, err := r.Output(ctx, "for-each-ref", "--sort=-committerdate", "--count=50", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		s.logf("teams: branches: %v", err)
		out.Problem = "读不到项目的分支，请确认它是一个正常的 git 仓库。"
		return out, nil
	}
	for _, b := range strings.Split(refs, "\n") {
		if b = strings.TrimSpace(b); b != "" {
			out.Branches = append(out.Branches, b)
		}
	}
	out.Branch = out.Current
	if branch != "" {
		if !slices.Contains(out.Branches, branch) {
			return nil, team.Invalid("找不到分支「" + branch + "」，请刷新版本后重选。")
		}
		out.Branch = branch
	}
	ref := "HEAD"
	if out.Branch != "" {
		ref = "refs/heads/" + out.Branch
	}
	log, err := r.Output(ctx, "log", "-n", strconv.Itoa(maxCommits), "--no-color", "--format=%H%x1f%s%x1f%ct", ref, "--")
	if err != nil {
		// An empty repository has no commit yet.
		out.Problem = "这个分支还没有提交。先提交一次，再回来选。"
		return out, nil
	}
	for _, l := range strings.Split(log, "\n") {
		f := strings.Split(l, "\x1f")
		if len(f) != 3 || len(f[0]) != 40 {
			continue
		}
		at, _ := strconv.ParseInt(f[2], 10, 64)
		out.Commits = append(out.Commits, commitItem{Commit: f[0], Short: f[0][:7], Subject: f[1], At: at * 1000})
	}
	out.Dirty, out.DirtyCount = s.dirty(ctx, r)
	return out, nil
}

// dirty lists the files of the work tree that are not committed. It reads
// the index without writing it (no optional locks).
func (s *Service) dirty(ctx context.Context, r gitrepo.Repo) ([]string, int) {
	cmd := r.Command(ctx, false, []string{"GIT_OPTIONAL_LOCKS=0"}, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	b, err := cmd.Output()
	if err != nil {
		s.logf("teams: git status: %v", err)
		return []string{}, 0
	}
	names := []string{}
	n := 0
	parts := strings.Split(string(b), "\x00")
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if len(p) < 4 {
			continue
		}
		n++
		if len(names) < 200 {
			names = append(names, strings.TrimSpace(p[:2])+" "+p[3:])
		}
		if p[0] == 'R' || p[0] == 'C' {
			i++ // the old name of a rename follows
		}
	}
	return names, n
}

// commitInfo reads one commit of the project: subject and time; false
// when the project has no such commit.
func (s *Service) commitInfo(ctx context.Context, t teamRow, commit string) (commitItem, bool) {
	r, ok := s.repo(ctx, t.Project)
	if !ok || len(commit) != 40 || strings.Trim(commit, "0123456789abcdef") != "" {
		return commitItem{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := r.Output(ctx, "log", "-1", "--no-color", "--format=%H%x1f%s%x1f%ct", commit+"^{commit}", "--")
	f := strings.Split(out, "\x1f")
	if err != nil || len(f) != 3 || f[0] != commit {
		return commitItem{}, false
	}
	at, _ := strconv.ParseInt(f[2], 10, 64)
	return commitItem{Commit: f[0], Short: f[0][:7], Subject: f[1], At: at * 1000}, true
}

// showCommit is 查看改动: the commit's message and the files it changed
// (git show --stat), at most 64 KB.
func (s *Service) showCommit(ctx context.Context, t teamRow, commit string) (any, error) {
	if _, ok := s.commitInfo(ctx, t, commit); !ok {
		return nil, team.Invalid("找不到这个提交，请刷新版本后重选。")
	}
	r, _ := s.repo(ctx, t.Project)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := r.Output(ctx, "show", "--no-color", "--stat=120", "--format=%H%n%an · %ad%n%n%B", "--date=format:%Y-%m-%d %H:%M", commit, "--")
	if err != nil {
		return nil, team.Invalid("读不到这个提交的改动。")
	}
	if len(out) > 64<<10 {
		out = strings.ToValidUTF8(out[:64<<10], "") + "\n…"
	}
	return map[string]string{"text": out}, nil
}

type memberState struct {
	ID int64 `json:"id"`
	// Busy names what the member is doing now ("" idle).
	Busy string `json:"busy"`
	// AutoProblem says why AgentRelay cannot start it by itself now (the
	// tool is not connected, the project not added to it).
	AutoProblem string `json:"auto_problem"`
	// Today is what the member's dispatches used today (Kiro credits).
	Today float64 `json:"today"`
}

type intakeInfo struct {
	Members []team.Member `json:"members"`
	States  []memberState `json:"states"`
	// Visible: the team wants the work seen in the IDE (manual only).
	Visible bool   `json:"visible"`
	Project string `json:"project_name"`
}

// intakeInfo is what the confirmation page shows of the reviewers: who is
// busy, whether AgentRelay can start them and what they used today. It
// only reads.
func (s *Service) intakeInfo(ctx context.Context, t teamRow, module int64) (any, error) {
	members, err := s.qaMembers(ctx, t.ID, module)
	if err != nil {
		return nil, err
	}
	out := intakeInfo{Members: members, States: []memberState{}, Project: team.ProjectName(ctx, s.db, t.Project)}
	if err := s.db.QueryRowContext(ctx, "SELECT ide_visible FROM ai_team WHERE id=?", t.ID).Scan(&out.Visible); err != nil {
		return nil, err
	}
	y, m, d := s.now().Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, s.now().Location()).UnixMilli()
	for _, a := range members {
		st := memberState{ID: a.ID}
		var task int64
		if err := s.db.QueryRowContext(ctx, "SELECT task_id FROM team_run WHERE member_id=? AND state IN ('recorded','sent') ORDER BY id LIMIT 1", a.ID).Scan(&task); err == nil {
			st.Busy = "正在做 " + team.Code(task)
		}
		_ = s.db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND created_at>=?", a.ID, day).Scan(&st.Today)
		var logged, added bool
		_ = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM executor_profile WHERE executor=? AND login_state='passed')", a.Tool).Scan(&logged)
		_ = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_root r JOIN workspace w ON r.workspace_id=w.id
 WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND r.real_path=? AND w.executor=?)`, t.Project, a.Tool).Scan(&added)
		name := map[string]string{Kiro: "Kiro", Codex: "Codex", "claude": "Claude Code"}[a.Tool]
		switch {
		case !logged:
			st.AutoProblem = name + " 还没有连上，AgentRelay 现在不能自动开始。可以先在 IDE 里手动开始，或去「连接」完成登录检查。"
		case !added:
			st.AutoProblem = "这个项目还没有加到 " + name + " 里，AgentRelay 现在不能自动开始。可以先在 IDE 里手动开始，或去「连接」添加它。"
		}
		out.States = append(out.States, st)
	}
	return out, nil
}

// createCommit makes a task of a local commit: the commit must be one of
// the project's; its subject and time are read from git, the files not
// committed are counted (they are left as they are).
func (s *Service) createCommit(ctx context.Context, t teamRow, env team.Env, module int64, c team.CommitIntake) (any, error) {
	c.TeamID, c.ModuleID = t.ID, module
	if _, err := s.qaMembers(ctx, t.ID, module); err != nil {
		return nil, err
	}
	info, ok := s.commitInfo(ctx, t, strings.ToLower(strings.TrimSpace(c.Commit)))
	if !ok {
		return nil, team.Invalid("项目的本地仓库里找不到这个提交，请刷新版本后重选。")
	}
	if c.Branch != "" {
		r, _ := s.repo(ctx, t.Project)
		if _, err := r.Output(ctx, "merge-base", "--is-ancestor", info.Commit, "refs/heads/"+c.Branch); err != nil {
			return nil, team.Invalid("所选提交不在分支「" + c.Branch + "」上了，请刷新版本后重选。")
		}
	}
	c.Commit, c.Subject, c.At = info.Commit, info.Subject, info.At
	if r, ok := s.repo(ctx, t.Project); ok {
		_, c.Dirty = s.dirty(ctx, r)
	}
	id, existing, err := team.CreateCommit(ctx, s.db, env, c)
	if err != nil {
		return nil, err
	}
	if r := s.runner(); r != nil && !existing {
		r.Wake()
	}
	return map[string]any{"id": id, "existing": existing}, nil
}

type uploadRequest struct {
	Team    int64  `json:"team"`
	Task    int64  `json:"task"`
	Request string `json:"request"`
	Name    string `json:"name"`
	Data    string `json:"data"` // base64
}

// teamUpload saves one attached file in the team's handoff folder: a
// material of a goal being written, or evidence of a task.
func (s *Server) teamUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "只能上传文件。"})
		return
	}
	var req uploadRequest
	dec := json.NewDecoder(bufio.NewReader(http.MaxBytesReader(w, r.Body, team.MaxUpload*4/3+(64<<10))))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "文件太大（最多 8 MB）或格式不对，请重新添加。"})
		return
	}
	data, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "文件读不出来，请重新添加。"})
		return
	}
	ctx := r.Context()
	t, err := s.svc.teamRow(ctx, req.Team)
	if err != nil {
		s.teamAnswer(w, nil, err)
		return
	}
	rel, sum, err := team.SaveUpload(ctx, s.svc.db, s.svc.workEnv(t), t.ID, req.Task, req.Request, req.Name, data)
	if err != nil {
		s.teamAnswer(w, nil, err)
		return
	}
	s.teamAnswer(w, map[string]any{"path": rel, "sha256": sum, "size": len(data), "name": filepath.Base(rel)}, nil)
}

// handoffFor is the handoff folder a new team of project would get (the
// 高级设置 of 创建团队 shows it); nothing is made.
func (s *Service) handoffFor(ctx context.Context, project string) (any, error) {
	if !filepath.IsAbs(project) {
		return nil, team.Invalid("请先选择项目。")
	}
	real, err := filepath.EvalSymlinks(project)
	if err != nil {
		return map[string]any{"path": "", "reused": false}, nil
	}
	h, reused, err := s.plannedHandoff(ctx, real)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": h, "reused": reused}, nil
}
