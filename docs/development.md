# 开发者

以前的规格和原型在 `.kiro/specs/`（只作参考），工作约定在仓库根目录的 `AGENTS.md`：以本人确认过的原型为依据直接开发。

| 命令 | 作用 |
| --- | --- |
| `go test ./...` | 全部测试 |
| `scripts/build-app.sh` | 构建 `dist/AgentRelay.app`（有「AgentRelay Local」证书时用它签名，否则 ad-hoc） |
| `scripts/build-app.sh --install` | 构建后装到 `/Applications/AgentRelay.app` 并启动：先停掉正在跑的后台（有正在做的手机任务或协作任务时，列出来并等它们做完；按 Ctrl-C 放弃，什么都不装），退出 GUI 进程，替换应用，删掉 `dist/AgentRelay.app`，让系统只认 `/Applications` 这一份，再打开新装的应用。新应用把 `~/Library/LaunchAgents/com.agentrelay.agent.plist` 写成 `/Applications` 的路径并启动后台，脚本等到 `agentrelay status` 报告 `/Applications` 的程序和这次构建的版本。不用到「系统设置」里操作；ad-hoc 签名和本机证书签名都一样 |
| `scripts/make-dev-cert.sh` | 可选，每台 Mac 跑一次：在登录钥匙串里建本机专用的代码签名证书「AgentRelay Local」，要输一次登录密码，之后的本机构建用它签名，每次构建的签名要求不变。后台服务和应用密钥都不依赖它。只给本机构建用，`package.sh` 打的包仍是 ad-hoc 签名 |
| `scripts/install.sh` | 随压缩包分发的安装脚本，给没有管理员权限的电脑用，也用来升级：先检查环境（`--check` 只检查），再装到 `/Applications` 或 `~/Applications`，去掉隔离标记，打开应用并等后台从新装的应用运行。开发机上用 `build-app.sh --install` |
| `scripts/package.sh` | 开发包 `dist/AgentRelay-macOS-arm64-dev.zip`：构建、封装 ZIP、解压到 `dist/package/verify` 校验签名和内容，打印「这是开发包，未签名公证」 |
| `scripts/package.sh --sign "Developer ID Application: <名字> (<Team ID>)" --notarize <配置名>` | 公开分发包 `dist/AgentRelay-macOS-arm64.zip`：Developer ID 签名（hardened runtime、时间戳）、公证、装订、重新封装，解压后校验 `codesign --verify --deep --strict` 和 `xcrun stapler validate`。配置名先用 `xcrun notarytool store-credentials` 存进钥匙串 |
| `scripts/make-assets.sh` | 重新画应用图标和钉钉机器人的图标、预览图（`assets/`），画法在 `scripts/draw-assets.swift` |
| `agentrelay serve --foreground --dev --data-dir <临时目录>` | 前台运行后台，用本机模拟渠道（devchat）代替 Lark 和钉钉，用于走查，步骤见 `.kiro/specs/agentrelay-personal/verification/walkthrough-plan.md` |

`VERSION=<版本>` 设置版本号，默认取 `git describe`。产物都在 `dist/`，不进版本库。

## 说明文档和图片

- `README.md` 是上手说明，`docs/user-guide.md` 是详细说明。打包时分别放进压缩包，名为 `使用说明.md`、`详细说明.md`，图片 `docs/images/` 放进压缩包的 `images/`，链接由 `scripts/package.sh` 改写。
- `docs/images/overview.svg` 是手写的示意图。其余 PNG 是截图，用无头 Chrome（视口 1280×900、2 倍）截整页，再缩到 1400 宽：
  - 引导页 `setup-*.png`：第 ② ③ 屏要真实的 Lark 渠道（devchat 的第 ② ③ 屏是模拟渠道专用的验证码），用 `serve --foreground --data-dir <临时目录>` 加合成仓库和测试用的 Lark 应用走一遍。截图前把页面上的 App ID 换成假的、机器人名换成 AgentRelay、第 ① 屏的登录邮箱换成 `you@example.com`、文件夹路径换成 `/Users/you/projects/demo-app`，第 ② 屏建机器人的二维码和第 ③ 屏打开私聊的二维码做模糊处理。
  - 控制台 `console-skills.png`：另起一个假的主目录（`HOME=<临时目录>`），里面放合成的 skill，不要用真实的 skill 清单；左下角的电脑名换掉。
  - 控制台其余 `console-*.png`：`serve --foreground --dev` 加临时数据目录和合成仓库，走完引导，派几件真实任务（其中一件要推送，留一个等你确认）再截。
    - AI 团队的任务起不了 AgentRelay 实例（任务钩子不让它操作 AgentRelay 自身）。这时可以改用 `internal/setup` 的测试环境：在临时测试里用 `newFixture` 走完引导、准备好要截的状态，用 `setup.Listen`（`ServerOptions.Addr` 设成分到的端口）起真的页面服务器，`IssueTicket` 拿票据，无头 Chrome 按上面的视口截图。页面代码、会话、CSRF 和安全策略都是真的，渠道和窗口进程是替身，和 `--dev` 一样。截完删掉临时测试，并在交付说明里写明是这样截的。
  - 手机卡片 `phone-*.png`：取 devchat `GET /api/messages` 的真实卡片内容，按 Lark 私聊的样式画出来；`phone-first.png` 是 `internal/card` 里「连上了你的 Mac」卡片的文案；`phone-team-result.png` 是 `team.ResultCard` 对一件合成验收任务生成的结果卡文案。
  - AI 团队的 `console-team-*.png`：在临时数据目录里用替身 CLI 和替身派发（不启动任何 AI），合成 git 项目（三个提交、两个没提交的文件）走一遍「新建 AI 团队 → 验证已有成果 → 确认验收 → 执行中 → 需要补验」再截；路径换成 `~/Projects/qingzhou`。`console-team-need-*.png` 用真实的团队派发器加替身执行器（不启动任何 AI），走「交给 AI 团队 → 产品成员提问 → 回答 → 第 2 版 → 提出修改 → 第 3 版 → 批准 → 研发中」再截；`phone-team-design.png` 是 `team.DesignCard` 的卡片文案和点旧版卡片时 `team.PhoneAction` 的回复，按 Lark 私聊的样式画出来。
  - 引导页、控制台或卡片文案改了，重新截对应的图。
