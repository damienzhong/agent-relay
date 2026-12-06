package card

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/putback"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// envelope is a card row's content (card.content): what the card shows,
// already screened for credentials, and what its delivery needs across a
// restart. Exactly one view is set.
type envelope struct {
	V int `json:"v"`
	// Key is the idempotency key of the first send: Lark's uuid, DingTalk's
	// cardBizId (also the card's platform_id from before the first send).
	Key string `json:"key,omitempty"`
	// ReplyTo is the platform message the first send answers; ReplyCard,
	// when set, is the card whose platform message it answers.
	ReplyTo   string `json:"reply_to,omitempty"`
	ReplyCard int64  `json:"reply_card,omitempty"`
	// After holds the first send back until card After has delivered
	// revision AfterRev (or gave up): pages and reminders come after their
	// task card.
	After    int64 `json:"after,omitempty"`
	AfterRev int64 `json:"after_rev,omitempty"`
	FirstTry int64 `json:"first_try,omitempty"` // ms of the first send attempt
	SentAt   int64 `json:"sent_at,omitempty"`   // ms of the first successful send
	// Progress: the wanted revision is a progress update (at least a
	// second after the previous send). Quiet: it only greys out buttons,
	// so a card too old to update gets no text instead.
	Progress bool `json:"progress,omitempty"`
	Quiet    bool `json:"quiet,omitempty"`

	Task     *taskView     `json:"task,omitempty"`
	Page     *pageView     `json:"page,omitempty"`
	Approval *approvalView `json:"approval,omitempty"`
	Conflict *conflictView `json:"conflict,omitempty"`
	Verify   *verifyView   `json:"verify,omitempty"`
	Notice   *noticeView   `json:"notice,omitempty"`
	Line     *lineView     `json:"line,omitempty"`
}

// maxListed is how many files a card lists; more are counted.
const maxListed = 5

// maxPathRunes is how much of a path a card shows (its end).
const maxPathRunes = 80

type fileView struct {
	Path   string `json:"path"`
	Change string `json:"change"` // added, modified or deleted
}

type taskView struct {
	TaskID    int64    `json:"task_id"`
	Number    int64    `json:"number"`
	RoundID   int64    `json:"round_id"`
	Executor  string   `json:"executor,omitempty"`
	Kind      string   `json:"kind,omitempty"`      // git or plain
	Workspace string   `json:"workspace,omitempty"` // the workspace's name
	State     string   `json:"state"`
	FollowUp  bool     `json:"follow_up,omitempty"`
	Steps     []string `json:"steps,omitempty"`
	Waiting   string   `json:"waiting,omitempty"`
	Stop      bool     `json:"stop,omitempty"`
	// The reply: its first page (card markdown), how many pages it has in
	// all, the cards of the others, and whether it was cut at maxPages.
	First     string    `json:"first,omitempty"`
	Paged     bool      `json:"paged,omitempty"`
	Pages     int       `json:"pages,omitempty"`
	PageCards []int64   `json:"page_cards,omitempty"`
	Cut       int       `json:"cut,omitempty"`
	Out       []OutFile `json:"-"`                // the 【图片】/【文件】 lines; raw paths, never stored
	Unsent    []Unsent  `json:"unsent,omitempty"` // shown as 没有发送
	// Files lists the first maxListed changes, deletions first; the counts
	// cover all of them.
	Files     []fileView   `json:"files,omitempty"`
	Added     int          `json:"added,omitempty"`
	Modified  int          `json:"modified,omitempty"`
	Deleted   int          `json:"deleted,omitempty"`
	Git       *gitView     `json:"git,omitempty"`
	Test      *testView    `json:"test,omitempty"`
	Proxies   []proxyView  `json:"proxies,omitempty"`
	Skipped   []string     `json:"skipped,omitempty"`
	PutBack   string       `json:"put_back,omitempty"`
	Reason    string       `json:"reason,omitempty"`
	ErrorCode string       `json:"error_code,omitempty"`
	Notes     []string     `json:"notes,omitempty"`
	ElapsedMs int64        `json:"elapsed_ms,omitempty"`
	Credits   float64      `json:"credits,omitempty"`
	Outcome   *outcomeView `json:"outcome,omitempty"`
	Super     bool         `json:"superseded,omitempty"`
	Total     int          `json:"total,omitempty"`
}

type gitView struct {
	Branch       string `json:"branch"`
	Commits      int    `json:"commits"`
	Insertions   int    `json:"insertions"`
	Deletions    int    `json:"deletions"`
	MergeCommand string `json:"merge,omitempty"`
}

