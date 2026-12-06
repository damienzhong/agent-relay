# AgentRelay 首版实施任务

按依赖执行任务。先读 `requirements.md`、`design.md` 和仓库 `AGENTS.md`。每项任务均为必做项，通过标注的验证后再勾选，记录实际运行的命令和结果。真机联调、模拟测试和实际阻塞分开记录到 `verification/`。缺少测试账号、权限或发行凭据时，将对应实机检查记为阻塞并继续其余部分。

每完成一个能独立验证的子功能就提交一次，提交前后 `git fetch` 查看落后 main 多少。改过的 Go 文件跑 gofmt，再跑 `go test ./...`；改了构建流程时跑 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。`design.md`「数据模型」表中的每个守护测试，与它守住的表结构或逻辑在同一个提交里实现。

## 现有代码的去留

main 上已有钉钉 → Codex 的只读最小链路（`verification/probe-dingtalk-codex.md`）。一期只保留一条执行路径：新路径在任务 10 覆盖钉钉 → Codex 后，同一个提交删除旧路径。在此之前旧路径保持可运行，但不再修改。

| 代码 | 去留 | 处理任务 |
| --- | --- | --- |
| `internal/store`（`Open`、WAL、外键、busy_timeout） | 保留，补表结构和迁移 | 2 |
| `internal/secret`（钥匙串） | 保留 | 9 |
| `internal/im`（`Adapter`、`Registry`）、`internal/im/imtest` | 保留注册入口；`Adapter` 扩展为入站事件（消息、引用回复、按钮回调、进入私聊）和多种卡片 | 8 |
| `internal/executor`（`Executor`、`Registry`）、`internal/executor/executortest` | 保留注册入口；接口改为带会话 ID、进度步骤和动作判定回调 | 5 |
| `internal/executor/codex` 的 `Resolve`（真实路径和版本门禁）和子孙进程 `tracker` | 保留，`tracker` 移到公共的 `internal/proc`，供两个执行器共用 | 5 |
| `internal/executor/codex` 的 `Args`、`Env`、`Run`、`parse`（`codex exec`） | 替换为 app-server 执行器 | 6 新建，10 删除旧的 |
| `internal/snapshot` | 删除，由 worktree 取代 | 10 |
| `internal/relay`（内存队列、`sessionWebhook` 回复）中的 `Redact`、`Truncate` | 移到 `internal/redact` 保留 | 8 |
| `internal/relay` 其余部分 | 删除，由任务 8 的调度器取代 | 10 |
| `internal/core`（`Dispatcher`） | 删除，四种组合的测试迁到调度器 | 8 |
| `internal/im/dingtalk` 的 `owner.go`（本人校验、绑定码）、`stream.go`（Stream 连接） | 保留，扩展卡片、引用回复和事件字段 | 10 |
| `cmd/agentrelay` 的 `dingtalk-setup`、`codex-login`、`run`、`--accept-codex-subagent-risk` | 删除，由 `setup`、`start`、`stop`、`status`、`doctor`、`console` 取代 | 9 新增，10 删除旧的 |

## 任务

- [x] 1. 实测两个执行器的可写能力，决定各自能否启用
  - 不依赖其他任务。只写探针和验证记录，不写产品代码。探针、临时仓库和日志放在工作区外，结束后删除；测试内容全部为合成数据。
  - Kiro（`kiro-cli 3.8.2`）：在专属 `KIRO_HOME` 中写自定义 agent 并用 `--agent` 选中，确认 PreToolUse 钩子会触发、退出码 2 能拦下；记录 v3 引擎下读、写、shell 的工具名和钩子输入字段；确认 `--resume-id` 续接、prompt 能否从 stdin 传入；确认 worktree 内同名 agent 文件是否会覆盖专属配置；4 个 `kiro-cli chat` 并行运行时登录是否正常。
  - Codex（`codex-cli 0.174.0`）：用 app-server 验证 `thread/start`、`turn/start`、`thread/resume`、`turn/interrupt`；`approvalPolicy=untrusted` 下哪些命令发确认请求，accept、decline、cancel 后模型的行为，长时间不回复是否超时；放宽后的 `workspace-write` 加自定义权限 profile 能否拒绝读取凭据位置；只放开 `.git` 的 `objects/`、`refs/heads/ar/`、`logs/refs/heads/ar/`、`worktrees/<编号>/` 时，在 worktree 里能否正常提交、能否改 `refs/heads/main`；子 agent 的命令是否同样发确认请求并受沙箱约束；`--print-startup-config` 能否反映 `--config` 覆盖后的生效配置；SIGTERM 和 SIGKILL 后是否留下孤儿进程。
  - 协议夹具经主人同意改到任务 6、7 写契约测试时录制（脱敏，按测试代码需要的格式）。
  - 验证：写入 `verification/task-1-v3.md`，每项记实际命令、结果和结论。任一执行器的拦截或 Codex 的凭据读取拒绝证明不了时，记为该执行器保持「未验证」，相关任务用夹具继续。
  - 结果（2026-12-06）：两个执行器都可启用，均有 Seatbelt 沙箱；发现 worktree 同名 agent 覆盖、app-server 进程 cwd 可写、`sandboxPolicy` 覆盖权限配置、`mcp_servers={}` 无效等问题，已按记录回改 requirements R6.2 和 design。
  - _Requirements: R2.5, R6.2, R6.6_

