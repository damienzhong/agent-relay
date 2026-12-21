package setup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/kiroauth"
)

// Detection finds the fake CLIs in the configured locations and the
// recorded PATH, shows their real paths and versions, and accepts only
// verified versions.
func TestDetectFindsFakeCLIs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	link := filepath.Join(f.root, "links", "kiro-cli")
	mustDir(t, filepath.Dir(link))
	if err := os.Symlink(filepath.Join(f.bin, "kiro-cli"), link); err != nil {
		t.Fatal(err)
	}
	f.svc.cfg.Locations = map[string][]string{Kiro: {link}, Codex: {filepath.Join(f.root, "nowhere", "codex")}}
	if _, err := f.svc.recordLoginShell(ctx); err != nil {
		t.Fatal(err)
	}
	k := f.svc.Detect(ctx, Kiro)
	if b := k.Best(); b == nil || b.Path != link || b.RealPath != filepath.Join(f.bin, "kiro-cli") || b.Version != "3.8.2" || !b.Verified || b.Source != "official" {
		t.Fatalf("kiro: %+v", k)
	}
	if len(k.Found) != 1 {
		t.Fatalf("the same binary through the PATH must not be listed twice: %+v", k.Found)
	}
	c := f.svc.Detect(ctx, Codex)
	if b := c.Best(); b == nil || b.Source != "path" || b.Version != "0.174.0" || !b.Verified {
		t.Fatalf("codex found through the recorded PATH: %+v", c)
	}
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), kiroScript(f.cli, "3.7.0"))
	if b := f.svc.Detect(ctx, Kiro).Best(); b == nil || b.Verified || b.Version != "3.7.0" {
		t.Fatalf("an unverified version must not be accepted: %+v", b)
	}
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.do(ActionRequest{Action: "check", Step: stepInstall})
	s := f.step(stepInstall)
	if s.Done || s.Result.Failure() == nil || s.Result.Failure().Code != "version_unverified" {
		t.Fatalf("install step with 3.7.0: %+v", s.Result)
	}
}

// With exactly one executor installed and logged in it is chosen; with
// two the owner chooses.
func TestOnlyReadyExecutorIsChosen(t *testing.T) {
	f := newFixture(t)
	f.login(Codex, true)
	f.do(ActionRequest{Action: "check", Step: stepAI})
	if f.svc.flow().Executor != Codex {
		t.Fatalf("flow executor %q, want codex (the only one logged in)", f.svc.flow().Executor)
	}
	g := newFixture(t)
	g.login(Codex, true)
	g.login(Kiro, true)
	g.do(ActionRequest{Action: "check", Step: stepAI})
	if g.svc.flow().Executor != "" {
		t.Fatalf("two ready executors must be left to the owner, got %q", g.svc.flow().Executor)
	}
}

// `kiro-cli login` runs on a pseudo-terminal; the step checks with whoami
// once it ends.
func TestLoginRunsOnPseudoTerminal(t *testing.T) {
	f := newFixture(t)
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.settled()
	if s := f.step(stepLogin); s.Done || s.Result == nil || s.Result.Failure().Code != "not_logged_in" {
		t.Fatalf("before login: %+v", s.Result)
	}
	f.do(ActionRequest{Action: "act", Step: stepLogin, Value: "login"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if code := f.svc.waitLogin(ctx, Kiro); code != 0 {
		t.Fatalf("login exit %d", code)
	}
	b, err := os.ReadFile(filepath.Join(f.cli, "kiro-login-terminal"))
	if err != nil || strings.TrimSpace(string(b)) != "tty" {
		t.Fatalf("login did not run on a terminal: %q %v", b, err)
	}
	f.wait()
	s := f.step(stepLogin)
	// The note says how it is logged in, not the CLI's own line.
	if !s.Done || !s.Result.Passed() || s.Result.Note != "已登录" {
		t.Fatalf("after login: done=%v %+v", s.Done, s.Result)
	}
}

// The model list comes from kiro-cli; entries that are not plain values
// are dropped.
func TestModelListAndEfforts(t *testing.T) {
	ms, err := parseModels([]byte(`{"models":[{"model_id":"claude-haiku-5.5","model_name":"Haiku"},{"model_id":"-x"}]}`))
	if err != nil || len(ms) != 1 || ms[0].ID != "claude-haiku-5.5" {
		t.Fatalf("object form: %+v %v", ms, err)
	}
	if _, err := parseModels([]byte("not json")); err == nil {
		t.Fatal("text output must be an error")
	}
	f := newFixture(t)
	f.login(Kiro, true)
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.settled()
	s := f.step(stepModel)
	data := s.Data.(map[string]any)
	models := data["models"].([]Model)
	if len(models) != 1 || models[0].ID != "claude-haiku-5.5" {
		t.Fatalf("models: %+v", models)
	}
	if strings.Join(data["efforts"].([]string), ",") != "low,medium,high,xhigh,max" {
		t.Fatalf("efforts: %v", data["efforts"])
	}
	if !strings.Contains(data["habits"].(string), "MCP") || !strings.Contains(data["habits"].(string), "steering") {
		t.Fatalf("habits note: %v", data["habits"])
	}
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "ack", Step: stepModel, Args: map[string]string{"effort": "turbo"}}); err == nil {
		t.Fatal("an effort outside the list must be refused")
	}
}

