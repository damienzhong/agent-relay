# 任务 17（v4）验证记录：Lark 渠道

2026-12-07，无人值守，分支 `v4/task17-lark`（从 `spec/write-mode-v3` 的 `38c7cbd` 开出），worktree `agent-relay-wt/v4-task17-lark`。全部为模拟测试：Lark 是 `internal/im/lark/larktest` 的假平台（httptest：tenant token、消息接口、上传和消息资源、长连接的 endpoint 加一个说 SDK 帧协议的 websocket、accounts 域的设备授权注册），事件和回调载荷按开放平台文档的字段合成；钥匙串是假实现；数据库和状态文件在 `t.TempDir()`。没有连真实的 Lark，没有读钥匙串，没有运行 Kiro、Codex。

## 结论

- 新建 `internal/im/lark`（适配器，实现 `im.Adapter` 和 `im.Files`）、`internal/im/lark/larksetup`（引导页的渠道步骤提供者，实现 `setup.ChannelProvider`）、`internal/im/lark/larktest`（测试用的假平台）。
- `im.TextMessage` 加了幂等键 `Key`，`internal/card` 发文本时传它（任务 12 记录「对规格的影响」第 9 条）。`internal/card/lark` 按文档核对过，没有要改的地方（见「规格没写、本任务自己定的细节」11）。
- 长连接用官方 SDK `github.com/larksuite/oapi-sdk-go/v3` v3.14.0（当前最新，commit `096eb92`，与 `prototype.html#research` 读的是同一个版本）的 `ws.Client` 和 `dispatcher`，扫码用它的 `registration.RegisterApp`；开放平台的 REST 接口由适配器按文档自己发（理由见细节 2）。
- 任务说明列出的测试都有对应的测试函数并通过（见「测试清单」）；6 个反证都让对应的测试失败（见「关键反证」）。
- 要求的检查最终一轮全部通过：`gofmt -l internal cmd` 无输出，`go vet ./...`、`go test ./...`、`go test -race ./internal/im/... ./internal/card/...`、`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。开发中遇到的两个偶发失败（`internal/card` 一个测试在基线上也会出现的假时钟竞争，已在测试里修；`internal/control` 已知的偶发失败，没改）见「命令和结果」。
- 真机项全部阻塞（没有 Lark 国际版测试租户和手机），列在「真机项」，按那里的步骤可以补测。tasks.md 任务 17 没有勾选。

## 改了什么

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `internal/im` | `im.go` | `TextMessage.Key`：发送的幂等键，同一次发送的重试相同；Lark 当 `uuid` 发（平台一小时内同一 uuid 只发一条），空则不带 |
| `internal/card` | `send.go`、`apply.go` | 文本回复每页一个键（`queueText` 生成，同一页重试不变，不跨重启：文本回复本来就不跨重启）；完成提醒这类 `card` 表里的一行文本用卡片自己的键（存在 `card.content`，重启后重试也不变）；超过 14 天改发的文本用 `<卡片键>-<修订号>`（同一修订号重试不变，换修订号换键，最长 36+1+位数，在 50 个字符以内） |
| | `textkey_test.go`、`helpers_test.go`、`screen_test.go` | 三个新测试；假发送器记下文本的键；`TestRepliesNeverCarryCredentials` 在推假时钟前先等 `Run` 停稳（见「命令和结果」，只改测试） |
| `internal/im/lark` | `channel.go` | `Config`、`New`、`Receive`（按生效线路保持长连接，每 30 秒核对一次）、`Sync`、`Hold`/`Release`（引导页的应用）、`Status`、`Secrets`、`Dropped`、`CheckCredentials`、`AddHook`、`Close` |
| | `conn.go` | 每个应用一条长连接：SDK `ws.Client`（`WithDomain`、`WithHttpClient`、`WithEventHandler`、安静的日志、`OnReady`/`OnReconnecting`/`OnReconnected`/`OnDisconnected`/`OnError`），连接状态和原因码；SDK 放弃后 5 秒起翻倍、最长 5 分钟重来，凭据被拒时 5 分钟 |
| | `inbound.go` | `ParseMessage`、`ParseCallback`、`ParseMenu`：从事件本身取身份字段（App、租户、发送人或操作人 `open_id`、私聊、会话类型）、`parent_id`、文本和附件引用、去重键 |
| | `dispatch.go` | 事件进来后先过钩子（引导页），再按生效线路过 `im.Gate`；消息和菜单各起一个 goroutine 交给 `Receive` 的 handler，立即应答；按钮回调等 handler 最多 2 秒，再用 `Latest` 取卡片作为应答 |
| | `outbound.go` | `SendCard`、`UpdateCard`、`SendText`、`Download`、`SendFile` |
| | `client.go` | 开放平台客户端：tenant token（每个应用一份，过期前 5 分钟换；平台说 token 无效时换了再发一次）、发送、回复、PATCH、上传图片和文件（multipart）、下载消息资源（流式） |
| | `errors.go` | `Error`（`Permanent`、`TooOld`、`RetryAfter` 三个方法给 `internal/card` 用；`Error()` 只有操作和码，不含平台消息和请求体）、平台码 |
| | `limiter.go`、`apps.go` | 每条消息每秒 5 次更新、每个私聊每秒 5 次发送、14 天、请求体上限；按私聊或消息找应用、按钥匙串引用读密钥 |
| | `bindings.go` | 频道 ID `lark`、平台 `larksuite`、钥匙串服务 `agentrelay.lark` 和引用格式、生效线路和绑定的查询 |
| | `stdout.go` | `QuietStdout`、`FilterSDKLines`、`SDKLine`、`FlushStdout` |
| `internal/im/lark/larksetup` | `provider.go`、`flow.go`、`steps.go` | `Config`、`New`、`Close`、`ID`、`Choice`、`Steps`（两种模式的步骤和文案，取自 `setup-web-v4.html` 并按 design 调整） |
| | `register.go` | 扫码：`RegisterApp` 加最小模板、二维码 PNG、品牌校验、各种结果 |
| | `checks.go`、`checks_app.go` | `Check`、`Submit`、`Act`：每一步的检查函数 |
| | `bind.go`、`methods.go` | 一次性验证码、绑定候选、`Candidate`、`Bound`（欢迎语）、`Reject`；`StartVerify`、`VerifyStatus`；菜单点击 |
| | `verify.go` | 验通的四个环节 |
| | `state.go` | 状态文件 `lark-setup.json`（0600，原子替换，不含密钥） |
| `internal/im/lark/larktest` | `server.go`、`ws.go`、`events.go` | 假平台和合成事件 |
| 根目录 | `go.mod`、`go.sum` | 加 `github.com/larksuite/oapi-sdk-go/v3 v3.14.0`、`github.com/skip2/go-qrcode`（二维码，MIT，无依赖）；`github.com/gorilla/websocket` 改为直接依赖（假平台用），`github.com/gogo/protobuf` 为 SDK 的间接依赖 |

## 规格没写、本任务自己定的细节

1. **一个应用一条长连接，适配器和引导页共用。** 平台把一个应用的事件随机交给它的某一条长连接（`prototype.html#research`「多连接」），所以引导页（`larksetup`）不另开连接，而是用 `Channel.Hold` 让同一个 `Channel` 连着正在配置的应用，并用钩子（`AddHook`）在过闸门之前看到验证码和验通消息、验通按钮。钩子认出的消息（文本正好是当前或上一个验证码、当前验通口令）一律吞掉，不会变成任务；别的照常过闸门。
2. **REST 由适配器自己发，长连接和扫码用 SDK。** SDK 的 REST 客户端有三处不合用：请求体用 `json.Marshal` 重新编码（`<`、`>`、`&` 变成 `\u003c` 之类，卡片的实体转义和 `<font>` 会把请求体撑大，`internal/card` 按 28 KB 规划、30 KB 检查的大小就不是实际发出的大小）；`lark.WithTokenCache` 会替换进程级的 token 管理器；下载消息资源先把整份文件读进内存（最大 100 MB）。所以发送、回复、PATCH、上传、下载按开放平台文档的路径和字段自己发，请求体就是 `internal/card/lark` 给的字节；token 每个应用一份。长连接（帧协议、重连）和设备授权注册用 SDK。
3. **接口域名。** API 和长连接用 SDK 的 `LarkBaseUrl`（`https://open.larksuite.com`，变量 `lark.BaseURL`，`Config.BaseURL` 可注入）；扫码的 accounts 域用 `https://accounts.larksuite.com`（SDK 的 `LarkDomain` 默认值，`larksetup.AccountsURL`，`Config.AccountsURL` 可注入），begin 也发到这里（`Options.Domain`），二维码就是 larksuite.com 的链接，不访问飞书域名。design 写「选用经实测的 Lark 国际版端点」，没有实测，见「对规格的影响」2。
4. **入站核对。** 发送人取 `sender.sender_id.open_id`，只在 `sender_type` 为 `user` 时有（机器人回声、应用发的消息发送人为空，按 `DropSender` 丢）；租户取 header 的 `tenant_key`，发送人或操作人的 `tenant_key` 与它不同（外部联系人）时写成 `external:<租户>`，按 `DropTenant` 丢；`chat_type` 只有 `p2p` 算单聊，其余（`group`、话题群、空）都按群聊丢。按钮回调的私聊取 `context.open_chat_id`，会话类型留空（`im.Check` 已允许）；菜单事件没有私聊。没有本 App 生效线路的事件和其他线路比，丢弃原因记为「其他 App」。去重键：消息用 `message_id`（重投时不变），回调和菜单用 header 的 `event_id`。
5. **事件的应答。** 消息和菜单：闸门放行后各起一个 goroutine 交给 handler，立即应答平台；丢弃的也立即应答（不要重投）；放行了但 `Receive` 没在跑时回错误，让平台过一会儿重投。按钮回调：handler 在自己的 goroutine 里跑，最多等 2 秒（平台要 3 秒内应答），然后 `Latest(open_message_id)` 最多 600 毫秒，把这张卡片现在该显示的样子作为应答（`lark.CallbackResponse`，`card.type` 为 `raw`）；`Latest` 不认识这张卡片时只回空应答（卡片不变）；应答按 SDK 的 `json.Marshal` 编码超过 30 KB 时只回 toast。别人点的：不交给 handler，应答为卡片现状加 toast「只有绑定的本人能操作这张卡片」。
6. **发送。** `SendCard`：`m.ReplyTo` 为空时 `POST /open-apis/im/v1/messages?receive_id_type=chat_id`（`lark.CreateBody`），否则 `POST /open-apis/im/v1/messages/:id/reply`（`lark.ReplyBody`），`uuid` 为 `m.Key`（超过 50 个字符时用它的摘要）。被回复的消息已撤回或删除（230011、230110）时，同一个 uuid 改为发新消息。`SendText` 同理，`msg_type` 为 `text`，`content` 为 `{"text": …}`，请求体上限 150 KB。卡片的按钮值不合法时本地拒绝，码 230099（`Permanent`）。
7. **平台限制在适配器里再守一遍**（`internal/card` 已经按这些限制排队，这里是最后一道）：同一条消息 1 秒内第 6 次 PATCH 不发，返回本地错误，码 230020，`RetryAfter` 为到窗口空出的时间；本进程发出满 14 天的消息不发 PATCH，返回码 230031（`TooOld`）；重启前发的消息本进程不知道发送时间，由平台的 230031 判断；请求体超过 30 KB（文本 150 KB）不发，码 230025（`Permanent`）；同一私聊 1 秒内第 6 次发送不发，返回 230020。文件消息（`SendFile`，附件服务不重试）遇到私聊限频时等到窗口空出再发一次。平台自己的限频（230020、99991400、HTTP 429）也是 `RetryAfter`，等待时间取 `x-ogw-ratelimit-reset`，没有时 1 秒。
8. **找应用。** 出站消息只带私聊或消息 ID：私聊按 `binding.owner_chat_id`（含草稿，验通卡片发到草稿的私聊）找应用；消息先看本进程发过的，再看 `card.platform_id` 所在的私聊；都找不到而本进程只知道一个应用时用它。密钥按 `binding.keychain_ref` 从钥匙串读一次后留在内存（`Secrets()` 给卡片筛查用）。
9. **附件。** 图片消息、富文本里的 `img` 为图片；文件、音频（没有名字时叫 `audio.opus`）、视频（`media`，也包括富文本里的 `media`）为文件，下载时 `type=file`。富文本的文字部分（`text`、`a` 加链接、`at` 写成 `@名字`、`code_block` 写成代码块、`hr`）拼成消息文本。文本开头的 `@_user_N` 占位去掉，「@机器人 停止」仍是停止。上传：图片 `image_type=message`；文件的 `file_type` 为 `pdf`、`doc`、`xls`、`ppt`（含 docx 等），其余（含 mp4、opus）为 `stream`，避免要求发视频或语音消息。下载码映射：99991672（缺权限）和 230027 为 `im.ErrNoFilePermission`；234003、234004、234009、234037、234038、234040、234043、230110、230011 和 HTTP 404 为 `im.ErrFileUnavailable`。
10. **stdout。** SDK 往标准输出写两处：`RegisterApp` 轮询时的 `tenant brand: <品牌>`，`dispatcher.NewEventDispatcher` 构造时的 `[Info] [event-dispatch is ready]`（选项生效之前就打了）。`QuietStdout` 在进程里只装一次：把 `os.Stdout` 换成管道，逐行转发到原来的标准输出，只去掉这两种行；`New` 和每次扫码前都调用它。后台退出前可以调 `FlushStdout` 把管道里的行送完。SDK 其余的日志都经适配器的 logger：debug、info（可能带原始载荷）丢掉，warn、error 只留前 160 字节。
11. **`internal/card/lark` 按文档核对，没有改。** 卡片 JSON 2.0（`schema`、`config.update_multi`、`config.summary`、header、markdown 的 `text_size: notation`、`column_set`、按钮 `behaviors[].type: callback`）、三种请求体（发送、回复、PATCH 的 `content`）、回调应答（`toast` 的 `type`、`card.type: raw` 加卡片 JSON）都与文档一致。文本、图片、文件消息的请求体在适配器里拼（它们不是卡片）。
12. **扫码的状态机。** 第一次点检查（按钮「显示二维码」）启动 `RegisterApp` 并等二维码（最多 10 秒），检查项「机器人已创建」为等待中，页面随后按等待项刷新，扫码确认后自动前进；`Steps` 只读内存（每次刷新都调，不能联网），所以不能一打开就生成二维码。过期（SDK 的 `ExpiredError`，或者轮询请求撞上链接寿命的 `context.DeadlineExceeded`，后者是测试里撞出来的）、拒绝、飞书、其他注册错误、连不上，都只报告一次，下一次检查重新开始（新二维码）。品牌：返回了 `tenant_brand` 且不是 `lark` 拒绝；凭据必须能在 `open.larksuite.com` 换到 tenant token，没有返回品牌时以此为准，换不到按飞书处理；被拒的应用不存密钥。成功后密钥写进钥匙串 `agentrelay.lark/<App ID>`，状态文件记 App ID、扫码人 `open_id` 和品牌，`Hold` 建立长连接。最小模板：`Preset: false`，权限 `im:message.p2p_msg:readonly`、`im:message:send_as_bot`、`im:resource`，事件 `im.message.receive_v1`（开了菜单再加 `application.bot.menu_v6`），回调 `card.action.trigger`，`CreateOnly`，应用名预填「AgentRelay · {user}」。
13. **已有应用。** 「准备应用」只记录确认；凭据表单的 App Secret 由引导页先写到 `agentrelay.lark/pending`，`Submit` 读出（去掉首尾空白）、在 Lark 国际版上换 token 验证，通过后移到 `agentrelay.lark/<App ID>` 并删掉 pending，再 `Hold`，最多等 8 秒「连接在线」。机器人能力和三项权限用应用凭据查不到（P26），检查项为「只记录确认」，留给验证码那一步的真实消息。「保存事件订阅」要求连接在线，否则失败并指回凭据那一步；在线时订阅本身只记录确认（P26）。
14. **发布（两条路径都有，P26 查不到）。** 「我已发布，检查一下」记录确认；「已提交，等管理员审核」使检查为等待中，直到点「审核通过了」；扫码路径另有「不需要发布，下一步」。审核通过后后台不能自动发现（没有接口），验证码那一步的等待项（30 秒轮询，变化时通知）就是应用能用了以后第一个变化的地方。
15. **一次性验证码。** 「验证 XXXX-XX」（31 个不易混的字母数字），10 分钟、只用一次、属于正在配置的应用；比较前去掉空白和结尾的句号、感叹号并转大写，用常数时间比较。第一条合格的消息成为候选，之后同一个码都算「已用过」；过期、已用、发给了别的机器人、不是用户发的、不是私聊、发送人不在应用的租户、扫码路径下不是扫码人，各有原因码和改法。「是我」后 `Bound` 把码记为已用并往这个私聊发欢迎语（`card.Welcome`，工作区取第一个未移除的，绑定在选工作区之前时为空）；「不是我」作废这个码，页面换新码并提示「刚才的验证码已作废」。候选的摘要是收到的时间、会话类型和 `open_id` 末 6 位，App、租户、`open_id`、私聊 ID 放在详细信息里。
16. **扫码人核对（P27 没实测）。** `RegisterApp` 返回了 `open_id` 时，扫码路径要求验证码的发送人等于它，否则失败并指回扫码；没有返回时这一项只记录（「扫码时没有返回可比较的 open_id，只用验证码和「是我」确认（P27）」）。
17. **验通。** `StartVerify` 给出「验通 XXXX」和一次性的按钮 ID；本人这条消息走正式接收路径（同样的解析、去重键、`im.Check` 对草稿绑定核对身份），然后 `Notifier.Verify` 发验通卡片、原地更新一次；本人点「收到了」的回调同样核对后记下「按钮回调已收到」，卡片更新为「已验通」（等更新最多 1.8 秒），应答就是更新后的卡片。别人发的验通消息、别人点的按钮都不算。卡片发送或更新失败时检查项失败并说明，卡片渲染器自己会在 2 分钟内重试；引导页「试一下」这一步的修复按钮只认 `seen`、`not_seen`、`restart`，所以没有单独的「重试卡片更新」按钮，用「换一条」重来。验通状态在内存里，重启后由引导页重新 `StartVerify`。
18. **机器人菜单（P25）。** 「已配置」里没开时这一步跳过；开了以后步骤引导本人在开放平台配三项（`list`、`status`、`new`，推送事件）并订阅 `application.bot.menu_v6`，检查记录确认，收到绑定本人的菜单点击后显示「收到你在菜单里的点击」。适配器不看这个开关：绑定本人的菜单事件总是交给调度器（和发 `/status` 等价，只认本人）。
19. **状态文件** `<应用数据目录>/lark-setup.json`：模式、App ID、扫码人 `open_id`、品牌、各步确认时间、审核中标记；不含密钥。模式切换、重新扫码时清空重来。

