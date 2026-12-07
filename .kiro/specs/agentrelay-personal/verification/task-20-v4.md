# 任务 20（v4）验证记录：后台组装、本机模拟渠道、端到端和诊断

分支 `v4/task20-assembly`（基于 `spec/write-mode-v3` 的 38c7cbd，中途合并了 `spec/write-mode-v3` 的 0369aee：Lark 渠道和 `im.TextMessage.Key`，没有冲突）。

## 结论

- `internal/app` 的真实组装替换了任务 14 的空实现，`agentrelay serve` 用它；`serve --foreground --dev` 用本机模拟渠道 devchat 代替真实渠道。
- 进程内端到端测试覆盖四种组合（Lark 式 / 钉钉式 × Kiro 式 / Codex 式夹具）的 13 个流程、普通文件夹的放回和冲突和撤回（两种样式）、`control.sock` 的 status 和 stop，全部通过。
- 真实执行器的端到端跑了两次：第一次 Kiro 6/6 通过，Codex 5/6（普通文件夹那一步里模型用 `python3` 读 stdin 改文件，被判为「无法判定」要先问，测试没有去同意，8 分钟超时）；还暴露出两个执行器都只在结束时报告会话，后台停止打断的第一轮重放时开了新会话、Codex 线程没被记下。修复后跑第二次，结果见下文。
- 组装时查出并修了两处已有逻辑的问题：执行器在启动进程前的检查失败（登录过期、版本不在列表、钩子自检、依赖缺失）以前不会被记录，轮次一直挂着；同一执行器的多个配置都从版本 1 开始，运行可能用了草稿配置的模型。
- 真机项（Lark、钉钉、四种组合的手机验收）全部阻塞，步骤列在最后。tasks.md 没有勾选任务 20。

## 接着上次的工作

上次运行中断时留下的未提交改动，核对后能编译、测试通过、方向和 design 一致，原样整理为两个提交：

- `f51dcf2`：`executor.FileReturnInstructions`（design「附件」的原文），Kiro 写进专属 agent 配置的 `prompt`，Codex 写进 `thread/start` 和 `thread/resume` 的 `developerInstructions`。用本机 `codex app-server generate-ts` 生成的类型核对过：`ThreadStartParams`、`ThreadResumeParams`、`ThreadForkParams` 都有这个字段。
- `d9a0db0`：`scheduler.StopIntake`（停接单后不再启动运行，新消息留到下次启动）和 `CopyCleaner`（每天清理删掉副本后通知 idesessions 删 Codex 分叉），含 `shutdown_test.go` 的两个测试。

## 组装了什么

`app.Assembly.Build`（`internal/app/assemble.go`）在已迁移的数据库上按顺序构造，`cmd/agentrelay serve` 传入 `Assembly{Dev, DevAddr}.Build`：

