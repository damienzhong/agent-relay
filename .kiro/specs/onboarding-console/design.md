# AgentRelay 新引导和控制台设计

本文件写要改的地方、改法和数据模型。需求和理由见 `requirements.md`，界面以 `prototypes/` 为准。代码位置都按 main `cbfff0e` 核对过；标「待实测」的按 `requirements.md` 的 P44–P55 实测后再定。

## 总体

- 引导和控制台还是同一个本机 HTTP 服务（`internal/setup/server.go`），访问限制、票据、cookie、CSRF 都不变。`View.Mode` 从 `wizard | configured` 改为 `wizard | console`：有至少一条生效线路、且没有在新加聊天工具或 AI 助手（`Flow.Channel == "" && !Flow.Adding && !Flow.ExecutorOnly`，和现在判断 `configured` 的条件相同）时是 `console`。
- 页面还是 `go:embed` 的静态文件（`internal/setup/web/`）。引导页重写 `app.js`、`parts.js` 的渲染部分；控制台新写 `console.js`、`console.css`，`cfg.js`（「已配置」视图）删除，它的功能搬进控制台各栏。
- 后台新增的能力（权限、在电脑上处理确认、自动选模型、上下文交接、额度、健康状态、体检）都在后台进程里实现，控制台只通过 `/api/*` 读写，不直接碰执行器。

## 一、引导：从 5 个阶段改成 3 屏

### 阶段和步骤

`internal/setup/catalog.go` 的 `stageOrder` 现在是 `welcome, chat, ai, ws, test`。改为：

| 新阶段 | ID | 内容 | 由原来的哪些步骤合成 |
| --- | --- | --- | --- |
| ① 确认环境 | `env` | 一个步骤 `env/confirm`，widget `env`：聊天工具、AI 助手、文件夹三行 + 系统检查 | `welcome` 的 3 步（欢迎、放到应用程序、后台运行）；`chat` 的「选聊天工具」；`ai` 的「选 AI 助手」「选模型」；`ws` 的「选文件夹」「AI 能做什么」 |
| ② 连上聊天工具 | `chat` | 渠道自己的步骤（Lark 见下文），下方固定一块 AI 助手面板（widget `ai-panel`） | `chat` 的其余步骤；`ai` 的「安装」「登录」；`ws` 的「试跑一次」改成后台自动跑 |
| ③ 发消息试试 | `try` | 一个步骤 `try/first`，widget `try` | `chat` 的「发验证码」；`test` 的「试一下」「完成」 |

- `Step`、`StepView`、`StageView` 的结构不变，只新增 widget 和 `Data` 里的字段。页面上的进度条显示 3 个阶段；阶段内部的步骤列表（左栏）不再显示，第 ② 屏的子步骤（手动创建的 4 件事、已有应用的检查项）在页面正文里展开。
- 「下一步」的可点条件沿用 `StepView.CanNext`；`Resume`（最早没通过的一步）的推导不变（原 R1.2）。

### 系统检查变成提示条

`welcome` 里「放到应用程序」「后台运行」的检查函数保留（`internal/setup/steps_welcome.go`），结果不再作为步骤，而是放进 `View.Banner`（新字段，`[]Banner{Code, Text, Action}`）。App Translocation 时 `env/confirm` 的 `Block` 置为「先把 AgentRelay 放进『应用程序』」，「下一步」不可点（原 R1.1 的硬要求）。

### 本机检测（R1.2–R1.4、R1.7）

`env/confirm` 的 `Data` 是一个 `EnvView`：

```go
type EnvView struct {
	Scanning bool        // 还有检测没跑完
	Chat     EnvChoice   // 聊天工具：detected（lark / feishu / dingtalk / both / none）、selected、options
	AI       EnvChoice   // AI 助手：每个执行器的 Detection 和登录状态、selected
	Folder   FolderPick  // 推荐列表、selected、FolderInfo（原 workspace.go 的分析结果）、dirty 改动数
	System   []Banner    // 应用位置、后台运行
	OldBridgeApp string  // R1.7 读到的 App ID，空表示没有
}
```

