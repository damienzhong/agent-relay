package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// The words, folders and copies of the loop's fix and recheck steps (and
// the parts of the test step's that P2.3.4 adds: the 发现的问题 table).

// issueFormat asks a test or recheck report for the problems it found.
const issueFormat = "再写一节「发现的问题」，一个问题一行；没有问题就写一行「无」：\n\n" +
	"```\n## 发现的问题\n\n| 编号 | 问题 | 类型 | 影响的检查项 | 复现步骤 |\n|---|---|---|---|---|\n| Q1 | 一句话说清楚问题 | 可修复 | 检查项名称 | 怎么复现 |\n```\n\n" +
	"「类型」只写四个词之一：可修复（与已批准方案明确不符、影响局部的普通缺陷）、需要决定（产品规则、权限、金额、架构这类要用户取舍的）、缺条件（缺账号、设备或环境，没法实测）、交研发（要研发改的其他问题）。" +
	"「影响的检查项」写「检查项与证据」里的名称，多个用「、」隔开。\n\n" +
	"有「需要决定」的问题时，再写一节「需要决定的选项」，每个问题一小节，至少两个选项，写明各自的影响，推荐的标「（推荐）」：\n\n" +
	"```\n## 需要决定的选项\n\n### Q2\n- 选项一（推荐）：选了会怎样\n- 选项二：选了会怎样\n- 建议：质量成员的建议\n```\n"

// carriedFormat asks a recheck report for the results it keeps.
const carriedFormat = "复验的是新版本时，没有重测的检查项要沿用以前的结果，就写一节「沿用的旧证据」，写明来源版本和不受影响的理由；没写理由的不能沿用，会记成未验证：\n\n" +
	"```\n## 沿用的旧证据\n\n| 检查项 | 来源版本 | 不受影响的理由 |\n|---|---|---|\n| 检查项名称 | 成品第 1 版 | 这次修改没有碰到它，因为… |\n```\n"

// loopDir is the folder of a fix or recheck step.
func loopDir(w *Work) string {
	return filepath.Join("agentrelay", Code(w.ID), fmt.Sprintf("%s-r%d", w.Step.Kind, w.Step.Round))
}

// loopMark is the done mark of a fix or recheck step's copy.
func loopMark(s *Step) string { return "loop:" + s.Input }

// stepByID reads a step of task.
func stepByID(ctx context.Context, q querier, task, id int64) (*Step, error) {
	var s Step
	var snap string
	err := q.QueryRowContext(ctx, "SELECT id,kind,member_id,member,round,input_version,state FROM team_step WHERE id=? AND task_id=?", id, task).
		Scan(&s.ID, &s.Kind, &s.MemberID, &snap, &s.Round, &s.Input, &s.State)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Invalid("找不到这一步了。")
	}
	return &s, err
}

// loopCopy makes sure a fix or recheck step has its copy: the copy of the
// version it works on (the tested version for a fix, the fixed copy or
// the same version for a recheck), checked against the step's digest
// first. Nothing the earlier steps wrote is changed.
func loopCopy(ctx context.Context, env Env, q querier, w *Work) (string, error) {
	if rel, ok := copyAt(env.Handoff, copyNames(w), loopMark(w.Step)); ok {
		return rel, nil
	}
	from, sum := stepFrom(w.Step)
	src, err := stepByID(ctx, q, w.ID, from)
	if err != nil {
		return "", err
	}
	if w.Step.Kind == StepFix {
		// From the check step it fixes.
		src, err = stepByID(ctx, q, w.ID, from)
		if err != nil {
			return "", err
		}
	}
	rel, ok := snapshotOf(env.Handoff, stepWork(w, src))
	if !ok {
		return "", Invalid("找不到要接着做的那一版副本了，没法准备这一步。")
	}
	if _, now, ok := changesOf(env.Handoff, rel); !ok || now != sum {
		return "", Invalid("要接着做的那一版副本和记录的版本（摘要 " + short(sum) + "）对不上了，没有准备这一步。")
	}
	out, err := cloneAt(ctx, env, rel, copyNames(w), loopMark(w.Step), needDir(w))
	if err != nil {
		return "", err
	}
	if _, got, ok := changesOf(env.Handoff, out); !ok || got != sum {
		return "", Invalid("复制出的副本和要接着做的版本对不上，没有准备这一步。")
	}
	return out, nil
}

