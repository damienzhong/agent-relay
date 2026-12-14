package setup

import (
	"context"
	"errors"
)

// ChannelProvider is one chat platform's part of the setup: its steps in
// 「连接聊天工具」, their check functions, the credential inputs, the
// one-time-code binding and the verification in 「试一下」 (design「平台接入与
// 验通」). Task 16 implements it for DingTalk and task 17 for Lark; the
// setup service owns the page, the secret writes, the binding row and the
// line states.
//
// Methods are called from HTTP handlers and the 30-second poller, possibly
// at the same time; they must be safe for concurrent use. Steps is called on
// every page refresh and must not touch the network.
type ChannelProvider interface {
	// ID is binding.channel: "lark" or "dingtalk".
	ID() string
	// Choice is how the channel appears on 「选聊天工具」.
	Choice() Choice
	// Steps returns the channel's steps in order with their state. The
	// list may change with the state (for example a Lark app that needs no
	// publishing marks that step skipped).
	Steps(ctx context.Context) ([]ChannelStep, error)
	// Check is the check function of a step: the check button, 「我已完成，
	// 检查一下」 and the poller for waiting items.
	Check(ctx context.Context, step string) (Result, error)
	// Submit receives a step's form. Secret fields were written to their
	// KeychainRef before the call; secrets carries only their masked form,
	// never the value. values has the other fields.
	Submit(ctx context.Context, step string, values map[string]string, secrets map[string]string) (Result, error)
	// Act runs a step's extra button (Step.Actions or Fix.Action), for
	// example regenerating a QR code.
	Act(ctx context.Context, step, action string) error
	// Candidate returns the binding candidate waiting for 「是我」: the
	// owner sent the one-time code and the platform fields matched. nil
	// when there is none.
	Candidate(ctx context.Context) (*Candidate, error)
	// Bound is called after setup stored the binding row and the draft
	// line; the provider marks the code used and sends the welcome text.
	Bound(ctx context.Context, bindingID int64) error
	// Reject voids the candidate and its code (「不是我」).
	Reject(ctx context.Context) error
	// StartVerify begins the verification of a bound draft: it returns the
	// text the owner sends from the phone, with a one-time token, and arms
	// the formal receive path to answer it with a verification card.
	StartVerify(ctx context.Context, bindingID int64) (Challenge, error)
	// VerifyStatus is the check function of 「试一下」: the message arrived
	// and the identity matched, the card was sent, the card was updated,
	// and on Lark the button callback arrived. Items still to come are
	// Waiting.
	VerifyStatus(ctx context.Context, bindingID int64) (Result, error)
}

// Reconfigurable is a provider that offers 「重新配置应用」 on a line (R3.5):
// its credential step (the step whose form has a secret field) is done
// again for the line's app, with the step's own checks.
type Reconfigurable interface {
	// Reconfigure makes the credential step take credentials again: the
	// step shows empty and no app is being configured until the owner
	// saves it (Lark switches to the existing-app path). A bound line keeps
	// its connection meanwhile.
	Reconfigure(ctx context.Context) error
	// Entered reports whether the credential step accepted an app since
	// Reconfigure (its secret is in the secret file), and whether it is
	// the bound app bindingApp (binding.app_id).
	Entered(bindingApp string) (entered, same bool)
	// Connection reports a bound app's connection: online, or the
	// channel's reason it is not (for example secret_missing,
	// bad_credentials, refused).
	Connection(appID string) (online bool, code string)
}

// Choice describes a channel on 「选聊天工具」.
type Choice struct {
	Title       string   `json:"title"`
	Desc        string   `json:"desc"`
	Icon        string   `json:"icon"`  // one or two letters
	Color       string   `json:"color"` // "lark" or "dingtalk" (a CSS class)
	Tags        []string `json:"tags,omitempty"`
	Recommended string   `json:"rec,omitempty"`
}

// ChannelStep is a provider step with its state.
type ChannelStep struct {
	Step
	// Done: the step passed; the page lets the owner continue.
	Done bool `json:"done"`
	// Skipped: the step is not needed, with the reason shown instead.
	Skipped string `json:"skipped,omitempty"`
	// Optional: the wizard's 「下一步」 does not wait for it (publishing
	// a scanned app, which only some companies require).
	Optional bool `json:"optional,omitempty"`
	// Data is the widget's data (JSON), for example {"code": "验证 4M8D"}
	// for widget "code" or {"image": "data:image/png;base64,…", "url": …}
	// for widget "qr".
	Data any `json:"data,omitempty"`
}

// Candidate is a binding waiting for the owner's 「是我」. Summary is what
// the page shows (time, chat type, the last 6 characters of the sender);
// Details go under 详细信息. Binding is what setup stores.
type Candidate struct {
	Summary string        `json:"summary"`
	Details string        `json:"details,omitempty"`
	Binding BindingRecord `json:"-"`
	// The first message (FirstContact channels): its text (the first 40
	// characters), when it arrived, whether the owner tapped 「是我」 under
	// it on the phone, and Auto when that tap is enough (the sender is the
	// person who scanned the QR code); otherwise the setup page's 「是我」
	// is needed too.
	Text  string `json:"text,omitempty"`
	At    int64  `json:"at,omitempty"`
	Phone bool   `json:"phone,omitempty"`
	Auto  bool   `json:"auto,omitempty"`
	// Fail is the failed link of the first message before its binding
	// (the card did not go out), with its fix; nil while all is well.
	Fail *Item `json:"fail,omitempty"`
}

// FirstContact is a channel whose binding and verification happen on the
// owner's first real message (Lark, the third screen 「发消息试试」): the
// message is answered with a card asking 「是你本人吗？」, Candidate
// returns it, and once the line is in effect the message becomes the
// first task. The channel's step with the one-time code is then not part
// of the wizard.
type FirstContact interface {
	// OpenChat is how the page opens the private chat with the bot: a
	// link (Lark applink) and the bot's name; ok is false before there is
	// an app.
	OpenChat(ctx context.Context) (link, name string, ok bool)
	// Activated: bindingID's line is now in effect; the first message goes
	// to the scheduler.
	Activated(ctx context.Context, bindingID int64)
}

// VerifyRetrier is a channel whose verification (the third screen, 「试一
// 下」) can redo the link that failed: send or update the card again, the
// page's 「重试」. bindingID 0 is the first message (FirstContact) before
// its binding is stored.
type VerifyRetrier interface {
	RetryVerify(ctx context.Context, bindingID int64) error
}

// BindingRecord is a verified binding (the binding table).
type BindingRecord struct {
	Platform    string // "larksuite", "dingtalk"
	AppID       string
	KeychainRef string // where the app's secret is
	TenantID    string // tenant or organisation
	OwnerUserID string // Lark open_id, DingTalk staffId
	OwnerChatID string // the private chat
	// CardTemplateID is the DingTalk card template of the line's cards
	// with buttons; "" sends StandardCards (and is Lark's).
	CardTemplateID string
}

// Challenge is what the owner sends in 「试一下」.
type Challenge struct {
	Text string `json:"text"` // the code alone, for example "4M8D"
	// Hint is a line under it, for example where to send it.
	Hint string `json:"hint,omitempty"`
}

// ErrUnknownStep is returned by providers for a step they do not have.
var ErrUnknownStep = errors.New("setup: unknown step")