| 部件 | 怎么接 |
| --- | --- |
| 钥匙串 | `app.Keychain`（`internal/secret`）；测试注入内存实现，不碰登录钥匙串 |
| 卡片 | `card.Notifier`，`Outbound` 按渠道注册表取适配器，`Secrets` 汇总各渠道内存里的应用密钥；`Files` 为空（发回文件由调度器经附件服务发，回复里的【文件】行已被取走） |
| 附件 | `attachments.Service`，`Files` 取适配器的 `im.Files`，`Screen` 用 `redact.Screen` |
| 渠道 | `internal/app/channels.go` 的显式列表：`larkFactory`（Lark 适配器加 larksetup 步骤提供者）；`--dev` 时换成 devchat 的两种样式。钉钉合并后在列表里加一行 `dingtalkFactory{}`，文件里写了加法 |
| 执行器 | 注册表里的 `profileKiro`、`profileCodex`：每次运行按 `executor_profile` 取 CLI 路径（优先这条线路自己的配置，其次同版本号、最新的），Kiro 每个 CLI 路径一个 `kiro.Executor`，`KIRO_HOME` 固定 `<数据目录>/kiro-home`（与 idesessions 一致），开了「复用 Kiro IDE 登录」时 `AuthSync` 先同步；Codex 每次运行一个 `codexapp.Executor`，`CODEX_HOME` 取配置的 `home_dir`。`RepoGitDir`、`GitDir`、`CheckCodexDir`、`Unjudged` 接调度器 |
| guard | `app.Run` 起的 `guard.sock` 交给 Kiro 执行器，判定函数是调度器的 `Callbacks.Judge` |
| 调度器 | `scheduler.New`：Notifier、附件、`pushproxy.Proxy`、`putback.Service`、`idesessions.Service`（也是 `SessionPrompts` 和 `CopyCleaner`）；Git 按引导页的口径检测（`xcode-select -p`，再找记录的 PATH 里 `/usr/bin` 以外的 git） |
| 会话接手 | `idesessions.New`，Codex 经 `codexThreads`（每次调用取最新的 Codex 配置和登录 shell 的环境） |
| 引导页 | `setup.New`：执行器验证 `runcheck.Verifier{Guard}`；GUI 请求经 `control.GUIQueue` 交给窗口进程（`--dev` 时由 devchat 代答）；钩子文件接口 `setup.HookFiles` 由 `idesessions.Hooks` 实现；`LineResumed` 启动被提升的轮次；`setup.Listen` 在 127.0.0.1 随机端口 |
| 重启恢复 | 构造完、接收事件之前 `scheduler.Recover`；推送开着时 `Hooks.Refresh` 重写命令不对的钩子文件 |
| 运维 | `ops.New`，`Requeued` 取这次恢复重新入队的轮次数，依赖检查用同一个 git |
| control.sock | 票据来自引导页（`IssueTicket` 拆成端口和票据），status 的线路（含连接和登录）、任务、7 天没动还留着的副本、模拟渠道地址，stop，`ide-notify` 交给 idesessions |
| 停止 | 先停接单；调度器 `Shutdown` 取消并等回收：回收了的运行记 `interrupted`、轮次不结束，卡片写「后台停止了，重启后接着做」，下次启动重放一次；截止时还没回收的留 `running`，下次启动按 PID 清理后重放。随后卡片最多再投递 3 秒（`Notifier.Drain`），再关渠道、引导页和其余部件 |
| 每天的清理 | 调度器的 `Daily`：审计 90 天、副本（删掉时通知 idesessions 删 Codex 分叉）、放回备份、附件暂存 |

## devchat 的接口（`internal/im/devchat`）

只在 `agentrelay serve --foreground --dev [--dev-addr 127.0.0.1:<端口>]` 时构造（`--dev` 不带 `--foreground` 时退出码 2）。地址写在日志 `app: devchat (the local simulated channel) at …`，`agentrelay status` 和 `doctor` 也会显示。两种样式同时在线，用的是数据模型认得的两个渠道 ID：

| 样式 | 渠道 ID | 身份（固定） | 卡片 |
| --- | --- | --- | --- |
| Lark 式 | `lark` | App `devchat-lark`，本人 `ou_devchat_owner`，私聊 `oc_devchat_lark` | 有按钮；任务卡片回复在本人消息下；同一个幂等键再发返回同一条消息 |
| 钉钉式 | `dingtalk` | App `devchat-dingtalk`，本人 `devchat_staff_owner`，私聊 `cid_devchat_dingtalk` | 没有按钮；卡片的键就是消息 ID（cardBizId），同一个键再发即覆盖；更新不存在的卡片返回错误（卡片渲染器据此重发） |

HTTP 接口（JSON；只接受 `Host` 为它自己的地址、没有 `Origin` 头、写请求 `Content-Type: application/json`，浏览器里的页面驱动不了它）：

| 接口 | 作用 |
| --- | --- |
| `GET /api/state` | 两种样式的身份、生效绑定 ID、是否在接收、闸门丢弃计数、当前验证码和最近的验通口令；GUI 等待中的请求和日志 |
| `POST /api/send` `{channel, text, files[], quote, sender, chat, group, again}` | 以本人（或 `sender` 指定的别人、`group` 群聊）发私聊；`files` 是本机绝对路径（读进内存当附件，按扩展名分图片和文件）；`quote` 是被引用的消息 ID（长按回复）；`again` 把之前的一条消息按原 ID 和去重键再投一次（平台重投）。返回 `message_id` 和 `result`：`admitted`、`setup`（被引导页的验证码或验通取走）或闸门的丢弃原因（`sender`、`group`、`unbound` 等）；返回时调度器已经处理完 |
| `POST /api/click` `{channel, message_id, button 或 index, sender}` | 点 Lark 式卡片的按钮（钉钉式返回 400）；返回结果和回调应答的卡片（`Notifier.Latest`） |
| `GET /api/messages?channel=&after=` / `GET /api/messages/{id}` | 所有消息（入站、出站文本、卡片的当前内容和修订次数、文件），按序号 |
| `GET /api/files/{id}` | 机器人发回的文件内容 |
| `GET /api/gui`、`POST /api/gui {kind, path, cancel}`、`POST /api/gui/app {path, in_applications, translocated, admin, login_item}` | GUI 代答：选文件夹（`pick_folder`）和可执行文件（`pick_executable`）的面板等一个回答（可以先给，留给下一个面板）；模拟的应用位置和登录项状态；通知、打开系统设置、请求通知权限只写日志（`devchat gui: …`） |

