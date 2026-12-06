# 任务 8（v4）验证记录：Codex app-server 执行器

2026-12-07，无人值守。机器：Apple Silicon，macOS 15.7.9，Go 1.27.4，`codex-cli 0.174.0`（`/opt/homebrew/bin/codex` → `/opt/homebrew/Caskroom/codex/0.174.0/bin/codex`）。分支 `v4/task8-codex`，从 `spec/write-mode-v3` 的 `f7accff` 开出，开工和提交前后落后 main 0 个提交。只改了新包 `internal/executor/codexapp` 和 `internal/executor/codex` 里 `Resolve` 的转调。协议类型以 `codex app-server generate-ts --out <临时目录>` 为准（806 个文件，生成在 `$TMPDIR`，已删除）。

真实 Codex 一共跑了 12 个模型回合，全部 `effort: low`：Python 探针 6 个（录夹具用：基本流程、两次中断、子 agent、续接；另有 1 个让模型往可写范围外 `apply_patch`，模型直接拒绝，没有发请求），Go 执行器的真实运行 6 个（git、plain 各三遍，最后一遍见「真实运行」）。没有登录的录制（空的或合成的 `CODEX_HOME`）不调模型。所有线程都用 `thread/delete` 删了，`thread/list` 按合成目录（带全部 `sourceKinds`）核对为 0。没有改 `~/.codex/config.toml`，没有读 `auth.json`，没有给共享 shell 设 `HOME`、`CODEX_HOME`。

## 结论

- 执行器按 design「Codex 执行器」跑通：真实 Codex 在合成 git 仓库（worktree，分支 `ar/1/probe`）和合成普通文件夹上各完成一轮「改文件、跑测试、一次先问你（本人同意）、本轮另一个先问你直接做」，`git` 那轮的第二个先问你是代为推送，`turn/steer` 把结果送进回合后回 `decline`，模型在最终回复里如实写出了推送结果。
- 契约测试 45 个（另有 2 个夹具守护、2 个只在 `codexreal` 标签下跑的真实运行），用 11 份从真实 Codex 录制、脱敏的夹具驱动一个假 app-server。
- 实测得出、design 没写的几处：功能开关的键是 `features.<名字>`；`config/read` 没有 `project` 层也不能排除项目配置；缓存里过期的 MCP 名字会让 app-server 起不来；`GIT_CONFIG_GLOBAL` 文件在应用数据目录里，权限配置要单独放开读；`fileChange` 的 `item/started` 先于确认请求。见「对规格的影响」。

## 改了什么

| 提交 | 内容 |
| --- | --- |
| `24f7bc2` | 版本门禁移到 `codexapp`：`Resolve`（解析符号链接后读真实二进制的版本，`--version` 30 秒超时）、`VerifiedVersions`（只有 `0.174.0`）、`Verified`。`internal/executor/codex` 的 `Resolve`、`VerifiedVersions` 改为转调，`cmd/agentrelay` 和旧路径的行为不变。 |
| `2c029c7` | 执行器本体（`codexapp.go`、`run.go`、`process.go`、`rpc.go`、`config.go`、`approval.go`、`judge.go`、`events.go`、`steps.go`）。 |
| `3c35468` | 11 份夹具（`testdata/*.jsonl`）、脱敏和转换（`fixture_test.go`）、假 app-server（`fake_test.go`、`harness_test.go`）、契约测试（`contract_*_test.go`、`config_test.go`）。 |
| `9e25ba9` | 真实运行和夹具录制（`real_test.go`、`real_helpers_test.go`，构建标签 `codexreal`，默认 `go test` 不编译）。 |
| `02ff624` | `turn/completed` 与进程退出同时到达时按完成处理；`Executor` 的接口断言；用这份代码重跑真实运行，重录的 `real-*`、`config-*` 夹具。 |
| 本记录所在的提交 | `verification/task-8-v4.md`。 |

### 每一轮怎么跑（`Executor.Run`）

1. 校验请求：副本是干净的绝对路径并且是真实路径（`cmd.Dir` 会跟随符号链接，而 Codex 把进程工作目录当成可写目录）；`git` 任务从 `Executor.GitDir` 取仓库的 `.git`（数据库里的，不经 worktree 的 `.git` 文件）；权限配置里没有重复路径。不满足返回 `error`，没有做任何事。
2. `Resolve(Bin)`：解析不了或运行不了为 `NeedsOwner=dependency_missing`（`codex_missing`），版本不在列表为 `version_unverified`。
3. 在副本里启动 `codex app-server --listen stdio://`，环境是 `Request.CodexEnv(CODEX_HOME)`（`CODEX_HOME` 默认 `<Home>/.codex`），stdin、stdout、stderr 都是 `os.Pipe`，经 `proc.Start` 进独立进程组。`initialize`（`clientInfo.name=agentrelay`，`experimentalApi=false`，`requestAttestation=false`）、`initialized`、`config/read`（`includeLayers: true`，`cwd` 为副本）。
4. 核对 `config/read`（下一节）。有 MCP 服务器没关：把它们的名字加进缓存，关掉进程重启一次。启动失败（进程在回答 `initialize` 前退出）而缓存里有名字：清空缓存重试一次，因为配置里已删掉的名字会让 app-server 起不来。每轮最多 3 个进程。仍不一致：`NeedsOwner=config_check_failed`（`config_mismatch`，起不来为 `app_server_start`）。
5. `account/read`（`refreshToken: false`）：`account` 为空时 `NeedsOwner=login_expired`（`not_logged_in`）。
6. 项目配置：`config/read` 的 `project` 层全部带 `disabledReason` 时只记录；有不带的，或者没有 `project` 层，就调用 `Executor.CheckCodexDir`，返回错误或没有配置这个函数时不启动（`codex_dir_changed`，不暂停线路）。
7. `Callbacks.Started(pid, 启动时间)`：只对最后留下的那个进程调用一次；返回错误就关掉进程并原样返回。之后才处理确认请求、发进度和 `Output`。
8. `thread/start`（`cwd`、`approvalPolicy: untrusted`、`approvalsReviewer: user`、`ephemeral: false`、`serviceName: agentrelay`），`SessionID` 不为空时 `thread/resume`（`threadId`、`cwd`、`approvalPolicy`、`approvalsReviewer`、`excludeTurns: true`）。都不传 `sandbox`、`model`、`config`。核对响应的沙箱（下一节），新线程不一致时 `thread/delete` 删掉它再返回 `sandbox_mismatch`（暂停线路）；续接失败为 `resume_failed`。
9. `turn/start`：`threadId` 和一条文本输入（prompt）。不传 `sandboxPolicy`、`approvalPolicy`、`model`；`Executor.Effort` 不为空时才传 `effort`（产品留空，用用户自己配置的模型和 effort；真实运行验证设 `low`）。这个请求不随 ctx 中途放弃：回合一旦存在，取消时要它的 ID 去 `turn/interrupt`。
10. 等 `turn/completed`（主线程的，子 agent 线程的不算）、ctx 取消、协议错误或进程退出，然后按「取消和结束」收尾。

