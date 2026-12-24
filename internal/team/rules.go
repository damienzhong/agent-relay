package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// 记忆与规矩（v7 第 8 步）: what the teams remember, global (TeamID 0) or
// a team's own: rules, the owner's preferences, pitfalls and project
// facts. Each says who taught it (Origin): the owner's own words come
// first, then what the owner confirmed; what an AI inferred only ever
// waits as a proposal. Every dispatch, check and new conversation session
// carries the active ones, and a receipt notes which.

// Rule is one memory. (The name is from 新建团队读项目, its first use.)
type Rule struct {
	ID     int64  `json:"id"`
	TeamID int64  `json:"team"`
	Kind   string `json:"kind"` // rule, pref, pit, fact
	Text   string `json:"text"`
	Origin string `json:"origin"` // owner, confirmed, inferred
	State  string `json:"state"`  // active, proposed, forgotten
	Quote  string `json:"quote"`
	Source string `json:"source"`
	Why    string `json:"why"` // a proposal's reason
	Uses   int    `json:"uses"`
	UsedAt int64  `json:"used_at"`
	At     int64  `json:"at"`
}

// MaxRules is how many facts and rules a new team keeps from reading the
// project.
const MaxRules = 30

// MaxMemoryText is a memory's length.
const MaxMemoryText = 300

var kinds = map[string]string{"rule": "规矩", "pref": "偏好", "pit": "踩过的坑", "fact": "项目知识"}

// norm is text as two memories are compared: no spaces, punctuation at
// the end, lower case.
func norm(text string) string {
	t := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, text)
	return strings.TrimRight(t, "。.！!；;，,")
}

func checkText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", Invalid("请写一句话。")
	}
	if utf8.RuneCountInString(text) > MaxMemoryText || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return "", Invalid(fmt.Sprintf("每条最多 %d 个字，不能换行。", MaxMemoryText))
	}
	return text, nil
}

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
		if utf8.RuneCountInString(r.Text) > MaxMemoryText || strings.IndexFunc(r.Text, unicode.IsControl) >= 0 || utf8.RuneCountInString(r.Source) > 120 || strings.IndexFunc(r.Source, unicode.IsControl) >= 0 {
			return nil, Invalid("每条项目知识或规矩最多 300 个字，不能换行。")
		}
		out = append(out, r)
	}
	return out, nil
}