- **聊天工具**（新文件 `internal/setup/detect_im.go`）：按 bundle 路径和 bundle ID 判断。Lark 已在本机确认是 `/Applications/LarkSuite.app`、`com.larksuite.larkApp`；飞书、钉钉的路径和 ID 待实测（P50）。也查 `~/Applications`。只读 `Info.plist`，不启动应用。
- **AI 助手**：直接用现有的 `Service.Detect` 和 `CheckLogin`（`internal/setup/detect.go`），结果写进 `s.detect` 缓存；页面上的「已登录 / 下一步登录 / 下一步安装」由 `readyState` 推出。
- **推荐文件夹**（新文件 `internal/setup/recent.go`，待实测 P51）：合并三处来源，按最近时间排序，去掉不存在、不可读、AgentRelay 数据目录里的路径，最多 5 个：
  1. `~/Library/Application Support/Kiro/User/globalStorage/storage.json` 的 `backupWorkspaces.folders[].folderUri` 和 `windowsState.lastActiveWindow.folder`、`openedWindows[].folder`；
  2. `~/Library/Application Support/Kiro/User/workspaceStorage/*/workspace.json` 的 `folder`，用目录修改时间排序；
  3. `~/.kiro/sessions/*/session.json` 的 `rootPaths`（`internal/idesessions` 已经在读，复用它的解析）。
  只解析 `file://` URI；格式不认识就跳过这一处来源，不报错。选中后照现有的 `Service.AnalyseFolder`（`workspace.go`）检查读写和类型；dirty 改动数用 `gitrepo.Repo.Output(ctx, "status", "--porcelain")` 的行数（沙箱外、按「AgentRelay 自己的 git 调用」的约束）。
- **旧桥接配置**（新文件 `internal/setup/oldbridge.go`）：打开 `~/.kiro/lark-bot.env`，逐行扫描，只取 `LARK_APP_ID=` 一行的值，其余行在扫描时直接丢弃，不保留、不记日志。文件不存在或没有这一行就当没有。
- **选择的保存**：`Flow` 新增 `Env struct{ Chat, Executor string; Folder string }`（`internal/setup/persist.go`），点「下一步」时：按 `Chat` 设 `Flow.Channel`；按 `Executor` 建或复用执行器草稿；按 `Folder` 调现有的添加工作区逻辑（原「用这个文件夹」）。这三步在一个动作里完成，任何一步失败都留在第 1 屏，说明原因。
- 检测在 `View` 里不阻塞：后台 goroutine 跑，`View.Busy` 让页面 1 秒后再取一次（现有机制）。

### AI 助手面板（R2.6）

第 ② 屏下方固定显示所选执行器的状态，数据来自现有的登录、安装逻辑（`login.go`、`install.go`）：

- 没登录：按钮「在浏览器里登录」调现有的 `login` 动作；Kiro 有 IDE 登录时，「用 Kiro IDE 的登录」作为次要按钮（原 R2.2）。
- 没装：自动开始一键安装（现有 `install.go`），装好接着登录。
- 可用后自动开始真实运行验证（现有 `RunVerifier`，原「试跑一次」），在后台跑，结果写 `executor_profile` 的 `*_run_check`。面板只显示一行说法，技术检查项放在详细信息里。
- 第 ② 屏的「下一步」只要求渠道步骤完成且执行器登录就绪；验证没跑完不拦着（R2.7），第 ③ 屏的第一个任务等它（R3.6）。

## 二、Lark：三条路径

`internal/im/lark/larksetup/flow.go` 的 `Steps` 现在按 `mode`（扫码 / 创建或选择应用）给出不同的步骤列表。改为三种 `mode`：

| mode | 第 ② 屏上的样子 | 步骤（`ChannelStep`） |
| --- | --- | --- |
| `scan`（默认） | 二维码 + 两步说明 + 「扫了没反应？改用手动创建」 | `lark/scan`、（需要时）`lark/publish` |
| `manual` | 4 件事，一次展开一件 | `lark/app`、`lark/cred`、`lark/event`（含权限）、`lark/publish` |
| `own`（R1.7 找到旧桥接配置时默认） | App ID、App Secret 两个框 + 「连上并检查」+ 检查清单 | `lark/own` |

