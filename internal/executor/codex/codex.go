// Package codex runs OpenAI Codex CLI as a restricted read-only executor.
//
// Each task starts one `codex exec --json` in an AgentRelay-controlled view
// directory. Commands run inside Codex's macOS sandbox with a custom
// permissions profile that can read only the view, the Codex install and the
// minimal system paths, cannot write, and has no network. The task text goes
// in on stdin.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
)

// VerifiedVersions lists Codex versions whose sandbox boundary was tested.
var VerifiedVersions = map[string]bool{"0.174.0": true}

// Executor runs Codex. Bin may be a symlink; it is resolved before use.
type Executor struct {
	Bin       string
	CodexHome string
	Timeout   time.Duration // per task; 0 means 10 minutes
}

func (e *Executor) ID() executor.ID { return "codex" }

// Resolve returns the real binary path and its version.
func Resolve(bin string) (path, version string, err error) {
	path, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return "", "", fmt.Errorf("codex: resolve %s: %w", bin, err)
	}
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return "", "", fmt.Errorf("codex: %s --version: %w", path, err)
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return "", "", fmt.Errorf("codex: unexpected version output %q", strings.TrimSpace(string(out)))
	}
	return path, f[len(f)-1], nil
}

// Args returns the fixed codex arguments for one run in view.
func Args(realBin, view string) []string {
	install := filepath.Dir(filepath.Dir(realBin))
	fsProfile := fmt.Sprintf(`{":minimal"="read",%s="read",%s="read","/private/tmp"="deny","/private/var/folders"="deny"}`,
		strconv.Quote(install), strconv.Quote(view))
	args := []string{"exec", "--json", "--ignore-user-config", "--ignore-rules", "--ephemeral", "--skip-git-repo-check",
		"--cd", view,
		"-c", `approval_policy="never"`,
		"-c", `web_search="disabled"`,
		"-c", `default_permissions="agentrelay"`,
		"-c", "permissions.agentrelay.filesystem=" + fsProfile,
		"-c", "permissions.agentrelay.network.enabled=false",
		"-c", "allow_login_shell=false",
		"-c", "skills.bundled.enabled=false",
	}
	for _, f := range []string{"hooks", "plugins", "apps", "multi_agent", "multi_agent_v2", "browser_use", "computer_use",
		"image_generation", "memories", "goals", "in_app_browser", "view_image", "tool_suggest", "skill_mcp_dependency_install", "shell_snapshot"} {
		args = append(args, "-c", "features."+f+"=false")
	}
	return append(args, "-")
}

// Env returns the minimal environment for codex.
func Env(codexHome string) []string {
	return []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"HOME=" + os.Getenv("HOME"),
		"USER=" + os.Getenv("USER"),
		"TMPDIR=" + os.TempDir(),
		"LANG=en_US.UTF-8",
		"CODEX_HOME=" + codexHome,
	}
}

const preamble = "你是只读代码阅读助手。当前目录是用户项目的只读快照。只能阅读和分析，不要尝试修改文件、联网或访问当前目录以外的位置。用中文简洁回答。\n\n用户任务：\n"

func (e *Executor) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	bin, version, err := Resolve(e.Bin)
	if err != nil {
		return executor.Result{}, err
	}
	if !VerifiedVersions[version] {
		return executor.Result{}, fmt.Errorf("codex: version %s has not passed the read-only check", version)
	}
	timeout := e.Timeout
	if timeout == 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.Command(bin, Args(bin, req.Worktree)...)
	cmd.Dir = req.Worktree
	cmd.Env = Env(e.CodexHome)
	cmd.Stdin = strings.NewReader(preamble + req.Prompt)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Stdout is an *os.File so Wait returns when codex exits, even if a
	// detached tool command still holds the pipe. Stderr is discarded.
	pr, pw, err := os.Pipe()
	if err != nil {
		return executor.Result{}, err
	}
	defer pr.Close()
	cmd.Stdout = pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		return executor.Result{}, fmt.Errorf("codex: start: %w", err)
	}
	pw.Close()
	tracker := proc.Track(cmd.Process.Pid)

	parsed := make(chan state, 1)
	go func() { parsed <- parse(pr, cb.OnStep) }()

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-exited:
	case <-runCtx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		select {
		case waitErr = <-exited:
		case <-time.After(15 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			waitErr = <-exited
		}
	}
	tracker.Stop()
	tracker.Reap()
	var st state
	select {
	case st = <-parsed:
	case <-time.After(5 * time.Second):
		pr.Close()
		st = <-parsed
	}

	switch {
	case ctx.Err() != nil:
		return executor.Result{Outcome: executor.Cancelled, Conclusion: st.last}, nil
	case runCtx.Err() != nil:
		return executor.Result{Outcome: executor.Failed, Conclusion: "执行超时"}, nil
	case st.completed && waitErr == nil:
		return executor.Result{Outcome: executor.Succeeded, Conclusion: st.last}, nil
	case st.failure != "":
		return executor.Result{Outcome: executor.Failed, Conclusion: st.failure}, nil
	default:
		msg := "Codex 异常退出"
		if waitErr != nil {
			msg += "：" + waitErr.Error()
		}
		return executor.Result{Outcome: executor.Failed, Conclusion: msg}, nil
	}
}

type state struct {
	last      string
	completed bool
	failure   string
}

// parse reads Codex JSONL. Lines longer than maxLine or not JSON are skipped.
func parse(r io.Reader, step func(executor.Step)) state {
	var st state
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := readLine(br, 4<<20)
		if err != nil {
			break
		}
		if line == nil {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "item.started":
			if ev.Item.Type == "command_execution" {
				step(executor.Step{Text: "正在读取代码"})
			}
		case "item.completed":
			if ev.Item.Type == "agent_message" && ev.Item.Text != "" {
				st.last = ev.Item.Text
			}
		case "turn.completed":
			st.completed = true
		case "turn.failed":
			st.failure = "Codex 执行失败"
			if strings.Contains(ev.Error.Message, "401") {
				st.failure = "Codex 未登录或登录已过期"
			}
		}
	}
	return st
}

// readLine returns the next line, or nil if it exceeded max bytes.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > max {
				tooLong, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && (len(buf) == 0 || err != io.EOF) {
			return nil, err
		}
		if tooLong {
			return nil, nil
		}
		return bytes.TrimRight(buf, "\r\n"), nil
	}
}
