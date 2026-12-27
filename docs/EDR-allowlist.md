# AgentRelay 放行说明（给安全团队）

AgentRelay 是一个 macOS 应用：使用者在手机的 Lark 国际版或钉钉私聊里派任务，这台 Mac 上的 AI 编码助手（Kiro CLI 或 OpenAI Codex）在使用者选的工作区里改文件、运行命令，结果发回手机。它以当前登录用户的身份运行，不需要管理员权限，不安装内核扩展、系统扩展或特权助手。曾有一个早期原型被 SentinelOne 隔离，所以这份说明列出它的签名、路径、进程、网络和文件行为，供配置放行规则。

本文按 AgentRelay 首版的设计和代码整理。标「待实测」的项目还没有在装有 EDR 的机器上核实，核实结果记在仓库的 `.kiro/specs/agentrelay-personal/verification/release-v4.md`。

## 1. 签名主体和 Team ID

| 项目 | 值 |
| --- | --- |
| 签名主体 | `Developer ID Application: <签名主体>（发版时填写）` |
| Team ID | `<Team ID>（发版时填写）` |
| 应用的 bundle ID | `com.agentrelay.AgentRelay` |
| 包内可执行文件和签名标识 | `Contents/MacOS/AgentRelayApp`：GUI 进程，标识 `com.agentrelay.AgentRelay`；`Contents/MacOS/agentrelay`：后台和命令行，标识 `com.agentrelay.agentrelay` |
| 签名方式 | Developer ID 签名，hardened runtime，带安全时间戳，经 Apple 公证，票据装订在应用里 |

核对方法（在装好的应用上运行）：

```
codesign --verify --deep --strict --verbose=2 /Applications/AgentRelay.app
codesign -dvv /Applications/AgentRelay.app                      # 看 Authority 和 TeamIdentifier
codesign -dvv /Applications/AgentRelay.app/Contents/MacOS/agentrelay
xcrun stapler validate /Applications/AgentRelay.app
```

建议按签名主体（Team ID）加上面两个签名标识放行，不要按文件哈希：每个版本的哈希都不同。

文件名带 `-dev` 的开发联调包（`AgentRelay-macOS-arm64-dev.zip`）只有 ad-hoc 签名，没有 Team ID，也没有公证，不要按这份说明放行，只在开发和测试的机器上使用。

## 2. 安装路径

- 固定安装路径：`/Applications/AgentRelay.app`。使用者没有管理员权限时为 `~/Applications/AgentRelay.app`（`/Users/<用户>/Applications/AgentRelay.app`）。安装和升级都不需要管理员权限：压缩包里的 `install.sh` 以当前用户身份运行，只做这些事：`ditto` 复制应用、`xattr -dr com.apple.quarantine` 去掉这份应用的隔离标记、用新应用的 `agentrelay install-survey` 只读地查已装的版本和现有配置、用旧应用的 `agentrelay stop` 停后台、使用者选「全新安装」时用旧应用的 `agentrelay cleanup` 和新应用的 `agentrelay install-reset` 把数据目录改名为 `~/Library/Application Support/AgentRelay-旧配置-<日期时间>`（不删）、`codesign --verify` 校验、`open` 打开应用。在「应用程序」以外双击新的 AgentRelay.app 时，应用自己做同样的事：问过使用者后停掉旧后台、`launchctl bootout` 卸下旧的后台服务、退出旧的窗口进程，把旧应用挪进废纸篓、把自己移到旧应用的位置（不需要管理员），再从那里打开；检查环境时只读（`launchctl print`、`launchctl print-disabled`、`profiles show -type configuration`、`xcode-select -p`），不运行 `/usr/bin/git`。
- 卸载：压缩包里的 `uninstall.sh` 也以当前用户身份运行，只做这些事：`agentrelay stop` 停后台、`agentrelay cleanup` 删掉它写进使用者文件夹的 IDE 钩子文件和 `~/.kiro/skills/work-platforms`、`launchctl bootout gui/<uid>/com.agentrelay.agent` 卸下后台服务、`osascript` 让应用退出、`pkill` 结束 AgentRelay 自己的进程和工作站点的专用 Chrome、`mv` 把应用、启动定义、数据目录和缓存挪进废纸篓、`defaults export/delete com.agentrelay.AgentRelay`；检查残留时只读（`launchctl print`、`pgrep`、`security find-generic-password -s agentrelay.lark` 只查有没有、不读内容）。
- 首次从「下载」里直接双击时，macOS 会让应用从临时的隔离位置运行（App Translocation，路径形如 `/private/var/folders/…/AppTranslocation/<随机>/d/AgentRelay.app`）。这时应用要求先移到上面的固定路径，移过去之前不配置、不接任务。
- 应用内的路径都取应用的实际位置：Kiro 钩子命令、登录项、IDE 完成推送的钩子文件都指向 `<安装路径>/Contents/MacOS/agentrelay`。

