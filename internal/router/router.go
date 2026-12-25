// Package router turns a verified inbound event into one of the actions of
// design「入站路由」. It only parses: the caller resolves the quoted card
// beforehand (Quote) and carries the action out. "/" commands are only the
// words of the table, followed by a space or the end; any other text
// starting with "/" (a path, say) is ordinary text.
package router

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentrelay/internal/im"
)

// Kind is what an event asks for.
type Kind string

const (
	Message         Kind = "message"          // other text or attachments: continue a task or open one
	NewNext         Kind = "new_next"         // /new: the next message opens a new task
	NewTask         Kind = "new_task"         // /new 内容: open a new task with this content now
	Workspaces      Kind = "workspaces"       // /ws: list the workspaces
	SwitchWorkspace Kind = "switch_workspace" // /ws <编号或名字>
	ListSessions    Kind = "list_sessions"    // /list (task 18)
	UseSession      Kind = "use_session"      // /use <编号> (task 18)
	Status          Kind = "status"           // /status
	Pause           Kind = "pause"            // /pause
	Resume          Kind = "resume"           // /resume
	Help            Kind = "help"             // 帮助, /help
	Decide          Kind = "decide"           // 同意, 不同意, approval buttons
	Stop            Kind = "stop"             // 停止, the stop button
	StopAll         Kind = "stop_all"         // /stop: every running and queued task of the chat (R5.7)
	Unknown         Kind = "unknown"          // a "/" word that is no command: the help in a red card (kiro-bridge)
	Usage           Kind = "usage"            // a command word that locates no task or card: reply its usage
	IDEReply        Kind = "ide_reply"        // a reply to an IDE completion push (task 18)
	Continue        Kind = "continue"         // 接着这件事 on a result message (task 29)
	ProxyModel      Kind = "proxy_model"      // 临时用 <模型> / 不换 (代理断了): Text is the model, "" for 不换
	UseNotice       Kind = "use_notice"       // 在手机上接着做 on an IDE completion push (task 29)
	WorkSiteWrite   Kind = "wt_write"         // 允许 / 不允许 a work site write from this Mac: Number, Approve
	TeamTask        Kind = "team_task"        // a button of an AI team result card: Number is the task, Word the option
	TeamLook        Kind = "team_look"        // 看看 App 在干嘛: Text is the member's name ("" lists them)
	Menu            Kind = "menu"             // the bot menu's 总览 / 等你拍板 / 额度: Word is the key
	TeamWord        Kind = "team_word"        // 暂停 / 继续 / 取消 / 先做 / 进度 replying to an AI team card: Number is the task, Word the code
	PlanChoice      Kind = "plan_choice"      // 交给研发团队 / 就在这里做 on a proposal: Number is the round, Word hand or keep
	Verify          Kind = "verify"           // the setup verification button (tasks 16, 17)
	Remember        Kind = "remember"         // 记住：… : a global rule in the owner's words (Text), done locally
	Ignore          Kind = "ignore"           // nothing to do: an empty message, an unknown button or menu key
)

// Sources of decisions (task.Source).
const (
	SourceButton = "button"
	SourceReply  = "reply"
)

// Quote kinds the router tells apart; they are the card kinds of
// internal/task (task.CardTask, task.CardIDENotice).
const (
	QuoteTask      = "task"
	QuoteIDENotice = "ide_notice"
	// QuoteTeam: an AI team card (Quote.TeamTask is its collaboration task).
	QuoteTeam = "team"
)

// Quote is the card a reply quotes, found by the caller from
// Event.QuotedID (task.CardByPlatformID). TaskID is the task the card
// belongs to; it is 0 for cards without one.
type Quote struct {
	Kind       string // a card kind: task, page, reminder, approval, ide_notice, ...
	TaskID     int64
	RoundID    int64 // task cards
	ApprovalID int64 // approval cards
	IDESession string
	TeamTask   int64 // QuoteTeam
}

// Action is the parsed event. Only the fields of its Kind are set.
type Action struct {
	Kind Kind
	// The target: from a button, a quoted card, or "#n" (Number). A zero
	// target means the chat's state decides (Message, a lone 停止).
	TaskID     int64
	RoundID    int64 // the card's round: quoted task cards
	Number     int64 // "#n"
	ApprovalID int64
	Approve    bool   // Decide
	Source     string // SourceButton or SourceReply
	Word       string // Usage: the word sent alone ("#" for a lone "#n")
	// Text is the prompt (Message, NewTask, IDEReply) or the /ws argument.
	Text string
	// Executor is the AI tool a NewTask asks for ("/codex 内容": codex,
	// claude, kiro); "" is the line's.
	Executor string
	Arg      int    // UseSession: the /list number
	Session  string // IDEReply: the IDE session; UseSession: the session of a /list button
	VerifyID string
	// Workspace is the workspace of a /ws button (SwitchWorkspace); 0 for
	// /ws <编号或名字>.
	Workspace int64
	Card      int64 // UseNotice: the IDE push's card
}

