# 任务 2 验证记录（v4，2026-12-07，无人值守）

只有模拟测试，没有真机联调项。测试数据全部是合成的：数据库建在 `t.TempDir()`，绑定、工作区路径（`/synthetic/...`）、执行器配置都是假的，不读写 `~/.kiro`、`~/.codex` 和钥匙串。分支 `v4/task2-datamodel`，从 `spec/write-mode-v3` 的 `bc7eb2a` 开出。

## 改了什么

### `internal/store/migrations/0001_init.sql`（直接改写，不追加 0002）

按 design「数据模型」建 21 张表：`binding`、`executor_profile`、`workspace`、`setup_profile`、`chat_state`、`inbound_event`、`task_counter`、`task`、`round`、`run`、`approval`、`proxy_action`、`put_back`、`put_back_file`、`attachment`、`session_import`、`ide_notice`、`intake_state`、`ops_state`、`card`、`audit_event`；删除 `control_action`。

- 部分唯一索引：`run(task_id) WHERE state IN ('pending','running')`、`round(task_id) WHERE state IN ('accepted','running','waiting_approval')`（`queued` 不计入）、`approval(round_id) WHERE state='pending'`、`put_back(task_id) WHERE state IN ('writing','waiting_choice')`、`workspace(real_path) WHERE removed_at IS NULL`。另加 `setup_profile(binding_id) WHERE effective=1`（见「与规格的差异和自己定的细节」）。
- 唯一列：`task.number`、`task.branch`（`plain` 为 NULL，可有多个）、`inbound_event.dedup_key`、`run.approval_id`、`card.platform_id`、`ide_notice.dedup_key`、`put_back_file(put_back_id, path)`、`chat_state.binding_id`（主键）、`session_import.task_id`。
- `round.reason` 取值含 `invalid_config`；`round.state` 含 `queued`；`run.kind` 含 `replay`；`card.kind` 为 `task`、`page`（续页）、`approval`、`conflict`、`verify`、`reminder`、`ide_notice`。
- `audit_event` 上的触发器 `audit_event_no_update` 拒绝 `UPDATE`（`RAISE(ABORT, 'audit_event is append-only')`），`DELETE` 不拦，供 90 天清理删整行。
- `round` 去掉 `elapsed_ms`、`clock_started_at`，改为 `active_ms`、`last_output_at`；`approval` 去掉 `fingerprint`、`grant_used_at` 和 `approval_grant` 索引，加 `proxied`；`task.branch` 只在 `git` 时有值，`worktree_*` 换成 `copy_path`、`copy_state`。

### `internal/task`（改写）

