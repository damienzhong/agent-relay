# 任务 18（v4）验证记录：接手 IDE 会话和 IDE 完成推送

2026-12-07，无人值守，分支 `v4/task18-ide-ops`（从 `spec/write-mode-v3` 的 `c626b8f` 开出），与任务 19 同一分支。全部为模拟测试：会话目录、`KIRO_HOME`、工作区、数据库都是 `t.TempDir()` 里的合成数据，Codex 用假的 app-server 客户端和一个扮演 `codex` 的测试二进制；没有读写真实的 `~/.kiro/sessions`、`~/.codex`，没有运行真实的 Kiro IDE、kiro-cli、Codex。只读参考了旧桥接 `~/.kiro/lark-bridge/bin/ide_notify.py`、`bridge_common.py`、`install.py` 的代码（会话目录、`messages.jsonl` 里助手回复的字段、钩子文件格式），没有复制代码，没有读它的配置、状态和日志。

## 结论

- 新建 `internal/idesessions`：`/list`、`/use`（Kiro 复制会话目录、Codex `thread/fork`）、接着做第一轮的副本提示和续不上时的「最后 3 轮」、IDE 完成推送（`ide-notify` 的处理、去重、发到通知私聊、引用回复等同 `/use`）、给引导页的钩子文件接口（列出、写入、刷新、删除）、副本清理时删 Codex 分叉的接口。
- `internal/scheduler` 只在接入点改了三处：`notify.go` 加意图 `IDENotice`、回复种类 `ReplyNotice`（任务 19 用）、卡片注记 `NoteSessionSummary`；`scheduler.go` 加可选接口 `SessionPrompts`；`run.go` 的 `prompt()` 末尾在 `Sessions` 实现了它时调用一次。没有改判定、路由和状态逻辑。
- `cmd/agentrelay` 的 `ide-notify` 子命令（任务 14 已有：读 stdin、经 `control.sock` 交给后台、总是退出 0）没有改代码，补了一个经 `control.sock` 进 `idesessions` 的端到端测试。
- 守护测试全部通过，4 个反证全部失败（见「关键反证」）。`go test ./...` 全仓通过。P38–P40 的 IDE 实测阻塞，按 design 的退路实现（每个工作区一份钩子文件）。

## 改了什么

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `internal/idesessions` | `idesessions.go` | `Config`、`Service`（`New`、`Close`）、`Settings`（通知私聊、推送开关）、工作区匹配（记录里的路径原样或解析符号链接后等于工作区真实路径）、线路的执行器、`chat_state.list_cache` 的读写、回复文案 |
| | `kiro.go` | `KiroStore`：读 `sessions/<哈希>/<会话 ID>/session.json`（`title`、`workspacePaths`），更新时间取 `messages.jsonl`、没有时取 `session.json` 的修改时间；`LastReply`（最后 4 MiB 里最后一条 `assistant`/`Say`）、`LastTurns`；`HashDir`（真实路径 SHA-256 的前 16 位十六进制）；`copyTree`（只复制目录和普通文件，不跟随链接，文件 0600，保留修改时间） |
| | `codex.go` | `Codex` 接口（`List`、`Fork`、`Delete`、`Turns`）和真实实现 `AppServer`：每次调用起一个 `codex app-server --listen stdio:// --config features.hooks=false`，`initialize` 后发请求，关 stdin 等它自己退出，再回收进程组；版本不在 `codexapp.VerifiedVersions` 时不启动 |
| | `list.go` | `List`：按私聊线路的执行器列出最多 10 个，写 `/list` 缓存 |
| | `use.go` | `Use`、`FromNotice`、Kiro 和 Codex 的导入、`Prompt`（`scheduler.SessionPrompts`）、`CopyCleaned` |
| | `notice.go` | `IDENotify`（`app.Components.IDENotify`，立即返回、后台处理）、`Push` |
| | `hooks.go` | `Hooks`：`Plan`、`Write`、`Refresh`、`Remove`，`HookContent`，`.git/info/exclude` 的加行和删行 |
| `internal/scheduler` | `notify.go`、`scheduler.go`、`run.go` | 见「结论」 |
| `cmd/agentrelay` | `idenotify_test.go` | `TestIDENotifyThroughIDESessions` |

