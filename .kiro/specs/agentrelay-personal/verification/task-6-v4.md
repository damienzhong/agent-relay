# 任务 6（v4）验证记录：放回和撤回

日期：2026-12-07，无人值守。分支 `v4/task6-putback`（从 `spec/write-mode-v3` 的 `f7accff` 开出）。机器：Apple M1，macOS 15.7.9，Go 1.27.4。

只有模拟测试和本机文件系统上的实际读写，不涉及 IM 和执行器，没有真机联调项。测试数据全是合成的：数据库、工作区、副本和备份都在 `t.TempDir()` 里，「凭据」是写着 `SYNTHETIC-PRIVATE-KEY` 的合成文件。

## 改了什么

### 新包 `internal/putback`

| 文件 | 内容 |
| --- | --- |
| `putback.go` | `Service`、`Config`、`Outcome`，入口 `Run`、`Recover`、`Cleanup` |
| `job.go` | 一条记录的执行：建备份目录、登记、写 `safe` 文件、冲突选择、出错时恢复并记 `failed` |
| `write.go` | 比较和备份、逐文件写回、回滚 |
| `fs.go` | 逐段 `O_NOFOLLOW` 的打开、克隆或复制、同目录临时文件加 `renameat`、清掉写回时建的空目录 |
| `lock.go` | 按工作区的进程内互斥 |

放回（`Run` 对刚由 `RequestPutBack` 插入的 `writing` 记录）：

1. 拿工作区锁，`plaincopy.Diff` 取差异，`PutBackable` 为假的列入 `Outcome.Held`。
2. 每个条目把三方版本克隆到备份：`base/` 的到 `putbacks/<id>/base/`，`files/` 的到 `putbacks/<id>/after/`，工作区的到 `putbacks/<id>/before/`（卷不支持克隆时复制，保留权限和时间）。哈希取自备份出来的那份，不存在记空。工作区与基线一致，或已经与 AI 的版本一致，记 `safe`，否则 `conflict`。
3. 一个事务登记全部 `put_back_file` 和 `backup_dir`（`task.RegisterPutBackFiles`）；登记之前不写工作区。
4. 按路径顺序写 `safe`：写前再 lstat 一次，和备份时的 stat（dev、ino、mode、size、mtime、ctime）不同且内容也变了，就改记 `conflict` 不写；否则在同一目录写 `.agentrelay-putback-<id>.tmp`，再 `renameat` 覆盖，删除用 `unlinkat`；然后 `plaincopy.RestoreBase` 把 `base/` 设为 `after/` 里那份，标 `written`。
5. 有 `conflict` 时记录进入 `waiting_choice`，`Outcome.Conflicts` 是冲突卡片的数据；没有就 `done`，任务为 `done` 或 `partly_done`。

冲突选择（`task.ChoosePutBack` 生效后 `Run`）：「都用 AI 改的」先把这些文件当时的现状重新备份到 `before/`、更新放回前哈希，再按第 4 步写；「都保留我的」不写，`base/` 设为 AI 的版本，记 `kept_mine`。

撤回（`task.RequestUndo` 插入 `undo` 记录后 `Run`）：对原放回里 `written` 的文件，比较工作区现状和放回后哈希，一致的从原放回的 `before/` 恢复（原本不存在的删除，连同放回时建的空目录），`base/` 从原放回的 `putbacks/<id>/base/` 恢复；不一致的进入冲突（「都恢复」「都保留现在的」）。撤回自己的 `before/`、`base/` 备份当时的工作区和基线，供撤回本身被打断时恢复。

回滚（`Recover` 对重启时还是 `writing` 的记录，写入出错时同样）：每个登记的文件，工作区内容等于这条记录写入的版本时从 `before/` 恢复，等于放回前的版本时不动，两者都不是（之后又被改过）时留着并列入 `Outcome.Unrestored`；所有登记文件的 `base/` 从 `putbacks/<id>/base/` 恢复；删掉遗留的临时文件；记 `rolled_back` 或 `failed`。`waiting_choice` 的记录不动。

