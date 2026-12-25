package setup

import (
	"bufio"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/gitrepo"
	"agentrelay/internal/team"
)

// 新建团队时读项目 (v7 第 7 步, 08-create): the console reads the folder
// itself, locally and without a model, and proposes what the team needs:
// what the project is and how it is built, the members, the project rules
// it found in its instruction files, and the work in progress (branches
// ahead of the main branch, plan documents). Only reads: no file is
// written, no command of the project is run, git is asked only for refs
// and logs.
const teamReadAPI = "/api/console/teams/read"

// ProjectRead is what the console found in a project folder.
type ProjectRead struct {
	Project string   `json:"project"`
	Name    string   `json:"name"`
	What    string   `json:"what"` // the README's first line
	Git     bool     `json:"git"`
	Branch  string   `json:"branch,omitempty"`
	Main    string   `json:"main,omitempty"`
	Files   int      `json:"files"`
	Stack   []string `json:"stack"`
	Dirs    []string `json:"dirs"`
	Cmds    []string `json:"cmds"`
	// Teams are the teams this project has already.
	Teams   []string     `json:"teams"`
	Members []ReadMember `json:"members"`
	Rules   []ReadRule   `json:"rules"`
	Work    []ReadWork   `json:"work"`
	Took    int64        `json:"took"` // milliseconds
}

// ReadMember is a proposed member; On: ticked by default.
type ReadMember struct {
	Name        string `json:"name"`
	Role        string `json:"role"`
	Tool        string `json:"tool"`
	Deliverable string `json:"deliverable"`
	Why         string `json:"why"`
	On          bool   `json:"on"`
}

// ReadRule is a rule found in an instruction file.
type ReadRule struct {
	Text   string `json:"text"`
	Source string `json:"source"`
	On     bool   `json:"on"`
}

// ReadWork is work in progress: a branch ahead of the main branch or a
// plan document.
type ReadWork struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Goal   string `json:"goal"` // the need it would become
	On     bool   `json:"on"`
}

func (s *Server) teamRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	out, err := s.svc.readProject(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// readProject reads project (an added folder, or one inside an added
// folder) for 新建团队.
func (s *Service) readProject(ctx context.Context, project string) (*ProjectRead, error) {
	start := time.Now()
	if !filepath.IsAbs(project) || filepath.Clean(project) != project {
		return nil, team.Invalid("请先选择项目。")
	}
	real, err := filepath.EvalSymlinks(project)
	if err != nil || real != project {
		return nil, team.Invalid("找不到这个项目目录，请检查后重试。")
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return nil, team.Invalid("找不到这个项目目录，请检查后重试。")
	}
	if !s.insideAdded(ctx, real) && !s.wasPicked(real) {
		return nil, team.Invalid("这个目录不在已添加的文件夹里。请先在「连接」里添加。")
	}
	p := &ProjectRead{Project: real, Name: filepath.Base(real), Stack: []string{}, Dirs: []string{}, Cmds: []string{}, Teams: []string{},
		Members: []ReadMember{}, Rules: []ReadRule{}, Work: []ReadWork{}}
	ts, err := team.List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.Project == real {
			p.Teams = append(p.Teams, t.Name)
		}
	}
	s.readFiles(p)
	s.readGit(ctx, p)
	p.Members = s.proposeMembers(ctx, p)
	p.Took = time.Since(start).Milliseconds()
	return p, nil
}

// insideAdded reports whether dir is an added project folder or inside one.
func (s *Service) insideAdded(ctx context.Context, dir string) bool {
	rows, err := s.db.QueryContext(ctx, `SELECT r.real_path FROM workspace_root r JOIN workspace w ON r.workspace_id=w.id WHERE w.removed_at IS NULL AND r.removed_at IS NULL`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var root string
		if rows.Scan(&root) == nil && (dir == root || strings.HasPrefix(dir, root+"/")) {
			return true
		}
	}
	return false
}

