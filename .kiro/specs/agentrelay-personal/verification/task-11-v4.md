# 任务 11（v4）验证记录：调度、路由、确认和审计

2026-12-07，无人值守，分支 `v4/task11-scheduler`（从 `spec/write-mode-v3` 的 `cbae957` 开出）。全部为模拟测试：渠道和执行器都是夹具，git 仓库、bare 远端和普通文件夹建在 `t.TempDir()`，没有运行真实的 Kiro、Codex、Lark、钉钉。

## 结论

- 新建 `internal/router`（事件解析）和 `internal/scheduler`（调度、判定、确认、停止、计时、放回、重启恢复、Notifier 意图），扩展 `internal/im`（统一入站事件、本人私聊核对和丢弃计数、出站接口），在 `internal/task` 加了只读查询、卡片登记和三个新转换；删除 `internal/core`，四种组合的测试改写为 `scheduler.TestFourCombinations`。
- `go test -race ./...` 全仓通过；四种组合各跑一遍完整流程通过；6 个反证全部失败（见「关键反证」）。
- tasks.md 写的 `internal/approval`、`internal/audit` 没有单独建包：确认请求的状态转换在 `internal/task`（任务 2），判定和审计写入在 `internal/scheduler/judge.go`（见「对规格的影响」1）。

## 改了什么

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `internal/task` | `lookup.go`、`lookup_run.go`、`lookup_line.go` | 只读查询：私聊状态、任务（按 ID、按本私聊编号、按编号跨私聊）、停止目标、在忙的任务、工作区、运行（启动时一次读全）、确认请求、到期的确认请求、等选择的放回、轮次摘要（本轮被拒的动作、代为执行记录）、线路、`/status`、重启时的配置有效性（`Configs.Valid`） |
| | `runtime.go` | `ClaimEvent`（不改状态的回复也去重）、`SetCopy`、`SetSession`、`FailPending`（没起进程的运行结束轮次并提升下一条）、`RetryFresh`（续接失败时同一轮换新会话） |
| | `card.go` | `RegisterCard`（登记卡片并在同一事务里挂到轮次、确认请求、放回记录上，已有就返回原卡）、`SetCardPlatformID`（任务 12 调）、`CardByPlatformID`（引用回复定位） |
| | `stop.go` | `StopResult` 加 `QueuedRounds`（被取消的排队轮次，用来更新各自的卡片）和 `Next`（超时立即结束时提升的下一条；原来被丢弃） |
| `internal/im` | `im.go`、`imtest/imtest.go` | `Event`（种类、渠道、应用、租户或组织、发送人、私聊、会话类型、消息 ID、文本、附件引用、被引用的平台消息 ID、按钮回调、菜单 `event_key`、去重键、`BindingID`）；`Binding`、`Check`、`Gate`（核对规则和丢弃计数）；`Card`、`Button`、`Outbound`（发文本、发卡片、更新卡片）、`Adapter`、`Registry`；假渠道改为新接口 |
| `internal/router` | `router.go` | `Parse(Event, *Quote) Action`：design「入站路由」整张表 |
| `internal/scheduler` | `scheduler.go` | `Config`、`New`、`Close`、`Run`、`Tick`、`Daily`、`ResumeLine`；依赖接口 `PushProxy`、`PutBack`、`Sessions`、`Attachments` |
| | `handle.go`、`stop.go`、`putback.go` | `Handle`：消息、接着做和排队、`/new`、`/ws`、`/status`、`/pause`、`/resume`、帮助、用法、确认（按钮、引用、`#n`）、停止（三种目标）、放回、先不放、撤回、冲突选择、`/list` `/use` 和 IDE 推送回复转给 `Sessions` |
| | `run.go`、`copies.go`、`cards.go` | 运行：副本准备和重建、`Policy`、prompt（确认后继续、重放、未送达的消息、附件）、执行器回调（领取、步骤、输出计时、判定）、轮次结束（git 并入对象、自动提交、统计；plain 改动清单和放回状态）、线路暂停、完成提醒；`RepoGitDir`、`CodexGitDir`、`CheckCodexDir` 给执行器用 |
| | `judge.go` | 判定（直接做、不做、先问你的四种情况、代为推送、Codex 阻塞和计时暂停）、决定后的处理、Kiro 继续运行的 prompt、`action_judged` 审计、`Unjudged`（Codex `executor_auto`） |
| | `recover.go` | 重启恢复：核对 PID 加启动时间后结束残留进程组、`task.Recover`、放回中途恢复、卡片、启动运行 |
| | `notify.go` | `Notifier` 和七种意图（见「接口说明」） |
| `internal/core` | — | 删除 |

## 规格没写、本任务自己定的细节

