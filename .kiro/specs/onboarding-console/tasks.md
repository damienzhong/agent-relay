# 实施任务：新引导和控制台

依据：`requirements.md`、`design.md`、`prototypes/`。每一项完成后：相关包测试通过、改动的 Go 文件已格式化、单独提交一次。勾选前在这一项下面写明验证结果；只做了一部分的不勾，写明做了哪些。真机项由本人做，没做的写明没做。

## 阶段 0：规格和基线

- [x] 0.1 写规格（requirements.md、design.md、tasks.md）和原型（prototypes/）。验证：文件存在，R 编号和 P 编号的交叉引用已检查。
- [ ] 0.2 基线测试：改动前在分支 `feat/onboarding-console` 上跑一次 `go test ./...`，结果写进 `verification/baseline.md`。验证：日志末尾有 `END`；已知偶发失败 `TestApprovedRoundMovesToANewCard` 单独记下。

## 阶段 1：实测（结果写 `verification/probes.md`）

- [ ] 1.1 P44 扫码「链接失效」：抓 `RegisterApp` 返回的授权地址和两种 begin 域名，对照 Lark 文档和 SDK 版本查原因。**真机**：本人用手机扫。结论决定 R2 的默认 mode。
- [ ] 1.2 P45、P46：扫码建一个测试应用，比较扫码人 `open_id` 和该应用下发消息的 `open_id`；查应用是否带 `card.action.trigger` 和 `im:resource`。**真机**。
- [ ] 1.3 P47：用一个测试应用的凭据，逐个调查机器人能力、权限、事件订阅、回调订阅、发布状态和可用范围的接口，记下能查到的和查不到的。不用旧桥接正在用的应用。
- [ ] 1.4 P48：测试应用先用一个进程建长连接，再用 AgentRelay 连同一个应用，记下 Lark 的返回和事件分发。
- [ ] 1.5 P49：applink 打开机器人私聊，手机和电脑 Lark 各试一次。**真机**。
- [ ] 1.6 P50：飞书、钉钉的安装位置和 bundle ID（没有本机安装时查官方安装包）。
- [ ] 1.7 P51：Kiro IDE 最近文件夹的三处来源，在本机读一遍，记下字段和时间来源；写一个合成的测试夹具（不含本机真实路径）。
- [ ] 1.8 P52：续接一个 IDE 会话后，看 IDE 里原会话的模型有没有变。
- [ ] 1.9 P53：额度接口能否只用 kiro-cli 登录调用。
- [ ] 1.10 P54：多跑几轮，核对 `contextUsage.usagePercentage` 和 IDE 的 Context Usage；查会话文件里有没有同一个数。
- [ ] 1.11 P55：跑 20 条样例任务记判断的耗时和 credits；记下不同网络下 `--list-models` 的结果；记下 kiro-cli、codex 连接的模型服务主机名（R13.2 用）。

## 阶段 2：数据和基础

- [ ] 2.1 迁移 `0006_owner_permission.sql`（design 五）。先写：`store` 的迁移测试，旧库升级后表存在、外键生效。
- [ ] 2.2 迁移 `0007_run_route.sql`：`run` 加 `model`、`effort`、`route_reason`、`route_credits`、`context_pct`。先写：迁移测试。
- [ ] 2.3 `setup.Settings` 新增字段和默认值（design 九）。先写：旧状态文件缺这些键时取默认值的测试。
- [ ] 2.4 `task.SourceConsole`、`SourceOwnerRule`；`Decide` 接受 `SourceConsole`。先写：`task` 的测试，console 来源能同意、拒绝，重复决定只认第一次。
- [ ] 2.5 体检搬进 `internal/doctor`（design 八），CLI 输出不变。先写：把 `cmd/agentrelay/doctor_*_test.go` 的断言改成对新包；CLI 的输出快照不变。

## 阶段 3：判定和确认