// skipDirs are not walked (dependencies, builds, caches).
var skipDirs = map[string]bool{".git": true, "node_modules": true, "build": true, "dist": true, "target": true, ".dart_tool": true, "Pods": true, ".gradle": true,
	"vendor": true, ".venv": true, "venv": true, "__pycache__": true, ".idea": true, ".next": true, "out": true, "DerivedData": true, ".hvigor": true, "oh_modules": true}

// stacks: a file at the top of the project and what it says.
var stacks = []struct{ file, stack string }{
	{"go.mod", "Go"}, {"pom.xml", "Java · Maven"}, {"build.gradle", "Java/Kotlin · Gradle"}, {"build.gradle.kts", "Kotlin · Gradle"},
	{"package.json", "Node.js"}, {"pubspec.yaml", "Flutter / Dart"}, {"Cargo.toml", "Rust"}, {"pyproject.toml", "Python"}, {"requirements.txt", "Python"},
	{"Gemfile", "Ruby"}, {"composer.json", "PHP"}, {"Package.swift", "Swift"}, {"docker-compose.yml", "Docker Compose"}, {"Dockerfile", "Docker"},
}

func (s *Service) readFiles(p *ProjectRead) {
	top, _ := os.ReadDir(p.Project)
	has := map[string]bool{}
	for _, e := range top {
		has[e.Name()] = true
		if e.IsDir() && !skipDirs[e.Name()] && !strings.HasPrefix(e.Name(), ".") && len(p.Dirs) < 10 {
			p.Dirs = append(p.Dirs, e.Name()+"/")
		}
	}
	// One level down too (app/pubspec.yaml, server/pom.xml, web/package.json).
	for _, st := range stacks {
		found := has[st.file]
		for _, d := range p.Dirs {
			if !found {
				if _, err := os.Lstat(filepath.Join(p.Project, d, st.file)); err == nil {
					found = true
				}
			}
		}
		if found && !contains(p.Stack, st.stack) {
			p.Stack = append(p.Stack, st.stack)
		}
	}
	for _, d := range append([]string{""}, p.Dirs...) {
		for _, x := range nodeStack(filepath.Join(p.Project, d, "package.json")) {
			if !contains(p.Stack, x) {
				p.Stack = append(p.Stack, x)
			}
		}
	}
	// Commands: the build files' usual ones, and the project's own scripts.
	add := func(c string) {
		if len(p.Cmds) < 8 && !contains(p.Cmds, c) {
			p.Cmds = append(p.Cmds, c)
		}
	}
	if has["Makefile"] {
		for _, t := range makeTargets(filepath.Join(p.Project, "Makefile")) {
			add("make " + t)
		}
	}
	if has["go.mod"] {
		add("go test ./...")
	}
	if has["mvnw"] {
		add("./mvnw test")
	} else if has["pom.xml"] {
		add("mvn test")
	}
	if has["gradlew"] {
		add("./gradlew test")
	}
	if has["pubspec.yaml"] {
		add("flutter test")
	}
	if has["package.json"] {
		for _, sc := range nodeScripts(filepath.Join(p.Project, "package.json")) {
			add("npm run " + sc)
		}
	}
	for _, d := range []string{"scripts", "tools"} {
		es, _ := os.ReadDir(filepath.Join(p.Project, d))
		for _, e := range es {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".sh") {
				add(d + "/" + e.Name())
			}
		}
	}
	p.What = readmeLine(p.Project)
	p.Rules = readRules(p.Project)
	// Files, up to a bound (a huge folder is not walked to the end).
	n := 0
	_ = filepath.WalkDir(p.Project, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != p.Project && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if n++; n >= 20000 {
			return fs.SkipAll
		}
		return nil
	})
	p.Files = n
	p.Work = append(p.Work, planDocs(p.Project)...)
}

// readText reads at most n bytes of a regular file (no links).
func readText(path string, n int64) string {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, n)
	k, _ := f.Read(b)
	s := string(b[:k])
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return s
}