## 3. 后台服务

| 项目 | 值 |
| --- | --- |
| launchd 服务名 | `com.agentrelay.agent`（当前用户的 LaunchAgent，域 `gui/<uid>`） |
| 定义文件 | `~/Library/LaunchAgents/com.agentrelay.agent.plist`（0644）。GUI 进程按应用的实际位置写入，用 `launchctl bootstrap gui/<uid>` 加载；应用移动或覆盖安装后再打开时改写并重新加载。不用 `SMAppService` 注册（以前的版本用过，新版第一次打开时注销旧注册） |
| 运行的程序 | `<安装路径>/Contents/MacOS/agentrelay serve`（定义文件里写的是绝对路径） |
| 重启策略 | 开机登录后启动；`KeepAlive` 只在出错退出时重启；`ExitTimeOut` 60 秒，后台自己的停止期限 30 秒 |
| 运行身份 | 当前登录用户；整台机器上这个用户只有一个实例 |

加载后，「系统设置 → 通用 → 登录项」的「允许在后台」里出现 AgentRelay（定义文件的 `AssociatedBundleIdentifiers` 为 `com.agentrelay.AgentRelay`）。

## 4. 会启动的子进程

后台 `agentrelay serve` 启动的进程：

| 进程 | 什么时候 |
| --- | --- |
| `kiro-cli`（`chat --no-interactive --output-format stream-json`、`whoami`、`login`、`chat --list-models`、`--version`） | 选用 Kiro 的线路：每一轮任务、检查登录、伪终端里运行官方登录、读模型列表、读版本；对话停下后提取长期要求（「从对话里自动记」，不给工具，可以关） |
| `codex`（`app-server --listen stdio://`、`login`、`login status`、`--version`；单独安装的，或 ChatGPT 自带的 `/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex`） | 选用 Codex 的线路：每一轮任务、登录、检查登录、读版本、读模型列表（`model/list`，不发消息）、对话停下后提取长期要求（「从对话里自动记」，只读沙箱，可以关）。只用 `app-server`，不用 `codex exec` |
| 执行器运行的项目命令 | AI 在工作区里运行的构建、测试、lint、模拟器等命令（`go`、`npm`、`make`、`python`、`xcrun` 等，取决于项目）。它们是 `kiro-cli` 或 `codex` 的子孙进程。Codex 的在 macOS seatbelt 沙箱里运行（经 `/usr/bin/sandbox-exec`）；Kiro 的默认不在沙箱里（使用者选的「和 IDE 一样」，见第 6 节），选了严格模式时在 Kiro 自带的本地命令沙箱里（报告 `backend: seatbelt`） |
| `/bin/sh -c '<安装路径>/Contents/MacOS/agentrelay guard'` | Kiro 每次执行工具前的钩子（由 `kiro-cli` 启动），以及每轮开始前 AgentRelay 用合成输入做的钩子自检 |
| 系统的 `git`（`/usr/bin/git`，或使用者 `PATH` 里的其他 git） | 建立任务的 worktree、统计改动、自动提交到任务分支、代为推送。不随包附带 git。只有 `/usr/bin/xcode-select -p` 确认装了命令行开发者工具后才运行 `/usr/bin/git`，不会触发安装弹窗 |
| `gh`（使用者 `PATH` 里的） | 使用者同意后代为开 PR：`gh auth status`、`gh pr create`，工作目录为 `/` |
| 使用者的登录 shell：`$SHELL -lc 'printf … "$PATH" "$LANG"'` | 第一次检测执行器之前、每次添加工作文件夹时运行，记录使用者的 `PATH` 和 `LANG`，给执行器和项目命令用（会执行使用者的 shell 配置文件） |
| `/usr/bin/xcode-select -p` | 判断 git 是否可用 |
| `/usr/sbin/scutil --proxy` | 每次启动执行器、引导页调用执行器、体检检查模型服务之前，只读 macOS 的系统代理设置，把 HTTP/HTTPS 代理的地址和端口作为 `HTTPS_PROXY`、`HTTP_PROXY`、`NO_PROXY` 交给执行器；体检经同一个代理做 TCP 和 TLS 握手。不读代理密码 |
| `/usr/bin/pmset -g batt` | 体检和控制台概览读电源状态（只读） |
| `/usr/bin/caffeinate -i -s -w <后台的 pid>` | 有任务在做时让电脑不因闲置睡眠（插电时也不系统睡眠），任务做完就结束它；后台退出时它自己跟着退出 |
| `/bin/ps` | 读取受管进程的启动时间 |
| `/bin/launchctl` | 命令行的 `start`、`setup`、`doctor` 查询后台服务是否加载；`start` 在定义文件已写好但没加载时 `bootstrap`，已加载时 `kickstart` |
| `/usr/bin/open` | 用默认浏览器打开本机引导页；`open -a <安装路径> --args --gui-requests` 拉起 GUI 进程 |