## 测试清单

任务说明要求的测试和对应的测试函数（`internal/im/lark` 写作 `lark.`，`internal/im/lark/larksetup` 写作 `larksetup.`）：

| 要求 | 测试函数 |
| --- | --- |
| 入站核对：群聊、其他账号、其他 App、外部租户、机器人回声、重复投递 | `lark.TestInboundMessageChecks`（按文档字段合成的 `im.message.receive_v1`：本人单聊通过；群聊、群聊但私聊 ID 是本人的、其他账号、其他 App、外部联系人、另一个租户的应用、`sender_type: app`、另一个私聊各按原因丢；重投的去重键相同且为平台、应用和消息 ID；空事件丢）、`lark.TestReceiveOverLongConnection`（经假平台的长连接：本人消息带绑定 ID 到 handler，重投以同一个键到达，五种外来消息被应答并按原因计数，菜单到达） |
| 按钮回调：本人、他人、重复、过期、私聊不符 | `lark.TestInboundCallbackChecks`（本人通过；他人、外部操作人、其他 App、另一个私聊、多一个键的值、没有值各按原因丢；五种按钮值转成 `im.Callback`）、`lark.TestCallbackAnswersWithTheUpdatedCard`（本人点一次、再点一次、点一张不认识的旧卡片都交给 handler；他人点的不交给 handler） |
| 回调响应更新卡片 | `lark.TestCallbackAnswersWithTheUpdatedCard`（handler 处理完后应答带更新后的卡片：`card.type: raw`、`schema 2.0`、`update_multi`、新标题，3 秒内；他人点的应答为卡片现状加 toast；不认识的卡片不改）、`lark.TestSlowHandlerDoesNotDelayTheAnswer`（handler 卡住时按时应答卡片现状）、`larksetup.TestVerificationFourLinks`（真实的 `card.Notifier`：验通按钮的应答是「已验通」） |
| 卡片发送和更新的请求体与 uuid | `lark.TestCardBodiesAndUUID`（发送、回复、PATCH 的请求体与 `lark.CreateBody`/`ReplyBody`/`PatchBody` 逐字节相同；`msg_type: interactive`；`uuid` 为卡片键，同键重试得到同一条消息、平台只多一条；`receive_id_type=chat_id`；都带 tenant token）、`lark.TestTextUUIDAndRecalledReplyTarget`（文本的 uuid 和 `{"text": …}`；回复的目标已撤回时同 uuid 发新消息）、`card.TestTextPagesKeepTheirKeyAcrossRetries`、`card.TestReminderTextKeyIsTheCardKey`、`card.TestTooOldFallbackTextKey` |
| 限频（假时钟） | `lark.TestRateLimitsWithFakeClock`（同一条消息 5 次更新通过、第 6 次本地拒绝并有 `RetryAfter`、平台只收到 5 次，1 秒后再通过；同一私聊第 6 次发送同样；平台的 230020 带 `x-ogw-ratelimit-reset: 3` 时 `RetryAfter` 为 3 秒） |
| 14 天外的更新失败 | `lark.TestUpdatesOnlyWithin14Days`（假时钟 14 天差 1 分钟时能更新，满 14 天本地返回 `TooOld` 且不发请求；重启前发的卡片由平台回 230031，同样 `TooOld`） |
| 请求体 30 KB 和错误的种类 | `lark.TestBodySizeAndErrorKinds`（超过 30 KB 的卡片不发、`Permanent`；各平台码的 `Permanent`/`TooOld`/`RetryAfter`；`Error()` 不带平台消息） |
| 附件下载上传的请求 | `lark.TestDownloadMessageResource`（`GET /open-apis/im/v1/messages/:message_id/resources/:file_key?type=image|file`，流式取回字节）、`lark.TestSendFileUploadsThenSends`（先上传：图片 `image_type=message`，文件带 `file_type`（pdf / stream）和 `file_name`；再发 `image`/`file` 消息，回复在任务卡片下；空文件、超过 10 MB 的图片、超过 30 MB 的文件不上传） |
| 缺 `im:resource` 时的回复 | `lark.TestDownloadRefusals`（99991672 为 `im.ErrNoFilePermission`；合并转发、超过 100 MB、不在消息里为 `im.ErrFileUnavailable`）、`lark.TestMissingResourceScopeIsToldToTheOwner`（`attachments.Service.Stage` 经适配器下载，附件以 `no_permission` 拒收，回复本人的文字指回引导页） |
| 设备授权注册的各状态（假服务器）和品牌校验 | `larksetup.TestScanCreatesTheApp`（真实的 `registration.RegisterApp` 对假 accounts 域：第一次检查启动注册，二维码是能解码的 PNG，授权地址带 `addons`、`createOnly`、预填名；等待中 → 创建成功：四项通过、密钥只在钥匙串、状态文件和页面都没有密钥、连接在线；重启后不重新注册）、`larksetup.TestScanFailures`（过期、手机上拒绝（带「改用已有应用」）、飞书、没有品牌且 Lark 国际版不认凭据、accounts 域不应答；各自报告一次，被拒应用的密钥不存，下一次检查重新注册）、`larksetup.TestScanWithoutBrandAndSwitching`（没有返回品牌但凭据在 Lark 国际版有效时通过；重新扫码；两条路径来回切换后的步骤） |
| 绑定：过期、重放、非私聊、其他 open_id | `larksetup.TestCodeBindsTheOwner`（验证码经长连接到达，被钩子吃掉、不进调度器；候选摘要有时间、会话类型、open_id 末 6 位而没有完整 open_id，详细信息有 App、租户、open_id、私聊；绑定记录字段；`Bound` 后欢迎语发进这个私聊；重放已用的码不产生候选）、`larksetup.TestCodeRefusals`（群聊、外部租户、机器人回声、发给别的应用、过期、「不是我」作废后各自不产生候选并给出原因）、`larksetup.TestScanBindingChecksTheScanner`（扫码路径他人发的码失败并指回扫码，本人发的通过；扫码没有返回 open_id 时只记录） |
| stdout 屏蔽 | `lark.TestFilterSDKLines`、`lark.TestSDKStdoutLinesAreHidden`（子进程：`New` 和模拟的 `tenant brand:` 行都没出现在标准输出，其他行按顺序出现）、`larksetup.TestRegistrationStdoutLineHidden`（子进程：真实 `RegisterApp` 打印的 `tenant brand: lark` 没出现） |
| 步骤提供者的各检查状态 | `larksetup.TestExistingAppInOrder`（顺序：没有凭据时订阅失败并指回；错的 App ID、错的密钥；对的凭据（首尾有空格）：凭据、品牌通过，机器人能力和权限只记录，连接在线；密钥从 pending 移到 App 的条目；订阅在线时只记录且完成；连接断开后订阅失败并指回；发布：审核中为等待，通过后只记录）、`larksetup.TestVerificationFourLinks`（四个环节逐个从等待变通过，他人的消息和按钮不算；没有验通时提示重来）、`larksetup.TestMenuStepIsOptional`、`larksetup.TestScanPublishStep`、`larksetup.TestStepsTouchNoNetwork`（`Steps` 不发任何请求，也不启动注册） |

