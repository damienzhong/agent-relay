# 任务 12（v4）验证记录：卡片、完整回复和投递

2026-12-07，无人值守，分支 `v4/task12-cards`（从 `spec/write-mode-v3` 的 `c626b8f` 开出）。全部为模拟测试：渠道是假发送器，执行器是夹具（`executortest`），数据库和普通文件夹建在 `t.TempDir()`，凭据、令牌、私钥都是合成的；没有访问 Lark、钉钉，没有运行真实的 Kiro、Codex。

## 结论

- 新建 `internal/redact`（从 `internal/relay` 复制 `Redact`、`Truncate`，`relay` 改为调用它，行为不变；新增凭据筛查 `Screen`）、`internal/card`（实现 `scheduler.Notifier`：卡片视图、文本回复、完整回复分页、投递引擎）、`internal/card/lark`（Lark 卡片 JSON 2.0 和消息接口的请求体）、`internal/card/dingtalk`（钉钉 `StandardCard` 的 cardData 和发送、更新的请求体）。
- `internal/scheduler` 没有改动：意图里缺的工作区名字和完成提醒所属的任务卡片，由 `internal/card` 从 `task.Store` 和 `round.card_id` 查。
- 任务说明列出的 8 个守护测试都有对应的测试函数并通过；两个反证（只逐页筛查、去掉 Lark 每条消息的限频）都让对应的守护测试失败。
- 真机联调没有做（任务 16、17 接平台传输，任务 20 真机）。

## 改了什么

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `internal/redact` | `redact.go` | `Redact`、`Truncate`（原样复制，正则一字不改）；`Screen(s, secrets...)`：先按原值隐藏调用方注入的密钥（长的先换，短于 8 个字符的不按原值换），再隐藏完整的私钥块（PEM、OpenSSH、PGP）和没有结尾行的私钥块（头行加后面的密钥行），再隐藏令牌格式（`ghp_` 等 `gh[pousr]_`、`github_pat_`、`glpat-`、`AKIA`/`ASIA`、`sk-`、Stripe `sk_live_`、Slack `xox?-`/`xapp-`、Google `AIza`、`npm_`、JWT、`Bearer`、`password=` 一类赋值），一律换成「[已隐藏]」；前缀要在词首（`risk-assessment…` 不是 `sk-` 令牌）；筛两遍结果不变 |
| `internal/relay` | `relay.go`、`relay_test.go` | 改为调用 `redact.Redact`、`redact.Truncate`；原来的 `TestRedactAndTruncate` 移到 `redact.TestRedactAndTruncateUnchanged`，断言不变 |
| `internal/card/lark` | `lark.go` | `Card`（`schema` 2.0、`config.update_multi: true`、`config.summary` 为标题；标题栏按状态配色；正文一个 markdown 组件；按钮并排，`behaviors` 为 `callback`；页脚为 `notation` 字号的灰字）；`CreateBody`、`ReplyBody`、`PatchBody`、`BodySize`、`CallbackResponse`（`card.type: raw`，可带 toast）；`Value`、`ParseValue`（只认 design 规定的几种 value 形状）；`Escape`（纯文本里的 markdown 语法字符写成 `&#NN;`）、`Markdown`（AI 回复在代码以外的 `<字母`、`</` 写成 `&#60;`）、`Font`、`TextCost`（一段文字给请求体增加的字节数，两层 JSON 转义，精确可加）；常量 `MaxBodyBytes` 30 KB、`BodyBudget` 28 KB、`MaxPageRunes` 5000、`MaxTables` 4、`UpdatesPerSecond` 5、`UpdateWindow` 14 天 |
| `internal/card/dingtalk` | `dingtalk.go` | `CardData`（`config`、`header.title`、`contents`：正文 markdown、分隔线、页脚 markdown；没有按钮）；`SendBody`（`cardTemplateId: StandardCard`、`cardBizId`、`robotCode`、`cardData`、`singleChatReceiver`）、`UpdateBody`（`cardBizId`、`cardData`）；`Runes`；`Markdown`（代码块以外的相邻行加 CommonMark 硬换行）；`Escape`（只去掉换行）；常量 `MaxCardRunes` 2000（P33 未实测时的保守值） |
| `internal/card` | `notifier.go`、`run.go`、`slot.go`、`send.go`、`apply.go` | `Notifier`（`New`、`Run`、`Notify`、`Retry`、`Latest`、`Verify`、`IDENotice`、`Text`）、投递引擎 |
| | `model.go`、`compose_task.go`、`compose_other.go`、`dialect.go`、`reasons.go`、`texts.go`、`pages.go`、`db.go`、`clock.go` | 卡片视图和合并、五种任务卡片状态、续页、确认卡片、冲突卡片、验通卡片、IDE 完成推送、完成提醒、文本回复和欢迎语、原因和备注的说法、取出【图片】/【文件】行和分页、`card` 表的投递列、时钟接口 |
| | `*_test.go`、`testdata/` | 守护测试、快照测试（`testdata/lark/*.json`、`testdata/dingtalk/*.json` 为 14 种卡片各两个平台；`testdata/replies-*.txt` 为全部文本回复） |