GUI 进程 `AgentRelayApp` 启动的进程：

| 进程 | 什么时候 |
| --- | --- |
| `/bin/launchctl print`、`print-disabled`、`bootstrap gui/<uid> ~/Library/LaunchAgents/com.agentrelay.agent.plist`、`bootout gui/<uid>/com.agentrelay.agent`、`kickstart [-k] gui/<uid>/com.agentrelay.agent` | 每次打开应用时确认后台在运行：没加载就加载；定义文件或程序路径和当前应用不一致时先卸下再加载；已加载但没在运行时启动，不应答时重启。移动应用前卸下 |
| `/bin/sh -c '…; /usr/bin/xattr -d -r com.apple.quarantine <新位置>; /usr/bin/open <新位置>'` | 移动之后：等旧进程退出，**去掉新位置应用自身的 `com.apple.quarantine` 属性**，再从新位置打开。目的是避免移动后的副本再次被 App Translocation 隔离运行（做法同 LetsMove）。只作用于 AgentRelay.app 自己 |

除此之外，这个版本的 `agentrelay` 还带着上一版的命令行子命令 `dingtalk-setup`、`codex-login`、`run`（只读的钉钉 → `codex exec` 链路）。它们只在有人手动在终端里运行时生效，不由应用、登录项或引导页调用，计划在钉钉新链路真机验收后删除。

## 5. 网络连接

全部是出站连接，加上一个只在本机回环地址上的引导服务。AgentRelay 不开放任何对外监听的端口，聊天工具用出站长连接收消息，不需要公网回调地址。

后台 `agentrelay serve` 自己连接的：

| 目标 | 用途 |
| --- | --- |
| `open.larksuite.com` | Lark 国际版：API、长连接的 endpoint（长连接的地址由它下发）、收发消息和文件 |
| `accounts.larksuite.com` | Lark 扫码新建机器人。真机扫码验证后若改用 SDK 的默认流程，还会访问 `accounts.feishu.cn`（待实测） |
| `api.dingtalk.com` | 钉钉：access token、卡片、文本消息、文件下载码、Stream 网关 |
| `oapi.dingtalk.com` | 钉钉：媒体上传 |
| 钉钉 Stream 网关下发的 websocket 地址 | 钉钉长连接，文档示例为 `wss-open-connection.dingtalk.com` |
| 钉钉给出的文件临时下载地址 | 下载使用者发来的附件；主机由平台给出，不固定 |
| 使用者 git 仓库配置的远端（例如 `github.com`） | 使用者同意后代为推送任务分支；用使用者自己的 git 凭据 |
| `github.com` 或使用者填的其他 https git 地址 | 使用者在控制台「技能」里点「查看」「添加」「更新」时，用系统的 `git` 下载 skill 和插件；不运行仓库里的钩子和子模块 |
| `github.com`（经 `gh`） | 使用者同意后代为开 PR |
| 一键安装的下载地址 | 见第 8 节；这个版本不提供一键安装 |

执行器自己的连接（`kiro-cli`、`codex` 进程，AgentRelay 不转发也不代理）：

