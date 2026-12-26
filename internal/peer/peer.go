// Package peer is 另一台电脑 (两台电脑平级, v29): the owner's other computer
// runs its own AgentRelay with its own Lark bot, and this AgentRelay only
// relays messages, the way the owner does on the phone. It reads the
// owner's private chat with the other bot and answers its cards as the
// owner, through lark-cli's user identity (the owner logged in to
// lark-cli once on this computer): nothing is synced between the two
// computers but the messages of that chat.
//
// A card the other computer waits on has an orange header (its
// templates "ask" and "needs_owner"); once decided it turns grey. Its
// buttons can be read but not their values (Lark empties them for other
// apps), so a tap is a reply to the card: 「点了「<按钮>」」, which the
// other AgentRelay takes as that button (lark.Channel.tapByText).
package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Runner runs lark-cli with args and returns its standard output.
type Runner func(ctx context.Context, args ...string) ([]byte, error)

// Client talks to Lark as the owner through lark-cli.
type Client struct {
	Run Runner
}

// Bot is a private chat of the owner with a bot that has an owner (an
// app someone made, not one of Lark's own assistants).
type Bot struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

// Button is a button of a card: its text and whether it is greyed out.
type Button struct {
	Text     string `json:"text"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Card is a card the other bot sent.
type Card struct {
	MessageID string   `json:"message_id"`
	ChatID    string   `json:"-"`
	Title     string   `json:"title"`
	Subtitle  string   `json:"subtitle,omitempty"`
	Template  string   `json:"-"` // the header color
	Body      string   `json:"body,omitempty"`
	Buttons   []Button `json:"buttons,omitempty"`
	At        int64    `json:"at"` // ms
}

// Waiting reports whether the card waits on the owner (an orange header).
func (c Card) Waiting() bool { return c.Template == "orange" }

// Tappable reports whether the card has an enabled button with text.
func (c Card) Tappable(text string) bool {
	for _, b := range c.Buttons {
		if !b.Disabled && b.Text == text {
			return true
		}
	}
	return false
}

// Error is what went wrong, in the owner's words; Detail is lark-cli's.
type Error struct {
	Kind   string // nocli, login, scope, lark
	Text   string
	Detail string
}

func (e *Error) Error() string { return e.Text }

// Errors the owner can act on.
var (
	ErrNoCLI = &Error{Kind: "nocli", Text: "这台电脑上没有 lark-cli。装好并登录（lark-cli auth login）后，AgentRelay 用它以你的身份转发消息。"}
)

// Scopes are the user scopes 另一台电脑 needs: list the owner's chats,
// read the other bot's messages, and reply as the owner.
const Scopes = "im:chat:read im:message im:message:readonly im:message.p2p_msg:get_as_user im:message.send_as_user"

// TapText is the reply that taps a button of the other computer's card.
func TapText(button string) string { return "点了「" + button + "」" }

// maxButton bounds a button's text (the other side's tapRE).
const maxButton = 40

// ValidButton reports whether text can be tapped by a reply.
func ValidButton(text string) bool {
	return text != "" && utf8.RuneCountInString(text) <= maxButton && !strings.ContainsAny(text, "「」\n")
}

// Bots lists the owner's private chats with bots that have an owner,
// most recently active first, without except (this computer's own).
func (c Client) Bots(ctx context.Context, except string) ([]Bot, error) {
	out, err := c.call(ctx, "im", "+chat-list", "--as", "user", "--types=p2p", "--sort", "active_time", "--page-all", "--page-limit", "20", "--page-size", "100", "--format", "json")
	if err != nil {
		return nil, err
	}
	var v struct {
		Chats []struct {
			ChatID     string `json:"chat_id"`
			Name       string `json:"name"`
			Owner      string `json:"owner_id"`
			TargetType string `json:"p2p_target_type"`
		} `json:"chats"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, larkErr("lark-cli 的输出读不懂", err.Error())
	}
	bots := []Bot{}
	for _, x := range v.Chats {
		if x.TargetType == "bot" && x.Owner != "" && x.ChatID != "" && x.ChatID != except {
			bots = append(bots, Bot{ChatID: x.ChatID, Name: x.Name})
		}
	}
	return bots, nil
}

