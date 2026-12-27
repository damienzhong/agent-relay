package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P2.3.3 截图解析（第 2 版修复）：交付说明可以写交付文件夹下子目录里的相对路
// 径；绝对路径、~、..、链接（文件本身或路径上的文件夹）都不显示、不记录、不能标
// 注或补发。
func TestMediaSubfolders(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	outside := filepath.Join(n.env.Places.Home, "outside")
	files := func(w *Work) {
		dir := filepath.Join(n.env.Handoff, needDir(w))
		mkdirs(t, filepath.Join(dir, "evidence", "phone"), outside)
		os.WriteFile(filepath.Join(dir, "evidence", "01-home.png"), []byte("PNG home"), 0o600)
		os.WriteFile(filepath.Join(dir, "evidence", "phone", "02-card.png"), []byte("PNG card"), 0o600)
		os.WriteFile(filepath.Join(outside, "secret.png"), []byte("PNG outside"), 0o600)
		os.Symlink(outside, filepath.Join(dir, "linked"))
		os.Symlink(filepath.Join(outside, "secret.png"), filepath.Join(dir, "evidence", "05-link.png"))
	}
	files(w)
	body := strings.Replace(devText(1, "新增邀请入口"), "| 01 | 成员页 | 01-members.png | 真实运行 |\n| 02 | 邀请权限 | 02-invite.png | 模拟 |\n| 03 | 邀请流程录屏 | 03-flow.avi | 真实运行 |\n",
		"| 01 | 首页 | evidence/01-home.png | 真实运行 |\n| 02 | 手机卡 | `evidence/phone/02-card.png` | 模拟 |\n| 03 | 越界 | ../../outside/secret.png | 真实运行 |\n"+
			"| 04 | 绝对路径 | "+filepath.Join(outside, "secret.png")+" | 真实运行 |\n| 05 | 文件链接 | evidence/05-link.png | 真实运行 |\n| 06 | 目录链接 | linked/secret.png | 真实运行 |\n| 07 | 家目录 | ~/outside/secret.png | 真实运行 |\n", 1)
	n.deliver(id, body)
	// 交付说明先自检: the refused paths send it back once; the same note
	// again reaches the owner.
	files(n.state(id, "ready"))
	n.deliver(id, strings.Replace(body, "成品第 1 版", "成品第 2 版", 1))
	w = n.state(id, "pending")
	m := w.Products[1].Media
	if len(m) != 7 {
		t.Fatalf("media %+v", m)
	}
	if m[0].Problem != "" || m[0].File != filepath.Join(needDir(w), "evidence", "01-home.png") || m[1].Problem != "" || m[1].Name != "手机卡" {
		t.Fatalf("subfolders %+v %+v", m[0], m[1])
	}
	for _, x := range m[2:] {
		if x.Problem != "outside" || strings.Contains(x.File, "..") {
			t.Fatalf("not refused %+v", x)
		}
		if !strings.Contains(mediaProblem(x), "不在交付说明所在的文件夹里") {
			t.Fatalf("problem words %q", mediaProblem(x))
		}
	}
	var recorded int
	n.db.QueryRow("SELECT COUNT(*) FROM team_screen WHERE step_id=?", w.Step.ID).Scan(&recorded)
	if recorded != 2 {
		t.Fatalf("recorded %d screens", recorded)
	}
	// The subfolder picture can be marked and sent; the refused ones cannot.
	if _, err := n.mark(id, MarkIn{Step: w.Step.ID, Path: m[1].File, Text: "卡片标题太长"}); err != nil {
		t.Fatalf("mark on a subfolder picture: %v", err)
	}
	if _, err := n.mark(id, MarkIn{Step: w.Step.ID, Path: m[4].File, Text: "x"}); err == nil {
		t.Fatal("marked a linked picture")
	}
	phone := &fakePhone{}
	if r, err := SendProductFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 2, Path: m[0].File, Request: n.request(), Send: func(name string, data []byte, kind string) error {
		return phone.rcpt(0).Send(n.ctx, name, data, kind)
	}}); err != nil || r.State != FileSent {
		t.Fatalf("send subfolder file %+v %v", r, err)
	}
	if r, _ := SendProductFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 2, Path: m[4].File, Request: n.request(), Send: func(string, []byte, string) error { return nil }}); r.State == FileSent {
		t.Fatal("sent a linked file")
	}
}

