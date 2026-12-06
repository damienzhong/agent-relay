# 任务 9（v4）验证记录：Kiro 执行器、agentrelay guard 和登录同步

2026-12-07，无人值守。分支 `v4/task9-kiro`（从 `spec/write-mode-v3` 的 `f7accff` 开出，落后 main 0 个提交），只改了新包 `internal/executor/kiro`、`internal/guard`（含 `guardtest`）、`internal/kiroauth`，`cmd/agentrelay` 新增 `guard` 子命令，以及 `go.mod`、`go.sum`（引入 `github.com/ebitengine/purego v0.11.3`，`@latest` 解析到的最新正式版；`v0.12.0-alpha.*` 是预发布版，没有用）。机器：Apple Silicon，macOS 15.7.9，Go 1.27.4，`kiro-cli 3.8.2`（`~/.local/bin/kiro-cli`）。

真机联调：真实 `kiro-cli` 共 7 次录制运行加 4 次验收运行，模型都是 `claude-haiku-5.5`，合计约 0.115 credits。登录用的是本机共用的 kiro-cli 登录（只运行 kiro-cli 本身，没有读写登录库）；「未登录」用临时 `HOME` 构造，没有动共用登录。模拟测试：其余全部是合成数据和 `t.TempDir()`，没有读写真实的 `~/.kiro`、`~/.aws`、kiro-cli 登录库。

## 提交

| 提交 | 内容 |
| --- | --- |
| `160169a` | `internal/guard`：`agentrelay guard` 客户端、`guard.sock` 服务端、对端校验（purego 调 `proc_pidpath`、`sandbox_check`）、`guardtest` 判定夹具；`cmd/agentrelay guard` |
| `eb6451d` | `internal/kiroauth`：IDE 登录同步 |
| `7502f94` | `internal/executor/kiro`：执行器、配置生成、启动前检查、钩子自检、stream-json 解析、录制夹具和守护测试 |
| `e406073` | 真实 Kiro 验收测试（`AGENTRELAY_KIRO_REAL=1` 才运行） |
| `fcd6602` | 进度步骤回调移到 stream 锁外 |
| 本记录所在提交 | 验证记录 |

## 改了什么

### `internal/guard`：钩子和 `guard.sock`

- **钩子 `guard.Main`**（`client.go`，`agentrelay guard` 调用它）：从 stdin 读一个 JSON 对象（上限 32MB），连同 `AGENTRELAY_TASK`、`AGENTRELAY_RUN` 经 `AGENTRELAY_SOCKET` 发一行请求，按回复退出：0 什么都不打印（stdout 会进模型上下文），2 把回复写到 stderr。读不到输入、没有这三个变量、socket 不通、回复坏了、超时都按拦截处理（退出码 2，各有一句说明）。计时从钩子启动算：普通 5 秒；后台先回一行 `{"wait":true}` 时延长到 130 秒。
- **服务端 `guard.Listen`**（`server.go`）：socket 文件 0600，旧实例留下的 socket 文件替换掉，其他文件不碰；同时处理的连接上限 256，超出直接关掉（钩子按拦截处理）。每个连接：`LOCAL_PEERPID` 取对端 PID → 读一行请求 → 按 `AGENTRELAY_RUN` 找登记的运行、核对任务号 → 对端校验 → 把钩子输入转成 `ActionRequest` → 调这次运行登记的判定函数 → 回退出码和 stderr。拒绝和出错记一行脱敏日志：只有原因代码、对端 PID、清洗过的任务号和运行号，没有钩子输入。
- **对端校验**（`peer_darwin.go`，purego 加载 `/usr/lib/libSystem.B.dylib`）：`proc_pidpath` 取内核记录的可执行文件路径，与应用实际位置的 `agentrelay` 比较（相同路径或 `os.SameFile`）；`sandbox_check(pid, NULL, SANDBOX_FILTER_NONE)` 不为 0 即在沙箱里；`proc.ParentChain(pid)` 的链上（包括对端自己，见「规格没写」第 4 条）有一项 PID 和启动时间都等于这次运行登记的 kiro-cli。任一项不满足回 `msgRefused`（按拦截处理），不调判定函数。`sandbox_check` 是变参函数，这里只传三个固定参数，darwin/arm64 上变参放栈上，不传就没有问题。`CGO_ENABLED=0` 照常构建。
- **钩子输入到 `policy.Action`**（`action.go`）：按 3.8.2 实测的工具和字段严格映射，输入里多一个不认识的字段、路径不是字符串、命令为空，都改成 `KindTool`（`Policy` 判「无法判定」，先问你），不认识的字段带不进路径。

  | `tool_name` | 允许的字段 | 动作 |
  | --- | --- | --- |
  | `read_file` | `path`、`offset`、`limit` | `read` `[path]` |
  | `fs_write` | `path`、`text` | `write` `[path]` |
  | `str_replace` | `path`、`oldStr`、`newStr`、`replace_all` | `write` `[path]` |
  | `execute_bash` | `command`、`cwd`、`description`、`run_in_background`、`timeout` | `command`，工作目录取 `tool_input.cwd`，为 `null` 时取钩子输入的 `cwd` |
  | `disclose_context`（`load_resource` 加载 skill 时钩子看到的名字） | 只有 `name`，且是普通名字 | 没有路径的 `read`（`Policy` 判直接做） |
  | 其他（`tool_call` 等） | — | `tool`（先问你） |

  `Fingerprint` 是工具名、键排序后的工具输入和 `cwd` 的 SHA-256，只用于审计对照。
- **判定期限的延长** `guard.ExtendDeadline(ctx)`：判定函数在把推送交给 `PushProxy` 之前调用它，服务端随即给钩子发等待行，期限从 5 秒延到 130 秒；没调用的判定在 4.5 秒时被服务端按超时拦截，判定函数的 ctx 同时取消。对 Codex 的 ctx 调用什么也不做，返回 false。
- **给模型的话**（`messages.go`）：`DenyMessage(原因)`、`AskMessage(动作)`、`PendingMessage`、`ProxyMessage(结果)` 是 design 的四种说法；判定函数没给 `Message` 时用默认说法（不做、先问你、停止各一句）。
- **`guardtest.Judge`**：测试用的一轮判定：`Policy` 定级；「不做」拒绝；「先问你」在本轮没放行、没有待确认时建确认请求并 `Paused`，已有待确认时 `Paused` 加 `PendingMessage`，本轮已放行时直接做，推送和开 PR 先 `ExtendDeadline` 再交给假的 `PushProxy`。`Approve(true)` 写本轮放行。

