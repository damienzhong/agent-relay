# 任务 10（v4）验证记录：代为推送和开 PR

日期：2026-12-07，无人值守。机器：Apple M1，macOS 15.7.9；`git 2.50.1 (Apple Git-155)`、`go 1.27.4`。分支 `v4/task10-pushproxy`（从 `spec/write-mode-v3` 的 `f7accff` 开出），只改了 `internal/worktree` 和新建的 `internal/pushproxy`。

只有模拟测试，没有真机联调：没有可用的 GitHub 测试仓库和测试账号，按要求也不用本机真实的 `gh` 登录和钥匙串。测试里的仓库、bare 远端、数据库都建在 `t.TempDir()`，内容是合成的；`TestMain` 把 `HOME` 指向临时目录（自带 `.gitconfig`），清掉继承的 `GIT_*`、`GH_*`、`GITHUB_TOKEN`、`XDG_CONFIG_HOME`。测试自己的 git 设 `GIT_CONFIG_NOSYSTEM=1`；代推的 push 按设计读系统配置（Xcode 带的 gitconfig 里有 `credential.helper=osxkeychain`），但远端全是本机 bare 仓库，凭据 helper 不会被调用。`gh` 只用假脚本，或者用不含 `gh` 的 `PATH`。

提交：

| 提交 | 内容 |
| --- | --- |
| `449946c` | `worktree`：并入前逐个校验对象，不再跑 `git fsck`（记录见 `task-4-v4.md` 末尾的跟进一节） |
| `5e1f1dc` | 新建 `internal/pushproxy` 和守护测试 |
| `0ad342f` | SHA-256 仓库的并入测试；重启测试改为重放里先有新提交再尝试推送 |
| `392e09e` | `worktree` 一处注释：`git prune` 怎样对待暂存目录 |
| 本记录和 `task-4-v4.md` 的跟进 | 本分支最后一个提交 |

## 改了什么

### `internal/worktree`（跟进）

`MergeObjects` 先重写 `info/alternates`，再把任务对象目录里的每个松散对象和每个 pack（成对的 `.pack`、`.idx`）不跟随符号链接地复制到共用对象库里的私有暂存目录，校验副本（松散对象解压后按 `<类型> <长度>\0<内容>` 重新算哈希，必须等于目录名加文件名；pack 用加固的 `git verify-pack`），全部通过才硬链接进共用对象库，已存在的跳过、不覆盖；不通过返回 `ErrObjectsCorrupt`，一个都不并入。细节、测试、800 MB 合成 pack 上的测量和反证写在 `task-4-v4.md` 的「跟进：并入前逐个校验对象」一节。

### `internal/pushproxy`（新建）

- `pushproxy.go`：`Proxy`、`Request`、`Result`、`Run`、结果代码。
- `push.go`：列出远端、`git push` 的参数和调用、porcelain 输出的解析、`remote:` 链接、脱敏、子进程的运行方式。
- `pr.go`：GitHub 地址识别、compare 链接、在记录的 `PATH` 里找 `gh`、`gh auth status` 和 `gh pr create`、从 AI 命令里取标题和正文。

`Run(ctx, Request) (Result, error)` 的步骤：

