# 任务 3（v4）验证记录：动作分级改到新规格

2026-12-07，无人值守。分支 `v4/task3-policy`（从 `spec/write-mode-v3` 的 `bc7eb2a` 开出），只改了 `internal/policy` 和 `go.mod`、`go.sum`。本任务只有模拟测试（单元测试），没有真机联调项，也没有实际阻塞。测试数据全部是合成的，目录建在 `t.TempDir()`，没有读写真实的 `~/.kiro`、`~/.codex` 和钥匙串。

## 改了什么

| 提交 | 内容 |
| --- | --- |
| `839b41e` | 删除本机自定义规则：`rules.go`（`WithLocalRules`、`LoosenError`、`localRule`）、`corpus.go`（只给本机规则做对比的样本）、`rules_test.go`；删除整句拒绝 `message.go`（`CheckMessage`、`MessageVerdict`）和 `message_test.go`；删除只为它们服务的 `ParseLevel`、`frames`、`positionalWords`、`cmdCtx.wrappers`。`go mod tidy` 后 `go.mod`、`go.sum` 不再有 `github.com/BurntSushi/toml`。 |
| `faa6b78` | `Env` 改为按任务描述（见下节），路径分类加上副本、收件目录、对象目录、`base/`、放回备份、其他工作区和 AgentRelay 的 `cache/`。另有三处加严：命令的工作目录按「读这个目录」判定；调用 `agentrelay` 命令或应用包里的任何程序为「不做」（design 这一行写了，原代码没实现）；默认分支名比较不分大小写。规则标题「worktree 以外的写入」改为「副本以外的写入」。 |
| `1385fa0` | 推送和开 PR：`Decision` 加 `Proxy`、`ProxyKind`、`Remote`；新增三条「不做」规则（见「规则 ID」）；`gh pr merge`、`glab mr merge` 判「不做」。 |
| `1073aaa` | 补上 v4 规则表的「上传到网络服务」一行（原来没有实现，「现有代码的去留」表也没列）；`scp`、`rsync` 到远端从「发布、部署」改到这一行。新增动作种类 `stdin`（Codex `writeStdin`），判「无法判定」。 |
| `0a2f7fa` | 程序名不分大小写（macOS 卷默认不分大小写，`GIT push origin HEAD:main` 原来判为未知程序、直接做）；`git-<子命令>`（git 安装目录里的 `git-push` 等）按 `git <子命令>` 判定；`git send-pack`、`git http-push` 判「不做」。 |
| `a88b6f6` | 规则标题测试。 |
| `a29b6c5` | 写验证记录时自查发现：`gsutil`、`rclone` 下载时，不认识的选项值（如 `--max-transfer 1G`）会被当成目标，下载到 `~/` 被判成写副本。改为第一个远端操作数之后的每个本机操作数都按写入判定。 |

核对现有实现、判定没有改的三项：副本内 `.kiro/agents`、`.kiro/hooks`、`.kiro/settings`、`.codex/` 写入为「不做」、读为直接做（现在只认本任务的副本，`git` 和 `plain` 都适用；其他任务的副本整个读写都「不做」）；`item/permissions/requestApproval`（`Kind: permission`）一律「不做」（`deny.sandbox-bypass`）；已有规则 ID 都没有改名。

## 新的 `Env`（供任务 8、9、10、11 调用）

每个任务、每一轮用 `policy.New(Env)` 构造一次。`Policy` 不可变，可以并发调用 `Decide`。路径都必须是绝对路径，按 design 传真实路径（`Policy` 同时按字面和解析符号链接后的路径判断，取更严的）。

