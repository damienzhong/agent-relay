# 任务 13（v4）验证记录：附件收发，及任务 11 的跟进

2026-12-07，无人值守，分支 `v4/task13-attach`（从 `spec/write-mode-v3` 的 `c626b8f` 开出）。渠道和执行器都是夹具，git 仓库、普通文件夹和应用数据目录都在 `t.TempDir()`。真实程序只跑了两处：一次真实 `kiro-cli`（第二部分第 4 项，开关测试，只跑这一次）；`codex app-server` 只做了 `experimentalFeature/list` 和 `config/read` 探针（空的 `CODEX_HOME` 在 `/tmp`，不调模型，不碰 `~/.codex`）。没有访问 Lark、钉钉。

## 结论

- 新建 `internal/attachments`：收件（先下载到暂存目录，轮次启动前移进 `inbox/<编号>/`）、发回（逐项核对后上传）、记录和审计；`internal/im` 新增 `Files` 接口给任务 16、17 实现平台的下载和上传；调度器在入站消息、轮次启动、轮次结束三处接上。
- Codex 关掉了 `view_image` 工具（键名 `features.view_image`，`config/read` 实测），本人的图片作为 `localImage` 交给 `turn/start`。
- 任务 11 的 6 项跟进全部做完：审计脱敏、路由补充、Codex 不同意时 `turn/steer`、Kiro 续接失败换新会话、每天的副本清理、当前工作区被移除后的说明。
- 全部守护测试都有对应的测试函数（见下表），全仓测试、race、arm64 构建的结果见「命令和结果」。

## 第一部分：任务 13 附件收发

### 改了什么

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `internal/im` | `files.go`（新） | `Files{Download, SendFile}`、`FileRequest`（私聊、消息 ID、附件引用）、`FileMessage`（私聊、回复到哪条消息、种类、文件名、内容字节）、`ErrNoFilePermission`、`ErrFileUnavailable`、`AttachmentImage`/`AttachmentFile` |
| `internal/attachments` | `attachments.go`（新） | 平台上限常量、`LimitsFor`、拒绝原因码和 `ReasonText`、`SafeName`、`CredentialName`、`Config`/`Service` |
| | `receive.go`（新） | `Stage`（路由前下载到 `incoming/<随机名>/`）、`Discard`、`Receive`（移进收件目录、记录、审计，可重复调用）、`CleanupStaging` |
| | `send.go`（新） | `Extract`（取出单独成行的 `【图片】`/`【文件】`）、`Send`、`check`（design 列的全部核对）、`readChecked`（逐级 `O_NOFOLLOW` 打开，与 lstat 比对后读取） |
| `internal/task` | `attachment.go`（新） | `RecordAttachments`（多条 `attachment` 和审计在一个事务）、`Attachments`（按轮次和方向读）、`CardPlatformID`，以及第二部分第 5 项的 `CopyCandidates`、`CopyCandidateOf`、`MarkCopyCleaned` |
| | `audit.go` | 事件类型 `file_received`、`file_sent` |
| `internal/executor` | `executor.go` | `Request.Images`：本轮本人发来的图片（收件目录里的绝对路径） |
| `internal/executor/codexapp` | `config.go`、`run.go` | `Features` 加 `view_image`；`turn/start` 的 `input` 在文字之后加 `{"type":"localImage","path":…}`；图片不在本任务收件目录里时不启动（返回 error） |
| | `testdata/*.jsonl` | 6 份夹具的 `config/read` 结果在 `features` 里补上 `"view_image":false`（与实测的 `config/read` 一致，见下） |
| `internal/scheduler` | `scheduler.go` | `Attachments` 接口改为 `Stage`/`Discard`/`Receive`/`Send`/`CleanupStaging`（替换任务 11 的占位 `AttachmentJob`） |
| | `handle.go` | 消息带附件时先 `Stage`，`Submit` 没建出轮次（重投、暂停、拒绝、出错）就 `Discard`；有拒收的附件回复 `ReplyFilesNotReceived` |
| | `run.go` | `prompt` 在轮次启动前调 `Receive`，逐行加「主人发来了文件：<绝对路径>（只读）」，没收到的加「主人发来的文件没有收到：<名字>（<原因>）」，图片放进 `Request.Images` |
| | `cards.go`、`notify.go` | 轮次做完了且有回复时调 `Send`：卡片的 `Reply` 去掉那些行，`TaskCard.NotSent` 列出没发的文件；`Reply.Files` |

### 收：怎么走