### `internal/task`（只加放回相关的状态函数，表结构不变）

| 文件 | 内容 |
| --- | --- |
| `putbackrecord.go` | 记录和文件的常量、`PutBackRecord`、`PutBackFile`、`LoadPutBack`、`WritingPutBacks`、`RegisterPutBackFiles`、`UpdatePutBackFile`、`WaitPutBackChoice` |
| `putbackstate.go` | `SetPutBackOffer`（轮次结束时设 `offered` 或 `none`）、`ChoosePutBack`、`FinishPutBack`、`PutBackBackupsInUse` |
| `undo.go` | `RequestUndo` |
| `putback.go` | `RequestPutBack` 在撤回写入中时拒绝（`ErrPutBackBusy`） |
| `audit.go` | `put_back_choice`、`put_back_done`、`put_back_rolled_back`、`undo_done` 四个常量 |

审计都在状态转换的同一事务里写，`target` 为 `<类型> files=<文件数> conflicts=<冲突数>`（例如 `put_back files=2 conflicts=1`），`decision` 为选择（`ai`、`mine`）或结果（`done`、`partly_done`、`rolled_back`、`failed`），不写文件名。

### `internal/plaincopy`（design 已更新的两处）

- `PutBackable` 另外排除路径里有 `.codex` 段、或 `.kiro` 段后面紧跟 `hooks`、`settings`、`agents` 段的条目，任何深度，比较规则和 `.git` 相同（不分大小写，忽略 HFS+ 忽略的字符）。
- `Dirty` 只看 `PutBackable` 为真的条目，所以清理时符号链接、特殊文件、`.git` 里的变化等不放回的差异随副本一起删掉。`Dirty` 只有清理在用，改它的含义而不是另加函数。

## 自定的细节

规格没写的地方，按最安全、最简单的做法定：

