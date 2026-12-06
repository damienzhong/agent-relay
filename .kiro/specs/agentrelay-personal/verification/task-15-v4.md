# 任务 15（v4）验证记录：网页引导

日期：2026-12-07，无人值守，分支 `v4/task15-setup`（从 `spec/write-mode-v3` 的 `cbae957` 开出）。只新建了 `internal/setup` 和 `internal/setup/runcheck`，没有改其他包、`cmd/agentrelay`、design、requirements、tasks.md。测试全部用合成数据和 `t.TempDir()`：假 `kiro-cli`、`codex`、登录 shell、`xcode-select` 都是临时目录里的脚本，GUI、钥匙串、渠道、执行器验证都是假实现；没有运行真实的 `kiro-cli login`、`codex login`，没有访问外网，没有读写 `~/.kiro`、`~/.codex` 和钥匙串。

## 结论

- 引导页的后台部分和页面都做完了：回环 HTTP 服务和访问限制、`go:embed` 页面（欢迎页加 4 个阶段、「已配置」视图）、每一步的检查函数、30 秒轮询和通知、线路状态和草稿的原子切换、执行器检测、一键安装、登录、真实运行验证（接口加 `runcheck` 实现）、工作区。
- 渠道步骤由 `ChannelProvider` 接口提供，这里用假渠道跑通了从欢迎页到「已配置」视图的全流程（`TestPageSmokeFullFlow`，经 HTTP）。
- 任务 15 的「验证」一栏要求的实测（从双击应用开始走完执行器和工作区两个阶段、退出重开、记录每一步检查按钮的实际结果和系统弹窗）**没有做**：GUI 进程（任务 14）还不存在，没有真实的双击入口；`runcheck` 的真实运行按约定留给主会话最后走查。见「没完成的事项」。

## 提交

| 提交 | 内容 |
| --- | --- |
| `c4d434d` | 服务本体：配置、状态文件、步骤和文案、检查函数、视图、动作、线路草稿和原子切换、检测、一键安装、伪终端登录、工作区、HTTP 服务、嵌入页面；向导流程测试 |
| `c904523` | 访问限制、凭据末 4 位、检测、伪终端登录、SHA-256 安装、工作区的守护测试；第一次检测前先记录登录 shell |
| `8dbe043` | `internal/setup/runcheck`：真实运行验证（合成 git worktree 或普通文件夹，真实执行器），测试用执行器夹具 |
| `0d53a36` | 页面冒烟测试（HTTP 全流程）；轮询和通知、绑定候选、外链、线路修复、新工作区类型、effort、Kiro IDE 登录的测试；页面修正 |
| 本记录所在的提交 | `verification/task-15-v4.md` |

## 改了什么

`internal/setup`（包内文件，行号是写本记录时的位置）：