// Parse maps ev to its action. q is the card ev quotes, nil when it quotes
// none or the card is unknown.
func Parse(ev im.Event, q *Quote) Action {
	switch ev.Kind {
	case im.EventCallback:
		if ev.Callback == nil {
			return Action{Kind: Ignore}
		}
		return callback(*ev.Callback)
	case im.EventMenu:
		switch ev.MenuKey {
		case "list":
			return Action{Kind: ListSessions}
		case "status":
			return Action{Kind: Status}
		case "new":
			return Action{Kind: NewNext}
		case "overview", "pending", "quota":
			return Action{Kind: Menu, Word: ev.MenuKey}
		}
		return Action{Kind: Ignore}
	case im.EventMessage:
		return message(ev, q)
	}
	return Action{Kind: Ignore}
}

func callback(cb im.Callback) Action {
	id, ok := positive(cb.ID)
	switch cb.Object {
	case im.CallbackVerify:
		if cb.ID == "" {
			return Action{Kind: Ignore}
		}
		return Action{Kind: Verify, VerifyID: cb.ID}
	case im.CallbackSession: // 接着做 on a /list card: /use that session
		if cb.ID == "" || cb.Option != "" {
			return Action{Kind: Ignore}
		}
		return Action{Kind: UseSession, Session: cb.ID, Source: SourceButton}
	case im.CallbackWorkspace: // 切换 on a /ws card
		if !ok || cb.Option != "" {
			return Action{Kind: Ignore}
		}
		return Action{Kind: SwitchWorkspace, Workspace: id, Source: SourceButton}
	case im.CallbackNotice: // 在手机上接着做 on an IDE push
		if !ok || cb.Option != "" {
			return Action{Kind: Ignore}
		}
		return Action{Kind: UseNotice, Card: id, Source: SourceButton}
	case im.CallbackWorkSite: // 允许 / 不允许 on a work site write from this Mac
		if !ok || (cb.Option != im.OptionApprove && cb.Option != im.OptionDecline) {
			return Action{Kind: Ignore}
		}
		return Action{Kind: WorkSiteWrite, Number: id, Approve: cb.Option == im.OptionApprove, Source: SourceButton}
	case im.CallbackTeam: // 查看证据 / 安排补验 / … on an AI team result card
		if !ok || !im.TeamOption(cb.Option) {
			return Action{Kind: Ignore}
		}
		return Action{Kind: TeamTask, Number: id, Word: cb.Option, Source: SourceButton}
	case im.CallbackPlan: // 交给研发团队 / 就在这里做 on a proposal
		if !ok || (cb.Option != im.OptionHand && cb.Option != im.OptionKeep) {
			return Action{Kind: Ignore}
		}
		return Action{Kind: PlanChoice, Number: id, Word: cb.Option, Source: SourceButton}
	case im.CallbackProxyModel: // 临时用 <模型> / 不换 on the 代理断了 notice
		if cb.ID == "" || cb.Option != "" {
			return Action{Kind: Ignore}
		}
		model := cb.ID
		if model == "-" {
			model = ""
		}
		return Action{Kind: ProxyModel, Text: model, Source: SourceButton}
	}
	if !ok {
		return Action{Kind: Ignore}
	}
	a := Action{Source: SourceButton}
	switch {
	case cb.Object == im.CallbackApproval && (cb.Option == im.OptionApprove || cb.Option == im.OptionDecline):
		a.Kind, a.ApprovalID, a.Approve = Decide, id, cb.Option == im.OptionApprove
	case cb.Object == im.CallbackTask && cb.Option == im.OptionStop:
		a.Kind, a.TaskID = Stop, id
	case cb.Object == im.CallbackTask && cb.Option == im.OptionContinue:
		a.Kind, a.TaskID = Continue, id
	default: // including the put-back buttons of cards sent before task 23
		return Action{Kind: Ignore}
	}
	return a
}

