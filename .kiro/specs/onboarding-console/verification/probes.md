# 实测记录（P44–P51）

2026-12-11，本机 macOS，Lark 国际版。测试应用是本人另建的企业自建应用（`cli_ab9a…`，不是旧桥接在用的那个）。探测程序放在仓库外（`/tmp/ar-probe`），直接读工作区外的凭据文件，输出里不带 Secret 和 token。SDK 版本 `oapi-sdk-go/v3 v3.14.0`。

## P44 扫码「链接失效」

现象：手机 Lark 扫码后提示「链接已经失效」。

对比了五种出码方式，本人用手机逐个扫：

| 码 | begin 的域名 | 二维码里的地址 | 结果 |
| --- | --- | --- | --- |
| A | `accounts.larksuite.com` | 接口返回的 `open.larksuite.com/page/launcher?user_code=…` + SDK 参数（名字、addons、createOnly） | 链接已经失效 |
| B | `accounts.larksuite.com` | 接口返回的原样地址，不加任何参数 | 链接已经失效 |
| C | `accounts.feishu.cn`（SDK 默认） | `open.feishu.cn/page/launcher?…` + SDK 参数 | 不支持访问 |
| D | `accounts.feishu.cn` | `open.larksuite.com/page/cli?user_code=…&lpv=…&ocv=…&from=cli` | 能打开创建页 |
| E | `accounts.feishu.cn` | `open.larksuite.com/page/cli?…` + SDK 参数 | 能打开创建页 |

原因：Lark 国际版的 `/page/launcher` 打不开（不带参数也一样，和预填内容无关）；飞书域名的页面不让 Lark 账号访问。Lark 官方命令行工具 lark-cli（1.0.100，`internal/auth/app_registration.go`）的做法是：begin 总在飞书域名，二维码自己拼 `<open 域名>/page/cli?user_code=…`，轮询到 `tenant_brand` 是 lark 时切到 Lark 域名再轮询。D、E 就是照这个做的。

`/page/cli` 页的样子（E，截图在本人手机上）：

- 标题「创建 Lark CLI 应用」，名字默认「<本人名字>的Lark CLI」，可以改；头像 6 选 1。SDK 的 `name`、`desc` 预填**不生效**。
- 「创建后，自动完成所有配置」展开是 lark-cli 的模板，应用身份权限 30 多项，包括我们要的「读取用户发给机器人的单聊消息」「以应用的身份发消息」「获取与上传图片或文件资源」，还有「管理应用自身资源」（可能就是 `application:application:self_manage`，见 P47）和机器人菜单、云文档、群管理等我们用不到的；用户身份权限一项「持续访问已授权的数据」。「添加事件与回调」部分截图没截到。

凭据只经过 Lark 域名：飞书域名只做 begin 和切换前的轮询，交换的是一次性设备码；`client_secret` 在切到 Lark 域名之后才返回。

结论（本人 2026-12-11 选定）：第 ② 屏默认扫码，二维码按 E 的做法出。页面写着「Lark CLI」要在我们的页面上说明。

## P45 扫码人 open_id 和发消息的人

没测：本人不想再建一个应用。代码按两种情况都处理（对得上时只在 Lark 上点「是我」；对不上时电脑和 Lark 两边都要点）。

## P46 扫码建的应用带不带 `card.action.trigger` 和 `im:resource`

部分：`im:resource` 对应的「获取与上传图片或文件资源」在模板里。事件和回调没看到，没建应用所以也没法查。代码上：扫码建好后用 `application/v6/scopes` 查权限；按钮回调收不收得到只有第 ③ 屏点按钮时才知道，收不到时按原设计退回回复确认。

## P47 用应用凭据能查到哪些配置

用测试应用的 `tenant_access_token` 逐个调：

| 要查的 | 接口 | 结果 |
| --- | --- | --- |
| 凭据对不对 | `auth/v3/tenant_access_token/internal` | 能查 |
| 机器人能力 | `GET bot/v3/info` | 能查：`activate_status`、`app_name`、机器人 `open_id` |
| 权限 | `GET application/v6/scopes` | 能查：每个权限的 `scope_name` 和 `grant_status`（1 = 已开通），不需要额外权限 |
| 应用详情 | `GET application/v6/applications/:id` | 查不到：要 `admin:app.info:readonly` 或 `application:application:self_manage`（99991672） |
| 版本和发布状态 | `GET application/v6/applications/:id/app_versions` | 查不到：同上，或 `application:application.app_version:readonly` |
| 可用范围 | `contacts_range_configuration`、`visibility/check_white_black_list` | 查不到：要 `admin:app.info:readonly` |
| 事件订阅、回调订阅 | 没有查询接口 | 查不到，只能等收到消息、点按钮 |
| 长连接 | `POST callback/ws/endpoint` | 能拿到地址，不反映订阅情况 |

