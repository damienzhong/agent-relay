# 任务 14（v4）验证记录：后台、socket、钥匙串和 macOS 启动入口

2026-12-07，无人值守。分支 `v4/task14-daemon`（从 `spec/write-mode-v3` 的 `cbae957` 开出，结束时落后 `spec/write-mode-v3` 和 `main` 都是 0 个提交），worktree `/Users/chenpanyu/project/agent-relay-wt/v4-task14-daemon`。只改了 `internal/secret`，新建 `internal/control`、`internal/app`、`internal/launchd`、`macapp/`、`scripts/build-app.sh`，`cmd/agentrelay` 新增子命令；没有碰 `internal/scheduler`、`internal/router`、`internal/im`、`internal/core`、`internal/setup`。测试数据全部合成，临时目录在 `t.TempDir()` 或 `os.MkdirTemp`（socket 路径限 104 字节，见「规格没写」第 14 条），没有设 `AGENTRELAY_KEYCHAIN_TEST`，没有读写登录钥匙串，没有注册登录项、移动应用或打开应用。

只有模拟测试和本机命令行实测；需要主人在场的真机项（双击应用、登录项、重启、移动应用、通知、文件夹面板）见「没做完的事和阻塞」。

## 提交

| 提交 | 内容 |
| --- | --- |
| `f10461e` | `internal/secret`：purego 调 Security.framework，关闭钥匙串交互，`ErrAccessDenied`；临时钥匙串上的测试 |
| `72d69f5` | `internal/control`：`control.sock` 服务端和客户端、对端校验、ping/status/stop/ticket/ide-notify、GUI 请求长轮询 |
| `a7c110a` | `internal/app`：后台组装骨架：单实例、私有数据目录、数据库、两个 socket、注入的组件和空实现、按顺序停止 |
| `fac9e54` | `cmd/agentrelay`：`serve`、`setup`、`start`、`stop`、`status`、`doctor`、`ide-notify`；`internal/launchd`：服务名和 launchctl |
| `54eca25` | `macapp/`：Swift 写的 GUI 进程、Info.plist、LaunchAgent plist；`scripts/build-app.sh` |
| （本记录） | `verification/task-14-v4.md` |

## 改了什么

### `internal/secret`（改写）

- 用 `github.com/ebitengine/purego` 加载 `CoreFoundation` 和 `Security` 两个框架，调用 `SecItemAdd`、`SecItemCopyMatching`、`SecItemUpdate`、`SecItemDelete`；`CGO_ENABLED=0` 照常构建，不再调用 `/usr/bin/security`，值不进命令行。`kSec…`、`kCFBooleanTrue` 这类导出变量用 `Dlsym` 取地址再读出值，`CFDataGetBytes` 的 `CFRange` 按两个 `int64` 传（arm64 上两个整数字段走两个寄存器）。
- `Init()` 只做一次：加载框架，调用 `SecKeychainSetUserInteractionAllowed(false)`；失败时之后的每个调用都返回这个错误。`Set`、`Get`、`Delete` 先调用它，后台启动时也调用一次。
- `Set`、`Get`、`Delete` 签名不变，旧路径（`dingtalk-setup`、`run`）照常编译。`Set` 仍然拒绝空值和含 `\r`、`\n` 的值；`service`、`account` 不能为空。
- `ErrNotFound`（-25300）、`ErrAccessDenied`（读到 -25293，删除时 -25244 `errSecInvalidOwnerEdit`）、其他状态为 `*StatusError{Op, Status}`。错误信息不含值。
- `Set` 遇到已存在的条目时先用 `Get` 确认是自己的再 `SecItemUpdate`，否则返回 `ErrAccessDenied`。原因见「规格没写」第 6 条：实测别的程序能改写它读不了的条目的数据。
- 内部的 `keychain{ref}` 决定条目在哪：零值是默认钥匙串（写入）和默认搜索列表（读取），测试用 `kSecUseKeychain`（写入）和 `kSecMatchSearchList`（读、改、删）指向自己建的临时钥匙串。

### `internal/control`（新建）

- `Listen(path, Options)`：socket 文件 0600；路径超过 103 字节、不是绝对路径时报错；旧 socket 没人监听时替换，有人监听或是别的文件时报错。同时处理的连接上限 64。
- 每个连接先用 `getsockopt(LOCAL_PEERPID)`（`golang.org/x/sys/unix`，不用 cgo）取对端 PID，读请求之前校验：`proc.Managed(pid)` 为真拒绝（原因码 `managed`），`guard.Sandboxed(pid)` 为真拒绝（`sandboxed`），任一项查不出来也拒绝。拒绝回 `{"ok":false,"error":"refused"}`，日志一行只有对端 PID 和原因码。
- 操作：`ping`、`status`、`stop`、`ticket`、`ide-notify`、`gui-next`、`gui-result`，协议见「接口说明」。处理函数都由调用方注入；没注入的回 `unavailable`。
- `GUIQueue`：后台一侧 `Submit(ctx, kind, params)` 把请求交给 GUI 进程并等结果；GUI 进程用 `gui-next` 长轮询取请求、`gui-result` 回结果。最近 70 秒没有 GUI 进程轮询时，`Submit` 先调用注入的启动函数（`open -a`），10 秒内不重复启动。请求 ID 带每次运行不同的前缀，重启前的回答对不上新的请求。没能交到 GUI 手里的请求放回队首；`Close` 让等待中的请求返回 `ErrClosed`。
- 客户端 `Call(ctx, path, Request)`：没有 socket 文件或没人监听时返回 `ErrNotRunning`；`ok` 为假时返回 `*ReplyError`；`IsRefused(err)`。

### `internal/app`（新建）