// writeReply is 「允许 7」 or 「不允许 7」, the answer a work site write
// from this Mac asks for in the notification chat.
var writeReply = regexp.MustCompile(`^(允许|不允许)\s*#?(\d+)$`)

func message(ev im.Event, q *Quote) Action {
	text := strings.TrimSpace(ev.Text)
	files := len(ev.Attachments) > 0
	if text == "" && !files {
		return Action{Kind: Ignore}
	}
	// A reply to an AI team card: a fixed word is done locally (no model);
	// other words change the task's need (中途改需求, 需求 41), also
	// without a model. A reply with files is an ordinary message.
	if q != nil && q.Kind == QuoteTeam {
		if !files && q.TeamTask <= -butlerCardBase {
			// A butler's recommendation card (手机 ⑦): 「按新功能做」 does it in
			// that flow; anything else is answered with how to.
			w := teamWords[strings.Trim(text, "。.！!？?，, ")]
			if !strings.HasPrefix(w, "flow-") {
				w = "butler"
			}
			return Action{Kind: TeamWord, Number: q.TeamTask, Word: w, Source: SourceReply, Text: text}
		}
		if !files && q.TeamTask <= -memberCardBase {
			// A member's session card (手机 ⑳): a fixed word acts on its
			// current task; anything else is said to it (插一句话).
			if w, ok := teamWords[strings.Trim(text, "。.！!？?，, ")]; ok && memberWords[w] {
				return Action{Kind: TeamWord, Number: q.TeamTask, Word: w, Source: SourceReply, Text: text}
			}
			return Action{Kind: TeamWord, Number: q.TeamTask, Word: "aside", Source: SourceReply, Text: text}
		}
		if !files && q.TeamTask < 0 {
			// A long-term team's report (负的检查编号): its words add a key
			// result or take one back (撤回), locally.
			return Action{Kind: TeamWord, Number: q.TeamTask, Word: "check", Source: SourceReply, Text: text}
		}
		if !files {
			if w, ok := teamWords[strings.Trim(text, "。.！!？?，, ")]; ok {
				return Action{Kind: TeamWord, Number: q.TeamTask, Word: w, Source: SourceReply, Text: text}
			}
			return Action{Kind: TeamWord, Number: q.TeamTask, Word: "change", Source: SourceReply, Text: text}
		}
		q = nil
	}
	if q != nil && q.TaskID == 0 && q.Kind != QuoteIDENotice {
		q = nil // a card without a task (verify) locates nothing
	}
	// A reply to a proposal (DingTalk has no buttons): the choice, by its words.
	if q != nil && q.RoundID != 0 && !files {
		if w, ok := planWords[strings.TrimRight(text, "。.！! ")]; ok {
			return Action{Kind: PlanChoice, Number: q.RoundID, Word: w, Source: SourceReply, TaskID: q.TaskID, Text: text}
		}
	}
	if strings.HasPrefix(text, "/") && !directive(text) {
		if a, ok := command(text, files); ok {
			return a
		}
	}
	// 看看 App 在干嘛 (手机 ㉒): a member's session card, locally.
	if !files && q == nil {
		if m := lookRE.FindStringSubmatch(text); m != nil {
			name := strings.TrimSpace(m[1] + m[2])
			if name == "成员" || name == "团队" || name == "大家" || name == "团队成员" {
				name = ""
			}
			return Action{Kind: TeamLook, Text: name}
		}
	}
	// 记住：… (技能与记忆): the owner's own rule, recorded locally, no model.
	if !files && q == nil {
		for _, p := range rememberWords {
			if rest := strings.TrimSpace(strings.TrimPrefix(text, p)); strings.HasPrefix(text, p) && rest != "" {
				return Action{Kind: Remember, Text: rest}
			}
		}
	}
	if m := writeReply.FindStringSubmatch(text); m != nil && !files {
		if n, err := strconv.ParseInt(m[2], 10, 64); err == nil && n > 0 {
			return Action{Kind: WorkSiteWrite, Number: n, Approve: m[1] == "允许", Source: SourceReply}
		}
	}
	if !files {
		if a, ok := word(text, q); ok {
			return a
		}
		if a, ok := proxyModel(text); ok {
			return a
		}
	}
	if n, rest, ok := leadingNumber(text); ok {
		if trimEnd(rest) == "" && !files {
			return Action{Kind: Usage, Word: "#"}
		}
		return Action{Kind: Message, Number: n, Text: rest}
	}
	return AsMessage(text, q)
}

