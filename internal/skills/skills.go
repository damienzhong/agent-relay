// Package skills is 技能 on the 技能与记忆 page: which skills each AI helper
// (Claude Code, Codex, Kiro) gets in AgentRelay's own conversations and
// teams. The skills stay where they are — the owner's home and the
// projects — and the owner's own terminal and IDE are not affected: the
// choice is kept in AgentRelay's database and handed to the CLI at the
// start of each run (executor.SkillSet).
package skills

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentrelay/internal/executor"
)

// Tools are the AI helpers, in the page's order (executor IDs).
var Tools = []string{"claude", "codex", "kiro"}

// roots are the folders skills are found in, below the home and below a
// project; own names the tool that reads the folder by itself.
type root struct{ rel, own string }

var (
	homeRoots = []root{{".agents/skills", "codex"}, {".claude/skills", "claude"}, {".kiro/skills", "kiro"}, {".codex/skills", "codex"}}
	projRoots = []root{{".claude/skills", "claude"}, {".kiro/skills", "kiro"}, {".agents/skills", "codex"}}
)

// maxFiles bounds what is read of one skill folder to tell two copies apart.
const maxFiles = 500

// Copy is one folder a skill was found in.
type Copy struct {
	Root string `json:"root"` // the skills folder, relative to the home or project: .claude/skills
	Path string `json:"path"` // as shown
	own  string
	dir  string // absolute, as found
	real string
	hash string
}

// Skill is one skill of the page: the copies of one name in one scope.
type Skill struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Note  string `json:"note"`
	Scope string `json:"scope"` // "" is global, else the project folder
	// Copies: every folder it is in. Differ: their contents are not the
	// same; Pick is the folder the owner chose then ("" not chosen).
	Copies []Copy `json:"copies"`
	Differ bool   `json:"differ,omitempty"`
	Pick   string `json:"pick,omitempty"`
	// Manual: only used when the owner names it (disable-model-invocation).
	Manual bool `json:"manual,omitempty"`
	// On per tool; Fixed: the tool always has it (Kiro reads a project's
	// .kiro/skills itself and has no way to leave one out).
	On    map[string]bool `json:"on"`
	Fixed map[string]bool `json:"fixed,omitempty"`
}

// Scan lists the skills of home and of the projects, with their default
// switches.
func Scan(home string, projects []string) []Skill {
	cache := map[string]string{}
	out := scan("", home, home, homeRoots, cache)
	seen := map[string]bool{norm(home): true}
	for _, p := range projects {
		dir := norm(p)
		if p == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		out = append(out, scan(dir, dir, home, projRoots, cache)...)
	}
	return out
}

// norm is a project folder as the database names it.
func norm(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}

func scan(scope, base, home string, roots []root, cache map[string]string) []Skill {
	at := map[string]*Skill{}
	var names []string
	for _, r := range roots {
		entries, err := os.ReadDir(filepath.Join(base, r.rel))
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			dir := filepath.Join(base, r.rel, name)
			file := filepath.Join(dir, "SKILL.md")
			if strings.HasPrefix(name, ".") {
				continue
			}
			if st, err := os.Stat(file); err != nil || !st.Mode().IsRegular() {
				continue
			}
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				continue
			}
			hash, ok := cache[real]
			if !ok {
				hash = digest(real)
				cache[real] = hash
			}
			s := at[name]
			if s == nil {
				s = &Skill{ID: scope + ":" + name, Name: name, Scope: scope, Note: note(file), Manual: manual(file)}
				at[name] = s
				names = append(names, name)
			}
			s.Copies = append(s.Copies, Copy{Root: r.rel, Path: show(dir, scope, home), own: r.own, dir: dir, real: real, hash: hash})
		}
	}
	sort.Strings(names)
	out := make([]Skill, 0, len(names))
	for _, n := range names {
		s := at[n]
		for _, c := range s.Copies {
			s.Differ = s.Differ || c.hash != s.Copies[0].hash
		}
		s.On, s.Fixed = map[string]bool{}, map[string]bool{}
		for _, t := range Tools {
			s.On[t] = s.byDefault(t)
		}
		if scope != "" && s.owned("kiro") {
			s.Fixed["kiro"] = true
		}
		out = append(out, *s)
	}
	return out
}

// owned reports whether tool finds the skill by itself.
func (s *Skill) owned(tool string) bool {
	for _, c := range s.Copies {
		if c.own == tool {
			return true
		}
	}
	return false
}

// byDefault: Codex and Kiro keep what they read by themselves; Claude Code,
// which had no skills in AgentRelay, gets the project's.
func (s *Skill) byDefault(tool string) bool {
	if tool == "claude" {
		return s.Scope != ""
	}
	return s.owned(tool)
}

// copyFor is the copy tool gets: the owner's pick when the copies differ,
// else the one in the tool's own folder, else the first.
func (s *Skill) copyFor(tool string) Copy {
	if s.Differ && s.Pick != "" {
		for _, c := range s.Copies {
			if c.Root == s.Pick {
				return c
			}
		}
	}
	for _, c := range s.Copies {
		if c.own == tool {
			return c
		}
	}
	return s.Copies[0]
}

// File is the SKILL.md of the copy in root ("" the first).
func (s *Skill) File(root string) (file, shown string, ok bool) {
	for _, c := range s.Copies {
		if root == "" || c.Root == root {
			return filepath.Join(c.real, "SKILL.md"), c.Path + "/SKILL.md", true
		}
	}
	return "", "", false
}

func show(path, project, home string) string {
	for _, b := range []struct{ base, as string }{{project, filepath.Base(project)}, {home, "~"}} {
		if b.base == "" {
			continue
		}
		if rel, err := filepath.Rel(b.base, path); err == nil && filepath.IsLocal(rel) {
			return filepath.Join(b.as, rel)
		}
	}
	return path
}