- 顶部的二选一（新建 / 用已有的应用）是 `Step.Actions` 里的两个 `kind:"seg"` 动作，切换 `mode`；`scan` 和 `manual` 都属于「新建」。切换时取消进行中的扫码（现有 `cancelScanLocked`）。
- **扫码**：沿用 `register.go`。P44 查清「链接失效」的原因后，如果修不好，`Choice` 的默认 `mode` 改成 `manual`，页面文案不变（「新建一个机器人」），只是直接展开手动创建。
- **手动创建的自动打勾**：每件事的检查函数已有（`checkApp`、`checkCred`、`checkEvent`、`checkPublish`）。P47 证实能查到的项，后台每 5 秒查一次（`Waiting` 机制），查到就打勾；查不到的项保留现在的「只记录确认」，按钮文案改成「好了」。
- **已有应用 `lark/own`**：`Submit` 存凭据（和 `lark/cred` 相同的 `KeychainRef`，即密钥文件），然后依次跑：换 token（`checkCred`）→ 建长连接 → 机器人能力 → 权限 → 事件和回调 → 发布和可用范围。结果放进一个 `Result`，每项 `Status` 是 `Pass`、`Fail`（带 `Fix`）或新增的 `Later`（「发消息时确认」）。`Fix` 增加 `Copy []string`（要复制的权限名、事件名）和 `Recheck bool`（显示「再查一次」）。
  - 换 token 失败：`Fix` 写两种可能（Secret 不对 / 飞书的应用），不向飞书域名发请求（R2.5）。
  - 还连着别的程序（P48）：如果 Lark 在已有长连接时有可识别的返回，用它；否则当 `lark/own` 的 App ID 等于 `EnvView.OldBridgeApp` 时，在清单末尾加一项 `Warn`。
  - 只有 `Fail` 全部消失，这一步才 `Done`；`Later` 的项记进草稿（`setup_profile` 新列 `deferred_checks`，逗号分隔的检查 ID），第 ③ 屏用来写排查提示（R3.4）。
- 同一应用只给一个程序用的提醒写进 `lark/own` 的 `Why`（R2.5）。

## 三、绑定和验通合成一步（R3）

### 现在的做法

`bind.go` 等验证码（`onCode`），核对后产生 `candidate`，引导页点「是我」后 `Bound`；之后 `verify.go` 另发验通卡片（`StartVerify`、`onVerify`、`VerifyStatus`）。

### 改成

`larksetup` 新增 `firstcontact.go`，替代 Lark 的 `onCode` 和 `onVerify`（钉钉不变）：

1. 草稿线路处于第 ③ 屏时，Lark 渠道收到的私聊消息先交给 `onFirstMessage`。核对同一 App、同一租户、`chat_type=p2p`（和 `onCode` 现在的核对相同，去掉验证码比对）。通过后：
   - 把这条消息存成 `contact`：发送人 `open_id`、私聊 ID、消息 ID、文本前 40 字（只放内存，用于引导页显示）、收到时间、原始 `im.Event`（用于之后交给调度器）。同一发送人多条消息只留第一条；不同发送人各留一个，最多 5 个。
   - 用正式发送路径回一张卡片（`card` 包新增 `ContactCard`，Lark 模板 `testdata/lark/contact-ask.json`）：「连上了你的 Mac」+ 说明 + 按钮「是我，开始干活」，`value` 为 `{contact_id}`。卡片回复在这条消息下面。
2. 按钮回调 `onContactButton`：核对 App、租户、操作人 `open_id` 等于这个 `contact` 的发送人；不等时返回卡片现状。然后：
   - 扫码路径且 `scanner != ""` 且发送人等于扫码人（P45）：直接确认。
   - 其他 Lark 情况：标记 `contact.phoneConfirmed`，等引导页上的「是我」（`Candidate` 返回这个 contact，`Summary` 改成「收到一句话：『…』（14:32）。是你刚发的吗？」）。两边都确认才算。