type testView struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit"`
}

type proxyView struct {
	Kind   string `json:"kind"`
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
}

// outcomeView is the task's latest put-back or undo, or 先不放.
type outcomeView struct {
	State     string     `json:"state"` // done, failed, rolled_back, waiting_choice; not_now
	TaskState string     `json:"task_state,omitempty"`
	Undo      bool       `json:"undo,omitempty"`
	AtMs      int64      `json:"at"`
	Written   int        `json:"written,omitempty"`
	Kept      int        `json:"kept,omitempty"`
	Held      []heldView `json:"held,omitempty"` // the first maxListed
	HeldTotal int        `json:"held_total,omitempty"`
}

type heldView struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type pageView struct {
	TaskID int64  `json:"task_id"`
	Number int64  `json:"number"`
	Text   string `json:"text"` // card markdown
	Page   int    `json:"page"` // 2…Pages
	Pages  int    `json:"pages"`
}

type pushView struct {
	Remote string `json:"remote"`
	Branch string `json:"branch"`
	PR     bool   `json:"pr,omitempty"`
	Base   string `json:"base,omitempty"`
}

type approvalView struct {
	ApprovalID  int64     `json:"approval_id"`
	TaskID      int64     `json:"task_id"`
	Number      int64     `json:"number"`
	State       string    `json:"state"`
	Source      string    `json:"source,omitempty"`
	DecidedAtMs int64     `json:"decided_at,omitempty"`
	Summary     string    `json:"summary"`
	RuleID      string    `json:"rule,omitempty"`
	Push        *pushView `json:"push,omitempty"`
	ExpiresAtMs int64     `json:"expires_at,omitempty"`
}

type conflictFile struct {
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	ModTime int64  `json:"mtime,omitempty"`
}

type conflictView struct {
	PutBackID  int64          `json:"put_back_id"`
	TaskID     int64          `json:"task_id"`
	Number     int64          `json:"number"`
	Undo       bool           `json:"undo,omitempty"`
	Files      []conflictFile `json:"files,omitempty"`
	Total      int            `json:"total,omitempty"`
	Choice     string         `json:"choice,omitempty"`
	ChosenAtMs int64          `json:"chosen_at,omitempty"`
}

type verifyView struct {
	VerifyID string `json:"verify_id"`
	State    string `json:"state"`
	AtMs     int64  `json:"at"`
	DoneAtMs int64  `json:"done_at,omitempty"`
}

type noticeView struct {
	Session string `json:"session"`
	Title   string `json:"title"`
	Text    string `json:"text"`
	Page    int    `json:"page"`
	Pages   int    `json:"pages"`
}

// lineView is a one-line text message (a completion reminder).
type lineView struct {
	Text string `json:"text"`
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// shortPath keeps the end of a long path, where the file name is.
func shortPath(p string) string {
	if utf8.RuneCountInString(p) <= maxPathRunes {
		return p
	}
	r := []rune(p)
	return "…" + string(r[len(r)-maxPathRunes+1:])
}

var changeOrder = map[string]int{"deleted": 0, "added": 1, "modified": 2}

// files orders changes deletions first (then new, then modified files,
// each in path order), keeps the first maxListed and counts all.
func (v *taskView) files(all []scheduler.FileChange, screen func(string) string) {
	v.Files, v.Added, v.Modified, v.Deleted = nil, 0, 0, 0
	sorted := append([]scheduler.FileChange(nil), all...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := changeOrder[sorted[i].Change], changeOrder[sorted[j].Change]
		if a != b {
			return a < b
		}
		return sorted[i].Path < sorted[j].Path
	})
	for _, f := range sorted {
		switch f.Change {
		case "added":
			v.Added++
		case "deleted":
			v.Deleted++
		default:
			v.Modified++
		}
		if len(v.Files) < maxListed {
			v.Files = append(v.Files, fileView{Path: shortPath(screen(f.Path)), Change: f.Change})
		}
	}
	v.Total = len(sorted)
}

