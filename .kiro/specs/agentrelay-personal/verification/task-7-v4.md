# 任务 7（v4）验证记录（2026-12-07，无人值守）

只有模拟测试，没有真机联调项：真实 Kiro、Codex 的运行在任务 8、9。夹具进程是 `/bin/sh`、`perl`、`sleep`、`/usr/bin/env`、`git`，标记带测试进程 PID 和测试名，测试结束时按标记清理；测试数据全部合成，目录都在 `t.TempDir()`。

提交（分支 `v4/task7-executor`，从 `spec/write-mode-v3` 的 `bc7eb2a` 开出，落后 main 0 个提交）：

- `4a9a043` proc：受管进程树查询、父进程链、可执行文件真实路径
- `a106fe5` proc、codex 测试：夹具标记带测试进程 PID
- `78a4cce` executor：新接口、进程环境和 `GIT_CONFIG_GLOBAL` 文件、夹具；旧路径编译适配
- `2e029f9` executor：测试命令识别

## 改了什么

- **`internal/executor` 接口**（`executor.go`）
  - `Request`：`Task`、`Run`、`CopyPath`（取代 `Worktree`）、`Kind`（`WorkspaceGit`、`WorkspacePlain`）、`Inbox`、`SessionID`、`Prompt`、`Env`（见下）、`Model`、`Effort`。
  - `Callbacks`：`Started` 不变；`Step`；新增 `Output`（每行 stream-json 或每条 app-server 通知调用一次）；`Judge` 改为返回 `Judgement{Verdict, Message, Paused}`。辅助方法 `OnStarted`、`OnStep`、`OnOutput`、`OnJudge`。`OnJudge` 在没设置 `Judge` 时返回 `Decline`，把未知的 `Verdict` 当 `Decline`，`Paused` 只随 `Decline` 保留。
  - `ActionRequest.Fingerprint` 的注释改为只用于审计和日志对照，不再用于放行。
  - `Result`：`Outcome`、`SessionID`、`Reply`（最终回复全文，取代 `Conclusion`）、`Test`、`ErrorCode`、`NeedsOwner`（`OwnerReason`，取代布尔值）、`Credits`、`Undelivered`。
  - `OwnerReason` 常量：`LoginExpired`、`VersionUnverified`、`GuardSelfcheckFailed`、`ConfigCheckFailed`、`DependencyMissing`，取值与 `setup_profile` 的暂停原因一致。
  - `TestResult` 去掉没人用的用例数，只留 `Command` 和 `ExitCode`；新增 `ExitUnknown = -1`。
