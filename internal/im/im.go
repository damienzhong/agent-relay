// Package im defines the channel side of AgentRelay: IM adapters receive
// platform events, keep only the bound owner's private-chat events (Gate),
// hand them to the scheduler as Events, and send and update its messages and
// cards. Adapters never reference a concrete executor.
package im

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// ID identifies a channel adapter, for example "lark" or "dingtalk".
type ID string

// EventKind is what an inbound event is.
type EventKind string

const (
	// EventMessage is a private message: text, attachments or both,
	// possibly a reply that quotes an earlier message (QuotedID).
	EventMessage EventKind = "message"
	// EventCallback is a card button (Lark card.action.trigger).
	EventCallback EventKind = "callback"
	// EventMenu is a bot menu item (Lark application.bot.menu_v6).
	EventMenu EventKind = "menu"
)

// ChatType is the platform's conversation type, normalized.
type ChatType string

const (
	ChatDirect ChatType = "direct" // Lark chat_type p2p, DingTalk conversationType "1"
	ChatGroup  ChatType = "group"
)

// Attachment references a file or image of a message on the platform. The
// file itself is downloaded later (task 13); only the reference travels.
type Attachment struct {
	Kind        string // "image" or "file"
	Name        string // the file name the platform reports; may be empty
	ResourceKey string // Lark file_key or image_key, DingTalk downloadCode
	Size        int64  // 0 when the platform does not say
}

// Callback is a card button's value: the object the card is about and the
// chosen option (design「按钮回调」). Values are strings as the platform
// returns them; the router parses them.
type Callback struct {
	Object string // CallbackApproval, CallbackTask, CallbackVerify, CallbackSession, CallbackWorkspace or CallbackNotice
	ID     string // approval_id, task_id, verify_id, session_id, workspace_id or notice_id
	Option string // OptionApprove, OptionDecline, OptionStop, OptionContinue; empty for the others
}

// Callback objects and options.
const (
	CallbackApproval = "approval"
	CallbackTask     = "task"
	CallbackVerify   = "verify"
	// The buttons of Lark's command reply cards (task 28): 接着做 on a
	// /list item, 切换 on a /ws item.
	CallbackSession   = "session"
	CallbackWorkspace = "workspace"
	// 在手机上接着做 on an IDE completion push (task 29): ID is the push's
	// card.
	CallbackNotice = "notice"
	// 临时用 <模型> / 不换 on the 代理断了 notice: ID is the model, "-" for
	// 不换.
	CallbackProxyModel = "proxy_model"
	// 允许 / 不允许 on a work site write from this Mac in the notification
	// chat: ID is the write's number, Option OptionApprove or OptionDecline.
	CallbackWorkSite = "wt_write"
	// The buttons of an AI team acceptance's result card (P2.3.1): ID is
	// the collaboration task, Option one of the Team* options.
	CallbackTeam = "team_task"
	// 交给研发团队 / 就在这里做 on a round judged too big for a conversation
	// (v7 第 3 步): ID is the round, Option OptionHand or OptionKeep.
	CallbackPlan = "plan"
	OptionHand   = "hand"
	OptionKeep   = "keep"

	OptionApprove = "approve"
	OptionDecline = "decline"
	OptionStop    = "stop"
	// OptionContinue is 接着这件事 on a result message (task 29): the task
	// becomes the chat's current task.
	OptionContinue = "continue"
	// The team result card's options: 查看证据, 安排补验, and after 安排补验
	// 查看样例与验证步骤 and 稍后处理.
	OptionEvidence   = "evidence"
	OptionSupplement = "supplement"
	OptionSteps      = "steps"
	OptionLater      = "later"
)

