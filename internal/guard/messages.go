package guard

// What the hook's stderr tells the model (design「Kiro 执行器」). The
// scheduler's Judge puts DenyMessage, AskMessage, PendingMessage or
// ProxyMessage in Judgement.Message; the defaults below are used when it
// leaves Message empty, and the hook's own messages when it cannot get a
// verdict at all.

// DenyMessage is for a "不做" action. reason is the rule's redacted title.
func DenyMessage(reason string) string {
	return "这一步不能做：" + reason + "。不要换写法绕过，继续其余工作，并在结果里说明。"
}

// AskMessage is for a "先问你" action that just got an approval request.
// action is the redacted description shown on the approval card.
func AskMessage(action string) string {
	return "这一步要主人确认：" + action + "。用一两句话说明要做什么、为什么，然后结束这一轮。"
}

// PendingMessage is for a "先问你" action while another approval of the
// round is still pending.
const PendingMessage = "已经有一件事在等主人确认。现在结束这一轮，不要再尝试其他需要确认的操作。"

// ProxyMessage is for a push or PR AgentRelay performed itself because the
// round is approved. result is PushProxy's redacted result.
func ProxyMessage(result string) string {
	return "AgentRelay 已代为执行：" + result + "。不要自己再执行这一步，继续其余工作。"
}

const (
	defaultDecline = "这一步不能做。不要换写法绕过，继续其余工作，并在结果里说明。"
	defaultPaused  = "这一步要主人确认。用一两句话说明要做什么、为什么，然后结束这一轮。"
	defaultCancel  = "主人停止了这个任务。不要再做任何操作，现在结束这一轮。"

	// Blocks the hook or the service decides on its own.
	msgNoInput     = "这一步没有执行：AgentRelay 读不到这次调用的内容，按拦截处理。不要换写法绕过，继续其余工作，并在结果里说明。"
	msgUnreachable = "这一步没有执行：AgentRelay 的判定服务连不上，按拦截处理。不要换写法绕过，继续其余工作，并在结果里说明。"
	msgTimeout     = "这一步没有执行：AgentRelay 没有及时给出判定，按拦截处理。不要换写法绕过，继续其余工作，并在结果里说明。"
	msgBroken      = "这一步没有执行：AgentRelay 的判定服务出错，按拦截处理。不要换写法绕过，继续其余工作，并在结果里说明。"
	msgRefused     = "这一步没有执行：AgentRelay 无法确认这次调用来自本任务的 Kiro，按拦截处理。不要换写法绕过，继续其余工作，并在结果里说明。"
)
