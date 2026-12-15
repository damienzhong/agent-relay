package setup

import (
	"agentrelay/internal/doctor"
	"agentrelay/internal/kiroauth"
	"agentrelay/internal/kirousage"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// fakeConsole records the console's calls into the background.
type fakeConsole struct {
	mu        sync.Mutex
	decisions []string
	stops     []int64
	grant     []bool
	notices   []string
	noChat    bool
}

func (c *fakeConsole) DecideConsole(_ context.Context, id int64, approve bool) (task.Decided, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.decisions = append(c.decisions, map[bool]string{true: "approved", false: "declined"}[approve])
	if id == 99 {
		return task.Decided{State: task.Approved, Source: task.SourceButton}, nil
	}
	return task.Decided{Applied: true, State: task.Approved}, nil
}
func (c *fakeConsole) StopConsole(_ context.Context, id int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stops = append(c.stops, id)
	return nil
}
func (c *fakeConsole) SetRoundGrant(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.grant = append(c.grant, on)
}
func (c *fakeConsole) Notice(_ context.Context, kind, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.noChat {
		return false
	}
	c.notices = append(c.notices, kind+": "+text)
	return true
}

func TestConsolePermissionsAndSettings(t *testing.T) {
	f := newFixture(t)
	fc := &fakeConsole{}
	f.svc.SetConsole(fc)
	// A new install: approving one action lets only that one through.
	if len(fc.grant) != 1 || fc.grant[0] {
		t.Fatalf("settings applied at start: %v", fc.grant)
	}
	f.addWorkspace(Kiro, "my-app", f.plainFolder("my-app"), KindGit)
	f.addWorkspace(Kiro, "notes", f.plainFolder("notes"), KindPlain)
	p := newPage(t, f)
	p.open()

	var v ConsoleView
	resp, b := p.do(http.MethodGet, "/api/console", nil)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &v) != nil {
		t.Fatalf("console: %d %s", resp.StatusCode, b)
	}
	if len(v.Folders) != 2 || len(v.Perms) != 4 || v.Global.RoundGrant {
		t.Fatalf("console view %+v", v)
	}
	var git, plain FolderPerms
	for _, fp := range v.Folders {
		if fp.Kind == KindGit {
			git = fp
		} else {
			plain = fp
		}
	}
	if e := p.action(ActionRequest{Action: "perm", Args: map[string]string{"root_id": itoa(git.RootID), "key": task.PermPush, "allowed": "1"}}); e != "" {
		t.Fatalf("allow push: %s", e)
	}
	if e := p.action(ActionRequest{Action: "perm", Args: map[string]string{"root_id": itoa(plain.RootID), "key": task.PermPush, "allowed": "1"}}); !strings.Contains(e, "普通文件夹") {
		t.Fatalf("push on a plain folder: %q", e)
	}
	if e := p.action(ActionRequest{Action: "perm", Args: map[string]string{"root_id": itoa(plain.RootID), "key": task.PermDependency, "allowed": "1"}}); e != "" {
		t.Fatalf("dependency on a plain folder: %s", e)
	}
	if e := p.action(ActionRequest{Action: "perm", Args: map[string]string{"root_id": itoa(git.RootID), "key": "deploy", "allowed": "1"}}); e == "" {
		t.Fatal("unknown permission accepted")
	}
	if len(fc.notices) != 2 || !strings.Contains(fc.notices[0], "放开了「my-app」的「推送当前分支、开 PR」") {
		t.Fatalf("notices %v", fc.notices)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "round_grant", "value": "0"}}); e != "" {
		t.Fatal(e)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "approval_wait", "value": "10"}}); e == "" {
		t.Fatal("the removed approval wait setting was accepted")
	}
	if fc.grant[len(fc.grant)-1] {
		t.Fatal("round grant not turned off")
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "full_access", "value": "1"}}); e != "" {
		t.Fatal(e)
	}
	if !f.svc.Settings().FullAccess || !strings.Contains(fc.notices[len(fc.notices)-1], "「完全权限（Kiro）」改成了：开") {
		t.Fatalf("full access %v, notices %v", f.svc.Settings().FullAccess, fc.notices)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "full_access", "value": "0"}}); e != "" || f.svc.Settings().FullAccess {
		t.Fatalf("full access off: %q", e)
	}
	// 严格模式 is off by default (「和 IDE 一样」) and can be turned on.
	if f.svc.Settings().Strict {
		t.Fatal("strict mode on by default")
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "strict", "value": "1"}}); e != "" || !f.svc.Settings().Strict ||
		!strings.Contains(fc.notices[len(fc.notices)-1], "「严格模式（Kiro）」改成了：开") {
		t.Fatalf("strict on: %q %v", e, fc.notices)
	}
	// A group of 「和 IDE 一样」's list turned to 直接做, and back.
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "allow_sudo", "value": "1"}}); e != "" || !f.svc.Settings().Allow["sudo"] {
		t.Fatalf("allow sudo: %q %v", e, f.svc.Settings().Allow)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "allow_sudo", "value": "0"}}); e != "" || f.svc.Settings().Allow["sudo"] {
		t.Fatalf("sudo back: %q %v", e, f.svc.Settings().Allow)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "allow_credential", "value": "1"}}); e == "" {
		t.Fatal("passwords and keys were turned to 直接做")
	}
	resp, b = p.do(http.MethodGet, "/api/console", nil)
	_ = json.Unmarshal(b, &v)
	if v.Global.RoundGrant {
		t.Fatalf("global after %+v", v.Global)
	}
	for _, fp := range v.Folders {
		if fp.RootID == git.RootID && !fp.Allowed[task.PermPush] {
			t.Fatalf("push not shown allowed %+v", fp)
		}
	}
	// Settings survive a restart and are applied again.
	f.reopen()
	fc2 := &fakeConsole{}
	f.svc.SetConsole(fc2)
	if len(fc2.grant) != 1 || fc2.grant[0] {
		t.Fatalf("after restart %v", fc2.grant)
	}
	var av AuditView
	p = newPage(t, f)
	p.open()
	resp, b = p.do(http.MethodGet, "/api/console/audit?filter=settings", nil)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &av) != nil || len(av.Rows) != 8 {
		t.Fatalf("audit: %d %s", resp.StatusCode, b)
	}
	resp, b = p.do(http.MethodGet, "/api/console/audit.csv?filter=settings", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), "setting_changed") || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("csv: %d %s", resp.StatusCode, b)
	}
}