- [ ] 2. 建立数据模型和状态转换
  - 不依赖其他任务。在 `internal/store` 加版本化迁移，建立 `design.md`「数据模型」中的全部表。在新建的 `internal/task` 中实现任务、轮次、运行、确认请求的状态转换函数，全部转换走条件更新。
  - 守护测试（与对应表结构同一提交）：两次领取只成功一次；运行中的任务不能插入第二个轮次；确认请求并发决定只生效一次且只产生一个继续运行；放行凭证只用一次；编号和分支名并发唯一；重复入站事件不新建任务、不重复决定；运行时长不计等确认的时间；重启时 `running` 记为中断、待确认请求失效、`pending` 只启动一次。
  - 验证：`go test ./internal/store/... ./internal/task/...`，并发测试加 `-race -count=20`。
  - _Requirements: R5.1, R5.3, R5.5, R7.1, R7.2_

- [ ] 3. 实现动作分级和本机规则
  - 不依赖其他任务。新建 `internal/policy`，引入 `mvdan.cc/sh/v3/syntax` 解析命令，实现 `design.md`「动作分级与拦截」的规则表、最高级别合并、内联脚本和解析失败按「先问你」、整句拒绝的关键词规则，以及 `rules.toml` 只能加严的加载比对。
  - 守护测试：规则表逐行至少一个命中和一个不命中的用例；复合命令、管道、子 shell、`bash -c` 嵌套取最高级别；`python -c` 等按「先问你」；放宽规则使整个文件被拒绝、加严规则生效。
  - 验证：`go test ./internal/policy/...`；把旧桥接 `pretool_guard.py` 中列出的拦截场景改写成合成用例，全部得到不低于旧桥接的级别（只参考场景，不复制代码）。
  - _Requirements: R5.4, R6.1_

- [ ] 4. 实现 worktree 管理
  - 不依赖其他任务。新建 `internal/worktree`：读取默认分支提交、按规则生成分支简述、`worktree add`、轮次结束统计（本地提交数、改动文件数和增删行数、是否有未提交改动）、从分支重建、7 天清理，同一仓库的增删操作串行。
  - 守护测试：停止后分支和未提交改动都在，本地 bare 远端的 refs 不变；有未提交改动的 worktree 不被清理，分支始终保留；分支被删后重建返回明确错误；用户工作目录的文件、当前分支和未提交改动在全部操作前后不变。
  - 验证：`go test ./internal/worktree/...`，测试仓库建在 `t.TempDir()`。
  - _Requirements: R2.4, R5.2_

- [ ] 5. 改造执行器接口和进程回收
  - 依赖任务 1 的结论。修改 `internal/executor` 接口：请求带任务 worktree、会话 ID（续接时）、prompt 和环境；回调上报进度步骤和待判定动作；结果带结论、会话 ID、测试命令结果和是否因确认暂停。把 `codex` 包的 `tracker` 移到 `internal/proc`，补「SIGTERM 进程组、等待、SIGKILL、回收脱离进程组的子孙进程」的统一取消流程。更新 `executortest` 夹具。
  - 验证：`go test ./internal/executor/... ./internal/proc/...`；`proc` 的回收测试启动一个把子进程放进独立进程组的夹具，关闭回收逻辑时测试失败。
  - _Requirements: R5.7, R6.2_

