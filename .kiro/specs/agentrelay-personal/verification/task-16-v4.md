# 任务 16（v4）验证记录：钉钉渠道（新路径）

2026-12-07，无人值守，分支 `v4/task16-dingtalk`（从 `spec/write-mode-v3` 的 `0369aee` 开出，已含 Lark 渠道和 `im.TextMessage.Key`），worktree `agent-relay-wt/v4-task16-dingtalk`。全部为模拟测试：钉钉是 `internal/im/dingtalk/dingtalktest` 的假平台（httptest：access token、Stream 网关的 endpoint 请求和一个说 Stream 协议帧的 websocket、普通版卡片的发送和更新、`batchSend`、机器人消息文件下载和临时链接、旧版 API 的媒体上传），消息载荷按开放平台文档的字段合成；钥匙串是假实现；数据库和状态文件在 `t.TempDir()`。没有连真实的钉钉，没有读钥匙串，没有运行 Kiro、Codex。

## 结论

- 在 `internal/im/dingtalk` 里新增新路径的适配器（实现 `im.Adapter` 和 `im.Files`），新建 `internal/im/dingtalk/dingtalksetup`（引导页的渠道步骤提供者，实现 `setup.ChannelProvider`）和 `internal/im/dingtalk/dingtalktest`（测试用的假平台）。旧路径在用的 `owner.go`、`stream.go` 一字未改，`cmd/agentrelay` 的旧子命令、`internal/relay`、`internal/snapshot` 照常编译、测试通过。
- 出站连接用官方 Go Stream SDK `github.com/open-dingtalk/dingtalk-stream-sdk-go` v0.9.1（go.mod 里原有的版本，也是当前最新的正式版；之后只有 `v0.9.2-beta.1`）的 `client.StreamClient`；OpenAPI（access token、卡片、文本、文件）由适配器按文档自己发，请求体就是 `internal/card/dingtalk` 给的字节。`internal/card/dingtalk` 按文档核对过，没有要改的地方。
- 实测发现 SDK v0.9.1 两处会出事的缺陷，适配器做了规避（见「规格没写、本任务自己定的细节」4、5 和「对规格的影响」5）：SDK 自己的 websocket ping 超时后，读协程会往已关闭的 channel 发送，整个进程崩溃（在工作区外复现）；每个帧在各自的协程里写应答、不加锁，`-race` 下报数据竞争，生产中可能写坏帧。
- 任务说明列出的测试都有对应的测试函数并通过（见「测试清单」）；9 个反证都让对应的测试失败（见「关键反证」）。
- 要求的检查最终一轮全部通过：`gofmt -l internal cmd` 无输出，`go vet ./...`、`go test ./...`、`go test -race ./internal/im/...`、`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。
- 真机项全部阻塞（没有企业租户、开发者权限和手机），列在「真机项」，按那里的步骤可以补测。tasks.md 要求「钉钉 → Codex 在新路径上真机跑通后同一提交删除旧路径」：没有跑通，旧路径没有删，记为阻塞。tasks.md 任务 16 没有勾选。

## 改了什么

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `internal/im/dingtalk` | `channel.go` | `Config`（`DB`、`Secrets`、`BaseURL`、`OAPIURL`、`HTTPClient`、`Reconnected`、`Now`、`Logf`）、`New`、`Receive`（按生效线路保持连接，每 30 秒核对一次）、`Sync`、`Hold`/`Release`（引导页的应用）、`Status`、`Secrets`、`Dropped`、`CheckCredentials`、`AddHook`、`Close`；接口域名默认值 `BaseURL`（新版 API 和 Stream 网关，`https://api.dingtalk.com`）、`OAPIURL`（旧版 API，`https://oapi.dingtalk.com`） |
| | `conn.go` | 每个应用一条 Stream 连接：每次尝试新建一个 SDK `StreamClient`（`WithOpenApiHost`、`WithAutoReconnect(false)`、关掉 SDK 自己的 ping、自己的 `SYSTEM ping`/`disconnect` 处理和机器人消息回调），收到 `disconnect` 先建新连接再关旧的，静默看守，重连延迟，连接状态和原因码，重连后回调 `Reconnected` |
| | `sdklog.go` | SDK 的进程级日志只装一次、全部丢弃；按连接串行处理帧，直到 SDK 写完这一帧的应答（借 SDK 写完应答后的那行调试日志交还，2 秒兜底） |
| | `inbound.go` | `Inbound`、`ParseMessage`：从回调数据取身份字段、会话类型、消息 ID、文本和附件引用，去重键；不保留 `sessionWebhook`、昵称和原始请求体 |
| | `dispatch.go` | 消息先过钩子（引导页），再按生效线路过 `im.Gate`；放行的各起一个协程交给 `Receive` 的 handler，立即应答 |
| | `outbound.go` | `SendCard`、`UpdateCard`、`SendText`、`Download`、`SendFile` |
| | `client.go` | OpenAPI 客户端：每个应用一份 access token（按 `expireIn` 提前 5 分钟换，平台说 token 无效时换了再发一次）、JSON 请求、旧版 API 的 multipart 上传；传输错误去掉请求 URL |
| | `errors.go` | `Error`（`Permanent`、`RetryAfter` 给 `internal/card` 用；`Error()` 只有操作和码）、平台码、`ErrBadCredentials` |
| | `apps.go`、`bindings.go` | 频道 ID `dingtalk`、平台 `dingtalk`、钥匙串服务 `agentrelay.dingtalk` 和引用格式、`AppID`/`ClientOf`、生效线路和绑定的查询、按私聊或 `cardBizId` 找应用和本人 |
| | `*_test.go` | 见「测试清单」 |
| `internal/im/dingtalk/dingtalksetup` | `provider.go`、`state.go`、`steps.go` | `Config`、`New`、`Close`、`ID`、`Choice`、`Steps`（7 步，文案取自 `setup-web-v4.html` 的 `FLOWS.dt` 并按 design 调整）、`Assets`（图标和预览图的相对路径）、状态文件 `dingtalk-setup.json` |
| | `checks.go` | `Check`、`Submit`、`Act`：每一步的检查函数 |
| | `bind.go` | 一次性验证码、绑定候选、核对规则和原因码 |
| | `verify.go` | `Candidate`、`Bound`（欢迎语）、`Reject`、`StartVerify`、`VerifyStatus`：验通的三个环节 |
| `internal/im/dingtalk/dingtalktest` | `server.go`、`handlers.go`、`ws.go`、`events.go`、`types.go` | 假平台和合成消息 |

