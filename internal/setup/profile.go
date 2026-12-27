package setup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"agentrelay/internal/task"
)

// Line states (setup_profile.line_state). A line is a binding's effective
// profile; a draft is a profile with effective=0 that is not serving yet.
const (
	StateDraft      = "draft"
	StateWaiting    = "waiting_for_owner"
	StateVerifying  = "verifying"
	StateActive     = task.LineActive
	StatePaused     = task.LinePaused
	verifiedChannel = "verified" // setup_profile.verify_state after the channel verification
)

// Line is a setup_profile row with its binding's channel and its executor.
type Line struct {
	ID        int64  `json:"id"`
	BindingID int64  `json:"binding"`
	Channel   string `json:"channel"`
	ProfileID int64  `json:"executor_profile,omitempty"`
	Executor  string `json:"executor,omitempty"`
	Effective bool   `json:"effective"`
	Verified  bool   `json:"verified"` // the channel verification passed
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	// ModelRef is the custom model's internal ID (executor custom).
	ModelRef string `json:"model_ref,omitempty"`
}

const lineSelect = `SELECT p.id, COALESCE(p.binding_id, 0), COALESCE(b.channel, ''), COALESCE(p.executor_profile_id, 0),
	COALESCE(e.executor, ''), p.effective, p.verify_state, p.line_state, COALESCE(p.pause_reason, ''),
	CASE WHEN e.executor='custom' THEN e.model ELSE '' END
	FROM setup_profile p LEFT JOIN binding b ON b.id = p.binding_id LEFT JOIN executor_profile e ON e.id = p.executor_profile_id`

func scanLines(rows *sql.Rows) ([]Line, error) {
	defer rows.Close()
	var out []Line
	for rows.Next() {
		var l Line
		var eff int
		var verify string
		if err := rows.Scan(&l.ID, &l.BindingID, &l.Channel, &l.ProfileID, &l.Executor, &eff, &verify, &l.State, &l.Reason, &l.ModelRef); err != nil {
			return nil, err
		}
		l.Effective, l.Verified = eff == 1, verify == verifiedChannel
		out = append(out, l)
	}
	return out, rows.Err()
}

// Lines lists the effective lines in binding order.
func (s *Service) Lines(ctx context.Context) ([]Line, error) {
	rows, err := s.db.QueryContext(ctx, lineSelect+` WHERE p.effective=1 ORDER BY p.binding_id`)
	if err != nil {
		return nil, err
	}
	return scanLines(rows)
}

// drafts lists the drafts in id order.
func (s *Service) drafts(ctx context.Context) ([]Line, error) {
	rows, err := s.db.QueryContext(ctx, lineSelect+` WHERE p.effective=0 ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	return scanLines(rows)
}

// channelDraft is the wizard's draft for channel: a new binding not yet
// verified. Executor-switch drafts (same binding as an effective line)
// are not channel drafts.
func (s *Service) channelDraft(ctx context.Context, channel string) (*Line, error) {
	ds, err := s.drafts(ctx)
	if err != nil {
		return nil, err
	}
	for i := len(ds) - 1; i >= 0; i-- {
		if ds[i].Channel == channel && !s.hasEffective(ctx, ds[i].BindingID) {
			return &ds[i], nil
		}
	}
	return nil, nil
}

// switchDraft is the executor-switch draft of a binding that has a line.
func (s *Service) switchDraft(ctx context.Context, bindingID int64) (*Line, error) {
	ds, err := s.drafts(ctx)
	if err != nil {
		return nil, err
	}
	for i := len(ds) - 1; i >= 0; i-- {
		if ds[i].BindingID == bindingID && s.hasEffective(ctx, bindingID) {
			return &ds[i], nil
		}
	}
	return nil, nil
}

func (s *Service) hasEffective(ctx context.Context, bindingID int64) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM setup_profile WHERE binding_id=? AND effective=1`, bindingID).Scan(&n)
	return n > 0
}