步骤提供者（每种样式一个，`setup.ChannelProvider`）：「本机模拟渠道」说明一步（检查接口在运行），「发验证码」一步（`验证 XXXX-XX`，10 分钟、一次性，只有模拟的本人从私聊发才成为候选，别人发的记 `other_sender`）；「是我」后发欢迎语（`card.Welcome`）；验通走正式路径：`验通 XXXX` 经同一套身份核对后由 `Notifier.Verify` 发卡片、原地更新，Lark 式再点「收到了」变成「已验通」，钉钉式三项即通过。消息存在 `<数据目录>/devchat.json`，后台重启后已发的卡片还能更新。

## 规格没写、本任务自己定的细节

1. **`--dev` 时 devchat 代替真实渠道。** 数据模型的 `channel` 只允许 `lark`、`dingtalk`，一个渠道 ID 只能注册一个适配器，所以模拟渠道以这两个 ID 出现，真实的 Lark（以后的钉钉）不连接；`binding.platform` 为 `devchat`。不带 `--dev` 时 devchat 不构造。
2. **执行器的 CLI 按运行取。** 引导页可能在后台运行中新建配置，所以不在启动时固定路径：每次运行取这个任务所在线路的生效配置（执行器相同时），否则同版本号的、最新的。运行的模型和 effort 也优先取线路自己的配置（见下文修复 2）。
3. **Kiro 的 `KIRO_HOME` 固定为 `<数据目录>/kiro-home`**，不取 `executor_profile.home_dir`，因为 idesessions 复制会话也认这个位置。
4. **git 和 LANG 在启动时定。** `scheduler.Config.Git`、`Lang` 是启动时的值；引导页之后才记录的登录 shell PATH 和 LANG，下次启动生效。没有找到 git 时用 `/usr/bin/git`（只有 git 工作区才会调用，添加 git 工作区时引导页确认过 git 可用；不见了时依赖检查会报）。
5. **停止的细节**：回收了的运行由新的 `task.Store.InterruptRun` 记 `interrupted`、清掉 `last_output_at`（与重启时丢掉最后一次输出之后的时间一致），轮次保持进行中；有本人停止或超时请求的轮次不写「后台停止了」。卡片投递最多再等 3 秒（`app.Run` 等各部件 5 秒）。
6. **GUI 请求的映射**：`AppStatus.Admin` 由后台用 `access("/Applications", W_OK)` 判断；`OpenSettings` 由后台自己 `open x-apple.systempreferences:…`（LaunchAgent 在本人的图形会话里）；窗口进程没有选可执行文件的请求种类，`PickExecutable` 返回说明（见「对规格的影响」）。`move_app` 的 `target_exists` 映射为 `MoveResult.Code`。
7. **IDE 完成推送的钩子文件**：引导页「已配置」里列出每个工作区要写的文件（git 仓库另写 `.git/info/exclude` 一行），点「确认写入并开启」才写，同名的别的文件不动；推送开着时新加的工作区再列出来等确认；关闭删除；移除工作区删除它的文件。
8. **status 的任务**：`accepted` 显示为 `running`；`queued` 字段是排在进行中那一轮后面的条数。`control.Status` 新增 `kept`、`dev_chat` 两个可选字段（Swift 只用 ping、ticket、gui，不受影响）。
9. **doctor**：数据库只读打开；后台在运行时用它的 status（连接、登录、保留副本的原因），不在运行时从库里读；执行器检查用 ops 的同一个探针（路径、可执行、已验证版本），登录检查运行 `kiro-cli whoami` 或 `codex login status`，不打印它们的输出；每一行输出过 `redact.Screen`。

