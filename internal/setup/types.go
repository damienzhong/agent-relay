package setup

import "strings"

// Status is the state of one check item (design「每一步的检查」).
type Status string

const (
	Pass Status = "pass" // 通过
	Fail Status = "fail" // 失败，Item.Code 是原因代码
	// Waiting: the outcome depends on someone else (admin review, a
	// message from the phone); the service runs the check again every 30
	// seconds and notifies on a change.
	Waiting Status = "waiting"
	// Recorded: the platform has no API for it, so only the owner's
	// confirmation is recorded; the real-chat verification decides.
	Recorded Status = "recorded"
	// Todo: not reached, because an earlier item failed or is waiting.
	Todo Status = "todo"
	// Later: cannot be checked with what the page has; the first real
	// message proves it (「发消息时确认」). It does not hold the step up.
	Later Status = "later"
)

// Item is one line of a check result.
type Item struct {
	ID     string `json:"id"`
	Label  string `json:"label"` // everyday wording
	Status Status `json:"status"`
	Code   string `json:"code,omitempty"`   // reason code of a failure
	Detail string `json:"detail,omitempty"` // technical detail, shown under 详细信息
	Fix    *Fix   `json:"fix,omitempty"`    // what to tell the owner about a failure
}

// Fix tells the owner why an item failed and how to fix it. Action is a
// button the step handles; Jump points back at the step that has to be
// redone.
type Fix struct {
	Title  string `json:"title"`
	Text   string `json:"text"`
	Button string `json:"button,omitempty"`
	Action string `json:"action,omitempty"`
	Jump   string `json:"jump,omitempty"`
	// URL is a page to fix it on (「去改 ↗」), Copy the names to paste
	// there (each with a copy button).
	URL  string   `json:"url,omitempty"`
	Copy []string `json:"copy,omitempty"`
}

// Result is what a check function returns.
type Result struct {
	Items []Item `json:"items"`
	At    int64  `json:"at"` // Unix milliseconds
	// Note is an extra line shown with the result (for example the
	// account a login check found).
	Note string `json:"note,omitempty"`
}

// Passed reports whether every item passed or was recorded.
func (r Result) Passed() bool {
	if len(r.Items) == 0 {
		return false
	}
	for _, it := range r.Items {
		if it.Status != Pass && it.Status != Recorded && it.Status != Later {
			return false
		}
	}
	return true
}

// Waiting reports whether some item is waiting.
func (r Result) Waiting() bool {
	for _, it := range r.Items {
		if it.Status == Waiting {
			return true
		}
	}
	return false
}

// Failure returns the first failed item, or nil.
func (r Result) Failure() *Item {
	for i := range r.Items {
		if r.Items[i].Status == Fail {
			return &r.Items[i]
		}
	}
	return nil
}

// same reports whether two results have the same item states; the poller
// notifies only on a change.
func (r Result) same(o Result) bool {
	if len(r.Items) != len(o.Items) {
		return false
	}
	for i := range r.Items {
		if r.Items[i].ID != o.Items[i].ID || r.Items[i].Status != o.Items[i].Status || r.Items[i].Code != o.Items[i].Code {
			return false
		}
	}
	return true
}

// items builds a result from (id, label) pairs: the items before the first
// non-pass status get pass, that one gets st with code, the rest todo.
func chain(labels [][2]string, upTo int, st Status, code string) []Item {
	out := make([]Item, len(labels))
	for i, l := range labels {
		out[i] = Item{ID: l[0], Label: l[1], Status: Todo}
		switch {
		case i < upTo:
			out[i].Status = Pass
		case i == upTo:
			out[i].Status, out[i].Code = st, code
		}
	}
	return out
}