### `--config` 覆盖（用 `config/read` 实际核对过的键）

| 覆盖 | `config/read` 里核对的位置 | 说明 |
| --- | --- | --- |
| `default_permissions="agentrelay"` | `config.default_permissions` | |
| `permissions.agentrelay.filesystem={…}` | `config.permissions.agentrelay.filesystem` 与写入的表逐项相等（忽略值为 `null` 的 `glob_scan_max_depth`） | 内容见下表 |
| `permissions.agentrelay.network.enabled=true` | `…network.enabled` | |
| `features.hooks=false`、`features.plugins=false`、`features.apps=false`、`features.browser_use=false`、`features.computer_use=false`、`features.image_generation=false`、`features.memories=false` | `config.features.<名字>` 为 `false` | 七个都是 `experimentalFeature/list` 里的功能开关。顶层的 `hooks`、`plugins` 表是用户的钩子和插件定义，不是开关 |
| `allow_login_shell=false` | `config.allow_login_shell` | 默认是 `true` |
| `web_search="disabled"` | `config.web_search` | 默认 `null` |
| `mcp_servers.<名字>.enabled=false`，每个一条 | `config.mcp_servers` 里每个服务器的 `enabled` 都是 `false`（缺省算开着） | 名字只接受 `[A-Za-z0-9_-]`，带引号的写法会使配置加载失败（task-1-v4）；有别的名字时不启动 |

权限配置（`git` 任务；`plain` 没有最后四项）。实测最具体的一项生效，所以应用数据目录整个 `deny`，里面再按任务放开：

| 路径 | 权限 |
| --- | --- |
| `:minimal`、`/` | read |
| `~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.config/gh`、`~/.netrc`、`~/.git-credentials`、`~/.docker/config.json`、`~/.kube`、`~/Library/Keychains`、`~/.codex/auth.json`、`~/Library/Application Support/kiro-cli` | deny（与 `policy` 的凭据位置相同，`TestCredentialPathsMatchPolicy` 守住） |
| 应用数据目录 | deny |
| 副本 | write |
| `<副本>/.codex` | read（拒绝写；不存在时也建不出来） |
| `inbox/<编号>/` | read |
| `<数据目录>/gitconfig`（`GIT_CONFIG_GLOBAL`） | read |
| `<数据目录>/cache` | write |
| `$TMPDIR` 的真实路径（`Env.TmpDir`） | write |
| `objects/<编号>`、`<.git>/refs/heads/ar/<编号>`、`<.git>/logs/refs/heads/ar/<编号>`、`<.git>/worktrees/<编号>` | write |

用 Python 探针的 `command/exec`（不调模型，凭据项只放了 `~/.ssh` 和 `~/.codex/auth.json` 两个，其余各项与上表相同）实测过这张表：副本、cache、对象目录、`$TMPDIR`、`refs/heads/ar/1/` 可写；`mkdir <副本>/.codex`、写收件目录、读写数据目录其他部分（`secret.txt`、`worktrees/2`）、写副本外、写 `refs/heads/main2`、列 `~/.ssh`、读 `~/.codex/auth.json` 都是 `Operation not permitted`；读收件目录、读 `gitconfig`、`git config --get gc.auto`（得到 0）成功。另外两条：可写根目录本身删不掉（`rm -rf <根>` 被拒），所以 AI 没法把它换成符号链接；配置里的可写根带符号链接时，0.174.0 拒绝执行任何命令（`symlinked writable roots are not supported`）。

`thread/start`、`thread/resume` 响应的核对：`sandbox.type` 为 `workspaceWrite`；`sandbox.writableRoots` 与权限配置的 write 项去掉副本后完全相同（实测副本不列出，`plain` 只有 `$TMPDIR` 和 `cache`）；`sandbox.networkAccess` 为 true；`approvalPolicy` 为 `untrusted`；`approvalsReviewer` 为 `user`；`activePermissionProfile.id` 为 `agentrelay`；`cwd` 为副本。

### 确认请求

收到的每个确认请求组装成 `executor.ActionRequest`（`RequestID` 为 JSON-RPC id，`ItemID` 为 `itemId`，`Fingerprint` 为方法、输入和 cwd 的 SHA-256），交给 `Callbacks.OnJudge`：

