package larksetup

import (
	"context"
	"errors"
	"fmt"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/setup"
)

// cardTrouble is what the third screen says about a verification card
// that did not go out (send) or was not updated in place: why, in everyday
// words, what to do, and a 「重试」 button (Action retry, RetryVerify). The
// detail is the error for 「复制诊断信息」: operation and codes only (lark
// Error carries no message content).
func cardTrouble(err error, send bool) *setup.Fix {
	title := "卡片没能原地更新"
	if send {
		title = "卡片没发出去"
	}
	f := &setup.Fix{Title: title, Action: "retry", Button: "重试"}
	const ask = "还是不行，点「复制诊断信息」发给帮你安装的人。"
	var le *lark.Error
	switch {
	case errors.As(err, &le) && le.Err != nil:
		f.Text = "这台 Mac 连不上 Lark：检查网络、代理或 VPN，连上后点「重试」；" + ask
	case errors.As(err, &le) && le.Code == lark.CodeScopeMissing:
		f.Text = "应用少了「以应用的身份发消息」这项权限：到 Lark 开发者后台「权限管理」里开通 im:message:send_as_bot，发布新版本后点「重试」。"
		f.Copy = []string{"im:message:send_as_bot"}
	case errors.As(err, &le) && le.Code == lark.CodeBotOff:
		f.Text = "应用的机器人能力没开：到 Lark 开发者后台「应用能力」里添加机器人，发布新版本后点「重试」。"
	case errors.As(err, &le) && le.Code == lark.CodeNoAvailability:
		f.Text = "机器人对你不可用：到 Lark 开发者后台「版本管理与发布」把可用范围改成包括你，发布新版本后点「重试」。"
	case errors.As(err, &le) && (le.Code == lark.CodeRateLimit || le.Code == lark.CodeTooFrequent || le.Status == 429):
		f.Text = "Lark 说操作太频繁：等几秒点「重试」。"
	case errors.As(err, &le) && (le.Code == lark.CodeRecalled || le.Code == lark.CodeDeleted):
		f.Text = "这张卡片在 Lark 里被撤回或删掉了：点「重试」重新发一张。"
	case errors.As(err, &le) && le.Code != 0 && send:
		f.Text = fmt.Sprintf("Lark 拒绝了（错误码 %d），多半是应用还没开通 im:message:send_as_bot，或者开通后没发布新版本。弄好后点「重试」；", le.Code) + ask
		f.Copy = []string{"im:message:send_as_bot"}
	case errors.As(err, &le) && le.Code != 0:
		f.Text = fmt.Sprintf("Lark 拒绝了（错误码 %d）。点「重试」再试一次；", le.Code) + ask
	case errors.Is(err, context.DeadlineExceeded):
		f.Text = "试了两分钟都没成功，多半是这台 Mac 连 Lark 太慢或连不上（公司网络、代理、VPN 常见）。网络正常后点「重试」；" + ask
	default:
		f.Text = "点「重试」再试一次；" + ask
	}
	return f
}

// gone reports a card recalled or deleted in Lark: a retry sends a new one.
func gone(err error) bool {
	var le *lark.Error
	return errors.As(err, &le) && (le.Code == lark.CodeRecalled || le.Code == lark.CodeDeleted)
}

// detail is err for 「复制诊断信息」.
func detail(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