另外：`lark.TestInboundContent`（文本、开头的 @ 占位、图片、文件、音频、视频、富文本、`parent_id`）、`lark.TestInboundMenu`、`lark.TestHooksTakeEventsFirst`、`lark.TestNoReceiverAsksForRedelivery`、`lark.TestConnectionStates`（错误凭据的连接状态码；断线后自动重连并回调 `Reconnected`）、`lark.TestTenantTokenIsRefreshed`、`lark.TestUnknownChat`。

## 关键反证

在工作区外的副本里（`git archive HEAD` 解到 `/tmp/ar-t17/anti`，用完删除）逐个改坏，跑对应的测试，都失败；工作区里的代码没有这些改动。

| 改坏的地方 | 失败的测试和输出 |
| --- | --- |
| 1（关键）`QuietStdout` 直接返回 | `lark.TestSDKStdoutLinesAreHidden`：`SDK lines on standard output: … [Info] [event-dispatch is ready] / tenant brand: lark`；`larksetup.TestRegistrationStdoutLineHidden`：真实 SDK 的注册轮询在标准输出打出两行 `tenant brand: lark` |
| 2 按钮回调不等 handler 就应答（`callbackWait = 0`） | `lark.TestCallbackAnswersWithTheUpdatedCard`：应答的卡片还是点击前的样子 |
| 3 去掉每条消息每秒 5 次的检查 | `lark.TestRateLimitsWithFakeClock`：`sixth update: <nil>` |
| 4 去掉本地的 14 天检查 | `lark.TestUpdatesOnlyWithin14Days`：`after 14 days: <nil>` |
| 5 去掉扫码人核对 | `larksetup.TestScanBindingChecksTheScanner`：他人发的验证码成了候选（四项全部通过），等不到失败 |
| 6 验通消息不核对身份 | `larksetup.TestVerificationFourLinks`：`someone else's message counted: message=pass card_sent=waiting …` |

