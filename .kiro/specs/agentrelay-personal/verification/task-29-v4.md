# 任务 29 验证记录：Lark 交互对齐旧桥接

分支 `v4/lark-reply-cards`，接在任务 28 后面。提交：`f878452`（规格）、`01c8e70`（第 1 步）、`66fa56a`（第 2–4 步）。旧桥接（`~/.kiro/lark-bridge/bin/bridge.py` 的 `run_card`、`deliver`，以及 `ide_notify.py`、`ops.py`）只作参考，没有复制代码。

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

合并 main（`a502ec2`）后的 `8bd9f35` 重跑一次：`go test ./...`、`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过（`/tmp/t29-merge.log`，`TEST_EXIT=0`、`BUILD_EXIT=0`）。上面的 `/tmp/t28-all.log` 是顺延编号前的日志名。

## 真机验证（2026-12-09，Lark 私聊，主人截图）

安装同任务 28 的记录（`8bd9f35`，13:29）。

1. #8（15:12，「你执行一个1分钟内处理完的事情」，工作区 huiying）：
   - 结果消息这条链通了：原卡片标题「没做完｜你执行一个1分钟内处理完的事情」，正文只剩「结果在下面一条消息。」，没有按钮；结果另发一条，回复在本人消息下面，正文是失败原因，带蓝色「接着这件事」，页脚「#8 · Kiro · 长按回复可接着改」。
   - 这件事本身没跑：huiying 的 `.kiro/hooks/notify-on-task-done.json`（旧桥接的「Lark 任务完成推送」，12-04 起就在）命中 `kiro_config_in_workspace`。这是任务 1 定下的检查，不是这个分支的改动。Lark 线路上 huiying 的轮次 9–13 都是 `not_done(failed)`，都卡在这里。
   - 18:21 在 relay-sandbox 补测（#11 第 1 轮，round 14）：「在 README.md 末尾加一行今天的日期」17 秒做完（`done`）。任务卡片 21 记了 `result_card: 22`，回复在本人消息下面；结果卡片 22 另发（`kind=reminder`）。`card.content` 里只存标题，没有原消息全文。主人说做完了。手机响不响提醒，待主人确认。
2. 「每隔 10 秒往 notes.txt 追加一行，一共 20 行」（#11 第 2 轮，round 15）：18:22:19 弹出确认卡片「工作区以外的写入（redirect: outside）」（`ask.outside-write`），主人 18:22:30 点了同意。18:22:57 点「停止」，轮次记 `not_done(cancelled)`。任务卡片 23 原地更新（`desired_rev=sent_rev=8`），没有 `result_card`，没有另发消息。主人说做完了。
3. 18:23:31 点了按钮（`command/applied`），18:23:38 发「刚才加的那行改成英文日期」，进的是 #11（round 16，`done`），README.md 末行变成「December 9, 2026」，结果卡片 26 另发。注意：点按钮时当前的事本来就是 #11，这次没证明「接着这件事」能把别的事设为当前的事，这一点靠 `scheduler.TestContinueButton`。
4. IDE 推送：18:33 主人打开 IDE 完成推送，huiying 和 relay-sandbox 都写入了 `.kiro/hooks/agentrelay-ide-done.json`（`Stop` 时调用 `agentrelay ide-notify`）。18:35:16 relay-sandbox 的 IDE 会话结束一轮，记了 `ide_notice` 1；18:35:17 推送卡片 27 发出（`sent`），主人收到了。以前 IDE 完成推送发不出去，这次在真机上发出来了。
   - 没测：在推送上点「在手机上接着做」。这一点靠 `idesessions.TestNoticeButtonTakesOverOnce`。
5. 「接着这件事」是蓝色实心小按钮、靠左（15:12 截图）。「停止」「不同意」是不是红色、结果消息来时手机响不响提醒、重装后的「恢复在线」卡片，主人都没有确认。

## 主人提出的问题（2026-12-09，未解决）

主人看了过程中的卡片后说：「过程态不仅仅只更新卡片状态，每次都有一条新消息」，要求对齐旧桥接。对照 #11 发出的消息：

| 轮次 | 发出的消息（`card`） |
|---|---|
| round 14（做完） | 任务卡片 21（原地更新 5 次）、结果卡片 22 |
| round 15（确认后停止） | 任务卡片 23（原地更新 8 次）、确认卡片 24 |
| round 16（做完） | 任务卡片 25（原地更新 4 次）、结果卡片 26 |

旧桥接（`~/.kiro/lark-bridge/bin/bridge.py`）每发一句话也是一张进度卡片（`enqueue` 里的 `reply_card`），结束时另发一条结果消息（`deliver`），这两处一致。确认在旧桥接里是结束时的结果卡片带「同意」「不同意」（`run_card` 的 `confirm`），过程中不另发消息；这里是过程中另发一张确认卡片 24，这是已知的不同。主人说的「每次都有一条新消息」具体指哪一条，还没确认。所以任务 29 没有勾选。