// Cards reads the last n messages of the chat and returns the bot's cards,
// newest first.
func (c Client) Cards(ctx context.Context, chatID string, n int) ([]Card, error) {
	params, _ := json.Marshal(map[string]string{"container_id_type": "chat", "container_id": chatID,
		"sort_type": "ByCreateTimeDesc", "page_size": strconv.Itoa(n), "card_msg_content_type": "raw_card_content"})
	out, err := c.call(ctx, "api", "GET", "/open-apis/im/v1/messages", "--as", "user", "--params", string(params))
	if err != nil {
		return nil, err
	}
	var v struct {
		Items []message `json:"items"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, larkErr("lark-cli 的输出读不懂", err.Error())
	}
	cards := []Card{}
	for _, m := range v.Items {
		if cd, ok := m.card(); ok {
			cards = append(cards, cd)
		}
	}
	sort.SliceStable(cards, func(i, j int) bool { return cards[i].At > cards[j].At })
	return cards, nil
}

// Card reads one card as it is now.
func (c Client) Card(ctx context.Context, messageID string) (Card, error) {
	if !validID(messageID) {
		return Card{}, &Error{Kind: "lark", Text: "没有这张卡片"}
	}
	params, _ := json.Marshal(map[string]string{"card_msg_content_type": "raw_card_content"})
	out, err := c.call(ctx, "api", "GET", "/open-apis/im/v1/messages/"+messageID, "--as", "user", "--params", string(params))
	if err != nil {
		return Card{}, err
	}
	var v struct {
		Items []message `json:"items"`
	}
	if err := json.Unmarshal(out, &v); err != nil || len(v.Items) == 0 {
		return Card{}, &Error{Kind: "lark", Text: "这张卡片读不到了"}
	}
	cd, ok := v.Items[0].card()
	if !ok {
		return Card{}, &Error{Kind: "lark", Text: "这条消息不是卡片"}
	}
	return cd, nil
}

// Reply replies to a message as the owner.
func (c Client) Reply(ctx context.Context, messageID, text string) error {
	if !validID(messageID) {
		return &Error{Kind: "lark", Text: "没有这张卡片"}
	}
	_, err := c.call(ctx, "im", "+messages-reply", "--as", "user", "--message-id", messageID, "--text", text, "--format", "json")
	return err
}

// Send sends a message to the chat as the owner.
func (c Client) Send(ctx context.Context, chatID, text string) error {
	if !validID(chatID) {
		return &Error{Kind: "lark", Text: "没有这个私聊"}
	}
	_, err := c.call(ctx, "im", "+messages-send", "--as", "user", "--chat-id", chatID, "--text", text, "--format", "json")
	return err
}

// validID accepts Lark's om_ and oc_ IDs only, so an ID never reads as a
// flag or a path.
func validID(id string) bool {
	if len(id) < 4 || len(id) > 64 || !(strings.HasPrefix(id, "om_") || strings.HasPrefix(id, "oc_")) {
		return false
	}
	for _, r := range id[3:] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// call runs lark-cli and returns the data of its JSON envelope (or the
// whole output when it has none); a failed call is an *Error.
func (c Client) call(ctx context.Context, args ...string) ([]byte, error) {
	if c.Run == nil {
		return nil, ErrNoCLI
	}
	out, err := c.Run(ctx, args...)
	var env struct {
		OK    *bool           `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Code  *int            `json:"code"`
		Msg   string          `json:"msg"`
		Error *struct {
			Type    string   `json:"type"`
			Subtype string   `json:"subtype"`
			Message string   `json:"message"`
			Missing []string `json:"missing_scopes"`
		} `json:"error"`
	}
	if i := strings.IndexByte(string(out), '{'); i >= 0 && json.Unmarshal(out[i:], &env) == nil {
		switch {
		case env.Error != nil:
			e := env.Error
			switch {
			case e.Subtype == "missing_scope" || len(e.Missing) > 0:
				return nil, &Error{Kind: "scope", Text: "这台电脑上 lark-cli 的登录少了权限：" + strings.Join(e.Missing, "、") + "。在终端跑：lark-cli auth login --scope \"" + Scopes + "\"，在打开的页面里点同意，再回来点一次。", Detail: e.Message}
			case e.Type == "authorization" || e.Type == "auth":
				return nil, &Error{Kind: "login", Text: "lark-cli 的登录过期了。在终端跑 lark-cli auth login 重新登录。", Detail: e.Message}
			}
			return nil, larkErr("Lark 没有接受这个请求", e.Message)
		case env.OK != nil && !*env.OK:
			return nil, larkErr("Lark 没有接受这个请求", string(out))
		case env.Code != nil && *env.Code != 0:
			return nil, larkErr("Lark 没有接受这个请求", env.Msg)
		case len(env.Data) > 0 && string(env.Data) != "null":
			return env.Data, nil
		}
		if err == nil {
			return out[i:], nil
		}
	}
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNoCLI
	}
	if err != nil {
		return nil, larkErr("lark-cli 没跑成", err.Error())
	}
	return out, nil
}

func larkErr(text, detail string) *Error {
	return &Error{Kind: "lark", Text: text + "，过一会儿再试。", Detail: detail}
}