- [ ] 3.1 `policy.Decision.Branches`：`git branch -d/-D`、`git push --delete`、`git push <remote> :<branch>`、`git worktree remove` 填字面目标；非字面值留空。先写：`policy` 的表驱动测试。
- [ ] 3.2 `gitrepo.IsAncestor` 和 worktree 分支查找（R15.1）。先写：合成仓库的测试，已合并、没合并、判断不了三种。
- [ ] 3.3 `owner_permission` 的读写（`task` 或新文件 `internal/task/perm.go`），`FolderOf(path)` 严格查找。先写：测试，路径在别的文件夹或不在任何文件夹时返回 false。
- [ ] 3.4 `judgeAction` 接入放开的权限；`ApprovalInput.Preapproved`（design 五）。先写：`scheduler` 的测试，Kiro 和 Codex 各一遍：推送放开后不发确认卡片、PushProxy 执行、审计 `owner_allowed` / `owner_rule`；依赖、丢弃改动、已合并分支删除；没合并的分支仍然先问；别的文件夹不受影响。
- [ ] 3.5 「不做」不受开关影响：所有开关全开，对每条 `deny.*` 规则断言仍然拒绝。
- [ ] 3.6 修 `TestApprovedRoundMovesToANewCard` 的竞态：`approvalCreated` 和 `decided` 对同一轮加锁（`judge.go`）。先写：`-count=200` 下不再失败。
- [ ] 3.7 本轮放行可关、确认等多久可改（design 五「全局设置」）。先写：关掉后同一轮第二个「先问你」仍发确认卡片；等待时间改成 10 分钟后新确认的 `expires_at` 正确，已发出的不变。
- [ ] 3.8 `Scheduler.DecideConsole`（design 四）。先写：控制台同意后 Lark 确认卡片改成「在电脑上同意 · 时间」、Kiro 续跑插入、Codex 判定被唤醒；已在 Lark 上决定时返回已有结果。

## 阶段 4：借鉴旧桥接的能力

- [ ] 4.1 router 解析 `/opus`、`/sonnet`、`/haiku`、`/keep` 前缀进 `Action.ModelHint`、`Action.Keep`。先写：`router` 的测试，只认开头，去掉前缀后的正文正确，`/opusx` 不算。
- [ ] 4.2 `internal/modelroute`：`Classify` 和档位映射（R11.1）。先写：用 `executortest` 的假 kiro-cli 测解析、超时、失败回默认；映射函数的表驱动测试（有 Claude 三档、只有 grok 等）。
- [ ] 4.3 调度器接入自动选模型（R11.2）：指定优先、续跑沿用、只升不降、开关关掉用设置。`run` 记录模型、原因和判断 credits；卡片页脚加原因（R11.3）。先写：`scheduler` 测试；卡片快照有意改变的逐个看 diff。
- [ ] 4.4 `stream.go` 解析 `contextUsage.usagePercentage` 进 `Result.ContextPct`，记进 `run.context_pct`。先写：用现有 testdata 的解析测试。
- [ ] 4.5 上下文交接（R12、design 七）。先写：`scheduler` 测试，超过门槛时先跑交接轮、新一轮不带 `--resume-id`、卡片有说明；`/keep` 不交接；交接失败照常在原会话。
- [ ] 4.6 `internal/kirousage`（R13.1，按 1.9 的结论）。先写：用合成响应的测试；查不到时返回「查不到」不报错。
- [ ] 4.7 健康状态：模型服务连通、电源（R13.2、R13.3）。先写：`pmset` 输出解析的测试（接电源、用电池、没有电池）。
- [ ] 4.8 每日小结的时间、并发上限（R8.3、R15.2）。先写：`ops` 按 `DailyAt` 发；`scheduler` 达到上限时排队，卡片写「排在别的事后面」。
- [ ] 4.9 续用 IDE 会话后改回模型（R14，按 1.8 的结论；不需要就勾掉并写明）。

## 阶段 5：引导后端

