package custom

import (
	"agentrelay/internal/executor"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Bounds of what the rules add to the system prompt.
const (
	steeringFileMax  = 16 << 10
	steeringTotalMax = 64 << 10
	skillsMax        = 100
)

// steering is one steering file: its inclusion (always, fileMatch or
// manual, as Kiro reads the front matter) and its text without it.
type steering struct {
	path, name, inclusion, pattern, body string
}

// frontMatter splits a "---" header of key: value lines off text.
func frontMatter(text string) (map[string]string, string) {
	kv := map[string]string{}
	rest, ok := strings.CutPrefix(strings.TrimLeft(text, "\ufeff"), "---\n")
	if !ok {
		return kv, text
	}
	head, body, ok := strings.Cut(rest, "\n---")
	if !ok {
		return kv, text
	}
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		kv[strings.TrimSpace(k)] = v
	}
	return kv, strings.TrimLeft(strings.TrimPrefix(body, "\n"), "\n")
}

// readSteering reads the *.md files of dir, by name.
func readSteering(dir string) []steering {
	names, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	sort.Strings(names)
	var out []steering
	for _, p := range names {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		kv, body := frontMatter(string(b))
		inc := kv["inclusion"]
		switch inc {
		case "fileMatch", "manual", "auto":
		default:
			inc = "always"
		}
		out = append(out, steering{path: p, name: strings.TrimSuffix(filepath.Base(p), ".md"), inclusion: inc,
			pattern: kv["fileMatchPattern"], body: body})
	}
	return out
}

// skill is one skill's name, description and SKILL.md.
type skill struct{ name, desc, path string }

func readSkills(dir string) []skill {
	names, _ := filepath.Glob(filepath.Join(dir, "*", "SKILL.md"))
	sort.Strings(names)
	var out []skill
	for _, p := range names {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		kv, _ := frontMatter(string(b))
		name := kv["name"]
		if name == "" {
			name = filepath.Base(filepath.Dir(p))
		}
		out = append(out, skill{name: name, desc: kv["description"], path: p})
		if len(out) >= skillsMax {
			break
		}
	}
	return out
}

// rulesPrompt is the project's and the owner's rules, as Kiro takes them
// (design 「项目说明和规矩」): the workspace's AGENTS.md and CLAUDE.md, then
// the steering of the workspace (.kiro/steering) and of the owner
// (~/.kiro/steering). Files with inclusion always go in whole (the
// workspace's win over the owner's of the same name); fileMatch and manual
// ones are listed with their path, to read when they apply. Skills go in
// with their name and description only; the model reads SKILL.md when it
// uses one.
func rulesPrompt(workspace, home string) string {
	var b strings.Builder
	total := 0
	add := func(title, text string) {
		if len(text) > steeringFileMax {
			text = text[:steeringFileMax] + "\n…（太长，后面省略）"
		}
		if total+len(text) > steeringTotalMax {
			return
		}
		total += len(text)
		b.WriteString("\n## " + title + "\n\n" + strings.TrimSpace(text) + "\n")
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if data, err := os.ReadFile(filepath.Join(workspace, name)); err == nil && len(data) > 0 {
			add("项目里的 "+name, string(data))
		}
	}
	var later []steering
	seen := map[string]bool{}
	dirs := []struct{ path, who string }{{filepath.Join(workspace, ".kiro", "steering"), "项目"}}
	if home != "" {
		dirs = append(dirs, struct{ path, who string }{filepath.Join(home, ".kiro", "steering"), "你"})
	}
	for _, dir := range dirs {
		for _, s := range readSteering(dir.path) {
			if seen[s.name] {
				continue
			}
			seen[s.name] = true
			if s.inclusion == "always" {
				add(dir.who+"的规矩 "+s.name, s.body)
				continue
			}
			later = append(later, s)
		}
	}
	if len(later) > 0 {
		b.WriteString("\n## 按需读的规矩\n\n")
		for _, s := range later {
			switch {
			case s.inclusion == "fileMatch" && s.pattern != "":
				b.WriteString("- 动到匹配 " + s.pattern + " 的文件时，先读 " + s.path + "\n")
			default:
				b.WriteString("- 主人提到「" + s.name + "」时，读 " + s.path + "\n")
			}
		}
	}
	var skills []skill
	seenSkill := map[string]bool{}
	skillDirs := []string{filepath.Join(workspace, ".kiro", "skills")}
	if home != "" {
		skillDirs = append(skillDirs, filepath.Join(home, ".kiro", "skills"))
	}
	for _, dir := range skillDirs {
		for _, s := range readSkills(dir) {
			if !seenSkill[s.name] {
				seenSkill[s.name] = true
				skills = append(skills, s)
			}
		}
	}
	if len(skills) > 0 {
		b.WriteString("\n## 可用的 skills\n\n要用哪个，先用 read_file 读它的 SKILL.md，再照着做。\n\n")
		for _, s := range skills {
			line := "- " + s.name
			if s.desc != "" {
				line += "：" + s.desc
			}
			b.WriteString(line + "（" + s.path + "）\n")
		}
	}
	return b.String()
}

// Bounds of the read-only copy (as Kiro's 严格模式: 总共超过 500 个文件或
// 1MB 时这一轮不复制).
const (
	copyFiles = 500
	copyBytes = 1 << 20
)

// rulesCopy is where 严格模式 keeps its read-only copy of the owner's
// ~/.kiro steering and skills; the sandbox profile denies writing it.
func rulesCopy(req executor.Request) string {
	// One per run: runs of several tasks at once never share it.
	return filepath.Join(executor.SandboxDir(req.Env.TmpDir), fmt.Sprintf("kiro-rules-%d", req.Run))
}

// copyRules makes the read-only copy of ~/.kiro/steering and ~/.kiro/skills
// for a 严格模式 run (design 第 3 版: steering 和 skills 只读复制一份) and
// returns the home to read the rules from: the copy's, or "" when the
// owner's rules are too many to copy (the run then goes without them).
// Only regular files are copied; links are left out.
func copyRules(req executor.Request) (string, error) {
	dst := rulesCopy(req)
	if err := makeWritable(dst); err != nil {
		return "", err
	}
	if err := os.RemoveAll(dst); err != nil {
		return "", err
	}
	type file struct{ src, dst string }
	var files []file
	var total int64
	for _, sub := range []string{"steering", "skills"} {
		root := filepath.Join(req.Env.Home, ".kiro", sub)
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			total += fi.Size()
			rel, _ := filepath.Rel(root, p)
			files = append(files, file{p, filepath.Join(dst, ".kiro", sub, rel)})
			return nil
		})
	}
	if len(files) > copyFiles || total > copyBytes {
		return "", nil
	}
	for _, f := range files {
		b, err := os.ReadFile(f.src)
		if err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(f.dst), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(f.dst, b, 0o400); err != nil {
			return "", err
		}
	}
	// Directories read-only too.
	_ = filepath.WalkDir(dst, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			defer os.Chmod(p, 0o500)
		}
		return nil
	})
	return dst, nil
}

// makeWritable gives the owner write access to an earlier copy, so it can
// be replaced.
func makeWritable(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	})
}
