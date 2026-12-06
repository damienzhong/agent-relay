# 任务 19（v4）验证记录：运行状态通知

2026-12-07，无人值守，分支 `v4/task18-ide-ops`（从 `spec/write-mode-v3` 的 `c626b8f` 开出），与任务 18 同一分支。全部为模拟测试：数据库、线路和工作区是合成数据，时钟是假的，依赖检查用假的探针，真实探针 `Prober` 对着 `t.TempDir()` 里的合成脚本（扮演 `kiro-cli`、`codex`、`xcode-select`、另一个 git）；没有运行真实的执行器，没有发 IM 消息。

## 结论

- 新建 `internal/ops`：心跳和「恢复在线」、每 10 分钟的依赖检查（按 `dependency_missing` 暂停受影响的线路、依赖恢复后自动恢复并启动排队的轮次、同一组缺失只提醒一次、恢复时提醒一次）、可选的每日状态。接单开关（R10.1）已由任务 2、11 实现，这里不动。
- 通知经调度器的 `Notifier` 发到通知私聊，意图是 `scheduler.Reply{Kind: ReplyNotice, Text}`（任务 18 的提交里加在 `notify.go`），文本在这里写好。
- 守护测试全部通过，4 个反证全部失败。`go test ./...` 全仓通过，`go test -race ./internal/ops/...` 通过。

## 改了什么

| 文件 | 内容 |
| --- | --- |
| `internal/ops/ops.go` | `Config`、`Ops`（`New`、`Run`、`Beat`、`Check`）、`Settings`（通知私聊、每日状态开关）、`Lines` 接口（`*scheduler.Scheduler` 满足）、`Duration`、`Key`、提醒和每日状态的文本、`ops_state` 的读写 |
| `internal/ops/deps.go` | `Probe` 接口和真实实现 `Prober`：执行器 CLI 的真实路径存在、是可执行的普通文件、`--version` 报的版本在 `kiro.VerifiedVersions` 或 `codexapp.VerifiedVersions` 里；git 按引导页的方式（`/usr/bin/git` 只看 `xcode-select -p` 给出的目录是否存在，从不运行 `/usr/bin/git`；别的 git 看文件） |
| `internal/ops/ops_test.go`、`deps_test.go` | 见「守护测试」 |

## 规格没写、本任务自己定的细节