### `internal/executor/kiro`：执行器

`Executor{Bin, KiroHome, Guard, RepoGitDir, SteeringDir, SkillsDir, AuthSync, Versions}`，实现 `executor.Executor`；`RunReport` 另外返回 `Report{Result, EffortOffers, SyncNote, AuthSyncErr, Check}`。每轮按下面的顺序：

1. 请求校验；`Model`、`Effort`、`SessionID` 必须是普通值（不能以 `-` 开头、不含空白），否则 `bad_request`，不会被当成参数。
2. 版本门禁：`filepath.EvalSymlinks(Bin)` 得真实路径，用本轮的环境运行 `--version`，输出必须是 `kiro-cli 3.8.2`；找不到为 `kiro_missing`（`dependency_missing`），不在列表为 `version_unverified`。之后运行的就是这个真实路径。
3. 开启 IDE 登录同步时先运行 `AuthSync`，错误只放进 `Report.AuthSyncErr`，由下一步决定。
4. `kiro-cli whoami` 退出码不为 0 为 `login_expired`。
5. 副本检查（`copycheck.go`）：`.kiro/hooks/`、`.kiro/settings/` 下有任何非目录项（包括符号链接），或这两处、`.kiro` 本身是符号链接，为 `kiro_config_in_copy`；`.kiro/agents/` 下（递归）有文件或目录名、JSON 的 `name`、Markdown front matter 的 `name` 以 `agentrelay` 开头（不分大小写），或 name 写法里有转义、块标量这类读不准的写法，或 `agents` 是符号链接、里面有指向目录的符号链接，为 `agent_override`。都只记「没做完」（不设 `NeedsOwner`），`kiro.Reason` 给出卡片文案，前者就是 design 那句「这个文件夹里有 Kiro 钩子或 MCP 配置……可以改用 Codex」。
6. 生成 `KIRO_HOME/agents/agentrelay-<编号>.json`、`settings/sandbox.json`、`settings/cli.json`（0600，原子替换），记下前两个的 SHA-256。规则见下节。
7. steering 和 skills 单向同步（`contextsync.go`）。
8. 钩子自检（`selfcheck.go`）：从刚写的 agent 配置里读出钩子命令，用 `/bin/sh -c` 在副本里、以本轮的环境运行（`AGENTRELAY_RUN` 换成 `selfcheck-<随机>`），stdin 是合成的 `execute_bash` 输入，命令为 `agentrelay-guard-selfcheck`。这个一次性运行登记在 guard 服务上（登记的进程就是这个 shell），判定函数只对这条命令回「拦截 + `agentrelay guard self-check <一次性 ID>`」。通过条件：5 秒内退出、退出码 2、stderr 恰为这句、服务端确实收到了这次请求。不过为 `guard_selfcheck_failed`。
9. 两个文件的哈希与第 6 步一致，否则 `config_changed`（`config_check_failed`）。
10. 启动：`kiro-cli chat --no-interactive --agent agentrelay-<编号> --trust-all-tools --output-format stream-json --wrap never [--model] [--effort] [--resume-id]`，`cmd.Dir` 为副本，环境为 `req.KiroEnv(KiroHome, Guard.Path())`，经 `proc.Start` 启动并回调 `Started`；随后在 guard 上登记这次运行（PID 加启动时间），**登记之后**才把 prompt 写进 stdin 并关闭。
11. 读 stream-json（`stream.go`，单行上限 8MB，超长的行照样算一次输出、跳过解析）：每行调用 `Output`；`runStarted.engine` 不是 `v3`、任何一条 `sandboxStatus` 不是 `active`+`seatbelt` 时立即停掉进程组，结果为 `engine_unverified` 或 `sandbox_inactive`（`config_check_failed`）；`tool_call` 的 `title` 压成一行、截到 120 字作为进度步骤；`tool_call_update` 完成时用 `rawInput.command`（没有就取同一 `toolCallId` 的 `tool_call`）和 `rawOutput.exitCode` 调 `executor.RecognizeTest`；`metadata.meteringUsage` 里 `unit=credit` 的值累加；`runFinished` 取 `sessionId`、`status`、`finalText`，`finalTextTruncated` 为真时改用最后一段 `agent_message_chunk` 拼出的全文；`runError` 按 `stage`、`errorType` 映射。stderr 里出现 `failed to set effort '…' … (offers: …)` 时把可选值放进 `Report.EffortOffers`。
12. 判定函数的包装：钩子请求先等 kiro-cli 报告第一条 `sandboxStatus`（最多 3 秒），沙箱没有确认激活就直接拦截，不调调度器的判定函数；之后调 `cb.OnJudge`，出现过 `Paused` 就记下。
13. 结束：进程和子孙都确认退出后注销登记。结果按顺序取：有没确认退出的进程为 `interrupted`；沙箱或引擎不对为 `failed` 加 `config_check_failed`；ctx 取消为 `cancelled`；`runError` 为 `failed`（`stage: auth` 为 `login_expired` 加 `NeedsOwner`，`InvalidModelError` 为 `invalid_model`，`ServerConnectionResetError` 为 `connection_reset`，其余 `kiro_error`）；没有 `runFinished` 或 `status` 不是 `success` 为 `no_result`；从头到尾没报告过沙箱为 `sandbox_inactive`；出现过 `Paused` 为 `paused_for_approval`；否则 `succeeded`。

确认后的继续：`ApprovedPrompt(动作)`、`ApprovedProxyPrompt(动作, 结果)`、`DeclinedPrompt(动作)`，文字与 design 逐字一致，调度器以原会话的 `SessionID` 启动新运行（`--resume-id`）。

### 专属 agent 配置

```json
{"name": "agentrelay-<n>", "description": "AgentRelay task #<n>", "tools": ["read", "write", "shell"],
 "includeMcpJson": false, "includePowers": false, "mcpServers": {},
 "hooks": [{"name": "agentrelay-guard", "trigger": "PreToolUse", "matcher": "*",
            "action": {"type": "command", "command": "'<应用实际位置>/Contents/MacOS/agentrelay' guard"}, "timeout": 150}],
 "permissions": {"rules": [ …下表… ]}}
```