1. **路由的写法。** `/` 指令不分大小写（`/New`）；指令词比较前去掉空白、ASCII 转小写、去掉结尾的「。.！!」；「都用 AI 改的」（按钮文字）和「都用 AI 的」都认，「都恢复」「都保留现在的」与它们同义；`#n` 写在指令词前后都认（`同意 #12`、`#12 放回`、`＃12撤回`）；`#n` 紧跟 ASCII（`#12abc`）、句中的 `#n`（`修一下 #12`）是普通文本；单独的 `#12` 回复用法。带附件的消息里指令词按普通消息处理，`/` 指令照常（`/new` 加图片就是带附件的新任务）。
2. **引用卡片的扩展。** 引用任务卡片回复「同意」「不同意」按这个任务当前唯一的待确认请求处理（任务卡片也显示「等你确认」）；引用确认卡片或冲突卡片回复其他内容，接着那个任务做；钉钉拿不到引用时，冲突选择也可以写「#n 都用 AI 的」（定位这个任务等选择的放回记录）。引用的卡片不属于本私聊（绑定、渠道或私聊 ID 不同）时当作没有引用。
3. **`/ws` 的编号就是工作区 ID**（列表里显示的编号，删除别的工作区后不变）；名字不分大小写、完全相等才算，多个或没有时回复列表请用编号。
4. **去重。** 会改状态的输入都在 `internal/task` 的转换里写去重键；不改状态的回复（帮助、用法、`/status`、`/ws` 列表、找不到 `#n`、没有可停的任务）先 `ClaimEvent`，重投不再回复。`/pause`、`/resume` 先 `ClaimEvent` 再 `SetIntake`（不带键），不在同一事务：两步之间崩溃时这条指令丢掉，本人没收到回复会再发。
5. **卡片登记。** 调度器在发意图前登记 `card` 行（每轮一张任务卡片、每个确认请求一张、每个等选择的放回一张冲突卡片、每条完成提醒一张），意图里带 `CardID`；任务 12 投递后写 `platform_id`。确认卡片在确认请求的事务之后单独登记（见「对规格的影响」2）。
6. **确认卡片和审计的摘要**为「规则标题（脱敏目标）」，例如「新增依赖（npm install）」，同时用作 `approval_requested` 的目标和 Kiro 继续时的「<动作>」。代为推送实际要推的远端、分支和 PR 目标只放在 `ApprovalCard.Push`，不进审计。
7. **`action_judged` 的取值。** 决定：`auto_allowed`（直接做）、`denied`（不做）、`round_approved`（本轮已同意）、`blocked`（Kiro 已有待确认请求时被拦下）；来源：`policy`、`round_grant`、`executor_auto`（Codex 补记，决定列写级别）。建了确认请求的「先问你」只写 `approval_requested`，结果在 `approval_decided`。审计写失败只记日志，不改变判定。
8. **Codex 的不同意和超时**回 `decline` 并带一句给模型的话（与 Kiro 的 `DeclinedPrompt` 相同：「主人没有同意：…跳过这一步…」），执行器用 `turn/steer` 送达；停止和重启使确认请求失效时回 `cancel`。Codex 遇到已有待确认请求时等那个决定后重新判定（codexapp 本身已按到达顺序串行，这里是兜底）。
9. **计时。** 执行器每行输出调 `RecordOutput`，同一运行每秒最多写一次。Codex 判定挂起期间（第一个挂起时进入、最后一个离开时退出）调 `EnterApprovalWait`、`LeaveApprovalWait`。`Run` 每 15 秒一次 `Tick`：到期的确认请求按超时处理、超时的轮次走停止路径、没人启动的 `pending` 运行补启动。
10. **副本。** 首轮建副本，之后 `Restore`（git 从分支重建，plain 从工作区当前状态重建并在卡片注明）。每个任务建 `inbox/<编号>/`（0700）。plain 的 `Create` 报 `ErrExists`（上次建好、没来得及记录就重启）时改用 `Restore`。工作区写过 IDE 完成推送钩子时，plain 副本跳过 `.kiro/hooks/agentrelay-ide-done.json`。执行器的模型和 effort 按任务的执行器和配置版本取 `executor_profile`。
11. **轮次结束。** 每次运行结束先 `MergeObjects`（校验失败记 `failed/objects_corrupt`）；git 轮次正常结束时在任务锁内确认没有停止或超时请求，再 `AutoCommit`、再并入一次，然后才 `FinishRun`，所以下一条排队的轮次不会和自动提交同时动同一个 worktree；自动提交失败时轮次照常记做完，卡片注明 `commit_failed`。plain 轮次结束（任何终态）取 `plaincopy.Diff` 并 `SetPutBackOffer`。
12. **需要你回到电脑前**：先 `PauseLine` 再 `FinishRun`，使排队的轮次留在队里（这是实现中发现并修掉的问题，见「关键反证」1）。
13. **完成提醒**：轮次从开始到结束的墙钟时间超过 1 分钟时发；本人停止的轮次不发。
14. **续接失败**：只认 `codexapp.CodeResume`（Kiro 没有对应的错误码，见「对规格的影响」5），对任何带会话的运行生效（不只重放）：运行记 `failed/resume_failed`，同一轮插入新运行、清掉会话，卡片注明 `resume_lost`。
15. **只在内存里的东西**：卡片上的最近 4 步、等你确认的摘要、卡片注记、Codex 没收到的消息（下一轮 prompt 开头加上）、Kiro 推送的计划（确认后继续时由 PushProxy 执行）。重启时丢掉；重启使确认请求失效，所以推送计划不会跨重启。
16. **重启恢复**：`Recover` 对还是 `running` 的运行，PID 的启动时间与记录一致时向进程组发 SIGTERM、5 秒后 SIGKILL；PID 已被别的进程复用时不动。已脱离进程组的子孙进程在重启后无从得知，没有处理。
17. **停止也取消还没领取的运行**：停止前记下这个任务正在执行的运行（包括还在准备副本、Kiro 继续运行还在代为推送的），停止生效后一并取消；运行在启动执行器前发现已取消就不再启动。超时只取消它自己那一轮的运行，因为排队的下一轮会接着开始。
18. **`Close` 等于崩溃**：取消所有运行、等执行器回收进程，但不记录结果，下次 `Recover` 记为中断并重放一次。`agentrelay stop` 要不要先按 R5.7 停掉任务由任务 14 决定。
19. **按钮回调的核对**：`im.Check` 要求回调来自绑定的私聊 ID，会话类型为空也接受（Lark 回调只给 `open_chat_id`），是群聊时丢弃；消息必须是单聊。
20. **放回按钮和回复**：只有按钮带轮次（只认最新一轮的卡片）；长按回复「放回」不带轮次，任务的任何卡片都可以；撤回带引用卡片的轮次（判断「之后又放回过」）。
21. **附件**：入站的附件引用以 JSON 存在 `round.attachments`；轮次第一次运行启动前交给 `Attachments.Receive` 下载到收件目录，返回的路径加进 prompt（「主人发来了文件：<路径>（只读）」）。只有附件的消息 prompt 为「主人发来了附件，请查看并说明内容」。因为下载在启动前、任务编号已有，不需要新任务的临时目录。
22. **`.codex/` 检查**（`CheckCodexDir`，给 codexapp）：git 用 `worktree.Stats` 相对 `base_commit` 的改动清单，plain 用 `plaincopy.Diff`，有 `.codex` 开头（不分大小写）的条目就报错。