- `Run(ctx, Options)` 的顺序：数据目录（建成 0700，已有的收紧到 0700，属于别的用户就报错）→ 单实例锁 `agentrelay.lock`（`flock`，写入 PID）→ `control.sock`（此时 `ping` 回 `starting`）→ `secret.Init()`（失败只记日志）→ `store.Open(agentrelay.db)`（迁移，数据库和 `-wal`、`-shm` 改成 0600）→ `guard.Listen(guard.sock)`（`Executable` 为解析过符号链接的本程序）→ `Options.Build(Deps)` 造组件，缺的用空实现 → 启动 `Setup`、`Ops`、`Channels`、`Scheduler` 的 `Run` → 状态 `running`。
- 停止（`ctx` 取消即 SIGTERM，或 `control.sock` 的 `stop`，或某个组件的 `Run` 返回错误）：状态 `stopping`（`ticket` 不再签发）→ `Scheduler.StopIntake()` → `Scheduler.Shutdown(ctx)`，期限 `StopTimeout`（默认 30 秒）；调度器超过期限 2 秒还没返回就不再等，`Run` 返回 `ErrStopTimeout` → 取消其余组件的 `Run`，最多等 5 秒 → 关 GUI 队列、`guard.sock`、数据库 → 最后关 `control.sock` → 放锁。`control.sock` 最后消失，所以等它消失的客户端知道别的都已结束。
- 空实现：调度器、渠道、运维只是等 `ctx` 结束；引导页占位服务在 `127.0.0.1` 的随机端口上对所有请求回 503 和一句「引导页还没有完成」，签发不校验的随机票据（任务 15 替换）；`ide-notify` 只记字节数，不记内容（任务 18 替换）。
- GUI 启动函数默认取本程序所在的 `.app`（`…/X.app/Contents/MacOS/agentrelay`），运行 `open -a <应用> --args --gui-requests`；不在应用包里（开发构建）时 `Submit` 返回 `gui_unavailable`。
- `DataDir(flag, getenv)`：`--data-dir` → `AGENTRELAY_DATA_DIR` → `~/Library/Application Support/AgentRelay`。`ControlSocket`、`GuardSocket`、`DatabasePath`、`LockPath`、`LogPath`（`logs/serve.log`）、`AppBundle`、`CheckFiles`（doctor 用）。

### `internal/launchd`（新建）

- 服务名 `com.agentrelay.agent`，plist 名 `com.agentrelay.agent.plist`，应用的 bundle ID `com.agentrelay.AgentRelay`。
- `Loaded`：`launchctl print gui/<uid>/com.agentrelay.agent`，退出码 0 为已加载，113（实测「Could not find service … in domain for user gui: 501」）为没注册或在登录项里被关掉。`Kickstart`：`launchctl kickstart gui/<uid>/com.agentrelay.agent`（不带 `-k`，在运行的实例不动）。所有调用经 `Runner`，测试用假实现。

### `cmd/agentrelay`

- 新增 `serve [--foreground]`、`setup [--no-open]`、`start`、`stop`、`status`、`doctor`、`ide-notify`，都接受 `--data-dir`。`guard` 子命令不动，仍排在最前面；旧子命令（`dingtalk-setup`、`codex-login`、`run`）不动，`usage` 里加了新命令。
- `serve`：先 `umask 077`；不带 `--foreground` 时日志追加到 `<数据目录>/logs/serve.log`（0600），带时写 stderr；收到 SIGTERM、SIGINT 时按顺序停止。已有实例时打印「已有后台实例在运行（pid N），这次不启动。」并以 1 退出。
- `start`：后台在运行就只说一句，不调用 launchctl；不在运行时 `launchctl print` 查登录项，已加载就 `kickstart` 并等 `ping` 报 `running`（30 秒），没加载就提示双击应用或到「系统设置 → 通用 → 登录项」打开，以 1 退出。
- `stop`：没在运行时说一句并以 0 退出；否则发 `stop`，等 `control.sock` 不再应答、对端进程退出（最多 45 秒）。
- `setup`：后台不在运行时按 `start` 的方式启动；申请票据，打印 `引导页：http://127.0.0.1:<端口>/setup#<票据>`，不带 `--no-open` 时用 `/usr/bin/open` 打开。
- `status`：后台、数据目录、程序位置、各线路、运行中/等待确认/排队的任务；后台不在运行时以 3 退出。
- `doctor`：后台在不在、数据库能否只读打开（`mode=ro`，不迁移）、登录项是否注册、应用位置是否推荐（`/Applications` 或 `~/Applications`；路径含 `/AppTranslocation/` 时必须先移）、数据目录 0700 和两个 socket 0600。有 ✗ 时以 1 退出。其余检查由后续任务补。
- `ide-notify`：stdin 最多读 1 MiB（超出截断并标记），经 `control.sock` 交给后台，3 秒超时，任何情况都以 0 退出，只在 stderr 写一行原因。

### `macapp/` 和 `scripts/build-app.sh`（新建）