- **进程环境**（`env.go`）：`Env{Path, Home, User, TmpDir, Lang, DataDir, ObjectDir}` 是两个执行器共用的部分；`Request.KiroEnv(kiroHome, guardSocket)` 和 `Request.CodexEnv(codexHome)` 返回进程的完整环境（按名字排序），只含 `PATH`、`HOME`、`USER`、`TMPDIR`、`LANG`、`GIT_CONFIG_GLOBAL`、`GIT_OBJECT_DIRECTORY`（只在设了 `ObjectDir` 时）、`KIRO_HOME` 或 `CODEX_HOME`、6 个缓存变量，Kiro 另有 `AGENTRELAY_TASK`、`AGENTRELAY_RUN`、`AGENTRELAY_SOCKET`；不读调用进程的环境，空字段不输出。`CacheDir(dataDir)` 为 `<数据目录>/cache`，`GitConfigPath(dataDir)` 为 `<数据目录>/gitconfig`；`GitConfig(home)` 生成文件内容，`WriteGitConfig(dataDir, home)` 以 0600 原子写入。
- **测试命令识别**（`testcmd.go`）：`RecognizeTest(command, exitCode) *TestResult`，用 `mvdan.cc/sh/v3/syntax` 解析（bash 失败再试 zsh，与 `Policy` 一致），取最后一条测试命令；整条命令的退出码不是它的时，`ExitCode` 为 `ExitUnknown`。
- **`internal/proc`**：保留 `Group`、`Tracker` 和回收逻辑。`Tracker` 从 `Track` 起登记到包内的表，`Reap` 确认全部退出后注销；`Start` 同步记下领头进程的启动时间。新增 `Managed(pid)`、`ParentChain(pid) []Process`、`ExecutablePath(pid)`（`exe_darwin.go`，用 `golang.org/x/sys/unix.SysctlRaw("kern.procargs2", pid)`，不用 cgo）。`go.mod` 里 `golang.org/x/sys v0.50.0` 由 indirect 移到直接依赖（`go mod tidy` 只改了这一行）。
- **`executortest`**：默认行为改为一次 `Output`、一步 `reading`、`Succeeded`，`Reply` 为「ID: prompt」。新增 `Plan{Err, Steps, Actions, Block, Result}`：动作按顺序交给 `Judge`，`Paused` 的结论结束为 `PausedForApproval`，`Cancel` 结束为 `Cancelled`，`Block` 等到 ctx 取消；`Judged()` 返回每个动作得到的 `Judgement`。`Script` 保留，用于 `Plan` 覆盖不到的流程。
- **旧路径只做编译适配，行为不变**：`internal/relay`、`internal/core`、`internal/executor/codex`（exec）把 `Worktree` 改为 `CopyPath`、`Conclusion` 改为 `Reply`；旧 Codex 不调用 `Output`，环境仍是 `codex.Env`。`cmd/agentrelay` 没有改动。
- **测试辅助**：`internal/proc` 和旧 Codex 测试的夹具标记原来只有测试名。别的 worktree 同时跑同一组测试时，各自结束时的 `pkill -f <标记>` 会杀掉对方的夹具，所以标记加上测试进程 PID。`proc_test.go` 的 `waitDetached` 原来用不锚定的 `pgrep -f`，领头进程的脚本里也有标记，所以它没有真正等到脱离进程组的子进程；改为只匹配 argv[0]。

## 规格没写、本任务自己定的细节