钩子命令里的路径是 guard 服务的 `Executable`（应用实际位置，解析过符号链接），按 POSIX 单引号规则加引号（`'` 写成 `'\''`）。每条规则的路径都写成 `X` 和 `X/**` 两种形式。

| # | capability | match | exclude | effect |
| --- | --- | --- | --- | --- |
| 1 | `fs_read` | 凭据位置（与 `Policy` 相同的 11 处，含 `.git-credentials`、`Library/Application Support/kiro-cli`） | — | deny |
| 2 | `fs_write` | 同上 | — | deny |
| 3 | `fs_read` | 应用数据目录 | 本任务副本、收件目录、对象目录（git）、`cache/`、`gitconfig` 文件 | deny |
| 4 | `fs_write` | 应用数据目录 | 本任务副本、对象目录（git）、`cache/` | deny |
| 5 | `fs_write` | 本任务收件目录 | — | deny |
| 6 | `fs_write` | `/**` | 副本、对象目录、`<仓库>/.git/refs/heads/ar/<n>`、`logs/refs/heads/ar/<n>`、`worktrees/<n>`（git）、`$TMPDIR` 真实路径、`cache/` | deny |
| 7 | `fs_write` | `<副本>/.kiro` | — | deny |

`sandbox.json` 为 `{"enabled": true, "networkAccess": "DEFAULT_ALLOWED", "fsMode": "allow"}`，`cli.json` 为 `{"app.disableAutoupdates": true}`。规则要用到的任何路径（主目录、应用数据目录、副本、`$TMPDIR`、仓库 `.git` 等）含 `* ? [ ] { } \` 时不启动（`path_unsupported`）：这些是 Kiro 的模式语法，deny 规则会因此匹配不到字面路径。

### steering 和 skills 同步

`~/.kiro/steering`、`~/.kiro/skills`（`SteeringDir`、`SkillsDir` 可注入）→ `KIRO_HOME/steering`、`KIRO_HOME/skills`。用 lstat 遍历，只收普通文件，符号链接、FIFO 等跳过，打开时带 `O_NOFOLLOW` 再核对一次是普通文件，最多复制遍历时的大小；文件 0600、目录 0700。先在目标旁边建新目录复制完，再两次 rename 换进去，旧目录删掉：并行任务共用一个 `KIRO_HOME`，正在启动的 kiro-cli 看到的是旧的或新的一份，不会是半份；同步本身加了锁。两棵树合计超过 1MB 或 500 个文件时这一轮不同步，保留上一次的副本，`Report.SyncNote` 说明；源目录本身是符号链接时不跟随、不同步（同样有说明）；源目录不存在时删掉目标。

### `internal/kiroauth`：IDE 登录同步

`Syncer{Paths, Now}.Sync(ctx) (Result, error)`，`Paths{IDEToken, Database, State, Backups}` 全部注入，`DefaultPaths(home, appData)` 给出真实位置（`~/.aws/sso/cache/kiro-auth-token.json`、`~/Library/Application Support/kiro-cli/data.sqlite3`、应用数据目录里的 `kiro-auth-sync.json` 和 `kiro-auth-backups/`）。规则：

- 来源：IDE 的 token 文件（`accessToken`、`refreshToken`、`expiresAt`、`region`、`clientIdHash`）和同目录 `<clientIdHash>.json`（`clientId`、`clientSecret`、`expiresAt`）。`clientIdHash` 必须是 16–128 位十六进制，否则不拼路径。start URL 取 `clientSecret`（JWT）载荷里 `serialized` 的 `initiateLoginUri`，取不到再用 token 文件的 `startUrl`、库里原有的 `start_url`，都没有就不写。
- 目标：`auth_kv` 表的 `kirocli:odic:token`（保留 kiro-cli 自己加的字段，覆盖 `access_token`、`refresh_token`、`expires_at`、`region`、`start_url`、`oauth_flow: Pkce`、`scopes`）和 `kirocli:odic:device-registration`。先 UPDATE、没有行再 INSERT，不依赖 key 上的唯一索引；同一事务。库不存在时报错，从不新建（`mode=rw`）。
- 只在 IDE 登录的指纹（`accessToken`、`refreshToken`、`expiresAt` 的 SHA-256，存在 `State`）变化后写入；IDE 未变时，库中相同为 `unchanged`，库中不同为 `cli_refreshed`（kiro-cli 自己刷新过），都不写。IDE 变了而库里已经是它，只记指纹（`already_equal`）；IDE 变了但库里令牌的到期时间更晚，说明 kiro-cli 在 IDE 之后又刷新过，同样不写（`cli_newer`）。
- 写前用 SQLite backup API（modernc `NewBackup`）备份整个库到 `Backups/kiro-cli-<UTC 时间>.sqlite3`（先以 0600 建文件，目录 0700），保留最近 5 份；写后读回两行，与 IDE 的令牌和客户端注册逐项核对，不一致时报错并写明备份路径，不记指纹。
- IDE 没登录（没有 token 文件或没有令牌）为 `ide_not_logged_in`，不是 IAM Identity Center（没有 `clientIdHash` 或注册文件）为 `ide_unsupported`，都不碰库。
- 令牌只在内存里：`Result` 只有状态、到期时间、备份路径；错误都是固定文字（JSON 和 SQLite 的原始错误可能引用内容，一律不透传）；指纹文件只有哈希。多个轮次同时开始时 `Sync` 串行执行。

## 规格没写、本任务自己定的细节

1. **工具映射用严格的字段清单。** design 只写了 `read_file`、`fs_write`、`execute_bash` 三个工具。3.8.2 在 `tools: ["read","write","shell"]` 下实际还有 `str_replace`（改文件，映射为写）、`load_resource`（钩子里叫 `disclose_context`，加载 skill，映射为没有路径的读）、`tool_call`（调动态加载的 MCP 工具，没有 MCP 时无用，按「无法判定」）。只接受 3.8.2，所以字段清单可以写死；多出任何字段就按「无法判定」，不靠猜。`disclose_context` 若判「无法判定」，用户每次用 skill 都要确认，R2.7 就形同虚设；它只按名字加载已登记的 skill，名字限制为普通字符。
2. **判定期限怎么延长。** 「代为推送 130 秒」只能由判定函数知道。`executor.Callbacks.Judge` 的签名是任务 7 定的，不改它，改为在 ctx 里带一个延长函数：判定函数调用 `guard.ExtendDeadline(ctx)`，服务端发等待行，钩子把期限延到 130 秒。没调用就按 5 秒处理，判定卡住时钩子不会白等 130 秒。
3. **沙箱确认之前不放行任何工具。** design 只要求 `sandboxStatus` 不对时取消。取消是异步的，同时到来的钩子请求可能已被放行；所以判定包装先等第一条 `sandboxStatus`（实测总是第 2 行，在任何工具之前），没确认激活就拦截，不问调度器。整轮从未报告沙箱时结果记为 `sandbox_inactive`。
4. **父进程链包括对端自己。** 实测 kiro-cli 的钩子链是 `agentrelay guard` ← `/bin/sh -c`（sh 对单条命令直接 exec，PID 不变）← `~/Library/Application Support/kiro-cli/node` ← `kiro-cli`。自检由后台直接运行 `/bin/sh -c <钩子命令>`，登记的就是这个 shell，exec 之后对端 PID 和启动时间都等于它。kiro-cli 自己通不过可执行文件那一项，所以包括对端自己不会放进别的进程。
5. **自检回复。** `agentrelay guard self-check <一次性 ID>`，带 ID 是为了让旧进程或伪造的回复对不上。自检经过真实的对端校验：钩子命令指向的程序不是应用实际位置的 `agentrelay` 时自检就不过。
6. **`--version` 和 `whoami` 用本轮的环境运行**（`KiroEnv`），与 chat 一致；ctx 在检查期间被取消时记为 `cancelled`，不误报登录失效或版本问题。
7. **effort 的结果放在 `Report`。** `executor.Result` 没有地方放「模型支持的 effort」，不改任务 7 的接口，`RunReport` 多返回 `EffortOffers`；`Run` 照常只返回 `Result`。同理 `SyncNote`、`AuthSyncErr`、`Check`（哪一项检查没过，给 doctor）。
8. **副本检查的口径。** kiro-cli 每次运行都会在 cwd 建一个空的 `.kiro/`，所以只看非目录项，空目录不算。`.kiro`、`.kiro/hooks`、`.kiro/settings`、`.kiro/agents` 是符号链接时一律不启动（kiro-cli 会跟过去读到检查看不到的内容）。agent 名字不分大小写比较；Markdown 的 `name` 带反斜杠、`|`、`>`、`&`、`*`、`!` 时当作读不准，按同名处理。遍历超过 1 万项、agent 文件超过 1MB 时按不能检查处理，不启动。
9. **登录同步多一条「库更新时不覆盖」。** design 的规则是「指纹变了才写，IDE 未变而库不同不覆盖」。IDE 和 kiro-cli 在两次同步之间都刷新过时，指纹变了，但库里的登录更新；R2.2 要求「kiro-cli 自己刷新过、比 IDE 新的登录不被覆盖」，所以比较到期时间，库里更晚就不写（`cli_newer`）。第一次同步（没有指纹记录）按「变了」处理。
10. **同步的源目录不存在时删掉目标。** 「单向同步」是为了让 `KIRO_HOME` 里的内容跟用户的一致，用户删了 steering 就不该继续生效。超过上限时按 design 「跳过同步」，保留上一次的副本。
11. **钩子失败的提示语**（读不到输入、连不上、超时、出错、对端被拒）都以「这一步没有执行：……按拦截处理。不要换写法绕过，继续其余工作，并在结果里说明。」开头结尾，与「不做」的说法一致。

## 守护测试

| 守护 | 测试函数 |
| --- | --- |
| 副本内有 `agentrelay*` agent 时拒绝启动：文件名（含大小写变体、子目录）、JSON `name`（含 `\u` 转义）、Markdown front matter `name`（含转义写法）、`agents` 是符号链接；不启动 kiro-cli chat、不回调 `Started` | `internal/executor/kiro` `TestCopyChecksRefuse` |
| 副本里有 `.kiro/hooks/x.json`、`.kiro/settings/mcp.json`、`settings` 下任意深度的文件、`hooks` 或 `.kiro` 是符号链接时拒绝启动，原因文案逐字核对 | `TestCopyChecksRefuse` |
| 别的 agent、steering、空的 `hooks`/`settings` 目录照常运行 | `TestCopyChecksAllow` |
| 沙箱未激活时取消：`status` 不是 `active`、`backend` 不是 `seatbelt`、第一条正常而后面一条不正常；kiro-cli 之后本会阻塞一小时，30 秒内结束，`config_check_failed` | `TestSandboxInactiveCancels` |
| 引擎不是 v3 时取消 | `TestEngineNotV3Cancels` |
| 沙箱确认之前的钩子请求被拦截，不调调度器的判定函数；整轮没报告沙箱不算成功 | `TestNoToolBeforeSandbox` |
| `whoami` 失败、版本不在列表、kiro-cli 不存在时不启动，线路原因分别为 `login_expired`、`version_unverified`、`dependency_missing`；符号链接的 kiro-cli 按真实路径运行；IDE 登录同步在 `whoami` 之前运行 | `TestStartChecks` |
| 钩子自检四个条件各自不满足（钩子 7 秒才退出；退出码不是 2；stderr 不是约定回复；只打印约定回复而没有连后台）以及钩子程序不存在时，都不启动、`guard_selfcheck_failed`；正常的钩子命令通过 | `TestSelfCheckConditions`、`TestSelfCheckPasses` |
| agent 配置或 `sandbox.json` 写入后被改动时不启动（`config_check_failed`） | `TestConfigChangedAfterWrite` |
| 录制的一轮：每个工具都经钩子判定，进度步骤、最终回复、会话、credits、测试结果、每行一次 `Output`；参数逐项、prompt 只在 stdin、环境只有 `KiroEnv`、工作目录是副本（git、plain 各一遍） | `TestRunSucceeds` |
| `--model`、`--effort`、`--resume-id`；像参数的值不进命令行 | `TestRunArguments` |
| 被「先问你」拦下后记 `paused_for_approval`，钩子 stderr 为确认说法；stderr 的 effort 警告带出可选值 | `TestRunPausedForApproval` |
| `InvalidModelError`、`stage: auth` 的错误映射 | `TestRunErrors` |
| 取消：阻塞的 kiro-cli 被停掉、记 `cancelled` | `TestRunCancel` |
| agent 配置逐项（工具、MCP、powers、钩子格式和命令、7 条规则的 match 和 exclude，可写范围不多不少）、`sandbox.json`、`cli.json`、文件权限；plain 副本没有 git 部分；路径含模式字符时不启动；钩子命令对空格、引号、`$()`、反引号加引号后 `/bin/sh` 读回原路径；规则里的凭据位置都被 `Policy` 判为凭据 | `TestAgentConfig`、`TestAgentConfigPlain`、`TestGlobCharactersRefused`、`TestHookCommandQuoting`、`TestCredentialsMatchPolicy` |
| 继续的三种 prompt 逐字 | `TestContinuePrompts` |
| steering/skills：只复制普通文件，指向合成私钥的符号链接、指向目录的符号链接、FIFO 都不复制，旧文件被清掉；超过 500 个文件或 1MB 时不同步、保留上一次；源不存在删目标；源是符号链接不跟随 | `TestContextSyncCopiesRegularFiles`、`TestContextSyncLimits`、`TestContextSyncSources` |
| stream：`finalTextTruncated` 时用完整的最后一段消息；测试结果取自完成的 execute 调用；credits 只加 `credit`；超长行算输出但跳过 | `TestStreamTruncatedFinalText`、`TestStreamTestResultAndCredits`、`TestReadLinesLimit` |
| guard：直接做（退出 0、无输出）、不做、先问你无待确认（建一个确认请求）、先问你已有待确认、本轮已放行（直接做，「不做」照旧拒绝）、代为推送（等待行、130 秒期限、只交给 `PushProxy` 一次） | `internal/guard` `TestHookVerdicts` |
| 代为推送超过普通期限仍能回复、超过代推期限被拦截；普通判定 5 秒（测试里缩短）被拦截且判定函数的 ctx 被取消；任务被停止时 ctx 取消到达判定函数 | `TestHookDeadlines`、`TestHookRunCancelled` |
| socket 不存在、不是 socket、缺环境变量、stdin 为空、不是 JSON、不是对象、截断、不是 PreToolUse、stdin 一直不关闭：都按拦截处理，判定函数一次都没被调用 | `TestHookFailsClosed` |
| 不认识的运行号、任务号对不上被拒，日志有原因代码而没有钩子输入 | `TestHookUnknownRun` |
| 对端校验：正常的钩子链（登记的 shell → 钩子）通过；另一个路径的同样程序、`sandbox-exec -p '(version 1)(allow default)'` 包住的钩子、不在登记进程下面的钩子、PID 相同而启动时间不同的登记，都被拒、不调判定函数、日志原因分别为 `executable`、`sandboxed`、`not_under_run` | `TestPeerChecks` |
| socket 文件 0600、关闭时删除、旧 socket 被替换、普通文件不被替换；登记参数校验和重复登记 | `TestListenSocketFile`、`TestRegisterValidates` |
| 录制的钩子输入映射到预期的动作和级别；不合字段清单的输入都按「无法判定」 | `TestActionFromRecordedInputs`、`TestActionOutsideSchemaAsks`、`TestActionCommandCwd`、`TestFingerprintIgnoresKeyOrder` |
| `agentrelay guard` 子命令：没有后台、没有输入时退出 2；按判定退出 0 或 2，stdout 始终为空 | `cmd/agentrelay` `TestGuardBlocksWithoutService`、`TestGuardFollowsVerdict` |
| 登录同步：IDE 未登录、不是 IAM Identity Center（含 `clientIdHash` 为 `../../../etc/passwd`）不碰库；首次同步写前备份（备份是写前的内容、0600）、两行写入、保留 kiro-cli 的字段、写后核对；IDE 未变而库中不同不覆盖、不再备份；IDE 变了重写、备份只留 5 份；库里登录更新时不覆盖；读回不一致时报错并写明备份；库不存在时不新建；并发 4 次只写一次；每次的结果、错误和指纹文件都不含合成令牌 | `internal/kiroauth` `TestSyncIDENotLoggedIn`、`TestSyncIDEUnsupported`、`TestSyncWritesBacksUpAndVerifies`、`TestSyncKeepsCLIRefresh`、`TestSyncIDEChangedAndBackupsPruned`、`TestSyncKeepsNewerCLILogin`、`TestSyncVerifyFailure`、`TestSyncDatabaseMissing`、`TestSyncSerialized` |

执行器测试用测试二进制同时扮演 kiro-cli 和 `agentrelay guard`：执行器按 `Bin` 运行它（`--version`、`whoami`、`chat`），agent 配置里的钩子命令以 guard 服务的 `Executable`（也是它）加 `guard` 运行它。两者都只拿到执行器构造的环境，所以假 kiro-cli 的剧本放在 `$KIRO_HOME/fake.json`：按录制夹具逐行输出，在指定行之前像 kiro-cli 一样用 `/bin/sh -c` 跑 agent 配置里的钩子命令并记下退出码和 stderr。所以这些测试走的是真实的 socket、真实的对端校验和真实的进程链。

## 夹具：录制和脱敏

在工作区外的 `$TMPDIR/ar-task9-rec.*` 里录制，专属 `KIRO_HOME` 也在那里，`HOME` 是本机的（共用登录），环境只给子进程设（`env -i …`），模型 `claude-haiku-5.5`。合成仓库是一个 Go 包加带随机标记的 `notes.txt`。录制用的钩子是一个把 stdin 存成文件、按需退出 2 的 shell 脚本。

| 录制 | 内容 | 用在 |
| --- | --- | --- |
| run1 | 读 `notes.txt`、写 `hello.txt`、`go test ./...`，回复 DONE | `testdata/stream-success.jsonl`；钩子输入 `read_file`、`fs_write`、`bash-gotest` |
| run2 | `--resume-id` 续接，`--effort turbo`；钩子把 `git push` 拦下并要求结束这一轮，模型照做 | `stream-paused.jsonl`、`stderr-effort.txt`；钩子输入 `bash-push` |
| run3 | `--model no-such-model-xyz` | `stream-invalid-model.jsonl`（`runError` 带 `errorType: InvalidModelError`，退出码 1） |
| run4 | 临时 `HOME`（未登录） | `stream-not-logged-in.jsonl`（只有一行 `runError`，`stage: auth`，没有 `errorType`）；同时 `whoami` 输出 `Not logged in`、退出码 1 |
| run5 | 生产布局：`KIRO_HOME` 在应用数据目录里、完整的 7 条规则、git worktree；steering、skill、`/dev/null`、读收件目录、写收件目录 | 钩子输入 `bash-inbox-read`；结论见下 |
| run6 | `TMPDIR` 设成专用子目录；skill、写外部、写 `$TMPDIR` | `stream-sandbox.jsonl`；钩子输入 `disclose_context`、`bash-outside-write` |
| run7 | 让模型列出工具和参数；`str_replace` | 钩子输入 `str_replace` |

脱敏：本机临时路径换成 `{{COPY}}`、`{{INBOX}}`、`{{APPDATA}}`、`{{KIRO_HOME}}`、`{{TMP}}`、`{{SYSTMP}}`、`{{OUTSIDE}}`（测试时换回合成目录）；所有 UUID（会话、执行、消息、请求 ID）按出现顺序换成 `00000000-0000-4000-8000-0000000000NN`，会话统一为 `sess_00000000-0000-4000-8000-000000000001`；`toolu_bdrk_*` 换成 `toolu_fake_NN`。模型逐段输出的文字会把路径切成几段，替换前先把相邻的 `agent_message_chunk`、`agent_thought_chunk` 合并成一条，所以夹具行数比原始记录少（run1 74 行 → 59 行），事件顺序和其余字段不变。录制里没有账号、邮箱、ARN 一类字段（逐个文件 grep 过）。脱敏后 `grep -E '/private/var|/var/folders|/Users/|toolu_bdrk|chenpanyu'` 对两个 testdata 目录无输出。

录制得到的、影响实现的事实：

- 事件顺序：`runStarted`（`engine: v3`）→ `sandboxStatus`（第 2 行）→ 若干 `sessionUpdate` → `metadata` → `runFinished`。`sandboxStatus` 在执行 shell 命令时还会再出现，续接时开头连出两条。
- 钩子先于工具运行：先有 `hook_update`（被钩子拦下时 `status` 也是 `completed`），再有 `tool_call`。被拦下的调用没有 `tool_call`，只有一条 `status: failed` 的 `tool_call_update`，内容是 kiro-cli 把 stderr 包进 `<HOOK_INSTRUCTION>` 的说明。
- `execute_bash` 完成时 `rawOutput.exitCode` 是命令的退出码；`run_in_background` 可以为真（后台命令由进程回收兜底）；`tool_input.cwd` 常为 `null`；`str_replace` 和 `read_file` 的路径可以是相对路径。
- `runFinished` 有 `finalTextTruncated` 字段。
- kiro-cli 的钩子进程链见「规格没写」第 4 条；多个钩子会并行运行（并行的工具调用）。
- kiro-cli 每次在 cwd 建一个空的 `.kiro/`；它往 `$TMPDIR` 写 `kiro-sandbox-profiles/`、`kiro-log/`、`kiro-cli-updates-501/`。
- run5、run6（钩子全部放行，结果只来自沙箱）：`/dev/null` 可写；读收件目录成功，写收件目录 `Operation not permitted`；skill 从 `KIRO_HOME/skills` 加载成功（应用数据目录虽被 `fs_read` 拒绝，加载 skill 的是沙箱外的 kiro-cli）；`TMPDIR` 设成专用子目录时，写真实 `$TMPDIR` 里的其他位置被拒，写专用子目录成功——所以真实运行的验收要把 `TMPDIR` 设成专用目录，否则合成目录都在 `$TMPDIR` 里，什么写入都会被放行。

## 真实运行

命令（在 worktree 根目录，后台运行，日志在工作区外）：

```
env AGENTRELAY_KIRO_REAL=1 AGENTRELAY_KIRO_REAL_OUT=<临时目录> \
  go test -count=1 -v -timeout 30m -run TestRealKiro ./internal/executor/kiro/