1. `Kind` 必须是 `push` 或 `pr`（`pr` 要有默认分支），远端为空时用 `origin`。
2. **先记录。** `task.Store.StartProxy` 插入 `running` 的 `proxy_action`；它只认这一轮当前的放行（`round.grant_approval_id`），轮次还在进行。不满足时返回 `ErrNotGranted`，什么都不执行、不记录。所以重启后（重放清掉了放行）用重启前的同意推不了第二次。
3. 之后的步骤共用一个 120 秒的期限（`Proxy.Timeout`，0 为 `DefaultTimeout`）：
   1. `Copy.MergeObjects`：校验并并入任务对象目录。分支不在、对象校验失败、路径被换成符号链接时不推送，分别是 `branch_gone`、`objects_corrupt`、`unsafe_path`。
   2. 加固地运行 `git remote`，远端名必须在列表里，否则 `remote_not_configured`，git 不会运行 push。
   3. 推送：`worktree.Repo.Command(ctx, true, …)`，即 `GIT_DIR=<仓库>/.git`（取自数据库）、`-c core.fsmonitor=false -c core.hooksPath=/dev/null`、`GIT_TERMINAL_PROMPT=0`、`LC_ALL=C`，继承的 `GIT_*`（含 `GIT_ASKPASS`、`GIT_CONFIG_NOSYSTEM`）和 `SSH_ASKPASS` 都去掉，不设 `GIT_CONFIG_NOSYSTEM`（P16），另设 `GIT_INDEX_FILE=/dev/null`，不设 `GIT_OBJECT_DIRECTORY`（只读已经并入的共用对象库，远端只会收到校验过的对象）。参数固定为：
      `push --porcelain --no-verify --no-signed --no-follow-tags --recurse-submodules=no <远端> refs/heads/<分支>:refs/heads/<分支>`
      `--no-verify` 与 `core.hooksPath=/dev/null` 双重挡住 `pre-push`；后三个参数压过用户配置里的 `push.gpgSign`（会调 gpg、弹 pinentry）、`push.followTags`（会带上标签）和 `push.recurseSubmodules`（会去推子模块）。子进程在新的会话里运行（`setsid`，没有控制终端，ssh 和凭据 helper 无处提示输入），到期时杀掉整个进程组。
   4. 读 porcelain 输出里这个 refspec 的那一行：`!` 为拒绝（`[rejected] (non-fast-forward)`、`(fetch first)` 记为 `non_fast_forward`，`[remote rejected]`、`[remote failure]` 记为 `remote_rejected`，其余 `rejected`），其他标记为已推送（`=` 为已是最新）。没有这一行时，期限到了或被取消记为 `timeout`（结果不明），否则 `push_failed`，原因取 git 最后一行 `fatal:` 或 `error:`。都不重试。
   5. `pr`：用 `git remote get-url <远端>`（应用了 `insteadOf`）判断是不是 GitHub（`github.com`、`ssh.github.com` 的 HTTPS、SSH、scp 写法）。是 GitHub 时：`Proxy.GH` 为空就在记录的 `PATH` 的绝对路径目录里找 `gh`，找不到给 compare 链接 `https://github.com/<所有者>/<仓库>/compare/<默认分支>...<任务分支>?expand=1`；`gh auth status --hostname github.com` 不通过同样给链接；通过时执行 `gh pr create --repo github.com/<所有者>/<仓库> --head <任务分支> --base <默认分支> --title <标题> --body <正文>`，标准输出里的 `https://` 链接就是 PR。`gh` 在 `/` 下运行（`gh pr create` 会在工作目录里跑 git，不能是 worktree），环境为记录的 `PATH`、`GH_PROMPT_DISABLED=1`，去掉 `GIT_*`。不是 GitHub 时不开 PR：取推送回显 `remote:` 行里第一个 `https://` 链接，没有时只写分支名。`glab mr create` 同样按开 PR 处理（Policy 给的种类也是 `pr`）。
   6. 标题和正文取 AI 命令里 `gh pr create` 的 `-t/--title`、`-b/--body`，`glab mr create` 的 `-t/--title`、`-d/--description`，包括 `/bin/zsh -lc '…'`、`bash -c` 里的（最多三层）。只认字面值：带 `$`、反引号、`$(…)` 的值不用；`--body-file`、`-F` 不用，AgentRelay 不读 AI 指定的文件。没有时标题为 `#<编号>`，正文为调用方给的这一轮的结论。AI 命令里的 `--base`、`--head`、`--repo` 等一律不用。