## 组装时查出并修掉的问题

1. **启动前检查失败的运行挂住**（`f182261`）。两个真实执行器在启动进程前的检查失败（Kiro：`kiro_missing`、版本、`whoami`、副本里的 `.kiro`、钩子自检、配置哈希；Codex：找不到 CLI、版本）都返回 Result 而不调 `Started`；`FinishRun` 只结束 `running` 的运行，于是运行一直 `pending`、轮次停在「正在做」、每次 Tick 再试一遍，「需要你回到电脑前」从来不出现（调度器测试的假执行器总是先 `Started`，所以没测出来）。现在：带 `NeedsOwner` 的先暂停线路，运行记 `failed`、轮次 `needs_owner`（新的 `task.Store.OwnerPending`，停止原因仍优先），排队的轮次等线路恢复；其他启动前的拒绝记 `not_done(failed)` 和执行器的错误码。守护测试 `TestChecksBeforeTheStartNeedTheOwner`（登录过期、钩子自检、版本、依赖缺失四种）。
2. **运行用了草稿配置的模型**（`ce39a6d`）。每个 `executor_profile` 都从 `config_version = 1` 开始，`task.Store.Run` 按（执行器、版本号）取最新一行的模型和 effort，引导页给另一个 kiro-cli 建的草稿配置会把它的模型借给正在跑的线路。现在同版本号里优先这条线路自己的配置。守护测试 `TestRunUsesTheLinesProfile`。
3. **会话只在结束时报告**（`39a98f1`，第一次真实端到端发现）。后台停止打断的第一轮没有记下会话，重放时开了新会话（design：用原会话续接），Codex 的那个线程留在 `~/.codex` 里、AgentRelay 不知道它。现在 `executor.Callbacks.Session` 在 Codex 的 `thread/start`、`thread/resume` 返回时、Kiro 第一次在 stream-json 里看到会话时调用，调度器当场记下。守护测试 `TestSessionKnownBeforeTheRunEnds`。

## 端到端测试清单（进程内，`go test ./internal/app/`）

`app.Run` 加真实组装，渠道是 devchat（经它的 HTTP 接口扮演本人），执行器是 `executortest` 夹具（`e2e_ai_test.go`：按消息里的指令写文件、删文件、先问、等待、报告测试、发回文件；Kiro 式先问时暂停、确认后续跑，Codex 式判定阻塞到决定；重放时跳过等待），合成的 git 仓库（带本地 bare 远端 `origin`）和普通文件夹都在 `t.TempDir()`，CLI 路径指向打印已验证版本的合成脚本（依赖检查因此不暂停线路）。

| 测试 | 内容 | 结果 |
| --- | --- | --- |
| `TestE2E/{lk,lc,dk,dc}` | 每个组合依次：新任务（分支上有提交、本人的工作目录不变）、接着做和排队（排队卡片、3 轮都做完、不建新任务）、`/new`、`/ws`（切到普通文件夹，副本在克隆目录，文件夹不变）、先问你并同意后本轮放行（只有 1 条确认请求）、不同意、确认超时（`expires_at` 拨到过去，Tick 记 `expired/timeout`）、停止（Lark 点「停止」按钮，钉钉引用卡片回复「停止」，`not_done(cancelled)`）、重启重放（运行被领取后重启后台：`replay_count = 1`、卡片写「后台停止了」、执行器收到重启提示）、代为推送（确认卡片写明分支；远端只多出 `ar/<n>/*`，没有 `other`；`proxy_action` 成功）、附件收发（图片和文本文件进收件目录、prompt 两行「主人发来了文件」，回复里的【文件】作为任务卡片的回复发回）、`/pause` 后不建任务、`/resume`、`/status`、别人和群聊的消息被闸门丢弃 | 通过 |
| `TestE2EPlain/{lark,ding}` | 普通文件夹：放回（按钮 / 引用回复「放回」），冲突（本人在电脑上改过，冲突卡片，「都用 AI 改的」/「都用 AI 的」），撤回（引用回复「撤回」/「#n 撤回」）后恢复到放回前 | 通过 |
| `TestE2EControl` | `control.sock` 的 status：线路（渠道、执行器、active、连接 online）、正在做的任务、模拟渠道地址；stop：后台退出，运行记 `interrupted`，再启动后这一轮做完 | 通过 |
| `devchat` 包 | 两种样式的验证码绑定（别人发的不算）、欢迎语、验通走正式路径（Lark 点「收到了」）；接口拒绝带 Origin、Host 不符、非 JSON 的请求；GUI 面板先答和等待时答、取消 | 通过 |
| `setup` 包 `TestIDEPushWritesHookFilesOnlyAfterConfirmation` | 不确认不写、确认后只写不冲突的、关闭删除、移除工作区删除 | 通过 |
| `cmd` 包 `TestDoctorSetupChecks` | 后台没运行时 doctor 报暂停的线路和怎么办、CLI 不见了、工作区不在了、模拟渠道没启用，名字里的令牌显示为 [已隐藏] | 通过 |
| `scheduler` 包 | `TestShutdownInterruptsAndTheNextStartReplays`、`TestShutdownDeadline`、`TestStopIntakeKeepsArrivalsForTheNextStart`、`TestDailyCleanupTellsSessions`、上面三条修复的守护测试 | 通过 |