## 命令和结果

最终一轮在 `94a56ed` 上（本记录的提交只加了本文件），后台脚本依次执行，日志在工作区外（结束后删除）。机器上同时有别的 agent 在跑测试，负载 5–21。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过，无输出 |
| `go test -count=1 ./...` | 全部通过（37 个有测试的包 ok）；`internal/im/lark` 2.0 秒、`internal/im/lark/larksetup` 4.0 秒、`internal/card` 9.3 秒、`internal/scheduler` 57.1 秒、`internal/setup` 66.8 秒 |
| `go test -race -count=1 ./internal/im/... ./internal/card/...` | 全部通过：`im/lark` 6.2 秒、`im/lark/larksetup` 11.5 秒、`card` 20.7 秒 |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

开发中另跑：

| 命令 | 结果 |
| --- | --- |
| `go test -race -count=1 ./internal/im/lark/...`；`go test -count=3 ./internal/im/lark/larksetup/` | 通过 |
| `go test -count=1 ./internal/card/... ./internal/im/... ./internal/scheduler/...`（第一个提交之后） | 通过，`scheduler` 222 秒（当时负载 30 以上） |
| 第一轮全仓 `go test -count=1 ./...`（`3c8d8de`） | 除 `internal/control` 的 `TestPeerChecks` 外全部通过（「受管进程的连接没被拒」，与任务 12、13 记录的偶发失败相同；本任务没有改 `internal/control`、`internal/proc`，它也不依赖改过的包）；随后单独 `go test -count=1 ./internal/control/` 通过，最终一轮全仓也通过 |
| 第一轮 `go test -race ./internal/im/... ./internal/card/...`（`3c8d8de`） | `internal/card` 的 `TestRepliesNeverCarryCredentials` 失败：`the notifier did not settle: idle true, queue 0, inflight 0, next 14:30:01, now 14:30:01`。在基线 `38c7cbd` 的副本上 `-race -count=8` 同样失败 1 次，本分支 1 次，症状相同。原因在测试：`f.n.IDENotice(...)` 返回时 `Run` 还在跑，测试马上 `f.advance`，假时钟可能在 `Run` 读完时钟、还没装定时器时前进，定时器装在截止时间之后，之后再没人推时钟。`94a56ed` 在那里先 `f.settle()`（本任务新加的 `TestTextPagesKeepTheirKeyAcrossRetries` 有同样写法，一起改了），只改测试；改后两个测试 `-race -count=12`、同时另跑 `-race` 的 `im/lark` 加负载，全部通过 |
| 反证（见「关键反证」） | 6 处改坏都让对应测试失败 |

