# 任务 27：不需要管理员权限的安装

2026-12-09，本机（Apple 芯片，macOS 15.7.9，管理员账户；没有管理员权限的情况用不能写的目标目录模拟）。

## 改了什么

- 规格：requirements 新增 R8.5（安装、升级、日常使用都不需要管理员权限；压缩包附带 `install.sh`），R1.5 去掉「移到「应用程序」的管理员授权」；design「macOS 分发及启动」改为不能写 `/Applications` 时移到 `~/Applications`，新增「安装脚本」一段。
- `scripts/install.sh`（包里叫 `install.sh`，和 `AgentRelay.app` 同一个文件夹）：先检查芯片、系统版本、包里应用的签名、能不能写 `/Applications`（不能就装到 `~/Applications`）、能不能写 `~/Library/LaunchAgents`、图形登录会话、后台项目是否被关掉、描述文件是否管理后台项目、git（只看 `xcode-select -p` 和 Homebrew 的 git，不运行 `/usr/bin/git`）、Kiro CLI、Codex；每项写「通过」「会受影响」「装不了」和怎么办，有「装不了」就不安装。安装：停掉正在运行的后台（`agentrelay stop`）、退出窗口进程、`ditto` 复制到同目录的临时名再换上、对新复制的这份去掉 `com.apple.quarantine`、`codesign --verify`、`open`，等 `agentrelay status` 报告的程序和版本都是新装的这份（90 秒）。`--check` 只检查。
- `scripts/package.sh`：把 `install.sh` 放进包里，并在解压校验里检查它可执行。`scripts/build-app.sh`：把版本写进 `Info.plist` 的 `AgentRelayVersion`。
- 「帮我移过去」（`macapp/Sources/Location.swift`）：删掉 AppleScript `with administrator privileges` 那条路；能写 `/Applications` 就移过去，否则移到 `~/Applications`。引导页这一步的说明不再提密码；`move_cancelled`（取消密码框）不会再出现，删掉了它的检查结果和文案，`internal/app/gui.go` 里对应的分支一起删掉。
- 文档：`先看我.txt`、`详细说明`（`docs/user-guide.md`）、下载页、开发者说明加上安装脚本；EDR 放行说明去掉管理员授权框那一行，写明安装脚本做的事。

## 实测

| 检查 | 结果 |
| --- | --- |
| `bash -n scripts/install.sh`、`swiftc -typecheck`、`go test ./...`（37 个包）、`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |
| `package.sh` 打包，解压后给整个文件夹加上 `com.apple.quarantine`（模拟浏览器下载），`bash install.sh --check` | 全部通过，退出码 0 |
| 同一个包 `bash install.sh`，覆盖已装的 4062017 | 2 秒装完，后台版本 75a41f6，程序在 `/Applications`；装好的应用没有隔离标记 |
| `AGENTRELAY_SYSTEM_APPS=<只读目录> bash install.sh`（模拟不能写「应用程序」） | 装到 `~/Applications/AgentRelay.app`，后台从那里运行，`doctor` 的后台、登录项、应用位置都是 ✓；全程没有授权框 |
| 再运行一次，装回 `/Applications` | 提示 `~/Applications` 里还有一份，后台改从 `/Applications` 运行；之后删掉了测试用的 `~/Applications/AgentRelay.app` |

实现中修掉的两个问题：

- 最初用运行包里的 `agentrelay version` 取版本。解压出来的那份带隔离标记，运行它会等 Gatekeeper 的弹窗，脚本卡住。改为读 `Info.plist` 的 `AgentRelayVersion`。
- bash 3.2 在 UTF-8 环境下把紧跟在变量名后的全角括号读进了变量名（`$system_apps）` → `unbound variable`），和任务 26 里 `$version，` 是同一个问题。脚本里所有后面紧跟中文的变量都加了花括号。

## 没有验证的

- 真正的普通用户账户（不是管理员）上的安装：本机只有管理员账户，用只读目录模拟了「不能写 `/Applications`」。
- 公司电脑上的描述文件、EDR 对 `xattr -dr com.apple.quarantine` 和 LaunchAgent 的反应。
- 普通用户在「隐私与安全性」里点「仍要打开」是否需要管理员：用安装脚本时不会走到这一步，所以没有测。
- 引导页「帮我移过去」在不能写 `/Applications` 时的真实移动。

## 顺带看到、没有改的

- `internal/setup` 的 `move_no_permission`（「请管理员帮你把 AgentRelay 拖进「应用程序」」）没有任何地方会产生它，是之前就有的死代码，留着没删。