没有改 `internal/im`、`internal/card`、`internal/card/dingtalk`、`internal/app`、`cmd/agentrelay`、`go.mod`、`go.sum`（SDK、gorilla/websocket 都已是依赖）。

## 规格没写、本任务自己定的细节

1. **绑定和事件的 App。** `binding.app_id` 和 `im.Event.AppID` 写成 `<Client ID>/<chatbotUserId>`（`dingtalk.AppID`，`ClientOf` 取回 Client ID；Client ID 里没有 `/`，chatbotUserId 里可能有，按第一个 `/` 拆）。这样 `im.Check` 的一次 App 比较同时核对了应用和机器人，不用改 `internal/im` 和表结构。`tenant_id` 是 `senderCorpId`，`owner_user_id` 是 `senderStaffId`，`owner_chat_id` 是 `conversationId`，`keychain_ref` 是 `agentrelay.dingtalk/<Client ID>`。
2. **入站核对。** 一条连接属于一个应用，消息的应用取连接的 Client ID；消息带了 `robotCode` 而与 Client ID 不同时，`AppID` 留空，任何绑定都不匹配，按 `DropApp` 丢。`conversationType` 只有 `"1"` 算单聊，其余（`"2"`、空）都按群聊丢；发送人只取 `senderStaffId`（未发布时没有，按 `DropSender` 丢），不看 `senderId`、昵称、头像和消息内容。去重键 `im:dingtalk:<Client ID>:<msgId>`（平台、应用、消息 ID）。
3. **消息内容。** `text` 去掉首尾空白；`richText` 的文字段按行拼起来，图片段为图片附件；`picture` 为图片；`file` 为文件（带 `fileName`）；`audio` 为文件 `audio`，`video` 为文件 `video.<videoType>`；其他类型为空消息（路由忽略）。`createAt` 按数字或字符串读。被引用的消息：开放平台「接收消息」文档没有这样的字段（P31 未实测），`QuotedID` 一律为空，由路由的 `#n` 文本回退处理。
4. **Stream 连接。** 每个应用一个 `conn`，每次尝试新建一个 SDK `StreamClient`，不复用：`WithAutoReconnect(false)`（SDK 的自动重连每 3 秒无限重试、不能取消，`Close` 后还会自己连回去），`WithKeepAlive(10 年)` 等于关掉 SDK 自己的 websocket ping。原因：v0.9.1 的 ping 发出后 5 秒没有 pong 时，`processLoop` 返回并关掉自己的 channel，而读协程还在跑，之后读到帧、pong 或读错误都会往已关闭的 channel 发送，panic 发生在没有 recover 的协程里，整个进程退出（在工作区外用假网关复现：`panic: send on closed channel`，`client.go:165`）。连接靠平台的 `SYSTEM ping`（这里按协议原样回 `opaque`）、TCP keepalive 和下面的静默看守。
5. **应答串行。** v0.9.1 每个帧在自己的协程里处理，处理完从该协程直接 `WriteJSON` 应答，不加锁；gorilla/websocket 只允许一个写者，`-race` 下报数据竞争（第一轮 `-race` 就撞上），生产中两帧相邻时可能写坏帧。规避：这里的三个处理函数（机器人消息、`ping`、`disconnect`）开头先拿这条连接的「轮次」（容量 1 的 channel），SDK 写完应答后打的那行调试日志（`[wire] [websocket] local => remote:`，带应答的 `messageId`）交还轮次，没等到时 2 秒兜底；关闭 SDK 客户端也在轮次里做。SDK 的日志是进程级的，只装一次（`sync.Once`），所有行都丢弃，不往任何地方写。
6. **重连。** 收到 `SYSTEM disconnect`（平台为了负载均衡定期断开，10 秒后关 TCP）时先建新连接，再在 3 秒后关旧的（让旧连接上正在处理的帧写完应答）；平台关掉连接、或者连接不再有任何帧时，由静默看守发现：每 5 秒看一次，还没见过两次平台 ping 时静默 10 分钟算断，见过之后取最长 ping 间隔的 3 倍（不少于 45 秒、不超过 10 分钟）。建连失败按 5 秒起翻倍、最长 5 分钟重试；网关说 `authFailed` 时 5 分钟。第一次之后每次连上都调 `Reconnected`（组装时接 `Notifier.Retry`，R7.4 已知原卡的更新重试）。状态码：`bad_credentials`、`refused`、`server_error`、`network`、`no_secret`、`secret_locked`，重连中为 `disconnect`、`idle`。
7. **事件的应答。** 消息和钩子在 SDK 的协程里跑；放行的事件另起协程交给 handler，立即应答。机器人消息是一次推送、不重投（Stream 协议文档：「机器人消息当前是 fire-forgot 模式」），所以 `Receive` 没在跑时放行的消息只能丢：应答 500、记一行日志（不带内容）。
8. **发卡片。** `SendCard`：`POST /v1.0/im/v1.0/robot/interactiveCards/send`，请求体是 `internal/card/dingtalk.SendBody(Client ID, 本人 staffId, m.Key, m.Card)`，`m.Key` 就是 `cardBizId`（投递引擎首次发送前生成并写进 `card.platform_id`，重试沿用），返回的引用就是 `cardBizId`；`m.Key` 为空时本地拒绝（`Permanent`）。`UpdateCard`：`PUT /v1.0/im/robots/interactiveCards`，`UpdateBody(cardBizId, card)`；平台不认识的 `cardBizId` 回 `invalid.bizId`，投递引擎据此用同一个 `cardBizId` 重发。私聊找应用和本人：按 `binding.owner_chat_id` 取最新的绑定（含草稿）；更新先看本进程发过的，再看 `card.platform_id` 所在的私聊。`m.ReplyTo` 在钉钉没有对应字段，忽略。
9. **发文本。** `SendText`：`POST /v1.0/robot/oToMessages/batchSend`，`robotCode`、`userIds: [本人 staffId]`、`msgKey: sampleText`、`msgParam: {"content": …}`，引用为 `processQueryKey`。接口没有幂等字段，`m.Key` 不发送（见「对规格的影响」6）。本人在 `invalidStaffIdList`、`filteredStaffIdList` 里为永久失败，在 `flowControlledStaffIdList` 里为限流（1 秒后再试）。
10. **错误的种类**（给 `internal/card`）：新版 API 返回 4xx 且带码的为 `Permanent`，例外是 token 失效（`InvalidAuthentication`、`token.notExisted`、`invalidParameter.token.invalid`、HTTP 401：换 token 再发一次）、平台自己的失败（`system.error`、`create.cardInstance.failed`、`send.cardMsg.failed`、`cardMessage.sendFailed`）和限流（`Forbidden.AccessDenied.QpsLimit*` 等 1 秒、`QpmLimit*` 1 分钟、`send.too.fast`、`too.many.*`、HTTP 429）。5xx、传输错误为暂时失败，创建时按「结果不明」处理。钉钉没有 Lark 那样的 14 天限制，没有 `TooOld`。
11. **access token。** `POST /v1.0/oauth2/accessToken`（`appKey`、`appSecret`），每个应用一份，存到 `expireIn` 前 5 分钟（与官方 Python SDK 相同），`expireIn` 缺失或很小时也至少存 1 分钟；新版 API 放在 `x-acs-dingtalk-access-token` 头，旧版上传放在 `access_token` 查询参数。`CheckCredentials` 用它判断凭据：4xx 为 `ErrBadCredentials`。
12. **收附件。** `Download`：`POST /v1.0/robot/messageFiles/download`（`downloadCode`、`robotCode`）换临时链接，再不带任何凭据 GET 链接（只接受 http、https）；缺权限（`Forbidden.AccessDenied.AccessTokenPermissionDenied`）为 `im.ErrNoFilePermission`，`invalidParameter.*`（下载码过期、与机器人不匹配）和链接 403、404、410 为 `im.ErrFileUnavailable`。下载和上传用一份没有总超时的 HTTP 客户端，由调用方的 ctx 限时（`internal/attachments` 给 2 分钟），JSON 请求用 30 秒。
13. **发附件。** `SendFile`：旧版 API `POST /media/upload?access_token=…`，multipart 字段 `type`（`image` 或 `file`）和文件 `media`（文件名、按扩展名的 Content-Type）；图片再发 `sampleImageMsg`（`photoURL` 为 `media_id`），文件发 `sampleFile`（`mediaId`、`fileName`、`fileType` 为扩展名的小写）。本地只拒空文件、超过 20 MB 和未知种类；文档列的文件类型（见「对规格的影响」3）不预先拦，由平台拒。
14. **日志。** 只记应用 ID、状态和码；`Error()` 不带平台消息；传输错误去掉请求 URL（上传的 URL 带 access token，下载链接带签名）；SDK 的日志全部丢弃（它的调试行有原始帧里的 `sessionWebhook` 和 endpoint 请求里的 Client Secret）。`Inbound` 和 `im.Event` 本来就没有 `sessionWebhook` 字段，持久记录（`binding` 行、状态文件、调度器的 `inbound_event`）都不含它。
15. **引导页的步骤**（键 `dingtalk/<步骤>`）：`dt-perm`（确认权限）、`dt-app`（创建应用）、`dt-cred`（贴凭据）、`dt-bot`（添加机器人）、`dt-permset`（开通权限）、`dt-pub`（发布）、`dt-code`（发验证码，`Widget: bind`）。外链：确认权限开开发者后台首页 `https://open-dev.dingtalk.com`，其余各步开应用列表 `https://open-dev.dingtalk.com/fe/app`（应用内页的地址带一个内部应用编号，Client ID 给不出来），说明里写去哪一页。
16. **确认权限。** 按钮 `perm_yes`「能，我看到了「创建应用」」、`perm_no`「不能，或者不确定」（不能用 `yes`、`no`：`internal/setup` 把这两个值当作「是我」「不是我」）。选了「不能」时，这一步的数据里给出发给管理员的那段话（默认部件的验证码框，带「复制」），回答存在状态文件里，重开页面还在。
17. **贴凭据。** Client ID 只查形状（字母、数字、`_`、`-`，8 到 64 个），不强求 `ding` 开头；Client Secret 由引导页先写到 `agentrelay.dingtalk/pending`，`Submit` 读出（去掉首尾空白），用 access token 请求验证，通过后移到 `agentrelay.dingtalk/<Client ID>` 并删掉 pending，再 `Hold` 建 Stream 连接，最多等 8 秒。两个检查项「凭据有效」「和钉钉的连接已建立」分开报告；网关说 `authFailed` 或 token 请求被拒，都报在「凭据有效」上。之后的检查从钥匙串读密钥，读到别的程序写的条目（`-25293`）时请本人先删旧条目。
18. **添加机器人、开通权限、发布。** 这三步的平台状态用应用凭据查不到（P29 的退路），检查只记录本人的确认（`recorded`），验证码那一步由真实消息判断（没有 `senderStaffId` 指回「发布」），「试一下」发不出卡片时指回「开通权限」。「已提交，等审批」「已提交，等管理员审核」使检查等待，直到本人点「审批通过了」「审核通过了」。图标和预览图：`dingtalksetup.Assets`（`assets/agentrelay-240.png`、`assets/agentrelay-preview.png`，相对应用资源目录），按钮「下载图标和预览图」调 `Config.RevealAssets`（由组装接到 GUI 进程，在 Finder 里显示）；没接时按钮报错并写出两张图在应用资源里的位置。
19. **一次性验证码**（沿用 `owner.go` 的规则）：「验证 XXXX-XX」（31 个不易混的字母数字），10 分钟、只用一次、属于正在配置的应用（Client ID），比较前去掉空白和结尾的句号、感叹号并转大写，用常数时间比较。第一条合格的消息成为候选，之后同一个码都算「已用过」。原因码：`code_expired`、`code_used`、`other_app`、`not_single_chat`、`no_staff_id`（指回发布）、`malformed`（缺 `senderCorpId`、`chatbotUserId` 或会话）；一个码过期时一条带它的消息都没收到，报 `no_message`（「搜不到机器人？」，指回发布）。候选摘要：收到的时间、会话类型「单聊」、员工 ID 末 6 位；详细信息：Client ID、`senderCorpId`、`senderStaffId`、`conversationId`、`chatbotUserId`。不看昵称。
20. **绑定之后。** `Bound` 把码记为已用并往这个单聊发欢迎语（`card.Welcome(dingtalk, 第一个未移除的工作区)`，钉钉的「长按卡片回复「放回」」写法由 `internal/card` 给出）。
21. **验通。** `StartVerify` 给出「验通 XXXX」；本人这条消息由钩子按正式接收路径核对（同样的解析和去重键，`im.Check` 对草稿绑定），别人的、群里的不算，重投的只算一次；然后 `Notifier.Verify` 发验通卡片、原地更新一次。三个检查项：「收到你的消息（身份匹配）」「卡片已发出」「卡片已更新」，没有按钮回调这一项。卡片发不出去时失败并指回「开通权限」；更新失败时说明渲染器会继续重试。验通状态在内存里，重启后由引导页重新 `StartVerify`。
22. **状态文件** `<应用数据目录>/dingtalk-setup.json`（0600，原子替换）：权限回答、Client ID、各步确认时间、等待审批的标记；不含密钥。换 Client ID 时除「创建应用」外的确认清空重来。