## 守护测试对应的测试函数

| 守护测试 | 测试函数 |
| --- | --- |
| 指令词单独出现不建任务、也不接着当前任务，每条都回复用法 | `scheduler.TestLoneCommandWordsNeitherCreateNorContinue`（9 个指令词和单独的 `#n` 逐个发送，任务数和轮次数不变，各回 `ReplyUsage`，重投不再回复，单独「停止」回 `ReplyNothingToStop`）；`router.TestParseTable` |
| 线路暂停只挡新任务和接着做，停止、确认、放回、撤回照常，排队的轮次恢复后执行 | `scheduler.TestLinePauseOnlyBlocksNewWork`；`scheduler.TestNeedsOwnerPausesLine`（需要回到电脑前时线路暂停，排队轮次留在队里，恢复后执行） |
| 没验证过的工作区类型不接单 | `scheduler.TestUnverifiedKindTakesNoTask` |
| 停止目标解析（当前任务、最近发起、引用卡片、`#n`），其他私聊的停止被拒 | `scheduler.TestStopTargets`（另含 Lark 停止按钮；别的私聊的 `#n`、按钮、引用卡片都不生效，对方任务仍在跑） |
| 停止后排队的消息不会马上跑起来 | `scheduler.TestStopCancelsQueuedAndStartsNothing` |
| 含随机标记的消息、命令和附件文件名跑完整流程，`audit_event` 全表不含标记 | `scheduler.TestAuditHasNoMarker`（直接做、先问你并同意、不做、本轮已同意的代为推送、不同意、`/ws`、停止、放回和撤回；检查覆盖 10 种事件类型） |
| 暂停接单时正在运行的轮次照常完成 | `scheduler.TestIntakePausedRunningRoundFinishes`（排队轮次也照常完成；暂停时被拒的消息恢复后重投仍不建任务，`inbound_event.result` 为 `refused`） |
| 10 个新任务同时运行 | `scheduler.TestTenNewTasksRunConcurrently` |
| 本轮放行接到两种执行器（Kiro 继续运行里 guard 返回 0，Codex 直接 accept） | `scheduler.TestRoundGrantBothExecutors/kiro`、`/codex`（同一轮只有一个确认请求；「不做」仍被拒；下一轮重新确认；不同意后同一轮下一个先问你仍建确认请求，超时按不同意） |
| 代为推送接到 pushproxy（本地 bare 远端，同意后远端只多出 `ar/<编号>/*`） | `scheduler.TestProxyPushOnlyTaskBranch/kiro`、`/codex`（推到 `main` 直接拒、不发确认卡片；`main`、`other` 不变） |
| R6.3：群聊、其他账号、其他应用或组织、未绑定会话、他人点击确认按钮 | `im.TestCheckOnlyOwnersPrivateChat`、`im.TestGateCountsDropsAndSetsBinding` |