// TeamOption reports whether o is an option of the team result card.
func TeamOption(o string) bool {
	return wordOptions[o] || o == "br-ok" || o == "br-pc" || o == "br-look" || butlerOptionRE.MatchString(o) || o == "chk-dev" || o == "chk-skip" || o == "chk-ev" || o == "m-watch" || o == "m-full" || o == "m-ok" || o == "retro-ok" || o == "retro-no" || o == "cfg-ok" || o == "cfg-no" || o == "cfg-redo" || o == "cfg-undo" || delegateOptionRE.MatchString(o) || o == "mem-ok" || o == "mem-no" || o == "evo-all" || o == "evo-pick" || o == "evo-up" || o == "evo-later" || o == "evo-fix" || o == "evo-look" || o == "evo-pstop" || o == "evo-switch" || o == "evo-again" || o == "evo-pfix" || o == OptionEvidence || o == OptionSupplement || o == OptionSteps || o == OptionLater || designOptionRE.MatchString(o) || resendOptionRE.MatchString(o) || assessOptionRE.MatchString(o) || releaseOptionRE.MatchString(o)
}

// resendOptionRE is 重新发送原件 on a product file that did not arrive
// (P2.3.3): the version and the file's place (resend-v2-3).
// butlerOptionRE is an option of a butler's ask (团队管家): its place.
var butlerOptionRE = regexp.MustCompile(`^bn-[0-3]$`)

var delegateOptionRE = regexp.MustCompile(`^dlg-(ok|no|back|re-[0-9]-[0-9])$`)

var resendOptionRE = regexp.MustCompile(`^resend-v[1-9][0-9]{0,2}-[1-9][0-9]?$`)

// assessOptionRE are the options of a test loop's result card (P2.3.4):
// 看证据 / 查看评估, 安排补验, 交给研发处理 and the options of a 需要你决定
// problem, each naming the check step (assess-v12, rule-v12-o2).
// releaseOptionRE are the options of a release card (P3): 查看发布计划,
// 批准, 暂不发布, 查看回滚方案 and 人工接管, each naming the release and, for
// the decisions, the first characters of its plan digest.
var releaseOptionRE = regexp.MustCompile(`^rel(?:(?:view|rb)-v[1-9][0-9]{0,8}|(?:ok|no|man)-v[1-9][0-9]{0,8}-[0-9a-f]{7})$`)

var assessOptionRE = regexp.MustCompile(`^((assess|supp|todev)-v[1-9][0-9]{0,8}|rule-v[1-9][0-9]{0,8}-o[1-4])$`)

// wordOptions are the buttons of an AI team progress card (需求 70): the
// fixed words, done locally (看进度、暂停、继续、取消、先做这个).
var wordOptions = map[string]bool{"w-progress": true, "w-pause": true, "w-resume": true, "w-cancel": true, "w-first": true, "w-watch": true,
	"w-replan": true, "w-later": true, "w-drop": true}

// designOptionRE are the options of a need's design card (P2.3.2): 查看设计稿,
// 提出修改 and 批准, each naming the design version (approve-v2); and of a
// product card (P2.3.3): 查看成品, 反馈修改 and 通过体验, each naming the
// product version (pass-v2).
var designOptionRE = regexp.MustCompile(`^(design|revise|approve|preview|feedback|pass|pick)-v[1-9][0-9]{0,2}$`)

// Event is a normalized inbound event. The adapter fills the identity
// fields from the platform event itself (never from text the sender
// wrote), checks them with Gate.Admit and sets BindingID before handing the
// event on.
type Event struct {
	Kind     EventKind
	Channel  ID
	AppID    string   // Lark app_id, DingTalk chatbotUserId's app (robot code)
	Tenant   string   // Lark tenant_key, DingTalk senderCorpId
	SenderID string   // Lark open_id of the sender or operator, DingTalk senderStaffId
	ChatID   string   // Lark chat_id or open_chat_id, DingTalk conversationId
	ChatType ChatType // direct or group; menu events have none
	// MessageID is the platform message of this event; a reply goes under
	// it. Empty for callbacks and menus.
	MessageID   string
	Text        string
	Attachments []Attachment
	// QuotedID is the platform message a long-press reply quotes (Lark
	// parent_id); empty when the platform does not say (DingTalk, P31).
	QuotedID string
	Callback *Callback // EventCallback only
	MenuKey  string    // EventMenu only: "list", "status" or "new"
	// DedupKey identifies the event across redeliveries: DedupKey(channel,
	// app, platform message or callback ID).
	DedupKey string
	// BindingID is the binding whose owner sent the event, set by the
	// adapter once Gate.Admit accepted it.
	BindingID int64
}