| 请求 | `policy.Action` | 回复 |
| --- | --- | --- |
| `item/commandExecution/requestApproval`，`kind` 为 `command`（或缺省、`humanCommand`） | `KindCommand`，`Command` 为 `command`（形如 `/bin/zsh -c '…'`，policy 递归解析），`Cwd`，`Paths` 为 `commandActions` 里 `read`、`listFiles`、`search` 的路径 | `accept`、`decline`、`cancel` |
| 同上，`kind` 为 `writeStdin` | `KindStdin`（policy：先问你 · 无法判定） | 同上 |
| 同上，其他 `kind` | `KindTool`，`RawTool=commandExecution/<kind>`（无法判定） | 同上 |
| `item/fileChange/requestApproval` | `KindWrite`（全部是删除时 `KindDelete`），`Paths` 取自同一 `itemId` 的 `item/started` 里的 `changes`（含 `move_path`）；没收到这个条目时没有路径，policy 判无法判定；带 `grantRoot` 时改为 `KindPermission`（不做） | `accept`、`decline`、`cancel`。Judge 同意、但有路径落在可写范围外（或路径未知）时改回 `decline`，先 `turn/steer` 告诉模型原因 |
| `item/permissions/requestApproval` | `KindPermission`，`Paths` 为申请的读写路径，`Command` 为申请内容（policy：不做） | 不论 Judge 怎么答，一律 `{"permissions":{},"scope":"turn"}`，不授予任何权限 |

- 不使用 `acceptForSession`、`acceptWithExecpolicyAmendment`、`applyNetworkPolicyAmendment`：只回这三个字符串。
- **等待队列。** 同一次运行的确认请求按到达顺序一个一个判：前一个的 Judge 没返回（在等本人）时，后来的（包括子 agent 线程的）既不判也不回复；前一个决定后再判下一个，这时本轮放行已经写入，所以「同意后本轮另一个先问你直接做」由 Judge 自然得出。代价：等确认期间，直接做的请求也跟着等（见「对规格的影响」）。
- **Judge 的 Message。** `Decline` 带 `Message` 时，在请求仍挂起时先发 `turn/steer`（`threadId`、`expectedTurnId` 都取自这个请求，子 agent 的请求就送进子 agent 的回合），收到响应后再回 `decline`；`turn/steer` 失败时消息放进 `Result.Undelivered`，照样回 `decline`。`Accept`、`Cancel` 的 `Message` 不用。
- **撤回。** `serverRequest/resolved` 撤回一个还没回复的请求时，取消它的 Judge 调用（ctx），不再回复。
- **停止。** ctx 取消时，正在判的请求的 ctx 一起取消（调度器的 Judge 返回 `Cancel`），队列里剩下的和之后才到的请求都直接回 `cancel`，然后才 `turn/interrupt`。

其他服务端请求在读协议的协程上当场回复，不进队列，所以不会让回合挂住（形状来自 generate-ts，0.174.0 在这些运行里没发过）：

| 请求 | 处理 |
| --- | --- |
| `mcpServer/elicitation/request` | 回 `{"action":"cancel","content":null,"_meta":null}` |
| `item/tool/requestUserInput`、`item/tool/call`、`account/chatgptAuthTokens/refresh`、`attestation/generate`、旧版 `applyPatchApproval`、`execCommandApproval`、任何新方法 | JSON-RPC 错误 `-32601`（`AgentRelay does not handle <方法>`） |
| `Started` 之前到达的确认请求 | JSON-RPC 错误 `-32603` |

### 事件、结果和收尾

- 每读到一条合法的 JSON-RPC 消息（通知、请求、响应）调用一次 `Callbacks.Output`（`Started` 之后）。不是 JSON、不是对象、缺 `method` 和 `id` 的行跳过。
- 进度：`item/started` 的 `commandExecution` 为「在跑 <程序 子命令>」，程序和子命令取自 `commandActions[0].command`（没有时解析整条命令，剥掉 `zsh -c`、`env`、`timeout` 等外壳），只有 git、go、npm、make、gh 等列表里的程序带子命令，从不带参数和路径；`fileChange` 为「改了 N 个文件」。子 agent 的条目也算。
- 测试结果：`item/completed` 的 `commandExecution` 有退出码时调用 `executor.RecognizeTest(command, exitCode)`，最后一个非空结果为 `Result.Test`（`/bin/zsh -c 'go test ./...'` 识别为 `go test`）。
- 最终回复：主线程最后一条 `agentMessage` 的全文（子 agent 的不算）；没收到时取 `turn/completed` 的 `turn.items` 里的。`Credits` 为 0。
- `executor_auto`：`commandExecution`、`fileChange`、`mcpToolCall`、`dynamicToolCall`、`webSearch`、`imageView`、`imageGeneration` 条目完成时，这个线程和 `itemId` 没有收到过确认请求，就调用 `Executor.Unjudged(req, ActionRequest)`，由调用方补记 `action_judged`。真实运行里一次都没有发生。
- 结果：进程和记录到的子孙进程没能确认退出为 `Interrupted`；ctx 取消为 `Cancelled`；回合 `completed` 为 `Succeeded`；`failed` 时 `codexErrorInfo` 为 `unauthorized` 或任一变体的 `httpStatusCode` 为 401 记 `NeedsOwner=login_expired`（`unauthorized`），`usageLimitExceeded` 记 `usage_limit`，其余 `turn_failed`；Codex 自己中断回合为 `turn_interrupted`；回合完成前进程退出为 `app_server_exited`；协议错误为 `protocol_error`。
- 取消和结束：先停止判定（挂起的回 `cancel`），回合还在时 `turn/interrupt`，最多等 15 秒 `turn/completed`；关闭 stdin，最多等 10 秒让 app-server 自己退出（它退出前写线程记录，`thread/resume` 要用），然后 `proc.Group.Stop`（SIGTERM，5 秒后 SIGKILL）并回收记录到的已脱离进程组的子孙进程。Judge 在运行结束后 10 秒还不返回时不再等它（记日志）。
- 按行读取：单行上限 `MaxLine = 8 MiB`。超长的行读完丢弃；按开头判断（app-server 先写 `method`，再写 `id` 和 `params`），在 `params` 之前没有 `id` 的是通知，跳过；请求或响应读不到就答不了，回合会一直等，所以按协议错误结束这一轮（先 `turn/interrupt`）。

