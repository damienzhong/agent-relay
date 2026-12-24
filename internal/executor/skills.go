package executor

import (
	"fmt"
	"os"
	"path/filepath"
)

// Skill is one skill folder: SKILL.md and the files it refers to.
type Skill struct {
	Name string
	Note string // its description, one line
	// Path is where it was found, Dir the real folder behind it.
	Path, Dir string
	// Global: from the owner's home, not from the run's project.
	Global bool
}

// SkillSet is what 「技能」 gives one run (internal/skills): the owner turns
// skills on and off per executor, for AgentRelay's runs only. A nil set
// leaves the executor as it was before that page.
type SkillSet struct {
	// On are the skills the run gets.
	On []Skill
	// Own are the skills the CLI finds by itself, in its own folders in the
	// home and the project, on or off.
	Own []Skill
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