## 测试清单

任务说明要求的测试和对应的测试函数（`internal/im/dingtalk` 写作 `dingtalk.`，`internal/im/dingtalk/dingtalksetup` 写作 `dingtalksetup.`）：

| 要求 | 测试函数 |
| --- | --- |
| 入站校验：群聊、其他组织、其他员工、其他机器人、重复投递 | `dingtalk.TestInboundMessageChecks`（按文档字段合成的回调数据：本人单聊通过，事件字段逐个对上，去重键为平台、应用和 `msgId`，重投的键相同；群聊、群聊但会话是本人的、没有会话类型、其他组织、其他员工、未发布（没有 `senderStaffId`）、其他机器人（`chatbotUserId`、`robotCode`）、另一个会话、昵称一样但员工不同，各按原因丢；读不出的数据、别的应用连接上的消息丢）、`dingtalk.TestReceiveOverStream`（经假网关和 websocket：订阅了机器人消息和 `SYSTEM ping`、`disconnect`；本人消息带绑定 ID 到 handler，重投以同一个键到达；群聊、其他员工、其他组织、其他机器人被应答并按原因计数；平台 ping 原样回 `opaque`） |
| 绑定：过期、重放、非单聊、其他员工 | `dingtalksetup.TestCodeBindsTheOwner`（验证码经 Stream 到达，被钩子吃掉、不进调度器；候选摘要有时间、单聊、员工 ID 末 6 位而没有完整员工 ID，详细信息有应用、组织、员工、会话、机器人；绑定记录字段；`Bound` 后欢迎语经 `batchSend` 发给本人；重放已用的码不产生候选）、`dingtalksetup.TestCodeRefusals`（群聊、未发布（指回发布）、其他机器人、缺组织、过期、「不是我」作废后各自不产生候选并给出原因；本人之后其他员工发同一个码，候选仍是本人；10 分钟没收到任何消息时指回发布） |
| access token 缓存和过期刷新 | `dingtalk.TestTokenIsCachedAndRefreshed`（假时钟：同一个 token 用到 `expireIn` 前 5 分钟，之后换新的；平台说 token 无效时换了再发一次、消息只发一条；`expireIn` 为 0 时也存 1 分钟；错的密钥为 `ErrBadCredentials`） |
| 卡片发送和覆盖更新的请求体（httptest 假服务器） | `dingtalk.TestCardBodies`（发送和更新的请求体与 `carddingtalk.SendBody`/`UpdateBody` 逐字节相同；`StandardCard`、`cardBizId`、`robotCode`、`singleChatReceiver` 为本人 staffId、`pullStrategy: false`；方法和路径；返回的引用是 `cardBizId`；不认识的 `cardBizId` 为永久失败；没有 `cardBizId` 的卡片本地拒绝；新进程按 `card` 行找到应用） |
| `cardBizId` 重试沿用 | `dingtalk.TestCardBizIDKeptOnRetry`（真实的 `card.Notifier`：首次发送平台做了但应答丢了，先按同一个 `cardBizId` 更新对账、不发第二张；首次发送失败、平台没做，更新回 `invalid.bizId` 后用同一个 `cardBizId` 重发；原地更新同一个 `cardBizId`） |
| 附件下载上传的请求 | `dingtalk.TestDownload`（下载码和 robotCode 换临时链接，链接不带 token，流式取回字节；过期的码、失效的链接为 `ErrFileUnavailable`，缺权限为 `ErrNoFilePermission`）、`dingtalk.TestSendFile`（图片 `type=image` 上传后发 `sampleImageMsg`，文件 `type=file` 后发 `sampleFile` 带名字和扩展名；token 只在上传的查询参数里；空文件、超过 20 MB、未知种类本地拒绝；token 失效时换了再传；平台拒绝文件类型时带码返回）、`dingtalk.TestAttachmentsThroughTheChannel`（`internal/attachments` 经适配器暂存：能拿到的原样保存，过期的码和没有权限的下载列为拒收，回复本人的说明「这个渠道现在拿不到或发不了这个文件」） |
| 断线重连（假连接） | `dingtalk.TestReconnects`（`SYSTEM disconnect` 后先连上新的再由客户端关掉旧的；平台关掉连接后由静默看守重连；平台 ping 之后静默，在 3 倍间隔左右重连；每次重连调 `Reconnected`，新连接上照常收消息）、`dingtalk.TestConnectionFailures`（错的密钥为 `bad_credentials`，网关不应答为 `network`）、`dingtalk.TestReconnectRetriesTheCardUpdate`（真实的 `card.Notifier`：卡片更新失败三次进入退避，重连后立即重试成功，不等退避）、`dingtalk.TestStartCodes` |
| 日志不含 sessionWebhook 和令牌 | `dingtalk.TestLogsHoldNoWebhookOrToken`（收消息、丢消息、错的密钥建连、上传到不应答的域名（URL 带 token）、下载失败（平台消息里带标记）之后，日志、事件和错误文字里都没有 `sessionWebhook`、Client Secret、access token、链接签名；SDK 的日志被丢弃；日志里有状态和码） |
| 步骤提供者的各检查状态 | `dingtalksetup.TestStepsInOrder`（7 步的顺序；没回答时失败；选「不能」后给出发给管理员的话、重启后还在；按钮不用 `yes`/`no`；创建应用、机器人只记录确认；图标经 `RevealAssets` 显示，没接时报出位置；开通权限、发布的等待和通过；`Steps` 不联网）、`dingtalksetup.TestCredentials`（Client ID 形状不对、没有密钥、错的凭据各自失败；首尾有空白的对的凭据通过，两项都通过，密钥从 pending 移到应用的条目、状态文件里没有密钥，连接在线；重启后连接恢复；钥匙串里的密钥被换错后报凭据错误；钥匙串条目被别的程序占用时说明）、`dingtalksetup.TestVerificationThreeLinks`（别人的、群里的验通消息不算；本人的经真实 `card.Notifier` 发卡片、原地更新，同一个 `cardBizId`，三项依次通过，没有按钮项，重投只发一张卡片）、`dingtalksetup.TestVerificationCardRefused`（卡片发不出去时「卡片已发出」失败并指回「开通权限」） |

