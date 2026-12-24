package team

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 项目知识和项目规矩（建团队时读项目，08-create）: what the owner ticked
// when the team was made. Every dispatch carries them in its prompt.

// Rule is one fact or rule of a team.
type Rule struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"` // fact, rule
	Text   string `json:"text"`
	Source string `json:"source"`
}

// MaxRules is how many facts and rules a team keeps.
const MaxRules = 30

func cleanRules(rs []Rule) ([]Rule, error) {
	if len(rs) > MaxRules {
		return nil, Invalid("项目知识和规矩最多 30 条。")
	}
	out := make([]Rule, 0, len(rs))
	for _, r := range rs {
		r.Text, r.Source = strings.TrimSpace(r.Text), strings.TrimSpace(r.Source)
		if r.Kind != "fact" && r.Kind != "rule" {
			return nil, Invalid("请重新读一遍项目。")
		}
		if r.Text == "" {
			continue
		}
		if utf8.RuneCountInString(r.Text) > 300 || strings.IndexFunc(r.Text, unicode.IsControl) >= 0 || utf8.RuneCountInString(r.Source) > 120 || strings.IndexFunc(r.Source, unicode.IsControl) >= 0 {
			return nil, Invalid("每条项目知识或规矩最多 300 个字，不能换行。")
		}
		out = append(out, r)
	}
	return out, nil
}

func saveRules(ctx context.Context, tx *sql.Tx, teamID int64, rs []Rule) error {
	now := time.Now().UnixMilli()
	for i, r := range rs {
		if _, err := tx.ExecContext(ctx, "INSERT INTO team_rule(team_id,kind,text,source,pos,created_at) VALUES(?,?,?,?,?,?)", teamID, r.Kind, r.Text, r.Source, i, now); err != nil {
			return err
		}
	}
	return nil
}

// RulesOf are team's facts and rules, in order.
func RulesOf(ctx context.Context, q querier, teamID int64) ([]Rule, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,kind,text,source FROM team_rule WHERE team_id=? ORDER BY kind,pos,id", teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.Kind, &r.Text, &r.Source); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// rulesPrompt is the part of a dispatch's prompt with the team's facts
// and rules ("" when it has none).
func rulesPrompt(rs []Rule) string {
	var facts, rules []string
	for _, r := range rs {
		line := "- " + r.Text
		if r.Source != "" {
			line += "（" + r.Source + "）"
		}
		if r.Kind == "fact" {
			facts = append(facts, line)
		} else {
			rules = append(rules, line)
		}
	}
	var b strings.Builder
	if len(facts) > 0 {
		b.WriteString("\n\n## 项目情况（建团队时主人确认过）\n" + strings.Join(facts, "\n"))
	}
	if len(rules) > 0 {
		b.WriteString("\n\n## 项目规矩（建团队时主人确认过，照着做）\n" + strings.Join(rules, "\n"))
	}
	return b.String()
}
