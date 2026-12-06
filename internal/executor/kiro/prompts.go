package kiro

// The prompts of the run that continues a round after an approval request
// is decided (design「Kiro 执行器」确认后的继续). The scheduler starts it with
// the round's session in Request.SessionID (--resume-id). action is the
// redacted description from the approval card.

// ApprovedPrompt: the owner approved; the round is now approved, so the
// round's other "先问你" actions run without asking.
func ApprovedPrompt(action string) string {
	return "主人已同意：" + action + "。这一轮里其他需要确认的操作也已放行，继续完成任务。"
}

// ApprovedProxyPrompt: the owner approved a push or PR and AgentRelay
// performed it through PushProxy; result is its redacted result.
func ApprovedProxyPrompt(action, result string) string {
	return "主人已同意：" + action + "。AgentRelay 已代为执行，结果：" + result + "。不要自己再执行这一步，继续完成任务。"
}

// DeclinedPrompt: the owner declined or the approval expired.
func DeclinedPrompt(action string) string {
	return "主人没有同意：" + action + "。跳过这一步，完成其余工作，并在结果里说明哪一步没做。"
}
