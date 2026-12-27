package team

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func graphNode(t *testing.T, g *TaskGraph, key string) GraphNode {
	t.Helper()
	for _, n := range g.Nodes {
		if n.Key == key {
			return n
		}
	}
	t.Fatalf("no node %s in %+v", key, g.Nodes)
	return GraphNode{}
}

func graphStates(g *TaskGraph) string {
	var s []string
	for _, n := range g.Nodes {
		s = append(s, n.Key+":"+n.State)
	}
	return strings.Join(s, " ")
}

// 任务图（team-v10 10b ②③）：新功能从方案画到发布，每一步谁做、到哪了；测出问题
// 修了一轮，修复画在测试旁边；在做的那步是要先看的那一步；不调用 AI。
func TestTaskGraphFeature(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	w := n.get(id)
	if w.Graph == nil || graphStates(w.Graph) != "plan:skip design:run develop:todo look:todo test:todo assess:todo release:todo" || w.Graph.Current != "design" {
		t.Fatalf("new need %s %q", graphStates(w.Graph), w.Graph.Current)
	}
	if d := graphNode(t, w.Graph, "design"); !d.Gate || !strings.HasPrefix(d.Who, n.product.Name+" · ") || len(d.Steps) != 1 || d.Steps[0].Result != "排队等开始" {
		t.Fatalf("design %+v", d)
	}
	id, w = n.tested("账本首页加一个本月预算条")
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	w = n.state(id, "ready")
	g := w.Graph
	if graphStates(g) != "plan:skip design:done develop:done look:done test:done fix:run assess:todo release:todo" || g.Current != "fix" {
		t.Fatalf("fixing %s %q", graphStates(g), g.Current)
	}
	if f := graphNode(t, g, "fix"); !f.Side || f.Line != "第 1 轮 · 排队等开始" {
		t.Fatalf("fix %+v", f)
	}
	if tst := graphNode(t, g, "test"); tst.Steps[0].Result != "测出 1 个问题" || g.Loop[0] != "测出 1 个问题" || g.Loop[1] != "修了 1 轮，再测" {
		t.Fatalf("test %+v loop %v", tst, g.Loop)
	}
	if look := graphNode(t, g, "look"); look.Who != "你" || look.Line != "你通过了" {
		t.Fatalf("look %+v", look)
	}
	if rel := graphNode(t, g, "release"); !rel.Gate || rel.Line != "合进 main，你点了才做" {
		t.Fatalf("release %+v", rel)
	}
}

// 一个人干：做完自测 › 你看结果 › 评估 › 合进 main；你看过后评估是等你准备发布。
// 不是需求的任务没有任务图。
func TestTaskGraphSolo(t *testing.T) {
	n, id := soloFx(t)
	w := n.state(id, "ready")
	if graphStates(w.Graph) != "develop:run look:todo assess:todo release:todo" {
		t.Fatalf("solo %s", graphStates(w.Graph))
	}
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	n.deliver(id, devText(1, "字号跟随系统"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	if graphStates(w.Graph) != "develop:done look:wait assess:todo release:todo" || w.Graph.Current != "look" {
		t.Fatalf("delivered %s %q", graphStates(w.Graph), w.Graph.Current)
	}
	n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "approve"})
	w = n.state(id, "pending")
	if graphStates(w.Graph) != "develop:done look:done assess:wait release:todo" || !strings.HasPrefix(graphNode(t, w.Graph, "assess").Line, "评估完成") {
		t.Fatalf("passed %s %+v", graphStates(w.Graph), graphNode(t, w.Graph, "assess"))
	}
	g, err := GraphOf(context.Background(), n.db, &Work{SourceKind: "note"})
	if err != nil || g != nil {
		t.Fatalf("note graph %+v %v", g, err)
	}
}