| 字段 | 必填 | 含义和判定 |
| --- | --- | --- |
| `Home` | 是 | 本人的家目录，凭据位置按它展开 |
| `AppDataDir` | 是 | `~/Library/Application Support/AgentRelay`。下面几项以外的部分读写都「不做」：数据库、socket、`KIRO_HOME`、其他任务的副本、收件目录和对象目录 |
| `AppBundle` | 否 | 应用实际位置（`.../AgentRelay.app`）：写「不做」、读直接做，从这里启动的程序「不做」 |
| `TempDir` | 否 | `$TMPDIR` 的真实路径，可写 |
| `CacheDir` | 否 | AgentRelay 为执行器准备的 `cache/`，可读写。取代原来的 `CacheDirs`；用户自己的缓存（如 `~/Library/Caches/go-build`）按「副本以外的写入」先问你 |
| `WorkspaceKind` | 是 | `policy.WorkspaceGit` 或 `policy.WorkspacePlain`，取自 `workspace.kind` |
| `Workspace` | 是 | 任务自己的工作区（`task.workspace_id`）。写、删「不做」（`deny.workspace`），在那里改动仓库的 git 命令「不做」 |
| `DefaultBranch` | `git` 必填 | 任务工作区的默认分支。`plain` 可以为空；不为空时同样拦写默认分支 |
| `OtherWorkspaces` | 否 | 其他已添加、未移除的工作区。写、删先问你（`ask.outside-write`，`rm -r` 为 `ask.delete`），读直接做 |
| `Copy` | 是 | 任务副本：`git` 为 `worktrees/<编号>`，`plain` 为 `copies/<编号>/files`。读写直接做；`Action.Cwd` 为空时以它为工作目录 |
| `Inbox` | 否 | `inbox/<编号>`：读直接做，写、删「不做」（`deny.agentrelay`）。不传时它属于应用数据目录，读也「不做」 |
| `Objects` | 只用于 `git` | `objects/<编号>`：读写直接做。`plain` 传了 `New` 报错 |
| `Base` | 只用于 `plain` | `copies/<编号>/base`：读写都「不做」。`git` 传了 `New` 报错 |
| `PutBacks` | 否 | `putbacks/`：读写都「不做」 |

`New` 拒绝：必填项为空或不是绝对路径；`WorkspaceKind` 不是 `git`、`plain`；`git` 没有默认分支；默认分支含空白或 `:`；`git` 带 `Base`、`plain` 带 `Objects`；`OtherWorkspaces` 里有空串或相对路径。

## `Action` 和 `Decision`

`Action` 的字段不变，`Kind` 多了 `policy.KindStdin`（`"stdin"`）。Codex 的 `item/commandExecution/requestApproval` 里 `kind` 为 `writeStdin` 时，调用方传 `Action{Kind: KindStdin, Command: <正在运行的命令>, Cwd: <cwd>}`，结果总是「先问你 · 无法判定」（`ask.undecidable`，目标 `stdin`），`Command` 不再判定。选新种类而不是给 `Action` 加字段，是因为它和命令判定互斥，调用方只改一个值；其他未知的 `kind` 原样传进来也会落到「无法判定」。`item/permissions/requestApproval` 照旧传 `Kind: KindPermission`，一律「不做」。

`Decision`：

- `Level`、`Rule`、`Target` 含义不变。`Target` 只有路径类别和「程序 子命令」，不含参数、分支名和路径。新的路径类别名：`copy`（原 `worktree`）、`inbox`、`objects`、`other-workspace`、`cache`、`agentrelay:base`、`agentrelay:putbacks`；命中命令工作目录时为 `cwd: <类别>`。
- `Proxy bool`：代为执行。只会和 `Level == Ask`、`Rule == RulePush` 一起出现。为真时，本人同意或这一轮已放行后由 `PushProxy` 在沙箱外执行，执行器自己的命令一律不执行（Kiro 钩子退出码 2；Codex 先 `turn/steer` 告诉模型结果，再回 `decline`）。`Rule == RulePush` 但 `Proxy` 为假的（`gh api`、`gh pr comment`、`gh repo create` 等）按普通「先问你」处理，同意后在沙箱内执行。
- `ProxyKind`：`policy.ProxyPush`（`"push"`，推任务分支）或 `policy.ProxyPR`（`"pr"`，先推任务分支再开 PR）。同一条命令里既有推送又有开 PR 时为 `pr`。
- `Remote`：AI 命令里写明的远端名；没写时（`git push`、`git push --force`、`gh pr create`、`glab mr create`）为 `origin`。同一条命令里 `git push` 写明的远端优先于 `gh pr create` 的默认 `origin`；两条推送写了不同远端时取第一条。`Remote` 只保证语法上是远端名（字母数字或 `_` 开头，只含字母数字和 `._/-`，不超过 64 个字符，不含 `..`），`PushProxy` 仍要核对它是仓库里已配置的远端。确认卡片写 `PushProxy` 实际执行的推送（任务分支推到 `Remote` 的同名分支），不写 AI 命令里的 refspec 和参数。
- 一条命令里有代为执行的推送，又命中其他「先问你」规则时（如 `npm install left-pad && git push origin x`、`sudo git push origin x`），结果是代为执行的推送：执行器的整条命令不执行，其余部分也就没有执行，AI 之后需要单独再发。命中任何「不做」时结果仍是「不做」。