func TestConsoleApproveStopAndTest(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	p.open()
	if e := p.action(ActionRequest{Action: "approve", Args: map[string]string{"approval_id": "5", "decision": "approved"}}); !strings.Contains(e, "后台还没准备好") {
		t.Fatalf("without a backend: %q", e)
	}
	fc := &fakeConsole{}
	f.svc.SetConsole(fc)
	if e := p.action(ActionRequest{Action: "approve", Args: map[string]string{"approval_id": "5", "decision": "approved"}}); e != "" {
		t.Fatal(e)
	}
	if e := p.action(ActionRequest{Action: "approve", Args: map[string]string{"approval_id": "99", "decision": "declined"}}); !strings.Contains(e, "已经处理过了：已同意") {
		t.Fatalf("already decided: %q", e)
	}
	if e := p.action(ActionRequest{Action: "stop_task", Args: map[string]string{"task_id": "3"}}); e != "" {
		t.Fatal(e)
	}
	if e := p.action(ActionRequest{Action: "test_notify"}); e != "" {
		t.Fatal(e)
	}
	if len(fc.decisions) != 2 || len(fc.stops) != 1 || fc.stops[0] != 3 || len(fc.notices) != 1 {
		t.Fatalf("calls %+v", fc)
	}
	fc.noChat = true
	if e := p.action(ActionRequest{Action: "test_notify"}); !strings.Contains(e, "还没有可以发通知的私聊") {
		t.Fatalf("no chat: %q", e)
	}
	// Writes need the CSRF token; reads need the session.
	resp, _ := p.do(http.MethodPost, "/api/action", ActionRequest{Action: "approve", Args: map[string]string{"approval_id": "5"}}, withCSRF(""))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("approve without csrf: %d", resp.StatusCode)
	}
	resp, _ = p.do(http.MethodGet, "/api/console", nil, withCookie(&http.Cookie{Name: SessionCookie, Value: "nope"}))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("console without a session: %d", resp.StatusCode)
	}
	_ = time.Second
}

