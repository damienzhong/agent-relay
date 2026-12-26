package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/redact"
)

// 团队管家第二批 (v26 16a-coord, 16a-phone): what the butler did by the
// rules (自己办), what it asks the owner (先问你) and its answers to the
// owner's questions. The rules call no model: a session held by the IDE
// is dispatched again after a while, a dispatch whose outcome is unknown
// gets its report read from the task folder or a new attempt, a dispatch
// taking more than twice the member's usual time is looked at; the report
// fix (报告格式不对) is the runner's own and is only noted here. The second
// time the same problem comes back, and when two tasks wait for the same
// member, it asks. It never cancels, changes a flow, hires or lets go.

// BNote is one of the butler's notes.
type BNote struct {
	ID      int64    `json:"id"`
	Team    int64    `json:"team"`
	Task    int64    `json:"task,omitempty"`
	Kind    string   `json:"kind"` // done, ask, qa
	Key     string   `json:"-"`
	Text    string   `json:"text"`
	Answer  string   `json:"answer,omitempty"`
	Options []string `json:"options,omitempty"`
	Choice  int      `json:"choice"`
	State   string   `json:"state"` // open, closed, thinking, ready
	Source  string   `json:"source"`
	Night   bool     `json:"night,omitempty"`
	Posted  int64    `json:"-"`
	Tool    string   `json:"-"`
	Model   string   `json:"-"`
	Effort  string   `json:"-"`
	Credits float64  `json:"credits,omitempty"`
	At      int64    `json:"at"`
	Ended   int64    `json:"ended_at,omitempty"`
}

// SessionBusyCode is the dispatch error of a session the Kiro IDE holds
// (kiro.ErrSessionInIDE).
const SessionBusyCode = "session_in_ide"

// Waits of the rules.
const (
	BusyWait    = 3 * time.Minute  // a session held by the IDE: dispatched again after this
	UnclearWait = 10 * time.Minute // an unknown outcome: acted on after this (a process may still be ending)
	StuckMin    = 10 * time.Minute // a dispatch is never stuck before this
	BusyRetries = 2                // the same problem, done by the butler this often, is asked about
)

// ButlerCardBase offsets a recommendation's phone card among the team
// cards a reply may quote (team_card_msg.task_id is -(ButlerCardBase+rec)).
const ButlerCardBase int64 = 1 << 41

// RecCardID is the quoted id of recommendation rec's card.
func RecCardID(rec int64) int64 { return -(ButlerCardBase + rec) }

// RecOfCard is the recommendation of a quoted card id (0: not one).
func RecOfCard(id int64) int64 {
	if id <= -ButlerCardBase {
		return -id - ButlerCardBase
	}
	return 0
}

const noteCols = "id,team_id,task_id,kind,key,text,answer,options,choice,state,source,night,posted_at,tool,model,effort,credits,created_at,ended_at"

func scanNote(row interface{ Scan(...any) error }) (BNote, error) {
	var n BNote
	var opts string
	err := row.Scan(&n.ID, &n.Team, &n.Task, &n.Kind, &n.Key, &n.Text, &n.Answer, &opts, &n.Choice, &n.State, &n.Source, &n.Night, &n.Posted, &n.Tool, &n.Model, &n.Effort, &n.Credits, &n.At, &n.Ended)
	if err == nil && opts != "" {
		_ = json.Unmarshal([]byte(opts), &n.Options)
	}
	return n, err
}