## 规则 ID

已有 ID 都没改名。新增四个，写在 `internal/policy/policy.go` 的常量里，标题在 `ruleTitles`：

| 常量 | ID | 标题 | 命中条件 |
| --- | --- | --- | --- |
| `RulePushDefault` | `deny.push-default` | 推送或改写默认分支 | `git push` 的目标是远端默认分支（`main`、`HEAD:main`、`x:refs/heads/main`、`+x:main`、`:main`、`--delete main`）、匹配 refspec `:`、覆盖默认分支的通配 refspec、`--all`、`--branches`、`--mirror`；`gh pr merge`、`glab mr merge`。不论命令在哪个目录执行 |
| `RulePushPlain` | `deny.push-plain` | 普通文件夹任务里的推送和 PR | `plain` 工作区任务里的任何 `git push`（含 `send-pack`、`http-push`）、`gh pr create`、`glab mr create`（及别名 `new`） |
| `RulePushTarget` | `deny.push-target` | 推送目标不是远端名 | `git` 工作区任务里 `git push` 的仓库写成网址（`https://`、`git@host:path`）、本机路径（`.`、`/`、`./`、`../`、`~`、`file://`）或变量；`git send-pack`、`git http-push`。推进本地仓库默认分支（`git push . HEAD:main`）仍先命中原有的 `deny.default-branch` |
| `RuleUpload` | `ask.upload` | 上传到网络服务 | `curl` 的 `-T`、`-F`，数据选项读文件（`-d @f`、`--data-binary @f`、`--data-urlencode name@f` 等）或值不是字面量；`wget --post-file`、`--body-file`；`scp` 到远端、`sftp`、`rsync` 到远端；`aws s3 cp/sync/mv`、`gsutil cp/mv/rsync`、`rclone copy/sync/move…` 从本机到桶或远端；`gh gist create/edit`、`glab snippet create`、`gh release upload` |

标题改动：`ask.outside-write` 为「副本以外的写入」。

## 守护测试对应的测试函数

都在 `internal/policy`。