## 对规格的影响

没有改 design、requirements、tasks.md。建议：

1. **design「状态」运行状态**：补上 `pending → failed`：执行器启动进程前的检查没通过（没有进程）时运行直接失败，带 `NeedsOwner` 的轮次记 `needs_owner` 并暂停线路（修复 1）。
2. **design「macOS 分发及启动」stop**：写明截止时间内回收了的运行当场记 `interrupted`、轮次不结束；截止时还没回收的保持 `running`，下次启动按 PID 加启动时间清理后再重放；卡片在关闭渠道前最多再投递几秒。
3. **design「重启恢复」和「两个执行器共用的约定」**：会话 ID 在执行器一知道就记下（Codex 的 `thread/start`、`thread/resume` 响应，Kiro 第一次报告会话的事件），重放才能用原会话续接，Codex 的线程也不会落在 AgentRelay 不知道的地方（修复 3）。
4. **design「数据模型」`executor_profile`**：每行的 `config_version` 都从 1 开始，`task` 上只记执行器和版本号，分不出是哪一行；建议 `task` 记 `executor_profile_id`（首版没有发布，可以直接改 0001），现在的做法是优先线路自己的配置（修复 2、组装细节 2）。
5. **design「macOS 分发及启动」GUI 进程的职责、R2.1「也允许用户选择可执行文件」**：窗口进程（Swift）没有选可执行文件的请求种类，引导页的「选择可执行文件…」现在只能报说明；需要在 `control` 协议和 `App.swift` 加 `pick_executable`（任务 14 或 21）。打开系统设置由后台直接 `open` 设置面板的 URL，不经窗口进程。
6. **design「网页引导和草稿状态」第 4 步、「接单开关和运行状态通知」**：git 路径和 LANG 在后台启动时确定，引导页之后记录的登录 shell 环境下次启动生效；首次配置时添加 git 工作区的机器若只有命令行开发者工具以外的 git（极少见），要重启一次后台。
7. **design「接手 IDE 会话和 IDE 完成推送」**：开启前列出文件并确认、新工作区再确认、关闭删除、移除工作区删除它的钩子文件，已按 design 实现在引导页的「已配置」视图；`/use` 和推送回复的组装按任务 18 的接口。
8. **design「分发和验收」自动测试**：进程内端到端（devchat 加 executortest 夹具）可以作为「用合成身份、合成仓库和夹具覆盖四种组合」的实现；本机模拟渠道只在 `serve --foreground --dev` 下存在，建议在 design 里写一句它的边界（不出本机、只接受本机非浏览器的 JSON 请求、不随 launchd 启动）。
9. **tasks.md 任务 20 的验证**：真机项全部阻塞（下节），自动化和真实执行器的端到端已完成，建议任务 20 拆成「组装与诊断」（可勾）和「真机联调」两项，或者等真机完成后一起勾。

## 真机项（全部阻塞）

阻塞原因：本机没有 Lark 国际版测试租户的应用和账号，没有钉钉企业内部应用的开发者权限，也没有可以操作的手机（按要求不碰真实账号和真实私聊）。钉钉渠道（任务 16）还在另一个 worktree，没有合并。步骤（四种组合各做一遍，在合成 git 仓库上，结果写进本节）：