另外：`dingtalk.TestInboundContent`（文本、富文本、图片、文件、语音、视频、没有下载码、未知类型、`createAt` 数字和字符串、没有引用）、`dingtalk.TestTexts`（`batchSend` 请求体只有四个字段、键不发送、引用为 `processQueryKey`；名单里的本人、限流码、超长、系统错误的种类；不认识的私聊）、`dingtalk.TestNoReceiver`。旧路径的 `TestChallengeBindsOnce`、`TestChallengeExpires`、`TestOwnerMatches` 照常通过。

## 关键反证

在工作区外的副本里（`git archive HEAD` 解到 `/tmp/ar-t16/anti`，用完删除）逐个改坏，跑对应的测试，都失败；工作区里的代码没有这些改动。

| 改坏的地方 | 失败的测试和输出 |
| --- | --- |
| 1 任何 `conversationType` 都算单聊 | `TestInboundMessageChecks`：`group: admitted`、`group with the owner's conversation: admitted` |
| 2 绑定时接受没有 `senderStaffId` 的消息 | `TestCodeRefusals`：未发布的消息成了候选（`message=pass code=pass chat=pass staff=pass`），等不到失败 |
| 3（关键）帧处理不拿连接的轮次 | `go test -race` 的 `TestReconnects`：`WARNING: DATA RACE`（SDK 两个协程同时写应答） |
| 4 静默看守永不触发 | `TestReconnects`：`timed out waiting for a connection after the drop` |
| 5 平台说 token 无效后不换 | `TestTokenIsCachedAndRefreshed`：`send "五": dingtalk: send: code "InvalidAuthentication" (HTTP 400)` |
| 6 `SendCard` 不用渲染器给的 `cardBizId` | `TestCardBizIDKeptOnRetry`：`requests for the card: PUT, want the send and the reconciling update`；`TestCardBodies` 返回的引用不是原 `cardBizId` |
| 7 传输错误保留请求 URL | `TestLogsHoldNoWebhookOrToken`：`"synthetic-token-" in the logs or errors`、`"access_token=" in the logs or errors` |
| 8 验通消息不对草稿绑定核对身份 | `TestVerificationThreeLinks`：`someone else's message counted: message=pass card_sent=pass card_updated=pass` |
| 9 事件的 App 不含 `chatbotUserId` | `TestInboundMessageChecks`：`another robot: admitted` |