- **AI 的版本先暂存到 `putbacks/<id>/after/`。** design 只写了 `before/` 和 `base/`。放回和冲突选择之间可能隔几个小时，`RequestPutBack` 之后的接着做也不受阻（任务 2 的 `Submit` 不看放回状态），AI 可能又改了 `files/`。写回和更新 `base/` 都用暂存的那份，所以写进工作区的就是比较时看到的版本，之后的改动留在待放回清单里，不会被基线吞掉。
- **工作区已经和 AI 的版本一致也算 `safe`**（例如两边都删了同一个文件），写回时不动工作区，只更新基线。不这样做会为内容相同的文件发冲突卡片。
- **写前再核对一次。** 从比较到写某个文件之间本人可能在改它。写前 lstat 与备份时不同、内容也变了时改为 `conflict`。这只缩小窗口：两次写回之间的覆盖要靠锁，见「反证」第 1 条。
- **工作区一侧不安全的路径不进冲突。** 比较时路径的某一段是符号链接或文件，或者终点不是普通文件，列入 `Held`（原因 `workspace`），不登记、不写，改动留在待放回清单里。写的时候才变成这样（极窄的窗口）则整条记录按写入出错恢复并记 `failed`。
- **目录。** 写回新文件时按需建目录（0755）；回滚和撤回删掉文件后，把这次写回建的、现在为空的目录也删掉，依据是 `before/` 里保留了比较时工作区已有的上级目录。放回删除文件时不删变空的目录（「空目录的增删不算改动」）。
- **权限。** 覆盖已有文件时保留工作区文件原来的权限位（放回只带内容）；新文件用副本里的权限位，去掉 setuid、setgid、sticky；恢复时用备份的权限。修改时间随克隆来自源文件，恢复后与原来一致。
- **选择之后记录回到 `writing`。** `ChoosePutBack` 用 `WHERE state='waiting_choice'` 的条件更新改为 `writing` 并写 `choice`，写完记 `done`。这期间重启，整条记录（包括冲突卡片之前已写的 `safe` 文件）恢复并记 `rolled_back`，任务回到 `offered`。
- **撤回的范围。** 撤回处理原放回里 `written` 和 `kept_mine` 的文件：前者恢复工作区和基线；后者工作区没被放回改过，只恢复基线，于是「撤回后清单与放回前一致」在有冲突选择时也成立。撤回记录的 `put_back_file` 里，基线哈希列存「放回后」的版本（撤回期望看到的现状），放回前、放回后分别是撤回前的现状和要恢复的版本，这样回滚撤回本身和回滚放回走同一段代码。
- **撤回的拒绝原因**（`RequestUndo`，依次）：别的私聊的任务 `ErrNotFound`、工作区已移除、`git` 工作区、有等选择的记录 `ErrChoicePending`、有写入中的记录 `ErrPutBackBusy`、没有 `done` 的放回 `ErrNothingToUndo`、最近一次已撤回 `ErrAlreadyUndone`、引用的卡片早于最近一次放回 `ErrUndoSuperseded`、超过 `undo_deadline` `ErrUndoExpired`。`rolled_back`、`failed` 的放回没有留下改动，不算「之后又有新放回」。正好 7 天还能撤回（与副本清理「超过 7 天」一致）。进行中的轮次不挡撤回：撤回从备份写，不读副本。撤回请求本身不写审计，结果写 `undo_done` 或 `put_back_rolled_back`（只写了指定的四种事件）。
- **任务的放回状态。** `SetPutBackOffer(task, diff)` 在 plain 任务每轮结束（任何终态）时调用：有 `PutBackable` 的条目为 `offered`，否则 `none`，`not_now`、`done`、`partly_done` 都会被覆盖；有写入中或等选择的记录时不动。`FinishPutBack` 收尾：放回 `done` 为 `done`（有 `kept_mine` 时 `partly_done`），放回 `rolled_back`、`failed` 为 `offered`，撤回恢复了文件为 `offered`，其余不变；记录存活期间又有轮次结束（`SetPutBackOffer` 没动状态）时一律为 `offered`，否则那一轮的改动会因为状态停在 `done` 而放不回。每次收尾更新 `last_activity_at`；`done_at` 在三种终态都写，`undo_deadline` 只给 `done` 的放回。
- **备份清理。** `Cleanup` 列出 `putbacks/` 下的目录：名字是记录 ID、记录已结束超过 7 天（`done_at`，正好 7 天保留）、也没有写入中或等选择的撤回在读它的，删掉。ID 大于调用时最大记录 ID 的（之后才建的记录）和名字不是 ID 的不动。
- **锁。** 按工作区真实路径加锁，与持有中的路径相同、在它里面或包含它的都要等，所以嵌套的两个工作区也互斥；比较不分大小写。只在本进程内。
- **副本位置**由 `Config.Copies` 和任务编号推出（`plaincopy.Path`），不读 `task.copy_path`：任务 11 还没定这一列存 `copies/<n>` 还是 `files/`。
- **重启恢复不强行覆盖。** design 写「把已 written 的文件从 before/ 恢复」。这里只恢复工作区内容仍是这次写入版本的文件；重启前后本人又改过的不覆盖，列入 `Unrestored`，基线照样恢复，改动重新出现在待放回清单里。另外对已经写进工作区、还没来得及标 `written` 的文件（写完到标记之间被打断）按哈希同样恢复，所以测试覆盖了三个打断点。
- **不 fsync。** 防的是进程崩溃和重启，不防断电。
- **工作区移除时的冲突选择**被拒（`ErrWorkspaceRemoved`），记录继续等。

## 守护测试

`internal/putback` 的测试用真实 SQLite（`store.Open`）、`task.Store` 的状态转换和 `plaincopy` 建的副本，AI 的改动直接写进 `files/`。`task.` 前缀的在 `internal/task/putbackrecord_test.go`。