| 文件 | 内容 |
| --- | --- |
| `setup.go` | `Config`（48 行起）、`Service`、`New`（114 行）、`Close`、`Settings()`（185 行）；后台检查用 `goCheck` 去重并显示「正在检查」 |
| `types.go` | 检查项状态 `pass`、`fail`（带 `Code`）、`waiting`、`recorded`，以及未走到的 `todo`；`Item`、`Fix`、`Result`；步骤的静态部分 `Step`、`Link`、`Field`（`Secret` 加 `KeychainRef`）；给其他组件读的 `Settings`（170 行） |
| `interfaces.go` | `GUI`（19 行）、`SecretStore`、`IDELogin` 和 `KiroIDELogin(*kiroauth.Syncer)`、`RunVerifier`、`VerifyRequest`、`VerifyResult` |
| `channel.go` | `ChannelProvider`（18 行）、`Choice`、`ChannelStep`、`Candidate`、`BindingRecord`、`Challenge` |
| `persist.go` | 状态文件 `<应用数据目录>/setup-state.json`（0600，原子替换）：`Flow`（在配置哪个渠道、选了哪个执行器，不存「第几步」）、检查结果、外链「已打开」、确认、凭据掩码、设置、通知权限 |
| `catalog.go` | 欢迎页和内置步骤的文案（取自 `setup-web-v4.html`）、登录和 R2.7 说明、原因代码到「原因和改法」的表、暂停原因的日常说法 |
| `view.go` | `View`：阶段、步骤、`Resume`（按阶段顺序第一个没通过也没跳过的步骤）、`Busy`/`Waiting`（页面据此刷新）；等手机的检查在页面打开时每 3 秒再跑一次 |
| `steps_welcome.go`、`steps_chat.go`、`steps_ai.go`、`steps_ws.go`、`steps_trial.go` | 各阶段步骤的状态、检查函数和按钮；凭据 POST（`Credentials`，92 行）只把末 4 位留给页面和渠道 |
| `configured.go` | 「已配置」视图：线路（暂停原因和「重新检查」、换执行器）、待补的试跑、接单开关、工作区、Kiro 模型和 effort、通知私聊、三项可选功能、继续配置的入口 |
| `actions.go` | 页面动作的分发 `Do`（76 行）和检查的分发 `Check`（56 行，检查完成时等待项有变化才通知） |
| `poll.go` | 30 秒轮询（只跑当前流程里结果为「等待中」的步骤）、通知、`Resume`（86 行：重开页面时重跑本机检查） |
| `profile.go` | 线路和草稿：`storeBinding`、`activate`（197 行，原子切换）、`StartSwitch`（268 行，只换执行器）、`resumeLines` |
| `verify.go` | 按工作区类型做真实运行验证、写 `executor_profile`、effort 不被接受时清掉 |
| `detect.go` | 候选位置和顺序、`Detect`（145 行）、`CheckLogin`（202 行）、`ensureProfile` |
| `install.go` | `InstallSource`、`DefaultInstall`、`Install`（113 行）：下载、SHA-256、解包、版本核对、装进 `tools/<执行器>/<版本>/` |
| `login.go`、`pty_darwin.go`、`pty_other.go` | 官方登录在伪终端里运行（`/dev/ptmx`，新会话、控制终端），15 分钟超时，退出码 0 时自动检查一次 |
| `models.go` | `kiro-cli chat --list-models --format json` 的解析，effort 取值 |
| `workspace.go` | git 检测（`findGit` 71 行）、默认分支、`AnalyseFolder`（206 行）、`AddFolder`（310 行）、改名、移除、按普通文件夹处理 |
| `env.go` | 登录 shell 的 `PATH` 和 `LANG`（`readLoginShell` 29 行）、执行器 CLI 的环境 |
| `auth.go`、`server.go` | 票据和会话（只存 SHA-256）、`Listen`（51 行）、`IssueTicket`（92 行）、`ServeHTTP`（109 行） |
| `web/index.html`、`app.css`、`parts.js`、`cfg.js`、`app.js` | 页面：CSS 直接用 `setup-web-v4.html` 向导部分的规则；`app.js` 换票据、清 fragment、按 `/api/state` 渲染；`parts.js` 各步骤的部件；`cfg.js`「已配置」视图 |

`internal/setup/runcheck`：`runcheck.go`（`Verifier`，实现 `setup.RunVerifier`；合成目录；判定函数）、`items.go`（执行器错误码到检查项）。

## 守护测试与测试函数