- 目录约定：`macapp/Sources/*.swift` 是 GUI 进程的源码，`macapp/Info.plist`、`macapp/LaunchAgents/com.agentrelay.agent.plist` 原样复制进包；`scripts/` 放构建脚本；产物只在 `dist/`（`.gitignore` 已忽略），每次构建先删掉旧的 `dist/AgentRelay.app`。
- 包的结构：`Contents/MacOS/AgentRelayApp`（GUI，`CFBundleExecutable`）、`Contents/MacOS/agentrelay`（Go）、`Contents/Info.plist`（`LSUIElement`、最低 macOS 13）、`Contents/Library/LaunchAgents/com.agentrelay.agent.plist`（`BundleProgram` 和 `ProgramArguments` 为 `Contents/MacOS/agentrelay serve`、`RunAtLoad`、`KeepAlive` 只在非 0 退出时重启、`ExitTimeOut` 60、`AssociatedBundleIdentifiers`）。
- GUI 进程（`App.swift`、`ControlClient.swift`、`Location.swift`、`main.swift`）：
  - 双击：后台在应答就跳过；没应答时按 `SMAppService.agent(plistName:)` 的状态处理：没注册就 `register()`，已启用就 `launchctl kickstart`，`requiresApproval`（在登录项里被关掉）就打开「登录项」设置并弹框说明。等 `ping` 报 `running`（30 秒），申请票据，用 `NSWorkspace.open` 在默认浏览器打开。再次双击（`applicationShouldHandleReopen`）和点通知都重新走一遍。出错时用 `NSAlert` 说明，按钮可以打开「登录项」设置。
  - 之后常驻，用 `gui-next`（每次等 25 秒）取后台的请求，每个请求在单独的线程处理：`pick_folder`（`NSOpenPanel`，回 `realpath` 后的真实路径）、`app_location`（`SecTranslocateIsTranslocatedURL`、`SecTranslocateCreateOriginalPathForURL`，没有公开头文件，用 `dlsym` 取）、`move_app`、`notification_permission`、`notify`（未授权时不发，`delivered` 为假）、`login_item`（`status`、`register`、`unregister`）。1 小时没有请求或后台 2 分钟连不上时退出；后台需要时再用 `open -a … --args --gui-requests` 拉起（这个参数下不注册、不开浏览器）。
  - 移动应用：管理员用户（`/Applications` 可写）直接移动；普通用户用 AppleScript 的 `do shell script "/bin/mv -n …" with administrator privileges` 请求管理员授权；拒绝或失败时移到 `~/Applications`。目标已有 `AgentRelay.app` 时不覆盖。移动前先注销登录项（这时包还在注册时的位置），移动后去掉 `com.apple.quarantine` 并从新位置重新打开（做法同 LetsMove），新位置的 GUI 重新注册登录项、拉起后台、打开引导页。
- `scripts/build-app.sh`：`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=<git describe>"`、`swiftc -O -swift-version 5 -target arm64-apple-macos13.0`，复制两个 plist 并 `plutil -lint`，先给 `agentrelay` 再给整个包做 ad-hoc 签名，最后 `codesign --verify --deep --strict --verbose=2`。

## 规格没写、本任务自己定的细节

1. **名字。** launchd 服务名 `com.agentrelay.agent`，bundle ID `com.agentrelay.AgentRelay`，GUI 可执行文件 `AgentRelayApp`。GUI 不能叫 `AgentRelay`：APFS 默认不分大小写，会和 `Contents/MacOS/agentrelay` 冲突（`TestBundleFilesAgree` 守住）。拿到 Developer ID 后可以换成自己的域名，改 `internal/launchd` 的常量和 `macapp/` 里的三处即可，测试会核对它们一致。
2. **数据目录里的文件。** `agentrelay.db`、`agentrelay.lock`、`control.sock`、`guard.sock`、`logs/serve.log`。日志暂不轮转。
3. **control.sock 一个连接一个请求。** 请求和回复各一行 JSON。Swift 和 CLI 都不用维持连接，拒绝发生在读请求之前，也就不依赖请求内容。
4. **control.sock 也拒绝沙箱里的对端。** design 只要求按 `proc.Managed` 拒绝。AI 运行的一切都在执行器的沙箱里，沙箱不能退出，所以沙箱判据能补上任务 7 记下的缺口（子孙进程脱离进程组、父进程在两次扫描之间退出时没被记录）。正常的客户端（Finder 启动的 GUI、终端里的 CLI）都不在沙箱里；用户在自己的 Kiro CLI、Codex 会话里让 AI 运行 `agentrelay status` 会被拒，这正是想要的。风险：如果 Kiro IDE 在沙箱里运行钩子，`ide-notify` 会被拒，任务 18 实测时要确认（见「对规格的影响」1）。
5. **钥匙串测试不碰登录钥匙串。** 用 `SecKeychainCreate` 在 `t.TempDir()` 里建临时钥匙串。按 Security 的源码（`StorageManager.cpp` 的 `shouldAddToSearchList`，rdar://13529331），只有登录钥匙串和系统钥匙串在创建时加入搜索列表，所以临时钥匙串不改用户的搜索列表和默认钥匙串；`TestTempKeychainLeavesUserKeychainsAlone` 用 `security list-keychains -d user` 和 `default-keychain -d user`（只列名字）核对前后一致。测试不调用 `SecKeychainDelete`：它会重写用户的搜索列表偏好设置；临时文件随 `t.TempDir()` 删除。
6. **`Set` 不改写别的程序的条目。** 开发中实测（`TestOtherBinaryIsDenied` 的探索版本）：另一个二进制对它读不了的条目调用 `SecItemUpdate` 成功了，创建者随后读到的是新值，但条目仍然只信任创建者。也就是说改写之后改写者自己仍然读不到，覆盖毫无用处，还会替换掉主人的凭据。所以 `Set` 发现条目已存在时先 `Get`，读不了就返回 `ErrAccessDenied`。另一个二进制删除这个条目得到 -25244（`errSecInvalidOwnerEdit`），同样映射为 `ErrAccessDenied`。
7. **「另一个二进制」怎么造。** 复制测试程序，用 `codesign --force --sign - --identifier agentrelay.secret.other` 重新 ad-hoc 签名：代码相同，cdhash 不同（测试里先断言两者 CDHash 不同），等价于 P20 里两个只差 `-X` 变量的程序，省掉测试里调用 `go build`。同一个程序在另一个进程里能读（先断言），换成重签的副本读得到 `ErrAccessDenied`，没有弹窗（子进程 60 秒超时，弹窗会变成失败而不是挂住）。
8. **停止的期限。** `StopTimeout` 默认 30 秒（每个运行 SIGTERM、`proc.Grace` 5 秒、SIGKILL 和回收），调度器超出 2 秒后不再等，其余组件最多 5 秒；LaunchAgent 的 `ExitTimeOut` 设为 60 秒，launchd 的 SIGKILL 晚于这些。
9. **launchd 的重启策略。** `KeepAlive` 为 `{SuccessfulExit: false}`：崩溃或出错退出时重启，`agentrelay stop` 之后（退出码 0）保持停止，下次登录时 `RunAtLoad` 再启动。第二个实例以 1 退出：开发时如果有一个 `--foreground` 实例占着数据目录，launchd 的实例会每 10 秒重试一次，前者停下后自动接上。
10. **`stop` 等到什么时候。** 等 `control.sock` 不再应答（它最后关），再等对端进程退出（`kill(pid, 0)`），这样紧接着的 `start` 不会撞上还没退出的旧进程。对端就是自己时（测试里后台在同一进程）只等 socket。
11. **退出码。** `status` 在后台不运行时为 3，`doctor` 有 ✗ 时为 1，`ide-notify` 总是 0，参数错误为 2。
12. **占位的引导页。** 任务说明要求用空实现跑通、`setup` 能打印地址，所以空实现真的在 `127.0.0.1:0` 监听，只回 503；票据不校验，因为这里没有任何可访问的东西。任务 15 用真正的服务替换 `Components.Setup`。
13. **移动应用的授权方式**选 AppleScript 的 `with administrator privileges`：不需要额外权限；`NSWorkspace.requestAuthorization(to: .replaceFile)` 要 `com.apple.developer.security.privileged-file-operations`。移动后去掉隔离属性再打开，否则新位置的副本可能再次被隔离运行。
14. **测试里的 socket 目录**用 `os.MkdirTemp("", …)`（测试结束删除）：`t.TempDir()` 的路径带测试名，加上 `control.sock` 可能超过 104 字节，与 `internal/guard` 的测试相同。
15. **App Translocation 的判断。** GUI 用 `SecTranslocateIsTranslocatedURL`；`doctor` 是 Go 进程，按 macOS 隔离运行时的路径特征（含 `/AppTranslocation/`）判断，不为它引入 CoreFoundation 的 URL 调用。
16. **`pick_folder` 回 `realpath(3)` 的结果**，保留 `/private` 前缀，与 Go 的 `filepath.EvalSymlinks` 一致；`URL.resolvingSymlinksInPath` 会去掉 `/private`。
17. **GUI 进程的寿命。** design 说引导期间常驻；这里定为 1 小时没有请求就退出，后台需要时用 `open -a` 拉起，后台连不上 2 分钟也退出。
18. **钥匙串初始化失败不阻止后台启动**，只记日志：之后每次读写钥匙串都返回这个错误，引导页和 doctor 能看到。