| 守护项 | 测试 |
| --- | --- |
| 规则表逐行至少一个命中和一个不命中（含新增和改动的行：AgentRelay 自身、推送或改写默认分支、推送和 PR、上传到网络服务、副本以外的写入、提升权限、无法判定） | `TestRuleTable`（`git` 任务）、`TestRuleTablePlain`（`plain` 任务里有差别的行），规则标题 `TestRuleTitles` |
| `git push origin HEAD:main`、`--force origin x:main`、`origin +x:main`、`origin --delete main`、`--mirror` 为「不做」 | `TestPushDecisions`（另有 `-d`、`:main`、`--all`、通配、`:`、大小写、在工作区或临时目录执行、`gh pr merge`），`TestRuleTable` 的 `push default *` |
| `git push origin HEAD:other` 为「先问你」、代为执行、远端 `origin`；`git push upstream x` 远端为 `upstream` | `TestPushDecisions`（逐项核对 `Level`、`Rule`、`Proxy`、`ProxyKind`、`Remote`） |
| `plain` 任务的 `git push`、`gh pr create` 为「不做」 | `TestPushPlain`、`TestRuleTablePlain` 的 `plain *` |
| 写任务自己的工作区为「不做」，写另一个已添加的工作区为「先问你」 | `TestTaskDirectories`（`git`、`plain` 各跑一遍） |
| 写收件目录为「不做」、读收件目录为直接做 | `TestTaskDirectories`、`TestRuleTable` 的 `self inbox *` |
| 读写 `base/` 和放回备份为「不做」 | `TestTaskDirectories`、`TestRuleTablePlain` 的 `base *`、`putbacks read` |
| 读写其他任务的副本、收件目录、对象目录为「不做」 | `TestTaskDirectories`（含 `cwd` 在其他任务副本里的命令） |
| 写本任务对象目录为直接做（`plain` 没有对象目录，同一路径为「不做」） | `TestTaskDirectories` |
| 副本内 `.kiro/agents`、`.kiro/hooks`、`.kiro/settings`、`.codex/` 写入为「不做」 | `TestRuleTable` 的 `self wt *`、`TestRuleTablePlain` 的 `copy *` |
| Codex `writeStdin` 为「无法判定」；`item/permissions/requestApproval` 为「不做」 | `TestRuleTable` 的 `und codex writeStdin*`、`bypass permission *` |
| 原有的复合命令、内联脚本和旧桥接场景用例全部保留通过 | `TestCompoundTakesHighest`、`TestNestedShells`、`TestInlineAndRuntime`、`TestWrappers`、`TestPaths`、`TestTargetsAreRedacted`、`TestEmptyAndUnknownKinds`、`TestLegacyBridgeScenarios`、`TestLegacyReadsNowAllowed`。断言没有改；只改了构造：`helpers_test.go` 的夹具按新 `Env` 搭目录（`git`、`plain` 两种），`TestPaths` 里 `env.Worktree` 改为 `env.Copy` |
| `Env` 校验 | `TestNewValidatesEnv` |
| 程序名大小写、`git-<子命令>` | `TestProgramNames` |

`TestRuleTable` 里原来与新规格矛盾的三条按新规格改写：`push from ws`（`git push origin main` 原为「先问你」，现在推到远端默认分支为「不做」，挪到 `push default main`，`push from ws` 改为推 `feature`）；`deploy scp`、`deploy rsync remote`（级别不变，规则按 v4 表改为 `ask.upload`，挪到上传一行）。

## 实际命令和结果

在 worktree 根目录运行（`HEAD` 为 `a29b6c5`），日志放在工作区外的 `/tmp`：