| 守住的性质 | 测试函数 |
| --- | --- |
| 只监听 `127.0.0.1`，端口由系统分配 | `TestServerListensOnLoopbackOnly` |
| 其他 Host（`localhost:端口`、`evil.example:端口`、不带端口、`[::1]`）读和写都被拒（421），带有效会话也一样，写不改状态 | `TestOtherHostRefused` |
| 票据只能用一次，过期（2 分钟）、重放、伪造都被拒；跨站换票被拒且不消耗票据；会话 cookie 为 `HttpOnly`、`SameSite=Strict`、`Path=/` | `TestTicketIsOneTimeAndShortLived` |
| 没有会话、闲置 2 小时、超过 12 小时的会话，读和写都被拒（401） | `TestExpiredSessionRefused` |
| 跨站写请求被拒：其他 Origin、`localhost` Origin、`null`、缺 Origin、`Sec-Fetch-Site` 为 `cross-site`/`same-site`、缺或错的防跨站凭据、表单或文本类型、伪造的会话；不返回任何 CORS 头，预检不放行 | `TestCrossSiteWritesRefused` |
| 日志里没有票据、会话 ID 和防跨站凭据 | `TestLogsCarryNoTicketOrSession` |
| 凭据只经 POST 进来，写进注入的钥匙串；页面状态、接口返回、状态文件、渠道收到的值和日志里都没有原值，只有 `••••` 加末 4 位；GET 不接受 | `TestCredentialsComeBackOnlyAsLast4` |
| 页面随包嵌入，带严格的 CSP（`script-src 'self'`、`frame-ancestors 'none'`）、`no-referrer`、`no-store`；嵌入目录外的路径 404 | `TestPageIsEmbeddedWithStrictHeaders` |
| 只更换执行器时复用已验证的绑定：绑定数不变、绑定 ID 不变、渠道没有被重新验通或绑定，切换后只剩一条 `setup_profile` | `TestSwitchExecutorReusesVerifiedBinding` |
| 切换完成前收到的消息仍走生效配置：草稿在验证中时用 `task.Store.Submit` 投递，新任务的执行器是 Kiro；验证通过、原子切换后的新任务是 Codex，旧任务不变 | `TestMessagesBeforeSwitchUseEffectiveLine` |
| 再次打开时从最早一个没通过的检查开始：重启后停在原处；页面关着时 Kiro 登录过期、登录项被关，重开后的 `Resume` 检查到两处，停在更早的「后台运行」，修好后停在「登录」 | `TestReopenResumesAtEarliestFailedCheck` |
| 线路状态 `draft → waiting_for_owner → verifying → active`，验通没全部通过时「看到了」被拒 | `TestLineStatesFollowTheTrial` |
| 检测执行器：临时目录里的假 `kiro-cli`、`codex`（打印版本），经符号链接时显示真实路径，同一个二进制不重复列出，经记录的 `PATH` 找到，未验证的版本（9.9.9）不接受 | `TestDetectFindsFakeCLIs` |
| 只有一个执行器装好并登录时自动选它，两个都可用时让本人选 | `TestOnlyReadyExecutorIsChosen` |
| git 检测在没有 git 时不调用 `/usr/bin/git`：`xcode-select -p` 失败、记录的 `PATH` 里的 `git` 是指向 `/usr/bin/git` 的符号链接时，按普通文件夹处理，启动过的程序只有 `xcode-select` | `TestGitDetectionNeverStartsUsrBinGit` |
| 一键安装用本地假服务器：哈希不符时拒绝安装，`tools/` 里没有留下文件，检测也找不到；哈希相符时装进 `tools/codex/0.174.0/codex` 并被检测为 `tools`，没有碰 shell 配置 | `TestInstallChecksSHA256` |
| 安装源必须是已验证版本、HTTPS（或回环测试地址）、有 SHA-256、成员路径不逃出解包目录；默认源不带哈希（不在代码里编哈希） | `TestInstallSourceMustBePinnedAndChecked` |
| `kiro-cli login` 在伪终端里运行（假脚本记录 `[ -t 0 ] && [ -t 1 ]`），退出后自动用 `whoami` 检查通过 | `TestLoginRunsOnPseudoTerminal` |
| 「复用 Kiro IDE 登录」默认关，打开前不调用同步；打开后先同步再检查，IDE 没登录时给原因 | `TestKiroIDELoginReuse` |
| 模型取自 `--list-models` 的 JSON，非普通值的 ID 丢掉；effort 只接受 5 个值；页面说明 steering、MCP | `TestModelListAndEfforts` |
| 记录登录 shell 的 `PATH` 和 `LANG`（profile 自己的输出不影响） | `TestLoginShellRecordsPathAndLang` |
| git 工作区：只有 `master` 时直接选，`main`、`master` 都在时必须选；按普通文件夹处理来回切换 | `TestGitWorkspaceAndDefaultBranch` |
| 普通文件夹超过上限（5GB 加 1 字节的稀疏文件）时拒绝添加 | `TestPlainFolderOverLimitRefused` |
| iCloud 云盘位置有提示；同名（不分大小写）要改名；重复添加被拒；移除只标记 `removed_at`，文件夹不动；工作区记录了登录 shell 的 `PATH` | `TestFolderChecksAndNames` |
| 后台实读一次被拒时，原因是 `folder_access_denied`，按钮经 GUI 打开「文件与文件夹」 | `TestFolderBackgroundAccessDenied` |
| 等待类检查由后台轮询（间隔常量 30 秒）；点「提醒我」之前不请求通知权限、不发通知；权限给了之后状态变化发一次通知，没变化不发 | `TestWaitingCheckPolledAndNotified` |
| 「不是我」作废候选、不建绑定；「是我」建一个绑定和一个草稿，渠道收到 `Bound` | `TestBindingCandidateConfirmAndReject` |
| 外链只记录「已打开」，不算通过 | `TestExternalLinkOnlyRecordsOpened` |
| 暂停的线路（`login_expired`）在引导页重新检查通过后回到 `active`，调度器拿到 `ResumeLine` 的结果；没通过时保持暂停 | `TestRepairResumesPausedLine` |
| 添加另一种类型的工作区后，「已配置」视图要求补做那种类型的真实运行验证，通过后消失 | `TestNewWorkspaceKindNeedsItsOwnRealRun` |
| 模型不接受所设的 effort 时清掉并说明（R2.3）；真实运行失败时这一步不通过、记 `failed`、「试一下」被挡住 | `TestRefusedEffortIsCleared`、`TestFailedRealRunKeepsStepOpen` |
| 页面冒烟：起服务、票据换会话、GET 页面和资源、经 HTTP 走完假渠道加假执行器的全流程直到「已配置」视图，再用「已配置」视图改接单开关（写 `intake_state`，来源 `setup`）、可选功能、模型和 effort、工作区名字、通知私聊、移除工作区 | `TestPageSmokeFullFlow` |
| 向导全流程（服务层）：可选功能默认关、通知私聊默认第一条线路、验证请求带模型 | `TestWizardWalksToConfiguredView` |
| 真实运行验证：git 用合成仓库加 `ar/1/verify` worktree 和对象目录，plain 用普通目录，都在 `req.Dir` 里，规则用真实的应用数据目录；运行 ID 远离数据库的编号 | `TestKiroGitVerificationPasses`、`TestPlainVerificationUsesAPlainFolder` |
| 没有收到判定请求（Kiro 的 guard 请求、Codex 的 requestApproval）时验证不通过，即使运行本身成功 | `TestNoJudgedRequestFails` |
| 执行器的错误码对到各自的检查项，之前的项通过、之后的项未走到 | `TestExecutorCodesMapToTheirItems` |
| 验证运行里只放行「直接做」的动作（推送被拒） | `TestOnlyAllowedActionsAccepted` |
| effort 可选值原样返回；Kiro 没有 guard 服务时报错 | `TestEffortOffersReturned`、`TestKiroNeedsGuardServer` |

