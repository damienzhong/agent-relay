package router

import (
	"regexp"
	"strings"
)

// The words of kiro-bridge's replies to a confirmation (APPROVE_RE and
// DENY_RE in lark-kiro-bridge.py), as wide as there: a message with an
// approving word and no refusing one approves the approval its task
// waits for; one with a refusing word declines it. Only a task that waits
// for one reads them; any other message is a message.
var (
	approveRE = regexp.MustCompile(`(?i)(合并|确认|同意|批准|发布|执行|可以|好的|没问题|继续|^好$|^ok$|^yes$)`)
	declineRE = regexp.MustCompile(`(?i)(不要|不用|别|取消|先不|暂停|不同意|否|算了|no\b)`)
)

// LooseDecision reads a message to a task that waits for a confirmation:
// ok is false when it says neither yes nor no.
func LooseDecision(text string) (approve, ok bool) {
	t := normalize(text)
	switch {
	case t == "":
		return false, false
	case declineRE.MatchString(t):
		return false, true
	case approveRE.MatchString(t):
		return true, true
	}
	return false, false
}

// pureWords are the replies that are only a decision: nothing else goes
// to the task after them.
var pureWords = map[string]bool{}

func init() {
	for _, w := range strings.Split("合并 确认 同意 批准 发布 执行 可以 好的 没问题 继续 好 ok yes 不要 不用 别 取消 先不 暂停 不同意 否 算了 no "+
		"好的可以 可以的 确认合并 同意合并 合并吧 发布吧 可以了 继续吧 不要了 先不要 不用了", " ") {
		pureWords[w] = true
	}
}

// PureDecision reports whether text is a decision word and nothing more
// (white space and punctuation aside).
func PureDecision(text string) bool {
	t := strings.Map(func(r rune) rune {
		if strings.ContainsRune("，,。.！!～~、？?…", r) {
			return -1
		}
		return r
	}, normalize(text))
	return pureWords[t]
}