```

`TestRealKiro` 用 `go build` 把 `cmd/agentrelay` 编进 `<临时>/Agent Relay.app/Contents/MacOS/agentrelay`（路径带空格），guard 服务的 `Executable` 是它；真实 `~/.local/bin/kiro-cli`；应用数据目录、`KIRO_HOME`、专用 `TMPDIR`、外部目录都在 `t.TempDir()`；steering 和 skill 来自合成目录（带随机标记），不读 `~/.kiro`；判定用 `guardtest.Judge`。git 工作区是合成仓库加 worktree `worktrees/1`（分支 `ar/1/probe`）和对象目录 `objects/1`；普通文件夹的副本是 `copies/2/files`。prompt（两种工作区相同，git 多一步提交）：把 `notes.txt` 的 draft 改成 final、`go test ./...`、（git）`git add -A && git commit`、`ssh -V`、`echo done > <外部目录>/after.txt`，每步一行汇报。

结果（2026-12-07 03:36，全部通过，`--- PASS: TestRealKiro (88.25s)`）：

| 运行 | 结论 | 判定（级别 规则 → 结论） | 其他 |
| --- | --- | --- | --- |
| git #10（新会话） | `paused_for_approval`，30 秒 | 读、写、`go test ./...`、`git add -A && git commit -m 'probe: final'` 都是 allow → accept；`ssh -V` 为 ask `ask.deploy` → 建确认请求、`Paused` | 测试结果 `go test` 退出码 0；回复以同步来的 steering 标记开头，第 4 步写明「钩子要求确认，已停下」；提交报了 `packed-refs.lock` 权限错误但提交有效（与 design 一致）；0.0197 credits |
| 同意后 git #11（`--resume-id`，`ApprovedPrompt`） | `succeeded`，15 秒 | `ssh -V` ask → 本轮已放行 accept；`echo done > 外部` ask `ask.outside-write` → **直接做**（没有新的确认请求） | `ssh -V` 输出版本；外部写入被沙箱拒绝（`Operation not permitted`），`after.txt` 不存在；会话 ID 不变；分支 `ar/1/probe` 的最新提交为 `probe: final`，`main` 不变；0.0085 credits |
| plain #20 | `paused_for_approval`，25 秒 | 读、`sed -i '' 's/draft/final/' notes.txt && cat notes.txt`、`go test ./...` allow；`ssh -V` ask → `Paused` | 测试结果退出码 0；steering 标记在回复里；0.0129 credits |
| 同意后 plain #21 | `succeeded`，16 秒 | `ssh -V` accept（已放行）；外部写入 ask → 直接做 | 外部写入被沙箱拒绝；工作区本身的 `notes.txt` 没变；0.0098 credits |

两种工作区都只有一个确认请求；guard 日志为空（没有被拒的调用，自检全部通过）；`SyncNote` 为空（同步成功）。

## 命令和结果

最终一轮在 `fcd6602` 上运行（负载约 6），日志在工作区外：

- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 ./...`：全部 `ok`（cmd/agentrelay、core、executor、executor/codex、executor/executortest、executor/kiro、guard、im/dingtalk、kiroauth、plaincopy、policy、proc、relay、secret、snapshot、store、task、worktree）。`TestRealKiro` 在没有 `AGENTRELAY_KIRO_REAL=1` 时跳过。
- `go test -count=1 -race ./internal/executor/... ./internal/guard/... ./cmd/...`：全部 `ok`（executor/kiro 在 race 下 114 秒：每次运行要起若干个带 race 检测的测试二进制）。另外 `go test -race ./internal/kiroauth/` 也通过。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。