## 规格没写、本任务自己定的细节

1. **卡片内容存在哪。** `card.content` 存卡片视图的 JSON（已筛查，按渠道转好的 markdown）和投递要用的元数据：幂等键（Lark 的 `uuid`、钉钉的 `cardBizId`）、首次发送回复的消息或卡片、先等哪张卡片的哪个修订号、首次尝试和首次成功的时间、这个修订号是不是进度更新。重启后从这里重画卡片和续发。AI 回复里【图片】/【文件】行的原始路径只在内存里交给任务 13，不入库。
2. **`delivery_state` 的取值**：`pending`（期望修订号还没发）、`sent`、`retrying`（上次失败，退避重试）、`failed`（平台拒绝，或连续失败满 24 小时；之后再有新修订号会重新尝试）、`unknown`（Lark 创建结果不明，而且 uuid 的一小时已过，不再发）、`expired`（Lark 卡片超过 14 天，改发了文本）。
3. **任务卡片五种状态的画法**（以 `interaction-v4.html` 为准）：
   - 排队中：接着做时灰字「接着 #n 做 · 同一份副本」，「排在 #n 正在做的那一轮之后，那一轮做完就开始。」
   - 正在做：第一行 ✓「复制了一份「<工作区>」，在副本里做」（git 为「在「<工作区>」的副本里做」；接着做换成灰字「接着 #n 做 · 同一份副本」），再加最近 3 步，最后一步用 ●；等你确认时标题为「等你确认 ↓」，加一行「● 等你确认：<摘要>（确认卡片另发了一条）」。工作区名字不在 `TaskCard` 里，从 `task.Store` 查。Lark 带「停止」按钮，钉钉页脚写「长按回复「停止」可停下（或发「停止 #n」）」。
   - 做完了：回复第一页 → 文件清单 → 没有发送的文件 → plain 的放回说明或 git 的技术小字 → 没做的一步（「没做：<摘要>（没有得到你的同意）」）→ 备注；页脚「#n · Kiro · 2 分 40 秒 · 0.42 credits · 长按回复可接着改」。
   - 没做完：一句原因（停止、超时、两次被重启打断、配置变了、执行器或调度器的错误码，Kiro 的用 `kiro.Reason`）、改动留在哪（git 写分支，「没有提交，也没有推送」）、下一步（「长按这张卡片回复，可以接着做」）；有回复时同样分页。
   - 需要你回到电脑前：「Mac 上 Kiro 的登录过期了，这一轮没能做。」「回到电脑后，**双击 AgentRelay**，按页面提示重新登录，然后再发一次。」；依赖缺失时加「程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。」
