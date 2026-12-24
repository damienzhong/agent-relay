package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
)

// Detected is one CLI found on the Mac.
type Detected struct {
	Executor string `json:"executor"`
	Path     string `json:"path"`      // where it was found
	RealPath string `json:"real_path"` // symbolic links resolved: what runs
	Version  string `json:"version,omitempty"`
	Verified bool   `json:"verified"`
	// Source is where the candidate came from: chosen (picked by the
	// owner), saved (an executor profile), official, tools (one-click
	// install) or path (the recorded login PATH).
	Source string `json:"source"`
	Error  string `json:"error,omitempty"` // the version could not be read
}

// Detection is what was found for one executor.
type Detection struct {
	Executor string     `json:"executor"`
	Found    []Detected `json:"found"`
	At       int64      `json:"at"`
}

// Best is the first verified CLI, else the first found, else nil.
func (d Detection) Best() *Detected {
	for i := range d.Found {
		if d.Found[i].Verified {
			return &d.Found[i]
		}
	}
	if len(d.Found) > 0 {
		return &d.Found[0]
	}
	return nil
}

// binName is the executable's file name.
func binName(exec string) string {
	switch exec {
	case Kiro:
		return "kiro-cli"
	case Claude:
		return "claude"
	}
	return "codex"
}

func displayName(exec string) string {
	switch exec {
	case Kiro:
		return "Kiro"
	case Claude:
		return "Claude Code"
	}
	return "OpenAI Codex"
}

// verifiedVersion is the first version that works, the one one-click
// install installs; every newer one is accepted too (isVerified).
func verifiedVersion(exec string) string {
	if exec == Kiro {
		return kiro.MinVersion
	}
	if exec == Claude {
		return claude.MinVersion
	}
	return codexapp.MinVersion
}

func isVerified(exec, version string) bool {
	switch exec {
	case Kiro:
		return kiro.Accepts(version)
	case Claude:
		return claude.Accepts(version)
	}
	return codexapp.Accepts(version)
}

// DefaultLocations are the official install locations: kiro-cli's
// installer writes ~/.local/bin; codex comes from Homebrew or npm, or
// with ChatGPT.app (the Codex app; after the standalone ones); Claude
// Code's native installer writes ~/.local/bin, npm and Homebrew the others.
func DefaultLocations(home string) map[string][]string {
	return map[string][]string{
		Kiro: {filepath.Join(home, ".local", "bin", "kiro-cli")},
		Codex: {"/opt/homebrew/bin/codex", "/usr/local/bin/codex", filepath.Join(home, ".local", "bin", "codex"),
			filepath.Join("/Applications", codexapp.ChatGPTApp), filepath.Join(home, "Applications", codexapp.ChatGPTApp)},
		Claude: {filepath.Join(home, ".local", "bin", "claude"), filepath.Join(home, ".claude", "local", "claude"),
			"/opt/homebrew/bin/claude", "/usr/local/bin/claude"},
	}
}

// toolsDir is where one-click install puts executors.
func (s *Service) toolsDir() string { return filepath.Join(s.cfg.DataDir, "tools") }

// candidates lists the places to look, in the design's order: the saved
// absolute path, the official locations, tools/ and the recorded PATH. A
// CLI the owner picked comes first.
func (s *Service) candidates(ctx context.Context, exec string) []Detected {
	var out []Detected
	add := func(path, source string) {
		if path != "" && filepath.IsAbs(path) {
			out = append(out, Detected{Executor: exec, Path: filepath.Clean(path), Source: source})
		}
	}
	s.state.read(func(p *persisted) {
		if c := p.Chosen[exec]; within(c, s.toolsDir()) {
			add(c, "tools")
		} else {
			add(c, "chosen")
		}
	})
	rows, err := s.db.QueryContext(ctx, `SELECT cli_path FROM executor_profile WHERE executor=? ORDER BY id DESC`, exec)
	if err == nil {
		for rows.Next() {
			var p string
			if rows.Scan(&p) == nil {
				add(p, "saved")
			}
		}
		rows.Close()
	}
	for _, p := range s.cfg.Locations[exec] {
		add(p, "official")
	}
	matches, _ := filepath.Glob(filepath.Join(s.toolsDir(), exec, "*", binName(exec)))
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	for _, p := range matches {
		add(p, "tools")
	}
	for _, dir := range filepath.SplitList(s.loginPath()) {
		add(filepath.Join(dir, binName(exec)), "path")
	}
	return out
}