// saveRules keeps the facts and rules ticked when the team was made, as
// confirmed by the owner.
func saveRules(ctx context.Context, tx *sql.Tx, teamID int64, rs []Rule) error {
	now := time.Now().UnixMilli()
	for _, r := range rs {
		src := r.Source
		if src == "" {
			src = "建团队时读项目"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory(team_id,kind,text,norm,origin,state,source,created_at,updated_at) VALUES(?,?,?,?,'confirmed','active',?,?,?)
 ON CONFLICT DO NOTHING`, teamID, r.Kind, r.Text, norm(r.Text), src, now, now); err != nil {
			return err
		}
	}
	return nil
}

const memoryCols = "id,team_id,kind,text,origin,state,quote,source,why,uses,used_at,created_at"

func scanMemory(rows *sql.Rows) ([]Rule, error) {
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.TeamID, &r.Kind, &r.Text, &r.Origin, &r.State, &r.Quote, &r.Source, &r.Why, &r.Uses, &r.UsedAt, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RulesOf are team's own active memories, oldest first.
func RulesOf(ctx context.Context, q querier, teamID int64) ([]Rule, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+memoryCols+" FROM memory WHERE team_id=? AND state='active' ORDER BY id", teamID)
	if err != nil {
		return nil, err
	}
	return scanMemory(rows)
}

// Memories are the memories the page lists: active and proposed, all
// scopes, newest first.
func Memories(ctx context.Context, db *sql.DB) ([]Rule, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+memoryCols+" FROM memory WHERE state<>'forgotten' ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	return scanMemory(rows)
}

// CarriedMemories are the memories a member of team (0: a conversation outside
// any team) gets, in the order of authority: rules first, the owner's own
// words before what the owner confirmed, then preferences, pitfalls and
// project facts; global before the team's. Beyond budget runes the last
// ones are left out.
func CarriedMemories(ctx context.Context, q querier, teamID int64, budget int) ([]Rule, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+memoryCols+" FROM memory WHERE state='active' AND origin IN ('owner','confirmed') AND (team_id=0 OR team_id=?)", teamID)
	if err != nil {
		return nil, err
	}
	all, err := scanMemory(rows)
	if err != nil {
		return nil, err
	}
	rank := map[string]int{"rule": 0, "pref": 1, "pit": 2, "fact": 3}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if rank[a.Kind] != rank[b.Kind] {
			return rank[a.Kind] < rank[b.Kind]
		}
		if a.Origin != b.Origin {
			return a.Origin == "owner"
		}
		if (a.TeamID == 0) != (b.TeamID == 0) {
			return a.TeamID == 0
		}
		return a.ID < b.ID
	})
	out, used := []Rule{}, 0
	for _, r := range all {
		n := utf8.RuneCountInString(r.Text) + 6
		if used+n > budget {
			break
		}
		used += n
		out = append(out, r)
	}
	return out, nil
}

// MemoryBudget is how many runes of memories a prompt carries.
const MemoryBudget = 4000

// rulesPrompt is the part of a prompt with the memories ("" when there
// are none).
func rulesPrompt(rs []Rule) string {
	groups := map[string][]string{}
	for _, r := range rs {
		line := "- " + r.Text
		if r.Kind == "fact" && r.Source != "" && r.Source != "建团队时读项目" {
			line += "（" + r.Source + "）"
		} else if r.Kind == "rule" && r.Source != "" && r.Source != "建团队时读项目" && r.Origin == "confirmed" {
			line += "（" + r.Source + "）"
		}
		groups[r.Kind] = append(groups[r.Kind], line)
	}
	var b strings.Builder
	for _, k := range []struct{ kind, title string }{
		{"rule", "规矩（主人定的，照着做）"}, {"pref", "主人的偏好"}, {"pit", "踩过的坑（遇到同样的情况照这样解决）"}, {"fact", "项目情况"},
	} {
		if len(groups[k.kind]) > 0 {
			b.WriteString("\n\n## " + k.title + "\n" + strings.Join(groups[k.kind], "\n"))
		}
	}
	return b.String()
}

// MemoryPrompt is rulesPrompt for other packages (a conversation's first
// round).
func MemoryPrompt(rs []Rule) string { return rulesPrompt(rs) }

// Receipt notes that the memories went into what (run, check, round) ref.
func Receipt(ctx context.Context, db *sql.DB, what string, ref int64, rs []Rule) error {
	if len(rs) == 0 || ref <= 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range rs {
		if _, err := tx.ExecContext(ctx, "INSERT INTO memory_receipt(what,ref,memory_id,at) VALUES(?,?,?,?)", what, ref, r.ID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE memory SET uses=uses+1,used_at=? WHERE id=?", now, r.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MemoryChange is the owner's change on the memory page (or a fixed word
// on the phone).
type MemoryChange struct {
	Action string `json:"action"` // add, edit, forget, accept, reject
	ID     int64  `json:"id"`
	TeamID int64  `json:"team"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Quote  string `json:"quote,omitempty"`
	Source string `json:"source,omitempty"`
}

// ErrSame: the same memory is there already.
var ErrSame = Invalid("这一条已经记着了。")

// ChangeMemory carries out c. Only the owner reaches here (the console, or
// the owner's own words on the phone), so what is added is the owner's.
func ChangeMemory(ctx context.Context, db *sql.DB, c MemoryChange, now time.Time) (int64, error) {
	id, err := changeMemory(ctx, db, c, now)
	if err == nil {
		if fn, _ := memoryHook.Load().(func(context.Context)); fn != nil {
			fn(ctx)
		}
	}
	return id, err
}

// memoryHook is called after each memory change (the app writes the global
// rules out to ~/.kiro/steering). Unset in tests.
var memoryHook atomic.Value

// OnMemoryChange sets the function called after each memory change.
func OnMemoryChange(fn func(context.Context)) { memoryHook.Store(fn) }

// GlobalRules are the active global rules the owner made or confirmed,
// oldest first: what goes to ~/.kiro/steering.
func GlobalRules(ctx context.Context, q querier) ([]Rule, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+memoryCols+" FROM memory WHERE team_id=0 AND kind='rule' AND state='active' AND origin IN ('owner','confirmed') ORDER BY id")
	if err != nil {
		return nil, err
	}
	return scanMemory(rows)
}

func changeMemory(ctx context.Context, db *sql.DB, c MemoryChange, now time.Time) (int64, error) {
	at := now.UnixMilli()
	one := func(r sql.Result, err error) error {
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return ErrSame
			}
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return Invalid("这一条已经变了，刷新一下再试。")
		}
		return nil
	}
	switch c.Action {
	case "add":
		if kinds[c.Kind] == "" {
			return 0, Invalid("请选择记成哪一类。")
		}
		text, err := checkText(c.Text)
		if err != nil {
			return 0, err
		}
		if c.TeamID != 0 {
			var ok bool
			if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ai_team WHERE id=?)", c.TeamID).Scan(&ok); err != nil || !ok {
				return 0, Invalid("这个团队不在了，刷新一下再试。")
			}
		}
		quote := cut(strings.TrimSpace(c.Quote), 300)
		src := cut(strings.TrimSpace(c.Source), 120)
		if src == "" {
			src = "你在记忆页写的"
		}
		r, err := db.ExecContext(ctx, `INSERT INTO memory(team_id,kind,text,norm,origin,state,quote,source,created_at,updated_at) VALUES(?,?,?,?,'owner','active',?,?,?,?)`,
			c.TeamID, c.Kind, text, norm(text), quote, src, at, at)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return 0, ErrSame
			}
			return 0, err
		}
		return r.LastInsertId()
	case "edit":
		text, err := checkText(c.Text)
		if err != nil {
			return 0, err
		}
		if kinds[c.Kind] == "" {
			return 0, Invalid("请选择记成哪一类。")
		}
		// Edited by the owner: the owner's own words from now on.
		return c.ID, one(db.ExecContext(ctx, "UPDATE memory SET text=?,norm=?,kind=?,origin='owner',updated_at=? WHERE id=? AND state='active'", text, norm(text), c.Kind, at, c.ID))
	case "forget":
		return c.ID, one(db.ExecContext(ctx, "UPDATE memory SET state='forgotten',updated_at=? WHERE id=? AND state='active'", at, c.ID))
	case "accept":
		return c.ID, one(db.ExecContext(ctx, "UPDATE memory SET state='active',origin='confirmed',updated_at=? WHERE id=? AND state='proposed'", at, c.ID))
	case "reject":
		return c.ID, one(db.ExecContext(ctx, "UPDATE memory SET state='forgotten',updated_at=? WHERE id=? AND state='proposed'", at, c.ID))
	}
	return 0, Invalid("无法识别这项操作。")
}

