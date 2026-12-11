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