// addWorkspace inserts a live workspace with one folder of kind.
func (f *fixture) addWorkspace(exec, name, dir, kind string) {
	f.t.Helper()
	res, err := f.db.Exec(`INSERT INTO workspace (executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (?, ?, '', 'plain', 'plain', '', 0)`, exec, name)
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	branch := any(nil)
	if kind == KindGit {
		branch = "main"
	}
	if _, err := f.db.Exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
		VALUES (?, 0, ?, ?, ?, 0)`, id, dir, kind, branch); err != nil {
		f.t.Fatal(err)
	}
}

// doctorConsole is a backend with the health check.
type doctorConsole struct {
	fakeConsole
	runs, rechecks int
}

func (c *doctorConsole) RecheckHealth(context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rechecks++
}

func (c *doctorConsole) Doctor(context.Context) []doctor.Finding {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs++
	return []doctor.Finding{{Level: doctor.OK, Name: "后台", Text: "正在运行"},
		{Level: doctor.Fail, Name: "执行器 Kiro", Text: "没有登录", Hint: "重新登录一次", Action: doctor.ActLogin}}
}

func (c *doctorConsole) Health(context.Context) []doctor.Finding {
	return []doctor.Finding{{Level: doctor.Warn, Name: "电源", Text: "在用电池，电量 40%"}}
}

// 「一键体检」 runs the backend's check and the console shows its result;
// the overview carries the model services and power. A backend without a
// check refuses it.
func TestConsoleDoctor(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	p.open()
	f.svc.SetConsole(&fakeConsole{})
	if e := p.action(ActionRequest{Action: "doctor"}); !strings.Contains(e, "后台还没准备好") {
		t.Fatalf("without a check: %q", e)
	}
	dc := &doctorConsole{}
	f.svc.SetConsole(dc)
	v, err := f.svc.Console(context.Background())
	if err != nil || v.Doctor != nil || len(v.Health) != 1 || v.Health[0].Name != "电源" {
		t.Fatalf("before: %+v %v", v, err)
	}
	if e := p.action(ActionRequest{Action: "doctor"}); e != "" {
		t.Fatal(e)
	}
	v, _ = f.svc.Console(context.Background())
	if dc.runs != 1 || v.Doctor == nil || !v.Doctor.Failed || len(v.Doctor.Findings) != 2 || v.Doctor.Findings[1].Action != doctor.ActLogin || v.Doctor.At == 0 {
		t.Fatalf("after: %+v", v.Doctor)
	}
	// The overview's 「再查一次」 checks the model services again now.
	if e := p.action(ActionRequest{Action: "health_recheck"}); e != "" || dc.rechecks != 1 {
		t.Fatalf("recheck: %q, %d", e, dc.rechecks)
	}
}

// 「Kiro 额度」 shows only with a Kiro line: the last read, or 查不到.
func TestConsoleQuota(t *testing.T) {
	var u *kirousage.Usage
	f := newFixture(t, func(f *fixture) { f.cfg.Usage = func() (*kirousage.Usage, error) { return u, nil } })
	if v, _ := f.svc.Console(context.Background()); v.Quota != nil {
		t.Fatalf("no Kiro line: %+v", v.Quota)
	}
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at) VALUES (1, 'lark', 'lark', 'app', 'kc', 'o', 'c', 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'kiro', '/x/kiro-cli', '3.8.2', '', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, line_state, updated_at) VALUES (1, 1, 1, 1, 'active', 0)`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := f.svc.Console(context.Background()); v.Quota == nil || v.Quota.Known {
		t.Fatalf("not read yet: %+v", v.Quota)
	}
	u = &kirousage.Usage{Used: 9577.55, Limit: 10000, Plan: "KIRO POWER", Reset: time.Unix(1798761600, 0), At: time.Now()}
	if v, _ := f.svc.Console(context.Background()); v.Quota == nil || !v.Quota.Known || v.Quota.Limit != 10000 || v.Quota.Reset != 1798761600000 {
		t.Fatalf("read: %+v", v.Quota)
	}
}

// 「更多设置」: the handoff (on by default), the automatic model choice
// (on by default, like kiro-bridge), how many at once (3 by default, or no limit) and the
// daily status's hour are saved and shown.
func TestConsoleMoreSettings(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	p.open()
	f.svc.SetConsole(&fakeConsole{})
	v, _ := f.svc.Console(context.Background())
	if g := v.Global; !g.Handoff || !g.AutoModel || g.MaxRuns != 3 || g.DailyHour != 9 {
		t.Fatalf("defaults %+v", g)
	}
	for k, val := range map[string]string{"handoff": "0", "auto_model": "0", "max_runs": "-1", "daily_hour": "20"} {
		if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": k, "value": val}}); e != "" {
			t.Fatalf("%s: %s", k, e)
		}
	}
	st := f.svc.Settings()
	if !st.NoHandoff || !st.NoAutoModel || st.Parallel() != 0 || st.Daily() != 20 {
		t.Fatalf("saved %+v", st)
	}
	if v, _ := f.svc.Console(context.Background()); v.Global.MaxRuns != -1 {
		t.Fatalf("shown %+v", v.Global)
	}
	for k, val := range map[string]string{"max_runs": "7", "daily_hour": "3"} {
		if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": k, "value": val}}); e == "" {
			t.Fatalf("%s=%s accepted", k, val)
		}
	}
}

// 「复用 Kiro IDE 的登录」 in 更多设置: shown when the Mac has an IDE login;
// turning it on syncs at once.
func TestConsoleIDELogin(t *testing.T) {
	il := &fakeIDE{present: true, status: kiroauth.Synced}
	f := newFixture(t, func(f *fixture) { f.cfg.IDELogin = il })
	p := newPage(t, f)
	p.open()
	f.svc.SetConsole(&fakeConsole{})
	if v, _ := f.svc.Console(context.Background()); !v.Global.IDEPresent || v.Global.IDELogin {
		t.Fatalf("before %+v", v.Global)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "ide_login", "value": "1"}}); e != "" {
		t.Fatal(e)
	}
	if !f.svc.Settings().KiroIDELogin || il.calls != 1 {
		t.Fatalf("on: %+v syncs %d", f.svc.Settings(), il.calls)
	}
	il.present = false
	f.svc.state.update(func(p *persisted) { p.Settings.KiroIDELogin = false })
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "ide_login", "value": "1"}}); e == "" {
		t.Fatal("turned on without an IDE login")
	}
}