// loopWant are the header lines of a fix or recheck report.
func loopWant(w *Work) ([]struct{ key, value string }, []string) {
	base := []struct{ key, value string }{{"任务", Code(w.ID)}, {"步骤", fmt.Sprintf("S-%d", w.Step.ID)}, {"尝试", fmt.Sprintf("A-%d", w.Step.Attempt.ID)}}
	if w.Step.Kind == StepFix {
		return append(base, struct{ key, value string }{"修复人", w.Step.Member.Name}, struct{ key, value string }{"修复轮次", fmt.Sprintf("第 %d 轮", w.Step.Round)}),
			[]string{"已修复", "未修复"}
	}
	_, sum := stepFrom(w.Step)
	return append(base, struct{ key, value string }{"验收人", w.Step.Member.Name}, struct{ key, value string }{"送验版本", "版本 " + short(sum)}),
		[]string{"通过", "退回", "需要产品决策"}
}

// checkLoopReport is what a test, fix or recheck report needs besides
// its header; every problem is the form's (asked once to be fixed).
func checkLoopReport(w *Work, text string) []string {
	switch {
	case checkKind(w.Step.Kind):
		_, found, bad := parseIssues(text)
		if !found {
			bad = append([]string{"缺少「发现的问题」一节（没有问题就在表里写一行「无」）"}, bad...)
		}
		return bad
	case w.Step.Kind == StepFix:
		f := reportFields(text)
		var bad []string
		if v := f["重要变更"]; !strings.HasPrefix(v, "是") && !strings.HasPrefix(v, "否") {
			bad = append(bad, "缺少「重要变更」（写「否」，或「是（权限 / 金额 / 数据 / 架构）」）")
		}
		if f["修复的问题"] == "" {
			bad = append(bad, "缺少「修复的问题」（写问题编号，例如 Q1）")
		}
		return bad
	}
	return nil
}

// loopHeaderFormat is the format of a fix or recheck report (and the
// test's issue table).
func loopHeaderFormat(w *Work, p func(string, ...any), b *strings.Builder) {
	_, verdicts := loopWant(w)
	switch w.Step.Kind {
	case StepFix:
		p("开头几行后面再加两行：")
		p("")
		p("```")
		p("修复的问题：Q1（写这一轮修的问题编号，多个用「、」隔开）")
		p("重要变更：否（改动涉及权限、金额、数据或架构时写「是（权限）」这样）")
		p("```")
		p("")
		p("「结论」只写「%s」。然后写这两节：", strings.Join(verdicts, "」「"))
		p("")
		p("```")
		p("## 改动摘要")
		p("- 改了什么，在修复副本的哪些文件")
		p("")
		p("## 修复者自测")
		p("")
		p("| 检查内容 | 结果 | 验证记录 |")
		p("|---|---|---|")
		p("| 受影响的检查项 | 实测通过 | 做了什么、看到了什么 |")
		p("```")
		p("")
		p("「结果」只写：实测通过、模拟通过、失败、未验证。修复者自测只作参考，之后还有复验。")
	case StepRecheck:
		p("「结论」这一行只写「%s」中的一个词，不加括号、标点或别的字。", strings.Join(verdicts, "」「"))
		p("")
		b.WriteString(evidenceFormat)
		p("")
		b.WriteString(issueFormat)
		p("")
		b.WriteString(carriedFormat)
	default:
		b.WriteString(issueFormat)
	}
}

// approvedOfLoop is the approved design of the version the loop tests.
func approvedOfLoop(ctx context.Context, q querier, w *Work, handoff string) (*Design, *loopStep, error) {
	chain, err := chainOf(ctx, q, w.ID)
	if err != nil || len(chain) == 0 {
		return nil, nil, Invalid("找不到这个需求的测试步骤。")
	}
	n, sum := testOf(&Step{Input: chain[0].Input})
	var design int
	if err := q.QueryRowContext(ctx, "SELECT design FROM team_product WHERE task_id=? AND n=? AND digest=?", w.ID, n, sum).Scan(&design); err != nil {
		return nil, nil, Invalid(fmt.Sprintf("找不到通过体验的成品第 %d 版。", n))
	}
	if d := noDesign(w, design); d != nil {
		return d, &chain[0], nil
	}
	designs, err := designsOf(ctx, q, w, handoff)
	if err != nil {
		return nil, nil, err
	}
	for i := range designs {
		if designs[i].Version == design && designs[i].Decision != nil && designs[i].Decision.Kind == "approve" {
			return &designs[i], &chain[0], nil
		}
	}
	return nil, nil, Invalid(fmt.Sprintf("找不到批准的第 %d 版设计。", design))
}

