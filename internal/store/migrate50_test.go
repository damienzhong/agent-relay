package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0050：升级前的对话不回头提取，游标放在每个对话的最后一条消息上。
func TestMigration0050ConvMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 49); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO conv_message (id, task_id, role, text, created_at) VALUES (1, 1, 'owner', 'a', 1), (2, 1, 'ai', 'b', 1), (3, 2, 'owner', 'c', 1)`)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var one, two, items int
	if err := db.QueryRow(`SELECT (SELECT last_message_id FROM conv_memory_cursor WHERE task_id = 1), (SELECT last_message_id FROM conv_memory_cursor WHERE task_id = 2),
		(SELECT COUNT(*) FROM conv_memory)`).Scan(&one, &two, &items); err != nil || one != 2 || two != 3 || items != 0 {
		t.Fatalf("%d %d %d %v", one, two, items, err)
	}
}