| 文件 | 内容 |
| --- | --- |
| `intake.go` | `Submit`：私聊消息的路由（没有当前任务、「下一条开新任务」标记或 `/new 内容` 时开新任务，否则接着当前任务或引用的任务），编号与插入同事务，`git` 工作区用 `worktree.BranchName(number, slug)` 生成分支（`task.BranchName` 已删），新任务设为 `chat_state` 当前任务；接着做一律先插入 `queued` 再提升 |
| `chat.go` | `MarkNewTask`（`/new`）、`SwitchWorkspace`（`/ws`，切换当前工作区并设标记）、`RemoveWorkspace`（`removed_at`，受影响的私聊改到剩下的第一个工作区并设标记）、`ImportSession`（`/use` 建来源为 `session_import` 的任务并写 `session_import`） |
| `line.go` | 接单开关 `SetIntake`（带来源，`/pause`、`/resume` 去重）、线路 `PauseLine`/`ResumeLine`（恢复时同一事务提升排队轮次）、`SetRunCheck`（按工作区类型记录真实运行验证），以及新任务和接着做的拦截顺序：接单开关 → 线路 → （新任务）工作区类型是否验证过 |
| `run.go` | `Claim`、`FinishRun`（停止或超时已请求时以它为准）、轮次结束时同一事务提升最早的 `queued`（线路不是 `active` 时不提升）、Kiro 继续运行、`PendingRuns` |
| `approval.go` | `RequestApproval`（本轮已放行 → `Granted`；已有待确认 → `Busy`；否则新建，靠部分唯一索引兜底）、`Decide`（`WHERE state='pending'`，同意时写 `round.grant_approval_id`，Codex 记 `reply_pending`，Kiro 插入 `approval_id` 唯一的继续运行）、`TakeReply`、`RoundGrant` |
| `stop.go` | `Stop`（排队轮次 `not_done(cancelled)`、`pending` 运行 `cancelled`、待确认 `expired(stop)`、`running` 运行交给执行器，返回取消的排队条数）、`TimeOut`（同一停止路径，只结束当前轮次） |
| `clock.go` | `RecordOutput`、`EnterApprovalWait`、`LeaveApprovalWait`、`ActiveTime`、`TimedOutRounds` |
| `recover.go` | `Recover`（重启恢复，见下文） |
| `proxy.go` | `StartProxy`、`FinishProxy`（`running → succeeded | failed`，重启时 `unknown`） |
| `putback.go` | `RequestPutBack`、`NotNow`（放回决定的条件更新）、`NoteIDEReply`（`ide_notice` 去重） |
| `audit.go` | `AppendAudit`、`PurgeAudit`（只删 90 天前的整行），以及状态转换在同一事务里写的审计 |

旧的钉钉 → Codex 链路（`cmd/agentrelay`、`internal/relay`、`internal/core`、`internal/executor/codex`、`internal/snapshot`）不引用 `store`、`task`，没有改动，编译和测试照常通过。没有改 `internal/policy`、`internal/worktree`、`internal/executor`、`internal/proc`。

## 守护测试与测试函数

`task.` 前缀省略；`store.` 为 `internal/store/schema_test.go`。

