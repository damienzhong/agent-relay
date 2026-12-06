# 交接：一期改为「可写 + 高危确认」（交互 v3）

你接手 AgentRelay 一期的方向调整。先改规格，规格逐份经主人确认后再改代码。

## 0. 开工

1. 读仓库根目录的 `AGENTS.md`，以及 `.kiro/specs/agentrelay-personal/` 下的 `requirements.md`、`design.md`、`tasks.md` 和 `verification/*.md`。
2. 这个仓库有别的会话在并行工作（例如 worktree `../agent-relay-wt/relay-stop-test`）。按 git worktree 并行约定，从最新的 main 开自己的 worktree 和分支：
   `git fetch` 后，`git worktree add ../agent-relay-wt/spec-write-mode -b spec/write-mode-v3 origin/main`，如果没有 remote 就基于本地 main。
3. 主工作区里有 4 个未跟踪的文件，复制到你的 worktree 后作为第一个提交：
   - `prototype.html`：配置流程原型，以及两个 IM 的调研依据（`#research` 一节）
   - `daily-v2.html`：只读版的日常交互（已被 v3 取代，保留作对照）
   - `interaction-v3.html`：**本次的交互依据**
   - `handoff-v3.md`：本文件

   以上都在 `.kiro/specs/agentrelay-personal/` 下。
4. 用浏览器打开 `interaction-v3.html` 和 `prototype.html` 看一遍。

## 1. 主人已经确认的

- **一期从只读改成可写。** AI 可以在任务分支里改代码、运行项目命令（构建、测试、lint、git）、推送 `ar/*` 功能分支、开 PR。高危动作先在 IM 里请主人确认。
- **一期保留 Codex。** 4 种组合都做：Lark 国际版、钉钉 × Kiro、Codex。
- **任务可以并行。** 每个任务一个独立的 AI 会话。
- **交互按 `interaction-v3.html` 做。**

## 2. 默认采用、评审 requirements 时请主人逐条确认的

| 项目 | 默认做法 |
| --- | --- |
| 用户直接发 shell 命令 | 不支持。命令都由 AI 在拦截规则下执行 |
| 工作区隔离 | 每个任务一个 git worktree，分支名 `ar/<编号>-<简述>`，基于默认分支的最新提交。不改用户正在用的目录。停止或失败时保留分支和改动，不推送 |
| 并发 | 全局最多 3 个任务同时跑，两个渠道共享。超出时排队，排队最多 5 个、最多等 5 分钟 |
| 单个任务的时限 | 只读时是 10 分钟。可写任务要跑测试，建议改成 30 分钟，请主人定 |
| 动作分级 | 见 `interaction-v3.html`「哪些动作直接做」一节，分直接做、先问你、不做三档。规则只能在默认之上加严 |
| 确认 | 另发一张确认卡片（Lark 原地更新卡片不推送通知）；只认第一次点击；30 分钟没有确认按不同意处理。Lark 用卡片按钮，要订阅 `card.action.trigger`；钉钉一期用长按回复「同意 / 不同意」，拿不到被引用的消息时退回「同意 #编号」 |
| 接着做 | 长按任务卡片回复，就在同一个会话、同一个分支里继续。直接发新消息，就是新任务 |
| 停止 | 「停止」停掉这个私聊里最近发起、还没结束的任务；长按卡片回复「停止」停指定任务；「停止 #编号」继续支持。回复里说明改动留在哪个分支、还有哪些任务在跑 |
| 卡片 | 用户看到的只有：正在做（显示最近 4 步）、做完了（分支、改动行数、测试结果、PR）、没做完（一句原因和下一步）、需要你回到电脑前。超过 1 分钟的任务完成时，另发一行带结论的提醒 |
| 欢迎语和「帮助」 | 按 v3 的文案 |
| 配置流程简化 | 应用不在「应用程序」时提示移过去；终端合并成一屏；执行器自动选；Lark 扫码后机器人主动发第一条私聊，主人回「开始」即可，不用验证码（待实测）；钉钉的浏览器步骤集中做完，凭据只粘贴一次 |

**登录方式以当前 specs 为准，不按原型改**：Kiro 共用 kiro-cli 的官方登录，可选同步 Kiro IDE 登录；Codex 默认共用 `~/.codex`，保留 `--private`。原型里「需要单独登录一次」的文案已经过时。

## 3. 技术事实（已查证，写进 design）