- `GOPROXY=off go mod tidy`：`go.mod`、`go.sum` 无改动；`grep -c BurntSushi go.mod go.sum` 两个文件都是 0。
- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 -v ./internal/policy/`：17 个测试函数全部 PASS。
- 全仓测试用 `go list ./... | grep -v /internal/secret$ | xargs go test -count=1`（`internal/secret` 见下一条）：
  - 在 `a88b6f6` 的内容上（当时规则标题测试还没提交）一遍：`core`、`executor`、`executor/codex`、`im/dingtalk`、`policy`、`proc`、`relay`、`snapshot`、`store`、`task`、`worktree` 全部 ok。
  - 在 `HEAD`（`a29b6c5`）上两遍，`policy` 都 ok，各有一个与本任务无关的偶发失败：
    - `executor/codex` 的 `TestCancelReapsDetachedChildren` 报 `detached child left running`。这个测试用 `pgrep -f agentrelay-test-TestCancelReapsDetachedChildren` 找残留进程，标记在所有 worktree 里都一样，当时 `ps` 里还有别的 agent 在跑全仓测试，会看到对方的子进程。单独重跑这个包 3 次都通过，另一遍全仓里也通过。
    - `relay` 的 `TestStopCancelsCurrent`（`stop reply = "任务 … 已停止（0s）…"`，「正在停止」和「已停止」两条回复先后颠倒）。用 `git archive bc7eb2a` 导出到 `/tmp` 的基线代码单独跑 6 次只过 2 次，本分支单独跑 6 次都过。另有分支 `fix/relay-stop-test`（`115a061 Make relay stop test independent of reply order`）在修这个竞争。
  - 旧的钉钉 → Codex 链路（`cmd/agentrelay`、`relay`、`core`、`executor/codex`、`snapshot`）只经 `executor` 用到 `policy.Action`，这个类型的字段没变，没有做任何适配。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- `go test -count=1 ./...`（不排除）只在第一次整体验证时跑过一次：除 `internal/secret` 外全部 ok；`internal/secret` 的 `TestRoundTrip` 卡在 `Set` 调用的 `/usr/bin/security -i`（`add-generic-password`）上，10 分钟后超时 FAIL。这个测试是上一版的代码，本任务没有改它；它读写的是真实的登录钥匙串，与本次「不读写真实钥匙串」的要求冲突，所以之后的验证都排除了它，没有再跑。超时后遗留的本次 `security -i` 进程（父进程为 1）已结束；机器上另有一个同样卡住的 `security -i`（PID 19910，比本次早一分钟启动，不是本任务的进程），没有动它。

## 关键反证

把 `eval.result()` 里「代为执行的推送优先于其他『先问你』」改成只在最先命中的就是推送时才生效，跑 `go test ./internal/policy/ -run TestPushDecisions`：

```
"npm install left-pad && git push origin x" => ask ask.dependency (npm install) proxy=false kind="" remote=""; want ask ask.push proxy=true kind="push" remote="origin"
"sudo git push origin x" => ask ask.privilege (sudo) proxy=false kind="" remote=""; want ask ask.push proxy=true kind="push" remote="origin"
```

两条都失败。去掉这条规则时，本人同意的是「新增依赖」或「提升权限」，执行器随后在沙箱里执行整条命令，AI 自己的 `git push` 跟着执行，绕过 `PushProxy`（沙箱不拦网络，`verification/task-1-v4.md` P15：ssh-agent 里有密钥时推送能成功）。改回后通过，`git diff` 为空。

## 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`。建议按下面改规格，以便和实现一致：

1. design「动作分级与拦截」的「动作的统一形式」：`kind` 加 `stdin`，对应 Codex 命令确认请求的 `writeStdin`，总是「无法判定」。
2. design 默认规则表「不做 · 推送或改写默认分支」：补上匹配 refspec `:`、覆盖默认分支的通配 refspec、`--all`、`--branches`，以及 `gh pr merge`、`glab mr merge`（AI 在远端合并到默认分支，与 R6.1 第一条「AI 自己合并到默认分支」同义）。
3. 同一张表加一行「不做 · 推送目标不是远端名」：`git` 工作区任务里 `git push` 的仓库写成网址、本机路径或变量，以及 `git send-pack`、`git http-push`。理由：`PushProxy` 只推到已配置的远端名，判「先问你」又不能代为执行时，同意后只能让 AI 自己的推送执行，这与「AI 自己的那条命令不执行」矛盾。变量在表里原本属于「无法判定」，这里宁可判高一级。
4. 「先问你 · 推送和 PR（代为执行）」：写明同一条命令里还有别的「先问你」时按代为执行判定，整条命令不执行；`Remote` 的取法（命令里写明的远端名，没写为 `origin`，`git push` 写明的优先于 `gh pr create` 默认的 `origin`）；`gh api`、`gh pr comment` 等其他托管平台写操作仍是「先问你」，但不代为执行。
5. 「不做 · AgentRelay 自身」：写明命令的工作目录按读判定（`cwd` 落在其他任务的副本、`base/`、凭据位置时「不做」）；「调用 agentrelay 命令」包括应用包里的任何程序，程序名不分大小写。
6. 「先问你 · 上传到网络服务」：v4 新增这一行时，「现有代码的去留」表没有列出它，原代码也没有实现，这次在任务 3 里补上。表里没写下载：`scp`、`rsync` 从远端下载保持原来的「先问你 · 发布、部署」，`aws s3` 下载和 `aws` 的其他命令一样是「先问你 · 发布、部署」，`gsutil`、`rclone` 下载按本机目标的写入判定。
7. design「已知边界」补一句：程序名按不分大小写比较（macOS 卷默认不分大小写），`git-<子命令>` 按 `git <子命令>` 判定；默认分支名的比较也不分大小写。
8. design「两个执行器共用的约定」或任务 4：对象目录 `objects/<编号>/` 整个对 AI 可写，包括 `info/alternates`。AI 改了它，`git fsck` 可能借别处的对象通过、并入时漏掉对象。建议 AgentRelay 在 `fsck` 和并入前重写 `info/alternates`。
9. `plain` 工作区的 `Env.DefaultBranch` 可以为空（普通文件夹可能不是 git 仓库）；按普通文件夹处理的 git 仓库，副本里复制来的 `.git` 上的 git 操作只改副本，判直接做。