## 真机项（全部阻塞）

阻塞条件：没有 Lark 国际版测试租户（需要能创建企业自建应用、或允许成员扫码创建应用的租户），没有装了 Lark 的手机和第二个 Lark 账号（他人点击、他人发验证码），无人值守做不了手机操作。P25–P28 同样阻塞（`verification/task-1-v4.md`）。下面每一项写明条件和步骤，主人以后按此补测，把结果记到本文件。

前置：开发包装好并能打开引导页（任务 14、15、20 的组装就绪），本机能访问 `open.larksuite.com` 和 `accounts.larksuite.com`。

| 项 | 需要的条件 | 检查步骤和要记录的结果 |
| --- | --- | --- |
| 扫码新建（R3.1、P26、P27） | 允许成员创建应用的 Lark 国际版租户、手机 Lark | 选 Lark →「显示二维码」→ 手机扫码、确认创建。记录：begin 发到 `accounts.larksuite.com` 是否成功（不成功时去掉 `larksetup/register.go` 的 `Domain: p.accounts`，回到 SDK 默认的飞书域名 begin 再试，见「对规格的影响」2）；四个检查项；返回的 `tenant_brand`；返回的 `open_id` 是否等于之后发验证码的人在新应用下的 `open_id`（P27，日志或数据库 `binding.owner_user_id` 对照状态文件的 `scanner`）；扫码后是否还要发布或审核（P26）；拒绝和过期各做一次，看说明 |
| 飞书账号扫码 | 一个飞书账号 | 用飞书扫，应显示「这是飞书账号」，钥匙串里没有新条目 |
| 已有应用（R3.2、P26） | 有开发者权限的账号 | 按步骤建应用、开三项权限、贴凭据：「连接在线」出现后去「事件与回调」用长连接保存 `im.message.receive_v1` 和 `card.action.trigger`；记录平台是否在连接不在线时拒绝保存；发布并把可用范围设为本人；记录事件订阅和版本状态能否用应用凭据查到（P26，现在只记录确认） |
| 绑定（R3.3） | 手机 | 发验证码：候选显示时间、`p2p`、末 6 位，「是我」后手机收到欢迎语；再发一次同一个码不产生候选；在群里发、用另一个账号发、等 10 分钟后发，各看原因 |
| 验通（R4.1） | 手机 | 「试一下」发验通指令：手机收到验通卡片并原地变成「卡片能更新」，点「收到了」后变「已验通」；引导页四项依次通过；另一个账号点按钮不生效 |
| 按钮（R5.5、R5.7、R5.10） | 手机，第二个账号 | 确认卡片的同意和不同意；他人点击、重复点击、30 分钟后点击都不改变结果，卡片显示当前状态；「正在做」的停止按钮；普通文件夹任务的「放回我的文件夹」「先不放」和冲突卡片两个按钮。记录点击到卡片变灰的时间（应答直接带更新后的卡片） |
| 长按回复（R5.6、R5.7） | 手机 | 长按任务卡片回复内容接着做、回复「停止」；看 `parent_id` 定位到任务 |
| 锁屏提醒（R5.5） | 手机锁屏 | 确认卡片另发新消息，锁屏通知里看得到「等你确认：<摘要>」 |
| 附件（R5.14、P28） | 手机 | 发图片、文件、带图片的富文本、语音、视频，看收件目录和 prompt；只开最小模板三项权限时下载是否成功——开放平台文档写「获取消息中的资源文件」要 `im:message`、`im:message:readonly` 或 `im:message.history:readonly` 之一（见「对规格的影响」1），被拒时手机应收到「机器人没有读取消息文件的权限，回到电脑在引导页按提示开通」；AI 用【图片】/【文件】发回；10 MB、30 MB 上限的实际行为 |
| 菜单（R5.12、P25） | 有开发者权限 | 在「已配置」开菜单，按步骤配 `list`、`status`、`new`，发布后几分钟在手机上点「状态」，引导页这一步显示收到点击、手机收到 `/status` 的回复；记录最小模板能否预置菜单（P25） |
| 重连（R7.4） | 手机，能断网 | 断网 1 分钟再恢复，连接回到在线，之前更新失败的卡片补发（`Reconnected` → `Notifier.Retry`）；新发一条消息能处理 |
| 限频和 14 天 | — | 真机不实际，按模拟测试结果（`TestRateLimitsWithFakeClock`、`TestUpdatesOnlyWithin14Days`） |

