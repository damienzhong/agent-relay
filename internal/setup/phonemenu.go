package setup

import (
	"context"
	"fmt"
	"strings"

	"agentrelay/internal/team"
)

// waitsForOwner says whether a collaboration task waits for the owner (等你
// 拍板): a result or a version to decide on, a plan to authorise.
func waitsForOwner(w team.Work) bool {
	return w.State == "pending" || strings.HasPrefix(w.Label, "等你") || strings.HasPrefix(w.Label, "待你")
}

// PhoneMenu answers the Lark bot menu's 总览 (overview) and 等你拍板
// (pending) from the database alone, without a model (需求 70).
func (s *Service) PhoneMenu(ctx context.Context, key string) (string, error) {
	ds, err := s.teamDigest(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	switch key {
	case "overview":
		if len(ds) == 0 {
			return "还没有 AI 团队。在电脑上的控制台里「新建团队」。", nil
		}
		for _, d := range ds {
			var busy, wait int
			var lines []string
			for _, w := range d.Works {
				if w.State == "closed" {
					continue
				}
				if waitsForOwner(w) {
					wait++
				} else {
					busy++
				}
				if len(lines) < 5 {
					label := w.Label
					if label == "" {
						label = w.State
					}
					lines = append(lines, fmt.Sprintf("· %s %s：%s", w.Code, w.Title, label))
				}
			}
			fmt.Fprintf(&b, "**%s**　在做 %d 件，等你 %d 件\n", d.Name, busy, wait)
			if len(lines) == 0 {
				b.WriteString("· 没有在做的目标\n")
			}
			for _, l := range lines {
				b.WriteString(l + "\n")
			}
		}
	case "pending":
		n := 0
		for _, d := range ds {
			for _, w := range d.Works {
				if w.State != "closed" && waitsForOwner(w) {
					n++
					fmt.Fprintf(&b, "· %s · %s %s：%s\n", d.Name, w.Code, w.Title, w.Label)
				}
			}
		}
		if n == 0 {
			return "没有要你拍板的事。", nil
		}
		return fmt.Sprintf("**等你拍板 · %d 件**\n%s长按对应的卡片回复，或回到电脑处理。", n, b.String()), nil
	default:
		return "", team.Invalid("无法识别这项菜单。")
	}
	b.WriteString("（本机直接查的，没有调用 AI）")
	return strings.TrimRight(b.String(), "\n"), nil
}