- [ ] 6. 实现 Codex app-server 执行器
  - 依赖任务 1、3、5。在 `internal/executor/codexapp` 实现：版本门禁、在任务 worktree 中启动 app-server、`--config` 覆盖（权限配置、功能开关、逐个关闭 MCP）、启动后 `config/read` 核对和 `thread/start` 响应的沙箱核对、`thread/start` 和 `thread/resume`（不传 `sandbox`、`sandboxPolicy`）、三种确认请求转成 `Action` 交给判定回调、「先问你」时挂起 JSON-RPC 回复、`turn/interrupt` 后关闭 app-server 并回收进程、事件映射为进度步骤和测试结果。
  - 先对真实 Codex 录制脱敏夹具，再写契约测试：accept、decline、cancel、不回复、interrupt 加回收、resume、子 agent 确认请求、`config/read` 或沙箱核对不符时拒绝启动、行超长和格式异常。
  - 验证：`go test ./internal/executor/codexapp/...`；用真实 Codex 在合成仓库上跑一次「改文件、跑测试、提交、触发一次先问你」，记录到 `verification/task-6.md`。任务 1 判定 Codex 未验证时，真实运行记为阻塞。
  - _Requirements: R2.5, R5.4, R6.2, R6.6_

- [ ] 7. 实现 Kiro 执行器和 `agentrelay guard`
  - 依赖任务 1、3、5，可与任务 6 并行。在 `internal/executor/kiro` 实现：按任务生成并校验专属 agent 配置（工具、钩子、权限规则）和 `sandbox.json`、每轮启动前检查（配置哈希、worktree 内同名 agent）、`sandboxStatus` 必须为 active、`kiro-cli chat` 启动参数和环境、prompt 走 stdin、stream-json 解析、`--resume-id` 续接、确认后的继续 prompt、错误类型映射。实现 `agentrelay guard` 子命令和后台侧的 socket 判定接口，指纹放行只用一次，后台不可达时按拦截处理。实现 IDE 登录同步（独立实现，参考旧桥接 `sync_auth.py` 的规则，不复制代码），覆盖 IDE 未登录、新旧比较、备份恢复。
  - 先对真实 Kiro 录制脱敏的 stream-json 和钩子输入夹具。
  - 验证：`go test ./internal/executor/kiro/... ./cmd/...`，覆盖 worktree 内同名 agent 时拒绝启动、沙箱未激活时取消；guard 的测试用临时 socket 和夹具判定服务，覆盖直接做、不做、先问你、已同意放行一次、socket 不通。用真实 Kiro 在合成仓库上跑一次「改文件、跑测试、提交、触发一次先问你、同意后继续」，记录到 `verification/task-7.md`。
  - _Requirements: R2.2, R2.3, R5.4, R6.2_

- [ ] 8. 实现调度器、路由、确认、卡片模型和审计
  - 依赖任务 2、3、4、5。在 `internal/task` 上实现调度，新建 `internal/router`、`internal/approval`、`internal/card`、`internal/audit`。扩展 `internal/im` 的 `Adapter`。实现：入站路由表、整句拒绝、新任务立即启动、接着做、三种停止方式和回复文案、确认请求的创建、首次决定、30 分钟超时、30 分钟运行时限、卡片四种状态和完成提醒、卡片投递节流和终态优先、重启恢复、审计写入和 90 天清理、暂停接单。删除 `internal/core`，把四种组合的测试迁到这里；`Redact`、`Truncate` 移到 `internal/redact`。
  - 守护测试：派 10 个任务时 10 个同时运行；停止目标解析（最近发起、引用卡片、`#n`）正确，其他私聊的停止被拒；审计全表不含消息和命令中的随机标记；卡片更新失败只重试卡片，不重新执行。
  - 验证：`go test -race ./...`；四种组合用渠道和执行器夹具各跑一遍完整流程（新任务、先问你、同意、不同意、超时、接着做、停止、重启）。
  - _Requirements: R5, R6.3, R6.4, R7, R9.4_

- [ ] 9. 实现后台、终端向导和 macOS 启动入口
  - 依赖任务 2、8。实现 launchd 当前用户服务、`start`、`stop`、`status`、`doctor`、本机 socket；`setup` 的一屏环境检测、执行器自动选择、执行器登录、工作区 git 检查和默认分支、记录登录 shell 的 `PATH` 和构建缓存目录、线路草稿状态和原子切换；应用不在 `/Applications` 时的提示；`.app` 启动入口；钥匙串写入沿用 `internal/secret`。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；实测从 Finder 双击含空格路径的应用进入 `setup`，关闭终端后后台继续运行，重复 `start`、`stop` 无副作用，退出重开从最早未验证的一步继续。记录到 `verification/task-9.md`。
  - _Requirements: R1, R2, R4.2, R4.3_