| 守护项 | 测试函数 |
| --- | --- |
| 两次领取只成功一次 | `TestClaimConcurrentOnlyOneSucceeds`（8 个并发领取只有 1 个成功；已有 `running` 时插不进第二个 `pending`）、`store.TestRunPartialUniqueIndex` |
| 运行中并发 3 条接着做按到达顺序排成 `queued`、逐个执行 | `TestConcurrentFollowUpsQueueAndRunInOrder`（3 条都是 `queued`、没有「还在做」；每结束一轮只提升 ID 最小的一条，依次执行完）、`TestQueuedRoundsPromotedOnAnyFinalState`（`failed`、`needs_owner` 结束同样提升）、`store.TestRoundPartialUniqueIndex` |
| `/new` 后并发两条只开一个新任务、另一条成为它的 `queued` 轮次 | `TestNewFlagConcurrentMessagesOpenOneTask`（跑 5 轮） |
| 两个私聊各自 `/ws` 互不影响、新任务各自绑定自己的工作区 | `TestTwoChatsSwitchWorkspaceIndependently`（另含：旧任务的工作区不变；标记只被第一条消费；切到已移除或不存在的工作区被拒） |
| 确认并发决定只生效一次、Kiro 继续运行只有一个、Codex 回复只一次 | `TestCodexConcurrentDecisionsApplyOnceAndReplyOnce`（两次按钮、重复回调、回复、超时、停止同时到达，各跑 5 轮）、`TestKiroConcurrentDecisionsOneContinuation`、`TestKiroDecisionRacesPause`、`TestKiroPauseThenDecision`、`TestKiroDecisionBeforePause`、`TestStopAfterKiroDecisionBeforePause` |
| 一轮最多一个待确认请求 | `TestOnePendingApprovalPerRound`（5 个并发「先问你」只建 1 条，其余 `Busy`；不同意后才建下一条；Kiro 第二个为 `Busy`）、`store.TestApprovalOnePendingPerRound` |
| 本轮放行只在本轮有效、下一轮和重放的轮次失效 | `TestRoundGrantOnlyThisRound`（Codex 同一回合直接放行、Kiro 继续运行里直接放行、下一轮重新确认、不同意不放行）、`TestRecoverReplaysOnceAheadOfQueued`（重放的轮次 `grant_approval_id` 清空、重新确认） |
| 10 个新任务同时 `running` | `TestTenNewTasksRunConcurrently` |
| 并发 50 个新任务编号连续无重复、分支名无重复 | `TestConcurrentNewTasksNumbersAndBranches`（分支名与 `worktree.BranchName` 一致） |
| 重复入站事件不新建任务、不重复决定 | `TestDuplicateMessageCreatesOneTask`（10 个并发同键只建 1 个任务、只占 1 个编号；重投的接着做不加轮次）、`TestDuplicateCallbackDecidesOnce`、`TestStopFromOtherChatOrRedeliveredIsIgnored`、`TestIntakePausedRefusalSurvivesResume`（重投的 `/pause` 不再暂停） |
| 停止时排队轮次一并 `not_done(cancelled)` 且没有新运行 | `TestStopCancelsQueuedRoundsAndStartsNothing`（另含只剩排队轮次时停止） |
| 计时（假时钟） | `TestClockSteadyOutputFiveHoursDoesNotTimeOut`、`TestClockThirtyOneMinutesWithoutOutputTimesOut`、`TestClockCodexApprovalWaitNotCounted`（等 40 分钟不计入总时长也不算无输出）、`TestClockSixHoursOneMinuteTimesOut`；另有 `TestClockKiroCountsUntilRunEnds`（Kiro 发出确认请求后模型还在跑的时间照常计） |
| 重启重放且只重放一次、排在同任务其他排队轮次前、旧确认 `expired(restart)` | `TestRecoverReplaysOnceAheadOfQueued`（Codex 等确认中、Kiro 停在 `paused_for_approval`、已放行的轮次三种；prompt 带重启提示；点旧按钮无效；第二次重启记 `not_done(interrupted)`，这一轮只有 2 个运行） |
| `pending` 运行配置失效记 `not_done(invalid_config)` | `TestRecoverInvalidConfigPendingRun`（排在它后面的排队轮次同样检查） |
| `proxy_action` 重启记 `unknown` | `TestRecoverProxyActionUnknown`（之后的结果回报被拒、用重启前的确认不能再推一次、重放 prompt 写明推送结果不明）、`TestProxyActionLifecycle` |
| 放回并发决定只成功一次 | `TestPutBackConcurrentDecisionsApplyOnce`（两次按钮加一条回复，只有一条 `put_back`，跑 5 轮）、`store.TestPutBackOneLivePerTask`；拒绝条件见 `TestPutBackRefusals` |
| 工作区移除后拒绝放回和接着做 | `TestRemovedWorkspaceRefusesPutBackAndFollowUp`、`TestRemovedWorkspaceRefusesFollowUp` |
| 接单暂停时 `refused` 在恢复后重投仍不建任务 | `TestIntakePausedRefusalSurvivesResume`（新任务、接着做、`/use` 都被拒；暂停时运行中的轮次照常结束） |
| 线路暂停时 `queued` 轮次不提升、恢复后提升 | `TestLinePausedQueuedRoundsWaitForResume`（另一条线路照常；用新的 `Store` 恢复，证明暂停只存在数据库里） |
| 没验证过的工作区类型不接单 | `TestUnverifiedKindTakesNoTask`（被拒的消息不消费 `/ws` 标记；验证后接单） |
| `ide_notice` 并发 3 次只记一条 | `TestIDENoticeDedup`（回复内容变了再记一条；去重键里没有回复原文） |
| `audit_event` 执行 `UPDATE` 失败、清理只删 90 天前的整行 | `TestAuditAppendOnlyAndPurge`（91 天、90 天加 1 毫秒的删掉，正好 90 天、89 天、当天的保留且各列完整）、`store.TestAuditEventRejectsUpdate`；另有 `TestAuditHasNoMessageText` |

## 命令和结果

