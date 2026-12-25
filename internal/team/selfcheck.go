package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// 交付说明先自检 (自我进化 T-9): before a delivered version reaches the
// owner, AgentRelay checks its delivery note on this Mac: every picture
// and recording it names resolves, and a finished version has a change
// summary. When not, the version goes back to the developer once, by
// itself, to fix only the note (反馈修改 from the same copy); the owner
// does not see 「文件不见了」 or an empty summary. A second problem in a
// row goes to the owner as before. No model is called to check.

// selfCheckPrefix starts the request of a self-check's 反馈修改.
const selfCheckPrefix = "auto-selfcheck-"

// deliveryProblems are what is wrong with product p's delivery note.
func deliveryProblems(p Product) []string {
	var out []string
	if p.Verdict == "已完成" && len(p.Summary) == 0 {
		out = append(out, "「改动摘要」一节是空的或者格式不对（每条用「- 」开头）")
	}
	for _, m := range p.Media {
		switch m.Problem {
		case "missing", "outside", "backslash":
			out = append(out, mediaProblem(m))
		}
	}
	return out
}

// SelfCheck checks the delivery note of task's latest develop step and
// sends a finished version with problems back to the developer once. It
// reports whether it did.
func SelfCheck(ctx context.Context, db *sql.DB, env Env, task int64) (bool, error) {
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" || w.Step == nil || w.Step.Kind != StepDevelop {
		return false, err
	}
	if w.State != "pending" || w.Step.State != "reported" || env.Folder() != nil {
		return false, nil
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil || len(products) == 0 {
		return false, err
	}
	p := products[len(products)-1]
	if p.Step != w.Step.ID || p.Verdict != "已完成" || p.Digest == "" || p.Decision != nil {
		return false, nil // not finished, or no digest to go on from: the owner decides
	}
	problems := deliveryProblems(p)
	if len(problems) == 0 {
		return false, nil
	}
	if len(products) > 1 {
		// Once: the version before was itself sent back by the self-check.
		if d := products[len(products)-2].Decision; d != nil && d.Kind == "revise" && d.Channel == "auto" {
			return false, nil
		}
	}
	text := "AgentRelay 交给用户之前先核对了交付说明，有这些问题：" + strings.Join(problems, "；") +
		"。这一轮只改交付说明（和它引用的截图、录屏文件），代码不用动，改好后照原来的格式重交。"
	_, err = DecideProduct(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "revise", Text: text, Request: fmt.Sprintf("%s%d", selfCheckPrefix, w.Step.ID), Channel: "auto"})
	var bad Invalid
	if errors.As(err, &bad) {
		return false, nil // it goes to the owner as before
	}
	return err == nil, err
}