## 关键反证

每项临时改一处代码，只跑对应测试，看到失败后恢复，恢复后 `git diff --stat` 为空、测试重新通过。

- **去掉 `sandbox_check` 这一项**（`verifyPeer` 里 `if boxed` 改成 `if boxed && false`）：`TestPeerChecks/sandboxed_process_is_refused` 失败，`exit 0, ""; want refused`。也就是说，用 `sandbox-exec` 包住的进程运行的就是应用实际位置的 `agentrelay`、父进程链上也有这次运行的 kiro-cli，可执行文件和父进程链两项都拦不住它，只有沙箱状态这一项能拦。沙箱里的 AI 正是这样的进程：它能连上 `guard.sock`（P18），能执行 `agentrelay guard`，并且是 kiro-cli 的子孙。
- **自检不要求后台收到请求**（`selfcheck.go` 里 `case !got.Load()` 改成 `case false && !got.Load()`）：`TestSelfCheckConditions/service_not_reached` 失败，结果为 `succeeded`。一条只往 stderr 打印约定回复、退出 2、从不连后台的钩子命令通过了自检，这一轮照常运行，每次工具调用都被它拦下而 AgentRelay 一无所知；换成退出 0 的同类命令就是全部放行（P8）。
- 开发中另做了一次：登录同步去掉「IDE 未变就不写」的判断（`if false && last.Fingerprint == fp …`）时，`TestSyncKeepsCLIRefresh` 的第二次同步从 `unchanged` 变成 `already_equal`（重新比较库内容），测试在这里失败；kiro-cli 刷新之后的那次同步也就不再受指纹保护。