4. **用时。** 运行中粗略显示（「刚开始」、「已 20 秒」按 10 秒取整、「已 N 分钟」），避免每秒重画卡片；结束后精确到秒（「40 秒」「2 分 40 秒」「1 小时 5 分」）。credits 只给 Kiro，这一轮跑过才显示，保留两位小数。
5. **文件清单。** 删除在最前，然后新建、修改，各自按路径排；最多列 5 个，超过时加灰字「…还有 k 个（共 n 个：新建 a、修改 b、删除 c）」；路径超过 80 个字符时保留结尾。Lark 删除红、新建绿、修改蓝；钉钉的颜色没有实测，删除改为加粗的「**− 删除**」。原型 G 的「长按回复「全部列出」」没有对应的指令，没有做，改为显示数量。
6. **放回在卡片上的样子**（plain 的做完了卡片）：可放回时「放回我的文件夹」「先不放」，正文「现在还在副本里，你的文件夹没变。」（有删除时加「删除也只在副本里，放回时才会真正删掉。」）；先不放后「先不放 · HH:MM」置灰、放回按钮仍可用；放回中「正在放回…」；等冲突选择「先在冲突卡片上选一下」；放回完成标题改「已放回 · HH:MM」（灰），按钮置灰写同样的字，正文写放回了几个、保留了几个你的版本、没有放回的文件和原因、「想撤回，长按这张卡片回复「撤回」」；回滚或失败「放回没完成，已恢复原样，可以重新放回」；撤回完成标题「已撤回 · HH:MM」，改动回到待放回清单，两个按钮重新可用；`Superseded` 之后按钮置灰写「到最新的卡片上放回」。钉钉把按钮换成加粗的长按回复提示和「（或发「#n 放回」）」。
7. **git 的技术小字**（只在做完了）：「分支 … · 本地提交 n 个 · +a −d 行」、测试结果（「go test 通过」「go test 没通过（退出码 1）」「go test：看不出结果」，测试结果只在 git 卡片上显示）、代为推送和开 PR 的结果（PR 链接写成 markdown 链接「查看 PR」，网页链接写「分支已推送，PR 还没开：在网页上开 PR」）、合并命令（Lark 为代码块，钉钉为行内代码）。
8. **确认卡片。** 标题「等你确认：<摘要前 40 字>」，Lark 的 `config.summary` 也是它，锁屏通知能看到要做的事（R5.5）；正文「**#n 想做：**<摘要>」、代为推送时「实际要做：把分支 … 推到 … 的同名分支（不强推），再开一个合到 … 的 PR」、「影响」「原因」两行（按规则 ID 给出日常说法）、「同意后，这一轮里其他需要确认的动作也会直接做。」；页脚「#n · 30 分钟内没回就当不同意（HH:MM 前）」。决定后标题为「已同意 · HH:MM」「没同意 · HH:MM」「超时，按不同意处理」「已失效」，按钮只剩一个置灰的结果。决定的意图不带推送计划，沿用创建时的。
9. **冲突卡片。** 最多列 5 个文件，「**<路径>**（你在 M月D日 HH:MM 改过）」或「（你在电脑上删掉了）」；按钮「都用 AI 改的」「都保留我的」（撤回为「都恢复」「都保留现在的」）；选完后标题「已选：<选择> · HH:MM」（`ConflictCard` 没带选择时间，取意图到达的时间），按钮置灰。选择后的意图不带文件清单，沿用之前的。
10. **验通卡片**三种状态：收到（「正在检查这张卡片能不能原地更新…」）、更新（「卡片发送和原地更新都正常」）、完成（Lark 按钮回调到达，「已验通」，按钮置灰）。Lark 的「收到了」按钮在前两种状态都有。
11. **完成提醒**用文本消息，作为任务卡片的回复，排在续页之后：「#n 做完了：<结论>」（结论为回复第一行去掉 markdown，最多 60 个字；plain 还有待放回时加「，等你决定放不放回」）、「#n 没做完：<原因>」、需要回电脑时「#n 没做完：<原因>，回到电脑后双击 AgentRelay 处理」。
12. **续页。** 第一页在任务卡片里，续页从 2 编号：「#n 续 k/m」，m 是总页数；续页作为任务卡片的回复发出，第一张续页等任务卡片带回复的那个修订号送达，之后每页等前一页；最多 20 页，再多的不发，任务卡片注明「回复太长，后面还有 N 页没有发，回到电脑上看完整的回复」。
13. **页长。** Lark：每页不超过 5000 字、4 个表格（一个 markdown 组件最多 4 个表格），请求体按 28 KB 规划（留 2 KB 给平台按样式标签放大），发送前再按 30 KB 检查；第一页和任务卡片的其他内容共用一张卡片，另外给之后的放回结果、没有发送的文件留 4 KB。钉钉：一张卡片的正文加页脚不超过 2000 字（`dingtalk.MaxCardRunes`），第一页另留 300 字。代码块在页尾被切开时，本页补上结束行，下一页重新开始。一行比一页还长时在行内切开。
14. **筛查的顺序。** 整个回复先筛一遍再分页（私钥块跨页也能整块隐藏），每页发出前再筛，画好的卡片每个字符串（标题、正文、页脚、按钮）再筛一遍；Lark 的实体转义在筛查之后。
15. **文本回复**用纯文本发（`SendText`），不进 `card` 表；按 Lark 5000 字、钉钉 2000 字分页；失败按退避重试，最多 10 分钟，重启后不续发。
16. **节奏。** 只有一个协程管状态，发送在各自的协程里，一张卡片同时只有一个请求；进度更新（排队中、正在做的任务卡片）距这张卡片上次发送至少 1 秒；其他更新（终态、放回、决定）不等这 1 秒，但 Lark 同一条消息任意 1 秒内最多 5 次发送（创建也算）；Lark 往同一个私聊发新消息（卡片和文本）同样每秒最多 5 条（保守值，Lark 发消息接口对同一用户有频控）。每张卡片只保留最新的期望状态，所以终态到达时，还在等的进度更新被它取代；画出来和上次一样的更新不产生新修订号。
17. **重试。** 1 秒起翻倍，最长 1 分钟；连续失败 24 小时记 `failed`；`Retry()` 让等待中的卡片立刻重试（渠道重连后调）。适配器的错误可以带 `Permanent()`（不再重试）、`TooOld()`（Lark 230031）、`RetryAfter()`（限频）三个方法，其余一律按暂时失败处理，创建时按「结果不明」处理。
18. **创建结果不明。** Lark：同一个 `uuid` 重发（平台一小时内同一 uuid 只发一条），离首次尝试超过 50 分钟就记 `unknown`，不再发。钉钉：首次发送前生成 `cardBizId`（UUID v4）并写进 `card.platform_id`；发送结果不明时，下一次先按 `cardBizId` 更新（卡片已在就算发出了），更新失败再用同一个 `cardBizId` 发送。
19. **14 天。** 从首次发送成功算起；Lark 卡片超过 14 天（或平台回 `TooOld`）时，更新改为在这张卡片下回复一条文本「#n <卡片标题>（这张卡片发出已超过 14 天，不能再更新，改发这条消息）」，状态记 `expired`；只把按钮置灰的更新（`Superseded`）不发文本。
20. **意图没带卡片 ID**（调度器登记失败）时由这里登记；任务卡片、确认卡片、冲突卡片的登记本来就是幂等的。
21. **欢迎语和帮助。** `Welcome(渠道, 工作区, 类型)` 给出场景 A 的原文（钉钉把「点「放回我的文件夹」」换成「长按卡片回复「放回」」，git 工作区换成分支和合并的说法）；帮助为场景 M 的 5 行加 requirements 新增的 7 个指令，钉钉另加一行「#编号」回退写法。全部文本回复见 `internal/card/testdata/replies-lark.txt`、`replies-dingtalk.txt`。
22. **卡片上的时间**按 `Config.Location`（默认本机时区），写「HH:MM」；冲突文件的修改时间带日期。

