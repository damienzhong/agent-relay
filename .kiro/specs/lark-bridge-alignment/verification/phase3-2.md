# 3.2 同意后另发新进度卡片（R1.4）

分支 `feat/progress-card-after-approval`，基于 main 的 `0ebb9a1`。只做了模拟验证，真机留给本人。

## 做法

- `task.MoveRoundCard(round, old, card)`：同一事务里新建 task 卡片，把 `round.card_id` 从旧卡片换成它。已经换过的再调一次，返回当前卡片，不新建。旧卡片仍带 `task_id`，长按回复旧卡片照旧接着这件事。
- 调度器 `decided`：同意，并且这一轮还在继续（Kiro 插入了续跑，或者 Codex 的运行还在等这个判定）时，先 `moveCard`，再唤醒 Codex 的判定。这样这一轮剩下的步骤和结束都落在新卡片上。之前的顺序是先唤醒，Codex 很快做完时结束会写回旧卡片，测试里重复跑抓到过这个问题。
- 卡片层：`TaskCard.Moved` 让旧卡片收成灰色「等你确认｜<标题>」，正文「已同意，进度在下面的卡片里 ↓（之前 N 步）」，没有按钮，之后发给它的更新都忽略。新卡片的第一次更新带 `From`（沿用旧卡片的标题、引用、工作区名）和 `Under`（回复在确认卡片下面，确认卡片还没发出时退回本人消息）。
- 不同意、超时、停止不换卡片。

## 自动化验证

- `go test ./...`、`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过。
- 新增：
  - `task.TestMoveRoundCard`
  - `scheduler.TestApprovedRoundMovesToANewCard`（Kiro、Codex 各一次，`-count=10` 通过）
  - `scheduler.TestDeclinedRoundKeepsItsCard`
  - `card.TestApprovedRoundMovesToANewCard`
  - 快照 `task-moved`（Lark、钉钉）
- 改动：`card.TestCardRetryDoesNotRerunOrReask` 原来断言第一张任务卡片最后是「结果在下面一条消息」，现在第一张收成「等你确认｜…」，结果指针在新卡片上。新卡片在这一轮做完后才第一次发出时，结束内容在它的首次发送里，断言按「首次发送或最后一次更新」取（`-count=40` 通过）。

## 真机要看的（Lark 私聊）

1. 派一件会触发确认的事（例如「装个 left-pad 依赖」），点「同意」。
2. 看到：原任务卡片变灰「等你确认｜…」「已同意，进度在下面的卡片里 ↓」；确认卡片变灰；确认卡片下面出现新的「执行中｜…」卡片，步骤接着刷新；做完后新卡片变成「结果在下面一条消息」，结果消息照旧回复在本人消息下面。
3. 点「不同意」时只有确认卡片变灰，原任务卡片接着刷新。