1. **心跳。** `Run` 一开始就写一次心跳、做一次依赖检查，之后每分钟、每 10 分钟各一次（周期可配，测试用毫秒）。读上一次心跳和写这一次在同一个事务里，所以两次心跳不会都看到同一个缺口。`heartbeat_at` 为空（第一次启动）时不提醒；间隔严格大于 5 分钟才算中断。提醒文本按 R10.2：`恢复在线：中断了 <时长>，<k> 个轮次已自动重新入队`，时长写成「6 分钟」「2 小时 5 分钟」「3 天」（四舍五入到分钟）；`k` 是这次启动 `scheduler.Recover` 的 `Requeued`，只在启动后的第一次心跳用，运行中（电脑睡过）发现的缺口写 0。
2. **缺什么算缺。** 每条生效线路的执行器配置（`executor_profile` 的 `cli_path`、`home_dir`，同一份只查一次）：解析符号链接后不存在或是目录记「找不到了」，不可执行记「不能执行了」，`--version` 出错记「运行不了（读不出版本）」，版本不在列表里记「版本 x 不在已验证的版本里」。Kiro 的版本检查带这份配置的 `KIRO_HOME`，环境只有 `PATH`、`HOME`、`LANG`。有未移除的 git 工作区时才查 git。`gh` 不查。缺失项的名字是 `kiro`、`codex`、`git`，排序后用逗号连成 `ops_state.missing_key`（例如 `git,kiro`）；同一项从「找不到」变成「版本不对」不算组合变化。
3. **哪些线路受影响。** 执行器缺失时是用这个执行器的线路；git 缺失时是所有线路（线路不分工作区类型，任何一条线路都可能接到 git 工作区的任务）。只暂停 `active` 的线路（`PauseLine` 的条件更新）；已经因为别的原因暂停的线路（例如 `login_expired`）保持原因。
4. **什么时候恢复。** 每次检查都把「原因是 `dependency_missing`、需要的依赖现在都在」的线路交给 `Lines.ResumeLine`（调度器的 `ResumeLine` 会提升并启动排队的轮次），不只在组合变为空时。这样执行器自己在运行时报的 `dependency_missing`（`executor.DependencyMissing`）也会在依赖回来后的下一次检查自动恢复；别的原因的暂停仍要本人在引导页重新检查。
5. **提醒一次。** 组合和 `missing_key` 不同时才提醒：先用条件更新（`WHERE missing_key=<旧值>`）写新组合和 `missing_notified_at`，成功的那次才发。组合变为空时发「依赖已恢复，这些线路已恢复接单：…。」，列出这次恢复的线路。缺失提醒列出缺失项和原因、受影响的线路，最后一句固定为「程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。」没有通知私聊时什么都不记（线路照样暂停），等有了通知私聊的下一次检查再提醒。
6. **每日状态。** 开着时，本地时间 9 点以后的第一次依赖检查（包括后台启动时那一次）发一次。先用条件更新把 `ops_state.daily_sent_on` 写成当天日期（`YYYY-MM-DD`，按 `Location`），写成功才发，所以重启后、同一天的别的检查都不会重发；两步之间崩溃时那天的状态丢掉，不会发两次。内容：过去 24 小时新建的任务数、Kiro 任务在过去 24 小时结束的运行的 credits 合计、接单开关、每条生效线路的状态和暂停原因、依赖（都在，或缺失项和原因）。
7. **通知私聊。** 取 `Settings().NotifyBinding`（引导页的 `Service.Settings()` 在没选时给第一条配置完成的线路），经 `task.Store.Chat` 得到渠道和私聊 ID；绑定不存在或没有私聊 ID 时当作没有。
8. **时钟。** 心跳、缺口、每日状态的日期和 24 小时窗口都用注入的 `Now` 和 `Location`；只有 `Run` 的两个周期用真实的 ticker。

## 守护测试对应的测试函数

| 守护测试 | 测试函数 |
| --- | --- |
| 连续 3 次检查缺同一组依赖只提醒一次，线路为 `paused(dependency_missing)`；恢复后提醒一次并回到 `active` | `ops.TestMissingDependencyAlertsOnceAndRecovers`：kiro-cli 缺失时检查 3 次（每次隔 10 分钟），只有一条提醒（缺失项、受影响的线路、安全软件那句），Lark → Kiro 为 `paused(dependency_missing)`，钉钉 → Codex 仍为 `active`，`missing_key` 为 `kiro`；期间排了一个轮次；恢复后检查两次，只多一条「依赖已恢复，这些线路已恢复接单：Lark → Kiro。」，线路回到 `active`，排队的轮次被提升为 `accepted`，审计 `line_paused`、`line_resumed` 各一条 |
| 心跳停 6 分钟后恢复发一次「恢复在线」，停 4 分钟不发 | `ops.TestHeartbeatGap`：第一次心跳不提醒；每分钟一次的心跳之后停 4 分钟，不提醒；再停 6 分钟，发一条「恢复在线：中断了 6 分钟，0 个轮次已自动重新入队」，下一分钟不再发；停 2 小时 5 分钟后以 `Requeued: 3` 重启，发「恢复在线：中断了 2 小时 5 分钟，3 个轮次已自动重新入队」 |
| 重启后不重发当天的每日状态 | `ops.TestDailyStatusOncePerDay`：8:50 的检查不发；9:05 发一条（任务 1 个、Kiro credits 1.25：两天前的任务和它的 7 个 credits 不算，接单开着，两条线路的状态，依赖都在）；9:15 不发；9:35 用新的 `Ops` 模拟重启，不发；第二天 9:01 再发；关掉开关后不发 |