// 手机成品卡和页面的改动摘要（第 2 版修复）：只取一级要点；嵌套的子项、粗体、
// 行内代码标记、只用来引出子项的冒号都不进卡片。
func TestSummaryTopLevel(t *testing.T) {
	text := "结论：已完成\n\n## 改动摘要\n" +
		"- **兼容迁移** `0017_team_fix.sql`：新增三张表：\n" +
		"  - `team_issue`：报告里的问题\n" +
		"    - 更深一层\n" +
		"- 测试循环核心（`loop.go`）\n" +
		"\t- 制表符缩进的子项\n" +
		"* 星号要点\n" +
		"1. 编号要点\n" +
		"| 表格 | 不算 |\n" +
		"- **只有粗体：**\n" +
		"\n## 自测检查项\n"
	got := parseDev(text).summary
	want := []string{"兼容迁移 0017_team_fix.sql：新增三张表", "测试循环核心（loop.go）", "星号要点", "编号要点", "只有粗体"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("summary\n got %q\nwant %q", got, want)
	}
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Snapshot, "x.go"), []byte("package x\n"), 0o600)
	n.deliver(id, text)
	c, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil {
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(c.Body, "\n") {
		if strings.HasPrefix(l, "**改动摘要**") {
			line = strings.TrimPrefix(l, "**改动摘要**：")
		}
	}
	if line != strings.Join(want, "；") || strings.Contains(line, "：；") || strings.Contains(line, "**") || strings.Contains(line, "`") || strings.Contains(line, "team_issue") {
		t.Fatalf("card summary %q", line)
	}
}

// 「发现的问题」的当前状态（第 2 版修复）：修好的问题显示「已修复 · 第 n 轮」，
// 暂缓页显示每个问题现在的状态，同一问题只列一次。
func TestProblemStatus(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	if p := n.get(id).Assessment.Problems; len(p) != 1 || p[0].Status != "待修复" {
		t.Fatalf("while fixing %+v", p)
	}
	n.fixInCopy(id, "package export // fixed\n")
	n.deliver(id, fixText("已修复", "Q1", "否"))
	n.deliver(id, loopReport("通过", rows("", "", "实测通过")[2:3], nil, nil, []string{"邀请入口与链接|成品第 1 版|没改", "成员权限与跨账号访问|成品第 1 版|没改", "已有记账功能回归|成品第 1 版|没改"}))
	a := n.state(id, "pending").Assessment
	if a.Verdict != "release" || len(a.Problems) != 1 || a.Problems[0].Status != "已修复 · 第 1 轮" || a.Problems[0].Tone != "ok" {
		t.Fatalf("released %+v", a.Problems)
	}
	// Two rounds that did not solve it, plus a 缺条件 and a 需要决定 problem.
	m := newNeedFx(t, false)
	id2, _ := m.tested("加一个邀请家人的入口")
	all := []string{smallScreen, "Q3|缺第二个账号|缺条件|成员权限与跨账号访问|两个账号"}
	m.deliver(id2, loopReport("退回", rows("实测通过", "模拟通过", "失败", "实测通过"), all, nil, nil))
	for i := 0; i < 2; i++ {
		m.fixInCopy(id2, "package export // try\n")
		m.deliver(id2, fixText("已修复", "Q1", "否"))
		m.deliver(id2, loopReport("退回", rows("", "", "失败")[2:3], []string{smallScreen}, nil, nil))
	}
	a = m.state(id2, "pending").Assessment
	got := map[string]Problem{}
	for _, p := range a.Problems {
		got[p.Code] = p
	}
	if a.Verdict != "hold" || len(a.Problems) != 2 || got["Q1"].Status != "未修复 · 已修 2 轮，转给研发" || got["Q1"].Times != 3 || got["Q3"].Status != "等补验" {
		t.Fatalf("hold %+v", a.Problems)
	}
	// A supplement that measures the missing check closes it: 已补验.
	k := newNeedFx(t, false)
	id3, _ := k.tested("加一个邀请家人的入口")
	k.deliver(id3, loopReport("通过", rows("实测通过", "模拟通过", "实测通过", "实测通过"), []string{"Q3|缺第二个账号|缺条件|成员权限与跨账号访问|两个账号"}, nil, nil))
	w := k.get(id3)
	if _, err := ActLoop(k.ctx, k.db, k.env, k.team.ID, LoopAct{Task: id3, Step: w.Step.ID, Kind: "supplement", Request: k.request()}); err != nil {
		t.Fatal(err)
	}
	k.deliver(id3, loopReport("通过", rows("", "实测通过")[1:2], nil, nil, nil))
	if p := k.state(id3, "pending").Assessment.Problems; len(p) != 1 || p[0].Status != "已补验" {
		t.Fatalf("supplemented %+v", p)
	}
}