## 守护测试

| 守护 | 测试函数 |
| --- | --- |
| 受管执行器进程（发 `stop`）、它的子进程（发 `ticket`）、它用 `/usr/bin/sandbox-exec -p '(version 1)(allow default)'` 包住的子进程、脱离进程组并被 launchd 收养的孙进程（先断言父进程是 1、进程组不是执行器的、`proc.Managed` 为真）连接 `control.sock` 都被拒，原因码 `managed`，`Stop`、`Ticket`、`IDENotify` 一次都没被调用；执行器以外的沙箱进程被拒，原因码 `sandboxed`；非受管进程（替 IDE 钩子）发出的一条 `ide-notify` 原样到达处理函数 | `internal/control` `TestPeerChecks`（6 个子测试） |
| `control.sock`、`guard.sock` 是 socket 且权限 0600，数据目录 0700（预先建成 0755 的被收紧），数据库和锁文件 0600；停止后两个 socket 都不在；`CheckFiles` 能报出放宽的权限 | `internal/app` `TestFilePermissions`；`internal/control` `TestSocketFile`（旧 socket 被替换、在监听的不被替换、普通文件不被替换、超长和相对路径被拒、`Close` 删除文件）；`cmd` `TestDoctor` |
| 单实例：同一进程里第二个 `Run` 得到 `AlreadyRunningError`（PID 正确），第一个照常应答；停止后锁释放，能再启动。两个 `serve` 进程：第二个以 1 退出并报「已有后台实例在运行（pid <第一个>）」 | `internal/app` `TestSingleInstance`；`cmd` `TestServeProcesses` |
| `start`、`stop` 幂等（假 launchctl）：第一次 `start` 只调用 `print`、`kickstart` 各一次；再次 `start` 不调用 launchctl、后台 PID 不变；`stop` 后再 `stop` 只说没在运行、退出码 0、不调用 launchctl；没注册时 `start` 只调用 `print`，提示双击应用，以 1 退出 | `cmd` `TestStartStopAreIdempotent` |
| stop 时先停接单，运行中的任务被取消、进程回收、结果报告后后台才停渠道并返回：事件顺序为 `stop_intake`、`shutdown`、`run_returned`、`shutdown_done`，之后才是 `channels_stopped` 和调度循环退出；运行里的真实进程（`proc.Start` 的 `/bin/sleep`）在 `Run` 返回时已不在；结果为 `cancelled`；停接单之后 `Shutdown` 里再起的运行被拒（没有 `late_run_started`） | `internal/app` `TestStopReapsRunsBeforeExit`（`executortest` 夹具的 `Script`） |
| 运行不理会取消时，后台在期限后返回 `ErrStopTimeout`；组件出错时按同一顺序停止 | `TestStopDeadline`、`TestComponentFailureStops` |
| `serve` 收到 `stop` 和 SIGTERM 都以 0 退出，`stop` 返回时进程已退出，socket 已删除 | `cmd` `TestServeProcesses` |
| 钥匙串：读写往返、不存在、换行值和空值被拒（被拒的值不改动条目）、删除幂等 | `internal/secret` `TestRoundTrip` |
| 查询、更新、删除只在指定的钥匙串里进行，不落到登录钥匙串 | `TestKeychainsAreSeparate` |
| 另一个二进制读得到 `ErrAccessDenied`，改写和删除也被拒，创建者的值不变；它读得到自己的条目，创建者读它的条目同样被拒 | `TestOtherBinaryIsDenied` |
| 测试前后用户的钥匙串搜索列表和默认钥匙串不变，临时钥匙串不在搜索列表里 | `TestTempKeychainLeavesUserKeychainsAlone` |
| 登录钥匙串上的往返（只在 `AGENTRELAY_KEYCHAIN_TEST=1` 时运行，本任务没有运行） | `TestLoginKeychain` |
| 其余：ping、status、ticket 的地址格式、停止中不发票据；格式不对的票据不发出；坏请求、未知操作、没有处理函数；GUI 请求往返、取消、重复回答、提交超时撤回、拉不起 GUI、放回队首、关闭；占位引导页只在回环地址回 503；`Build` 拿到迁移过的数据库和 `guard.sock`；GUI 请求时拉起应用、开发构建里返回 `gui_unavailable`；`AppBundle`；`setup` 打印和打开地址、每次新票据；`status` 输出；`doctor` 各项；应用位置判断；`ide-notify` 进程交出 stdin、没有后台时仍以 0 退出；launchctl 的退出码；包内 plist、Info.plist、Swift 源码和构建脚本里的名字一致 | `TestPingTicketStatusStop`、`TestMalformedTicketIsNotSent`、`TestBadRequests`、`TestGUIRoundTrip`、`TestGUIQueueEdges`、`TestStatusTicketAndPlaceholderPage`、`TestBuildGetsDeps`、`TestGUIRequestStartsTheApp`、`TestDefaultGUILauncherNeedsTheBundle`、`TestAppBundle`、`TestSetupPrintsAndOpensTheAddress`、`TestStatus`、`TestDoctor`、`TestLocationFinding`、`TestIDENotify`、`TestLoadedAndKickstart`、`TestBundleFilesAgree` |