func (s *Service) effectiveFor(ctx context.Context, channel string) (*Line, error) {
	ls, err := s.Lines(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ls {
		if ls[i].Channel == channel {
			return &ls[i], nil
		}
	}
	return nil, nil
}

func (s *Service) lineByID(ctx context.Context, id int64) (*Line, error) {
	rows, err := s.db.QueryContext(ctx, lineSelect+` WHERE p.id=?`, id)
	if err != nil {
		return nil, err
	}
	ls, err := scanLines(rows)
	if err != nil || len(ls) == 0 {
		return nil, err
	}
	return &ls[0], nil
}

// storeBinding stores a confirmed binding and a draft line for it in one
// transaction. Older channel drafts of the channel are dropped; an
// effective line of the channel keeps serving until the draft is verified.
func (s *Service) storeBinding(ctx context.Context, channel string, rec BindingRecord, profileID int64) (bindingID, lineID int64, err error) {
	if rec.Platform == "" || rec.AppID == "" || rec.KeychainRef == "" || rec.OwnerUserID == "" {
		return 0, 0, errors.New("setup: incomplete binding")
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		if _, err := tx.ExecContext(ctx, `DELETE FROM setup_profile WHERE effective=0 AND binding_id IN
			(SELECT id FROM binding WHERE channel=?) AND binding_id NOT IN (SELECT binding_id FROM setup_profile WHERE effective=1)`, channel); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO binding (channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, card_template_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, channel, rec.Platform, rec.AppID, rec.KeychainRef, rec.TenantID, rec.OwnerUserID, rec.OwnerChatID,
			rec.CardTemplateID, now)
		if err != nil {
			return err
		}
		if bindingID, err = res.LastInsertId(); err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO setup_profile (binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
			VALUES (?, NULLIF(?, 0), 0, 'unverified', 'draft', ?)`, bindingID, profileID, now)
		if err != nil {
			return err
		}
		lineID, err = res.LastInsertId()
		return err
	})
	return bindingID, lineID, err
}

// setDraftExecutor points a draft at an executor profile.
func (s *Service) setDraftExecutor(ctx context.Context, lineID, profileID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE setup_profile SET executor_profile_id=?, updated_at=? WHERE id=? AND effective=0`,
		profileID, s.nowMs(), lineID)
	return err
}

// setLineState moves a draft from one of from to to; false when it was in
// another state.
func (s *Service) setLineState(ctx context.Context, lineID int64, to string, from ...string) (bool, error) {
	q := `UPDATE setup_profile SET line_state=?, updated_at=? WHERE id=? AND effective=0 AND line_state IN (` +
		strings.TrimSuffix(strings.Repeat("?,", len(from)), ",") + `)`
	args := []any{to, s.nowMs(), lineID}
	for _, f := range from {
		args = append(args, f)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// activate switches a verified draft in atomically (design「进度」): in one
// transaction the channel's effective line, if any, is removed and the
// draft becomes the effective, active line. Messages that arrive before the
// commit are routed by the old line; tasks keep the executor they were
// taken with.
func (s *Service) activate(ctx context.Context, lineID int64) error {
	var bindingID int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var channel string
		var profile sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT p.binding_id, b.channel, p.executor_profile_id FROM setup_profile p
			JOIN binding b ON b.id = p.binding_id WHERE p.id=? AND p.effective=0`, lineID).Scan(&bindingID, &channel, &profile)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("setup: no such draft")
		}
		if err != nil {
			return err
		}
		if !profile.Valid {
			return errors.New("setup: the draft has no executor")
		}
		var hadLine int
		var oldExec sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), MAX(e.executor) FROM setup_profile p
			LEFT JOIN executor_profile e ON e.id = p.executor_profile_id WHERE p.binding_id=? AND p.effective=1`, bindingID).
			Scan(&hadLine, &oldExec); err != nil {
			return err
		}
		// An executor switch replaces its binding's line; a channel draft
		// (a new binding) replaces the channel's line and its other drafts.
		q, arg := `DELETE FROM setup_profile WHERE id<>? AND binding_id=?`, any(bindingID)
		if hadLine == 0 {
			q, arg = `DELETE FROM setup_profile WHERE id<>? AND binding_id IN (SELECT id FROM binding WHERE channel=?)`, channel
		}
		if _, err := tx.ExecContext(ctx, q, lineID, arg); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE setup_profile SET effective=1, line_state='active', verify_state='verified',
			pause_reason=NULL, paused_at=NULL, updated_at=? WHERE id=? AND effective=0`, s.nowMs(), lineID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errors.New("setup: the draft changed")
		}
		// R2.6: after an executor switch the chat's current workspace is
		// the new executor's first one, and the next message opens a new
		// task there.
		_, err = tx.ExecContext(ctx, `UPDATE chat_state SET current_workspace_id=(SELECT MIN(w.id) FROM workspace w
			WHERE w.removed_at IS NULL AND w.executor=(SELECT executor FROM executor_profile WHERE id=?)),
			new_task_next=1, workspace_moved=0, updated_at=? WHERE binding_id=? AND ? <> COALESCE((SELECT executor FROM executor_profile WHERE id=?), '')`,
			profile.Int64, s.nowMs(), bindingID, oldExec.String, profile.Int64)
		return err
	})
	if err != nil {
		return err
	}
	return s.state.update(func(p *persisted) {
		if p.FirstLine == 0 {
			p.FirstLine = bindingID
		}
	})
}

// firstLineBinding is the default notification chat: the first line that
// became active, or the lowest binding with a line.
func (s *Service) firstLineBinding() int64 {
	var first int64
	s.state.read(func(p *persisted) { first = p.FirstLine })
	ls, err := s.Lines(context.Background())
	if err != nil || len(ls) == 0 {
		return 0
	}
	for _, l := range ls {
		if l.BindingID == first {
			return first
		}
	}
	return ls[0].BindingID
}

// StartSwitch creates the draft that moves binding's line to another
// executor profile. The binding and its channel verification are reused
// (design: 只更换执行器时，复用已验证的绑定和现有连接，不重新验通); the draft
// becomes the line once the real-run verification passes for every live
// workspace kind.
func (s *Service) StartSwitch(ctx context.Context, bindingID, profileID int64) (int64, error) {
	var lineID int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var verify string
		var current sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT verify_state, executor_profile_id FROM setup_profile WHERE binding_id=? AND effective=1`,
			bindingID).Scan(&verify, &current)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("setup: the chat has no line to switch")
		}
		if err != nil {
			return err
		}
		if current.Int64 == profileID {
			return errors.New("setup: the line already uses this executor")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM setup_profile WHERE binding_id=? AND effective=0`, bindingID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO setup_profile (binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
			VALUES (?, ?, 0, ?, 'verifying', ?)`, bindingID, profileID, verify, s.nowMs())
		if err != nil {
			return err
		}
		lineID, err = res.LastInsertId()
		return err
	})
	return lineID, err
}

