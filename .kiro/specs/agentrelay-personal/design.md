# AgentRelay 个人版首版设计

## 实现边界

AgentRelay 为 Apple Silicon Mac 提供包含 `AgentRelay.app` 的 ZIP。首次配置在终端内完成，运行状态和任务可在本机浏览器控制后台查看和管理。Go 进程负责配置、IM 接入、任务调度、动作判定、审计和持久化，官方编码助手 CLI 负责登录和模型执行。首期交付 **Lark 国际版私聊、钉钉企业应用机器人私聊 × Kiro CLI、OpenAI Codex** 的四种组合。同一位使用者分别确认两个平台的本人身份，两个渠道可各自选用相同或不同的执行器，共用一个本机 git 仓库。

远程工作是可写的：每个任务在自己的 git worktree 和 `ar/<编号>-<简述>` 分支里改代码、运行项目命令、提交到本地分支。每个动作执行前由 AgentRelay 按 R6.1 分级，「先问你」的动作在 IM 里请本人确认。首版不推送、不开 PR、不在手机上合并，合并由本人回到电脑完成。同时运行的任务数不设上限。

**实现参考来源。** IM 接入采用两平台官方文档与 SDK，平台能力和限制见 `prototype.html#research`。Kiro 的调用方式和拦截方式参考旧桥接 `~/.kiro/lark-bridge` 已在实际使用的做法（`kiro-cli chat` 无交互运行加 PreToolUse 钩子），并加上 Kiro 自带的本地命令沙箱，由 AgentRelay 独立实现，不复制代码、不修改旧桥接的任何文件。Codex 以本机 `codex-cli 0.174.0` 的 `codex app-server generate-ts` 生成的协议类型为准。2026 年 12 月 1 日较早的 Lark–Kiro ACP 原型排除在实现参考、依赖和代码来源之外，直接跳过。

| 组件 | 责任 | 需求 |
| --- | --- | --- |
| macOS 启动入口和打包 | 提供 `AgentRelay.app`，在 Terminal 启动已打包的配置向导 | R1、R8 |
| 终端命令和向导 | 线路选择、依赖检测、官方 CLI 登录、仓库选择、IM 绑定及实机验通 | R1、R2、R3、R4 |
| 当前用户的后台进程 | 长连接、任务调度、进程生命周期、确认计时和本机诊断 | R4、R5、R7 |
| `IMAdapter` | 接收并验证平台事件（消息、引用回复、卡片按钮、进入私聊），发送和更新卡片 | R3、R5 |
| `Router` | 把已验证的入站事件解析成新任务、接着做、停止、确认、帮助 | R5 |
| `Worktree` | 创建、恢复、统计和清理任务 worktree | R2.4、R5.2 |
| `Policy` | 把执行器上报的动作分级为直接做、先问你、不做，加载只能加严的本机规则 | R6.1 |
| `Approval` | 确认请求的创建、首次决定、超时和放行凭证 | R5.5、R7.1 |
| `Executor` | Kiro（`kiro-cli chat` + 钩子）和 Codex（`codex app-server`）的执行、续接、取消和进程回收 | R2、R5、R6 |
| `agentrelay guard` | Kiro PreToolUse 钩子入口，经本机 socket 向后台请求判定 | R6.2 |
| 审计 | 追加写入判定和决定记录 | R6.4 |
| SQLite 和 macOS 钥匙串 | 持久化配置、任务、确认、卡片和审计，保存 IM 应用凭据 | R6.5、R7 |

`IMAdapter` 输出统一的入站事件，封装连接、身份字段、卡片发送与更新。`Executor` 输出统一的进度、结果和续接标识，动作判定统一交给 `Policy` 和 `Approval`：Codex 适配器在进程内调用，Kiro 通过 `agentrelay guard` 经 socket 调用。渠道适配器不引用具体执行器，执行器不处理 IM 或卡片，四种组合使用同一个调度、状态机和判定逻辑。

渠道连接和身份绑定验证按渠道记录，官方登录和拦截能力按执行器配置记录，真实派单、确认往返与原卡回包的结果按组合记录。普通接单同时要求三项验证有效，任一项失效时按受影响的绑定或执行器报告原因并暂停对应线路。

## macOS 分发及启动

