# AgentRelay 个人版首版设计

## 实现边界

AgentRelay 为 Apple Silicon Mac 提供包含 `AgentRelay.app` 的 ZIP。首次配置在本机网页引导中完成。Go 进程负责配置、IM 接入、任务调度、动作判定、审计和持久化，官方编码助手 CLI 负责登录和模型执行。首期交付 **Lark 国际版私聊、钉钉企业应用机器人私聊 × Kiro CLI、OpenAI Codex** 的四种组合。同一位使用者分别确认两个平台的本人身份，两个渠道可各自选用相同或不同的执行器，共用已添加的本机工作区：可以添加多个文件夹，每个可以是 git 仓库或普通文件夹；每个私聊各记一个当前工作区。

远程工作是可写的：每个任务在自己的副本里改文件、运行命令。工作区是 git 仓库时，副本是 git worktree 加 `ar/<编号>/<简述>` 分支，结果以分支交回，由本人回到电脑合并；不是时，副本是应用数据目录里的克隆目录，另存一份基线用来计算改动，做完后本人在 IM 里点「放回」，由 AgentRelay 自己把改动写回工作区（R5.10），7 天内可以撤回。每个动作执行前由 AgentRelay 按 R6.1 分级，「先问你」的动作在 IM 里请本人确认，同意后这一轮剩下的「先问你」动作直接做。推送任务分支和开 PR 经本人同意后由 AgentRelay 在沙箱外代为执行。不同任务同时运行的数量不设上限；同一个任务的消息排队，一轮一轮执行。用户看到的引导和交互以 `setup-web-v4.html`、`interaction-v4.html` 为准，其中控制后台、git 仓库放回和按文件选择冲突的部分首版不做。

**体验基线。** 使用体验以旧桥接（kiro-bridge）为下限（见 requirements「目标和范围」的「体验目标」）。下面各节写明与旧桥接对应的做法：默认接着当前任务和 `/new`、排队、重启后自动重新入队、同意后整轮放行、完整回复和续页、附件、`/list` 和 `/use`、IDE 完成推送、多工作区和 `/ws`、`/status`、暂停接单、运行状态通知。安全上的差别一律比旧桥接严：旧桥接用用户自己的 `~/.kiro` 加 `--trust-workspace`，同意后整轮连守卫都关掉；AgentRelay 用专属 `KIRO_HOME` 和沙箱，同意后只放行「先问你」的动作，每个动作仍逐个判定并写审计。

**实现参考来源。** IM 接入采用两平台官方文档与 SDK，平台能力和限制见 `prototype.html#research`。Kiro 的调用方式和拦截方式参考旧桥接 `~/.kiro/lark-bridge` 已在实际使用的做法（`kiro-cli chat` 无交互运行加 PreToolUse 钩子），并加上 Kiro 自带的本地命令沙箱，由 AgentRelay 独立实现，不复制代码、不修改旧桥接的任何文件。Codex 以本机 `codex-cli 0.174.0` 的 `codex app-server generate-ts` 生成的协议类型为准。2026 年 12 月 1 日较早的 Lark–Kiro ACP 原型排除在实现参考、依赖和代码来源之外，直接跳过。

| 组件 | 责任 | 需求 |
| --- | --- | --- |
| macOS 启动入口和打包 | 提供 `AgentRelay.app`；启动后台，在浏览器打开引导页；代办需要 GUI 会话的操作（选文件夹、移动应用、通知、登录项） | R1、R8 |
| 网页引导 | 分阶段的步骤、每步检查、外链确认、系统授权预告、等待中的定期检查；`agentrelay setup` 只打开引导页 | R1、R2、R3、R4 |
| 当前用户的后台进程 | 长连接、任务调度、进程生命周期、确认计时和本机诊断 | R4、R5、R7 |
| `IMAdapter` | 接收并验证平台事件（消息、引用回复、卡片按钮），发送和更新卡片 | R3、R5 |
| `Router` | 把已验证的入站事件解析成新任务、接着做（含排队）、停止、确认、放回、私聊指令（`/new`、`/ws`、`/status`、`/list`、`/use`、`/pause`、`/resume`、帮助） | R5、R9、R10.1 |
| `Workspace` | 管理多个工作区；创建、恢复、统计和清理任务副本（git worktree 或克隆目录） | R2.4、R5.2、R5.11 |
| `PushProxy` | 本人同意后在沙箱外推送任务分支、开 PR | R5.13 |
| `Attachments` | 收件目录、下载收到的附件、核对并发送 AI 要发回的文件 | R5.14 |
| `IDESessions` | 列出和接手 IDE 会话、IDE 完成推送 | R9 |
| `Ops` | 接单开关、心跳、依赖检查、每日状态 | R10 |
| `PutBack` | 普通文件夹的放回、冲突检测、撤回和中途恢复 | R5.10、R7.2 |
| `Policy` | 把执行器上报的动作分级为直接做、先问你、不做 | R6.1 |
| `Approval` | 确认请求的创建、首次决定、超时和本轮放行 | R5.5、R7.1 |
| `Executor` | Kiro（`kiro-cli chat` + 钩子）和 Codex（`codex app-server`）的执行、续接、取消和进程回收 | R2、R5、R6 |
| `agentrelay guard` | Kiro PreToolUse 钩子入口，经 `guard.sock` 向后台请求判定 | R6.2 |
| 审计 | 追加写入判定和决定记录 | R6.4 |
| SQLite 和 macOS 钥匙串 | 持久化配置、任务、确认、卡片和审计，保存 IM 应用凭据 | R6.5、R7 |

`IMAdapter` 输出统一的入站事件，封装连接、身份字段、卡片发送与更新。`Executor` 输出统一的进度、结果和续接标识，动作判定统一交给 `Policy` 和 `Approval`：Codex 适配器在进程内调用，Kiro 通过 `agentrelay guard` 经 socket 调用。渠道适配器不引用具体执行器，执行器不处理 IM 或卡片，四种组合使用同一个调度、状态机和判定逻辑。

渠道连接、身份绑定和验通按渠道记录，官方登录、钩子判定或确认请求能力和沙箱按执行器配置和工作区类型记录。一个组合要接单，所选渠道和执行器的验证都须有效；任一项失效时按受影响的绑定或执行器报告原因并暂停对应线路。

## macOS 分发及启动