## 命令和结果

最终一轮在 `93d0f20` 上（本记录的提交只加了本文件），后台脚本依次执行，日志在工作区外（结束后删除）。机器上同时有别的 agent 在跑 `internal/app` 的端到端测试，负载 5–8。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过，无输出 |
| `go test -count=1 ./...` | 全部通过（38 个有测试的包 ok，含旧路径的 `cmd/agentrelay`、`internal/relay`、`internal/snapshot`、`internal/executor/codex`）；`internal/im/dingtalk` 8.3 秒、`internal/im/dingtalk/dingtalksetup` 1.6 秒、`internal/card` 6.5 秒、`internal/scheduler` 35.7 秒、`internal/setup` 55.7 秒 |
| `go test -race -count=1 ./internal/im/...` | 全部通过：`im/dingtalk` 9.4 秒、`im/dingtalk/dingtalksetup` 2.6 秒、`im/lark` 5.3 秒、`im/lark/larksetup` 8.2 秒 |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

开发中另跑：

| 命令 | 结果 |
| --- | --- |
| 第一轮 `go test -race -count=3 ./internal/im/dingtalk/...`（`ffff407`） | `TestReconnects`、`TestLogsHoldNoWebhookOrToken` 报数据竞争：前者是 SDK 每帧一个协程、不加锁写应答（见细节 5），后者是每次 `New` 都 `logger.SetLogger` 与 SDK 协程读日志器竞争。`c41a332` 改为按连接串行处理帧、日志器只装一次，之后 `-race -count=2` 两个包都通过、没有竞争报告 |
| `go test -race -count=2 ./internal/im/dingtalk/...`（`c41a332` 之后两次） | 第一次 `TestReconnectRetriesTheCardUpdate` 失败（`reconnected 2`）：测试用了缩短的计时，静默看守在 1.5 秒后自己重连了一次；改为默认计时后通过 |
| 工作区外的 SDK 实验（`/tmp/ar-t16/exp`，`v0.9.1`、`GOPROXY=off` 用模块缓存） | 假网关不回 pong：SDK 的 ping 超时 5 秒后再来一帧，`panic: send on closed channel`（`client.go:165` 的读协程），测试进程退出；客户端 `Close` 正在读的连接、服务端先断再 `Close`，`-race` 下都不报竞争 |
| 反证（见「关键反证」） | 9 处改坏都让对应测试失败 |

