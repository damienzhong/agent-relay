package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/doctor"
	"agentrelay/internal/store"
)

// TestDoctorSetupChecks: with the background stopped, doctor reads the
// database read-only and reports a paused line with its reason and what to
// do, an executor whose CLI is gone, a workspace that is gone and one that
// is fine, the simulated channel off; credentials in names never print.
func TestDoctorSetupChecks(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	here, gone := filepath.Join(root, "notes"), filepath.Join(root, "gone")
	if err := os.Mkdir(here, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(app.DatabasePath(h.dir))
	if err != nil {
		t.Fatal(err)
	}
	token := "ghp_" + strings.Repeat("A1b2", 9)
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
			VALUES (1, 'dingtalk', 'dingtalk', 'app', 'kc', 'owner', 'chat', 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at)
			VALUES (1, 'codex', '` + filepath.Join(root, "no-codex") + `', '0.174.0', '', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, line_state, pause_reason, paused_at, updated_at)
			VALUES (1, 1, 1, 1, 'paused', 'dependency_missing', 1, 0)`,
		`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, 'codex', 'notes', '', 'plain', 'plain', '', 0), (2, 'kiro', 'old ` + token + `', '', 'plain', 'plain', '', 0)`,
		`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at)
			VALUES (1, 0, '` + here + `', 'plain', 0), (2, 0, '` + gone + `', 'plain', 0)`,
		`UPDATE intake_state SET state='paused', source='command', updated_at=1 WHERE id=1`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	if got := lineStateText("active", "paused"); got != "线路正常，接单已暂停" {
		t.Errorf("an active line with intake paused reads %q", got)
	}
	if code := h.c.run("doctor", nil); code != 1 {
		t.Errorf("doctor = %d, want 1", code)
	}
	out := h.out.String()
	for _, want := range []string{
		"✗ 线路 钉钉 → Codex：已暂停（依赖缺失）", "不要自己重装绕过",
		"! 接单：已暂停", "发 /resume",
		"✗ 执行器 Codex：", "找不到了",
		"✓ 工作区 notes：" + here, "✗ 工作区 old [已隐藏]：" + gone + " 不在了",
		"✓ 模拟渠道：没有启用",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, token) {
		t.Errorf("doctor printed a credential:\n%s", out)
	}
}

// TestDoctorLineWithoutSecret: a line whose app secret is missing points
// to 「重新配置应用」.
func TestDoctorLineWithoutSecret(t *testing.T) {
	fs := doctor.CheckLines(context.Background(), nil, &control.Status{Intake: "open", Lines: []control.Line{
		{Channel: "lark", Executor: "kiro", State: "active", Connection: "offline", ConnectionCode: "secret_missing"}}})
	if len(fs) != 1 || fs[0].Level != "warn" || !strings.Contains(fs[0].Text, "secret_missing") || !strings.Contains(fs[0].Fix, "重新配置应用") ||
		fs[0].Action != doctor.ActConn {
		t.Fatalf("findings %+v", fs)
	}
}