本任务另加的测试：`scheduler.TestStopCancelsAContinuationStillPushing`（Kiro 同意推送后，继续运行在启动前代为推送；这时停止会取消推送，继续运行不再启动）、`TestTimeLimitsEndRoundByStopPath`（30 分钟无输出、有输出跑到 6 小时 2 分都记 `timed_out`，排队轮次随后执行）、`TestResumeFailureStartsFreshSession`、`TestRemovedWorkspaceRefusals`、`TestReapLeftoverChecksStartTime`（真实的 `/bin/sleep` 子进程：启动时间不符不动，相符时结束）、`TestDailyPurgesOldAudit`、`TestUnjudgedAuditsExecutorAuto`、`TestCheckCodexDir`；`task.TestFailPendingEndsRoundAndPromotes`、`TestRetryFreshKeepsRoundWithOneLiveRun`、`TestRegisterCardLinksOnceAndResolvesQuotes`、`TestStopTargetCurrentThenLatest`、`TestClaimEventOnce`。

## 四种组合的流程测试清单

`scheduler.TestFourCombinations/{lark-kiro, lark-codex, dingtalk-kiro, dingtalk-codex}`。Lark 式：确认、停止、放回用按钮回调，接着做用带 `parent_id` 的引用回复；钉钉式：没有按钮，确认和停止用长按回复，另一半步骤用「同意 #n」「不同意 #n」「#n 内容」文本回退。Kiro 式：先问你时运行结束（`paused_for_approval`），决定后新开继续运行；Codex 式：判定阻塞到决定。每个组合依次：

| 步骤 | 函数 | 断言 |
| --- | --- | --- |
| 新任务 | `flowNewTask` | 编号 1、分支 `ar/1/fix-login-page`、工作区 1；任务卡片回复在本人消息下，最后为做完了并带分支 |
| 接着做和排队 | `flowFollowUpsQueue` | 同一会话、同一副本；运行中再来两条进 `queued`，各发「排队中」卡片，不回复；依次执行 |
| `/new`、`/ws` | `flowNewAndWorkspace` | `/new` 后开 #2；`/ws` 列表和当前工作区；`/ws 2` 后在普通文件夹开 #3，做完的卡片带新建文件和放回按钮 |
| 先问你、同意后本轮放行 | `flowApproveAndGrant` | 确认卡片字段；同意后（Kiro 继续运行 prompt 为 `ApprovedPrompt`）本轮另一个先问你直接 accept；一轮一个确认请求；决定来源为按钮或回复 |
| 不同意 | `flowDecline` | Kiro `DeclinedPrompt`；Codex `decline` 带同一句话；卡片 `Skipped` 列出没做的一步 |
| 超时 | `flowTimeout` | 29 分钟不失效、31 分钟按不同意失效（`expired/timeout`），确认卡片更新；等待不计入无输出；超过 1 分钟发完成提醒 |
| 停止 | `flowStop` | Lark 按钮、钉钉引用卡片回复「停止」；回复写分支；卡片「没做完/cancelled」 |
| 重启重放 | `flowRestartReplay` | 等确认时重启：确认请求 `expired/restart`；轮次重新入队并发卡片；重放 prompt 以 `ReplayNote` 开头、用原会话；Codex 的残留进程经核对；旧卡片再点无效（钉钉回 `ReplyAlreadyDecided`），重放里重新申请并同意后做完 |
| 代为推送 | `flowProxyPush` | 同意后远端只多出 `refs/heads/ar/2/…`；卡片的 `Proxies` 记成功 |

最后断言：另一种执行器一次也没运行；所有卡片和回复都发到来源私聊。

## 命令和结果