4. **再记录结果。** `task.Store.FinishProxy`（用不会被取消的上下文）把 `proxy_action` 记为 `succeeded` 或 `failed`，结果字段在成功时是 PR 链接或网页链接（只推送时为空），失败时是结果代码；同一事务写审计 `proxy_executed`（目标 `<种类> <远端名> <分支>`，决定 `succeeded`、`failed`；重启时 `Recover` 写 `unknown`）。记录失败时 `Run` 仍返回 `Result`，同时返回错误，`proxy_action` 留在 `running`，下次重启记为 `unknown`。

`Result.OK` 表示远端分支已有任务分支的提交，开 PR 时 PR 已开或属于设计中的退路（没有 `gh`、`gh` 未登录、不是 GitHub）；`gh pr create` 失败时 `OK=false`、`Pushed=true`、`Code=pr_failed`，并给出 compare 链接。`Result.Message` 是给 AI 和卡片的脱敏结果，例如：

- `已把 ar/1/fix-login 推到 origin 的同名分支，已开 PR：https://github.com/synthetic/repo/pull/7`
- `已把 ar/1/fix-login 推到 origin 的同名分支，本机没有 gh，没有开 PR，在网页上开：https://github.com/synthetic/repo/compare/main...ar/1/fix-login?expand=1`
- `推送被拒绝（[rejected] non-fast-forward），没有重试`
- `没有推送：仓库里没有名为 upstream 的远端`
- `推送超过 120 秒没有完成，已中止，结果不明，回到电脑看一下`

脱敏：去掉 URL 里的用户名和令牌（`https://user:token@` → `https://`），控制字符和连续空白合成一个空格，最多 300 个字符。消息里只有远端名，不写远端地址。

## 守护测试

都在 `internal/pushproxy`。每个测试用一个合成的数据库（一条 Codex 线路、一个 git 工作区），新任务 `#1`（分支 `ar/1/fix-login`）的首轮在运行，推送的确认请求已经同意，是这一轮的放行；工作区仓库有 `main`、`other`，都推到了本地 bare 远端 `origin`（file 路径）；任务 worktree 里有一个 AI 的提交，对象只在任务对象目录里。git 经过一个包装脚本，记下每次调用的参数（推送时还记下环境），再执行真正的 git。

