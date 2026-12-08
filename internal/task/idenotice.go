package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
)

// IDEReply is an IDE completion push (R9.3).
type IDEReply struct {
	SessionID   string
	Reply       string // the last assistant reply; only its SHA-256 is stored
	WorkspaceID int64  // 0 when unknown
}

// NoteIDEReply records the push once per session and reply content
// (ide_notice.dedup_key is unique). first is false for a repeat, which the
// caller does not send.
func (s *Store) NoteIDEReply(ctx context.Context, in IDEReply) (id int64, first bool, err error) {
	if in.SessionID == "" {
		return 0, false, errors.New("task: empty IDE session id")
	}
	sum := sha256.Sum256([]byte(in.Reply))
	key := in.SessionID + ":" + hex.EncodeToString(sum[:])
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO ide_notice (dedup_key, session_id, workspace_id, created_at)
			VALUES (?, ?, NULLIF(?, 0), ?) ON CONFLICT(dedup_key) DO NOTHING`, key, in.SessionID, in.WorkspaceID, s.nowMs())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		first = n == 1
		return tx.QueryRowContext(ctx, `SELECT id FROM ide_notice WHERE dedup_key=?`, key).Scan(&id)
	})
	return id, first, err
}