func notes(ctx context.Context, q querier, where string, args ...any) ([]BNote, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+noteCols+" FROM butler_note WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BNote{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// NoteByID is note id.
func NoteByID(ctx context.Context, q querier, id int64) (BNote, error) {
	n, err := scanNote(q.QueryRowContext(ctx, "SELECT "+noteCols+" FROM butler_note WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, Invalid("找不到管家的这条记录了，请刷新。")
	}
	return n, err
}

// Notes are team's notes the workbench shows: what was done and asked
// since since, the asks still open, oldest first.
func Notes(ctx context.Context, q querier, teamID int64, since time.Time) ([]BNote, error) {
	if db, ok := q.(*sql.DB); ok {
		if err := StaleReadAsks(ctx, db); err != nil {
			return nil, err
		}
	}
	return notes(ctx, q, "team_id=? AND (created_at>=? OR kind='ask' AND state='open') ORDER BY id", teamID, since.UnixMilli())
}

// addNote records n once by its key; false: it was there already.
func addNote(ctx context.Context, db *sql.DB, n *BNote) (bool, error) {
	var opts string
	if len(n.Options) > 0 {
		b, _ := json.Marshal(n.Options)
		opts = string(b)
	}
	if n.State == "" {
		n.State = map[string]string{"done": "closed", "ask": "open", "qa": "ready"}[n.Kind]
	}
	if n.Source == "" {
		n.Source = "butler"
	}
	n.Choice = -1
	res, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO butler_note (team_id,task_id,kind,key,text,answer,options,state,source,night,tool,model,effort,created_at,ended_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, n.Team, n.Task, n.Kind, n.Key, clipRunes(redact.Screen(n.Text), 400), n.Answer, opts, n.State, n.Source, n.Night, n.Tool, n.Model, n.Effort, n.At, n.Ended)
	if err != nil {
		return false, err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return false, nil
	}
	n.ID, _ = res.LastInsertId()
	return true, nil
}

// NotePosted marks note id sent to the phone.
func NotePosted(ctx context.Context, db *sql.DB, id int64, now time.Time) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_note SET posted_at=? WHERE id=? AND posted_at=0", now.UnixMilli(), id)
	return err
}

// UnpostedAsks are the asks of teams in s not on the phone yet (held at
// night), oldest first.
func UnpostedAsks(ctx context.Context, db *sql.DB, s Scope) ([]BNote, error) {
	ns, err := notes(ctx, db, "kind='ask' AND state='open' AND posted_at=0 ORDER BY id")
	if err != nil {
		return nil, err
	}
	out := []BNote{}
	for _, n := range ns {
		if s.Has(n.Team) {
			out = append(out, n)
		}
	}
	return out, nil
}

// memberRoleName is a member's role in a sentence (研发, 验收, 产品).
func memberRoleName(m Member) string {
	if n := roleNames[m.Role]; n != "" && n != "其他" {
		return n
	}
	return m.Name
}

// Coordinate applies the butler's rules once to the teams in s and
// returns the notes it made (to post). env is a team's task environment;
// quiet marks them as done at night.
func Coordinate(ctx context.Context, db *sql.DB, env func(context.Context, int64) (Env, error), now time.Time, s Scope, quiet bool) ([]BNote, error) {
	var out []BNote
	add := func(n BNote) error {
		n.Night, n.At = quiet, now.UnixMilli()
		ok, err := addNote(ctx, db, &n)
		if ok {
			out = append(out, n)
		}
		return err
	}
	envs := map[int64]*Env{}
	envOf := func(teamID int64) (*Env, error) {
		if e := envs[teamID]; e != nil {
			return e, nil
		}
		e, err := env(ctx, teamID)
		if err != nil {
			return nil, err
		}
		envs[teamID] = &e
		return &e, nil
	}
	act := func(teamID int64, a Action) error {
		e, err := envOf(teamID)
		if err != nil {
			return err
		}
		return Act(ctx, db, *e, teamID, a)
	}
	// 会话被占着: dispatched again after BusyWait, BusyRetries times; then asked.
	type held struct {
		task, team, rev, run, ended int64
		member                      string
	}
	var hs []held
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.team_id,t.revision,r.id,r.ended_at,COALESCE(m.name,'') FROM team_task t
 JOIN team_run r ON r.id=(SELECT MAX(id) FROM team_run WHERE task_id=t.id) LEFT JOIN team_member m ON m.id=r.member_id
 WHERE t.state='ready' AND t.hold=1 AND t.mode='auto' AND r.state='not_sent' AND r.error=?`, SessionBusyCode)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.task, &h.team, &h.rev, &h.run, &h.ended, &h.member); err != nil {
			rows.Close()
			return out, err
		}
		hs = append(hs, h)
	}
	rows.Close()
	for _, h := range hs {
		if !s.Has(h.team) || now.UnixMilli()-h.ended < BusyWait.Milliseconds() {
			continue
		}
		var done int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM butler_note WHERE task_id=? AND key LIKE 'busy-%'", h.task).Scan(&done); err != nil {
			return out, err
		}
		who := h.member
		if done >= BusyRetries {
			if err := add(BNote{Team: h.team, Task: h.task, Kind: "ask", Key: fmt.Sprintf("busyask-%d", h.run), Options: []string{"再试一次", "我去看"},
				Text: fmt.Sprintf("%s 的会话还被 IDE 占着：我已经重派了 %d 次，还是没空出来。要再试一次，还是你去 IDE 里看看？", Code(h.task), done)}); err != nil {
				return out, err
			}
			continue
		}
		if err := act(h.team, Action{Task: h.task, Revision: h.rev, Kind: "dispatch", Request: fmt.Sprintf("butler-busy-%d", h.run)}); err != nil {
			var bad Invalid
			if errors.As(err, &bad) {
				continue // moved meanwhile
			}
			return out, err
		}
		if err := add(BNote{Team: h.team, Task: h.task, Kind: "done", Key: fmt.Sprintf("busy-%d", h.run),
			Text: fmt.Sprintf("%s %s的会话被 IDE 占着，过了 %d 分钟我重派了一次", Code(h.task), who, int(BusyWait/time.Minute))}); err != nil {
			return out, err
		}
	}
	// 结果不明: the report read from the task folder, else a new attempt;
	// the second time on the same step, asked.
	type unclear struct{ task, team, rev, step, attempt, updated int64 }
	var us []unclear
	rows, err = db.QueryContext(ctx, `SELECT t.id,t.team_id,t.revision,s.id,COALESCE((SELECT MAX(id) FROM team_attempt WHERE step_id=s.id),0),t.updated_at FROM team_task t
 JOIN team_step s ON s.id=(SELECT MAX(id) FROM team_step WHERE task_id=t.id) WHERE t.state='unclear' AND t.mode='auto'`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var u unclear
		if err := rows.Scan(&u.task, &u.team, &u.rev, &u.step, &u.attempt, &u.updated); err != nil {
			rows.Close()
			return out, err
		}
		us = append(us, u)
	}
	rows.Close()
	for _, u := range us {
		if !s.Has(u.team) || now.UnixMilli()-u.updated < UnclearWait.Milliseconds() {
			continue
		}
		var done int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM butler_note WHERE key LIKE ?", fmt.Sprintf("unclear-%d-%%", u.step)).Scan(&done); err != nil {
			return out, err
		}
		if done > 0 {
			if err := add(BNote{Team: u.team, Task: u.task, Kind: "ask", Key: fmt.Sprintf("unclearask-%d-%d", u.step, u.attempt), Options: []string{"换一次尝试", "我去看"},
				Text: Code(u.task) + " 这一步的结果又不明了：同一个问题我已经换过一次尝试，还没好。要再换一次，还是你去看看？"}); err != nil {
				return out, err
			}
			continue
		}
		key := fmt.Sprintf("unclear-%d-%d", u.step, u.attempt)
		err := act(u.team, Action{Task: u.task, Revision: u.rev, Kind: "report", FromFile: true, Request: "butler-read-" + strconv.FormatInt(u.attempt, 10)})
		text := Code(u.task) + " 的结果不明，我从任务目录读到了它写好的报告，接着往下走"
		if err != nil {
			var bad Invalid
			if !errors.As(err, &bad) {
				return out, err
			}
			var rev int64
			if err := db.QueryRowContext(ctx, "SELECT revision FROM team_task WHERE id=?", u.task).Scan(&rev); err != nil {
				return out, err
			}
			if err := act(u.team, Action{Task: u.task, Revision: rev, Kind: "retry", Request: "butler-retry-" + strconv.FormatInt(u.attempt, 10)}); err != nil {
				if errors.As(err, &bad) {
					continue
				}
				return out, err
			}
			text = Code(u.task) + " 的结果不明，任务目录里也没有能读的报告，我换了一次尝试重新派"
		}
		if err := add(BNote{Team: u.team, Task: u.task, Kind: "done", Key: key, Text: text}); err != nil {
			return out, err
		}
	}
	// 派活卡住超过平时两倍: looked at once per dispatch.
	type live struct {
		run, task, team, member, started, last int64
		kind, step, name                       string
	}
	var ls []live
	rows, err = db.QueryContext(ctx, `SELECT r.id,r.task_id,t.team_id,r.member_id,r.started_at,r.last_at,s.kind,r.last_step,COALESCE(m.name,'')
 FROM team_run r JOIN team_task t ON t.id=r.task_id JOIN team_attempt a ON a.id=r.attempt_id JOIN team_step s ON s.id=a.step_id
 LEFT JOIN team_member m ON m.id=r.member_id WHERE r.state='sent' AND r.started_at>0`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var l live
		if err := rows.Scan(&l.run, &l.task, &l.team, &l.member, &l.started, &l.last, &l.kind, &l.step, &l.name); err != nil {
			rows.Close()
			return out, err
		}
		ls = append(ls, l)
	}
	rows.Close()
	for _, l := range ls {
		if !s.Has(l.team) {
			continue
		}
		usual, err := usualMillis(ctx, db, l.member, l.kind)
		if err != nil {
			return out, err
		}
		took := now.UnixMilli() - l.started
		if usual == 0 || took < 2*usual || took < StuckMin.Milliseconds() {
			continue
		}
		seen := "它最后一次有动静是 " + time.UnixMilli(max(l.last, l.started)).In(now.Location()).Format("15:04")
		if st := strings.TrimSpace(l.step); st != "" {
			seen += "，在" + clipRunes(oneLine(st), 40)
		}
		if err := add(BNote{Team: l.team, Task: l.task, Kind: "done", Key: fmt.Sprintf("stuck-%d", l.run),
			Text: fmt.Sprintf("%s %s这一轮做了 %d 分钟，平时 %d 分钟左右，超过两倍了。我看了一眼：%s。没有打断它；要停就在任务里点「停止」", Code(l.task), l.name, took/60000, max(1, usual/60000), seen)}); err != nil {
			return out, err
		}
	}
	// 两件活抢同一位成员: asked, with the order the runner would take.
	ids, err := Ready(ctx, db)
	if err != nil {
		return out, err
	}
	type wait struct {
		task, team, member, urgent int64
		name                       string
	}
	byMember := map[int64][]wait{}
	var order []int64
	seenTask := map[int64]bool{}
	for _, id := range ids {
		if seenTask[id] {
			continue
		}
		seenTask[id] = true
		var w wait
		err := db.QueryRowContext(ctx, `SELECT t.id,t.team_id,s.member_id,t.urgent_at,COALESCE(m.name,'') FROM team_task t JOIN team_step s ON s.id=(SELECT MAX(id) FROM team_step WHERE task_id=t.id)
 LEFT JOIN team_member m ON m.id=s.member_id WHERE t.id=?`, id).Scan(&w.task, &w.team, &w.member, &w.urgent, &w.name)
		if err != nil || !s.Has(w.team) {
			continue
		}
		if len(byMember[w.member]) == 0 {
			order = append(order, w.member)
		}
		byMember[w.member] = append(byMember[w.member], w)
	}
	for _, mid := range order {
		ws := byMember[mid]
		if len(ws) < 2 {
			continue
		}
		var busyTask int64
		err := db.QueryRowContext(ctx, "SELECT task_id FROM team_run WHERE member_id=? AND state IN ('recorded','sent') ORDER BY id DESC LIMIT 1", mid).Scan(&busyTask)
		if errors.Is(err, sql.ErrNoRows) {
			continue // free: the runner starts the first now
		}
		if err != nil {
			return out, err
		}
		var open bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM butler_note WHERE kind='ask' AND state='open' AND key LIKE ?)", fmt.Sprintf("pair-%d-%%", mid)).Scan(&open); err != nil {
			return out, err
		}
		if open {
			continue
		}
		a, b := ws[0], ws[1]
		why := "它排在前面"
		if a.urgent > 0 {
			why = "你说过它急"
		}
		if err := add(BNote{Team: a.team, Task: a.task, Kind: "ask", Key: fmt.Sprintf("pair-%d-%d-%d", mid, a.task, b.task), Options: []string{"就这样", Code(b.task) + " 先做"},
			Text: fmt.Sprintf("%s 和 %s 都要用%s（它正在做 %s）。建议：这一轮做完先做 %s（%s），%s 排在后面。", Code(a.task), Code(b.task), a.name, Code(busyTask), Code(a.task), why, Code(b.task))}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// usualMillis is the median time of member's last finished dispatches of
// a kind of step (0: fewer than three).
func usualMillis(ctx context.Context, db *sql.DB, member int64, kind string) (int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT r.ended_at-r.started_at FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id JOIN team_step s ON s.id=a.step_id
 WHERE r.member_id=? AND s.kind=? AND r.state='ended' AND r.started_at>0 AND r.ended_at>r.started_at ORDER BY r.id DESC LIMIT 20`, member, kind)
	if err != nil {
		return 0, err
	}
	ds, err := scanInts(rows)
	if err != nil || len(ds) < 3 {
		return 0, err
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[len(ds)/2], nil
}

// FixNote notes that the runner asked run's member to fix the report's
// header (报告格式不对), once per run.
func FixNote(ctx context.Context, db *sql.DB, run int64, now time.Time, quiet bool) (*BNote, error) {
	var task, teamID int64
	var name string
	if err := db.QueryRowContext(ctx, "SELECT r.task_id,t.team_id,COALESCE(m.name,'') FROM team_run r JOIN team_task t ON t.id=r.task_id LEFT JOIN team_member m ON m.id=r.member_id WHERE r.id=?", run).Scan(&task, &teamID, &name); err != nil {
		return nil, err
	}
	n := BNote{Team: teamID, Task: task, Kind: "done", Key: fmt.Sprintf("fix-%d", run), Night: quiet, At: now.UnixMilli(),
		Text: fmt.Sprintf("%s %s交的报告格式不对，我让它改了重交", Code(task), name)}
	ok, err := addNote(ctx, db, &n)
	if !ok || err != nil {
		return nil, err
	}
	return &n, nil
}

// ChooseNote carries out the owner's choice on ask id (the option's
// place). request makes a repeated tap do nothing again.
func ChooseNote(ctx context.Context, db *sql.DB, env Env, id int64, choice int, request string, now time.Time) (BNote, string, error) {
	n, err := NoteByID(ctx, db, id)
	if err != nil {
		return n, "", err
	}
	if n.Kind != "ask" || choice < 0 || choice >= len(n.Options) {
		return n, "", Invalid("请求无效，请刷新页面后重试。")
	}
	if n.State != "open" {
		if n.Choice >= 0 && n.Choice < len(n.Options) {
			return n, "这件已经定了：「" + n.Options[n.Choice] + "」。", nil
		}
		return n, "这件已经处理过了。", nil
	}
	opt := n.Options[choice]
	text := "好，照你说的：" + opt + "。"
	var rev int64
	var state string
	if n.Task > 0 {
		if err := db.QueryRowContext(ctx, "SELECT revision,state FROM team_task WHERE id=?", n.Task).Scan(&rev, &state); err != nil {
			return n, "", err
		}
	}
	req := "butler-ask-" + strconv.FormatInt(id, 10)
	switch {
	case answerRec(n) > 0:
		r, err := DecideRec(ctx, db, answerRec(n), "accepted", FlowAnswer, 0, now)
		var bad Invalid
		switch {
		case errors.As(err, &bad):
			text = string(bad)
		case err != nil:
			return n, "", err
		case r.Plan != nil && choice < len(r.Plan.Options) && r.Plan.Options[choice].Goal != "":
			text = "好，" + opt + "。"
		default:
			text = "好，就这样，什么都不动。"
		}
	case strings.HasPrefix(n.Key, "readask-"):
		t, err := chooseRead(ctx, db, env, n, choice)
		if err != nil {
			var bad Invalid
			if !errors.As(err, &bad) {
				return n, "", err
			}
			t = string(bad)
		}
		text = t
	case strings.HasPrefix(n.Key, "busyask-") && opt == "再试一次":
		if err := Act(ctx, db, env, n.Team, Action{Task: n.Task, Revision: rev, Kind: "dispatch", Request: req}); err != nil {
			var bad Invalid
			if !errors.As(err, &bad) {
				return n, "", err
			}
			text = string(bad)
		} else {
			text = Code(n.Task) + " 再试一次自动开始。"
		}
	case strings.HasPrefix(n.Key, "unclearask-") && opt == "换一次尝试":
		if err := Act(ctx, db, env, n.Team, Action{Task: n.Task, Revision: rev, Kind: "retry", Request: req}); err != nil {
			var bad Invalid
			if !errors.As(err, &bad) {
				return n, "", err
			}
			text = string(bad)
		} else {
			text = Code(n.Task) + " 换了一次尝试，重新派。"
		}
	case strings.HasPrefix(n.Key, "pair-") && choice == 1:
		parts := strings.Split(n.Key, "-")
		b, _ := strconv.ParseInt(parts[len(parts)-1], 10, 64)
		if _, err := db.ExecContext(ctx, "UPDATE team_task SET urgent_at=?,updated_at=? WHERE id=?", now.UnixMilli(), now.UnixMilli(), b); err != nil {
			return n, "", err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return n, "", err
		}
		defer tx.Rollback()
		if err := event(ctx, tx, b, 0, 0, "urgent", "", "你跟管家说「"+Code(b)+" 先做」：前面正在做的这一轮做完后先做它。", now.UnixMilli()); err != nil {
			return n, "", err
		}
		if err := tx.Commit(); err != nil {
			return n, "", err
		}
		text = Code(b) + " 排到前面：正在做的这一轮做完就先做它。"
	case strings.HasPrefix(n.Key, "pair-"):
		text = "好，按现在的顺序：先做 " + Code(n.Task) + "。"
	case opt == "我去看":
		text = "好，这件等你看。在任务里处理就行，我不再动它。"
	}
	if _, err := db.ExecContext(ctx, "UPDATE butler_note SET state='closed',choice=?,answer=?,ended_at=? WHERE id=? AND state='open'", choice, text, now.UnixMilli(), id); err != nil {
		return n, "", err
	}
	_ = req
	n, err = NoteByID(ctx, db, id)
	return n, text, err
}

// ---- 问管家 (16a-coord, 手机 ⑨): 现在怎么样, T-12 卡在哪 and 这周花了多少
// are answered here from the records; any other question is one read-only
// turn of the butler's model with the team's summary.

var (
	nowQRE   = regexp.MustCompile(`^(团队|大家)?(现在|目前|今天)?(怎么样|咋样|进度(怎么样|如何)?|在做什么|在干嘛|在忙什么|情况(怎么样|如何)?)[了呀啊吗？?。!！]*$`)
	taskQRE  = regexp.MustCompile(`(?i)\bT-?(\d+)\b`)
	costQRE  = regexp.MustCompile(`花了多少|花多少|额度|花费|费用|用了多少|多少钱|多少 ?credits?`)
	askQRE   = regexp.MustCompile(`([吗呢么][？?]?|[？?])$|^(为什么|为啥|怎么|哪|谁|什么时候|多久|多少|是不是|有没有|能不能|会不会)|卡在哪|卡住|进度|怎么样|咋样`)
	stuckQRE = regexp.MustCompile(`卡|怎么样|到哪|进度|在干嘛|在做什么|咋样|情况`)
	workRE   = regexp.MustCompile(`^(帮我|请|麻烦)?(修|加|改|做|新增|新建|去掉|删掉|换成|把|给)`)
)

// IsQuestion says whether the owner's words ask something (answered)
// rather than give work to do (recommended).
func IsQuestion(text string) bool {
	t := strings.TrimSpace(text)
	if workRE.MatchString(t) && !strings.HasSuffix(strings.TrimRight(t, "？?"), "吗") {
		return false
	}
	return nowQRE.MatchString(t) || costQRE.MatchString(t) && utf8.RuneCountInString(t) <= 30 || askQRE.MatchString(t)
}

// LocalAnswer answers the questions the records answer; false: the model
// is asked.
func LocalAnswer(ctx context.Context, db *sql.DB, env Env, teamID int64, text string, now time.Time) (string, bool, error) {
	t := strings.TrimSpace(text)
	if nowQRE.MatchString(t) {
		s, err := TeamNow(ctx, db, env, teamID, now)
		return s, true, err
	}
	if m := taskQRE.FindStringSubmatch(t); m != nil && stuckQRE.MatchString(t) && utf8.RuneCountInString(t) <= 30 {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		s, err := TaskNow(ctx, db, env, teamID, id, now)
		return s, true, err
	}
	if costQRE.MatchString(t) && utf8.RuneCountInString(t) <= 30 {
		s, err := WeekCost(ctx, db, teamID, now)
		return s, true, err
	}
	return "", false, nil
}

// workLine is a task in one line: what it is, who is on it, for how long.
func workLine(ctx context.Context, db *sql.DB, w Work, now time.Time) string {
	label := w.Label
	if label == "" {
		label = stateNames[w.State]
	}
	line := fmt.Sprintf("%s %s：%s", Code(w.ID), clipRunes(w.Title, 24), label)
	if w.Step != nil && w.State == "running" {
		line += "，" + w.Step.Member.Name + "在做"
		if w.Run != nil && w.Run.Started > 0 {
			took := (now.UnixMilli() - w.Run.Started) / 60000
			line += fmt.Sprintf("，已经 %d 分钟", took)
			if u, _ := usualMillis(ctx, db, w.Step.MemberID, w.Step.Kind); u > 0 {
				line += fmt.Sprintf("（平时 %d 分钟左右）", max(1, u/60000))
			}
		}
	}
	if w.Step != nil && w.Step.Round > 1 {
		line += fmt.Sprintf("，第 %d 轮", w.Step.Round)
	}
	return line
}

// TeamNow is 现在怎么样: the tasks waiting for the owner, then the others
// under way, then what was done today.
func TeamNow(ctx context.Context, db *sql.DB, env Env, teamID int64, now time.Time) (string, error) {
	ws, err := ListWork(ctx, db, teamID, env.Handoff)
	if err != nil {
		return "", err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	var mine, doing []string
	done := 0
	for _, w := range ws {
		switch {
		case w.State == "closed":
			if w.Updated >= day {
				done++
			}
		case w.State == "cancelled":
		case w.State == "pending" || w.State == "paused" || w.Hold || w.State == "unclear" || w.State == "draft":
			mine = append(mine, "· "+workLine(ctx, db, w, now))
		default:
			doing = append(doing, "· "+workLine(ctx, db, w, now))
		}
	}
	var b strings.Builder
	switch {
	case len(mine)+len(doing) == 0 && done == 0:
		b.WriteString("现在团队手上没活。跟我说要做什么，我推荐流程和成员。")
	case len(mine)+len(doing) == 0:
		fmt.Fprintf(&b, "今天做完 %d 件，现在手上没活了。", done)
	default:
		fmt.Fprintf(&b, "在做 %d 件", len(doing))
		if len(mine) > 0 {
			fmt.Fprintf(&b, "，%d 件等你", len(mine))
		}
		if done > 0 {
			fmt.Fprintf(&b, "，今天做完 %d 件", done)
		}
		b.WriteString("。")
	}
	if len(mine) > 0 {
		b.WriteString("\n**等你**\n" + strings.Join(mine, "\n"))
	}
	if len(doing) > 0 {
		b.WriteString("\n**在做**\n" + strings.Join(doing, "\n"))
	}
	return b.String(), nil
}

// TaskNow is T-12 卡在哪: where it is, how long it has taken against the
// usual, and the last records.
func TaskNow(ctx context.Context, db *sql.DB, env Env, teamID, id int64, now time.Time) (string, error) {
	w, err := GetWork(ctx, db, teamID, id, env.Handoff)
	if err != nil {
		var bad Invalid
		if errors.As(err, &bad) || errors.Is(err, sql.ErrNoRows) {
			return "这个团队里没有 " + Code(id) + "。", nil
		}
		return "", err
	}
	var b strings.Builder
	b.WriteString(workLine(ctx, db, *w, now) + "。")
	if w.State == "running" && w.Run != nil && w.Run.Started > 0 && w.Step != nil {
		took := now.UnixMilli() - w.Run.Started
		if u, _ := usualMillis(ctx, db, w.Step.MemberID, w.Step.Kind); u > 0 {
			switch {
			case took >= 2*u && took >= StuckMin.Milliseconds():
				b.WriteString("超过平时两倍了，算卡住，我会去看一眼。")
			case took > u:
				fmt.Fprintf(&b, "比平时慢一点，还不算卡；到 %d 分钟还没交我去看看。", max(StuckMin.Milliseconds(), 2*u)/60000)
			default:
				fmt.Fprintf(&b, "预计还要 %d 分钟左右。", max(1, (u-took)/60000))
			}
		}
	}
	if w.Reason != "" {
		b.WriteString("\n" + clipRunes(oneLine(w.Reason), 160))
	}
	var last []string
	for i := len(w.Events) - 1; i >= 0 && len(last) < 3; i-- {
		last = append(last, "· "+clipRunes(oneLine(w.Events[i].Text), 80))
	}
	if len(last) > 0 {
		b.WriteString("\n**最近**\n" + strings.Join(last, "\n"))
	}
	return b.String(), nil
}

// WeekCost is 这周花了多少: the team's credits in the last seven days,
// the tasks that took most, and the butler's own share.
func WeekCost(ctx context.Context, db *sql.DB, teamID int64, now time.Time) (string, error) {
	since := now.Add(-7 * 24 * time.Hour).UnixMilli()
	var runs, checks, butler float64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(r.credits),0) FROM team_run r JOIN team_task t ON t.id=r.task_id WHERE t.team_id=? AND r.created_at>=?", teamID, since).Scan(&runs); err != nil {
		return "", err
	}
	_ = db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_check WHERE team_id=? AND started_at>=?", teamID, since).Scan(&checks)
	if err := db.QueryRowContext(ctx, "SELECT COALESCE((SELECT SUM(credits) FROM butler_rec WHERE team_id=? AND created_at>=?),0)+COALESCE((SELECT SUM(credits) FROM butler_note WHERE team_id=? AND created_at>=?),0)", teamID, since, teamID, since).Scan(&butler); err != nil {
		return "", err
	}
	total := runs + checks + butler
	if total == 0 {
		return "这 7 天团队还没花额度。", nil
	}
	f := func(v float64) string { return strconv.FormatFloat(float64(int(v*10+0.5))/10, 'f', -1, 64) }
	var b strings.Builder
	fmt.Fprintf(&b, "这 7 天团队一共花了 %s 额度：派活 %s", f(total), f(runs))
	if checks > 0 {
		fmt.Fprintf(&b, "，定期检查 %s", f(checks))
	}
	fmt.Fprintf(&b, "，管家推荐和回答 %s。", f(butler))
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.title,SUM(r.credits) c FROM team_run r JOIN team_task t ON t.id=r.task_id WHERE t.team_id=? AND r.created_at>=?
 GROUP BY t.id HAVING c>0 ORDER BY c DESC LIMIT 3`, teamID, since)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var top []string
	for rows.Next() {
		var id int64
		var title string
		var c float64
		if err := rows.Scan(&id, &title, &c); err != nil {
			return "", err
		}
		top = append(top, fmt.Sprintf("· %s %s：%s", Code(id), clipRunes(title, 20), f(c)))
	}
	if len(top) > 0 {
		b.WriteString("\n**花得最多的**\n" + strings.Join(top, "\n"))
	}
	return b.String(), rows.Err()
}

// AskQuestion records the owner's question to team's butler: answered at
// once from the records, or thinking (the runner asks the model with
// butler b). The same request again returns the first.
func AskQuestion(ctx context.Context, db *sql.DB, env Env, teamID int64, text, request, source string, b Butler, now time.Time) (BNote, bool, error) {
	if !requestRE.MatchString(request) {
		return BNote{}, false, Invalid("请求无效，请刷新页面后重试。")
	}
	key := "qa-" + request
	if n, err := scanNote(db.QueryRowContext(ctx, "SELECT "+noteCols+" FROM butler_note WHERE key=?", key)); err == nil {
		return n, true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return BNote{}, false, err
	}
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > MaxGoal || !printable(strings.NewReplacer("\n", " ", "\t", " ").Replace(text)) {
		return BNote{}, false, Invalid("请写一句要问管家的话。")
	}
	answer, ok, err := LocalAnswer(ctx, db, env, teamID, text, now)
	if err != nil {
		return BNote{}, false, err
	}
	n := BNote{Team: teamID, Kind: "qa", Key: key, Text: text, Source: source, At: now.UnixMilli()}
	if ok {
		n.State, n.Answer, n.Ended = "ready", answer+"\n（本机直接查的，没有调用 AI）", now.UnixMilli()
	} else {
		if !butlerTools[b.Tool] {
			return BNote{}, false, Invalid("这台 Mac 上还没有连好的 AI 工具，管家答不了。先去「连接」里接上 Kiro、Claude Code 或 Codex。")
		}
		var thinking bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM butler_note WHERE team_id=? AND kind='qa' AND state='thinking')", teamID).Scan(&thinking); err != nil {
			return BNote{}, false, err
		}
		if thinking {
			return BNote{}, false, Invalid("管家还在想上一个问题，等它答完再问。")
		}
		n.State, n.Tool, n.Model, n.Effort = "thinking", b.Tool, b.Model, b.Effort
	}
	if _, err := addNote(ctx, db, &n); err != nil {
		return BNote{}, false, err
	}
	n, err = NoteByID(ctx, db, n.ID)
	return n, false, err
}

// QATurn is what the runner needs for question id's turn.
type QATurn struct {
	Note    BNote
	Project string
	Team    string
	Prompt  string
}

// PrepareQA is question id's turn, nil when it is no longer thinking.
func PrepareQA(ctx context.Context, db *sql.DB, env Env, id int64, now time.Time) (*QATurn, error) {
	n, err := NoteByID(ctx, db, id)
	if err != nil || n.Kind != "qa" || n.State != "thinking" {
		return nil, err
	}
	t, err := teamByID(ctx, db, n.Team)
	if err != nil {
		return nil, err
	}
	summary, err := TeamNow(ctx, db, env, t.ID, now)
	if err != nil {
		return nil, err
	}
	cost, err := WeekCost(ctx, db, t.ID, now)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "你是 AgentRelay 里团队「%s」的管家，常驻在这个团队。用户问了你一句话，请用中文简短回答（三五句以内，先说结论）。\n", t.Name)
	b.WriteString("这一轮只能读，不能改项目里的任何文件，不要跑会写东西的命令。可以读项目里的代码、文档和任务目录，帮你答准。不要替成员干活；要做的事，建议用户跟你说「要做什么」，你再推荐流程。\n\n")
	fmt.Fprintf(&b, "## 用户的问题\n%s\n\n## 团队现在\n%s\n\n## 这 7 天的额度\n%s\n\n", n.Text, summary, cost)
	b.WriteString("## 成员\n")
	for _, m := range teamMembers(t) {
		fmt.Fprintf(&b, "- %s（%s，%s）\n", m.Name, roleNames[m.Role], toolNames[m.Tool])
	}
	fmt.Fprintf(&b, "\n项目目录：%s\n", t.Project)
	if n.Task > 0 {
		b.WriteString(TaskContext(ctx, db, n.Task))
	}
	return &QATurn{Note: n, Project: t.Project, Team: t.Name, Prompt: b.String()}, nil
}

// EndQA records the end of question id's turn.
func EndQA(ctx context.Context, db *sql.DB, id int64, e Ended, sid string, now time.Time) (BNote, error) {
	answer := strings.TrimSpace(cut(redact.Screen(e.Reply), MaxReply))
	if !e.OK || answer == "" {
		why := e.Error
		if why == "" {
			why = "没有回答"
		}
		answer = "管家这次没答上来：" + why + "。可以换个说法再问，或者问「现在怎么样」。"
	}
	if _, err := db.ExecContext(ctx, "UPDATE butler_note SET state='ready',answer=?,session_id=?,credits=?,ended_at=? WHERE id=? AND state='thinking'", answer, sid, e.Credits, now.UnixMilli(), id); err != nil {
		return BNote{}, err
	}
	return NoteByID(ctx, db, id)
}

// QASession records the session of question id's turn.
func QASession(ctx context.Context, db *sql.DB, id int64, sid string) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_note SET session_id=? WHERE id=?", sid, id)
	return err
}

// StaleQAs ends team's questions thinking longer than ButlerLimit and a
// minute (the process that ran them is gone).
func StaleQAs(ctx context.Context, db *sql.DB, teamID int64, now time.Time) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_note SET state='ready',answer='管家这次没答上来：想得太久，没有想完。可以再问一次。',ended_at=? WHERE team_id=? AND kind='qa' AND state='thinking' AND created_at<?",
		now.UnixMilli(), teamID, now.Add(-ButlerLimit-time.Minute).UnixMilli())
	return err
}
