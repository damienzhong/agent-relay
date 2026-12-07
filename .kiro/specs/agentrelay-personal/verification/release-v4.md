# 任务 21（v4）验证记录：打包、签名、EDR 说明和整体验收

2026-12-07，无人值守。分支 `v4/task21-package`（基于 `spec/write-mode-v3` 的 `38c7cbd`，中途合并了 `spec/write-mode-v3` 的 `52fed00`：后台组装 `internal/app`、Lark 和钉钉渠道、本机模拟渠道 devchat，没有冲突），worktree `/Users/chenpanyu/project/agent-relay-wt/v4-task21-package`。只做了任务 21 里不需要发行凭据和真机的部分：只改了 `scripts/`、`macapp/Info.plist`、`assets/`、`README.md` 和 `docs/`，没有改 Go 代码（本分支和 `spec/write-mode-v3` 的 Go 文件、`go.mod`、`go.sum` 没有差异）。没有注册登录项、没有移动或打开应用、没有访问 Apple 的公证服务；临时目录都在 `dist/` 下。

## 结论

- `scripts/package.sh` 提供同一入口：不带参数构建开发包 `dist/AgentRelay-macOS-arm64-dev.zip`；带 `--sign <Developer ID 身份> --notarize <notarytool 钥匙串配置名>` 构建公开分发包 `dist/AgentRelay-macOS-arm64.zip`。开发包路径本机实测通过：生成 ZIP，解压到 `dist/package/verify`，`codesign --verify --deep --strict` 通过，包里有两个可执行文件（都是 arm64）、`Info.plist`、LaunchAgent plist、应用图标、钉钉的图标和预览图、三份说明，打印「这是开发包，未签名公证」。
- 签名和公证路径没有凭据，记为阻塞：本机没有 Developer ID Application 证书（只有一张别的团队的 Apple Distribution 证书，脚本会拒绝它），也没有 notarytool 配置。脚本过了 `bash -n`，参数和证书检查在构建之前实测（见「打包」）。
- 随包图片：钉钉机器人图标 240×240 PNG（钉钉后台的要求：JPG/PNG、240×240 以上、1:1、2MB 以内、无圆角），消息预览图 1280×800 PNG（钉钉的尺寸要求没查到，按任务说明用 1280×800），应用图标 `AppIcon.icns`（16–1024 全部尺寸）放进 `.app`。三张图由 `scripts/make-assets.sh` 从代码画出，本机重跑一次结果逐字节相同。钉钉的两张图放在 `Contents/Resources/assets/`，与 `dingtalksetup.Assets`（相对应用资源目录的 `assets/agentrelay-240.png`、`assets/agentrelay-preview.png`）一致。
- 文档：`README.md`（首次使用者和安全团队）、`docs/EDR-allowlist.md`（按 design 的 EDR 放行说明清单逐项写，签名主体和 Team ID 留占位）、`docs/download-page.md`（下载页的文字）、`docs/先看我.txt`（放进 ZIP）。命令、路径和界面上的字都和 `cmd/agentrelay`、`internal/app`、`internal/setup`、渠道包和 `scripts/` 核对过。
- 干净机器验收（R8.2）、EDR 机器（R8.4）、首次成功用时（R8.3）都需要发行包和真机，全部阻塞，以后照做的步骤在下文。
- 结束前 `go test ./...` 通过（退出码 0），`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过。不用缓存、全仓并行跑的三次里，`internal/control` 的 `TestPeerChecks`（两次）和 `TestGUIRoundTrip`（一次）失败，是任务 12、13、17 记录过的时序问题（本分支没有改 Go 代码），单独跑 10 次都通过，见「实际命令和结果」。
- tasks.md 没有勾选任务 21：签名公证和三项验收都还没做。

## 接着上次的工作

上一次运行在提交前被中断，工作区里留着：`macapp/Info.plist` 加了 `CFBundleIconFile`；`scripts/build-app.sh` 把图片复制进包；新的 `assets/`（`AppIcon.icns`、`dingtalk/agentrelay-240.png`、`dingtalk/agentrelay-preview.png`）、`scripts/draw-assets.swift`、`scripts/make-assets.sh`；`dist/` 里有构建日志、一张钉钉文档里机器人配置页的截图，以及一个检查扩展属性的 ZIP。

- 保留：画图脚本和 `make-assets.sh`（重跑一次，三张图的 SHA-256 和上次完全相同）、`Info.plist` 的图标、`build-app.sh` 复制图片。
- 改正：上次把两张钉钉图片放在仓库的 `assets/dingtalk/` 和包里的 `Contents/Resources/dingtalk/`，和合并进来的 `dingtalksetup.Assets` 对不上，改为仓库 `assets/agentrelay-240.png`、`assets/agentrelay-preview.png`，包里 `Contents/Resources/assets/`；上次顺手删掉了 `build-app.sh` 的 4 个空行，恢复原样。
- 上次那个 ZIP 实验发现 ditto 默认会把每个文件的 `com.apple.provenance` 存成 `._` 条目；这次接着做完了比较，结论用在 `package.sh` 里（见「打包」）。
- 提交 `4d74011`（写明接着上次的工作），之后合并 `spec/write-mode-v3`（`ddd9621`）。

## 打包

### 包的结构

`scripts/build-app.sh` 构建 `dist/AgentRelay.app`，`scripts/package.sh` 调用它，再把应用和说明放进 ZIP 里唯一的文件夹 `AgentRelay/`。最终开发包（`e22fb3a`）解压后的文件和大小（字节）：

| 文件 | 大小 | 来源 |
| --- | --- | --- |
| `AgentRelay/AgentRelay.app/Contents/MacOS/agentrelay` | 24394528 | Go，`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0`，`-trimpath`，`-X main.version=<git describe>`；签名标识 `com.agentrelay.agentrelay` |
| `AgentRelay/AgentRelay.app/Contents/MacOS/AgentRelayApp` | 184608 | Swift，`-target arm64-apple-macos13.0`；包的主程序，标识 `com.agentrelay.AgentRelay` |
| `AgentRelay/AgentRelay.app/Contents/Info.plist` | 924 | `macapp/Info.plist`（`CFBundleIconFile` 为 `AppIcon`） |
| `AgentRelay/AgentRelay.app/Contents/Library/LaunchAgents/com.agentrelay.agent.plist` | 693 | `macapp/LaunchAgents/` |
| `AgentRelay/AgentRelay.app/Contents/Resources/AppIcon.icns` | 229322 | `assets/AppIcon.icns` |
| `AgentRelay/AgentRelay.app/Contents/Resources/assets/agentrelay-240.png` | 10843 | `assets/agentrelay-240.png` |
| `AgentRelay/AgentRelay.app/Contents/Resources/assets/agentrelay-preview.png` | 125153 | `assets/agentrelay-preview.png` |
| `AgentRelay/AgentRelay.app/Contents/_CodeSignature/CodeResources` | 3355 | 签名 |
| `AgentRelay/先看我.txt` | 2263 | `docs/先看我.txt` |
| `AgentRelay/使用说明.md` | 25266 | `README.md` |
| `AgentRelay/安全团队放行说明.md` | 16791 | `docs/EDR-allowlist.md` |

ZIP 本身 14064350 字节，SHA-256 `0d6db83c8190b3dd852ab657af7c1990ce64fa15d82c4034305666690552bf17`。`codesign -dvv`：包 `Identifier=com.agentrelay.AgentRelay`、`Format=app bundle with Mach-O thin (arm64)`、`Signature=adhoc`、`TeamIdentifier=not set`、`Sealed Resources version=2 rules=13 files=5`；`agentrelay` `Identifier=com.agentrelay.agentrelay`、`Signature=adhoc`。`lipo -archs` 两个可执行文件都是 `arm64`。`agentrelay version` 输出 `agentrelay e22fb3a`。

为什么放进一个文件夹：解压后得到确定的 `AgentRelay/`（多个顶层条目时，「归档实用工具」会按设置另建文件夹），说明文件和应用在一起。三份说明用中文文件名，`先看我.txt` 用 `textutil` 核对过按 UTF-8 读出（没有扩展属性时也对）。

### 开发包的校验

`scripts/package.sh` 的输出（去掉 `--prepared`、`--validated` 两行）：

```
dist/AgentRelay.app/Contents/Info.plist: OK
dist/AgentRelay.app/Contents/Library/LaunchAgents/com.agentrelay.agent.plist: OK
dist/AgentRelay.app/Contents/MacOS/agentrelay: replacing existing signature
dist/AgentRelay.app: replacing existing signature
dist/AgentRelay.app: valid on disk
dist/AgentRelay.app: satisfies its Designated Requirement
built dist/AgentRelay.app (e22fb3a)
dist/package/verify/AgentRelay/AgentRelay.app: valid on disk
dist/package/verify/AgentRelay/AgentRelay.app: satisfies its Designated Requirement
unpacked and checked: signature, the two executables, Info.plist, LaunchAgent plist, images, notes
这是开发包，未签名公证：dist/AgentRelay-macOS-arm64-dev.zip（ad-hoc 签名，只用于开发联调）
0d6db83c8190b3dd852ab657af7c1990ce64fa15d82c4034305666690552bf17  dist/AgentRelay-macOS-arm64-dev.zip
```

退出码 0。成功后脚本删掉 `dist/package/`，失败时保留供查看。第一次跑时最后一行 `echo` 报 `zip�: unbound variable`：macOS 的 bash 3.2 在 UTF-8 环境下把紧跟在 `$zip` 后面的全角括号算进变量名，改成 `${zip}` 后通过；脚本里已没有变量直接跟非 ASCII 字符的写法。

### ZIP 加 `--norsrc`

构建出来的每个文件都带 `com.apple.provenance` 扩展属性（这台机器上连源码文件也有）。用同一个 `dist/AgentRelay.app` 比较两种封装：

| 封装 | `._` 条目 | `unzip` 解压后 `codesign --verify --deep --strict` | `ditto -x -k` 解压后 |
| --- | --- | --- | --- |
| `ditto -c -k --keepParent`（design 原文） | 15 | 失败：`a sealed resource is missing or invalid`（`._` 文件被当成包里的普通文件） | 通过 |
| `ditto -c -k --norsrc --keepParent` | 0 | 通过 | 通过 |

包里没有需要扩展属性的东西：签名在 Mach-O 和 `_CodeSignature` 里，装订的票据是 `Contents/CodeResources` 文件。所以 `package.sh` 的两个 ZIP（提交公证的和最终的）都加 `--norsrc`。双击解压（「归档实用工具」）和 `ditto` 两种方式都不受影响，用 `unzip` 解压或经过不认识 AppleDouble 的工具时也不会坏。

### 参数和证书检查（不联网，在构建之前）

| 命令 | 结果 |
| --- | --- |
| `scripts/package.sh --sign "Developer ID Application: Example (ABCDE12345)"` | 退出码 2：`--sign and --notarize go together…` |
| `scripts/package.sh --notarize agentrelay-notary` | 退出码 2，同上 |
| `scripts/package.sh --sign`、`scripts/package.sh --bogus` | 退出码 2，打印用法 |
| `scripts/package.sh --sign "Apple Distribution" --notarize agentrelay-notary` | 退出码 1：`no valid Developer ID Application identity matches "Apple Distribution"`（本机唯一的证书是 Apple Distribution，不能用于 App Store 之外的分发；第一版检查只要有匹配的证书就放行，会拖到公证时才失败，已改，提交 `1de2300`） |
| `scripts/package.sh --sign "Developer ID Application: Example (ABCDE12345)" --notarize agentrelay-notary` | 退出码 1，同上，没有构建，没有留下 `dist/package` |
| `for f in scripts/*.sh; do bash -n "$f"; done`（`build-app.sh`、`make-assets.sh`、`package.sh`） | 都通过 |

## 签名和公证（阻塞：没有发行凭据）

公开分发包的流程在 `package.sh` 里写好了，没有跑过：

1. `build-app.sh` 构建并 ad-hoc 签名。
2. 先签 `Contents/MacOS/agentrelay`，再签整个包：`codesign --force --options runtime --timestamp --sign <身份>`，`agentrelay` 带 `--identifier com.agentrelay.agentrelay`；`codesign --verify --deep --strict` 和 `codesign -dvv`（Identifier、Authority、TeamIdentifier、Timestamp）。
3. `ditto -c -k --norsrc --keepParent` 封装，`xcrun notarytool submit … --keychain-profile <配置名> --wait --output-format json`；以返回的 `status` 为准（不看退出码），不是 `Accepted` 时打印结果并取 `xcrun notarytool log <id>`，退出码 1。
4. `xcrun stapler staple`、`xcrun stapler validate`。
5. 和开发包一样放进 `AgentRelay/`，重新封装为 `dist/AgentRelay-macOS-arm64.zip`，解压到 `dist/package/verify` 后校验 `codesign --verify --deep --strict` 和 `xcrun stapler validate`，检查内容，打印 SHA-256。

需要的凭据和条件：

- Apple Developer Program 成员资格，一张 **Developer ID Application** 证书，私钥在构建这台 Mac 的登录钥匙串里（`security find-identity -v -p codesigning` 能列出 `"Developer ID Application: <名字> (<Team ID>)"`）。本机现在只有 `Apple Distribution: …`，不能用。
- notarytool 的钥匙串配置：`xcrun notarytool store-credentials <配置名> --apple-id <Apple ID> --team-id <Team ID>`，按提示输入 App 专用密码（也可以用 App Store Connect API 密钥：`--key`、`--key-id`、`--issuer`）。
- 能访问 Apple 的时间戳服务和公证服务。

以后照做：

```
xcrun notarytool store-credentials agentrelay-notary --apple-id <Apple ID> --team-id <Team ID>
VERSION=<版本> scripts/package.sh --sign "Developer ID Application: <名字> (<Team ID>)" --notarize agentrelay-notary
```

做完后要补的事：

- 把签名主体和 Team ID 填进 `docs/EDR-allowlist.md` 第 1 节；把 ZIP 的大小、SHA-256 和下载地址填进下载页（`docs/download-page.md`「发版时填写」）。
- `macapp/Info.plist` 的 `CFBundleShortVersionString`（`0.1.0`）和 `CFBundleVersion`（`1`）是写死的，发版时改；`agentrelay version` 取 `VERSION` 或 `git describe`，从干净的工作区构建，版本不带 `-dirty`。
- 在签好的包上实测 hardened runtime 下的这几处（没有给任何 entitlement）：钥匙串读写（Go 经 purego 调 Security.framework）；普通用户「帮我移过去」（`NSAppleScript` 的 `do shell script … with administrator privileges`）；通知（ad-hoc 包能否用 `UNUserNotificationCenter` 本来就待实测）；`SMAppService` 注册；Kiro 钩子经 `guard.sock` 的对端校验；`codesign -dvv` 的 flags 含 `runtime`；`spctl -a -vv -t exec` 显示 `source=Notarized Developer ID`。哪一处被 hardened runtime 拦下，再加最小的 entitlement 并写进 EDR 说明。
- 用开发包存进钥匙串的 Lark、钉钉密钥，发行包读不出来（签名主体不同），试用者要先在「钥匙串访问」里删掉 `agentrelay.*` 的条目再贴一次（README「诊断」已写）。

## 随包图片

| 文件 | 尺寸 | 依据 |
| --- | --- | --- |
| `assets/agentrelay-240.png` → `Contents/Resources/assets/agentrelay-240.png` | 240×240，不透明，直角 | 钉钉开发者后台「机器人配置」页的提示：可上传 JPG/PNG 格式、240*240px 以上、1:1、2MB 以内的无圆角图标（上次运行从钉钉文档取的配置页截图，这次核对过） |
| `assets/agentrelay-preview.png` → `Contents/Resources/assets/agentrelay-preview.png` | 1280×800 | 「机器人消息预览图」的尺寸要求没查到：截图在这一项处截断，两次网页搜索也没找到；按任务说明用 1280×800 |
| `assets/AppIcon.icns` → `Contents/Resources/AppIcon.icns` | 16、32、128、256、512 及各自的 @2x | macOS 图标网格（824/1024 圆角方形加阴影）；`Info.plist` 的 `CFBundleIconFile` 为 `AppIcon` |

- 画法在 `scripts/draw-assets.swift`（AppKit，sRGB，只用系统字体），`scripts/make-assets.sh` 编译并运行它，再用 `iconutil` 生成 `.icns`，用 `sips` 打印尺寸、`iconutil -c iconset` 回读检查、`shasum` 打印哈希。结果提交进仓库，`build-app.sh` 只复制。本次重跑的 SHA-256（与上次相同）：

  ```
  3a16c8a367ccdea84fafc5c687ced4382178d89939b9a994702ab7a4d744c428  assets/AppIcon.icns
  7b8d548083ad09d0f7b568f3d1fe6d26dee1d04f96e402d19d1c36528e1ed81d  assets/agentrelay-240.png
  9c373d750927e951e2d6301eba94ad266e187a3cea1d5cbfec883a3d8019259e  assets/agentrelay-preview.png
  ```
- 预览图的内容：左边应用图标、名字和三条说明（AI 在副本里改文件、跑测试；要紧的动作先问你；做完发卡片，你来决定放回），右边一段钉钉私聊示意：一条消息和一张「#12 做完了」卡片。
- 实际上传要在钉钉真机步骤（任务 16 的真机项）里顺带确认：两张图能否上传、预览图在后台和手机上显示得是否完整；有尺寸要求时改 `draw-assets.swift` 里预览图的尺寸再重跑 `make-assets.sh`。
- 引导页「添加机器人」一步写的位置和包里一致（`dingtalksetup.Assets` 相对应用资源目录）。但组装没有接 `RevealAssets`（`internal/app` 里没有设置），「下载图标和预览图」按钮只会报出位置，所以 README 写了在 Finder 里「显示包内容」找到 `Contents/Resources/assets/` 的办法。

## 文档

| 文件 | 给谁 | 内容 |
| --- | --- | --- |
| `README.md`（ZIP 里叫「使用说明.md」） | 首次使用者、安全团队 | 解压和放到「应用程序」；首次运行的「从互联网下载」确认和「已添加后台项目」通知；引导页的 4 个阶段（连接聊天工具、连接 AI 助手、选工作文件夹及 git 仓库和普通文件夹的区别、试一下）；渠道绑定与执行器切换；手机上的说法和指令（`/new`、`/ws`、`/status`、`/list`、`/use`、`/pause`、`/resume`、停止、同意等）；AI 能做什么、沙箱边界（同意过的动作仍受沙箱约束）、代为推送和开 PR、哪些不做；合并和放回；停止；`agentrelay doctor`；卸载；构建和打包命令 |
| `docs/EDR-allowlist.md`（ZIP 里叫「安全团队放行说明.md」） | 安全团队 | design 清单的每一项：签名主体和 Team ID（占位）、安装路径、launchd 服务名、子进程、出站连接、本机读写位置、引导服务的监听地址、一键安装的下载地址、系统授权；另加可能触发告警的行为和被隔离时怎么办 |
| `docs/download-page.md` | 维护下载页的人 | 页面文字（从互联网下载的确认、后台项目通知、被安全软件隔离时先联系安全团队），发版时要填的项和截图 |
| `docs/先看我.txt`（放进 ZIP） | 首次使用者 | 拖进「应用程序」、两个系统提示、引导页、被隔离时先找安全团队；开发包的 Gatekeeper 说明 |

和代码核对过的内容：子命令和输出（`cmd/agentrelay` 的 `setup [--no-open]`、`start`、`stop`、`status`、`doctor` 及退出码）；数据目录和其中的路径（`internal/app/datadir.go`、`assemble.go`：`agentrelay.db`、`logs/serve.log`、两个 socket、`kiro-home`、`worktrees/<n>`、`objects/<n>`、`copies/<n>`、`putbacks`、`inbox/<n>`、`cache`、`ide-import`、`tools`、`kiro-auth-backups`）；指令词（`internal/router`）；帮助和欢迎语（`internal/card/texts.go`，欢迎语在点「是我」后由 `Bound` 发出）；引导页的阶段、步骤和按钮文字（`internal/setup/catalog.go`、`web/cfg.js`，「换成 …」切换执行器）；验证码 10 分钟（两个渠道的 `codeLife`）；附件上限（`internal/attachments`：Lark 图片 10MB、文件 30MB，钉钉 20MB）；钥匙串服务名 `agentrelay.lark`、`agentrelay.dingtalk`；IDE 完成推送的钩子文件 `.kiro/hooks/agentrelay-ide-done.json`；GUI 的移动、去隔离属性和重新打开（`macapp/Sources/Location.swift`）；后台启动的程序（`exec.Command` 的全部调用）；依赖缺失时的提醒原文（`internal/ops`）；一键安装的地址（`internal/setup/install.go`）。

## 代码和文档不一致、规格没写的地方（没有改 Go 代码，只记录）

1. **「下载图标和预览图」打不开文件夹。** `dingtalksetup.Config.RevealAssets` 在 `internal/app` 的组装里没有设置，按钮只报出两张图在应用资源里的位置；`setup.GUI` 也还没有「在 Finder 中显示」的请求。README 写了手动找到它们的办法。
2. **一键安装不提供。** `setup.DefaultInstall()` 没有 SHA-256（Kiro 连下载地址也没有），所以引导页只有「我自己装」「选择可执行文件…」「重新检测」。把地址和 SHA-256 填进去要改 `internal/setup/install.go`，不在本次范围；EDR 说明第 8 节按现状写，地址和哈希留占位。
3. **旧子命令还在。** `agentrelay` 仍带 `dingtalk-setup`、`codex-login`、`run`，用法里也列着（任务 16 真机跑通前不删）。README 不提它们，EDR 说明写明它们只在手动运行时生效。
4. **`agentrelay` 不在 `PATH` 里。** 没有任何地方把它链接到命令路径，README 一律写 `/Applications/AgentRelay.app/Contents/MacOS/agentrelay`。
5. **没有卸载命令。** 也没有从命令行注销登录项的办法；README 的卸载是手动步骤（先关 IDE 完成推送，`stop`，在「登录项」里关掉，删应用、数据目录和钥匙串条目）。
6. **版本号。** `Info.plist` 的版本写死为 `0.1.0`（`1`），`agentrelay version` 用 `git describe`，两者不一致，发版时要一起改。
7. **`internal/control` 的两个测试在全仓并行时偶发失败。** 本分支没有改 Go 代码，这是基线上的问题，任务 12、13、17 的记录里也有：
   - `TestPeerChecks`：`proc.Start` 在 `cmd.Start()` 之后先运行 `/bin/ps` 读启动时间，然后才登记要跟踪的进程；测试的子进程一启动就连 `control.sock`，机器负载高时赶在登记之前，于是没被拒（`stop` 被执行，后面几个子测试跟着失败）。真实的执行器要过很久才会运行 AI 的命令，实际被利用的可能很小，但登记应该放在读启动时间之前，或者在登记完成前不让子进程运行。
   - `TestGUIRoundTrip`：`gui-next` 的轮询赶在 `Submit` 之前到达时，不会拉起 GUI，`launches = 0`。
   - 单独跑 `go test -count=1 ./internal/control/` 10 次都通过（见「实际命令和结果」）。建议另开一个 Go 任务修这两处时序。
8. **`zipinfo` 显示的中文文件名是乱码。** ZIP 里的名字是 UTF-8，「归档实用工具」、`ditto -x` 和 `unzip` 解出来都正确，只是 `zipinfo` 的显示问题。

## 干净机器验收（R8.2，阻塞：需要公开分发包和真机）

前提：签好、公证过的 `AgentRelay-macOS-arm64.zip`；一台没装过 AgentRelay 的 Apple Silicon Mac（没有 `~/Library/Application Support/AgentRelay`，钥匙串里没有 `agentrelay.*`，「登录项」里没有 AgentRelay），Gatekeeper 是默认设置（`spctl --status` 为 `assessments enabled`）；Lark 国际版测试租户、钉钉测试组织（有开发者权限的账号）；Kiro 和 ChatGPT 测试账号；一个本地测试仓库（带一个测试远端，GitHub 上的测试仓库用于开 PR）和一个普通文件夹。

1. 记录 macOS 版本、机型、kiro-cli 和 codex 的版本、AgentRelay 的版本和 ZIP 的 SHA-256。
2. 用浏览器从下载页下载 ZIP（确认有 `com.apple.quarantine`），核对 SHA-256，双击解压。
3. 两种走法各做一次：先拖进「应用程序」再双击；直接在「下载」里双击（隔离运行），在欢迎页点「帮我移过去」。普通用户账号再做一次移动（管理员授权框、取消后移到 `~/Applications`）。
4. 记录弹窗：「从互联网下载」的确认、「已添加后台项目」通知（顺带给下载页截图），引导页打开的时间。
5. 按引导页完成配置，每一步记录检查按钮的实际结果和触发的系统弹窗（文件夹访问、通知、管理员授权、防火墙是否弹出）。表格按「步骤 / 点了什么 / 检查结果 / 弹窗 / 用时」记。
6. Lark：扫码新建一次、已有应用一次；钉钉：企业内部应用接入一次（上传随包的图标和预览图，记录后台接受的情况）。
7. 四种组合（Lark → Kiro、Lark → Codex、钉钉 → Kiro、钉钉 → Codex）分别在测试仓库上提交 R8.2 列出的证据：改代码、跑测试并提交到 `ar/*` 分支；确认的同意（含同意后本轮其他动作直接做）、不同意和超时；默认接着当前任务和运行中消息排队；`/new`；至少 4 个任务同时运行；停止后分支保留且未推送；同意后代为推送到测试远端并开 PR；「不做」动作被拦截；重启后自动重放；收发附件。
8. 普通文件夹：改文件、放回、放回时的冲突选择、撤回；两个工作区之间 `/ws` 切换；`/list` 和 `/use` 接手一个 Kiro IDE 会话；开启 IDE 完成推送并收到一条；`/pause`、`/resume`；断开并恢复网络后的新私聊和已知原卡的更新重试；在「已配置」里切换执行器。
9. 每个组合记录版本、证据（截图、卡片、`agentrelay status`、`doctor` 输出）和用时；缺少平台权限、凭据或设备的组合记为实机阻塞并保持关闭。模拟结果（任务 20 的进程内端到端）单独引用，不算真机证据。

## 装有 EDR 的公司电脑（R8.4，阻塞：需要公开分发包、EDR 机器和安全团队）

1. 把 `docs/EDR-allowlist.md`（填好签名主体和 Team ID）交给安全团队，记录他们实际配置的放行规则（按签名主体、路径还是哈希）。
2. 在装有 SentinelOne（或公司用的其他 EDR）的 Mac 上按 R8.2 的第 2–5 步安装，装到 `/Applications/AgentRelay.app`；没有管理员权限时装到 `~/Applications/AgentRelay.app`。
3. 分别记录 EDR 在这些时刻有没有告警或隔离（进程、检测名称、处置）：首次打开；移动应用后去掉隔离属性并重新打开；注册登录项、后台启动；`kiro-cli`、`codex` 运行任务和它们在沙箱里的子进程；`agentrelay guard` 钩子；代为推送和开 PR；放回写文件夹。
4. 如果执行器或 git 被隔离：确认 10 分钟内私聊收到「程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。」，线路暂停；放行恢复后线路自动恢复（R10.3）。
5. 把结果和安全团队用的规则补进本记录，EDR 说明里与实际不符的地方一并改正。

## 首次成功用时（R8.3，阻塞：需要真实试用）

从解压开始计时，到第一个真实任务的卡片变成「做完了」为止。目标 15 分钟，按真实试用记录判断。外部登录和审批等待单独记，不算进 AgentRelay 的用时：

| 段落 | 开始 | 结束 | 用时 | 其中外部等待（登录、管理员审批、发布审核） |
| --- | --- | --- | --- | --- |
| 解压到引导页打开 | 双击 ZIP | 引导页出现 | | |
| 连接聊天工具 | 选渠道 | 绑定完成 | | 钉钉开发者权限、发布审批；Lark 发布或审核 |
| 连接 AI 助手 | 选助手 | 登录检查通过 | | Kiro 或 ChatGPT 登录 |
| 选工作文件夹 | 选择文件夹 | 试跑一次通过 | | |
| 试一下 | 发验证消息 | 已验通 | | |
| 第一个任务 | 发任务 | 卡片「做完了」 | | |
| 合计 | | | | |

每个试用者一行，写明机型、macOS 版本、渠道和助手。

## 对规格的影响

没有改 requirements.md、design.md、tasks.md。建议这样改：

1. **design「分发和验收」**：ZIP 写成 `ditto -c -k --norsrc --keepParent`，并写明理由（构建出来的文件带 `com.apple.provenance`，不加时 `unzip` 解出来的应用签名无效，见「ZIP 加 `--norsrc`」）。补上 ZIP 的结构：一个 `AgentRelay/` 文件夹，里面是 `AgentRelay.app`、`先看我.txt`、`使用说明.md`、`安全团队放行说明.md`。入口为 `scripts/package.sh`，开发包和公开包的命名、`--sign` 与 `--notarize` 必须同时给。
2. **R1.5 和 `setup-web-v4.html` 的「先看我」**：原型写的是「先看我」图片，这里做成文本文件 `先看我.txt`，弹窗截图放在下载页（`docs/download-page.md`），发版时在干净机器上截取。
3. **design「钉钉企业应用机器人」**：「引导页提供下载并在 Finder 中显示」还没接通（`RevealAssets` 为空，`setup.GUI` 没有对应的请求），需要任务 14/20 的后续在 GUI 进程加一个「在 Finder 中显示」的请求并在组装里接上。预览图的尺寸要求没查到，暂按 1280×800，钉钉真机步骤里确认。
4. **design 的 EDR 放行说明清单**：建议补上实测代码时发现的几项：移动应用后 GUI 用 `/bin/sh` 去掉应用自身的 `com.apple.quarantine` 并重新打开；首次检测和添加文件夹时运行使用者的登录 shell；Kiro 钩子经 `/bin/sh` 运行 `agentrelay guard`；数据目录里的 `objects/<编号>`、`kiro-auth-backups/`；开启「复用 Kiro IDE 登录」时读写 kiro-cli 的登录库；执行器自己的出站域名以 Kiro、OpenAI 的官方清单为准；这个版本仍带旧子命令。
5. **任务 15「一键安装的官方下载地址和 SHA-256 在发版时填」**：填入要改 `internal/setup/install.go` 的 `DefaultInstall()`，属于发版时的 Go 改动，不是只改文档；Kiro 的官方安装包地址还要先找到。
6. **design「分发和验收」的 Developer ID 签名**：写明不带 entitlement，签好后要实测的几处（钥匙串、管理员授权移动、通知、登录项、钩子的对端校验），被 hardened runtime 拦下时再加最小的 entitlement。
7. **R8.1**：「无分发凭据时保留可区分的开发联调 ZIP」由文件名 `-dev`、ad-hoc 签名和脚本打印的「这是开发包，未签名公证」满足；公开分发验收的阻塞原因见「签名和公证」。
8. **测试**：`internal/control` 的 `TestPeerChecks` 和 `TestGUIRoundTrip` 在负载高时会失败，见上文第 7 条，建议列一个 Go 任务修时序。

## 实际命令和结果

长命令都放在后台跑，日志写进 `dist/`，以结束标记判断跑完。机器负载在 5–13 之间（Kiro IDE 等），没有残留的测试进程。

| 命令 | 结果 |
| --- | --- |
| `scripts/make-assets.sh` | 退出码 0；三张图尺寸 240×240、1280×800，iconset 10 个尺寸，SHA-256 与上次相同 |
| `scripts/build-app.sh`（合并前，改正路径后） | 退出码 0，`valid on disk`、`satisfies its Designated Requirement`，图片在 `Contents/Resources/assets/` |
| `git merge --no-edit spec/write-mode-v3` | 没有冲突（主分支没有动 `scripts/`、`macapp/`、`assets/`、`docs/`、`README.md`） |
| `scripts/package.sh`（最终一次，`e22fb3a`） | 退出码 0，见「开发包的校验」；第一次因 `$zip（` 失败，改正后通过 |
| `scripts/package.sh` 的参数和证书检查 | 见「参数和证书检查」 |
| `bash -n`（三个脚本逐个） | 都通过 |
| 合并后第一次 `go test ./...` | 38 个包通过，`internal/control` 的 `TestPeerChecks` 失败（5 个子测试，`stop` 被受管进程执行），250 秒 |
| 文档完成后 `go test ./...` | 同上，`TestPeerChecks` 失败 |
| 再次 `go test ./...`（通过的包用缓存，`internal/control` 重新跑） | 全部通过 |
| `go test -count=1 -p 4 ./...`（不用缓存） | 38 个包通过，`internal/control` 的 `TestGUIRoundTrip` 失败（`launches = 0; want 1`） |
| `go test -count=1 ./internal/control/` 单独跑 | 10 次都通过（3 次、2 次只跑 `TestPeerChecks`、5 次） |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 每次都通过 |
| 结束前的 `go test ./...` | 退出码 0，39 个包全部通过（之前通过的结果大多取自缓存，`internal/control` 取自上一次通过的运行） |
| 结束前的 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 退出码 0 |

所以：`go test ./...` 在本分支能通过，但不用缓存、全仓并行时 `internal/control` 会因为上面第 7 条的时序问题失败；这是基线上已有的问题，不是这次改动带来的。

## 没完成的事项

- Developer ID 签名、公证、装订和公开分发包的解压后校验：没有凭据（见「签名和公证」）。
- 干净机器验收（R8.2）、EDR 机器（R8.4）、首次成功用时（R8.3）：需要公开分发包、真机、EDR 和试用者。
- EDR 说明里的签名主体、Team ID、一键安装的 Kiro 地址和两个 SHA-256；下载页的地址、版本、大小、SHA-256 和两张截图：发版时填。
- 钉钉后台对预览图的尺寸要求没查到，上传是否被接受要在真机步骤里确认。
- 代码侧的缺口（「在 Finder 中显示」、一键安装的哈希、版本号、`internal/control` 两个测试的时序）记在上文，没有改 Go 代码。
- tasks.md 的任务 21 没有勾选。

## 提交

| 提交 | 内容 |
| --- | --- |
| `4d74011` | 接着上次的工作：应用图标、钉钉图标和预览图（`assets/`、`draw-assets.swift`、`make-assets.sh`），`Info.plist` 的图标，`build-app.sh` 复制进包；改正图片位置为 `Contents/Resources/assets/`，恢复空行 |
| `ddd9621` | 合并 `spec/write-mode-v3` |
| `e8bcd2a` | `README.md` 和 `docs/先看我.txt` |
| `5f7a518` | `scripts/package.sh` |
| `3ebe0d5` | `docs/EDR-allowlist.md`、`docs/download-page.md` |
| `1de2300` | `package.sh` 的 `--sign` 必须是 Developer ID Application 证书 |
| `e22fb3a` | README：欢迎语在点「是我」后发出 |
| 本记录 | `verification/release-v4.md` |

## 清理

`dist/` 被 `.gitignore` 忽略。保留 `dist/AgentRelay.app` 和 `dist/AgentRelay-macOS-arm64-dev.zip` 供走查；上次运行和这次留下的日志、截图、扩展属性实验的 ZIP 和临时目录都已删除（用相对路径）。