// AsMessage is text as a message for the AI, to the task of the card it
// replies to. The scheduler uses it for a "/" word that is no command but
// one of the owner's skills.
func AsMessage(text string, q *Quote) Action {
	switch {
	case q != nil && q.Kind == QuoteIDENotice:
		return Action{Kind: IDEReply, Session: q.IDESession, Text: text}
	case q != nil && q.TaskID != 0:
		return Action{Kind: Message, TaskID: q.TaskID, Text: text}
	}
	return Action{Kind: Message, Text: text}
}

// directive reports whether text starts with a word that steers the
// round rather than a command (/keep: stay in the session; /opus, /sonnet,
// /haiku: the model). The message goes to the task as it is; the scheduler
// takes the words off.
func directive(text string) bool {
	word := text
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		word = text[:i]
	}
	switch strings.ToLower(trimEnd(word)) {
	case "/keep", "/opus", "/sonnet", "/haiku":
		return true
	}
	return false
}

// command parses a "/" command; ok is false for text that is not one. The
// command word is compared ignoring case and a trailing full stop or
// exclamation mark ("/Status。"); so are the arguments of /ws and /use,
// but not the content of /new, /codex, /claude and /kiro.
func command(text string, files bool) (Action, bool) {
	name, arg := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		name, arg = text[:i], strings.TrimSpace(text[i:])
	}
	if arg == "" {
		name = trimEnd(name)
	}
	switch strings.ToLower(name) {
	case "/ws", "/use":
		arg = trimEnd(arg)
	}
	switch strings.ToLower(name) {
	case "/new":
		if arg == "" && !files {
			return Action{Kind: NewNext}, true
		}
		return Action{Kind: NewTask, Text: arg}, true
	case "/codex", "/claude", "/kiro":
		if arg == "" && !files {
			return Action{Kind: Usage, Word: strings.ToLower(name)}, true
		}
		return Action{Kind: NewTask, Text: arg, Executor: strings.TrimPrefix(strings.ToLower(name), "/")}, true
	case "/ws":
		if arg == "" {
			return Action{Kind: Workspaces}, true
		}
		return Action{Kind: SwitchWorkspace, Text: arg}, true
	case "/list":
		return Action{Kind: ListSessions}, true
	case "/use":
		n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(arg, "#"), "＃"))
		if err != nil || n <= 0 {
			return Action{Kind: Usage, Word: "/use"}, true
		}
		return Action{Kind: UseSession, Arg: n}, true
	case "/status":
		return Action{Kind: Status}, true
	case "/pause":
		return Action{Kind: Pause}, true
	case "/resume":
		return Action{Kind: Resume}, true
	case "/help":
		return Action{Kind: Help}, true
	case "/stop":
		return Action{Kind: StopAll}, true
	}
	if strings.HasPrefix(text, "/") {
		return Action{Kind: Unknown, Word: name}, true
	}
	return Action{}, false
}

// The command words of design「入站路由」, normalized (no spaces, ASCII
// lowercased): only 同意, 不同意 and 停止. Any other text is a message.
var words = map[string]Action{
	"同意":  {Kind: Decide, Approve: true},
	"不同意": {Kind: Decide},
	"停止":  {Kind: Stop},
}

// word parses a command word, alone or with "#n" before or after it,
// ignoring white space and a trailing full stop or exclamation mark.
func word(text string, q *Quote) (Action, bool) {
	text = trimEnd(text)
	if text == "帮助" {
		return Action{Kind: Help}, true
	}
	var number int64
	w := normalize(text)
	a, ok := words[w]
	if !ok {
		if n, rest, found := leadingNumber(text); found {
			w, number = normalize(rest), n
		} else if rest, n, found := trailingNumber(text); found {
			w, number = normalize(rest), n
		}
		a, ok = words[w]
	}
	if !ok {
		return Action{}, false
	}
	a.Source, a.Word = SourceReply, w
	switch {
	case number != 0:
		a.Number = number
	case q != nil && q.TaskID != 0:
		a.TaskID = q.TaskID
		if q.Kind == QuoteTask {
			a.RoundID = q.RoundID
		}
		if a.Kind == Decide {
			a.ApprovalID = q.ApprovalID // 0 unless the approval card is quoted: the task's pending approval
		}
	case a.Kind == Stop:
		// A lone 停止 stops the chat's current or latest task (R5.7).
	default:
		return Action{Kind: Usage, Word: w}, true
	}
	return a, true
}

// normalize drops white space and trailing full stops and exclamation
// marks, and lowercases ASCII, so "同 意" and "同意。" match.
func normalize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(unicode.To(unicode.LowerCase, r))
	}
	return trimEnd(b.String())
}