其他测试：`TestMissingCombinationChanges`（组合从 `kiro` 变成 `git,kiro` 再提醒一次，git 缺失列出所有线路；`login_expired` 的线路保持原因；git 工作区都移除后不再查 git）；`TestAlertWaitsForNotificationChat`（没有通知私聊时线路照样暂停、不记组合，有了以后提醒一次，发到 `chat-a`、种类 `notice`、不是回复）；`TestDuration`；`TestRun`（启动即心跳和检查，之后按周期，取消后返回 nil）；`Prober` 的 `TestProberExecutors`（经符号链接的合成 kiro-cli 和 codex：正常、换版本、读不出版本、去掉执行权限、被删除（隔离）、变成目录）、`TestProberKiroHome`（版本检查带配置的 `KIRO_HOME`）、`TestProberGit`（`xcode-select -p` 给出的目录存在、目录被删、`xcode-select` 报错、另一个 git 存在和被删）。

## 命令和结果

| 命令（代码在 `8f12426`；本记录的提交只加文档） | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -count=1 -v ./internal/ops/` | 10 个测试全部 PASS（1.4 秒） |
| `go test -count=1 -timeout 25m ./...` | 全仓通过（`ops` 3.4 秒）；第一次跑时旧路径 `internal/executor/codex` 的 `TestCancelReapsDetachedChildren` 在高负载下失败一次，重跑通过，见 `task-18-v4.md` |
| `go test -race -count=1 ./internal/idesessions/... ./internal/ops/... ./internal/scheduler/... ./cmd/...` | 通过（`ops` 3.2 秒） |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

## 关键反证

在工作区外的临时副本（`git archive HEAD` 解出）里逐项改坏一处，只跑对应的守护测试，全部失败；工作区里的代码没有这些改动。

| 改坏的地方 | 失败的测试和输出 |
| --- | --- |
| 1（关键）去掉「组合和 `missing_key` 相同就不提醒」 | `TestMissingDependencyAlertsOnceAndRecovers`：`3 notices`，同一条缺失提醒每 10 分钟发一次，正是 R10.3「同一组缺失只提醒一次」要挡的 |
| 2 不自动恢复 `dependency_missing` 的线路 | `TestMissingDependencyAlertsOnceAndRecovers`：第二条提醒只有「依赖已恢复。」，线路没有恢复 |
| 3 中断的门槛改成 3 分钟 | `TestHeartbeatGap`：`notices after 4 minutes: ["恢复在线：中断了 4 分钟，0 个轮次已自动重新入队"]` |
| 4 写 `daily_sent_on` 时不看是否已是今天 | `TestDailyStatusOncePerDay`：`2 notices`（9:15 又发了一次） |

## 接口说明

### 给后台组装（任务 14 的 `Build`）

```go
recovery, err := s.Recover(ctx)                 // 调度器启动时一次，在接收事件之前
o, err := ops.New(ops.Config{
	DB: d.DB, Store: taskStore,
	Lines:    s,                                 // *scheduler.Scheduler：ResumeLine 会启动被提升的排队轮次
	Notifier: cardRenderer,                      // 与调度器同一个 Notifier（任务 12）
	Settings: func() ops.Settings {
		st := setupSvc.Settings()
		return ops.Settings{NotifyBinding: st.NotifyBinding, DailyStatus: st.DailyStatus}
	},
	Probe:    ops.Prober{GitPath: gitPath, Path: st.LoginPath, Home: home}, // gitPath 与 scheduler.Config.Git 相同
	Requeued: recovery.Requeued,
	Logf:     logger.Printf,
})
comps := app.Components{..., Ops: o}           // app 启动时调 o.Run(ctx)，停止时取消
```

- 时钟和时区默认 `time.Now`、`time.Local`；测试或需要时注入 `Now`、`Location`。
- 引导页里开关「每日状态」只改设置，下一次检查（最多 10 分钟）生效；本人在引导页修好 `dependency_missing` 以外的暂停原因后，仍按任务 15 的做法 `ResumeLine`。

### 给任务 12：通知的样子

`scheduler.Reply{Chat: <通知私聊>, Kind: ReplyNotice, Text}`，`ReplyTo` 为空：作为一条新消息原样发出（照常筛查），不是回复。三种文本：

- `恢复在线：中断了 6 分钟，0 个轮次已自动重新入队`
- `依赖检查：kiro-cli 找不到了。` / `受影响的线路已暂停接单：Lark → Kiro。依赖恢复后会自动恢复。` / `程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。`（三行）；恢复时 `依赖已恢复，这些线路已恢复接单：Lark → Kiro。`
- 每日状态：`每日状态（过去 24 小时）`、`任务：1 个`、`Kiro credits：1.25`、`接单：开着`、`线路：` 加每条 `· 钉钉 → Codex：可以接单`、`依赖：都在`（逐行）。

## 对规格的影响

没有改 design、requirements、tasks.md（任务 19 没有勾选）。建议：

1. **design「依赖检查」**：写明 git 缺失时受影响的是所有线路（线路不分工作区类型）；版本不在已验证列表也算「缺」（R10.3），按 `dependency_missing` 暂停的只是当时还 `active` 的线路，已经因 `version_unverified` 等原因暂停的保持原因、仍要在引导页重新检查。
2. **同上，自动恢复**：写明每次检查都会恢复「原因是 `dependency_missing`、依赖已经都在」的线路，包括执行器运行时自己报 `dependency_missing` 暂停的；恢复时由调度器启动排队的轮次。
3. **同上，提醒**：没有通知私聊时不记录组合，等有了通知私聊再提醒；`missing_notified_at` 记提醒的时间。
4. **design「心跳」**：写明「恢复在线」里的轮次数是这次启动重新入队的轮次（`scheduler.Recovery.Requeued`），后台没停、只是电脑睡过时为 0；第一次启动（没有心跳）不提醒。
5. **design「每日状态」**：写明「第一次检查」是依赖检查（后台启动时也做一次）；任务数按创建时间、credits 按 Kiro 任务的运行结束时间，都是过去 24 小时；日期先写后发，最多丢一次、不会发两次。
6. **design「组件」和「卡片」**：`Ops` 的通知是调度器 `Notifier` 的 `ReplyNotice`，文本由 `Ops` 写（与任务 18 的 `ReplySessions` 一样）。
7. **tasks.md 任务 19** 写「依赖任务 11、12、14」，实际只用到任务 11 的调度器接口（`ResumeLine`、`Recover`）和任务 2 的 `PauseLine`；通知的投递要等任务 12，后台里跑起来要等组装（任务 14 的 `Build`）。

## 没完成的事项

- 后台还没有组装（`cmd/agentrelay serve` 仍跑空组件），`Ops` 没有在真实后台里跑过；通知的投递要等任务 12 的渲染。
- 没有实测电脑睡眠和真实的安全软件隔离（任务 20、21：在装有 EDR 的机器上看隔离后 10 分钟内的提醒）。
- 任务 11 记录里「每天的副本清理可由任务 14 或 19 排进调度」这一项没有做：它要先在 `internal/task` 里加「清理中」状态（任务 5 的说明），不在本任务的条目里；做的时候顺带调任务 18 的 `CopyCleaned`。

## 提交

| 提交 | 内容 |
| --- | --- |
| `73c87bd` | `internal/ops`：心跳和恢复在线、依赖检查、暂停和自动恢复、每日状态，及其测试 |
| `e07567e` | （任务 18 的提交）调度器 `notify.go` 里的 `ReplyNotice` |
| 本记录所在的提交 | 验证记录 |

仓库没有远端，没有推送；按要求没有合并。临时文件（测试日志、生成的 Codex 协议类型、反证用的源码副本）在 `/tmp/ar-t18`，结束前删除。