| 命令（在 `9c9ef6f` 上） | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -count=1 ./...` | 全部通过，`internal/scheduler` 22.6 秒（`internal/secret` 的钥匙串测试按开关跳过，未改它） |
| `go test -race -count=1 -timeout 20m ./...` | 全部通过；`internal/scheduler` 29.8 秒，`codexapp` 154.7 秒，`kiro` 113.6 秒 |
| `go test -race -count=1 ./internal/scheduler/... ./internal/router/... ./internal/im/... ./internal/task/...` | 通过（另在 `bf57c96` 上用 `-count=3` 连跑 3 次，无失败） |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

旧的钉钉 → Codex 链路（`cmd/agentrelay` 旧子命令、`internal/relay`、`internal/executor/codex`、`internal/snapshot`）没有改动，上面的全仓测试里照常通过。机器上同时有别的 agent 在跑测试（负载 6–7），没有出现超时。

## 关键反证

在工作区外的临时副本（`git archive HEAD` 解出，用完删除）里逐项改坏一处，跑对应的测试，全部失败；工作区里的代码没有这些改动。

| 改坏的地方 | 失败的测试和输出 |
| --- | --- |
| 1（关键）需要回到电脑前时先 `FinishRun` 再暂停线路（修正前的顺序） | `TestNeedsOwnerPausesLine`：`the queued round on the paused line is done`。`FinishRun` 在同一事务里提升了排队轮次，线路刚暂停它就在坏掉的执行器上跑起来，违反 R4.3「暂停期间排队的轮次保持排队」。这是写测试时发现的真问题，已按「先暂停再结束」修正 |
| 2 单独的指令词落到普通消息 | `TestLoneCommandWordsNeitherCreateNorContinue`：`no reply`（变成了接着做）；`TestParseTable`：「同意」等 9 个词得到 `Kind:message` |
| 3 引用卡片不核对所属私聊 | `TestStopTargets`：引用别的私聊的卡片回复「停止」时回 `not_found` 而不是 `nothing_to_stop`。这时对方任务仍在跑，因为 `task.Stop` 也按绑定拒绝，这是第二道保护 |
| 4 审计目标带上命令原文 | `TestAuditHasNoMarker`：`action_judged`、`approval_requested` 的目标里出现标记 |
| 5 本轮放行和同意后的推送不交给 PushProxy | `TestProxyPushOnlyTaskBranch`：Codex 得到 `accept`（AI 自己的推送会执行），Kiro 的继续 prompt 没有推送结果；远端没有任务分支，没有 `proxy_action` |
| 6 Codex 判定挂起时不暂停计时 | `TestFourCombinations/lark-codex`：等待「判定挂起、轮次计时停止」超时 |

## 接口说明

### Notifier 的意图清单和字段（任务 12）

`scheduler.Notifier` 只有一个方法 `Notify(ctx, Intent)`，必须很快返回、不回调调度器（Kiro 钩子的判定只有 4.5 秒）。意图是下面 7 种结构体之一，按类型分支处理。卡片 ID 是调度器登记的 `card.id`，同一张卡片的所有意图带同一个 `CardID`；投递成功后调 `task.Store.SetCardPlatformID(cardID, <Lark message_id 或钉钉 cardBizId>)`，引用回复才能定位。`im.CardMessage.Key` 用卡片 ID 推出，钉钉当 `cardBizId`、Lark 当发送的幂等键。

| 意图 | 何时 | 字段 |
| --- | --- | --- |
| `TaskCard` | 轮次接单（正在做或排队中，`ReplyTo` 为本人消息）、每个步骤、等你确认、决定后、轮次结束、重启后重新入队 | `Chat`、`CardID`、`ReplyTo`（只在第一次）、`TaskID`、`Number`、`RoundID`、`Executor`、`Kind`（git/plain）、`State`（`queued`、`running`、`done`、`not_done`、`needs_owner`）、`FollowUp`（「接着 #n 做 · 同一份副本」）；正在做：`Steps`（最近 4 步，第一行「在副本里做」由渲染加）、`Waiting`（等你确认的摘要）、`Stop`（Lark 停止按钮，值为 `task_id` + `stop`）；做完了：`Reply`（完整回复，渲染负责分页和筛查）、`Files`（`Path`、`Change`：added/modified/deleted）、`Git`（分支、本地提交数、增删行数、合并命令）、`Test`、`Proxies`（`kind`、`remote`、`branch`、`state`、`result` 为 PR 或网页链接或错误码）、`Skipped`（本轮被拒或超时的先问你）、`PutBack`（`offered` 时带「放回我的文件夹」「先不放」，按钮值为 `task_id`、`round_id`、`put_back`/`not_now`）；没做完和需要你回到电脑前：`Reason`（`task.Reason*` 或线路暂停原因码）、`ErrorCode`（执行器或调度器的错误码，`kiro.Reason(code)` 有可读原因）、`Kept`；`Notes`（`resume_lost`、`copy_rebuilt`、`copy_not_cloned`、`commit_failed`、`push_unknown`、`requeued`、`reply_again`）、`Elapsed`（本轮墙钟用时）、`Credits` |
| `TaskPutBack` | 放回或撤回结束、先不放 | `Chat`、`CardID`（任务最新一轮的卡片）、`TaskID`、`Number`、`Undo`、`State`（`done`、`failed`、`rolled_back`、`waiting_choice`，先不放为 `not_now`）、`TaskState`、`At`、`Written`、`Kept`、`Held` |
| `Superseded` | 同一任务的新一轮开始 | `CardID`：较早那张卡片的放回按钮改为「到最新的卡片上放回」 |
| `ApprovalCard` | 确认请求创建（另发新消息）、决定、超时、停止或重启失效、对已决定的请求再操作（返回当前状态） | `Chat`、`CardID`、`ApprovalID`、`TaskID`、`Number`、`State`（`pending`、`approved`、`declined`、`expired`）、`Source`（`button`、`reply`、`timeout`、`stop`、`restart`）、`DecidedAt`、`Summary`、`RuleID`（标题用 `policy.RuleTitle`）、`Push`（代为推送实际要做的：远端、任务分支、是否开 PR、PR 目标）、`ExpiresAt`；按钮值为 `approval_id` + `approve`/`decline`；卡片要写「同意后，这一轮里其他需要确认的动作也会直接做」 |
| `ConflictCard` | 放回或撤回遇到电脑上改过的文件（另发新消息）；选择后 | `CardID`、`PutBackID`、`TaskID`、`Number`、`Undo`（按钮为「都恢复」「都保留现在的」）、`Conflicts`（`Path`、`Change`、`Exists`、`ModTime`）、`Choice`（选后为 `ai`/`mine`）；按钮值为 `put_back_id` + `ai`/`mine` |
| `Reminder` | 轮次墙钟超过 1 分钟后结束（本人停止的除外） | `CardID`（已登记为 `reminder`，长按回复等同引用任务卡片）、`TaskID`、`Number`、`RoundID`、`Done`、`Conclusion`（回复第一行）、`Reason`、`ErrorCode` |
| `Reply` | 文本回复 | `Chat`、`ReplyTo`、`Kind`，各 `Kind` 用到的字段写在 `notify.go` 的常量注释里：`help`、`usage`（`Word`）、`new_next`、`workspaces`、`workspace_switched`、`workspace_unknown`、`status`（`Status`）、`intake_paused`（「已暂停接单，发 /resume 恢复」）、`paused`/`resumed`（`Changed`）、`line_paused`（`Reason`）、`kind_unverified`（`Workspace`、`Executor`）、`workspace_removed`、`no_workspace`、`not_found`、`stopped`（`Number`、`WorkspaceKind`、`Branch`、`CancelledQueued`、`Running`）、`nothing_to_stop`、`no_approval`、`already_decided`、`merge`（`Branch`、`MergeCommand`）、`put_back_refused`/`undo_refused`（`Reason` 为 `Refuse*`）、`put_back_done`/`undo_done`/`put_back_failed`（`PutBack` 为 `putback.Outcome`）、`not_now`、`choice_stale`、`no_choice`、`sessions`（`Text` 由任务 18 给出）、`unavailable` |

页面续发（续页）由任务 12 自己用 `RegisterCard(Kind: task.CardPage, TaskID)` 登记。测试里的假实现见 `internal/scheduler/helpers_test.go` 的 `recorder`。

### scheduler 的入口和依赖注入（任务 14）

```go
s, err := scheduler.New(scheduler.Config{
	Store:     taskStore,                 // task.New(db, clock)，与 putback、pushproxy 共用
	Executors: registry,                  // 注册 "kiro"、"codex"
	Notifier:  cardRenderer,              // 任务 12
	PushProxy: &pushproxy.Proxy{Store: taskStore},
	PutBack:   putbackService,            // putback.New(taskStore, putback.Config{Copies: <app>/copies, PutBacks: <app>/putbacks})
	Sessions:  ideSessions,               // 任务 18，可为 nil
	Attachments: attachments,             // 任务 13，可为 nil
	AppData:   appData,                   // 真实路径；worktrees/、copies/、objects/、inbox/、putbacks/、cache/、gitconfig 都在这里
	AppBundle: appBundle, Home: home, User: user, TmpDir: tmpReal, Lang: lang,
	Git:       gitPath,                   // 引导页检测到的 git
})
recovery, err := s.Recover(ctx)           // 启动时一次，在接收事件之前；recovery.Requeued 用于「恢复在线」
go s.Run(ctx)                             // 每 15 秒 Tick，每天 Daily（审计 90 天、放回备份）
adapter.Receive(ctx, func(ev im.Event) { go s.Handle(ctx, ev) })
defer s.Close()                           // 不记录结果，下次 Recover 重放
```

- 执行器的回调：`kiro.Executor.RepoGitDir = s.RepoGitDir`；`codexapp.Executor.GitDir = s.CodexGitDir`、`CheckCodexDir = s.CheckCodexDir`、`Unjudged = s.Unjudged`。Kiro 的判定函数不用另外接：`kiro.Executor.Run` 把调度器传入的 `Callbacks.Judge` 登记到 `guard.sock`。
- 引导页或依赖检查恢复线路：`s.ResumeLine(ctx, profileID)`（会启动被提升的排队轮次）；暂停线路直接用 `taskStore.PauseLine`；引导页的接单开关用 `taskStore.SetIntake(Source: task.IntakeFromSetup)`。
- `Handle` 里放回会同步写文件（`putback.Service.Run`），适配器的接收回调应另起 goroutine 调它。
- 每天的副本清理（`worktree.Cleanup`、`plaincopy.Cleanup`）本任务没有排进 `Daily`，见「没完成的事项」。

### `/list`、`/use` 和 IDE 推送回复的接口（任务 18）

路由把 `/list`、Lark 菜单 `list`、`/use <编号>`（也认 `/use #编号`，编号不是正整数时回 `usage /use`）和「引用 IDE 完成推送的消息回复其他内容」交给 `scheduler.Sessions`：