| design「数据模型」的放回各行 | 测试函数 |
| --- | --- |
| 并发两次按钮回调和一条「放回」回复只写回一次 | `TestConcurrentDecisionsWriteOnce`（跑 5 轮：只有一个决定生效，一条 `put_back`，钩子数到每个文件只改名或删除一次）；`task.TestChoosePutBackAppliesOnce`（冲突卡片两个按钮加一条回复同时到达，只生效一个选择，重投无效）；任务 2 的 `TestPutBackConcurrentDecisionsApplyOnce` |
| 两个任务改同一文件后并发放回，先到的写回、后到的在这个文件上出现 `conflict` 和冲突卡片 | `TestTwoTasksSameFileLaterOneConflicts`（一个 `done`、一个 `waiting_choice`，`Conflicts` 只有这个文件，工作区里是先到的版本，各自的其他文件都写回） |
| 工作区里改过的文件不被覆盖、出现 `conflict` 记录，其余文件写回 | `TestWorkspaceEditBecomesConflict`（另含：等选择时再放回被拒、「都保留我的」后 `partly_done` 且待放回清单为空）；`TestSafeFileChangedBeforeWriteBecomesConflict`（比较之后、写之前被改的 `safe` 文件改为 `conflict`）；`TestChooseAIBacksUpAgain`（「都用 AI 改的」前又改了一次，撤回给回的是第二次的版本） |
| 符号链接（指向合成凭据文件）、FIFO、`.git/hooks/pre-commit`、`.kiro/hooks/x.json` 列为「没有放回」且工作区里不存在，其余写回 | `TestOnlyRegularFilesArePutBack`（另含 `.kiro/settings`、`.kiro/agents`、`.codex`，原因分 `not_regular`、`protected`）；`TestWorkspaceLinksAreNotFollowed`（工作区里的目录换成指向工作区外的链接、文件换成链接，都不写穿，列为 `workspace`）；plaincopy 的 `TestPutBackable` |
| 写到第 k 个文件时崩溃，重启后工作区逐字节一致、`rolled_back`、放回状态 `offered`；写入出错同样恢复、记 `failed` | `TestCrashMidWriteRollsBackOnRestart`（3 个打断点 × k=1..4 共 12 个子测试：临时文件已在工作区、已改名未标记、已标记；比较内容、权限、文件修改时间和目录结构，待放回清单不变，之后能重新放回）；`TestCrashDuringChosenWriteRollsBack`（选择后写到一半崩溃，冲突卡片之前写的文件也恢复；等选择时重启不动）；`TestWriteErrorRestoresAndFails`（只读目录让第 4 个文件写失败，前 3 个恢复，新建的目录删掉，`failed`、`offered`）；`TestRecoverLeavesFilesChangedAfterTheWrite` |
| 撤回只恢复涉及的文件，之后又改过的进入冲突，无关文件不变 | `TestUndoRestoresOnlyItsFiles`（「都保留现在的」）、`TestUndoChoiceRestoresChangedFile`（「都恢复」） |
| 放回后待放回清单为空、撤回后恢复、放回后 AI 再改同一文件重新出现 | `TestPendingListFollowsPutBackAndUndo`（含「都保留我的」的文件，撤回后同样回到清单） |
| 有进行中或排队中的轮次时拒绝放回（端到端） | `TestPutBackRefusedWhileRoundsPending`（运行中、只剩排队轮次两种，没有 `put_back`，工作区不变） |
| 工作区移除后拒绝放回 | `TestRemovedWorkspaceRefusesPutBackAndUndo`（放回和撤回都拒） |
| `/ws` 之后放回旧任务，写回的是旧任务的工作区 | `TestPutBackWritesTheTasksWorkspace` |

其余：`TestPutBackAndUndoWithoutClone`（注入 `ENOTSUP`，备份和写回都走复制，权限规则，撤回后整棵树一致）、`TestUndoWindowAndBackupCleanup`（引用早于最近一次放回的卡片撤回被拒，7 天后拒绝撤回，备份正好 7 天保留、之后删除，不认识的目录不动）、`TestLocksOverlap`、`task.TestSetPutBackOffer`、`task.TestFinishPutBackSettlesTaskState`（各终态的任务状态、撤回期限、审计内容不含文件名）、`task.TestRequestUndo`、`task.TestPutBackBackupsInUse`；plaincopy 的 `TestCleanupIgnoresDifferencesNotPutBack`。

## 命令和结果