// ownerRules writes the owner's decisions of the need (写进验收要求).
func ownerRules(ctx context.Context, q querier, task int64, p func(string, ...any)) error {
	issues, err := issuesOf(ctx, q, task, 0)
	if err != nil {
		return err
	}
	first := true
	for _, is := range issues {
		if is.Kind != "decide" || is.Choice == "" {
			continue
		}
		if first {
			p("")
			p("## 用户的决定（已写进验收要求）")
			p("")
			first = false
		}
		line := fmt.Sprintf("- %s：选了「%s」", is.Title, is.Choice)
		for _, o := range is.Options {
			if o.Label == is.Choice && o.Desc != "" {
				line += "（" + o.Desc + "）"
			}
		}
		if is.ChoiceText != "" {
			line += "。补充：" + oneLine(is.ChoiceText)
		}
		p("%s", line)
	}
	if !first {
		p("")
		p("这些决定只是验收要求，不改任何系统权限或策略配置。")
	}
	return nil
}

// loopSource is the source of a fix or recheck step.
func loopSource(ctx context.Context, q querier, w *Work, handoff string, p func(string, ...any)) error {
	approved, _, err := approvedOfLoop(ctx, q, w, handoff)
	if err != nil {
		return err
	}
	from, sum := stepFrom(w.Step)
	chain, err := chainOf(ctx, q, w.ID)
	if err != nil {
		return err
	}
	byID := map[int64]loopStep{}
	for _, s := range chain {
		byID[s.ID] = s
	}
	issueBlock := func(issues []Issue, kinds map[string]bool) {
		for _, is := range issues {
			if !kinds[is.Kind] {
				continue
			}
			p("")
			p("### %s %s（%s）", is.Code, is.Title, IssueKindNames[is.Kind])
			p("")
			p("- 影响的检查项：%s", strings.Join(is.Checks, "、"))
			if is.Repro != "" {
				p("- 复现步骤：%s", is.Repro)
			}
		}
	}
	vname := versionName(ctx, q, w.ID, sum)
	if w.Step.Kind == StepFix {
		check := byID[from]
		issues, err := issuesOf(ctx, q, w.ID, from)
		if err != nil {
			return err
		}
		p("# 修复交接 · %s · 第 %d 轮", w.Title, w.Step.Round)
		p("")
		p("> AgentRelay 生成。只修下面的「可修复」问题；需要决定、缺条件和交研发的问题不在这一轮。需求讨论和其他会话记录不在这里。")
		p("")
		p("- 被测版本：%s（摘要 %s）", vname, short(sum))
		p("- 测试报告：%s（SHA-256 %s，只读）", filepath.Join(handoff, check.Report), short(check.SHA))
		p("- 修复副本：%s（从被测版本复制；这一轮只能改这里和修复说明）", w.Snapshot)
		p("- 修复轮次：第 %d 轮，每个需求最多 %d 轮", w.Step.Round, MaxFixRounds)
		p("")
		p("## 要修的问题")
		issueBlock(issues, map[string]bool{"fix": true})
		if prev := lastFixBefore(chain, w.Step.ID); prev != nil && prev.Report != "" {
			p("")
			p("## 上一轮")
			p("")
			p("- 上一轮修复说明：%s", filepath.Join(handoff, prev.Report))
			if s, ok := byID[from]; ok && s.Kind == StepRecheck {
				p("- 上一轮复验报告：%s（这一轮是因为它还有问题）", filepath.Join(handoff, s.Report))
			}
		}
		p("")
		p("## 验收依据（不能删改或放宽）")
		p("")
		for _, c := range approved.Checks {
			p("- %s", c)
		}
		if err := ownerRules(ctx, q, w.ID, p); err != nil {
			return err
		}
		p("")
		p("## 不能做")
		p("")
		p("- 不改原测试报告和证据文件，不删改或放宽检查项，不写用户的项目工作区，不推送、不合并、不发布。")
		p("- 改动涉及权限、金额、数据或架构时，修复说明里「重要变更」写「是（…）」：复验会交给没参与修改的成员。")
		return nil
	}
	checks, fix, same, err := scopeOf(ctx, q, w.ID, w.Step)
	if err != nil {
		return err
	}
	p("# 复验交接 · %s · %s", w.Title, vname)
	p("")
	p("> AgentRelay 生成。只复测下面的检查项；需求讨论和其他会话记录不在这里。")
	p("")
	p("- 送验版本：%s（摘要 %s）", vname, short(sum))
	p("- 复验副本：%s", w.Snapshot)
	if same {
		p("- 这是同一版本的补验：只补缺条件的检查项，只用合成数据和临时测试账号，不连生产；环境检查不通过就停下，写明缺什么，不放宽权限。")
	}
	p("")
	p("## 只复测这些检查项")
	p("")
	for _, c := range checks {
		p("- %s", c)
	}
	origin := from
	if fix != nil {
		origin, _ = stepFrom(&Step{Input: fix.Input})
	}
	if s, ok := byID[origin]; ok {
		issues, err := issuesOf(ctx, q, w.ID, origin)
		if err != nil {
			return err
		}
		p("")
		p("## 原始失败（修复前，只读）")
		p("")
		p("- 报告：%s", filepath.Join(handoff, s.Report))
		issueBlock(issues, map[string]bool{"fix": fix != nil, "missing": fix == nil})
	}
	if fix != nil {
		p("")
		p("## 修复说明（修复者自测，只作参考）")
		p("")
		p("- 修复说明：%s", filepath.Join(handoff, fix.Report))
		if b := readReport(handoff, *fix); b != nil {
			fr := parseFix(string(b))
			for _, c := range fr.summary {
				p("- 改动：%s", c)
			}
			if fr.important != "" {
				p("- 重要变更：%s（你没有参与修改，是独立复核）", fr.important)
			}
			self, _, _ := ParseEvidence(string(b))
			for _, c := range self {
				p("- 修复者自测%s：%s", ResultNames[c.Result], c.Item)
			}
		}
		p("")
		p("## 其他检查项")
		p("")
		p("这是新版本：没有重测的检查项要沿用以前的结果，就在「沿用的旧证据」里写明来源版本和不受影响的理由；没写理由的会记成未验证。")
	} else {
		p("")
		p("## 其他检查项")
		p("")
		p("同一版本：其他检查项的结果保留，不用重测。")
	}
	p("")
	p("## 验收依据（不能删改或放宽）")
	p("")
	for _, c := range approved.Checks {
		p("- %s", c)
	}
	return ownerRules(ctx, q, w.ID, p)
}

