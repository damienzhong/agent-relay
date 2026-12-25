package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agentrelay/internal/app"
	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

// replayCmd is `agentrelay replay --db <copy> --in <gates> --out <views>`
// (自我进化 回放评测): the generation being evaluated shows the gates
// as it would hand them over, reading a copy of the database the
// generation in use made. It writes nothing but out (and migrates the
// copy); never the database in use.
func replayCmd(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	dbPath := fs.String("db", "", "数据库的副本")
	in := fs.String("in", "", "要回放的关口（JSON）")
	out := fs.String("out", "", "写回的结果（JSON）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbPath == "" || *in == "" || *out == "" || fs.NArg() > 0 {
		return errors.New("用法：agentrelay replay --db <数据库副本> --in <关口.json> --out <结果.json>")
	}
	if err := notInUse(*dbPath); err != nil {
		return err
	}
	b, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	var req team.ReplayIn
	if err := json.Unmarshal(b, &req); err != nil {
		return fmt.Errorf("读不懂要回放的关口：%w", err)
	}
	if req.V != team.ReplayV {
		return fmt.Errorf("要回放的关口是第 %d 版格式，这一代只会第 %d 版", req.V, team.ReplayV)
	}
	db, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	res := team.ReplayOut{V: team.ReplayV, Version: version, Gates: team.ViewGates(context.Background(), db, req.Gates)}
	js, _ := json.Marshal(res)
	tmp := *out + ".tmp"
	if err := os.WriteFile(tmp, js, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, *out)
}

// notInUse refuses the database of the data directory in use (the
// default one, or AGENTRELAY_DATA_DIR's).
func notInUse(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	var dirs []string
	if d, err := app.DefaultDataDir(); err == nil {
		dirs = append(dirs, d)
	}
	if d := os.Getenv(app.EnvDataDir); d != "" {
		dirs = append(dirs, d)
	}
	for _, d := range dirs {
		use := filepath.Join(d, "agentrelay.db")
		if r, err := filepath.EvalSymlinks(use); err == nil {
			use = r
		}
		if strings.EqualFold(abs, use) {
			return errors.New("不能在正在用的数据库上回放，请给一份副本")
		}
	}
	return nil
}