用假 ID 调接口不会暴露权限有没有开：已开的权限下返回「id 不存在」（99992351、99992354）。所以权限以 `scopes` 接口为准。

## P48 同一个应用连两个程序

两个进程先后用官方 SDK 连同一个测试应用，第二个连上时**没有任何报错或提示**，两边都显示在线。本人连发 6 条消息：1、3 到了后连的进程，2、4、5、6 到了先连的进程，随机分。结论：AgentRelay 无法从 Lark 得知还有别的程序连着；只在本机找到旧桥接、且 App ID 相同时提醒。

## P49 applink 打开私聊

`https://applink.larksuite.com/client/bot/open?appId=<App ID>`（Lark 开放平台文档「打开机器人会话」，3.40.0 起支持）。手机 Lark 扫这个地址的二维码、电脑上点这个链接，都直接打开了和机器人的私聊。

## P50 本机聊天工具

- Lark：`/Applications/LarkSuite.app`，`CFBundleIdentifier` = `com.larksuite.larkApp`，`CFBundleName` = `Lark`；URL scheme 有 `lark`、`feishu`、`feishu-open`、`x-lark`。
- 飞书、钉钉：本机没装，`~/Applications` 也没有。bundle ID 待从官方安装包确认，检测代码同时按应用名和 bundle ID 认。

## P51 Kiro IDE 最近打开的文件夹

三处都能读到（本机数据，下面只写结构）：

1. `~/Library/Application Support/Kiro/User/globalStorage/storage.json`：`backupWorkspaces.folders[].folderUri`（`file://` 地址），`windowsState.lastActiveWindow.folder`。只有当前打开的窗口，没有时间。
2. `~/Library/Application Support/Kiro/User/workspaceStorage/<哈希>/workspace.json`：`{"folder": "file://…"}`。时间取同目录 `state.vscdb` 的修改时间（`workspace.json` 只在第一次打开时写）。本机 3 个。
3. `~/.kiro/sessions/<哈希>/sess_*/session.json`：`rootPaths`、`workspacePaths`（数组），`lastModifiedAt`（ISO 时间）。`_global` 目录里的会话 `rootPaths` 是 null。会出现 `/private/tmp/…` 这类临时目录，要去掉。
4. 另有 `~/.kiro/sessions/cli/*.json`（kiro-cli 会话）：`cwd`、`updated_at`。可以作为第四个来源。

`globalStorage/state.vscdb` 里没有 `history.recentlyOpenedPathsList`（VS Code 的最近列表），不用它。

## P55（部分）模型服务的主机名

2026-12-12，本机 kiro-cli 3.10.2。隔离实例（`/tmp/ar-l`）跑真实任务时，kiro-cli 自己的日志（`KIRO_HOME/logs/*/kiro.log`）每次请求都记一行 `q.create_response.request {"endpoint":"https://runtime.us-east-1.kiro.dev", ...}`。程序里还写着 `runtime.eu-central-1.kiro.dev` 和 `q.<region>.amazonaws.com` 等，没见到实际用。所以体检只对 `runtime.us-east-1.kiro.dev:443` 做 TCP + TLS 握手（不发 HTTP、不带凭据），本机能连上。账号在别的区域时可能要按登录信息换主机，暂未处理。

Codex：本机没装 codex，没测，体检暂不查 Codex 的模型服务。

AgentRelay 给 kiro-cli 的环境不带 `HTTPS_PROXY`（`internal/executor/env.go` 只设 PATH、HOME 等），所以直连握手和 kiro-cli 实际的走法一致。

## P53 额度余量只用 kiro-cli 自己的登录能不能查到

2026-12-12，探测程序在仓库外（`/tmp/ar-probe/p53/probe.py`），只读打开 kiro-cli 的登录库（`~/Library/Application Support/kiro-cli/data.sqlite3`，`mode=ro`），输出里不带令牌和 ARN。