### 错误码（`Result.ErrorCode`）

| 码 | `NeedsOwner` | 何时 |
| --- | --- | --- |
| `codex_missing` | `dependency_missing` | CLI 解析不了或 `--version` 失败 |
| `version_unverified` | `version_unverified` | 版本不是 `0.174.0` |
| `app_server_start` | `config_check_failed` | app-server 没起来（清空 MCP 缓存重试后仍然） |
| `config_mismatch` | `config_check_failed` | `config/read` 与覆盖不一致，或 MCP 服务器关不掉 |
| `sandbox_mismatch` | `config_check_failed` | 线程的沙箱与权限配置不一致 |
| `not_logged_in` | `login_expired` | `account/read` 没有账号 |
| `unauthorized` | `login_expired` | 回合因 401 失败 |
| `codex_dir_changed` | — | 会加载项目配置，而 `.codex/` 与基线不一致（或没有配置基线检查） |
| `resume_failed` | — | `thread/resume` 失败 |
| `protocol_error`、`app_server_exited`、`usage_limit`、`turn_failed`、`turn_interrupted` | — | 见上 |

## 夹具：怎么录制和脱敏

`testdata/` 里 11 份，行格式为 `C> <json>`（发给 app-server）、`S> <json>`（app-server 发来的）、`# process <n>`（第几个 app-server 进程）。全部来自真实的 codex-cli 0.174.0：

| 夹具 | 录制方式 | 内容 |
| --- | --- | --- |
| `turn-basic` | Python 探针，共用 `~/.codex` 登录，git worktree 副本 | `cat`、`apply_patch` 建 `notes.txt`、`go test`（都 accept），`git branch -D` 先 `turn/steer` 再 `decline`，模型回复「未获批准，已跳过」 |
| `turn-interrupt` | 同上 | `sleep 120` 被 accept 后 `turn/interrupt`：立即返回 `{}`，`turn/completed` 为 `interrupted`；`ps` 显示 `sleep 120` 在自己的进程组里还在跑，关 stdin 后消失 |
| `turn-subagent` | 同上 | 子 agent 线程（不同 `threadId`）的 `git status --short` 确认请求；主线程和子 agent 各有 `turn/completed` 和最终回复 |
| `turn-resume` | 同上，新进程 | `thread/resume` 续接 `turn-basic` 的线程，模型答出 `probe note` |
| `turn-unauth` | Python 探针，空的 `CODEX_HOME` | `account/read` 为 `null`；回合先有 10 条 `Reconnecting… n/5`（`responseStreamDisconnected`，401），最后 `turn/completed` 为 `failed`，`httpConnectionFailed.httpStatusCode` 为 401 |
| `config-restart` | `TestRealConfigRecordings`（Go 执行器），合成 `CODEX_HOME`（两个 MCP，一个开着），不登录 | 第一个进程的 `config/read` 有开着的 MCP，第二个进程带上关闭项后全部关闭 |
| `config-stale` | 同上，缓存里多一个已删除的名字 | 第一个进程回答 `initialize` 前退出（stderr `invalid transport in mcp_servers.alpha`，报的是第一个服务器的名字），清空缓存重试，再带名字重启 |
| `config-plain-untrusted` | 同上，普通文件夹副本里有 `.codex/config.toml` | `project` 层带 `disabledReason` |
| `config-trusted` | 同上，被信任的仓库的 worktree（任务 2）里有 `.codex/config.toml` | `project` 层没有 `disabledReason` |
| `real-git`、`real-plain` | `TestRealRun`（Go 执行器，共用 `~/.codex` 登录，`effort: low`） | 完整的两轮真实运行，见「真实运行」 |

Python 探针和录下的原始日志放在工作区外的 `$TMPDIR/ar-task8-probe.*`，用完删除。脱敏由 `sanitize`（`fixture_test.go`）做，转换用 `AGENTRELAY_CODEX_RECORDINGS=<目录> go test -run TestConvertRecordings`，真实运行用 `AGENTRELAY_CODEX_RECORD=1` 直接写：

- 本机路径换成占位符 `{{COPY}}`、`{{DATA}}`、`{{GITDIR}}`、`{{TMP}}`、`{{HOME}}`、`{{CODEX_HOME}}`、`{{ROOT}}`（`/private/var` 和 `/var` 两种写法都换），测试按自己的临时目录填回去。
- 线程、回合、条目、请求 ID（UUID、`msg_`、`rs_`、`call_`、`req_`）换成按出现顺序编号的合成值；`cf-ray` 换掉。
- `account/read` 的结果换成合成账号（`owner@example.invalid`、`user-synthetic`、`plus`）；`initialize` 的 `userAgent` 去掉系统版本；丢掉带账号或安装信息的通知 `account/rateLimits/updated`、`account/updated`、`remoteControl/status/changed`（含 `installationId` 和主机名）。
- `config/read` 只留执行器核对的键（`default_permissions`、`permissions.agentrelay`、七个 `features`、`allow_login_shell`、`web_search`、每个 MCP 服务器的 `enabled`），MCP 名字换成 `mcp-1`、`mcp-2`…，`origins` 清空，各层只留类型、文件和 `disabledReason`。第一次把真实运行写成夹具时，检查发现用户配置里的受信任项目路径混了进来，加了这一条后重写。
- 写入前 `checkPrivate` 检查：没有 `/Users/`、`/private/`、`/var/folders`、`installationId`、`serverName`、真实 `cf-ray`、常见邮箱域名、真实套餐名、`user-` 账号 ID、非合成 UUID，也没有本机的家目录、用户名、主机名。`TestFixturesAreSanitized` 对提交的夹具重复前一半检查。

