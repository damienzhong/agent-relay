# 实施任务：Lark 交互对齐 kiro-bridge

依据：`requirements.md`、`design.md`。每一项完成后：相关包测试通过、改动的 Go 文件已格式化、单独提交一次（delivery-discipline 第 1 条）。勾选前写明验证结果。

## 阶段 0：规格和基线

- [x] 0.1 写规格（requirements.md、design.md、tasks.md）。验证：文件存在，R 编号的交叉引用已检查。
- [x] 0.2 基线测试：`go test ./...` 在改动前跑一次，结果写进 `verification/baseline.md`。验证：日志末尾有 `END` 标记，失败项列出（不是本次引入的）。

## 阶段 1：六个已核实的缺陷（先修）

- [x] 1.1 缺陷 1：按钮停止不另发消息（R2.2）。
  - 先写：`scheduler` 的测试，按钮来源的停止，断言没有 `Reply` 发出，任务卡片变为已中止。
  - 改：`internal/scheduler/stop.go`，`SourceButton` 时不调用 `h.reply`。
  - 验证：新测试通过；文本「停止」的回复测试不变。
- [x] 1.2 缺陷 2：没发出去的文件显示在卡片上（R4.6）。
  - 先写：`card` 的测试，`TaskCard.NotSent` 非空时，结果卡片后面有一张「附件没发出去」的红色回复，每行 `- <路径>：<原因>`。
  - 改：`model.go` 的 `mergeTask` 读 `NotSent`；`apply.go` 发出这张卡片。
  - 验证：新测试通过；`ar-task-s6-files.txt` 对应的场景有新输出。
- [x] 1.3 缺陷 3：结果消息失败 5 次后原地写回（R4.2）。
  - 先写：`card` 的测试，结果卡的投递一直失败，第 5 次后原任务卡片显示结果内容，不再是指针。
  - 改：`slot.go` 给结果卡设 5 次上限；`apply.go` 的 `applyResult` 回退分支。
  - 验证：新测试通过；已有的结果卡测试不变。
- [x] 1.4 缺陷 4：`/stop` 路由（R2.4）。
  - 先写：`router` 的测试，`/stop` 解析为 `StopAll`；`/Stop。` 也一样；`/stopx` 仍是普通文本。`scheduler` 的测试，`StopAll` 停掉这个私聊的全部在跑和排队任务，回复「已中止 N 个任务。」或「没有在跑或排队的任务。」
  - 改：`router.go` 的 `command`；`scheduler` 的新 handler。
  - 验证：新测试通过。
- [x] 1.5 缺陷 5：确认卡片回复在本人消息下面（R1.1）。
  - 先写：`scheduler` 的测试，确认卡片的 `ReplyTo` 是这一轮的本人消息 ID。
  - 改：`judge.go` 的 `approvalCard` 带上 `ReplyTo`；`apply.go` 的 `ApprovalCard` 分支设置它。
  - 验证：新测试通过。
- [x] 1.6 缺陷 6：重启重排的卡片不指向自己（R3.5、R5.2）。
  - 先写：`card` 的测试，没有前一轮的排队卡片不写「排在 #n 之后」，写「后台停止了，重启后接着做。」
  - 改：`compose_task.go` 的 `queued`；`recover.go` 的调用方式（传入是否有前一轮）。
  - 验证：新测试通过；有前一轮的排队文案不变。

## 阶段 2：任务卡片对齐（R3、R4）

- [x] 2.1 状态词、标题、颜色（R3.1–R3.3）。
  - 先写：`card` 的测试，每个状态的标题前缀和颜色；标题截 24 字，换行变空格，不加省略号。
  - 改：`texts.go`、`model.go`（`oneLine`、`cutRunes`）、`compose_task.go`、`internal/card/lark/lark.go` 的颜色表。
- [x] 2.2 排队卡片先发、带「中止」按钮；执行中卡片 6 步、20 秒间隔、等你确认的一行（R3.4–R3.7）。
  - 先写：`scheduler` 的测试，新一轮先发排队卡片；`card` 的测试，6 步、`- ` 列表；`run.go` 的进度节流测试（19 秒不更新，20 秒更新，状态变化立即更新）。
  - 改：`run.go`、`cards.go`、`compose_task.go`。
- [x] 2.3 页脚：分隔线、字段、用时格式、credits 两位小数（R3.8）。
  - 先写：`card` 的测试，Kiro 和 Codex 的页脚各一份快照。
  - 改：`compose_task.go` 的 `footer`，`lark.go` 的页脚。
- [x] 2.4 收起卡片带步数、做完、出错、已中止、没有回复的正文（R3.9–R3.13）。
  - 先写：`card` 的测试，每个状态的正文快照。
  - 改：`compose_task.go` 的 `done`、`notDone`、`kept`。
  - 注意：出错和已中止都没有按钮（决定 3 和 R3.12–R3.13）。需要你回到电脑前保留按钮。
- [x] 2.5 续页标题和页脚，每页 5000 字（R4.3–R4.4）。
  - 先写：`card` 的测试，第 2 页起标题 `<状态>｜续 k/N`，没有页脚和按钮；第 1 页没有「后面还有几页」。
  - 改：`apply.go`、`pages.go`、`compose_other.go` 的 `page`。