1. 适配器把附件引用放进 `im.Event.Attachments`（种类、平台给的文件名、`ResourceKey`、平台报的大小）。
2. `Handle` 在路由之前调 `Stage`：这条消息可能开新任务，编号还没有。每个附件：平台报的大小超过上限就不下载；否则用 `Files.Download` 下载到 `incoming/<32 位十六进制>/<序号>`（0700，`O_EXCL`），边写边算 SHA-256，读到上限加一字节就停并拒收；`ErrNoFilePermission` 记 `no_permission`，`ErrFileUnavailable` 或渠道没有 `Files` 记 `unavailable`，其他错误记 `failed`。单个下载 2 分钟期限。结果（清单 JSON：消息 ID、暂存目录名、每个附件的种类、名字、资源键、大小、SHA-256、暂存文件名或拒收原因）作为 `MessageInput.Attachments` 和轮次在同一个事务里写进 `round.attachments`。
3. `Submit` 没有建出轮次时 `Discard` 删掉暂存目录；建出了轮次而有拒收的，回复 `ReplyFilesNotReceived`（列出名字和原因，Lark 缺 `im:resource` 的原因文字指回引导页）。
4. 轮次第一次运行启动前（副本和 `inbox/<编号>/` 已建好），`prompt` 调 `Receive`：把暂存文件 `rename` 成 `inbox/<编号>/<轮次>-<序号>-<安全文件名>`，全部 `attachment` 行（`saved` 或 `refused`）和每个文件的 `file_received` 审计在一个事务里写入，再删暂存目录。这一轮已有记录（重放、续接失败换新会话）时直接返回原来的记录，不再移动。
5. 只有附件、没有文字时 prompt 为「主人发来了附件，请查看并说明内容」（任务 11 已有），后面同样逐行加文件路径。

收件目录在副本之外：AI 只读（`Policy`、Codex 权限配置、Kiro 规则和沙箱四处已有，本任务补了调度器端到端测试），不进 `plain` 的待放回清单，也不进 `git` 的自动提交。暂存目录 `incoming/` 在应用数据目录里、不在任何任务的收件目录下，两个执行器的 AI 都读不到。

### 发：怎么走

轮次做完了（`done`）且最终回复不为空时，`roundEnded` 在发卡片之前调 `Send`（这时这个任务没有执行器进程在跑，下一轮也还没开始）：

1. `Extract` 取出单独成行（允许首尾空白）的 `【图片】<路径>`、`【文件】<路径>`，其余正文给卡片；句中出现的标记、标记后面没有路径的行都保留在正文里。
2. 每个文件依次核对，第一项不过就停：
   - 绝对路径；`filepath.Clean` 之后落在本任务副本（`task.copy_path`）或 `inbox/<编号>/` 之下（按字符串前缀，大小写不同也算副本外）；
   - 从根目录本身起每一级 `os.Lstat`：任何一级是符号链接拒绝（`symlink`），中间一级不是目录或最后一级不是普通文件拒绝（`not_regular`），不存在拒绝（`missing`）；
   - 大小不超过平台上限（图片、文件分开）；
   - 文件名不在凭据名单里（`credential_name`）；
   - 从根目录起逐级 `openat(O_NOFOLLOW|O_DIRECTORY)`，最后一级 `openat(O_RDONLY|O_NOFOLLOW|O_NONBLOCK)`，`fstat` 必须是普通文件并且与 lstat 的是同一个文件（`os.SameFile`），否则 `changed`（中间一级被换成符号链接时为 `symlink`）；从这个描述符读出内容（最多上限加一字节）；
   - 内容前 8000 字节没有 NUL 且是合法 UTF-8 的算文本，用注入的凭据筛查函数扫全文，命中拒绝（`credential_content`）；没有配置筛查函数时文本文件一律不发（`no_screen`），二进制文件只按文件名判断。
3. 通过的用 `Files.SendFile` 上传读出的那份字节（适配器不再按路径打开文件），`ReplyTo` 是任务卡片的平台消息 ID（`card.platform_id`，还没投递时为空，作为新消息发出）。上传失败记 `upload_failed`。
4. 每个文件一条 `attachment` 记录（`sent` 或 `refused`，原因码，`rel_path` 为 `copy/<路径>` 或 `inbox/<路径>`，`resource_id` 为发出的消息 ID）和一条 `file_sent` 审计，同一个事务。
5. 卡片意图 `TaskCard.NotSent` 列出没发的文件（名字取路径最后一段，原因码，`attachments.ReasonText` 给出文字），渲染为「没有发送：<文件名>：<原因>」；`TaskCard.Reply` 已经没有那些行。

### 规格没写、本任务自己定的细节