func tarGz(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	tw.Write(body)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// One-click install downloads from the configured source (a local fake
// server here), checks SHA-256 and installs into tools/; a mismatch
// installs nothing.
func TestInstallChecksSHA256(t *testing.T) {
	archive := tarGz(t, "codex-aarch64-apple-darwin", []byte("#!/bin/sh\necho 'codex-cli 0.174.0'\n"))
	sum := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive) }))
	defer srv.Close()
	src := InstallSource{Version: "0.174.0", URL: srv.URL + "/codex.tar.gz", Format: "tar.gz", Member: "codex-aarch64-apple-darwin"}

	bad := src
	bad.SHA256 = strings.Repeat("0", 64)
	f := newFixture(t, func(f *fixture) {
		f.cfg.Locations = map[string][]string{Kiro: nil, Codex: nil}
		f.cfg.Install = map[string]InstallSource{Codex: bad}
		f.cfg.Shell = filepath.Join(f.bin, "no-shell")
	})
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Codex})
	f.do(ActionRequest{Action: "act", Step: stepInstall, Value: "install"})
	s := f.step(stepInstall)
	if s.Result == nil || s.Result.Failure() == nil || s.Result.Failure().Code != "hash_mismatch" || s.Done {
		t.Fatalf("mismatch: %+v", s.Result)
	}
	if m, _ := filepath.Glob(filepath.Join(f.data, "tools", "codex", "*", "*")); len(m) != 0 {
		t.Fatalf("a refused download left files: %v", m)
	}
	if b := f.svc.Detect(context.Background(), Codex).Best(); b != nil {
		t.Fatalf("nothing should be found after a refused install: %+v", b)
	}

	good := src
	good.SHA256 = hex.EncodeToString(sum[:])
	f.svc.cfg.Install = map[string]InstallSource{Codex: good}
	f.do(ActionRequest{Action: "act", Step: stepInstall, Value: "install"})
	s = f.step(stepInstall)
	if !s.Done || !s.Result.Passed() {
		t.Fatalf("install: %+v", s.Result)
	}
	b := f.svc.Detect(context.Background(), Codex).Best()
	want := filepath.Join(f.data, "tools", "codex", "0.174.0", "codex")
	if b == nil || b.RealPath != want || b.Source != "tools" || !b.Verified {
		t.Fatalf("installed codex: %+v, want %s", b, want)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".zprofile")); err == nil {
		t.Fatal("install touched a shell profile")
	}
}

func TestInstallSourceMustBePinnedAndChecked(t *testing.T) {
	for name, src := range map[string]InstallSource{
		"no hash":            {Version: "0.174.0", URL: "https://example.invalid/c.tar.gz", Format: "tar.gz", Member: "codex"},
		"unverified version": {Version: "0.200.0", URL: "https://example.invalid/c.tar.gz", SHA256: strings.Repeat("a", 64), Format: "tar.gz", Member: "codex"},
		"plain http":         {Version: "0.174.0", URL: "http://example.invalid/c.tar.gz", SHA256: strings.Repeat("a", 64), Format: "tar.gz", Member: "codex"},
		"escaping member":    {Version: "0.174.0", URL: "https://example.invalid/c.tar.gz", SHA256: strings.Repeat("a", 64), Format: "tar.gz", Member: "../codex"},
	} {
		if src.Offered(Codex) {
			t.Errorf("%s: offered", name)
		}
	}
	for _, src := range DefaultInstall() {
		if src.SHA256 != "" {
			t.Fatal("default sources must get their SHA-256 from the official release, not from this code")
		}
	}
}

