package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// File change kinds on a round's file list (the same words as
// executor.FileChange.Change).
const (
	FileAdded    = "added"
	FileModified = "modified"
	FileDeleted  = "deleted"
)

// FileChange is one entry of a round's file list (design「工作区」文件清单).
type FileChange struct {
	Path   string `json:"path"`   // relative to the workspace, slash separated
	Change string `json:"change"` // FileAdded, FileModified or FileDeleted
}

// AddRoundFiles merges changes into round roundID's file list: one entry
// per path in the order first seen; a path added and later deleted in the
// round is dropped, added then modified stays added, deleted then added
// is modified, and otherwise the later change wins.
func (s *Store) AddRoundFiles(ctx context.Context, roundID int64, changes []FileChange) error {
	if len(changes) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT files FROM round WHERE id=?`, roundID).Scan(&raw); err != nil {
			return notFound(err)
		}
		files, err := decodeFiles(raw)
		if err != nil {
			return err
		}
		b, err := json.Marshal(mergeFiles(files, changes))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE round SET files=? WHERE id=?`, string(b), roundID)
		return err
	})
}

func decodeFiles(raw string) ([]FileChange, error) {
	if raw == "" {
		return nil, nil
	}
	var files []FileChange
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return nil, fmt.Errorf("task: round files: %w", err)
	}
	return files, nil
}

func mergeFiles(files, changes []FileChange) []FileChange {
	at := map[string]int{}
	for i, f := range files {
		at[f.Path] = i
	}
	for _, c := range changes {
		i, ok := at[c.Path]
		if !ok {
			at[c.Path] = len(files)
			files = append(files, c)
			continue
		}
		switch prev := files[i].Change; {
		case prev == FileAdded && c.Change == FileDeleted:
			files[i].Change = "" // dropped below; a later add brings it back as added
		case prev == FileAdded && c.Change == FileModified:
		case prev == "" && c.Change == FileModified:
			files[i].Change = FileAdded
		case prev == FileDeleted && c.Change == FileAdded:
			files[i].Change = FileModified
		default:
			files[i].Change = c.Change
		}
	}
	out := files[:0:0]
	for _, f := range files {
		if f.Change != "" {
			out = append(out, f)
		}
	}
	return out
}
