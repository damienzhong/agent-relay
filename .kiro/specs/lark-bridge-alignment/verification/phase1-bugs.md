# 阶段 1：六个已核实缺陷（模拟验证）

- 分支：`v5/lark-bridge-alignment`，提交 52455de、4da4625、6712096、9a38eb6、27788ef、5329a36。
- 每个缺陷先写会失败的测试，确认失败后再改代码。
- 全量：`go test ./...` 通过（日志 `TEST_EXIT=0`）。交叉编译 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过（`BUILD_EXIT=0`）。
- 这些都是模拟结果（调度器和卡片层的测试夹具，不接 Lark）。真机结果未做，见最后一节。

## 结果

| # | 缺陷 | 复现的失败 | 修法 | 对应测试 |
| --- | --- | --- | --- | --- |
| 1 | 按钮停止另发「已停下」 | 按钮停止后多出一条 `stopped` 回复 | 按钮来源的停止不回复，只原地更新任务卡 | `TestStopButtonAnswersInPlace`，`flowStop` 里 Lark 分支 |
| 2 | 没发出去的文件不显示 | 没有「附件没发出去」卡片 | 新回复类型 `ReplyFilesNotSent`，红色，在结果消息投递后回复 | `TestRefusedFilesGetARedCard` |
| 3 | 结果消息失败后原卡片停在指针 | 任务卡仍是「结果在下面一条消息。」 | 结果卡连续失败 5 次后放弃，回调把回复写回任务卡（`ResultLost`） | `TestResultGivenUpWritesBackInPlace` |
| 4 | `/stop` 被当成任务 | `/stop` 解析成普通文本 | 新动作 `StopAll`，停这个私聊全部在跑和排队任务，一条回复 | router 的 `/stop` 用例，`TestStopAllStopsTheChatsTasks` |
| 5 | 确认卡没回复在本人消息下 | `ReplyTo` 为空 | 确认卡带上这一轮的本人消息 ID | `TestApprovalCardAnswersTheOwnersMessage` |
| 6 | 重启重排卡写「排在 #n 之后」 | 正文含 `排在 #22` | 带 `NoteRequeued` 的排队卡不写排队说明 | `TestRequeuedCardDoesNotWaitBehindItself` |

## 对原问题描述的修正

- 缺陷 1 的原因不是「回调没有消息 ID」。Lark 的卡片回调带 `open_message_id`，`internal/im/lark/inbound.go` 的 `ParseCallback` 解析进了 `Inbound.CardMessage`，但转成 `im.Event` 时没有带过去。真正的原因是停止的回复没有回复位置，只能另发新消息。修法没有用到消息 ID。
- 缺陷 2 的旧路径：`internal/card/apply.go` 的 `pageReply` 会从回复正文里再找一次 `【图片】`/`【文件】` 行，交给 `sendFiles`。`internal/card` 没有配置 `Files` 时，就写「这个版本还不能发回文件」。调度器已先把文件行从回复里去掉，所以生产上不会走到这条路径。这里保留没动，阶段 2 统一清理。

## 已知未覆盖

- 缺陷 3 的测试只覆盖结果卡连续失败的路径。结果卡发送成功后又被 Lark 改成其他状态的情况，没有单独测试。
- 缺陷 2 的「附件没发出去」卡片目前排在结果消息后面，但还没有排在续页和文件后面。这是规格 R4.5 的顺序，放在阶段 2 的 2.6 项做。

## 真机（未做，由本人完成）

- 停止按钮：点「中止」后卡片是否原地变灰，没有新消息。
- `/stop`：在 `~/project/relay-sandbox` 的私聊里发送，看回复数量。
- 确认卡：是否回复在本人消息下面，提醒是否响。
- 结果消息失败的回退：需要断网或拒绝发送才能触发，模拟之外无法在真机上稳定复现。