在工作树根目录，代码为最终状态（提交 `8b82eed`），2026-12-07 03:27–03:31，负载约 7（另有 3 个 agent 在跑）：

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -count=1 ./...` | 15 个包 `ok`，3 个没有测试文件（`cmd/agentrelay`、`internal/im`、`internal/im/imtest`）；`internal/putback` 3.4 秒 |
| `go test -count=1 -race ./internal/putback/... ./internal/plaincopy/... ./internal/task/...` | 全部 `ok`（8.3 秒、2.3 秒、13.3 秒） |
| `go test -race -count=10 -run 'Concurrent\|TwoTasks\|Locks\|ChoosePutBack\|PutBackConcurrent' ./internal/putback/ ./internal/task/` | `ok`（16.7 秒、67.3 秒） |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

`internal/secret` 的钥匙串测试已在 `46ffa04` 放到环境变量开关后面，这次全仓测试没有卡住。工具前台跑长命令偶尔拿不到输出，测试都放后台、写日志、以 `END <退出码>` 判定。

## 反证

逐项临时改掉一处、跑对应测试，再 `git checkout -- <文件>` 恢复（脚本和日志在工作区外的临时目录，已不需要）：

| 改掉的东西 | 结果 |
| --- | --- |
| 1. 锁改为不加锁（`lock` 直接返回） | `TestTwoTasksSameFileLaterOneConflicts` 失败：`states done and done, want one done and one waiting for a choice`，后写的覆盖了先写的 |
| 2. 不比较哈希，全部记 `safe` | `TestWorkspaceEditBecomesConflict`（本人改过的 `a.txt` 被写回）、`TestTwoTasksSameFileLaterOneConflicts` 失败 |
| 3. 回滚什么都不做 | `TestCrashMidWriteRollsBackOnRestart` 的子测试失败（工作区与放回前不同，待放回清单少了已写的文件）、`TestWriteErrorRestoresAndFails` 失败 |
| 4. 打开目录不带 `O_NOFOLLOW` | `TestWorkspaceLinksAreNotFollowed` 失败：写穿 `docs` 链接，`docs/new.md` 写进了工作区外的目录 |
| 5. 撤回不比放回后哈希 | `TestUndoRestoresOnlyItsFiles` 失败（之后又改过的文件被覆盖） |
| 6. 写回后不更新 `base/` | `TestPendingListFollowsPutBackAndUndo` 失败 |
| 7. 写前不再核对 | `TestSafeFileChangedBeforeWriteBecomesConflict` 失败（比较之后被改的文件被覆盖） |
| 8. `PutBackable` 只排除 `.git` | `TestOnlyRegularFilesArePutBack` 失败：`.codex/config.toml`、`.kiro/hooks/x.json` 等被写进工作区 |
| 9. `Dirty` 对所有差异为真 | plaincopy 的 `TestCleanupIgnoresDifferencesNotPutBack` 失败：`Dirty = true` |

关键的一条是第 1 条，而且第一版测试没抓住它：钩子原本停在「比较完」，锁去掉后第二个放回也比较完，但它写 `a.txt` 前的再核对发现文件已被第一个改掉，照样记成冲突，测试照样通过。再核对只能看到已经发生的改名，所以把钩子挪到「临时文件已就位、还没改名」：两边都通过了再核对，没有锁时后改名的覆盖先改名的，测试失败；有锁时第二个要等第一个写完才能开始比较。提交 `8b82eed`。

## API 说明（供任务 11、12）

后台建一个 `putback.Service`：`putback.New(store, putback.Config{Copies: <应用数据>/copies, PutBacks: <应用数据>/putbacks})`，和调度器共用同一个 `task.Store`。所有决定都先走 `task` 的条件更新（带平台去重键），`Applied` 为真的那一个调用方再调 `svc.Run(ctx, id)`；`Run` 可以在事件处理的 goroutine 里同步调用，同一工作区的会自己排队。

| 时机 | 调用 | 之后 |
| --- | --- | --- |
| 启动时，回收残留进程之后、接收事件之前 | `svc.Recover(ctx)` | 每个 `Outcome`（`rolled_back`）更新原任务卡片：「放回没完成，已恢复原样，可以重新放回」（撤回记录为撤回没完成）；`Unrestored` 非空时写明这些文件之后又被改过、保持现状 |
| plain 任务每轮结束（任何终态），算卡片文件清单时 | `entries := plaincopy.Diff(copy)`，`store.SetPutBackOffer(ctx, taskID, entries)` | 返回 `offered` 时最新卡片带「放回我的文件夹」「先不放」，`none` 时不带；有放回或撤回在写入、等选择时状态不变，返回的是当前状态（放回进行中为 `requested`），收尾时由 `FinishPutBack` 定 |
| 「放回」按钮、长按回复「放回」、「#n 放回」 | `store.RequestPutBack`（已有）；`Applied` 时 `svc.Run(ctx, r.PutBackID)` | 拒绝和未生效的回复见任务 2 的记录，另加 `ErrPutBackBusy`（撤回在写，「正在撤回，稍后再放回」）；`Run` 的结果见下 |
| 「先不放」 | `store.NotNow`（已有） | — |
| 冲突卡片按钮或回复（「都用 AI 的」「都保留我的」「都恢复」「都保留现在的」） | `store.ChoosePutBack(ctx, task.ChoiceInput{DedupKey, BindingID, PutBackID, Choice: task.ChoiceAI 或 task.ChoiceMine, Source})`；`Applied` 时 `svc.Run(ctx, PutBackID)` | 未生效（`Applied=false`，`State` 不是 `waiting_choice`）回复「已经选过了」；`ErrNotFound`（别的私聊）、`ErrWorkspaceRemoved` 回复原因 |
| 长按回复「撤回」、「#n 撤回」 | `store.RequestUndo(ctx, task.UndoInput{DedupKey, BindingID, TaskID, Source, RoundID: 引用卡片的轮次，#n 时为 0})`；`Applied` 时 `svc.Run(ctx, r.PutBackID)` | 拒绝回复「这次放回已经不能撤回了」加原因：`ErrUndoExpired`（超过 7 天）、`ErrUndoSuperseded`（之后又放回过）、`ErrAlreadyUndone`（已经撤回过）；另有 `ErrNothingToUndo`、`ErrChoicePending`、`ErrPutBackBusy`、`ErrWorkspaceRemoved`、`ErrGitWorkspace`（回复合并命令） |
| 每天一次 | `svc.Cleanup(ctx)` | 7 天前结束的备份被删 |
| 副本清理（`plaincopy.Cleanup`）的 `UndoOpen` | 任务有 `kind='put_back' AND state='done' AND undo_deadline >= now` 且没有 `done` 的撤回指向它 | 这个查询这次没有包成函数，任务 11 需要时加在 `task` 里 |

`Run` 返回的 `Outcome`：

- `State=done`：任务卡片改为几点已放回（撤回为几点已撤回）；`Written` 是写回（撤回时为恢复）的文件，`Kept` 是保留本人版本的文件；`Held` 是「没有放回」（撤回时「没有恢复」）的文件和原因：`not_regular` 符号链接、特殊文件、目录和文件互换，`protected` 在 `.git`、`.kiro/hooks`、`.kiro/settings`、`.kiro/agents`、`.codex` 下，`workspace` 工作区里这条路径经过符号链接或不是普通文件。`TaskState` 为 `done`、`partly_done` 或 `offered`。
- `State=waiting_choice`：另发冲突卡片，数据是 `ID`（按钮回调带 `put_back_id` 和 `ai`/`mine`）、`Kind`（`put_back` 用「都用 AI 改的」「都保留我的」，`undo` 用「都恢复」「都保留现在的」）、`Conflicts[]{Path, Change, Exists, ModTime}`（超过 5 个时卡片只显示数量；`ModTime` 是「在电脑上被改的时间」，`Exists=false` 表示本人删掉了它）。卡片 ID 写回 `put_back.conflict_card_id` 的函数没有做（任务 12 建卡片时加）。已经写回的 `Written` 和 `Held` 同样上任务卡片。重启后冲突卡片继续有效，对这条记录再调 `Run` 只返回当前的冲突清单。
- `State=failed`：写入出错，已恢复；`Cause` 是原因，`TaskState=offered`，卡片提示可以重新放回。这时 `Run` 的 `error` 为 nil。
- `error` 非 nil：记录没能收尾（数据库错误、恢复也失败），停在 `writing`，下次启动 `Recover` 处理；卡片可以写「放回出了问题，回到电脑看一下」。

审计 `put_back_choice`、`put_back_done`、`put_back_rolled_back`、`undo_done` 已由 `task` 在状态转换里写，调用方不用再写。

## 对规格的影响

按要求没改 design 和 requirements，以下留给主人确认后写回 design（括号里是对应的节）：

1. （「放回（R5.10）」步骤 2）备份目录加 `putbacks/<id>/after/`：比较时暂存 `files/` 里的 AI 版本，写回、「都用 AI 改的」和更新基线都用它，理由见「自定的细节」第一条。
2. （同节步骤 1）工作区已与 AI 的版本一致也记 `safe`，不发冲突卡片。
3. （同节步骤 3）写每个文件前再核对一次工作区，比较之后被改的改为 `conflict`；工作区一侧路径经过符号链接或不是普通文件的，列为「没有放回」，不进冲突。
4. （同节步骤 4）冲突选择后记录从 `waiting_choice` 回到 `writing`，写完为 `done`；这期间重启按 `writing` 恢复整条记录。design 的状态行可写为 `writing → waiting_choice → writing → done`。
5. （「撤回」）撤回也处理「都保留我的」的文件，只恢复它们的基线，使撤回后的清单与放回前一致；撤回的拒绝原因增加「已经撤回过」，「之后又有新放回」按引用卡片的轮次早于最近一次放回判断，回滚和失败的放回不算新放回；进行中的轮次不挡撤回。
6. （「中途重启」）恢复时只覆盖内容仍是这次写入版本的文件，之后又被改过的保持现状并在卡片上说明；基线对所有登记的文件都恢复。写回新文件时建的目录，恢复后为空的一并删除。
7. （「状态」放回状态）写明 `offered` 由每轮结束时的待放回清单决定（有可放回条目为 `offered`，否则 `none`，覆盖 `not_now`、`done`、`partly_done`），放回或撤回进行中不变；撤回恢复了文件后为 `offered`；放回进行中又有轮次结束时，放回收尾为 `offered`。
8. （「数据模型」`put_back_file`）撤回记录的三个哈希含义：基线列存放回后的版本（撤回期望的现状），放回前、放回后为撤回前的现状和要恢复的版本。`put_back.done_at` 在 `rolled_back`、`failed` 时也写，作为结束时间。
9. （「审计」）事件的 `target` 格式 `<put_back|undo> files=<n> conflicts=<m>`；撤回请求本身不单独记事件。
10. （「放回」互斥）实现为按真实路径、包含关系也互斥（嵌套的工作区），不分大小写。
11. （「放回」）已知限制：只防进程崩溃，不防断电（不 fsync）；临时文件名 `.agentrelay-putback-<id>.tmp`，写在被写文件的同一目录。

## 没做完和阻塞

- 没改 tasks.md，任务 6 未勾选。
- 冲突卡片 ID（`put_back.conflict_card_id`）、副本清理用的 `UndoOpen` 查询没有做，留给任务 11、12。
- 卡片和回复文案、按钮回调的解析属于任务 11、12，这里只给数据。

## 提交

- `4c927c0` plaincopy: keep Kiro and Codex configuration out of put-back; clean copies whose only differences are never put back
- `620a424` task: put-back record transitions, conflict choice, undo decision and the offer at round end
- `61e672c` putback: write a plain task's changes back with backups, conflicts, undo and rollback after a restart
- `8b82eed` putback: hold the lock test at the rename the pre-write check cannot see; test the pre-write check
- 之后一个提交加入本记录。