// CancelDraft drops a draft; the effective line is untouched.
func (s *Service) CancelDraft(ctx context.Context, lineID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM setup_profile WHERE id=? AND effective=0`, lineID)
	return err
}

// profile is an executor_profile row.
type profile struct {
	ID         int64
	Executor   string
	CLIPath    string
	CLIVersion string
	Model      string
	Effort     string
	HomeDir    string
	Login      string
	Checks     map[string]string // KindGit → unverified, passed, failed: the one real-run verification
}

func (s *Service) profile(ctx context.Context, id int64) (*profile, error) {
	p := &profile{ID: id, Checks: map[string]string{}}
	var git string
	err := s.db.QueryRowContext(ctx, `SELECT executor, cli_path, cli_version, model, effort, home_dir, login_state, git_run_check
		FROM executor_profile WHERE id=?`, id).Scan(&p.Executor, &p.CLIPath, &p.CLIVersion, &p.Model, &p.Effort, &p.HomeDir, &p.Login, &git)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("setup: no executor profile %d", id)
	}
	if err != nil {
		return nil, err
	}
	p.Checks[KindGit] = git
	return p, nil
}

// latestProfile is the newest profile of exec, if any.
func (s *Service) latestProfile(ctx context.Context, exec string) (*profile, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM executor_profile WHERE executor=? ORDER BY id DESC LIMIT 1`, exec).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.profile(ctx, id)
}

func (s *Service) setLoginState(ctx context.Context, profileID int64, passed bool) error {
	state := "failed"
	if passed {
		state = "passed"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE executor_profile SET login_state=?, updated_at=? WHERE id=?`, state, s.nowMs(), profileID)
	return err
}

// SetModel sets Kiro's model and effort on a profile ("" is the CLI's
// default). It bumps config_version; it does not need a new real run (the
// run checks login, hook and sandbox, which the model does not change).
func (s *Service) SetModel(ctx context.Context, profileID int64, model, effort string) error {
	if model != "" && !modelIDRE.MatchString(model) {
		return ErrWorkspace{"没有这个模型"}
	}
	if !validEffort(effort) {
		return ErrWorkspace{"没有这个 effort"}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE executor_profile SET model=?, effort=?, config_version=config_version+1, updated_at=?
		WHERE id=? AND executor='kiro'`, model, effort, s.nowMs(), profileID)
	return oneRow(res, err)
}

// resumeLines brings back paused lines of a profile whose pause reason the
// passed re-check covers (design「线路暂停」: 本人在引导页上把出问题的那一步
// 重新检查通过后，线路回到 active).
func (s *Service) resumeLines(ctx context.Context, profileID int64, reasons ...string) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(pause_reason, '') FROM setup_profile
		WHERE effective=1 AND line_state='paused' AND executor_profile_id=?`, profileID)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var reason string
		if rows.Scan(&id, &reason) == nil && contains(reasons, reason) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		r, err := s.tasks.ResumeLine(ctx, id)
		if err != nil {
			s.logf("resume line %d: %v", id, err)
			continue
		}
		if r.Changed && s.cfg.LineResumed != nil {
			s.cfg.LineResumed(ctx, r)
		}
	}
}