func TestLoginShellRecordsPathAndLang(t *testing.T) {
	f := newFixture(t)
	path, err := f.svc.recordLoginShell(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := f.svc.Settings()
	if path != f.bin+":/usr/bin:/bin" || st.LoginPath != path || st.Lang != "zh_CN.UTF-8" {
		t.Fatalf("recorded %q / %+v", path, st)
	}
}

type fakeIDE struct {
	present bool
	status  kiroauth.Status
	calls   int
}

func (i *fakeIDE) Present() bool { return i.present }

func (i *fakeIDE) Sync(context.Context) (kiroauth.Result, error) {
	i.calls++
	return kiroauth.Result{Status: i.status}, nil
}

// 「复用 Kiro IDE 登录」 is off until the owner turns it on; then every
// login check syncs first, and an IDE that is not logged in says so.
func TestKiroIDELoginReuse(t *testing.T) {
	ide := &fakeIDE{present: true, status: kiroauth.IDENotLoggedIn}
	f := newFixture(t, func(f *fixture) { f.cfg.IDELogin = ide })
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	s := f.step(stepLogin)
	if d := s.Data.(map[string]any)["ide"].(map[string]bool); !d["present"] || d["enabled"] {
		t.Fatalf("ide option %+v", d)
	}
	if ide.calls != 0 || f.svc.Settings().KiroIDELogin {
		t.Fatal("the IDE login was used before the owner turned it on")
	}
	f.do(ActionRequest{Action: "act", Step: stepLogin, Value: "use_ide"})
	if s := f.step(stepLogin); ide.calls != 1 || s.Result.Failure() == nil || s.Result.Failure().Code != "ide_not_logged_in" {
		t.Fatalf("calls %d result %+v", ide.calls, s.Result)
	}
	ide.status = kiroauth.Synced
	f.login(Kiro, true)
	f.do(ActionRequest{Action: "check", Step: stepLogin})
	if s := f.step(stepLogin); !s.Done || ide.calls != 2 || !f.svc.Settings().KiroIDELogin {
		t.Fatalf("after sync: done=%v calls=%d", s.Done, ide.calls)
	}
	f.do(ActionRequest{Action: "act", Step: stepLogin, Value: "ide_off"})
	if f.svc.Settings().KiroIDELogin {
		t.Fatal("turning the option off did not stick")
	}
}

// The login check says how the CLI is logged in, in everyday words, and
// never shows the CLI's own output (the company's sign-in address, part of
// an API key): R4.3. The email is shown on its own, parsed from the
// 「Email:」 line. The walkthrough found kiro-cli whoami's
// first line on the login step twice.
func TestLoginNoteIsAnAccountKind(t *testing.T) {
	for line, want := range map[string]string{
		"Logged in with IAM Identity Center (https://d-0000000000.awsapps.com/start/)": "用公司账号（IAM Identity Center）登录",
		"Logged in with Builder ID":                    "用 AWS Builder ID 登录",
		"Logged in using ChatGPT":                      "用 ChatGPT 账号登录",
		"Logged in using an API key - sk-proj-***ABCD": "用 API key 登录",
		"Logged in as tester@example.invalid":          "已登录",
	} {
		if got := accountKind(line); got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
	f := newFixture(t)
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), strings.Replace(kiroScript(f.cli, "3.8.2"),
		`echo "Logged in as tester@example.invalid"`,
		`echo "Logged in with IAM Identity Center (https://d-0000000000.awsapps.com/start/)"; echo "Email: tester@example.invalid"`, 1))
	f.walkToWorkspace()
	v := f.settled()
	s := findStep(v, stepLogin)
	if s.Result == nil || !s.Result.Passed() || s.Result.Note != "用公司账号（IAM Identity Center）登录" {
		t.Fatalf("login step: %+v", s.Result)
	}
	b, _ := json.Marshal(v)
	for _, raw := range []string{"awsapps", "Logged in", "Email:"} {
		if strings.Contains(string(b), raw) {
			t.Fatalf("the page state carries the CLI's output %q", raw)
		}
	}
	// The first screen names the account by its email (简化版第一屏「Kiro ·
	// 邮箱」), taken from the 「Email:」 line alone.
	if !strings.Contains(string(b), `"tester@example.invalid"`) {
		t.Fatal("the page state does not name the account by its email")
	}
}

