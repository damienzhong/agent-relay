package card

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/scheduler"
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

// convView is the conversation a card belongs to, shown on each of its
// cards the way an IDE tab shows its session (Lark: the header's second
// line 「#2 · <标题>」), so the owner can tell which conversation a card is
// in. Conv is the conversation's title (screened): the imported session's
// title, or the start of the message that began the task. Fresh: the first
// round of a task a message began (「新会话」).
type convView struct {
	Conv  string `json:"conv,omitempty"`
	Fresh bool   `json:"fresh,omitempty"`
}

type taskView struct {
	convView
	TaskID    int64  `json:"task_id"`
	Number    int64  `json:"number"`
	RoundID   int64  `json:"round_id"`
	Executor  string `json:"executor,omitempty"`
	Kind      string `json:"kind,omitempty"`      // git or plain
	Workspace string `json:"workspace,omitempty"` // the workspace's name
	State     string `json:"state"`
	FollowUp  bool   `json:"follow_up,omitempty"`
	// Title is the start of the owner's message (screened) for the card's
	// title; Quote the message itself, quoted while the round is queued or
	// running and dropped when it ends (design「数据模型」).
	Title string `json:"title,omitempty"`
	Quote string `json:"quote,omitempty"`
	// ResultCard is the round's result message: the task card then only
	// points to it.
	ResultCard int64 `json:"result_card,omitempty"`
	// ResultLost: the result message was given up and its reply is in this
	// card, so a later update must not point to a result message again.
	ResultLost bool `json:"result_lost,omitempty"`
	// Moved: the owner approved an action in the round, which went on in a
	// new task card under the approval card (R1.4); this card only points
	// down and takes no more updates.
	Moved bool `json:"moved,omitempty"`
	// Refused: the 附件没发出去 card of the round's files is queued.
	Refused bool     `json:"refused,omitempty"`
	Steps   []string `json:"steps,omitempty"`
	// StepCount is all the steps the round took; Steps are the last few.
	StepCount int    `json:"step_count,omitempty"`
	Waiting   string `json:"waiting,omitempty"`
	Stop      bool   `json:"stop,omitempty"`
	// The reply: its first page (card markdown), how many pages it has in
	// all, the cards of the others, and whether it was cut at maxPages.
	First     string  `json:"first,omitempty"`
	Paged     bool    `json:"paged,omitempty"`
	Pages     int     `json:"pages,omitempty"`
	PageCards []int64 `json:"page_cards,omitempty"`
	Cut       int     `json:"cut,omitempty"`
	// FullText is the name of the file the whole reply is sent in when it
	// is longer than fullTextPages pages (kiro-bridge: 完整 .md); "" when
	// none is sent or sending it failed.
	FullText string    `json:"full_text,omitempty"`
	Out      []OutFile `json:"-"`                // the 【图片】/【文件】 lines; raw paths, never stored
	Unsent   []Unsent  `json:"unsent,omitempty"` // shown as 没有发送
	// Files lists the first maxListed changes, deletions first; the counts
	// cover all of them.
	Files     []fileView  `json:"files,omitempty"`
	Added     int         `json:"added,omitempty"`
	Modified  int         `json:"modified,omitempty"`
	Deleted   int         `json:"deleted,omitempty"`
	Git       *gitView    `json:"git,omitempty"`
	Test      *testView   `json:"test,omitempty"`
	Proxies   []proxyView `json:"proxies,omitempty"`
	Skipped   []string    `json:"skipped,omitempty"`
	Reason    string      `json:"reason,omitempty"`
	ErrorCode string      `json:"error_code,omitempty"`
	Notes     []string    `json:"notes,omitempty"`
	ElapsedMs int64       `json:"elapsed_ms,omitempty"`
	Credits   float64     `json:"credits,omitempty"`
	// TokensIn and TokensOut are a custom model round's tokens.
	TokensIn  int64  `json:"tokens_in,omitempty"`
	TokensOut int64  `json:"tokens_out,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Route     string `json:"route,omitempty"` // why that model
	Full      bool   `json:"full,omitempty"`  // the round ran with the owner's 完全权限
	// The end's small print: context usage (nil: not reported), the
	// account's credits text and the end time.
	// PlanRound: the reply is a proposal to hand the job to an AI team
	// (PlanTeam, "" when the project has none): the card offers the choice.
	PlanRound int64    `json:"plan_round,omitempty"`
	PlanTeam  string   `json:"plan_team,omitempty"`
	CtxPct    *float64 `json:"ctx,omitempty"`
	Quota     string   `json:"quota,omitempty"`
	EndedMs   int64    `json:"ended,omitempty"`
	Total     int      `json:"total,omitempty"`
}

type gitView struct {
	Branch string `json:"branch"` // checked out at the end of the round; "" when detached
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

type pageView struct {
	convView
	TaskID int64  `json:"task_id"`
	Number int64  `json:"number"`
	Text   string `json:"text"` // card markdown
	Page   int    `json:"page"` // 2…Pages
	Pages  int    `json:"pages"`
	// Title is the round's state word and Status its color (R4.3): the
	// page's title is 「<状态>｜续 k/N」.
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
}

type pushView struct {
	Remote string `json:"remote"`
	Branch string `json:"branch"`
	PR     bool   `json:"pr,omitempty"`
	Base   string `json:"base,omitempty"`
}

type approvalView struct {
	convView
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
	// Title is the round's task title: the first 24 characters of its message.
	Title        string `json:"title,omitempty"`
	Via          string `json:"via,omitempty"` // console: decided on the Mac
	NoRoundGrant bool   `json:"no_round_grant,omitempty"`
}

type verifyView struct {
	VerifyID string `json:"verify_id"`
	State    string `json:"state"`
	AtMs     int64  `json:"at"`
	DoneAtMs int64  `json:"done_at,omitempty"`
	// Contact: the card that answers the owner's first message on the
	// setup page's third screen (「是你本人吗？」), not the 验通 card.
	Contact bool `json:"contact,omitempty"`
}

type noticeView struct {
	Session   string `json:"session"`
	Workspace string `json:"workspace,omitempty"`
	CardID    int64  `json:"card_id,omitempty"` // the push's first card: its 在手机上接着做
	Group     bool   `json:"group,omitempty"`   // in a group chat: no 在手机上接着做
	Title     string `json:"title"`
	Text      string `json:"text"`
	Page      int    `json:"page"`
	Pages     int    `json:"pages"`
	// Ask: the conclusion ends with a question (「等你回复」, kiro-bridge).
	Ask bool `json:"ask,omitempty"`
	// Model is the session's model for the footer; "" shows a dash.
	Model string `json:"model,omitempty"`
	// Host, CtxPct, Quota and AtMs are the footer's facts (kiro-bridge):
	// this Mac, the session's context usage, the account's credits and
	// when the turn ended.
	Host   string   `json:"host,omitempty"`
	CtxPct *float64 `json:"ctx,omitempty"`
	Quota  string   `json:"quota,omitempty"`
	AtMs   int64    `json:"at,omitempty"`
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
// reply's pages, the files not sent).
func (v *taskView) mergeTask(in scheduler.TaskCard, screen func(string) string) {
	v.TaskID, v.Number, v.RoundID = in.TaskID, in.Number, in.RoundID
	v.Executor, v.Kind, v.State, v.FollowUp = string(in.Executor), in.Kind, string(in.State), in.FollowUp
	if p := strings.TrimSpace(screen(in.Prompt)); p != "" && v.Title == "" {
		v.Title, v.Quote = titleOf(p), cutRunes(p, quoteRunes)
	}
	if v.ended() {
		v.Quote = ""
	}
	v.Steps, v.StepCount = nil, in.StepCount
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
		v.Git = &gitView{Branch: screen(g.Branch)}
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
	v.Reason, v.ErrorCode = in.Reason, in.ErrorCode
	v.Notes = append([]string(nil), in.Notes...)
	v.ElapsedMs, v.Credits = in.Elapsed.Milliseconds(), in.Credits
	v.TokensIn, v.TokensOut = in.InputTokens, in.OutputTokens
	v.Model, v.Effort, v.Route = in.Model, in.Effort, oneLine(screen(in.Route), 16)
	v.Full = in.FullAccess
	v.PlanRound, v.PlanTeam = in.PlanRound, in.PlanTeam
	v.CtxPct = nil
	if in.ContextKnown {
		pct := in.ContextPct
		v.CtxPct = &pct
	}
	v.Quota, v.EndedMs = oneLine(screen(in.Quota), 40), ms(in.EndedAt)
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
	if in.Via != "" {
		v.Via = in.Via
	}
	if in.NoRoundGrant {
		v.NoRoundGrant = true
	}
}

// How much of the owner's message a task card shows: in its title, and
// quoted (as the old bridge).
const (
	titleRunes = 24
	quoteRunes = 300
)

// ended reports whether the round is over.
func (v *taskView) ended() bool {
	return v.State == string(scheduler.CardDone) || v.State == string(scheduler.CardNotDone) ||
		v.State == string(scheduler.CardNeedsOwner)
}

// titleOf is the start of the owner's message in a card title (kiro-bridge):
// line breaks become spaces, nothing else changes, and there is no ellipsis.
func titleOf(p string) string {
	r := []rune(strings.NewReplacer("\r\n", " ", "\n", " ").Replace(p))
	if len(r) > titleRunes {
		r = r[:titleRunes]
	}
	return string(r)
}

// cutRunes keeps at most n characters of s, lines and all.
func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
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