1. **下载时机和临时目录。** 下载在收到消息时、路由之前进行，所以所有带附件的消息都先进暂存目录（不只新任务：路由在 `Submit` 的事务里才决定接着哪个任务或开新任务）；移进 `inbox/<编号>/` 发生在这一轮第一次运行启动前。新任务的首轮紧接着任务创建启动，所以就是「任务建好后移进去」；排在别的轮次后面的消息，文件留在暂存目录里，轮到它时再移。这样排队几个小时的轮次也不会因为下载码过期拿不到文件，暂存的指针和轮次在同一个事务里，不会出现「轮次已存在、文件还没就位」的窗口。重启后暂存目录还在，照样移。暂存目录 7 天后由每日任务删除（崩溃在 `Stage` 和 `Submit` 之间留下的、轮次一直没开始的）。
2. **上限两个方向都用。** Lark 图片 10MB、文件 30MB，钉钉图片和文件都 20MB（`1<<20` 为 1MB），都标注待实测；其他渠道取两者较小的。收的时候平台报了大小就先判，不下载；没报的边下载边判。
3. **安全文件名。** 保留任何文字的字母和数字以及 `.`、`-`、`_`，其余（分隔符、空白、控制和格式字符，包括零宽和方向控制字符）换成 `_`；全是点或空的用 `image`/`file`；超过 160 字节时保留扩展名截断。存的名字带 `<轮次>-<序号>-` 前缀，所以不会是 `..` 或隐藏文件。
4. **凭据名单**（不分大小写）：`.env`、`.env.*`、`*.pem`、`*.key`、`*.p12`、`*.pfx`、`*.jks`、`*.keystore`、`*.p8`、`id_*`、`.netrc`、`_netrc`、`.git-credentials`、`.npmrc`、`.pypirc`、`.pgpass`、`credentials`、`credentials.*`。design 写了「等」，多出的都是同类。`id_*` 按 design 原样，`id_card.png` 也会被拒。
5. **一次最多发 20 个**（`MaxSendPerRound`），其余列为 `too_many`，避免回复里列了很多路径时刷屏和撞平台限频。
6. **只有做完了的轮次发文件**；没做完、需要回到电脑前的轮次卡片只写原因，不处理这些行。
7. **没收到的附件**除了回复本人，也写进 prompt（「主人发来的文件没有收到：<名字>（<原因>）」），只有附件、全部没收到时 AI 也知道发生了什么。
8. **发出的文件消息不登记为卡片**（`card` 表），长按它回复不定位任务。
9. **AI 怎么知道 `【图片】`/`【文件】` 的写法**规格没写，这次没有往 prompt 或 steering 里加说明（见「没完成的事项」）。

### Codex 的 `view_image` 和 `localImage`

- **键名实测。** 用 `codex-cli 0.174.0`（`/opt/homebrew/bin/codex` → Caskroom 0.174.0）以空的 `CODEX_HOME=/tmp/ar-t13/codexhome` 启动 `app-server --listen stdio://`，只调 `initialize`、`experimentalFeature/list`、`config/read`，不调模型。`experimentalFeature/list` 里有 `view_image`（`enabled: true`，`defaultEnabled: true`）；加 `--config features.view_image=false` 后，列表里变为 `enabled: false`，`config/read` 的 `config.features.view_image` 为 `false`。0.174.0 的 `ToolsV2`（`generate-ts`）只有 `web_search`，旧的 `tools.view_image` 已不存在。所以关闭方式就是 `Features` 加 `view_image`：覆盖项多一条 `features.view_image=false`，`config/read` 核对它为 `false`，不一致时不启动（`config_mismatch`，暂停线路）。关得掉，没有写进已知边界。
- **`localImage` 的形状**取自 `generate-ts` 的 `v2/UserInput.ts`：`{ "type": "localImage", detail?: ImageDetail, path: string }`。`turn/start` 的 `input` 为文字一项加每张图片一项；图片路径必须是干净的绝对路径并在本任务收件目录下，否则 `Run` 返回 error、不启动 app-server（app-server 在沙箱外自己读这个文件）。
- **夹具。** 6 份录制夹具里 `config/read` 的 `features` 补上 `"view_image":false`（只在原有 7 个开关后面加这一项，`perl` 精确替换，两边计数一致）。这是按上面的实测改的，不是重录；`TestFixturesAreSanitized` 照常通过。
- 没有用真实模型跑一次带 `localImage` 的回合（会写进本人的 `~/.codex` 历史并消耗额度），图片在 `view_image` 关闭时能否被模型看到，留到任务 16、17、20 的真机联调。

## 第二部分：任务 11 的跟进

