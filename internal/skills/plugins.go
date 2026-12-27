package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agentrelay/internal/executor"
)

// A plugin is a folder that brings several skills, with the files they
// share and the agents they send work to. AgentRelay uses the ones the
// owner added on the page (Library) and the ones already installed in
// Claude Code and Codex, whole and where they are: a skill taken out of
// its plugin loses what it refers to. Hooks, MCP servers and the like are
// not loaded.

// pluginScope is the scope of a plugin's switches in skill_switch; a
// project's scope is an absolute path, so it is never one.
const pluginScope = "plugin"

// maxSkills bounds the skills taken from one plugin.
const maxSkills = 300

// PluginItem is a skill, agent or command of a plugin.
type PluginItem struct {
	Name   string `json:"name"`
	Note   string `json:"note"`
	Manual bool   `json:"manual,omitempty"`
}

// Plugin is one plugin of the page.
type Plugin struct {
	Name    string `json:"name"`
	Note    string `json:"note"`
	Version string `json:"version,omitempty"`
	// From: "" added on the page, else the tool it is installed in.
	From string `json:"from"`
	// Source is where it was added from, or its marketplace.
	Source   string          `json:"source"`
	Path     string          `json:"path"`
	Skills   []PluginItem    `json:"skills"`
	Agents   []PluginItem    `json:"agents"`
	Commands []PluginItem    `json:"commands"`
	Left     []string        `json:"left"` // parts it has that are not loaded
	On       map[string]bool `json:"on"`

	run executor.Plugin
}

func (p *Plugin) empty() bool { return len(p.Skills)+len(p.Agents)+len(p.Commands) == 0 }

// manifests are where a plugin's manifest is, by who reads it.
var manifests = []string{".claude-plugin/plugin.json", ".codex-plugin/plugin.json", "plugin.json", ".cursor-plugin/plugin.json"}

// leftParts are the parts of a plugin that are not loaded.
var leftParts = []struct{ name, field, rel string }{
	{"hooks", "hooks", "hooks"}, {"MCP", "mcpServers", ".mcp.json"}, {"LSP", "lspServers", ".lsp.json"}, {"apps", "apps", ".app.json"},
}

// paths is a manifest's skills, agents or commands: one path or several.
type paths []string

func (p *paths) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*p = paths{one}
		return nil
	}
	var many []string
	_ = json.Unmarshal(b, &many) // another shape names no path
	*p = many
	return nil
}

var notName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// pluginName is name as the CLIs take it.
func pluginName(name string) string {
	name = strings.Trim(notName.ReplaceAllString(name, "-"), "-._")
	if name == "agentrelay" { // the plugin the single skills come in
		return "agentrelay-plugin"
	}
	return name
}

