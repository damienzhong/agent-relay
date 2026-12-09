# 任务 27 验证记录：Lark 指令回复改成卡片，`/list` 和 `/ws` 带按钮

分支 `v4/lark-reply-cards`（worktree `~/project/agent-relay-wt/v4-lark-reply-cards`），基于 main 的 `2245094`。起因：主人真机截图里，Lark 上的 `/new`、`/status`、`/list` 是三条纯文本，比旧桥接（`~/.kiro/lark-bridge`）的卡片难看；`/status` 还列出「钉钉 · Codex」线路。旧桥接只作排版参考，没有复制代码。

## 改动

- 第 1 步（`d191580`）：`/status` 只列这个私聊所在的线路。暂停原因、`/ws` 没有文件夹、帮助里的「AI 助手」「AI」，在知道执行器时写执行器名（「Kiro 的登录过期了」「Kiro 直接在当前分支上改」）。`/use` 遇到线路暂停时，回复里的「执行器」也换成执行器名。
- 第 2 步（`2315974`）：
  - Lark 上的指令回复发成卡片：标题按结果着色，正文每行一个粗体标签，次要信息用灰色小字，提示放在页脚。卡片不记入 `card` 表，带幂等键重试；超过一页或请求体预算时退回文本分页。钉钉照旧发文本。
  - 卡片模型：`im.Card` 加了 `Subtitle` 和 `Rows`，`internal/card/lark` 把每一行画成「左边文字和灰色说明、右边小按钮」，行之间加分隔线。
  - `/list`：卡片标题是「最近的 Kiro 会话」。会话都在一个工作区时，工作区名放在副标题，不在每行重复。每项带「接着做」按钮，按钮值是 `{"session_id": …}`。
  - `/ws`：当前工作区标绿色「当前」，其他工作区带「切换」按钮，按钮值是 `{"workspace_id": …}`。
  - `scheduler.Sessions.List` 改为返回 `SessionList`（文本加条目）。`Use` 改为接收 `SessionPick`（编号或会话 ID）。
  - 「接着做」只认这个私聊最新一次 `/list` 里的会话 ID。当前任务就是从这个会话接手的时，点按钮不再接手，`/use <编号>` 照旧再接手一次。
  - 「切换」只按工作区 ID 切换。工作区属于另一个执行器或已被移除时，回复工作区列表。
  - devchat 能显示行和行按钮，也能点击它们。e2e 的 `waitText` 能读 Lark 指令回复卡片。Lark 的 e2e `ws` 一步改为点「切换」。

## 模拟验证（2026-12-09）

- `go test ./...` 全部通过，`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过（日志 `/tmp/t27-all.log`，`TEST_EXIT=0`、`BUILD_EXIT=0`）。
- 新增的守护测试：
  - `card.TestStatusOnlyThisLine`：Lark 私聊的 `/status` 不出现「钉钉」「Codex」，钉钉私聊的不出现「Lark」「Kiro」；帮助写「Kiro 直接…」。
  - `card.TestLarkReplyCards`：37 种回复的 Lark 卡片 JSON 快照，存在 `internal/card/testdata/lark/replies/`。钉钉文本快照只有第 1 步的改动（去掉另一条线路，补了带执行器的用例）。
  - `card.TestLarkReplyCardContent`：`/status` 卡片只有本线路；`/list` 的副标题和每行的会话 ID 正确，标题里的 `*`、`#` 已转义；`/ws` 只有非当前项带「切换」。
  - `card.TestLarkReplySentAsCard`：Lark 上发一张卡片，回复在本人消息下面；第一次发送结果不确定时，用同一幂等键重发；不写 `card` 表。钉钉发文本；超长回复退回文本分页。
  - `card.TestRepliesNeverCarryCredentials`：加了带密钥的 `/list` 条目（标题、工作区名、副标题），发出的内容里没有密钥。
  - `lark.TestValues`：`session_id`、`workspace_id` 只接受单键形状；多键、空值、超长会话 ID、`0`、`-2`、`02`、`2 OR 1` 都拒收。
  - `router` 的按钮用例：「接着做」路由成 `UseSession`，「切换」路由成 `SwitchWorkspace`，伪造 ID 和多余选项都忽略。
  - `scheduler.TestWorkspaceButton`：按 ID 切换。另一个执行器的工作区、已移除的工作区都不切换，回复列表。重复投递不再回复。
  - `idesessions.TestListButtonTakesOverOnce`：点一次接手，建 1 个任务；重复投递和第二次点击都不再建任务，第二次回复「已经接手过」；之后 `/use 2` 照旧接手。
  - `idesessions.TestListButtonOfAnOldList`：还没发过 `/list` 时点，或者点的会话不在最新列表里，都回复「先重新发 /list」，不建任务。
- 他人点击、其他 App 和其他租户的点击，沿用适配器的 `im.Check`（按钮回调核对发送人、App、租户和私聊），不受按钮类型影响，已有测试覆盖。

## 真机验证（待主人做）

装开发包后在 Lark 私聊里依次操作，并截图：

1. `/status`：只有「线路：Lark · Kiro 正常」。
2. `/list`：标题「最近的 Kiro 会话」，副标题 huiying，每行有「接着做」。点一行，收到「已接手…」；再点同一行，收到「已经接手过…」。
3. `/ws`：当前项标绿色「当前」。点另一项的「切换」，收到「已换文件夹」卡片。
4. `/new`、`/help`：都是卡片。
5. 待实测：点了指令回复卡片上的按钮之后，回调响应不带卡片，Lark 客户端会不会提示出错。

这台 Mac 上 `/Applications/AgentRelay.app` 正被另一个会话（任务 26）使用，这一轮没有覆盖安装。