## 真机项（全部阻塞）

阻塞条件：没有钉钉企业租户里的开发者权限（或能配合的管理员），没有装了钉钉的手机和第二个员工账号（他人消息、群聊），无人值守做不了手机操作。P29–P33 同样阻塞（`verification/task-1-v4.md`）。tasks.md 任务 16 的删除旧路径以「钉钉 → Codex 在新路径上真机跑通」为前提，这里没有跑通，旧路径保留。下面每一项写明条件和步骤，主人以后按此补测，把结果记到本文件。

前置：开发包装好并能打开引导页（任务 14、15、20 的组装就绪，`dingtalk.New`、`dingtalksetup.New` 接上，见「接口说明」），本机能访问 `api.dingtalk.com`、`oapi.dingtalk.com` 和网关下发的 websocket 地址。

| 项 | 需要的条件 | 检查步骤和要记录的结果 |
| --- | --- | --- |
| 开发者权限（R3.4） | 一个没有开发者权限的账号 | 选钉钉 →「不能，或者不确定」：页面给出发给管理员的话，可以复制；关掉页面再双击 AgentRelay，回到这一步且话还在 |
| 贴凭据和连接（R3.4、probe） | 有开发者权限的账号 | 按步骤建企业内部应用，先贴一个改错一位的 Client Secret：「凭据有效」失败（记录 token 接口的码，预期 `invalidClientIdOrSecret`；网关的 `authFailed`）；再贴对的：两项通过，钥匙串里是 `agentrelay.dingtalk/<Client ID>`，页面只显示末 4 位 |
| 机器人、权限、发布（P29） | 同上 | 记录这三步有没有接口能用应用凭据查到（现在只记录确认）；记录「企业内机器人发送消息权限」之外，普通版卡片接口是否另要权限、新建的应用还能不能调（文档写「不再新增能力」「不支持新增」，见「对规格的影响」1）；发布前发验证码应报「没有员工 ID」并指回发布 |
| 绑定（R3.3） | 手机，第二个员工账号，一个有机器人的群 | 发验证码：候选显示时间、单聊、员工 ID 末 6 位，「是我」后手机收到欢迎语；同一个码再发不产生候选；群里发、另一个员工发、等 10 分钟后发，各看原因；对照 `binding` 行的 `app_id` 是 `<Client ID>/<chatbotUserId>`、`tenant_id` 是 `senderCorpId` |
| 验通（R4.1、P30、P33） | 手机 | 「试一下」发验通指令：手机收到验通卡片并原地变成「卡片能更新」，引导页三项依次通过；记录卡片更新时手机有没有提醒（P30），卡片 markdown 的颜色、转义、单个换行、行首「#12」的显示（P33 同组） |
| 任务、接着做、排队、确认、`#n`、停止（R5、P31） | 手机 | 派一个任务、接着做、运行中再发两条排队；确认卡片长按回复「同意」「不同意」，再用「同意 #n」「不同意 #n」；「#n 内容」接着做；「停止」。记录长按回复的回调数据里有没有被引用消息的字段（在工作区外的临时探针里看，探针用完删除；现在 `QuotedID` 恒为空） |
| 群聊和其他账号被拒（R6.3） | 第二个员工账号，一个群 | 群里 @ 机器人、另一个员工私聊机器人：都不建任务，`doctor` 的丢弃计数增加 |
| 收发附件（R5.14、P32） | 手机 | 发图片、文件、带图片的富文本、语音、视频，看收件目录和 prompt；让 AI 用【图片】发回一张 png、用【文件】发回一个 pdf 和一个 `.md`：记录 `.md` 是否被平台拒（文档只列了 doc、docx、xls、xlsx、ppt、pptx、zip、pdf、rar）、20 MB 的实际上限和图片格式 |
| 重连（R7.4） | 手机，能断网 | 断网 1 分钟再恢复：连接回到在线，断网时更新失败的卡片立即补发；新发一条消息能处理；记录平台 `SYSTEM ping` 的间隔（据此确认 `idleMin`、`idleNoPing`）和 `disconnect` 的频率 |
| 删除旧路径（tasks 任务 16） | 以上都通过 | 钉钉 → Codex 在新路径上跑通后，同一个提交删除 `internal/relay`、`internal/snapshot`、`internal/executor/codex` 的 exec 部分和 `cmd/agentrelay` 的 `dingtalk-setup`、`codex-login`、`run`；之后旧路径的 `internal/im/dingtalk/owner.go`、`stream.go` 一并删除 |

## 接口说明

### 后台组装时怎么构造（任务 14、20）

```go
kc := keychain{}     // Get/Set/Delete，用 internal/secret 的同名函数
var notifier *card.Notifier
var setupSvc *setup.Service
dtCh, err := dingtalk.New(dingtalk.Config{
	DB:          db,                          // store.Open 的同一个库
	Secrets:     kc,                          // 读 binding.keychain_ref（"agentrelay.dingtalk/<Client ID>"）
	Reconnected: func() { notifier.Retry() }, // R7.4
	Logf:        logger.Printf,               // 只有 Client ID、状态和码
	// BaseURL（新版 API 和 Stream 网关）、OAPIURL（媒体上传）、HTTPClient 留空即正式域名
})
registry.Register(dtCh)                       // im.Adapter "dingtalk"，也是 im.Files（附件服务用）
notifier, err = card.New(card.Config{ /* … */ Outbound: func(id im.ID) im.Outbound { a, _ := registry.Get(id); return a },
	Secrets: func() []string { return append(dtCh.Secrets(), larkCh.Secrets()...) } })
dtSetup, err := dingtalksetup.New(dingtalksetup.Config{
	Channel: dtCh, DB: db, Secrets: kc, Cards: notifier,
	StateFile: filepath.Join(appData, "dingtalk-setup.json"),
	// 可选：在 Finder 里显示 dingtalksetup.Assets（相对 AgentRelay.app 的资源目录）；
	// setup.GUI 现在没有这个方法，没接时按钮报出两张图的位置
	RevealAssets: nil,
	Logf:         logger.Printf,
})
setupSvc, err = setup.New(setup.Config{ /* … */ Channels: []setup.ChannelProvider{dtSetup, larkSetup}})
go dtCh.Receive(ctx, func(ev im.Event) { _ = sched.Handle(ctx, ev) }) // 适配器已给每条消息一个协程
// 停止：调度器 Shutdown 之后取消 Receive 的 ctx；dtSetup.Close()；dtCh.Close()
```