## 接口说明

### 后台组装时怎么构造（任务 14、20）

```go
kc := keychain{}     // Get/Set/Delete，用 internal/secret 的同名函数
var notifier *card.Notifier
var setupSvc *setup.Service

larkCh, err := lark.New(lark.Config{
	DB:          db,                                     // store.Open 的同一个库
	Secrets:     kc,                                     // 读 binding.keychain_ref（"agentrelay.lark/<App ID>"）
	Latest:      func(ctx context.Context, id string) (im.Card, error) { return notifier.Latest(ctx, id) },
	Reconnected: func() { notifier.Retry() },            // R7.4
	Logf:        logger.Printf,                          // 只有 App ID、状态和码
})
registry.Register(larkCh)                               // im.Adapter "lark"，也是 im.Files（附件服务用）

notifier, err = card.New(card.Config{ /* … */ Outbound: func(id im.ID) im.Outbound { a, _ := registry.Get(id); return a },
	Secrets: func() []string { return append(dingtalkSecrets(), larkCh.Secrets()...) } })

larkSetup, err := larksetup.New(larksetup.Config{
	Channel: larkCh, DB: db, Secrets: kc, Cards: notifier,
	StateFile:   filepath.Join(appData, "lark-setup.json"),
	MenuEnabled: func() bool { return setupSvc != nil && setupSvc.Settings().LarkMenu },
	Logf:        logger.Printf,
})
setupSvc, err = setup.New(setup.Config{ /* … */ Channels: []setup.ChannelProvider{dingtalkSetup, larkSetup}})

go larkCh.Receive(ctx, func(ev im.Event) { _ = sched.Handle(ctx, ev) }) // 直接调 Handle，不要再包 goroutine
// 停止：调度器 Shutdown 之后取消 Receive 的 ctx；larkSetup.Close()；larkCh.Close()；最后 lark.FlushStdout()
```