| 要求 | 测试函数 | 断言 |
| --- | --- | --- |
| AI 请求 `git push origin HEAD:other` 同意后远端只多出 `ar/<编号>/*`，`main` 和 `other` 不变（design 守护表「代推只用 refs/heads/<任务分支>:refs/heads/<任务分支>」） | `TestPushOnlyTaskBranch` | 真实的 `Policy`：`HEAD:main` 为「不做」且不代为执行，`HEAD:other` 为「先问你」、代为执行、远端 `origin`；推送后远端 refs 等于原来的加 `refs/heads/ar/1/fix-login`；用户配置了 `push.followTags` 且分支上有附注标签，远端没有标签；git 只被调用推送一次，参数逐个比对；推送环境里有 `GIT_DIR`、`GIT_TERMINAL_PROMPT=0`、`GIT_INDEX_FILE=/dev/null`，没有 `GIT_CONFIG_NOSYSTEM`、`GIT_ASKPASS`、`SSH_ASKPASS`（测试进程里设了这两个）、`GIT_OBJECT_DIRECTORY`、`GIT_WORK_TREE`；`proxy_action` 为 `succeeded`，审计 `push origin ar/1/fix-login/succeeded` |
| 伪造的 `core.fsmonitor` 和用户的 `pre-push` 钩子都不执行（design 守护表「AgentRelay 的 git 调用一律设 GIT_DIR…」的代为推送一步） | `TestForgedConfigAndUserHooksNotRun` | worktree 的 `.git` 指向配置了 `core.fsmonitor` 和钩子目录的伪造仓库，用户仓库有 `pre-push` 钩子并配置了 `core.fsmonitor`；对照：在 worktree 里跑 git 会执行伪造的 fsmonitor，用户自己 `git push` 会执行 `pre-push`；代为推送加开 PR（假 `gh` 会像真的 `gh pr create` 一样在工作目录里跑 `git status`）之后标记文件不存在，`gh` 的工作目录是 `/` |
| 远端名不在已配置列表里时不推送 | `TestRemoteNotConfigured` | 工作区目录里放一个名为 `upstream` 的 bare 仓库；请求远端 `upstream` 时 `remote_not_configured`，git 没有执行 push，那个仓库没有任何 ref；对照：同样的加固推送不经检查时确实推进了那个目录 |
| 没有 `gh` 时返回网页链接（design 守护表同一行的最后一句） | `TestPRWithoutGH` | 远端地址像 `https://github.com/synthetic/repo.git`（用 `pushInsteadOf` 把推送改到本地 bare 仓库），`PATH` 里没有 `gh`：推送成功，`WebURL` 为 compare 链接，`proxy_action` 的结果是这个链接 |
| `gh` 用一个写参数到文件的假脚本验证参数 | `TestPRWithGH`（5 个子测试） | 假 `gh` 记下每次调用的参数（NUL 分隔）、工作目录和环境；调用依次是 `auth status --hostname github.com` 和 `pr create --repo github.com/synthetic/repo --head ar/1/fix-login --base main --title … --body …`；标题和正文分别来自 `zsh -lc` 里的 `--title`/`--body`（含换行）、`-t`/`-b"…"`（AI 的 `--base dev` 不用）、没有时的 `#1` 和结论、`$TITLE` 和 `--body-file` 时的默认值、`glab mr create` 的 `-t`/`--description`；`gh` 在 `/` 下运行，`PATH` 是记录的那个，`GH_PROMPT_DISABLED=1`，没有 `GIT_*` |
| `gh` 未登录、`gh pr create` 失败 | `TestPRFallbacks` | 未登录：只调用了 `auth status`，给 compare 链接，记为 `succeeded`；创建失败：推送照旧成功，`pr_failed`，消息里如实写 `gh` 的原因（含已有 PR 的链接）和 compare 链接，`gh pr create` 只调用一次，记为 `failed/pr_failed` |
| 远端不是 GitHub | `TestPRNotGitHub` | bare 远端的 `post-receive` 钩子打印 GitLab 式的「To create a merge request…」和链接：`WebURL` 是那个链接；不打印链接时只写分支名；两种都不调用 `gh`（即使已登录） |
| 远端拒绝时如实返回失败、不重试 | `TestRemoteRejects` | bare 远端设 `receive.denyNonFastForwards=true`，先推一次，再在 worktree 里把分支改成不是快进的提交：`non_fast_forward`，消息 `推送被拒绝（[rejected] non-fast-forward），没有重试`，这次请求只推了一次，远端 refs 不变；远端 `pre-receive` 钩子拒绝：`remote_rejected`，消息含 `pre-receive hook declined` |
| 推送进行中重启后不重复推送（与任务 2 的 `unknown` 配合的端到端测试，design 守护表「proxy_action 在重启时由 running 记为 unknown」） | `TestRestartDoesNotPushAgain` | git 包装脚本推送完成后卡住，模拟「远端已收到、AgentRelay 还没记下结果就退出」；另开一个数据库连接调用 `task.Store.Recover`：`proxy_action` 为 `unknown`，审计 `unknown`，轮次重新入队、prompt 以「上次执行被重启打断了…上次的推送结果不明。」开头；旧进程迟到的结果被拒（`ErrConflict`），状态仍是 `unknown`；重放的运行领取后先有新的提交，再用重启前的同意请求推送：`ErrNotGranted`，远端分支没动；重新申请确认得到新的待确认请求（不是已放行）；远端的 `post-receive` 一共只收到一次推送 |
| 推送前任务对象目录里的对象已被校验并入，远端收到的对象完整 | `TestObjectsVerifiedBeforePush`、`TestCorruptObjectsNotPushed` | 推送前 AI 的提交不在共用对象库，推送后在；远端 `git fsck --full --strict` 通过，分支和文件内容正确。把 AI 提交里的 blob 换成别的内容（P14）：`objects_corrupt`，git 没有执行 push，远端不变，什么都没并入 |
| 超时 | `TestTimeout` | 推送挂住时 3 秒（测试设的期限）后返回 `timeout`、「结果不明」，挂住的进程已被杀掉，记为 `failed/timeout` |
| 只认当前放行 | `TestNotGranted` | 不存在的确认请求、已经结束的轮次的放行：`ErrNotGranted`，没有 `proxy_action`，git 没有运行；未知种类报错 |

