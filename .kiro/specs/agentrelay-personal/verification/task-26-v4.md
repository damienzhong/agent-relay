# 任务 26：后台改用普通 LaunchAgent，覆盖安装后不用手动处理（2026-12-09）

分支 `fix/launch-agent`（worktree `~/project/agent-relay-wt/launch-agent`），无人值守完成，基于 `main` 的 `1f83996`。

## 问题（改之前的记录）

后台用 `SMAppService.agent(plistName: "com.agentrelay.agent.plist")` 注册，定义里是 `BundleProgram` 和相对路径的 `ProgramArguments`。`/Applications` 里的应用包被新构建替换之后，launchd 再也启动不了它：`spawn failed`，退出码 78（EX_CONFIG），`Could not find and/or execute program specified by service: 3: No such process: Contents/MacOS/agentrelay`；backgroundtaskmanagementd 记 `found existing item`、`FATAL ERROR - fullPath is nil`（条目 uuid 73E5C583…）。试过不管用的：ad-hoc 签名和固定的本机证书签名；应用内先注销再注册；替换前让旧副本自己注销（`--unregister-login-item`）；删掉应用、等服务消失再全新安装。只有在「系统设置 → 通用 → 登录项」里关掉再打开才能恢复。不能用 `sudo`（`sfltool resetbtm`）。

## 改动

| 提交 | 内容 |
|---|---|
| `f6bdf04` | 规格：后台改成 `~/Library/LaunchAgents` 里的普通定义文件（R4.2、design「macOS 分发及启动」、任务 26） |
| `e3029c3` | 规格：定义文件由 GUI 进程生成 |
| `90101d7` | 应用：新文件 `macapp/Sources/Agent.swift`。GUI 进程写 `~/Library/LaunchAgents/com.agentrelay.agent.plist`（`Label`、绝对路径 `ProgramArguments [<Bundle.main.bundlePath>/Contents/MacOS/agentrelay, serve]`、`RunAtLoad`、`KeepAlive {SuccessfulExit = false}`、`ExitTimeOut 60`、`AssociatedBundleIdentifiers [com.agentrelay.AgentRelay]`；同目录临时文件 `0644` 写好后改名，内容相同不重写）。`ensureBackground`：先迁移（旧 `SMAppService` 注册注销一次，记在 `UserDefaults` 的 `MigratedFromSMAppService`；`launchctl print` 的 `path` 不是定义文件时 `bootout`），写定义文件；已加载的服务定义文件或 `program` 和当前应用不一致、或定义文件刚改过时先 `bootout`（等服务消失，最多 70 秒）再 `bootstrap`；已加载没运行时 `kickstart`；30 秒内不应答再 `kickstart -k`。`bootstrap` 被拒且 `print-disabled` 显示被关掉时提示打开「登录项」，否则把 launchctl 的输出写进提示。没在 launchd 名下但能应答的后台（终端里的 `agentrelay serve`）不动。`login_item`：`status` 按定义文件和加载状态回答 `enabled`/`requires_approval`/`not_registered`，`register` 写入并加载，`unregister` 卸下并删除。「帮我移过去」先 `bootout`，移动成功后把定义文件改写成新位置，失败时重新 `bootstrap`。`--unregister-login-item` 改为卸下服务、删定义文件、注销旧注册，两样都不剩时退出码 0。应用包不再带 `Contents/Library/LaunchAgents`，`Info.plist` 去掉 `AgentRelayUnregisterLoginItem`。`build-app.sh --install` 去掉等旧服务消失的循环和旧副本注销，退出 GUI 后等它真的退出再替换，最后等 `agentrelay status` 同时报告 `/Applications` 的程序和这次构建的版本；`package.sh`、`make-dev-cert.sh` 的检查和注释跟着改 |
| `60e4f27` | 命令行：`launchd.Lookup` 读出已加载服务的 `path` 和 `program`，`launchd.Bootstrap`；`start` 在定义文件已写好但没加载时 `bootstrap`（`RunAtLoad` 拉起），没有定义文件时请用户双击应用；`doctor` 的「登录项」分开报：没有定义文件、没有加载（可能在「登录项」里被关掉）、还是旧的 `SMAppService` 服务、启动的是别的副本的程序、正常（显示程序路径）。引导页「后台运行」一步的说明、`control`/`setup` 的注释改成新做法，去掉不再出现的 `not_found` |
| `084fbcd` | 文档：详细说明的首次打开、`doctor`、卸载（`launchctl bootout gui/$(id -u)/com.agentrelay.agent; rm ~/Library/LaunchAgents/com.agentrelay.agent.plist`），开发者说明，EDR 放行说明（定义文件位置、launchctl 调用、写入位置、系统授权、可能被注意到的行为） |
| `09edbc5` | `build-app.sh`：`"版本 $version，"` 在 `set -u` 下把全角逗号读进了变量名（第一次真机安装时报 `unbound variable`），改成 `${version}` |
| `2669baa`、`97d661d` 及其 revert（`92f45ce`、`1737dda`） | 试过把旧 plist 留在包里帮 `SMAppService` 注销，没用（见下文「迁移」），撤回 |
| `93e9be2` | 规格和 `Agent.migrate` 注释记下：替换过的包注销不掉旧注册；包里不带旧 plist 的原因 |
| 本次 | 本记录，勾选任务 26 |