## 规格没写、本任务自己定的细节

1. **Kiro 复制的顺序。** 副本路径要等任务有了编号才知道（`worktrees/<n>` 或 `copies/<n>/files`），编号在 `task.Store.ImportSession` 的事务里分配。所以先把会话目录复制到 `<应用数据目录>/ide-import/staging/` 下的临时目录，`ImportSession` 建好任务后再改名搬进 `KIRO_HOME/sessions/<副本路径的哈希>/<会话 ID>/`；`ImportSession` 拒绝或重投时删掉临时目录。搬移失败（几乎不会：同一个卷）时把任务的会话清掉，第一轮按「续不上」开新会话。后台启动时删掉崩溃留下的临时目录。复制上限 1 GiB，超过按续不上处理。
2. **同一个会话第二次接手。** 专属 `KIRO_HOME` 里已经有这个会话 ID（之前接手过）时不再复制，第一轮开新会话并带上最后 3 轮。原因：两个同 ID 的副本放在不同的哈希目录下时，`--resume-id` 找到哪一个没有实测（P35、P36 只测了一份）。IDE 推送的回复每次都会接手一次同一个会话，所以从第二次起都是「带最后 3 轮的新会话」。
3. **Codex 分叉的 `cwd`。** 同样因为副本还不存在，`thread/fork` 的 `cwd` 用 `<应用数据目录>/ide-import`（存在、不是工作区，所以分叉不会出现在本人某个工作区的会话列表里），执行器第一轮 `thread/resume` 时本来就带 `cwd: <副本>`（`ThreadResumeParams.cwd` 是覆盖项）。分叉在建任务之前做；任务没建成（暂停接单、线路暂停、重投）时立即 `thread/delete` 掉；暂停接单时干脆不分叉。参数：`{"threadId", "cwd", "ephemeral": false, "excludeTurns": true}`，不传 `sandbox`、`approvalPolicy`。
4. **`thread/list` 的参数。** `{"cwd": [已添加工作区的真实路径], "limit": 50, "sortKey": "updated_at", "sortDirection": "desc", "sourceKinds": ["cli", "vscode", "exec", "appServer"], "archived": false}`；默认的 `sourceKinds` 只有交互来源，所以写明，子 agent 的线程不列。结果再去掉 `ephemeral` 和有 `parentThreadId` 的，按 `updatedAt` 排序取 10 个。字段名都对照了本机 `codex-cli 0.174.0` 的 `codex app-server generate-ts`（生成在工作区外的临时目录，`CODEX_HOME` 指向空目录，用完删除）。
5. **「最后 3 轮」从哪里取、怎么写。** 第一轮开始时从原会话现读（Kiro：本人的 `messages.jsonl` 最后 4 MiB；Codex：`thread/turns/list`，`limit: 3`、`itemsView: "full"`，只取 `userMessage` 的文字和 `agentMessage`）。一轮从本人的消息开始，助手的多段回复合在一起；工具调用和工具输出都不要。每段最多 2000 字，合计超过 6000 字时先丢最早的一轮。写法：`原会话没法直接续上，下面是原会话最后几轮的对话（只有文字，不含工具输出），接着它做：` 加 `【主人】…`、`【助手】…`。卡片注记 `session_summary`；连原会话也读不到时注记 `resume_lost`。
6. **`messages.jsonl` 的本人消息。** 旧桥接只读助手回复（`payload.type == "assistant"` 且 `operationType == "Say"`）。本人的消息按 `payload.type == "user"` 且 `operationType` 为 `Say` 或没有来认，`ToolResult` 等其他操作不算；没有 `payload` 的行按整行解析。这个格式没有实测（见「对规格的影响」6）。
7. **什么时候算「接着做的第一轮」。** 任务来源是 `session_import`、这一轮是任务的第一轮（`RunInfo.RoundSeq == 1`）、不是 Kiro 确认后的继续运行。重放和续接失败后的重开也是第一轮，同样加副本提示。提示写在最前面：`你现在在副本 <副本路径> 里工作，不要改原来的目录`，空一行后是续不上时的最后 3 轮，再空一行是本人的消息（附件路径照旧在消息后面）。
8. **`/list` 的样子。** `最近的 Kiro 会话：` 每行 `编号. 工作区名 · 标题 · 时间`，时间为「今天 15:04」「昨天 15:04」「12-05 15:04」或跨年的日期；标题压成一行、最多 30 字，没有标题时写「会话 <ID 前 8 位>」。最后一行 `发 /use 编号 接手一个会话，在副本里接着做，原来的会话不会被改动。` 没有会话、没有工作区、私聊没有线路、Codex 列不出来时各回一句。
9. **`/list` 缓存。** `chat_state.list_cache` 存 `{"executor", "items": [{"n", "id", "title", "cwd"}]}`（标题就是列表里发出去的那一行，Codex 另存线程的工作目录），`list_cached_at` 记时间；没有 `chat_state` 行时按 `internal/task` 的默认（第一个未移除的工作区）插入。缓存不过期：编号始终指上一次发出去的列表。`/use` 时执行器和缓存里的不一样（中间换了执行器）就请本人重新 `/list`。
10. **`/use` 的去重。** 建任务的路径由 `ImportSession` 写 `inbound_event`；只回一句话的路径（没发过 `/list`、编号不在缓存里、会话找不到、工作区没添加、换了执行器）先 `ClaimEvent`，重投不再回复。拒绝的回复文本由这里写（经 `ReplySessions` 发出）：暂停接单与 R10.1 完全相同「已暂停接单，发 /resume 恢复」；线路暂停、工作区类型没验证、工作区已移除各一句。
11. **IDE 推送的回复。** 引用推送消息回复时，`FromNotice` 按卡片上的会话 ID 找本人的 Kiro 会话，同 `/use` 一样接手，回复「已接手「<标题>」，#n。」，调度器再把回复内容作为第一轮提交（任务 11 的接口）。通知私聊的线路是 Codex 时不复制（Kiro 的会话 Codex 续不上），第一轮开新 Codex 会话并带上最后 3 轮。重投时返回原来的任务、不回复，第一轮由调度器按事件的去重键挡住。
12. **推送找会话。** 先取事件 JSON 里的 `session_id`（整个值是 `sess_<uuid>` 时），否则在原始输入里用旧桥接的正则 `sess_[0-9a-f-]{36}` 找第一个（输入被截断时也能找到）；都没有时用事件的 `cwd`：`workspacePaths` 里有等于它或在它上层的目录的会话，取最近更新的一个。只推已添加工作区里的会话（推送的钩子只写在已添加的工作区里，别处的会话不该把标题和回复发到 IM）；推送关着、没有通知私聊、找不到会话、没有助手回复时什么都不记。
13. **推送的去重和记录。** 用任务 2 的 `task.Store.NoteIDEReply`：去重键「会话 ID:回复内容的 SHA-256 十六进制」，`ide_notice.dedup_key` 唯一，`INSERT … ON CONFLICT DO NOTHING` 只让一次生效。生效的那一次登记 `card(kind='ide_notice', ide_session_id)`，把卡片和发送时间写回这条 `ide_notice`，再发 `IDENotice` 意图；渲染方投递后写 `platform_id`，引用回复才找得到。同时处理的推送最多 4 个，每个最多 1 分钟。
14. **钩子文件。** 内容按 design（`version: v1`、一个名为 `agentrelay-ide-done` 的 `Stop` 钩子、命令 `'<应用实际位置>/Contents/MacOS/agentrelay' ide-notify`、`timeout: 10`），路径里有单引号时按 shell 规则转义。写入前先把 `workspace.ide_hook_written` 置 1，再写文件（临时文件加改名），所以普通文件夹的副本不会把它复制进去（否则 Kiro 每轮启动前的检查看到 `.kiro/hooks/` 有文件会拒绝运行；`TestPlainCopyLeavesHookOut` 守着）。`.git` 是目录时（包括选了按普通文件夹处理的 git 仓库）往 `.git/info/exclude` 加一行 `.kiro/hooks/agentrelay-ide-done.json`，已有这一行就不加。「AgentRelay 写的」按内容认：只有一个钩子、名字是 `agentrelay-ide-done`、命令以 `agentrelay' ide-notify` 结尾；本人改过或自己放了同名文件时标为 `conflict`，不覆盖也不删。`.kiro`、`.kiro/hooks`、`.git/info` 或文件本身是链接时不写。删除时只删 AgentRelay 的文件和 exclude 里这一行，其余字节和文件权限不变，然后把 `ide_hook_written` 置 0；新建的 `.kiro/hooks` 空目录留着。
15. **副本清理删 Codex 分叉。** 副本的每日清理现在还没有排进调度（任务 11 记录的缺口）。这里提供 `Service.CopyCleaned(ctx, taskID)`：任务是 Codex 的 `session_import` 且有分叉（`copied_session_id`）时 `thread/delete` 它。Kiro 的副本是 AgentRelay 自己 `KIRO_HOME` 里的数据，不删。