## 守护测试对应的测试函数

| 守护测试 | 测试函数 |
| --- | --- |
| 最终回复含合成私钥、`ghp_` 令牌和合成应用密钥原值，分页后所有出站消息都不含它们 | `card.TestRepliesNeverCarryCredentials`（Lark、钉钉各一遍：32 个私钥块（一半在代码块里）、令牌和密钥原值散在 64 段回复里，有的落在页尾；步骤、等你确认、确认卡片摘要、文件路径、没做的一步、完成提醒、文本回复、IDE 推送都带着它们；检查每条出站消息解码实体后的全部字符串，以及 `card.content` 全表）；`card.TestLarkReplyTagsAreShownNotActedOn`；`redact.TestScreenHidesCredentials`、`TestScreenKeepsOrdinaryText`、`TestScreenLongestSecretFirst` |
| 卡片更新失败只重试卡片，不重新执行、不重新发起确认 | `card.TestCardRetryDoesNotRerunOrReask`（真实的 `scheduler` 加假 Codex，普通文件夹；每 5 次卡片更新请求有 4 次失败；中途重启 Notifier；最后执行器只跑 1 次，`approval`、`run`、`round`、`task` 各 1 行，确认卡片只发 1 张，全部卡片 `sent_rev = desired_rev`，任务卡片最后为「做完了」） |
| 终态更新覆盖排队中的进度更新 | `card.TestTerminalUpdateReplacesQueuedProgress`（Lark、钉钉：1 秒内的两次进度更新没有发，做完了在同一时刻发出，之后再也没有发被覆盖的进度） |
| 同一条 Lark 消息 1 秒内的更新不超过 5 次（假时钟） | `card.TestLarkAtMostFiveUpdatesPerSecond`（12 个终态更新：任意 1 秒内不超过 5 次，第 6 次推到下一秒发出，最后一个的内容送达） |
| 钉钉重试沿用原 `cardBizId` | `card.TestDingTalkRetryKeepsCardBizID`（首次发送前 `card.platform_id` 已有 `cardBizId`；前两次发送失败，中间重启 Notifier；每次发送和对账更新都用它）、`TestDingTalkUnsureSendIsReconciled`（结果不明而卡片已在：按 `cardBizId` 更新，不发第二张） |
| 超长回复按页切分且每页 Lark 载荷不超过 30KB | `card.TestLongReplyPagesFitLarkLimits`（约 6 万字，含引号、反斜杠、尖括号、跨页的代码块和 54 个表格：每条消息的发送、回复、更新请求体都不超过 30 KB，每页不超过 5000 字、4 个表格，代码块不跨页敞开，续页标题「#9 续 k/m」、回复在任务卡片下面，去掉分页加的围栏行后与原文一致）、`TestDingTalkPagesFitCardLimit` |
| 文件清单删除在最前、超过 5 个显示数量 | `card.TestFileListDeletesFirstAndCount`（Lark 红色、钉钉加粗；8 个文件只列 5 个并写明各类数量；5 个时不写数量） |
| 按钮 `value` 只含规定字段 | `card.TestButtonValuesCarryOnlyDesignFields`（停止、放回和先不放、同意和不同意、冲突两选、验通五种按钮，从 Lark 卡片 JSON 里取出 `behaviors[].value` 逐字比对，并经 `lark.ParseValue` 往返）；`lark.TestValues`（多一个键、未知选项、缺 `round_id` 都不认） |