// Without a download source 「一键安装」 is not offered, and nothing on the
// install step sends the owner to it (the walkthrough found the how-to and
// the fixes pointing at the missing button).
func TestInstallTextsWithoutOneClick(t *testing.T) {
	f := newFixture(t)
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), kiroScript(f.cli, "3.7.0"))
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.settled()
	f.do(ActionRequest{Action: "check", Step: stepInstall})
	s := f.step(stepInstall)
	b, _ := json.Marshal(s)
	if s.Result == nil || s.Result.Passed() || strings.Contains(string(b), "一键安装") {
		t.Fatalf("install step without a source: %s", b)
	}
	var fix *Fix
	for _, it := range s.Result.Items {
		if it.Status == Fail {
			fix = it.Fix
		}
	}
	if fix == nil || !strings.Contains(fix.Text, "3.8.2") || !strings.Contains(fix.Text, "选择可执行文件") {
		t.Fatalf("the fix should name the verified version and the other way: %+v", fix)
	}
}

// The install and login steps show the chosen executor's own results: after
// Kiro was checked, choosing Codex (another line, or a change of mind)
// checks Codex. The walkthrough found Codex's login step showing Kiro's
// ✓ with no check button and 继续 disabled.
func TestAIStepsCheckTheChosenExecutor(t *testing.T) {
	f := newFixture(t)
	f.login(Kiro, true)
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.settled()
	f.do(ActionRequest{Action: "check", Step: stepInstall})
	if s := f.step(stepLogin); s.Result == nil || !s.Result.Passed() {
		t.Fatalf("Kiro login: %+v", s.Result)
	}
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Codex})
	f.settled()
	if s := f.step(stepLogin); s.Result == nil || s.Result.Passed() || s.Result.Failure().Code != "not_logged_in" {
		t.Fatalf("Codex is not logged in, the login step shows %+v", s.Result)
	}
	s := f.step(stepInstall)
	b, _ := json.Marshal(s.Result)
	if strings.Contains(string(b), "Kiro") || strings.Contains(string(b), "kiro-cli") {
		t.Fatalf("Codex's install step shows Kiro's result: %s", b)
	}
}

// A check that ends after the owner chose another executor does not land
// on the other executor's step (the walkthrough found Kiro's login result
// on Codex's step after switching while Kiro's check still ran).
func TestSlowCheckDoesNotLandOnTheOtherExecutor(t *testing.T) {
	f := newFixture(t)
	f.login(Kiro, true)
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), strings.Replace(kiroScript(f.cli, "3.8.2"), "whoami) ", "whoami) sleep 1; ", 1))
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepIM, Value: "lark"})
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.view() // starts Kiro's login check, which takes a second
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Codex})
	f.settled()
	if s := f.step(stepLogin); s.Result == nil || s.Result.Passed() || s.Result.Failure().Code != "not_logged_in" {
		t.Fatalf("Codex is not logged in, the login step shows %+v", s.Result)
	}
}

// Picking another program for the same executor drops the login result of
// the one found before (the walkthrough picked a kiro-cli that is not
// logged in; the login step kept the other one's ✓, had no check button
// and 继续 stayed disabled).
func TestPickedExecutableChecksItsOwnLogin(t *testing.T) {
	f := newFixture(t)
	f.login(Kiro, true)
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.view()
	f.settled()
	if s := f.step(stepLogin); s.Result == nil || !s.Result.Passed() {
		t.Fatalf("the found kiro-cli is logged in: %+v", s.Result)
	}
	other := filepath.Join(t.TempDir(), "kiro-cli")
	writeScript(t, other, kiroScript(t.TempDir(), "3.8.2"))
	f.gui.set(func(g *fakeGUI) { g.exe = other })
	f.do(ActionRequest{Action: "act", Step: stepInstall, Value: "pick"})
	f.view()
	f.settled()
	if s := f.step(stepLogin); s.Result == nil || s.Result.Passed() || s.Result.Failure().Code != "not_logged_in" {
		t.Fatalf("the picked kiro-cli is not logged in, the login step shows %+v", s.Result)
	}
}

// A login check of the program found before that ends after the owner
// picked another one does not land on the picked one's login step (the
// walkthrough's slow whoami of the real kiro-cli showed ✓ for a picked
// kiro-cli that is not logged in).
func TestSlowLoginCheckDoesNotLandOnThePickedProgram(t *testing.T) {
	f := newFixture(t)
	f.login(Kiro, true)
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), strings.Replace(kiroScript(f.cli, "3.8.2"), "whoami) ", "whoami) sleep 1; ", 1))
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepIM, Value: "lark"})
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.view() // detects the found kiro-cli
	f.wait()
	f.view() // starts its login check, which takes a second
	if !f.svc.isRunning(stepLogin) {
		t.Fatal("no login check running")
	}
	other := filepath.Join(t.TempDir(), "kiro-cli")
	writeScript(t, other, kiroScript(t.TempDir(), "3.8.2"))
	f.gui.set(func(g *fakeGUI) { g.exe = other })
	f.do(ActionRequest{Action: "act", Step: stepInstall, Value: "pick"})
	f.view()
	f.settled()
	if s := f.step(stepLogin); s.Result == nil || s.Result.Passed() || s.Result.Failure().Code != "not_logged_in" {
		t.Fatalf("the picked kiro-cli is not logged in, the login step shows %+v", s.Result)
	}
}