- `Receive` 每 30 秒核对一次生效线路，连上它们的应用、断开不再需要的；引导页激活线路后可以调 `dtCh.Sync()` 立即核对。引导页正在配置的应用由 `dingtalksetup` 用 `Hold` 连着。
- 钥匙串：引导页把贴的 Client Secret 写到 `agentrelay.dingtalk/pending`，`dingtalksetup` 验证后移到 `agentrelay.dingtalk/<Client ID>`；`binding.keychain_ref` 为后者（`dingtalk.SecretRef`，`dingtalk.ParseSecretRef` 拆开）。旧路径的 `client_id`、`client_secret` 两个条目在同一个服务名下，互不影响。读到 `secret.ErrAccessDenied` 时连接状态码为 `secret_locked`。
- 附件服务：`attachments.Config.Files` 返回 `dtCh`。
- doctor 和 `Channels.Lines`：`dtCh.Status(clientID)`（`State` 为 `connecting`/`online`/`failed`，`Code` 为 `bad_credentials`、`refused`、`server_error`、`network`、`no_secret`、`secret_locked`，重连中为 `disconnect`、`idle`），`dtCh.Dropped()`（闸门按原因的丢弃计数）。Client ID 由 `dingtalk.ClientOf(binding.app_id)` 取。
- SDK 的日志器是进程级的。新路径和旧路径（`agentrelay run` 调 `stream.go` 的 `Start`，会换成旧的日志器）不要在同一个进程里同时用；否则新路径的帧串行只能靠 2 秒兜底交还。
- 出站目标（任务 21 的 EDR 放行说明）：`api.dingtalk.com`（token、卡片、文本、下载码、Stream 网关）、`oapi.dingtalk.com`（媒体上传）、网关下发的 websocket 地址（文档示例为 `wss-open-connection.dingtalk.com`）、下载临时链接的主机（由平台给出，不固定）。

### 步骤提供者（任务 15 的接口）