- [ ] 5.1 阶段改为 `env`、`chat`、`try`（design 一），`View.Banner`；App Translocation 时 `env/confirm` 被挡住。先写：`setup` 的 flow 测试，三屏顺序、`Resume` 推导、提示条出现和消失。
- [ ] 5.2 `detect_im.go`（R1.2，按 1.6）。先写：用临时目录里的合成 `.app` 测四种组合（Lark、Lark + 钉钉、只有飞书、都没有）。
- [ ] 5.3 `recent.go`（R1.4，按 1.7）。先写：合成的 `storage.json`、`workspace.json`、`session.json` 夹具；不存在、不可读、数据目录里的路径被去掉；格式不认识时跳过。
- [ ] 5.4 `oldbridge.go`（R1.7）。先写：测试文件里只有 `LARK_APP_ID` 被读出；有 Secret 行时内存和日志里都没有它（检查返回值和 `Logf` 输出）。
- [ ] 5.5 `env/confirm` 的「下一步」：一次完成选渠道、选执行器、添加文件夹；任何一步失败留在第 1 屏。git 仓库有未提交改动时的提醒（R1.4）。先写：`setup` 测试。
- [ ] 5.6 AI 助手面板：登录、安装、后台自动验证（R2.6、R2.7）。先写：验证没跑完时第 ② 屏可以「下一步」，第 ③ 屏的第一个任务等验证通过才开始（R3.6）。
- [ ] 5.7 Lark 三种 mode 和 `lark/own`（design 二）：检查清单的 `Pass` / `Fail` / `Later`、`Fix.Copy`、「再查一次」；换 token 失败的两种可能；和旧桥接 App ID 相同时的提醒。先写：`larksetup` 测试，用 `larktest` 的假开放平台。
- [ ] 5.8 绑定和验通合成一步（design 三）：`onFirstMessage`、`ContactCard`、`onContactButton`、扫码路径和其他路径的确认规则、「不是我」、确认后第一个任务交给调度器。先写：`larksetup` 和 `app` 的端到端测试（`internal/app/e2e_*`）：扫码人对上时只点 Lark 按钮；对不上时要两边都确认；别人点按钮不改结果；群聊和其他应用零执行；确认前重启时页面提示再发一次。
- [ ] 5.9 钉钉放进新框架：验证码在第 ② 屏最后，验通在第 ③ 屏，逻辑不变。先写：现有钉钉 setup 测试全部通过。

## 阶段 6：控制台后端

- [ ] 6.1 `ConsoleBackend` 和 `GET /api/console`、`/api/console/tasks`（design 四）。先写：`setup` 的 server 测试，没有会话时 401，`Host` 不符 421，数据字段齐全。
- [ ] 6.2 动作 `approve`、`stop_task`、`perm`、`setting`、`test_notify`、`doctor`、`uninstall`。先写：每个动作的 server 测试；写操作缺 CSRF 时拒绝。
- [ ] 6.3 审计查询和 CSV 导出（R9）。先写：筛选、翻页、CSV 转义；只出现审计表里的字段。
- [ ] 6.4 权限和设置变更：同一事务写审计 `setting_changed`，提交后发通知（R6.5）。先写：通知内容、审计内容；发通知失败不回滚设置，页面提示。

## 阶段 7：页面

- [ ] 7.1 引导页三屏（`app.js`、`parts.js`、`app.css`），按 `prototypes/onboarding.html`。验证：devchat 走查截图写进 `verification/walkthrough.md`。
- [ ] 7.2 控制台七栏（`console.js`、`console.css`），按 `prototypes/console.html`；删除 `cfg.js`，原「已配置」的功能逐项对照搬过去（R7.1）。验证：对照表写进 `verification/walkthrough.md`，一项不少。
- [ ] 7.3 文案清理（R15.3）：去掉 `steps_*.go`、`larksetup/steps.go`、`dingtalksetup/steps.go` 的 `Adv` 里的规格编号；页面正文不出现禁用词。先写：一个扫描所有 `Step` 文本和 `web/*.js` 字符串的测试。

## 阶段 8：文档和验收

- [ ] 8.1 `README.md`、`docs/user-guide.md` 按新引导和控制台改写；`docs/EDR-allowlist.md` 按 4.6、5.2–5.4 增加的读取位置更新（R15.4）。
- [ ] 8.2 重截 `docs/images/`（`docs/development.md` 的做法）。
- [ ] 8.3 真机：本人在 Lark 上走一遍扫码、手机点「是我」、已有应用路径、控制台同意确认、放开一个权限并收到通知。结果写 `verification/real.md`，没做的写明没做。
- [ ] 8.4 交付前：`go test ./...` 后台跑，日志末尾 `END`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；`scripts/package.sh` 能打出开发包。