// Detect looks for exec in every candidate location and reads the version
// of each distinct real binary.
func (s *Service) Detect(ctx context.Context, exec string) Detection {
	if s.Settings().LoginPath == "" {
		// The recorded PATH is one of the places to look; record it once
		// before the first detection.
		_, _ = s.recordLoginShell(ctx)
	}
	d := Detection{Executor: exec, At: s.nowMs()}
	seen := map[string]bool{}
	for _, c := range s.candidates(ctx, exec) {
		real, err := filepath.EvalSymlinks(c.Path)
		if err != nil {
			continue
		}
		fi, err := os.Stat(real)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 || seen[real] {
			continue
		}
		seen[real] = true
		c.RealPath = real
		c.Version, err = s.readVersion(ctx, exec, real)
		if err != nil {
			c.Error = "version_unreadable"
		}
		c.Verified = err == nil && isVerified(exec, c.Version)
		d.Found = append(d.Found, c)
	}
	s.mu.Lock()
	s.detect[exec] = d
	s.mu.Unlock()
	return d
}

func (s *Service) readVersion(ctx context.Context, exec, real string) (string, error) {
	if exec == Kiro {
		_, v, err := kiro.Resolve(ctx, real, s.envFor(Kiro))
		return v, err
	}
	if exec == Claude {
		_, v, err := claude.Resolve(real, s.envFor(Claude))
		return v, err
	}
	_, v, err := codexapp.Resolve(real)
	return v, err
}

// lastDetection is the latest Detect result for exec, if any.
func (s *Service) lastDetection(exec string) (Detection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.detect[exec]
	return d, ok
}

// LoginStatus is a login check: kiro-cli whoami or codex login status.
type LoginStatus struct {
	LoggedIn bool   `json:"logged_in"`
	Account  string `json:"account,omitempty"` // the CLI's first line, for the page
	Code     string `json:"code,omitempty"`    // not_logged_in, cli_failed
	// Email is the account's email when the CLI prints an 「Email:」 line
	// (kiro-cli whoami): the only part of its output the first screen
	// shows besides Account, so the owner sees which account works.
	Email string `json:"email,omitempty"`
}

// emailLine finds kiro-cli whoami's 「Email: <address>」.
var emailLine = regexp.MustCompile(`(?mi)^\s*email:\s*([^\s@]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24})\s*$`)

// CheckLogin runs the executor's own login check (R2.2, R2.5).
func (s *Service) CheckLogin(ctx context.Context, exec, real string) LoginStatus {
	if exec == Claude {
		return s.claudeLogin(ctx, real)
	}
	args := []string{"whoami"}
	if exec == Codex {
		real = codexapp.Current(real)
		args = []string{"login", "status"}
	}
	res, err := s.run(ctx, 30*time.Second, s.cfg.Home, real, args, s.envFor(exec))
	if err != nil {
		return LoginStatus{Code: "cli_failed"}
	}
	if res.Exit != 0 {
		return LoginStatus{Code: "not_logged_in"}
	}
	line := oneLine(res.Stdout, 120)
	if line == "" {
		line = oneLine(res.Stderr, 120)
	}
	ls := LoginStatus{LoggedIn: true, Account: accountKind(line)}
	if m := emailLine.FindStringSubmatch(res.Stdout); m != nil {
		ls.Email = m[1]
	}
	return ls
}