func lastFixBefore(chain []loopStep, before int64) *loopStep {
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].ID < before && chain[i].Kind == StepFix {
			return &chain[i]
		}
	}
	return nil
}

// loopPackage is the 怎么做 and 权限 part of a fix or recheck package.
func loopPackage(w *Work, handoff, project string, p func(string, ...any)) {
	report := filepath.Join(handoff, reportOf(w))
	if w.Step.Kind == StepFix {
		p("## 怎么做")
		p("")
		p("1. 先读修复交接，只修「要修的问题」。")
		p("2. 只在修复副本 %s 里改文件、跑命令；改完按受影响的检查项自测。", w.Snapshot)
		p("3. 把修复说明写到 %s。", report)
		p("")
		p("## 权限")
		p("")
		p("- 只能写修复副本 %s 和修复说明。原测试报告、证据文件、研发的副本和项目 %s 的工作区都只读或不在范围。", w.Snapshot, project)
		p("- 不删改、不放宽检查项，不推送，不合并，不发布。写到范围以外会被拦下，自动修复随之停止。")
		p("")
		p("## 修复说明格式")
		p("")
		return
	}
	p("## 怎么做")
	p("")
	p("1. 先读复验交接，只复测「只复测这些检查项」，能实际运行的就实际运行。")
	p("2. 在复验副本 %s 里读代码、跑命令。", w.Snapshot)
	p("3. 把报告写到 %s。", report)
	p("")
	p("## 权限")
	p("")
	p("- 只在复验副本 %s 里读代码、跑命令。修复副本、研发副本和项目 %s 的工作区都不在范围。", w.Snapshot, project)
	p("- 只写这份报告；不修改业务代码，不推送，不合并，不发布。")
	p("")
	p("## 报告格式")
	p("")
}