最后一次在提交 `ef874bf` 上运行（2026-12-07 02:29–02:34，本机同时有另外 4 个 agent 在跑测试，负载 10–65）：

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -race -count=20 -timeout 60m ./internal/store/... ./internal/task/...` | PASS：`internal/store` 37.6 秒，`internal/task` 227.6 秒，共 231 秒 |
| `go test -count=1 ./... -skip '^TestRoundTrip$'` | 16 个包全部通过（其中 4 个没有测试文件），含旧链路 `core`、`executor/codex`、`relay`、`snapshot`、`im/dingtalk` |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

跑的过程中遇到的事：

- **`-skip '^TestRoundTrip$'`。** 第一次不带 `-skip` 跑 `go test ./...` 时，`internal/secret` 的 `TestRoundTrip` 卡住超过 2 分钟（同一时间其他 agent 的 `secret.test` 也卡着）。这个测试经 `/usr/bin/security` 读写真实的登录钥匙串，本次任务要求不读写钥匙串，所以停掉了自己那次运行，之后全仓测试都跳过这一个测试，`internal/secret` 包照常编译和运行（`[no tests to run]`）。被停掉的那次停在第一次 `security` 调用上，是否已留下名为 `agentrelay-test-<随机>` 的条目无法在不读钥匙串的前提下确认。
- **SQLITE_BUSY。** 负载最高时 `TestConcurrentNewTasksNumbersAndBranches`（50 个并发新任务）报 `task: begin: database is locked (5) (SQLITE_BUSY)`：排在最后的写事务等 `BEGIN IMMEDIATE` 超过了 5 秒。把 `store.Open` 的 `busy_timeout` 改为 30 秒（提交 `ef874bf`，`TestOpenAppliesPragmasAndPersists` 核对这个值）后，上面的 `-race -count=20` 通过。
- **`internal/proc` 的计时测试。** 同一次高负载下 `TestStopReapsDetachedDescendants`、`TestStopEscalatesToSIGKILL` 因为 stop 用了 6.6 秒失败；负载降下来后重跑通过。这个包本次没有改动。
- 工具前台运行较长的命令时偶尔拿不到输出，测试都改为后台运行、日志写文件、以结束标记判定。

## 与规格的差异和自己定的细节

- **线路怎么找。** 线路 = 绑定上 `effective=1` 的那条 `setup_profile`，为此加了部分唯一索引 `setup_profile(binding_id) WHERE effective=1`，并用 CHECK 约束「`paused` ⇔ 有暂停原因和时间」「生效的配置必须有绑定和执行器配置」。会建任务或轮次的输入要求线路为 `active`；没有生效配置或处在 `draft`、`verifying` 等状态时同样按「线路暂停」拒绝（`ErrLinePaused`，`refused`），排队轮次也只在 `active` 时提升。暂停原因不在 SQL 里列举取值（design 写了「等」），Go 里给出已知的 5 个常量。已暂停的线路再暂停不改原因。
- **执行器和配置版本从哪里来。** 新任务的执行器和配置版本取自线路的 `executor_profile`，调用方不传。工作区类型是否验证过只在新任务（含 `/use`）时检查；接着做不再检查，旧任务继续用接单时的组合（R5.1）。
- **计时没有 `clock_started_at`。** `last_output_at` 只在计时进行中（有 `running` 运行、且没有停在确认上）有值，同时是这一段计时的起点：每行输出把「上次起点到现在」加进 `active_ms` 并把起点移到现在，所以「距上次输出」也就是无输出时长。`Claim`、`LeaveApprovalWait` 置为当前时间；`EnterApprovalWait`、运行结束把这一段计入后置空；重启时直接置空，不计入（进程什么时候停的不知道），重放沿用已有的 `active_ms`，6 小时按整个轮次算。`RequestApproval`、`Decide` 不动计时：Codex 的执行器挂起请求时调 `EnterApprovalWait`，回复完、等待队列空了调 `LeaveApprovalWait`；Kiro 从不调。无输出判定用「≥ 30 分钟」，总时长用「> 6 小时」。
- **停止以停止为准。** 停止或超时已请求（进行中的轮次 `reason` 非空）后，`FinishRun` 不论执行器报告什么，运行都记为 `cancelled`（超时为 `timed_out`），轮次记 `not_done(<原因>)`。上一版「运行恰好成功时算 done」去掉了，避免停止后还自动提交。停止先取消排队轮次再结束当前轮次，所以不会提升任何排队轮次；`cancel_requested_at` 在下一次有轮次被提升时清空。
- **超时只结束这一轮。** `TimeOut` 走同一停止路径，但不取消排队轮次、不写 `cancel_requested_at`，这一轮结束时照常提升下一条；它的待确认请求记 `expired(stop)`。
- **轮次结束时还挂着的确认请求记 `expired(stop)`。** 例如 Kiro 没按要求结束这一轮就退出、或 Codex 进程退出。这样之后的点击不会给已结束的轮次写放行。
- **接着做一律先插入 `queued` 再提升。** 效果与 design「先插 `accepted`，冲突时改插 `queued`」相同，另外在线路暂停过、任务没有进行中轮次但还有排队轮次时，新来的消息也排在它们后面，不会插队。提升总是取 ID 最小的 `queued`。运行类型：重放过的为 `replay`，消息任务的首轮为 `start`，其余（接着做、`/use` 任务的第一轮）为 `resume`。
- **`/new` 和 `/ws` 的标记。** 标记只由 `UPDATE chat_state SET new_task_next=0 WHERE binding_id=? AND new_task_next=1` 消费；被拒（暂停、未验证）的消息不消费；引用卡片或 `#n` 指定任务的消息不消费；`/new 内容` 和 `/use` 在标记已设时同样消费。`/ws` 切到当前就在的工作区也设标记。`chat_state` 在第一次用到时创建，当前工作区取 ID 最小的未移除工作区。
- **其他私聊的任务看不见。** `Submit` 指定的任务、`Stop`、`RequestPutBack` 遇到别的绑定的任务都返回 `ErrNotFound`（R5.7 的「其他私聊的停止请求不得操作该任务」，接着做和放回同样处理）。
- **重复事件。** 返回 `Duplicate=true` 和首次的 `Result`，不再返回错误。`inbound_event.result` 取值：`created`、`accepted`、`queued`、`refused`、`rejected`、`decided`、`stale`、`applied`；`kind`：`message`、`command`、`decision`、`stop`、`put_back`、`session_import`。两列都不加 CHECK，任务 11 还会加种类。
- **重启恢复的几个细节。** 进行中轮次的判断是「状态为 `accepted`、`running` 或 `waiting_approval`，且没有 `pending` 运行」；有 `pending` 运行的（例如确认后已插入、还没启动的 Kiro 继续运行）按 `pending` 运行处理。停止正在进行时重启的轮次按停止原因结束，不重放。重放 prompt 为「上次执行被重启打断了，先看已经做到哪，再接着做完。」加两个换行再加原 prompt；这一轮有 `unknown` 的代为执行时，第一句后面再加「上次的推送结果不明。」。配置是否有效由调用方的回调判断，被提升的重放运行也一起检查；无效时它后面的排队轮次会被依次提升、检查并同样结束。
- **代为执行。** `StartProxy` 要求确认请求就是这一轮当前的放行（`round.grant_approval_id`），轮次仍在进行且没有停止请求；所以重放清掉放行后，重启前的同意不能再推一次。`proxy_action.approval_id` 不可空。
- **放回决定。** `RequestPutBack` 在同一事务里把 `put_back_state` 条件更新为 `requested` 并插入状态为 `writing` 的 `put_back`，任务 6 从这条记录接着做。拒绝顺序：任务不存在或属于别的私聊、工作区已移除、`git` 工作区（回复合并命令）、按钮不在最新一轮的卡片上、有进行中或排队中的轮次、有等待选择的冲突。状态不是 `offered`、`not_now` 时 `Applied=false`，不报错。`NotNow` 为 `offered → not_now`。`offered` 由谁设、放回结束后的状态，留给任务 6。
- **审计。** 这些转换在同一事务里写审计：`task_created`、`follow_up`、`round_requeued`、`approval_requested`、`approval_decided`、`proxy_executed`（成功、失败、不明）、`task_stopped`、`put_back_requested`、`session_imported`、`line_paused`、`line_resumed`、`intake_paused`、`intake_resumed`。`target` 只写工作区类型、暂停原因代码、`<种类> <远端名> <分支>`、调用方给的脱敏摘要；不写消息原文。其余事件类型由各自的任务用 `AppendAudit` 写。
- **design 字段之外加的列和约束。** `approval.reply_pending`（Codex 的决定只交给执行器一次，上一版已有）；`round.attachments` 为原样保存的附件引用文本；`executor_profile` 的 `git_run_check`、`git_run_checked_at`、`plain_run_check`、`plain_run_checked_at`、`login_state` 取值 `unverified`、`passed`、`failed`；`workspace` 的 CHECK「`kind` 由检测类型和按普通文件夹处理推出」「`git` 必须有默认分支」；`intake_state.source` 取值 `setup`、`command`，初始行为 `open`、`setup`；`ide_notice`、`attachment` 加 `created_at`；`copy_state` 取值 `none`、`ready`、`cleaned`。