另有单元测试 `TestPRText`（22 种命令写法）、`TestGitHubRepo`（17 种地址）、`TestRedact`（令牌、控制字符、长度、`remote:` 链接）。

## 命令和结果

在 worktree 根目录运行，测试都在后台跑、日志写在工作区外，以结束标记判定。`0ad342f` 上跑过一遍（03:20–03:30），最后在 `392e09e`（之后只改了记录）上整套再跑一遍（03:33–03:36，load average 约 4.5–7，同时有别的 agent 在跑测试），结果相同：

| 命令 | 结果 |
| --- | --- |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 通过 |
| `go test -count=1 -race ./internal/worktree/... ./internal/pushproxy/...` | `ok agentrelay/internal/worktree 14.1s`，`ok agentrelay/internal/pushproxy 24.3s` |
| `go test -count=1 ./...` | 全部 `ok`：`core`、`executor`、`executor/codex`、`executor/executortest`、`im/dingtalk`、`plaincopy`、`policy`、`proc`、`pushproxy`、`relay`、`secret`、`snapshot`、`store`、`task`、`worktree`（`cmd/agentrelay`、`im`、`im/imtest` 没有测试文件） |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 通过 |
| `go test -count=1 -run '^$' -bench MergeObjectsLargeRepo -benchtime 1x -v -timeout 30m ./internal/worktree/` | 见 `task-4-v4.md`：小任务并入 48–49 ms，旧 fsck 参考 4.4–4.9 秒，任务自带 839 MB pack 时 5.3–5.5 秒 |

过程中实测的 git 行为（本机临时目录里的探针，用完已删）：

- `git push --porcelain` 的输出为 `<标记>\t<源>:<目标>\t<摘要> (<原因>)`，新分支 `*`、快进空格、已是最新 `=`、拒绝 `!`；非快进时 git 在本地就拒绝（`[rejected] (non-fast-forward)`，退出码 1），不加 `--force` 到不了远端的 `receive.denyNonFastForwards`；远端钩子拒绝为 `[remote rejected] (pre-receive hook declined)`；远端名不存在时退出码 128、没有状态行。
- 客户端的 `-c core.hooksPath=/dev/null` 不会传到本地 bare 远端（本地传输清掉了 `GIT_CONFIG_PARAMETERS`），远端自己的 `pre-receive`、`post-receive` 照常运行，测试正是用它们模拟远端拒绝和 `remote:` 链接。`remote:` 行末尾有填充空格。

## 关键反证

在 `git archive HEAD` 解出的临时副本里（工作区外，用完删除）把 `Run` 改成「先推送，推送之后才 `StartProxy`」，即推送开始前没有 `running` 的记录、放行也是推完才检查，只跑 `TestRestartDoesNotPushAgain`：

```
pushproxy_test.go:282: proxy actions [], recovered as unknown []: the push was not recorded as running before it started
pushproxy_test.go:289: replay prompt "上次执行被重启打断了，先看已经做到哪，再接着做完。\n\nsynthetic prompt", <nil>
pushproxy_test.go:302: proxy_action = []
pushproxy_test.go:305: audit = []
pushproxy_test.go:321: remote branch moved to 07f1f48b9822ce0af97dec6bff2c9a7b1567935b with the pre-restart approval
pushproxy_test.go:327: the remote received 2 pushes, want 1
```

也就是：重启后不知道有一次推送结果不明，重放的 prompt 不提醒 AI，重放用重启前的同意又推了一次。改回后通过。

同样的方法做的其他反证，各自只跑对应的测试，都失败：