// trimEnd drops trailing white space, full stops and exclamation marks.
func trimEnd(s string) string {
	return strings.TrimRightFunc(s, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("。.！!", r) })
}

// leadingNumber splits "#12 内容" into 12 and "内容".
func leadingNumber(text string) (int64, string, bool) {
	rest, ok := cutHash(text)
	if !ok {
		return 0, "", false
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	n, ok := positive(rest[:i])
	if !ok || i < len(rest) && !startsWithSpaceOrCJK(rest[i:]) {
		return 0, "", false
	}
	return n, strings.TrimSpace(rest[i:]), true
}

// trailingNumber splits "同意 #12" into "同意" and 12.
func trailingNumber(text string) (string, int64, bool) {
	i := strings.LastIndexAny(text, "#＃")
	if i <= 0 {
		return "", 0, false
	}
	_, size := utf8.DecodeRuneInString(text[i:])
	n, ok := positive(text[i+size:])
	if !ok {
		return "", 0, false
	}
	return strings.TrimSpace(text[:i]), n, true
}

func cutHash(s string) (string, bool) {
	if r, ok := strings.CutPrefix(s, "#"); ok {
		return r, true
	}
	return strings.CutPrefix(s, "＃")
}

// startsWithSpaceOrCJK accepts "#12 停止" and "#12停止" but not "#12abc".
func startsWithSpaceOrCJK(s string) bool {
	for _, r := range s {
		return unicode.IsSpace(r) || r > unicode.MaxASCII
	}
	return true
}

func positive(s string) (int64, bool) {
	if s == "" || len(s) > 18 {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

// teamWords are the fixed words of a reply to an AI team card (需求 70).
var teamWords = map[string]string{
	"暂停": "pause", "先停一下": "pause", "停一下": "pause",
	"继续": "resume", "接着做": "resume", "恢复": "resume",
	"取消": "cancel", "不做了": "cancel",
	"先做": "first", "先做这个": "first", "这个急": "first", "这个急，先做": "first", "急，先做": "first",
	"进度": "progress", "看进度": "progress", "到哪了": "progress", "做到哪了": "progress",
	// The answers to a change of the need (中途改需求).
	"按新计划做": "replan", "按新计划": "replan", "重排": "replan",
	"做完再加": "later", "做完这个再加": "later",
	"先不加": "drop", "不加了": "drop",
	// 换流程 (v25 15a): only before the first step has delivered.
	"按新功能做": "flow-feature", "按新功能": "flow-feature", "按新功能走": "flow-feature", "换成新功能": "flow-feature",
	"按小改动做": "flow-small", "按小改动": "flow-small", "按小改动走": "flow-small", "换成小改动": "flow-small",
	"按修问题做": "flow-fix", "按修问题": "flow-fix", "按修问题走": "flow-fix", "换成修问题": "flow-fix",
	"按一个人干": "flow-solo", "一个人干": "flow-solo", "按一个人干做": "flow-solo", "换成一个人干": "flow-solo",
}

// memberCardBase starts the (negative) ids of members' session cards
// among the team cards (team.MemberCardBase).
const memberCardBase = 1 << 40

// butlerCardBase starts the (negative) ids of the butler's recommendation
// cards (team.ButlerCardBase).
const butlerCardBase = 1 << 41

// memberWords are the fixed words that also act from a member's session
// card (on the task it works on).
var memberWords = map[string]bool{"pause": true, "resume": true, "cancel": true, "first": true, "progress": true}

// lookRE is 看看 App 在干嘛 / 看看服务端在做什么 / 看看验收的会话 / 看看成员.
var lookRE = regexp.MustCompile(`^看看\s*(.{1,24}?)\s*(?:在干嘛|在干什么|在做什么|在忙什么|的会话)[？?。！!]?$|^看看(成员|团队|大家|团队成员)[？?。]?$`)

// planWords are the replies that answer a proposal (交给研发团队 / 就在这里做).
// rememberWords start a rule the owner makes in a conversation (team.RememberWords).
var rememberWords = []string{"记住：", "记住:", "以后都记住：", "以后都记住:", "定个规矩：", "定个规矩:"}

var planWords = map[string]string{"交给团队": im.OptionHand, "交给研发团队": im.OptionHand, "交给研发": im.OptionHand,
	"就在这里做": im.OptionKeep, "就在这里接着聊": im.OptionKeep, "在这里做": im.OptionKeep}