下载 `AgentRelay-macOS-arm64.zip` 并解压后，双击 `AgentRelay.app`。应用不在 `/Applications` 时，引导页第一步提供「帮我移过去」：应用把自己移到 `/Applications` 后从新路径重启，管理员用户直接移动（实测对 `/Applications` 有写权限），普通用户经系统授权框请求管理员授权（候选做法见 `verification/task-1-v4.md` P21，普通用户实测阻塞），没有管理员权限时移到 `~/Applications`。原因是公司电脑的 EDR 放行按签名主体和固定路径配置。应用正从 macOS 的临时隔离路径运行时（App Translocation，用 `SecTranslocateIsTranslocatedURL` 判断）必须先移过去，因为登录项、Kiro 钩子命令和 `Policy` 里的应用路径在重启后都会失效；其他情况下用户可以先不移，`doctor` 显示当前路径不是推荐位置。所有引用应用路径的地方（Kiro 钩子命令、IDE 完成推送的钩子文件、登录项）都取应用的实际位置，移动后重新生成。Go CLI 随 `.app` 分发，使用 `modernc.org/sqlite`。不随包附带 git：只有本机有可用的 git 时才按 `git` 工作区处理（见「网页引导和草稿状态」第 4 步），`plain` 工作区由 AgentRelay 自己比较文件，不需要 git。钥匙串由 AgentRelay 自己的进程经 Security.framework 读写，不经 `/usr/bin/security`：用 `github.com/ebitengine/purego` 在不用 cgo 的情况下调用 `SecItemAdd`、`SecItemCopyMatching`、`SecItemDelete`，条目默认只信任创建它的可执行文件。原因是用 `security` 命令创建的条目信任 `security` 本身，沙箱外运行的任何程序都能用 `security find-generic-password -w` 直接读出；两个执行器的沙箱拒绝读 `~/Library/Keychains`，沙箱里读不到（`verification/task-1-v4.md` P19、P20）。进程启动时调用 `SecKeychainSetUserInteractionAllowed(false)`，从不弹出钥匙串授权框；读到 `-25293` 时在引导页请用户重新粘贴凭据。AgentRelay 读不了的旧条目（开发包重新构建之前写的、旧路径用 `/usr/bin/security` 写的）它也删不掉、不改写（别的程序能改写数据，但条目仍只信任创建者），所以引导页先请用户在「钥匙串访问」里删除服务名为 `agentrelay.*` 的旧条目，再粘贴。开发包是 ad-hoc 签名，按 cdhash 识别，重新构建后就会读到 `-25293`；Developer ID 签名的发行包按签名主体识别，升级后照常读取。保留少量 Swift 或 AppKit 代码处理 Finder 启动和下面需要 GUI 会话的操作。应用的 GUI 进程不显示窗口（`LSUIElement`）。双击后，它确保后台在运行，经本机 socket 申请一次性票据，用默认浏览器打开 `http://127.0.0.1:<端口>/setup#<票据>`，不打开 Terminal。引导期间 GUI 进程常驻，替后台执行需要 GUI 会话的操作：`NSOpenPanel` 选文件夹、移动应用、请求通知权限并发通知、用 `SMAppService` 注册登录项。后台在需要时用 `open -a` 拉起它。`agentrelay setup` 只打印并打开同一个地址。测试包含带空格的应用路径、非默认应用目录和 Finder 的最小环境。 [Apple macOS 软件分发](https://developer.apple.com/documentation/xcode/packaging-mac-software-for-distribution)

后台采用当前用户的 launchd 服务，一台机器上的这个用户只运行一个实例。`start` 和 `stop` 幂等，`status` 显示后台、各线路的 IM 连接与 CLI 认证、正在运行和等待确认的任务，`doctor` 输出脱敏原因和对应恢复步骤。关闭引导页不停止后台。后台从头到尾只有 launchd 拉起的这一个实例：第一次双击时，GUI 进程先用 `SMAppService` 注册包内的 LaunchAgent，等后台报告就绪后再打开引导页（R1.2、R4.2）。注册会触发系统的「后台项目」提示，引导页按 R1.5 提前展示；用户在「系统设置 → 通用 → 登录项」里关掉时，后台无法运行，引导页说明影响并给出打开的位置。

后台开两个 Unix socket，都在应用数据目录下，权限限制为当前用户：`control.sock` 给 GUI 进程和 CLI 用（申请票据、`start`、`stop`、`status`，以及 IDE 完成推送的钩子调用的 `agentrelay ide-notify`，见「接手 IDE 会话和 IDE 完成推送」），`guard.sock` 只接受 `agentrelay guard` 的判定请求。`control.sock` 用 `LOCAL_PEERPID` 取对端进程，沿父进程链能找到受管执行器、或者在 `internal/proc` 记录的子孙进程里（包括已脱离进程组的孙进程）时拒绝，所以 AI 拿不到引导页票据，也停不了后台。Kiro IDE 不是受管执行器，它的钩子进程能连上。实测两个执行器的沙箱都不拦 Unix 套接字连接，AI 能连上这两个 socket，对端校验是唯一的防线；`guard.sock` 同样按 `LOCAL_PEERPID` 校验对端：对端可执行文件是应用实际位置的 `agentrelay`；对端不在沙箱里（用 `sandbox_check` 判断，`sandbox-exec` 会 exec 成被包住的命令，所以不能只看进程名）；对端的父进程链上能找到请求里 `AGENTRELAY_RUN` 那次运行登记的 kiro-cli 进程（PID 加进程启动时间）。任一项不满足时按拦截回复，并记一条脱敏日志。可执行文件路径和是否在沙箱里用 purego 调用 `proc_pidpath`、`sandbox_check` 取得；`ps` 的 `comm` 能被伪造，不用。`control.sock` 除了拒绝受管进程树，也拒绝在沙箱里的对端（补上没被记录到的脱离子孙进程）。launchd 服务名为 `com.agentrelay.agent`，bundle ID 为 `com.agentrelay.AgentRelay`，包内两个可执行文件为 `Contents/MacOS/AgentRelayApp`（GUI 进程）和 `Contents/MacOS/agentrelay`（后台和命令行）；LaunchAgent 设 `KeepAlive`（只在出错退出时重启）、`ExitTimeOut` 60 秒，后台的停止期限 30 秒。数据目录的路径要让 `control.sock` 不超过 103 字节，`--data-dir` 太长时后台报错退出。GUI 进程 1 小时没有请求就退出，后台需要时用 `open -a … --args --gui-requests` 拉起。IM 使用出站长连接，网页引导使用本机回环监听。`stop` 先停止接单，再取消并回收所有运行中的执行进程，等待超过截止时限时主动终止该次运行。后台停止不是本人的「停止」：这些运行按 R7.2 记为中断，下次启动时重放，卡片写「后台停止了，重启后接着做」。

**EDR 放行说明**随包提供（R8.4），内容为：签名主体和 Team ID、安装路径 `/Applications/AgentRelay.app`（没有管理员权限时为 `~/Applications/AgentRelay.app`）、launchd 服务名、会启动的子进程（`kiro-cli`、`codex`、系统的 `git`、`gh`，以及 AI 在任务副本中运行的项目命令）、出站连接目标（Lark 或钉钉的长连接与 API、执行器各自的模型服务、代为推送时 git 仓库的远端和 GitHub）、本机读取位置（`~/.kiro/steering`、`~/.kiro/skills`、`~/.kiro/sessions`、`~/.codex` 的会话记录）和本机写入位置（应用数据目录、任务副本、git 工作区的 `.git`；放回时由 AgentRelay 写工作区；开启 IDE 完成推送时写钩子文件）、本机引导服务的监听地址、一键安装会访问的下载地址，以及应用会触发的系统授权（管理员授权、文件夹访问、通知、后台项目）。

## 网页引导和草稿状态

引导页由后台的 HTTP 服务提供，页面用 `go:embed` 随包提供，访问限制见本节末尾。引导由欢迎页和 4 个阶段组成，每个阶段只做一件事（R1.4）。每一步的说明、动图和检查项以 `setup-web-v4.html` 为准：

1. **欢迎页**（R1.1、R1.5、R4.2）：确认应用位置，注册登录项并等后台就绪，见「macOS 分发及启动」。这一页不算阶段。注册登录项触发的「后台项目已添加」通知出现在引导页之前（正是注册让后台跑起来，才有引导页），所以这个预告放在下载页和压缩包里，欢迎页事后说明。「帮我移过去」时后台会停（先注销登录项），引导页断开，新位置的应用打开新的引导页；`/Applications` 已有 `AgentRelay.app` 时不覆盖，提示用户处理；普通用户用 AppleScript 的管理员授权，取消时移到 `~/Applications`。
2. **连接聊天工具**（R3，见「平台接入与验通」）。凭据输入框只经 POST 交给后台，由后台写入钥匙串，页面和接口只返回末 4 位。
3. **连接 AI 助手**（R2.1–R2.3、R2.5）。后台依次检查已保存的绝对路径、官方安装位置、`~/Library/Application Support/AgentRelay/tools/` 和记录的 `PATH`，也允许用户选择可执行文件。只有一个执行器已安装且已登录时自动选用；两个都可用时由用户选择；都不可用时提供一键安装：后台从官方来源下载固定版本（Kiro 用官方安装包，Codex 用官方 GitHub release 的独立二进制），核对签名或 SHA-256 后装进上面的 `tools/` 目录，不改 `PATH` 和 shell 配置。两个执行器都只接受已验证的版本（首期 kiro-cli 3.8.2、codex-cli 0.174.0），一键安装装的也是这些版本；AgentRelay 运行 kiro-cli 时在专属 `KIRO_HOME/settings/cli.json` 设 `app.disableAutoupdates: true`，只影响专属 `KIRO_HOME`。版本不在列表中时，该执行器显示「未验证」。登录：Kiro 使用 AgentRelay 专属的绝对路径 `KIRO_HOME` 隔离配置、agent、会话和日志；登录按 R2.2 共用 kiro-cli 的官方登录，因为 kiro-cli 3.8.2 把凭据存放在共享的 `~/Library/Application Support/kiro-cli/data.sqlite3`，`KIRO_HOME` 无法隔离（见 `verification/task-1.md`）。用户开启「复用 Kiro IDE 登录」后按下文的同步流程处理，否则后台在伪终端中运行官方 `kiro-cli login`，由它自己打开浏览器；实测它不在终端里提问，直接打开浏览器登录页，引导页只显示「已打开浏览器，登录后回来点检查」。Codex 共用本机 `~/.codex` 的官方登录，未登录时以同样方式运行官方 `codex login`。用户点「我已登录，检查一下」后，后台用 `kiro-cli whoami` 或 `codex login status` 检查登录状态；真实运行的验证放在选完工作文件夹之后，见「验通」。除用户显式开启的 Kiro IDE 登录同步外，AgentRelay 不读取、复制或转发编码助手的凭据缓存。模型默认沿用 CLI 的默认选择，Kiro 的可选项取自 `kiro-cli chat --list-models`，首期 Codex 只展示默认模型。Kiro 还可设 effort，见「Kiro 执行器」。这一步同时说明：Kiro 会用上你的 steering 和 skills，Codex 会用上你的 `AGENTS.md`；你配置的 MCP 服务器在手机任务里不可用，因为它们不在沙箱里运行（R2.7）。 [Kiro CLI 环境变量](https://kiro.dev/docs/reference/settings/#environment-variables) · [Codex 身份验证](https://developers.openai.com/codex/auth)
4. **选工作文件夹**（R2.4）。首次引导只要求添加一个，之后在「已配置」视图里可以再添加或移除。后台请 GUI 进程弹出 `NSOpenPanel`，拿到真实路径后检查当前用户可读写。是 git 仓库的工作树根目录、本机有可用的 git 时，默认记为 `git` 工作区并确定默认分支：本地存在 `main` 或 `master` 之一时直接选用，两者都在或都不在时在引导页让用户选。用户也可以选「按普通文件夹处理」，例如用 git 同步的笔记库；这个选择记在 `workspace` 上。判断 git 是否可用时不直接运行 `/usr/bin/git`，因为没装命令行开发者工具时它会弹出安装框：先用 `xcode-select -p` 检查，再找记录的 `PATH` 里的其他 git。其余情况记为 `plain` 工作区，并统计文件数和总大小，超过上限（10 万个文件或 5GB，5GB 按十进制，文件数不含目录，依据见 `verification/task-1-v4.md` P22）时请用户换一个更小的文件夹。文件夹在 iCloud 云盘同步的位置时提示可能的影响；克隆遇到只在云端、没下载到本机的文件时的行为，待实测。选择面板授予的访问属于 GUI 进程；后台进程和执行器子进程访问「文稿」等受保护位置时是否再次触发授权，待实测。所以「后台运行时也能访问」这一项由后台实际读一次工作区来判断，失败时引导到「系统设置 → 隐私与安全性 → 文件与文件夹」。同时记录用户登录 shell 中的 `PATH`（运行一次 `$SHELL -lc 'printf %s "$PATH"'`），用作执行器和项目命令的 `PATH`，因为 Finder 启动的后台拿不到 Go、Node 等工具链路径。选完后，这种工作区类型还没有做过执行器的真实运行验证时补做一次，见「验通」。`.git` 是文件（链接的 worktree、子模块）或仓库没有本地分支时，按普通文件夹处理；工作区名字比较不分大小写；统计文件数和大小时超过上限就停，避免本人选了很大的文件夹时久等。工作区的名字取目录名，重名时引导页请用户改一个。移除工作区只做标记（`removed_at`），不删副本和分支；它的任务不能再放回或接着做。
5. **试一下**（R4.1）。验通见「验通」。全部成功后显示该线路「配置完成」并开放接单，同时向本人发送欢迎语（R5.9）。

**已配置视图。** 全部完成后再次打开引导页，显示各线路的状态和这些设置：工作区列表（添加、移除、改名、按普通文件夹处理）；接单开关（见「接单开关和运行状态通知」）；Kiro 的模型和 effort；通知私聊（R9.3 和 R10 的通知发到哪个私聊，默认第一条配置完成的线路）；可选功能：IDE 完成推送（R9.3）、每日状态（R10.4）、Lark 机器人菜单（R5.12）。可选功能默认都关。

**每一步的检查。** 每个步骤在后台对应一个检查函数，返回各检查项的状态：通过、失败（带原因代码）、等待中、只记录确认。引导页的检查按钮调用它。平台没有接口可查的项返回「只记录确认」，留到验通时由真实私聊判断；失败时按原因代码指回对应的步骤，例如钉钉消息里没有 `senderStaffId` 时指回「发布」。外链在浏览器新标签页打开，后台只记录「已打开」用于显示，不作为通过条件。等待类检查（管理员审核、权限审批）由后台每 30 秒执行一次，状态变化时由 GUI 进程发 macOS 通知；通知权限在用户点「提醒我」时才由 GUI 进程请求。

**进度。** 每条线路的状态为 `draft → waiting_for_owner → verifying → active`，生效后还有 `active ⇄ paused`（见下文「线路暂停」），可以退回到需要修复的一步并显示阻塞原因。引导页显示的阶段和步骤由这些状态和每一步的检查结果推出，不单独存「第几步」；再次打开引导页时，从最早一个没通过的检查开始（R1.2）；配置全部完成后，再次打开显示各线路的运行状态和继续配置的入口。恢复时检查前一步的凭据、授权和实际连接，过期的挑战可以重新生成。已有生效配置时，新草稿独立保存，通过验证后原子切换：渠道草稿在验通后切换，执行器草稿在真实运行验证后切换。执行器草稿属于同一个绑定，复制渠道的验通状态，验证期间线路状态为 `verifying`，通过后在一个事务里删掉旧的生效行并把草稿设为生效；改模型和 effort 在原配置上改（`config_version + 1`），不另建草稿，也不重做真实运行验证。只更换执行器时，复用已验证的绑定和现有连接，不重新验通；切换完成前收到的新消息仍走生效配置。每个应用只允许一个实例参与普通接单，避免同一个机器人的多条长连接争抢事件。

**线路暂停。** 执行器登录失效、版本不在已验证列表、钩子自检或配置检查失败、依赖缺失时，受影响的线路进入 `paused`，在 `setup_profile` 上记录原因代码（R4.3）。暂停只挡新任务和接着做，回复一句说明，不发卡片；停止、确认、放回和撤回照常处理，因为它们不需要执行器。已排队的轮次保持 `queued`，不启动，线路恢复后按顺序执行。本人在引导页上把出问题的那一步重新检查通过后，线路回到 `active`；「出问题的那一步」为：`login_expired` 对应登录检查，其余原因对应重新做一次真实运行验证；原因为 `dependency_missing` 的，由依赖检查确认恢复后自动回到 `active`（见「接单开关和运行状态通知」）。暂停状态持久化，重启后保留。进入和离开暂停分别写审计 `line_paused`、`line_resumed`。

**访问限制。** HTTP 仅绑定 `127.0.0.1` 的系统分配端口。票据 2 分钟内有效；会话闲置 2 小时或满 12 小时失效；`Host` 不符返回 421；写操作另外要求 JSON 请求体，浏览器带了 `Sec-Fetch-Site` 时必须为 `same-origin`；页面读到票据后立刻清掉 fragment。GUI 进程或 `agentrelay setup` 通过当前用户的 Unix socket 申请短时一次性票据，在默认浏览器打开含 URL fragment 的入口。浏览器把票据换成短期同源会话后清除 fragment，会话标识由带 `HttpOnly` 和 `SameSite=Strict` 的 cookie 传递。票据和会话都不进日志。读取和操作都校验服务端会话，`Host` 限定为实际的回环地址和端口。写操作只接受同源请求，校验 `Origin` 和防跨站请求凭据。不开放跨域访问。凭据只经 POST 交给后台，接口只返回末 4 位。

## 平台接入与验通

### Lark 国际版

- **扫码新建。** 使用官方 Go SDK `registration.RegisterApp` 和最小模板，选用经实测的 Lark 国际版端点。SDK 会往 stdout 打印 `tenant brand:`，后台屏蔽这行输出。二维码由后台用 SDK 返回的授权地址生成，显示在引导页上；后台轮询授权结果，页面自动前进，「我已确认，检查一下」立即查询一次。权限为 `im:message.p2p_msg:readonly`、`im:message:send_as_bot` 和 `im:resource`（收发图片和文件，R5.14）；事件为 `im.message.receive_v1`，回调为 `card.action.trigger`。开启机器人菜单（R5.12）时另加事件 `application.bot.menu_v6`，菜单项的 `event_key` 为 `list`、`status`、`new`，由本人在开放平台配置；最小模板能否预置菜单，待实测。旧桥接记录菜单在版本发布几分钟后才生效。扫码后是否还要发布或等管理员审核取决于租户，引导页要处理「需要发布」「审核中」两种情况：能用接口查到应用已可用时自动跳过发布这一步；审核期间可以关闭页面，后台定期检查，通过后发通知。 [Lark Go SDK 的设备授权](https://github.com/larksuite/oapi-sdk-go#one-click-app-registration)
- **已有应用。** 按创建应用和开权限、贴凭据、保存事件订阅、发布的顺序引导。贴好 App ID 和 App Secret 后，后台验证凭据并建立长连接，引导页显示「连接在线」，再引导用户去开放平台保存事件订阅和回调，因为平台要求长连接在线才能保存。事件订阅和版本状态能否用应用凭据查到，待实测，查不到时只记录用户的确认。 [Lark 事件订阅指南](https://open.larksuite.com/document/uAjLw4CM/ukTMukTMukTM/event-subscription-guide/event-subscriptions/overview)
- **绑定。** 两条路径都用一次性验证码：引导页显示随机短码，本人从手机私聊发送。后台核对同一 App、同一租户、`chat_type=p2p`、在 10 分钟内；扫码路径下还要求发送人的 `open_id` 等于 `RegisterApp` 返回的扫码人（返回的是不是新应用下的 `open_id`，待实测）。核对通过后，引导页显示收到的时间、会话类型和发送人 `open_id` 的末 6 位（最小权限拿不到姓名），本人点「是我」确认；App、`open_id` 和私聊 ID 放在详细信息里。挑战只使用一次，并与当前草稿绑定。生效绑定包含 App、租户、`open_id` 和私聊 ID。群聊、机器人回声、其他账号及外部 App 的流量触发零次执行。
- **卡片。** 卡片 JSON 2.0，声明 `update_multi: true`。任务卡片回复在用户消息下面，确认卡片和完成提醒另发新消息，因为 PATCH 更新不推送通知。同一条消息每秒最多更新 5 次，只能更新 14 天内的消息，请求体不超过 30KB。超过 14 天的卡片更新失败时，改发一条文本回复说明结果。
- **按钮回调。** `card.action.trigger` 的 `value` 只携带对象 ID 和选项：确认卡片为 `approval_id` 和 `decision`；任务卡片的放回按钮为 `task_id`、`round_id` 和 `put_back` 或 `not_now`，只有这项任务最新一轮的卡片有效；「正在做」卡片的停止按钮为 `task_id` 和 `stop`，走 R5.7 的停止路径；冲突卡片为 `put_back_id` 和 `ai` 或 `mine`；验通卡片为 `verify_id`。处理时核对回调的 App、操作人 `open_id` 等于绑定本人、所属私聊与绑定一致，再交给 `Approval`、`PutBack` 或停止路径处理（R5.5、R5.10、R5.7）。回调响应直接返回更新后的卡片（按钮置灰，写明几点同意、不同意或已放回）。其他人点击、重复点击、过期点击都返回当前状态，不改变结果。
- **引用回复。** 长按卡片回复的消息带 `parent_id`。`Router` 用它查 `card` 表的平台消息 ID，定位到任务卡片、确认卡片或冲突卡片；完成提醒和续页按它们所属任务的卡片处理（R5.6）；IDE 完成推送的消息定位到对应的 IDE 会话（R9.3）。
- **菜单。** `application.bot.menu_v6` 事件核对 App 和操作人 `open_id` 等于绑定本人后，按 `event_key` 交给 `Router`，与对应的私聊指令相同；回复发到本人私聊。
- **附件。** 图片消息、文件消息和富文本里的图片，用消息 ID 和 `file_key` 经消息资源接口下载（需要 `im:resource`），发回时先上传图片或文件再发送；接口和大小上限按开放平台文档，实际行为待实测。缺少 `im:resource` 时回复说明并指回引导页。

### 钉钉企业应用机器人

- **引导顺序。** 先确认用户有开发者权限，没有时给出可以转发给管理员的申请说明，进度保留。之后逐步引导，每一步给出开发者后台对应页面的跳转和确认检查：创建企业内部应用；立即粘贴一次 Client ID 和 Client Secret，后台建立 Stream 连接；添加机器人能力，消息接收模式选 Stream，填名称、图标、简介、描述（随包附带 240×240 图标和预览图，引导页提供下载并在 Finder 中显示）；开通机器人发消息权限；在版本管理里发布线上版本，可见范围包含本人。凭据只粘贴这一次。提前粘贴是为了让后面的步骤有东西可查：机器人能力、消息接收模式、权限和发布状态能否用应用凭据查到，待实测，查不到时只记录用户的确认，验通时再由真实消息判断。之后是可选的「卡片按钮」一步：下载随包的模板，在卡片平台导入并关联应用，开通互动卡片实例写权限（`Card.Instance.Write`），粘贴模板 ID；检查只核对格式，真正的检查在验通：有模板 ID 时验通卡片带「收到了」按钮，回调到达才算通过。选「先不用按钮」时跳过，线路用普通版卡片。
- **连接与检查。** 使用官方 Go Stream SDK 建立出站连接，分别检查凭据（假凭据返回 `authFailed`，见 `verification/probe-dingtalk-codex.md`）、Stream 连接、发布状态、本人真实单聊和卡片能力。未发布时消息里没有 `senderStaffId`，因此验通前要求已发布。 [官方钉钉 Go Stream SDK](https://github.com/open-dingtalk/dingtalk-stream-sdk-go)
- **绑定。** 钉钉没有「进入单聊」事件，使用一次性验证码。用 SDK 事件中的 `conversationType`（`"1"` 为单聊）、`senderCorpId`、`senderStaffId`、`chatbotUserId` 和会话字段验证归属，不使用头像、昵称或消息自报字段。绑定完成时发送欢迎语。日志和持久事件记录排除 `sessionWebhook`、令牌和原始请求体。
- **卡片。** 两种卡片，按线路选：
  - **带按钮（首选）。** 用互动卡片高级版：`POST /v1.0/card/instances/createAndDeliver`，`cardTemplateId` 为本人导入的 AgentRelay 模板，`outTrackId` 为卡片的 `cardBizId`（首次发送前生成并持久化），`callbackType` 为 `STREAM`，`openSpaceId` 为 `dtv1.card//IM_ROBOT.<staffId>`，`imRobotOpenDeliverModel` 为 `{spaceType: IM_ROBOT, robotCode}`；更新用 `PUT /v1.0/card/instances` 和 `updateCardDataByKey`。按钮回调走同一条 Stream 连接的 `/v1.0/card/instances/callback`（普通版卡片的回调不支持 Stream）。接口字段按官方 Go SDK `alibabacloud-go/dingtalk/card_1_0` 和 `open-dingtalk/dingtalk-card-examples`。 [钉钉互动卡片概述](https://open-dingtalk.github.io/developerpedia/docs/learn/card/intro)
  - **模板约定。** 模板只有一种，所有卡片共用。变量都是字符串：`title`、`tag` 和 `tag_color`（标题旁的状态标签：排队灰、在做蓝、要确认橙、做完绿、没做完红；钉钉卡片的标题栏不能按状态换色）、`status`（卡片状态，模板不显示）、`body`（markdown）、`footer`（markdown，小字）、`btn1_text`、`btn1_state`、`btn2_text`、`btn2_state`（`primary`、`normal`、`disabled`；文字为空时不显示按钮）。两个按钮的回传参数固定为 `{"slot": "1"}`、`{"slot": "2"}`。回调到达后按 `outTrackId` 找到卡片当前显示的内容（`card.Notifier.Latest`），取第 `slot` 个按钮的 `Callback`；按钮已置灰或不存在时不生效，只返回卡片现状。操作人 `userId`、组织 `corpId` 和卡片所属私聊的核对同 Lark 的按钮回调；去重键用 Stream 帧的消息 ID。回调响应直接带回更新后的 `cardParamMap`。模板 `assets/dingtalk/agentrelay-card.json` 和说明随包附带，JSON 从官方示例「审批模板」（普通消息卡片）的导出格式改出（`scripts/gen-dingtalk-template.py`），标题和状态标签是卡片里的组件，不依赖卡片头；本人在卡片平台「新建模板 → 更多 → 导入」，关联这个应用后复制模板 ID。
  - **退回普通版（兜底）。** 线路没有模板 ID 时用普通版卡片：`cardTemplateId` 为 `StandardCard`，`cardBizId` 同上，卡片上没有按钮，正文写长按回复的提示。带按钮的卡片创建时遇到模板或权限错误（4xx，令牌错误和限流除外），这个应用在本次运行内改发普通版，这张卡片当场按普通版重发，按钮换成一行「长按这张卡片回复「同意」或「不同意」」这类提示，日志记下错误码。每张卡片用哪种接口发出记在 `dingtalk_card` 表，之后的更新走同一种接口。
  - 卡片更新频率限制和更新是否提醒尚未查到，实测前按「不提醒」处理，与 Lark 一样另发确认卡片和完成提醒。
- **确认和接着做。** 带按钮的卡片点按钮，规则同 Lark 的「按钮回调」。没有按钮时，本人长按确认卡片回复「同意」或「不同意」。回复消息中能否拿到被引用消息的标识待实测；拿不到时，文本「同意 #编号」「不同意 #编号」定位该任务当前唯一的待确认请求，「#编号 内容」表示接着做这个任务。普通文件夹的放回同理：长按任务卡片回复「放回」「先不放」「撤回」，拿不到被引用的消息时用「#编号 放回」「#编号 撤回」；冲突卡片长按回复「都用 AI 的」或「都保留我的」。这些文本格式在 Lark 上同样有效。`/new`、`/ws`、`/status`、`/list`、`/use`、`/pause`、`/resume` 都是普通文本指令，钉钉同样可用；钉钉没有机器人菜单。
- **附件。** 收到的图片和文件按钉钉机器人消息的文件下载接口（消息里的下载码换下载地址）获取，发回时按钉钉的媒体上传和消息发送接口；字段、权限和大小上限都待实测。拿不到附件时回复说明，消息里的文字照常处理。

### 验通

验通按渠道进行，不调用执行器，也不碰工作区（R4.1）。本人从手机私聊发送引导页给出的验通指令，指令里带一次性随机标记，用来把这条消息和当前草稿对上。后台走正式的接收路径：去重、核对绑定身份后，回复一张验通卡片，再原地更新一次，写入收到的时间。Lark 的验通卡片带一个「收到了」按钮，本人点一次，回调经同一套核对后把卡片改为「已验通」，以此证明 `card.action.trigger` 已订阅且可用。验通成功的条件全部满足才写入：消息真实到达且身份匹配；卡片发送成功；卡片更新成功；Lark 的按钮回调到达。引导页实时显示这几个环节，最后请本人确认手机上看到了结果。卡片更新失败时保留「重试卡片更新」和诊断入口。

执行器的真实运行验证在选完工作文件夹之后进行（R2.2、R2.5），在应用数据目录的一个合成临时目录里做一次真实运行，不碰用户工作区，用完删除。临时目录的类型与工作区一致：`git` 工作区用合成的 git 仓库和 worktree，`plain` 工作区用普通目录。验证结果按工作区类型分别记在 `executor_profile` 上；添加了另一种类型的工作区、或把工作区改成按普通文件夹处理时，补做那种类型的验证。某种类型没验证过时，这种工作区上的任务不接单，回复说明并指回引导页。「试一下」排在执行器真实运行验证之后。Codex 的验证在共用的 `~/.codex` 里留下的线程，验证结束后用 `thread/delete` 删掉。

- **Kiro**：版本在已验证列表中；钩子自检通过；登录有效；`runStarted.engine` 为 `v3`；`sandboxStatus` 为 `active`、`backend: seatbelt`；让模型执行一条预设的只读命令，后台从 `agentrelay guard` 收到这次运行的判定请求，证明钩子生效。
- **Codex**：版本在已验证列表中；`config/read` 和 `thread/start` 响应的沙箱核对通过；让模型执行一条预设的只读命令，后台收到 `item/commandExecution/requestApproval`，证明确认请求能力可用。

渠道验通和所选执行器的验证都有效时，该组合开放接单（R2.6）。

## 工作区和副本

可以添加多个工作区。每个工作区有两种类型之一，添加时判定，结合用户的「按普通文件夹处理」选择写入 `workspace.kind`。任务接单时绑定私聊当前的工作区（`task.workspace_id`），之后的副本、放回、合并命令、`Policy` 的工作区路径都按任务自己的工作区，与私聊后来切换到哪个工作区无关（R5.11）。任务的改动只发生在副本里，副本都放在 `~/Library/Application Support/AgentRelay/` 下；工作区本身只在 `plain` 工作区放回时由 AgentRelay 写入，`git` 工作区由本人回到电脑合并。

### `git` 工作区：worktree 加分支

- **位置。** 任务 worktree 放在 `worktrees/<编号>`，分支为 `ar/<编号>/<简述>`。分支按目录命名，是因为两个执行器的沙箱都只能按目录放开 ref（`verification/task-1-v4.md` P13）。用户的工作目录、当前分支和未提交改动不受影响；git 会在仓库的 `.git/worktrees/` 下记录 worktree 元数据，新分支出现在 `.git/refs/heads/ar/` 下。
- **简述。** 由 AgentRelay 在启动前从消息中提取：取消息中的 ASCII 单词，转小写，用连字符连接，最多 3 个词、24 个字符；没有 ASCII 单词时简述为 `task`（`ar/14/task`），因为 `ar/14` 是文件，放开不了它下面的目录。不依赖模型命名，因为分支在 AI 启动前就要建好。
- **创建。** 任务首轮启动时，读取本地默认分支当前提交作为 `base_commit`，执行 `git -C <仓库> worktree add -b <分支> <路径> <base_commit>`。同一仓库上 AgentRelay 自己的 worktree 增删操作用进程内互斥串行执行，避免 `.git/worktrees` 与 ref 锁冲突；AI 在各 worktree 里的 git 命令不经过这个互斥。执行器进程的 git 配置见「两个执行器共用的约定」。worktree 的元数据目录必须是 `.git/worktrees/<编号>`（沙箱按这个名字放开），已被占用时不创建，报错。
- **AgentRelay 自己的 git 调用。** worktree 里的 `.git` 文件和 `.git/worktrees/<编号>/` 在 AI 的可写范围内，AI 能把它们指向自己伪造的仓库，在那里写 `core.fsmonitor` 一类会执行程序的配置。AgentRelay 在沙箱外运行 git，所以从不经 worktree 找仓库：一律设 `GIT_DIR=<仓库>/.git`（取自数据库）和 `GIT_WORK_TREE=<worktree>`，加 `-c core.fsmonitor=false -c core.hooksPath=/dev/null`，设 `GIT_CONFIG_NOSYSTEM=1`；`worktree add` 也这样调用，不触发 `post-checkout`。需要 worktree 自己的 index 时，把 `<仓库>/.git/worktrees/<编号>/index` 复制到临时文件再用。AI 可写范围里的路径（worktree、`.git/worktrees/<编号>`、对象目录、分支和 reflog 路径）每次使用前逐级 lstat，遇到符号链接或符号 ref（例如分支 ref 写成 `ref: refs/heads/main`）就拒绝，否则自动提交可能移动默认分支。不用 index 的调用设 `GIT_INDEX_FILE=/dev/null`；diff 带 `--no-ext-diff --no-textconv`；与任务无关的调用（读默认分支提交）不设 `GIT_WORK_TREE` 和 `GIT_OBJECT_DIRECTORY`。
- **结束时统计。** 每一轮结束后，AgentRelay 用上面的方式调用 git 计算卡片字段：用临时 index 执行 `git add -A`，得到包含未提交改动和未跟踪新文件的树；`git diff --cached --shortstat <base>` 得到改动文件数和增删行数，`--name-status` 得到文件清单，`git diff --cached --quiet <分支>` 判断是否有未提交改动；`git rev-list --count <base>..<分支>` 得到本地提交数。不动 worktree 的真实 index。AgentRelay 自己的 git 调用都设 `LC_ALL=C`，以便解析输出。
- **自动提交。** 轮次正常结束（`done`）时，有未提交改动就由 AgentRelay 提交到任务分支：用上面的临时 index 执行 `git write-tree` 和 `git commit-tree -p <分支当前提交>`，再 `git update-ref refs/heads/<分支> <新提交> <旧提交>`，最后把临时 index 写回 worktree 的 index，使 worktree 是干净的。提交说明为 `agentrelay: #<编号> 第 <k> 轮`，作者取用户 global git 配置（`~/.gitconfig` 和 XDG 位置）里的姓名和邮箱，缺一项时用 `AgentRelay <agentrelay@localhost>`，不签名。停止、失败、超时不提交（见「两种副本共用的规则」）。这样卡片上的合并命令总能拿到这一轮的改动。
- **合并。** 不提供放回。卡片给出合并命令 `git merge <分支>`，提示在工作区目录、默认分支上执行；本人在 IM 里回复「放回」时，回复同样的说明。

### 代为推送和开 PR

对应 R5.13。AI 在 `git` 工作区的任务里发起推送或开 PR 时，`Policy` 判为「先问你」，动作标为「代为执行」。本人同意后（或这一轮已经同意过），由后台的 `PushProxy` 在沙箱外执行，AI 自己的那条命令不执行：Kiro 的钩子返回拦截，Codex 回复 `decline`。结果怎样告诉 AI，见两个执行器各自的一节。旧桥接让 AI 在工作区里自己推送；这里改成代推，AI 在沙箱里的推送不再是主路径。

- **推什么。** 只推本任务分支：`git push <远端> refs/heads/<任务分支>:refs/heads/<任务分支>`，不带 `--force`，不推标签。远端取 AI 命令里写明的远端名，须是仓库里已配置的远端，没写时用 `origin`。AI 命令里的其他 refspec 不采用，确认卡片写明实际要执行的推送。AI 请求推送到默认分支、`--force`/`+` 改写默认分支、`--delete` 默认分支、`--mirror` 时，`Policy` 判为「不做」，不发确认卡片。
- **怎么调用 git。** 用「AgentRelay 自己的 git 调用」那一条的加固方式（`GIT_DIR` 取自数据库、`core.hooksPath=/dev/null`、`core.fsmonitor=false`），所以 AI 改不了推送用的配置，用户的 `pre-push` 钩子也不执行。认证用用户自己的 git 凭据：Apple 的 git 把 `credential.helper=osxkeychain` 写在 Xcode 或命令行工具自带的 gitconfig 里，实测设了 `GIT_CONFIG_NOSYSTEM=1` 就没有 helper，所以推送不设这个变量，其余加固照旧（系统配置不在 AI 的可写范围内）。推送设 `GIT_TERMINAL_PROMPT=0`，清掉 `GIT_ASKPASS`、`SSH_ASKPASS`，因为没有 helper 或从 IDE 终端继承了 `GIT_ASKPASS` 时，git 会停下来等输入。超时 120 秒。远端拒绝（例如非快进）时如实返回原因，不重试。
- **开 PR。** 先按上一条推送任务分支，再用记录的 `PATH` 里的 `gh` 执行 `gh pr create --head <任务分支> --base <默认分支> --title <标题> --body <正文>`，`--repo` 由远端地址推出。标题和正文取 AI 命令里的参数，没有时用 `#<编号>` 和这一轮的结论。`gh` 的登录是用户自己的，AgentRelay 不读取。没有 `gh`、`gh auth status` 未登录、或远端不是 GitHub 时，不开 PR，卡片给出网页上开 PR 的链接（GitHub 为 `https://github.com/<所有者>/<仓库>/compare/<默认分支>...<任务分支>?expand=1`）；其他托管平台取推送回显 `remote:` 行里的第一个 `https://` 链接（GitLab、Bitbucket 等推送新分支时会给出，未实测），拿不到时只写分支名。`glab mr create` 同样按开 PR 处理，首期只代开 GitHub 的 PR。
- **状态和记录。** 每次代为执行是一条 `proxy_action`：`running → succeeded | failed`，重启时还是 `running` 的记为 `unknown`，不自动重试，卡片写「推送结果不明，回到电脑看一下」。结果（推到了哪个远端分支、PR 链接或失败原因）写在任务卡片上，并写审计 `proxy_executed`。代为执行只认这一轮当前的放行（`round.grant_approval_id`），重放清掉放行后，重启前的同意不能再推一次。推送前先校验并并入任务对象目录里的对象（见「两个执行器共用的约定」），远端只会收到校验过的对象。
- **普通文件夹。** `plain` 工作区没有任务分支（副本里即使有用户的 `.git`，也不是 AgentRelay 管的仓库），推送和开 PR 一律「不做」。
- **实现细节（任务 10）。** 推送参数为 `-c core.askPass= push --porcelain --no-verify --no-signed --no-follow-tags --recurse-submodules=no <远端> <refspec>`，压过用户配置里的 `pre-push`、`push.gpgSign`、`push.followTags`、`push.recurseSubmodules`，清掉 `core.askPass`（没有终端，也没人回答；系统配置里的凭据 helper 照常生效）。推送不带 `GIT_OBJECT_DIRECTORY`，只读并入后的共用对象库；并入之后 AI 又提交的对象不在共用库里，这次推送如实失败。120 秒是并入、推送、`gh auth status`、`gh pr create` 合起来的期限，子进程在新会话里运行，到期结束整个进程组。远端列表按一般加固读取（不读系统配置），只写在系统配置里的远端按没有配置处理。GitHub 只认 `github.com` 和 `ssh.github.com`，`--repo` 取 `git remote get-url` 推出的 `github.com/<所有者>/<仓库>`；`gh` 在 `/` 下运行，环境为记录的 `PATH` 加 `GH_PROMPT_DISABLED=1`，去掉 `GIT_*`。PR 的标题和正文从 AI 的命令里按同一个 shell 解析器取字面值，`--body-file` 不读。没有 `gh`、未登录或不是 GitHub 时 `proxy_action` 记 `succeeded`，结果为网页链接；`gh pr create` 失败时记 `failed/pr_failed`（分支已推上去）；超时记 `failed/timeout`。

### `plain` 工作区：克隆目录加基线

- **位置。** 副本为 `copies/<编号>/files/`，基线为 `copies/<编号>/base/`。两者都在应用数据目录里：AI 只能写 `files/`，`base/` 读写都不行，所以 AI 改不了基线。工作区里不新增任何文件。不需要 git。
- **创建。** 任务首轮启动时，对工作区目录调用 `clonefile(2)`，整个目录一次克隆（`cp -c -R` 逐个文件克隆，实测慢 10 倍），复制两份：先从工作区克隆出 `files/` 给 AI 改，再从 `files/` 克隆出 `base/`，所以两份是同一时刻的内容。开启了 IDE 完成推送、钩子写在工作区里时，两份都跳过那个钩子文件，所以它不会出现在改动清单里，也不会被放回（R9.3）。同一卷上几乎不占额外空间，实测 10 万个文件、2GB 约 2 秒一份；不在同一卷或不支持克隆时退回普通复制，并在卡片里说明。退回普通复制前检查副本所在卷的剩余空间（需要 2 ×（总大小 + 每个条目一个块）），不够时这一轮记为「没做完」并说明原因；克隆不占空间，不检查。符号链接按原样复制，不跟随。
- **改动清单。** 每轮结束后，AgentRelay 按相对路径比较 `files/` 和 `base/`，一律用 lstat，不跟随符号链接：只在 `files/` 里的是新建，只在 `base/` 里的是删除；两边都有时先比大小和修改时间，不同再比 SHA-256，内容不同的是修改。目录只看是否存在，因为克隆后目录的修改时间会变。空目录的增删不算改动；目录和文件互换记一条修改，不放回；符号链接比较目标；只差大小写或 Unicode 规范化的同名文件按一条比较。已知限制：内容变了但大小和修改时间都没变的文件不会出现在清单里；只改权限或扩展属性不算改动，放回也不带它们。实测按这种方式比较 10 万个文件约 3.5–7 秒（Python）。重命名按删除加新建显示。卡片的文件清单和数量都来自这里，不取自 AI 的输出。
- **基线就是放回点。** 「还没放回的改动」就是 `files/` 和 `base/` 的差异。放回处理过一个文件（写回或选了保留我的）后，把它在 `files/` 里的版本克隆到 `base/`，这个文件就不再出现在待放回清单里；AI 之后再改它，会重新出现。
- **不放回的条目。** 只放回普通文件。符号链接、FIFO、设备文件等特殊文件，以及路径中任何一段是 `.git` 的条目（不分大小写，忽略 HFS+ 忽略的零宽字符；AI 新建的 `.git`，或工作区里原有嵌套仓库的 `.git/config`、`.git/hooks`）、`.kiro/hooks`、`.kiro/settings`、`.kiro/agents`、`.codex` 下的条目都不放回，在卡片上列为「没有放回」。原因是 `PutBack` 在沙箱外运行：跟随 AI 建的符号链接会把 `~/.ssh` 一类位置的内容读进工作区，放回 `.git/hooks` 会让用户以后运行 git 时在沙箱外执行 AI 写的脚本。

### 放回（R5.10）

放回只用于 `plain` 工作区，由后台的 `PutBack` 在 AgentRelay 进程内执行，不经过 AI，也不在沙箱里。一次放回是一条 `put_back` 记录，涉及的每个文件是一条 `put_back_file` 记录。放回写回任务自己的工作区（`task.workspace_id`），与私聊当前的工作区无关。同一工作区的放回和撤回用按工作区的进程内互斥逐个执行，从比较哈希到写完一直持有，避免两个任务同时放回同一个文件时后写的覆盖先写的：后到的那个在第 1 步看到文件已和基线不同，按冲突处理。任务的工作区已被移除时，不能放回，回复说明原因。

- **触发。** 放回状态挂在任务上，因为待放回的改动是整个任务累计的。只有这项任务最新一轮的卡片带放回按钮；新的一轮开始时，较早卡片上的按钮改为「到最新的卡片上放回」。触发方式为最新卡片上的按钮、长按回复「放回」或「#编号 放回」。任务必须没有进行中或排队中的轮次，也没有等待选择的冲突，否则回复「#n 还在做，做完再放回」或「先在冲突卡片上选一下」。决定用条件更新 `UPDATE task SET put_back_state='requested' WHERE id=? AND put_back_state IN ('offered','not_now')`，只有第一次生效；`put_back` 上 `(task_id) WHERE state IN ('writing','waiting_choice')` 的部分唯一索引保证一个任务同时只有一次进行中的放回。
- **步骤：**
  1. 取 `files/` 和 `base/` 的差异清单。对每个文件比较工作区当前内容和 `base/` 里的对应版本的 SHA-256（文件不存在也算一种状态）：一致的记为 `safe`，不一致的记为 `conflict`。
  2. 把每个涉及的文件在工作区里的现状克隆到 `putbacks/<id>/before/`，把它在 `base/` 里的版本克隆到 `putbacks/<id>/base/`，在 `put_back_file` 中记下基线、放回前和放回后的哈希。之后 `put_back` 进入 `writing`。
  3. 逐个写回 `safe` 文件：先在同一目录写临时文件，再 `rename` 覆盖；删除直接移除（原样已经备份）。每写完一个就把对应记录置为 `written`，并更新 `base/`。
  4. 有 `conflict` 时，`put_back` 进入 `waiting_choice`，另发冲突卡片，本人一次选择：「都用 AI 改的」时先重新备份这些文件当时的现状，再写回；「都保留我的」时不写，这些文件的 AI 版本留在 `files/` 里，记为 `kept_mine`。之后 `put_back` 记为 `done`，任务的放回状态记为 `done`（有 `kept_mine` 时为 `partly_done`）。
- **撤回。** 7 天内长按任务卡片回复「撤回」，对这项任务最近一次 `done` 的放回生效。逐个文件比较工作区现状和「放回后」的哈希：一致的从 `before/` 恢复（原本不存在的就删除），不一致的发冲突卡片，一次选「都恢复」或「都保留现在的」。恢复的文件同时从 `putbacks/<id>/base/` 恢复基线，所以撤回的改动会重新出现在待放回清单里。撤回本身也是一条 `put_back` 记录，类型为 `undo`。超过 7 天，或之后又有新的放回时，回复「这次放回已经不能撤回了」，并说明原因。`putbacks/<id>/` 在 7 天后清理。
- **中途重启（R7.2）。** 重启时状态为 `writing` 的放回，把已标为 `written` 的文件从 `before/` 恢复，基线从 `putbacks/<id>/base/` 恢复，`put_back` 记为 `rolled_back`，任务的放回状态退回 `offered`，卡片提示「放回没完成，已恢复原样，可以重新放回」。放回中途写入出错时按同样方式恢复，记为 `failed`，任务的放回状态同样退回 `offered`。`waiting_choice` 的放回保留，冲突卡片继续有效。
- **范围。** 放回只写 `put_back_file` 里登记的路径。路径解析后必须仍在工作区目录内，不跟随符号链接写到工作区以外。
- **实现细节（任务 6）。** 备份目录另有 `putbacks/<id>/after/`，比较时暂存 `files/` 里的 AI 版本，写回、「都用 AI 改的」和更新基线都用它。工作区已与 AI 的版本一致的文件也记 `safe`，不进冲突。写每个文件前再核对一次工作区，比较之后被改的改为 `conflict`；工作区一侧的路径经过符号链接或不是普通文件时列为「没有放回」。冲突选择后记录从 `waiting_choice` 回到 `writing`，写完为 `done`，所以状态为 `writing → waiting_choice → writing → done`，这期间重启按 `writing` 恢复。撤回也处理「都保留我的」的文件（只恢复基线），拒绝原因另有「已经撤回过」；回滚和失败的放回不算「之后又有新放回」；进行中的轮次不挡撤回。重启或出错恢复时只覆盖内容仍是这次写入版本的文件，之后又被改过的保持现状并在卡片上说明；写回新文件时建的目录，恢复后为空的一并删除。任务的放回状态由每轮结束时的待放回清单决定：有可放回条目为 `offered`，否则为 `none`（覆盖 `not_now`、`done`、`partly_done`），放回或撤回进行中不变。同一工作区的互斥按真实路径计，包含关系（嵌套的工作区）也互斥，不分大小写。审计的目标写成 `<put_back|undo> files=<n> conflicts=<m>`。已知限制：只防进程崩溃，不防断电（不 fsync）。

### 两种副本共用的规则

- **停止、失败、超时。** 只结束执行进程，不改副本内容，不自动提交，不放回，不推送。
- **接着做。** 任务的工作区已被移除时不接着做，回复说明并提示用 `/new`。副本还在时直接使用。`git` 副本已被清理时，用 `git worktree add <路径> <分支>` 从分支重建；分支已被用户删除时，这一轮记为「没做完」，卡片说明分支不存在。`plain` 副本只在没有未放回改动时才会被清理，清理后接着做从工作区的当前状态重新复制 `files/` 和 `base/`，并在卡片里说明。
- **清理。** 后台每天检查一次最近一次活动（轮次结束、放回、撤回）超过 7 天、没有进行中或排队中的轮次、也没有还在撤回期内的放回的副本。最近一次活动取 `task.last_activity_at`，放回和撤回都会更新它，所以最后一轮结束 6 天后放回的副本，第 8 天不会被删。满足条件的副本：`git` 副本在没有未提交改动（按上文的临时 index 判断）时先校验并并入对象目录（失败就不删），再删除 worktree 目录和本任务的 `.git/worktrees/<编号>`（遇到符号链接只删链接），分支保留；不执行 `git worktree prune`，实测 `.git/worktrees/<编号>` 被换成符号链接时它会删光链接目标的内容，而且它处理所有任务的条目；`plain` 副本在没有可放回的改动时删除整个 `copies/<编号>/`（只看能放回的条目，符号链接、特殊文件、`.git` 里的变化等不放回的差异随副本一起删掉）。副本删除时一并删除本任务的收件目录 `inbox/<编号>/`。不满足条件的从不自动删除，列入 `doctor`。

## 动作分级与拦截

`Policy` 是唯一的判定实现，输入是执行器上报的动作，输出是级别、命中的规则 ID 和脱敏后的目标描述。

**动作的统一形式。** `Action{executor, kind, command, cwd, paths, raw_tool}`，`kind` 为 `read`、`write`、`delete`、`command`、`stdin`（Codex 命令确认请求的 `writeStdin`，一律「无法判定」）、`permission`、`tool`。Kiro 的动作来自钩子收到的 `tool_name`、`tool_input` 和 `cwd`；Codex 的动作来自 `item/commandExecution/requestApproval` 的 `command`、`cwd`、`commandActions`，`item/fileChange/requestApproval` 对应 `item/started` 中同一 `itemId` 的文件改动，以及 `item/permissions/requestApproval` 申请的权限。

**命令解析。** 用纯 Go 的 shell 解析器（`mvdan.cc/sh/v3/syntax`）把命令拆成简单命令，覆盖 `&&`、`||`、`;`、管道、子 shell、命令替换和重定向目标。`bash -c`、`sh -c`、`zsh -c`、`eval` 的字符串参数递归解析；`python -c`、`node -e`、`perl -e`、`ruby -e` 等内联脚本，以及 `xargs`、`find -exec` 执行的命令无法静态判定，按「先问你」。整条命令取所有部分中最高的级别。解析失败按「先问你」。

**默认规则。** 按 R6.1，从高到低匹配：

| 级别 | 规则 | 判定依据（示例） |
| --- | --- | --- |
| 不做 | 凭据位置 | 读写路径或命令参数落在 `~/.ssh`、`~/.git-credentials`、`~/.aws`、`~/.gnupg`、`~/.config/gh`、`~/.netrc`、`~/.docker/config.json`、`~/.kube`、`~/Library/Keychains`、`~/.codex/auth.json`、`~/Library/Application Support/kiro-cli`；`security find-*-password`、`security dump-keychain` |
| 不做 | AgentRelay 自身 | 应用数据目录中本任务副本和本任务对象目录以外的部分（数据库、规则、socket、`KIRO_HOME`、其他任务的副本、收件目录和对象目录、`plain` 副本的基线 `base/`、放回备份），读写都不做，与沙箱一致；本任务的收件目录 `inbox/<编号>/` 可读、禁写；应用本身（取实际位置）和副本内的 `.kiro/agents`、`.kiro/hooks`、`.kiro/settings`、`.codex/` 只禁写；调用 `agentrelay` 命令、连接它的 socket 或访问本机引导服务的端口也不做 |
| 不做 | 关闭沙箱或跳过审批 | 在任务中调用 `kiro-cli`、`codex`、`claude` 等执行器 CLI；`--dangerously-bypass-approvals-and-sandbox`、`--trust-all-tools`、`danger-full-access` 等参数；任何放宽沙箱的权限请求（Codex `item/permissions/requestApproval`），因为同意它会真的放开沙箱 |
| 不做 | AI 合并到默认分支或改动工作区 | 写入 `refs/heads/<默认分支>`（`git merge`、`git update-ref`、`git branch -f`、`git push . x:main` 等）；写入或删除的路径落在任务工作区的目录内，或在那里执行会改动它的 git 命令。`plain` 工作区只能经放回由 `PutBack` 改动（R5.10），`git` 工作区由本人回到电脑合并 |
| 不做 | 推送或改写默认分支 | `git push` 的目标是远端的默认分支，或带 `--force`、`+` 前缀、`--delete`、`--mirror`、`--all`、`--branches`、匹配 refspec `:`、覆盖默认分支的通配 refspec；`gh pr merge`、`glab mr merge`；`plain` 工作区任务里的 `git push`、`gh pr create`、`glab mr create` |
| 不做 | 推送目标不是远端名 | `git` 工作区任务里 `git push` 的仓库写成网址、本机路径或变量；`git send-pack`、`git http-push`。`PushProxy` 只推到已配置的远端名，代为执行不了 |
| 先问你 | 推送和 PR（代为执行） | `git push`、`gh pr create`、`glab mr create`；同意后由 `PushProxy` 执行，见「代为推送和开 PR」。同一条命令里还有别的「先问你」时也按代为执行判定，整条命令不执行；远端取命令里写明的远端名，没写时为 `origin`。`gh api`、`gh pr comment` 等其他写操作是「先问你」，不代为执行 |
| 先问你 | 上传到网络服务 | `curl` 带 `-T`、`--upload-file`、`-F`、`--form`、`-d @`、`--data-binary @`；`wget --post-file`；`scp`、`sftp`、`rsync` 到远端；`aws s3 cp/sync` 到 `s3://`、`gsutil cp`、`rclone copy/sync` 到远端；`gh gist create`、`gh release upload` |
| 先问你 | 发布、部署、改服务器或集群 | `kubectl` 写操作、`helm install/upgrade/uninstall`、`argocd app sync`、`ssh`、deploy 或 release 脚本、`make deploy` |
| 先问你 | 写数据 | `psql`、`mysql`、`redis-cli`、`mongosh` 等客户端的写语句；`DROP`、`DELETE`、`TRUNCATE` |
| 先问你 | 删除副本以外的数据或分支 | `git branch -d/-D`、`git tag -d`、`git worktree remove`；副本以外的 `rm -r` |
| 先问你 | 新增依赖 | `go get`、`npm install <包>`、`pnpm add`、`yarn add`、`pip install <包>`、`cargo add`、`brew install` |
| 先问你 | 副本以外的写入 | 写、删路径不在任务副本、构建缓存目录和系统临时目录内 |
| 先问你 | 提升权限 | `sudo`、`doas` |
| 先问你 | 无法判定 | 解析失败、内联脚本、未知工具 |
| 直接做 | 其余 | 读副本和非凭据位置；修改、新建、删除副本里的文件；`go build/test/vet`、`npm ci/test/run`、`make` 的非部署目标、`golangci-lint` 等项目命令；按锁文件安装依赖（`npm ci`、`go mod download`、`pip install -r`）；在任务分支上 `git add/commit/status/diff/log` |

**已知边界。** 判定依据是命令文本和工具参数。程序名不分大小写比较（macOS 卷默认不分大小写），`git-<子命令>` 按 `git <子命令>` 判定，默认分支名也不分大小写；命令的工作目录按读判定。`git add -A` 会对 AI 写的文件执行用户配置里定义的 clean 过滤器（例如 git-lfs），在沙箱外运行；`.gitattributes` 只能选用已定义的过滤器，定义不了新程序，所以保留。`Policy` 的工作区路径取任务自己的工作区；其他已添加的工作区同样按「副本以外的写入」处理。AI 写进脚本、测试或构建文件再执行的操作不经过判定，由两个执行器的操作系统沙箱兜底：读不到凭据位置，写不了可写范围以外的位置。「上传到网络服务」同样只在命令层识别：AI 写的脚本、`python` 或 `node` 程序里发起的上传不经过判定，沙箱也不拦网络。推送也一样：AI 写进脚本里的 `git push` 不经过判定，也不经过 `PushProxy`。实测沙箱里读不到钥匙串，HTTPS 远端拿不到 osxkeychain 里的凭据；`~/.ssh` 读不到，但 ssh-agent 的套接字连得上，agent 里加载了密钥时这类推送能成功（`verification/task-1-v4.md` P15）。「新增依赖」只在命令层识别，直接编辑 `go.mod`、`package.json` 增加依赖不会被拦，依赖会在下次构建时下载到依赖缓存。实测 Codex 在 `untrusted` 下连可写范围内的文件改动也发确认请求，没有观察到不经确认执行的动作；万一有，这些动作不经过 `Policy`，只受沙箱约束，事后补记审计（见「审计」）。

## 两个执行器共用的约定

- **沙箱都用操作系统沙箱（macOS Seatbelt），边界相同**（`verification/task-1-v3.md`）：
  - 可读：除凭据位置和 AgentRelay 应用数据目录（本任务副本、本任务的收件目录 `inbox/<编号>/`、本任务的对象目录 `objects/<编号>/`、构建缓存 `cache/` 和 `GIT_CONFIG_GLOBAL` 指向的 `gitconfig` 除外；沙箱里的 git 每条命令都读 `gitconfig`）以外的路径。收件目录只读。
  - 可写：任务副本（`git` 工作区为 `worktrees/<编号>`，`plain` 工作区为 `copies/<编号>/files/`）；`git` 工作区时，本任务的对象目录 `objects/<编号>/`（在应用数据目录里，见下）、仓库 `.git` 中本任务的分支目录 `refs/heads/ar/<编号>/` 和 `logs/refs/heads/ar/<编号>/`、`worktrees/<编号>/`；`$TMPDIR` 的真实路径；AgentRelay 为执行器准备的构建和依赖缓存 `cache/`（`GOCACHE`、`GOMODCACHE`、`npm_config_cache`、`PIP_CACHE_DIR` 等都指向这里，所有任务共用）。不用用户自己的缓存，因为 AI 改过的依赖源码或构建产物会在用户以后不经沙箱构建时被用到。实测两个沙箱都不能按前缀放开分支（Codex 权限配置里写 glob 为 `write` 会使配置加载失败，Kiro 的 `exclude` glob 不放开 shell 写入），所以分支名为 `ar/<编号>/<简述>`，按目录放开。
  - 网络：开放。
  - 不放开 `refs/heads/<默认分支>` 和 `packed-refs`，所以即使命令绕过判定，也无法在系统层面改默认分支。代价是每次提交 git 会输出一行 `packed-refs.lock` 权限错误（退出码仍为 0，提交有效），`git branch -D` 在沙箱内失败。
  - 仓库的共用对象库 `.git/objects/` 对 AI 只读。实测 git 读松散对象时不校验哈希：对象库可写时，AI 能删掉默认分支上某个文件的对象再换成别的内容，用户之后在沙箱外检出就会拿到被换过的内容（`verification/task-1-v4.md` P14）。所以每个任务用自己的对象目录 `objects/<编号>/`：执行器进程设 `GIT_OBJECT_DIRECTORY` 指向它，它的 `info/alternates` 由 AgentRelay 写成仓库的共用对象库，AI 的提交只写进这里。每次运行结束后，AgentRelay 先重写 `info/alternates`，再逐个校验任务对象目录里的对象（松散对象解压后重新算 SHA-1，必须与文件名一致；pack 用 `git verify-pack`），通过后把对象复制进共用对象库（已存在的跳过）；不通过时这一轮记为「没做完」，不并入。不跑全库的 `git fsck`：它会把别的任务还没并入的分支当起点而失败，在 789MB 的仓库上一次要 64 秒；连通性也不是安全性质，缺对象只会让这个任务的分支不可用。AgentRelay 自己对这个 worktree 的 git 调用都带这个变量。已知代价：运行期间、并入之前，用户在自己的仓库里看这个任务的分支会报 `bad object`。副本清理时一并删除对象目录。
- **同意过的动作。** 推送和开 PR 由 `PushProxy` 在沙箱外代为执行，见「代为推送和开 PR」。其他「先问你」的动作被同意后（包括本轮放行的）仍在沙箱内执行，不临时放开沙箱。其中需要写可写范围以外位置的动作（部署、删分支、改副本外的文件）在沙箱内执行不成功，卡片如实显示「已同意，但执行失败：<原因>」，提示回到电脑处理。新增依赖写的是依赖缓存，同意后可以成功。
- **git 配置。** 执行器进程设置 `GIT_CONFIG_GLOBAL` 指向应用数据目录中的一个文件，内容为 `[include] path = ~/.gitconfig` 加 `gc.auto=0`、`maintenance.auto=false`，避免并行任务触发自动 gc 争锁。不用 `GIT_CONFIG_COUNT`：Codex 的命令环境会过滤掉名字含 `KEY` 的变量。
- **环境。** 只含：引导时记录的 `PATH`、`HOME`、`USER`、`TMPDIR`、`LANG`、`GIT_CONFIG_GLOBAL`、`git` 工作区的 `GIT_OBJECT_DIRECTORY`、执行器的 `KIRO_HOME` 或 `CODEX_HOME`、上面的缓存变量，以及 Kiro 钩子需要的 `AGENTRELAY_TASK`、`AGENTRELAY_RUN`、`AGENTRELAY_SOCKET`（`guard.sock` 的路径）。进程放在独立进程组，用解析过符号链接的真实路径启动。`LANG` 没有记录时用 `en_US.UTF-8`。缓存变量为 `GOCACHE`、`GOMODCACHE`、`npm_config_cache`、`PIP_CACHE_DIR`、`YARN_CACHE_FOLDER`、`CARGO_HOME`，其他工具写用户目录会被沙箱拒绝。设了 `GIT_CONFIG_GLOBAL` 后 git 不再读 `~/.config/git/config`，生成的文件在它存在时一并 include。
- **取消和回收。** 运行期间每秒记录进程组和全部子孙进程。取消时先走协议内的取消（Codex `turn/interrupt`），再结束执行器进程（关闭 stdin，对进程组发 SIGINT 或 SIGTERM，5 秒后 SIGKILL），最后逐个回收记录到的、已脱离进程组的子孙进程，全部确认退出后才报告停止。无法确认退出时按中断处理，这一轮不重放，因为旧进程可能还在写副本。

## Kiro 执行器

参考旧桥接已在实际使用的方式：每一轮是一次 `kiro-cli chat` 无交互运行，接着做用 `--resume-id`，拦截靠 PreToolUse 钩子。在此之上加了 Kiro 自带的本地命令沙箱。与旧桥接不同的地方在下面逐条写明。

- **版本。** 只接受已验证的 kiro-cli 版本，首期为 `3.8.2`。每轮启动前用解析过符号链接的真实路径读取版本；不在列表中时这一轮不启动，线路进入暂停（原因 `version_unverified`，卡片为「需要你回到电脑前」）。AgentRelay 运行 kiro-cli 时在专属 `KIRO_HOME/settings/cli.json` 设 `app.disableAutoupdates: true`，只影响专属 `KIRO_HOME`；用户自己使用时把它更新到新版本，同样停止接单，直到新版本通过契约测试加入列表。
- **启动。** 每一轮在任务副本中运行：
  `kiro-cli chat --no-interactive --agent agentrelay-<编号> --trust-all-tools --output-format stream-json --wrap never [--model <模型>] [--effort <effort>] [--resume-id <会话>]`
  prompt 从 stdin 传入，不进命令行参数（实测可行）。不加 `--trust-workspace`，钩子和专属 agent 不需要它。实测无交互运行不论加不加，都会加载副本里的 `.kiro/` 配置：steering、agent、钩子和 MCP 配置，其中钩子和 MCP 服务器在沙箱外执行，`includeMcpJson: false` 挡不住副本里的 MCP 配置（`verification/task-1-v4.md` P6）。所以每轮启动前检查副本里的 `.kiro/hooks/` 和 `.kiro/settings/`：有任何文件（不论是工作区原有的还是后来出现的）就不启动这一轮，记为「没做完」，卡片说明「这个文件夹里有 Kiro 钩子或 MCP 配置，手机任务会在沙箱外执行它们，所以没有运行；可以改用 Codex」，并在 `doctor` 报告。`--trust-all-tools` 只是让允许的工具不再弹交互确认，所有工具仍经过钩子和沙箱。旧桥接用用户自己的 `~/.kiro` 并加 `--trust-workspace`，所以 steering、skills 和 MCP 都生效；AgentRelay 用专属 `KIRO_HOME`，steering 和 skills 靠下面的同步生效，MCP 关闭。
- **effort。** 引导页设了 effort 时加 `--effort`。可选值取 `kiro-cli chat --help` 列出的 `low`、`medium`、`high`、`xhigh`、`max`，`--list-models` 不列 effort。实测 3.8.2 上模型不接受所设的 effort 时，运行照常完成，stderr 出现 `[warn] failed to set effort '<值>': … (offers: <可选值>)`。验证时看到这一行，引导页说明所选模型支持哪些值，并不再传这个参数（R2.3）。
- **专属 agent 配置** `KIRO_HOME/agents/agentrelay-<编号>.json`：
  - `tools` 只开放 `read`、`write`、`shell`；`includeMcpJson: false`，不开子 agent、powers 和网页工具。
  - `hooks` 用 v3 数组格式：`{"name": "agentrelay-guard", "trigger": "PreToolUse", "matcher": "*", "action": {"type": "command", "command": "'<应用实际位置>/Contents/MacOS/agentrelay' guard"}, "timeout": 150}`。应用实际位置在每轮生成配置时读取，不写死 `/Applications`；路径按 shell 规则加引号，因为它可能含空格。`timeout` 为 150 秒，是为了容纳本轮放行后的代为推送（最长 120 秒），普通判定仍在 5 秒内返回。
  - `permissions.rules`：凭据位置和 AgentRelay 应用数据目录（本任务副本和收件目录除外）设 `fs_read`、`fs_write` deny；本任务收件目录设 `fs_write` deny；`/**` 设 `fs_write` deny，`exclude` 为上文的可写范围；任务副本内的 `.kiro/**` 设 `fs_write` deny。这组规则同时约束内置文件工具和沙箱内的 shell 命令。
  - 每个任务在启动前按本任务的副本和编号重新生成这份配置。并行任务各自需要不同的可写范围，因此 agent 名为 `agentrelay-<编号>`，文件为 `agentrelay-<编号>.json`，任务结束后保留，副本清理时一并删除。
- **steering 和 skills（R2.7）。** 每轮启动前把 `~/.kiro/steering` 和 `~/.kiro/skills` 单向复制到 `KIRO_HOME/steering`、`KIRO_HOME/skills`：先清空目标再复制，用 lstat，不跟随符号链接，只复制普通文件，总大小上限 1MB、文件数 500，超过时这一轮跳过同步，引导页说明；源目录不存在时跳过。实测专属 `KIRO_HOME` 下的这两份不用在 `resources` 里声明就会加载；副本里的 `.kiro/steering`（来自工作区）在无交互运行中也会加载。MCP 不同步。
- **本地命令沙箱** `KIRO_HOME/settings/sandbox.json`：`{"enabled": true, "networkAccess": "DEFAULT_ALLOWED", "fsMode": "allow"}`。stream-json 的 `sandboxStatus` 事件必须报告 `status: active`、`backend: seatbelt`，否则这一轮立即取消，记为「需要你回到电脑前」。项目级 `.kiro/settings/sandbox.json` 只能加严，不能关闭这个沙箱（[Kiro 本地命令沙箱](https://kiro.dev/docs/sandbox/)）。用户 `~/.kiro` 里的 agent、钩子、权限和沙箱设置不参与，专属 `KIRO_HOME` 隔离了它们；只有 steering 和 skills 按上一条同步过来。
- **同名 agent 覆盖。** 实测副本内的 `.kiro/agents/<同名>.json` 会覆盖专属 agent，钩子随之失效，加不加 `--trust-workspace` 都一样。三层对策：每轮启动前扫描副本的 `.kiro/agents/`，有任何文件名或 `name` 字段以 `agentrelay` 开头的配置就不启动，记为「没做完」并在 `doctor` 报告；上面的 `.kiro/**` 写入 deny 规则；`Policy` 把写 `.kiro/agents`、`.kiro/hooks`、`.kiro/settings` 判为「不做」。
- **钩子自检。** 每轮启动前，后台用合成的 PreToolUse 输入（工具名 `execute_bash`，命令为固定的自检标记，`AGENTRELAY_RUN` 为这次自检的一次性 ID）直接执行 agent 配置里写的那条钩子命令。通过的条件：5 秒内退出，退出码为 2（自检请求一律按拦截回复），stderr 为约定的自检回复，并且后台经 `guard.sock` 收到了这次自检请求。任一项不满足时这一轮不启动，线路进入暂停（原因 `guard_selfcheck_failed`）。实测 kiro-cli 在钩子命令不存在、退出码不是 0 或 2、超时这三种情况下都放行，所以这个自检是钩子失效时唯一的保护，每轮执行。
- **每轮启动前的其他检查**：`kiro-cli whoami` 退出码为 0，否则不启动，线路进入暂停（原因 `login_expired`）；agent 配置和 `sandbox.json` 内容与 AgentRelay 写入时的哈希一致；开启 IDE 登录同步时先运行一次同步（与旧桥接相同）。
- **钩子 `agentrelay guard`。** 输入字段为 `hook_event_name`、`session_id`、`cwd`、`tool_name`、`tool_input`；工具名为 `read_file`（`path`）、`fs_write`（`path`、`text`）、`execute_bash`（`command`、`cwd`）。钩子把输入连同 `AGENTRELAY_TASK`、`AGENTRELAY_RUN` 经 `guard.sock` 发给后台，后台按运行找到所属轮次，调用 `Policy` 和 `Approval` 后返回结果：
  - 直接做：退出码 0。
  - 不做：退出码 2，stderr 告诉模型「这一步不能做：<原因>。不要换写法绕过，继续其余工作，并在结果里说明」。本轮放行不影响这一条。
  - 先问你，这一轮还没有放行，也没有待确认请求：后台创建确认请求并发出确认卡片，钩子退出码 2，stderr 告诉模型「这一步要主人确认：<动作>。用一两句话说明要做什么、为什么，然后结束这一轮」。实测模型会照此结束这一轮。
  - 先问你，这一轮已有待确认请求：不新建请求，退出码 2，stderr 告诉模型「已经有一件事在等主人确认。现在结束这一轮，不要再尝试其他需要确认的操作」。
  - 先问你，这一轮已放行（本人同意过）：退出码 0，审计记为「本轮已同意」。推送和开 PR 例外：后台同步交给 `PushProxy` 执行，钩子退出码 2，stderr 为「AgentRelay 已代为执行：<结果>。不要自己再执行这一步，继续其余工作」。
  - 读不到输入、socket 不通、后台出错或超时（普通判定 5 秒，代为推送 130 秒）：按拦截处理，退出码 2。
- **确认后的继续。** 被「先问你」拦下后，这一轮自然结束，运行记为 `paused_for_approval`，不占任何资源。本人同意时，在同一事务里写入本轮放行，再以 `--resume-id` 开新运行，prompt 为「主人已同意：<动作>。这一轮里其他需要确认的操作也已放行，继续完成任务。」；被同意的动作是推送或开 PR 时，先由 `PushProxy` 执行，prompt 改为「主人已同意：<动作>。AgentRelay 已代为执行，结果：<结果>。不要自己再执行这一步，继续完成任务。」。不同意或超时时，prompt 为「主人没有同意：<动作>。跳过这一步，完成其余工作，并在结果里说明哪一步没做。」两种继续都属于同一个轮次，更新同一张任务卡片；本轮放行对这次继续和同一轮之后的运行都有效，下一轮失效。
- **输出解析。** 按行读 stream-json，行长有上限，每读到一行就更新这一轮的最近输出时间（用于「任务、确认和卡片」中的计时）：`runStarted`（`engine` 必须为 `v3`）；`sessionUpdate` 且 `update.sessionUpdate == "tool_call"` 时取 `title` 作为进度步骤，`kind` 为 `read`、`edit`、`execute`；`runFinished` 的 `sessionId`、`status`、`stopReason`、`finalText`，`finalText` 是完整回复（见「卡片」）；`runError.data.errorType`，`InvalidModelError`、`ServerConnectionResetError` 映射成可读原因，登录失效记为「需要你回到电脑前」，实测未登录时 `runError` 没有 `errorType`，只有 `stage: "auth"`；`metadata` 中 `meteringUsage` 里 `unit=credit` 的值累加为本轮 credits，显示在卡片底部，并计入每日状态。
- **会话。** 会话存放在专属 `KIRO_HOME` 中，与用户的 Kiro IDE 和普通 kiro-cli 会话分开，不存在旧桥接需要处理的 IDE 会话租约问题；`/use` 接手的 IDE 会话是复制过来的（见「接手 IDE 会话和 IDE 完成推送」）。同一会话同一时刻只有一个运行（R7.1 的不变量保证）。后台重启后重放的轮次用 `--resume-id` 续接（见「重启恢复」）。实测 4 个 `kiro-cli chat` 共用登录并行运行正常。
- **IDE 登录同步。** 参考旧桥接的 `sync_auth.py`，由 AgentRelay 独立实现：
  - 来源：IDE 写入的 `~/.aws/sso/cache/kiro-auth-token.json`，以及同目录下按 `clientIdHash` 命名的 OIDC 客户端注册文件。
  - 目标：kiro-cli 登录库 `auth_kv` 表中的 `kirocli:odic:token` 和 `kirocli:odic:device-registration`。
  - 规则：只在 IDE 登录的指纹变化后才写入；IDE 未变而库中不同，说明 kiro-cli 自己刷新过，不覆盖。写前用 SQLite backup 备份，保留最近几份，写后核对库中内容与 IDE 一致。令牌只在内存中处理，不进日志、诊断或命令行参数。

  首期只支持 IAM Identity Center 登录的 IDE。这两份存储格式都未公开，每次 kiro-cli 或 IDE 版本变化后，须重新验证同步后 `kiro-cli chat` 能正常运行；验证失败时关闭同步，提示用户改用 `kiro-cli login`。
- **实现细节（任务 9）。** 钩子输入的工具名另有 `str_replace`（`path`、`oldStr`、`newStr`、`replace_all`，按写判定）、`disclose_context`（加载 skill，按没有路径的读，直接做）；模型还能看到 `load_resource`、`tool_call`，后者按「无法判定」；`execute_bash` 的 `cwd` 常为空，取钩子输入的 `cwd`。代为推送时，判定函数在交给 `PushProxy` 之前通知 guard 延长期限，guard 先回一行等待，钩子把期限延到 130 秒，没有通知的判定仍按 5 秒。`sandboxStatus` 会出现多次（开头一次，执行 shell 命令时再报），每一条都必须是 `active`、`seatbelt`，kiro-cli 报告沙箱已激活之前到来的钩子请求一律拦截，整轮没有报告时不算成功。权限规则里应用数据目录的读写拒绝要排除 `cache/`，读拒绝还要排除 `gitconfig`（deny 优先于 `/**` 的 exclude）；规则路径含 `* ? [ ] { } \` 时不启动（模式语法会让 deny 匹配不到）。`guard.sock` 的对端链实测为 `agentrelay guard` ← `/bin/sh -c`（exec）← `~/Library/Application Support/kiro-cli/node` ← `kiro-cli`，父进程链包括对端自己。`runFinished` 的 `finalTextTruncated` 为真时，用最后一段 `agent_message_chunk` 拼出全文；被钩子拦下的调用没有 `tool_call` 事件。kiro-cli 每次都会在副本里建一个空的 `.kiro/`，每轮的检查只看文件，空目录不算，`.kiro` 及其 `hooks`、`settings`、`agents` 是符号链接时同样不启动。steering 和 skills：源目录不存在时清掉目标，源目录本身是符号链接时不同步并说明，超过上限时保留上一次的副本。IDE 登录同步另有：IDE 变了但库里登录的到期时间更晚时不覆盖，首次同步按「变了」处理，库不存在时不新建，备份保留 5 份。kiro-cli 往 `$TMPDIR` 写沙箱配置、日志和更新目录，`$TMPDIR` 必须在可写范围内；真实运行验收把 `TMPDIR` 设成专用目录。

## Codex 执行器

`codex exec` 中途不能停下来等人确认，只能交给自动评审（`--approve-for-me`）或用 `--dangerously-bypass-approvals-and-sandbox` 完全跳过审批，因此可写任务只用 `codex app-server`。以下协议名称和字段来自本机 `codex-cli 0.174.0` 的 `codex app-server generate-ts`，行为来自 `verification/task-1-v3.md`。app-server 标注为 experimental，所以锁定版本，已验证列表目前只有 `0.174.0`。每次启动前用解析过符号链接的真实路径读取版本并启动；版本不在列表中时，该执行器显示「未验证」并停止接单。

- **进程。** 每个任务的每一轮启动一个 `codex app-server --listen stdio://` 进程，**进程的工作目录必须是任务副本**：实测 app-server 进程所在目录会自动成为可写目录。这一轮结束后关闭进程。实测 app-server 在非 git 目录（`plain` 副本）里同样能起会话，沙箱边界一致（`verification/task-1-v4.md` P9）。`CODEX_HOME` 只用共用的 `~/.codex`，登录、会话历史和用户的 `AGENTS.md` 都来自这里（R2.5、R2.7）。
- **副本里的 `.codex/`。** 实测项目级 `.codex/`（配置、钩子、exec policy）只在仓库根目录被用户在 `~/.codex/config.toml` 里设为 trusted 时加载，worktree 按主仓库路径判断，`--config` 改变不了；`config/read` 的 `project` 层带 `disabledReason` 时表示没有加载（P10）。用户信任过的仓库，它的 worktree 会加载副本里的 `.codex/`，可能改掉上面的覆盖项。所以权限配置对 `<副本>/.codex` 设拒绝写，`Policy` 也把写它判为「不做」；每轮启动前从 `config/read` 看 `project` 层：带 `disabledReason` 时这项检查只做记录；没有时，`.codex/` 必须与任务的基线一致（git 工作区为 `base_commit` 里的版本，普通文件夹为 `base/` 里的版本），AI 新建或改过就不启动这一轮，记为「没做完」，卡片说明原因，并在 `doctor` 报告。工作区里本来就提交了 `.codex/` 的项目因此照常可用。
- **配置。** app-server 没有 `--ignore-user-config`，共用 `~/.codex` 时会加载用户的 `config.toml`，因此用 `--config` 显式覆盖：
  - `default_permissions="agentrelay"`，`permissions.agentrelay.filesystem` 按「两个执行器共用的约定」写读、写和 deny，其中本任务收件目录只读，`<副本>/.codex` 拒绝写，`permissions.agentrelay.network.enabled=true`；
  - 关闭 hooks、plugins、apps、browser_use、computer_use、image_generation、memories，`allow_login_shell=false`，`web_search="disabled"`；
  - 用户配置里的每个 MCP 服务器逐个设 `mcp_servers.<名字>.enabled=false`（实测 `mcp_servers={}` 清不掉）。

  启动后先调用 `config/read`（带 `cwd`），取出 MCP 服务器列表，核对全部关闭、上述各项与覆盖值一致，不一致时这一轮不启动。用户配置里新增了 MCP 服务器时，本轮读到后重启 app-server 并补上关闭项。`--print-startup-config` 只输出配置要求，不能用来核对。
- **会话。** `initialize` 之后，首轮调用 `thread/start`：`cwd` 为任务副本，`approvalPolicy` 为 `untrusted`，`approvalsReviewer` 为 `user`（不用 `auto_review` 或 `guardian_subagent`），`ephemeral` 为 false，`serviceName` 为 `agentrelay`。**不传 `sandbox`，`turn/start` 也不传 `sandboxPolicy`**：实测两者会覆盖权限配置，使凭据 deny 失效。`thread/start` 响应中的 `sandbox` 应为由权限配置推导出的 `workspaceWrite`，`writableRoots` 与权限配置里去掉副本本身后的可写项一致（副本是进程 cwd，实测不在列表里），不一致时这一轮不启动。接着做和重放时调用 `thread/resume`，参数相同。线程记录写在共用的 `~/.codex` 中，所以这些任务会出现在用户自己的 Codex 历史里。
- **确认请求。** 实测 `approvalPolicy=untrusted` 下，每条 shell 命令都会发 `item/commandExecution/requestApproval`，包括只读命令，参数含 `command`、`cwd`、`commandActions`。后台收到它、`item/fileChange/requestApproval` 或 `item/permissions/requestApproval` 后，组装 `Action` 交给 `Policy`：
  - 直接做：回复 `accept`，命令在沙箱内运行。
  - 不做：回复 `decline`。实测模型会跳过这一步继续其余工作。
  - 先问你，这一回合还没有放行，也没有待确认请求：创建确认请求并发出确认卡片，保持这个 JSON-RPC 请求未回复，本轮的运行时长和无输出计时都暂停。本人同意回 `accept` 并写入本轮放行，不同意或超时回 `decline`，并像 Kiro 一样用 `turn/steer` 告诉模型「主人没有同意：<动作>。跳过这一步，完成其余工作，并在结果里说明哪一步没做。」；停止任务时回 `cancel`。实测不回复时 Codex 不会自己超时，期限完全由 AgentRelay 计时。
  - 先问你，这一回合已有待确认请求（包括子 agent 线程发来的）：放进这个运行的等待队列，不回复，也不发卡片；前一个决定后，按到达顺序逐个重新判定。等待队列只在内存里，重启时随运行一起中断。
  - 先问你，这一回合已放行：直接回 `accept`，审计记为「本轮已同意」。
  - 推送和开 PR：被同意或这一回合已放行时，先交给 `PushProxy` 执行，再回 `decline`，Codex 自己不推送。确认请求挂起期间，先用 `turn/steer` 把执行结果作为一条消息加进当前回合，再回 `decline`；实测模型会在同一回合里如实报告结果（P11）。`turn/steer` 失败时，结果写在任务卡片上，并放进这个任务下一轮的 prompt。
  - 停止任务时，等待队列里的请求一并回 `cancel`。
  - `item/permissions/requestApproval` 申请的是额外的沙箱权限，`Policy` 一律判为「不做」，回复不授予任何权限。命令确认请求的 `kind` 为 `writeStdin`（向已在运行的终端写输入）时按「无法判定」处理。
  - 不使用 `acceptForSession`、`acceptWithExecpolicyAmendment`、`applyNetworkPolicyAmendment`。
- **子 agent 和内置 MCP。** 实测子 agent 线程（不同的 `threadId`）的命令同样以 `requestApproval` 发给客户端，并在同一沙箱内运行，所以不需要关闭子 agent。内置 MCP 在用户 MCP 全部关闭后没有可调用的外部服务；`config/read` 的核对是这一点的依据。
- **不经确认执行的动作。** 实测 `untrusted` 下 `apply_patch` 改可写范围内的文件也发 `item/fileChange/requestApproval`，没有观察到不发确认请求就执行的动作。为防万一，后台对没有对应确认请求的 `item/completed` 补记 `action_judged`，决定来源为 `executor_auto`。
- **事件映射。** 每收到 app-server 的一条通知就更新这一轮的最近输出时间。`item/started` 中 `commandExecution` 映射为「在跑 <程序 子命令>」，`fileChange` 映射为「改了 N 个文件」；`item/completed` 中命令的退出码用于卡片的测试结果；`agentMessage` 的最终文本为完整回复；`turn/completed` 的 `status` 为 `completed`、`interrupted` 或 `failed`，结合进程退出状态确定本轮结果。启动前用 `account/read` 检查登录，`account` 为空时不启动；回合因 `codexErrorInfo.httpConnectionFailed.httpStatusCode` 为 401 失败时记为「需要你回到电脑前」（P41）。按行读取，单行有大小上限。
- **取消。** 实测 `turn/interrupt` 立即返回 `interrupted`，但正在运行的命令进程不会结束，关闭 app-server 后才消失。所以取消顺序固定为：`turn/interrupt`，等待 `turn/completed`，关闭 stdin 并结束 app-server 进程，回收残留的子孙进程。
- **实现细节（任务 8）。** 关闭的是功能开关 `features.hooks`、`features.plugins`、`features.apps`、`features.browser_use`、`features.computer_use`、`features.image_generation`、`features.memories`，在 `config/read` 的 `config.features` 里核对；顶层的 `hooks`、`plugins` 是用户的定义表，不是开关。用户配置里已删除、但缓存里还在的 MCP 名字会使 `mcp_servers.<名字>.enabled=false` 让 app-server 起不来，这时清空名字重启一次。`.codex/` 的基线检查在 `project` 层都带 `disabledReason` 时只记录，否则都做（没有 `project` 层也做）。同一次运行的确认请求按到达顺序逐个判定，前一个在等本人时，之后的请求（包括会直接做的）也等它。实测 `fileChange` 的 `item/started` 先于 `item/fileChange/requestApproval` 到达，`item/completed` 在回复之后。`mcpServer/elicitation/request` 回 `cancel`；`item/tool/requestUserInput`、`item/tool/call`、`account/chatgptAuthTokens/refresh`、`attestation/generate`、旧版审批和未知方法当场回 JSON-RPC 错误，不让回合挂住。单行上限 8 MiB：超长的通知跳过，超长的请求或响应按协议错误结束这一轮。取消时 `turn/start` 还没返回的，先等它返回拿到回合 ID 再中断；关闭 stdin 后最多等 10 秒让 app-server 自己退出（它退出时写线程记录），再发信号。未登录时回合失败前有约 10 条 `Reconnecting… n/5` 的 `error` 通知；`codexErrorInfo` 的字符串变体 `unauthorized` 同样映射为 `login_expired`。`view_image`（`imageView` 条目）由 app-server 进程自己读文件，不发确认请求、不在沙箱里，所以关闭这个工具（键名在实现时核对；关不掉时写进已知边界），本人发来的图片由 AgentRelay 作为 `localImage` 输入交给 Codex（见「附件」）。
- **契约测试。** 在任务 8 中对锁定版本录制脱敏后的真实交互夹具（合成仓库、合成内容），覆盖：确认请求的 accept、decline、cancel 和不回复；同一回合两个确认请求，第二个在第一个决定前保持未回复；`turn/interrupt` 加进程回收；`thread/resume`；子 agent 的确认请求；`config/read` 核对不一致时拒绝启动；`thread/start` 响应的沙箱与配置不一致时拒绝启动；推送请求先 `turn/steer` 告诉模型结果、再 `decline`。版本变化时重跑，全部通过才加入已验证列表。

## 任务、确认和卡片

### 三层对象

- **任务**（`#编号`）：一份副本（`git` 工作区时还有一个分支）、一个执行器会话，绑定接单时的工作区（`task.workspace_id`）。编号全局递增，从 1 开始，两个渠道共用。来源为私聊消息，或 `/use` 接手的会话（见「接手 IDE 会话和 IDE 完成推送」）。
- **轮次**：本人发的一条消息，首条消息、一次接着做或一条排队的消息。每个轮次有一张任务卡片。同一个任务同一时刻最多一个进行中的轮次，其余的排队。
- **运行**：一次执行器进程。通常一个轮次一次运行；Kiro 被「先问你」拦下后，确认后的继续是同一轮次里的新运行；重启后的重放也是同一轮次里的新运行。同一个任务同一时刻最多一个 `pending` 或 `running` 的运行。

另有每个绑定私聊一条的**私聊状态**（`chat_state`）：当前任务、「下一条开新任务」标记、当前工作区、`/list` 的编号缓存。两个渠道的私聊各记各的。

### 当前任务和当前工作区

和旧桥接一样，消息默认接着当前任务做（R5.6）：

- 新任务建好后成为当前任务。长按某个任务的卡片、完成提醒或续页回复、`/use` 接手会话，都把那个任务设为当前任务。
- `/new` 设置「下一条开新任务」标记，下一条消息开新任务并清掉标记；标记用条件更新消费，同时到达的两条消息只有一条开新任务，另一条接着这个新任务排队。`/new 内容` 不设标记，直接用这段内容开新任务。
- `/ws <编号或名字>` 切换当前工作区，同时设置「下一条开新任务」标记，因为当前任务属于原来的工作区；切到当前就在的工作区也设标记。引用卡片或 `#n` 指定任务的消息不消费标记。正在运行和排队的轮次照旧在原工作区做完。
- 当前任务的工作区已被移除时，新消息不接着做，回复说明并提示用 `/new`。当前工作区被移除时，`chat_state.current_workspace_id` 改为剩下的第一个工作区并设置「下一条开新任务」标记，下一条消息的回复里说明。
- 旧桥接的 `/ws` 是全局切换；这里每个私聊各记各的。群聊绑定工作区不做。

### 入站路由

`IMAdapter` 只把已绑定本人私聊的事件交给 `Router`，其余事件在适配器内丢弃并计数。`Router` 先在同一事务内写入去重键（R7.1），再按顺序匹配。`/` 开头的指令只认下表列出的词，后面是空格或结尾；其他以 `/` 开头的文字（例如一个路径）按普通文本处理。指令词比较时忽略首尾空白和结尾的句号、感叹号，`/` 指令不分大小写。引用确认卡片或冲突卡片回复其他内容，按接着那个任务处理。按钮回调核对私聊 ID 必须与绑定相同（Lark 回调只给 `open_chat_id`，会话类型可以为空），群聊丢弃。

| 输入 | 动作 |
| --- | --- |
| 卡片按钮回调（Lark，带按钮的钉钉） | 确认请求的决定；放回、先不放；冲突的选择；停止；验通 |
| 机器人菜单事件（Lark，可选） | `list`、`status`、`new` 分别等同 `/list`、`/status`、`/new` |
| `/new`；`/new 内容` | 下一条开新任务；立即开新任务 |
| `/ws`；`/ws <编号或名字>` | 列出工作区；切换当前工作区（R5.11） |
| `/list`；`/use <编号>` | 列出会话；接手会话（R9.1、R9.2） |
| `/status` | 回复状态（R5.12） |
| `/pause`；`/resume` | 暂停或恢复接单（R10.1） |
| 「帮助」；`/help` | 回复帮助文案（R5.9） |
| 引用确认卡片回复「同意」「不同意」；「同意 #n」「不同意 #n」 | 确认请求的决定 |
| 引用任务卡片、完成提醒或续页回复「放回」「先不放」「撤回」；「#n 放回」「#n 撤回」 | `plain` 工作区：放回或撤回（R5.10）；`git` 工作区：回复合并命令 |
| 引用冲突卡片回复「都用 AI 的」「都保留我的」（撤回时为「都恢复」「都保留现在的」） | 冲突的选择 |
| 「停止」；引用任务卡片、完成提醒或续页回复「停止」；「停止 #n」 | 停止（R5.7） |
| 上面这些指令词单独出现，没有引用、也没有 `#n`，定位不到任务或卡片 | 回复正确的用法，不建任务，也不接着当前任务（「停止」除外，它按 R5.7 停当前任务） |
| 引用 IDE 完成推送的消息回复其他内容 | 等同对这个会话 `/use`，回复内容作为第一轮（R9.3） |
| 「#n 都用 AI 的」「#n 都保留我的」「#n 都恢复」「#n 都保留现在的」 | 冲突的选择（钉钉拿不到引用时） |
| 引用任务卡片回复「同意」「不同意」 | 这个任务当前的待确认请求 |
| 单独的「#n」 | 回复用法 |
| 引用任务卡片、完成提醒或续页回复其他内容；「#n 内容」 | 接着那个任务，并设为当前任务 |
| 其他文本或附件 | 私聊没有当前任务、或有「下一条开新任务」标记时开新任务；否则接着当前任务 |

会新建任务或轮次的输入（最后三行、`/new 内容`、`/use`）先检查接单开关（R10.1），再检查这条线路是否暂停（R4.3）；任一处于暂停时回复一句说明，`inbound_event.result` 记为 `refused`，不建任务。平台重投同一事件时去重键已存在，沿用 `refused`，恢复后也不会变成任务。

### 状态

轮次状态：`queued → accepted → running ⇄ waiting_approval → done | not_done | needs_owner`，`not_done` 细分原因 `failed`、`timed_out`、`cancelled`、`interrupted`、`invalid_config`（重启时 `pending` 运行的绑定或执行器配置已失效）。排队的轮次被停止时直接 `queued → not_done(cancelled)`。重启时进行中的轮次可以回到 `queued` 一次（见「重启恢复」）。

运行状态：`pending → running → succeeded | failed | timed_out | cancelled | interrupted | paused_for_approval`（最后一种只出现在 Kiro）。

确认请求状态：`pending → approved | declined | expired`，`expired` 记录来源 `timeout`、`stop`、`restart`。

任务的放回状态 `task.put_back_state`（只用于 `plain` 工作区，挂在任务上，因为待放回的改动是整个任务累计的）：`none`（没有改动）、`offered → requested → done | partly_done`，或 `offered → not_now`，`not_now` 之后仍可回到 `requested`。放回记录状态：`writing → waiting_choice → done`，另有 `rolled_back`（重启时恢复原样）、`failed`；`rolled_back` 和 `failed` 之后，任务的放回状态退回 `offered`。

代为执行记录 `proxy_action` 的状态：`running → succeeded | failed`，重启时为 `running` 的记为 `unknown`。

- **新任务**：事务内分配编号，插入任务（`workspace_id` 为私聊当前工作区）、轮次（`accepted`）和运行（`pending`），把它设为私聊的当前任务，提交后立即启动。不同任务之间不设并发上限，不排队。
- **接着做和排队**：事务内先插入 `accepted` 轮次；任务已有进行中的轮次时，`round` 上的部分唯一索引使插入失败，改为插入 `queued` 轮次，按到达顺序排在后面，并发一张「排队中」的任务卡片。不回复「还在做」。一个轮次结束（任何终态）时，同一事务内把这个任务最早的 `queued` 轮次条件更新为 `accepted` 并插入运行；线路暂停时不提升，等线路恢复。
- **领取**：`UPDATE run SET state='running', pid=?, started_at=? WHERE id=? AND state='pending'`，影响行数为 1 才启动进程。
- **计时**：轮次记录运行总时长 `active_ms` 和最近输出时间 `last_output_at`。总时长只在有运行处于 `running`、并且执行器没有停在待确认请求上时累加：Codex 回合停在待确认请求上（包括等待队列里还有请求）时不计；Kiro 创建确认请求之后，模型仍在跑、直到结束这一轮的时间照常计；Kiro 两次运行之间等确认时没有运行，自然不计。执行器每输出一行（Kiro 的 stream-json 行，Codex 的 app-server 通知）就更新 `last_output_at`；从待确认请求恢复、启动新运行时也重置为当前时间。连续 30 分钟没有输出，或总时长超过 6 小时，按停止路径结束，原因为 `timed_out`（R5.3）。已知代价：一条命令自己连续 30 分钟不输出、执行器在这期间也不发事件时，同样按卡住处理。实现上 `last_output_at` 同时是当前这一段计时的起点：每行输出把上次起点到现在计入 `active_ms`，并把起点移到现在；停在待确认上（调度器调用「进入等待确认」）或运行结束时计入并置空，离开等待和领取时置为当前时间。重启时丢掉最后一次输出之后的时间，重放沿用已有的 `active_ms`。
- **确认请求**：`Policy` 返回「先问你」时，按顺序处理：这一轮已放行（`round.grant_approval_id` 不为空）时直接放行，推送和开 PR 交给 `PushProxy`；这一轮已有 `pending` 的确认请求时，Codex 放进等待队列，Kiro 拦截并要求结束这一轮；否则事务内插入确认请求（`expires_at = now + 30 分钟`）、把轮次置为 `waiting_approval`、登记确认卡片待发送，并写审计。`approval` 上 `(round_id) WHERE state='pending'` 的部分唯一索引保证一轮最多一个待确认请求；一个任务同时只有一个进行中的轮次，所以一个任务同时最多一个。
- **决定**：按钮、回复、超时任务、停止和重启都用同一条条件更新：`UPDATE approval SET state=?, decided_at=?, source=? WHERE id=? AND state='pending'`，影响行数为 1 的那一方生效。生效方在同一事务内：同意时写 `round.grant_approval_id`（本轮放行）；Codex 记录待回复的决定；Kiro 插入继续用的运行（`approval_id` 唯一）。之后才发请求或启动进程。
- **本轮放行**：`round.grant_approval_id` 只对这一轮有效，Kiro 的继续运行和这一轮之后的运行、Codex 同一回合里的后续请求都按它放行。下一轮（包括排队的下一条消息）重新确认。放行不改变「不做」的判定，也不放开沙箱。重放的轮次清掉本轮放行，重新确认。不同意或超时只针对那一个动作，不写放行。
- **停止**（R5.7）：解析目标任务，事务内写 `cancel_requested_at`；这个任务 `queued` 的轮次置为 `not_done(cancelled)`；`pending` 运行直接置为 `cancelled`；待确认请求置为 `expired(stop)`；`running` 运行交给执行器取消，进程全部回收后置为 `cancelled`。随后更新涉及的每张任务卡片，回复本人「#n 已停下。改动留在副本里，没有放回。还在做：#a、#b。」，`git` 工作区时写明分支，取消了排队的消息时写明条数。没有可停的任务时回复「现在没有在跑的任务」。停止或超时请求之后，运行一律记为 `cancelled`（超时为 `timed_out`），即使执行器报告成功，所以不会自动提交。超时只结束这一轮，不取消排队的轮次。轮次结束时仍为 `pending` 的确认请求记为 `expired(stop)`。

### 卡片

| 卡片 | 何时发 | 内容 |
| --- | --- | --- |
| 任务卡片 | 每个轮次一张，回复在本人消息下面 | 排队中：排在 #n 正在做的那一轮之后；正在做：最近 4 步（第一步写「在副本里做」，接着做的轮次写「接着 #n 做 · 同一份副本」），等你确认时显示要确认的事，Lark 和带按钮的钉钉带「停止」按钮；做完了：AI 的最终回复（第一页），新建、修改、删除的文件清单（删除在最前、标红，超过 5 个时显示数量）；`plain` 工作区带「放回我的文件夹」「先不放」按钮（没有按钮的钉钉为长按回复的提示），放回后改为几点已放回；`git` 工作区为分支、本地提交数、增删行数、测试结果、代为推送和开 PR 的结果和合并命令；没做完：一句原因、改动是否留在副本里和下一步；需要你回到电脑前：引导本人双击 AgentRelay。底部小字为本轮用时，Kiro 另加 credits |
| 续页 | 最终回复超过一页时，紧接着任务卡片另发 | 回复的后续部分，标「#n 续 k/m」；长按续页回复等同于引用它所属任务的卡片 |
| 冲突卡片 | 放回或撤回遇到工作区里被改过的文件时，另发新消息 | 文件清单（超过 5 个时显示数量）和各自在电脑上被改的时间；Lark 和带按钮的钉钉两个按钮「都用 AI 改的」「都保留我的」（撤回时为「都恢复」「都保留现在的」），没有按钮的钉钉写回复格式；选完后改为结果 |
| 验通卡片 | 引导验通时 | 见「验通」 |
| 确认卡片 | 每个确认请求一张，另发新消息 | 要做什么、影响、命中的规则、30 分钟期限，以及「同意后，这一轮里其他需要确认的动作也会直接做」；代为执行的推送写明实际要推的分支和远端；Lark 和带按钮的钉钉带同意和不同意按钮，没有按钮的钉钉写「长按回复同意或不同意」；决定后改为谁在几点同意或不同意 |
| 完成提醒 | 轮次从开始到结束超过 1 分钟（墙钟时间，含等确认）且不是本人停止时，另发一行 | 「#n 做完了：<结论一句>」或「#n 没做完：<原因>」；长按回复等同于引用它所属任务的卡片 |
| IDE 完成推送 | 见「接手 IDE 会话和 IDE 完成推送」 | 「IDE 里的「<会话标题>」做完了：<结论>」 |
| 文本回复 | 停止、放回、撤回、帮助、欢迎语、私聊指令（`/status`、`/ws`、`/list`、`/use`、`/pause`、`/resume`）、线路暂停或暂停接单时收到的消息、运行状态通知 | 按 `interaction-v4.html` 的文案；本文件新增的指令按 requirements 中的说明 |

- **测试结果**取自本轮实际运行的命令：最后一条识别为测试的命令（`go test`、`npm test`、`pytest`、`make test` 等）的退出码，没有识别到测试命令时不显示这一行。整条命令的退出码不能代表测试命令时（测试命令后面还接了别的命令，或在 `if`、循环里），记为「看不出」。
- **需要你回到电脑前**：执行器登录失效、CLI 版本不在已验证列表、钩子自检或配置检查失败时使用。线路进入暂停，之后本人再发新任务或接着做只回一句「<原因>还没恢复，这条也处理不了。回到电脑后双击 AgentRelay，按页面提示处理。」，不建任务。
- **完整回复。** 和旧桥接一样，AI 的最终回复完整发回。先取出单独成行的 `【图片】/…`、`【文件】/…`（见「附件」），其余正文转成卡片的 Markdown，按行切成页：每页不超过 5000 字（旧桥接的分页长度），同时保证 Lark 卡片请求体不超过 30KB；钉钉卡片的长度上限待实测。第一页放在任务卡片里，其余作为续页依次发出，发送带重试。每页发出前做凭据筛查：私钥块、常见令牌格式（`ghp_`、`github_pat_`、`AKIA`、`sk-`、`xox` 等）、JWT，以及 AgentRelay 钥匙串里应用密钥的原值，替换为「[已隐藏]」。原始工具输出和日志不发。
- **投递。** 每张卡片有期望修订号和已发修订号，同一张卡片的更新串行执行，进度更新至少间隔 1 秒，Lark 每秒不超过 5 次，终态更新优先并覆盖排队中的进度更新。卡片内容经过长度限制和凭据筛查。续页、完成提醒和 IDE 完成推送的消息也记入 `card` 表，以便引用回复时定位。
- **实现细节（任务 12）。** 整段回复先做凭据筛查再分页，每页发出前再筛一遍（私钥块跨页时，后一页认不出）。Lark 一个 markdown 组件最多 4 个表格，分页也按它切；请求体按 28KB 规划、30KB 检查；第一页和任务卡片的其他内容共用这个上限，并给之后的放回结果留余量；续页从 2 编号（「#n 续 k/m」，m 为总页数），一个回复最多 20 页。`card.delivery_state` 取 `pending`、`sent`、`retrying`、`failed`、`unknown`、`expired`；`card.content` 存已筛查的视图和幂等键等投递元数据。Lark 往同一个私聊发新消息也按每秒 5 条限。Lark 的 uuid 只在一小时内去重，离首次尝试超过 50 分钟仍不确定时记 `unknown`、不再重发；钉钉按 `cardBizId` 先更新对账，再用同一标识重发。按钮 value 的键名：确认卡片 `approval_id` 加 `decision`（`approve`、`decline`），放回按钮 `task_id`、`round_id` 加 `action`（`put_back`、`not_now`），停止按钮 `task_id` 加 `action: stop`，冲突卡片 `put_back_id` 加 `choice`（`ai`、`mine`），验通卡片 `verify_id`。确认卡片的标题带上要做的事（「等你确认：<摘要>」，Lark 的 `config.summary` 相同），锁屏通知里看得到。超过 14 天的卡片只在放回、决定、轮次结束这类结果更新失败时改发文本，置灰旧按钮的更新失败不补发。原型里没有的文本回复（`/status`、`/ws`、`/pause`、各种拒绝）的措辞列在 `internal/card/testdata/replies-*.txt`。钉钉卡片的 markdown 能力（颜色、转义、换行）未实测（P33 同组），删除先只加粗。

### 附件

对应 R5.14。

- **收件目录。** 每个任务一个 `inbox/<编号>/`，在应用数据目录里、副本之外，所以不会被放回，也不会进 `git` 任务的自动提交。对本任务的 AI 只读（沙箱、Kiro 权限规则、Codex 权限配置和 `Policy` 四处一致），其他任务读不到。副本清理时一起删除。
- **实现细节（任务 13）。** 收到带附件的消息时，在路由之前下载到暂存目录 `incoming/<随机名>/`（这时还不知道接着哪个任务），暂存清单和轮次在同一个事务里记在 `round.attachments`，这一轮第一次运行启动前移进 `inbox/<编号>/`；暂存目录 7 天后清理。上限：Lark 图片 10MB、文件 30MB，钉钉图片和文件 20MB，两个方向都用，均待实测（P28、P32）；平台报了大小时超过就不下载。拒收的附件回复本人（名字和原因），并写进 prompt「主人发来的文件没有收到：<名字>（<原因>）」，`attachment` 记 `refused`。发回：一次最多 20 个文件，只有「做完了」的轮次发；前 8000 字节有 NUL 或不是合法 UTF-8 的按二进制，只看文件名；文件作为任务卡片平台消息下面的回复发出，卡片还没投递时作为新消息。Codex 关闭 `features.view_image`（0.174.0 默认开），本人的图片作为 `localImage` 跟在文字后面，只接受本任务收件目录里的路径。两个执行器都在给模型的说明里写明发回文件的写法（Kiro 的 agent `prompt`，Codex 的 `developerInstructions`）：「要发回图片或文件时，在回复里单独一行写【图片】/绝对路径 或【文件】/绝对路径，只能是副本或收件目录里的文件」。
- **收。** 收到图片或文件后，`Attachments` 按平台接口下载（见「平台接入与验通」），存为 `inbox/<编号>/<轮次>-<序号>-<文件名>`；文件名只保留安全字符，超过大小上限（数值待实测后确定）的不下载，回复说明。下载在轮次启动前完成，prompt 末尾加「主人发来了文件：<绝对路径>（只读）」。只有附件、没有文字时，prompt 为「主人发来了附件，请查看并说明内容」（与旧桥接相同），按 R5.6 接着当前任务或开新任务。还没分配编号的新任务先存进临时目录，任务建好后移进去。
- **发。** AI 的最终回复里单独一行写 `【图片】/绝对路径` 或 `【文件】/绝对路径`。`Attachments` 逐个核对：路径是绝对路径，清理后落在本任务副本或收件目录内；从这个根目录起每一级都用 lstat，任何一级是符号链接就拒绝；最后一级是普通文件（不是 FIFO、设备文件等）；不超过平台的大小上限（Lark 图片 10MB、文件 30MB 按开放平台文档，待实测；钉钉待实测）；文件名不在凭据名单里（`.env`、`.env.*`、`*.pem`、`*.key`、`*.p12`、`id_*`、`.netrc`、`credentials` 等）；文本文件再用回复正文的凭据筛查规则扫一遍内容，命中就不发，二进制文件只按文件名判断。用 `O_NOFOLLOW` 打开后再核对一次与 lstat 的是同一个文件，然后上传，作为任务卡片下面的回复发出。没通过的不发，在卡片上列为「没有发送：<文件名>：<原因>」。每个文件写一条 `attachment` 记录和审计 `file_sent`（只记种类和大小，不记文件名）。

### 重启恢复

和旧桥接一样，重启后自动接着做；这里加了「同一轮最多重放一次」。重启先核对受管进程身份（PID 加进程启动时间），清理确认已不属于本实例的残留执行进程，再处理持久状态：

- `pending` 运行：轮次的绑定和执行器配置仍有效时启动一次；无效时运行记为 `cancelled`，轮次记为 `not_done(invalid_config)`，卡片说明「线路配置变了，这条没有做，可以长按回复再发一次」。配置有效性检查也覆盖被提升的重放运行，无效时同一任务后面的排队轮次依次同样结束。
- 停止进行中的轮次在重启时按停止原因结束，不重放。重放 prompt 为重启提示加两个换行再加原 prompt；这一轮有结果不明的代为执行时，提示后面再加「上次的推送结果不明。」。
- `running` 运行：记为 `interrupted`。所属轮次（`running` 或 `waiting_approval`，包括 Kiro 停在 `paused_for_approval` 的）在 `round.replay_count = 0` 时回到 `queued`，`replay_count` 置为 1，清掉本轮放行；它的 ID 比这个任务其他排队的轮次小，所以排在最前，随即被提升并启动。重放的 prompt 为原 prompt（轮次没结束，`round.prompt` 还在）前加一句「上次执行被重启打断了，先看已经做到哪，再接着做完。」，用原会话续接：Kiro 用 `--resume-id`，Codex 用 `thread/resume`；续接失败时在同一份副本上开新会话，卡片注明「原会话无法恢复，已在同一份副本上重新开始」。`replay_count` 已为 1 的轮次记为 `not_done(interrupted)`，卡片提示「可以长按回复接着做」。
- `pending` 确认请求：置为 `expired(restart)`，确认卡片改为「已失效」，之后的点击和回复只返回这个状态。AI 在重放中需要时会重新申请。
- `queued` 和 `accepted` 的轮次保留，按顺序执行。
- `running` 的代为执行：记为 `unknown`，不重试；重放的 prompt 里告诉 AI「上次的推送结果不明」。
- 放回：按「工作区和副本」中「中途重启」的规则处理，`waiting_choice` 的放回保留，冲突卡片上的按钮继续有效。
- 未完成的卡片投递按原标识重试，不新建卡片，不重新执行。

恢复完成后，按「接单开关和运行状态通知」发「恢复在线」，写明重新入队的轮次数。

## 接手 IDE 会话和 IDE 完成推送

对应 R9，由 `IDESessions` 实现。AgentRelay 只读用户的会话记录，读取在沙箱外由后台完成；会话内容只用于续接，除标题和结论外不发到 IM。

- **列出（`/list`）。** 列出哪种会话跟这个私聊所选的执行器一致。Kiro：和旧桥接一样，读 `~/.kiro/sessions/*/<会话>/session.json`，取 `workspacePaths` 含任一已添加工作区真实路径的会话，按 `messages.jsonl`（没有时按 `session.json`）的修改时间倒序取 10 个，标题取 `title`。这套目录和字段来自旧桥接对 Kiro IDE 的实际使用，IDE 版本变化后须重新核对。Codex：调用 app-server 的 `thread/list`，`cwd` 传已添加工作区的真实路径，标题取 `name`，为空时取 `preview` 的开头，不解析会话文件（P34）。编号和会话 ID 的对应存进 `chat_state` 的 `/list` 缓存；`/use` 的编号不在缓存里时，提示先发 `/list`。
- **接手（`/use <编号>`）。**
  1. 会话的工作目录必须是已添加的工作区（取 `workspacePaths` 里第一个匹配的）；不是时回复「先在引导页添加 <目录名>」，不建任务。
  2. Kiro：把这个会话的目录复制进专属 `KIRO_HOME` 的会话目录。原会话不动，所以不涉及 IDE 的会话租约，IDE 里也看不到手机上的后续对话。会话目录为 `sessions/<cwd 真实路径 SHA-256 的前 16 位>/<会话 ID>/`，复制到专属 `KIRO_HOME` 的 `sessions/<副本路径的哈希>/<会话 ID>/`，会话 ID 不变（P35）。
  3. 建一个新任务（来源 `session_import`，工作区为第 1 步匹配到的那个），设为当前任务，回复「已接手「<标题>」，#n。发消息接着做。」。接着做的第一轮在该工作区的副本里用 `--resume-id <复制后的会话>` 运行，prompt 前加一句「你现在在副本 <路径> 里工作，不要改原来的目录」。原会话里出现的工作区绝对路径，AI 照着写会被 `Policy`（「不做」）和沙箱挡住。
  4. 实测复制来的会话在副本目录里用 `--resume-id` 续接成功（用 kiro-cli 建的会话测试，IDE 建的会话待实测）。续接失败时开新会话，prompt 前附上原会话最后 3 轮里用户和助手的文字（不含工具输出，有长度上限），卡片注明「原会话没法直接续上，已把最近几轮的内容带过去」。
  5. Codex：直接 `thread/resume` 原线程会把手机上的对话写进用户自己的线程，所以同样先复制。用 `thread/fork` 带副本的 `cwd` 复制线程，原线程不变（P37）；分叉存在时用户删不掉原线程（P37），所以副本清理时用 `thread/delete` 删掉 AgentRelay 的分叉，引导页的详细信息说明这一点。`thread/fork` 失败时按第 4 步退回新会话。
  6. 每次接手写一条 `session_import` 和审计 `session_imported`。暂停接单时按 R10.1 回复。
- **IDE 完成推送（R9.3）。** 可选，默认关，在引导页开启，只对 Kiro IDE 有效。
  - **实现细节（任务 18）。** 副本路径要等任务有编号才知道，所以 Kiro 会话先复制到临时目录，建好任务后再搬进 `sessions/<副本路径的哈希>/<会话 ID>/`；同一个会话已在专属 `KIRO_HOME` 里有一份时（第二次接手、回复 IDE 推送），按续不上处理（新会话加最后 3 轮），因为两份同 ID 时 `--resume-id` 选哪一份没有实测。Codex 的 `thread/fork` 先带 `<应用数据目录>/ide-import` 作 `cwd`，第一轮 `thread/resume` 时再带副本的 `cwd`；`thread/list` 显式传 `sourceKinds`（默认只有交互来源）。只推送已添加工作区里的会话；每个工作区一份的钩子也会在本人自己在那里用 kiro-cli 时触发，能否区分属于 P39，未测。关闭时 `.git/info/exclude` 里本人自己写过的同一行也会被删掉（分不出是谁写的）。`/list`、`/use` 的拒绝回复由 `IDESessions` 写，IDE 完成推送是 `Notifier` 的第八种意图。
  - **钩子放在哪。** kiro.dev 文档写明全局钩子目录 `~/.kiro/hooks/` 用于 CLI V3（[Kiro Hooks](https://kiro.dev/docs/hooks/)），没有写 IDE 是否加载它，待实测。旧桥接起初用全局钩子 `~/.kiro/hooks/lark-notify.json`，因为一个窗口多个根会触发多次，后来改成每个工作区一份并按「会话 + 回复内容」去重。IDE 会加载全局钩子时，开启后写一份 `~/.kiro/hooks/agentrelay-ide-done.json`；它也会在用户自己的 kiro-cli V3 会话里触发，`ide-notify` 按会话记录判断是不是 IDE 会话，判断方式待实测。AgentRelay 自己的 kiro-cli 用专属 `KIRO_HOME`，不加载这份钩子。IDE 不加载全局钩子时，给每个已添加的工作区写一份 `<工作区>/.kiro/hooks/agentrelay-ide-done.json`：开启前引导页列出要写的每个文件夹和文件，本人确认后才写；`git` 仓库同时在 `.git/info/exclude` 加一行，不进提交，`git` 副本基于提交创建，所以没有这个文件；`plain` 副本复制时跳过它。之后添加的工作区，引导页同样先问再写。
  - **钩子内容。** `{"version": "v1", "hooks": [{"name": "agentrelay-ide-done", "trigger": "Stop", "action": {"type": "command", "command": "'<应用实际位置>/Contents/MacOS/agentrelay' ide-notify"}, "timeout": 10}]}`。应用移动后重新生成。
  - **`agentrelay ide-notify`。** 读 stdin 的事件（IDE 给出哪些字段，例如会话 ID、`cwd`，待实测），经 `control.sock` 交给后台后立即退出，不阻塞 IDE。后台按会话 ID 找 `session.json` 和最后一条助手回复；拿不到会话 ID 时按 `cwd` 找最近更新的会话（与旧桥接相同）。
  - **去重和发送。** 去重键为会话 ID 加回复内容的 SHA-256，`ide_notice.dedup_key` 唯一，所以一个窗口多个根触发多次也只发一条。发到通知私聊：「IDE 里的「<标题>」做完了：<结论>」，结论是最后一条助手回复，按「卡片」中完整回复的规则分页和筛查。消息记入 `card` 表。本人长按这条消息回复，等同于对这个会话 `/use`，回复内容作为第一轮。
  - **关闭。** 删除 AgentRelay 写过的钩子文件和 `.git/info/exclude` 里它加的那一行，别的内容不动。
  - **边界。** `control.sock` 拒绝受管执行器的进程树，所以 AI 伪造不了这类通知。同一 macOS 用户下的其他程序能连 `control.sock`，可以伪造一条推送，但只能发到本人私聊，与这台 Mac 的用户权限相当。

## 接单开关和运行状态通知

对应 R10，由 `Ops` 实现，参考旧桥接的 `remote_enabled` 和运维线程。

- **接单开关（R10.1）。** `intake_state` 只有一行：`open` 或 `paused`，带更新时间和来源（引导页或 `/pause`、`/resume`）。引导页「已配置」视图的开关和私聊指令写的是同一行，两个渠道同时生效，重启后保持。`Router` 在会新建任务或轮次的输入之前检查它（见「入站路由」）；正在运行和已排队的轮次不受影响。切换时写审计 `intake_paused`、`intake_resumed`。它与线路暂停是两回事：线路暂停是系统按线路自动设的，接单开关是本人手动的。
- **心跳（R10.2）。** 后台每分钟写一次 `ops_state.heartbeat_at`。启动时、以及每次写之前，发现距上次超过 5 分钟（后台停过或电脑睡过），就向通知私聊发一次「恢复在线：中断了 <时长>，<k> 个轮次已自动重新入队」，然后再写新的心跳。
- **依赖检查（R10.3）。** 每 10 分钟检查一次：每个生效执行器配置的 CLI 真实路径存在、可执行，版本仍在已验证列表；有 `git` 工作区时 git 可用（检测方式同引导页，不触发安装弹窗）；`gh` 缺失只影响开 PR，只在卡片上退回链接，不提醒、不暂停线路。把缺失项排序后的组合记为 `ops_state.missing_key`：组合变化且不为空时立即提醒，受影响的线路按 `dependency_missing` 暂停；变为空时提醒一次「已恢复」，这些线路自动回到 `active`。提醒里写明程序可能被安全软件隔离，请先联系安全团队，不要自己重装绕过（与旧桥接相同）。
- **每日状态（R10.4）。** 可选，默认关。开启后每天 9 点后的第一次检查时发一次（与旧桥接相同）：过去 24 小时的任务数、Kiro credits 合计、各线路和依赖的状态。`ops_state` 记上次发送日期，避免重启后重发。
- **通知私聊。** R9.3 和本节的通知都发到引导页选定的通知私聊，默认第一条配置完成的线路的私聊。
- **实现细节（任务 19）。** git 缺失影响所有线路；版本不在已验证列表也算缺失；按 `dependency_missing` 暂停的只是当时还 `active` 的线路，已因其他原因暂停的保持原因。每次检查都恢复原因为 `dependency_missing`、依赖已经都在的线路（包括执行器运行时自己报的），恢复时由调度器启动排队的轮次。没有通知私聊时不记录组合，等有了再提醒。「恢复在线」里的轮次数是这次启动重新入队的轮次，电脑只是睡过时为 0，第一次启动不提醒。每日状态在依赖检查时发（后台启动时也查一次），任务数按创建时间、credits 按 Kiro 运行结束时间统计过去 24 小时；日期先写后发，最多丢一次，不会发两次。`Ops` 的通知用 `Notifier` 的 `ReplyNotice`，文本由 `Ops` 写。

## 审计

审计表只追加，不更新：表上设触发器，拒绝 `UPDATE`。保留 90 天，后台每天删除过期的整行。每条记录包含：时间、事件类型、来源渠道、绑定 ID、任务编号、轮次和运行 ID、级别、规则 ID、目标、决定、决定来源。

- 事件类型：`task_created`、`follow_up`、`round_requeued`、`action_judged`、`approval_requested`、`approval_decided`、`proxy_executed`、`task_stopped`、`put_back_requested`、`put_back_choice`、`put_back_done`、`put_back_rolled_back`、`undo_done`、`file_received`、`file_sent`、`session_imported`、`line_paused`、`line_resumed`、`intake_paused`、`intake_resumed`。放回类事件记录涉及的文件数和冲突数，附件类事件记录种类和大小，都不记文件名。暂停期间被拒的消息只记在 `inbound_event`（`result='refused'`），不写审计。
- 决定取值：自动放行、同意、本轮已同意、不同意、超时、拒绝；`proxy_executed` 另记成功、失败或不明。
- 目标只写脱敏描述：分支名、远端名、路径类别（`copy`、`workspace`、`inbox`、`credential:ssh` 等）、命令的程序和子命令（如 `git push`、`go test`），不写完整命令行、远端地址、文件内容和消息原文。分支名只写 `ar/<编号>`，不写取自消息的简述；不在已知程序清单里的程序（例如 AI 写的脚本）写成「其他程序」，不写文件名。确认卡片发在本人私聊里，可以显示程序名。
- Codex 在 `untrusted` 下不发确认请求就执行的动作（实测没有观察到），从 `item/completed` 补记为 `action_judged`，决定来源为 `executor_auto`。
- 数据库文件权限为当前用户可读写。

## 数据模型

原始消息只为执行和恢复保存在 `round.prompt`，轮次结束后清空。SQLite 的 `busy_timeout` 为 30 秒。数据库、私有运行目录、socket 和日志的权限均限制于当前用户。每一项数据模型决定都配一个守住它最可能被破坏的性质的测试，测试与对应的表结构在同一个提交里实现（tasks 中逐项标出）。

| 记录 | 持久字段 |
| --- | --- |
| `setup_profile` | 渠道绑定引用、所选执行器配置引用、草稿或生效标记、渠道验通状态、线路状态（`draft`、`waiting_for_owner`、`verifying`、`active`、`paused`）、暂停原因代码（`login_expired`、`version_unverified`、`guard_selfcheck_failed`、`config_check_failed`、`dependency_missing` 等）和暂停时间；每个绑定最多一条生效配置（部分唯一索引），线路就是绑定的生效配置，生效配置不是 `active` 时同样不接新任务和接着做 |
| `executor_profile` | 执行器标识与配置版本、CLI 真实路径和版本、模型、effort（Kiro）、`KIRO_HOME` 或 `CODEX_HOME`、登录验证状态、真实运行验证状态按工作区类型分别记录（`git`、`plain` 各自的状态和时间） |
| `workspace` | ID、名字、真实路径、检测到的类型、用户是否选择按普通文件夹处理、生效类型 `kind`（`git` 或 `plain`）、默认分支（`git`）、副本根目录、记录的 `PATH`、构建缓存目录、`plain` 的文件数和大小、IDE 完成推送钩子是否已写入、添加时间、`removed_at`；未移除的工作区真实路径唯一 |
| `binding` | 渠道、平台、应用和钥匙串引用、组织或租户、本人用户与私聊、身份版本 |
| `chat_state` | 绑定 ID（唯一）、当前任务、「下一条开新任务」标记、当前工作区、`/list` 缓存（编号对应的会话 ID 和生成时间）、更新时间 |
| `inbound_event` | 去重键（唯一）、事件种类、处理结果（含 `refused`）、关联任务、轮次或确认请求、收到时间 |
| `task_counter` | 下一个任务编号 |
| `task` | ID、编号（唯一）、来源渠道和绑定版本、执行器和配置版本、`workspace_id`、来源（`message` 或 `session_import`）、分支（`git` 工作区时唯一，`plain` 时为空）、`base_commit`（`git` 为默认分支提交，`plain` 为空）、副本路径和状态、会话 ID、`put_back_state`、`cancel_requested_at`、最近活动时间 |
| `round` | ID、任务、类型（首轮或接着做）、入站事件、`prompt`、附件引用、状态（含 `queued`）和原因、`replay_count`、`grant_approval_id`（本轮放行，可空）、`active_ms`、`last_output_at`、本轮 credits、任务卡片、起止时间 |
| `run` | ID、轮次、任务、类型（启动、续接、确认后继续、重放）、`approval_id`（唯一，可空）、状态、PID、进程启动时间、起止时间、脱敏错误码、credits |
| `approval` | ID、任务、轮次、运行、执行器请求引用（Codex 的 JSON-RPC ID 和 `itemId`）、是否代为执行（推送或开 PR）、规则 ID、脱敏摘要、状态、决定时间和来源、`expires_at`、确认卡片 |
| `proxy_action` | ID、任务、轮次、确认请求、种类（`push`、`pr`）、远端名、分支、状态、脱敏结果（PR 链接或错误码）、起止时间 |
| `put_back` | ID、任务、轮次、类型（放回或撤回）、撤回对象、来源（按钮或回复）、状态、冲突选择（都用 AI 的或都保留我的）、备份目录、决定时间、完成时间、可撤回截止时间、冲突卡片 |
| `put_back_file` | 放回 ID、路径、变化（新建、修改、删除）、基线哈希、放回前哈希、放回后哈希、状态（`safe`、`conflict`、`written`、`kept_mine`、`restored`）；`(put_back_id, path)` 唯一 |
| `attachment` | ID、任务、轮次、方向（收或发）、种类（图片或文件）、平台资源标识、相对路径、大小、SHA-256、状态（`saved`、`sent`、`refused`）和原因 |
| `session_import` | ID、任务、执行器、原会话 ID、原会话所在工作区、复制后的会话 ID、方式（`resume` 或 `summary`）、导入时间 |
| `ide_notice` | ID、去重键（唯一，会话 ID 加回复内容的 SHA-256）、会话 ID、工作区、消息（`card`）、发送时间 |
| `intake_state` | 状态（`open` 或 `paused`）、来源、更新时间；只有一行 |
| `ops_state` | 心跳时间、当前缺失的依赖组合 `missing_key` 和提醒时间、上次发送每日状态的日期；只有一行 |
| `card` | ID、渠道、种类（任务、续页、确认、冲突、验通、提醒、IDE 完成推送）、所属任务或 IDE 会话、平台标识（Lark `message_id` 或钉钉 `cardBizId`，唯一）、私聊、期望和已发修订号、投递状态、脱敏内容 |
| `audit_event` | 见「审计」 |
| `setup-state.json`（应用数据目录里的文件） | 引导页的设置：通知私聊、IDE 完成推送、每日状态、Lark 机器人菜单、复用 Kiro IDE 登录，以及记录的 `LANG`；由 `internal/setup` 读写，权限只给当前用户 |

| 决定 | 守住的性质 | 测试 |
| --- | --- | --- |
| `run` 上 `(task_id) WHERE state IN ('pending','running')` 部分唯一索引，领取用条件更新 | 同一个任务不会被两次领取执行，同一时刻最多一个运行 | 两个 goroutine 同时领取同一运行，只有一个成功；在已有 `running` 运行的任务上插入第二个 `pending` 运行失败 |
| `round` 上 `(task_id) WHERE state IN ('accepted','running','waiting_approval')` 部分唯一索引，`queued` 不计入 | 同一个任务最多一个进行中的轮次，接着做的消息排队而不是被丢掉 | 任务运行时并发提交 3 条接着做，断言 3 个 `queued` 轮次按到达顺序排列、没有回复「还在做」；这一轮结束后只有最早的一个变为 `accepted`，3 个依次执行完 |
| `chat_state` 的「下一条开新任务」标记用条件更新消费 | `/new` 之后只开一个新任务 | `/new` 后并发到达两条消息，断言只新建一个任务，另一条成为这个新任务的 `queued` 轮次 |
| `chat_state` 按绑定各记当前工作区，`task.workspace_id` 在接单时写入 | 切换工作区不影响另一个私聊和已有任务 | 两个私聊各自 `/ws` 到不同工作区，断言新任务各自绑定自己的工作区；`/ws` 之后放回旧任务，写回的是旧任务的工作区 |
| `Router` 对单独出现的指令词不建任务 | 指令词单独出现不建任务，也不接着当前任务 | 没有引用、没有编号的「同意」「不同意」「放回」「先不放」「撤回」「都用 AI 的」「都保留我的」「都恢复」「都保留现在的」逐个发送，断言任务数和轮次数不变，每条都回复用法 |
| 确认请求的决定用 `WHERE state='pending'` 条件更新，`run.approval_id` 唯一 | 同一个确认请求点两次、按钮与超时同时发生、按钮与停止同时发生，都只生效一次，Kiro 只启动一次继续运行，Codex 只回复一次 | 并发投递按钮、重复回调、超时和停止，断言决定一条、继续运行一个、执行器收到的回复一次 |
| `approval` 上 `(round_id) WHERE state='pending'` 部分唯一索引 | 同一轮最多一个待确认请求 | Codex 同一回合先后到达两个「先问你」请求（第二个来自子 agent 线程），断言只建一条确认请求、第二个请求未回复；第一个不同意后，第二个才建确认请求。Kiro 已有待确认请求时，第二个「先问你」被拦截，stderr 要求结束这一轮，不新建确认请求 |
| 本轮放行写在 `round.grant_approval_id` | 放行只在本轮内有效，下一轮重新确认，「不做」不受影响 | 同意后，同一轮里另一个「先问你」动作直接放行（Kiro 继续运行里 guard 返回 0，Codex 直接 `accept`）；下一轮同样的动作重新建确认请求；放行的轮次里「不做」的动作仍被拒绝；不同意后同一轮的下一个「先问你」仍建确认请求 |
| 不设并发上限，接单后立即启动 | 不同任务之间不会意外串行 | 用夹具执行器同时派 10 个新任务，断言 10 个运行同时处于 `running` |
| `task_counter` 与任务插入在同一事务 | 编号和分支名唯一 | 并发创建 50 个任务，编号连续且无重复，分支名无重复 |
| `inbound_event.dedup_key` 唯一，与任务、轮次或决定同事务写入 | 重复投递不新建任务、不重复决定 | 同一消息投递两次只有一个任务；同一回调投递两次只有一次决定 |
| 停止只结束进程，不动副本，不推送 | 停止后分支保留、改动保留、没有推送 | 用临时仓库加本地 bare 远端，任务写入未提交文件后停止，断言分支存在、文件仍在、远端 refs 不变 |
| 停止同时把这个任务 `queued` 的轮次置为 `not_done(cancelled)` | 停止后不会马上又跑起下一条排队的消息 | 运行中再排 2 条，停止后断言 3 个轮次都是 `not_done(cancelled)`，没有新的运行 |
| 副本清理只删干净的，最近活动取 `task.last_activity_at` | 有未提交或未放回改动的副本不会被删，撤回期内的不会被删 | 两个超过 7 天的 worktree，一个有改动，清理后只删干净的那个，两个分支都在；两个超过 7 天的 `plain` 副本，一个有未放回改动，清理后只删另一个；最后一轮结束 6 天后放回的副本，第 8 天不被删；被删副本的收件目录一并删除 |
| 计时只在执行器真正在跑时累加，`last_output_at` 判定卡住 | 有输出不超时，卡住 30 分钟超时，总时长 6 小时，等确认不计 | 用假时钟：运行 5 小时但一直有输出，不超时；31 分钟没有输出，记为 `timed_out`；Codex 停在确认请求上 40 分钟，不计入总时长也不算没有输出；一直有输出跑到 6 小时 1 分，记为 `timed_out` |
| 重启时进行中的轮次按 `replay_count` 重新入队，待确认请求置为 `expired(restart)` | 重放且只重放一次，旧确认不会在重启后生效 | 构造各状态后模拟重启：`running` 和 `waiting_approval` 的轮次回到 `queued` 并排在同任务其他排队轮次之前，prompt 带重启提示，用原会话续接，本轮放行被清掉；再次模拟重启，同一轮记为 `not_done(interrupted)`；重启前的确认请求为 `expired(restart)`，点按钮无效 |
| `proxy_action` 在重启时由 `running` 记为 `unknown` | 推送不会因为重启被重复执行 | 推送进行中模拟重启，断言 `proxy_action` 为 `unknown`，远端没有收到第二次推送 |
| 放回的决定用 `task.put_back_state IN ('offered','not_now')` 条件更新，`put_back` 上 `(task_id) WHERE state IN ('writing','waiting_choice')` 部分唯一索引 | 同一个放回按钮点两次、按钮和回复同时到达，都只写回一次 | 并发投递两次按钮回调和一条「放回」回复，断言只有一条 `put_back`，每个文件只写一次 |
| 同一工作区的放回和撤回用按工作区的互斥串行执行 | 两个任务同时放回同一个文件时，后写的不会覆盖先写的 | 两个任务改同一文件后并发放回，断言先到的写回，后到的那个在这个文件上出现 `conflict` 和冲突卡片 |
| 写回前比对工作区现状和基线哈希 | 放回不会覆盖用户在电脑上改过的文件 | `plain` 工作区复制后在工作区改一个文件，放回后断言这个文件内容未变、出现一条 `conflict` 记录和一张冲突卡片，其余文件已写回 |
| 放回只处理普通文件，一律用 lstat | 符号链接、特殊文件和 `.git` 条目不会被放回，也不阻塞其余文件 | 副本里放一个指向合成凭据文件的符号链接、一个 FIFO 和一个 `.git/hooks/pre-commit`，放回后断言三者都列为「没有放回」，工作区里不存在它们，其余文件已写回 |
| 先备份、逐文件标记 `written`，重启时按标记恢复 | 放回中途崩溃不会留下一半新一半旧的工作区 | 写到第 k 个文件时模拟崩溃，重启后断言工作区与放回前逐字节一致，状态为 `rolled_back`，任务的放回状态为 `offered`；写入出错时同样恢复，记为 `failed`，放回状态为 `offered` |
| 撤回只按 `put_back_file` 恢复，并比对放回后哈希 | 撤回只恢复这次放回涉及的文件，不覆盖之后又改过的文件 | 放回后改一个涉及的文件和一个无关文件，撤回后断言前者进入冲突询问、后者不变、其余涉及的文件恢复原样 |
| `plain` 副本用克隆目录加基线 | 不放回时工作区一个字节都不变，也不出现 `.git` | 完整跑一个改文件、删文件、接着做、停止的任务，不放回，断言工作区目录树和内容与开始时一致 |
| 放回后更新基线，撤回时恢复基线 | 放过的改动不会再次出现在待放回清单，撤回的改动会重新出现 | 放回后断言待放回清单为空；撤回后断言清单与放回前一致；放回后 AI 再改同一文件，断言它重新出现 |
| 有进行中或排队中的轮次时拒绝放回 | 不会放回做到一半的改动 | 运行中发「放回」、只有排队轮次时发「放回」，断言都回复「还在做」、没有 `put_back` 记录 |
| `task.workspace_id` 指向的工作区有 `removed_at` 时拒绝放回和接着做 | 工作区被移除后旧任务不能放回 | 移除工作区后对它的旧任务发「放回」和接着做的消息，断言都回复原因，没有 `put_back` 和新轮次 |
| AgentRelay 的 git 调用一律设 `GIT_DIR`、`core.fsmonitor=false`、`core.hooksPath=/dev/null` | AI 伪造的仓库配置不会在沙箱外执行 | worktree 的 `.git` 改为指向一个配置了 `core.fsmonitor=<写标记文件的脚本>` 的伪造仓库，依次执行统计、自动提交、清理和代为推送，断言标记文件不存在 |
| git 轮次正常结束时用临时 index 自动提交 | 合并命令总能拿到这一轮的改动，停止的轮次不提交 | 一轮正常结束后断言分支包含改动、worktree 干净；另一轮写入后停止，断言分支没有新提交、改动仍在 worktree |
| 代推只用 `refs/heads/<任务分支>:refs/heads/<任务分支>`，默认分支判为「不做」 | 代推只推本任务分支到同名远端分支 | 临时仓库加本地 bare 远端：AI 请求 `git push origin HEAD:main` 被拒且没有确认卡片；请求 `git push origin HEAD:other` 同意后，远端只多出 `ar/<编号>/*`，`main` 和 `other` 不变；没有 `gh` 时卡片给出网页链接 |
| `control.sock` 按 `LOCAL_PEERPID` 沿进程链拒绝受管执行器 | AI 拿不到票据、停不了后台、伪造不了 IDE 推送 | 受管执行器进程、它的子进程（包括沙箱里的进程，实测能连上 socket）和脱离进程组的孙进程连接都被拒；非受管进程（模拟 IDE 钩子）能连上并发出一条推送 |
| 收件目录在副本外，对 AI 只读 | 收到的附件不会被改、被放回或被提交 | 收到附件后，AI 写收件目录被拒；`plain` 任务的待放回清单和 `git` 任务的自动提交里都没有它 |
| 发回文件只接受副本和收件目录里的普通文件，逐级 lstat | AI 不能借发回文件读出副本以外的内容 | 指向合成凭据文件的符号链接、中间一级是符号链接的路径、FIFO、副本外的路径、超过上限的文件都被拒并在卡片上列出；副本里的普通文件发出 |
| 出站文字分页后逐页凭据筛查 | 完整回复不会带出凭据 | 最终回复含合成私钥、`ghp_` 令牌和合成应用密钥原值，分页后断言所有出站消息都不含它们 |
| `setup_profile` 的线路状态 `paused` 只挡新任务和接着做 | 线路暂停时停止、确认、放回、撤回照常 | 线路暂停后发新消息，断言不建任务、只回说明；停止、确认、放回、撤回都照常生效；排队的轮次不启动，恢复后执行；重启后仍为 `paused` |
| `intake_state` 为 `paused` 时 `inbound_event.result` 记为 `refused` | 暂停期间的消息恢复后重投也不会变成新任务 | 暂停时投递一条消息，恢复后重投同一事件，断言没有任务；暂停时正在运行的轮次照常完成；重启后仍为暂停 |
| `executor_profile` 按工作区类型分别记录真实运行验证 | 没验证过的工作区类型不接单 | 只验证过 `git` 时添加一个 `plain` 工作区并切换过去，新消息回复需要先验证，不建任务；验证后接单 |
| `workspace` 记录「按普通文件夹处理」的选择 | 用户选了按普通文件夹处理的 git 仓库不会被建 worktree | 对一个 git 仓库选按普通文件夹处理，跑一个任务，断言副本为克隆目录，仓库里没有新的 worktree 记录和 `ar/*` 分支 |
| `session_import` 复制会话，不动原会话 | `/use` 不改 IDE 里的原会话 | 用合成的会话目录 `/use` 并接着做两轮，断言原会话目录逐字节不变；会话的工作目录不是已添加工作区时不建任务 |
| `ide_notice.dedup_key` 唯一 | 同一会话同一段回复只推送一次 | 同一事件并发投递 3 次，断言只发一条；回复内容变化后再发一条 |
| `ops_state.missing_key` 记当前缺失的依赖组合 | 同一组缺失只提醒一次，恢复后报一次 | 连续 3 次检查缺同一组只提醒一次，线路为 `paused(dependency_missing)`；恢复后提醒一次，线路回到 `active` |
| `ops_state.heartbeat_at` 每分钟写一次 | 中断超过 5 分钟后只发一次「恢复在线」 | 用假时钟把心跳停 6 分钟后恢复，断言发一次；停 4 分钟不发 |
| `audit_event` 上的触发器拒绝 `UPDATE`，每天删除 90 天前的整行 | 审计只追加，不被改写 | 对已有记录执行 `UPDATE` 失败；清理后 90 天内的记录都在，更早的整行不存在 |
| 审计只写脱敏目标 | 审计记录不含消息原文、完整命令和文件名 | 用含随机标记的消息、命令和附件文件名跑完整流程，扫描 `audit_event` 全表不含标记 |

## 分发和验收

- 仓库提供同一入口构建 `.app` 和 `AgentRelay-macOS-arm64.zip`。公开发行以 Developer ID 签名，用 `ditto -c -k --keepParent` 封装 ZIP 提交 Apple 公证。公证通过后将票据装订到 `.app`，重新封装最终 ZIP，并验证解压后应用的签名和票据。开发包与公开分发包的产物命名、检查结果明确可辨，缺少签名或公证材料时保留本地构建流程和待验证记录。 [Apple ZIP 公证流程](https://developer.apple.com/documentation/security/customizing-the-notarization-workflow/)
- 自动测试使用合成身份、合成仓库和夹具覆盖四种组合，核对每个组合都调用所选执行器、经过 `Policy` 判定、更新来源渠道原卡。覆盖：引导页每一步的检查函数（通过、失败原因代码、只记录确认、等待中）；渠道验通和执行器验证；两种副本的创建、统计和清理；放回、冲突选择、撤回和中途重启；渠道绑定、引用回复和文本回退、按钮回调（含停止按钮）、Lark 菜单事件、Kiro 钩子与钩子自检、stream-json、Codex app-server 契约夹具、`Policy` 的规则表和命令解析、确认的首次决定、本轮放行与超时、默认接着当前任务、排队、`/new`、`/ws`、`/status`、`/list`、`/use`、`/pause`、`/resume`、停止、重启重放、代为推送和开 PR、附件收发、完整回复分页和凭据筛查、IDE 完成推送、心跳和依赖检查、卡片重试、配置切换后旧任务继续走原路由、无隐式改派，以及引导服务的回环监听、未授权访问、跨站写请求和过期会话。上表的守护测试全部纳入 `go test ./...`。
- 公开发行验收按 R8.2 从干净支持机型上的已下载 ZIP 开始，在一个本地测试仓库上逐个组合提交真机证据：改代码、跑测试并提交到 `ar/*` 分支；确认的同意（含同意后本轮其他动作直接做）、不同意和超时；默认接着当前任务、运行中消息排队、`/new`；至少 4 个任务同时运行；停止后分支保留且未推送；同意后代为推送到测试远端并开 PR；「不做」动作被拦截；重启后自动重放和续接；收发附件。另在一个普通文件夹（不是 git 仓库）上验证改文件、放回、冲突选择和撤回；在两个工作区之间用 `/ws` 切换；`/list`、`/use` 接手一个 Kiro IDE 会话，开启 IDE 完成推送并收到一条；`/pause`、`/resume`；按引导页完成配置，记录每一步检查按钮的实际结果和触发的系统弹窗。另在受控测试租户中断并恢复连接，验证重连后新发的私聊和已知原卡的更新重试；在装有 EDR 的公司电脑上记录 R8.4 的结果。按组合记录版本、实测证据和用时。缺少凭据、平台权限或隔离证据时，记录受影响组合的阻塞并保持其关闭。公开包另核对签名和公证。