## 反证

在工作区外的临时副本里（`git archive HEAD` 解出，用完不保留）逐项去掉一个索引或条件，跑对应的守护测试，全部失败；恢复后全部通过。

| 去掉的东西 | 失败的测试和输出 |
| --- | --- |
| 索引 `approval_one_pending_per_round` | `TestOnePendingApprovalPerRound`：`created=5 busy=0`；`store.TestApprovalOnePendingPerRound`：第二条 `pending` 插入成功 |
| `Decide` 的 `AND state='pending'` | `TestCodexConcurrentDecisionsApplyOnceAndReplyOnce`：`applied by [approve-dup decline reply timeout]`；`TestKiroConcurrentDecisionsOneContinuation` 同样失败 |
| `Claim` 的 `AND state='pending'` | `TestClaimConcurrentOnlyOneSucceeds`：`8 claims succeeded, want 1` |
| 索引 `run_one_live_per_task` 改为普通索引 | `TestClaimConcurrentOnlyOneSucceeds`：`second pending run inserted beside a running run` |
| `/new` 标记的条件更新不再清标记 | `TestNewFlagConcurrentMessagesOpenOneTask`：两条消息都 `created`，开了两个任务（第一次反证时这一项没失败：当时 `createTask` 还会无条件清标记，改为只由条件更新消费后反证成立，见提交 `50530c9`） |
| 提升时不检查线路 | `TestLinePausedQueuedRoundsWaitForResume`：`queued round promoted on a paused line` |
| 停止时不取消排队轮次 | `TestStopCancelsQueuedRoundsAndStartsNothing`：`CancelledQueued:0` |
| 重放不看 `replay_count`（`case replays > 0` 改为永不成立） | `TestRecoverReplaysOnceAheadOfQueued`：第二次重启时这一轮又走重放分支，被 SQL 里的 `AND replay_count=0` 挡下，`Recover` 报 `task: state changed` |
| 重放不清本轮放行 | `TestRecoverReplaysOnceAheadOfQueued`：`round 4: accepted/1/3` |
| 放回决定去掉 `put_back_state IN ('offered','not_now')` | `TestPutBackConcurrentDecisionsApplyOnce`：第二次决定插入 `put_back` 时撞上部分唯一索引（`UNIQUE constraint failed: put_back.task_id`），两道保护都在起作用 |
| 索引 `put_back_one_live_per_task` 改为普通索引 | `store.TestPutBackOneLivePerTask`：第二条 `writing` 插入成功 |
| `ide_notice.dedup_key` 去掉 `UNIQUE` | `TestIDENoticeDedup` 失败（`ON CONFLICT clause does not match any PRIMARY KEY or UNIQUE constraint`） |
| 触发器改为不拒绝 | `TestAuditAppendOnlyAndPurge`：`update: <nil>` |