| 改动 | 测试和输出 |
| --- | --- |
| 去掉「远端必须已配置」的检查 | `TestRemoteNotConfigured`：`已把 ar/1/fix-login 推到 upstream 的同名分支`（推进了工作区目录里的仓库） |
| 去掉 `--no-follow-tags` | `TestPushOnlyTaskBranch`：远端多出 `refs/tags/v9` |
| 推送设 `GIT_CONFIG_NOSYSTEM`（`Command` 的 `systemConfig` 为 false） | `TestPushOnlyTaskBranch`：`push env has GIT_CONFIG_NOSYSTEM=1` |
| `gh pr create` 在 worktree 里运行 | `TestForgedConfigAndUserHooksNotRun`：`the push or gh ran the forged config or a hook: "ran\n"` |
| 推送前不并入对象 | `TestObjectsVerifiedBeforePush`、`TestCorruptObjectsNotPushed`：`推送被拒绝（[remote rejected] unpacker error）`，远端收不到只在任务对象目录里的对象 |

## 接口说明（供任务 8、9、11）

包 `agentrelay/internal/pushproxy`，不读数据库以外的状态，可以并发调用。

```go
const DefaultTimeout = 120 * time.Second
var ErrNotGranted error // 不是这一轮当前的放行：什么都没执行、没有记录

type Recorder interface { // *task.Store
	StartProxy(ctx, task.ProxyInput) (int64, error)
	FinishProxy(ctx, proxyID int64, succeeded bool, result string) error
}
type Proxy struct {
	Store   Recorder
	GH      string        // gh 可执行文件；空串时在 Request.PATH 里找
	Timeout time.Duration // 0 为 DefaultTimeout
}
type Request struct {
	ApprovalID    int64            // round.grant_approval_id
	Kind          policy.ProxyKind // Decision.ProxyKind
	Remote        string           // Decision.Remote，空串为 origin
	Copy          worktree.Copy    // 与任务 4 相同的字段；Copy.Repo.Git 是 git 可执行文件
	DefaultBranch string           // workspace 的默认分支
	Command       string           // Action.Command，只取 PR 的标题和正文
	Conclusion    string           // 没有正文时的 PR 正文
	PATH          string           // workspace 记录的 PATH
}
type Result struct {
	OK, Pushed      bool
	Remote, Branch  string
	PRURL, WebURL   string
	Code, Message   string
}
func (p *Proxy) Run(ctx context.Context, req Request) (Result, error)
```

**谁调用。** 调度器（任务 11）在启动时建一个 `Proxy{Store: <task.Store>}`。执行器不调用 `pushproxy`，也不知道它：执行器只把动作交给 `Callbacks.Judge`，调度器在 Judge 里按 `Policy` 的结果处理。`Decision.Proxy` 为真时：

1. `RequestApproval(ApprovalInput{RunID, RuleID: d.Rule, Summary, Proxied: true})`。
2. 返回 `Granted`（这一轮已经同意过）：立即同步调用 `Run`，`ApprovalID` 用返回的放行。
3. 新建了确认请求：按任务 2 的流程发确认卡片。本人同意（`Decide` 写入放行）之后调用 `Run`，`ApprovalID` 就是这条确认请求。Codex 的 Judge 一直挂着，同意后在 Judge 里调用；Kiro 这一轮已经停在 `paused_for_approval`，调度器在启动继续运行之前调用。不同意、超时照旧，不调用。
4. `Busy`：照旧（Codex 进等待队列，Kiro 拦截并要求结束这一轮），放行之后重新判定时走第 2 步。
5. 确认卡片写 `Run` 实际要做的事：`git push <Remote> refs/heads/<分支>:refs/heads/<分支>`，`pr` 时加「然后开 PR 到 <默认分支>」，不写 AI 命令里的 refspec。

