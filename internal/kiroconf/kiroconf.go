// Package kiroconf is 配置 on the 技能与记忆 page (v7 第 8 步, 需求 78、
// 84, 13-config): the steering, hooks and MCP servers Kiro and Codex
// read, global (~/.kiro) and in each team's project, to see and to
// change. Only files a scan finds can be read or written: a client never
// names a path. Global files are written in place (the old content kept
// in a backup first); a project's files are only read here for now.
//
// It also writes the owner's global rules (技能与记忆, kind rule, team 0)
// to ~/.kiro/steering/agentrelay-rules.md so Kiro and the backup Kiro IDE
// read them directly.
package kiroconf

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Kinds, in the page's order.
const (
	Steering = "steering"
	Hooks    = "hooks"
	MCP      = "mcp"
	// Skills: the SKILL.md files of the 技能 tab (internal/skills), which
	// lists them itself and opens and saves them as an Item here.
	Skills = "skills"
)

// MaxFile is the largest file the page opens to edit.
const MaxFile = 256 << 10

// Project is a team's project folder.
type Project struct {
	Dir   string
	Teams []string // the teams working in it
	IDs   []int64  // their ids, in the same order
}

// Item is one entry on the page.
type Item struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Note   string   `json:"note"`
	Path   string   `json:"path"` // as shown: ~/… or <project>/…
	Global bool     `json:"global"`
	Tag    string   `json:"tag"` // 全局, or the project's teams
	Teams  []string `json:"teams,omitempty"`
	// On is set where the file itself can turn the entry off (an MCP
	// server's disabled, a Kiro IDE hook's enabled).
	On *bool `json:"on,omitempty"`
	// Edit: the page may change it here (global files).
	Edit bool `json:"edit"`
	// Ours: written by AgentRelay from the global rules; changed on the
	// memory page, not here.
	Ours bool  `json:"ours,omitempty"`
	At   int64 `json:"at"` // modified, ms
	// Rel is a project file's path in its project (slash-separated); Dir
	// the project.
	Rel string `json:"rel,omitempty"`
	Dir string `json:"-"`

	file  string // absolute
	key   string // MCP server name, or a hook's index
	index int
}

// Scan lists what is under home's .kiro and each project.
func Scan(home string, projects []Project) []Item {
	out := scanRoot(filepath.Join(home, ".kiro"), "", home, true, "全局")
	seen := map[string]bool{}
	for _, p := range projects {
		dir := filepath.Clean(p.Dir)
		if dir == "" || dir == "." || seen[dir] || dir == filepath.Clean(home) {
			continue
		}
		seen[dir] = true
		tag := strings.Join(p.Teams, "、")
		items := scanRoot(filepath.Join(dir, ".kiro"), dir, home, false, tag)
		agents := filepath.Join(dir, "AGENTS.md")
		if st, err := os.Stat(agents); err == nil && st.Mode().IsRegular() {
			items = append(items, steeringItem(agents, dir, home, false, tag, st))
		}
		for i := range items {
			items[i].Teams = p.Teams
			items[i].Dir = dir
			if rel, err := filepath.Rel(dir, items[i].file); err == nil {
				items[i].Rel = filepath.ToSlash(rel)
			}
		}
		out = append(out, items...)
	}
	return out
}

// SkillItem is a skill's SKILL.md at file, shown as path. Like the other
// files, only a global one can be saved in place.
func SkillItem(name, file, path string, global bool) (Item, bool) {
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return Item{}, false
	}
	return Item{ID: Skills + ":" + file, Kind: Skills, Name: name, Path: path, Global: global,
		Edit: global && st.Size() <= MaxFile, At: st.ModTime().UnixMilli(), file: file}, true
}

// Find is the item with id, from a fresh scan.
func Find(home string, projects []Project, id string) (Item, bool) {
	for _, it := range Scan(home, projects) {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

func show(path, project, home string) string {
	if project != "" {
		if rel, err := filepath.Rel(project, path); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join(filepath.Base(project), rel)
		}
	}
	if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.Join("~", rel)
	}
	return path
}

