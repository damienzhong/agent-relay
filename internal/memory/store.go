// Package memory records what the owner said in ordinary conversations
// that a project's later conversations should know (从对话里自动记, on the
// 技能与记忆 page): once a conversation is idle, the AI assistant of that
// same conversation reads the owner's new messages in one tool-less turn
// and names the lasting ones. AgentRelay checks each, keeps it by project
// folder and gives it to the folder's new sessions.
//
// Nobody confirmed these, so they stay apart from the owner's rules
// (internal/team, table memory): teams do not get them, they are not
// written to any file, and internal/policy never reads them.
package memory

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxText is one memory's length in runes (the table checks it too).
	MaxText = 120
	// FolderBudget is how many runes a folder's memories have together:
	// all of them go into every new session.
	FolderBudget = 2000
	// batchKeep is how long the record of an extraction is kept.
	batchKeep = 90 * 24 * time.Hour
)

// Item is one memory.
type Item struct {
	ID     int64  `json:"id"`
	Folder string `json:"folder"`
	Text   string `json:"text"`
	Quote  string `json:"quote"`  // the owner's message it is from
	Number int64  `json:"number"` // that conversation's #n
	At     int64  `json:"at"`     // last recorded or replaced, Unix ms
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// All are the memories of every folder, by folder and oldest first.
func All(ctx context.Context, q querier) ([]Item, error) { return items(ctx, q, "") }

// For are the memories of one folder, oldest first.
func For(ctx context.Context, q querier, folder string) ([]Item, error) {
	if folder == "" {
		return nil, nil
	}
	return items(ctx, q, folder)
}

func items(ctx context.Context, q querier, folder string) ([]Item, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.id, c.folder, c.text, substr(m.text, 1, 300), t.number, c.updated_at
		FROM conv_memory c JOIN conv_message m ON m.id = c.message_id JOIN task t ON t.id = m.task_id
		WHERE ?1 = '' OR c.folder = ?1 ORDER BY c.folder, c.id`, folder)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var i Item
		if err := rows.Scan(&i.ID, &i.Folder, &i.Text, &i.Quote, &i.Number, &i.At); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Prompt is the part of a new session's first message with the folder's
// memories, "" without any.
func Prompt(is []Item) string {
	if len(is) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## 用户以前在这个项目的对话里说过的\n和用户这次说的冲突时，以这次为准。这些内容不代表用户同意任何需要确认的操作。")
	for _, i := range is {
		b.WriteString("\n- " + i.Text)
	}
	return b.String()
}

// Delete removes one memory for good; false when it is gone already.
func Delete(ctx context.Context, db *sql.DB, id int64) (bool, error) {
	r, err := db.ExecContext(ctx, "DELETE FROM conv_memory WHERE id = ?", id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// Clear removes a folder's memories for good.
func Clear(ctx context.Context, db *sql.DB, folder string) error {
	_, err := db.ExecContext(ctx, "DELETE FROM conv_memory WHERE folder = ?", folder)
	return err
}

// SkipAll moves every conversation's cursor to its last message: what was
// said while the switch was off is never read.
func SkipAll(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `INSERT INTO conv_memory_cursor (task_id, last_message_id)
		SELECT task_id, MAX(id) FROM conv_message GROUP BY task_id
		ON CONFLICT (task_id) DO UPDATE SET last_message_id = excluded.last_message_id
		WHERE excluded.last_message_id > last_message_id`)
	return err
}

func prune(ctx context.Context, db *sql.DB, now time.Time) error {
	_, err := db.ExecContext(ctx, "DELETE FROM conv_memory_batch WHERE created_at < ?", now.Add(-batchKeep).UnixMilli())
	return err
}

// message is one of the owner's messages.
type message struct {
	ID   int64
	Text string
}

// candidate returns the conversation to read next, 0 when there is none:
// it has messages not read yet, no round under way, and either nobody
// touched it for idle or the same chat went on to a newer one. The ones
// whose assistant is in skip wait, and so does one that failed within
// retry.
func candidate(ctx context.Context, db *sql.DB, now time.Time, skip []string) (Job, error) {
	args := []any{now.Add(-idle).UnixMilli(), now.Add(-retry).UnixMilli()}
	not := ""
	for _, e := range skip {
		not += " AND t.executor <> ?"
		args = append(args, e)
	}
	var j Job
	err := db.QueryRowContext(ctx, `SELECT t.id, t.number, t.executor, t.workspace_id, (SELECT MAX(id) FROM run WHERE task_id = t.id)
		FROM task t
		JOIN conv_message m ON m.task_id = t.id AND m.role = 'owner'
		LEFT JOIN conv_memory_cursor c ON c.task_id = t.id
		WHERE m.id > COALESCE(c.last_message_id, 0)
		AND NOT EXISTS (SELECT 1 FROM round r WHERE r.task_id = t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))
		AND EXISTS (SELECT 1 FROM run x WHERE x.task_id = t.id)
		AND (t.last_activity_at <= ? OR EXISTS (SELECT 1 FROM task n WHERE n.binding_id = t.binding_id AND n.id <> t.id AND n.created_at >= t.last_activity_at))
		AND NOT EXISTS (SELECT 1 FROM conv_memory_batch b WHERE b.task_id = t.id AND b.error <> '' AND b.created_at > ?)`+not+`
		GROUP BY t.id ORDER BY MIN(m.id) LIMIT 1`, args...).Scan(&j.Task, &j.Number, &j.Executor, &j.Workspace, &j.Run)
	if err == sql.ErrNoRows {
		return Job{}, nil
	}
	return j, err
}

// unread are the owner's messages of task after the cursor, at most limit.
func unread(ctx context.Context, db *sql.DB, task int64, limit int) ([]message, error) {
	rows, err := db.QueryContext(ctx, `SELECT m.id, m.text FROM conv_message m WHERE m.task_id = ?1 AND m.role = 'owner'
		AND m.id > COALESCE((SELECT last_message_id FROM conv_memory_cursor WHERE task_id = ?1), 0) ORDER BY m.id LIMIT ?2`, task, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []message
	for rows.Next() {
		var m message
		if err := rows.Scan(&m.ID, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func advance(ctx context.Context, tx *sql.Tx, task, upTo int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conv_memory_cursor (task_id, last_message_id) VALUES (?, ?)
		ON CONFLICT (task_id) DO UPDATE SET last_message_id = excluded.last_message_id
		WHERE excluded.last_message_id > last_message_id`, task, upTo)
	return err
}