3. 确认时：沿用 `Bound` 的后半段（写绑定行、草稿线路），卡片原地改成「✓ 是我 · 时间」（这一次更新就是原验通里的「卡片已更新」），并把四项验通结果（收到消息、卡片发出、卡片更新、按钮回调）写进现有的验通记录，`setup_profile.line_state` 从 `verifying` 进到 `active` 的条件不变（`internal/setup/profile.go`）。然后把存着的 `im.Event` 交给调度器的正式入口（`Scheduler.Handle`，经 `internal/app/channels.go` 现有的接线），作为第一个任务。
4. 「不是我」：作废这个 `contact`，这个 `open_id` 在本次草稿里加入拒绝名单。
5. 后台在确认前重启：`contact` 丢失，第 ③ 屏回到「等你发一句话」，页面写「刚才的消息没处理，请再发一次」。

`setup.ChannelProvider` 接口不改方法签名：`Candidate`、`Bound`、`Reject` 照旧由引导页调用；`StartVerify` 对 Lark 返回空 `Challenge`（页面不再显示验通码），`VerifyStatus` 读 `contact` 的四项结果。钉钉的实现完全不变。

第 ③ 屏的 widget `try`：显示打开私聊的二维码（P49：applink 能用时编码 applink，否则不显示二维码，只写「在 Lark 里搜 AgentRelay」）、「打开电脑上的 Lark」（本机检测到 Lark 时，`open` 同一个 applink 或 `open -b com.larksuite.larkApp`）、两句可照抄的话、四步进度（收到 → 点「是我」→ 干活中 → 做完了，进度来自 `contact` 和第一个任务的 round 状态）。

## 四、控制台

### 接口

`internal/setup/server.go` 的 `api` 增加：

| 方法和路径 | 返回 |
| --- | --- |
| `GET /api/console` | `ConsoleView`：总状态、4 个数、等你确认、正在做、最近 3 件、健康状态（每 5 秒刷新，R4.5） |
| `GET /api/console/tasks?before=<round_id>` | 最近 30 天的任务，每页 50 条 |
| `GET /api/console/perms` | 每个文件夹的权限和全局设置 |
| `GET /api/console/audit?filter=all\|denied\|asked\|settings&before=<id>` | 审计记录，每页 100 条 |
| `GET /api/console/audit.csv?filter=…` | 同上，CSV，最多 90 天 |
| `POST /api/action` | 现有入口，新增动作见下表 |

新增的 `ActionRequest.Action`（`internal/setup/actions.go`）：

| 动作 | 参数 | 做什么 |
| --- | --- | --- |
| `approve` | `approval_id`、`decision`（approved / declined） | R5，见下文 |
| `stop_task` | `task_id` | 调调度器的停止（原 R5.7 的路径，来源 `console`） |
| `perm` | `root_id`、`key`、`allowed` | R6，见下文 |
| `setting` | `key`、`value` | 全局设置（本轮放行、确认等多久、自动选模型、交接门槛、并发上限、每日时间等） |
| `test_notify` | — | 向通知私聊发测试卡片（R8.1） |
| `doctor` | — | 跑体检（R10.1），结果放进 `ConsoleView.Doctor` |
| `uninstall` | `confirm` 文本 | R10.2 |

原「已配置」视图的动作（`line`、`workspace`、`settings`、`flow`）保留，控制台的「连接」「通知」直接复用。

### 数据来源

`internal/setup` 新增 `console.go`，通过 `Config` 新增的接口拿数据，不直接依赖 `scheduler`：

```go
type ConsoleBackend interface {
	Overview(ctx context.Context) (Overview, error)          // 在做、排队、等你确认（含 ApprovalInfo）、今天做完、credits
	Tasks(ctx context.Context, before int64, n int) ([]TaskRow, error)
	Decide(ctx context.Context, approvalID int64, d task.Decision) (task.Decided, error) // R5
	Stop(ctx context.Context, taskID int64) error
	Notify(ctx context.Context, n ops.Notice) error          // 测试消息、权限变更通知
}
```

实现放在 `internal/app`（新文件 `console.go`），由 `assemble.go` 组装，读 `task.Store` 和调度器的内存状态。审计查询直接读 `audit_event` 表（`internal/task/audit.go` 新增只读查询）。

### 在电脑上处理确认（R5）