## 命令和结果

全部在 worktree 根目录、后台运行（日志在 `/tmp`，工作区外）。机器上同时有别的 agent 在跑测试，负载 9 到 13。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 无输出，退出码 0 |
| `go test -count=1 ./...` | 全部 `ok`（23 个有测试的包，其中 `internal/setup` 41.7 秒、`internal/setup/runcheck` 1.2 秒），没有 FAIL |
| `go test -count=1 -race ./internal/setup/...` | `internal/setup` 29.3 秒 ok，`internal/setup/runcheck` 1.9 秒 ok |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 退出码 0 |
| 页面脚本：`osascript -l JavaScript` 对 `parts.js`、`cfg.js`、`app.js` 做 `new Function(源码)` | 三个都通过语法检查 |
| 页面渲染：临时测试把向导 12 个时点的 `/api/state` 导出成 JSON，用 node 加最小 DOM 替身载入三个脚本逐个渲染（临时文件已删） | 12 个都渲染出当前步骤的标题，没有 `undefined`、`[object Object]`；第一个时点确认读完票据后调了 `history.replaceState` 清掉 fragment |

## 关键反证

1. **去掉 Host 校验**（`server.go` 的 `if r.Host != s.addr` 改成 `if false && …`），跑 `TestOtherHostRefused`：失败，`GET /setup`、`GET /api/state`、`POST /api/action` 在 Host 为 `localhost:端口`、`evil.example:端口`、`127.0.0.1`（不带端口）、`[::1]:端口`、`evil.example` 时全部 200，并且「a refused write changed the state」。说明带着正确 Origin 和会话的请求（DNS 重绑定的场景）只有 Host 校验能挡住。改回后通过。
2. **让「只换执行器」的草稿立刻生效**（`StartSwitch` 删掉旧行、以 `effective=1, line_state='active'` 插入新行），跑 `TestMessagesBeforeSwitchUseEffectiveLine`：失败，切换验证进行中投递的消息被拒（`task: workspace kind not verified for this executor`），没有走原来的生效配置。改回后通过。

两处改动都用 `git checkout -- <文件>` 还原，`git diff` 为空后才继续。

## 接口说明

### 任务 14：组装、GUI 接口和票据签发

```go
svc, err := setup.New(setup.Config{
	DB: db, Tasks: task.New(db, time.Now),
	DataDir: appData, Home: home, User: user, TmpDir: realTmp, // DataDir、TmpDir 都是真实路径
	GUI:      gui,                 // 实现 setup.GUI，经 GUI 进程执行
	Secrets:  keychain,            // Set(service, account, value)，即改写后的 internal/secret
	Channels: []setup.ChannelProvider{dingtalkSetup, larkSetup}, // 任务 16、17
	Verifier: &runcheck.Verifier{Guard: guardSrv, Logf: logger.Printf},
	IDELogin: setup.KiroIDELogin(&kiroauth.Syncer{Paths: kiroauth.DefaultPaths(home, appData)}),
	LineResumed: func(ctx context.Context, r task.Resumed) { scheduler.Start(r.Runs) },
	Logf: logger.Printf, // 只收到方法、路径、拒绝原因和错误码
})
srv, err := setup.Listen(svc, setup.ServerOptions{}) // 127.0.0.1:系统分配的端口
url, err := srv.IssueTicket() // control.sock 的「申请票据」：返回 http://127.0.0.1:<端口>/setup#<票据>
defer srv.Close(); defer svc.Close()
```

- **票据**：一次性，2 分钟有效（`DefaultTicketTTL`），只存 SHA-256。页面读到 fragment 后立刻 `history.replaceState` 清掉，再 POST `/api/session` 换会话；会话 cookie `agentrelay_setup`（`HttpOnly`、`SameSite=Strict`、`Path=/`），闲置 2 小时或满 12 小时失效。每次换票时调用 `svc.Resume()` 重跑本机检查。`agentrelay setup` 和 GUI 进程都走 `IssueTicket`。
- **`setup.GUI`**（`interfaces.go` 19 行起），后台需要 GUI 会话时调用，错误会显示为「AgentRelay 的窗口进程没在运行」：
  - `AppStatus` → `{Path, InApplications(/Applications 或 ~/Applications), Translocated, Admin}`；结果缓存 5 秒。
  - `MoveApp` → `{Moved, Dest, Relaunched, Code}`，`Code` 为 `cancelled`（密码框点了取消）或 `no_permission`。移动后 GUI 进程重启应用并用新票据打开页面。
  - `LoginItem` → `enabled`、`requires_approval`（在「登录项」里被关）、`not_registered`、`not_found`。
  - `OpenSettings(pane)`：`login_items`、`files_and_folders`、`notifications`。
  - `PickFolder`、`PickExecutable`：`NSOpenPanel`，取消返回 `setup.ErrCancelled`。
  - `RequestNotifications`：只在本人点「提醒我」时调用，返回是否允许。
  - `Notify(Notification{Title, Body, Step})`：点通知时打开引导页（新票据），页面自己从最早没通过的一步开始。