func nodeStack(path string) []string {
	var pkg struct {
		Deps    map[string]string `json:"dependencies"`
		DevDeps map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal([]byte(readText(path, 256<<10)), &pkg) != nil {
		return nil
	}
	var out []string
	for _, f := range []struct{ dep, name string }{{"vue", "Vue"}, {"react", "React"}, {"next", "Next.js"}, {"vite", "Vite"}, {"svelte", "Svelte"}, {"express", "Express"}, {"typescript", "TypeScript"}} {
		if _, ok := pkg.Deps[f.dep]; ok {
			out = append(out, f.name)
		} else if _, ok := pkg.DevDeps[f.dep]; ok {
			out = append(out, f.name)
		}
	}
	return out
}

func nodeScripts(path string) []string {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal([]byte(readText(path, 256<<10)), &pkg) != nil {
		return nil
	}
	var out []string
	for _, k := range []string{"dev", "build", "test", "lint"} {
		if _, ok := pkg.Scripts[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

var makeTargetRE = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_-]*):`)

func makeTargets(path string) []string {
	var out []string
	for _, line := range strings.Split(readText(path, 64<<10), "\n") {
		if m := makeTargetRE.FindStringSubmatch(line); m != nil && len(out) < 3 && !contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// readmeLine is the README's title and first sentence.
func readmeLine(dir string) string {
	for _, n := range []string{"README.md", "README.zh-CN.md", "README", "readme.md"} {
		text := readText(filepath.Join(dir, n), 32<<10)
		if text == "" {
			continue
		}
		var title, first string
		inCode := false
		for _, line := range strings.Split(text, "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "```") {
				inCode = !inCode
				continue
			}
			if inCode || l == "" || strings.HasPrefix(l, "<") || strings.HasPrefix(l, "![") || strings.HasPrefix(l, "[!") || strings.HasPrefix(l, "|") || strings.HasPrefix(l, "---") {
				continue
			}
			if strings.HasPrefix(l, "#") {
				if title == "" {
					title = strings.TrimSpace(strings.TrimLeft(l, "# "))
				}
				continue
			}
			if first == "" {
				first = strings.TrimSpace(strings.TrimLeft(l, ">-* "))
				break
			}
		}
		out := title
		if first != "" {
			if out != "" {
				out += "："
			}
			out += first
		}
		return clipText(out, 120)
	}
	return ""
}

func clipText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n]) + "…"
	}
	return s
}

// ruleFiles are the instruction files the AI tools read in a project.
func ruleFiles(dir string) []string {
	out := []string{}
	for _, n := range []string{"AGENTS.md", "CLAUDE.md", ".cursorrules", "CONTRIBUTING.md"} {
		if fi, err := os.Lstat(filepath.Join(dir, n)); err == nil && fi.Mode().IsRegular() {
			out = append(out, n)
		}
	}
	for _, d := range []string{".kiro/steering", ".github"} {
		es, _ := os.ReadDir(filepath.Join(dir, d))
		for _, e := range es {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") && (d == ".kiro/steering" || e.Name() == "copilot-instructions.md") {
				out = append(out, d+"/"+e.Name())
			}
		}
	}
	return out
}

var ruleWordRE = regexp.MustCompile(`不要|不能|不许|禁止|必须|一律|只能|只用|先.+再|要先|务必|never|must|always|do not|don't`)

// readRules are the rule-like lines of the instruction files: bullet or
// numbered lines that say must, never or first-then, at most 12.
func readRules(dir string) []ReadRule {
	out := []ReadRule{}
	seen := map[string]bool{}
	for _, f := range ruleFiles(dir) {
		sc := bufio.NewScanner(strings.NewReader(readText(filepath.Join(dir, f), 128<<10)))
		inCode := false
		for sc.Scan() {
			l := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(l, "```") {
				inCode = !inCode
				continue
			}
			if inCode {
				continue
			}
			body := ""
			switch {
			case strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* "):
				body = l[2:]
			case len(l) > 3 && l[0] >= '0' && l[0] <= '9' && (strings.HasPrefix(l[1:], ". ") || strings.HasPrefix(l[1:], "、")):
				body = strings.TrimSpace(strings.TrimLeft(l[1:], ".、 "))
			default:
				continue
			}
			body = strings.NewReplacer("**", "", "`", "").Replace(body)
			if !ruleWordRE.MatchString(strings.ToLower(body)) || utf8.RuneCountInString(body) < 6 {
				continue
			}
			body = clipText(body, 100)
			if seen[body] {
				continue
			}
			seen[body] = true
			out = append(out, ReadRule{Text: body, Source: f, On: true})
			if len(out) >= 12 {
				return out
			}
		}
	}
	return out
}