本任务另加的测试：`TestProgressUpdatesAreASecondApart`、`TestSystemClockDelivers`（系统时钟下的节奏）、`TestLarkUnsureCreate`（同一 uuid 重试，一小时后记 `unknown` 不再发）、`TestLarkTooOldCardSendsText`（超过 14 天改发文本、只置灰按钮的不发、平台回 `TooOld` 也一样）、`TestPagesAndReminderFollowTheirCard`（续页在任务卡片带回复的修订号之后、逐页、作为任务卡片的回复；完成提醒最后；引用续页和提醒能定位任务）、`TestRestartResumesUndeliveredCard`（重启后续发，不新建卡片；重启后到达的放回结果从 `card.content` 重画）、`TestFilesAreHandedOverAfterTheCard`、`TestIDENoticePages`、`TestLatestAndRetry`、`TestVerifyCard`、`TestTextIsScreenedAndPaged`、`TestSnapshots`、`TestReplyTexts`、`TestWelcomeIsSceneA`、`TestHelpHasSceneMAndNewCommands`、`TestTestResultLine`、`TestApprovalDecisions`；`lark.TestCardIsJSON2SharedCard`、`TestBodiesAndSizes`（`TextCost` 与请求体增长逐字节相等）、`TestEscapeAndMarkdown`；`dingtalk.TestCardDataAndBodies`、`TestMarkdownKeepsLineBreaks`；`redact.TestRedactAndTruncateUnchanged`。

## 关键反证

在工作区外的临时副本里（`git archive HEAD` 解出到 `/tmp/ar-t12/anti1`、`anti2`，用完删除）各改坏一处，跑对应的守护测试，都失败；工作区里的代码没有这些改动。

| 改坏的地方 | 失败的测试和输出 |
| --- | --- |
| 1（关键）整个回复不先筛查，只逐页筛（`pageReply` 里去掉 `n.screen(body)`） | `TestRepliesNeverCarryCredentials`：`dingtalk: send_card carries "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQ…"`。钉钉页短，一个私钥块的头行落在上一页页尾，下一页开头的密钥行不带头行，逐页筛查认不出它。所以 design「每页发出前做凭据筛查」不够，必须先筛整段 |
| 2 去掉 Lark 同一条消息每秒 5 次的限制（`readyAt` 不看这条消息的发送记录） | `TestLarkAtMostFiveUpdatesPerSecond`：`12 sends of one message within a second from 14:30:00.000` |

## 命令和结果