func scanRoot(root, project, home string, global bool, tag string) []Item {
	var out []Item

	steer, _ := filepath.Glob(filepath.Join(root, "steering", "*.md"))
	sort.Strings(steer)
	for _, f := range steer {
		if st, err := os.Lstat(f); err == nil && st.Mode().IsRegular() {
			out = append(out, steeringItem(f, project, home, global, tag, st))
		}
	}
	hooks, _ := filepath.Glob(filepath.Join(root, "hooks", "*"))
	sort.Strings(hooks)
	for _, f := range hooks {
		if strings.HasSuffix(f, ".json") || strings.HasSuffix(f, ".kiro.hook") {
			out = append(out, hookItems(f, project, home, global, tag)...)
		}
	}
	out = append(out, mcpItems(filepath.Join(root, "settings", "mcp.json"), project, home, global, tag)...)
	if global {
		return out // on the 技能 tab, which saves them in place
	}
	// A project's skills can be written back into it. One linked from
	// elsewhere is not a file of the project's own at this path.
	skills, _ := filepath.Glob(filepath.Join(root, "skills", "*", "SKILL.md"))
	sort.Strings(skills)
	for _, f := range skills {
		if d, err := os.Lstat(filepath.Dir(f)); err != nil || !d.IsDir() {
			continue
		}
		if st, err := os.Lstat(f); err == nil && st.Mode().IsRegular() {
			it, _ := SkillItem(filepath.Base(filepath.Dir(f)), f, show(f, project, home), false)
			it.Tag = tag
			out = append(out, it)
		}
	}
	return out
}

func steeringItem(f, project, home string, global bool, tag string, st os.FileInfo) Item {
	b, _ := readCapped(f)
	title, note := mdTitle(b)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(f), ".md")
	}
	ours := global && filepath.Base(f) == RulesFile && bytes.Contains(b, []byte(RulesMark))
	if ours {
		note = "AgentRelay 按记忆页里的全局规矩写的"
	}
	return Item{ID: Steering + ":" + f, Kind: Steering, Name: title, Note: note, Path: show(f, project, home), Global: global, Tag: tag,
		Edit: global && !ours && st.Size() <= MaxFile, Ours: ours, At: st.ModTime().UnixMilli(), file: f}
}

func readCapped(f string) ([]byte, error) {
	fh, err := os.Open(f)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	buf := make([]byte, MaxFile+1)
	n, _ := fh.Read(buf)
	for n < len(buf) {
		m, err := fh.Read(buf[n:])
		n += m
		if err != nil || m == 0 {
			break
		}
	}
	return buf[:n], nil
}

// frontMatter is the simple key: value lines between --- lines.
func frontMatter(b []byte) map[string]string {
	out := map[string]string{}
	s := string(b)
	if !strings.HasPrefix(s, "---") {
		return out
	}
	end := strings.Index(s[3:], "\n---")
	if end < 0 {
		return out
	}
	for _, line := range strings.Split(s[3:3+end], "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			if v[0] == '"' {
				var u string
				if json.Unmarshal([]byte(v), &u) == nil {
					v = u
				} else {
					v = v[1 : len(v)-1]
				}
			} else {
				v = v[1 : len(v)-1]
			}
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

// mdTitle is a markdown file's first heading and the first line of text
// after it.
func mdTitle(b []byte) (title, note string) {
	s := string(b)
	if strings.HasPrefix(s, "---") {
		if end := strings.Index(s[3:], "\n---"); end >= 0 {
			s = s[3+end+4:]
		}
	}
	inCode := false
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inCode = !inCode
			continue
		}
		if t == "" || inCode {
			continue
		}
		if title == "" && strings.HasPrefix(t, "#") {
			title = strings.TrimSpace(strings.TrimLeft(t, "#"))
			continue
		}
		if strings.HasPrefix(t, "#") {
			continue
		}
		note = cut(strings.TrimLeft(t, "-*> "), 60)
		if title == "" {
			title = cut(note, 30)
			note = ""
			continue
		}
		break
	}
	return title, note
}

func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