- **`Receive` 的 handler 直接调 `scheduler.Handle`。** 适配器给每个事件一个 goroutine，平台的应答不等 handler；按钮回调最多等 handler 2 秒，好让应答带上点击的结果。任务 11 记录里的 `go s.Handle(ctx, ev)` 写法对 Lark 也能用，只是回调的应答会是点击前的卡片，随后 PATCH 才更新。
- `Receive` 每 30 秒核对一次生效线路，连上它们的应用、断开不再需要的；引导页激活线路后可以调 `larkCh.Sync()` 立即核对。引导页正在配置的应用由 `larksetup` 用 `Hold` 连着。
- 钥匙串：`larksetup` 写 `agentrelay.lark/<App ID>`（扫码）或把引导页写在 `agentrelay.lark/pending` 的密钥移过去（已有应用）；`binding.keychain_ref` 为 `agentrelay.lark/<App ID>`（`lark.SecretRef`，`lark.ParseSecretRef` 拆开）。读到 `secret.ErrAccessDenied` 时连接状态码为 `secret_locked`，引导页的检查项写明要先在「钥匙串访问」删旧条目。
- 附件服务：`attachments.Config.Files` 返回 `larkCh`（它实现 `im.Files`）。
- doctor 和 `Channels.Lines`：`larkCh.Status(appID)`（`State` 为 `connecting`/`online`/`failed`，`Code` 为 `bad_credentials`、`refused`、`server_error`、`network`、`no_secret`、`secret_locked`），`larkCh.Dropped()`（闸门按原因的丢弃计数）。
- `lark.QuietStdout()` 由 `lark.New` 和每次扫码调用，组装不用管；后台若在别处往标准输出写东西，它们照常输出（逐行，有换行时）。

### 步骤提供者（任务 15 的接口）

- `ID()` 为 `lark`；两种模式的步骤：扫码 `lk-scan`、`lk-pub`、`lk-code`；已有应用 `lm-app`、`lm-cred`、`lm-event`、`lm-pub`、`lm-code`；最后都有可选的 `menu`（菜单没开时 `Skipped`）。记录键为 `lark/<步骤>`。
- 按钮（`Act`）：`lk-scan` 的 `existing`（改用已有应用）、`regen`（重新生成二维码）、`rescan`（换一个新机器人）；`lm-app` 的 `done`、`scan`；发布的 `review`、`approved`，扫码路径另有 `skip`；失败项的 `Fix.Action` 只用 `existing`。
- 凭据表单：`lm-cred` 的 `app_id` 和 `app_secret`（`Secret`，`KeychainRef{agentrelay.lark, pending}`）；`Submit` 只返回检查结果，不碰页面上的掩码。
- 绑定步骤 `Widget` 为 `setup.WidgetBind`，`Data` 为 `{"code": "验证 XXXX-XX", "hint": …}`；扫码步骤的 `Widget` 为 `qr`，`Data` 为 `{"image": "data:image/png;base64,…", "url": 授权地址, "title": …, "expires": "N 分钟内有效"}`。
- `BindingRecord.Platform` 为 `larksuite`。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`（任务 17 没有勾选）。建议合并时按下面改：

1. **design「Lark 国际版」附件、R3.1 的「收取图片和文件（`im:resource`）」。** 开放平台文档里「获取消息中的资源文件」的权限要求是 `im:message`、`im:message:readonly`、`im:message.history:readonly` 任一，`im:resource`（获取与上传图片或文件资源）是「上传图片」「上传文件」要的。只开最小模板三项时，下载可能被拒（99991672）。适配器把这种拒绝报为 `im.ErrNoFilePermission`，手机上收到指回引导页的说明，行为符合 R5.14；但最小模板是否够用要 P28 实测，不够时把平台要求的那一项（例如 `im:message:readonly`）加进 `larksetup` 的 `scopes` 和「准备应用」的说明，同时改 design 和 R3.1 的权限清单。
2. **design「扫码新建」的「选用经实测的 Lark 国际版端点」。** 没有实测。现在 begin 和轮询都发到 `https://accounts.larksuite.com`（`Options.Domain` 和 `LarkDomain`），二维码是 larksuite.com 的链接，不碰飞书域名；SDK 默认是 begin 发到 `accounts.feishu.cn`、按 `tenant_brand` 切到 larksuite.com。真机扫码若 begin 在 larksuite.com 不成，把 `larksetup/register.go` 里 `Domain: p.accounts` 这一行去掉（`LarkDomain` 保留）即回到 SDK 默认，并在 R8.4 的放行说明里加上 `accounts.feishu.cn`。另外 EDR 说明（任务 21）的出站目标应写上 `accounts.larksuite.com`（扫码）和 `open.larksuite.com`（API、长连接 endpoint，长连接本身的地址由 endpoint 下发）。
3. **design「扫码新建」的「「我已确认，检查一下」立即查询一次」。** SDK 按自己的间隔（begin 给的 `interval`，默认 5 秒）轮询，不暴露 device code，适配器没法另外发一次轮询；检查读的是 SDK 最近一次轮询的结果（最多晚 5 秒），等待中时页面每 3 秒再查。另外 `Steps` 不能联网，第一次点「显示二维码」才开始注册，所以二维码不是一打开这一步就出现。建议 design 按这个写。
4. **design「扫码新建」的「需要发布」「审核中」「能用接口查到应用已可用时自动跳过发布这一步；审核期间……后台定期检查，通过后发通知」。** 查不到（P26 的退路）：发布这一步两条路径都有，只记录本人的确认（「我已发布」「不需要发布」），「已提交，等管理员审核」使这一步等待到本人点「审核通过了」；审核通过后第一个能看到变化的是验证码那一步（30 秒轮询，变化时通知）。建议 design 写明。
5. **design「按钮回调」和任务 11 记录的组装写法。** 回调应答要等调度器处理完点击，所以 `Receive` 的 handler 应直接调 `scheduler.Handle`（适配器自己给每个事件开 goroutine，最多等 2 秒，再用 `Notifier.Latest` 取卡片，600 毫秒内）；任务 11 记录里的 `go s.Handle(ctx, ev)` 对 Lark 要改。建议 design「按钮回调」补一句等待时间。
6. **design「卡片」投递和 R7.3。** 补上：Lark 文本也带幂等键（`im.TextMessage.Key`），文本回复每页一个、完成提醒用卡片的键、超过 14 天改发的文本用「卡片键-修订号」；被回复的消息撤回或删除时卡片和文本改为发新消息（同一个 uuid）；适配器在 `internal/card` 之外再守一遍每条消息每秒 5 次、每个私聊每秒 5 次、14 天、30 KB（文本 150 KB），本地拒绝时返回与平台相同的码。
7. **design「数据模型」`binding`。** 「钥匙串引用」写明格式：Lark 为 `agentrelay.lark/<App ID>`（服务名加账户），引导页贴的密钥先在 `agentrelay.lark/pending`，验证通过后移过去。另有 `larksetup` 的状态文件 `<应用数据目录>/lark-setup.json`（模式、App ID、扫码人 `open_id`、品牌、各步确认，不含密钥），与任务 15 的 `setup-state.json` 同类，数据模型里没有。
8. **design「入站路由」和「绑定」。** 补上身份字段的取法（细节 4）：发送人只取 `sender_type` 为 `user` 的 `open_id`；发送人或操作人的 `tenant_key` 与 header 不同即外部租户；`chat_type` 只有 `p2p` 是单聊；消息去重用 `message_id`，回调和菜单用 `event_id`。文本开头的 `@_user_N` 占位去掉。
9. **design「菜单」。** 适配器不看「Lark 机器人菜单」开关，绑定本人的菜单事件总是交给调度器（和发对应指令等价）；开关只决定扫码模板里有没有 `application.bot.menu_v6` 和引导页是否显示配置菜单这一步。
10. **design「验通」的「卡片更新失败时保留「重试卡片更新」和诊断入口」。** 任务 15 的「试一下」只认 `seen`、`not_seen`、`restart` 三个动作，渠道没法挂自己的按钮；卡片渲染器会在 2 分钟内自动重试，之后检查项失败并说明，用「换一条」重来。要单独的按钮需要任务 15 把未知动作转给渠道。
11. **R3.3「Lark 扫码注册时，发送验证码的人还须与扫码返回的本人一致」。** 按 P27 的退路：返回了 `open_id` 才比较，没有返回时只记录。若 P27 实测发现返回的不是新应用下的 `open_id`（总是对不上），要把比较关掉（`bind.go` 的 `CodeOtherSender` 那一行），否则扫码路径无法绑定。
12. **任务 12 记录「对规格的影响」第 9 条（`im.TextMessage` 没有幂等键）已由本任务完成。**