// Step is the static part of a step: the texts from setup-web-v4.html and
// which widget the page shows. Texts are plain; `backticks` become code.
type Step struct {
	ID      string   `json:"id"`
	Title   string   `json:"t"`            // the rail entry
	Sub     string   `json:"rs,omitempty"` // a small line under it
	Heading string   `json:"h"`
	Why     string   `json:"why"`
	How     []string `json:"how,omitempty"`
	Link    *Link    `json:"ext,omitempty"`   // an external page, opened in a new tab
	Check   string   `json:"check,omitempty"` // the check button; empty: no check
	Widget  string   `json:"widget,omitempty"`
	Form    []Field  `json:"form,omitempty"` // credential fields, sent only by POST
	Wait    string   `json:"wait,omitempty"` // shown while the page waits for the phone
	Pend    string   `json:"pend,omitempty"` // shown when a check is waiting
	OK      string   `json:"ok,omitempty"`
	Adv     string   `json:"adv,omitempty"` // technical details, folded
	Next    string   `json:"next,omitempty"`
	Actions []Action `json:"alt,omitempty"` // extra buttons next to the check button
	Demo    string   `json:"demo,omitempty"`
}

// Link is an external page. The service only records that it was opened.
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Field is a form input. Secret fields go to the secret file at Keychain and
// come back only as their last 4 characters.
type Field struct {
	Name        string       `json:"name"`
	Label       string       `json:"label"`
	Placeholder string       `json:"placeholder,omitempty"`
	Secret      bool         `json:"secret,omitempty"`
	Keychain    *KeychainRef `json:"-"`
	// Saved is the masked value of a secret already stored (setup fills it).
	Saved string `json:"saved,omitempty"`
}

// KeychainRef is where a secret field is stored.
type KeychainRef struct {
	Service string
	Account string
}

// Action is an extra button of a step.
type Action struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"` // "", "pri", "ext", "link"
	URL   string `json:"url,omitempty"`  // for kind "ext": opened in a new tab
}