// DedupKey builds Event.DedupKey from the platform, the app and the
// message, callback or event ID (R7.1).
func DedupKey(channel ID, appID, id string) string {
	return "im:" + string(channel) + ":" + appID + ":" + id
}

// Binding is the bound owner of one channel app: what an event must match
// (R3.3, R6.3).
type Binding struct {
	ID      int64 // binding.id
	Channel ID
	AppID   string
	Tenant  string // Lark tenant key, DingTalk corp ID
	OwnerID string // Lark open_id, DingTalk senderStaffId
	ChatID  string // the owner's private chat with the bot
}

// Reasons Check gives for dropping an event.
const (
	DropUnbound   = "unbound"      // no binding, or a binding without owner or chat
	DropChannel   = "channel"      // another platform
	DropApp       = "app"          // another app
	DropTenant    = "tenant"       // another tenant or organization
	DropGroup     = "group"        // not a private chat (group chats are not in the first release)
	DropSender    = "sender"       // someone else, including the bot's own echo
	DropChat      = "chat"         // another conversation than the bound private chat
	DropNoKey     = "no_dedup_key" // the adapter could not identify the event
	DropMalformed = "malformed"    // a callback without a value, a menu without a key, an unknown kind
)

// Check reports why ev must not reach the scheduler for binding b, or ""
// when it is the bound owner's event in the bound private chat. Messages
// must be direct-chat messages in the bound chat; button callbacks must
// come from the bound chat and not from a group (they may not carry a chat
// type); menu events carry no chat, so only the app, tenant and operator
// are checked, and a chat ID, when present, must still be the bound one.
func Check(b Binding, ev Event) string {
	switch {
	case b.ID == 0 || b.OwnerID == "" || b.ChatID == "" || b.AppID == "":
		return DropUnbound
	case ev.Channel != b.Channel:
		return DropChannel
	case ev.AppID != b.AppID:
		return DropApp
	case ev.Tenant != b.Tenant:
		return DropTenant
	case ev.SenderID == "" || ev.SenderID != b.OwnerID:
		return DropSender
	case ev.DedupKey == "":
		return DropNoKey
	}
	switch ev.Kind {
	case EventMessage:
		if ev.ChatType != ChatDirect {
			return DropGroup
		}
	case EventCallback:
		if ev.Callback == nil || ev.Callback.Object == "" {
			return DropMalformed
		}
		// A callback may not say the chat type (Lark gives open_chat_id);
		// the bound chat is the private one.
		if ev.ChatType == ChatGroup {
			return DropGroup
		}
	case EventMenu:
		if ev.MenuKey == "" {
			return DropMalformed
		}
		if ev.ChatID != "" && ev.ChatID != b.ChatID {
			return DropChat
		}
		return ""
	default:
		return DropMalformed
	}
	if ev.ChatID != b.ChatID {
		return DropChat
	}
	return ""
}

// Gate admits the bound owner's events and counts the others by reason.
// The zero value is ready to use and safe for concurrent use.
type Gate struct {
	mu      sync.Mutex
	dropped map[string]int
}

// Admit reports whether ev passes Check for b. An admitted event gets
// b.ID as its BindingID; a dropped one is counted and must be discarded
// unanswered.
func (g *Gate) Admit(b Binding, ev *Event) bool {
	reason := Check(b, *ev)
	if reason == "" {
		ev.BindingID = b.ID
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.dropped == nil {
		g.dropped = map[string]int{}
	}
	g.dropped[reason]++
	return false
}

// Dropped returns the dropped-event counts by reason, for doctor.
func (g *Gate) Dropped() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]int, len(g.dropped))
	for k, v := range g.dropped {
		out[k] = v
	}
	return out
}

