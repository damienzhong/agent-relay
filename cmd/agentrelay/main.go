// Command agentrelay is the AgentRelay CLI and background process.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/executor/codex"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/relay"
	"agentrelay/internal/secret"
)

var version = "dev"

const (
	keychainService = "agentrelay.dingtalk"
	defaultCodexBin = "/opt/homebrew/bin/codex"
)

type config struct {
	Workspace string         `json:"workspace"`
	CodexBin  string         `json:"codex_bin"`
	Owner     dingtalk.Owner `json:"dingtalk_owner"`
}

func appDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "AgentRelay")
}

func configPath() string { return filepath.Join(appDir(), "config.json") }
func codexHome() string  { return filepath.Join(appDir(), "codex-home") }
func viewRoot() string   { return filepath.Join(appDir(), "views") }

func loadConfig() (config, error) {
	var c config
	b, err := os.ReadFile(configPath())
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

func saveConfig(c config) error {
	if err := os.MkdirAll(appDir(), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := configPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, configPath())
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "version":
		fmt.Println("agentrelay", version)
	case "dingtalk-setup":
		err = setupDingTalk()
	case "codex-login":
		err = codexLogin(os.Args[2:])
	case "run":
		err = run(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法：
  agentrelay dingtalk-setup   录入钉钉应用凭据（存钥匙串）和工作区目录
  agentrelay codex-login      为 AgentRelay 专属的 CODEX_HOME 运行官方 codex login
  agentrelay run --accept-codex-subagent-risk
                              连接钉钉 Stream，把本人单聊交给 Codex 只读执行
  agentrelay version`)
	os.Exit(2)
}

func prompt(r *bufio.Reader, label string) (string, error) {
	fmt.Print(label)
	s, err := r.ReadString('\n')
	return strings.TrimSpace(s), err
}

// promptHidden reads a line with terminal echo off.
func promptHidden(r *bufio.Reader, label string) (string, error) {
	fmt.Print(label)
	echo := func(on bool) {
		arg := "-echo"
		if on {
			arg = "echo"
		}
		c := exec.Command("/bin/stty", arg)
		c.Stdin = os.Stdin
		_ = c.Run()
	}
	echo(false)
	defer func() { echo(true); fmt.Println() }()
	s, err := r.ReadString('\n')
	return strings.TrimSpace(s), err
}

func setupDingTalk() error {
	r := bufio.NewReader(os.Stdin)
	fmt.Println("钉钉企业内部应用：在开放平台「凭证与基础信息」中查看 Client ID 和 Client Secret。")
	id, err := prompt(r, "Client ID：")
	if err != nil || id == "" {
		return errors.New("没有读到 Client ID")
	}
	sec, err := promptHidden(r, "Client Secret（输入不显示）：")
	if err != nil || sec == "" {
		return errors.New("没有读到 Client Secret")
	}
	if err := secret.Set(keychainService, "client_id", id); err != nil {
		return err
	}
	if err := secret.Set(keychainService, "client_secret", sec); err != nil {
		return err
	}
	fmt.Println("凭据已存入钥匙串。")

	c, _ := loadConfig()
	fmt.Println("选择 Codex 可以读取的项目目录（可以把 Finder 里的文件夹拖进来）。")
	ws, err := prompt(r, "工作区目录：")
	if err != nil || ws == "" {
		return errors.New("没有读到工作区目录")
	}
	ws = strings.Trim(strings.ReplaceAll(ws, `\ `, " "), `'"`)
	real, err := filepath.EvalSymlinks(ws)
	if err != nil {
		return fmt.Errorf("无法解析目录：%w", err)
	}
	real, _ = filepath.Abs(real)
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s 不是可读目录", real)
	}
	ans, _ := prompt(r, fmt.Sprintf("确认授权 %s？[y/N]：", real))
	if !strings.EqualFold(ans, "y") {
		return errors.New("未确认工作区")
	}
	c.Workspace = real
	if c.CodexBin == "" {
		c.CodexBin = defaultCodexBin
	}
	if err := saveConfig(c); err != nil {
		return err
	}
	fmt.Println("已保存。下一步：agentrelay codex-login（只需一次），然后 agentrelay run --accept-codex-subagent-risk")
	return nil
}

func codexLogin(args []string) error {
	c, _ := loadConfig()
	bin := c.CodexBin
	if bin == "" {
		bin = defaultCodexBin
	}
	real, ver, err := codex.Resolve(bin)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(codexHome(), 0o700); err != nil {
		return err
	}
	fmt.Printf("Codex %s，登录位置 %s（与你平时的 ~/.codex 分开）\n", ver, codexHome())
	cmd := exec.Command(real, append([]string{"login"}, args...)...)
	cmd.Env = append(codex.Env(codexHome()), "TERM="+os.Getenv("TERM"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("codex login 未完成：%w", err)
	}
	return codexStatus(real)
}

func codexStatus(real string) error {
	cmd := exec.Command(real, "login", "status")
	cmd.Env = codex.Env(codexHome())
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("Codex 未登录（%s）。先运行 agentrelay codex-login", msg)
	}
	fmt.Println("Codex 登录状态：", msg)
	return nil
}

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	accept := fs.Bool("accept-codex-subagent-risk", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*accept {
		return errors.New(`Codex 子 agent 的沙箱边界尚未证明（见 verification/task-1.md），规格要求默认禁用。
确认接受这一风险后，加 --accept-codex-subagent-risk 运行`)
	}
	c, err := loadConfig()
	if err != nil || c.Workspace == "" {
		return errors.New("还没有配置，先运行 agentrelay dingtalk-setup")
	}
	id, err1 := secret.Get(keychainService, "client_id")
	sec, err2 := secret.Get(keychainService, "client_secret")
	if err1 != nil || err2 != nil {
		return errors.New("钥匙串里没有钉钉凭据，先运行 agentrelay dingtalk-setup")
	}
	real, ver, err := codex.Resolve(c.CodexBin)
	if err != nil {
		return err
	}
	if !codex.VerifiedVersions[ver] {
		return fmt.Errorf("Codex %s 未通过只读验证，当前只支持 0.174.0", ver)
	}
	if err := codexStatus(real); err != nil {
		return err
	}
	if err := relay.EnsureDir(viewRoot()); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	rl := &relay.Relay{
		Exec:      &codex.Executor{Bin: c.CodexBin, CodexHome: codexHome()},
		Workspace: c.Workspace,
		ViewRoot:  viewRoot(),
		Owner:     c.Owner,
		Log:       logger,
		SaveOwner: func(o dingtalk.Owner) error {
			c.Owner = o
			return saveConfig(c)
		},
	}
	if !c.Owner.Bound() {
		ch, err := dingtalk.NewChallenge(10 * time.Minute)
		if err != nil {
			return err
		}
		rl.Challenge = ch
		fmt.Printf("\n尚未绑定本人。请在 10 分钟内，用手机在钉钉里单聊这个机器人，发送：\n\n    绑定 %s\n\n", ch.Code)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	closeStream, err := dingtalk.Start(ctx, id, sec, rl.Handle)
	if err != nil {
		return err
	}
	defer closeStream()
	logger.Printf("已连接钉钉 Stream。工作区 %s，Codex %s", c.Workspace, ver)
	rl.Run(ctx)
	logger.Printf("已停止")
	return nil
}