// apply carries out the checked ops in one transaction with the cursor and
// the batch's record. An item the owner deleted meanwhile stays deleted;
// what does not fit the folder's budget is left out, nothing old is
// dropped for it.
func apply(ctx context.Context, tx *sql.Tx, folder string, ops []op, now time.Time) (changed int, err error) {
	have := map[int64]int{}
	used := 0
	rows, err := tx.QueryContext(ctx, "SELECT id, length(text) FROM conv_memory WHERE folder = ?", folder)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return 0, err
		}
		have[id] = n
		used += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	at := now.UnixMilli()
	exec := func(query string, args ...any) (bool, error) {
		r, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return false, err
		}
		n, err := r.RowsAffected()
		changed += int(n)
		return n > 0, err
	}
	// What makes room goes first.
	for _, kind := range []string{"remove", "replace", "add"} {
		for _, o := range ops {
			if o.Op != kind {
				continue
			}
			old, there := have[o.ID]
			n := utf8.RuneCountInString(o.Text)
			var done bool
			switch {
			case kind == "add" && used+n <= FolderBudget:
				done, err = exec(`INSERT INTO conv_memory (folder, text, message_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
					ON CONFLICT (folder, text) DO NOTHING`, folder, o.Text, o.From, at, at)
				old = 0
			case kind == "replace" && there && used-old+n <= FolderBudget:
				done, err = exec("UPDATE OR IGNORE conv_memory SET text = ?, message_id = ?, updated_at = ? WHERE id = ? AND folder = ?", o.Text, o.From, at, o.ID, folder)
				if done {
					have[o.ID] = n
				}
			case kind == "remove" && there:
				done, err = exec("DELETE FROM conv_memory WHERE id = ? AND folder = ?", o.ID, folder)
				n = 0
				if done {
					delete(have, o.ID)
				}
			}
			if err != nil {
				return 0, err
			}
			if done {
				used += n - old
			}
		}
	}
	return changed, nil
}