## 没完成的事项和已知缺口

- 真机项全部阻塞（见上表），P25–P28 仍是阻塞；tasks.md 任务 17 没有勾选。
- `internal/card` 的 `TestTextIsScreenedAndPaged`（任务 12 的测试）有同样的写法（`f.n.Text` 之后直接 `f.advance`），钉钉没有每秒 5 条的窗口，没有出过问题，没有改；`internal/control` 的 `TestPeerChecks` 在全仓并行时失败过一次，单独跑通过（任务 12、13 的记录里也有），没有改。见「命令和结果」。
- 一个应用在多个工作区或多个本人之间切换（同一个 App 换绑定本人）只按「最新的绑定行」找私聊对应的应用，没有专门测试。
- 验通状态和验证码只在内存里，重启后作废重来（design 允许）。
- 扫码时 SDK 的 `registration.RegisterApp` 用 `http.DefaultClient`，不能注入超时或代理；后台有代理需求时要另想办法。
- 没有做「已配置」视图里「重新配置这个聊天工具」的入口（任务 15 的缺口），重新扫码或换应用要从向导进入。

## 提交

| 提交 | 内容 |
| --- | --- |
| `d587e68` | `im.TextMessage.Key`；`internal/card` 传文本的键（文本回复每页、完成提醒用卡片键、14 天外改发的文本每修订号），三个测试 |
| `522c896` | `internal/im/lark`：长连接、闸门、按钮回调的应答、菜单、发送和更新、文件、平台限制、stdout 屏蔽；`internal/im/lark/larktest` 假平台；`go.mod`、`go.sum` |
| `a0d1fd6` | 文本开头的 @ 占位去掉 |
| `3c8d8de` | `internal/im/lark/larksetup`：引导页的渠道步骤提供者 |
| `94a56ed` | `internal/card` 两个测试在假时钟前进前先等 `Run` 停稳（见「命令和结果」） |
| 本记录所在的提交 | `verification/task-17-v4.md` |

仓库没有远端，没有推送；按要求没有合并，没有切分支，没有动别的 worktree。开工时和写本记录时 `git rev-list --count HEAD..spec/write-mode-v3` 都为 0（`spec/write-mode-v3` 仍在 `38c7cbd`）。

## 清理

- 临时目录 `/tmp/ar-t17`（测试日志、反证用的源码副本 `anti/`、基线 `38c7cbd` 的源码副本 `base/`、记录草稿）在结束前删除；测试的数据库、状态文件和子进程目录都在 `t.TempDir()`。
- 没有用 `pkill` 一类按模式结束进程（只按 PID 结束过一次自己前台超时后残留的 `go build`），没有在共享 shell 里 export 变量（子进程测试用 `cmd.Env`）。
