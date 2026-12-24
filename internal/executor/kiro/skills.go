package kiro

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agentrelay/internal/executor"
)

// homeSkills are the global skills KIRO_HOME/skills is to have when the
// owner's choice in 「技能」 differs from what is in ~/.kiro/skills; ok is
// false when it does not, and the folder is used as it is.
func homeSkills(set *executor.SkillSet) (skills []executor.Skill, ok bool) {
	if set == nil {
		return nil, false
	}
	for _, k := range set.On {
		if k.Global {
			skills = append(skills, k)
		}
	}
	for _, k := range append(set.Extra(), set.Off()...) {
		ok = ok || k.Global
	}
	return skills, ok
}

// projectSkills are the project's skills that are on and that kiro-cli
// does not read itself (it reads .kiro/skills, always).
func projectSkills(set *executor.SkillSet) []executor.Skill {
	var out []executor.Skill
	for _, k := range set.Extra() {
		if !k.Global {
			out = append(out, k)
		}
	}
	return out
}

// skillsPrompt names the project's skills kiro-cli does not find itself.
// KIRO_HOME is shared by the runs of every project, so they are told to
// this run alone, in its agent's prompt.
func skillsPrompt(skills []executor.Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n这个项目还有下面的 skill。要做的事和说明对得上时，先读那个文件夹里的 SKILL.md，按它做：")
	for _, k := range skills {
		b.WriteString("\n- " + k.Name + "（" + k.Dir + "）")
		if k.Note != "" {
			b.WriteString("：" + k.Note)
		}
	}
	return b.String()
}

// linkSkills makes dst a folder of links to skills, swapped in whole so a
// kiro-cli starting meanwhile sees the old or the new one. One that is
// right already stays.
func linkSkills(dst string, skills []executor.Skill) error {
	if linked(dst, skills) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	suffix := randSuffix()
	tmp, old := dst+".new-"+suffix, dst+".old-"+suffix
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	for _, k := range skills {
		if err := os.Symlink(k.Dir, filepath.Join(tmp, k.Name)); err != nil {
			os.RemoveAll(tmp)
			return err
		}
	}
	if err := os.Rename(dst, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return os.RemoveAll(old) // a link is removed, not followed
}

func linked(dst string, skills []executor.Skill) bool {
	if fi, err := os.Lstat(dst); err != nil || !fi.IsDir() {
		return false
	}
	have, err := os.ReadDir(dst)
	if err != nil || len(have) != len(skills) {
		return false
	}
	return !slices.ContainsFunc(skills, func(k executor.Skill) bool {
		to, err := os.Readlink(filepath.Join(dst, k.Name))
		return err != nil || to != k.Dir
	})
}

// strictSkills lists the files of skills to copy for 严格模式, whose sandbox
// follows no links. A skill the owner has as a link in ~/.kiro/skills is
// left out, as it is without a choice; one from elsewhere was turned on for
// Kiro by hand and is copied.
func strictSkills(set *executor.SkillSet, skills []executor.Skill) ([]syncFile, error) {
	own := map[string]string{}
	for _, k := range set.Own {
		own[k.Dir] = k.Path
	}
	out := []syncFile{}
	for _, k := range skills {
		if p := own[k.Dir]; p != "" {
			if fi, err := os.Lstat(p); err != nil || fi.Mode()&fs.ModeSymlink != 0 {
				continue
			}
		}
		list, err := listRegular(k.Dir)
		if err != nil {
			return nil, fmt.Errorf("kiro: skill %s: %w", k.Name, err)
		}
		for _, f := range list {
			out = append(out, syncFile{rel: filepath.Join(k.Name, f.rel), src: filepath.Join(k.Dir, f.rel), size: f.size})
		}
	}
	return out, nil
}
