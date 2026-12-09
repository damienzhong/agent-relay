# 任务 28 验证记录：Lark 交互对齐旧桥接

分支 `v4/lark-reply-cards`，接在任务 27 后面。提交：`f878452`（规格）、`01c8e70`（第 1 步）、`66fa56a`（第 2–4 步）。旧桥接（`~/.kiro/lark-bridge/bin/bridge.py` 的 `run_card`、`deliver`，以及 `ide_notify.py`、`ops.py`）只作参考，没有复制代码。

## 改动

- 第 1 步：
  - 运行状态通知（恢复在线、依赖缺失、依赖恢复、每日状态）、「有文件没收到」、「原来的文件夹已移除」这几种回复，以前在 `card.replyText` 里没有文案，生成空文本后被丢掉；这次补上了。
  - ops 用 `Reply.Word` 标出通知种类，Lark 上按种类画成卡片：恢复在线橙、依赖缺失红、依赖已恢复绿、每日状态蓝。
- 第 2 步（结果消息）：
  - 一轮结束（本人停止除外）时，调度器登记一张结果卡片（`card.kind` 沿用 `reminder`，不改库表），不再发完成提醒。
  - 卡片层把结束时的内容画在结果卡片上，回复在本人消息下面，续页跟在它后面；原任务卡片正文改为「结果在下面一条消息。」。
  - 发回的文件改为回复在本人消息下面。后台重启过、不知道本人消息时，回复在任务卡片下面。
  - 删掉了只给完成提醒用的 `scheduler.Reminder`、`applyReminder`、`reminderAfter`、`plainLine`、`taskCardOf`、`firstLine`、`execOf`、`isPause`。
- 第 3 步：
  - 任务卡片标题带本人消息的前 24 字（「正在做｜…」），`config.summary` 相同。
  - 排队中和正在做的卡片引用本人消息（最多 300 字），轮次结束时从 `card.content` 里去掉。
  - Lark 按钮改成小号、靠左排：「停止」「不同意」红色，「同意」等主按钮蓝色实心。
  - IDE 推送标题改为「IDE 做完了｜<会话标题>」，页脚「IDE · <工作区>」。
- 第 4 步：
  - 结束卡片（结果消息，以及本人停止后原地更新的卡片）带「接着这件事」，按钮值 `task_id` 加 `action: continue`，点了经 `task.Store.SetCurrentTask` 把这件事设为当前的事。
  - IDE 推送带「在手机上接着做」，按钮值 `notice_id`，点了经 `Sessions.Resume` 接手这个会话；当前的事就是从这个会话接手的时，不再接手。
  - 修了一个已有的问题：idesessions 发出的 `scheduler.IDENotice` 以前没被 `card.Notifier` 处理，IDE 完成推送一直发不出去。现在用 idesessions 登记好的卡片 ID 发出。

## 模拟验证（2026-12-09）

- `go test ./...` 通过，`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过（`/tmp/t28-all.log`，`TEST_EXIT=0`、`BUILD_EXIT=0`）。
- 守护测试：
  - `card.TestReplyTexts` 和 `card.TestLarkReplyCards`：通知、有文件没收到、换了文件夹，每种都有文字和卡片快照。
  - `card.TestResultMessageAndPagesFollowIt`：结果卡片回复在本人消息下面；第一次发送失败后重试；续页按顺序回复在结果卡片下面；原卡片只剩一行，没有按钮；引用结果卡片或续页回复，都找到这件事。
  - `card.TestStoppedRoundEndsInPlace`、`scheduler.flowStop`：本人停止时不另发，原地更新，带「接着这件事」。
  - `scheduler.flowTimeout`（原来检查完成提醒的那一段）：结束时登记了结果卡片，`kind` 是 `reminder`。
  - `card.TestEndedCardsKeepOnlyTheTitle`：轮次结束后，任务卡片和结果卡片的 `card.content` 里只剩前 24 字，没有原消息全文。
  - `card.TestRepliesNeverCarryCredentials`：结果卡片也走凭据筛查。
  - `lark.TestValues`：`continue`、`notice_id` 的形状对；多键、`0`、非数字的值都拒收。
  - `router` 的按钮用例：两种新按钮路由正确，伪造 ID 忽略。
  - `scheduler.TestContinueButton`：点了之后下一条消息接着那件事；另一个私聊的任务不生效；重复投递不再回复。
  - `idesessions.TestNoticeButtonTakesOverOnce`：点一次接手、不建轮次；重复投递和第二次点击都不再接手；别的私聊的推送卡片、不存在的卡片都不生效。
  - `app` e2e：四种组合下，做完的卡片都读到结果消息；文件回复在本人消息下面。
- Lark 和钉钉的卡片快照都已更新：标题带原消息、按钮样式、新增 `task-done-pointer`、IDE 推送。

## 真机验证（待主人做）

在 Lark 私聊里依次操作，并截图：

1. 一件 1 分钟内做完的事：结果另发一条，手机响提醒；原卡片显示「结果在下面一条消息。」。
2. 一件做到一半点「停止」的事：原地更新，不另发。
3. 在结果消息上点「接着这件事」，再发一句话，确认接着的是那件事。
4. 打开 IDE 完成推送，在推送上点「在手机上接着做」。
5. 看一眼按钮的颜色和大小。