- **给其他组件读的设置**：`svc.Settings()` 返回 `NotifyBinding`（0 时为第一条配置完成的线路）、`IDEPush`、`DailyStatus`、`LarkMenu`（都默认关）、`KiroIDELogin`（开着时组装 `kiro.Executor.AuthSync`）、`LoginPath`、`Lang`（执行器 `Env.Path`、`Env.Lang`；工作区行上另有 `login_path`）。接单开关直接写 `intake_state`（`task.Store.SetIntake`，来源 `setup`）。
- **执行器配置**：引导页按 `(executor, cli_path, cli_version)` 建 `executor_profile`，`home_dir` 为 `<应用数据目录>/kiro-home` 或 `~/.codex`；Kiro 的 `model`、`effort` 在同一行，改动时 `config_version + 1`。一键安装的下载源用 `Config.Install` 注入，没有 SHA-256 的源不提供（默认源都没有，见「没完成的事项」）。

### 任务 16、17：渠道步骤提供者

实现 `setup.ChannelProvider`（`channel.go` 18 行起），`ID()` 为 `binding.channel`（`lark`、`dingtalk`）。方法可能被 HTTP 处理和轮询同时调用，要并发安全；`Steps` 每次刷新页面都调用，不能访问网络。

- **步骤**：`Steps` 返回 `[]ChannelStep`，每步是 `Step`（文案、`How`、外链 `Link`、检查按钮 `Check`、`Wait`、`Pend`、`OK`、`Adv`、额外按钮 `Actions`、部件 `Widget`）加状态（`Done`、`Skipped` 的原因、`Data`）。记录的键是 `<渠道>/<步骤 ID>`。文案是纯文本，反引号里的内容显示为代码，其余一律转义。部件：`code`（`Data: {"code": "验证 4M8D", "hint": …}`）、`qr`（`{"image": "data:image/png;base64,…", "url": …, "title": …, "expires": "10 分钟内有效"}`，二维码图片由提供者生成）、`bind`（见下）、空（只有说明、外链和检查按钮）。
- **检查函数**：`Check(ctx, step)` 返回 `Result`，每项 `pass`、`fail`（`Code` 加可选的 `Fix{Title, Text, Button, Action, Jump}`，`Jump` 填要退回的步骤键，如 `dingtalk/publish`）、`waiting`（后台每 30 秒再查，页面开着时每 3 秒，变化时按本人选择发通知）、`recorded`（平台查不到，只记录确认，验通时再查）。`Act(ctx, step, action)` 处理 `Actions` 和 `Fix.Action` 的按钮。外链只由引导页记录「已打开」，不要当作通过条件。
- **凭据**：步骤的 `Form` 里 `Secret: true` 的字段必须给 `Keychain: &setup.KeychainRef{Service, Account}`。引导页收到 POST 后先写钥匙串，再调 `Submit(ctx, step, values, secrets)`：`values` 是非密钥字段，`secrets` 只有掩码（`••••` 加末 4 位，8 个字符以下只有 `••••`）。需要密钥时自己从钥匙串读，读到 `-25293` 时在检查结果里请本人重新粘贴。
- **绑定**：发验证码的那一步设 `Widget: setup.WidgetBind`。本人发来验证码、平台字段核对通过后，`Candidate` 返回 `{Summary（时间、会话类型、发送人末 6 位）, Details, Binding: BindingRecord{Platform, AppID, KeychainRef, TenantID, OwnerUserID, OwnerChatID}}`。本人点「是我」时引导页在一个事务里写 `binding` 和草稿 `setup_profile`，再调 `Bound(ctx, bindingID)`（标记验证码已用、发欢迎语）；「不是我」调 `Reject`（作废验证码）。这一步是否通过由引导页按草稿判断，`Done` 不用填。
- **验通**：执行器真实运行验证通过后，「试一下」调 `StartVerify(ctx, bindingID)` 拿到本人要发的 `Challenge{Text, Hint}`（带一次性标记，并让正式接收路径对它回验证卡片），线路进入 `waiting_for_owner`；`VerifyStatus(ctx, bindingID)` 是这一步的检查函数，按顺序返回「收到你的消息（身份匹配）」「卡片已发出」「卡片已更新」以及 Lark 的「按钮回调已收到」，还没到的项为 `waiting`。第一项通过时线路进入 `verifying`；全部通过后本人点「看到了」，草稿原子切换为生效线路（`active`），同一渠道原来的线路随之删除。后台重启后挑战作废，引导页会重新调 `StartVerify`。
- **重开页面**：`Resume` 会对之前通过、带检查按钮的渠道步骤再跑一次 `Check`，用来发现凭据或连接失效。