## 守护测试对应的测试函数

| 守护测试 | 测试函数 |
| --- | --- |
| 用合成的会话目录 `/use` 并接着做两轮，原会话目录逐字节不变 | `idesessions.TestUseThenTwoRoundsLeavesOriginalUntouched`：经真实的 `scheduler.Scheduler` 走 `/list`、`/use 1`、两条消息；假 kiro-cli 每轮往它从副本找到的会话（`KIRO_HOME/sessions/<副本路径的哈希>/<ID>/messages.jsonl`）追加一行。断言两轮都 `--resume-id` 同一个 ID、副本里有这两行、原会话目录的文件集合、内容、权限和修改时间与开始前完全相同；第一轮 prompt 以副本提示开头、第二轮没有；`session_import` 为 `resume`、审计 `session_imported` 一条；临时目录已清空 |
| 会话的工作目录不是已添加工作区时不建任务 | `idesessions.TestUseOutsideAddedWorkspacesMakesNoTask`：别处的会话不进 `/list`；列表里的工作区在 `/use` 前被移除、缓存里是别处的会话时，都回「先在引导页添加 <目录名>」，没有任务、没有 `session_import`、`KIRO_HOME` 里没有复制；重投不再回复 |
| 同一 ide-notify 事件并发投递 3 次只发一条，回复内容变化后再发一条 | `idesessions.TestPushOncePerSessionAndReply`：3 个 goroutine 同时 `IDENotify` 同一事件，只有一条 `IDENotice`（标题、结论、工作区、通知私聊对），卡片 `ide_notice` 带会话 ID 和平台 ID，`ide_notice` 记了卡片和发送时间；追加一轮新回复后再投两次，只多一条 |
| 关闭推送后工作区里没有 AgentRelay 的钩子文件，`.git/info/exclude` 里其他内容不变 | `idesessions.TestHooksWriteThenRemove`：git 仓库（自带 exclude，权限 0640）和普通文件夹各一个；`Plan` 列出两个文件和 exclude；`Write` 后内容与 `HookContent` 相同、exclude 多一行、`ide_hook_written` 为 1；应用移动后 `Refresh` 只换命令；`Remove` 后两个钩子文件都不存在、exclude 与原来逐字节相同且权限仍为 0640、标记清零；本人自己的同名文件 `Plan` 为 `conflict`，`Write`、`Remove` 都不碰它 |
| Codex 的 `thread/list`、`thread/fork`、`thread/delete` 用假的 app-server 客户端测 | `idesessions.TestCodexListUseAndForkCleanup`（假客户端 `fakeCodex`）：`thread/list` 的 `cwd` 是两个工作区的真实路径，标题取 `name`、为空取 `preview`，别处的线程不列；`/use` 分叉的 `cwd` 是 `ide-import`，任务的会话是分叉、第一轮续接分叉；重投多出的分叉被删；`CopyCleaned` 删掉任务的分叉；分叉失败时第一轮开新线程并带上 `thread/turns/list` 的最后几轮。`TestCodexUseWhileIntakePausedForksNothing`：暂停接单时不分叉。另有 `TestAppServerRequests`：真实的 `AppServer` 对着扮演 codex 的测试二进制，核对 `initialize`、`initialized` 和四个请求的参数（与 generate-ts 一致）、服务端请求被拒、通知被跳过、错误回复会报错；`TestAppServerRefusesUnverifiedVersion`：版本不对时不启动 app-server |