- **Codex 改用 `codex app-server`**（本机 codex-cli 0.174.0；`codex app-server generate-ts` 生成的协议类型已核对）：
  - `codex exec` 中途不能停下来等人确认。它只能用 `--approve-for-me` 交给自动评审，或用 `--dangerously-bypass-approvals-and-sandbox` 完全跳过审批，所以不能用来做可写任务。
  - app-server 的确认请求是 `item/commandExecution/requestApproval` 和 `item/fileChange/requestApproval`，回复为 `accept` / `decline` / `cancel`（另有 `acceptForSession`，一期不用）。
  - 接着做用 `thread/resume`。
  - 沙箱用 `workspace-write`，可写范围限定在任务的 worktree。
  - app-server 标注为 experimental：锁定版本，对确认、取消、恢复会话、进程回收写契约测试。
  - 现有 design 里 Codex 的进程回收结论继续有效：要回收全部子孙进程，并且用解析过符号链接的真实路径启动。
- **Kiro**：确认请求用 ACP 的 `session/request_permission`；同一个会话直接继续发 prompt；后台重启后用 `session/load` 恢复，需要实测。task-1 已经实测过 ACP 握手和权限回调。自定义 agent 配置负责限制工具和路径。
- **Lark 和钉钉**：平台能力和限制见 `prototype.html#research`，每条都标了来源。影响设计的几条：
  - Lark 的 PATCH 更新不推送通知；需要卡片声明 `update_multi`；同一条消息每秒最多更新 5 次；只能更新 14 天内的消息。
  - Lark 的事件订阅要在长连接在线时才能保存；有「进入私聊」事件。
  - 钉钉用普通版卡片 `StandardCard` 加 `cardBizId`；普通版的按钮回调不支持 Stream 模式。
  - 钉钉要发布线上版本后，消息里才有 `senderStaffId`；没有「进入单聊」事件。
- **现有代码**：main 上已有钉钉 → Codex 的只读最小链路，位于 `internal/relay`、`internal/executor/codex`、`internal/snapshot`、`cmd/agentrelay`，基于 `codex exec` 和只读快照。改成可写后，快照会被 worktree 取代，exec 会被 app-server 取代。tasks 里要写明哪些代码保留、哪些替换，不要在一期里同时维护两条执行路径。

## 4. 安全要求（写成需求，不是建议）

- IM 账号被盗，就等于别人能在这台 Mac 上执行代码。以下各项在一期必须做到：
  - 只响应已绑定的本人私聊。
  - 确认只认第一次点击，超时按不同意处理。
  - 「不做」清单在执行层拦截，不靠模型自觉。
  - 本机审计记录：谁、在什么时候、派了什么任务，批准或拒绝了什么，记录里不含原文和凭据。
- 凭据只存钥匙串；不进日志、命令行参数、IM 消息和测试夹具。测试只用合成数据和工作区外的临时目录。
- 公司电脑的 EDR：代码签名、固定安装路径、给安全团队的放行说明。PoC 被 SentinelOne 隔离过。
- 旧桥接 `~/.kiro/lark-bridge` 只作参考，不复制代码，也不修改它的任何文件。设计里写明的 2026-12-01 旧原型直接跳过。

## 5. 做法和停止点

1. 改 `requirements.md`：范围、R5、R6 重写，R2、R3、R4、R7、R8、R9 中受影响的条目一并调整。改完停下，把改动摘要和第 2 节的默认项交给主人确认。
2. 主人确认后改 `design.md`：执行器协议、worktree 生命周期、任务状态机、并发调度、确认流程、动作分级、审计、数据模型。数据模型每做一项决定，就在同一步写一个测试守住它最可能破坏的性质，例如：同时在跑的任务永远不超过 3 个；同一个任务不会被两次领取执行；同一个确认请求点两次只生效一次；停止后分支保留且没有推送。改完停下，请主人确认。
3. 改 `tasks.md`：按依赖重排，标出哪些现有代码保留或替换，每项任务都写明验证方式。改完停下，请主人确认。
4. 之后按 tasks 实施。每完成一个能独立验证的子功能就提交一次，提交前后 `git fetch`，查看落后 main 多少。
   - 改过的 Go 文件跑 gofmt，再跑 `go test ./...`。
   - 改了构建流程时，跑 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。
   - 真机联调、模拟测试和实际阻塞分开记录到 `verification/`。缺少账号或权限的检查，记为阻塞后继续做其余部分。
5. 可以提交、推送功能分支、开 PR。合并、推 main、发布之前，先说明要做什么，然后单独一行写【需要确认】，等主人回复。