// mergeTask applies a TaskCard: it carries the round's whole state, so it
// replaces what the card shows, except what only this package knows (the
// reply's pages, the files not sent) and the put-back outcome shown since.
func (v *taskView) mergeTask(in scheduler.TaskCard, screen func(string) string) {
	v.TaskID, v.Number, v.RoundID = in.TaskID, in.Number, in.RoundID
	v.Executor, v.Kind, v.State, v.FollowUp = string(in.Executor), in.Kind, string(in.State), in.FollowUp
	v.Steps = nil
	for _, s := range in.Steps {
		if s = strings.TrimSpace(screen(s)); s != "" {
			v.Steps = append(v.Steps, oneLine(s, 120))
		}
	}
	v.Waiting = oneLine(screen(in.Waiting), 120)
	v.Stop = in.Stop
	v.files(in.Files, screen)
	v.Git = nil
	if g := in.Git; g != nil {
		v.Git = &gitView{Branch: screen(g.Branch), Commits: g.Commits, Insertions: g.Insertions, Deletions: g.Deletions,
			MergeCommand: screen(g.MergeCommand)}
	}
	v.Test = nil
	if t := in.Test; t != nil && t.Command != "" {
		v.Test = &testView{Command: screen(t.Command), ExitCode: t.ExitCode}
	}
	v.Proxies = nil
	for _, p := range in.Proxies {
		v.Proxies = append(v.Proxies, proxyView{Kind: p.Kind, Remote: screen(p.Remote), Branch: screen(p.Branch), State: p.State,
			Result: screen(p.Result)})
	}
	v.Skipped = nil
	for _, s := range in.Skipped {
		v.Skipped = append(v.Skipped, oneLine(screen(s), 120))
	}
	v.PutBack, v.Reason, v.ErrorCode = in.PutBack, in.Reason, in.ErrorCode
	v.Notes = append([]string(nil), in.Notes...)
	v.ElapsedMs, v.Credits = in.Elapsed.Milliseconds(), in.Credits
}

func (v *taskView) mergePutBack(in scheduler.TaskPutBack, screen func(string) string) {
	o := &outcomeView{State: in.State, TaskState: in.TaskState, Undo: in.Undo, AtMs: ms(in.At), Written: len(in.Written),
		Kept: len(in.Kept), HeldTotal: len(in.Held)}
	for _, h := range in.Held {
		if len(o.Held) == maxListed {
			break
		}
		o.Held = append(o.Held, heldView{Path: shortPath(screen(h.Path)), Reason: h.Reason})
	}
	v.Outcome = o
}

// putBackState is the task's put-back state as the card knows it: the
// latest outcome's, otherwise the one the round ended with.
func (v *taskView) putBackState() string {
	if v.Outcome != nil && v.Outcome.TaskState != "" {
		return v.Outcome.TaskState
	}
	if v.Outcome != nil && v.Outcome.State == task.PutBackNotNow {
		return task.PutBackNotNow
	}
	return v.PutBack
}

func (v *approvalView) merge(in scheduler.ApprovalCard, screen func(string) string) {
	v.ApprovalID, v.TaskID, v.Number = in.ApprovalID, in.TaskID, in.Number
	v.State, v.Source = string(in.State), string(in.Source)
	if v.State == "" {
		v.State = "pending"
	}
	v.DecidedAtMs = ms(in.DecidedAt)
	if s := oneLine(screen(in.Summary), 200); s != "" {
		v.Summary = s
	}
	if in.RuleID != "" {
		v.RuleID = in.RuleID
	}
	if p := in.Push; p != nil {
		v.Push = &pushView{Remote: screen(p.Remote), Branch: screen(p.Branch), PR: p.PR, Base: screen(p.Base)}
	}
	if !in.ExpiresAt.IsZero() {
		v.ExpiresAtMs = ms(in.ExpiresAt)
	}
}

func (v *conflictView) merge(in scheduler.ConflictCard, now time.Time, screen func(string) string) {
	v.PutBackID, v.TaskID, v.Number, v.Undo = in.PutBackID, in.TaskID, in.Number, in.Undo
	if len(in.Conflicts) > 0 {
		v.Files, v.Total = nil, len(in.Conflicts)
		for _, c := range sortedConflicts(in.Conflicts) {
			if len(v.Files) == maxListed {
				break
			}
			v.Files = append(v.Files, conflictFile{Path: shortPath(screen(c.Path)), Exists: c.Exists, ModTime: ms(c.ModTime)})
		}
	}
	if in.Choice != "" && v.Choice == "" {
		v.Choice, v.ChosenAtMs = in.Choice, ms(now)
	}
}

func sortedConflicts(cs []putback.Conflict) []putback.Conflict {
	out := append([]putback.Conflict(nil), cs...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// oneLine joins lines with spaces and keeps at most n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		r := []rune(s)
		s = string(r[:n-1]) + "…"
	}
	return s
}
