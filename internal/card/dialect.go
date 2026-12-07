package card

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/card/dingtalk"
	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
)

// Channels.
const (
	Lark     im.ID = "lark"
	DingTalk im.ID = "dingtalk"
)

// dialect is how one platform writes card text: Lark has buttons, colors
// and entity escapes; DingTalk has buttons only on a line with a card
// template (Notifier.pen; otherwise the body carries the long-press reply
// hints) and no colors that were measured; a text message has no markdown
// at all.
type dialect struct {
	ch      im.ID
	plain   bool
	buttons bool
	colors  bool
	esc     func(string) string
	reply   func(string) string
	br      string
}

func same(s string) string { return s }

var (
	larkDialect = dialect{ch: Lark, buttons: true, colors: true, esc: lark.Escape, reply: lark.Markdown, br: "\n"}
	dingDialect = dialect{ch: DingTalk, esc: dingtalk.Escape, reply: dingtalk.Markdown, br: dingtalk.Break}
	textDialect = dialect{plain: true, esc: same, reply: same, br: "\n"}
)

func dialectOf(ch im.ID) dialect {
	if ch == Lark {
		return larkDialect
	}
	return dingDialect
}

func (d dialect) bold(s string) string {
	if d.plain || s == "" {
		return s
	}
	return "**" + s + "**"
}

func (d dialect) color(c, s string) string {
	if !d.colors || s == "" {
		return s
	}
	return lark.Font(c, s)
}

func (d dialect) grey(s string) string { return d.color("grey", s) }

// code is a command to copy: a code block on Lark, a code span on
// DingTalk.
func (d dialect) code(s string) string {
	switch {
	case d.plain:
		return s
	case d.ch == Lark:
		return "```\n" + s + "\n```"
	}
	return "`" + s + "`"
}

// link is a link to open: label and URL on Lark and DingTalk, the URL
// after the label in a text message. Only https links are made links.
func (d dialect) link(label, url string) string {
	if !strings.HasPrefix(url, "https://") {
		return ""
	}
	if d.plain {
		return label + "：" + url
	}
	safe := strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E").Replace(url)
	return "[" + d.esc(label) + "](" + safe + ")"
}

// lines joins the non-empty lines of one block.
func (d dialect) lines(ls ...string) string {
	out := ls[:0:0]
	for _, l := range ls {
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, d.br)
}

// blocks joins the non-empty blocks of a body with a blank line.
func blocks(bs ...string) string {
	out := bs[:0:0]
	for _, b := range bs {
		if strings.TrimSpace(b) != "" {
			out = append(out, b)
		}
	}
	return strings.Join(out, "\n\n")
}

// fallback is the DingTalk text fallback of a long-press reply: "（拿不到
// 被回复的消息时，发「#12 放回」）".
func (d dialect) fallback(format string, n int64) string {
	if d.ch != DingTalk {
		return ""
	}
	return "（或发「" + fmt.Sprintf(format, n) + "」）"
}

func joinDot(parts ...string) string {
	out := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

func execName(e string) string {
	switch e {
	case "kiro":
		return "Kiro"
	case "codex":
		return "Codex"
	}
	return e
}

func channelName(ch string) string {
	switch im.ID(ch) {
	case Lark:
		return "Lark"
	case DingTalk:
		return "钉钉"
	}
	return ch
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// clockOf writes a moment as the owner reads it on the card: 14:36.
func clockOf(msTime int64, loc *time.Location) string {
	if msTime == 0 {
		return ""
	}
	return time.UnixMilli(msTime).In(loc).Format("15:04")
}

// spent is a finished round's time: 40 秒, 2 分 40 秒, 1 小时 5 分.
func spent(msLen int64) string {
	s := int((time.Duration(msLen)*time.Millisecond + 500*time.Millisecond) / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%d 秒", s)
	case s < 3600 && s%60 == 0:
		return fmt.Sprintf("%d 分钟", s/60)
	case s < 3600:
		return fmt.Sprintf("%d 分 %d 秒", s/60, s%60)
	case s%3600/60 == 0:
		return fmt.Sprintf("%d 小时", s/3600)
	}
	return fmt.Sprintf("%d 小时 %d 分", s/3600, s%3600/60)
}

// sofar is a running round's time, coarse so a card is not redrawn every
// second: 已 20 秒, 已 3 分钟, 已 1 小时 5 分.
func sofar(msLen int64) string {
	s := int(time.Duration(msLen) * time.Millisecond / time.Second)
	switch {
	case s < 10:
		return "刚开始"
	case s < 60:
		return fmt.Sprintf("已 %d 秒", s/10*10)
	case s < 3600:
		return fmt.Sprintf("已 %d 分钟", s/60)
	}
	return fmt.Sprintf("已 %d 小时 %d 分", s/3600, s%3600/60)
}

func credits(c float64) string {
	return strconv.FormatFloat(math.Round(c*100)/100, 'f', -1, 64) + " credits"
}