- `internal/task/approval.go`：`Source` 新增 `SourceConsole = "console"`；`Decide` 里允许 `SourceConsole` 做 `Approved` / `Declined`（现在只允许 `SourceButton`、`SourceReply`）。
- `internal/scheduler` 新增 `DecideConsole(ctx, approvalID, decision)`：调 `store.Decide`（`DedupKey` 用 `console:<approval_id>`），`Applied` 时调现有的 `s.decided`，它会更新确认卡片、任务卡片、唤醒 Codex 判定、插入 Kiro 续跑（和 `stop.go` 里 IM 决定后的处理相同）。没 `Applied` 时返回已有结果，页面显示「已经在 Lark 上同意了」之类。
- 卡片上的结果文案：确认卡片现在写「几点同意 / 不同意」，来源是 `console` 时写「在电脑上同意 · 14:36」。

## 五、权限（R6）

### 数据模型

迁移 `internal/store/migrations/0006_owner_permission.sql`：

```sql
CREATE TABLE owner_permission (
	root_id    INTEGER NOT NULL REFERENCES workspace_root(id),
	perm_key   TEXT    NOT NULL CHECK (perm_key IN ('push', 'delete_merged', 'dependency', 'discard')),
	allowed    INTEGER NOT NULL CHECK (allowed IN (0, 1)),
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (root_id, perm_key)
);
```

按 `workspace_root` 记，所以同一个文件夹在 Kiro 和 Codex 里各一套（R6.1）。没有行等于 `allowed=0`。文件夹移除（`removed_at`）后行保留，不再生效。

### 判定

`internal/scheduler/judge.go` 的 `judgeAction`：在 `Decide` 和 `OnBranch` 之后、`switch d.Level` 之前，新增一步：

```go
if d.Level == policy.Ask {
	if key, ok := permKey(d); ok && s.ownerAllows(db, rs, d, key) {
		// 直接做（已放开），R6.3
	}
}
```

- `permKey`：`RulePush` 且 `d.Proxy` → `push`；`RuleDependency` → `dependency`；`RuleDiscard` → `discard`；`RuleDelete` 且 `d.Branches` 非空 → `delete_merged`。其他规则没有 key，照旧先问。
- 动作所在的文件夹：`d.Folder`（推送已有）；其他规则用 `req.Action.Cwd` 所在的 `workspace_root`。注意现有的 `task.WorkspaceInfo.Folder(path)` 找不到时会回到主文件夹，权限不能用它：新增严格的 `FolderOf(path) (FolderInfo, bool)`，找不到文件夹就照旧先问。
- `delete_merged` 还要逐个确认分支已合并（R15.1）：`internal/gitrepo` 新增 `IsAncestor(ctx, branch, defaultBranch)`（`git merge-base --is-ancestor`，只读，沿用 `Repo.Command` 的加固环境）；`worktree remove <path>` 先用 `git worktree list --porcelain` 找到它的分支。任何一个判断不了都按没合并处理。
- **policy 要补的**：`Decision` 新增 `Branches []string`，在 `internal/policy/git.go` 产生 `RuleDelete` 的几处（`git branch -d/-D`、`git push --delete` 和 `:<branch>`、`git worktree remove`）填入字面的分支名或路径；不是字面值（变量、通配）时留空，于是照旧先问。`git tag -d` 不填。
- 放开后的处理：
  - 推送：要走 `runProxy`，它需要一个确认记录。`task.ApprovalInput` 新增 `Preapproved Source`，`RequestApproval` 在它非空时直接插入一条 `state='approved'`、`source='owner_rule'` 的记录并返回 `Requested{Preapproved: true}`，不写本轮放行，不发卡片。然后和 `r.Granted` 分支一样调 `runProxy`。
  - 其他：直接 `Accept`。
  - 审计：`auditJudged(db, rs, d, JudgedOwnerRule, sourceOwnerRule)`，新常量 `JudgedOwnerRule = "owner_allowed"`、`sourceOwnerRule = "owner_rule"`。
- 「不做」的判定在前面已经返回，任何开关都碰不到（R6.3）。

### 全局设置（R6.4）

- 本轮放行：`task.RequestApproval` 现在在有本轮放行时返回 `Granted`。新增 `ApprovalInput.NoRoundGrant bool`，设置关掉时调度器传 `true`，`Decide` 同意时也不写本轮放行。
- 确认等多久：`task.ApprovalTTL`（30 分钟常量）改为 `task.Store` 的字段，调度器启动和设置改变时更新；已发出的确认按发出时的 `expires_at`，不受后来改动影响。