// claudeLogin reads `claude auth status --json`: loggedIn, and the email
// and how it logged in for the page.
func (s *Service) claudeLogin(ctx context.Context, real string) LoginStatus {
	res, err := s.run(ctx, 30*time.Second, s.cfg.Home, claude.Current(real), []string{"auth", "status", "--json"}, s.envFor(Claude))
	if err != nil {
		return LoginStatus{Code: "cli_failed"}
	}
	var st struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Email      string `json:"email"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &st) != nil {
		return LoginStatus{Code: "cli_failed"}
	}
	if !st.LoggedIn {
		return LoginStatus{Code: "not_logged_in"}
	}
	ls := LoginStatus{LoggedIn: true, Account: "已登录"}
	switch st.AuthMethod {
	case "claude.ai":
		ls.Account = "用 Claude 账号登录"
	case "console", "api_key", "apiKey":
		ls.Account = "用 Anthropic Console 登录"
	}
	if m := emailLine.FindStringSubmatch("Email: " + st.Email); m != nil {
		ls.Email = m[1]
	}
	return ls
}

// accountKind says in everyday words how the CLI is logged in, from the
// first line of kiro-cli whoami or codex login status. The line itself is
// raw tool output (the company's sign-in address, part of an API key) and
// never reaches the page (R4.3).
func accountKind(line string) string {
	l := strings.ToLower(line)
	for _, k := range []struct{ word, text string }{
		{"identity center", "用公司账号（IAM Identity Center）登录"},
		{"builder id", "用 AWS Builder ID 登录"},
		{"google", "用 Google 账号登录"},
		{"github", "用 GitHub 账号登录"},
		{"chatgpt", "用 ChatGPT 账号登录"},
		{"api key", "用 API key 登录"},
	} {
		if strings.Contains(l, k.word) {
			return k.text
		}
	}
	return "已登录"
}

// readiness is an executor's state on 「选 AI 助手」.
type readiness struct {
	Executor string    `json:"executor"`
	Name     string    `json:"name"`
	Found    *Detected `json:"found,omitempty"`
	LoggedIn bool      `json:"logged_in"`
	Ready    bool      `json:"ready"` // a verified version, logged in
	// Account is the login's account (email or organization) when known;
	// InstallURL the official install instructions. The first screen
	// fills them.
	Account    string `json:"account,omitempty"`
	InstallURL string `json:"install_url,omitempty"`
	// Recent marks the installed helper the owner used last on this Mac
	// (sessionDirs); the first screen selects it among the ready ones.
	Recent bool `json:"recent,omitempty"`
	// The console's 「AI 助手」: Verified, one of its profiles passed the
	// real run, so 「/codex 内容」 can use it without a line of its own;
	// Verifying, its 试跑 runs now; VerifyResult the last 试跑; InLine, a
	// line runs it.
	Verified     bool    `json:"verified,omitempty"`
	Verifying    bool    `json:"verifying,omitempty"`
	VerifyResult *Result `json:"verify_result,omitempty"`
	InLine       bool    `json:"in_line,omitempty"`
}

// readyState detects exec and checks its login.
func (s *Service) readyState(ctx context.Context, exec string) readiness {
	r := readiness{Executor: exec, Name: displayName(exec)}
	d := s.Detect(ctx, exec)
	if b := d.Best(); b != nil {
		r.Found = b
		if b.Verified {
			l := s.CheckLogin(ctx, exec, b.RealPath)
			r.LoggedIn = l.LoggedIn
			s.rememberLogin(exec, b.RealPath, l)
		}
	}
	r.Ready = r.Found != nil && r.Found.Verified && r.LoggedIn
	return r
}

// rememberLogin keeps the latest login check per CLI for the views.
func (s *Service) rememberLogin(exec, real string, l LoginStatus) {
	_ = s.record("login-status/"+exec+"/"+real, Result{At: s.nowMs(), Note: l.Account,
		Items: []Item{{ID: "login", Label: "已登录", Status: map[bool]Status{true: Pass, false: Fail}[l.LoggedIn], Code: l.Code, Detail: l.Email}}})
}

func (s *Service) loginKnown(exec, real string) (bool, bool) {
	r, ok := s.lastResult("login-status/" + exec + "/" + real)
	return ok && r.Passed(), ok
}

// ensureProfile returns the executor profile for exec at real, creating it
// on first use. Profiles are per CLI: another path or version is another
// profile, so a line keeps its verified one until a draft replaces it.
func (s *Service) ensureProfile(ctx context.Context, exec, real, version string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM executor_profile WHERE executor=? AND cli_path=? AND cli_version=?
		ORDER BY id DESC LIMIT 1`, exec, real, version).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO executor_profile (executor, cli_path, cli_version, home_dir, updated_at)
		VALUES (?, ?, ?, ?, ?)`, exec, real, version, s.homeDir(exec), s.nowMs())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}
