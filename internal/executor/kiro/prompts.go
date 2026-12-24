package kiro

// The prompts of the run that continues a round after an approval request
// is decided (design「Kiro 执行器」确认后的继续). The scheduler starts it with
// the round's session in Request.SessionID (--resume-id). action is the
// redacted description from the approval card.

// ApprovedPrompt: the owner approved; the round is now approved, so the
// round's other "先问你" actions run without asking.
func ApprovedPrompt(action string) string {
	return "用户已同意：" + action + "。这一轮里其他需要确认的操作也已放行，继续完成任务。" + stillNeeded
}

// ApprovedProxyPrompt: the owner approved a push or PR and AgentRelay
// performed it through PushProxy; result is its redacted result.
func ApprovedProxyPrompt(action, result string) string {
	return "用户已同意：" + action + "。AgentRelay 已代为执行，结果：" + result + "。不要自己再执行这一步，继续完成任务。"
}

// stillNeeded keeps a continuation on the owner's task: kiro-cli goes on
// after an action is held and may finish without it, so the approved step
// is done only if still needed, and the reply answers the task, not the
// step.
const stillNeeded = "如果你已经换别的办法做完了这一步、现在不再需要它，就不要再执行。最后的回复要回答用户最初交代的任务；任务已经做完的，简短说明这一步做没做、为什么。"

// DeclinedPrompt: the owner declined or the approval expired.
func DeclinedPrompt(action string) string {
	return "用户没有同意：" + action + "。跳过这一步，完成其余工作，并在结果里说明哪一步没做。"
}