// The Codex app comes inside ChatGPT.app with its own codex-cli
// (0.178.0-alpha.5 on 2026-12-16): it is one of the official locations,
// after the standalone ones, and its version is accepted.
func TestDetectFindsChatGPTCodex(t *testing.T) {
	home := "/Users/someone"
	locs := DefaultLocations(home)[Codex]
	want := []string{"/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex",
		home + "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"}
	if len(locs) < 2 || locs[len(locs)-2] != want[0] || locs[len(locs)-1] != want[1] || locs[0] != "/opt/homebrew/bin/codex" {
		t.Fatalf("codex locations %q", locs)
	}
	f := newFixture(t)
	ctx := context.Background()
	app := filepath.Join(f.root, "Applications", codexapp.ChatGPTApp)
	mustDir(t, filepath.Dir(app))
	writeScript(t, app, codexScript(f.cli, "0.178.0-alpha.5"))
	f.svc.cfg.Locations = map[string][]string{Kiro: nil, Codex: {filepath.Join(f.root, "nowhere", "codex"), app}}
	c := f.svc.Detect(ctx, Codex)
	var got *Detected
	for i := range c.Found {
		if c.Found[i].Path == app {
			got = &c.Found[i]
		}
	}
	if got == nil || got.Version != "0.178.0-alpha.5" || !got.Verified || got.Source != "official" {
		t.Fatalf("ChatGPT's codex: %+v", c)
	}
	if v := verifiedVersion(Codex); v != "0.174.0" {
		t.Errorf("the version to install is %s", v)
	}
}

// The PATH is the interactive login shell's (it reads ~/.zshrc, where
// ~/.local/bin is often added), the plain login shell's when that fails;
// RefreshLoginShell gives the folders already added that PATH.
func TestLoginShellInteractivePath(t *testing.T) {
	f := newFixture(t)
	local := filepath.Join(f.home, ".local", "bin")
	sh := filepath.Join(f.bin, "rcsh")
	writeScript(t, sh, fmt.Sprintf(`PATH=%q; LANG="zh_CN.UTF-8"
case "$1" in -ilc) PATH=%q:$PATH ;; esac
export PATH LANG
eval "$2"
`, f.bin+":/usr/bin:/bin", local))
	f.svc.cfg.Shell = sh
	if _, err := f.db.Exec(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES (40, 'kiro', 'p', '', 'plain', 'plain', '', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, login_path, added_at) VALUES (40, 0, '/x/p', 'plain', '/usr/bin:/bin', 0), (40, 1, '/x/q', 'plain', '/usr/bin:/bin', 0)`); err != nil {
		t.Fatal(err)
	}
	f.db.Exec(`UPDATE workspace_root SET removed_at=1 WHERE real_path='/x/q'`)
	f.svc.RefreshLoginShell(context.Background())
	want := local + ":" + f.bin + ":/usr/bin:/bin"
	if st := f.svc.Settings(); st.LoginPath != want {
		t.Fatalf("recorded %q, want %q", st.LoginPath, want)
	}
	var p, q string
	f.db.QueryRow(`SELECT login_path FROM workspace_root WHERE real_path='/x/p'`).Scan(&p)
	f.db.QueryRow(`SELECT login_path FROM workspace_root WHERE real_path='/x/q'`).Scan(&q)
	if p != want || q != "/usr/bin:/bin" {
		t.Fatalf("folders %q %q", p, q)
	}
	// The interactive shell fails: the login shell's PATH.
	writeScript(t, sh, fmt.Sprintf(`case "$1" in -ilc) exit 1 ;; esac
PATH=%q; export PATH
eval "$2"
`, f.bin+":/usr/bin"))
	if path, err := f.svc.recordLoginShell(context.Background()); err != nil || path != f.bin+":/usr/bin" {
		t.Fatalf("fallback %q %v", path, err)
	}
}
