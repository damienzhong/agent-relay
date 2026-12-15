package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/launchd"
	"agentrelay/internal/secret"
	"agentrelay/internal/wt"
)

// An install over an earlier one (install.sh, install-cli.sh, or the app
// opened from outside 「应用程序」) asks first: 升级，保留配置, 全新安装
// (the data directory is moved aside, not deleted) or 取消. Both ask the
// new program what is there (install-survey) and move the data aside with
// it (install-reset), so they say and do the same.

// survey is what install-survey reports.
type survey struct {
	// Apps are the AgentRelay.app copies installed: the two 「应用程序」
	// folders and the one the LaunchAgent starts, without --exclude.
	Apps []installedApp `json:"apps"`
	// Script: a script-mode program (install-cli.sh) is in the data
	// directory.
	Script     bool      `json:"script"`
	Background runningBG `json:"background"`
	Data       dataInfo  `json:"data"`
	// Text is all of it for a person, one item a line.
	Text string `json:"text"`
}

type installedApp struct {
	Path    string `json:"path"`
	Version string `json:"version"` // "" unknown
}

type runningBG struct {
	Running bool   `json:"running"`
	Version string `json:"version,omitempty"`
	Program string `json:"program,omitempty"`
}

type dataInfo struct {
	Dir    string `json:"dir"`
	Exists bool   `json:"exists"`
	// Lines say what the configuration has (chat apps, AI assistants,
	// workspaces, work sites, tasks), for a person.
	Lines []string `json:"lines,omitempty"`
}

// cmdInstallSurvey is `agentrelay install-survey [--json] [--exclude
// <app>]...`: read only, it changes nothing (the database is opened
// read-only, without migrations: the earlier version's own).
func (c *cli) cmdInstallSurvey(args []string) int {
	var asJSON bool
	var exclude multiFlag
	dir, ok := c.flags("install-survey", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&asJSON, "json", false, "输出 JSON（给 AgentRelay.app 用）")
		fs.Var(&exclude, "exclude", "不算作已装的 AgentRelay.app（这次要装的那份），可以写多次")
	})
	if !ok {
		return 2
	}
	s := c.survey(dir, exclude)
	if asJSON {
		b, _ := json.Marshal(s)
		c.printf("%s\n", b)
		return 0
	}
	c.printf("%s", s.Text)
	return 0
}

func (c *cli) home() string {
	if h := c.getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func (c *cli) survey(dir string, exclude []string) survey {
	home := c.home()
	system := c.getenv("AGENTRELAY_SYSTEM_APPS")
	if system == "" {
		system = "/Applications"
	}
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[cleanPath(e)] = true
	}
	s := survey{Apps: []installedApp{}}
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		key := cleanPath(p)
		if seen[key] || skip[key] {
			return
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			return
		}
		seen[key] = true
		s.Apps = append(s.Apps, installedApp{Path: p, Version: bundleVersion(p)})
	}
	add(filepath.Join(system, "AgentRelay.app"))
	add(filepath.Join(home, "Applications", "AgentRelay.app"))
	if prog := plistProgram(launchd.PlistPath(home)); strings.HasSuffix(prog, "/AgentRelay.app/Contents/MacOS/agentrelay") {
		add(strings.TrimSuffix(prog, "/Contents/MacOS/agentrelay"))
	}
	s.Script = fileExists(filepath.Join(dir, "bin", "agentrelay"))
	if r, err := c.call(dir, control.Request{Op: control.OpStatus}); err == nil && r.Status != nil {
		s.Background = runningBG{Running: true, Version: r.Status.Version, Program: r.Status.Executable}
	}
	s.Data = dataInfo{Dir: dir}
	if hasConfig(dir) {
		s.Data.Exists = true
		s.Data.Lines = configLines(dir)
	}
	s.Text = surveyText(s)
	return s
}

// hasConfig: dir holds a configuration, not just a folder an install made
// (install-cli.sh makes bin/ before anything else).
func hasConfig(dir string) bool {
	for _, f := range []string{app.DatabasePath(dir), filepath.Join(dir, secret.FileName), filepath.Join(dir, wt.ConfigFile)} {
		if fileExists(f) {
			return true
		}
	}
	return false
}

func cleanPath(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}

// bundleVersion is an AgentRelay.app's AgentRelayVersion (Info.plist, as
// build-app.sh writes it), "" when it has none.
var versionKey = regexp.MustCompile(`<key>AgentRelayVersion</key>\s*<string>([^<]*)</string>`)