- [ ] 10. 完成钉钉渠道并删除旧路径
  - 依赖任务 8、9。扩展 `internal/im/dingtalk`：向导的浏览器步骤清单和一次粘贴凭据、发布状态检查、一次性验证码绑定（沿用 `owner.go`）、`StandardCard` 加 `cardBizId` 的发送和覆盖更新、引用回复字段（先实测能否拿到被引用消息）、「同意 #n」「#n 内容」文本回退、绑定后发欢迎语、断线重连。钉钉 → Codex 在新路径上真机跑通后，同一提交删除 `internal/relay`、`internal/snapshot`、`internal/executor/codex` 中的 exec 部分和 `cmd/agentrelay` 的旧子命令。
  - 验证：`go test ./...`；真机记录到 `verification/task-10.md`：本人私聊派任务、确认卡片回复同意和不同意、长按回复接着做、停止、群聊和其他账号被拒、重连后新消息和已知原卡更新重试。缺少企业权限时记为阻塞。
  - _Requirements: R3.3, R3.4, R5, R7.3, R7.4_

- [ ] 11. 完成 Lark 渠道
  - 依赖任务 8、9，可与任务 10 并行。新建 `internal/im/lark`：设备授权注册和品牌校验、屏蔽 SDK 的 stdout 输出、需要发布和审核的分支、已有应用路径的「先建长连接再保存订阅」顺序、扫码后机器人主动私聊并回「开始」绑定（先实测，不成立时退回验证码）、进入私聊事件的欢迎语、卡片 JSON 2.0 和 `update_multi`、`card.action.trigger` 回调校验与回调响应更新确认卡片、`parent_id` 引用回复、每秒 5 次的更新节流。
  - 验证：`go test ./...`；真机记录到 `verification/task-11.md`：扫码新建和已有应用两条路径、按钮同意和不同意、他人点击和重复点击无效、长按回复接着做和停止、锁屏时收到确认提醒。受租户限制时记录阻塞条件。
  - _Requirements: R3.1, R3.2, R3.3, R5, R7_

- [ ] 12. 完成四种组合的验通和诊断
  - 依赖任务 6、7、10、11。实现 `design.md`「四种组合使用相同的验通流程」：生成临时仓库和 `ar/verify-probe` 分支、固定三步任务、按四项条件写入验通结果、结束后删除临时仓库。完善 `doctor` 和「需要你回到电脑前」卡片。
  - 验证：分别验收 Lark → Kiro、Lark → Codex、钉钉 → Kiro、钉钉 → Codex，从手机私聊完成验通，并各做一次运行中停止，核对进程释放、分支和改动保留、原卡更新。记录执行器版本和每个组合的结果到 `verification/task-12.md`。
  - _Requirements: R4, R5.7_

- [ ] 13. 实现本机控制后台
  - 依赖任务 8、9。提供 `agentrelay console` 和终端菜单入口，用 `go:embed` 展示线路状态、运行中任务数、各任务的编号、分支、状态和脱敏摘要、未清理的 worktree、最近的审计记录；支持停止任务和暂停、恢复接单；一次性票据、回环监听、Host、Origin 和防跨站请求凭据校验。
  - 验证：`go test ./internal/console/...` 覆盖其他机器、过期会话、跨站写请求被拒，页面和接口不含任务原文、命令和凭据；实测从控制后台停止各组合任务并同步原卡，暂停覆盖两个渠道、重启后保持。
  - _Requirements: R9_

- [ ] 14. 打包、签名、EDR 说明和整体验收
  - 依赖任务 9 至 13。提供可重复的打包命令，构建 `AgentRelay.app` 和 `AgentRelay-macOS-arm64.zip`，附带钉钉机器人图标和预览图。README 说明解压、首次运行、渠道绑定与执行器切换、沙箱边界（同意过的动作仍受沙箱约束）、合并方式、控制后台、停止、诊断和卸载。编写 EDR 放行说明。获得发行凭据后完成签名、公证、装订和解压后校验（`codesign --verify --deep --strict`、`xcrun stapler validate`）；缺少凭据时保留开发包和检查结果。
  - 验证：在干净的 Apple Silicon Mac 上从下载 ZIP 开始，按 R8.2 逐个组合提交真机证据；在装有 EDR 的公司电脑上记录 R8.4 的结果；记录总耗时和外部审批等待时间。再次运行 `go test ./...` 和 macOS arm64 构建检查。结果记录到 `verification/release.md`。
  - _Requirements: R1, R8_