| 项 | 改了什么 | 文件 |
| --- | --- | --- |
| 1 审计脱敏 | `proxy_executed` 的目标改为 `<种类> <远端名> ar/<编号>`；`action_judged` 的目标和 `approval_requested` 的目标（规则标题加目标）里，第一个词不在已知清单里的写成「其他程序」，后面的部分（`: <路径类别>`、`--yolo` 这类 Policy 自己的词）保留；确认卡片上的摘要（`ApprovalCard.Summary`、Kiro 继续时的「<动作>」）仍显示程序名。已知清单是 `scheduler/audit.go` 的 `knownWords`：Policy 有规则的程序、常见开发和系统工具、Policy 的路径类别和固定词，以及 `python*`；Policy 本身不变。`TestAuditHasNoMarker` 去掉了分支名的例外，加入直接运行的脚本、带绕过参数的脚本、收发的附件 | `task/proxy.go`、`task/approval.go`（`ApprovalInput.AuditTarget`）、`scheduler/audit.go`（新）、`scheduler/judge.go`、`pushproxy/pushproxy_test.go`（期望值改为 `ar/<n>`） |
| 2 路由补充 | 任务 11 已实现表里新增的几行；这次补上：`/` 指令在没有参数时去掉结尾的句号、感叹号（`/Status。`），`/ws`、`/use` 的参数同样去掉（`/ws 2。`），`/new 内容` 的内容不动；指令词（含「帮助」）先去掉首尾空白和结尾的句号、感叹号再解析 `#n`（`同意 #12。`）；单独的 `#n` 后面只有标点时也回复用法。每一条都有用例 | `router/router.go`、`router/router_test.go`、`scheduler/routing_test.go` |
| 3 Codex 不同意和超时 | 调度器已在不同意和超时时回 `decline` 并带 `kiro.DeclinedPrompt(<动作>)`，codexapp 在回复前用 `turn/steer` 送进当前回合。补了契约测试（逐字核对 steer 的文字、`threadId`、`expectedTurnId`，steer 应答前不回 `decline`）和超时一侧的调度器断言 | `codexapp/contract_approval_test.go`、`scheduler/flow2_test.go` |
| 4 Kiro 续接失败 | 实测错误的样子（下节），`--resume-id` 有值、`runError.stage` 为 `init`，并且消息里有这个会话 ID 或 stderr 有 `load_session failed` 时记 `resume_failed`（`kiro.ErrResumeFailed`，与 Codex 的码相同）。调度器的 `resumeFailed` 同时认两者，运行记 `failed/resume_failed`，同一轮换新会话（`RetryFresh`），卡片注记 `resume_lost`（「原会话无法恢复，已在同一份副本上重新开始」） | `kiro/errors.go`、`kiro/run.go`、`kiro/stream.go`、`kiro/testdata/stream-resume-missing.jsonl`、`kiro/testdata/stderr-resume-missing.txt`、`kiro/real_resume_test.go`、`scheduler/run.go` |
| 5 每天的副本清理 | `Daily` 依次：审计 90 天、副本清理、放回备份（已有）、7 天前的暂存目录。副本清理取 `copy_state='ready'` 且最近活动早于 7 天的任务，逐个在这个任务的副本锁里重读状态，交给 `worktree.Cleanup` 或 `plaincopy.Cleanup`（连同 `inbox/<编号>/`，git 还有对象目录和 `.git/worktrees/<编号>`），删掉的记 `copy_state='cleaned'`，下一轮按已有逻辑重建；没删的放进 `KeptCopies()` 给 doctor | `task/attachment.go`（`CopyCandidates` 等）、`scheduler/cleanup.go`（新）、`scheduler/copies.go`、`scheduler/scheduler.go` |
| 6 当前工作区被移除 | `chat_state` 加 `workspace_moved`（直接改 `0001_init.sql`）。`RemoveWorkspace` 对当前工作区是它的私聊置 1；`Submit` 用条件更新消费它并在 `Intake.WorkspaceMoved` 返回（被拒的消息也算）；`/ws` 清掉它。调度器在这条消息的回复前另发 `ReplyWorkspaceMoved`（带现在的工作区，没有剩下的工作区时为空） | `store/migrations/0001_init.sql`、`task/chat.go`、`task/intake.go`、`scheduler/handle.go`、`scheduler/notify.go` |

### 第 4 项：真实 Kiro 续接失败长什么样

命令（后台运行，只跑这一次，在 `c718445` 之前的工作区状态上）：

```
env AGENTRELAY_KIRO_REAL_RESUME=1 AGENTRELAY_KIRO_REAL_OUT=/tmp/ar-t13/kiro-real \
  go test -count=1 -v -timeout 10m -run TestRealKiroResumeMissing ./internal/executor/kiro/
```

`TestRealKiroResumeMissing` 走完整的 `kiro.Executor.RunReport`：真实 `~/.local/bin/kiro-cli`（3.8.2）外面套一层 bash 包装，把 stdout、stderr 原样复制进测试目录；专属 `KIRO_HOME`、应用数据目录、`TMPDIR` 都在 `t.TempDir()`，钩子是编进带空格应用路径的真实 `agentrelay guard`；普通文件夹副本 `copies/3/files`；模型 `claude-haiku-5.5`；`--resume-id` 为随机生成、不存在的 `sess_<uuid>`；prompt 要求只回 OK、不用工具。结果（8 秒，0 credits，0 次判定，guard 日志为空）：

```
stdout:
{"type":"runStarted","data":{"payloadSchema":"acp","acpProtocolVersion":1,"engine":"v3"}}
{"type":"runError","data":{"sessionId":null,"stage":"init","message":"Session 'sess_0e04e758-…' not found"}}
stderr:
error: ACP load_session failed
exit 1
```

没有 `sandboxStatus`，没有运行任何工具。当时的映射给出 `kiro_error`（测试按预期失败，这次运行就是为了看错误的样子）；输出存为夹具 `stream-resume-missing.jsonl`（会话 ID 换成 `sess_00000000-0000-4000-8000-000000000009`）和 `stderr-resume-missing.txt`，映射按它实现，由 `TestRunResumeFailed` 用假 kiro-cli 回放验证。开关测试的断言已改成 `resume_failed`，按「只跑一次」没有再跑。

### 第 5 项：清理和接着做的互斥

design 要求清理时把候选任务标为「清理中」、接着做等清理结束。实现用的是进程内按任务的副本锁：清理在锁里重读候选状态（有进行中或排队的轮次就不删），运行在 `prepare` 里先取同一把锁并重读 `copy_state`，所以清理开始后才接单的轮次会等它结束、看到 `cleaned` 后重建。只有一个后台实例（launchd 保证），不需要数据库状态。已知窗口：删除进行到一半时进程崩溃，`copy_state` 仍是 `ready`，下一轮直接使用残缺的副本（git 的 `Restore` 只在目录不在时重建）。

`KeptCopies()` 只在内存里，是最近一次清理的结果；`Run` 启动时就做一次 `Daily`，所以后台起来后就有。