```go
type Sessions interface {
	List(ctx context.Context, chat Chat) (string, error)                     // 回复文本 → ReplySessions
	Use(ctx context.Context, chat Chat, n int, dedupKey string) (string, error) // 用 dedupKey 调 task.Store.ImportSession；接单开关和线路在那里检查
	FromNotice(ctx context.Context, chat Chat, session, dedupKey string) (taskID int64, reply string, err error)
}
```

- `List` 的事件已由调度器 `ClaimEvent`；`Use`、`FromNotice` 自己用传入的键去重（`ImportSession` 写 `inbound_event`）。`ImportSession` 返回 `ErrIntakePaused`、`ErrLinePaused`、`ErrKindUnverified` 时，回复文本应与 `ReplyIntakePaused` 等相同（R10.1）。
- `FromNotice` 返回新任务后，调度器把回复内容作为它的第一轮提交（`MessageInput.TaskID`，用事件的去重键；传给 `FromNotice` 的键是 `<事件键>#import`）。IDE 推送消息要登记为 `card(kind='ide_notice', ide_session_id=...)` 并写 `platform_id`，路由才认得出。
- 没有配置 `Sessions` 时这三种输入回 `ReplyUnavailable`（`Word` 为 `/list`、`/use`、`ide`）。

### 附件在哪里接入（任务 13）