1. 引导页验通：Lark 扫码新建应用（或已有应用贴凭据）、发验证码、「是我」、试一下（含「收到了」按钮）；钉钉按开发者权限、凭据、机器人能力、权限、发布、验证码、试一下。
2. R8.2 流程：改代码、跑测试并提交到 `ar/*`；确认的同意（同意后本轮其他动作直接做）、不同意、超时；默认接着当前任务、运行中排队、`/new`；4 个任务同时运行；停止后分支保留且未推送；同意后代为推送到测试远端并开 PR；「不做」的动作被拦；重启后自动重放和续接；收发附件。
3. R4.4 运行中停止：进程释放（`ps` 里没有这次运行的 kiro-cli / codex）、副本和改动保留、没有放回和推送、原卡更新为「没做完」。
4. 合成普通文件夹：改文件、放回、冲突选择（Lark 按钮，钉钉长按回复）、撤回。
5. 「需要你回到电脑前」：分别制造执行器登录过期（`kiro-cli logout` / 换一个没登录的 `CODEX_HOME`）、版本不在列表（换一个其他版本的 CLI）、钩子自检失败（让应用路径失效）、依赖缺失（把 CLI 改名），看卡片、线路暂停、`agentrelay doctor` 的提示和恢复。
6. 钉钉合并后：在 `internal/app/channels.go` 的列表里加 `dingtalkFactory{}`，再按上面跑钉钉 → Kiro、钉钉 → Codex。

## 真实端到端（`AGENTRELAY_E2E_REAL=1`）

命令（worktree 根目录，后台运行，日志写文件，末尾写结束标记）：

```sh
(AGENTRELAY_E2E_REAL=1 go test ./internal/app/ -run 'TestRealE2E' -count=1 -v -timeout 90m > /tmp/t20/real-e2e.log 2>&1; echo "END rc=$?" >> /tmp/t20/real-e2e.log) &
```

`TestRealE2E`（`internal/app/e2e_real_test.go`）先 `go build` 出 `agentrelay`（Kiro 钩子命令和 guard 的对端校验要用应用的 `agentrelay`），再对每个执行器起一个后台：devchat（Lark 式），合成 git 仓库（`a.txt` 加一个检查 `a.txt` 为 2 的 `Makefile`，本地 bare 远端 `origin`）和合成普通文件夹都在 `t.TempDir()`。Kiro：kiro-cli 3.8.2（`~/.local/bin/kiro-cli` 解析后的真实路径），`KIRO_HOME` 为临时数据目录下的 `kiro-home`，模型 `claude-haiku-5.5`，登录共用 kiro-cli 的官方登录。Codex：codex-cli 0.174.0（`/opt/homebrew/bin/codex`），共用 `~/.codex` 的登录，effort low，只用 `--config` 覆盖，不写 `config.toml`；结束后按记录的会话和副本路径 `thread/list` 找出这次的线程逐个 `thread/delete`。步骤：改文件并跑 `make test`、先问你并同意（同一轮第二条先问你直接做）、`git push origin HEAD:other` 代为推送到 bare 远端、`sleep 300` 时点「停止」、`sleep 20` 时重启后台后重放、普通文件夹里改文件。

| 次 | 时间 | 结果 |
| --- | --- | --- |
| 1 | 2026-12-07 10:28–10:43（901 s） | Kiro 6/6 通过（214 s）。Codex 5/6：普通文件夹那步失败——模型用 `python3` 读 stdin 追加一行，Policy 判为「无法判定」要先问，测试没有去同意，等「做完了」8 分钟超时。另外查出两个线程没被删：重启那一轮第一次运行的线程、普通文件夹那轮的线程，原因是会话只在运行结束时报告（修复 3）。这两个线程随后用 `thread/list`（按副本路径）找到并 `thread/delete` 删掉；记录到的 5 个线程由测试删掉 |
| 2 | 修复 3 和测试改进（遇到先问你就同意，按副本路径补删线程）之后（408 s） | 全部通过：Kiro 6/6（194 s），Codex 6/6（212 s）。Kiro 那一轮两条 curl 都按本轮放行（审计 `ask.upload:round_approved` 两条），Codex 一条确认加一条本轮放行；Codex 普通文件夹那步又遇到 `python3 stdin` 的「无法判定」，同意后做完；重启的那一轮用原会话续接（卡片没有「原会话无法恢复」）；Codex 6 个任务的 6 个线程都已删除 |