### 改动通知和审计（R6.5）

`perm` 和 `setting` 动作在同一个事务里写 `owner_permission`（或设置）和一条审计：`event_type='setting_changed'`，`target` 为「<文件夹名> · <项>」，`decision` 为 `allowed` / `ask`（或设置的新值）。提交后调 `ConsoleBackend.Notify` 发到通知私聊（`ops` 现有的发送路径），文案「你在电脑上放开了 <文件夹> 的「<项>」」/「改回了先问你」。

## 六、自动选模型（R11）

- 新包 `internal/modelroute`：
  - `Classify(ctx, kiro Exec, text, prevTier string) (Route, error)`：在 `<数据目录>/route/<随机>` 里跑一轮 `kiro-cli chat --no-interactive --output-format stream-json`，专属 agent 不带任何工具（`Tools: []`），提示词只要求输出一行 JSON `{"tier","effort","reason"}`，超时 60 秒，结束后删目录；解析失败返回错误。它用 AgentRelay 的 `KIRO_HOME`，不进 IDE 会话列表。
  - 档位到模型的映射：从执行器的模型列表（`setup` 已缓存的 `--list-models` 结果）里，按名字含 `haiku` / `sonnet` / `opus` 找 Claude 三档；找不到时三档都用默认模型，只换 effort（P55）。映射在 `modelroute` 里写成一个函数，有单测。
  - 指定前缀：`/opus`、`/sonnet`、`/haiku` 在 `internal/router` 解析进 `router.Action` 新增的 `ModelHint` 字段（和 `/new` 一样只认消息开头），去掉前缀后再当任务内容。
- 调用点：调度器开始一轮之前（`internal/scheduler/run.go` 组 `executor.Request` 的地方，现在用 `info.Model`、`info.Effort`）。规则：`router.Action.ModelHint` 非空时用它；续跑（`approval_continue`）用上一轮；同一任务只升不降（比较档位）；开关关掉用执行器设置。
- 数据：迁移 `0007_run_route.sql` 给 `run` 加 `model TEXT`、`effort TEXT`、`route_reason TEXT`、`route_credits REAL NOT NULL DEFAULT 0`。卡片页脚（`internal/card` 的 `TaskCard.Model`、`Effort`，现有字段）改用这一轮的值，并加原因；控制台任务列表读 `run`。
- 判断用掉的 credits 从这一轮判断的 `stream-json` 读（和正式运行的 credits 读法相同），记进 `route_credits`，今天的 credits 合计把它算进去（R11.3）。

## 七、上下文交接（R12）

- 读数：`internal/executor/kiro/stream.go` 解析 `contextUsage.usagePercentage`（测试数据里已有，P54 确认含义），写进 `executor.Result.ContextPct`；调度器记进 `run.context_pct`（同一迁移 `0007` 加列）。
- 触发：调度器给 Kiro 任务开始 `follow_up` 轮时，取这个任务最近一次 `run.context_pct`，≥ 门槛且消息没有 `/keep`（router 解析进 `router.Action` 新增的 `Keep` 字段）时：
  1. 在原会话里跑一轮交接（`--resume-id` 原会话，prompt 为固定的交接说明要求，模型用这一轮选的模型），拿到 `finalText`；这一轮的判定和沙箱照常（它可能读文件）。
  2. 交接说明存 `<数据目录>/handoffs/<task_id>/<round_id>.md`（`0600`）。
  3. 本轮正式运行不带 `--resume-id`（新会话），prompt 为交接说明 + 本人的新消息；任务记录的会话 ID 换成新会话。
  4. 任务卡片 `Notes` 加一行「上下文到了 N%，已换到新会话接着做」。
- 交接失败（超时、出错）时不换会话，照常在原会话接着做，卡片写「没能换新会话，接着在原来的会话里做」。
- 只对 Kiro；Codex 不做。

## 八、额度、健康状态、体检