- 入站：适配器把图片、文件的引用放进 `im.Event.Attachments`（`Kind`、`Name`、`ResourceKey`、`Size`），不下载。调度器把它们以 JSON 存进 `round.attachments`，在这一轮第一次运行启动前调 `Config.Attachments.Receive(ctx, AttachmentJob{Chat, TaskID, Number, RoundID, Refs, Inbox: <app>/inbox/<编号>})`，把返回的绝对路径逐行加到 prompt 末尾：「主人发来了文件：<路径>（只读）」。下载、安全文件名、大小上限、`attachment` 记录和审计 `file_received` 都在任务 13 的实现里。收件目录在副本准备时已建好（0700）。
- 出站：AI 回复里的 `【图片】/…`、`【文件】/…` 行原样在 `TaskCard.Reply` 里，由任务 12、13 取出、核对并发送（`file_sent` 审计）。

### 入站事件和出站接口（任务 16、17）

- 适配器从平台事件本身填 `im.Event` 的身份字段，用 `im.DedupKey(渠道, 应用, 消息或回调 ID)` 作去重键，`Gate.Admit(binding, &ev)` 通过后（`BindingID` 已设）交给 `Handle`，没通过的直接丢掉；`Gate.Dropped()` 给 doctor。核对规则在 `im.Check`，测试见 `im.TestCheckOnlyOwnersPrivateChat`。
- 按钮回调值放进 `im.Callback{Object, ID, Round, Option}`（常量 `CallbackApproval`、`CallbackTask`、`CallbackPutBack`、`CallbackVerify`，`Option*`），引用回复的被引用消息 ID 放进 `QuotedID`，菜单放进 `MenuKey`。验通按钮（`Object: verify`）调度器不处理，由验通流程在适配器里自己接。
- 出站：`im.Outbound` 的 `SendText`、`SendCard`、`UpdateCard`，卡片内容是平台无关的 `im.Card`（标题、状态、Markdown 正文、页脚、按钮），由任务 12 生成，各适配器转成自己的载荷；重试和限频不在适配器里。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`（任务 11 没有勾选）。建议合并时按下面改：

1. **tasks.md 任务 11** 写「新建 `internal/router`、`internal/approval`、`internal/audit`」。确认请求的条件更新已在 `internal/task`（任务 2），判定、决定后的处理和 `action_judged` 写入都依赖调度器的运行状态，放在 `internal/scheduler/judge.go`；没有单独的 `approval`、`audit` 包。design 组件表的 `Approval`、「审计」两行可注明由 `internal/task` 加 `internal/scheduler` 实现。
2. **design「状态」确认请求**写「事务内插入确认请求……登记确认卡片待发送」。实现里确认卡片在确认请求的事务之后单独登记（`RegisterCard`），两步之间崩溃时确认请求没有卡片，重启后它照样失效（`expired(restart)`），没有别的影响。要严格同一事务，需要把渠道和私聊传进 `RequestApproval`。
3. **design「审计」目标只写脱敏描述**，但现有两处会把用户的文字带进审计，测试只能把它们当作已知边界：（a）`proxy_executed` 的目标是「<种类> <远端名> <分支>」，分支的简述取自第一条消息的前 3 个 ASCII 单词（小写），`TestAuditHasNoMarker` 证实标记的小写形式出现在这里；（b）`Policy` 对不在已知清单里的程序把程序名当目标，`./MkZQ7.sh` 的目标是 `mkzq7.sh`，脚本文件名会进 `action_judged` 和确认卡片。建议：（a）`proxy_executed` 的目标写成 `ar/<编号>/…` 或只写种类和远端；（b）任务 3 的 `cmdTarget` 对清单以外的程序写「程序」之类的固定词，或只保留常见程序名。测试里的命令没有用标记作程序名。
4. **design「当前任务和当前工作区」**：当前工作区被移除后「下一条消息的回复里说明」没有实现，`chat_state` 没有记这个标记的列（任务 2 已提出），需要任务 15 移除工作区时一起加。
5. **design「重启恢复」续接失败**：Codex 有 `resume_failed`；Kiro 执行器没有区分「会话续接失败」的错误码（`--resume-id` 失败时落在 `kiro_error` 或 `no_result`），所以 Kiro 重放续接失败时这一轮记为没做完，不会换新会话。建议任务 9 实测并映射成 `resume_failed`。
6. **design「入站路由」表**建议补上：「#n 都用 AI 的」等冲突选择的文本回退（钉钉拿不到引用时没有别的办法）；引用确认卡片或冲突卡片回复其他内容按接着那个任务处理；引用任务卡片回复「同意」「不同意」按这个任务当前的待确认请求处理；单独的 `#n` 回复用法；指令词比较时忽略空白和结尾的句号、感叹号，`/` 指令不分大小写。
7. **design「卡片」文本回复**：回复的措辞由任务 12 按 `Reply.Kind` 渲染，调度器只给结构化字段（见「接口说明」）。
8. **design「确认请求」Codex**：不同意和超时回 `decline` 时也带一句给模型的话（与 Kiro 的 `DeclinedPrompt` 相同），经 `turn/steer` 送达，让「结果里说明哪一步没做」两个执行器一致。
9. **R10.1 `/pause`、`/resume` 的去重**与指令的效果不在同一事务（见「自定的细节」4）；要同一事务需要 `SetIntake` 返回是否重投。
10. **按钮回调的核对**：design 要求「所属私聊与绑定一致」，实现为私聊 ID 必须相同、会话类型可以为空（Lark 回调只给 `open_chat_id`），群聊丢弃。
11. **完成提醒的「运行超过 1 分钟」**按轮次的墙钟时间（含等确认），本人停止的轮次不发；design 没写这两点。
12. **im.Event 加 `BindingID`**：适配器核对通过后写入，调度器按它找私聊；design「入站路由」只写了「已绑定本人私聊的事件交给 Router」。