var planNameRE = regexp.MustCompile(`(?i)^(plan|计划|方案)[-_ ]?.*\.md$`)

// planDocs are plan documents changed in the last 30 days, newest first.
func planDocs(dir string) []ReadWork {
	type doc struct {
		rel string
		at  time.Time
	}
	var docs []doc
	for _, d := range []string{"docs", "docs/plans", "plans", "."} {
		es, _ := os.ReadDir(filepath.Join(dir, d))
		for _, e := range es {
			if e.IsDir() || !planNameRE.MatchString(e.Name()) {
				continue
			}
			fi, err := e.Info()
			if err != nil || !fi.Mode().IsRegular() || time.Since(fi.ModTime()) > 30*24*time.Hour {
				continue
			}
			docs = append(docs, doc{filepath.Join(d, e.Name()), fi.ModTime()})
		}
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].at.After(docs[j].at) })
	var out []ReadWork
	for i, d := range docs {
		if i >= 3 {
			break
		}
		rel := filepath.Clean(d.rel)
		out = append(out, ReadWork{Title: "计划文档 " + rel, Detail: "最近改于 " + d.at.Format("01-02 15:04"),
			Goal: "接着做 " + rel + " 里的计划：先读一遍，看做到哪一步了，再按计划往下做。", On: false})
	}
	return out
}

// readGit reads the branch, the main branch and the local branches ahead
// of it, newest first (at most 5).
func (s *Service) readGit(ctx context.Context, p *ProjectRead) {
	if fi, err := os.Lstat(filepath.Join(p.Project, ".git")); err != nil || !fi.IsDir() {
		return
	}
	git, ok := s.findGit(ctx)
	if !ok {
		return
	}
	repo := gitrepo.Repo{Dir: p.Project, Git: git}
	out := func(args ...string) (string, bool) {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := repo.Command(c, false, []string{gitrepo.NoIndex}, args...)
		if s.observe != nil {
			s.observe(cmd.Path)
		}
		b, err := cmd.Output()
		return strings.TrimSpace(string(b)), err == nil
	}
	branches, ok := s.gitBranches(ctx, git, p.Project)
	if !ok {
		return
	}
	p.Git = true
	p.Branch, _ = out("symbolic-ref", "--short", "-q", "HEAD")
	p.Main = defaultBranch(branches)
	if p.Main == "" {
		return
	}
	refs, ok := out("for-each-ref", "--sort=-committerdate", "--format=%(refname:short)%09%(committerdate:unix)%09%(contents:subject)", "refs/heads")
	if !ok {
		return
	}
	for _, line := range strings.Split(refs, "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) < 3 || f[0] == p.Main || len(p.Work) >= 8 {
			continue
		}
		at, _ := strconv.ParseInt(f[1], 10, 64)
		if time.Since(time.Unix(at, 0)) > 60*24*time.Hour {
			continue
		}
		counts, ok := out("rev-list", "--left-right", "--count", p.Main+"..."+f[0])
		if !ok {
			continue
		}
		var behind, ahead int
		if c := strings.Fields(counts); len(c) == 2 {
			behind, _ = strconv.Atoi(c[0])
			ahead, _ = strconv.Atoi(c[1])
		}
		if ahead == 0 {
			continue // merged, nothing to carry on
		}
		detail := "领先 " + p.Main + " " + strconv.Itoa(ahead) + " 个提交"
		if behind > 0 {
			detail += "，落后 " + strconv.Itoa(behind) + " 个"
		}
		detail += " · 最近：" + clipText(f[2], 40) + " · " + time.Unix(at, 0).Format("01-02")
		p.Work = append([]ReadWork{{Title: "分支 " + f[0], Detail: detail,
			Goal: "接着做分支 " + f[0] + " 上没做完的活（" + detail + "）：先看这个分支改了什么、做到哪了，再接着做完。", On: false}}, p.Work...)
	}
	// Newest branches first, then the plan documents; at most 5 offered.
	sort.SliceStable(p.Work, func(i, j int) bool {
		return strings.HasPrefix(p.Work[i].Title, "分支") && !strings.HasPrefix(p.Work[j].Title, "分支")
	})
	if len(p.Work) > 5 {
		p.Work = p.Work[:5]
	}
}

