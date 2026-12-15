package setup

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agentrelay/internal/redact"
)

// WriteDiagnostics writes the console's 「导出诊断包」 (GET
// /api/console/diagnostics.zip): what a helper needs to see what is wrong
// without the Mac in front of them. No secrets (redact.Redact over all of
// it, no passwords, no account names), no message texts or titles, no
// file contents:
//
//   - 概要.txt: version, program, data directory, the lines and their
//     states, the AI assistants, the counts, the health and the last
//     health check, the setup page's steps (item codes only);
//   - 工作站点.txt: the sites (code, environment, account code, login
//     state and why) and the accounts (code, kind, whether a password is
//     kept);
//   - serve.log: the end of the background's log (at most 4000 lines).
func (s *Service) WriteDiagnostics(ctx context.Context, w io.Writer) error {
	z := zip.NewWriter(w)
	add := func(name, text string) error {
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, redact.Redact(text))
		return err
	}
	if err := add("概要.txt", s.diagSummary(ctx)); err != nil {
		return err
	}
	if err := add("工作站点.txt", s.diagWorkSites(ctx)); err != nil {
		return err
	}
	if err := add("serve.log", tailFile(filepath.Join(s.cfg.DataDir, "logs", "serve.log"), 4000)); err != nil {
		return err
	}
	return z.Close()
}

func (s *Service) diagSummary(ctx context.Context) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("AgentRelay 诊断包 · %s", s.now().Format("2006-01-02 15:04:05 -0700"))
	p("版本：%s", orNone(s.cfg.Version))
	p("程序：%s", orNone(s.cfg.Executable))
	p("数据目录：%s", s.cfg.DataDir)
	v, err := s.View(ctx)
	if err != nil {
		p("读不到引导页的状态：%v", err)
	} else {
		p("模式：%s", v.Mode)
		for _, bn := range v.Banner {
			p("提示：%s %s", bn.Code, bn.Title)
		}
		if c := v.Configured; c != nil {
			p("接活：%s", c.Intake)
			for _, l := range c.Lines {
				p("线路：%s → %s：%s %s %s", l.Channel, orNone(l.Executor), l.State, l.Reason, l.Offline)
			}
			for _, e := range c.Executors {
				ver := ""
				if e.Found != nil {
					ver = e.Found.Version
				}
				p("AI 助手：%s 版本 %s 已登录 %v 可用 %v", e.Name, orNone(ver), e.LoggedIn, e.Ready)
			}
			for _, w := range c.Workspaces {
				p("工作区：%s（%d 个文件夹）", w.Executor, len(w.Folders))
			}
		}
		for _, st := range v.Stages {
			for _, step := range st.Steps {
				line := fmt.Sprintf("步骤 %s：done=%v", step.Key, step.Done)
				if step.Skipped != "" {
					line += " skipped"
				}
				if r := step.Result; r != nil {
					var items []string
					for _, it := range r.Items {
						x := it.ID + "=" + string(it.Status)
						if it.Code != "" {
							x += "(" + it.Code + ")"
						}
						items = append(items, x)
					}
					line += " [" + strings.Join(items, " ") + "]"
				}
				p("%s", line)
			}
		}
	}
	cv, err := s.Console(ctx)
	if err != nil {
		p("读不到控制台的数据：%v", err)
		return b.String()
	}
	c := cv.Counts
	p("任务：在做 %d，排队 %d，等确认 %d，今天做完 %d", c.Running, c.Queued, c.Pending, c.DoneToday)
	for _, r := range cv.Running {
		p("在做：#%d %s %s", r.Number, r.State, r.Workspace)
	}
	for _, f := range cv.Health {
		p("健康：%s %s %s", f.Level, f.Name, f.Text)
	}
	if d := cv.Doctor; d != nil {
		for _, f := range d.Findings {
			p("体检：%s %s %s", f.Level, f.Name, f.Text)
		}
	}
	return b.String()
}

func (s *Service) diagWorkSites(ctx context.Context) string {
	if s.cfg.WT == nil {
		return "这台电脑上的后台没有工作站点。\n"
	}
	v := s.cfg.WT.View(ctx)
	var b strings.Builder
	fmt.Fprintf(&b, "打开：%v，Chrome：%v，专用 Chrome 在运行：%v，有登录窗口：%v，skill：%s\n", v.Enabled, v.Chrome, v.Running, v.Headed, v.Skill)
	for _, a := range v.Accounts {
		fmt.Fprintf(&b, "账号：%s 登录方式 %s 存了密码 %v 站点 %d 个\n", a.ID, a.Kind, a.HasPassword, a.Sites)
	}
	for _, st := range v.Sites {
		line := fmt.Sprintf("站点：%s %s 账号 %s", st.ID, st.Env, orNone(st.Account))
		if l := st.Login; l != nil {
			line += fmt.Sprintf("：%s（%s）", l.State, l.Text)
		}
		b.WriteString(line + "\n")
	}
	fmt.Fprintf(&b, "等你处理的写操作：%d 个\n", len(v.Writes))
	return b.String()
}

func orNone(s string) string {
	if s == "" {
		return "（没有）"
	}
	return s
}

// tailFile is the last n lines of path, "" when it cannot be read.
func tailFile(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return "（读不到 " + path + "）\n"
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