// digest tells two copies of a skill apart: SKILL.md's content, and the
// names and sizes of the other files.
func digest(dir string) string {
	h := sha256.New()
	if b, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err == nil {
		h.Write(b)
	}
	n := 0
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".DS_Store" {
			return nil
		}
		if n++; n > maxFiles {
			return fs.SkipAll
		}
		if fi, err := d.Info(); err == nil && fi.Mode().IsRegular() {
			rel, _ := filepath.Rel(dir, path)
			fmt.Fprintf(h, "\x00%s\x00%d", rel, fi.Size())
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}

// note is the description in SKILL.md's front matter, on one line.
func note(file string) string {
	s := front(file, "description")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// manual reports a skill its author keeps for the owner to name.
func manual(file string) bool { return front(file, "disable-model-invocation") == "true" }

// front is one value of a Markdown file's front matter, on one line.
func front(file, key string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 16<<10)
	n, _ := f.Read(b)
	lines := strings.Split(strings.ReplaceAll(string(b[:n]), "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	var parts []string
	in := false
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) == "---" {
			break
		}
		if in {
			if l != "" && l[0] != ' ' && l[0] != '\t' {
				break
			}
			parts = append(parts, strings.TrimSpace(l))
			continue
		}
		if v, ok := strings.CutPrefix(l, key+":"); ok {
			in = true
			if v = strings.TrimSpace(v); !strings.HasPrefix(v, ">") && !strings.HasPrefix(v, "|") {
				parts = append(parts, v)
			}
		}
	}
	s := strings.Join(strings.Fields(strings.ToValidUTF8(strings.Join(parts, " "), "")), " ")
	if len(s) > 1 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		s = s[1 : len(s)-1]
	}
	return s
}

// Load is Scan with the owner's switches and picks applied.
func Load(ctx context.Context, db *sql.DB, home string, projects []string) ([]Skill, error) {
	list := Scan(home, projects)
	at := map[string]*Skill{}
	for i := range list {
		at[list[i].ID] = &list[i]
	}
	rows, err := db.QueryContext(ctx, `SELECT scope, name, tool, enabled FROM skill_switch`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var scope, name, tool string
		var on bool
		if err := rows.Scan(&scope, &name, &tool, &on); err != nil {
			return nil, err
		}
		if s := at[scope+":"+name]; s != nil && !s.Fixed[tool] {
			s.On[tool] = on
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	picks, err := db.QueryContext(ctx, `SELECT scope, name, root FROM skill_pick`)
	if err != nil {
		return nil, err
	}
	defer picks.Close()
	for picks.Next() {
		var scope, name, root string
		if err := picks.Scan(&scope, &name, &root); err != nil {
			return nil, err
		}
		if s := at[scope+":"+name]; s != nil && s.Differ {
			if _, _, ok := s.File(root); ok {
				s.Pick = root
			}
		}
	}
	return list, picks.Err()
}

// ErrFixed: the tool has the skill always.
var ErrFixed = errors.New("Kiro 自己会读项目里的 .kiro/skills，这个 skill 在这里关不掉；不想让它用，就把它移出那个文件夹。")

// Set turns skills on or off for tool. Of several, the fixed ones are left
// as they are; a fixed one alone is ErrFixed.
func Set(ctx context.Context, db *sql.DB, list []Skill, tool string, on bool, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, s := range list {
		if s.Fixed[tool] {
			if len(list) == 1 && !on {
				return ErrFixed
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO skill_switch (scope, name, tool, enabled, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (scope, name, tool) DO UPDATE SET enabled = excluded.enabled, updated_at = excluded.updated_at`,
			s.Scope, s.Name, tool, on, now.UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetPick chooses the folder whose copy of s is used.
func SetPick(ctx context.Context, db *sql.DB, s Skill, root string, now time.Time) error {
	_, err := db.ExecContext(ctx, `INSERT INTO skill_pick (scope, name, root, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope, name) DO UPDATE SET root = excluded.root, updated_at = excluded.updated_at`,
		s.Scope, s.Name, root, now.UnixMilli())
	return err
}

// ForRun is what a run of tool for project gets, started in the folder cwd:
// a team member's session may be open on a folder that contains the
// project, where the CLI does not find the project's skills by itself. A
// project's skill wins over a global one of the same name.
func ForRun(ctx context.Context, db *sql.DB, home, project, cwd, tool string) (*executor.SkillSet, error) {
	list, err := Load(ctx, db, home, []string{project})
	if err != nil {
		return nil, err
	}
	finds := norm(project) == norm(cwd)
	set := &executor.SkillSet{}
	taken := map[string]bool{}
	for i := len(list) - 1; i >= 0; i-- { // the project's come last in the list
		s := &list[i]
		of := func(c Copy) executor.Skill {
			return executor.Skill{Name: s.Name, Note: s.Note, Path: c.dir, Dir: c.real, Global: s.Scope == "", Manual: s.Manual}
		}
		for _, c := range s.Copies {
			if c.own == tool && (finds || s.Scope == "") {
				set.Own = append(set.Own, of(c))
			}
		}
		if s.On[tool] && !taken[s.Name] {
			taken[s.Name] = true
			set.On = append(set.On, of(s.copyFor(tool)))
		}
	}
	for _, l := range [][]executor.Skill{set.On, set.Own} {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Name < l[j].Name })
	}
	plugins, err := LoadPlugins(ctx, db, home)
	if err != nil {
		return nil, err
	}
	for _, p := range plugins {
		if p.On[tool] {
			set.Plugins = append(set.Plugins, p.run)
		}
	}
	return set, nil
}
