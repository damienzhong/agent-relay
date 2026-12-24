package ops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/scheduler"
)

// Night hours by default (需求 36): 23:00 to 8:00.
const (
	DefaultQuietFrom = 23
	DefaultQuietTo   = 8
	maxMorningLines  = 30
)

// ParseQuiet reads the 夜里 setting: "" is the default (23-8), "off" sends
// everything at once, "H-H" are the hours (from, to; from == to is off).
// ok is false for anything else.
func ParseQuiet(s string) (from, to int, on, ok bool) {
	switch s {
	case "":
		return DefaultQuietFrom, DefaultQuietTo, true, true
	case "off":
		return 0, 0, false, true
	}
	a, b, cut := strings.Cut(s, "-")
	f, e1 := strconv.Atoi(a)
	t, e2 := strconv.Atoi(b)
	if !cut || e1 != nil || e2 != nil || f < 0 || f > 23 || t < 0 || t > 23 {
		return 0, 0, false, false
	}
	return f, t, f != t, true
}

// heldKinds are the notices that wait for the morning at night: progress
// only. A card that wants a decision, a problem and anything else goes
// out at once.
var heldKinds = map[string]bool{scheduler.NoticeTeamProgress: true, scheduler.NoticeStarted: true,
	scheduler.NoticeProxyBack: true, scheduler.NoticeRestored: true}

// Quiet says whether it is the night hours now (progress waits for the
// morning).
func (o *Ops) Quiet() bool { return o.quiet(o.now()) }

// quiet says whether now is in the night hours.
func (o *Ops) quiet(now time.Time) bool {
	if o.cfg.Settings == nil {
		return false
	}
	from, to, on, ok := ParseQuiet(o.cfg.Settings().Quiet)
	if !on || !ok {
		return false
	}
	h := now.In(o.loc).Hour()
	if from < to {
		return h >= from && h < to
	}
	return h >= from || h < to
}

// hold keeps a notice for the morning; false: it goes out now.
func (o *Ops) hold(ctx context.Context, kind, text string) bool {
	now := o.now()
	if !heldKinds[kind] || !o.quiet(now) {
		return false
	}
	if _, err := o.db.ExecContext(ctx, "INSERT INTO notice_held(kind,text,created_at) VALUES(?,?,?)", kind, text, now.UnixMilli()); err != nil {
		o.logf("ops: hold notice: %v", err)
		return false
	}
	return true
}

// morning sends what was held overnight as one notice, once the night
// hours are over; the lines are removed with it.
func (o *Ops) morning(ctx context.Context) error {
	now := o.now()
	if o.quiet(now) {
		return nil
	}
	rows, err := o.db.QueryContext(ctx, "SELECT id,text,created_at FROM notice_held ORDER BY id")
	if err != nil {
		return err
	}
	var ids []int64
	var lines []string
	for rows.Next() {
		var id, at int64
		var text string
		if err := rows.Scan(&id, &text, &at); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
		first, _, _ := strings.Cut(text, "\n")
		if len(lines) < maxMorningLines {
			lines = append(lines, "· "+time.UnixMilli(at).In(o.loc).Format("15:04")+" "+first)
		}
	}
	rows.Close()
	if len(ids) == 0 {
		return nil
	}
	chat, ok, err := o.chat(ctx)
	if err != nil || !ok {
		return err
	}
	text := fmt.Sprintf("**早报 · 夜里攒下的 %d 条进度**\n%s", len(ids), strings.Join(lines, "\n"))
	if len(ids) > maxMorningLines {
		text += fmt.Sprintf("\n还有 %d 条，在控制台的记录里看。", len(ids)-maxMorningLines)
	}
	text += "\n要你拍板的和出问题的，夜里已经单独发过。"
	o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: scheduler.NoticeMorning, Text: text})
	_, err = o.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM notice_held WHERE id<=%d", ids[len(ids)-1]))
	return err
}

// Quota reminders (需求 23): when the month's Kiro credits left fall to
// 20% and to 5%, once each per billing period.
var quotaSteps = []int{5, 20}

func (o *Ops) quota(ctx context.Context) error {
	if o.cfg.Usage == nil {
		return nil
	}
	u, err := o.cfg.Usage()
	if err != nil || u == nil || u.Limit <= 0 {
		return nil
	}
	left := 100 * (u.Limit - u.Used) / u.Limit
	step := 0
	for _, s := range quotaSteps {
		if left <= float64(s) {
			step = s
			break
		}
	}
	if step == 0 {
		return nil
	}
	period := u.Reset.Format("2006-01-02")
	key := period + ":" + strconv.Itoa(step)
	var done string
	if err := o.db.QueryRowContext(ctx, "SELECT quota_alerted FROM ops_state WHERE id=1").Scan(&done); err != nil {
		return err
	}
	// 5% after 20% is a new step; 20% after 5% (a refill) is not.
	if done == key || (strings.HasPrefix(done, period+":") && done == period+":5") {
		return nil
	}
	chat, ok, err := o.chat(ctx)
	if err != nil || !ok {
		return err
	}
	text := fmt.Sprintf("**Kiro 额度只剩 %.0f%%**\n%s", left, u.Text())
	if !u.Reset.IsZero() {
		text += "\n" + u.Reset.In(o.loc).Format("01-02") + " 重置。"
	}
	if step == 5 {
		text += "\n快用完了：团队的自动执行会在额度用完时停下，等你处理。"
	}
	o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: scheduler.NoticeQuota, Text: text})
	_, err = o.db.ExecContext(ctx, "UPDATE ops_state SET quota_alerted=? WHERE id=1", key)
	return err
}
