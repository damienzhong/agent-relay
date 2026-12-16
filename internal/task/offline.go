package task

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// OfflineGap is a time the background was offline (the Mac slept or the
// background stopped), kept by ops in ops_state until a task card tells
// the owner.
type OfflineGap struct {
	From, To time.Time
}

// TakeOfflineGap returns the offline gap waiting to be told and clears
// it, so that only one task card says it; ok is false when there is none.
func (s *Store) TakeOfflineGap(ctx context.Context) (OfflineGap, bool, error) {
	var from, to sql.NullInt64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT offline_from, offline_to FROM ops_state WHERE id=1`).Scan(&from, &to); err != nil {
			return err
		}
		if !from.Valid {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE ops_state SET offline_from=NULL, offline_to=NULL WHERE id=1`)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!from.Valid || !to.Valid) {
		return OfflineGap{}, false, nil
	}
	if err != nil {
		return OfflineGap{}, false, err
	}
	return OfflineGap{From: time.UnixMilli(from.Int64), To: time.UnixMilli(to.Int64)}, true, nil
}