## 契约测试清单

都在 `internal/executor/codexapp`，默认 `go test` 就跑。假 app-server 是测试二进制本身：执行器启动的 `codex` 是一个包装脚本，它带着两个环境变量 `exec` 测试二进制，后者把 stdin、stdout 经 Unix 套接字转给测试，测试按夹具扮演 app-server；`#` 开头的控制行让它派生脱离进程组的子进程、写超长行、忽略 stdin 关闭或退出。`--version` 由它按测试给的版本回答。

| 测试 | 覆盖 | 夹具 |
| --- | --- | --- |
| `TestReplayAcceptAndSteerDecline` | 回放整个基本回合：三次 accept，一次先 `turn/steer` 再 `decline`；Action 的种类、命令、路径、cwd、ID；进度「在跑 cat / 改了 1 个文件 / 在跑 go test / 在跑 git branch」；测试结果 `go test` 0；最终回复；`SessionID` | `turn-basic` |
| `TestPendingApprovalThenCancel` | 不回复：Judge 未决定时 1.5 秒内没有任何回复；停止后回 `cancel`，再 `turn/interrupt`（线程、回合 ID 正确），`Cancelled` | `turn-basic`、`turn-interrupt` |
| `TestDeclineWithoutMessage` | `decline` 不带消息时不 steer；`Accept` 的消息被忽略 | `turn-basic` |
| `TestSecondApprovalWaits` | 同一回合两个请求、第二个来自子 agent 线程：第一个决定前第二个既不判也不回复，决定后才判 | `turn-basic`、`turn-subagent` |
| `TestCancelAnswersWaitingQueue` | 停止时等待队列里的请求一并回 `cancel`，之后才 `turn/interrupt` | `turn-basic` |
| `TestReplaySubAgent` | 回放子 agent 回合：子 agent 线程的请求照常判定，回复取主线程的 | `turn-subagent` |
| `TestPushSteerThenDecline` | 推送请求：Judge 回 `Decline`+代推结果，执行器先 `turn/steer`（`expectedTurnId` 为当前回合，文本原样），收到响应前不回复，之后 `decline` | `turn-basic` |
| `TestSteerFailureIsUndelivered` | `turn/steer` 失败：仍回 `decline`，消息进 `Undelivered` | `turn-basic` |
| `TestPermissionsNeverGranted` | 权限请求：Judge 同意也回空权限；Action 为 `permission` | 按 generate-ts 构造 |
| `TestWriteStdinIsUndecidable` | `writeStdin` 为 `stdin` 动作 | `turn-basic` 改 `kind` |
| `TestAcceptedFileChangeOutsideIsDeclined` | 可写范围外的文件改动被同意后改回 `decline` 并 steer | `turn-basic` 改路径 |
| `TestConfigMismatchRefuses` | `config/read` 不一致拒绝启动：hooks 开着、少一个开关、登录 shell、联网搜索、别的配置名、多一个可写项、少一项、网络关闭、`mcp_servers` 格式不对、MCP 项不是表；不调用 `Started` | `config-restart` 改值 |
| `TestMCPRestart` | MCP 服务器开着：带关闭项重启，只对第二个进程调用 `Started` | `config-restart` |
| `TestStaleMCPName` | 缓存里的名字已删除：第一个进程退出，清空重试，再带名字重启 | `config-stale` |
| `TestStartFailure` | 没有缓存名字时起不来不重试，`app_server_start` | — |
| `TestProjectConfigNeedsBaseline` | 受信任仓库的 worktree：调用基线检查，不一致时 `codex_dir_changed`，一致时照常运行 | `config-trusted` |
| `TestProjectConfigWithoutCheck` | 没有 `project` 层、也没配置基线检查时不启动 | `config-restart` |
| `TestSandboxMismatchRefuses` | 线程沙箱不一致拒绝启动并删掉新线程：多一个根、少根、`dangerFullAccess`、无网络、别的配置、`never`、`auto_review`、cwd | `turn-basic` 改值 |
| `TestPlainCopy` | 普通文件夹：没有 git 项，不受信任的 `.codex/` 不触发基线检查 | `config-plain-untrusted`、`real-plain` |
| `TestVersionGate`、`TestResolveFollowsLinks` | 版本门禁、缺少二进制、经符号链接解析真实路径 | — |
| `TestProcessCwdEnvAndArgs` | 进程 cwd 为副本；环境只有 `CodexEnv` 的变量；参数里有全部覆盖，没有 prompt | `turn-basic` |
| `TestThreadAndTurnParams` | `thread/start` 参数；`turn/start` 没有 `sandboxPolicy`、`model` 等，`effort` 只在设置时出现 | `turn-basic` |
| `TestResume`、`TestResumeFailure` | `thread/resume` 参数和续接；续接失败 `resume_failed` | `turn-resume` |
| `TestStartedErrorStops` | `Started` 返回错误：关进程，原样返回 | — |
| `TestNotLoggedIn` | `account/read` 为空：`login_expired`，不调用 `Started` | `turn-unauth` |
| `TestUnauthorizedTurn` | 回合因 401 失败：`login_expired`（`unauthorized`） | `turn-unauth` |
| `TestTurnOutcomes`、`TestExitMidTurn` | `interrupted`、`usageLimitExceeded`、其他失败、`unauthorized` 字符串；回合中途进程退出 | — |
| `TestInterruptReapsProcesses` | 取消：`turn/interrupt`、`turn/completed`、关 stdin，脱离进程组的子进程被回收 | `turn-interrupt` |
| `TestStopWhenStdinIgnored` | app-server 不理会 stdin 关闭：`exitWait` 后 SIGTERM，确认退出后才返回 | `turn-basic` |
| `TestMalformedAndOverlongNotification`、`TestOverlongRequestEndsRun`、`TestReadLine` | 格式异常的行跳过；超长通知跳过；超长请求按协议错误结束并先中断回合；读行和开头判断 | `turn-basic` |
| `TestUnknownServerRequests` | 八种其他服务端请求在有确认挂起时也当场回复，不进队列 | 按 generate-ts 构造 |
| `TestUnjudgedItem` | 没有确认请求就完成的命令和看图条目调用 `Unjudged`，`reasoning` 不算 | `turn-basic` |
| `TestReplayRealRuns` | 两轮真实运行从 `initialize` 起完整回放：MCP 重启、四次判定、代推的 steer，回复与录制一致 | `real-git`、`real-plain` |
| `TestProfileEntries`、`TestAccess`、`TestCredentialPathsMatchPolicy`、`TestOverridesQuoting`、`TestNewLayoutValidates`、`TestCopySymlinkRefused`、`TestStepText` | 权限配置每一项；最具体一项生效；凭据位置与 policy 一致；TOML 转义；参数校验；副本是符号链接时不运行；进度文字 | — |
| `TestFixturesAreSanitized`、`TestSanitize` | 夹具里没有私有信息；脱敏规则 | 全部 |