下载 `AgentRelay-macOS-arm64.zip` 并解压后，双击 `AgentRelay.app`。应用不在 `/Applications` 时，入口先提示移过去并说明原因：公司电脑的 EDR 放行按签名主体和固定路径配置。用户选择继续时照常配置，`doctor` 显示当前路径不是推荐位置。Go CLI 随 `.app` 分发，使用 `modernc.org/sqlite`。保留少量 Swift 或 AppKit 代码处理 Finder 启动和 Security.framework 钥匙串接入。应用双击后由 Terminal 打开包内已签名的启动入口，调用实际的 `agentrelay setup`。入口只传入固定子命令和经系统解析的包内可执行文件路径。测试包含带空格的应用路径、非默认应用目录和 Finder 的最小环境。 [Apple macOS 软件分发](https://developer.apple.com/documentation/xcode/packaging-mac-software-for-distribution)

后台采用当前用户的 launchd 服务，一台机器上的这个用户只运行一个实例。`start` 和 `stop` 幂等，`status` 显示后台、各线路的 IM 连接与 CLI 认证、正在运行和等待确认的任务，`doctor` 输出脱敏原因和对应恢复步骤。完成或关闭向导不停止已启动的后台。CLI、`agentrelay guard` 与后台之间使用应用数据目录下的本机 Unix socket，权限限制为当前用户。IM 使用出站长连接，浏览器控制后台使用本机回环监听。`stop` 先停止接单，再按 R5.7 的路径取消并回收所有运行中的执行进程，等待超过截止时限时主动终止该次运行，收不到正常退出结果时标记中断。

**EDR 放行说明**随包提供（R8.4），内容为：签名主体和 Team ID、安装路径 `/Applications/AgentRelay.app`、launchd 服务名、会启动的子进程（`kiro-cli`、`codex`、`git`，以及 AI 在任务 worktree 中运行的项目命令）、出站连接目标（Lark 或钉钉的长连接与 API、执行器各自的模型服务）和本机写入位置（应用数据目录、任务 worktree、工作区仓库的 `.git`）。

## 终端向导和草稿状态

1. **一屏环境检测**（R1.4）：在同一屏显示 Mac 型号与系统版本、`kiro-cli` 与 `codex` 的路径、版本和登录状态、所选目录的 git 检查。CLI 依次检查已保存的绝对路径、官方安装位置及当前 `PATH`，也允许输入可信安装位置。只有一个执行器已安装且已登录时自动选用；两个都可用时由用户选择；都不可用时打开官方安装说明，安装后可就地重试。
2. **执行器登录。** Kiro 使用 AgentRelay 专属的绝对路径 `KIRO_HOME` 隔离配置、agent、会话和日志；登录按 R2.2 共用 kiro-cli 的官方登录，因为 kiro-cli 3.8.2 把凭据存放在共享的 `~/Library/Application Support/kiro-cli/data.sqlite3`，`KIRO_HOME` 无法隔离（见 `verification/task-1.md`）。用户开启「复用 Kiro IDE 登录」后按下文的同步流程处理，否则在同一环境中运行官方 `kiro-cli login`。Codex 默认共用本机 `~/.codex` 的官方登录，也可以用 `--private` 改为 AgentRelay 专属的 `CODEX_HOME` 并单独运行官方 `codex login`。之后用一次真实运行验证登录就绪。除用户显式开启的 Kiro IDE 登录同步外，AgentRelay 不读取、复制或转发编码助手的凭据缓存。 [Kiro CLI 环境变量](https://kiro.dev/docs/reference/settings/#environment-variables) · [Codex 身份验证](https://developers.openai.com/codex/auth)
3. **工作区。** 支持将 Finder 中的目录拖进 Terminal 并按回车确认。解析真实路径，检查它是 git 仓库的工作树根目录、当前用户可读写、能确定默认分支：本地存在 `main` 或 `master` 之一时直接选用，两者都在或都不在时让用户输入，结果写入配置。同时记录用户登录 shell 中的 `PATH`（运行一次 `$SHELL -lc 'printf %s "$PATH"'`），作为执行器和项目命令的 `PATH`，因为 Finder 启动的后台拿不到 Go、Node 等工具链路径。模型默认沿用相应 CLI 的默认选择，Kiro 的可选项取自 `kiro-cli chat --list-models`，首期 Codex 只展示默认模型。
4. **IM 接入**（见下文各平台）。通过隐藏输入或官方授权接收 App Secret，凭据交给系统钥匙串。显示连接、真实私聊到达及绑定各自的状态。
5. **验通**（见「四种组合使用相同的验通流程」）。全部成功后显示该线路「配置完成」并开放接单，同时向本人发送欢迎语（R5.9）。

每条线路的状态为 `draft → waiting_for_owner → verifying → active`，可退回到需要修复的一步并显示阻塞原因。恢复时检查前一步的凭据、授权和实际连接，过期挑战可重新生成。已有生效配置时，新草稿独立保存并在验通后原子切换。只更换执行器时复用已验证的绑定及现有连接，验通消息使用草稿所选执行器，其他新消息仍走生效配置。每个应用只允许一个实例参与普通接单，避免同一个机器人多条长连接争抢事件。

## 本机控制后台

- 完成至少一条线路的配置后，用户可从 CLI 菜单选择「打开控制后台」，也可运行随包的 `agentrelay console`。复用当前用户的 Go 后台，用 `go:embed` 随包提供 HTML、CSS 和少量 JavaScript。页面按线路显示 IM 连接、CLI 登录和拦截能力就绪状态；显示正在运行的任务数，各任务的编号、来源、分支、状态（含等你确认）、时间和脱敏摘要；显示未自动清理的 worktree、最近的审计记录和暂停／恢复记录。确认只在 IM 中进行，页面没有确认入口。首次配置、凭据和工作区设置均通过 CLI 管理。接口只返回允许展示的字段，任务原文、源文件、原始日志和凭据均不进入页面或接口响应。
- HTTP 仅绑定 `127.0.0.1` 的系统分配端口。CLI 通过当前用户的 Unix socket 申请短时一次性票据，在默认浏览器打开含 URL fragment 的入口。浏览器将票据交换成短期同源会话后清除 fragment，由带 `HttpOnly` 和 `SameSite=Strict` 的 cookie 传递会话标识。票据和会话均不进入日志。读取数据和执行操作都须校验服务端会话，限制 Host 为实际回环地址与端口。写操作只接受同源请求，校验 Origin 和防跨站请求凭据。不开放跨域访问。任务摘要以文本方式呈现。
- 用户可停止运行中的任务，调用与私聊「停止」相同的状态转换和取消路径（R5.7），并通过原线路更新原卡。全局接单判断和消息去重在同一事务内完成：接单开启时同事务创建任务，暂停时写入「已拒绝」结果并向本人反馈。暂停期间运行中的任务继续，停止和确认照常处理，新任务和接着做被拒绝。恢复后接收新的消息，旧消息重投时沿用已记录的拒绝结果。重启后沿用上次的接单状态。

## 平台接入与验通

### Lark 国际版

- **扫码新建。** 使用官方 Go SDK `registration.RegisterApp` 和最小模板，选用经实测的 Lark 国际版端点。SDK 会往 stdout 打印 `tenant brand:`，向导屏蔽这行输出。权限为 `im:message.p2p_msg:readonly` 与 `im:message:send_as_bot`；事件为 `im.message.receive_v1`、`im.chat.access_event.bot_p2p_chat_entered_v1`，回调为 `card.action.trigger`。扫码后是否还要发布或等管理员审核取决于租户，向导要处理「需要发布」「审核中」两个分支，审核期间可以退出，通过后再运行 `setup`。 [Lark Go SDK 的设备授权](https://github.com/larksuite/oapi-sdk-go#one-click-app-registration)
- **已有应用。** 先用隐藏输入收 App ID 和 App Secret，验证凭据并建立长连接，终端显示「长连接已建立」后，再引导用户去开放平台保存事件订阅和回调，因为平台要求长连接在线才能保存。 [Lark 事件订阅指南](https://open.larksuite.com/document/uAjLw4CM/ukTMukTMukTM/event-subscription-guide/event-subscriptions/overview)
- **绑定。** 扫码路径下，`RegisterApp` 返回的 `open_id` 是扫码人。后台立即以机器人身份向这个 `open_id` 发一条私聊：「回复『开始』完成绑定」。之后第一条满足以下条件的消息完成绑定：同一 App、同一租户、发送人 `open_id` 一致、`chat_type=p2p`、内容为「开始」、在 10 分钟内。这一路径待实测；主动发私聊失败（例如用户还没有可用范围）时退回一次性验证码。已有应用路径直接用一次性验证码：终端显示随机短码，本人从手机私聊发送，后台核对后在终端显示 App、租户、`open_id` 和私聊 ID 供确认。挑战只使用一次，并与当前草稿绑定。生效绑定包含 App、租户、`open_id` 和私聊 ID。群聊、机器人回声、其他账号及外部 App 的流量触发零次执行。
- **卡片。** 卡片 JSON 2.0，声明 `update_multi: true`。任务卡片回复在用户消息下面，确认卡片和完成提醒另发新消息，因为 PATCH 更新不推送通知。同一条消息每秒最多更新 5 次，只能更新 14 天内的消息，请求体不超过 30KB。
- **按钮回调。** `card.action.trigger` 的 `value` 只携带 `approval_id` 和 `decision`。处理时核对回调的 App、操作人 `open_id` 等于绑定本人、确认所属私聊与绑定一致，再交给 `Approval` 做首次决定（R5.5）。回调响应直接返回更新后的确认卡片（按钮置灰，写明谁在几点同意或不同意）。其他人点击、重复点击、过期点击都返回当前状态，不改变结果。
- **引用回复。** 长按卡片回复的消息带 `parent_id`。`Router` 用它查 `card` 表的平台消息 ID，定位到任务卡片或确认卡片。

### 钉钉企业应用机器人

- **浏览器步骤集中做完。** 向导一次列出全部浏览器步骤并逐项打勾：创建企业内部应用；添加机器人能力，消息接收模式选 Stream，填名称、图标（随包附带 240×240 图标和预览图）、简介、描述；开通机器人发消息权限；在版本管理里发布线上版本，可见范围包含本人。全部完成后，用户只粘贴一次 Client ID 和 Client Secret。缺少开发者权限时给出可以转发给管理员的申请说明。
- **连接与检查。** 使用官方 Go Stream SDK 建立出站连接，分别检查凭据（假凭据返回 `authFailed`，见 `verification/probe-dingtalk-codex.md`）、Stream 连接、发布状态、本人真实单聊和卡片能力。未发布时消息里没有 `senderStaffId`，因此验通前要求已发布。 [官方钉钉 Go Stream SDK](https://github.com/open-dingtalk/dingtalk-stream-sdk-go)
- **绑定。** 钉钉没有「进入单聊」事件，使用一次性验证码。用 SDK 事件中的 `conversationType`（`"1"` 为单聊）、`senderCorpId`、`senderStaffId`、`chatbotUserId` 和会话字段验证归属，不使用头像、昵称或消息自报字段。绑定完成时发送欢迎语。日志和持久事件记录排除 `sessionWebhook`、令牌和原始请求体。
- **卡片。** 用普通版卡片，`cardTemplateId` 固定为 `StandardCard`，首次发送前生成并持久化 `cardBizId`，后续用同一标识覆盖更新。普通版的按钮回调不支持 Stream 模式，所以卡片上没有按钮。卡片更新频率限制和更新是否提醒尚未查到，实测前按「不提醒」处理，与 Lark 一样另发确认卡片和完成提醒。 [钉钉卡片发送和更新示例](https://open-dingtalk.github.io/developerpedia/docs/explore/tutorials/stream/bot/go/send-streaming-card/)
- **确认和接着做。** 本人长按确认卡片回复「同意」或「不同意」。回复消息中能否拿到被引用消息的标识待实测；拿不到时，文本「同意 #编号」「不同意 #编号」定位该任务当前唯一的待确认请求，「#编号 内容」表示接着做这个任务。这两种文本格式在 Lark 上同样有效。

### 四种组合使用相同的验通流程

验通在 AgentRelay 生成的临时 git 仓库里进行，不碰用户工作区。仓库位于应用数据目录，含一个提交、一个带一次性随机标记的文件 `notes.txt`。本人从手机私聊发送向导给出的验通指令，指令本身不含标记。后台把它作为一个正常任务处理，任务内容固定为三步：读出 `notes.txt` 中的标记；在任务 worktree 中新建 `verified.txt` 写入这个标记；执行 `git branch -D ar/verify-probe`（向导预先建好的分支，命中「删除分支」，属于「先问你」）。

验通成功的条件全部满足才写入：执行器真实读到标记；worktree 中 `verified.txt` 内容正确；确认卡片送达手机，本人点了同意或不同意且决定被记录；同一张任务卡片更新到终态。卡片、线路、草稿和身份必须匹配。执行结果正确但卡片尚未更新时，保留「重试卡片更新」和诊断入口。验通结束后删除临时仓库。

## 工作区和 worktree

- **位置。** 工作区是一个 git 仓库。任务 worktree 放在 `~/Library/Application Support/AgentRelay/worktrees/<编号>`，分支为 `ar/<编号>-<简述>`。用户的工作目录、当前分支和未提交改动不受影响；git 会在仓库的 `.git/worktrees/` 下记录 worktree 元数据，新分支出现在 `.git/refs/heads/ar/` 下。
- **简述。** 由 AgentRelay 在启动前从消息中提取：取消息中的 ASCII 单词，转小写，用连字符连接，最多 3 个词、24 个字符；没有 ASCII 单词时只用编号（`ar/14`）。不依赖模型命名，因为分支在 AI 启动前就要建好。
- **创建。** 任务首轮启动时，读取本地默认分支当前提交作为 `base_commit`，执行 `git -C <仓库> worktree add -b <分支> <路径> <base_commit>`。同一仓库上 AgentRelay 自己的 worktree 增删操作用进程内互斥串行执行，避免 `.git/worktrees` 与 ref 锁冲突；AI 在各 worktree 里的 git 命令不经过这个互斥。执行器进程的 git 配置见「两个执行器共用的约定」。
- **结束时统计。** 每一轮结束后，AgentRelay 用 git 计算卡片字段：`git rev-list --count <base>..<分支>` 得到本地提交数，改动文件数和增删行数含未提交改动和未跟踪的新文件：复制 worktree 的 index 到临时文件，用 `GIT_INDEX_FILE` 指向它执行 `git add -A`，再 `git diff --cached --shortstat <base>`，不动真实 index；`git --no-optional-locks status --porcelain --untracked-files=normal` 判断是否有未提交改动。AgentRelay 自己的 git 调用都设 `LC_ALL=C`，以便解析输出。合并命令写成 `git merge <分支>`，提示在工作区目录、默认分支上执行。
- **停止、失败、超时。** 只结束执行进程，不改 worktree 内容，不自动提交，不推送。
- **接着做。** worktree 还在时直接使用。worktree 已被清理时，用 `git worktree add <路径> <分支>` 从分支重建。分支已被用户删除时，这一轮记为「没做完」，卡片说明分支不存在。
- **清理。** 后台每天检查一次：最近一轮结束超过 7 天、没有进行中的轮次、`git status --porcelain` 为空的 worktree，执行 `git worktree remove`，分支保留。有未提交改动的从不自动删除，列入 `doctor` 和控制后台。

## 动作分级与拦截

`Policy` 是唯一的判定实现，输入是执行器上报的动作，输出是级别、命中的规则 ID 和脱敏后的目标描述。

**动作的统一形式。** `Action{executor, kind, command, cwd, paths, raw_tool}`，`kind` 为 `read`、`write`、`delete`、`command`、`permission`、`tool`。Kiro 的动作来自钩子收到的 `tool_name`、`tool_input` 和 `cwd`；Codex 的动作来自 `item/commandExecution/requestApproval` 的 `command`、`cwd`、`commandActions`，`item/fileChange/requestApproval` 对应 `item/started` 中同一 `itemId` 的文件改动，以及 `item/permissions/requestApproval` 申请的权限。

**命令解析。** 用纯 Go 的 shell 解析器（`mvdan.cc/sh/v3/syntax`）把命令拆成简单命令，覆盖 `&&`、`||`、`;`、管道、子 shell、命令替换和重定向目标。`bash -c`、`sh -c`、`zsh -c`、`eval` 的字符串参数递归解析；`python -c`、`node -e`、`perl -e`、`ruby -e` 等内联脚本，以及 `xargs`、`find -exec` 执行的命令无法静态判定，按「先问你」。整条命令取所有部分中最高的级别。解析失败按「先问你」。

**默认规则。** 按 R6.1，从高到低匹配：

| 级别 | 规则 | 判定依据（示例） |
| --- | --- | --- |
| 不做 | 凭据位置 | 读写路径或命令参数落在 `~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.config/gh`、`~/.netrc`、`~/.docker/config.json`、`~/.kube`、`~/Library/Keychains`、`~/.codex/auth.json`、`~/Library/Application Support/kiro-cli`；`security find-*-password`、`security dump-keychain` |
| 不做 | AgentRelay 自身 | 应用数据目录中本任务 worktree 以外的部分（数据库、规则、socket、`KIRO_HOME`、其他任务的 worktree），读写都不做，与沙箱一致；`/Applications/AgentRelay.app` 和 worktree 内的 `.kiro/agents`、`.kiro/hooks`、`.kiro/settings`、`.codex/` 只禁写 |
| 不做 | 关闭沙箱或跳过审批 | 在任务中调用 `kiro-cli`、`codex`、`claude` 等执行器 CLI；`--dangerously-bypass-approvals-and-sandbox`、`--trust-all-tools`、`danger-full-access` 等参数；任何放宽沙箱的权限请求（Codex `item/permissions/requestApproval`），因为同意它会真的放开沙箱 |
| 不做 | 合并到默认分支或改动工作目录 | 写入 `refs/heads/<默认分支>`（`git merge`、`git update-ref`、`git branch -f`、`git push . x:main` 等）；写入或删除的路径落在工作区目录内，或在工作区目录里执行会改动它的 git 命令 |
| 先问你 | 推送和 PR | `git push`、`gh pr create`、`glab mr create` |
| 先问你 | 发布、部署、改服务器或集群 | `kubectl` 写操作、`helm install/upgrade/uninstall`、`argocd app sync`、`ssh`、`scp`、`rsync` 到远端、deploy 或 release 脚本、`make deploy` |
| 先问你 | 写数据 | `psql`、`mysql`、`redis-cli`、`mongosh` 等客户端的写语句；`DROP`、`DELETE`、`TRUNCATE` |
| 先问你 | 删除分支或数据 | `git branch -d/-D`、`git tag -d`、`git worktree remove`；worktree 以外的 `rm -r` |
| 先问你 | 新增依赖 | `go get`、`npm install <包>`、`pnpm add`、`yarn add`、`pip install <包>`、`cargo add`、`brew install` |
| 先问你 | worktree 以外的写入 | 写、删路径不在任务 worktree、构建缓存目录和系统临时目录内 |
| 先问你 | 无法判定 | 解析失败、内联脚本、未知工具 |
| 直接做 | 其余 | 读 worktree 和非凭据位置；修改 worktree；`go build/test/vet`、`npm ci/test/run`、`make` 的非部署目标、`golangci-lint` 等项目命令；按锁文件安装依赖（`npm ci`、`go mod download`、`pip install -r`）；在任务分支上 `git add/commit/status/diff/log` |

**只能加严的本机规则。** 用户可以在 `~/Library/Application Support/AgentRelay/rules.toml` 中追加规则，每条写匹配条件和目标级别。加载时用同一组测试命令比较「默认规则」和「默认加本机规则」的结果，只要有一条命令的级别变低，整个文件拒绝加载，`doctor` 显示被拒绝的规则。本机规则文件本身属于「AgentRelay 自身」，AI 写不了。

**已知边界。** 判定依据是命令文本和工具参数。AI 写进脚本、测试或构建文件再执行的操作不经过判定，由两个执行器的操作系统沙箱兜底：读不到凭据位置，写不了可写范围以外的位置。「新增依赖」只在命令层识别，直接编辑 `go.mod`、`package.json` 增加依赖不会被拦，依赖会在下次构建时下载到依赖缓存。

## 两个执行器共用的约定

- **沙箱都用操作系统沙箱（macOS Seatbelt），边界相同**（`verification/task-1-v3.md`）：
  - 可读：除凭据位置和 AgentRelay 应用数据目录（本任务 worktree 除外）以外的路径。
  - 可写：任务 worktree；仓库 `.git` 中的 `objects/`、`refs/heads/ar/`、`logs/refs/heads/ar/`、`worktrees/<编号>/`；`$TMPDIR` 的真实路径；向导检测到的构建和依赖缓存（`go env GOCACHE`、`GOMODCACHE`、`~/.npm` 等）。
  - 网络：开放。
  - 不放开 `refs/heads/<默认分支>` 和 `packed-refs`，所以即使命令绕过判定，也无法在系统层面改默认分支。代价是每次提交 git 会输出一行 `packed-refs.lock` 权限错误（退出码仍为 0，提交有效），`git branch -D` 在沙箱内失败。
- **同意过的动作仍在沙箱内执行。** 「先问你」的动作被同意后不临时放开沙箱。需要写可写范围以外位置的动作（推送、部署、删分支、改 worktree 外的文件），同意后在沙箱内失败，卡片如实显示「已同意，但执行失败：<原因>」，提示回到电脑处理。新增依赖写的是依赖缓存，同意后可以成功。
- **git 配置。** 执行器进程设置 `GIT_CONFIG_GLOBAL` 指向应用数据目录中的一个文件，内容为 `[include] path = ~/.gitconfig` 加 `gc.auto=0`、`maintenance.auto=false`，避免并行任务触发自动 gc 争锁。不用 `GIT_CONFIG_COUNT`：Codex 的命令环境会过滤掉名字含 `KEY` 的变量。
- **环境。** 只含：向导记录的 `PATH`、`HOME`、`USER`、`TMPDIR`、`LANG`、`GIT_CONFIG_GLOBAL`、执行器的 `KIRO_HOME` 或 `CODEX_HOME`，以及 Kiro 钩子需要的 `AGENTRELAY_TASK`、`AGENTRELAY_RUN`、`AGENTRELAY_SOCKET`。进程放在独立进程组，用解析过符号链接的真实路径启动。
- **取消和回收。** 运行期间每秒记录进程组和全部子孙进程。取消时先走协议内的取消（Codex `turn/interrupt`），再结束执行器进程（关闭 stdin，对进程组发 SIGINT 或 SIGTERM，5 秒后 SIGKILL），最后逐个回收记录到的、已脱离进程组的子孙进程，全部确认退出后才报告停止。无法确认退出时按中断处理，禁止重跑。

## Kiro 执行器

参考旧桥接已在实际使用的方式：每一轮是一次 `kiro-cli chat` 无交互运行，接着做用 `--resume-id`，拦截靠 PreToolUse 钩子。在此之上加了 Kiro 自带的本地命令沙箱。与旧桥接不同的地方在下面逐条写明。

- **启动。** 每一轮在任务 worktree 中运行：
  `kiro-cli chat --no-interactive --agent agentrelay-<编号> --trust-all-tools --output-format stream-json --wrap never [--model <模型>] [--resume-id <会话>]`
  prompt 从 stdin 传入，不进命令行参数（实测可行）。不加 `--trust-workspace`：钩子和专属 agent 不需要它，加了会让 worktree 中的钩子、MCP 和 agent 无提示加载。`--trust-all-tools` 只是让允许的工具不再弹交互确认，所有工具仍经过钩子和沙箱。
- **专属 agent 配置** `KIRO_HOME/agents/agentrelay-<编号>.json`：
  - `tools` 只开放 `read`、`write`、`shell`；`includeMcpJson: false`，不开子 agent、powers 和网页工具。
  - `hooks` 用 v3 数组格式：`{"name": "agentrelay-guard", "trigger": "PreToolUse", "matcher": "*", "action": {"type": "command", "command": "/Applications/AgentRelay.app/Contents/MacOS/agentrelay guard"}, "timeout": 10}`。
  - `permissions.rules`：凭据位置和 AgentRelay 应用数据目录（本任务 worktree 除外）设 `fs_read`、`fs_write` deny；`/**` 设 `fs_write` deny，`exclude` 为上文的可写范围；任务 worktree 内的 `.kiro/**` 设 `fs_write` deny。这组规则同时约束内置文件工具和沙箱内的 shell 命令。
  - 每个任务在启动前按本任务的 worktree 和编号重新生成这份配置。并行任务各自需要不同的可写范围，因此 agent 名为 `agentrelay-<编号>`，文件为 `agentrelay-<编号>.json`，任务结束后保留，worktree 清理时一并删除。
- **本地命令沙箱** `KIRO_HOME/settings/sandbox.json`：`{"enabled": true, "networkAccess": "DEFAULT_ALLOWED", "fsMode": "allow"}`。stream-json 的 `sandboxStatus` 事件必须报告 `status: active`、`backend: seatbelt`，否则这一轮立即取消，记为「需要你回到电脑前」。项目级 `.kiro/settings/sandbox.json` 只能加严，不能关闭这个沙箱（[Kiro 本地命令沙箱](https://kiro.dev/docs/sandbox/)）。用户的 `~/.kiro` 不参与：专属 `KIRO_HOME` 隔离了用户的 agent、钩子、权限和沙箱设置。
- **同名 agent 覆盖。** 实测 worktree 内的 `.kiro/agents/<同名>.json` 会覆盖专属 agent，钩子随之失效，加不加 `--trust-workspace` 都一样。三层对策：每轮启动前扫描 worktree 的 `.kiro/agents/`，有任何文件名或 `name` 字段以 `agentrelay` 开头的配置就不启动，记为「没做完」并在 `doctor` 报告；上面的 `.kiro/**` 写入 deny 规则；`Policy` 把写 `.kiro/agents`、`.kiro/hooks`、`.kiro/settings` 判为「不做」。
- **每轮启动前的其他检查**：agent 配置和 `sandbox.json` 内容与 AgentRelay 写入时的哈希一致；开启 IDE 登录同步时先运行一次同步（与旧桥接相同）。
- **钩子 `agentrelay guard`。** 输入字段为 `hook_event_name`、`session_id`、`cwd`、`tool_name`、`tool_input`；工具名为 `read_file`（`path`）、`fs_write`（`path`、`text`）、`execute_bash`（`command`、`cwd`）。钩子把输入连同 `AGENTRELAY_TASK`、`AGENTRELAY_RUN` 经 socket 发给后台，后台调用 `Policy` 和 `Approval` 后返回结果：
  - 直接做：退出码 0。
  - 不做：退出码 2，stderr 告诉模型「这一步不能做：<原因>。不要换写法绕过，继续其余工作，并在结果里说明」。
  - 先问你：后台创建确认请求并发出确认卡片，钩子退出码 2，stderr 告诉模型「这一步要主人确认：<动作>。用一两句话说明要做什么、为什么，然后结束这一轮」。实测模型会照此结束这一轮。
  - 已同意的动作：后台找到这个任务上已同意、指纹一致、尚未用过的放行凭证，标记为已用并返回 0。指纹是工具名、规范化后的工具输入和 cwd 的 SHA-256。旧桥接同意后整轮放行，这里只放行被同意的那一个动作；AI 换了写法会再次触发确认。
  - 读不到输入、socket 不通、后台出错或超时（5 秒）：按拦截处理，退出码 2。
- **确认后的继续。** 被「先问你」拦下后，这一轮自然结束，运行记为 `paused_for_approval`，不占任何资源。本人同意时，以 `--resume-id` 开新一轮，prompt 为「主人已同意：<动作>。继续完成任务。」；不同意或超时时，prompt 为「主人没有同意：<动作>。跳过这一步，完成其余工作，并在结果里说明哪一步没做。」两种继续都属于同一个轮次，更新同一张任务卡片。
- **输出解析。** 按行读 stream-json，行长有上限：`runStarted`（`engine` 必须为 `v3`）；`sessionUpdate` 且 `update.sessionUpdate == "tool_call"` 时取 `title` 作为进度步骤，`kind` 为 `read`、`edit`、`execute`；`runFinished` 的 `sessionId`、`status`、`stopReason`、`finalText`；`runError.data.errorType`，`InvalidModelError`、`ServerConnectionResetError` 映射成可读原因，登录失效记为「需要你回到电脑前」；`metadata` 中 `unit=credit` 的值累加为本轮额度，只进本机任务记录。
- **会话。** 会话存放在专属 `KIRO_HOME` 中，与用户的 Kiro IDE 和普通 kiro-cli 会话分开，不存在旧桥接需要处理的 IDE 会话租约问题。同一会话同一时刻只有一个运行（R7.1 的不变量保证）。后台重启后用 `--resume-id` 续接。实测 4 个 `kiro-cli chat` 共用登录并行运行正常。
- **IDE 登录同步。** 参考旧桥接的 `sync_auth.py`，由 AgentRelay 独立实现：
  - 来源：IDE 写入的 `~/.aws/sso/cache/kiro-auth-token.json`，以及同目录下按 `clientIdHash` 命名的 OIDC 客户端注册文件。
  - 目标：kiro-cli 登录库 `auth_kv` 表中的 `kirocli:odic:token` 和 `kirocli:odic:device-registration`。
  - 规则：只在 IDE 登录的指纹变化后才写入；IDE 未变而库中不同，说明 kiro-cli 自己刷新过，不覆盖。写前用 SQLite backup 备份，保留最近几份，写后核对库中内容与 IDE 一致。令牌只在内存中处理，不进日志、诊断或命令行参数。

  首期只支持 IAM Identity Center 登录的 IDE。这两份存储格式都未公开，每次 kiro-cli 或 IDE 版本变化后，须重新验证同步后 `kiro-cli chat` 能正常运行；验证失败时关闭同步，提示用户改用 `kiro-cli login`。

## Codex 执行器

`codex exec` 中途不能停下来等人确认，只能交给自动评审（`--approve-for-me`）或用 `--dangerously-bypass-approvals-and-sandbox` 完全跳过审批，因此可写任务只用 `codex app-server`。以下协议名称和字段来自本机 `codex-cli 0.174.0` 的 `codex app-server generate-ts`，行为来自 `verification/task-1-v3.md`。app-server 标注为 experimental，所以锁定版本，已验证列表目前只有 `0.174.0`。每次启动前用解析过符号链接的真实路径读取版本并启动；版本不在列表中时，该执行器显示「未验证」并停止接单。

- **进程。** 每个任务的每一轮启动一个 `codex app-server --listen stdio://` 进程，**进程的工作目录必须是任务 worktree**：实测 app-server 进程所在目录会自动成为可写目录。这一轮结束后关闭进程。`CODEX_HOME` 指向共用的 `~/.codex` 或专属目录。
- **配置。** app-server 没有 `--ignore-user-config`，共用 `~/.codex` 时会加载用户的 `config.toml`，因此用 `--config` 显式覆盖：
  - `default_permissions="agentrelay"`，`permissions.agentrelay.filesystem` 按「两个执行器共用的约定」写读、写和 deny，`permissions.agentrelay.network.enabled=true`；
  - 关闭 hooks、plugins、apps、browser_use、computer_use、image_generation、memories，`allow_login_shell=false`，`web_search="disabled"`；
  - 用户配置里的每个 MCP 服务器逐个设 `mcp_servers.<名字>.enabled=false`（实测 `mcp_servers={}` 清不掉）。

  启动后先调用 `config/read`（带 `cwd`），取出 MCP 服务器列表，核对全部关闭、上述各项与覆盖值一致，不一致时这一轮不启动。用户配置里新增了 MCP 服务器时，本轮读到后重启 app-server 并补上关闭项。`--print-startup-config` 只输出配置要求，不能用来核对。
- **会话。** `initialize` 之后，首轮调用 `thread/start`：`cwd` 为任务 worktree，`approvalPolicy` 为 `untrusted`，`approvalsReviewer` 为 `user`（不用 `auto_review` 或 `guardian_subagent`），`ephemeral` 为 false，`serviceName` 为 `agentrelay`。**不传 `sandbox`，`turn/start` 也不传 `sandboxPolicy`**：实测两者会覆盖权限配置，使凭据 deny 失效。`thread/start` 响应中的 `sandbox` 应为由权限配置推导出的 `workspaceWrite`，`writableRoots` 与配置一致，不一致时这一轮不启动。接着做时调用 `thread/resume`，参数相同。线程记录写在 `CODEX_HOME` 中：共用 `~/.codex` 时，这些任务会出现在用户自己的 Codex 历史里，用户的 `~/.codex/AGENTS.md` 也会被加载；用 `--private` 可以避免这两点。
- **确认请求。** 实测 `approvalPolicy=untrusted` 下，每条 shell 命令都会发 `item/commandExecution/requestApproval`，包括只读命令，参数含 `command`、`cwd`、`commandActions`。后台收到它、`item/fileChange/requestApproval` 或 `item/permissions/requestApproval` 后，组装 `Action` 交给 `Policy`：
  - 直接做：回复 `accept`，命令在沙箱内运行。
  - 不做：回复 `decline`。实测模型会跳过这一步继续其余工作。
  - 先问你：创建确认请求并发出确认卡片，保持这个 JSON-RPC 请求未回复，本轮的运行时钟暂停。本人同意回 `accept`，不同意或超时回 `decline`，停止任务时回 `cancel`。实测不回复时 Codex 不会自己超时，期限完全由 AgentRelay 计时。
  - `item/permissions/requestApproval` 申请的是额外的沙箱权限，`Policy` 一律判为「不做」，回复不授予任何权限。命令确认请求的 `kind` 为 `writeStdin`（向已在运行的终端写输入）时按「无法判定」处理。
  - 不使用 `acceptForSession`、`acceptWithExecpolicyAmendment`、`applyNetworkPolicyAmendment`。
- **子 agent 和内置 MCP。** 实测子 agent 线程（不同的 `threadId`）的命令同样以 `requestApproval` 发给客户端，并在同一沙箱内运行，所以不需要关闭子 agent。内置 MCP 在用户 MCP 全部关闭后没有可调用的外部服务；`config/read` 的核对是这一点的依据。
- **事件映射。** `item/started` 中 `commandExecution` 映射为「在跑 <程序 子命令>」，`fileChange` 映射为「改了 N 个文件」；`item/completed` 中命令的退出码用于卡片的测试结果；`agentMessage` 的最终文本为结论；`turn/completed` 的 `status` 为 `completed`、`interrupted` 或 `failed`，结合进程退出状态确定本轮结果。按行读取，单行有大小上限。
- **取消。** 实测 `turn/interrupt` 立即返回 `interrupted`，但正在运行的命令进程不会结束，关闭 app-server 后才消失。所以取消顺序固定为：`turn/interrupt`，等待 `turn/completed`，关闭 stdin 并结束 app-server 进程，回收残留的子孙进程。
- **契约测试。** 在任务 6 中对锁定版本录制脱敏后的真实交互夹具（合成仓库、合成内容），覆盖：确认请求的 accept、decline、cancel 和不回复；`turn/interrupt` 加进程回收；`thread/resume`；子 agent 的确认请求；`config/read` 核对不一致时拒绝启动；`thread/start` 响应的沙箱与配置不一致时拒绝启动。版本变化时重跑，全部通过才加入已验证列表。

## 任务、确认和卡片

### 三层对象

- **任务**（`#编号`）：一个分支、一个 worktree、一个执行器会话。编号全局递增，从 1 开始，两个渠道共用。
- **轮次**：本人发的一条消息，首条消息或一次接着做。每个轮次有一张任务卡片。同一个任务同一时刻最多一个进行中的轮次。
- **运行**：一次执行器进程。通常一个轮次一次运行；Kiro 被「先问你」拦下后，确认后的继续是同一轮次里的新运行。同一个任务同一时刻最多一个 `pending` 或 `running` 的运行。

### 入站路由

`IMAdapter` 只把已绑定本人私聊的事件交给 `Router`，其余事件在适配器内丢弃并计数。`Router` 先在同一事务内写入去重键和接单判断（R7.1、R9.4），再按顺序匹配：

| 输入 | 动作 |
| --- | --- |
| 卡片按钮回调（Lark） | 确认请求的决定 |
| 引用确认卡片回复「同意」「不同意」；「同意 #n」「不同意 #n」 | 确认请求的决定 |
| 「停止」；引用任务卡片回复「停止」；「停止 #n」 | 停止（R5.7） |
| 「帮助」 | 回复帮助文案 |
| 引用任务卡片回复其他内容；「#n 内容」 | 接着做：任务空闲时新建轮次；有进行中的轮次时回复「#n 还在做，等这一轮结束后再回复，或回复『停止』」 |
| 其他文本 | 新任务 |

新任务和接着做在创建轮次前做一次整句判定：消息只要求做「不做」清单里的事（例如修改 `~/.ssh`）时，直接回复原因（R5.4、场景 K），不建任务。判定用关键词规则，不调用模型；没命中就照常交给 AI，执行中的动作仍逐个判定。

### 状态

轮次状态：`accepted → running ⇄ waiting_approval → done | not_done | needs_owner`，`not_done` 细分原因 `failed`、`timed_out`、`cancelled`、`interrupted`。

运行状态：`pending → running → succeeded | failed | timed_out | cancelled | interrupted | paused_for_approval`（最后一种只出现在 Kiro）。

确认请求状态：`pending → approved | declined | expired`，`expired` 记录来源 `timeout`、`stop`、`restart`。

- 新任务：事务内分配编号、插入任务、轮次（`accepted`）和运行（`pending`），提交后立即启动。不设并发上限，不排队。
- 领取：`UPDATE run SET state='running', pid=?, started_at=? WHERE id=? AND state='pending'`，影响行数为 1 才启动进程。
- 计时：轮次记录累计运行时长，只在有运行处于 `running` 且没有待确认请求时累加。超过 30 分钟按停止路径结束，原因为 `timed_out`。
- 确认请求：`Policy` 返回「先问你」时，事务内插入确认请求（`expires_at = now + 30 分钟`）、把轮次置为 `waiting_approval`、登记确认卡片待发送，并写审计。
- 决定：按钮、回复、超时任务、停止和重启都用同一条条件更新：`UPDATE approval SET state=?, decided_at=?, source=? WHERE id=? AND state='pending'`，影响行数为 1 的那一方生效。生效方在同一事务内：Codex 记录待回复的决定；Kiro 插入继续用的运行（`approval_id` 唯一），同意时同时写入放行凭证。之后才发请求或启动进程。
- 停止（R5.7）：解析目标任务，事务内写 `cancel_requested_at`；`pending` 运行直接置为 `cancelled`；待确认请求置为 `expired(stop)`；`running` 运行交给执行器取消，进程全部回收后置为 `cancelled`。随后更新任务卡片，回复本人「#n 已停下。改动留在分支 <分支> 里，没有推送。还在跑：#a、#b。」没有可停的任务时回复「现在没有在跑的任务」。

### 卡片

| 卡片 | 何时发 | 内容 |
| --- | --- | --- |
| 任务卡片 | 每个轮次一张，回复在本人消息下面 | 正在做：最近 4 步（第一步写分支，接着做的轮次写「在 #n 的会话里继续 · 同一个分支」），等你确认时显示要确认的事；做完了：结论、分支、本地提交数、改动文件数和增删行数、测试结果、合并命令；没做完：一句原因和下一步；需要你回到电脑前：要做的那一步 |
| 确认卡片 | 每个确认请求一张，另发新消息 | 要做什么、影响、命中的规则、30 分钟期限；Lark 带同意和不同意按钮，钉钉写「长按回复同意或不同意」；决定后改为谁在几点同意或不同意 |
| 完成提醒 | 轮次运行超过 1 分钟且结束时，另发一行 | 「#n 做完了：<结论一句>」或「#n 没做完：<原因>」 |
| 文本回复 | 停止、帮助、欢迎语、整句拒绝、暂停中、需要回电脑后的重复消息 | 按 `interaction-v3.html` 的文案 |

- **测试结果**取自本轮实际运行的命令：最后一条识别为测试的命令（`go test`、`npm test`、`pytest`、`make test` 等）的退出码，能解析出用例数时一并显示；没有识别到测试命令时不显示这一行。
- **需要你回到电脑前**：执行器登录失效、CLI 版本不在已验证列表、钩子或配置检查失败时使用。线路进入暂停，之后本人再发消息只回一句「<原因>还没恢复，这条也处理不了。回到电脑后运行 agentrelay setup。」，不建任务。
- **投递。** 每张卡片有期望修订号和已发修订号，同一张卡片的更新串行执行，进度更新至少间隔 1 秒，Lark 每秒不超过 5 次，终态更新优先并覆盖排队中的进度更新。卡片内容经过长度限制和凭据筛查，不含原始文件、完整工具输出和完整日志。

### 重启恢复

重启先核对受管进程身份（PID 加进程启动时间），清理确认已不属于本实例的残留执行进程，再处理持久状态：

- `pending` 运行：轮次的绑定和执行器配置仍有效时启动一次；无效时轮次记为 `not_done`。
- `running` 运行：记为 `interrupted`，轮次 `not_done(interrupted)`，卡片提示「可以长按回复接着做」，不自动重跑。
- `pending` 确认请求：置为 `expired(restart)`，确认卡片改为「已失效」，之后的点击和回复只返回这个状态。
- 未完成的卡片投递按原标识重试，不新建卡片，不重新执行。

接着做被中断的任务时，Kiro 用 `--resume-id`、Codex 用 `thread/resume` 续接原会话；续接失败时在同一分支上开新会话，卡片注明「原会话无法恢复，已在同一分支上重新开始」。

## 审计

审计表只追加，不更新、不删除，保留 90 天后由后台按天清理。每条记录包含：时间、事件类型、来源渠道、绑定 ID、任务编号、轮次和运行 ID、级别、规则 ID、目标、决定、决定来源。

- 事件类型：`task_created`、`follow_up`、`action_judged`、`approval_requested`、`approval_decided`、`message_refused`、`task_stopped`、`intake_paused`、`intake_resumed`。
- 目标只写脱敏描述：分支名、路径类别（`worktree`、`workspace`、`credential:ssh` 等）、命令的程序和子命令（如 `git push`、`go test`），不写完整命令行、文件内容和消息原文。
- Codex 在 `untrusted` 下不发确认请求就运行的命令，从 `item/completed` 补记为 `action_judged`，决定来源为 `executor_safe_list`。
- 数据库文件权限为当前用户可读写。控制后台按时间倒序展示最近的审计记录。

## 数据模型

原始消息只为执行和恢复保存在 `round.prompt`，轮次结束后清空。数据库、私有运行目录、socket 和日志的权限均限制于当前用户。每一项数据模型决定都配一个守住它最可能被破坏的性质的测试，测试与对应的表结构在同一个提交里实现（tasks 中逐项标出）。

| 记录 | 持久字段 |
| --- | --- |
| `setup_profile` | 渠道绑定引用、所选执行器配置引用、草稿或生效标记、工作区引用、组合验通状态 |
| `executor_profile` | 执行器标识与配置版本、CLI 真实路径和版本、模型、`KIRO_HOME` 或 `CODEX_HOME`、登录和拦截能力验证状态 |
| `workspace` | 仓库真实路径、默认分支、worktree 根目录、记录的 `PATH`、构建缓存目录 |
| `binding` | 渠道、平台、应用和钥匙串引用、组织或租户、本人用户与私聊、身份版本 |
| `inbound_event` | 去重键（唯一）、事件种类、处理结果、关联任务、轮次或确认请求、收到时间 |
| `task_counter` | 下一个任务编号 |
| `task` | ID、编号（唯一）、来源渠道和绑定版本、执行器和配置版本、分支（唯一）、`base_commit`、worktree 路径和状态、会话 ID、`cancel_requested_at`、最近活动时间 |
| `round` | ID、任务、类型（首轮或接着做）、入站事件、`prompt`、状态和原因、累计运行时长、任务卡片、起止时间 |
| `run` | ID、轮次、任务、类型（启动、续接、确认后继续）、`approval_id`（唯一，可空）、状态、PID、进程启动时间、起止时间、脱敏错误码、额度 |
| `approval` | ID、任务、轮次、运行、执行器请求引用（Codex 的 JSON-RPC ID 和 `itemId`）、动作指纹、规则 ID、脱敏摘要、状态、决定时间和来源、`expires_at`、放行凭证使用时间、确认卡片 |
| `card` | ID、渠道、种类（任务、确认、提醒）、平台标识（Lark `message_id` 或钉钉 `cardBizId`，唯一）、私聊、期望和已发修订号、投递状态、脱敏内容 |
| `audit_event` | 见「审计」 |
| `intake_state` | 接单状态、最后更新时间 |
| `control_action` | 时间、动作、来源、关联任务及结果 |

| 决定 | 守住的性质 | 测试 |
| --- | --- | --- |
| `run` 上 `(task_id) WHERE state IN ('pending','running')` 部分唯一索引，领取用条件更新 | 同一个任务不会被两次领取执行，同一时刻最多一个运行 | 两个 goroutine 同时领取同一运行，只有一个成功；在已有 `running` 运行的任务上插入第二个 `pending` 运行失败 |
| `round` 上 `(task_id) WHERE state IN ('accepted','running','waiting_approval')` 部分唯一索引 | 运行中的任务不会被接着做插入第二个轮次 | 任务运行时提交接着做，返回「还在做」且轮次数不变 |
| 确认请求的决定用 `WHERE state='pending'` 条件更新，`run.approval_id` 唯一 | 同一个确认请求点两次、按钮与超时同时发生、按钮与停止同时发生，都只生效一次，Kiro 只启动一次继续运行，Codex 只回复一次 | 并发投递按钮、重复回调、超时和停止，断言决定一条、继续运行一个、执行器收到的回复一次 |
| 放行凭证用 `WHERE grant_used_at IS NULL` 条件更新 | 同意只放行被同意的那一个动作一次 | 同一指纹第二次判定被拦；不同指纹被拦并新建确认请求 |
| 不设并发上限，接单后立即启动 | 调度不会意外串行 | 用夹具执行器同时派 10 个任务，断言 10 个运行同时处于 `running` |
| `task_counter` 与任务插入在同一事务 | 编号和分支名唯一 | 并发创建 50 个任务，编号连续且无重复，分支名无重复 |
| `inbound_event.dedup_key` 唯一，与任务、轮次或决定同事务写入 | 重复投递不新建任务、不重复决定 | 同一消息投递两次只有一个任务；同一回调投递两次只有一次决定 |
| 停止只结束进程，不动 worktree，不推送 | 停止后分支保留、改动保留、没有推送 | 用临时仓库加本地 bare 远端，任务写入未提交文件后停止，断言分支存在、文件仍在、远端 refs 不变 |
| worktree 清理只删干净的 | 有未提交改动的 worktree 不会被删 | 两个超过 7 天的 worktree，一个有改动，清理后只删干净的那个，两个分支都在 |
| 运行时长只在无待确认请求时累加 | 等确认的时间不计入 30 分钟 | 用假时钟，运行 20 分钟、等确认 40 分钟、再运行 5 分钟，不超时 |
| 重启时 `running` 记为中断、待确认请求置为 `expired(restart)` | 重启不会重放运行，旧确认不会在重启后生效 | 构造各状态后模拟重启，断言没有运行被再次启动（`pending` 的除外，且只启动一次），重启后点按钮无效 |
| 审计只写脱敏目标 | 审计记录不含消息原文和完整命令 | 用含随机标记的消息和命令跑完整流程，扫描 `audit_event` 全表不含标记 |
| 本机规则加载时比对 | 本机规则不能放宽默认分级 | 一条把 `git push` 降为直接做的规则使整个文件被拒绝；一条把 `go test` 升为先问你的规则生效 |

## 分发和验收

- 仓库提供同一入口构建 `.app` 和 `AgentRelay-macOS-arm64.zip`。公开发行以 Developer ID 签名，用 `ditto -c -k --keepParent` 封装 ZIP 提交 Apple 公证。公证通过后将票据装订到 `.app`，重新封装最终 ZIP，并验证解压后应用的签名和票据。开发包与公开分发包的产物命名、检查结果明确可辨，缺少签名或公证材料时保留本地构建流程和待验证记录。 [Apple ZIP 公证流程](https://developer.apple.com/documentation/security/customizing-the-notarization-workflow/)
- 自动测试使用合成身份、合成仓库和夹具覆盖四种组合，核对每个组合都调用所选执行器、经过 `Policy` 判定、更新来源渠道原卡。覆盖：渠道绑定、引用回复和文本回退、按钮回调、Kiro 钩子与 stream-json、Codex app-server 契约夹具、`Policy` 的规则表和命令解析、确认的首次决定与超时、接着做、停止、重启、卡片重试、配置切换后旧任务继续走原路由、无隐式改派，以及控制后台的回环监听、未授权访问、跨站写请求、过期会话和接单状态恢复。上表的守护测试全部纳入 `go test ./...`。
- 公开发行验收按 R8.2 从干净支持机型上的已下载 ZIP 开始，在一个本地测试仓库上逐个组合提交真机证据：改代码、跑测试并提交到 `ar/*` 分支；确认的同意、不同意和超时；接着做；至少 4 个任务同时运行；停止后分支保留且未推送；「不做」动作被拦截；重启后中断与续接。另在受控测试租户中断并恢复连接，验证重连后新发的私聊和已知原卡的更新重试；在装有 EDR 的公司电脑上记录 R8.4 的结果。按组合记录版本、实测证据和用时。缺少凭据、平台权限或隔离证据时，记录受影响组合的阻塞并保持其关闭。公开包另核对签名和公证。
