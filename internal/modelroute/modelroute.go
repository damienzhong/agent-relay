// Package modelroute is the automatic model choice for Kiro (onboarding-
// console R11, kiro-bridge's router): a cheap tool-less turn reads the
// owner's message and picks a tier (快 / 中 / 强 = haiku / sonnet / opus), a
// thinking effort and a short reason; the tier maps to a model the account
// can use right now.
package modelroute

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Tier is a model tier, ordered: a task's tier only goes up.
type Tier int

const (
	None Tier = iota
	Haiku
	Sonnet
	Opus
)

var tierNames = map[Tier]string{Haiku: "haiku", Sonnet: "sonnet", Opus: "opus"}

func (t Tier) String() string { return tierNames[t] }

// ParseTier reads "haiku", "sonnet" or "opus"; anything else is None.
func ParseTier(s string) Tier {
	for t, n := range tierNames {
		if strings.EqualFold(strings.TrimSpace(s), n) {
			return t
		}
	}
	return None
}

// Efforts are kiro-cli's --effort values the choice may give.
var Efforts = []string{"low", "medium", "high", "xhigh"}

// Route is a choice: the tier, the effort, why (at most 12 characters,
// shown on the card's footer) and what the choice cost.
type Route struct {
	Tier    Tier
	Effort  string
	Reason  string
	Credits float64
}

// FailedReason is shown when the choice did not answer: the round runs
// the strongest tier with high effort, like kiro-bridge (拿不准时往高一档选);
// OwnerReason when the owner named the tier.
const (
	FailedReason = "没判断出来，用最强档"
	OwnerReason  = "你指定的"
)

// Prompt is the classifier's prompt (kiro-bridge's, without model names).
// title is the title of the session the message continues, "" when it is
// not known (kiro-bridge: 会话标题, up to 60 characters).
func Prompt(task string, followUp bool, files bool, title string) string {
	var ctx []string
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > 60 {
		title = string(r[:60])
	}
	switch {
	case title != "":
		ctx = append(ctx, "这条消息是接着已有会话发的，会话标题：「"+title+"」。")
	case followUp:
		ctx = append(ctx, "这条消息是接着已有会话发的。")
	}
	if files {
		ctx = append(ctx, "消息附带了图片或文件。")
	}
	extra := ""
	if len(ctx) > 0 {
		extra = strings.Join(ctx, "\n") + "\n\n"
	}
	if r := []rune(task); len(r) > 3000 {
		task = string(r[:3000])
	}
	return fmt.Sprintf(`你是任务分诊器，只输出一行 JSON，不要解释，不要调用任何工具。
根据用户发来的任务，选择执行它的模型档位和思考强度：
- haiku（便宜、快）：简单查询、看状态、列清单、读数字、翻译、回答常识或概念问题；不改代码、不涉及生产写操作。强度一般 low，需要一点推理用 medium。
- sonnet（中等）：一般的改代码、修小 bug、写脚本、解释或分析一段代码、整理文档、普通数据分析。强度一般 medium，稍复杂用 high。
- opus（最强、最贵）：方案或架构设计、跨模块或大范围改动、疑难问题排查、发布或部署、涉及生产数据或服务器、需要长时间自主推进的任务、要求很高准确度的判断。强度一般 high，特别难或要求极严谨用 xhigh。
拿不准时往高一档选。消息很短但是接着之前的对话（例如「继续」「那就这样做」），按之前会话的性质判断。
输出格式（只这一行）：
{"tier":"haiku|sonnet|opus","effort":"low|medium|high|xhigh","reason":"不超过 12 个字的原因"}
%s用户的任务：
<<<
%s
>>>`, extra, task)
}

var jsonRE = regexp.MustCompile(`(?s)\{.*\}`)

// Parse reads the classifier's answer.
func Parse(text string) (Route, error) {
	m := jsonRE.FindString(text)
	if m == "" {
		return Route{}, errors.New("modelroute: no JSON in the answer")
	}
	var r struct{ Tier, Effort, Reason string }
	if err := json.Unmarshal([]byte(m), &r); err != nil {
		return Route{}, errors.New("modelroute: unreadable answer")
	}
	t := ParseTier(r.Tier)
	effort := strings.ToLower(strings.TrimSpace(r.Effort))
	ok := false
	for _, e := range Efforts {
		ok = ok || e == effort
	}
	if t == None || !ok {
		return Route{}, errors.New("modelroute: answer without a tier or effort")
	}
	reason := strings.Join(strings.Fields(r.Reason), " ")
	if rs := []rune(reason); len(rs) > 12 {
		reason = string(rs[:12])
	}
	return Route{Tier: t, Effort: effort, Reason: reason}, nil
}

// tierWords name a tier on the card.
var tierWords = map[Tier]string{Haiku: "快档", Sonnet: "中档", Opus: "最强档"}

// Note is what the card's footer says about an automatic choice, in fixed
// words so a task reads the same round after round (the classifier's own
// reason varies every round and is not shown). prev is the highest tier the
// task had before this round (None when this is its first automatic choice),
// got the tier the round runs with: the first choice says what was chosen, a
// round that went up says so, any other says nothing.
func Note(prev, got Tier) string {
	switch {
	case got == None:
		return ""
	case prev == None:
		return "自动选的" + tierWords[got]
	case got > prev:
		return "升到" + tierWords[got]
	}
	return ""
}

// Model maps a tier to one of models (the account's `--list-models`
// IDs): the IDs whose name contains the tier's name, the newest version
// first (dotted numbers compared part by part, then the ID). "" when the
// account has none of that tier: the round runs the default model with
// the effort only.
func Model(models []string, t Tier) string {
	name := t.String()
	if name == "" {
		return ""
	}
	var c []string
	for _, id := range models {
		if strings.Contains(strings.ToLower(id), name) {
			c = append(c, id)
		}
	}
	sort.SliceStable(c, func(i, j int) bool {
		a, b := version(c[i]), version(c[j])
		for k := 0; k < len(a) || k < len(b); k++ {
			var x, y int
			if k < len(a) {
				x = a[k]
			}
			if k < len(b) {
				y = b[k]
			}
			if x != y {
				return x > y
			}
		}
		return c[i] < c[j]
	})
	if len(c) == 0 {
		return ""
	}
	return c[0]
}

var numRE = regexp.MustCompile(`\d+(?:\.\d+)*`)

func version(id string) []int {
	var out []int
	for _, m := range numRE.FindAllString(id, -1) {
		for _, p := range strings.Split(m, ".") {
			n, _ := strconv.Atoi(p)
			out = append(out, n)
		}
	}
	return out
}

// TierOf is the tier of a model ID ("" or unknown is None).
func TierOf(model string) Tier {
	m := strings.ToLower(model)
	for _, t := range []Tier{Opus, Sonnet, Haiku} {
		if strings.Contains(m, t.String()) {
			return t
		}
	}
	return None
}

// Raise keeps a task's tier from going down (R11.2): the higher of
// prev and r, with prev's effort when prev wins.
func Raise(r Route, prev Tier, prevEffort string) Route {
	if prev > r.Tier {
		r.Tier = prev
		if prevEffort != "" {
			r.Effort = prevEffort
		}
	}
	return r
}