其他测试：`TestUseRepliesWithoutList`（没发过 `/list`、编号不在列表、换了执行器）；`TestUseWhileIntakePaused`（R10.1 的回复，恢复后重投仍不建任务，`inbound_event.result` 为 `refused`，不留临时目录）；`TestSecondImportStartsOverWithLastTurns`（第二次接手不复制，prompt 有最后 3 轮的问答、没有更早的一轮和工具输出，以消息结尾，卡片注记 `session_summary`）；`TestSummaryTextLimits`（每段截到 2000 字加「…」，合计超出时先丢最早的一轮）；`TestPushFindsSessionByCwd`（按 `cwd` 和上层目录找最近更新的会话；截断的原始输入里的 `sess_` ID）；`TestPushSkips`（推送关着、没有通知私聊、别处的会话、没有回复、不是 JSON）；`TestReplyToPushImportsTheSession`（引用推送回复：接手、第一轮 prompt 是副本提示加回复内容，重投不多建，原会话不变，审计没有消息原文）；`TestHooksRefuseLinks`、`TestPlainCopyLeavesHookOut`、`TestHookContentIsDesigns`；`KiroStore` 的 `TestKiroStoreReadsLayout`、`TestLastReplyAndTurns`、`TestTailWindow`、`TestCopyTreeSkipsLinks`、`TestHashDir`；`cmd/agentrelay.TestIDENotifyThroughIDESessions`（真实的 `agentrelay ide-notify` 进程经 `control.sock` 交给后台里的 `idesessions`，推送被扣在通知方里时进程已经退出，放行后推送带对的标题和结论）。

