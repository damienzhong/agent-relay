package team

import (
	"strings"
	"testing"
)

// itemPlatform offers a tag and four items, the server deploy ticked by
// default (as on the phone card: 打鸿蒙包、部署服务端、打 APK、打 iOS 包).
func itemPlatform() fakePlatform {
	p := basePlatform()
	p.Tag = "v6.2.0"
	p.Items = []ReleaseItem{{ID: "ohos", Name: "打鸿蒙包", Kind: "package"}, {ID: "server", Name: "部署服务端", Kind: "deploy", Default: true},
		{ID: "apk", Name: "打 APK", Kind: "package"}, {ID: "ios", Name: "打 iOS 包", Kind: "package"}, {ID: "bad id", Name: "坏的", Kind: "deploy"}, {ID: "x", Name: "未知", Kind: "other"}}
	return p
}

func (f *relFx) items(r *Release, ids ...string) Decided {
	f.t.Helper()
	d, err := SetReleaseItems(f.ctx, f.db, f.env, f.team.ID, ItemsIn{Release: r.ID, Items: ids, Request: f.request(), Owner: true})
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

// 勾选打包和部署：计划带 tag 和可选项（坏的项不列），默认勾的先勾上；改勾选后
// 摘要变了，旧的批准按钮不再生效；按新勾选批准后，合并带 tag、部署只带勾了的
// 项，再做验证，最后「已上线」。
func TestReleaseItemsTicked(t *testing.T) {
	f := newRelFx(t)
	setPlatform(t, f.prog, itemPlatform())
	r := f.plan()
	if r.Plan.Tag != "v6.2.0" || len(r.Plan.Offered) != 4 || strings.Join(r.Plan.Items, ",") != "server" || strings.Join(r.Plan.Actions, ",") != "merge,deploy,verify" {
		t.Fatalf("plan %+v", r.Plan)
	}
	old := *r
	d := f.items(r, "ohos", "server")
	if !d.Done || !strings.Contains(d.Text, "打鸿蒙包、部署服务端") {
		t.Fatalf("items %+v", d)
	}
	r = f.rel(r.ID)
	if r.Digest == old.Digest || strings.Join(r.Plan.Items, ",") != "ohos,server" {
		t.Fatalf("after items %+v", r)
	}
	if d := f.approve(&old); d.Done || !strings.Contains(d.Text, "计划已经变了") {
		t.Fatalf("old button approved %+v", d)
	}
	if _, err := SetReleaseItems(f.ctx, f.db, f.env, f.team.ID, ItemsIn{Release: r.ID, Items: []string{"nope"}, Request: f.request(), Owner: true}); err == nil {
		t.Fatal("unknown item accepted")
	}
	if d, _ := SetReleaseItems(f.ctx, f.db, f.env, f.team.ID, ItemsIn{Release: r.ID, Items: []string{"apk"}, Request: f.request()}); d.Done {
		t.Fatalf("not owner changed items %+v", d)
	}
	if d := f.approve(r); !d.Done || !strings.Contains(d.Text, "打 tag v6.2.0") {
		t.Fatalf("approve %+v", d)
	}
	r = f.run(r.ID)
	if r.State != "live" || r.Label != "已上线" {
		t.Fatalf("state %s %s %s", r.State, r.Label, r.Reason)
	}
	p := platform(t, f.prog)
	if p.Tagged != "v6.2.0" || strings.Join(p.Deployed, ",") != "ohos,server" || calls(f.prog, "verify") != 1 {
		t.Fatalf("platform %+v", p)
	}
	if d := f.items(r, "apk"); d.Done {
		t.Fatalf("items after approval %+v", d)
	}
}

// 都不勾：只合进 main、打 tag，不部署也不验证，显示「已合进 main」，线上版本不变。
func TestReleaseMergeOnly(t *testing.T) {
	f := newRelFx(t)
	setPlatform(t, f.prog, itemPlatform())
	r := f.plan()
	f.items(r)
	r = f.rel(r.ID)
	if !r.Plan.mergeOnly() || strings.Join(r.Plan.Actions, ",") != "merge" {
		t.Fatalf("plan %+v", r.Plan)
	}
	f.approve(r)
	r = f.run(r.ID)
	if r.State != "live" || r.Label != "已合进 main" || !strings.Contains(r.Reason, "线上版本没变") {
		t.Fatalf("state %s %s %s", r.State, r.Label, r.Reason)
	}
	if calls(f.prog, "deploy") != 0 || calls(f.prog, "verify") != 0 || calls(f.prog, "merge") != 1 {
		t.Fatalf("calls deploy %d verify %d merge %d", calls(f.prog, "deploy"), calls(f.prog, "verify"), calls(f.prog, "merge"))
	}
	if p := platform(t, f.prog); p.Tagged != "v6.2.0" || p.Live.ID != "v1.7.2" {
		t.Fatalf("platform %+v", p)
	}
	w := f.get(f.id)
	if w.Label != "已合进 main" {
		t.Fatalf("work label %q", w.Label)
	}
	c, err := ReleaseCard(f.ctx, f.db, f.env, r.ID, false)
	if err != nil || !strings.Contains(c.Body, "已合进 main") || !strings.Contains(c.Body, "v6.2.0") {
		t.Fatalf("card %+v %v", c, err)
	}
}

// 合并回执里的 tag 和计划不一样：停下，不进下一步。
func TestReleaseWrongTag(t *testing.T) {
	f := newRelFx(t)
	p := itemPlatform()
	p.WrongTag = true
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	if r.State != "failed" || !strings.Contains(r.Reason, "tag") || calls(f.prog, "deploy") != 0 {
		t.Fatalf("state %s %s deploy %d", r.State, r.Reason, calls(f.prog, "deploy"))
	}
}