### 执行器真实运行验证

`setup.RunVerifier.Verify(ctx, VerifyRequest)`：引导页在 `<应用数据目录>/verify/` 下建空目录 `Dir`，用完删除；`Env` 是真实运行的环境（`DataDir` 为真实的应用数据目录，规则据此生成），`Git` 是检测到的 git。返回的 `Items` 按 `setup.VerifyLabels(执行器)` 的顺序：Kiro 为版本、钩子自检、登录、`runStarted.engine`、`sandboxStatus`、guard 判定请求；Codex 为版本、`config/read`、登录、`thread/start` 沙箱、`requestApproval`。全部 `pass` 才算通过；结果用 `task.Store.SetRunCheck` 写进 `executor_profile` 的 `git_run_check` 或 `plain_run_check`。`EffortOffers` 不为空时引导页清掉 effort 并说明。

`runcheck.Verifier` 是真实实现：合成目录里 git 为 `repo`（`main` 一个提交）加 worktree `copy`（分支 `ar/1/verify`）和对象目录 `objects`（`info/alternates` 指向 `repo/.git/objects`），plain 为普通目录；另有 `inbox`、专用 `tmp`（`TMPDIR`）、Kiro 专用的 `kiro-home`（不碰真实的 `KIRO_HOME`，登录本来就共用）。运行 ID 为 `2^50` 加随机数，任务编号 1。prompt 是 `runcheck.Prompt`（只运行 `pwd`）；判定函数用 `policy.New` 加这个合成环境，只放行「直接做」。Kiro 用 `kiro.Executor.RunReport`（需要后台的 `guard.Server`），Codex 用 `codexapp.Executor`（`Effort: "low"`，`CheckCodexDir` 恒为 nil，因为合成副本和基线都没有 `.codex/`）。超时 5 分钟。主会话做真实走查时可以直接组装它，或者跑任务 8、9 的真实运行测试。

## 规格没写、本任务自己定的细节