func bundleVersion(appPath string) string {
	b, err := os.ReadFile(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	if m := versionKey.FindSubmatch(b); m != nil {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}

var programKey = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)

// plistProgram is the program the LaunchAgent definition starts.
func plistProgram(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if m := programKey.FindSubmatch(b); m != nil {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}

var (
	chatNames = map[string]string{"lark": "Lark", "dingtalk": "钉钉"}
	execNames = map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code"}
)

// configLines say what the data directory's configuration has. The
// database is the earlier version's: opened read-only and asked only what
// every version has; a question it cannot answer is left out.
func configLines(dir string) []string {
	var out []string
	if db := app.DatabasePath(dir); fileExists(db) {
		q := url.Values{}
		q.Set("mode", "ro")
		q.Add("_pragma", "busy_timeout(5000)")
		conn, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: db, RawQuery: q.Encode()}).String())
		if err == nil {
			defer conn.Close()
			out = append(out, dbLines(conn)...)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, wt.ConfigFile)); err == nil {
		var cfg wt.Config
		if json.Unmarshal(b, &cfg) == nil && (len(cfg.Sites) > 0 || len(cfg.Accounts) > 0) {
			out = append(out, fmt.Sprintf("工作站点：%d 个站点、%d 个账号", len(cfg.Sites), len(cfg.Accounts)))
		}
	}
	if len(out) == 0 {
		out = append(out, "还没有配置好的东西")
	}
	return out
}

func dbLines(conn *sql.DB) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out []string
	strs := func(query string) []string {
		rows, err := conn.QueryContext(ctx, query)
		if err != nil {
			return nil
		}
		defer rows.Close()
		var v []string
		for rows.Next() {
			var s string
			if rows.Scan(&s) == nil {
				v = append(v, s)
			}
		}
		return v
	}
	if chats := strs(`SELECT channel || ' ' || app_id FROM binding ORDER BY id`); len(chats) > 0 {
		var parts []string
		for _, c := range chats {
			ch, id, _ := strings.Cut(c, " ")
			name := chatNames[ch]
			if name == "" {
				name = ch
			}
			parts = append(parts, name+"（应用 "+id+"）")
		}
		out = append(out, "聊天工具："+strings.Join(parts, "、"))
	}
	if ex := strs(`SELECT DISTINCT executor FROM executor_profile ORDER BY id`); len(ex) > 0 {
		var parts []string
		for _, e := range ex {
			if n := execNames[e]; n != "" {
				e = n
			}
			parts = append(parts, e)
		}
		out = append(out, "AI 助手："+strings.Join(parts, "、"))
	}
	ws := strs(`SELECT name FROM workspace WHERE removed_at IS NULL ORDER BY id`)
	if ws == nil {
		ws = strs(`SELECT name FROM workspace ORDER BY id`)
	}
	if len(ws) > 0 {
		names := ws
		if len(names) > 3 {
			names = names[:3]
		}
		line := fmt.Sprintf("工作区：%d 个（%s", len(ws), strings.Join(names, "、"))
		if len(ws) > 3 {
			line += " 等"
		}
		out = append(out, line+"）")
	}
	var n int
	var last sql.NullInt64
	if conn.QueryRowContext(ctx, `SELECT COUNT(*), MAX(last_activity_at) FROM task`).Scan(&n, &last) == nil && n > 0 {
		line := fmt.Sprintf("任务：做过 %d 件", n)
		if last.Valid && last.Int64 > 0 {
			line += "，最近一次 " + time.UnixMilli(last.Int64).Format("2006-01-02 15:04")
		}
		out = append(out, line)
	}
	return out
}

func surveyText(s survey) string {
	var b strings.Builder
	for _, a := range s.Apps {
		v := a.Version
		if v == "" {
			v = "未知"
		}
		fmt.Fprintf(&b, "已装的 AgentRelay：%s（版本 %s）\n", a.Path, v)
	}
	if s.Script {
		fmt.Fprintf(&b, "已装的 AgentRelay：脚本模式的程序 %s\n", filepath.Join(s.Data.Dir, "bin", "agentrelay"))
	}
	if s.Background.Running {
		fmt.Fprintf(&b, "后台正在运行（版本 %s）\n", s.Background.Version)
	}
	if s.Data.Exists {
		fmt.Fprintf(&b, "现在的配置（%s）：\n", s.Data.Dir)
		for _, l := range s.Data.Lines {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}
	return b.String()
}

// cmdInstallReset is `agentrelay install-reset`, 全新安装: the data
// directory moves to a folder next to it, AgentRelay-旧配置-<date time>,
// and the new version starts from the setup page. The background must be
// stopped first (and the earlier version's `agentrelay cleanup` run).
// It prints where the configuration went.
func (c *cli) cmdInstallReset(args []string) int {
	dir, ok := c.flags("install-reset", args, nil)
	if !ok {
		return 2
	}
	if _, err := c.call(dir, control.Request{Op: control.OpPing}); !errors.Is(err, control.ErrNotRunning) {
		c.errorf("后台还在运行：先运行 agentrelay stop。\n")
		return 1
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		c.printf("没有以前的配置，不用挪。\n")
		return 0
	}
	dest := backupDir(dir, time.Now())
	if err := os.Rename(dir, dest); err != nil {
		c.errorf("没能把以前的配置挪到 %s：%v\n", dest, err)
		return 1
	}
	c.printf("%s\n", dest)
	return 0
}

// backupDir is where 全新安装 puts the data directory dir: next to it, a
// name no other backup has.
func backupDir(dir string, now time.Time) string {
	base := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-旧配置-"+now.Format("20060102-150405"))
	p := base
	for i := 2; fileExists(p); i++ {
		p = fmt.Sprintf("%s-%d", base, i)
	}
	return p
}

// multiFlag is a flag given several times.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