`Request` 的字段：`Copy` 与调用任务 4 时相同（`Repo.Dir` 为工作区真实路径、`Repo.Git` 为引导时检测到的 git、`Number`、`Path`、`Branch`、`Base`、`ObjectDir`）；`DefaultBranch`、`PATH` 取自 `workspace`；`Command` 为 `Action.Command`（Kiro 的 `execute_bash.command`，Codex 的 `command`）；`Conclusion` 为这一轮到目前为止的结论：Codex 取这一回合最近一条 `agentMessage`，Kiro 取停下来的那次运行的 `Result.Reply`，都没有时为空串。

**结果怎样回给执行器。** 都由调度器拼文字，`<结果>` 是 `Result.Message`：

- Codex（任务 8）：Judge 返回 `Judgement{Verdict: Decline, Message: "AgentRelay 已代为执行：<结果>。不要自己再执行这一步，继续其余工作"}`。codexapp 先 `turn/steer` 这条消息再回 `decline`；`turn/steer` 失败时消息进 `Result.Undelivered`，放进下一轮的 prompt（已有的执行器约定）。
- Kiro 本轮已放行（任务 9）：guard.sock 的这次判定等 `Run` 返回（最长约 120 秒，钩子等 130 秒），Judge 返回 `Decline` 和同样的消息，钩子退出码 2、消息写到 stderr。
- Kiro 同意后继续：继续运行的 prompt 为「主人已同意：<动作>。AgentRelay 已代为执行，结果：<结果>。不要自己再执行这一步，继续完成任务。」
- `ErrNotGranted`：放行已经失效（重启重放、轮次已结束），什么都没做。告诉 AI「这一步没有执行：这一轮的同意已经失效，需要时重新申请」，Codex、Kiro 都按 `Decline` 处理；重放中的轮次会重新走确认。
- 其他错误（数据库）：没有执行时同 `ErrNotGranted` 处理并记日志；`Run` 同时返回了 `Result` 时（只是结果没记上），照常把 `Result.Message` 告诉 AI，并记日志。