- **Kiro CLI**：Kiro 的服务和登录。官方清单见 [Kiro：Firewalls, proxies, and data perimeters](https://kiro.dev/docs/privacy-and-security/firewalls/)，主要有 `app.kiro.dev`、`prod.us-east-1.auth.desktop.kiro.dev`、`runtime.us-east-1.kiro.dev`、`management.us-east-1.kiro.dev`、`telemetry.us-east-1.kiro.dev`、`q.us-east-1.amazonaws.com`（以及对应的 `eu-central-1` 地址）；允许通配时为 `*.kiro.dev`、`*.app.kiro.dev`、`*.amazonaws.com`。用公司账号（IAM Identity Center）登录时还有 `<目录>.awsapps.com`、`oidc.<区域>.amazonaws.com` 等。
- **OpenAI Codex**：用 ChatGPT 账号登录时连 `chatgpt.com`（模型请求）和 `auth.openai.com`（登录和刷新），用 API key 时连 `api.openai.com`。参考 [OpenAI 的网络说明](https://help.openai.com/articles/9247338-network-recommendations-for-chatgpt-errors-on-web-and-apps)；本机没有抓包核实。
- 两个执行器的登录都在使用者的默认浏览器里完成，走浏览器自己的网络连接。
- AI 运行的项目命令允许联网（例如下载依赖、访问测试服务），目标取决于项目，无法事先列全。

本机的连接：

- 引导服务只监听 `127.0.0.1`，端口由系统随机分配（`127.0.0.1:0`），见第 7 节。
- 两个 Unix socket，在应用数据目录里，权限 0600：`control.sock`（GUI 进程和命令行用）、`guard.sock`（只接受 Kiro 钩子 `agentrelay guard` 的判定请求）。后台用 `LOCAL_PEERPID` 取对端进程，经 `proc_pidpath`、`sandbox_check` 核对对端的可执行文件和是否在沙箱里，拒绝 AI 的进程树。

## 6. 本机读写位置

读取：

| 位置 | 用途 |
| --- | --- |
| 使用者选的工作文件夹 | 建立任务副本；普通文件夹在放回前比较文件 |
| `~/.kiro/steering`、`~/.kiro/skills` | Kiro 每轮开工前只读复制到 AgentRelay 专用的 Kiro 配置里 |
| `~/.agents/skills`、`~/.claude/skills`、`~/.kiro/skills`、`~/.codex/skills`，以及工作文件夹里的 `.claude/skills`、`.kiro/skills`、`.agents/skills` | 控制台「技能与记忆 → 技能」列出 skill；开着的在运行时交给对应的 AI 助手读 |
| `~/.kiro/sessions` | `/list`、`/use`：列出和复制 Kiro IDE 的会话（原会话不改） |
| `~/.codex` 的会话记录 | `/list`、`/use`：列出和复制 Codex 的会话；Codex 本身也用 `~/.codex` 的登录和配置 |
| `~/.gitconfig` 和 XDG 位置的 git 配置 | 自动提交时取作者姓名和邮箱 |
| `~/.aws/sso/cache/kiro-auth-token.json`、`~/Library/Application Support/kiro-cli/data.sqlite3` | 只在使用者开启「复用 Kiro IDE 登录」时：把 IDE 的登录同步给 kiro-cli，不输出令牌 |
| 登录钥匙串里以前版本留下的 AgentRelay 条目 | 服务名 `agentrelay.lark`、`agentrelay.dingtalk`：后台启动时读一次，读到的搬进密钥文件；经 Security.framework 读取，不调用 `/usr/bin/security`，从不弹授权框，不读其他条目 |

写入：

| 位置 | 内容 |
| --- | --- |
| 应用数据目录 `~/Library/Application Support/AgentRelay`（权限 0700） | 数据库 `agentrelay.db`（含审计记录）、Lark 和钉钉的应用密钥 `secrets.json`（0600）、日志 `logs/serve.log`、两个 socket、Kiro 专用配置 `kiro-home/`、git 任务的 worktree `worktrees/<编号>` 和对象目录 `objects/<编号>`、普通文件夹任务的副本 `copies/<编号>/`、放回备份 `putbacks/`、附件收件目录 `inbox/<编号>/`、执行器的构建和依赖缓存 `cache/`、接手 IDE 会话的临时目录 `ide-import/`、自动记忆提取时用的空文件夹 `memory-ask/`、一键安装的执行器 `tools/`、kiro-cli 登录库的备份 `kiro-auth-backups/` |
| `~/AgentRelay/plugins/<名字>` | 使用者在控制台「技能」里添加的 skill 和插件，移除时删掉 |
| git 工作区的 `.git` | `.git/worktrees/<编号>` 的 worktree 记录、`refs/heads/ar/` 下的任务分支；任务的提交对象在推送和清理副本前并入 `.git/objects`；不改使用者的工作目录、当前分支和未提交的改动 |
| 普通文件夹工作区 | 只在使用者点「放回」时由 AgentRelay 写回改过的文件（写之前备份到 `putbacks/`），7 天内可撤回 |
| `<工作文件夹>/.kiro/hooks/agentrelay-ide-done.json`，git 仓库另加 `.git/info/exclude` 的一行 | 只在使用者开启「电脑上 Kiro IDE 做完时推到手机」时，写入前在控制台「通知」里列出并确认；关闭时删除 |
| `~/Library/Application Support/kiro-cli/data.sqlite3` | 只在开启「复用 Kiro IDE 登录」时，写入前先备份 |
| `~/.kiro/sessions`、`~/.kiro/session-leases`、`~/.kiro/session-index`、`~/.kiro/session-relationships` | 只在 Kiro 的「和 IDE 一样」和完全权限下：手机任务的会话记录写在这里，和 Kiro IDE 共用（应用数据目录的 `kiro-home-ide/` 里这四个目录是指向它们的符号链接，`settings/mcp.json` 指向 `~/.kiro/settings/mcp.json`）。接着一个 IDE 开着的会话时，按 Kiro 的锁文件约定删掉 IDE 的租约文件 `<会话>.lease`，做完把 `session.json` 里的模型改回原来的 |
| `$TMPDIR/agentrelay-skills-<随机>/` | Claude Code、Codex 每次运行一个：里面是指向开着的 skill 的符号链接，运行结束就删，不碰 skill 本身 |
| `~/.agents/skills`、`~/.claude/skills`、`~/.kiro/skills`、`~/.codex/skills` 里的 `SKILL.md` | 只在使用者于「技能与记忆 → 技能」里打开、修改并点「保存」时，写之前备份到 `config-backup/` |
| `~/Library/LaunchAgents/com.agentrelay.agent.plist` | 后台服务的定义文件（第 3 节），只由 GUI 进程写；卸载时删除 |
| 登录钥匙串 | 只删除：以前版本存的应用密钥搬进 `secrets.json` 之后删掉原条目 |
| AgentRelay.app 自身的扩展属性 | 移动应用后去掉 `com.apple.quarantine`（第 4 节） |

执行器自己还会写它们的位置（`kiro-cli login` 的登录库、`~/.codex` 的会话和登录），这是官方 CLI 的行为。

**Kiro 的三档权限（控制台「权限」）。**

- **和 IDE 一样（默认）。** `kiro-cli` 用应用数据目录的 `kiro-home-ide/` 当 `KIRO_HOME`（会话记录和 MCP 配置指向使用者的 `~/.kiro`，见上表），AgentRelay 给它写的 `settings/sandbox.json` 是 `{"enabled": false}`，任务的 agent 配置不带路径规则：`kiro-cli` 和 AI 运行的命令不在沙箱里，和使用者在电脑上用 Kiro IDE 一样，能读写使用者能访问的位置。钩子 `agentrelay guard` 逐个判定每个动作：推送和合并、部署和连服务器、上传和写数据库、删除工作区以外的文件或分支、删除工作区本身或包含它的上级文件夹、丢掉别的仓库里没提交的改动、读写凭据位置（`~/.ssh`、`~/.aws`、钥匙串等）、`sudo`、改 AgentRelay 自己或在任务里再开执行器，先在手机上问使用者，同意后才执行；其余直接执行。判定看命令文本，AI 写进脚本再运行的操作不经过它。
- **严格模式。** `sandbox.json` 开启沙箱，agent 配置带路径规则：AI 只能写工作区、git 提交需要的那部分 `.git`、临时目录和 `cache/`；读不到 `~/.ssh`、`~/.aws`、钥匙串、执行器的认证文件和 AgentRelay 自己的数据；工作区里的 Kiro 钩子和 MCP 配置要使用者先放行。
- **完全权限。** 和「和 IDE 一样」相同地关掉沙箱，而且所有动作直接执行，推送由 AI 自己用使用者的 git 凭据执行。

三档里钩子 `agentrelay guard` 都照旧，每个动作都写进审计记录（完全权限下 `decision` 为 `full_access`）。Codex 不受影响，始终在它的沙箱里。需要的话，可以要求使用者把 Kiro 设成严格模式。

## 7. 本机引导服务

- 监听 `127.0.0.1` 上系统分配的随机端口，只接受本机连接。
- GUI 进程或 `agentrelay setup` 经 `control.sock` 申请一次性票据，用默认浏览器打开 `http://127.0.0.1:<端口>/setup#<票据>`。票据 2 分钟内有效，换成带 `HttpOnly`、`SameSite=Strict` 的会话 cookie。
- 校验 `Host` 和 `Origin`，写操作要求同源和防跨站凭据，不开放跨域访问。应用密钥只经 POST 交给后台，接口只返回末 4 位。
- 开发用的 `agentrelay serve --foreground --dev` 另开一个本机模拟渠道，同样只在 `127.0.0.1`；它不随 launchd 启动，正式使用时不存在。

## 8. 一键安装会访问的下载地址

这个版本不提供一键安装：官方安装包的 SHA-256 要在发版时从官方发布处填入，没有哈希就不下载。引导页只给出官方安装说明（Kiro：<https://kiro.dev/docs/cli/installation/>；Codex：<https://github.com/openai/codex/releases/tag/rust-v0.174.0>）。

启用后会访问：

| 执行器 | 地址 |
| --- | --- |
| Codex 0.174.0 | `https://github.com/openai/codex/releases/download/rust-v0.174.0/codex-aarch64-apple-darwin.tar.gz`（GitHub 会重定向到它的下载主机，例如 `release-assets.githubusercontent.com` 或 `objects.githubusercontent.com`），SHA-256：`<发版时填写>` |
| Kiro CLI 3.8.2 | `<官方安装包地址，发版时填写>`，SHA-256：`<发版时填写>` |

下载后核对 SHA-256，装进 `~/Library/Application Support/AgentRelay/tools/<执行器>/<版本>/`，不改 `PATH` 和 shell 配置，不需要管理员密码。

## 9. 应用会触发的系统授权

| 什么时候 | macOS 显示 | 说明 |
| --- | --- | --- |
| 第一次打开 | 「“AgentRelay”是从互联网下载的 App。你确定要打开它吗？」 | Gatekeeper 的确认，已公证的应用都会问一次 |
| 第一次打开，引导页出现之前 | 通知「已添加后台项目」 | 加载 `~/Library/LaunchAgents/com.agentrelay.agent.plist`；「登录项」里的「允许在后台」出现 AgentRelay |
| 普通用户点「帮我移过去」 | 管理员授权框 | 移到 `/Applications`；取消或没有管理员时移到 `~/Applications` |
| 选工作文件夹 | 「“AgentRelay”想访问“文稿”文件夹中的文件」等 | 文件夹在桌面、文稿、下载等受保护位置时；之后后台进程和执行器访问同一文件夹 |
| 使用者点「提醒我」 | 「“AgentRelay”想给你发送通知」 | 等审批时提醒；不点就不请求 |
| 启动引导服务 | 防火墙开着时可能问是否允许传入连接 | 待实测；只监听 `127.0.0.1`，预计不弹 |

AgentRelay 不弹钥匙串授权框，也不需要「完全磁盘访问权限」「辅助功能」「屏幕录制」或控制其他应用（自动化）的授权。

## 10. 可能被安全软件注意到的行为

这些都是设计上的正常行为，列出来方便判断告警：

- 移动应用后用 `/bin/sh` 去掉应用自身的 `com.apple.quarantine` 属性并重新打开（第 4 节）。
- 往 `~/Library/LaunchAgents` 写自己的定义文件并用 `launchctl` 加载，开机登录后自动启动（第 3 节）。只写 `com.agentrelay.agent.plist` 这一个文件，不动其他服务。
- 后台是 Go 程序（不用 cgo），经 `dlopen` 调用系统的 Security.framework（钥匙串）和 libSystem 的 `proc_pidpath`、`sandbox_check`（核对 socket 对端），并读取其他进程的路径和启动时间。
- `kiro-cli`、`codex` 下面会出现大量短命的子孙进程：AI 运行的项目命令（Kiro 的默认不在沙箱里，见第 6 节）。
- 在沙箱外由 AgentRelay 运行 `git push` 和 `gh pr create`（只在使用者同意后，只推任务分支）。
- Kiro 默认（「和 IDE 一样」）和完全权限下，`kiro-cli` 及其子进程不在沙箱里运行，会访问使用者目录下的任意位置，可能使用模拟器等系统服务；推到默认分支这类推送在使用者同意后由 AI 的进程直接执行。
- 放回时由 AgentRelay 写使用者的文件夹。

## 11. 被隔离或拦截时

请把隔离记录里的文件路径、SHA-256 和检测名称发给提供 AgentRelay 的人，并按上面的签名主体和路径放行。后台每 10 分钟检查一次执行器 CLI、git 等依赖；发现缺了，会在私聊里提醒使用者「程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。」，并暂停受影响的线路，依赖恢复后自动恢复。
