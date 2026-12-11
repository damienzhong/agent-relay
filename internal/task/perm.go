package task

import (
	"context"
	"database/sql"
	"fmt"
)

// Owner permissions (控制台「权限」): per folder (workspace_root), four 先问你
// actions the owner may turn into 直接做. A missing row is 先问你.
const (
	PermPush         = "push"          // ask.push performed by PushProxy
	PermDeleteMerged = "delete_merged" // deleting branches already merged into the default branch
	PermDependency   = "dependency"    // ask.dependency
	PermDiscard      = "discard"       // ask.discard
)

// PermKeys are the permission keys in the order the console shows them.
var PermKeys = []string{PermPush, PermDeleteMerged, PermDependency, PermDiscard}

// AuditSettingChanged records a permission or setting change made in the
// console: Target names the folder and the item, Decision the new value.
const AuditSettingChanged = "setting_changed"

func validPerm(key string) bool {
	for _, k := range PermKeys {
		if k == key {
			return true
		}
	}
	return false
}

// OwnerPerms returns the permissions the owner allowed for one folder.
func (s *Store) OwnerPerms(ctx context.Context, rootID int64) (map[string]bool, error) {
	out := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT perm_key FROM owner_permission WHERE root_id=? AND allowed=1`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// AllOwnerPerms returns the allowed permissions of every folder that has
// one, by workspace_root id.
func (s *Store) AllOwnerPerms(ctx context.Context) (map[int64]map[string]bool, error) {
	out := map[int64]map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT root_id, perm_key FROM owner_permission WHERE allowed=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var k string
		if err := rows.Scan(&id, &k); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]bool{}
		}
		out[id][k] = true
	}
	return out, rows.Err()
}

// SetOwnerPerm stores one permission of a live folder and appends
// setting_changed in the same transaction. target is the redacted audit
// description (「<文件夹名> · <项>」). changed is false when the value was
// already that.
func (s *Store) SetOwnerPerm(ctx context.Context, rootID int64, key string, allowed bool, target string) (changed bool, err error) {
	if !validPerm(key) {
		return false, fmt.Errorf("task: unknown permission %q", key)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var live int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_root WHERE id=? AND removed_at IS NULL`, rootID).Scan(&live); err != nil {
			return err
		}
		if live == 0 {
			return ErrNotFound
		}
		var cur int
		err := tx.QueryRowContext(ctx, `SELECT allowed FROM owner_permission WHERE root_id=? AND perm_key=?`, rootID, key).Scan(&cur)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if (cur == 1) == allowed {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO owner_permission (root_id, perm_key, allowed, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (root_id, perm_key) DO UPDATE SET allowed=excluded.allowed, updated_at=excluded.updated_at`,
			rootID, key, allowed, now); err != nil {
			return err
		}
		changed = true
		decision := "ask"
		if allowed {
			decision = "allow"
		}
		return appendAudit(ctx, tx, now, AuditEvent{Type: AuditSettingChanged, RuleID: "perm." + key, Target: target,
			Decision: decision, DecisionSource: ViaConsole})
	})
	return changed, err
}

// AuditSetting appends setting_changed for a console setting kept outside
// the database (setup state file).
func (s *Store) AuditSetting(ctx context.Context, key, target, value string) error {
	return s.AppendAudit(ctx, AuditEvent{Type: AuditSettingChanged, RuleID: "setting." + key, Target: target,
		Decision: value, DecisionSource: ViaConsole})
}