- 令牌：`auth_kv` 的 `kirocli:odic:token` 里的 `access_token`。本机这个令牌和 IDE 的（`~/.aws/sso/cache/kiro-auth-token.json`）**不是同一个**（比较的是哈希）。
- 接口：`GET https://management.<区域>.kiro.dev/Get-Usage-Limits?origin=AI_EDITOR&profileArn=<ARN>`，`Authorization: Bearer <令牌>`。ARN 在同一个库的 `state` 表 `api.codewhisperer.profile`（`arn`、`profile_name`），区域取 ARN 的第 4 段（本机 `us-east-1`；令牌自己写的 `region` 是 `eu-central-1`，不能用它）。
- 结果：直连 200，`usageBreakdownList` 里 `resourceType = CREDIT` 的 `currentUsageWithPrecision`、`usageLimitWithPrecision`，`subscriptionInfo.subscriptionTitle`（`KIRO POWER`），`nextDateReset`（Unix 秒），还有 `daysUntilReset`、`overageConfiguration`。本机用量已经超过额度（用了 25004.58 / 10000）。
- 不带 `profileArn`：400 `Invalid profileArn.`。

结论：**只用 kiro-cli 自己的登录就能查**，不用读 IDE 的令牌。令牌过期（本机还剩 47 分钟）时 AgentRelay 不替 kiro-cli 刷新（那要写它的库），这一格写「查不到」，等 kiro-cli 下次运行自己刷新。

## P54 上下文交接的门槛

用本机 291 个 Kiro 会话、4926 轮的记录算（`~/.kiro/sessions/*/*/messages.jsonl` 里的 `session_metadata` `contextUsage.usagePercentage`，脚本 `/tmp/ar-probe/p54b.py`）：

- 新会话第一条记录的占比中位数 2.7%。
- 自动压缩：225 次，压缩前都是 80%，压缩后都是 20%（Kiro 在 80% 时自动压缩历史到 20%）。
- 一轮让占比涨多少：中位数 1.6，p75 4.6，p90 10.5，p95 16.4，p99 32.2（百分点）。
- 按这些会话重放，门槛 T 为一轮开始前的占比，交接后新会话从 2.7% + 交接说明约 4% 起：

| T | 每 100 轮交接 | 每 100 轮自动压缩 |
| --- | --- | --- |
| 不交接 | 0 | 4.0 |
| 75% | 2.3 | 1.6 |
| 70% | 3.3 | 0.7 |
| 65% | 3.8 | 0.5 |
| **60%** | **4.3** | **0.3** |
| 55% | 5.0 | 0.2 |
| 50%（旧桥接默认） | 5.7 | 0.2 |

结论：**门槛定 60%**。80 − 60 = 20 个百分点，大于一轮涨幅的 p95（16.4），所以 95% 的轮次开始时不到 60%，就做不到 80% 的压缩线；自动压缩从每 100 轮 4.0 次降到 0.3 次。再往下到 50%，压缩只少 0.1 次，交接却多 1.4 次（每次交接多跑一轮写说明，约 1～2 分钟）。到 65%，余量 15 个百分点，小于 p95 的涨幅。

## P56 代理和 Claude 模型