- **额度（R13.1，待实测 P53）**：新包 `internal/kirousage`，调 Kiro 的额度接口，只用 kiro-cli 自己的登录（`kiroauth` 已能读写 kiro-cli 的登录库，新增只读取令牌的函数，令牌只在内存里用，不记日志）。P53 证实只能用 IDE 令牌时，只在 `Settings.KiroIDELogin` 开着时调用，并在 `docs/EDR-allowlist.md` 的读取位置里加上。结果缓存 10 分钟。
- **模型服务（R13.2）**：对执行器的模型服务主机做 TCP + TLS 握手，不发 HTTP 请求和凭据。主机名单在 P55 实测时从 kiro-cli、codex 的实际连接里确认后写进代码常量。
- **电源（R13.3）**：运行 `/usr/bin/pmset -g batt`（AgentRelay 自己在沙箱外运行，只读）解析电量和是否接电源，缓存 1 分钟。
- **体检（R10.1）**：`cmd/agentrelay/doctor.go` 的检查（`checkBackground`、`checkDatabase`、`checkLoginItem`、`checkLocation`、`checkPermissions` 等）搬到新包 `internal/doctor`，CLI 和控制台共用；每项结果带 `FixAction`（对应控制台的动作 ID），CLI 照旧打印文字。

## 九、通知和其他设置

`setup.Settings`（存在 setup 状态文件里，`internal/setup/types.go`）新增：

```go
AutoModel     bool   `json:"auto_model"`      // R11，默认 true
Handoff       bool   `json:"handoff"`         // R12，默认 true
HandoffAt     int    `json:"handoff_at"`      // 40/50/60/70，默认 50
MaxParallel   int    `json:"max_parallel"`    // 0 = 不限
DailyAt       string `json:"daily_at"`        // "09:00"
RoundGrant    bool   `json:"round_grant"`     // R6.4，默认 true
ApprovalWait  int    `json:"approval_wait"`   // 分钟，默认 30
```

- 默认值在 `internal/setup/types.go` 现有的默认值逻辑里设，旧状态文件没有这些键时取默认值。
- 每日时间：`internal/ops/ops.go` 的 `dailyHour` 常量改为从设置读 `DailyAt`。
- 并发上限（R15.2）：调度器开始新一轮前数正在跑的 run，达到上限就让这一轮排队，等任意一轮结束再检查；同一任务内的排队不变。
- 权限存数据库（审计、外键），其余设置存状态文件：和现有 `Settings` 一致，两处都在应用数据目录里，AI 读写不了（原 R6.5）。

## 十、页面

- 引导页按 `prototypes/onboarding.html` 实现三屏；控制台按 `prototypes/console.html` 实现七栏。原型里的「原型操作」条、黄色「设计说明」框不进产品。
- 文案按 R15.3：不出现「线路」「接单」「验通」「回调」「钩子」「seatbelt」和规格编号。现有 `internal/setup/steps_*.go`、`larksetup/steps.go` 里 `Adv` 文本中的「P26」「R6.1」这类编号去掉。
- 控制台每 5 秒取 `GET /api/console`；其他栏打开时取一次，操作后重取。
- 截图（`docs/images/`）按 `docs/development.md` 的做法用 devchat 和无头 Chrome 重截。

## 验证

- 每一步：只跑受影响的包（`go test ./internal/<包>/...`），格式化改动的 Go 文件。
- 新增的判定（权限放开、已合并分支、本轮放行关掉）都要有 `scheduler` 层的测试，覆盖 Kiro 和 Codex 两个执行器，断言审计的 `decision` 和 `decision_source`。
- 「不做」不受开关影响：对 `deny.*` 的每条规则各写一个测试，所有开关全开时仍然拒绝。
- 引导三屏和控制台用 devchat（`serve --foreground --dev`）走一遍，按 `verification/walkthrough.md` 截图；真机项（扫码、手机上点「是我」、applink）由本人做，没做的写明没做。
- 交付前：`go test ./...` 在后台跑，日志末尾写 `END`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。
- 已知 `internal/scheduler` 的 `TestApprovedRoundMovesToANewCard` 在 main 上偶发失败（约 1/20，`approvalCreated` 和 `decided` 之间没有加锁），基线里记下，不算本次引入；本规格改 `judge.go` 时顺带修掉（任务 3.6）。