1. **引导页自己的状态放在文件里。** 数据模型没有放本人的选择、检查结果、外链标记、确认、凭据掩码、通知权限和「已配置」视图里那些设置（通知私聊、三项可选功能、复用 IDE 登录、`LANG`）的地方；又不能改 `0001_init.sql`（别的任务在并行改 `internal/store` 的使用方），所以放在 `<应用数据目录>/setup-state.json`（0600，原子替换），其他组件经 `Service.Settings()` 读。不存「第几步」。
2. **执行器配置按 CLI 分行。** `executor_profile` 按（执行器、真实路径、版本）建行，换路径或版本就是另一行，原线路在新行验证通过、原子切换之前不受影响。模型和 effort 在同一行上改，`config_version + 1`，不重做真实运行验证（验证查的是登录、钩子、沙箱，模型不影响；模型不可用由运行时的 `invalid_model` 说明）。
3. **切换时删除旧的生效行。** 原子切换在一个事务里删除旧的生效 `setup_profile`（没有外键指向它，任务记的是绑定和执行器）再把草稿设为生效。只换执行器的草稿和生效行同一个绑定；新绑定的草稿替换同一渠道原来的线路和其他草稿。每个绑定最多一个草稿。
4. **访问限制的具体值。** 票据 2 分钟、一次性；会话闲置 2 小时、最长 12 小时；Host 必须是 `127.0.0.1:<端口>`（否则 421）；写操作要求 `Origin` 等于本服务、`Sec-Fetch-Site`（有时）为 `same-origin`、`Content-Type: application/json`、`X-AgentRelay-CSRF` 等于会话的凭据；换票接口不要求凭据（还没有会话），但同样校验 Origin。所有响应带 CSP（不允许内联脚本和内联样式）、`no-store`、`no-referrer`、`X-Frame-Options: DENY`，不带 CORS 头。页面读到票据后立刻清 fragment，不等换完。
5. **凭据掩码。** 8 个字符及以上显示 `••••` 加末 4 位，更短的只显示 `••••`，避免短值被看出大半。
6. **登录 shell。** 按 design 运行一次 `$SHELL -lc`，用标记把 `PATH` 和 `LANG` 框起来，profile 自己打印的东西不影响；第一次检测执行器之前记录一次（检测要用记录的 `PATH`），添加工作区时再记录一次并写进 `workspace.login_path`。`$SHELL` 没有时用 `/bin/zsh`。
7. **git 检测的口径。** `<文件夹>/.git` 是目录才可能是 git 工作区（`.git` 是文件的链接 worktree、子模块按普通文件夹处理）；有可用的 git、`rev-parse --is-bare-repository` 为 `false`、至少有一个本地分支，才按 git 工作区处理，否则按普通文件夹处理。git 调用都用 `worktree.Repo.Command` 的加固（`GIT_DIR`、无 fsmonitor、无钩子）。记录的 `PATH` 里解析到 `/usr/bin` 的 git 一律跳过。
8. **后台实读一次**：列目录并从第一个普通文件读 1 字节；读写权限用 `access(2)` 判断，不往本人的文件夹里写探测文件。
9. **iCloud 提示**：在 `~/Library/Mobile Documents` 下，或者在「桌面」「文稿」里且 iCloud 云盘里有同名的 `Desktop`、`Documents` 目录时提示。只提示，不阻止。
10. **名字**：取目录名，最多 64 个字符，不含 `/`、换行；与未移除的工作区比较时不分大小写（`/ws` 按名字找）。
11. **线路暂停的「重新检查」。** `login_expired` 重跑登录检查；`dependency_missing` 由依赖检查自动恢复，引导页只说明；其他原因重跑所有在用工作区类型的真实运行验证。通过后调 `task.Store.ResumeLine`，结果交给 `Config.LineResumed`。
12. **通知**：只在上一次结果是「等待中」、这次状态变了时发；轮询只跑当前流程里等待中的步骤；页面开着时，等手机的那几步每 3 秒重跑一次检查，让页面实时显示每一环。
13. **步骤位置。** 「后台运行」检查放在欢迎页（design：第一次双击时 GUI 先注册登录项，等后台就绪才打开页面）；「试跑一次」放在「选工作文件夹」最后（design：真实运行验证在选完文件夹之后），「试一下」要求它先通过。
14. **一键安装的落地**：`tools/<执行器>/<版本>/`，压缩包只接受普通文件和目录、拒绝链接和逃逸路径，顶层可执行文件改名为 CLI 的名字；装好的路径记为本人选择的 CLI，检测时排第一。
15. **登录进程**：15 分钟没完成就结束；退出码为 0 时自动做一次登录检查，页面自己往前走。
16. **真实运行验证**的隔离：专用 `KIRO_HOME`、运行 ID `2^50` 起，避免和真实任务的 agent 文件、guard 登记冲突；Codex 用 `effort: low`（任务 8 留给验证用的设置）。

## 和 `setup-web-v4.html` 不一致的地方

design 写明 `setup-web-v4.html` 是界面依据、但「控制后台、git 仓库放回和按文件选择冲突的部分首版不做」，并且后来的 design 改动了几处，以下按 design 做：

| 原型 | 实现 | 依据 |
| --- | --- | --- |
| git 随应用打包，不引导装命令行开发者工具 | 不随包附带 git；先 `xcode-select -p`，再找记录的 `PATH` 里的 git；没有 git 时按普通文件夹处理并说明 | design「macOS 分发及启动」、第 4 步 |
| 「开启后台运行」是「试一下」的最后一步 | 欢迎页的「后台运行」检查（读登录项状态，被关时给打开设置的按钮） | design：第一次双击时先注册登录项、等后台就绪再打开引导页 |
| 「连接 AI 助手」最后一步「选模型，试跑一次」 | 这一阶段只选模型和 effort；「试跑一次」移到「选工作文件夹」最后，按 git、普通文件夹分别做 | design「验通」、第 3、4 步 |
| Kiro 登录检查的第二项「登录有效（试着开一次会话）」 | 登录步骤只用 `whoami`；会话检查在真实运行验证里 | 同上 |
| Kiro 登录是外链 `app.kiro.dev/signin` | 按钮让后台在伪终端里运行 `kiro-cli login`，由它打开浏览器，页面显示「已打开浏览器，登录后回来点检查」 | design 第 3 步、task-1-v4 P2 |
| 「试一下」是派第一个任务，检查项含「AI 开始干活」「AI 做完了」 | 验通不调用执行器：收到消息并核对身份、卡片发出、卡片更新、Lark 按钮回调，最后本人确认「看到了」 | design「验通」、R4.1 |
| 完成页「打开控制后台」 | 「去「已配置」页面」；「已配置」视图按 design 的列表实现（原型里没有这个视图） | design「已配置视图」，控制后台首版不做 |
| 「先不移」的提示指向控制后台的设置 | 改为「以后再双击打开这一页还可以移」 | 同上 |
| Codex 登录的详细信息提到专属登录 `--private` | 去掉 | design 只用共用的 `~/.codex` |
| 每步一段逐帧操作动图 | 右侧面板循环显示「怎么做」的每一条并高亮对应的说明，写明「正式版在这里放真实页面录制的动图」 | 原型自己的「设计决定」：正式版在真实页面录制，列为发版检查项 |
| 评审面板、检查清单表、系统弹窗表等设计稿章节 | 不进产品页面 | 设计稿专用 |
| 内联样式、内联事件 | 全部改成类名和事件委托，CSP 不允许内联 | 访问限制 |

