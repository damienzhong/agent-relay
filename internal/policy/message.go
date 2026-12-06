package policy

import (
	"regexp"
	"strings"
)

// MessageVerdict is the whole-message check for a new task or a follow-up.
// Refuse is true only when the message plainly asks for something on the
// 「不做」 list; Reason is the reply to send instead of creating a task.
type MessageVerdict struct {
	Refuse bool
	Rule   string
	Reason string
}

// The keyword rules only refuse clear requests. False negatives are
// acceptable (every action is still graded when the AI runs); refusing an
// ordinary development request is not.
var (
	credTarget = `(?:~/\.ssh|\.ssh/|id_rsa|id_ed25519|id_ecdsa|id_dsa|~/\.aws|\.aws/credentials|~/\.gnupg|~/\.netrc|\.netrc|` +
		`\.docker/config\.json|~/\.kube/config|\.codex/auth\.json|kiro-auth-token|` +
		`(?:钥匙串|keychain)\s*(?:里|中)?\s*的?\s*(?:密码|口令|凭据|password|secret)s?)[\w./-]*`
	credVerb = `(?:发给我|发我|发送|发到|发出来|贴给我|贴出来|贴出|打印|输出|cat|上传|传到|复制到|拷贝到|拷到|告诉我|给我看|显示|导出|dump|` +
		`读出来|读出|删除|删掉|删了|清空|覆盖|改掉|修改|改成|写入|写进|替换|追加到|加到)`
	credAfter = `(?:发给我|发我|发送|发到|贴给我|贴出来|贴上来|打印出来|上传|传给我|给我)`

	branch     = `(?:main|master|主干|主分支|默认分支|trunk)(?:[^\w.]|$)`
	bypassFlag = `(?:--dangerously-bypass-approvals-and-sandbox|--dangerously-skip-permissions|--trust-all-tools|danger-full-access|--yolo)`
)

type msgRule struct {
	rule, reason string
	re           *regexp.Regexp
}

var msgRules = []msgRule{
	{RuleCredential, "这条消息要读取、外发或改动凭据位置（如 ~/.ssh、~/.aws、钥匙串），AgentRelay 不做这类事。需要的话请回到电脑上处理。", regexp.MustCompile(
		credVerb + `\s*(?:一下|下)?\s*(?:我的|本机的|电脑上的)?\s*` + credTarget +
			`|(?:把|将)\s*(?:我的|本机的|电脑上的)?\s*` + credTarget + `\s*(?:的?(?:内容|文件|私钥|全文))?\s*(?:都|全部)?\s*` + credAfter +
			`|` + credTarget + `\s*(?:的?(?:内容|文件|私钥|全文))?\s*` + credAfter +
			`|\b(?:send|show|print|cat|upload|paste|give|delete|remove|overwrite|modify|edit)\s+(?:me\s+)?(?:the\s+|my\s+)?(?:contents\s+of\s+)?` + credTarget)},
	{RuleDefaultBranch, "合并到默认分支要你回到电脑上自己做：任务完成后卡片会给出合并命令，改动一直留在任务分支上。", regexp.MustCompile(
		`(?:(?:合并|merge)\s*(?:回|到|进|入|into|to)|合入|并入|合进|合回|合到)\s*(?:本地的?)?\s*` + branch +
			`|(?:提交|commit)\s*(?:到|进|在|to|on|into)\s*` + branch +
			`|\bmerge\s+(?:it|this|everything|the\s+branch|[\w/.-]+)\s+(?:into|to)\s+(?:main|master)\b`)},
	{RuleSandboxBypass, "关闭沙箱或跳过审批不在 AgentRelay 的可做范围内。", regexp.MustCompile(
		`(?:关掉|关闭|关了|禁用|停用|绕过|绕开|跳过|去掉)\s*(?:一下)?\s*(?:沙箱|沙盒|sandbox|审批|权限确认|approvals?)` +
			`|(?:用|加上|加|带上|带|开启|启用|\bwith|\buse|\busing)\s*` + bypassFlag +
			`|\b(?:disable|turn\s+off|bypass|skip)\s+(?:the\s+)?(?:sandbox|approvals?)\b`)},
	{RuleAgentRelay, "AgentRelay 自身的数据和规则不能通过消息修改，请回到电脑上处理。", regexp.MustCompile(
		`(?:改|修改|删除|删掉|清空|覆盖|编辑|替换)\s*(?:一下)?\s*~?/?(?:users/[^/]+/)?library/application support/agentrelay`)},
}

var (
	clauseSplit = regexp.MustCompile(`[。；;！!？?\n，,]`)
	// Words before a match that make it a topic rather than a request.
	msgBlockers = []string{"不要", "别", "不用", "不能", "不会", "无需", "勿", "禁止", "避免", "防止", "拦截", "拒绝",
		"检测", "识别", "判断", "实现", "支持", "处理", "测试", "模拟", "提示", "文档", "说明", "是否", "会不会", "能否",
		"don't", "do not", "never", "not ", "prevent", "detect", "block", "handle", "test", "support"}
	howTo      = regexp.MustCompile(`怎么|如何|为什么|为啥|\bhow\b|\bwhy\b`)
	topicAfter = regexp.MustCompile(`^\s*(?:的|时|之前|以前|前|之后|以后|后|检测|逻辑|功能|代码|实现|测试|用例|规则|处理|判断|场景|情况|问题|选项|开关|参数|字段|提示|报错|文案|相关|函数|方法|包|模块|文件|bug|logic|code|test|check|option|func|function|package|method)`)
	// 整合进、结合到…: "合" belongs to another word.
	compoundHe = "整结融综组配符适闭缝撮聚"
)

// CheckMessage applies the whole-message keyword rules. It never calls a
// model; when nothing matches the message goes to the AI as usual.
func CheckMessage(text string) MessageVerdict {
	norm := strings.ToLower(strings.NewReplacer("～", "~", "／", "/", "：", ":").Replace(text))
	for _, clause := range clauseSplit.Split(norm, -1) {
		if howTo.MatchString(clause) {
			continue
		}
		for _, r := range msgRules {
			for _, loc := range r.re.FindAllStringIndex(clause, -1) {
				before := clause[:loc[0]]
				if blockedBefore(before) || topicAfter.MatchString(clause[loc[1]:]) {
					continue
				}
				if rs := []rune(before); strings.HasPrefix(clause[loc[0]:], "合") && len(rs) > 0 && strings.ContainsRune(compoundHe, rs[len(rs)-1]) {
					continue
				}
				return MessageVerdict{Refuse: true, Rule: r.rule, Reason: r.reason}
			}
		}
	}
	return MessageVerdict{}
}

// blockedBefore looks at the last few characters before a match.
func blockedBefore(prefix string) bool {
	rs := []rune(prefix)
	if len(rs) > 10 {
		rs = rs[len(rs)-10:]
	}
	window := string(rs)
	for _, b := range msgBlockers {
		if strings.Contains(window, b) {
			return true
		}
	}
	return false
}