- `ID()` 为 `dingtalk`；步骤 `dt-perm`、`dt-app`、`dt-cred`、`dt-bot`、`dt-permset`、`dt-pub`、`dt-code`，记录键为 `dingtalk/<步骤>`。
- 按钮（`Act`）：`dt-perm` 的 `perm_yes`、`perm_no`；`dt-bot` 的 `icons`；`dt-permset`、`dt-pub` 的 `review`、`approved`。`Fix.Jump` 用到 `dingtalk/dt-cred`、`dingtalk/dt-pub`、`dingtalk/dt-permset`。
- 凭据表单：`dt-cred` 的 `client_id` 和 `client_secret`（`Secret`，`KeychainRef{agentrelay.dingtalk, pending}`）；`Submit` 只返回检查结果。
- 确认权限选了「不能」时，`dt-perm` 的 `Data` 为 `{"code": 发给管理员的话, "hint": …}`（默认部件，带复制按钮）。绑定步骤 `Widget` 为 `setup.WidgetBind`，`Data` 为 `{"code": "验证 XXXX-XX", "hint": …}`。
- `BindingRecord.Platform` 为 `dingtalk`，`AppID` 为 `<Client ID>/<chatbotUserId>`。`VerifyStatus` 三项：`message`、`card_sent`、`card_updated`。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`（任务 16 没有勾选）。建议合并时按下面改：

1. **design「钉钉企业应用机器人」卡片（StandardCard）。** 开放平台「机器人发送互动卡片（普通版）」「更新机器人发送互动卡片（普通版）」两页都写着「本接口已完成升级，后续将维持现有功能且不再新增能力。未接入的开发者建议使用新版……接口，已接入用户不受影响」，权限一栏企业内部应用写「不支持新增」。新建的应用能不能调这两个接口，只能真机确认。不能时要改用新版卡片（卡片平台的模板加「创建并投放卡片」「更新卡片」），会改动 `internal/card/dingtalk` 的请求体和 design 的卡片一节；建议在 design 里注明这个风险，并把真机确认排进任务 20 的第一步。
2. **design「确认和接着做」、P31。** 「接收消息」文档的字段里没有被引用消息（文本消息只有 `text.content`），适配器的 `QuotedID` 恒为空，长按回复一律走「同意 #n」「#n 内容」「#n 放回」等文本回退。即使真机发现回调里有引用字段，那也是平台的消息 ID，`card` 表存的是 `cardBizId` 和 `processQueryKey`，对不上；要支持引用，需要另存卡片的平台消息 ID，现有接口拿不到。建议 design 写明「钉钉不支持按引用定位，一律用 `#n`」，确认卡片和任务卡片上的说法同步改为以 `#n` 为主。
3. **design「附件」、P32 和 tasks 的退路。** 媒体上传文档的文件类型只有 doc、docx、xls、xlsx、ppt、pptx、zip、pdf、rar（`sampleFile` 的说明更少：xlsx、pdf、zip、rar、doc、docx），AI 常发的 `.md`、`.txt`、代码和日志会被平台拒，卡片上列为「没有发送：…：上传没有成功」；全局错误码页对 40006 又写「image 最大 1MB、file 最大 10MB」，与上传页的 20 MB 不一致。tasks.md 里 P32 测不了时的退路是「不发回文件」，本任务按任务说明实现了按文档的上传和发送。建议：真机确认类型和上限后，在 design 写明钉钉只发文档列出的类型，其他文件打成 zip 再发（或改为在卡片上说明），并统一 `internal/attachments` 的钉钉上限。
4. **design「数据模型」`binding`。** 钉钉的 `app_id` 为 `<Client ID>/<chatbotUserId>`（这样闸门的一次比较同时核对应用和机器人），`keychain_ref` 为 `agentrelay.dingtalk/<Client ID>`，引导页贴的密钥先在 `agentrelay.dingtalk/pending`；另有状态文件 `<应用数据目录>/dingtalk-setup.json`（权限回答、Client ID、各步确认，不含密钥），与 Lark 的 `lark-setup.json` 同类，数据模型里没有。
5. **design「连接与检查」和 SDK 版本。** v0.9.1（最新正式版）有两处缺陷：自己的 websocket ping 超时会让进程崩溃；应答从每帧各自的协程写、不加锁。新路径关掉了 SDK 的 ping 和自动重连，自己重连和看守，并按连接串行处理帧（细节 4–6）。串行靠 SDK 写完应答后的调试日志交还，换 SDK 版本时要重跑 `-race` 的 `TestReconnects` 确认。建议在 design 写明这些约束；长期看，SDK 修好后升级，或者按 Stream 协议文档自己实现连接（协议很小：注册 endpoint、websocket、三类帧、应答）。**旧路径**（`stream.go`）用的是 SDK 默认的自动重连和 120 秒 ping，同样会在连接静默、ping 没有 pong 时崩溃；按 tasks.md「旧路径只做编译适配，不改行为」没有改，新路径跑通后随旧路径一起删除。
6. **design「卡片」投递和 R7.1、R7.3。** 卡片靠 `cardBizId` 幂等，与 design 一致；文本（`batchSend`，完成提醒、文本回复、欢迎语）没有幂等字段，`im.TextMessage.Key` 在钉钉上不发送，结果不明的发送重试时可能多出一条。建议在 design 写明。
7. **design「验通」。** 钉钉的验通是三项（收到消息、卡片已发出、卡片已更新），卡片发不出去时指回「开通权限」；`internal/setup` 的「试一下」按 `VerifyStatus` 全部通过判断，不需要改。
8. **design「引导顺序」、P29。** 开发者后台应用内页的地址带一个内部应用编号，用 Client ID 拼不出来，除确认权限开后台首页外，各步外链都开应用列表，说明里写去哪一页；机器人能力、消息接收模式、权限、发布和可见范围都只记录确认，由验证码那条真实消息（有没有 `senderStaffId`）和验通的卡片发送判断。「开通权限」「发布」两步加了「已提交，等审批/审核」的等待，与 Lark 的发布一步相同。
9. **入站核对（R6.3）。** 消息的 `robotCode` 与连接的 Client ID 不同时丢弃：文档和官方 Python SDK 都把企业内部应用的 robotCode 当作 Client ID 用。若真机发现两者不同，改 `inbound.go` 里这一处（只认连接的 Client ID）。
10. **R3.4「随包提供所需的图标和预览图」。** 这里只引用相对路径 `assets/agentrelay-240.png`、`assets/agentrelay-preview.png` 和下载入口（`RevealAssets`）；图片本身和在 Finder 中显示的 GUI 方法由打包和组装（任务 14、21）提供，`setup.GUI` 现在没有这个方法。

## 没完成的事项和已知缺口

- 真机项全部阻塞（见上表），P29–P33 仍是阻塞；旧路径没有删除；tasks.md 任务 16 没有勾选。
- `internal/card/dingtalk` 按文档核对，没有改；钉钉卡片的 markdown 能力和长度上限（P33 同组）没有实测，删除仍只加粗。
- 静默看守的门限按「没见过平台 ping 时 10 分钟」保守取值，平台 ping 的实际间隔没有实测；平台若对空闲连接从不 ping，适配器每 10 分钟重建一次连接（先建新的再关旧的）。
- 文本没有幂等（见「对规格的影响」6）；`Receive` 没在跑时放行的消息丢弃（平台不重投）。
- 帧串行依赖 SDK 的一行调试日志；拿不到时 2 秒兜底（帧处理会变慢，不会卡死）。
- 验通状态和验证码只在内存里，重启后作废重来（与 Lark 相同，design 允许）。
- 下载码随附件清单存进 `round.attachments`（`internal/attachments` 的设计）；它是临时的，不是令牌。

## 提交

| 提交 | 内容 |
| --- | --- |
| `ffff407` | `internal/im/dingtalk`：新路径的适配器（Stream 连接、重连和看守、闸门、卡片和文本、下载和上传、access token）；`internal/im/dingtalk/dingtalktest` 假平台；适配器的测试 |
| `c41a332` | 按连接串行处理帧到 SDK 写完应答，SDK 客户端在轮次里关闭，日志器只装一次；用真实 `card.Notifier` 的 `cardBizId` 重试和重连后更新重试的测试 |
| `93d0f20` | `internal/im/dingtalk/dingtalksetup`：引导页的渠道步骤提供者；附件经适配器暂存的测试 |
| 本记录所在的提交 | `verification/task-16-v4.md` |

仓库没有远端，没有推送；按要求没有合并，没有切分支，没有动别的 worktree，没有改 `internal/app`、`cmd/agentrelay`。开工时和写本记录时 `git rev-list --count HEAD..spec/write-mode-v3` 都为 0（`spec/write-mode-v3` 仍在 `0369aee`）。

## 清理

- 临时目录 `/tmp/ar-t16`（SDK 实验 `exp/`、反证用的源码副本 `anti/`、测试日志、记录草稿）在结束前删除；测试的数据库、状态文件都在 `t.TempDir()`。
- 机器上 `internal/app` 的 `TestRealE2E`（别的 agent 的）一直在跑，没有动它；没有用 `pkill` 一类按模式结束进程，没有在共享 shell 里 export 变量。