## 守护测试对应的测试函数

| 守护测试 | 测试函数 |
| --- | --- |
| AI 写收件目录被拒（调度器端到端） | `scheduler.TestAttachmentsReachTheAIReadOnly`（运行中判定写收件目录的文件和 `rm` 它都被拒，读放行） |
| `git` 任务的自动提交里没有附件 | `scheduler.TestAttachmentsReachTheAIReadOnly`（任务分支的树只有 AI 写的 `summary.md`，卡片文件清单同样） |
| `plain` 任务的待放回清单里没有附件 | `scheduler.TestAttachmentsNotPutBack`（`plaincopy.Diff` 和卡片都只有 AI 的改动） |
| 指向合成凭据文件的符号链接、中间一级是符号链接、FIFO、副本外路径、超过上限、名为 `.env`、内容含合成私钥的文本都被拒并在卡片意图里列出，副本里的普通文件发出 | `scheduler.TestSendFilesTheReplyNames`（`TaskCard.NotSent` 逐项比对 7 个，副本的普通文件和收件目录的图片作为任务卡片下面的回复发出，发出的字节里没有被拒文件的内容）；`attachments.TestSendChecks`（另有别的任务的收件目录、`..`、相对路径、不存在、目录）、`TestReadCheckedRefusesSwaps`（lstat 之后目录被换成符号链接、文件被换成另一个）、`TestSendFallbacks`（没有筛查函数、渠道不能发、上传失败、超过 20 个） |
| 审计全表不含附件文件名和消息里的随机标记（含分支简述和脚本名） | `scheduler.TestAuditHasNoMarker`（收发的附件名、脚本 `./<标记>.sh` 直接运行和带绕过参数、分支简述；`proxy_executed` 的目标必须是 `push origin ar/<n>`；不区分大小写检查）、`TestAuditTarget`；`attachments.TestStageAndReceive`、`TestSendChecks`（审计没有名字的任何部分） |
| 路由补充各条有用例 | `router.TestParseTable`（`/STATUS`、`/Status。`、`/new!`、`/new 内容。`、`/ws 2。`、`/USE 3！`、`帮助。`、确认卡片上的「 同意！ 」、任务卡片上的「不同意。」、`同意 #12。`、`#12 都保留我的`、`#12 都恢复！`、`＃12都保留现在的`、`都用 AI 的 #12`、冲突卡片上的其他内容、`#12。`、`＃12`、续页上的「放回」）；`scheduler.TestQuotedCardRouting`（任务卡片上的「 同意！ 」决定待确认请求，任务卡片和确认卡片上的其他内容接着这个任务排队）、`TestConflictChoiceByNumber`（钉钉 `#n 都保留我的。` 选放回冲突，`＃n 都保留现在的` 选撤回冲突）、`TestLoneCommandWordsNeitherCreateNorContinue`（已有） |
| Codex 不同意时 `turn/steer` 被调用（契约测试） | `codexapp.TestOwnerDeclineSteersBeforeDecline`；调度器一侧 `scheduler.TestFourCombinations/*-codex` 的 `flowDecline`、`flowTimeout`（不同意和超时的判定都是 `decline` 加 `kiro.DeclinedPrompt`） |
| 每天清理只删满足条件的副本并删除收件目录 | `scheduler.TestDailyCleanupRemovesOnlyIdleCleanCopies`（干净的 git 副本和普通文件夹副本连同收件目录、对象目录、worktree 记录被删，分支都在；有未提交改动、有未放回改动、有进行中轮次的保留并在 `KeptCopies` 里写明原因；6 天的不动；删掉的副本在下一轮重建，普通文件夹卡片注记 `copy_rebuilt`） |
| Kiro 续接失败映射成 `resume_failed`，重放换新会话并注明 | `kiro.TestRunResumeFailed`（录制的输出；没有会话或另一种 init 错误仍是 `kiro_error`）、`kiro.TestRealKiroResumeMissing`（开关测试，跑过一次）、`scheduler.TestKiroReplayResumeFailureStartsFresh`（重启后重放用 `--resume-id`，失败后同一轮、同一副本、同一 prompt 换新会话，卡片注记 `resume_lost`） |
| 当前工作区被移除后的说明 | `task.TestWorkspaceMovedOnce`（只说一次，重投不说，被拒的消息也说，`/ws` 清掉）、`scheduler.TestWorkspaceMovedNotice` |
| 收件：临时目录、命名、上限、拒收回复 | `attachments.TestStageAndReceive`（新任务的附件在任务建好之前下载、移进收件目录、重复调用不重复记录）、`TestReceiveAfterMoveWithoutRecord`、`TestDiscardAndCleanupStaging`、`TestSafeName`、`TestCredentialName`、`TestLimitsFor`、`TestExtract`；`scheduler.TestAttachmentsReachTheAIReadOnly`（下载时任务数为 0）、`TestAttachmentRefusalsAndPause`（平台报超限的不下载、缺权限、只有附件的 prompt、暂停接单时暂存被删） |
| `view_image` 关闭、`localImage` | `codexapp.TestProcessCwdEnvAndArgs`（覆盖项有 `features.view_image=false`）、`TestLocalImageInput`；夹具回放的全部契约测试（`config/read` 核对包含它） |

