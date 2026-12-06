# 任务 5 验证记录（2026-12-06）
只有模拟测试，没有真机联调项。夹具进程都是 `/bin/sh`、`perl`、`sleep`，按每个测试的唯一标记在结束时清理。
## 代码
- `internal/executor`：`Request` 带任务编号、运行 ID、worktree、续接用的会话 ID、prompt 和基础环境；`Callbacks` 有 `Started`（进程已起、交付工作之前回调 PID 和进程启动时间，返回错误即中止，供调度器做领取）、`Step`（进度步骤）、`Judge`（待判定动作，「先问你」时阻塞到决定，可并发调用；未设置时一律 `Decline`）；`Result` 带结论、会话 ID、测试命令结果、脱敏错误码、`NeedsOwner`，`Outcome` 增加 `interrupted` 和 `paused_for_approval`（因确认暂停）。
- `internal/proc`：`Tracker` 从 `internal/executor/codex` 移来，记录范围补上同进程组的成员，`ps` 固定 `LC_ALL=C`，僵尸进程算已退出，确认不了的 PID 作为 `Survivors` 返回。新增 `Group`：`Start` 放进独立进程组并开始记录；`Stop(grace)` 为 SIGTERM 进程组、等待、仍在则 SIGKILL 进程组、回收脱离进程组的子孙进程；`Wait` 为自然退出后回收。`Exit.Clean()` 为假时调用方按中断处理。`Grace` 为 5 秒。
- `executortest`：默认行为同前（结论为「ID: prompt」），另报 `Started`（PID 为 `1<<30`，超出 macOS 上限）和会话 ID；`Script` 字段可驱动判定、暂停和阻塞。
- 旧路径（`internal/relay`、`internal/core`、`internal/executor/codex` 的 exec 部分）只做编译适配：字段改名、回调改为 `executor.Callbacks{}`、`tracker` 改用 `proc.Track`。旧 Codex 的取消仍是 SIGINT 加 15 秒，没有改成 `proc.Group`；它不调用 `Started`，任务 10 删除。
## 命令和结果
- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 -race ./internal/executor/... ./internal/proc/...`：PASS。
- `go test -count=1 ./...`：PASS。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
## 回收测试的反证
- 对照测试 `TestFixtureSurvivesGroupKill`：只对夹具的进程组发 SIGKILL，脱离进程组的子进程仍在，证明夹具确实能逃出进程组。
- 在 `Tracker.Reap` 开头临时加 `return nil` 关闭回收后运行 `go test ./internal/proc/`：`TestStopReapsDetachedDescendants`、`TestWaitReapsAfterNaturalExit`、`TestStopEscalatesToSIGKILL` 失败（`detached child left running`）。恢复后全部通过。
## 留给后续任务
- 子孙进程每 300 毫秒记录一次。在两次记录之间出生、且父进程先于记录退出的脱离进程会被 launchd 收养，记录不到。与旧 tracker 相同。
- 测试命令的识别和用例数解析没有写，只定义了 `TestResult`，由任务 6、7 实现时决定放在哪里。