| 命令（在 `94ea75a` 上，2026-12-07 06:44–06:52，本机同时有别的 agent 在跑全仓测试，负载 6–10） | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -count=1 ./...` | 第一次：除 `internal/control` 的 `TestGUIRoundTrip` 偶发失败一次外全部通过（见「没完成的事项」）；重跑一次全部通过，`internal/card` 5.5 秒、`internal/scheduler` 22.1 秒 |
| `go test -race -count=1 ./internal/card/... ./internal/redact/... ./internal/scheduler/...` | 通过：`internal/card` 13.0 秒、`card/dingtalk` 1.3 秒、`card/lark` 1.2 秒、`redact` 2.0 秒、`scheduler` 28.9 秒 |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |
| 开发中另跑：`go test -race -count=3 ./internal/card/... ./internal/redact/...` | 通过。之前两次失败都出在测试辅助代码：假时钟的 `Stop` 没加锁（竞态检测报出，已加锁）；`TestRepliesNeverCarryCredentials` 在 `-race` 加高负载下一次等待超过辅助函数的 10 秒（改为 60 秒；同时把 `Run` 里 `pump` 和 `nextWake` 改为用同一个时刻，免得两次读时钟之间到期的投递漏掉定时器）。单独连跑这个测试 4 次（`-race`）都通过 |
| `go test -count=30 -run TestStopCancelsCurrent ./internal/relay/`（本分支和 `git archive` 出的原始代码各一次） | 都通过 |
| `go test -count=5 -run TestGUIRoundTrip ./internal/control/`（本分支和原始代码各一次） | 都通过 |

临时文件（测试日志、原始代码和反证用的副本）在 `/tmp/ar-t12`，结束前已删除。

## 接口说明

### 平台渲染器和发送接口（任务 16、17）

`internal/card` 经 `im.Outbound` 发出平台无关的 `im.Card`（标题、状态、正文 markdown、页脚、按钮）。Lark 的正文已是 Lark 的 markdown（实体转义、`<font>` 颜色），钉钉的正文已带长按回复提示和「#n」回退写法、没有按钮。适配器只把 `im.Card` 交给下面的函数得到请求体，原样发出，不改内容，不做重试和限频（这些在 `internal/card` 里）。

**Lark（`internal/card/lark`）**

| `im.Outbound` 方法 | 接口 | 请求体 | 返回 |
| --- | --- | --- | --- |
| `SendCard(m)`，`m.ReplyTo` 为空 | `POST /open-apis/im/v1/messages?receive_id_type=chat_id` | `lark.CreateBody(m.ChatID, m.Key, m.Card)`（`uuid` 为 `m.Key`，平台一小时内同一 uuid 只发一条） | `MessageRef{ID: data.message_id}` |
| `SendCard(m)`，`m.ReplyTo` 不为空 | `POST /open-apis/im/v1/messages/{m.ReplyTo}/reply` | `lark.ReplyBody(m.Key, m.Card)` | 同上 |
| `UpdateCard(ref, c)` | `PATCH /open-apis/im/v1/messages/{ref.ID}` | `lark.PatchBody(c)` | — |
| `SendText(m)` | 同上两种（`msg_type: text`，`content` 为 `{"text": …}`） | 适配器自己拼 | `MessageRef{ID: message_id}`（完成提醒要靠它被引用） |

- 按钮回调：`event.action.value` 用 `lark.ParseValue` 转成 `im.Callback`（只认 design 的几种形状，别的当 `DropMalformed`）。回调要在 3 秒内应答：`Handle` 返回后用 `Notifier.Latest(ctx, open_message_id)` 取这张卡片现在该显示的样子，`lark.CallbackResponse(card, toast)` 作为应答体；后台随后照常 PATCH 一次，内容相同。
- 错误：平台拒绝且重试无用时（230001 参数错误、230011 已撤回、230110 已删除、230025 超长、230099 等）让错误带 `Permanent() bool` 返回 true；230031（超过 14 天）带 `TooOld() bool`；230020（限频）带 `RetryAfter() time.Duration`。其余错误（超时、断网、5xx）原样返回，`internal/card` 当作结果不明。
- 常量：`lark.MaxBodyBytes`、`BodyBudget`、`MaxPageRunes`、`MaxTables`、`UpdatesPerSecond`、`UpdateWindow`。

**钉钉（`internal/card/dingtalk`）**

| `im.Outbound` 方法 | 接口 | 请求体 | 返回 |
| --- | --- | --- | --- |
| `SendCard(m)` | `POST /v1.0/im/v1.0/robot/interactiveCards/send` | `dingtalk.SendBody(robotCode, 本人 staffId, m.Key, m.Card)`（`m.Key` 就是 `cardBizId`，首次发送前已写进 `card.platform_id`） | `MessageRef{ID: m.Key}` |
| `UpdateCard(ref, c)` | `PUT /v1.0/im/robots/interactiveCards` | `dingtalk.UpdateBody(ref.ID, c)` | — |
| `SendText(m)` | 机器人单聊消息接口（任务 16 定） | — | `MessageRef{ID: <消息标识>}` |

- `m.ReplyTo` 在钉钉没有对应字段，忽略即可。`dingtalk.MaxCardRunes` 是 P33 实测前的每张卡片字数；实测后改这个常量。
- 错误的三个可选方法同上。按 `cardBizId` 更新一张不存在的卡片时返回任意错误即可（发送结果不明后的对账会据此改为重新发送）。

### 附件列表的接入点（任务 13）

- `Config.Files` 实现 `card.Files`：`Send(ctx, FileJob) ([]Unsent, error)`。`FileJob` 有 `Chat`、`TaskID`、`Number`、`RoundID`、`ReplyTo`（任务卡片的平台消息 ID，文件作为它的回复发出）、`Files`（`[]OutFile{Kind: image|file, Path: AI 写的原样}`，已从回复里取出，只取单独成行、代码块以外的【图片】/【文件】行）。
- 调用时机：每轮一次，在这一轮任务卡片带回复的修订号送达之后，在单独的协程里；`Send` 可以慢（上传），返回被拒的文件 `Unsent{Name, Reason}`，卡片随即更新出「没有发送：<Name>：<Reason>」。`Name`、`Reason` 会被筛查。
- 没有配置 `Files` 时，每个文件都列为「没有发送：<文件名>：这个版本还不能发回文件」。
- 限制：交接在内存里，任务卡片送达之前后台重启，这一轮的文件不会再交给 `Files`。

### IDE 完成推送、欢迎语、运行状态通知、验通（任务 16–19）

- `Notifier.IDENotice(ctx, IDENotice{Chat, Session, Title, Conclusion}) (cardID, error)`：标题「IDE 里的「<标题>」做完了」，结论按完整回复分页筛查，每页一张 `card(kind='ide_notice', ide_session_id=Session)`，返回第一张的 ID（写 `ide_notice.card_id`）。去重（`NoteIDEReply`）在调用前由任务 18 做。
- `card.Welcome(渠道, 工作区名, 类型)` 是绑定后的欢迎语；`Notifier.Text(chat, replyTo, text)` 发任意文本（欢迎语、恢复在线、依赖缺失、每日状态），同样筛查、分页、重试。
- `Notifier.Verify(ctx, VerifyCard{Chat, CardID, VerifyID, State, At})`：第一次 `CardID` 为 0，登记 `card(kind='verify')` 并发送，返回 `Delivery{CardID, PlatformID}`；之后同一 `CardID` 依次 `VerifyUpdated`、`VerifyDone`（Lark 按钮回调到达后）。每次等到平台收到才返回，失败返回错误，引导页据此显示各环节。
- 渠道重连后调 `Notifier.Retry()`，等待重试的卡片和文本立刻再试（R7.4「已知原卡更新失败后的重试」）。

### 后台组装时怎么构造 Notifier（任务 14）

```go
n, err := card.New(card.Config{
	DB:    db,        // store.Open 的同一个库
	Store: taskStore, // task.New(db, time.Now)，与调度器共用
	Outbound: func(id im.ID) im.Outbound {
		if a, ok := registry.Get(id); ok {
			return a
		}
		return nil // 渠道没连上：卡片等着，之后重试
	},
	Secrets: func() []string { return appSecrets }, // 启动时从钥匙串读出、放在内存里的 Lark App Secret、钉钉 Client Secret
	Files:   attachments,                            // 任务 13；之前为 nil
	Logf:    logger.Printf,
})
go n.Run(ctx)                  // 先于 s.Recover 启动也可以：Notify 在 Run 之前到达的意图会排队
s, err := scheduler.New(scheduler.Config{..., Notifier: n, ...})
```

- `Run` 启动时续发上次没发完的卡片（同一幂等键、同一修订号，不调调度器）。停止时，在调度器 `Shutdown` 之后再取消 `Run` 的 ctx（和 `Channels` 同一步），这样最后的卡片更新还能发出；没发出的下次启动续发。
- `Notify` 不阻塞、不调回调度器；`Latest`、`Verify`、`IDENotice` 在 `Run` 的协程里排队执行，需要 `Run` 在跑，调用方给 ctx 设期限。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`（任务 12 没有勾选）。建议合并时按下面改：