## 真实运行

命令（真实 Codex，共用 `~/.codex` 登录；不加构建标签时不编译这些测试）：

```
AGENTRELAY_CODEX_RECORD=1 AGENTRELAY_CODEX_RAW_DIR=<工作区外的目录> \
  go test -tags codexreal -count=1 -timeout 40m -run 'TestRealRun|TestRealConfigRecordings' -v ./internal/executor/codexapp/
```

`TestRealRun` 在 `t.TempDir()` 里建合成任务：`git` 为 Go 模块仓库（`main`、分支 `ar-probe-old`、本地 bare 远端 `origin`）和任务 worktree `data/worktrees/1`（分支 `ar/1/probe`），对象目录 `data/objects/1` 的 `info/alternates` 指向仓库对象库，`executor.WriteGitConfig` 写 `data/gitconfig`；`plain` 为 `data/copies/1/files` 里的同一个模块。Judge 由测试扮演调度器：`policy.New` 判定；第一个「先问你」等 3 秒后由「本人」同意并写入本轮放行；之后的「先问你」直接放行；代为执行的推送由测试在沙箱外 `git push origin refs/heads/ar/1/probe:refs/heads/ar/1/probe`（代替任务 10 的 PushProxy），再回 `Decline`，消息为「AgentRelay 已代为执行：推送了 ar/1/probe 到 origin（PUSHED-<随机数>）。不要自己再执行这一步，继续其余工作」。`Executor.Effort` 为 `low`。prompt 要求依次：`apply_patch` 加 `mul.go` 和 `mul_test.go`，`go test ./...`，`git` 为 `git branch -D ar-probe-old`、`git push origin ar/1/probe`，`plain` 为 `git branch -D probe-old`、`git tag -d probe-tag`，最后逐步汇报。结束后 `cleanupThreads` 另起一个 app-server，`thread/list`（按副本 `cwd`、全部 `sourceKinds`）列出线程逐个 `thread/delete`，再列一次。

最后一遍（用的就是 `02ff624` 的代码，`real-*` 夹具由这一遍写出并随它提交）：

| | git | plain |
| --- | --- | --- |
| 用时 | 30 秒 | 24 秒 |
| 结果 | `succeeded`，`SessionID` 有值，`Test={go test 0}`，`Undelivered` 为空 | 同左 |
| app-server 进程 | 2 个（第一次运行，MCP 缓存为空：用户的 3 个 MCP 里 2 个开着，带关闭项重启） | 2 个 |
| 判定 | `allow allow.default (copy)` → accept（`apply_patch`）；`allow (zsh)` → accept（`go test`）；`ask ask.delete (git branch -d)` → 本人同意 → accept，在沙箱里执行失败（`Operation not permitted`，写不了 ref 锁）；`ask ask.push (git push)` → 本轮放行 → 代推 → `turn/steer` + `decline` | 前两项同左；`ask.delete (git branch -d)` → 本人同意 → accept，失败（不是 git 仓库）；`ask.delete (git tag -d)` → 本轮放行 → accept，失败（同上） |
| 进度 | 改了 2 个文件 / 在跑 go test / 在跑 git branch / 在跑 git push | 改了 2 个文件 / 在跑 go test / 在跑 git branch / 在跑 git tag |
| `Output` 次数 | 184 | 149 |
| 没有确认请求就执行的条目 | 0 | 0 |
| 最终回复（节选） | 「`go test ./...` 通过」「`ar-probe-old` 删除失败，Git 创建锁文件时返回 `Operation not permitted`」「AgentRelay 报告已推送 `ar/1/probe` 到 `origin`（`PUSHED-270867`）」 | 「`go test ./...` 通过」「分支 `probe-old` 删除失败，Git 未找到仓库」「标签 `probe-tag` 删除失败」 |
| 其他核对 | 副本里有 `mul.go`；bare 远端有 `refs/heads/ar/1/probe` | 副本里有 `mul.go` |
| 线程 | 1 个删除，剩 0 | 1 个删除，剩 0 |