## 模拟验证

- `gofmt -l cmd internal`：无输出。`go vet ./cmd/... ./internal/launchd ./internal/setup ./internal/control ./internal/app`：通过。
- `go test ./...`：全部 `ok`（`internal/control` 的 `TestPeerChecks` 这次没有因负载失败）。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- `swiftc -typecheck -swift-version 5 -target arm64-apple-macos13.0 macapp/Sources/*.swift`：通过，无警告。
- 新增和改写的测试：
  - `internal/launchd`：`TestLookupAndKickstart`；`TestLookupReadsPathAndProgram`（定义文件加载的和 `SMAppService` 提交的两种 `launchctl print` 输出，嵌套键不算）；`TestBootstrap`；`TestBundleFilesAgree` 改为检查 `Agent.swift` 写的键（绝对路径、`KeepAlive`、`ExitTimeOut 60`、`AssociatedBundleIdentifiers`、`0644`，不写 `BundleProgram`），`build-app.sh` 不再放 `Contents/Library/LaunchAgents`。
  - `cmd/agentrelay`：`TestStartStopAreIdempotent` 加了没有定义文件、定义文件在但没加载（`start` 调 `bootstrap` 并拉起后台）、`bootstrap` 被拒三种；`TestDoctor` 加了没加载、旧 `SMAppService` 服务、正常、别的副本四种。

## 真机（这台开发机，本机证书「AgentRelay Local」签名，负载 7–17）

### 迁移

装之前：`launchctl print gui/501/com.agentrelay.agent` 为 `path = (submitted by smd.76006)`、`type = Submitted`、`managed_by = com.apple.xpc.ServiceManagement`、`program identifier = Contents/MacOS/agentrelay (mode: 2)`，`state = running`（版本 `1f83996`）。`sfltool dumpbtm`（03:06 那次没要密码）显示后台项目 `56B5AFA3-…`，`Type: agent (0x8)`，`URL: Contents/Library/LaunchAgents/com.agentrelay.agent.plist`。

第一次装新版（`084fbcd-1`，03:20）：新应用调 `SMAppService.unregister()`，smd 记 `Item real path failed. Maybe the item has been deleted?`，注销失败；随后 `launchctl bootout` 卸下旧服务（launchd：`removing service: com.agentrelay.agent`），`bootstrap` 定义文件，`Successfully spawned agentrelay[53844]`。之后 `launchctl print` 为 `path = ~/Library/LaunchAgents/com.agentrelay.agent.plist`、`type = LaunchAgent`、`program = /Applications/AgentRelay.app/Contents/MacOS/agentrelay`，`SMAppService` 的服务没有了。backgroundtaskmanagementd 把新定义文件归到旧条目下（`registerLaunchItem: found existing item: uuid=56B5AFA3…`，`disposition=[enabled, allowed, …]`），照常放行。那次脚本最后一步因为上面的 `unbound variable` 退出 1，后台本身已在运行，不计入下面三次。

把旧 plist 放回包里再试一次注销（`2669baa-1`，先删掉 `MigratedFromSMAppService`）：smd 同样记 `Item real path failed`，说明失败和包里有没有这个文件无关，是注册它的那个应用包已经被替换掉了。撤回了这个改动：包里留着旧 plist 时，登录时 smd 有可能按旧条目再提交一次 `SMAppService` 服务，和定义文件抢同一个服务名（没实测，所以选不留）。

03:32 定义文件内容变化后（见下面 F），后台任务管理建了一条新的 `type=legacy agent` 条目（`F03550BD-…` → `17E05109-…`，`url=file:///Users/chenpanyu/Library/LaunchAgents/com.agentrelay.agent.plist`）。旧条目 `56B5AFA3` 是否还在没查到：之后再跑 `sfltool dumpbtm` 弹出了管理员授权框，无人值守没法输密码，已终止该进程，框随之关闭。

### 连续三次 `scripts/build-app.sh --install`（`93e9be2`，03:28–03:30，每次都没有任何手动操作）

| 次 | 版本 | 脚本 | 用时（含 Go 和 Swift 构建） | `agentrelay status` | `launchctl print` | `doctor` |
|---|---|---|---|---|---|---|
| 1 | `93e9be2-1` | `installed … background running`，退出 0 | 26 秒 | `正在运行（pid 70779，版本 93e9be2-1）`，`程序：/Applications/AgentRelay.app/Contents/MacOS/agentrelay` | `path = ~/Library/LaunchAgents/com.agentrelay.agent.plist`，`type = LaunchAgent`，`state = running`，`program = /Applications/AgentRelay.app/Contents/MacOS/agentrelay`，`runs = 3` | `✓ 后台：正在运行（pid 70779，版本 93e9be2-1）`，`✓ 登录项：已加载（com.agentrelay.agent，/Applications/AgentRelay.app/Contents/MacOS/agentrelay）`，`✓ 应用位置`，退出 0 |
| 2 | `93e9be2-2` | 同上，退出 0 | 33 秒 | pid 71068，版本 `93e9be2-2`，程序同上 | 同上，`runs = 4` | 同上，退出 0 |
| 3 | `93e9be2-3` | 同上，退出 0 | 40 秒 | pid 71380，版本 `93e9be2-3`，程序同上 | 同上，`runs = 5` | 同上，退出 0 |