var triggers = map[string]string{
	"PreToolUse": "用工具之前", "PostToolUse": "用工具之后", "Stop": "每轮做完时", "UserPromptSubmit": "你发消息时", "AgentSpawn": "会话开始时",
	"fileEdited": "改了文件时", "fileCreated": "新建文件时", "fileDeleted": "删了文件时", "promptSubmit": "你发消息时", "agentStop": "每轮做完时", "userTriggered": "手动触发",
}

// hookItems: a Kiro CLI hooks file ({"hooks":[…]}) gives an item per hook;
// a Kiro IDE .kiro.hook file is one hook with enabled.
func hookItems(f, project, home string, global bool, tag string) []Item {
	st, err := os.Lstat(f)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	b, _ := readCapped(f)
	base := Item{Kind: Hooks, Path: show(f, project, home), Global: global, Tag: tag, Edit: global && st.Size() <= MaxFile, At: st.ModTime().UnixMilli(), file: f}
	var cli struct {
		Hooks []struct {
			Name        string `json:"name"`
			Trigger     string `json:"trigger"`
			Matcher     string `json:"matcher"`
			Description string `json:"description"`
		} `json:"hooks"`
	}
	if strings.HasSuffix(f, ".json") && json.Unmarshal(b, &cli) == nil && len(cli.Hooks) > 0 {
		var out []Item
		for i, h := range cli.Hooks {
			it := base
			it.ID, it.key, it.index = fmt.Sprintf("%s:%s#%d", Hooks, f, i), fmt.Sprint(i), i
			it.Name = h.Name
			if it.Name == "" {
				it.Name = strings.TrimSuffix(filepath.Base(f), ".json")
			}
			when := triggers[h.Trigger]
			if when == "" {
				when = h.Trigger
			}
			if h.Matcher != "" {
				when += "（" + h.Matcher + "）"
			}
			it.Note = when
			if h.Description != "" {
				it.Note += " · " + cut(h.Description, 50)
			}
			out = append(out, it)
		}
		return out
	}
	var ide struct {
		Enabled     *bool  `json:"enabled"`
		Name        string `json:"name"`
		Description string `json:"description"`
		When        struct {
			Type     string   `json:"type"`
			Patterns []string `json:"patterns"`
		} `json:"when"`
	}
	it := base
	it.ID = Hooks + ":" + f
	it.Name = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(f), ".json"), ".kiro.hook")
	if json.Unmarshal(b, &ide) != nil {
		it.Note = "读不懂这个文件（不是 JSON）"
		return []Item{it}
	}
	if ide.Name != "" {
		it.Name = ide.Name
	}
	when := triggers[ide.When.Type]
	if when == "" {
		when = ide.When.Type
	}
	if len(ide.When.Patterns) > 0 {
		when += "（" + strings.Join(ide.When.Patterns, " ") + "）"
	}
	it.Note = strings.Trim(when+" · "+cut(ide.Description, 50), " ·")
	if ide.Enabled != nil {
		on := *ide.Enabled
		it.On = &on
	}
	return []Item{it}
}