// Settings are the setup page settings other components read
// (Service.Settings). The data model has no table for them; they live in
// the setup state file (see the verification record).
type Settings struct {
	// NotifyBinding is the chat for R9.3 and R10 notices; 0 means the
	// first configured line.
	NotifyBinding int64 `json:"notify_binding,omitempty"`
	IDEPush       bool  `json:"ide_push"`     // R9.3, default on; hook files are written only after confirmation
	DailyStatus   bool  `json:"daily_status"` // R10.4, default off: /status shows the same lines
	LarkMenu      bool  `json:"lark_menu"`    // R5.12, default off
	// Quiet is 夜里 (需求 36, ops.ParseQuiet): "" 23-8 by default, "off",
	// or "H-H". At night only what wants a decision and problems go out;
	// progress waits for the morning (one 早报).
	Quiet string `json:"quiet,omitempty"`
	// KiroIDELogin is 「复用 Kiro IDE 登录」 (R2.2), default off.
	KiroIDELogin bool `json:"kiro_ide_login"`
	// LoginPath and Lang come from the owner's login shell; executors and
	// project commands use them (Finder-started processes lack them).
	LoginPath string `json:"login_path,omitempty"`
	Lang      string `json:"lang,omitempty"`
	SkipMove  bool   `json:"skip_move,omitempty"` // 「先不移，继续」

	// Appearance is the console's 外观: "" (跟随系统), "light" or "dark".
	Appearance string `json:"appearance,omitempty"`

	// Console (控制台「权限」) settings; the zero value is the default.
	// NoRoundGrant turns off 「同意一次后，这一轮里别的『先问你』也直接做」.
	NoRoundGrant bool `json:"no_round_grant,omitempty"`
	// DailyHour is the hour (local time) from which the daily status goes
	// out; 0 is 9.
	DailyHour int `json:"daily_hour,omitempty"`
	// NoHandoff turns off 「上下文太长时自动换新会话」 (Kiro, R12.1), on
	// by default.
	NoHandoff bool `json:"no_handoff,omitempty"`
	// NoAutoMemory turns off 「从对话里自动记」 (技能与记忆), on by default:
	// nothing is read and nothing recorded this way is carried.
	NoAutoMemory bool `json:"no_auto_memory,omitempty"`
	// NoAutoModel turns 「按任务自动选模型」 off (Kiro, R11.1): on by default,
	// like kiro-bridge's router. The earlier auto_model key is ignored.
	NoAutoModel bool `json:"no_auto_model,omitempty"`
	// ModelsAllowed, when 自动选模型 is on, limits the automatic choice to
	// these Kiro model IDs (and keeps an imported IDE session from drifting
	// to a model outside them); empty means no limit.
	ModelsAllowed []string `json:"models_allowed,omitempty"`
	// FullAccess is 「完全权限」 (Kiro), off by default: no sandbox,
	// nothing asked, every action done like on the owner's own terminal.
	FullAccess bool `json:"full_access,omitempty"`
	// Peer is 另一台电脑 (两台电脑平级, v29): the owner's private chat with
	// the bot of the AgentRelay on the owner's other computer; nil when
	// none is connected.
	Peer *PeerSetting `json:"peer,omitempty"`
	// Strict is 「严格模式」 (Kiro), off by default: the AI runs in the
	// macOS sandbox and may only change the workspace. Off, it runs like
	// in the IDE and only the owner's list is asked about.
	Strict bool `json:"strict,omitempty"`
	// Allow are the groups of 「和 IDE 一样」's list the owner turned to
	// 直接做 (policy.LooseGroups: push, deploy, upload, delete, sudo).
	Allow map[string]bool `json:"allow,omitempty"`
	// MaxRuns is how many tasks run at once: 0 is DefaultMaxRuns, -1 no
	// limit.
	MaxRuns int `json:"max_runs,omitempty"`
	// ProxyFallback is the Kiro model tasks run on, without the proxy,
	// while the proxy is down (kiro-bridge's FALLBACK_MODEL); "" is 不换:
	// the tasks wait for the proxy as before.
	ProxyFallback string `json:"proxy_fallback,omitempty"`
	// ProxyAddr is 「网络代理」: "" follows the system proxy, host:port is
	// the proxy every AI helper and check uses instead (netproxy.Manual).
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// IDEPushTo is where IDE pushes go (PushDM, PushGroup, PushBoth; ""
	// is the private chat), IDEPushGroup the Lark group's chat and
	// IDEPushGroupName its name as it was when chosen.
	IDEPushTo        string `json:"ide_push_to,omitempty"`
	IDEPushGroup     string `json:"ide_push_group,omitempty"`
	IDEPushGroupName string `json:"ide_push_group_name,omitempty"`
}

// DefaultMaxRuns is kiro-bridge's BRIDGE_PARALLEL default; MaxRunsChoices
// are what the console offers (-1: no limit).
const DefaultMaxRuns = 3

var MaxRunsChoices = []int{1, 2, 3, 5, -1}

// Parallel is the limit for the scheduler: 0 when there is none.
func (st Settings) Parallel() int {
	switch {
	case st.MaxRuns < 0:
		return 0
	case st.MaxRuns == 0:
		return DefaultMaxRuns
	}
	return st.MaxRuns
}

// QuietChoices are the 夜里 settings the console offers ("" is 23-8).
var QuietChoices = []string{"", "22-7", "0-7", "off"}

// QuietName says a 夜里 setting in words.
func QuietName(v string) string {
	switch v {
	case "":
		return "23:00 到 8:00 只发要你拍板的"
	case "off":
		return "不区分，照常发"
	}
	a, b, _ := strings.Cut(v, "-")
	return a + ":00 到 " + b + ":00 只发要你拍板的"
}

// DailyHours are the hours the console offers for the daily status.
var DailyHours = []int{6, 7, 8, 9, 10, 12, 18, 20, 22}

// Daily is the daily status's hour.
func (st Settings) Daily() int {
	if st.DailyHour <= 0 || st.DailyHour > 23 {
		return 9
	}
	return st.DailyHour
}

// PeerSetting is the other computer: what the owner calls it, its bot's
// name and the owner's private chat with that bot.
type PeerSetting struct {
	Name   string `json:"name"`
	Bot    string `json:"bot"`
	ChatID string `json:"chat_id"`
}