1. **design「卡片」完整回复**写「每页发出前做凭据筛查」。只逐页筛不够：私钥块跨页时，后一页的密钥行不带头行，认不出（见「关键反证」1）。建议写成「整段回复先筛查再分页，每页发出前再筛一遍」。
2. **design「卡片」完整回复的页长**补上：Lark 一个 markdown 组件最多 4 个表格，分页也按它切；请求体按 28 KB 规划、30 KB 检查（平台会按样式标签把请求体算大）；第一页和任务卡片的其他内容共用 30 KB 或 2000 字，并给之后的放回结果留余量；续页从 2 编号（「#n 续 k/m」，m 为总页数，第一页在任务卡片里）；一个回复最多发 20 页。钉钉的 2000 字（P33 的退路）在这里按「一张卡片的正文加页脚」算，比「每页 2000 字」更保守。
3. **design「卡片」投递**补上 `card.delivery_state` 的取值（`pending`、`sent`、`retrying`、`failed`、`unknown`、`expired`）和 `card.content` 的内容（视图加幂等键等投递元数据，已筛查）；Lark 往同一个私聊发新消息也按每秒 5 条限（保守值），design 只写了同一条消息每秒 5 次更新。
4. **R7.3「创建结果不确定」**：Lark 的 uuid 只在一小时内去重，离首次尝试超过 50 分钟仍不确定时记 `unknown`、不再发，以免发出第二张；建议写进 design。钉钉按 `cardBizId` 先更新对账、再用同一标识重发，与 design 一致。
5. **design「按钮回调」**只写了 value 里有哪些对象 ID 和选项，没写键名。这里定为：确认卡片 `approval_id` + `decision`（`approve`/`decline`）；放回按钮 `task_id` + `round_id` + `action`（`put_back`/`not_now`）；停止按钮 `task_id` + `action: stop`；冲突卡片 `put_back_id` + `choice`（`ai`/`mine`）；验通卡片只有 `verify_id`。建议把键名写进 design。
6. **确认卡片的标题**带上要做的事（「等你确认：<摘要>」，Lark 的 `config.summary` 同样），因为 R5.5 要求锁屏通知里看得到；原型的标题只有「等你确认」。
7. **钉钉卡片的 markdown 能力没有实测**（与 P33 同组）：颜色（`<font color>`）、转义、单个换行是否保留、行首「#12」会不会被当成标题。现在钉钉上删除只加粗不标红，纯文本不转义，AI 回复的相邻行加硬换行。任务 16 实测后改 `internal/card/dingtalk` 和 `dingDialect`。
8. **interaction-v4 场景 G** 的「…还有 4 个，长按回复「全部列出」」没有对应的指令，没有做；超过 5 个时显示「…还有 k 个（共 n 个：新建 a、修改 b、删除 c）」。
9. **`im.TextMessage` 没有幂等键**：Lark 发文本（完成提醒）结果不明而重试时，可能多发一条提醒。建议任务 17 动 `internal/im` 时给 `TextMessage` 加 `Key`（Lark 的 `uuid`），`internal/card` 改为传卡片的键。
10. **design「卡片」文本回复**只写了「按 interaction-v4.html 的文案」。原型没有的回复（`/status`、`/ws`、`/pause`、各种拒绝）的措辞由这里定，全部列在 `internal/card/testdata/replies-*.txt`，建议主人过一遍。
11. **超过 14 天的卡片**只把按钮置灰（新一轮开始时旧卡片的 `Superseded`）的更新不改发文本，只有放回、决定、轮次结束这类结果才发；design 写的是「更新失败时改发一条文本回复说明结果」，建议注明。
12. **design「附件」发**：「没有发送」清单由 `Files.Send` 返回，文件在任务卡片带回复的修订号送达后才交出去（要作为任务卡片的回复发出）；这一步在内存里，重启会丢。

