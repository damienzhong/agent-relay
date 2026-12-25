package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// 一个人干 (v25 15a, solo): one developer does the need alone. There is no
// tester: the developer's self-test is the evidence, the owner looks at
// the result and passes it (soloPass), and the release goes as after a
// test loop (the team's 发布前要我看 switch). The assessment says plainly
// that nothing was accepted independently.

// soloPassed is the version of a solo need the owner passed: its develop
// step, the product as read now and the copy (relative to the handoff
// folder) as recorded. nil when the owner has not passed the need's
// current version.
func soloPassed(ctx context.Context, q querier, w *Work, handoff string) (*Product, string, error) {
	if !solo(w) || w.Step == nil || w.Step.Kind != StepDevelop {
		return nil, "", nil
	}
	products, err := productsOf(ctx, q, w, handoff)
	if err != nil || len(products) == 0 {
		return nil, "", err
	}
	p := products[len(products)-1]
	if p.Step != w.Step.ID || p.Decision == nil || p.Decision.Kind != "approve" || p.Digest == "" {
		return nil, "", nil
	}
	var rel string
	err = q.QueryRowContext(ctx, "SELECT copy FROM team_product WHERE step_id=? AND digest=?", p.Step, p.Digest).Scan(&rel)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	return &p, rel, nil
}

// assessSolo is the assessment of a solo need the owner passed, from the
// developer's self-test of that version. A failed self-test or a copy that
// changed after the owner looked holds it; checks the developer did not
// run are listed, never counted as run.
func assessSolo(ctx context.Context, q querier, w *Work, handoff string) (*Assessment, error) {
	p, rel, err := soloPassed(ctx, q, w, handoff)
	if err != nil || p == nil {
		return nil, err
	}
	name := fmt.Sprintf("成品第 %d 版", p.N)
	a := &Assessment{MaxRounds: MaxFixRounds, Checks: []AssessCheck{}, Blockers: []string{}, Missing: []string{}, Uncovered: []string{}, Rounds: []Round{}, Diff: []string{},
		Issues: []Issue{}, Problems: []Problem{}, Step: p.Step, StepKind: StepDevelop, Metered: p.Tool == "" || p.Tool == "kiro",
		Target: p.Digest, TargetName: name, Experienced: p.Digest, ExperiencedName: name}
	failed := 0
	for _, c := range append(append([]Check{}, p.Tested...), p.Untested...) {
		a.Checks = append(a.Checks, AssessCheck{Item: c.Item, Result: c.Result, Record: c.Record, Version: name + " · 研发自测", Self: true})
		a.Total++
		switch c.Result {
		case Measured:
			a.Measured++
		case Failed:
			failed++
		default:
			a.Missing = append(a.Missing, c.Item+"（"+ResultNames[c.Result]+"）")
			if c.Result == Unverified || c.Result == Unknown {
				a.Uncovered = append(a.Uncovered, c.Item)
			}
		}
	}
	a.Uncovered = append(a.Uncovered, "独立验收（按「一个人干」走，只有研发自测）", "生产环境与正式发布（本阶段到合进 main 为止）")
	if rel == "" {
		a.Blockers = append(a.Blockers, "找不到这一版的研发副本，版本没法核对")
	} else if _, now, ok := changesOf(handoff, rel); !ok || now != p.Digest {
		a.Blockers = append(a.Blockers, "研发副本在你看过之后改过，和你同意的那一版对不上")
	}
	if failed > 0 {
		a.Blockers = append(a.Blockers, fmt.Sprintf("研发自测有 %d 项失败", failed))
	}
	if len(a.Blockers) > 0 {
		a.Verdict, a.Label = "hold", "暂缓上线"
		a.Head = "暂缓合进 main：" + a.Blockers[0]
		a.Reason = strings.Join(a.Blockers, "；") + "。"
		a.Next, a.Owner = "取消这件事，重新交给研发；想要独立验收，就按「小改动」或「新功能」交。", "你"
		return a, nil
	}
	a.Verdict, a.Label = "release", "评估完成"
	a.Head = fmt.Sprintf("可以合进 main · 研发自测 %d 项实测通过 · 没有单独验收", a.Measured)
	a.Reason = "你看过了这一版，版本可核对，研发自测没有失败项。按「一个人干」走，没有独立验收。"
	if len(a.Missing) > 0 {
		a.Reason += "研发没有实测：" + strings.Join(a.Missing, "、") + "。"
	}
	a.Reason += "当前版本尚未合并。"
	a.Next = "在「准备发布」里选这一版的提交生成发布计划，由你批准后才会合进 main。"
	return a, nil
}