## 命令和结果

最终一轮在 `54eca25` 上运行（2026-12-07 04:59，机器负载约 9，别的 agent 同时在跑测试），脚本把输出写进日志、末尾写 `END`：

- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 ./...`：全部 `ok`（cmd/agentrelay、app、control、core、executor、executor/codex、executor/codexapp、executor/executortest、executor/kiro、guard、im/dingtalk、kiroauth、launchd、plaincopy、policy、proc、pushproxy、putback、relay、secret、snapshot、store、task、worktree）。
- `go test -race -count=1 ./internal/control/... ./internal/app/... ./internal/secret/... ./cmd/...`：全部 `ok`。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- `scripts/build-app.sh`：通过，见下。
- 开发中另跑过 `go test -v` 各新包和 `-race` 单包，结束后 `ps` 没有残留的测试进程。

### `scripts/build-app.sh`

```
dist/AgentRelay.app/Contents/Info.plist: OK
dist/AgentRelay.app/Contents/Library/LaunchAgents/com.agentrelay.agent.plist: OK
--prepared:…/dist/AgentRelay.app/Contents/MacOS/agentrelay
--validated:…/dist/AgentRelay.app/Contents/MacOS/agentrelay
dist/AgentRelay.app: valid on disk
dist/AgentRelay.app: satisfies its Designated Requirement
built dist/AgentRelay.app (fac9e54-dirty)
```

`swiftc`（Apple Swift 6.2.4，`-swift-version 5`）没有警告。包里的文件：`Contents/Info.plist`、`Contents/Library/LaunchAgents/com.agentrelay.agent.plist`、`Contents/MacOS/AgentRelayApp`、`Contents/MacOS/agentrelay`（两者都是 `Mach-O 64-bit executable arm64`）、`Contents/_CodeSignature/CodeResources`。`codesign -dvv`：包 `Identifier=com.agentrelay.AgentRelay`、`Signature=adhoc`；`agentrelay` `Identifier=com.agentrelay.agentrelay`、`Signature=adhoc`。`git check-ignore` 确认 `dist/` 被忽略。

### 本机实测：`--foreground` 和临时 `--data-dir`

用构建出的 `dist/AgentRelay.app/Contents/MacOS/agentrelay`，数据目录 `mktemp -d /tmp/ar-t14-run.XXXX` 下的 `data`（结束后用相对路径 `rm -r` 删掉）。票据在输出里替换成 `<ticket>`。

```
serve --foreground（后台运行，pid 88872）
status        → 后台：正在启动（pid 88872，版本 fac9e54，已运行 0s）/ 数据目录 / 程序 / 线路：还没有配置… / 任务：没有正在做…  exit 0
setup --no-open → 后台已在运行（pid 88872）。/ 引导页：http://127.0.0.1:58169/setup#<ticket>  exit 0
curl http://127.0.0.1:58169/setup → 503「AgentRelay 的引导页还没有完成。」
start         → 后台已在运行（pid 88872）。exit 0
start（再次）  → 后台已在运行（pid 88872）。exit 0
serve（第二个）→ 已有后台实例在运行（pid 88872），这次不启动。exit 1
ide-notify    → exit 0（日志：ide-notify: 27 bytes (truncated false), no handler yet）
doctor        → ✓ 后台：正在运行（pid 88872，版本 fac9e54）
                ✓ 数据库：能打开（结构版本 1，21 张表）
                ✗ 登录项：后台没有注册为登录项…（真实 launchctl print，退出码 113）
                ! 应用位置：…/dist/AgentRelay.app，不是推荐的位置
                ✓ 文件权限：数据目录 0700，control.sock 和 guard.sock 0600
                exit 1