// proposeMembers are the members the project seems to need: a product
// member, one developer per part (server, app, web) and an independent
// tester, each with a connected tool (Codex for product and testing when
// it is connected: another model checks the work).
func (s *Service) proposeMembers(ctx context.Context, p *ProjectRead) []ReadMember {
	tools := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT w.executor FROM workspace w JOIN workspace_root r ON r.workspace_id=w.id
 WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND (r.real_path=? OR ? LIKE r.real_path || '/%')`, p.Project, p.Project)
	if err == nil {
		for rows.Next() {
			var t string
			if rows.Scan(&t) == nil {
				tools[t] = true
			}
		}
		rows.Close()
	}
	dev := "kiro"
	if !tools["kiro"] {
		for _, t := range []string{"claude", "codex"} {
			if tools[t] {
				dev = t
				break
			}
		}
	}
	other := dev
	if tools["codex"] {
		other = "codex"
	}
	has := func(xs ...string) bool {
		for _, x := range xs {
			for _, s := range p.Stack {
				if strings.Contains(s, x) {
					return true
				}
			}
		}
		return false
	}
	dirHas := func(names ...string) string {
		for _, n := range names {
			if contains(p.Dirs, n+"/") {
				return n + "/"
			}
		}
		return ""
	}
	out := []ReadMember{{Name: "产品", Role: "product", Tool: other, Deliverable: "方案和静态设计稿", Why: "出方案和设计稿，你批了才开发", On: true}}
	server := has("Go", "Java", "Kotlin", "Rust", "Python", "Ruby", "PHP", "Express")
	app := has("Flutter", "Swift")
	web := has("Vue", "React", "Next.js", "Svelte", "Vite")
	if server {
		why := strings.Join(filterStack(p.Stack, "Go", "Java", "Kotlin", "Rust", "Python", "Ruby", "PHP", "Express"), " · ")
		if d := dirHas("server", "backend", "api", "src", "cmd", "internal"); d != "" {
			why += "：" + d
		}
		out = append(out, ReadMember{Name: "服务端", Role: "dev", Tool: dev, Deliverable: "服务端实现和自测结果", Why: why, On: true})
	}
	if app {
		why := strings.Join(filterStack(p.Stack, "Flutter", "Swift"), " · ")
		if d := dirHas("app", "ios", "android", "lib", "mobile"); d != "" {
			why += "：" + d
		}
		out = append(out, ReadMember{Name: "App", Role: "dev", Tool: dev, Deliverable: "App 实现和自测结果", Why: why, On: true})
	}
	if web {
		why := strings.Join(filterStack(p.Stack, "Vue", "React", "Next.js", "Svelte", "Vite"), " · ")
		if d := dirHas("web", "frontend", "client", "site", "ui"); d != "" {
			why += "：" + d
		}
		out = append(out, ReadMember{Name: "前端", Role: "dev", Tool: dev, Deliverable: "前端实现和自测结果", Why: why, On: true})
	}
	if !server && !app && !web {
		out = append(out, ReadMember{Name: "研发", Role: "dev", Tool: dev, Deliverable: "实现和自测结果", Why: "没认出技术栈，先配一位通用研发", On: true})
	}
	out = append(out, ReadMember{Name: "验收", Role: "qa", Tool: other, Deliverable: "验收报告与复现证据", Why: "跑测试，对照设计稿做体验验收；和研发用不同的工具更稳", On: true})
	return out
}

func filterStack(stack []string, keys ...string) []string {
	var out []string
	for _, s := range stack {
		for _, k := range keys {
			if strings.Contains(s, k) && !contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}
