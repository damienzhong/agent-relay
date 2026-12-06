# 任务 5（v4）验证记录：普通文件夹副本和改动清单

日期：2026-12-07，无人值守。分支 `v4/task5-plaincopy`（从 `spec/write-mode-v3` 的 `bc7eb2a` 开出）。机器：Apple M1，macOS 15.7.9，Go 1.27.4，`git 2.50.1 (Apple Git-155)`。

只有模拟测试和本机文件系统实测，不涉及 IM 和执行器，没有真机联调项。测试数据全是合成的，都在 `t.TempDir()` 里；跨卷实测用的两个临时磁盘映像已卸载并删除。

## 改了什么

- 新包 `internal/plaincopy`（`plaincopy.go`、`fsops.go`、`diff.go`、`base.go`、`cleanup.go`），不用 cgo，系统调用走 `golang.org/x/sys/unix`。
- `go.mod`：`golang.org/x/sys v0.50.0` 从间接依赖改为直接依赖，`go mod tidy -diff` 无差异。其他包没有改动。
- 创建副本 `Create`：对工作区目录调用一次 `clonefile(2)` 得到 `files/`，删掉跳过的路径，再从 `files/` 克隆出 `base/`。目标卷返回 `EXDEV`、`ENOTSUP`、`EOPNOTSUPP` 时退回普通复制：只复制目录、普通文件（保留权限和纳秒级时间）和符号链接（原样复制，不跟随），FIFO、套接字、设备文件跳过并列在 `Result.Skipped`。副本先在 `copies/.<编号>.partial` 里组装，完成后改名为 `copies/<编号>`，所以存在的副本一定完整。
- 统计 `Measure`：文件数（非目录条目）、目录数、普通文件总大小；`Stats.OverLimit()` 按常量 `MaxFiles = 100_000`、`MaxBytes = 5_000_000_000` 判断。
- 改动清单 `Diff`、`Dirty`、`PutBackable`：见「自定的细节」。
- 基线 `UpdateBase`、`RestoreBase`：放回处理过一个文件后把 `files/` 的版本克隆到 `base/`（不支持克隆时复制），`files/` 里没有时从 `base/` 删掉；撤回时从放回的备份恢复，备份为空串表示原来没有，删掉。
- 接着做 `Restore`：副本在就直接用；副本已清理就从工作区当前内容重建两份，`Result.Rebuilt` 为真。
- 清理 `Cleanup`：见「API 说明」。
- 所有副本内的路径都从副本根目录开始逐段 `openat(O_NOFOLLOW|O_DIRECTORY)`，最后一段用 `fstatat(AT_SYMLINK_NOFOLLOW)`、`openat(O_NOFOLLOW|O_NONBLOCK)` 并核对 dev/inode，所以任何一段是符号链接都不跟随，读写不会出副本，也不会卡在中途换进来的 FIFO 上。

## 自定的细节

规格没写的地方按最安全、最简单的做法定：