## 命令和结果

| 命令（代码在 `8f12426`，任务 19 同一分支；本记录的提交只加文档） | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -count=1 -timeout 25m ./...` | 第一次：只有旧路径 `internal/executor/codex` 的 `TestCancelReapsDetachedChildren` 失败一次（`detached child left running`，本任务没有改这个包和 `internal/proc`，当时负载 8–9）；单独重跑 `-count=3` 通过；全仓重跑全部通过（`idesessions` 2.5 秒，`ops` 3.4 秒，`scheduler` 29.2 秒，`codexapp` 48.9 秒） |
| `go test -race -count=1 ./internal/idesessions/... ./internal/ops/... ./internal/scheduler/... ./cmd/...` | 通过（`idesessions` 14.2 秒，`ops` 3.2 秒，`scheduler` 27.3 秒，`cmd/agentrelay` 9.1 秒） |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |
| `go test -count=1 -v ./internal/idesessions/` | 22 个测试全部 PASS；`932ead0` 只加了 `TestSummaryTextLimits`，之后 `go test -race -count=1 ./internal/idesessions/` 通过（16.4 秒，23 个测试） |

第一个提交（`/list`、`/use`）单独取出文件（不含推送和钩子）在临时目录里 `go vet`、`go test ./internal/idesessions/` 也通过，确认两个提交各自可编译。机器上同时有别的 agent 在跑测试（负载 5–9）；在这之前的一次全仓运行（代码在 `63ad1ef`）全部通过，上面那次旧路径测试的失败是它等脱离进程组的子进程被回收的时间不够，只在负载高时出现。开发中 `TestAppServerRequests` 卡住过一次：假服务器把多行 JSON 原样写出、客户端按行读不到回复，而且调用没用上带期限的 ctx；两处都改了（假服务器压成一行，`session` 把期限 ctx 传给每个调用），卡住的测试进程按 PID 结束。

## 关键反证

在工作区外的临时副本（`git archive HEAD` 解出）里逐项改坏一处，只跑对应的守护测试，全部失败；工作区里的代码没有这些改动。

| 改坏的地方 | 失败的测试和输出 |
| --- | --- |
| 1（关键）复制会话目录时用硬链接代替复制（`copyFile` 改成 `os.Link`），副本和原会话共用文件 | `TestUseThenTwoRoundsLeavesOriginalUntouched`：`original session changed`，原会话的 `messages.jsonl` 多出「手机上第 1 轮」、修改时间变了。这正是 R9.2「原会话不被改动」要挡的情形：手机上的对话写进了 IDE 的会话 |
| 2 推送不看 `NoteIDEReply` 的 `first` | `TestPushOncePerSessionAndReply`：`3 pushes` |
| 3 会话不在已添加的工作区时退回第一个工作区 | `TestUseOutsideAddedWorkspacesMakesNoTask`：回复变成「已接手「草稿里的」，#1。发消息接着做。」 |
| 4 关闭推送时不删 exclude 里的那一行 | `TestHooksWriteThenRemove`：`exclude after removing` 里还有 `.kiro/hooks/agentrelay-ide-done.json` |

另一个改法（暂存时用符号链接代替复制）被前一道检查先拦下：`TestUseThenTwoRoundsLeavesOriginalUntouched` 报副本位置是一个链接。

## 接口说明

### 给任务 15：钩子文件（IDE 完成推送的开关）

```go
hooks := idesessions.Hooks{DB: db, Executable: d.Executable} // app.Deps.Executable：应用实际位置的 agentrelay