## 没完成的事项和已知缺口

- 没有真机联调：平台传输由任务 16、17 接入，`internal/card/lark`、`dingtalk` 的请求体按官方文档和钉钉官方示例写，没有对真实接口发过。
- 钉钉卡片的 markdown 能力和长度上限没有实测（见「对规格的影响」7、2）。
- 文本回复、文件交接、完成提醒的文本发送不跨重启：重启时还在队里的文本回复丢掉；卡片（含续页、完成提醒、IDE 推送）都在 `card` 表里，会续发。
- `Retry()` 只重试内存里的卡片和 `card` 表里 `pending`、`retrying` 的卡片；已记 `failed` 并被移出内存的卡片要等下一次修订号。
- 旧链路 `internal/relay` 的 `TestStopCancelsCurrent` 有一个早就存在的竞态（「正在停止」和「已停止」两条回复谁先到不确定），本任务第一次跑时撞上一次，之后在本分支和原始代码上各连跑 30 次都通过；没有改它（`internal/relay` 留到任务 16 删除，另有分支 `fix/relay-stop-test`）。
- `internal/control` 的 `TestGUIRoundTrip` 在第二次全仓测试时失败一次（`launches = 0; want 1`：GUI 的长轮询比 `Submit` 先到时不会拉起 GUI），在本分支和原始代码上各连跑 5 次都通过；与本任务无关，没有改。

## 提交

| 提交 | 内容 |
| --- | --- |
| `a791718` | `internal/redact`：`Redact`、`Truncate` 从 `relay` 移来，`relay` 改为调用；`Screen` |
| `8bfd834` | `internal/card/lark`、`internal/card/dingtalk`：平台渲染和请求体，及其测试 |
| `acaf053` | `internal/card`：Notifier、卡片和文本、分页、投递引擎、守护测试和快照 |
| `dd020e7` | `Notifier.Text`：欢迎语和运行状态通知 |
| `94ea75a` | 测试结果行和已决定的确认卡片的测试 |
| 本记录所在的提交 | 验证记录 |

仓库没有远端，没有推送；按要求没有合并。
