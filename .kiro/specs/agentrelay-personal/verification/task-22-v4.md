# 任务 22：钉钉卡片按钮（2026-12-07）

分支 `v4/dingtalk-buttons`（worktree `~/project/agent-relay-wt/v4-dingtalk-buttons`），基于 `spec/write-mode-v3` 的 `7bfd274`。起因：主人真机看到的钉钉卡片（普通版）只能长按回复，提示多、加粗，比 kiro-bridge 的 Lark 卡片难看。主人定：钉钉用高级版卡片带按钮，普通版作兜底。

## 依据

- 普通版卡片的回调不支持 Stream，高级版在 `createAndDeliver` 里设 `callbackType: STREAM` 后回调走 `/v1.0/card/instances/callback`：[钉钉开发者百科「互动卡片概述」](https://open-dingtalk.github.io/developerpedia/docs/learn/card/intro)。
- 请求字段按官方 Go SDK `alibabacloud-go/dingtalk/card_1_0`（`CreateAndDeliverRequest`、`UpdateCardRequest`、`CopyTemplate`、`CreateTemplate`）和官方示例 `open-dingtalk/dingtalk-card-examples` 的 `helloworld/golang`：单聊 `openSpaceId` 为 `dtv1.card//IM_ROBOT.<staffId>`，`imRobotOpenDeliverModel` 为 `{spaceType: IM_ROBOT, robotCode}`，更新带 `updateCardDataByKey`；回调响应是 `{"response": {cardUpdateOptions, cardData: {cardParamMap}}}`（Stream SDK `card/handler.go`）。
- 模板分发：示例仓库说明导出的模板 JSON 可以在卡片平台「新建模板 → 更多 → 导入」。开放接口只有空模板的 `CreateTemplate` 和 `CopyTemplate`，不能写入模板内容，所以模板要先在卡片平台搭一次、导出，之后每个人导入。

## 做了什么

- 规格：requirements 去掉首版不做的「钉钉高级版卡片按钮」，R3.4、R4.1、R5.5、R5.7、R5.8、R5.10 加上带按钮的钉钉和兜底；design「钉钉企业应用机器人」的卡片、引导顺序、确认，以及卡片表；tasks 加任务 22。
- 迁移 `0002_dingtalk_card_buttons.sql`：`binding.card_template_id`，`dingtalk_card(biz_id, template_id)`。
- `internal/card/dingtalk/advanced.go`：模板变量（`title`、`status`、`body`、`footer`、`btn1_text/state`、`btn2_text/state`），`createAndDeliver` 和实例更新的请求体，回调响应，`slot` 解析，按钮换成长按提示（兜底用）。
- `internal/im/dingtalk`：有模板的线路发高级版卡片并记 `dingtalk_card`；更新按记录走同一种接口；模板或权限错误（4xx，令牌、限流、系统错误除外）时这个应用本次运行内改发普通版，这张卡片当场按普通版重发；订阅卡片回调，按 `outTrackId` 找卡片所属私聊和绑定，按 `slot` 和卡片现状取按钮，交给门禁和调度器，响应带回卡片现状；实现 `im.ButtonCards`。
- `internal/card`：`Notifier.pen` 按私聊问适配器要不要画按钮，带按钮的钉钉卡片和 Lark 一样出按钮、不写长按提示。
- 普通版（兜底）排版：标题前加状态符号（⏳ 🟠 ✅ ⚠️），长按提示不加粗，页脚去掉「（或发「#n 内容」）」，只留编号、执行器、用时、credits 和「长按回复可接着改」。快照 `internal/card/testdata/dingtalk/*.json` 已更新。
- 引导页「卡片按钮」一步（`dt-card`，在发布和发验证码之间）：显示模板说明、粘贴模板 ID（只核对 `.schema` 结尾的格式）、「先不用按钮」；改模板 ID 时同步到已存的绑定。有模板时验通多一项「按钮回调已收到」，点「收到了」后卡片改为已验通。
- 随包 `assets/dingtalk/agentrelay-card.md`：模板约定和搭建步骤；`build-app.sh` 拷进 `Contents/Resources/assets/dingtalk/`，`package.sh` 核对它在包里。

## 模拟验证（合成数据，fake 平台 `dingtalktest`）

- `TestButtonCardsSentAndUpdatedAsInstances`：有模板时发 `createAndDeliver`（模板、`STREAM`、`IM_ROBOT`、owner 的 `openSpaceId`、按钮变量），更新走实例接口并按 key，没有普通版请求。
- `TestTemplateRefusedFallsBackOnce`：模板被拒后同一张卡片按普通版只发一次、按钮换成提示、不留 `dingtalk_card` 行、之后不再画按钮、日志有错误码、更新走普通版接口。
- `TestButtonTaps`：他人、其他组织、群聊、没有按钮的 slot、缺 slot、未知卡片都不进调度器；本人点击得到按钮的 `Callback`、绑定 7、去重键和私聊；响应带回卡片变量；按钮置灰后点击不生效。
- `TestParamsAndWithoutButtons`、`TestDingTalkButtonsPerChat`、`TestCardStep`、`TestVerificationWithButton`（他人点击不算，本人点击后验通通过、卡片改为已验通、按钮置灰）。

## 没做、要真机或主人在场的

- **模板本身**：`assets/dingtalk/agentrelay-card.json` 由 `scripts/gen-dingtalk-template.py` 从官方示例「审批模板」（普通消息卡片，`im`、`NORMAL`）改出：第一行加粗标题和彩色状态标签，正文 markdown，分隔线，灰色小字，一排 6 个按钮（按 `btn<n>_state` 显示其一，回传参数 `slot`）。第一版从 helloworld（标准卡片）改出，主人导入后标题和标签不显示（卡片头没带过来），编辑器顶部出现 AI 卡片的「处理中 / 输出中 / 完成」，所以换了底子，标题不再放卡片头。新版还没导入过：`tag_color` 绑变量、按钮的显示条件、`widgetInfo` 沿用审批模板的旧编译结果是否在保存时重新生成，要看预览模式确认。导入不成时按 `agentrelay-card.md` 手工搭，再导出覆盖。
- **真机项**：互动卡片实例写权限的名称和是否要审批；`createAndDeliver` 对同一 `outTrackId` 重发的行为（创建结果不确定时会先按实例接口更新对账，再用同一 `outTrackId` 重发）；回调帧的 `messageId` 在平台重投时是否不变（去重键用它）；回调里 `userId` 是不是 staffId（`userIdType` 1）；模板 markdown 组件的长度上限（暂按普通版的 2000 字分页）；锁屏通知和更新是否提醒。
- 引导页「已配置」视图里改模板 ID：现在要回到向导的「卡片按钮」一步。
