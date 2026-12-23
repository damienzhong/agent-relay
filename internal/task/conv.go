package task

import (
	"context"
	"database/sql"
	"time"

	"agentrelay/internal/redact"
)

// 电脑端「对话」: each round's message from the owner and the AI's answer
// (conv_message, migration 0019), so any task can be shown again as a
// conversation and continued. Texts are redacted before they are stored.

// Sources of the owner's message.
const (
	ConvPhone   = "phone"
	ConvConsole = "console"
)

// maxConvText bounds a stored message (runes): the AI's whole answer is
// kept, a pasted log is cut.
const maxConvText = 60000

// AddOwnerMessage records what the owner said in a round (once per round).
func (s *Store) AddOwnerMessage(ctx context.Context, taskID, roundID int64, source, text string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO conv_message (task_id, round_id, role, source, text, created_at)
		VALUES (?, ?, 'owner', ?, ?, ?) ON CONFLICT DO NOTHING`, taskID, nullID(roundID), source,
		redact.Truncate(redact.Redact(text), maxConvText), s.nowMs())
	return err
}

// SetAIMessage records how a round ended: the AI's answer, the round's
// state and reason, and the evidence (JSON) AgentRelay saw. A second call
// for the round replaces the first.
func (s *Store) SetAIMessage(ctx context.Context, taskID, roundID int64, text, state, reason, evidence string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO conv_message (task_id, round_id, role, text, state, reason, evidence, created_at)
		VALUES (?, ?, 'ai', ?, ?, ?, ?, ?)
		ON CONFLICT (round_id, role) WHERE round_id IS NOT NULL DO UPDATE SET text = excluded.text, state = excluded.state,
		reason = excluded.reason, evidence = excluded.evidence, created_at = excluded.created_at`,
		taskID, nullID(roundID), redact.Truncate(redact.Redact(text), maxConvText), state, reason, evidence, s.nowMs())
	return err
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// Conversation is a task as the console's 对话 lists it.
type Conversation struct {
	TaskID      int64
	Number      int64
	WorkspaceID int64
	Workspace   string
	WorkspaceAt string // the workspace's first folder
	Executor    Executor
	Source      string // message or session_import
	Title       string // the first thing the owner said, else the card's title
	State       string // the last round's: queued, running, waiting_approval, done, not_done, needs_owner
	Reason      string
	Stopping    bool
	Started     time.Time
	Last        time.Time // the task's last activity
	SessionID   string
	// HandedWork is the AI team's task the conversation was handed to
	// (conv_plan), 0 when none.
	HandedWork int64
}

// convTitle is a task's title: what the owner said in its first round
// (stored, else the card's title), else the first thing stored.
const convTitle = `COALESCE((SELECT m.text FROM conv_message m WHERE m.task_id = t.id AND m.role = 'owner'
	AND (m.round_id IS NULL OR m.round_id = (SELECT MIN(id) FROM round WHERE task_id = t.id)) ORDER BY m.id LIMIT 1),
	(SELECT json_extract(c.content, '$.task.title') FROM card c WHERE c.task_id = t.id AND c.kind = 'task'
	AND json_valid(c.content) AND json_extract(c.content, '$.task.title') IS NOT NULL ORDER BY c.id LIMIT 1),
	(SELECT m.text FROM conv_message m WHERE m.task_id = t.id AND m.role = 'owner' ORDER BY m.id LIMIT 1), '')`

// Conversations returns the tasks newest first (by last activity), at
// most limit, with their last round.
func (s *Store) Conversations(ctx context.Context, limit int) ([]Conversation, error) {
	return s.conversations(ctx, `1 ORDER BY t.last_activity_at DESC, t.id DESC LIMIT ?`, limit)
}

// Conversation returns one task as a conversation.
func (s *Store) Conversation(ctx context.Context, taskID int64) (Conversation, error) {
	out, err := s.conversations(ctx, `t.id = ?`, taskID)
	if err != nil {
		return Conversation{}, err
	}
	if len(out) == 0 {
		return Conversation{}, ErrNotFound
	}
	return out[0], nil
}