- [ ] 2.6 结果消息的发送顺序，任何结束状态都发文件（R4.5）。 （部分：任何状态发文件已做；结果之后再发、续页之后再发未做，见 verification/phase2-7.md）
  - 先写：`scheduler` 的测试，文件在结果消息之后；中止和出错的轮次也发文件。
  - 改：`cards.go` 的 `sendFiles` 调用位置和条件；`apply.go` 的顺序。
- [x] 2.7 Markdown 清理（R4.8）。
  - 先写：`card` 的测试，去掉「」、标题降级、第 5 个表格进代码块。
  - 改：`lark.go` 的 `Markdown`，或在 `card` 里做清理（选一处，不两处都做）。

## 阶段 3：确认卡片（R1）

- [x] 3.1 标题、按钮、决定后的灰色卡片、按钮移除（R1.2、R1.3）。
  - 先写：`card` 的测试，待确认的快照（橙色、按钮、标题 `等你确认｜<24字>`）；已同意的快照（灰色、无按钮、写明谁几点同意）。
  - 改：`compose_other.go` 的 `approval`、`model.go` 的 `approvalView`。
- [x] 3.2 同意后，在确认卡片下面另发新进度卡片（R1.4）。（2026-12-10：`task.MoveRoundCard` 把 `round.card_id` 换成新卡片；调度器在同意、且这一轮还在继续时（Kiro 有续跑，Codex 的运行还在）先换卡片再唤醒等待的判定；旧卡片收成灰色「等你确认｜…」「已同意，进度在下面的卡片里 ↓」，不再更新；新卡片回复在确认卡片下面，沿用旧卡片的标题和引用。不同意不换。见 `verification/phase3-2.md`）
  - 先写：`scheduler` 的测试，同意后一张新的执行中卡片回复在确认卡片下面，任务卡片收起。
  - 改：`judge.go`、`run.go`。
  - 注意：这是本规格里最大的一项，动到轮次和卡片的对应关系。先读懂 `TaskCard` 的 `CardID` 分配再动。

## 阶段 4：指令、菜单和按钮（R6）

- [x] 4.1 按钮文字：中止、在这个会话里继续、接着用、切换（R6.1）。
  - 先写：`card` 的测试，按钮文字快照。
  - 改：`texts.go`、`compose_task.go`、`compose_other.go`。
- [ ] 4.2 `/list`：标题、每项截 28 字、相对时间、当前标记、接着用按钮、分隔线（R6.2）。 （部分：标题、截 28 字、接着用按钮已做；行间分隔线未做）
  - 先写：`idesessions` 和 `card` 的测试。
  - 改：`internal/idesessions/list.go`、`replycard.go`。
- [ ] 4.3 `/ws`：标题、路径说明、分隔线（R6.3）。 （部分：标题和当前标记已做；完整路径和「目录不存在」未做）
  - 改：`replycard.go`。
- [x] 4.4 `/status`：标题蓝色，不随接单变色（R6.4）。
  - 改：`replycard.go`。
- [x] 4.5 `/use`：标题「接着用这个会话」，编号不对为红色（R6.5）。
  - 改：`idesessions/use.go`、`texts.go`。
- [x] 4.6 不认识的 `/xxx`：红色卡片，正文是帮助文案（R6.6）。
  - 先写：`router` 的测试，`/xxx` 解析为 `Unknown`；`card` 的测试，红色卡片。
  - 改：`router.go`、`replycard.go`。
- [x] 4.7 `/pause` 的「已暂停接单」回复改灰（R6.8）。
  - 改：`replycard.go`、`texts.go`。

## 阶段 5：IDE 完成推送（R7）

- [x] 5.1 默认开（R7.1）：`internal/setup/types.go` 的 `IDEPush` 默认值。 （默认开，钩子文件仍需本人确认后写入）
  - 先写：`setup` 的测试，默认配置里 IDE 推送为开。
- [x] 5.2 标题、颜色、等你回复变体、页脚、按钮（R7.2–R7.6）。
  - 改：`compose_other.go` 的 `notice`；`idesessions/notice.go`。
- [x] 5.3 长按回复直接接着，不先发「接手会话」卡片（R7.7）。
  - 改：`scheduler/handle.go` 的 `FromNotice` 路径。

## 阶段 6：运行状态通知（R8）

- [x] 6.1 上线卡片，每次启动发（R8.1）。
  - 改：`internal/ops/ops.go`；启动时调用。
- [x] 6.2 恢复在线的文案，保留重入队数（R8.2）。
  - 改：`ops.go`。
- [ ] 6.3 依赖缺失红色、加粗，依赖恢复绿色（R8.3、R8.4）。 （部分：标题和红色已做；正文仍是 AR 文案）
  - 改：`ops.go`。
- [x] 6.4 每日状态默认开、加粗、缺依赖变红，一天一次（R8.5）。
  - 改：`ops.go`、`setup/types.go`。

## 阶段 7：收尾

- [x] 7.1 `gofmt` 改动的 Go 文件；`go test ./...` 后台跑，日志末尾有 `END`；交叉编译 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。
- [ ] 7.2 真机和模拟结果写进 `verification/`。真机项：「在手机上接着做」按钮、按钮颜色、提醒响不响、relay-sandbox 上的 IDE 推送。未做的写明未做。 （部分：模拟记录已写；真机项留给本人）
- [ ] 7.3 删除 `/tmp/align`（本人已同意，但要等规格和测试都引用完）。
- [ ] 7.4 `relay-sandbox` 删不删由本人决定，不在这里动。
- [ ] 7.5 原规格任务 29 保持未勾选，等本人真机确认后再勾。
