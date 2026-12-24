package kiroconf

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RulesFile is the steering file the global rules are written to.
const RulesFile = "agentrelay-rules.md"

// RulesMark tells our file from one the owner wrote under the same name.
const RulesMark = "<!-- agentrelay:rules -->"

// Rule is a global rule to write.
type Rule struct {
	Text   string
	Source string
	At     time.Time
}

// SyncState is what SyncRules did.
type SyncState string

const (
	SyncSame    SyncState = "same"    // already up to date
	SyncWritten SyncState = "written" // written or removed
	SyncTaken   SyncState = "taken"   // a file of the owner's own is there; left alone
)

// RulesPath is where the global rules go under home.
func RulesPath(home string) string { return filepath.Join(home, ".kiro", "steering", RulesFile) }

// RulesText is the file for rules.
func RulesText(rules []Rule) []byte {
	var b strings.Builder
	b.WriteString("# 用户在 AgentRelay 里定的全局规矩\n\n")
	b.WriteString(RulesMark + "\n")
	b.WriteString("这份文件由 AgentRelay 按「技能与记忆」里的全局规矩写出，所有项目、所有会话都照着做。手改会被覆盖；要改请到 AgentRelay 的记忆页。\n\n")
	for _, r := range rules {
		line := "- " + strings.TrimSpace(r.Text)
		var meta []string
		if r.Source != "" {
			meta = append(meta, r.Source)
		}
		if !r.At.IsZero() {
			meta = append(meta, fmt.Sprintf("%d 月 %d 日", r.At.Month(), r.At.Day()))
		}
		if len(meta) > 0 {
			line += "（" + strings.Join(meta, " · ") + "）"
		}
		b.WriteString(line + "\n")
	}
	return []byte(b.String())
}

// SyncRules makes home's rules file say rules: written when it differs,
// removed when there are none; a file there that is not ours is left
// alone.
func SyncRules(home string, rules []Rule) (SyncState, error) {
	path := RulesPath(home)
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if exists && !bytes.Contains(old, []byte(RulesMark)) {
		return SyncTaken, nil
	}
	if len(rules) == 0 {
		if !exists {
			return SyncSame, nil
		}
		if err := os.Remove(path); err != nil {
			return "", err
		}
		return SyncWritten, nil
	}
	next := RulesText(rules)
	if exists && bytes.Equal(old, next) {
		return SyncSame, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := writeAtomic(path, next, 0o644); err != nil {
		return "", err
	}
	return SyncWritten, nil
}

// TeamRules are one team's own rules for its project's rules file.
type TeamRules struct {
	Team  string
	Rules []Rule
}

// ProjectRulesText is a project's .kiro/steering/agentrelay-rules.md for
// its teams' own rules ("" when none has any).
func ProjectRulesText(teams []TeamRules) string {
	var b strings.Builder
	n := 0
	for _, t := range teams {
		if len(t.Rules) == 0 {
			continue
		}
		if n == 0 {
			b.WriteString("# 用户在 AgentRelay 里给这个项目定的规矩\n\n")
			b.WriteString(RulesMark + "\n")
			b.WriteString("这份文件由 AgentRelay 按「技能与记忆」里这个项目团队的规矩写出，在这个项目里干活都照着做。手改会被下次写回覆盖；要改请到 AgentRelay 的记忆页。\n")
		}
		n++
		b.WriteString("\n## " + t.Team + "\n\n")
		for _, r := range t.Rules {
			line := "- " + strings.TrimSpace(r.Text)
			if r.Source != "" {
				line += "（" + r.Source + "）"
			}
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}