// 截图路径：连续的斜杠当成一个分隔符；反斜杠提示「请用 / 分隔路径」，不显示；绝
// 对路径（包括以 // 开头的）、.. 仍然不允许。
func TestMediaPathSlashes(t *testing.T) {
	for _, c := range []struct {
		line, file, problem string
	}{
		{"| 01 | 首页 | evidence//01-home.png | 真实运行 |", "evidence/01-home.png", ""},
		{"| 02 | 首页 | evidence///phone//02-card.png | 模拟 |", "evidence/phone/02-card.png", ""},
		{"| 03 | 首页 | evidence\\01-home.png | 真实运行 |", "evidence/01-home.png", "backslash"},
		{"| 04 | 首页 | //etc/01-home.png | 真实运行 |", "/etc/01-home.png", ""},
		{"| 05 | 首页 | ../evidence//01-home.png | 真实运行 |", "", ""},
	} {
		m, ok := mediaLine(c.line)
		if !ok {
			t.Fatalf("%s: not read", c.line)
		}
		if c.file != "" && (m.File != c.file || m.Problem != c.problem) {
			t.Fatalf("%s: %+v", c.line, m)
		}
		got := resolveMedia(t.TempDir(), "agentrelay/T-1/develop-r1", []Media{m})[0]
		switch c.line[2:4] {
		case "03":
			if got.Problem != "backslash" || !strings.Contains(mediaProblem(got), "请用 / 分隔路径") {
				t.Fatalf("backslash %+v %q", got, mediaProblem(got))
			}
		case "04", "05":
			if got.Problem != "outside" {
				t.Fatalf("%s allowed %+v", c.line, got)
			}
		default:
			if got.Problem != "missing" || got.File != "agentrelay/T-1/develop-r1/"+c.file {
				t.Fatalf("%s resolved %+v", c.line, got)
			}
		}
	}
}

// 截图表一行的「画面」一栏里提到别的图片路径时，截图文件是单独成格的那个路径，
// 不是描述里提到的（T-1 因此连着 3 轮被自检报「文件不见了」）。
func TestMediaPathInDescription(t *testing.T) {
	m, ok := mediaLine("| D1 | 控制台「连接」，docs/images/console-conn.png 现在用的图 | shots/D1-console-conn.png | 模拟 |")
	if !ok || m.File != "shots/D1-console-conn.png" || m.Source != SourceMock || m.Problem != "" {
		t.Fatalf("%+v %v", m, ok)
	}
	// Only the description names a file: it is still read as the file.
	m, ok = mediaLine("- 01 首页 01-home.png")
	if !ok || m.File != "01-home.png" {
		t.Fatalf("%+v %v", m, ok)
	}
}