1. **结论的取值。** `Outcome` 的取值就是 design 的运行状态（`succeeded`、`failed`、`cancelled`、`interrupted`、`paused_for_approval`），调度器原样写进 `run.state`；任务描述里的 `done` 对应 `succeeded`。`timed_out` 交给调度器判定：30 分钟没有输出和 6 小时总时长都由调度器计时，它为此取消 ctx 时自己知道原因，执行器照常返回 `Cancelled`。
2. **`Judgement.Paused`。** 只有 `Verdict` 和 `Message` 时，Kiro 执行器分不清「不做」和「先问你」（两者都是拦截），没法报 `PausedForApproval`。所以加一个字段：调度器的 Judge 对 Kiro 的「先问你」返回 `Decline`、`Paused` 和要求结束这一轮的话，Kiro 运行正常结束时报 `PausedForApproval`。Codex 的「先问你」阻塞到决定，不用它。
3. **`Result.Undelivered`。** 代为推送在调度器的 Judge 里由 `PushProxy` 完成，结果在 `proxy_action`，执行器只拿到要告诉模型的话。Codex 的 `turn/steer` 失败时，这句话放进 `Undelivered`，调度器放进这个任务下一轮的 prompt（design「Codex 执行器」）。
4. **测试结果不明。** `go test ./... 2>&1 | tail -20` 这类命令的退出码是 `tail` 的，照搬会把失败显示成通过。规则：测试命令位于整条命令的末尾（`&&`、`||`、`|` 的右边，子 shell、`{ }`、`time`、`bash -c` 里的末尾）时用整条命令的退出码；后面还有 `;`、`|`、`||`、`&&` 接的其他命令，或者在 `if`、循环、后台、`!` 里时，`ExitCode` 为 `ExitUnknown`。`go build && go test` 编译失败时测试没有跑，按没通过报告。
5. **识别的程序。** `go test`、`npm test`（含 `npm t`）、`npm run test`（含 `test:*` 脚本）、`pnpm test`、`pnpm run test`、`yarn test`、`yarn run test`、`bun test`、`bun run test`、`pytest`、`python -m pytest`、`python -m unittest`、`make test`（目标里有 `test`）、`cargo test`、`jest`、`vitest`、`mocha`；剥掉的外壳有赋值前缀、`env`、`command`、`exec`、`nohup`、`time`、`nice`、`timeout`、`npx`、`uv run`、`poetry run`、`bash -c`/`sh -c`/`zsh -c`（最多 4 层）。`Command` 是固定标签，不含参数和路径。
6. **环境细节。** `LANG` 没有记录时用 `en_US.UTF-8`，因为 launchd 起的后台没有 `LANG`，非 ASCII 文件名需要 UTF-8。缓存目录为 `cache/go-build`、`cache/go-mod`、`cache/npm`、`cache/pip`、`cache/yarn`、`cache/cargo`。`AGENTRELAY_*` 只给 Kiro，Codex 没有钩子，不把 `guard.sock` 的路径交给它。环境由结构体经两个方法生成，执行器没有办法往里加别的变量。
7. **`GIT_CONFIG_GLOBAL` 文件。** `[include]` 写在最前，`gc.auto = 0`、`maintenance.auto = false` 写在后面，git 以后出现的为准，所以用户 `~/.gitconfig` 里设了 `gc.auto` 也不生效。`include.path` 用绝对路径并加引号转义，路径里有空格、引号、`#` 都能读到。
8. **`Managed` 的范围。** 受管进程树的根、根活着时它进程组里的进程、`Tracker` 记录过且启动时间一致的子孙进程，以及沿父进程链能到达这些进程的进程。都用 PID 加启动时间认，PID 被复用不会误判。`Reap` 留下没确认退出的进程时，这棵树一直算受管。
9. **`ExecutablePath` 的取法。** 见下面「为选方案做的探针」：`ps` 的 `comm`、`args` 取的是 argv[0]，可以伪造；Go 的 `syscall.Syscall6` 在 arm64 上调不通 `proc_info`；`lsof` 能拿到内核记录的路径，但太慢；最后用 `kern.procargs2` 里的 execve 路径再解析符号链接，相对路径返回错误。

## 守护测试

| 守护 | 测试函数 |
| --- | --- |
| 进程环境里只有列出的变量，父进程里的合成 `PROBE_SECRET_XYZ` 不在子进程环境里（Kiro、Codex 各测 git 和 plain 两种；先证明继承环境的子进程能看到它） | `internal/executor` `TestEnvHasOnlyListedVariables` |
| `GIT_CONFIG_GLOBAL` 文件内容逐字正确、权限 0600、没有残留临时文件；`git config` 实际读到 include 的 `user.name`、`gc.auto` 为 0（用户的 `~/.gitconfig` 设了 6700）、`maintenance.auto` 为 false；家目录名含空格、引号和 `#` | `TestGitConfigFile` |
| 测试命令识别：复合命令取最后一条，不是测试的命令不识别，退出码不属于测试命令时为不明；嵌套超过 4 层不解析 | `TestRecognizeTest`、`TestRecognizeTestDepthLimit` |
| `Judge` 未设置时为 `Decline`；未知结论按 `Decline`；`Paused` 只随 `Decline` | `TestMissingJudgeDeclines`、`TestJudgementIsNormalized`，夹具侧 `executortest` `TestPlanWithoutJudge` |
| `proc` 判定已脱离进程组、被 launchd 收养的孙进程属于受管进程树（先断言它的父进程是 1、进程组不是执行器的），执行器和组内子进程也属于；无关进程、测试进程本身（执行器的父进程）、launchd 不属于；回收后不再算受管 | `internal/proc` `TestManagedCoversDetachedGrandchild` |
| PID 相同但启动时间不同的进程不算受管 | `TestManagedChecksStartTime` |
| 父进程链逐级相连、到 launchd 为止，启动时间与 `StartTime` 一致 | `TestParentChainReachesLaunchd` |
| 可执行文件路径不受 argv[0] 影响、符号链接被解析 | `TestExecutablePath` |
| 原有回收测试保留 | `TestFixtureSurvivesGroupKill`、`TestStopReapsDetachedDescendants`、`TestWaitReapsAfterNaturalExit`、`TestStopEscalatesToSIGKILL`、`TestStopAfterExitOnlyReaps`、`TestStartedAtComesFromPS`、`TestParseStart`；旧 Codex `TestCancelReapsDetachedChildren` |
| 夹具能驱动 Judge 的各种结论、Output、暂停、阻塞和结果字段 | `executortest` `TestDefaultPlan`、`TestPlanPausesForApproval`、`TestPlanCancelVerdictStops`、`TestPlanBlocksUntilCancelled`、`TestPlanResultAndErr`；`internal/executor` `TestStartedErrorAbortsRun`、`TestScriptSeesCallbacks` |