另外，实现过程中 `TestRecoverProxyActionUnknown` 抓到一个真问题：`StartProxy` 起初只要求确认请求为 `approved`、轮次在进行，重启重放后旧的同意还能再推一次；改为必须是这一轮当前的放行后通过（提交 `19aa378` 之前修正）。

## 留给任务 11 的接口说明

调度器持有一个 `task.Store`（`task.New(db, clock)`），所有状态变化都调用它，自己只管进程、卡片和定时器。每个返回值里列出了接下来要启动的运行；`PendingRuns` 可以兜底轮询，`Claim` 保证同一运行只启动一次。

1. **入站消息。** `Router` 解析出目标后调 `Submit`：普通消息 `TaskID=0`；引用卡片或 `#n` 填 `TaskID`；`/new 内容` 设 `ForceNew`；`Slug` 用 `worktree.Slug(prompt)`。结果：`NewTask` 或 `RoundState=accepted` 时 `Claim(RunID)` 后启动执行器并发任务卡片；`queued` 时发「排队中」卡片；`ErrIntakePaused`、`ErrLinePaused`（`PauseReason`）、`ErrKindUnverified`、`ErrWorkspaceRemoved`、`ErrNoWorkspace`、`ErrNotFound` 各回一句说明；`Duplicate` 时什么都不做。指令：`MarkNewTask`、`SwitchWorkspace`（名字解析在 `Router`）、`SetIntake`、`ImportSession`、`Stop`、`RequestPutBack`、`NotNow`，都带平台去重键。
2. **运行。** `Claim(runID, pid, procStart)` 成功才启动进程。每行输出调 `RecordOutput`（可以每秒合并一次）。进程退出后调 `FinishRun`；`Finished.ContinueRunID`（Kiro 继续）或 `Finished.Next`（下一条排队）非零时接着 `Claim` 并启动。登录失效等「需要你回到电脑前」用 `NeedsOwner`，同时 `PauseLine(<线路>, <原因>)`。
3. **确认。** `Policy` 判「先问你」时调 `RequestApproval`：`Granted` 直接放行（推送和开 PR 先 `StartProxy(ApprovalID)`，执行完 `FinishProxy`）；`Busy` 时 Codex 放进等待队列、Kiro 的钩子拦截并要求结束这一轮；新建时发确认卡片，并按 `ExpiresAt` 设 30 分钟定时器，到期调 `Decide(Expired, SourceTimeout)`。Codex 挂起请求时调 `EnterApprovalWait`。按钮或回复调 `Decide`；Codex 随后 `TakeReply` 拿到唯一一次回复，回给 app-server，等待队列空了调 `LeaveApprovalWait`；Kiro 拿 `ContinueRunID` 启动继续运行（Kiro 运行还没结束时，由之后的 `FinishRun` 返回）。钩子或回调需要单独查放行时用 `RoundGrant(runID)`。
4. **停止和超时。** `Stop` 返回 `RunsToCancel`，逐个交给执行器取消，进程回收后 `FinishRun(State: RunCancelled)`；`CancelledQueued` 写进回复。每分钟调一次 `TimedOutRounds`，对每条调 `TimeOut`，再同样取消 `RunsToCancel`。
5. **线路和接单。** 执行器检查失败时 `PauseLine`；引导页重新检查通过或依赖恢复时 `ResumeLine`，启动返回的 `Runs`。验通后 `SetRunCheck(profile, kind, passed)`。工作区移除用 `RemoveWorkspace`。
6. **重启。** 回收残留进程后调一次 `Recover(valid)`，`valid` 按 `PendingCheck` 的绑定版本和执行器配置版本判断线路配置是否还有效；然后启动 `Runs`，按 `Requeued`、`NotDone`、`InvalidConfig`、`Stopped`、`ExpiredApprovals`、`UnknownProxies` 更新卡片，`len(Requeued)` 用于「恢复在线」。
7. **审计。** 上面这些转换自己写审计；`action_judged`、`put_back_done`、`file_sent` 等由调用方 `AppendAudit`，`target` 先脱敏。每天调一次 `PurgeAudit`。IDE 完成推送先 `NoteIDEReply`，`first=false` 不发。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`。以下各条建议在合并时补进 design（括号里是对应的节）：

1. （「数据模型」`setup_profile`）写明「每个绑定最多一条生效配置」，线路即绑定的生效配置；生效配置不是 `active` 时（`paused` 以外，例如退回 `verifying`）同样不接新任务和接着做。
2. （「任务、确认和卡片」计时）tasks.md 去掉了 `clock_started_at`，design 应写明 `last_output_at` 同时是计时起点、计时停止时为空；重启时丢掉最后一次输出之后的时间，重放沿用 `active_ms`；Codex 挂起请求和恢复时由调度器调用「进入/离开等待确认」，`RequestApproval`、决定本身不动计时。
3. （「状态」停止）写明停止或超时请求之后，运行一律记为 `cancelled`（超时为 `timed_out`），即使执行器报告成功；超时不取消排队轮次，这一轮结束后照常提升下一条。
4. （「状态」确认请求）轮次结束时仍为 `pending` 的确认请求现在记 `expired(stop)`；如果要和人发的「停止」区分，可以给 `expired` 加一个来源（例如 `round_ended`）。
5. （「重启恢复」）补三条：停止进行中的轮次按停止原因结束、不重放；配置有效性检查也覆盖被提升的重放运行，无效时同一任务后面的排队轮次依次同样结束；重放 prompt 的拼接方式和「上次的推送结果不明。」这句话的位置。
6. （「数据模型」`approval`、`round`）补 `reply_pending`（Codex 的决定只交一次）；`round.attachments` 的格式由任务 13 定。
7. （「代为推送和开 PR」）写明代为执行只认这一轮当前的放行，重放清掉放行后重启前的同意失效。
8. （「当前任务和当前工作区」）`/ws` 切到当前工作区也设标记；引用卡片或 `#n` 的消息不消费标记。工作区移除后「下一条消息的回复里说明」需要一个标记，`chat_state` 现在没有这个字段，任务 11 或 15 需要时加一列。
9. （tasks.md 验证）`internal/secret` 的 `TestRoundTrip` 经 `/usr/bin/security` 读写真实的登录钥匙串，与「测试只用合成数据」冲突，本机多个 agent 同时跑时还会卡住（见「命令和结果」）。建议任务 14 改写 `secret` 时把它放到环境变量开关后面。
10. （「数据模型」）SQLite 的 `busy_timeout` 由 5 秒改为 30 秒（见「命令和结果」）。

## 留给后续任务的事

- 任务 6：`put_back_state` 置为 `offered` 的时机（每轮结束算出改动后）、放回结束和恢复后的状态（`done`、`partly_done`、`offered`）、撤回的决定、`put_back_file`。
- 任务 11、12：确认请求创建时登记确认卡片（`approval.card_id`），任务卡片、续页、完成提醒写 `card`；每天调 `PurgeAudit`；`action_judged` 等其余审计；名字和编号解析、停止目标解析（当前任务、最近发起、引用卡片、`#n`）。
- 任务 4、5、8、9：写 `task.copy_path`、`copy_state`、`base_commit`、`session_id`；`run.pid` 之外的进程身份核对在重启前完成。
- 任务 18：`chat_state.list_cache`、`session_import.method` 改为 `summary`、`ide_notice.card_id` 和 `sent_at`。
- 任务 19：`ops_state` 的读写。