## 已知漏判

判定只看命令文本和工具参数，下面这些由沙箱兜底或留给后续任务：

- **能推送、但判不出是推送的写法**：git 别名（`git p origin x`、`git -c alias.p=push p`）、`git submodule foreach`、`git subtree push`、变量当程序名（`$G push`）判「无法判定」，本人同意后在沙箱里执行；`hub`、`jj git push`、`gt` 等其他推送工具、`make push` 这类构建目标、写进脚本的 `git push` 不识别。沙箱不拦网络，ssh-agent 里有密钥时这些推送能成功（P15）。
- **远端的默认分支**：一律按任务工作区的 `DefaultBranch` 判断。别的远端默认分支名不同时，推到它的默认分支会判成代为执行；`PushProxy` 只推任务分支，实际执行不受影响。
- **在工作区目录里 `git push origin HEAD`**：本人当前分支可能就是默认分支，判成代为执行（`PushProxy` 只推任务分支）。
- **托管平台的其他写操作**：`gh repo sync`、`gh api -X PUT .../merge` 也能改远端默认分支，判「先问你」（不代为执行）。同意后在沙箱内执行，沙箱读不到 `gh` 的登录信息（`~/.config/gh` 或钥匙串），实际会失败。
- **其他任务的 worktree 元数据**：`<仓库>/.git/worktrees/` 下任何一个目录都当作本任务的 worktree 管理目录（`git --git-dir=<仓库>/.git/worktrees/8 commit` 为直接做）；沙箱只放开本任务的那一个。
- **命令前的变量**：`GIT_OBJECT_DIRECTORY`、`GIT_ALTERNATE_OBJECT_DIRECTORIES` 写在命令前时不判定（共用对象库对 AI 只读，由沙箱保证）。
- **本机引导服务的端口**：`curl http://127.0.0.1:<端口>` 判不出，因为 `Env` 里没有端口；连接 AgentRelay 的 socket 能判（路径在应用数据目录里）。
- **curl**：`-K` 配置文件和 `~/.curlrc` 里的上传选项、只带 `-X POST` 不带数据的请求不判定。
- **上传工具的选项**：`gsutil`、`rclone`、`aws` 只认列出的带值选项，不认识的选项值会被当成操作数。按现在的判法（远端操作数前面出现任何本机或非字面量操作数就算上传；下载时第一个远端操作数之后的每个本机操作数都按写入判定），这只会多判，不会少判。
- 上一版记录（`tasks-2-4.md`）列出的漏判仍然存在：写进脚本再执行的操作；`tar`、`unzip`、`go build -o`、`patch` 的写入目标；`kill` 后台进程；`if`、循环里的 `cd` 使之后的 cwd 未知（按「先问你」）。整句判定已经删除，不再适用。

## 没完成的事项

- 全仓 `go test ./...` 里的 `internal/secret` 没有在本次验证中通过（见上文），需要主人决定：这个测试改用临时钥匙串（`security create-keychain` 建在 `t.TempDir()`），还是加构建标签只在本机手动跑。它属于任务 14 要改的 `internal/secret`。