// message is an item of im/v1/messages.
type message struct {
	MessageID  string `json:"message_id"`
	ChatID     string `json:"chat_id"`
	MsgType    string `json:"msg_type"`
	CreateTime string `json:"create_time"`
	Deleted    bool   `json:"deleted"`
	Sender     struct {
		SenderType string `json:"sender_type"`
	} `json:"sender"`
	Body struct {
		Content string `json:"content"`
	} `json:"body"`
}

// card reads a bot's interactive message (raw_card_content).
func (m message) card() (Card, bool) {
	if m.MsgType != "interactive" || m.Deleted || m.Sender.SenderType != "app" || m.MessageID == "" {
		return Card{}, false
	}
	var raw struct {
		JSONCard string `json:"json_card"`
	}
	if json.Unmarshal([]byte(m.Body.Content), &raw) != nil || raw.JSONCard == "" {
		return Card{}, false
	}
	var j struct {
		Header struct {
			Property struct {
				Template string `json:"template"`
				Title    node   `json:"title"`
				Subtitle node   `json:"subtitle"`
			} `json:"property"`
		} `json:"header"`
		Body any `json:"body"`
	}
	if json.Unmarshal([]byte(raw.JSONCard), &j) != nil {
		return Card{}, false
	}
	at, _ := strconv.ParseInt(m.CreateTime, 10, 64)
	c := Card{MessageID: m.MessageID, ChatID: m.ChatID, Template: j.Header.Property.Template, At: at,
		Title: j.Header.Property.Title.Property.Content, Subtitle: j.Header.Property.Subtitle.Property.Content}
	var text []string
	walk(j.Body, &text, &c.Buttons, false)
	c.Body = clip(strings.Join(text, "\n"), 600)
	return c, true
}

type node struct {
	Property struct {
		Content string `json:"content"`
	} `json:"property"`
}

// walk collects the card's text (plain_text outside buttons) and its
// buttons.
func walk(v any, text *[]string, buttons *[]Button, inButton bool) {
	switch x := v.(type) {
	case map[string]any:
		tag, _ := x["tag"].(string)
		p, _ := x["property"].(map[string]any)
		if tag == "button" && p != nil {
			b := Button{}
			if t, ok := p["text"].(map[string]any); ok {
				if tp, ok := t["property"].(map[string]any); ok {
					b.Text, _ = tp["content"].(string)
				}
			}
			b.Text = strings.TrimSpace(b.Text)
			b.Disabled, _ = p["disabled"].(bool)
			if b.Text != "" {
				*buttons = append(*buttons, b)
			}
			return
		}
		if tag == "plain_text" && p != nil && !inButton {
			if s, _ := p["content"].(string); strings.TrimSpace(s) != "" {
				*text = append(*text, strings.TrimSpace(s))
			}
			return
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walk(x[k], text, buttons, inButton)
		}
	case []any:
		for _, y := range x {
			walk(y, text, buttons, inButton)
		}
	}
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// Waiting are the cards that wait on the owner, newest first, one per
// title and text (the same notice sent again counts once).
func Waiting(cards []Card) []Card {
	out, seen := []Card{}, map[string]bool{}
	for _, c := range cards {
		k := c.Title + "\x00" + c.Body
		if !c.Waiting() || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

// CLI finds lark-cli: on PATH, else where it is usually installed; ""
// when it is nowhere.
func CLI(path string) string {
	dirs := filepath.SplitList(path)
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	for _, d := range dirs {
		p := filepath.Join(d, "lark-cli")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// Exec is the Runner of the real lark-cli at bin, with path as PATH and
// without its update notices; each call has 30 seconds. lark-cli is a node
// script: the node next to its package (…/bin/node above the script's real
// path) goes first on PATH.
func Exec(bin, path string) Runner {
	if d := nodeDir(bin); d != "" {
		path = d + string(filepath.ListSeparator) + path
	}
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if bin == "" {
			return nil, ErrNoCLI
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		home, _ := os.UserHomeDir()
		cmd.Env = []string{"PATH=" + path, "HOME=" + home, "LANG=en_US.UTF-8", "LARKSUITE_CLI_NO_UPDATE_NOTIFIER=1", "LARKSUITE_CLI_NO_SKILLS_NOTIFIER=1"}
		cmd.Dir = home
		out, err := cmd.Output()
		if err != nil && len(out) == 0 {
			var ee *exec.ExitError
			if errors.As(err, &ee) && len(ee.Stderr) > 0 {
				return ee.Stderr, fmt.Errorf("lark-cli: %w", err)
			}
		}
		return out, err
	}
}

// nodeDir is the bin directory with a node above lark-cli's real path; ""
// when there is none.
func nodeDir(bin string) string {
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return ""
	}
	for d := filepath.Dir(real); d != filepath.Dir(d); d = filepath.Dir(d) {
		if fi, err := os.Stat(filepath.Join(d, "bin", "node")); err == nil && !fi.IsDir() {
			return filepath.Join(d, "bin")
		}
	}
	return ""
}
