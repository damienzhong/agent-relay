# 任务 2、3、4 验证记录（2026-12-06）

三项任务都只有模拟测试，没有真机联调项。测试数据全部为合成数据，仓库和数据库建在 `t.TempDir()`。

## 任务 2 数据模型和状态转换

- 代码：`internal/store`（`PRAGMA user_version` 版本化迁移，`migrations/0001_init.sql` 建 14 张表；DSN 加 `_txlock=immediate`），`internal/task`。
- `_txlock=immediate` 的反证：去掉后 `TestConcurrentReadThenWriteTransactions` 报 `database is locked (517)`，加回后通过。
- 守护测试与测试函数：

  | 守护项 | 测试 |
  | --- | --- |
  | 两次领取只成功一次 | `TestClaimConcurrentOnlyOneSucceeds` |
  | 运行中插不进第二个运行或轮次 | `TestSecondPendingRunRejectedWhileRunning`、`TestFollowUpWhileRunningIsRefused`、`store.TestRunPartialUniqueIndex`、`store.TestRoundPartialUniqueIndex` |
  | 确认并发决定只生效一次 | `TestCodexConcurrentDecisionsApplyOnceAndReplyOnce`、`TestKiroConcurrentDecisionsOneContinuation`、`TestKiroPauseThenDecision`、`TestKiroDecisionBeforePause`、`TestKiroDecisionRacesPause` |
  | 放行凭证只用一次 | `TestGrantUsedOnce` |
  | 编号和分支名并发唯一（50 个） | `TestConcurrentNewTasksNumbersAndBranches` |
  | 重复入站事件不新建、不重复决定；暂停期间的拒绝在恢复后重投仍是拒绝 | `TestDuplicateMessageCreatesOneTask`、`TestDuplicateCallbackDecidesOnce`、`TestIntakePausedRefusalSurvivesResume` |
  | 运行 20 + 等确认 40 + 运行 5 分钟不超时 | `TestClockExcludesApprovalWaitCodex`、`TestClockExcludesApprovalWaitKiro` |
  | 重启：running 记中断、旧确认无效、pending 只启动一次 | `TestRecoverAfterRestart` |

- 命令和结果：`go vet ./internal/store/... ./internal/task/...` 通过；`go test -race -count=20 ./internal/store/... ./internal/task/...` PASS（106 秒）。
- 留给后续任务的设计缺口：
  - Kiro 运行没有以 `paused_for_approval` 结束、确认仍待定时，确认会挂到超时；确认卡片如何更新留给任务 7、8。
  - 重启时 `pending` 运行的绑定或执行器配置失效，design 要求记 `not_done`，原因值未定义；目前只把 `pending` 列表交给调用方，失效判断在任务 8 实现。
  - Kiro 在原运行未结束时被决定，轮次当即回到 `running`，计时会多算到 kiro-cli 退出的几秒。

## 任务 3 动作分级和本机规则

- 代码：`internal/policy`。新增依赖 `mvdan.cc/sh/v3 v3.15.0`（连带 `golang.org/x/sys` 0.49 → 0.50）、`github.com/BurntSushi/toml v1.6.0`。
- 守护测试：`TestRuleTable`（规则表逐行命中和不命中）、`command_test.go`（复合命令、管道、子 shell、两层 `bash -c`、内联脚本、解析失败）、`rules_test.go`（`git push` 降级使整个文件被拒绝，`go test` 升级生效）、`legacy_test.go`（旧桥接 `pretool_guard.py` 的拦截场景改写为合成用例，全部不低于「先问你」）。
- 有意比旧桥接宽的一处：读 `/etc`、`/usr`、`~/.kiro/settings` 等非凭据位置按 design 直接做（`TestLegacyReadsNowAllowed`）。
- 合并后审查改动（提交 `94da5b4`，已同步改 design）：
  - 其他任务的 worktree 原来读放行、写先问你，与沙箱「应用数据目录除本任务 worktree 外不可读」不一致，改为读写都「不做」。
  - Codex `item/permissions/requestApproval` 原来按「先问你」，同意后会真的放宽沙箱，与「同意过的动作仍在沙箱内执行」矛盾，改为一律「不做」。
- 已知漏判（由沙箱兜底或留待后续）：写进脚本再执行的操作；`tar`、`unzip`、`go build -o`、`patch` 的写入目标；`kill` 后台进程；`curl -X POST` 改远端服务；`if`、循环里的 `cd` 使之后 cwd 未知（按先问你）；整句判定只认明确短语。
- 命令和结果：`go vet ./internal/policy/...` 通过；`go test ./internal/policy/...` PASS。

## 任务 4 worktree 管理

- 代码：`internal/worktree`，只调用 `git`，不引入依赖。
- 与 design 的差异（已同步改 design「结束时统计」）：改动统计用临时 index 加 `git add -A` 计入未跟踪新文件，不动真实 index；`status` 用 `--no-optional-locks --untracked-files=normal`；所有调用设 `LC_ALL=C`。
- 守护测试：`TestStopKeepsBranchAndChanges`（含本地 bare 远端 refs 不变）、`TestRoundStats`（含未跟踪文件，真实 index 哈希不变）、`TestCleanupRemovesOnlyCleanExpired`、`TestRestore`（`ErrBranchGone`、从分支重建）、`TestUserWorkdirUnchanged`（用户在非默认分支、有暂存、未暂存和未跟踪改动）、`TestConcurrentCreate`（8 个并发；去掉互斥时实测失败）、`TestSlug`、`TestBranchName`。
- 命令和结果：`go vet ./internal/worktree/...` 通过；`go test -race ./internal/worktree/...` PASS。
- 待定：AgentRelay 自己的 `worktree add` 会运行用户仓库的 `post-checkout` 钩子，design 未规定是否禁用；`Cleanup` 跳过已不存在的目录，调用方需自行记为已清理。

## 合并后的整体验证

- 三个分支 `v3/task2-datamodel`、`v3/task3-policy`、`v3/task4-worktree` 以 `--no-ff` 合入 `spec/write-mode-v3`，无冲突。
- `gofmt -l internal cmd` 无输出；`go vet ./...` 通过；`go test -race -count=1 ./...` 全部 10 个包 PASS（审查改动前后各跑一次）。