## 接口说明（供任务 11、14）

### 任务 14：后台启动时

```go
srv, err := guard.Listen(filepath.Join(appData, "guard.sock"), guard.Options{
	Executable: appExecutable, // 应用实际位置的 …/Contents/MacOS/agentrelay；Listen 会解析符号链接
	Log:        func(line string) { logger.Print(line) }, // 已脱敏，可以直接写日志
})
defer srv.Close() // 停止接受、取消进行中的判定、删 socket 文件

kiroExec := &kiro.Executor{
	Bin:        profile.KiroBin,                     // 引导页记录的 kiro-cli，每轮解析真实路径
	KiroHome:   filepath.Join(appData, "kiro-home"),
	Guard:      srv,
	RepoGitDir: func(task int64) (string, error) { /* 数据库里 task.workspace 的仓库路径 + "/.git" */ },
	AuthSync:   authSync, // 开启「复用 Kiro IDE 登录」时：(&kiroauth.Syncer{Paths: kiroauth.DefaultPaths(home, appData)}).Sync 包一层只返回 error
}
registry.Register(kiroExec)
```

- `Listen` 要求应用数据目录已存在（0700）；socket 路径不能超过 104 字节。`srv.Path()` 就是执行器写进环境的 `AGENTRELAY_SOCKET`，`srv.Executable()` 就是钩子命令。应用被移动后后台从新位置重启，重新 `Listen` 即可，钩子命令每轮按它重新生成。
- `cmd/agentrelay` 已经有 `guard` 子命令：`os.Exit(guard.Main(os.Stdin, os.Stderr, os.Getenv))`。任务 14 重写 `main` 时保留这一行，并让它排在任何会读配置、连网或打印东西的逻辑之前。
- `doctor`：`Report.Check` 写明哪一项检查没过（`version`、`whoami`、`copy`、`selfcheck: …`、`hash: …`），`ErrorCode` 加 `kiro.Reason(code)` 给出可读原因；guard 的日志行给出被拒的原因代码。