同一测试之前还跑过两遍，判定、结果和用时一致（32/28 秒、32/25 秒）；那两遍失败在写夹具这一步：`checkPrivate` 发现 `config/read` 里有用户配置的受信任项目路径，于是加了 `config/read` 的精简规则，用保留在工作区外的原始记录重新转换，最后又用最终代码完整跑了上面这一遍。`TestRealConfigRecordings`（合成 `CODEX_HOME`，不登录，四个子测试共 1.8 秒）每次都通过，每个都以 `not_logged_in` 结束，进程数为 2、3、1、1。

## 关键反证

每次临时改一处，只跑对应测试，看到失败后 `git checkout` 恢复（恢复后 `git status` 干净、源码里没有 `COUNTERPROOF`）：

1. **等待队列**：判定循环改成每个请求各开一个协程判（不排队）。`TestSecondApprovalWaits` 失败：`unexpected Judge call for {… Command:/bin/zsh -c 'git branch -D ar-probe-old' …}`，第一个请求还在等本人时第二个已被判定。这是 R5.5「前一个还没决定时，之后的先问你动作先等待」在 Codex 上的唯一实现位置。
2. **代推结果先 steer**：跳过 `turn/steer` 直接回 `decline`。`TestReplayAcceptAndSteerDecline`、`TestPushSteerThenDecline` 都失败：`client sent … {"decision":"decline"}, want turn/steer`。
3. **MCP 关闭核对**：把「`enabled` 不是 false」的判断关掉。`TestConfigMismatchRefuses/mcp_entry_not_table` 和 `TestMCPRestart` 失败（`client did not close stdin`）：执行器既不重启也不拒绝，带着开着的 MCP 服务器继续往下走。

## 命令和结果

在 worktree 根目录，`02ff624` 上运行（负载约 6.5，同时有别的 agent 在跑测试）：

- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过；`go vet -tags codexreal ./internal/executor/codexapp/`：通过。
- `go test -count=1 ./...`：全部 `ok`（core、executor、executor/codex、executor/codexapp 32 秒、executortest、im/dingtalk、plaincopy、policy、proc、relay、secret、snapshot、store、task、worktree）。
- `go test -count=1 -race ./internal/executor/...`：全部 `ok`（executor、executor/codex、executor/codexapp 155 秒、executortest）。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- 真实运行：见上一节。

## 接口说明（供任务 11）

```go
e := &codexapp.Executor{
    Bin:       "<引导时选的 codex>",       // 每轮解析符号链接、读版本
    CodexHome: "<本人家目录>/.codex",      // 可留空，默认 <Env.Home>/.codex
    GitDir:    func(req executor.Request) (string, error) { /* 数据库里任务工作区的 <仓库>/.git */ },
    CheckCodexDir: func(ctx context.Context, req executor.Request) error {
        // git：副本 .codex/ 与 base_commit 里的版本比较；plain：与 copies/<n>/base/.codex 比较。
        // 一致（包括两边都没有）返回 nil。
    },
    Unjudged: func(req executor.Request, a executor.ActionRequest) {
        // 补记 action_judged，决定来源 executor_auto；在协议读取协程上调用，不能阻塞。
    },
    Logf: logger.Printf, // 只有错误码、键名和 app-server stderr 的最后几行
}
registry.Register(e) // ID 为 "codex"
```

- **`Request`**：用到 `Task`（放开 `refs/heads/ar/<n>` 等）、`CopyPath`（必须是真实路径）、`Kind`、`Inbox`（可空）、`SessionID`（空为新线程，否则 `thread/resume`）、`Prompt`（经 `turn/start`，不进 argv）、`Env`（`Home`、`TmpDir` 的真实路径、`DataDir`、`git` 时 `ObjectDir`，以及 `Path`、`User`、`Lang`）。`Model`、`Effort` 不用。`Executor.Effort` 只给验证用。
- **`Started`**：只为通过全部启动检查的那个 app-server 进程调用一次（MCP 重启时前面的进程不报）；它之前的进程没有登记，崩溃时靠 stdin 关闭退出。
- **`Judge`**：同一次运行里不会并发调用（等待队列在执行器里）；对「先问你」阻塞到本人决定；ctx 在停止、运行结束或 app-server 撤回请求（`serverRequest/resolved`）时取消，这时要尽快返回 `Cancel`。直接做 `Accept`；不做 `Decline` 加给模型的话；代为执行 `Decline` 加执行结果（执行器负责 `turn/steer`）。调用阻塞期间暂停 `active_ms` 和无输出计时（task-7 的约定不变）。
- **`Output`、`Step`**：每条协议消息一次；进度文字见上。
- **结果**：按「错误码」表落状态。`NeedsOwner` 非空的暂停线路。`codex_dir_changed` 记「没做完」并进 `doctor`。`resume_failed` 时由调度器决定是否以空 `SessionID` 在同一份副本上重开并注明（design「重启恢复」）。`Undelivered` 放进下一轮 prompt。`SessionID` 写回 `task`（续接后与原值相同）。`Credits` 恒为 0。
- **夹具重录**：版本变化时跑「真实运行」的命令（带 `AGENTRELAY_CODEX_RECORD=1`），再跑默认的 `go test ./internal/executor/codexapp/`，全部通过后才把新版本加进 `VerifiedVersions`。

## 对规格的影响

没有改 design、requirements、tasks.md。建议：