ls -la        → drwx------ 数据目录；-rw------- agentrelay.db、-shm、-wal、agentrelay.lock；srw------- control.sock、guard.sock
stop          → 正在停止后台（pid 88872），先结束运行中的任务…… / 后台已停止。exit 0；serve 进程 exit 0
stop（再次）   → 后台没有在运行。exit 0
status        → 后台没有运行。运行 agentrelay start，或双击 AgentRelay.app。exit 3
start（已停、没注册）→ 后台还没有注册为登录项，或在「系统设置 → 通用 → 登录项」里被关掉了。/ 双击 AgentRelay.app 完成注册…  exit 1
停止后的文件  → 只剩 agentrelay.db 和 agentrelay.lock（两个 socket、-wal、-shm 已删除）
serve 日志    → app: running … / ide-notify: 27 bytes … / control: stop requested by peer=88906 / app: stopping (control.sock) / app: stopped
```

第一次 `status` 报「正在启动」：脚本只等到 `control.sock` 能应答，这时组件还在启动，状态如实显示。这一轮唯一调用的真实 launchctl 是只读的 `print`；`kickstart` 只在已注册时调用，这里没有调用。

## 关键反证

每项临时改一处代码，只跑对应测试，看到失败后恢复（文件还没提交时用备份复制回去），恢复后测试重新通过。

- **`control.sock` 去掉 `proc.Managed` 这一项**（`checkPeer` 里 `if managed` 改成 `if managed && false`）：`TestPeerChecks` 失败。执行器进程发出的 `stop` 被执行（回复 `ok`、`State: stopping`，`Stop` 被调用）；执行器的子进程拿到了引导页地址 `http://127.0.0.1:40123/setup#tkt_…`；脱离进程组的孙进程伪造的 `ide-notify` 被接受。沙箱里的子进程仍被沙箱判据拦下，但原因码变成 `sandboxed`，测试同样报错。也就是说，AI 进程能连上这个 socket（P18），没有这一项它就能拿票据、停后台、伪造 IDE 推送。
- **后台不等调度器回收完就继续**（`shutdownScheduler` 里在 `Shutdown` 的结果之前塞一个 `nil`）：`TestStopReapsRunsBeforeExit` 失败，事件为 `stop_intake, channels_stopped, shutdown, shutdown_deadline, run_ctx_done`，没有 `run_returned`：渠道在运行结束前就停了，运行的结果没人记录。
- 开发中的观察（不是反证，是加上第 6 条检查的原因）：没有「先确认是自己的条目」那一步时，另一个二进制的 `set` 返回成功，创建者随后读到 `from-other`。

## 接口说明

### `internal/app`：最后组装时要注入的接口

`cmd/agentrelay serve` 现在用 `app.Options{DataDir, Version, Log}` 运行空组件。最后组装时加上 `Build`：

```go
err := app.Run(ctx, app.Options{
	DataDir: dir, Version: version, Log: logger,
	Build: func(d app.Deps) (app.Components, error) {
		// d.DataDir、d.Executable（本程序解析后的真实路径：Kiro 钩子命令和 IDE 钩子用它）、
		// d.DB（已迁移）、d.Guard（guard.sock，kiro.Executor.Guard）、d.GUI（GUI 请求）、d.Log
		return app.Components{Scheduler: s, Channels: ch, Setup: setupSrv, Ops: ops, IDENotify: ide.Notify}, nil
	},
})
```

| 接口 | 方法 | 约定 | 由谁实现 |
| --- | --- | --- | --- |
| `Scheduler` | `Run(ctx) error` | 领取并运行轮次，直到 `ctx` 取消；提前返回错误会让后台按停止流程退出（退出码 1，launchd 重启） | 任务 11 |
| | `StopIntake()` | 立即返回；之后不再启动轮次，新到的消息留在数据库里等下次启动 | |
| | `Shutdown(ctx) error` | 只调用一次，在 `StopIntake` 之后：取消所有运行，等执行器报告进程回收完并记下结果；`ctx` 先到期时强制结束剩下的运行，记为中断（下次启动按 R7.2 重放），返回 `ctx.Err()` | |
| | `Tasks(ctx) ([]control.Task, error)` | 有轮次正在做、等确认或排队的任务，给 `status` | |
| `Channels` | `Run(ctx) error` | 保持 IM 连接；在调度器 `Shutdown` 之后才被取消，所以停止时还能更新卡片 | 任务 16、17（经任务 11 的注册表） |
| | `Lines(ctx) ([]control.Line, error)` | 各线路：渠道、执行器、`setup_profile` 的线路状态和暂停原因、连接、登录 | |
| `Setup` | `Run(ctx) error` | 在 `127.0.0.1` 的随机端口提供引导页，直到 `ctx` 取消 | 任务 15 |
| | `Ticket(ctx) (control.Ticket, error)` | 签发一次性票据：`Ticket{Port, Value}`，`Value` 只能是 16–512 个 `[A-Za-z0-9_-]`，否则不会发给客户端 | |
| `Ops` | `Run(ctx) error` | 心跳、依赖检查、每日状态 | 任务 19 |
| `IDENotify` | `func(ctx, event []byte, truncated bool) error` | `agentrelay ide-notify` 的 stdin 原样（最多 1 MiB，`truncated` 表示被截断）；10 秒内返回 | 任务 18 |