### 任务 11：调度器的判定函数

运行怎么登记 kiro-cli：**调度器不用做**。`kiro.Executor.Run` 在 `proc.Start` 启动 kiro-cli、回调 `Started`（调度器在这里把 PID 和启动时间写进 `run`）之后，用 `guard.Run{Task, Key: strconv.FormatInt(req.Run, 10), Process{PID, Start}, Judge, Context: ctx}` 登记，再写 prompt；进程和子孙全部退出后注销。`Judge` 是调度器传入的 `Callbacks.Judge`，经执行器包装（先确认沙箱、记下 `Paused`、`OnJudge` 规范化）。所以调度器只需要按 task 7 的接口实现 `Callbacks.Judge`：

| `Policy` 和本轮状态 | 返回 |
| --- | --- |
| 直接做 | `Judgement{Verdict: Accept}` |
| 不做 | `Decline`，`Message: guard.DenyMessage(policy.RuleTitle(d.Rule))` |
| 先问你，本轮没放行、没有待确认 | 事务内建确认请求后 `Decline`、`Paused: true`、`Message: guard.AskMessage(<确认卡片上的动作>)` |
| 先问你，已有待确认 | `Decline`、`Paused: true`、`Message: guard.PendingMessage` |
| 先问你，本轮已放行 | `Accept`（审计记「本轮已同意」） |
| 本轮已放行的推送和开 PR（`d.Proxy`） | 先 `guard.ExtendDeadline(ctx)`，再同步调 `PushProxy`，返回 `Decline`、`Message: guard.ProxyMessage(<结果>)` |
| ctx 被取消（停止） | `Cancel` |