两次运行都没有动用户自己的 codex app-server 守护进程（`ps` 核对过，测试只结束自己启动的 `codex app-server --listen stdio://`）。

## 实际命令和结果

都在 worktree 根目录；长的放后台、日志写 `/tmp/t20/`、末尾写 `END`。机器负载 7–15（用户自己的 Kiro IDE、Docker、Chrome），没有残留的测试进程。

| 命令 | 结果 |
| --- | --- |
| `go build ./... && go vet ./internal/executor/... ./internal/scheduler/... && go test ./internal/executor/... ./internal/scheduler/...`（接手上次的改动时） | 通过 |
| `git merge spec/write-mode-v3` | 自动合并，没有冲突；合并后 `go vet ./...`、`go test ./...` 通过 |
| `go test ./internal/app/ -run 'TestE2E' -count=1 -v` | `TestE2E` 4 个组合各 13 步、`TestE2EPlain` 2 个、`TestE2EControl` 全部 PASS（约 28 s） |
| `go test ./internal/im/devchat/ -count=1 -v` | 3 个测试 PASS |
| `sh /tmp/t20/smoke.sh`（构建后 `serve --foreground --dev`、`status`、`setup --no-open`、`GET /api/state`、带 Origin 的 POST、`doctor`、`stop`） | status 显示模拟渠道地址；票据地址 `http://127.0.0.1:<端口>/setup#…`；带 Origin 的请求 403；doctor 报「! 模拟渠道：已启用」；stop 后日志 `app: stopped` |
| `AGENTRELAY_E2E_REAL=1 go test ./internal/app/ -run 'TestRealE2E' -count=1 -v -timeout 90m`（两次） | 见上节：第一次 Kiro 6/6、Codex 5/6；第二次 12/12 |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 无输出 |
| `go test ./... -count=1`（最后一次，全部提交之后） | 38 个包 ok，3 个包没有测试文件，没有失败 |
| `go test -race ./internal/app/... ./cmd/... -count=1` | `internal/app` 35.6 s ok，`cmd/agentrelay` 9.9 s ok |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

## 没完成的事项和已知缺口

- 真机项全部阻塞（上节）；tasks.md 任务 20 没有勾选。
- 引导页的真实走查留给主会话按 `walkthrough-plan.md` 做；这里只用脚本冒烟了 `serve --dev`、票据和 devchat 接口，没有用浏览器点页面。
- 窗口进程没有选可执行文件的请求（对规格的影响 5）。
- git 路径和 LANG 只在启动时确定（对规格的影响 6）。
- 真实端到端依赖本机已登录的 kiro-cli 和 Codex；模型可能选 Policy 判不了的写法（两次都遇到 `python3 stdin`），测试遇到先问你就同意。
- `TestRealE2E` 的「停止」只核对了运行记 `cancelled` 和卡片，没有单独用 `ps` 核对进程树（执行器的契约是 Result 在进程和子孙都回收后才返回，任务 7–9 的测试守着它）。

## 提交

`f51dcf2`、`d9a0db0`（接着上次的工作），`0a06e8e`（合并 `spec/write-mode-v3`），`15f9235`（Shutdown、InterruptRun、Drain），`99ba955`（钩子文件确认），`f182261`（启动前检查失败），`d585a3f`（组装、devchat、`serve --dev`），`61014bc`（进程内端到端），`c383994`（devchat 测试），`2b6baee`（doctor），`b8a801d`（真实端到端测试），`4e20b68`（走查说明、status 显示模拟渠道），`ce39a6d`（线路自己的配置），`39a98f1`（会话一知道就记），以及本记录。

## 清理

- 测试的数据目录、合成仓库都在 `t.TempDir()`，由测试删除；冒烟用的 `/tmp/t20/walk` 用相对路径删除。
- 删除 Codex 孤儿线程用的临时测试文件 `internal/app/zz_threads_test.go` 用完即删，没有进入版本管理。
- `/tmp/t20/` 下的日志在本记录提交后删除（用相对路径）。
- 没有用 `pkill` 一类按模式结束进程，没有动用户的 codex app-server 守护进程；没有注册登录项、没有移动应用、没有打开浏览器；没有 `export` 全局变量（`AGENTRELAY_E2E_REAL=1` 只作为那一条命令的前缀）。