- 需要 GUI 会话的操作用 `d.GUI.Submit(ctx, control.GUIPickFolder, control.PickFolderParams{…})`，返回结果的 JSON，失败时为 `*control.GUIError`（`Code` 见下表）；`ctx` 由调用方定期限，文件夹面板要留出用户挑选的时间。
- 后台启动时调用一次 `executor.WriteGitConfig(DataDir, Home)`（任务 7 的接口说明）由组装处负责，这里没有做。
- `app.ErrStopTimeout`、`*app.AlreadyRunningError` 是 `Run` 的两种已知错误。

### `control.sock` 协议（供 Swift 和 CLI）

位置 `<应用数据目录>/control.sock`，权限 0600，目录 0700。每个连接发一行 JSON 请求、收一行 JSON 回复，然后关闭。请求和回复的字段见 `internal/control/protocol.go`。

| `op` | 请求字段 | 成功回复 |
| --- | --- | --- |
| `ping` | — | `pid`、`version`、`state`（`starting`、`running`、`stopping`） |
| `status` | — | `status`：`pid`、`version`、`state`、`started_at`、`data_dir`、`executable`、`lines[]`（`channel`、`executor`、`state`、`pause_reason`、`connection`、`login`）、`tasks[]`（`number`、`channel`、`workspace`、`state`、`since`、`queued`）、`notes[]` |
| `stop` | — | `pid`、`state: stopping`；回复发出后后台开始停止 |
| `ticket` | — | `url`：`http://127.0.0.1:<端口>/setup#<票据>`；停止中回 `stopping` |
| `ide-notify` | `event`（字节，JSON 里是 base64）、`truncated` | — |
| `gui-next` | `wait_ms`（最多 60000） | `request`：`id`、`kind`、`params`；等待期间没有请求时没有 `request` |
| `gui-result` | `id`，以及 `result`（对象）或 `error`（错误码）加 `message` | —；请求已结束或不存在时回 `unknown_request` |

- 失败回复：`ok: false`，`error` 为 `refused`（对端在受管执行器进程树或沙箱里）、`bad_request`、`unknown_op`、`unavailable`、`stopping`、`unknown_request`、`failed`，`message` 是给人看的中文说明，不含凭据和票据。
- 拒绝发生在读请求之前，回复照样是一行 JSON；客户端写请求失败时仍应读回复（Swift 客户端设了 `SO_NOSIGPIPE`，进程忽略 `SIGPIPE`）。
- 请求一行最多 4 MiB，回复最多 4 MiB；读请求和写回复的期限 10 秒（`gui-next` 再加等待时间）。
- 客户端判断后台不在：连接时 `ENOENT` 或 `ECONNREFUSED`。等后台就绪：轮询 `ping` 直到 `state` 为 `running`。

### GUI 请求（供任务 15）

| `kind` | `params` | `result` | 错误码 |
| --- | --- | --- | --- |
| `pick_folder` | `prompt`（面板上的说明，可选）、`directory`（起始目录，可选） | `path`：`realpath` 后的真实路径 | `cancelled`、`failed` |
| `app_location` | — | `path`（GUI 运行的位置）、`translocated`、`original_path`（隔离运行时用户放应用的位置）、`recommended`（在 `/Applications/AgentRelay.app` 或 `~/Applications/AgentRelay.app` 且没有隔离运行） | — |
| `move_app` | — | `path`（新位置）。成功时 GUI 先注销登录项，后台随之停止，新位置的 GUI 重新注册、打开新的引导页，所以这个回答通常到不了后台，页面只会断开 | `target_exists`（`/Applications` 已有 `AgentRelay.app`，`message` 为路径，后台还在）、`failed`（GUI 重新注册登录项、弹框、重开引导页） |
| `notification_permission` | — | `granted` | — |
| `notify` | `title`、`body` | `delivered`（没有通知权限时为假，不会触发授权框） | — |
| `login_item` | `action`：`status`、`register`、`unregister` | `status`：`enabled`、`requires_approval`（在「登录项」里被关掉）、`not_registered`、`not_found` | `failed`、`unsupported`；`unregister` 会停掉后台，回答到不了 |

- 不认识的 `kind` 回 `unsupported`。`Submit` 在拉不起 GUI 进程（开发构建不在应用包里，或 `open -a` 失败）时返回 `gui_unavailable`。
- 点 GUI 发出的通知会重新打开引导页（新票据），引导页按 R1.2 从最早没通过的一步开始，也就是通知说的那一步。
- 后台拉起 GUI 用 `open -a <应用> --args --gui-requests`；这个参数下 GUI 不注册登录项、不开浏览器，只处理请求。

## 没做完的事和阻塞

**需要主人在场的真机项（会改动系统设置，按要求留到最后的走查）**，都没有做：