func mcpItems(f, project, home string, global bool, tag string) []Item {
	st, err := os.Lstat(f)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	b, _ := readCapped(f)
	var doc struct {
		Servers map[string]struct {
			Command  string   `json:"command"`
			Args     []string `json:"args"`
			URL      string   `json:"url"`
			Disabled bool     `json:"disabled"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return []Item{{ID: MCP + ":" + f, Kind: MCP, Name: "mcp.json", Note: "读不懂这个文件（不是 JSON）", Path: show(f, project, home), Global: global, Tag: tag,
			Edit: global && st.Size() <= MaxFile, At: st.ModTime().UnixMilli(), file: f}}
	}
	names := make([]string, 0, len(doc.Servers))
	for n := range doc.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Item
	for _, n := range names {
		s := doc.Servers[n]
		note := s.URL
		if s.Command != "" {
			note = filepath.Base(s.Command)
			if len(s.Args) > 0 {
				note += " " + strings.Join(s.Args, " ")
			}
		}
		on := !s.Disabled
		out = append(out, Item{ID: MCP + ":" + f + "#" + n, Kind: MCP, Name: n, Note: cut(note, 60), Path: show(f, project, home), Global: global, Tag: tag,
			On: &on, Edit: global && st.Size() <= MaxFile, At: st.ModTime().UnixMilli(), file: f, key: n})
	}
	return out
}

// Hash is what a write checks the file has not changed since it was read.
func Hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// Content is an item's file to show.
type Content struct {
	Item
	Text string `json:"text"`
	Hash string `json:"hash"`
	Big  bool   `json:"big,omitempty"` // over MaxFile: shown cut, not editable
}

// Read is it's file.
func Read(it Item) (Content, error) {
	b, err := readCapped(it.file)
	if err != nil {
		return Content{}, err
	}
	c := Content{Item: it, Hash: Hash(b)}
	if len(b) > MaxFile {
		c.Big, c.Edit = true, false
		b = b[:MaxFile]
	}
	c.Text = string(bytes.ToValidUTF8(b, []byte("�")))
	return c, nil
}

// ErrChanged: the file changed since the page read it.
var ErrChanged = errors.New("这个文件刚被别处改过，请重新打开再改。")

// Invalid is a change the owner can fix.
type Invalid string

func (e Invalid) Error() string { return string(e) }

// Save writes text over it's file when it is still what hash was read
// from; the old content goes to backups first. JSON files must stay JSON.
func Save(it Item, text, hash, backups string, now time.Time) error {
	if !it.Edit {
		return Invalid("这个文件在这里只能看，不能改。")
	}
	if len(text) > MaxFile {
		return Invalid("内容太长了。")
	}
	if !utf8.ValidString(text) {
		return Invalid("内容里有无法识别的字符。")
	}
	if it.Kind == MCP || strings.HasSuffix(it.file, ".json") || strings.HasSuffix(it.file, ".kiro.hook") {
		if !json.Valid([]byte(text)) {
			return Invalid("这个文件要是合法的 JSON，请检查括号、引号和逗号。")
		}
	}
	return replace(it.file, hash, backups, now, func([]byte) ([]byte, error) { return []byte(text), nil })
}

// Toggle turns an MCP server or a Kiro IDE hook on or off in its file.
func Toggle(it Item, on bool, backups string, now time.Time) error {
	if !it.Edit || it.On == nil {
		return Invalid("这一项在这里不能开关。")
	}
	return replace(it.file, "", backups, now, func(b []byte) ([]byte, error) {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, Invalid("这个文件不是合法的 JSON，先打开改好再开关。")
		}
		if it.Kind == MCP {
			var servers map[string]json.RawMessage
			if json.Unmarshal(doc["mcpServers"], &servers) != nil || servers[it.key] == nil {
				return nil, ErrChanged
			}
			var s map[string]json.RawMessage
			if json.Unmarshal(servers[it.key], &s) != nil {
				return nil, ErrChanged
			}
			if on {
				delete(s, "disabled")
			} else {
				s["disabled"] = json.RawMessage("true")
			}
			servers[it.key], _ = json.Marshal(s)
			doc["mcpServers"], _ = json.Marshal(servers)
		} else {
			doc["enabled"], _ = json.Marshal(on)
		}
		var out bytes.Buffer
		raw, _ := json.Marshal(doc)
		if err := json.Indent(&out, raw, "", "  "); err != nil {
			return nil, err
		}
		out.WriteByte('\n')
		return out.Bytes(), nil
	})
}

// replace rewrites file through edit: checked against hash (when set),
// the old content backed up, written to a temporary file and renamed in.
func replace(file, hash, backups string, now time.Time, edit func([]byte) ([]byte, error)) error {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() {
		return ErrChanged
	}
	old, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if hash != "" && Hash(old) != hash {
		return ErrChanged
	}
	next, err := edit(old)
	if err != nil {
		return err
	}
	if bytes.Equal(next, old) {
		return nil
	}
	if err := backup(backups, file, old, now); err != nil {
		return err
	}
	return writeAtomic(file, next, st.Mode().Perm())
}

func backup(dir, file string, b []byte, now time.Time) error {
	if dir == "" {
		return errors.New("kiroconf: no backup folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := now.Format("20060102-150405.000") + "-" + strings.ReplaceAll(strings.Trim(file, "/"), "/", "_")
	return os.WriteFile(filepath.Join(dir, name), b, 0o600)
}

func writeAtomic(file string, b []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, file)
}