plans, err := hooks.Plan(ctx)          // 开启前：每个已添加工作区一项；也可 Plan(ctx, id) 只看一个
// HookPlan{WorkspaceID, Workspace（名字）, Folder（真实路径）, File（<Folder>/.kiro/hooks/agentrelay-ide-done.json）,
//          Exclude（git 仓库时为 <Folder>/.git/info/exclude，否则为空）, State}
// State：new（会新写）、ours（已有 AgentRelay 的文件，会按当前位置重写）、conflict（同名的别的文件或链接，不会写）
out, err := hooks.Write(ctx, ids...)   // 本人确认后，传确认过的工作区 ID；返回的 State 说明每个工作区怎样了，conflict 的跳过
err = hooks.Remove(ctx)                // 关闭：所有写过的工作区（包括已移除的）；移除工作区时 Remove(ctx, id)
err = hooks.Refresh(ctx)               // 应用移动后（后台从新位置启动、推送开着时调一次）：只重写命令不对的文件
```

- 页面上列出 `File`，git 仓库另外写明「`.git/info/exclude` 里加一行 `.kiro/hooks/agentrelay-ide-done.json`，不进提交」；`conflict` 的说明「这个文件夹里已经有同名的文件，不会动它，这个文件夹收不到推送」。
- 推送开着时新添加的工作区：先 `Plan(ctx, newID)` 问过再 `Write(ctx, newID)`（design「之后添加的工作区，引导页同样先问再写」）。
- 现在 `setup` 的 `ide_push` 设置只翻 `Settings.IDEPush`，接入时开启改为「`Plan` → 本人确认 → `Write` → 置 `IDEPush`」，关闭改为「置 `IDEPush=false` → `Remove`」。`Write` 会先置 `workspace.ide_hook_written`，调度器的普通文件夹副本据此跳过钩子文件。

### 给后台组装（任务 14 的 `Build`）

```go
codex := &idesessions.AppServer{
	Bin:       codexProfile.CLIPath,                 // executor_profile 里 Codex 的 CLI；每次调用解析真实路径、核对版本
	CodexHome: filepath.Join(home, ".codex"),
	Env:       executor.Env{Path: st.LoginPath, Home: home, User: user, TmpDir: tmpReal, Lang: st.Lang},
	Dir:       filepath.Join(appData, "ide-import"),  // 不存在时自己建
}
sessions, err := idesessions.New(idesessions.Config{
	DB: d.DB, Store: taskStore, Notifier: cardRenderer,   // 与调度器同一个 Notifier（任务 12）
	Settings: func() idesessions.Settings {
		s := setupSvc.Settings()
		return idesessions.Settings{NotifyBinding: s.NotifyBinding, IDEPush: s.IDEPush}
	},
	AppData:      appData,                                   // 与 scheduler.Config.AppData 相同（真实路径）
	KiroSessions: filepath.Join(home, ".kiro", "sessions"),  // 本人的，只读
	Codex:        codex,                                     // 没有 Codex 线路时可以为 nil
	Logf:         logger.Printf,                              // 只有错误码和 ID
})
// KiroHome 留空即 <appData>/kiro-home，须与 kiro.Executor.KiroHome 相同。
s, err := scheduler.New(scheduler.Config{..., Sessions: sessions})  // Service 同时实现 SessionPrompts，调度器自动用上
comps := app.Components{..., IDENotify: sessions.IDENotify}
// 停止时 sessions.Close()（等正在处理的推送）。
// 副本的每日清理删除一个任务的副本时调 sessions.CopyCleaned(ctx, taskID)（删 Codex 分叉）。
```

### 给任务 12：新的意图和注记

- `scheduler.IDENotice{Chat, CardID, SessionID, Workspace, Title, Conclusion}`：另发一条新消息「IDE 里的「<Title>」做完了：<Conclusion>」，`Conclusion` 按完整回复的规则分页和凭据筛查；投递后 `task.Store.SetCardPlatformID(CardID, <平台 ID>)`，本人长按回复才会被路由成 `IDEReply`。`SessionID`、`Workspace` 可放在页脚或只用于日志。
- `scheduler.Reply{Kind: ReplySessions, Text}`：`/list`、`/use` 和引用推送回复的文本由这里写好，原样发出（照常筛查）。
- 卡片注记 `NoteSessionSummary`（`session_summary`）：「原会话没法直接续上，已把最近几轮的内容带过去」。

## 对规格的影响

没有改 design、requirements、tasks.md（任务 18 没有勾选）。建议合并时按下面改：

1. **design「接手」第 2、3 步**：写明副本路径要等任务有编号才知道，所以 Kiro 先复制到临时目录、建好任务后再搬进 `sessions/<副本路径的哈希>/<会话 ID>/`。
2. **同上**：同一个会话已经在专属 `KIRO_HOME` 里有一份时（第二次接手、每次回复 IDE 推送），现在按「续不上」处理（新会话加最后 3 轮）。原因是两份同 ID 的副本时 `--resume-id` 选哪一份没有实测。建议补测：在一个 `KIRO_HOME` 里放两份同 ID、内容不同的会话，分别从两个副本目录续接，看各自是否拿到自己哈希目录下的那份；如果是，去掉这个限制，每次接手都复制。
3. **design「接手」第 5 步**：`thread/fork` 带的 `cwd` 改为「`<应用数据目录>/ide-import`（副本还不存在），执行器第一轮 `thread/resume` 时带副本的 `cwd`」；写明 `thread/list` 要显式传 `sourceKinds`（默认只有交互来源）。分叉加 `thread/resume` 到另一个进程里的续接没有实测（P37 是同一进程里分叉后直接开回合），任务 20 真机时一并看。
4. **design「接手」第 4 步和「重启恢复」**：Kiro 执行器没有「会话续接失败」的错误码（任务 11 记录的第 5 条），复制来的 IDE 会话 `--resume-id` 失败时这一轮记为没做完（`kiro_error` 或 `no_result`），之后每一轮都会再失败。建议任务 9 的执行器把这种情况映射成 `resume_failed`：调度器的 `RetryFresh` 会清掉会话重开，本任务的 `Prompt` 看到任务没有会话就自动带上最后 3 轮（Codex 的 `resume_failed` 已经这样走通，见 `TestCodexListUseAndForkCleanup` 的分叉失败一段）。
5. **design「副本清理」**：每日清理还没排进调度（任务 11 的缺口），排进去时在删除副本的同一处调 `CopyCleaned`。
6. **design「列出」的字段说明**：`messages.jsonl` 里本人消息的格式没有依据（旧桥接只读助手的 `Say`），现在按 `type: "user"` 且 `operationType` 为 `Say` 或没有来认；P36 补测 IDE 会话时顺便核对，必要时只改 `parseEntry`。
7. **design「IDE 完成推送」`ide-notify`**：P40 没测，事件里如果既没有 `session_id` 也没有 `cwd`，就找不到会话（旧桥接这时用钩子进程的 `$PWD`）。`control.sock` 的 `ide-notify` 请求现在只带原样的输入；如果实测发现缺这两个字段，需要在 `control` 的请求里加上 CLI 的工作目录（任务 14 的协议），这里按它找会话。
8. **同上，「只推已添加工作区的会话」**：design 没写，按「最安全」加的。另外每个工作区一份的钩子文件也会在本人自己在那个工作区里用 kiro-cli 时触发（P6：无交互运行也加载工作区的钩子），推送会把 CLI 的会话也当成「IDE 里的」；能否区分属于 P39，未测。
9. **design「关闭」**：exclude 原来最后一行没有换行时，加行时补了一个换行，删行后这个换行留着（其余字节不变）；本人在开启前自己就写过这一行时，关闭会把它一起删掉（分不出是谁写的）。新建的 `.kiro/hooks` 空目录不删。
10. **design「卡片」文本回复和组件表**：`/list`、`/use` 的拒绝回复由 `IDESessions` 写（暂停接单的文本与 R10.1 一致）；`IDENotice` 是第八种意图；`Ops` 的通知用 `ReplyNotice`（任务 19）。
11. **tasks.md 任务 18 的验证一句**写的是 `go test ./internal/idesessions/...`，引用推送的端到端测试在 `./cmd/agentrelay/`，建议补上。

## 没完成的事项和阻塞

- **IDE 实测阻塞（P38–P40）**，等主人在场时做：在本机 Kiro IDE 里用合成项目（一个合成 git 仓库加一个合成普通文件夹，先在引导页添加）跑一次 `/list`、`/use` 并接着做两轮（看原会话在 IDE 里没有变化、IDE 里看不到手机上的对话）；开启推送、看两个文件夹里的钩子文件和 exclude；在 IDE 里做完一轮，确认收到一条推送、长按回复能接着做；关闭推送后文件和那一行都没了。实测时同时记下：IDE 是否加载 `~/.kiro/hooks/`（P38）、`Stop` 钩子的 stdin 字段（P40，把一次真实输入的字段名记进记录，不记内容）、钩子进程是否在沙箱里（任务 14 记录的第 1 条：`control.sock` 会拒绝沙箱里的对端）。
- 真实的 `codex app-server` 只用来生成协议类型，`thread/list`、`thread/fork`、`thread/delete`、`thread/turns/list` 没有对真实 Codex 跑过（会在本人的 `~/.codex` 里留下分叉，按要求不碰）。
- 引导页里「开启推送前列出文件、确认后写入」的界面属于任务 15，这里只有接口。
- 副本清理时删 Codex 分叉只有接口（见「对规格的影响」5）。

## 提交

| 提交 | 内容 |
| --- | --- |
| `e07567e` | `/list`、`/use`（Kiro 复制、Codex 分叉）、副本提示和最后 3 轮、`CopyCleaned`；调度器的 `IDENotice`、`ReplyNotice`、`NoteSessionSummary`、`SessionPrompts` |
| `b3fe06b` | IDE 完成推送和钩子文件 |
| `63ad1ef` | `ide-notify` 经 `control.sock` 进 `idesessions` 的端到端测试 |
| `8f12426` | `AppServer` 的工作目录不存在时自己建 |
| `932ead0` | 最后 3 轮的长度上限的测试 |
| 本记录所在的提交 | 验证记录 |

任务 19 的提交（`73c87bd`）见 `task-19-v4.md`。仓库没有远端，没有推送；按要求没有合并。