- **`base/` 从 `files/` 克隆，不从工作区克隆。** 两次都从工作区克隆时，本人在两次之间改的文件会只进 `base/`，放回时它和工作区一致、判为 `safe`，于是用 `files/` 的旧内容覆盖本人的修改。从 `files/` 克隆则两份从一开始就逐字节相同。
- **剩余空间只在普通复制前检查。** 同一卷克隆不占数据块，检查会误拒（例如 4GB 的工作区、剩 6GB）。退回普通复制时，要求剩余空间不少于 2 ×（普通文件总大小 + 每个条目一个块），因为 `base/` 也可能要普通复制；克隆或复制中途遇到 `ENOSPC` 同样返回 `ErrNoSpace`。
- **5GB 按十进制**（5,000,000,000 字节），和访达显示的文件夹大小一致；「文件数」数的是非目录条目（普通文件、符号链接、特殊文件），目录另计、不设上限。
- **跳过路径**是相对工作区的斜杠路径，可以是文件或目录。路径的上级是符号链接或文件时，它在副本里不对应任何条目，什么都不删；不会顺着链接删到副本外。
- **比较规则**：类型不同即修改；普通文件大小不同即修改（不必再算哈希），大小相同且修改时间相同即未改，时间不同再比 SHA-256；符号链接直接比目标字符串；特殊文件比文件类型位和设备号。目录不作为清单条目：只按存在与否参与比较，通过里面的文件体现，空目录的增删不算改动；一边是目录、另一边不是时记一条修改（`Kind` 或 `BaseKind` 为 `Dir`），不展开目录内容，也不放回。清单按路径排序。
- **大小写和 Unicode 规范化。** macOS 默认卷不区分大小写、也不区分规范化形式。AI 把 `Readme.md` 改写成 `README.md`（或把 NFD 的文件名写成 NFC）时，逐字节比较会得到「删除 Readme.md + 新建 README.md」，放回先写新文件、再删旧拼写，而旧拼写在工作区里指向的正是刚写的文件，结果这个文件被删掉。所以只在一侧出现的名字，再用同一个名字去另一侧 lstat 一次，找到就当作同一条目比较，在清单里只出现一次（用先遍历到的那种拼写）；内容没变的纯改名不列出。
- **`.git` 判断**不区分大小写，并忽略 HFS+ 比较文件名时忽略的零宽和方向控制字符（U+200C–U+200F、U+202A–U+202E、U+206A–U+206F、U+FEFF），因为 `.GIT/hooks/x` 在不区分大小写的工作区卷上就是 `.git/hooks/x`。`PutBackable` 只认两侧都是普通文件或不存在、且路径中没有这样一段的条目。
- **`UpdateBase`** 经副本根目录下的临时文件克隆，再 `renameat` 到 `base/`，中途崩溃只留下副本根目录里的临时文件，不进比较范围；删除时一并删掉 `base/` 里因此变空、且 `files/` 里也没有的上级目录。只处理普通文件，其他类型返回 `ErrNotRegular`。
- **`Restore` 遇到不完整的副本**（缺 `files/` 或 `base/`）返回 `ErrIncomplete`，不重建，因为重建会丢掉 `files/` 里的改动。`Create` 是先组装后改名，这种情况只会来自手动改动。
- **清理**返回每个没删的副本和原因（`recent`、`rounds`、`undo`、`changes`、`error`），由调用方决定 doctor 列哪些。正好 7 天不删（规格是「超过 7 天」）。副本目录已不存在时按干净处理，只删收件目录，这样中途中断的清理下次能补完。路径必须是绝对路径。

## 守护测试

| 要守住的性质 | 测试函数 |
| --- | --- |
| 改文件、删文件、新建文件（含符号链接和 `git init`）、接着做、停止，不放回：工作区目录树、内容、权限和修改时间（含目录）与开始时一致，没有出现 `.git` | `TestPlainTaskWithoutPutBackLeavesWorkspaceUnchanged`（`flow_test.go`，AI 的操作用真实 `/bin/sh` 在 `files/` 里执行） |
| 改动清单识别新建、修改（含大小不变内容变）、删除（含整个目录）、符号链接目标变化、新建符号链接（指向副本外目录时不展开）、FIFO、FIFO 换成套接字、文件和链接互换、文件和目录互换；只改时间、空目录增删不算 | `TestDiffListsChanges` |
| 克隆后未改动时清单为空，目录修改时间不同也不算 | `TestDiffEmptyAfterClone` |
| 改大小写或规范化形式再改内容，只算一条修改；随后 `UpdateBase` 后清单为空 | `TestDiffMatchesFoldedNames` |
| 只放回普通文件，路径中任何一段是 `.git`（含 `.GIT`、夹零宽字符）的不放回 | `TestPutBackable` |
| 跳过路径在两份里都不存在，经符号链接的跳过路径不删链接目标，重建时同样跳过 | `TestCreateSkipsPaths`、`TestRestoreRebuildsMissingCopy` |
| 两个超过 7 天的副本，有未放回改动的不删，干净的连同收件目录删掉 | `TestCleanupRemovesOnlyCleanCopies` |
| 6 天前有活动、最后一轮 8 天前但第 6 天放回、正好 7 天、有排队轮次、在撤回期内，都不删 | `TestCleanupKeepsRecentBusyAndUndoableCopies` |
| 对 git 仓库按普通文件夹建副本，AI 在副本里建 `ar/9/task` 分支并提交，仓库没有新的 worktree 记录和 `ar/*` 分支，`main` 不动，整个仓库目录（含 `.git`）逐字节和时间不变 | `TestCreateFromGitRepoTreatedAsPlain` |
| 普通复制前剩余空间不足返回 `ErrNoSpace` 且不留残余；克隆不查剩余空间；克隆返回 `ENOSPC` 也是 `ErrNoSpace` | `TestCreateChecksFreeSpace`（注入 `statfs` 和 `clonefile`） |
| 放回后更新基线，清单只剩不放回的条目；AI 再改同一文件，重新出现 | `TestUpdateBaseMovesBaseForward` |
| 撤回时从备份恢复基线，清单与放回前一致 | `TestRestoreBase` |
| 基线更新不跟随 `base/` 或 `files/` 里的符号链接，非法相对路径被拒 | `TestUpdateBaseDoesNotFollowLinks` |
| 不支持克隆时退回普通复制：符号链接原样（含指向副本外目录的和悬空的），FIFO 跳过并列出，权限和时间保留 | `TestCreateFallsBackToRegularCopy`、`TestUpdateBaseWithoutClone` |
| 其余：重复创建、副本在工作区内、源是文件或符号链接都被拒；接着做时副本在就直接用；缺 `base/` 时不重建；统计和上限；清理的错误不影响其他副本 | `TestCreateRefuses`、`TestRestoreUsesExistingCopy`、`TestRestoreRefusesIncompleteCopy`、`TestMeasure`、`TestCleanupMissingCopyRemovesInbox`、`TestCleanupReportsErrors`、`TestCreateClonesWorkspaceTwice` |