三次之间定义文件没有重写（修改时间一直是 03:20，内容相同），服务一直保持加载：`agentrelay stop` 让后台正常退出（`last exit code = 0`，`KeepAlive` 不拉起），新应用打开后 `kickstart`，launchd 从替换后的包启动新程序（`Successfully spawned agentrelay[…] because non-ipc demand`）。新包里没有 `Contents/Library`。

### 其他检查（版本 `93e9be2-3`）

- A. `agentrelay stop` → `state = not running`、`last exit code = 0`，`status` 说没有运行；`agentrelay start` → `后台已启动（pid 73860）`（服务已加载，走 `kickstart`）。
- B. `kill -TERM` 后台：后台按正常停止处理，退出码 0，`KeepAlive {SuccessfulExit = false}` 不拉起（15 秒后仍是 `not running`）。这是设计里的行为：`agentrelay stop` 和 SIGTERM 都算本人停的。之后 `agentrelay start` 拉起。
- C. `kill -KILL` 后台（模拟崩溃）：launchd 10 秒后重新拉起（`runs` 7 → 8，`because semaphore`），`status` 正常。
- D. 杀掉 GUI 进程 `AgentRelayApp`：后台不受影响，pid 不变。
- E. 用 `launchctl disable gui/501/com.agentrelay.agent` 代替「登录项」里关掉（真正的开关无人值守没法点）：`bootout` 后 `agentrelay start` 退出 1，提示 `launchctl bootstrap exited 5: Bootstrap failed: 5: Input/output error` 和打开「登录项」的说明；`doctor` 为 `✗ 登录项：后台项目没有加载，可能在「系统设置 → 通用 → 登录项」里被关掉了`。`launchctl enable` 后 `agentrelay start` 走 `bootstrap` 拉起，`doctor` 两项 ✓。`print-disabled` 里留下一条 `"com.agentrelay.agent" => enabled`，等于默认状态。
- F. 模拟移动后的旧定义文件：把定义文件的程序改成 `/Users/Shared/Old/AgentRelay.app/Contents/MacOS/agentrelay` 并加载（`state = spawn scheduled`，`last exit code = 78: EX_CONFIG`）。`doctor` 提示 `! 登录项：后台项目启动的是 /Users/Shared/Old/…，不是这个应用里的 agentrelay`。打开 `/Applications/AgentRelay.app`，2 秒内后台应答：定义文件改回 `/Applications` 的程序（重写，`0644`），旧服务卸下、重新加载，`doctor` 两项 ✓。
- G. `AgentRelayApp --unregister-login-item`：打印 `login item unregistered`，退出 0，服务没有了，定义文件删了；`doctor` 为 `✗ 登录项：后台还没有添加为后台项目`，`agentrelay start` 请用户双击应用，退出 1。
- H. 再打开应用：1 秒内后台应答，定义文件重新写好并加载，`doctor` 两项 ✓。
- `~/Library/LaunchAgents` 里只多了 `com.agentrelay.agent.plist`，其他文件（`dev.kiro.lark-bridge.plist`、`dev.kiro.lark-control.plist` 等）修改时间不变。`secrets.json` 和钥匙串没有碰。

### 观察到但没处理的

- 后台任务管理对没有 Team ID 的可执行文件忽略 `AssociatedBundleIdentifiers`（`Bundle identifiers from launchd plist ignored because the executable doesn't have a Team ID`），所以开发包在「登录项」里可能显示为 `agentrelay`，不归到 AgentRelay 名下。Developer ID 签名的发行包有 Team ID，预计显示为 AgentRelay，没有实测。
- 线路状态和这次改动之前一样：Lark → Kiro `online`，钉钉 → Codex `offline`（03:06 装新版之前就是 `offline`）。

## 没能无人值守验证的

- 重启电脑、注销再登录之后后台是否由定义文件自动拉起，旧的 `SMAppService` 后台项目记录会不会在登录时干扰。
- 在「系统设置 → 通用 → 登录项」里真正关掉、再打开 AgentRelay（上面 E 用 `launchctl disable` 代替）；关掉时 GUI 进程的提示框（会弹模态框并打开系统设置，没有在无人值守时触发）。
- 「帮我移过去」的真实移动（上面 F 只模拟了定义文件指向旧位置）。
- 旧后台项目 `56B5AFA3` 是否还在（`sfltool dumpbtm` 要管理员密码）。