// loopInstruction is the instruction of a fix or recheck step.
func loopInstruction(w *Work, handoff string) string {
	if w.Step.Kind == StepFix {
		return fmt.Sprintf("请以质量成员「%s」的身份，在这个新的独立会话里完成 AgentRelay 协作任务 %s 的第 %d 轮隔离修复：只修任务包里的「可修复」问题。\n"+
			"先读任务包：%s\n只在修复副本 %s 里改文件、跑命令；不改原测试报告和证据，不放宽检查项，不写项目工作区。\n"+
			"修复说明写到：%s，开头按任务包里的格式填写任务、步骤、尝试、修复人、修复轮次和结论。\n"+
			"不推送、不合并、不发布。",
			w.Step.Member.Name, Code(w.ID), w.Step.Round, filepath.Join(handoff, packageOf(w)), w.Snapshot, filepath.Join(handoff, reportOf(w)))
	}
	return fmt.Sprintf("请以质量成员「%s」的身份，在这个新的独立会话里完成 AgentRelay 协作任务 %s 的复验：只复测任务包里列出的检查项。\n"+
		"先读任务包：%s\n在复验副本 %s 里跑命令，不改业务代码。\n"+
		"报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、验收人、送验版本和结论，再写「检查项与证据」和「发现的问题」。\n"+
		"不推送、不合并、不发布。",
		w.Step.Member.Name, Code(w.ID), filepath.Join(handoff, packageOf(w)), w.Snapshot, filepath.Join(handoff, reportOf(w)))
}

// loopReason and loopReported are the reason and the event of an accepted
// fix or recheck report.
func loopReason(w *Work, verdict, how string) string {
	if w.Step.Kind == StepFix {
		return fmt.Sprintf("第 %d 轮修复说明：%s（%s）。", w.Step.Round, verdict, how)
	}
	return fmt.Sprintf("复验结论：%s（%s）。只供你核对，不是上线授权。", verdict, how)
}

func loopReported(w *Work, verdict, by string) string {
	if w.Step.Kind == StepFix {
		return by + fmt.Sprintf("第 %d 轮修复说明，结论「%s」，已核对任务、步骤、尝试、修复人和轮次。没有推送或合并。", w.Step.Round, verdict)
	}
	return by + fmt.Sprintf("复验报告，结论「%s」，已核对任务、步骤、尝试、验收人和版本。不含合并、发布或上线授权。", verdict)
}

// testFeedback writes what the test loop of the latest product version
// found into the next develop step's source: the problems, the stop, every
// round's report and copy, and the owner's decisions.
func testFeedback(ctx context.Context, q querier, w *Work, handoff string, from int, p func(string, ...any)) error {
	chain, err := chainOf(ctx, q, w.ID)
	if err != nil || len(chain) == 0 {
		return err
	}
	n, _ := testOf(&Step{Input: chain[0].Input})
	if n != from {
		return nil
	}
	issues, err := chainIssues(ctx, q, w.ID, chain)
	if err != nil {
		return err
	}
	stops, err := stopsOf(ctx, q, w.ID)
	if err != nil {
		return err
	}
	p("")
	p("## 测试发现的问题（成品第 %d 版）", n)
	p("")
	if s := stopIn(stops, chain); s != nil {
		p("- 自动修复已停止：%s（%s）", StopNames[s.Code], s.Text)
	}
	for _, s := range chain {
		if s.Report == "" {
			continue
		}
		what := map[string]string{StepTest: "测试报告", StepFix: fmt.Sprintf("第 %d 轮修复说明", s.Round), StepRecheck: "复验报告"}[s.Kind]
		p("- %s：%s", what, filepath.Join(handoff, s.Report))
		if s.Kind == StepFix {
			if rel, ok := snapshotOf(handoff, stepWork(w, &Step{ID: s.ID, Kind: s.Kind, Round: s.Round, Input: s.Input})); ok {
				p("- 第 %d 轮修复副本（参考，不是你的起点）：%s", s.Round, filepath.Join(handoff, rel))
			}
		}
	}
	for _, is := range issues {
		if is.Kind == "decide" {
			continue
		}
		p("- %s %s（%s）：影响 %s。%s", is.Code, is.Title, IssueKindNames[is.Kind], strings.Join(is.Checks, "、"), is.Repro)
	}
	return ownerRules(ctx, q, w.ID, p)
}
