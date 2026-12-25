package executor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Skill is one skill folder: SKILL.md and the files it refers to.
type Skill struct {
	Name string
	Note string // its description, one line
	// Path is where it was found, Dir the real folder behind it.
	Path, Dir string
	// Global: from the owner's home, not from the run's project.
	Global bool
	// Manual: its front matter keeps it for the owner to name
	// (disable-model-invocation); the AI cannot open it with a tool.
	Manual bool
}

// Plugin is a plugin that is on: a folder with skills, and with agents and
// commands that go with them. Its other parts (hooks, MCP servers…) are
// never loaded.
type Plugin struct {
	Name string
	// Root is the plugin's real folder; what its skills share is in it.
	Root     string
	Skills   []Skill
	Agents   []Agent
	Commands []string // the real paths of its commands/*.md
}

// Agent is a subagent a plugin brings: File is its instructions.
type Agent struct{ Name, Note, File string }

// SkillSet is what 「技能」 gives one run (internal/skills): the owner turns
// skills on and off per executor, for AgentRelay's runs only. A nil set
// leaves the executor as it was before that page.
type SkillSet struct {
	// On are the skills the run gets.
	On []Skill
	// Own are the skills the CLI finds by itself, in its own folders in the
	// home and the project, on or off.
	Own []Skill
	// Plugins are the plugins that are on.
	Plugins []Plugin
}

// Any reports whether the run gets a skill or a plugin.
func (s *SkillSet) Any() bool { return s != nil && len(s.On)+len(s.Plugins) > 0 }

// NamedPrompt tells the AI about the skills that are the owner's to name
// and where to read them: the CLIs do not open those for the AI. all lists
// every skill of the plugins, for a CLI that does not list them itself.
func (s *SkillSet) NamedPrompt(all bool) string {
	if s == nil {
		return ""
	}
	var named, more strings.Builder
	add := func(of string, list []Skill) {
		at := map[string][]string{} // skills folder → names
		var dirs []string
		for _, k := range list {
			if all && !k.Manual {
				more.WriteString("\n- " + k.Name + "（" + k.Dir + "）")
				if k.Note != "" {
					more.WriteString("：" + k.Note)
				}
				continue
			}
			if !k.Manual {
				continue
			}
			dir, name := filepath.Split(k.Dir)
			if name != k.Name {
				named.WriteString("\n- " + of + k.Name + "，在 " + k.Dir + "/SKILL.md")
				continue
			}
			if at[dir] == nil {
				dirs = append(dirs, dir)
			}
			at[dir] = append(at[dir], name)
		}
		for _, d := range dirs {
			named.WriteString("\n- " + of + strings.Join(at[d], "、") + "，在 " + d + "<名字>/SKILL.md")
		}
	}
	if !all {
		add("", s.On)
	}
	for _, p := range s.Plugins {
		add("插件 "+p.Name+"：", p.Skills)
	}
	out := ""
	if more.Len() > 0 {
		out += "\n\n用户打开了下面的 skill，等于允许你用。要做的事和说明对得上时，先读那个文件夹里的 SKILL.md，按它做：" + more.String()
	}
	if named.Len() > 0 {
		out += "\n\n下面的 skill 用户也打开了，等于允许你用，但要点到名才用：消息里写了 /名字、/插件:名字，或者说了用哪个。这时先读它的 SKILL.md，按它做，不要说打不开：" + named.String()
	}
	return out
}

// Extra are the skills that are on and that the CLI does not find itself.
func (s *SkillSet) Extra() []Skill {
	if s == nil {
		return nil
	}
	return without(s.On, s.Own)
}

// Off are the skills the CLI finds itself that are not on.
func (s *SkillSet) Off() []Skill {
	if s == nil {
		return nil
	}
	return without(s.Own, s.On)
}

func without(a, b []Skill) []Skill {
	in := map[string]bool{}
	for _, k := range b {
		in[k.Dir] = true
	}
	var out []Skill
	for _, k := range a {
		if !in[k.Dir] {
			out = append(out, k)
		}
	}
	return out
}

// AgentsPrompt tells a CLI that does not load the plugins' agents where
// their instructions are.
func (s *SkillSet) AgentsPrompt() string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range s.Plugins {
		for _, a := range p.Agents {
			b.WriteString("\n- " + a.Name + "，在 " + a.File)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n\n这些 skill 会用到下面的子助手。skill 里说派给它时，把那个文件的正文放进子任务的说明里；派不了子任务就自己照着做：" + b.String()
}

// LinkSkills makes a new folder below tmp with one link per skill, named
// like the skill, at sub ("" for the folder itself), and returns the
// folder's real path. The caller removes it when the run is over.
func LinkSkills(tmp, sub string, skills []Skill) (string, error) {
	if tmp == "" {
		tmp = os.TempDir()
	}
	dir, err := os.MkdirTemp(tmp, "agentrelay-skills-")
	if err != nil {
		return "", fmt.Errorf("executor: skills folder: %w", err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err == nil {
		err = os.MkdirAll(filepath.Join(real, sub), 0o700)
	}
	for _, k := range skills {
		if err != nil {
			break
		}
		err = os.Symlink(k.Dir, filepath.Join(real, sub, k.Name))
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("executor: skills folder: %w", err)
	}
	return real, nil
}