- 从 Finder 双击含空格路径的应用：不打开 Terminal，注册登录项（触发「后台项目已添加」通知），等后台就绪，在默认浏览器打开引导页；关闭页面后后台继续运行；再次双击打开同一个后台的引导页。
- 重启电脑后登录项拉起后台；在「系统设置 → 通用 → 登录项」里关掉后 `agentrelay doctor` 报 ✗。**未证实：** 被关掉的 SMAppService 代理，`launchctl print gui/<uid>/com.agentrelay.agent` 是否也以 113 退出（本机只实测了从没注册过的服务）。不是的话，doctor 要改成问 GUI 的 `login_item status`。
- 已注册时 `agentrelay start` 的真实 `launchctl kickstart`；`stop` 之后 launchd 不重启、出错退出时重启（`KeepAlive`）；`ExitTimeOut`。
- GUI 请求：`NSOpenPanel`、通知授权和发通知（ad-hoc 签名的应用能否用 `UNUserNotificationCenter` 待实测）、点通知回到引导页、移动到 `/Applications`（管理员直接移动；普通用户的 AppleScript 授权框和退到 `~/Applications`，P21 没有普通用户账号）、移动后从新位置重启并重新注册、下载的隔离 ZIP 解压后 `SecTranslocateIsTranslocatedURL` 的判断、后台用 `open -a` 拉起 GUI。
- 走查步骤建议：`scripts/build-app.sh` → 把 `dist/AgentRelay.app` 压成 ZIP 放到「下载」并从浏览器下载一次（带隔离属性）→ 解压到含空格的目录双击 → 引导页出现后运行 `agentrelay status`、`doctor` → 在「登录项」里关掉再运行 `doctor` → 重启 → `stop`、`start` → 由引导页（任务 15 之后）触发选文件夹、移动应用和通知。

**其他：**

- 调度器、渠道、引导页、运维、`ide-notify` 的处理都是空实现，`status` 的线路和任务因此为空；`doctor` 只有基础检查。
- Swift 代码只有编译检查，没有自动化测试。
- `logs/serve.log` 不轮转。
- `TestLoginKeychain`（登录钥匙串往返）按要求没有运行。

## 对规格的影响

本任务没有改 `design.md`、`requirements.md`、`tasks.md`，建议如下：

1. design「macOS 分发及启动」`control.sock` 的对端校验：在「受管进程树」之外加一句「对端在沙箱里（`sandbox_check`）时同样拒绝」，理由见「规格没写」第 4 条（补上脱离进程组的子孙进程没被记录的缺口）。任务 18 实测 IDE 完成推送时要确认 Kiro IDE 运行钩子时不在沙箱里；如果在，只对 `ide-notify` 放开沙箱判据。
2. design「macOS 分发及启动」的钥匙串一段和 tasks.md「现有代码的去留」`internal/secret` 一行：
   - 实测别的程序能用 `SecItemUpdate` 改写它读不了的条目的数据（条目仍只信任创建者），删除得到 -25244。AgentRelay 的 `Set` 因此不改写别人的条目，返回 `ErrAccessDenied`。
   - 所以「读到 -25293 时请用户重新粘贴」不够：旧条目（开发包每次重新构建之后的、旧路径用 `/usr/bin/security` 写的）AgentRelay 既读不了也删不掉，要先在「钥匙串访问」里删除（服务名 `agentrelay.*`），或用 `security delete-generic-password -s <服务> -a <账号>`（`security` 自己建的条目它能删），再粘贴。表格里「旧路径用 `security` 写过的条目需要重新写入一次」建议改成「先删除旧条目，再写入」。Developer ID 签名的发行包按签名主体识别，升级后不受影响。
3. requirements R1.5 和 design「网页引导和草稿状态」欢迎页：注册登录项触发的「后台项目已添加」通知出现在引导页之前，因为正是注册让后台跑起来、才有引导页。建议这个预告和 Gatekeeper 的「从互联网下载」确认一样放在下载页和压缩包里，欢迎页事后说明。
4. design「macOS 分发及启动」`stop` 一句「按 R5.7 的路径取消并回收」：建议写明后台停止只取消并回收进程，这一轮按 R7.2 记为中断、下次启动时重放，卡片写「后台停止了，重启后接着做」，而不是本人的「停止」（`not_done(cancelled)`）。`app.Scheduler.Shutdown` 的注释按这个写，由任务 11 定。
5. design「macOS 分发及启动」和 EDR 放行说明（R8.4）：写入 launchd 服务名 `com.agentrelay.agent`、bundle ID `com.agentrelay.AgentRelay`、包内两个可执行文件 `Contents/MacOS/AgentRelayApp`（GUI）和 `Contents/MacOS/agentrelay`（后台和命令行），以及 `KeepAlive`（只在出错退出时重启）、`ExitTimeOut` 60 秒、停止期限 30 秒。
6. design「网页引导和草稿状态」欢迎页的「帮我移过去」：写明移动时后台会停（先注销登录项），引导页断开，新位置的应用打开新的引导页；`/Applications` 已有 `AgentRelay.app` 时不覆盖，提示用户处理；普通用户用 AppleScript 的管理员授权，取消时移到 `~/Applications`。
7. design「macOS 分发及启动」GUI 进程「引导期间常驻」：落实为 1 小时没有请求就退出，后台需要时用 `open -a … --args --gui-requests` 拉起。
8. design「数据模型」或「macOS 分发及启动」：数据目录的路径要让 `control.sock` 不超过 103 字节（目录约 90 个字符以内），默认位置没有问题，`--data-dir` 太长时后台报错退出。数据目录里的文件名见「规格没写」第 2 条。
9. tasks.md 任务 14 的验证一句：真机项（Finder 双击、重启后登录项、关掉登录项后 doctor）目前阻塞，见上；守护测试已包含沙箱里的子进程。另建议把「被关掉的登录项在 `launchctl print` 里是什么样」列为走查时的检查项。

## 清理

- 本机实测的数据目录 `/tmp/ar-t14-run.*` 已用相对路径 `rm -r` 删除；测试的临时目录由测试删除；`/tmp/ar-t14-logs/`（命令日志）在提交本记录后删除。
- 没有残留的 `serve`、测试或 `sleep` 进程（`ps` 检查）；没有用 `pkill` 一类按模式结束进程。
- `dist/AgentRelay.app` 保留（被 `.gitignore` 忽略），供走查使用。