// Card is a platform-neutral card. The card renderer (task 12) fills it
// from the scheduler's intents; each adapter turns it into its payload
// (Lark card JSON 2.0, DingTalk advanced card or StandardCard; tasks 16,
// 17, 22). A DingTalk StandardCard has no buttons and shows reply hints in
// Body instead.
type Card struct {
	Title    string
	Subtitle string // Lark: the header's second line
	Status   string // a style hint: queued, running, done, not_done, needs_owner, ask, conflict
	Body     string // Markdown, already paged and screened for credentials
	Rows     []CardRow
	Footer   string
	Buttons  []Button
	// Plain is Body for this card drawn without its buttons (a DingTalk
	// StandardCard), when Body tells the owner to tap them: it replaces
	// Body there. "" when Body serves both.
	Plain string
}

// CardRow is one item of a card's list, after Body (Lark command replies,
// task 28): markdown text, a small grey note under it and an optional
// button on its right. Rows are divided by lines.
type CardRow struct {
	Text   string
	Note   string
	Button *Button
}

// Button is a card button; Callback comes back in Event.Callback.
type Button struct {
	Text     string
	Primary  bool
	Danger   bool // Lark: red (停止, 不同意)
	Disabled bool
	Callback Callback
}

// ButtonCards is implemented by an adapter whose cards have buttons for
// some chats only (DingTalk: a line with a card template). The card
// renderer asks it before drawing a card; an adapter without it draws
// buttons when its platform has them.
type ButtonCards interface {
	CardButtons(chatID string) bool
}

// MessageRef identifies a message or card an adapter sent.
type MessageRef struct {
	Channel ID
	ID      string // Lark message_id, DingTalk cardBizId or message ID
}

// TextMessage is an outbound text reply.
type TextMessage struct {
	ChatID  string
	ReplyTo string // the platform message it answers; empty for a new message
	// Key is the idempotency key of the send, the same on every retry of
	// it: Lark sends it as the message's uuid (the platform posts at most
	// one message per uuid within an hour), so a retry after an unsure
	// send does not post the text twice. Empty sends without one.
	Key  string
	Text string
}

// CardMessage is an outbound card.
type CardMessage struct {
	ChatID  string
	ReplyTo string // task cards answer the owner's message; approval cards and reminders are new messages
	// Key is stable per card (card.id based): DingTalk uses it as the
	// cardBizId, Lark as the idempotency key of the send, so a retry does
	// not create a second card.
	Key  string
	Card Card
}

// Outbound sends and updates messages. Implementations retry nothing:
// delivery, retries and rate limits belong to the card renderer (task 12).
type Outbound interface {
	SendText(ctx context.Context, m TextMessage) (MessageRef, error)
	SendCard(ctx context.Context, m CardMessage) (MessageRef, error)
	UpdateCard(ctx context.Context, ref MessageRef, c Card) error
}

// Adapter is implemented by every IM channel.
type Adapter interface {
	ID() ID
	// Receive blocks, delivering the events Gate admitted (with BindingID
	// set) to handle until ctx is done or the connection fails. handle
	// must return quickly.
	Receive(ctx context.Context, handle func(Event)) error
	Outbound
}

// Registry holds the channel adapters registered at startup.
type Registry struct {
	mu       sync.RWMutex
	adapters map[ID]Adapter
}

func NewRegistry() *Registry {
	return &Registry{adapters: map[ID]Adapter{}}
}

func (r *Registry) Register(a Adapter) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.adapters[a.ID()]; ok {
		return fmt.Errorf("im: channel %q already registered", a.ID())
	}
	r.adapters[a.ID()] = a
	return nil
}

func (r *Registry) Get(id ID) (Adapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[id]
	return a, ok
}

func (r *Registry) IDs() []ID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]ID, 0, len(r.adapters))
	for id := range r.adapters {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
