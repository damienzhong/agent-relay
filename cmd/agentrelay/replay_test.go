package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/app"
	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

// agentrelay replay：读数据库副本，写回每个关口这一代会怎样交；读不出的写明原因；
// 不在正在用的数据库上回放；看不懂的格式版本不回放。
func TestReplayCmd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(app.EnvDataDir, "")
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "next.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	in, out := filepath.Join(dir, "in.json"), filepath.Join(dir, "out.json")
	js, _ := json.Marshal(team.ReplayIn{V: team.ReplayV, Gates: []team.GateRef{{Task: 7, Step: 9}}})
	os.WriteFile(in, js, 0o600)
	if err := replayCmd([]string{"--db", dbPath, "--in", in, "--out", out}); err != nil {
		t.Fatal(err)
	}
	var res team.ReplayOut
	b, _ := os.ReadFile(out)
	if err := json.Unmarshal(b, &res); err != nil || res.V != team.ReplayV || len(res.Gates) != 1 || res.Gates[0].Skip == "" {
		t.Fatalf("%s %v", b, err)
	}
	if err := replayCmd([]string{"--db", dbPath}); err == nil || !strings.Contains(err.Error(), "用法") {
		t.Fatalf("missing flags: %v", err)
	}
	live := filepath.Join(home, "Library", "Application Support", "AgentRelay")
	os.MkdirAll(live, 0o700)
	if err := replayCmd([]string{"--db", filepath.Join(live, "agentrelay.db"), "--in", in, "--out", out}); err == nil || !strings.Contains(err.Error(), "正在用的数据库") {
		t.Fatalf("live database: %v", err)
	}
	other := t.TempDir()
	t.Setenv(app.EnvDataDir, other)
	if err := replayCmd([]string{"--db", filepath.Join(other, "agentrelay.db"), "--in", in, "--out", out}); err == nil || !strings.Contains(err.Error(), "正在用的数据库") {
		t.Fatalf("data dir's database: %v", err)
	}
	js, _ = json.Marshal(team.ReplayIn{V: 99})
	os.WriteFile(in, js, 0o600)
	if err := replayCmd([]string{"--db", dbPath, "--in", in, "--out", out}); err == nil || !strings.Contains(err.Error(), "第 99 版") {
		t.Fatalf("version: %v", err)
	}
}