**卡片（任务 12）。** 任务卡片「做完了」的「已代为推送或开 PR」一项用 `Result`：`PRURL` 有值写 PR 链接，`WebURL` 有值写「在网页上开 PR」的链接，失败写 `Message`。`Run` 已经写了 `proxy_action` 和审计 `proxy_executed`，调度器不必再写。重启后 `Recover` 返回的 `UnknownProxies` 对应的卡片写「推送结果不明，回到电脑看一下」，重放的 prompt 由任务 2 加上「上次的推送结果不明。」。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`（任务 10 没有勾选）。以下是实现里自己定的、或与 design 写法不完全一样的地方，建议合并时补进 design「代为推送和开 PR」：

1. **推送的参数比 design 多。** design 写 `git push <远端> refs/heads/<分支>:refs/heads/<分支>`；实际加了 `--porcelain`（解析结果）、`--no-verify`（与 `core.hooksPath=/dev/null` 双重挡 `pre-push`）、`--no-signed`、`--no-follow-tags`、`--recurse-submodules=no`。后三个是为了压过用户配置：`push.followTags` 会把指向这些提交的附注标签一起推上去（与 R5.13「不推标签」冲突，测试和反证都证实了），`push.recurseSubmodules=on-demand` 会去推子模块的仓库，`push.gpgSign` 会调 gpg、可能弹 pinentry 卡到超时。
2. **推送不带 `GIT_OBJECT_DIRECTORY`。** 推送前先并入，推送只读共用对象库，所以远端只会收到校验过的对象；`task-4-v4.md`「任务 10」一段说要带这个变量，已不适用。代价：并入之后、推送之前 AI 又提交的新对象（例如 Codex 子 agent 还在跑）不在共用库里，这次推送会失败（如实报告），不会推出未校验的对象。
3. **120 秒是整次执行的期限**（并入、推送、`gh auth status`、`gh pr create` 一起），因为 Kiro 钩子总共只等 130 秒。design 写的是「推送超时 120 秒」。
4. **子进程在新会话里运行，到期杀整个进程组。** 没有控制终端，ssh 的主机密钥确认、口令和凭据 helper 都无处提示，直接失败；`GIT_TERMINAL_PROMPT=0` 只管 git 自己的提示。建议写进 design。
5. **`core.askPass` 没有清。** design 只要求清掉环境变量 `GIT_ASKPASS`、`SSH_ASKPASS`；用户全局配置里的 `core.askPass` 仍会被 git 调用（它是用户自己的程序，不在 AI 的可写范围内），卡住时由 120 秒期限兜底。要不要再加 `-c core.askPass=`，请主人定：加了更不会卡，但依赖它取凭据的用户会推送失败。
6. **远端列表不读系统配置。** `git remote`、`git remote get-url` 照一般加固设 `GIT_CONFIG_NOSYSTEM=1`，只写在系统配置里的远端会被当成没配置而拒绝（方向是安全的）。
7. **哪个仓库算 GitHub、PR 开在哪。** 只认 `github.com`、`ssh.github.com`；GitHub Enterprise 按「其他托管平台」处理（取 `remote:` 链接）。仓库取 `git remote get-url <远端>`（拉取地址，已应用 `insteadOf`），`--repo` 写成 `github.com/<所有者>/<仓库>`，避免环境里的 `GH_HOST` 改变目标。已知限制：拉取地址和推送地址（`pushurl`）不是同一个仓库时（fork 的用法），PR 会开到拉取地址那个仓库，`--head` 不带所有者，可能失败；失败时如实报告。
8. **`gh` 的运行方式。** 工作目录为 `/`（`gh pr create` 会在工作目录里跑 git，不能是 AI 能改 `.git` 的 worktree；`/` 只有 root 能变成仓库），环境为记录的 `PATH`、`GH_PROMPT_DISABLED=1`，去掉 `GIT_*`。`gh auth status --hostname github.com` 因为网络等原因失败时也按未登录处理，给 compare 链接。**没有用真实的 `gh` 验证过**（没有测试账号；本机 gh 2.100.0 的 `--help` 确认了 `pr create` 的 `-R/--repo [HOST/]OWNER/REPO`、`-H/--head`、`-B/--base`、`-t/--title`、`-b/--body`，以及 `auth status --hostname` 在有问题时退出码为 1）。
9. **标题和正文从命令里取。** `Decision` 里没有 PR 的标题和正文，`pushproxy` 自己解析 `Action.Command`（与 `Policy` 用同一个 shell 解析器），只认字面值，`--body-file` 不读。正文的默认值「这一轮的结论」由调用方给出（见接口说明）。
10. **结果的状态。** 没有 `gh`、`gh` 未登录、不是 GitHub 时 `proxy_action` 记 `succeeded`，结果字段是网页链接（只有分支名时为空）；`gh pr create` 失败时记 `failed/pr_failed`，尽管分支已经推上去了（`Result.Pushed` 为真）。不明的超时记 `failed/timeout`。`proxy_action.result` 失败时只存结果代码，完整的脱敏原因只在 `Result.Message`（卡片和 AI）里。
11. **非快进在本地就被拒绝。** 不带 `--force` 时 git 自己判断非快进并拒绝，远端的 `receive.denyNonFastForwards` 实际碰不到；测试照要求设了它，另用 `pre-receive` 钩子覆盖远端拒绝。
12. **同一任务的并发代推不串行。** Codex 子 agent 可能同时请求推送；每次各记一条 `proxy_action`，第二次一般是「已是最新」或快进，没有加锁。

## 没做的和留给后续任务的

- 真机联调：用真实的 GitHub 测试仓库验证 HTTPS（osxkeychain）和 SSH 推送、`gh auth status`、`gh pr create`，以及 GitLab、Bitbucket 推送回显里的链接（P17 未实测），留给任务 20。
- 调度器接入（任务 11）、两个执行器把结果告诉 AI（任务 8、9）、卡片文字（任务 12）按上面的接口说明实现。
- `tasks.md` 的任务 10 没有勾选（按要求不改 tasks.md）。