## 命令和结果

最终一轮在 `2e029f9` 上运行（机器负载约 12），`HOME=/Users/chenpanyu`（原因见「环境问题」）：

- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 ./...`：全部 `ok`（core、executor、executor/codex、executor/executortest、im/dingtalk、policy、proc、relay、secret、snapshot、store、task、worktree）。
- `go test -count=1 -race ./internal/executor/... ./internal/proc/...`：PASS。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- 开发中另跑过 `go test -count=3 -race ./internal/proc/`：PASS，结束后没有残留的夹具进程。

## 反证

每项临时改一处代码，只跑对应测试，看到失败后用 `git checkout` 恢复，恢复后 `git status` 干净。

- `Tracker.reap` 开头加 `return nil`（关闭回收）：`TestStopReapsDetachedDescendants`、`TestWaitReapsAfterNaturalExit`、`TestStopEscalatesToSIGKILL` 失败（`detached child left running`）。
- `owns` 里去掉「`Tracker` 记录过」这一条：`TestManagedCoversDetachedGrandchild` 失败（`Managed(detached grandchild …) = false; want true`），`TestManagedChecksStartTime` 失败。说明孙进程只靠记录才能认出来，父进程链和进程组都到不了执行器。
- `Env.shared` 先拷入 `os.Environ()`：`TestEnvHasOnlyListedVariables` 四种组合都失败，多出几十个变量，其中有 `PROBE_SECRET_XYZ`，也有 `SSH_AUTH_SOCK`、`GIT_ASKPASS`、`VSCODE_GIT_ASKPASS_*` 这类会让 AI 拿到本机能力的变量。
- `GitConfig` 把 `[include]` 移到最后：`TestGitConfigFile` 失败（内容比对）。
- `OnJudge` 在没设置 `Judge` 时返回 `Accept`：`TestMissingJudgeDeclines` 失败。
- `RecognizeTest` 去掉「不在末尾时为 `ExitUnknown`」：`TestRecognizeTest` 中管道、`;`、`||`、`&&`、`!`、后台、`if`、循环的 11 个用例失败。

## 为选方案做的探针

在工作区外的 `/tmp/ar-probe-pidpath` 做，已删除。

- `ps -o comm=` 取的是 argv[0]：`exec -a /fake/agentrelay /bin/sleep 3` 显示 `/fake/agentrelay`；经符号链接启动时显示截断成 16 个字符的链接路径。不能用来认程序。
- Go 的 `syscall.Syscall6(336 /* proc_info */, 2, pid, 11 /* PROC_PIDPATHINFO */, …)` 返回成功，但缓冲区是空的（自身、伪造 argv[0] 的进程、launchd 都是空串）。Go 在 darwin 上经 libc 的 `syscall()` 转发，arm64 的可变参数要放在栈上，参数传错了。没有 cgo 时要调 `proc_pidpath` 需要 purego 一类的办法。
- `kern.procargs2`（`unix.SysctlRaw`）：伪造 argv[0] 改不了它（显示 `/bin/sleep`）；经符号链接启动时是链接路径，解析后为 `/bin/sleep`；从相对路径启动时是相对路径（`./probe`）；PID 1 返回 `EINVAL`。
- `lsof -a -p <pid> -d txt -Fn`：给出内核记录的真实路径，但在当时的负载下每次要 80–760 毫秒。
- 进程能不能改写自己参数区里的这份 execve 路径：写了一个 C 探针在 argv[0] 前后找这份路径，argv[0] 之前 4KB 内没有找到，向后扫描时越界退出。没有测出结论，记为未实测。

## 环境问题和实际阻塞

- 工具 shell 是几个会话共用的，会话中途 `HOME` 变成了别的会话的探针目录 `/tmp/ar-probe3.FsnJCE/home`（`dscl` 记录的家目录是 `/Users/chenpanyu`）。这时 `security` 找不到默认钥匙串，`internal/secret` 的 `TestRoundTrip` 卡在 SecurityAgent 的弹窗上，`go test ./...` 停住；Go 的模块缓存也落到那个目录，所以日志里一直有 `go: downloading`。这与本任务的改动无关。我结束了自己那次卡住的测试进程，在验证脚本里设回 `HOME=/Users/chenpanyu` 重跑，结果见上。别的会话的 `secret.test` 也卡在同一个弹窗上，那些进程不是我的，没有动。
- 开发中第一次做 proc 反证时，我用 `pkill -9 -f agentrelay-proc-` 清理夹具。这个模式也会匹配别的 worktree 同时在跑的 proc 夹具，可能让它们的那次测试失败。之后的清理都只针对自己的进程，夹具标记也已加上测试进程 PID。

## 接口说明（供任务 8、9、11）

### 调度器（任务 11）

1. **组装 `Request`。** `Task` 为编号，`Run` 为 `run.id`，`CopyPath` 为任务副本，`Kind` 取自 `workspace.kind`，`Inbox` 为 `inbox/<编号>/`，`SessionID` 取 `task` 上记的会话（确认后继续和重放用原会话），`Prompt` 为 `round.prompt`（确认后继续、重放时按 design 加前缀），`Model`、`Effort` 取自 `executor_profile`。`Env.Path` 为工作区记录的 `PATH`，`Home`、`User` 为本人，`TmpDir` 为临时目录的真实路径，`DataDir` 为应用数据目录，`ObjectDir` 只在 git 工作区填 `objects/<编号>`。后台启动时（或每轮前）调用一次 `executor.WriteGitConfig(DataDir, Home)`。
2. **`Started`**：用条件更新领取，把 PID 和进程启动时间写进 `run`；返回错误，执行器就停掉进程并原样返回这个错误。
3. **`Output`**：更新 `round.last_output_at`，可以节流写库。**`Step`**：更新任务卡片的最近 4 步。
4. **`Judge`**：按 design「确认请求」处理，`ctx` 被取消（停止）时返回 `Cancel`。
   - 直接做：`Accept`。
   - 不做：`Decline`，`Message` 为「这一步不能做：<原因>。不要换写法绕过，继续其余工作，并在结果里说明」。
   - 本轮已放行：`Accept`。推送和开 PR 先交给 `PushProxy`，再返回 `Decline`，`Message` 为代为执行的结果（Kiro 用「AgentRelay 已代为执行：<结果>。不要自己再执行这一步，继续其余工作」）。
   - Codex 的「先问你」：已有待确认请求时让这次调用等着，前一个决定后重新判定；否则建确认请求，阻塞到决定，返回 `Accept`、`Decline` 或 `Cancel`。调用等着的整段时间里，`active_ms` 和无输出计时都暂停。
   - Kiro 的「先问你」：建确认请求（或发现已有一个）后立即返回 `Decline`、`Paused`，`Message` 为 design 里要求结束这一轮的两种说法之一。
5. **计时。** 30 分钟没有 `Output` 或总时长超过 6 小时，就取消 ctx 并自己记下原因；`Run` 返回 `Cancelled` 后，运行记 `timed_out`，轮次记 `not_done(timed_out)`。
6. **按 `Result` 落状态。**
   - `Succeeded`：运行 `succeeded`，轮次 `done`。
   - `Failed`：`NeedsOwner` 不为空时轮次 `needs_owner`，线路按这个原因暂停；否则轮次 `not_done(failed)`，按 `ErrorCode` 选卡片文案。
   - `Cancelled`：运行 `cancelled`，或按调度器自己的原因记 `timed_out`。
   - `Interrupted`：运行 `interrupted`，这一轮不重放。
   - `PausedForApproval`：运行 `paused_for_approval`，轮次保持 `waiting_approval`，决定后插入继续运行。
   - 其余字段：`Credits` 计入运行和轮次；`Test` 写到卡片上，`ExitUnknown` 时不写通过或失败；`Undelivered` 放进下一轮 prompt；`Reply` 分页、筛查后发出；`SessionID` 写回 `task`。
   - `Run` 返回 `error` 时没有做任何工作（领取失败、进程起不来）。

### 执行器（任务 8、9）

- **启动。** 用解析过符号链接的真实路径启动；`cmd.Dir = req.CopyPath`；`cmd.Env = req.KiroEnv(kiroHome, guardSocket)` 或 `req.CodexEnv(codexHome)`；stdout 用 `os.Pipe` 的 `*os.File`；经 `proc.Start` 启动，随即调用 `cb.OnStarted(g.Pid(), g.StartedAt())`，出错就 `g.Stop(proc.Grace)` 并返回这个错误。
- **运行中。** 每读到一行或一条通知调用 `cb.OnOutput()`，进度调用 `cb.OnStep`。一条命令结束（Codex `item/completed` 的 `commandExecution`、Kiro `execute_bash` 的结果）时调用 `executor.RecognizeTest(command, exitCode)`，结果不为 nil 就覆盖 `res.Test`。
- **动作。** 组装 `ActionRequest` 后调用 `cb.OnJudge`，不要直接调用 `cb.Judge`：缺省按 `Decline` 处理和结论的规范化都在 `OnJudge` 里。
  - Codex：每个 `requestApproval` 用一个 goroutine 调用 `OnJudge`。`Accept` 回 `accept`；`Decline` 时 `Message` 不为空先 `turn/steer`，失败就追加到 `res.Undelivered`，再回 `decline`；`Cancel` 回 `cancel`。
  - Kiro：`guard.sock` 服务按 `AGENTRELAY_RUN` 找到这次运行的 `Callbacks` 并调用 `OnJudge`。`Accept` 时钩子退出码为 0；`Decline`、`Cancel` 时退出码为 2，stderr 写 `Message`，为空时用 design 的默认说法。记下出现过 `Paused`，这次运行正常结束时报 `PausedForApproval`。
- **取消。** ctx 被取消后：Codex 先 `turn/interrupt` 并等 `turn/completed`；然后关闭 stdin，调用 `g.Stop(proc.Grace)`；`exit.Clean()` 为假时报 `Interrupted`。
- **结果。** 填 `Reply`、`SessionID`、`Credits`（Kiro `meteringUsage` 里 `unit=credit` 的值累加）、`NeedsOwner`（用上面的常量）、`ErrorCode`（各执行器自己定义）。
- **沙箱配置。** 可写范围用到 `req.CopyPath`、`req.Env.ObjectDir`、`req.Env.TmpDir` 和 `executor.CacheDir(req.Env.DataDir)`；`req.Inbox` 只读。

### `internal/proc`（任务 9、14）

- `control.sock`：取到 `LOCAL_PEERPID` 后调用 `proc.Managed(pid)`，结果为 true 就拒绝。
- `guard.sock`：`proc.ParentChain(pid)` 的链上要有一项，`PID` 和 `Start` 与这次运行登记的 kiro-cli 一致（来自 `Started` 写进 `run` 的值，两边都取自 ps 的 `lstart`，用 `Equal` 比较）；`proc.ExecutablePath(pid)` 与应用实际位置的 `agentrelay` 真实路径一致，作为辅助判据。
- 执行器进程都经 `proc.Start` 启动，结束时要调用 `Stop` 或 `Wait`，否则这棵树一直算受管。

### `executortest`（任务 11 的调度器测试）

`executortest.New(id)`；`Plan` 的字段见上；`Script` 完全自定义流程；`Requests()`、`Judged()` 用于断言；`FakePID` 超出 macOS 的 PID 上限，向它发信号不会碰到真实进程。

## 对规格的影响

本任务没有改 design、requirements 和 tasks.md，建议如下：

1. design「卡片」的测试结果：补一句「整条命令的退出码不是测试命令的（后面接了 `;`、`|`、`||`、`&&` 的其他命令，或在 `if`、循环里）时，结果记为看不出，不写通过或失败」，并写明识别的程序清单（见上「规格没写」第 5 条）。
2. design「两个执行器共用的约定」的环境：
   - 写明 `LANG` 没有记录时用 `en_US.UTF-8`；建议引导时与 `PATH` 一起记录 `LANG`。
   - 写明缓存变量就是这 6 个；pnpm 的 store、uv、Gradle、Maven 等没有列入，它们写用户目录会被沙箱拒绝。
   - 设了 `GIT_CONFIG_GLOBAL` 后，git 也不读 `~/.config/git/config`，只在 XDG 位置写配置的用户会丢失配置；需要时在文件里再 include 这一份。
3. design「macOS 分发及启动」的 `guard.sock` 对端校验：不用 cgo 时，可执行文件路径只能取 `kern.procargs2` 里的 execve 路径，它存在进程自己的参数区；`ps` 的 `comm` 取的是 argv[0]，实测可以伪造。要拿内核记录的路径（`proc_pidpath`）需要 purego，`sandbox_check` 同样要它，任务 14 引入 purego 时可以一起换。建议写明可执行文件路径是辅助判据，主判据是 `sandbox_check` 和父进程链。
4. tasks.md「现有代码的去留」`internal/executor` 一行：
   - 「`Result` 加代为执行的结果」落实为 `Undelivered`，代为执行的结果本身在 `proxy_action`（见「规格没写」第 3 条）。
   - 「`Judge` 阻塞期间由调度器暂停计时」只对 Codex 成立；Kiro 的 Judge 不阻塞，这与 design 计时一节一致。
5. 结论取值用运行状态（`succeeded` 即「done」），执行器不报 `timed_out`（见「规格没写」第 1 条）。

## 留给后续任务

- 任务 8、9 生成沙箱配置时还需要仓库 `.git` 的路径（取自数据库，不经 worktree 的 `.git` 文件），用来放开 `refs/heads/ar/<编号>/`、`logs/refs/heads/ar/<编号>/`、`worktrees/<编号>/`。任务 8 的 `.codex/` 基线核对还需要 `base_commit` 或 `base/` 的路径。本任务按给定的字段实现，没有预先加，到时在 `Request` 里加。
- `ErrorCode` 的具体取值由任务 8、9 在各自的包里定义。
- `Managed` 的已知缺口与任务 5 相同：一个子孙进程脱离了进程组，而它的父进程在两次记录之间（300 毫秒）就退出了，这个进程不会被记录，`control.sock` 会放行它。
- `ExecutablePath` 依赖的 execve 路径能不能被进程自己改写，没有测出结论；任务 14 换成 `proc_pidpath` 后就不再依赖它。