// readPlugin reads the plugin in dir; name is what it is called when its
// manifest does not say.
func readPlugin(dir, name string) (Plugin, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Plugin{}, err
	}
	var m struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
		Skills      paths  `json:"skills"`
		Agents      paths  `json:"agents"`
		Commands    paths  `json:"commands"`
	}
	raw := map[string]json.RawMessage{}
	for _, f := range manifests {
		if b, err := os.ReadFile(filepath.Join(root, f)); err == nil && json.Unmarshal(b, &m) == nil {
			_ = json.Unmarshal(b, &raw)
			break
		}
	}
	if m.Name != "" && name == "" {
		name = m.Name
	}
	p := Plugin{Name: pluginName(name), Note: oneLine(m.Description), Version: m.Version,
		Skills: []PluginItem{}, Agents: []PluginItem{}, Commands: []PluginItem{}, Left: []string{}, On: map[string]bool{}}
	for _, t := range Tools {
		p.On[t] = false
	}
	p.run = executor.Plugin{Name: p.Name, Root: root}

	// inside is a path of the plugin that does not lead out of it.
	inside := func(rel string) (string, bool) {
		if !filepath.IsLocal(rel) {
			return "", false
		}
		real, err := filepath.EvalSymlinks(filepath.Join(root, rel))
		return real, err == nil && (real == root || strings.HasPrefix(real, root+"/"))
	}
	seen := map[string]bool{}
	skill := func(rel string) bool {
		real, ok := inside(rel)
		file := filepath.Join(real, "SKILL.md")
		if st, err := os.Stat(file); !ok || err != nil || !st.Mode().IsRegular() {
			return false
		}
		name := filepath.Base(real)
		if real == root {
			if name = pluginName(front(file, "name")); name == "" {
				name = p.Name
			}
		}
		if seen[name] || len(p.run.Skills) >= maxSkills {
			return true
		}
		seen[name] = true
		k := executor.Skill{Name: name, Note: note(file), Path: filepath.Join(root, rel), Dir: real, Global: true, Manual: manual(file)}
		p.run.Skills = append(p.run.Skills, k)
		return true
	}
	for _, rel := range append(paths{"skills"}, m.Skills...) {
		if skill(rel) {
			continue
		}
		if real, ok := inside(rel); ok {
			entries, _ := os.ReadDir(real)
			for _, e := range entries {
				if !strings.HasPrefix(e.Name(), ".") {
					skill(filepath.Join(rel, e.Name()))
				}
			}
		}
	}
	if len(p.run.Skills) == 0 && !skill(".") {
		// Not laid out as a plugin: a repository of skills.
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || path == root {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			switch n := d.Name(); {
			case strings.Count(rel, "/") > 4 || n == "node_modules" || n == ".git":
				return fs.SkipDir
			case strings.HasPrefix(n, "."):
				if st, err := os.Stat(filepath.Join(path, "skills")); err != nil || !st.IsDir() {
					return fs.SkipDir
				}
			case skill(rel):
				return fs.SkipDir
			}
			return nil
		})
	}

	files := func(def string, more paths, take func(name, file string)) {
		got := map[string]bool{}
		one := func(rel string) {
			real, ok := inside(rel)
			st, err := os.Stat(real)
			n := strings.TrimSuffix(filepath.Base(rel), ".md")
			if ok && err == nil && st.Mode().IsRegular() && strings.HasSuffix(rel, ".md") && !strings.EqualFold(n, "readme") && !got[n] {
				got[n] = true
				take(n, real)
			}
		}
		for _, rel := range append(paths{def}, more...) {
			one(rel)
			if real, ok := inside(rel); ok {
				entries, _ := os.ReadDir(real)
				for _, e := range entries {
					one(filepath.Join(rel, e.Name()))
				}
			}
		}
	}
	files("agents", m.Agents, func(name, file string) {
		if n := front(file, "name"); n != "" {
			name = n
		}
		p.run.Agents = append(p.run.Agents, executor.Agent{Name: name, Note: note(file), File: file})
	})
	files("commands", m.Commands, func(name, file string) {
		p.run.Commands = append(p.run.Commands, file)
		p.Commands = append(p.Commands, PluginItem{Name: name, Note: note(file)})
	})
	for _, l := range leftParts {
		_, has := raw[l.field]
		if _, err := os.Stat(filepath.Join(root, l.rel)); err == nil || has {
			p.Left = append(p.Left, l.name)
		}
	}
	sort.SliceStable(p.run.Skills, func(i, j int) bool { return p.run.Skills[i].Name < p.run.Skills[j].Name })
	for _, k := range p.run.Skills {
		p.Skills = append(p.Skills, PluginItem{Name: k.Name, Note: k.Note, Manual: k.Manual})
	}
	for _, a := range p.run.Agents {
		p.Agents = append(p.Agents, PluginItem{Name: a.Name, Note: a.Note})
	}
	return p, nil
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// ScanPlugins lists the plugins there are, by name: the ones added on the
// page first, then Claude Code's and Codex's. Of one name only the first
// counts; one without a skill, agent or command is left out.
func ScanPlugins(home string) []Plugin {
	var out []Plugin
	seen := map[string]bool{}
	add := func(dir, name, from, source string) {
		if name = pluginName(name); name == "" || seen[name] {
			return
		}
		p, err := readPlugin(dir, name)
		if err != nil || p.empty() {
			return
		}
		seen[name] = true
		p.From, p.Source, p.Path = from, source, show(dir, "", home)
		out = append(out, p)
	}
	store := StoreDir(home)
	entries, _ := os.ReadDir(store)
	for _, e := range entries {
		if o, err := readOrigin(filepath.Join(store, e.Name())); err == nil && !strings.HasPrefix(e.Name(), ".") {
			add(filepath.Join(store, e.Name(), pluginDir), e.Name(), "", o.Source)
		}
	}
	// Claude Code records where each installed version is.
	var claude struct {
		Plugins map[string][]struct {
			Scope string `json:"scope"`
			Path  string `json:"installPath"`
		} `json:"plugins"`
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude/plugins/installed_plugins.json")); err == nil {
		_ = json.Unmarshal(b, &claude)
	}
	ids := make([]string, 0, len(claude.Plugins))
	for id := range claude.Plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		name, market, _ := strings.Cut(id, "@")
		for _, at := range claude.Plugins[id] {
			if at.Scope == "user" && filepath.IsAbs(at.Path) {
				add(at.Path, name, "claude", market)
			}
		}
	}
	// Codex keeps <marketplace>/<plugin>/<version> and drops the folder of
	// a plugin that is removed.
	cache := filepath.Join(home, ".codex/plugins/cache")
	dirs, _ := filepath.Glob(filepath.Join(cache, "*", "*"))
	for _, dir := range dirs {
		var newest string
		var at time.Time
		versions, _ := os.ReadDir(dir)
		for _, v := range versions {
			if fi, err := v.Info(); err == nil && v.IsDir() && fi.ModTime().After(at) {
				newest, at = v.Name(), fi.ModTime()
			}
		}
		if newest != "" {
			add(filepath.Join(dir, newest), filepath.Base(dir), "codex", filepath.Base(filepath.Dir(dir)))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LoadPlugins is ScanPlugins with the owner's switches; a plugin is off
// until it is turned on.
func LoadPlugins(ctx context.Context, db *sql.DB, home string) ([]Plugin, error) {
	list := ScanPlugins(home)
	rows, err := db.QueryContext(ctx, `SELECT name, tool, enabled FROM skill_switch WHERE scope = ?`, pluginScope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, tool string
		var on bool
		if err := rows.Scan(&name, &tool, &on); err != nil {
			return nil, err
		}
		for i := range list {
			if list[i].Name == name {
				list[i].On[tool] = on
			}
		}
	}
	return list, rows.Err()
}

// SetPlugins turns plugins on or off for tool.
func SetPlugins(ctx context.Context, db *sql.DB, names []string, tool string, on bool, now time.Time) error {
	list := make([]Skill, len(names))
	for i, n := range names {
		list[i] = Skill{Scope: pluginScope, Name: n}
	}
	return Set(ctx, db, list, tool, on, now)
}

// ForgetPlugin drops the switches of a plugin that was removed.
func ForgetPlugin(ctx context.Context, db *sql.DB, name string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM skill_switch WHERE scope = ? AND name = ?`, pluginScope, name)
	return err
}

// Named reports whether word (「/architect」, 「/pstack:architect」) is a
// skill or a plugin's command that is on for some tool: a message that
// begins with it is work for the AI, not a command of AgentRelay's.
func Named(ctx context.Context, db *sql.DB, home string, projects []string, word string) bool {
	word = strings.ToLower(strings.TrimPrefix(word, "/"))
	of, name, ok := strings.Cut(word, ":")
	if !ok {
		of, name = "", word
	}
	on := func(m map[string]bool) bool { return m["claude"] || m["codex"] || m["kiro"] }
	if of == "" {
		list, err := Load(ctx, db, home, projects)
		if err != nil {
			return false
		}
		for _, s := range list {
			if on(s.On) && strings.EqualFold(s.Name, name) {
				return true
			}
		}
	}
	plugins, err := LoadPlugins(ctx, db, home)
	if err != nil {
		return false
	}
	for _, p := range plugins {
		if !on(p.On) || of != "" && !strings.EqualFold(p.Name, of) {
			continue
		}
		for _, k := range append(append([]PluginItem(nil), p.Skills...), p.Commands...) {
			if strings.EqualFold(k.Name, name) {
				return true
			}
		}
	}
	return false
}