// Propose records a memory an AI or a check inferred: it waits for the
// owner (proposed) and is never carried before. One already there (the
// same words) is not proposed again.
func Propose(ctx context.Context, db *sql.DB, teamID int64, kind, text, why, source string, now time.Time) (int64, error) {
	if kinds[kind] == "" {
		return 0, errors.New("team: memory kind " + kind)
	}
	text, err := checkText(text)
	if err != nil {
		return 0, err
	}
	at := now.UnixMilli()
	r, err := db.ExecContext(ctx, `INSERT INTO memory(team_id,kind,text,norm,origin,state,why,source,created_at,updated_at) VALUES(?,?,?,?,'inferred','proposed',?,?,?,?)
 ON CONFLICT DO NOTHING`, teamID, kind, text, norm(text), cut(why, 200), cut(source, 120), at, at)
	if err != nil {
		return 0, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return 0, nil
	}
	return r.LastInsertId()
}

// RememberWords are what the owner says in a conversation to make a rule
// (记住：…): the words after them are the rule, global.
var RememberWords = []string{"记住：", "记住:", "以后都记住：", "以后都记住:", "定个规矩：", "定个规矩:"}

// Remember is the owner's 「记住：…」: a global rule in the owner's own
// words, active at once (the owner said it; no confirmation).
func Remember(ctx context.Context, db *sql.DB, text, quote string, now time.Time) (string, error) {
	_, err := ChangeMemory(ctx, db, MemoryChange{Action: "add", Kind: "rule", Text: text, Quote: quote, Source: "你在对话里说的"}, now)
	var bad Invalid
	if errors.Is(err, ErrSame) {
		return "这条规矩已经记着了，不用再记。", nil
	}
	if errors.As(err, &bad) {
		return "没记下：" + string(bad), nil
	}
	if err != nil {
		return "", err
	}
	return "记下了，成了一条全局规矩：所有团队、以后的对话都照着做。\n要只给某个项目、或者改写法，回电脑「记忆与规矩」里改。", nil
}