## 关键反证

在工作区外的临时副本（`git archive HEAD` 解到 `/tmp/ar-t13/anti`，用完删除）里，把 `attachments/send.go` 的逐级 `os.Lstat` 改成 `os.Stat`，并去掉两处打开标志里的 `O_NOFOLLOW`，即「发回文件时跟随符号链接」：

- `scheduler.TestSendFilesTheReplyNames` 失败：`refused content went out in token-link`、`refused content went out in token`，合成凭据文件 `outside/token` 的内容经直接的符号链接和中间一级的符号链接目录两条路都被上传；`NotSent` 少了两条 `symlink`，`attachment` 记录多了两条 `sent`。
- `attachments.TestSendChecks` 失败（`the three token paths: [outside outside]`，发出 4 个），`TestReadCheckedRefusesSwaps` 失败（目录换成符号链接后读到了链接目标里的同名文件）。

工作区里的代码没有这个改动。另外，只改 lstat 一处时这几个测试仍然通过：`O_NOFOLLOW` 逐级打开是第二道检查，会以 `symlink` 拒绝。

## 接口说明

### 平台的下载和上传（任务 16、17）

适配器实现 `im.Files`（`internal/im/files.go`），在同一个类型上和 `im.Adapter` 一起实现即可：

```go
type Files interface {
	Download(ctx context.Context, req FileRequest) (io.ReadCloser, error)
	SendFile(ctx context.Context, m FileMessage) (MessageRef, error)
}
type FileRequest struct {
	ChatID     string
	MessageID  string     // 附件所在的消息；Lark 按 message_id 加 file_key 取消息资源
	Attachment Attachment // Kind（image/file）、Name、ResourceKey、Size
}
type FileMessage struct {
	ChatID  string
	ReplyTo string // 任务卡片的平台消息 ID；空时作为新消息发出
	Kind    string // AttachmentImage 或 AttachmentFile
	Name    string // 已经是安全文件名
	Data    []byte // AgentRelay 核对过、读出来的那份内容
}
var ErrNoFilePermission, ErrFileUnavailable error
```

- **入站。** 把图片、文件（Lark 富文本里的每张图片也算一个）放进 `im.Event.Attachments`：`Kind` 为 `image` 或 `file`，`Name` 为平台给的文件名（图片可以为空），`ResourceKey` 为 Lark 的 `image_key`/`file_key` 或钉钉的下载码，平台报了大小就填 `Size`。不要在适配器里下载、判上限或改名字。
- **`Download`** 只负责把字节流交出来：Lark 缺 `im:resource` 返回 `im.ErrNoFilePermission`（卡片文字会指回引导页），平台不给（过期、这种消息拿不到、钉钉暂不支持）返回 `im.ErrFileUnavailable`，其他错误原样返回（只记类型，不进日志的文字）。调用方最多读上限加一字节，读完关闭；期限 2 分钟由调用方的 ctx 给出。
- **`SendFile`** 上传 `Data` 并发一条图片或文件消息；`ReplyTo` 不为空时回复在那条消息下面。返回的 `MessageRef.ID` 记进 `attachment.resource_id`。不重试（与 `Outbound` 一致），失败时卡片列为「没有发送：…：上传没有成功」。适配器不要按路径再打开文件。
- 上限、文件名、核对、记录和审计都在 `internal/attachments`，适配器不用管。按 P28、P32 的实测改上限时，只改 `attachments.go` 里的 4 个常量。

后台（任务 14）的接法：

```go
att, err := attachments.New(attachments.Config{
	Store:   taskStore,
	AppData: appData, // 真实路径；incoming/、inbox/ 在这里
	Files: func(ch im.ID) im.Files {
		a, ok := channels.Get(ch)
		if f, isFiles := a.(im.Files); ok && isFiles {
			return f
		}
		return nil // 这个渠道收发不了文件：收的回复说明，发的列为没有发送
	},
	Screen: func(text string) bool { /* 任务 12 的 internal/redact：会被隐藏的内容存在就返回 true */ },
	Logf:   logger.Printf,
})
scheduler.New(scheduler.Config{ /* … */ Attachments: att })
```

`Screen` 为空时文本文件一律不发（`no_screen`），二进制文件照常按文件名判断后发出。

### 给卡片渲染（任务 12）

- `TaskCard.Reply` 已经去掉了单独成行的 `【图片】`/`【文件】`（配置了 `Attachments` 时），不要再处理这些行。
- `TaskCard.NotSent []attachments.Refusal{Name, Kind, Reason}`：渲染为「没有发送：<Name>：<attachments.ReasonText(Reason)>」。发出的文件已经是任务卡片下面的回复，不需要在卡片上再列。
- 新的文本回复：`ReplyFilesNotReceived`（`Number`、`Files`：没收到的附件和原因）、`ReplyWorkspaceMoved`（`Workspace`：现在的工作区，渲染为「原来的工作区已移除，当前工作区改为 <名字>」；为空时没有剩下的工作区）。

### doctor 的查询接口（任务 14、20）