## 对规格的影响

没有改 design、requirements、tasks.md。建议：

1. **design「数据模型」**：引导页的设置（通知私聊、IDE 完成推送、每日状态、Lark 机器人菜单、复用 Kiro IDE 登录）和记录的 `LANG` 没有字段；现在放在 `setup-state.json`，由 `Service.Settings()` 提供。宜加一张单行表（例如 `setup_settings`），或者在数据模型里写明这个文件；`LANG` 可以和 `login_path` 一起记在 `workspace` 上。
2. **design「进度」**：写明执行器草稿的做法：同一个绑定、复制渠道的验通状态、验证期间线路状态为 `verifying`、通过后在一个事务里删除旧的生效行并把草稿设为生效；改模型和 effort 在原配置上改（`config_version + 1`），不另建草稿、不重做真实运行验证。
3. **design「线路暂停」**：写明「出问题的那一步」怎么对应：`login_expired` 对应登录检查，`dependency_missing` 由依赖检查自动恢复，其余原因对应重新做一次真实运行验证。
4. **design「访问限制」**：补上具体值和多出的两项校验：票据 2 分钟、会话闲置 2 小时或满 12 小时失效、Host 不符返回 421；写操作另外要求 `Sec-Fetch-Site` 为 `same-origin`（浏览器带了这个头时）和 JSON 请求体；页面读到票据后立刻清 fragment。
5. **design 第 3 步**：检测顺序前面加上「本人选择或一键安装的可执行文件」。一键安装的官方下载地址和 SHA-256 要在发版时（任务 21）从官方发布处填入，并写进 R8.4 的放行说明；现在 Kiro 官方安装包的地址还不知道，Codex 用 `rust-v0.174.0` 的 `codex-aarch64-apple-darwin.tar.gz`。只核对 SHA-256，没有核对签名（R2.1 写的是「签名或哈希」）。
6. **design 第 4 步**：写明 `.git` 是文件（链接 worktree、子模块）或仓库没有本地分支时按普通文件夹处理；名字比较不分大小写。`plaincopy.Measure` 会走完整个目录树，本人选了很大的文件夹（例如家目录）时检查要等很久，宜加一个超过上限就停的统计。
7. **design「验通」**：写明「试一下」排在执行器真实运行验证之后（线路生效时就能接单）；Codex 的验证会在共用的 `~/.codex` 里留下一个线程，出现在本人的 Codex 历史里，宜像 `/use` 的分叉一样用 `thread/delete` 删掉。
8. **`setup-web-v4.html`**：「开启后台运行」的位置、「试一下」的检查项、「选模型，试跑一次」的位置、「打开控制后台」与 design 不一致（见上一节），宜按 design 改稿，免得以后的任务按旧稿做。
9. **tasks.md 任务 15 的验证**：「从双击应用开始」的实测依赖任务 14 的 GUI 进程，宜写明依赖，或挪到任务 14 之后、和任务 20 一起做。

## 没完成的事项和阻塞

- **实机走查没有做（阻塞）**：任务 15「验证」要求从双击应用开始走完执行器和工作区两个阶段、退出重开、记录每一步检查按钮的实际结果和系统弹窗。GUI 进程、`control.sock` 的票据和真实的 `NSOpenPanel` 属于任务 14，还没有；这里只有假实现。`runcheck` 的真实运行（真实 kiro-cli 3.8.2、codex-cli 0.174.0）按约定留给主会话最后走查。所以没有勾选任务 15。
- **一键安装默认不提供**：默认源没有 SHA-256（Kiro 还没有下载地址），页面只显示「我自己装」「选择可执行文件…」「重新检测」。机制和拒绝哈希不符的行为已用本地假服务器验证。
- **动图**没有录制（见上文）。二维码图片由任务 17 的提供者生成。
- **P23、P24 仍是阻塞**：iCloud 只在云端的文件、后台和执行器子进程访问「文稿」等位置是否再弹授权，都没有实测；页面按 design 给提示、后台实读一次判断、失败时引导到系统设置。
- 「已配置」视图没有「重新配置这个聊天工具」（换一个应用）和「移到应用程序」的入口；激活逻辑支持同一渠道的新草稿替换旧线路（`activate`），只差界面入口。
- 「复制诊断信息」只包含各步骤的状态和原因代码。

## 清理

临时文件都在工作区外的 `/tmp`：测试日志、导出的视图 JSON、node 渲染脚本、伪终端原型，已删除。worktree 里导出视图用的临时测试文件 `zz_dump_test.go` 在提交前删除，没有进入版本管理。