2026-12-12，kiro-cli 3.10.2。
- 本机的代理是 FlClash 设的**系统代理**：`scutil --proxy` 里 HTTP、HTTPS、SOCKS 都是 `127.0.0.1:7890`，带一张例外表（`*zhihu.com`、`*.local`、`127.*`、`192.168.*` 等）；没开 PAC，没有 TUN 路由（默认路由仍是 en0）。登录 shell 和 `launchctl getenv` 里都没有 `HTTPS_PROXY` 之类的变量。`lsof` 看不到 7890 在听，是因为 FlClashCore 以 root 运行；`nc -z 127.0.0.1 7890` 能连上。
- 出口：直连是上海（中国移动），经 7890 是东京。
- kiro-cli **不读系统代理**，只认环境变量：不带变量时 `--list-models` 只有 `grok-4.7, kimi-k3, deepseek-3.2, minimax-m2.5, minimax-m2.1, glm-5, qwen3-coder-next`，默认 grok-4.7；带上 `HTTPS_PROXY=http://127.0.0.1:7890`（加 `NO_PROXY`）后多出 `auto`、`claude-opus-5.5`、`claude-sonnet-5.5`、`claude-haiku-5.5`、`claude-opus-5`、`claude-sonnet-5`、`claude-opus-4.8`、`claude-fable-5.2`、`claude-fable-5.1`，默认变成 `auto`。模型服务 `runtime.us-east-1.kiro.dev` 直连也能握手，所以只做连通检查看不出差别。
- 改动后（`internal/netproxy`：每次起进程时读 `scutil --proxy`，转成 `HTTPS_PROXY`、`HTTP_PROXY`、`NO_PROXY` 的大小写两种写法，`NO_PROXY` 总带 `localhost,127.0.0.1,::1`，再加能换算的例外），用真实 kiro-cli 验证：
  - `kiro.Executor.ListModels` 走 AgentRelay 的环境：列出上面的 Claude 模型；`modelroute.Model` 把 haiku、sonnet、opus 映射到 `claude-haiku-5.5`、`claude-sonnet-5.5`、`claude-opus-5.5`（不带代理时三档都是空）。
  - `kiro.Executor.Ask`（自动选模型那一问）用 `claude-haiku-5.5`、`low`：返回能解析的 JSON，花 0.008 credits。
  - devchat 实例（`/tmp/ar-v`，打开自动选模型）发一条新任务：选模型判成 haiku，这一轮用 `claude-haiku-5.5` 做完，回复「代理验证 OK」，卡片脚注 `claude-haiku-5.5 · low`，0.04 credits。
  - `agentrelay doctor`：`模型服务 Kiro：经代理 127.0.0.1:7890 连得上 runtime.us-east-1.kiro.dev`（经 CONNECT 隧道做 TLS 握手）。
- 没做的：PAC 和只开 SOCKS 的系统代理不换算；登录 shell 里自己 `export` 的代理变量不读；额度查询（`internal/kirousage`）仍直连（P53 直连就能查）。

## P57 完全权限：kiro-cli 的沙箱和确认不过期

2026-12-12，kiro-cli 3.10.2，临时 KIRO_HOME。
- 沙箱开着（`{"enabled": true, "networkAccess": "DEFAULT_ALLOWED", "fsMode": "allow"}`）、agent 不带任何 `permissions.rules` 时：`ls ~/.ssh` 报 `Operation not permitted`，写 `~` 能成功，`security list-keychains` 能列出。kiro-cli 的沙箱自己就挡着 `~/.ssh` 这类位置，光去掉规则不够。
- `sandbox.json` 写 `{"enabled": false}` 后：`ls ~/.ssh | wc -l` 得到 11，写 `~` 成功；stream 里的 `sandboxStatus` 不再是 active seatbelt。所以完全权限要关沙箱，并且不能再按「沙箱没激活」判成配置检查没通过（第一次实测就因为这个把线路暂停了，已修）。
- kiro-cli 没有按单次运行指定沙箱的参数（`chat --help` 里没有），`sandbox.json` 是专用 KIRO_HOME 下所有任务共用的。
- devchat 实例（`/tmp/ar-d`）真实验证：
  - 打开完全权限（控制台弹窗确认）后发一件事：统计 `~/.ssh` 里的文件数、写 `/tmp/ar-fa-probe.txt`、`git push`。三步都直接做，没有确认卡片；记录里是 `deny/deny.credential/full_access`、`ask/ask.outside-write/full_access`、`ask/ask.push/full_access`；卡片页脚开头「完全权限」，后面是耗时、模型和强度、花费、上下文 2%、账号已用 1586.7 / 10000（16%）、工作区、时间。
  - 关掉后发一件要推送的事：发确认卡片，页脚「不着急，等你回复；1 小时后还没回，会再提醒你一次」。把它的 `created_at` 改早 61 分钟，下一次 tick 在确认卡片下面回了一条「#8 还在等你确认……」，确认仍是 pending，`expires_at` 是 253402300799999。
  - 这时重启后台：`recovered: 0 requeued`，确认保留；重启后点「同意」，接着做的那一轮能继续（推送命令在内存里的计划丢了，已改成让 AI 再执行一次推送，由 AgentRelay 直接代推）。
  - 每次启动的「已上线」附上代理（127.0.0.1:7890）、模型、Kiro IDE、电源、过去 24 小时。