```go
kept := s.KeptCopies() // []scheduler.KeptCopy，最近一次每日清理保留下来的、7 天没有活动的副本
type KeptCopy struct {
	TaskID, Number int64
	Kind           string    // git 或 plain
	Path           string    // worktrees/<n> 或 copies/<n>
	LastActivity   time.Time
	Reason         string    // KeptBusy、KeptUndoWindow、KeptChanges（git 有未提交改动，plain 有未放回改动）、KeptError
	Err            string    // KeptError 时的错误
}
```

不满足条件的副本从不自动删除，doctor 按 `Reason` 说明，例如「#12 的副本里还有没放回的改动」。列表在内存里，后台启动时 `Run` 先做一次 `Daily`。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`（任务 13 没有勾选）。建议合并时按下面改：

1. **design「附件」收。** 写成「收到消息时、路由之前下载到应用数据目录的暂存目录 `incoming/<随机名>/`（这时任务可能还没有编号），暂存清单和轮次在同一个事务里记在 `round.attachments`；这一轮第一次运行启动前移进 `inbox/<编号>/`」。现在的「还没分配编号的新任务先存进临时目录，任务建好后移进去」只覆盖新任务，而路由在事务里才决定接着哪个任务，所以所有带附件的消息都先暂存；排队的轮次轮到它时才移。暂存目录 7 天后清理。
2. **design「附件」上限（tasks 任务 13 要求写回）。** Lark 图片 10MB、文件 30MB，钉钉图片和文件都 20MB，两个方向都用，均待实测（P28、P32）；收的时候平台报了大小就不下载。
3. **design「附件」收的拒收。** 补上：拒收的附件回复本人（名字和原因），并写进 prompt「主人发来的文件没有收到：<名字>（<原因>）」；`attachment` 行状态为 `refused`，审计 `file_received` 的决定为 `refused`、规则 ID 为原因码。
4. **design「附件」发。** 补上：一次回复最多发 20 个文件；只有「做完了」的轮次发；文本和二进制的分法（前 8000 字节有 NUL 或不是合法 UTF-8 的算二进制）；没有接上凭据筛查时文本文件不发；凭据名单的完整写法（见「自定的细节」4）；文件作为任务卡片平台消息下面的回复发出，卡片还没投递时作为新消息；发出的文件消息不登记为卡片；`attachment.rel_path` 发出的写成 `copy/<路径>` 或 `inbox/<路径>`。
5. **design「Codex 执行器」实现细节（任务 8）那句「键名在实现时核对」**改为：键名是 `features.view_image`（0.174.0 的 `experimentalFeature/list` 列出，默认开），`config/read` 在 `config.features.view_image` 核对；本人的图片作为 `{"type":"localImage","path":…}` 跟在文字后面，只接受本任务收件目录里的路径。带 `localImage` 的真实回合没有跑过。
6. **design「审计」已知程序清单。** 写明清单在调度器写审计的地方（Policy 有规则的程序、常见开发和系统工具、Policy 的路径类别和固定词），Policy 的目标描述不变；第一个词不在清单里的写「其他程序」，后面 Policy 自己的词（`: <路径类别>`、`--yolo`）保留。
7. **design「入站路由」。** 补上：去掉结尾句号、感叹号也用于 `/ws`、`/use` 的参数和单独的 `#n`，`/new 内容` 的内容不动。
8. **design「重启恢复」Kiro 续接失败。** 补上实测的样子：`runError.stage` 为 `init`、`message` 为 `Session '<id>' not found`，stderr 为 `error: ACP load_session failed`，退出码 1，没有 `sandboxStatus` 和 credits；`--resume-id` 有值并且消息含这个会话 ID 或 stderr 有 `load_session failed` 时记 `resume_failed`。换新会话对任何带会话的运行生效，不只重放（任务 11 已如此）。
9. **design「两种副本共用的规则」清理。** 「把候选任务标为清理中」实现为进程内按任务的副本锁（单实例），见第二部分第 5 项；写明删除中途崩溃的窗口。doctor 的列表来自最近一次清理（`KeptCopies`），不持久化。
10. **design「数据模型」`chat_state`。** 加「当前工作区被移除的标记」一列（`workspace_moved`）；design「当前任务和当前工作区」那句「下一条消息的回复里说明」补上：这条消息被拒（暂停接单等）时同样说明，`/ws` 清掉标记，说明是一条单独的文本回复。
11. **任务 11 记录「附件在哪里接入」**里的 `AttachmentJob`、`Receive` 返回路径列表已被本任务的 `Stage`/`Discard`/`Receive`/`Send`/`CleanupStaging` 取代；`TaskCard.Reply` 不再含 `【图片】`/`【文件】` 行（任务 12 不用再取）。
12. **tasks.md 任务 13 的验证**写的是 `go test -race ./internal/attachments/...`；这次另外跑了调度器、路由和执行器的 race（见「命令和结果」）。

## 没完成的事项和已知缺口