func (s *Store) conversations(ctx context.Context, where string, args ...any) ([]Conversation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.number, w.id, w.name,
		COALESCE((SELECT wr.real_path FROM workspace_root wr WHERE wr.workspace_id = w.id ORDER BY wr.ordinal LIMIT 1), w.real_path),
		t.executor, t.source, `+convTitle+`, COALESCE(r.state, ''), COALESCE(r.reason, ''),
		t.cancel_requested_at IS NOT NULL AND COALESCE(r.state, '') IN ('accepted', 'running', 'waiting_approval'),
		t.created_at, t.last_activity_at, COALESCE(t.session_id, ''),
		COALESCE((SELECT p.work_id FROM conv_plan p WHERE p.task_id = t.id AND p.state = 'handed' ORDER BY p.id DESC LIMIT 1), 0)
		FROM task t JOIN workspace w ON w.id = t.workspace_id
		LEFT JOIN round r ON r.id = (SELECT MAX(id) FROM round WHERE task_id = t.id)
		WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		var started, last int64
		if err := rows.Scan(&c.TaskID, &c.Number, &c.WorkspaceID, &c.Workspace, &c.WorkspaceAt, &c.Executor, &c.Source, &c.Title,
			&c.State, &c.Reason, &c.Stopping, &started, &last, &c.SessionID, &c.HandedWork); err != nil {
			return nil, err
		}
		if c.State == "accepted" {
			c.State = "running"
		}
		c.Started, c.Last = time.UnixMilli(started), time.UnixMilli(last)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ConvMessage is one message of a conversation.
type ConvMessage struct {
	RoundID  int64
	Role     string // owner or ai
	Source   string
	Text     string
	State    string // ai: how the round ended
	Reason   string
	Evidence string // ai: JSON
	At       time.Time
	// Earlier: a round from before conversations were stored; the text
	// is the card's (the owner's title, the answer's first page from the
	// task card or its result message).
	Earlier bool
}

// ConvRound is a round still going, for the conversation's last line.
type ConvRound struct {
	RoundID    int64
	State      string // queued, running, waiting_approval
	Started    time.Time
	Stopping   bool
	ApprovalID int64 // the approval it waits for, 0 when none
	Summary    string
	RuleID     string
	Proxied    bool
}

// ConvMessages returns a task's messages oldest first, and its round still
// going (nil when none). A round with no stored messages (from before
// migration 0019) shows its card's title and the first page of its answer.
func (s *Store) ConvMessages(ctx context.Context, taskID int64) ([]ConvMessage, *ConvRound, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.state, COALESCE(r.reason, ''), r.created_at, COALESCE(r.ended_at, 0),
		(SELECT COUNT(*) FROM conv_message m WHERE m.round_id = r.id),
		COALESCE((SELECT json_extract(c.content, '$.task.title') FROM card c WHERE c.task_id = r.task_id AND c.kind = 'task' AND json_valid(c.content)
			AND json_extract(c.content, '$.task.round_id') = r.id ORDER BY c.id LIMIT 1), ''),
		COALESCE((SELECT json_extract(c.content, '$.task.first') FROM card c WHERE c.task_id = r.task_id AND c.kind IN ('task', 'reminder') AND json_valid(c.content)
			AND json_extract(c.content, '$.task.round_id') = r.id AND json_extract(c.content, '$.task.first') IS NOT NULL ORDER BY c.id DESC LIMIT 1), '')
		FROM round r WHERE r.task_id = ? ORDER BY r.id`, taskID)
	if err != nil {
		return nil, nil, err
	}
	type earlier struct {
		id             int64
		state, reason  string
		created, ended int64
		stored         int
		title, first   string
	}
	var rounds []earlier
	for rows.Next() {
		var e earlier
		if err := rows.Scan(&e.id, &e.state, &e.reason, &e.created, &e.ended, &e.stored, &e.title, &e.first); err != nil {
			rows.Close()
			return nil, nil, err
		}
		rounds = append(rounds, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	stored := map[int64][]ConvMessage{}
	var loose []ConvMessage // messages with no round (none today)
	mrows, err := s.db.QueryContext(ctx, `SELECT COALESCE(round_id, 0), role, source, text, state, reason, evidence, created_at
		FROM conv_message WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, nil, err
	}
	for mrows.Next() {
		var m ConvMessage
		var at int64
		if err := mrows.Scan(&m.RoundID, &m.Role, &m.Source, &m.Text, &m.State, &m.Reason, &m.Evidence, &at); err != nil {
			mrows.Close()
			return nil, nil, err
		}
		m.At = time.UnixMilli(at)
		if m.RoundID == 0 {
			loose = append(loose, m)
		} else {
			stored[m.RoundID] = append(stored[m.RoundID], m)
		}
	}
	mrows.Close()
	if err := mrows.Err(); err != nil {
		return nil, nil, err
	}
	out := loose
	var live *ConvRound
	for _, r := range rounds {
		ended := r.state == RoundDone || r.state == RoundNotDone || r.state == RoundNeedsOwner
		if ms := stored[r.id]; len(ms) > 0 {
			out = append(out, ms...)
		} else {
			if r.title != "" {
				out = append(out, ConvMessage{RoundID: r.id, Role: "owner", Text: r.title, At: time.UnixMilli(r.created), Earlier: true})
			}
			if ended {
				out = append(out, ConvMessage{RoundID: r.id, Role: "ai", Text: r.first, State: r.state, Reason: r.reason,
					At: time.UnixMilli(r.ended), Earlier: true})
			}
		}
		if !ended {
			live = &ConvRound{RoundID: r.id, State: r.state, Started: time.UnixMilli(r.created)}
			if live.State == "accepted" {
				live.State = "running"
			}
		}
	}
	if live != nil {
		var started sql.NullInt64
		var cancel sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT r.started_at, t.cancel_requested_at FROM round r JOIN task t ON t.id = r.task_id WHERE r.id = ?`,
			live.RoundID).Scan(&started, &cancel); err == nil {
			if started.Valid {
				live.Started = time.UnixMilli(started.Int64)
			}
			live.Stopping = cancel.Valid
		}
		err := s.db.QueryRowContext(ctx, `SELECT id, summary, rule_id, proxied FROM approval WHERE round_id = ? AND state = 'pending'
			AND card_id IS NOT NULL ORDER BY id DESC LIMIT 1`, live.RoundID).Scan(&live.ApprovalID, &live.Summary, &live.RuleID, &live.Proxied)
		if err != nil && err != sql.ErrNoRows {
			return nil, nil, err
		}
	}
	return out, live, nil
}
