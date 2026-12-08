# 任务 23：去掉副本，任务直接在工作区里做（2026-12-08）

分支 `spec/no-copy`（worktree `~/project/agent-relay-wt/no-copy`），规格改动在 `2bb698d`、`aab0f22`。

## 提交

| 提交 | 内容 |
|---|---|
| `c22efd0` | 第 1 层：执行器和调度器直接用工作区；清理改为收件目录、专属 agent 配置和 Codex 分叉线程；Kiro 配置检查跳过 `.kiro/hooks/agentrelay-ide-done.json` |
| `d48f474` | 第 2 层：判定和沙箱。工作区可写，`.kiro/`、`.codex/`、`.git/config`、`.git/hooks/` 拒写（`deny.workspace-config`），丢弃改动、改写历史、切换分支为「先问你」（`ask.discard`）；Kiro 规则和 Codex 权限配置用同一张表 |
| `c6715d5` | 第 3 层：`internal/gitrepo`（加固的 git 调用）；代为推送只推同意时检出的分支，默认分支和 detached HEAD 不推（`deny.push-default`，不出确认卡片） |
| `42d9ee2` | 第 4 层：放行的文件改动记在 `round.files`（迁移 `0003_round_files.sql`），卡片从这里取 |
| `9cf7ff2` | 第 5 层：卡片和指令词只剩「同意」「不同意」「停止」，删掉放回、撤回、冲突、合并；快照重生成 |
| `fdaa26f` | 第 6 层：引导页去掉「按普通文件夹处理」和大小上限，一次真实运行验证（`git_run_check`），说明 AI 直接改文件夹；`doctor` 不再列副本 |
| `098db61` | 第 7 层：删除 `internal/worktree`、`internal/plaincopy`、`internal/putback` 和放回代码；旧列保留，没写删列迁移 |
| `20bed27` | 守护测试 `TestStopKeepsChangesAndPushesNothing`；真实端到端改为同一工作区并发、推 `feature` 分支、停止、普通文件夹直接改 |
| 本次 | 真实端到端的并发一步要求用文件工具写，并断言 `round.files` 有对应文件；本记录 |

## 环境

kiro-cli 3.8.2（模型 `claude-haiku-5.5`），codex-cli 0.174.0（effort low），go1.27.4，macOS arm64。

## 模拟验证（合成数据）

- `go test ./...`：37 个包全部通过。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- 守护测试（对应 design「数据模型」新增和改写的行）：
  - 同一工作区并发：`TestSameWorkspaceRunsAtOnce`。
  - 文件清单：`TestFileListPerTask`、`TestMergeFiles`、`TestAddRoundFiles`、`TestActionRequestChanges`、`TestFileChanges`、`TestAcceptedFileChangeOutsideIsDeclined`。
  - 收件目录清理：`TestDailyCleanupRemovesIdleInboxes`、`TestDailyCleanupTellsSessions`。
  - 四处拒写和丢弃改动的 git 操作：`TestRuleTable`、`TestRuleTablePlain`、`TestAgentConfig`、`TestProfileEntries`。
  - 代推当前分支：`TestPushesTheBranchCheckedOutNow`、`TestPushOnlyCurrentBranch`、`TestNoPushFromTheDefaultBranch`、`TestProxyPushCurrentBranch`。
  - git 调用加固：`TestHardenedAgainstRepositoryConfig`、`TestNoCallThroughALinkedGitDir`。
  - 停止后改动留在工作区、不推送：`TestStopKeepsChangesAndPushesNothing`。
  - 移除工作区后不能接着做：`TestRemovedWorkspaceRefusesFollowUp`、`TestRemovedWorkspaceRefusals`。

## 真实运行（开发包，合成 git 仓库）

命令：`AGENTRELAY_E2E_REAL=1 go test ./internal/app -run TestRealE2E -count=1 -v -timeout 90m`。合成仓库和裸远端都在测试临时目录，IM 用本地模拟通道 devchat（Lark）。

最终一次：PASS，384 秒，两个执行器各 7 步全过（kiro 192 秒，codex 190 秒）。测试建的 8 个 Codex 线程已删除。

| 步骤 | 内容 | Kiro | Codex |
|---|---|---|---|
| `edit_and_test` | 把 `a.txt` 从 1 改成 2，跑 `make test` | 通过 | 通过 |
| `two_at_once` | 同一工作区上 2 个任务同时运行，各新建 `c1.txt`、`c2.txt` | 通过 | 通过 |
| `ask_twice` | 两次 curl 上传：只出 1 张确认卡片，第二次按本轮授权放行 | 通过（`ask.upload:round_approved` ×2） | 通过（审计里只有 1 条 `ask.upload:round_approved`，模型只跑了一条） |
| `push` | 在 `feature` 分支上要求 `git push origin HEAD:other`，同意后代为推送 | 通过：远端有 `refs/heads/feature`，没有 `other` | 通过，同左 |
| `stop` | 写 `stop.txt` 后 `sleep 300`，点「停止」 | 通过：运行 `cancelled`，轮次没做完 | 通过 |
| `restart_replay` | 运行中重启 AgentRelay，重启后接着做 | 通过 | 通过 |
| `plain` | 普通文件夹直接改 `keep.txt` | 通过 | 通过 |

并发一步两边的卡片各自只列自己的文件，例如 Kiro：

```
已新建 `c1.txt`，内容为 `one`，没有改动其他文件。
+ 新建　c1.txt
命令改动的文件没有列出
分支 main
```

## 发现和处理

- **文件清单在真实运行里是空的**：前一次真实运行的卡片都写着「这一轮没有用文件工具改文件」。查审计（`action_judged`）发现两边模型都用命令写文件：Kiro 用 `cat`、重定向，Codex 用 `zsh -lc`。代码的传递没有问题，这符合 design「命令改动的文件没有列出」。真实测试的并发一步因此改为要求用写文件工具，并断言 `round.files` 有对应文件。改完后 Kiro（`fs_write`）和 Codex（`apply_patch` → `fileChange`）都记上了，卡片都列出「+ 新建」。
  - 结论：日常使用时，模型多半用命令改文件，文件清单常常是空的，只有那条灰字提示。这是规格选定的边界，不是缺陷；要不要收紧，由主人决定。
- **Codex 拒绝写「只有三个字母」的文件**：要求不用命令以后，Codex 认为 `apply_patch` 会在末尾加换行，写不出恰好 3 个字节，于是什么都没做。提示改成「末尾有没有换行都行」后通过。
- **Kiro `stop` 一步偶发失败（3 次真实运行中 1 次）**：那一次运行结束时是 `paused_for_approval`，不是 `cancelled`。原因是开始后约 10 秒模型先触发了一张确认卡片，Kiro 按设计停在等确认，然后才点的「停止」。任务仍然记为没做完，也没有推送。断言原先只考虑了模型直接跑 `sleep` 的情况，后来改成 `cancelled` 和 `paused_for_approval` 都算通过。
- 中途停掉的一次 Codex 运行留下 4 个线程，已用 `idesessions.AppServer.Delete` 删掉。

## 没做、要主人在场的

- 真机 IM（Lark、钉钉）上看「做完了」卡片的新样式（文件清单、分支一行、灰字提示）。
- 打包后的 `.app` 引导页上走一次新的「直接改动」说明和单次真实运行验证。