反证：把 `keepReason` 里的未放回改动判断临时改为恒假后，`TestCleanupRemovesOnlyCleanCopies` 和 `TestPlainTaskWithoutPutBackLeavesWorkspaceUnchanged` 失败；去掉「只在 `files/` 出现的名字再到 `base/` 里 lstat」这一步后，`TestDiffMatchesFoldedNames` 失败（清单出现 `README.md` 新建等）。两处都已恢复，恢复后全部通过。

## 命令和结果

在工作树根目录运行。最后一次运行时代码已是最终状态（基准测试文件当时已在工作树里，之后连同本记录提交，没再改），负载 6–8：

- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 -race ./internal/plaincopy/...`：PASS（`TestCreateAcrossVolumes` 未设环境变量时跳过，见下节）。
- `go test -count=1 ./...`：除 `internal/secret` 外全部 PASS。`internal/secret` 的 `TestRoundTrip` 卡在 `/usr/bin/security -i`（`add-generic-password`）上超过 6 分钟，用 `kill`（SIGTERM）结束本次启动的测试进程和它的 `security` 子进程后记为 FAIL。原因是钥匙串在无人值守的会话里等待交互，与本次改动无关：这个包没改，同一时间其他会话启动的两个 `secret.test` 也卡在同一处（进程树都是 `secret.test → /usr/bin/security -i`）；另有一个父进程为 1 的 `security -i`（PID 19910）不是本任务启动的，没有动。随后用 `go test -count=1 $(go list ./... | grep -v '/internal/secret$')` 跑其余包，全部 PASS。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- `go mod tidy -diff`：无差异。

## 真实的第二个卷

`TestCreateAcrossVolumes` 只在设了 `AGENTRELAY_TEST_OTHER_VOLUME` 时运行。用 `hdiutil create -size 64m` 分别建 HFS+ 和 APFS 两个临时映像，`hdiutil attach -nobrowse -mountpoint <临时目录>` 挂上（访达里不出现），各跑一次后卸载并删除，结束时 `mount` 里没有残留：

- HFS+ 映像（不支持克隆）：工作区在映像上、副本在系统卷上，以及工作区在系统卷上、副本在映像上，两个方向都退回普通复制，`Cloned=false`，两份与工作区一致，`UpdateBase` 后清单为空。HFS+ 只存整秒，测试把时间取整到秒。
- APFS 映像：两个方向同样通过；副本在映像上时 `files/` 是普通复制，`base/` 在映像内克隆，结果仍是 `Cloned=false`。

## 耗时

`go test -run '^$' -bench . -benchtime 5x -benchmem ./internal/plaincopy/`。合成工作区 1 万个文件、100 个目录、每个 4–60KB，约 320MB，在系统 APFS 卷的临时目录里。运行时另有 4 个 agent 在编译和测试，负载 15–17，数字偏慢：

| 操作 | 每次耗时 | P22（Python，1 万个文件、300MB） |
| --- | --- | --- |
| `Create`，`files/` 和 `base/` 各一次目录级 `clonefile` | 0.25 秒 | 每份 0.2 秒 |
| `Create`，两份都普通复制（注入 `ENOTSUP`，含剩余空间统计） | 6.75 秒 | `cp -c -R` 每份 2.8 秒 |
| `Diff`，未改动 | 0.10 秒 | 0.7 秒 |
| `Diff`，100 个文件改成同样大小的其他内容（要算 SHA-256） | 0.08 秒 | 0.6 秒 |
| `Measure` | 0.02 秒 | — |

按线性外推，到上限 10 万个文件时克隆两份约 2.5 秒、比较约 1 秒，没有实测。

## API 说明（供任务 6、11）

包 `agentrelay/internal/plaincopy`。路径都是绝对路径；`rel` 是 `Entry.Path` 那样的斜杠相对路径。同一个副本上的调用由调用方串行（放回已有按工作区的互斥，调度按任务串行）。

| 函数 | 用途 |
| --- | --- |
| `Path(root, number) string`、`FilesDir(dir)`、`BaseDir(dir)` | `copies/<编号>`、其中的 `files/`（执行器的 cwd 和可写范围）、`base/`（`Policy` 读写都不做） |
| `Measure(path) (Stats, error)`，`Stats{Files, Dirs, Bytes}.OverLimit()`；常量 `MaxFiles`、`MaxBytes`、`RetentionPeriod` | 添加工作区时统计并判断上限，写 `workspace` 的文件数和大小 |
| `Create(workspace, dir, Options{Skip}) (Result, error)` | 首轮启动前建副本。`Skip` 填 IDE 完成推送钩子的相对路径。`Result.Cloned` 为假时卡片说明用了普通复制，`Result.Skipped` 列出没复制的特殊文件。错误：`ErrExists`、`ErrBadPath`、`ErrNoSpace`（这一轮记「没做完」并说明空间不够） |
| `Restore(workspace, dir, opt) (Result, error)` | 接着做时调用。副本在就直接用；已清理就重建，`Result.Rebuilt` 为真时卡片说明「从工作区当前状态重新复制」。首轮用 `Create`，否则首轮也会显示为重建。错误另有 `ErrIncomplete` |
| `Diff(dir) ([]Entry, error)` | 每轮结束取卡片的文件清单和数量，放回第 1 步取待放回清单。`Entry{Path, Change, Kind, BaseKind}`，`Change` 的取值 `added`、`modified`、`deleted` 与 `put_back_file.change` 相同 |
| `PutBackable(Entry) bool` | 为假的条目在卡片上列为「没有放回」，不写工作区 |
| `Dirty(dir) (bool, error)` | 是否还有没放回的改动（`files/` 与 `base/` 一致时为假），遇到第一处差异就返回 |
| `UpdateBase(dir, rel) error` | 放回写完一个文件或选了「都保留我的」后调用；`files/` 里没有这个文件时（删除）从 `base/` 删掉 |
| `RestoreBase(dir, rel, backup) error` | 撤回、中途重启和写入出错恢复时调用；`backup` 是 `putbacks/<id>/base/<rel>`，`put_back_file` 的基线哈希为空（原来没有）时传 `""` |
| `Cleanup([]Candidate, now) (CleanupResult, error)` | 每天的清理。`Candidate{Dir, Inbox, LastActivityAt, RoundsPending, UndoOpen}`；`CleanupResult.Removed` 的任务把副本状态记为 `cleaned`，`Kept` 带原因，`changes` 和 `error` 列入 doctor |

给任务 6：放回第 2 步备份基线时用 `clonefile(BaseDir(dir)/rel, putbacks/<id>/base/rel, CLONE_NOFOLLOW)`，`RestoreBase` 直接用这个文件。写工作区时要逐段不跟随符号链接，而不只是「不跟随到工作区以外」：本人可能在副本建好之后把工作区里的某个目录换成指向 `.git` 的链接，这时 `files/` 里的 `foo/hooks/x` 是普通的新建条目，跟随链接写回就写进了 `.git/hooks`。`os.Root` 会跟随根目录内的链接，不够用；可以照本包的 `descend` 逐段 `openat(O_NOFOLLOW|O_DIRECTORY)`。

给任务 11：调用 `Cleanup` 前，要在同一事务里把候选任务的副本状态标为清理中，接着做的路径看到这个状态时等清理结束再 `Restore`，否则一条接着做的消息可能在检查之后、删除之前启动，副本在运行中被删掉。

## 对规格的影响

按要求没改 design 和 requirements，下面这些留给主人确认后写回 design：

1. 「`plain` 工作区：克隆目录加基线」的创建：写明 `base/` 从 `files/` 克隆，不从工作区克隆，理由见「自定的细节」第一条。
2. 同一节的「复制前检查副本所在卷的剩余空间」改为「退回普通复制前检查」，所需空间为 2 ×（总大小 + 每个条目一个块）；克隆不查。
3. 「网页引导和草稿状态」第 4 步的上限：注明 5GB 按十进制（与访达一致），文件数不含目录。tasks 任务 5 要求「按 P22 定上限并写回 design」，design 已写 10 万个文件、5GB，只差这条注释。
4. 「改动清单」：补上目录不作为条目（空目录的增删不算改动），目录和文件互换记一条修改、不展开、不放回，符号链接直接比目标，以及大小写或 Unicode 规范化不同的同名文件按一条比较（不这样做，放回会删掉刚写回的文件）。
5. 「不放回的条目」：`.git` 段的判断不区分大小写，并忽略 HFS+ 忽略的零宽和方向控制字符。
6. **需要主人定**：「清理」里的「没有未放回的改动」现在按字面实现为 `files/` 与 `base/` 完全一致。于是清单里只要有放回永远不会处理的条目，副本就永远不会被自动清理、一直列在 doctor 里，例如 AI 建的符号链接或 FIFO、目录和文件互换、`.git` 里的任何变化（在用 git 同步的笔记库里跑一次 `git status` 就会刷新 `.git/index`）。可选做法：(a) 维持现状，doctor 给一个「丢弃这个副本」的入口；(b) 只按 `PutBackable` 为真的条目判断，其余差异随副本一起删掉。本次按 (a) 的安全方向实现，没有做丢弃入口。
7. 已知限制，建议写进 design：内容变了但大小和修改时间都没变的文件（例如编辑后 `touch -r`）不会出现在清单里，与 P22 的比较方式相同；只改权限或扩展属性不算改动，放回也不带它们；普通复制不复制扩展属性和 ACL；副本里有只读目录时，清理的删除会失败并作为 `error` 列入 doctor。
8. 可选的第二道防线（没有实现，规格没要求）：副本里 `.kiro/hooks`、`.kiro/settings`、`.codex/` 的写入已由 `Policy` 和沙箱禁止，`PutBackable` 也可以把这些路径排除在放回之外。

## 没做完和阻塞

- 没改 tasks.md，任务 5 未勾选。
- P23（iCloud 云盘里只在云端、没下载到本机的文件，克隆时的行为）仍阻塞，本包没有对它做特殊处理。
- 10 万个文件的耗时只做了外推，没有实测。
- `internal/secret` 的测试在无人值守的会话里卡在钥匙串交互上，需要主人在场时重跑 `go test ./internal/secret/`。

## 提交

- `586d0b6` plaincopy: create, restore and measure plain workspace copies
- `4010441` plaincopy: list changes between files/ and base/
- `4be2727` plaincopy: move base forward after put-back and restore it on undo
- `8d7f3eb` plaincopy: clean up idle copies; guard a task that is never put back
- `9a6d18e` plaincopy: list a FIFO replaced by a socket as modified
- 之后一个提交加入基准测试和本记录。