## 没完成的事项和已知缺口

- **每天的副本清理没有排进调度。** `worktree.Cleanup`、`plaincopy.Cleanup` 需要先在同一事务里把候选任务标为「清理中」，接着做的路径看到这个状态时等清理结束（任务 5 的说明），这需要 `internal/task` 加状态和查询。不在本任务的条目里，建议由任务 14（后台的每日任务）或任务 19 做。`Daily` 现在只删 90 天前的审计和过期的放回备份。
- 第 4 条规格影响（工作区移除后的说明）、第 5 条（Kiro 续接失败换新会话）没有实现。
- git 副本建好、`SetCopy` 记录之前崩溃时，下一次（重放）会因分支已存在而准备失败，这一轮记为没做完（`copy_failed`），本人可以 `/new`。plain 副本同样情况已处理（`ErrExists` 改用 `Restore`）。
- 重启后只结束残留执行器的进程组，已脱离进程组的子孙进程（上一实例的 `proc.Tracker` 只在内存里）无从得知。
- 验通按钮、IDE 推送卡片的登记和渲染、续页、附件下载、`/list`、`/use` 的实现都留给任务 12、13、16、17、18；这里只有路由和接口。
- 没有真机联调（任务 16、17、20）。

## 提交

| 提交 | 内容 |
| --- | --- |
| `3e1f110` | `internal/task`：只读查询、卡片登记、`ClaimEvent`、`SetCopy`、`SetSession`、`FailPending`、`RetryFresh`、`StopResult` 的两个字段，及其测试 |
| `70db4d1` | `internal/im` 统一入站事件、核对和丢弃计数、出站接口；`internal/router`；删除 `internal/core` |
| `df3ed30` | `internal/scheduler` 本体和第一批守护测试 |
| `25bff6b` | 四种组合的流程测试、审计标记测试 |
| `5385e19` | 需要回到电脑前时先暂停线路再结束轮次（反证 1 的修正）；计时、续接失败、移除工作区、残留进程、审计清理、`executor_auto`、`.codex/` 检查的测试 |
| `bf57c96` | 按钮回调的会话类型可以为空 |
| `7c06a3c` | 本记录初稿 |
| `9c9ef6f` | 停止也取消还没领取的运行（继续运行还在代为推送时），运行在启动前发现已取消就不启动 |
| 本记录所在的提交 | 命令结果和提交表 |

仓库没有远端，没有推送；按要求没有合并。临时文件（测试日志、反证用的源码副本）在 `/tmp/ar-t11`，结束前已删除。