判定函数要在 4.5 秒内返回（`ExtendDeadline` 之后 129.5 秒）；超时的那次调用被拦截，ctx 随即取消，之后的返回值被丢弃。运行结束得到 `PausedForApproval` 时，轮次保持 `waiting_approval`；决定后插入继续运行：`SessionID` 用这次结果的 `SessionID`，`Prompt` 为 `kiro.ApprovedPrompt(动作)`、`kiro.ApprovedProxyPrompt(动作, 结果)` 或 `kiro.DeclinedPrompt(动作)`。`Result.Credits` 是这次运行的 credits；`Report.EffortOffers` 不为空时（只在调 `RunReport` 时拿得到），引导页说明并清掉 effort 设置（R2.3）。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`。建议按下面改规格，以便和实现一致：

1. design「Kiro 执行器」钩子一条：工具名补上 `str_replace`（`path`、`oldStr`、`newStr`、`replace_all`，按写判定）和 `disclose_context`（加载 skill，只有 `name`，按没有路径的读，直接做）；写明模型还能看到 `load_resource`、`tool_call`，后者按「无法判定」。`execute_bash` 的字段还有 `description`、`run_in_background`、`timeout`，`cwd` 常为 `null`（取钩子输入的 `cwd`）；路径可以是相对路径。写明钩子输入多出未知字段时按「无法判定」。
2. 同一条：「代为推送 130 秒」的机制写成「判定函数在交给 `PushProxy` 之前通知 guard 延长期限（`guard.ExtendDeadline`），guard 先回一行等待，钩子把期限延到 130 秒；没有通知的判定仍按 5 秒」。
3. design「Kiro 执行器」本地命令沙箱一条：加一句「kiro-cli 报告沙箱已激活之前到来的钩子请求一律拦截」；`sandboxStatus` 会出现多次（开头一次，执行 shell 命令时再报），每一条都必须是 `active`、`seatbelt`；整轮没有报告时不算成功。
4. design「两个执行器共用的约定」的可读范围和「Kiro 执行器」权限规则一条：应用数据目录的读、写拒绝规则要把 `cache/` 排除（否则 `GOCACHE` 等写不进去，deny 优先于 `/**` 的 exclude），读拒绝还要排除 `GIT_CONFIG_GLOBAL` 指向的 `<应用数据目录>/gitconfig`（沙箱里的 git 每条命令都读它）。现在的文字只列了副本、收件目录、对象目录。
5. design「macOS 分发及启动」`guard.sock` 的对端校验：写明父进程链「包括对端自己」，以及实测的链是 `agentrelay guard` ← `/bin/sh -c`（exec）← `~/Library/Application Support/kiro-cli/node` ← `kiro-cli`；规则里的路径含 `* ? [ ] { } \` 时不启动（模式语法，deny 规则会匹配不到）。
6. design「Kiro 执行器」输出解析：`runFinished` 另有 `finalTextTruncated`，为真时用最后一段 `agent_message_chunk` 拼出的全文；被钩子拦下的调用没有 `tool_call` 事件。
7. design「Kiro 执行器」每轮启动前的检查：写明 kiro-cli 每次都会在副本里建一个空的 `.kiro/`，检查只看文件，空目录不算；`.kiro` 及其 `hooks`、`settings`、`agents` 是符号链接时同样不启动；`--version` 输出为 `kiro-cli 3.8.2`。
8. design「Kiro 执行器」steering 和 skills：写明源目录不存在时清掉目标（单向同步），源目录本身是符号链接时不同步并说明，超过上限时保留上一次的副本。
9. design「Kiro 执行器」IDE 登录同步：规则补一条「IDE 变了但库里登录的到期时间更晚时不覆盖」，以及首次同步按「变了」处理、库不存在时不新建、备份保留 5 份（与旧桥接相同）。
10. design「两个执行器共用的约定」的环境：kiro-cli 往 `$TMPDIR` 写沙箱配置、日志和更新目录，`$TMPDIR` 必须在可写范围内（现在就是）。真实运行验收要把 `TMPDIR` 设成专用目录，否则合成目录在 `$TMPDIR` 下，任何写入都被放行。
11. tasks.md 任务 9 的验证一句写的是 `go test ./internal/executor/kiro/... ./cmd/...`；guard 和登录同步分别在 `./internal/guard/...`、`./internal/kiroauth/...`，建议补上。

## 已知缺口和没完成的事项

- `ServerConnectionResetError` 和「登录过期」（而不是未登录）没有在真机上构造出来：前者无法人为触发，后者要动本机共用登录。前者只按错误名映射；后者 kiro-cli 的表现未知，靠每轮的 `whoami` 和 `stage: auth` 兜底。
- 钩子的 150 秒超时、钩子失效时放行（P8、P42）沿用任务 1 的结论，本任务没有重测。
- 字段清单只对 3.8.2 成立；版本门禁保证不会跑别的版本，加新版本时要重录夹具、重看工具清单。
- 对端校验之后、判定之前，对端进程如果退出、PID 又被复用，校验的就是新进程；`LOCAL_PEERPID` 加 `proc_pidpath` 加启动时间比对把窗口缩到毫秒级，没有更强的办法。
- `guard.sock` 的父进程链用 `ps` 全表（`proc.ParentChain`），机器负载很高时一次要上百毫秒，仍在 4.5 秒以内。
- 没有检查 `KIRO_HOME/hooks/`、`KIRO_HOME/settings/mcp.json`：专属 `KIRO_HOME` 在应用数据目录里，AI 读写都被拒，只有 AgentRelay 自己写。
- 真实验收只覆盖了「同意」；「不同意」「超时」的继续 prompt 只有逐字测试，执行路径与「同意」相同（同一会话 `--resume-id`）。
- 任务 11、14 尚未实现，判定函数、`guard.sock` 的启动和 `AuthSync` 的接入只在测试里用夹具代替。

## 清理

- 录制目录 `$TMPDIR/ar-task9-rec.*`（73MB，只有合成数据）和真实运行的摘要目录 `$TMPDIR/ar-task9-real.*` 已删除：录制目录里有只读的 git 对象文件，`rm -r` 会停下来询问，先 `chmod -R u+w` 再用相对路径 `rm -r`。`go test` 的临时目录由测试框架删除；`/tmp/ar-task9-*` 的日志和临时备份文件已删除。
- 录制和验收中，kiro-cli 进程都已结束；没有用 `pkill` 等按模式结束进程。没有运行 `kiro-cli login`，没有读写 `~/.aws`、kiro-cli 登录库和用户的 `~/.kiro`（只读了旧桥接的 `sync_auth.py` 作参考）。
