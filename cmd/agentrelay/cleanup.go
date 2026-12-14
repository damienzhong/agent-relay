package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/store"
	"agentrelay/internal/wt"
)

// cmdCleanup is `agentrelay cleanup`, the uninstall's first step
// (uninstall.sh): it removes what AgentRelay wrote outside its data
// directory and app — the IDE push hook files in the owner's folders
// (with the line in .git/info/exclude) and the 工作站点 skill — while the
// data directory still says where they are. The background must be
// stopped. Files the owner changed are left alone.
func (c *cli) cmdCleanup(args []string) int {
	dir, ok := c.flags("cleanup", args, nil)
	if !ok {
		return 2
	}
	if _, err := c.call(dir, control.Request{Op: control.OpPing}); !errors.Is(err, control.ErrNotRunning) {
		c.errorf("后台还在运行：先运行 agentrelay stop。\n")
		return 1
	}
	failed := false
	if db := app.DatabasePath(dir); fileExists(db) {
		conn, err := store.Open(db)
		if err != nil {
			c.errorf("打不开数据库 %s：%v\n", db, err)
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		plans, perr := idesessions.Hooks{DB: conn}.Plan(ctx)
		err = idesessions.Hooks{DB: conn}.Remove(ctx)
		cancel()
		conn.Close()
		n := 0
		for _, p := range plans {
			if p.State == idesessions.HookOurs {
				n++
			}
		}
		switch {
		case err != nil:
			c.errorf("有的文件夹里的 IDE 钩子文件没删掉：%v\n", err)
			failed = true
		case perr == nil && n > 0:
			c.printf("已删除 %d 个文件夹里的 IDE 钩子文件（.kiro/hooks/agentrelay-ide-done.json）。\n", n)
		default:
			c.printf("文件夹里没有 AgentRelay 写的 IDE 钩子文件。\n")
		}
	}
	home := c.getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	removed, err := wt.RemoveSkill(filepath.Join(home, ".kiro", "skills"))
	switch {
	case err != nil:
		c.errorf("工作站点的 skill 没删掉：%v\n", err)
		failed = true
	case removed:
		c.printf("已删除工作站点的 skill（~/.kiro/skills/%s）。\n", wt.SkillName)
	}
	if failed {
		return 1
	}
	return 0
}
