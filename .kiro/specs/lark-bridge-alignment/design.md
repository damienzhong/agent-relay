# AgentRelay Lark 交互对齐 kiro-bridge 设计

本文件只写要改的地方和修法。需求和理由见 `requirements.md`。

## 六个已核实的缺陷

| # | 现象 | 根因（已核实的代码位置） | 修法 |
| --- | --- | --- | --- |
| 1 | 点「停止」按钮另发一条「已停下」新消息 | `internal/im/lark/inbound.go` 的 `ParseCallback` 把卡片的 `open_message_id` 放进 `Inbound.CardMessage`，但转成 `im.Event` 时没有带过去，`Event.MessageID` 为空。`internal/scheduler/stop.go` 的 `stop` 不管来源都调用 `h.reply`，空的 `ReplyTo` 让回复变成新消息。 | 来源是按钮（`router.SourceButton`）时不发回复，只靠 `stopped` 原地更新任务卡片。不需要消息 ID。 |
| 2 | 没发出去的文件在 Lark 上不显示 | `internal/scheduler/cards.go` 把拒绝项放进 `TaskCard.NotSent`，`internal/card/model.go` 的 `mergeTask` 没有读它；`internal/app/assemble.go` 的 `card.Config.Files` 为空。 | `mergeTask` 读 `NotSent` 进 `taskView`；发送顺序和「附件没发出去」卡片按 R4.5、R4.6 改。 |
| 3 | 结果消息发不出去时，原卡片停在「结果在下面一条消息。」，重试一天 | `internal/card/slot.go` 的 `giveUp` 是 24 小时；`applyTask` 只在结果卡存在时才渲染指针。 | 结果卡重试 5 次仍失败时，清掉 `ResultCard`，把结果内容渲染回原任务卡片（`applyResult` 的回退分支）。 |
| 4 | `/stop` 被当成一件新的事 | `internal/router/router.go` 的 `command` 没有 `/stop`，`/stop` 落到 `message` 当任务内容。 | 新增 `StopAll` 动作，在 `command` 里解析；调度器停掉这个私聊的全部在跑和排队任务。 |
| 5 | 确认卡片没回复在本人消息下面 | `internal/scheduler/judge.go` 的 `approvalCard` 发出的 `ApprovalCard` 没有 `ReplyTo`，`internal/card/apply.go` 的 `ApprovalCard` 分支也没设置它。 | `ApprovalCard` 带上这一轮的本人消息 ID（`ReplyTo`），卡片回复在它下面。 |
| 6 | 重启后重排的卡片写「排在 #n 之后」，n 是它自己 | `internal/scheduler/recover.go` 调用 `s.queuedCard(ctx, r, "", notes...)`；`internal/card/compose_task.go` 的 `queued` 无条件写「排在 #<任务编号> 正在做的那一轮之后」。 | 重排的轮次没有前一轮时，不写排队说明，只写重启说明。 |

修复 1 到 6 每个先写一个会失败的测试，再改代码让它通过。

## 对齐的改动分布

- `internal/scheduler`：停止（按钮不回复、`/stop` 全部）、排队卡片先发（`queuedCard` 在新一轮开始时调用）、执行中卡片的 20 秒间隔（`run.go` 的进度节流）、确认卡片的 `ReplyTo` 和同意后的新进度卡片（`judge.go`）、重启重排文案（`recover.go`）。
- `internal/router`：`StopAll` 动作；不认识的 `/xxx` 动作 `Unknown`；按钮文字不影响路由。
- `internal/card`：
  - `texts.go`：状态词、标题、按钮文字、指令回复文案和颜色。
  - `model.go`：`mergeTask` 读 `NotSent`；标题截 24 字的规则（`oneLine` 不再压缩空白，`cutRunes` 不加省略号）。
  - `compose_task.go`：排队、执行中（6 步、`- ` 列表）、页脚（hr 加字段）、收起、完成、出错、已中止的正文。
  - `compose_other.go`：确认卡片（标题、按钮移除、灰色）、续页（标题与页脚）、IDE 推送（颜色、页脚、等你回复变体）、运行状态通知。
  - `apply.go`：结果消息的发送顺序（结果 → 续页 → 文件 → 附件卡），结果回退，`ApprovalCard` 的回复位置。
  - `slot.go`：结果卡的 5 次重试上限（`giveUp` 只对收起卡生效，结果卡另设）。
  - `internal/card/lark/lark.go`：页脚的分隔线和字体；按钮样式。
  - 分页上限从 28 KB 字节预算改为 5000 字（`pages.go`）；20 页上限保留。
- `internal/idesessions`：`/list` 和 `/use` 的文案；IDE 推送的 `接着用这个会话`。
- `internal/setup/types.go`：`IDEPush` 和 `DailyStatus` 的默认值改为开（决定 9）。
- `internal/ops`：上线卡片、恢复在线文案、依赖缺失和恢复文案、每日状态（加粗、红色、一天一次）。

## 验证

- 每一步：只跑受影响的包（`go test ./internal/<包>/...`），格式化改动的 Go 文件（`gofmt -l`）。
- 卡片的 JSON 快照（`internal/card/testdata/lark/`）有意改变的，逐个看 diff 再更新，并在提交说明里写明每个快照变了什么。
- 交付前：`go test ./...` 在后台跑，日志末尾写 `END` 标记；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。
- 不对 kiro-bridge 的文件做任何复制；对照用的卡片 JSON 不进仓库（它们含本机路径和聊天 ID，AGENTS.md 要求测试用合成数据）。
- 真机结果写 `.kiro/specs/lark-bridge-alignment/verification/`，未做的步骤写明未做。