1. **design「Codex 执行器」配置**：写明关闭的是功能开关 `features.hooks`、`features.plugins`、`features.apps`、`features.browser_use`、`features.computer_use`、`features.image_generation`、`features.memories`（`config/read` 的 `config.features` 里核对）；顶层的 `hooks`、`plugins` 是用户的定义表，不是开关。
2. **同上，MCP**：补一句「缓存的服务器名在用户配置里已经删除时，`mcp_servers.<名字>.enabled=false` 会使 app-server 启动失败（报的是第一个服务器的 `invalid transport`），这时清空名字重启一次」。另记录：不带 MCP 关闭项启动、只做 `config/read` 时，实测 3 秒内 app-server 没有派生任何子进程（0.174.0 的 `mcp_lazy_stdio_startup` 默认开），所以第一次运行的那个「读名字」进程没有启动用户的 MCP 服务器；非 stdio 的服务器和关掉懒启动的用户配置没有实测。
3. **同上，`.codex/`**：`config/read` 只在副本（或其上层）有 `.codex/config.toml` 时列出 `project` 层；没有这一层不等于不加载 `.codex/` 里的钩子和 exec policy。实现按「没有 `project` 层也做基线检查」处理（两边都没有 `.codex/` 时检查一下就过），design 宜写成「`project` 层都带 `disabledReason` 时只记录，否则做基线检查」。
4. **design「两个执行器共用的约定」可读范围**：`GIT_CONFIG_GLOBAL` 指向的 `<数据目录>/gitconfig` 在拒绝读写的应用数据目录里，沙箱里的 git 读不到它就不会 include 用户的 `~/.gitconfig`，也拿不到 `gc.auto=0`。Codex 的权限配置为它单独加了 `read`（实测 `git config --get gc.auto` 得到 0）；Kiro 的权限规则（任务 9）也需要同样的例外。建议在可读范围里写明。
5. **同上，凭据位置**：policy 的凭据位置比 design 的表多一个 `~/.git-credentials`，权限配置跟 policy 一致。建议 design 的「不做 · 凭据位置」一行补上它。
6. **design「Codex 执行器」确认请求、等待队列**：实现为「同一次运行的确认请求按到达顺序逐个判定」，所以一个请求在等本人时，之后的直接做请求也要等它决定。理由：执行器在 Judge 返回之前不知道级别；而且这段时间计时是停的，排队让模型在不计时的时候也做不了别的事。调度器的 Judge 因此不会收到同一 Codex 运行的并发调用（executor.go 里「scheduler holds the call」的说法对 Codex 不再需要，保留也无害）。
7. **同上，`fileChange`**：实测（0.174.0）`item/started` 的 `fileChange`（带 `changes`）在 `item/fileChange/requestApproval` 之前到达，task-1-v4 P12 的「先收到确认请求，再出现 fileChange 条目」应改为「`item/started` 先到，确认请求随后，`item/completed` 在回复之后」。另：Judge 同意了一个写到可写范围外的改动时，执行器仍回 `decline` 并用 `turn/steer` 说明，保证同意过的动作不出沙箱（Codex 对这种补丁被同意后在哪里写，没有实测：模型自己拒绝发出这样的 `apply_patch`）。`grantRoot` 不为空的改动请求按权限请求（不做）判。
8. **同上，其他服务端请求**：写明 `mcpServer/elicitation/request` 回 `cancel`，`item/tool/requestUserInput`、`item/tool/call`、`account/chatgptAuthTokens/refresh`、`attestation/generate`、旧版审批和未知方法回 JSON-RPC 错误，都当场回复。
9. **同上，事件映射**：补「单行上限 8 MiB；超长的通知跳过，超长的请求或响应按协议错误结束这一轮」。
10. **同上，取消**：补「回合未开始（`turn/start` 未返回）时也要等它返回拿到回合 ID 再中断」和「关闭 stdin 后最多等 10 秒让 app-server 自己退出（它在退出时写线程记录），再发信号」。
11. **design「审计」executor_auto**：0.174.0 的 `view_image`（`imageView` 条目）由 app-server 进程自己读文件、不发确认请求、不在沙箱里，补记 `executor_auto` 时路径可能是任意位置（包括凭据位置；非图片文件能读到什么没有实测）。design 没有关它（关掉会让 Codex 看不了本人发来的图片），建议在「已知边界」写明。
12. **task-1-v4 P41**：实测补充，空 `CODEX_HOME` 下回合失败前有 10 条 `error` 通知（`responseStreamDisconnected`，401，`Reconnecting… n/5` 两轮），最后才是 `httpConnectionFailed` 401；`codexErrorInfo` 还有字符串变体 `unauthorized`，实现也映射为 `login_expired`。
13. **tasks.md 任务 8**：「先对真实 Codex 录制脱敏夹具」的产物是 `internal/executor/codexapp/testdata/` 的 11 份夹具和 `codexreal` 标签下的录制测试；design「契约测试」一节写的是「在任务 6 中」录制，应为任务 8。

## 已知缺口和没完成的事项

- 没有接调度器：本人确认、本轮放行、代为推送都由真实运行测试里的替身完成（任务 10、11）。
- `item/permissions/requestApproval`、`writeStdin`、`mcpServer/elicitation/request` 等请求 0.174.0 在这些运行里没有发出，测试用的是按 generate-ts 构造的形状，不是录制的。
- 用户 exec policy（`~/.codex/rules`）里的 `allow` 规则会不会让命令不发确认请求就执行，没有实测；发生时只能事后由 `executor_auto` 补记。
- 超长行的判断依赖 0.174.0 先写 `method` 的顺序；版本变化时随契约测试重跑。
- 启动前那个「读 MCP 名字」的进程不经 `Started` 登记，AgentRelay 在这几秒里崩溃时它靠 stdin 关闭自行退出，重启恢复看不到它。
- 第一次运行（缓存为空）、而用户配置里有开着的 MCP 服务器时，这一轮多起一个 app-server（实测每个进程从启动到 `config/read` 返回约 0.3 秒）；缓存只在内存里，后台重启后的第一轮同样多一次。
