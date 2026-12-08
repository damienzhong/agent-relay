# 开发者

规格在 `.kiro/specs/agentrelay-personal/`，工作约定在仓库根目录的 `AGENTS.md`。

| 命令 | 作用 |
| --- | --- |
| `go test ./...` | 全部测试 |
| `scripts/build-app.sh` | 构建 `dist/AgentRelay.app`（有「AgentRelay Local」证书时用它签名，否则 ad-hoc） |
| `scripts/build-app.sh --install` | 构建后装到 `/Applications/AgentRelay.app` 并启动：先停掉正在跑的后台（运行中的任务会结束），删掉 `dist/AgentRelay.app`，让系统只认 `/Applications` 这一份，登录项不会再从别的副本启动。先跑一次 `scripts/make-dev-cert.sh`，之后的构建用本机证书签名，覆盖安装后登录项照常可用（应用密钥在数据目录的 `secrets.json`，不受签名影响）；没有这张证书时是 ad-hoc 签名，每装一次新构建都要到「系统设置 → 通用 → 登录项」里把 AgentRelay 关掉再打开，脚本最后会提示 |
| `scripts/make-dev-cert.sh` | 每台 Mac 跑一次：在登录钥匙串里建本机专用的代码签名证书「AgentRelay Local」，要输一次登录密码。只给本机构建用，`package.sh` 打的包仍是 ad-hoc 签名 |
| `scripts/package.sh` | 开发包 `dist/AgentRelay-macOS-arm64-dev.zip`：构建、封装 ZIP、解压到 `dist/package/verify` 校验签名和内容，打印「这是开发包，未签名公证」 |
| `scripts/package.sh --sign "Developer ID Application: <名字> (<Team ID>)" --notarize <配置名>` | 公开分发包 `dist/AgentRelay-macOS-arm64.zip`：Developer ID 签名（hardened runtime、时间戳）、公证、装订、重新封装，解压后校验 `codesign --verify --deep --strict` 和 `xcrun stapler validate`。配置名先用 `xcrun notarytool store-credentials` 存进钥匙串 |
| `scripts/make-assets.sh` | 重新画应用图标和钉钉机器人的图标、预览图（`assets/`），画法在 `scripts/draw-assets.swift` |
| `agentrelay serve --foreground --dev --data-dir <临时目录>` | 前台运行后台，用本机模拟渠道（devchat）代替 Lark 和钉钉，用于走查，步骤见 `.kiro/specs/agentrelay-personal/verification/walkthrough-plan.md` |

`VERSION=<版本>` 设置版本号，默认取 `git describe`。产物都在 `dist/`，不进版本库。

## 说明文档和图片

- `README.md` 是上手说明，`docs/user-guide.md` 是详细说明。打包时分别放进压缩包，名为 `使用说明.md`、`详细说明.md`，图片 `docs/images/` 放进压缩包的 `images/`，链接由 `scripts/package.sh` 改写。
- `docs/images/overview.svg` 是手写的示意图。其余 PNG 是截图：引导页用 `serve --foreground --dev` 加临时数据目录和合成仓库走一遍，用无头 Chrome 截取（右侧「操作演示」占位栏截图前隐藏）；手机卡片取 devchat `GET /api/messages` 的真实卡片内容，按 Lark 私聊的样式画出来。引导页或卡片文案改了，重新截对应的图。