- 平台的下载和上传（`im.Files` 的实现）留给任务 16、17；P28、P32 没有实测，上限是文档值和暂定值。
- 没有在真实 Codex 回合里验证 `view_image` 关闭后 `localImage` 的图片能被模型看到。
- AI 怎么知道用 `【图片】`/`【文件】` 写法发回文件，规格没写，这次没有加到 prompt、steering 或 agent 配置里；需要主人定放在哪里（每轮 prompt 末尾一句，或专属 agent 的说明）。
- 凭据筛查函数要等任务 12 的 `internal/redact`；接上之前文本文件不发。
- 副本清理删除中途崩溃会留下残缺副本（见第二部分第 5 项）；`KeptCopies` 没有接进 `agentrelay doctor` 的输出（任务 14、20）。
- Codex `/use` 的分叉删除留给任务 18（按要求）。
- `internal/control` 的 `TestPeerChecks`、`TestPingTicketStatusStop` 在机器负载 6–8、全仓并行跑时各失败过一次（本任务没有改这个包），单独跑和在 `c626b8f` 的副本上跑都通过，见「命令和结果」。

## 命令和结果

最终一轮在 `40984c8` 上，后台脚本依次执行，日志在工作区外（结束后删除）；之后的记录提交只加了本文件。机器上同时有别的 agent 在跑测试，负载 6–8。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过，无输出 |
| `go test -count=1 ./...` | 全部通过（29 个包 ok），51 秒；`internal/scheduler` 27.5 秒 |
| `go test -race -count=1 ./internal/attachments/... ./internal/scheduler/... ./internal/router/... ./internal/executor/...` | 全部通过，174 秒；`scheduler` 52.3 秒，`codexapp` 172.6 秒，`kiro` 128.2 秒 |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |

之前两轮全仓测试（`4cabbfe`）各有失败，都与改动无关或已修：

- 第一轮 `internal/control` 的 `TestPeerChecks` 失败（受管进程的连接没被拒）；第二轮同一个包的 `TestPingTicketStatusStop` 失败（`Stop called 0 times`）。本任务没有改 `internal/control` 和 `internal/proc`；单独跑 `go test -count=1 -run TestPeerChecks ./internal/control/` 在当前代码和 `git archive c626b8f` 解出的副本上都通过。两处都是在高负载、全仓并行时出现，看起来是这个包原有的时序敏感，没有改。
- 第二轮 `scheduler.TestFourCombinations/lark-codex` 在 `flowApproveAndGrant` 里越界：测试在 `pendingApproval` 看到确认卡片的行之后马上读意图，而意图在登记卡片之后才发出。`40984c8` 改为等到这张确认卡片的意图（`approvalCardOf`），`TestProxyPushOnlyTaskBranch` 的同类写法一并改了；只改了测试。

真实运行：

| 运行 | 结果 |
| --- | --- |
| `env AGENTRELAY_KIRO_REAL_RESUME=1 AGENTRELAY_KIRO_REAL_OUT=<临时目录> go test -count=1 -v -timeout 10m -run TestRealKiroResumeMissing ./internal/executor/kiro/` | 一次，8 秒，见第二部分第 4 项（当时按预期失败：映射还没写） |
| `codex app-server generate-ts`；空 `CODEX_HOME` 的 `app-server` 上 `experimentalFeature/list`、`config/read`（有、无 `--config features.view_image=false` 各一次） | 见第一部分「Codex 的 `view_image` 和 `localImage`」 |

## 提交

| 提交 | 内容 |
| --- | --- |
| `c718445` | Kiro 续接失败映射成 `resume_failed`（夹具来自那次真实运行），开关测试，调度器认它并换新会话 |
| `130d688` | codexapp 关闭 `view_image`、`localImage` 输入、`Request.Images`；夹具补 `view_image`；不同意时 `turn/steer` 的契约测试和超时一侧的断言 |
| `2515431` | `internal/attachments`、`im.Files`、`attachment` 记录和 `file_received`/`file_sent` 审计、副本清理用的查询 |
| `9fc134b` | 审计脱敏：`proxy_executed` 只写 `ar/<编号>`，清单外的程序写「其他程序」；标记测试去掉例外 |
| `737623b` | `chat_state.workspace_moved` 和它的消费、清除 |
| `341ebcb` | 路由：结尾句号、感叹号的处理补全，每条路由补充的用例 |
| `4cabbfe` | 调度器接上附件收发、每天的副本清理和 `KeptCopies`、工作区被移除的说明，以及端到端守护测试 |
| `40984c8` | 调度器测试等到确认卡片的意图再读（负载下的偶发失败） |
| 本记录所在的提交 | 本文件 |

仓库没有远端，没有推送；按要求没有合并，没有切分支，没有动别的 worktree。

## 清理

- 临时目录 `/tmp/ar-t13`（测试日志、`generate-ts` 的类型文件、Codex 探针用的空 `CODEX_HOME` 和 cwd、反证用的源码副本、`c626b8f` 的源码副本、真实 Kiro 的输出）在结束前删除；真实 Kiro 的会话、专属 `KIRO_HOME` 和合成副本都在 `t.TempDir()`，由测试框架删除。
- 真实 Kiro 只跑了上面那一次；没有运行 `kiro-cli login`，没有读写用户的 `~/.kiro`、`~/.codex`（Codex 探针用的是临时 `CODEX_HOME`）。没有用 `pkill` 一类按模式结束进程，没有在共享 shell 里 export 变量（开关都用 `env` 前缀）。
