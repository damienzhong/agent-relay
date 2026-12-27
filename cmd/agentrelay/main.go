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

	"agentrelay/internal/app"
	"agentrelay/internal/executor/codex"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/guard"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/relay"
	"agentrelay/internal/secret"
)

var version = "dev"

const (
	secretService   = "agentrelay.dingtalk" // the legacy run's credentials in the secret file
	defaultCodexBin = "/opt/homebrew/bin/codex"
)

type config struct {
	Workspace string         `json:"workspace"`
	CodexBin  string         `json:"codex_bin"`
	CodexHome string         `json:"codex_home,omitempty"` // empty: the local ~/.codex login
	Owner     dingtalk.Owner `json:"dingtalk_owner"`
}

func appDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "AgentRelay")
}

func configPath() string       { return filepath.Join(appDir(), "config.json") }
func privateCodexHome() string { return filepath.Join(appDir(), "codex-home") }

// codexHome returns the CODEX_HOME to use: the user's normal ~/.codex login
// unless a private one was chosen with codex-login --private.
func codexHome(c config) string {
	if c.CodexHome != "" {
		return c.CodexHome
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}
func viewRoot() string { return filepath.Join(appDir(), "views") }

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
	case "guard":
		// Kiro's PreToolUse hook; kiro-cli takes exit code 2 as a block.
		os.Exit(guard.Main(os.Stdin, os.Stderr, os.Getenv))
	case "serve", "setup", "start", "stop", "status", "doctor", "ide-notify", "wt", "cleanup", "install-survey", "install-reset":
		if os.Args[1] == "serve" {
			// Before any goroutine or file: everything the background
			// creates is the current user's alone.
			syscall.Umask(0o077)
		}
		os.Exit(newCLI().run(os.Args[1], os.Args[2:]))
	case "version":
		fmt.Println("agentrelay", version)
	case "dingtalk-setup":
		err = setupDingTalk(os.Args[2:])
	case "dingtalk-secret":
		err = storeDingTalkSecret(os.Args[2:])
	case "codex-login":
		err = codexLogin(os.Args[2:])
	case "run":
		err = run(os.Args[2:])
	case "replay":
		err = replayCmd(os.Args[2:])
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
  agentrelay setup [--no-open]
                              打开引导页（--no-open 只打印地址）；后台没在运行时先启动它
  agentrelay start            启动后台（app 安装：先双击 AgentRelay.app 注册登录项；脚本安装：先运行 install-cli.sh）
  agentrelay stop [--now]     停止后台：有正在做的手机任务或协作任务时，先列出来、等它们做完再停（Ctrl-C 取消）；
                              --now 不等，马上停：先停接单，再结束正在做的任务
  agentrelay status           后台、线路和任务的状态
  agentrelay doctor           检查后台、数据库、登录项、应用位置和文件权限
  agentrelay serve [--foreground [--dev [--dev-addr 127.0.0.1:<端口>] [--page-addr 127.0.0.1:<端口>]]]
                              后台主程序，由 launchd 启动；--foreground 用于开发，
                              --dev 再用本机模拟渠道代替 Lark 和钉钉
                              以上命令都接受 --data-dir <目录>（或环境变量 AGENTRELAY_DATA_DIR）
  agentrelay wt …             用用户的登录态访问「工作站点」里登记的站点（写操作先问用户），见 agentrelay wt --help
  agentrelay cleanup          卸载前清理：删掉写进各文件夹的 IDE 钩子文件和工作站点的 skill（要先 stop）；
                              完整卸载用安装包里的 uninstall.sh
  agentrelay install-survey [--json] [--exclude <应用>]
                              安装前看看：这台 Mac 上已装的 AgentRelay 和现有的配置（只读，不改任何东西）
  agentrelay install-reset    全新安装用：把现有配置挪到旁边的「AgentRelay-旧配置-日期时间」（要先 stop）
  agentrelay dingtalk-setup   录入钉钉应用凭据（存进数据目录的密钥文件）和工作区目录
  agentrelay dingtalk-secret  重新录入已绑定钉钉应用的 Client Secret（存进密钥文件）
                              这两个命令和 run 也接受 --data-dir <目录>
  agentrelay codex-login [--private]
                              运行官方 codex login。默认登录本机 ~/.codex；
                              --private 改用 AgentRelay 专属的登录位置
  agentrelay run --accept-codex-subagent-risk
                              连接钉钉 Stream，把本人单聊交给 Codex 只读执行
  agentrelay replay --db <数据库副本> --in <关口.json> --out <结果.json>
                              进化的回放评测用：下一代读一份数据库副本，写回它会怎样交出这些关口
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

// secretFile is the secret file of the data directory a command names
// (--data-dir, else AGENTRELAY_DATA_DIR, else the default); define adds
// the command's own flags.
func secretFile(name string, args []string, define func(fs *flag.FlagSet)) (*secret.File, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "应用数据目录（开发和测试用；也可以设 "+app.EnvDataDir+"）")
	if define != nil {
		define(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("多余的参数：%s", strings.Join(fs.Args(), " "))
	}
	dir, err := app.DataDir(*dataDir, os.Getenv)
	if err != nil {
		return nil, err
	}
	return secret.NewFile(dir), nil
}

// storeDingTalkSecret stores a bound DingTalk app's Client Secret again
// where the background reads it (dingtalk.SecretRef in the secret file).
// The background picks it up at its next check (every 30 seconds). It is
// for a secret changed in the developer console; the setup page's
// 「重新配置应用」 does the same.
func storeDingTalkSecret(args []string) error {
	secrets, err := secretFile("dingtalk-secret", args, nil)
	if err != nil {
		return err
	}
	r := bufio.NewReader(os.Stdin)
	fmt.Println("在钉钉开发者后台：应用 →「凭证与基础信息」复制。")
	id, err := prompt(r, "Client ID：")
	if err != nil || !strings.HasPrefix(id, "ding") || strings.ContainsAny(id, " /") {
		return errors.New("Client ID 不对：一般以 ding 开头")
	}
	sec, err := promptHidden(r, "Client Secret（输入不显示）：")
	if err != nil || sec == "" {
		return errors.New("没有读到 Client Secret")
	}
	service, account, _ := dingtalk.ParseSecretRef(dingtalk.SecretRef(id))
	if err := secrets.Set(service, account, sec); err != nil {
		return fmt.Errorf("没能存进密钥文件：%w", err)
	}
	fmt.Println("已存进密钥文件。后台 30 秒内会用它重新连上钉钉。")
	return nil
}

func setupDingTalk(args []string) error {
	secrets, err := secretFile("dingtalk-setup", args, nil)
	if err != nil {
		return err
	}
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
	if err := secrets.Set(secretService, "client_id", id); err != nil {
		return err
	}
	if err := secrets.Set(secretService, "client_secret", sec); err != nil {
		return err
	}
	fmt.Println("凭据已存进密钥文件。")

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
	fmt.Println("已保存。默认使用本机 ~/.codex 的 Codex 登录。下一步：agentrelay run --accept-codex-subagent-risk")
	return nil
}

func codexLogin(args []string) error {
	c, _ := loadConfig()
	if len(args) > 0 && args[0] == "--private" {
		args = args[1:]
		c.CodexHome = privateCodexHome()
		if err := os.MkdirAll(c.CodexHome, 0o700); err != nil {
			return err
		}
		if err := saveConfig(c); err != nil {
			return err
		}
	}
	bin := c.CodexBin
	if bin == "" {
		bin = defaultCodexBin
	}
	real, ver, err := codex.Resolve(bin)
	if err != nil {
		return err
	}
	home := codexHome(c)
	fmt.Printf("Codex %s，登录位置 %s\n", ver, home)
	cmd := exec.Command(real, append([]string{"login"}, args...)...)
	cmd.Env = append(codex.Env(home), "TERM="+os.Getenv("TERM"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("codex login 未完成：%w", err)
	}
	return codexStatus(real, home)
}

func codexStatus(real, home string) error {
	cmd := exec.Command(real, "login", "status")
	cmd.Env = codex.Env(home)
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("%s 下的 Codex 未登录（%s）。运行 agentrelay codex-login", home, msg)
	}
	fmt.Printf("Codex 登录（%s）：%s\n", home, msg)
	return nil
}

func run(args []string) error {
	var accept *bool
	secrets, err := secretFile("run", args, func(fs *flag.FlagSet) {
		accept = fs.Bool("accept-codex-subagent-risk", false, "")
	})
	if err != nil {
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
	id, err1 := secrets.Get(secretService, "client_id")
	sec, err2 := secrets.Get(secretService, "client_secret")
	if err1 != nil || err2 != nil {
		return errors.New("密钥文件里没有钉钉凭据，先运行 agentrelay dingtalk-setup")
	}
	real, ver, err := codex.Resolve(c.CodexBin)
	if err != nil {
		return err
	}
	if !codexapp.Accepts(ver) {
		return fmt.Errorf("Codex %s 太旧，需要 %s 或更新的版本", ver, codexapp.MinVersion)
	}
	if err := codexStatus(real, codexHome(c)); err != nil {
		return err
	}
	if err := relay.EnsureDir(viewRoot()); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	rl := &relay.Relay{
		Exec:      &codex.Executor{Bin: c.CodexBin, CodexHome: codexHome(c)},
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
