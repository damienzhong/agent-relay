# 任务 4（v4）验证记录：git 副本的加固、自动提交和清理

日期：2026-12-07，无人值守。机器：Apple Silicon，macOS 15.7.9；`git 2.50.1 (Apple Git-155)`、`go 1.27.4`。分支 `v4/task4-worktree`（从 `spec/write-mode-v3` 的 `bc7eb2a` 开出），只改了 `internal/worktree`。

本任务只有模拟测试，没有真机联调项。测试仓库、应用数据目录和 bare 远端都建在 `t.TempDir()`，内容是合成的；`TestMain` 把 `HOME` 指向临时目录（自带 `.gitconfig`），清掉继承的 `GIT_*`、`XDG_CONFIG_HOME`，不读用户真实的 git 配置和钥匙串。git 行为的探针放在 `/tmp`，用完已删。

提交：`04ed737`（分支名）、`85b9b87`（加固、对象目录、统计、自动提交、重建、清理和守护测试）、`52d7ad2`（伪造 `.git` 测试逐步检查）、`fa2abdf`（导出 `Repo.Command`）、`233f8e8`（清理只在删除时持有仓库锁）、本记录，以及补上 pack 并入测试的一个提交。

## 改了什么

- **分支名**：`BranchName(number int, slug string) string` 返回 `ar/<编号>/<简述>`，简述为空时 `ar/<编号>/task`；`Slug` 不变（没有 ASCII 单词时仍返回空串）。两个签名都没改。
- **加固的 git 调用**（`git.go`）：每次调用都是 `<git> -c core.fsmonitor=false -c core.hooksPath=/dev/null <子命令>`，环境从当前进程环境里去掉所有 `GIT_*`、`SSH_ASKPASS`、`LC_ALL`，再加 `GIT_DIR=<仓库>/.git`、`GIT_CONFIG_NOSYSTEM=1`、`GIT_TERMINAL_PROMPT=0`、`LC_ALL=C`。对某个任务的调用再加 `GIT_WORK_TREE=<worktree>`、`GIT_OBJECT_DIRECTORY=<对象目录>`，以及 `GIT_INDEX_FILE`：要用 index 时是临时 index，不用时是 `/dev/null`（`GIT_DIR` 指向仓库后，git 默认的 index 就是用户自己的 `.git/index`；`/dev/null` 读不成 index，误用时直接报错）。`worktree add` 也这样调用（不设 `GIT_INDEX_FILE`，因为 add 内部的检出要写新 worktree 自己的 index），用户的 `post-checkout`、`reference-transaction` 钩子不执行。git 可执行文件由 `Repo.Git` 传入，默认 `git`。仓库路径取自 `Repo.Dir`（数据库里的工作区真实路径），从不经 worktree 的 `.git` 文件找仓库。diff 一律带 `--no-ext-diff --no-textconv --no-renames`。
- **worktree 自己的 index**：复制 `<仓库>/.git/worktrees/<编号>/index` 到私有临时目录再用（`O_NOFOLLOW`、非阻塞打开，只接受普通文件），不用 `rev-parse --git-path`；文件不存在时从分支 `read-tree`。
- **每个任务单独的对象目录**（`worktree.go`、`objects.go`）：`PrepareObjects` 建 `objects/<编号>/` 并写 `info/alternates`（`<仓库>/.git/objects`）；写法是同目录临时文件加 `rename`，`info` 是符号链接或文件时先删掉再建。`Create`、`Restore` 和每个读对象的操作都先调用它，因为 AI 能改这个文件。`MergeObjects` 先检查对象目录里 git 会读的条目（`xx/`、松散对象、`pack/`、`pack-*.pack|idx`）都不是符号链接，再带同样的 `GIT_OBJECT_DIRECTORY` 跑 `git fsck --no-dangling --no-progress <分支当前提交>`，通过才复制：松散对象和 pack（先 `.pack` 后 `.idx`）写到共用对象库同一目录的临时文件，再 `link` 到位，已存在的跳过，从不覆盖。fsck 不通过时返回 `ErrObjectsCorrupt`，一个对象都不复制。
- **轮次结束统计**（`stats.go`）：临时 index 上 `git add -A` 后，`diff --cached --shortstat <base>` 得到文件数和增删行数，`diff --cached --name-status -z <base>` 得到文件清单（`A`、`M`、`D`、`T`），`diff --cached --quiet <分支当前提交>` 判断有没有未提交改动，`rev-list --count <base>..<分支当前提交>` 得到本地提交数。worktree 的 index 和用户的 index 都不动（测试比对了文件哈希）。
- **自动提交**（`commit.go`）：有未提交改动时，先 `O_EXCL` 建 `.git/worktrees/<编号>/index.lock`（拿不到就什么都不改），再用临时 index `write-tree`、`commit-tree <树> -p <分支当前提交> -m "agentrelay: #<编号> 第 <k> 轮"`、`update-ref --no-deref -m <同上> refs/heads/<分支> <新> <旧>`，最后把临时 index 写进锁文件并 `rename` 成 index，worktree 因此是干净的。作者和提交者取 `git config --global --includes` 的 `user.name`、`user.email`，两者缺一时都用 `AgentRelay <agentrelay@localhost>`。实测 `commit-tree` 不读 `commit.gpgsign`（设了也不调用 gpg），所以不签名，也不会弹 pinentry。
- **从分支重建**：`Restore` 在目录存在时原样使用；不存在时先确认分支在（否则 `ErrBranchGone`），重建对象目录，删掉这个任务过期的 `.git/worktrees/<编号>`，再加固地 `git worktree add <路径> <分支>`。
- **清理**（`cleanup.go`）：调用方传入每个副本的 `last_activity_at`、是否有进行中或排队中的轮次、是否在撤回期内和收件目录。超过 7 天（正好 7 天不算）、不忙、不在撤回期、按临时 index 判断没有未提交改动的，先 `MergeObjects`（分支可能还依赖只在对象目录里的对象），再删 worktree 目录、删这个任务的 `.git/worktrees/<编号>`，最后删收件目录和对象目录；分支始终保留。worktree 目录已经不在的副本照同样的步骤清掉（分支也不在时跳过并入）。超过 7 天但没删的返回在 `Kept` 里，带原因 `busy`、`undo_window`、`dirty` 或 `error`，供 `doctor` 列出。同一仓库的增删沿用按仓库真实路径的进程内互斥。
- **没有用 `git worktree prune`**（与 design、任务说明不同，见「对规格的影响」1）：清理和重建只删这个任务自己的 `.git/worktrees/<编号>`（`os.RemoveAll`，遇到符号链接只删链接本身）；条目的 `gitdir` 指向一个仍存在的目录时不删并报错。
- **AI 可写范围里的路径先 lstat 再用**（规格没写，见「对规格的影响」2）：worktree 目录、`.git/worktrees/<编号>`、对象目录、`refs/heads/ar/<编号>/<简述>` 和 `logs/refs/heads/ar/<编号>/<简述>` 的每一级必须是真目录或普通文件；松散 ref 必须是哈希，不能是 `ref: ...`。不满足时返回 `ErrUnsafePath`；`.git/worktrees/<编号>` 是符号链接时顺手删掉链接（只删链接），因为用户自己的 `git gc` 会跑 `worktree prune`。
- **参数校验**：分支必须是 `ar/<本任务编号>/<[a-z0-9-]>`，`Base` 必须是完整哈希（挡住 `--output=...` 一类的参数注入），worktree 目录、对象目录、收件目录必须是绝对路径、最后一级是编号、与工作区互不包含（防止调用方传错路径时删到工作区）。`Create` 要求 `.git/worktrees/<编号>` 事先不存在，因为 git 遇到同名条目会改名为 `<编号>1`，而沙箱只放开 `<编号>`。

## 守护测试

| design「数据模型」及任务说明中的守护项 | 测试函数（`internal/worktree`） |
| --- | --- |
| worktree 的 `.git` 指向配置了 `core.fsmonitor` 的伪造仓库后，统计、自动提交、并入、清理都不执行它（对照：普通 git 在 worktree 里会执行） | `TestFakeGitDirNotExecuted` |
| `core.fsmonitor` 写在 AgentRelay 会读的仓库配置里也不执行（`-c core.fsmonitor=false` 的作用） | `TestConfiguredFsmonitorNotExecuted` |
| 用户仓库的 `post-checkout`（另加 `reference-transaction`）在新建和重建的 `worktree add` 时不执行（对照：用户自己的 `worktree add` 会执行） | `TestUserHooksNotRun` |
| 正常结束的轮次自动提交、worktree 变干净（含删除、未跟踪、被忽略的文件不进提交、说明和作者、没有改动时不提交） | `TestAutoCommit`、`TestAutoCommitFallbackIdentity` |
| 停止的轮次不提交、改动仍在；停止后分支和改动保留、本地 bare 远端 refs 不变 | `TestStopKeepsBranchAndChanges` |
| 只删干净且超过 7 天的；6 天前有活动（放回）的不删；正好 7 天不删；有改动、忙、撤回期内的不删并返回原因；被删副本的收件目录和对象目录一并删除；分支都在；被删副本的分支对象已并入 | `TestCleanup` |
| 分支被删后重建返回 `ErrBranchGone`；目录被删后从分支重建（对象只在对象目录里）；清理后重建；目录在时原样使用 | `TestRestore` |
| 用户工作目录的文件、当前分支、暂存和未提交改动在全部操作前后不变 | `TestUserWorkdirUnchanged` |
| 带 `GIT_OBJECT_DIRECTORY` 提交后对象只在任务对象目录里（AI 的提交和自动提交都是），用户仓库并入前读不到分支，并入后读得到且整个仓库 `git fsck` 通过 | `TestObjectDirIsolation` |
| 伪造一个哈希不符的对象（P14 的替换）时 fsck 失败、一个对象都不并入，清理也不删；换回原对象后并入成功 | `TestMergeRejectsCorruptObject` |
| AI 在对象目录里打的 pack（`git repack`）按 `.pack`、`.idx` 并入，用户仓库能读分支；再并入一次时跳过已有的 | `TestMergeObjectsCopiesPacks` |
| 并发 8 个 `worktree add` 没有冲突，一半经符号链接路径（保留原测试；钩子不再执行，改用传入的 git 包装脚本检测重叠） | `TestConcurrentCreate` |
| 任务分支被改成指向默认分支的符号 ref、或分支目录被换成指向 `refs/heads` 的符号链接时，各操作都拒绝，`main` 不动 | `TestTamperedRefRefused` |
| `.git/worktrees/<编号>` 被换成指向别处的符号链接时，别的任务的重建和清理不碰链接目标，本任务的操作拒绝并只删掉链接 | `TestSymlinkedAdminDirNotFollowed` |

另有 `TestSlug`、`TestBranchName`、`TestHardenedEnv`（继承的 `GIT_ASKPASS`、`SSH_ASKPASS`、`GIT_CONFIG_GLOBAL`、`GIT_DIR`、`GIT_CONFIG_PARAMETERS`、`GIT_CONFIG_COUNT/KEY/VALUE` 被清掉）、`TestCopyCheck`、`TestCreateFromDefaultBranch`、`TestStats`、`TestParseShortstat`、`TestParseNameStatus`。

## 命令和结果

- `gofmt -l internal cmd`：无输出。
- `go vet ./...`：通过。
- `go test -count=1 -race ./internal/worktree/...`：`ok agentrelay/internal/worktree`（11–14 秒，23 个测试）。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- `go test -count=1 ./...` 跑了三次，最后一次（load average 约 11）全部 `ok`：`core`、`executor`、`executor/codex`、`im/dingtalk`、`policy`、`proc`、`relay`、`secret`、`snapshot`、`store`、`task`、`worktree`。前两次的失败都在本任务没碰的包里，与本改动无关：
  - 第一次：`internal/secret` 的 `TestRoundTrip` 卡在 `/usr/bin/security -i` 写钥匙串上，160 秒后我结束了自己起的那个 `security` 进程，测试报 `keychain write failed`。同一时间另外两个 `secret.test` 的 `security -i` 也卡着（不是本任务起的，没有动），之后自行消失，第二、三次都通过。
  - 第二次（其他 agent 在跑 `-count=20`，load average 到 52）：计时类测试超时，`executor/codex` 的 `TestCancelReapsDetachedChildren`（`cancel took 10.15s`）、`proc` 的 `TestStopReapsDetachedDescendants`、`TestWaitReapsAfterNaturalExit`；第三次都通过。

## 反证

每项只改一处代码、只跑对应的测试，跑完恢复原文件（脚本临时放在工作区，已删除）。

| 改动 | 测试 | 结果 |
| --- | --- | --- |
| 回到旧做法：worktree 里的调用不设 `GIT_DIR`、`GIT_WORK_TREE`，经 `.git` 文件找仓库，也不带 `-c` | `TestFakeGitDirNotExecuted` | 失败：`Stats ran the forged config or hooks`，自动提交和清理同样执行了伪造仓库的 fsmonitor |
| 只去掉 `GIT_DIR`、`GIT_WORK_TREE`（保留 `-c`） | `TestFakeGitDirNotExecuted` | 失败：操作落到伪造仓库上（`update-ref` 报 `unable to resolve reference`，分支里没有 `new.txt`）；fsmonitor 没有执行，由 `-c core.fsmonitor=false` 挡住 |
| 去掉 `-c core.fsmonitor=false` | `TestConfiguredFsmonitorNotExecuted` | 失败：`configured fsmonitor ran`（10 次） |
| 去掉 `-c core.hooksPath=/dev/null` | `TestUserHooksNotRun` | 失败：`hooks ran`（`post-checkout`、`reference-transaction` 共 28 次） |
| 任务调用不设 `GIT_OBJECT_DIRECTORY` | `TestObjectDirIsolation` | 失败：`rev-list` 报 `Invalid revision range`（读不到只在任务对象目录里的提交） |
| 自动提交不把临时 index 写回 worktree | `TestAutoCommit` | 失败：`worktree not clean`（`MM a.txt`、`?? new.txt` 等） |
| `MergeObjects` 不跑 fsck | `TestMergeRejectsCorruptObject` | 失败：`err = <nil>, want ErrObjectsCorrupt` |
| 清理删对象目录前不并入 | `TestCleanup` | 失败：清理后用户仓库 `git show ar/1/task:w.txt` 报路径不存在 |
| 去掉 ref 路径和符号 ref 的检查 | `TestTamperedRefRefused` | 失败：`symlinked ref directory: main moved to d79178c…`（`--no-deref` 挡住了符号 ref，挡不住目录符号链接） |
| 删本任务条目改回 `git worktree prune` | `TestSymlinkedAdminDirNotFollowed` | 失败：链接目标里的 `victim/keep.txt` 被删 |
| 去掉按仓库的互斥 | `TestConcurrentCreate` | 失败：8 个里 7 个报 `overlap` |
| 并入时跳过 `pack/` | `TestMergeObjectsCopiesPacks` | 失败：`pack-….pack`、`.idx` 不在共用对象库，用户仓库读不到 `p.txt`（fsck 照样通过，说明 pack 只靠复制这一步进共用对象库） |

## 实测的 git 行为（探针，git 2.50.1）

- `GIT_DIR`、`GIT_WORK_TREE` 加 `-c core.hooksPath=/dev/null` 的 `worktree add -b` 成功，`post-checkout` 不执行；`GIT_WORK_TREE` 的上一级目录不存在时 git 报 `Invalid path`，所以先建上一级目录。
- 不带参数的 `git fsck` 把所有分支、所有 worktree 的 HEAD 和 index 当作起点：别的任务还没并入的分支会让它报 `invalid sha1 pointer`、退出码非 0；只给本任务分支的提交作起点时通过。替换对象后同样的命令报 `hash-path mismatch`，退出码 3。
- `rev-parse --verify --quiet refs/heads/<分支>`（不剥到 commit）在对象不在共用对象库时也能返回哈希；分支不存在时退出码 1。
- 在一个本机仓库（12 万个对象、22 个 pack 共 789MB、3325 个松散对象）上，以 HEAD 为起点的 `git fsck --no-dangling --no-progress` 用了 64 秒（并入时要校验共用对象库的全部 pack）。
- `.git/worktrees/1` 换成指向另一个目录的符号链接后，加固的 `git worktree prune` 输出 `Removing worktrees/1: gitdir file does not exist`，并删光了链接目标目录里的文件和子目录。
- 任务分支的 ref 文件写成 `ref: refs/heads/main` 后，`update-ref refs/heads/<分支> <新> <旧>` 移动了 `main`；加 `--no-deref` 后不会。`refs/heads/ar/3` 换成指向 `refs/heads` 的符号链接、分支简述为 `main` 时，`update-ref --no-deref refs/heads/ar/3/main` 照样移动了 `main`。

## API 说明（供任务 10、11）

包 `agentrelay/internal/worktree`。所有字段由调用方从数据库和应用数据目录填，包里不读数据库。

```go
type Repo struct {
	Dir string // workspace.真实路径；GIT_DIR = Dir/.git（必须是目录）
	Git string // git 可执行文件（引导页检测到的那个）；空串为 DefaultGit（"git"）
}
func (r Repo) DefaultBranchCommit(ctx, branch string) (string, error)   // 首轮的 base_commit
func (r Repo) Command(ctx, systemConfig bool, env []string, args ...string) *exec.Cmd

type Copy struct {
	Repo
	Number    int    // task.编号
	Path      string // <应用数据目录>/worktrees/<编号>
	Branch    string // task.branch，BranchName(编号, Slug(消息))
	Base      string // task.base_commit（完整哈希）
	ObjectDir string // <应用数据目录>/objects/<编号>
}
func (c Copy) Create(ctx) error                    // 首轮：建对象目录 + worktree add -b
func (c Copy) Restore(ctx) error                   // 接着做、重放：目录在就用，不在就从分支重建；ErrBranchGone
func (c Copy) MergeObjects(ctx) error              // 每次运行结束：fsck 通过才并入；ErrObjectsCorrupt
func (c Copy) AutoCommit(ctx, round int) (string, error) // 轮次 done：返回新提交，没有改动时返回 ""
func (c Copy) Stats(ctx) (Stats, error)            // 卡片字段
func (c Copy) PrepareObjects() error               // Create、Restore 已调用，一般不用单独调

type Stats struct {
	Commits, FilesChanged, Insertions, Deletions int
	Files        []FileChange // {Status: "A"|"M"|"D"|"T", Path}，按路径排序，相对 worktree 根目录
	Dirty        bool         // 相对分支有未提交改动或未跟踪文件
	MergeCommand string       // "git merge <分支>"
}

type Candidate struct {
	Copy
	InboxDir     string    // <应用数据目录>/inbox/<编号>，可空
	LastActivity time.Time // task.last_activity_at
	Busy         bool      // 有 accepted、running、waiting_approval 或 queued 的轮次
	UndoWindow   bool      // 有还在撤回期内的放回（git 副本恒为 false）
}
func Cleanup(ctx, []Candidate, now time.Time) (CleanupResult, error)
type CleanupResult struct { Removed []Candidate; Kept []Kept } // Kept{Candidate, Reason, Err}
// Reason：KeepBusy "busy"、KeepUndoWindow "undo_window"、KeepDirty "dirty"、KeepError "error"

func BranchName(number int, slug string) string // ar/<n>/<slug>，slug 为空时 ar/<n>/task
func Slug(message string) string
func Path(root string, number int) string
func MergeCommand(branch string) string
func CommitMessage(number, round int) string    // "agentrelay: #<n> 第 <k> 轮"
var ErrBranchGone, ErrObjectsCorrupt, ErrUnsafePath error
const RetentionPeriod = 7 * 24 * time.Hour
```

**任务 11（调度器）的调用顺序：**

1. 首轮启动：`base, _ := Repo{...}.DefaultBranchCommit(ctx, workspace.默认分支)`，写进 `task.base_commit`，再 `Copy{...}.Create(ctx)`。`Create` 要求分支和 `.git/worktrees/<编号>` 都还不存在；成功后记下副本状态，重放和接着做走 `Restore`，不要再调 `Create`。
2. 接着做、重放、重启后：`Restore(ctx)`。`ErrBranchGone` 时这一轮记为「没做完」，卡片写分支不存在。分支正在别的 worktree 里检出（例如用户在自己的仓库里切到了这个分支）时 git 拒绝，返回普通错误。
3. 执行器进程（任务 8、9）设 `GIT_OBJECT_DIRECTORY=<ObjectDir>`；沙箱放开 `ObjectDir`、`refs/heads/ar/<编号>/`、`logs/refs/heads/ar/<编号>/`、`.git/worktrees/<编号>/`（`Create` 保证名字就是编号）。
4. 每次运行结束（任何结果）：先确认执行器的进程全部回收，再 `MergeObjects(ctx)`。`ErrObjectsCorrupt` 或 `ErrUnsafePath` 时这一轮记为「没做完」并在 `doctor` 报告，不自动提交。fsck 只在没有 AI 进程活着时才可靠：校验和复制之间不能有人改对象目录。
5. 轮次 `done`：`AutoCommit(ctx, 轮次序号)`，返回非空时再 `MergeObjects(ctx)` 一次（自动提交的对象写在任务对象目录里）。`AutoCommit` 返回非空提交同时带错误，表示分支已经前进、只是 worktree 的 index 没换成（`git status` 会显示改动，内容没丢）。`.git/worktrees/<编号>/index.lock` 已存在时返回错误、什么都不改。停止、失败、超时不调 `AutoCommit`。
6. 卡片：`Stats(ctx)`。
7. 每天一次：把候选任务先标成「清理中」，保证清理期间不会开始新轮次（`Cleanup` 不加这把锁），再 `Cleanup(ctx, 候选, now)`。`Removed` 的把副本状态记为已清理（之后接着做走 `Restore` 重建）；`Kept` 列进 `doctor`；没到 7 天的两边都不出现。返回的 error 是各条 `KeepError` 的合并，只用于日志。

**任务 10（代为推送）：** 用 `Repo.Command(ctx, true, env, "push", <远端>, "refs/heads/<分支>:refs/heads/<分支>")`：同样的 `GIT_DIR`、`-c core.fsmonitor=false -c core.hooksPath=/dev/null`（不执行 `pre-push`）、`GIT_TERMINAL_PROMPT=0`、清掉 `GIT_ASKPASS`、`SSH_ASKPASS`，只是不设 `GIT_CONFIG_NOSYSTEM`，以便用上系统配置里的 osxkeychain。超时用 `ctx` 控制（120 秒）。推送发生在运行中，这时分支的新对象还只在任务对象目录里，`env` 要带 `GIT_OBJECT_DIRECTORY=<ObjectDir>`；`Command` 不设 `GIT_INDEX_FILE`，推送不需要 index。

## 对规格的影响

以下都没有改 `design.md`、`requirements.md`，需要主人确认后由后续任务改规格。

1. **不用 `git worktree prune`。** design「两种副本共用的规则」清理一条和任务说明都写了「删除 worktree 目录，再执行 `git worktree prune`」。实测 `.git/worktrees/<编号>` 被换成指向别处的符号链接时，加固的 prune 会删光链接目标目录的内容；prune 还会处理所有任务的条目，别的任务在运行中随时可以换上链接，事前检查挡不住这个竞争。所以清理和重建只删本任务的 `.git/worktrees/<编号>`（遇到链接只删链接）。建议把 design 的这一句改成「删除本任务的 `.git/worktrees/<编号>`」。用户自己的 `git gc` 也会跑 `worktree prune --expire 3.months.ago`，同样会跟随这种链接；本包在任何操作里发现这个条目是符号链接时会删掉链接并报错，但只在下一次操作时才发现。建议任务 8、9 实测两个沙箱能否删除并替换可写范围的根目录本身（`.git/worktrees/<编号>`、`refs/heads/ar/<编号>`、`worktrees/<编号>`、`objects/<编号>`），能的话改成只放开目录里的内容，或者每次运行结束后检查。
2. **AI 可写范围里的 ref 能让 AgentRelay 移动默认分支。** 实测把任务分支的 ref 文件写成 `ref: refs/heads/main`，自动提交的 `update-ref` 会移动 `main`；加 `--no-deref` 能挡住这一种，挡不住把 `refs/heads/ar/<编号>` 换成指向 `refs/heads` 的符号链接（简述恰好是 `main` 时）。本包在每次使用前逐级 lstat 检查并拒绝符号 ref。建议在 design「AgentRelay 自己的 git 调用」加一句「AI 可写范围里的路径（worktree、`.git/worktrees/<编号>`、对象目录、分支和 reflog 路径）先 lstat 检查，任务分支必须是普通 ref」，并在「数据模型」守护表加上 `TestTamperedRefRefused`、`TestSymlinkedAdminDirNotFollowed` 两行。
3. **fsck 的起点和代价。** 不带参数的 `git fsck` 会把别的任务还没并入的分支、worktree HEAD 和 index 当作起点而失败，所以只给本任务分支的提交作起点；这一点建议写进 design。并入要校验共用对象库的全部 pack：本机一个 789MB pack 的仓库上一次 64 秒，每次运行结束一次、自动提交后一次、清理时每个副本一次。本包给 fsck 单独留了 10 分钟超时。是否接受，或者改成只校验任务对象目录（例如 `--no-full` 加对任务 pack 的 `verify-pack`，校验更弱），请主人定。
4. **自动提交的身份。** 按任务说明只读 global 配置（`~/.gitconfig` 和 XDG 文件，跟随 include），仓库级的 `user.email`（例如工作邮箱）不用；姓名、邮箱缺一项时两项都用 `AgentRelay <agentrelay@localhost>`。design 写的是「用户 git 配置」和「没有时用 AgentRelay」，没写邮箱。`commit-tree` 不读 `commit.gpgsign`，自动提交都不签名。
5. **加固的细节。** 不用 index 的调用设 `GIT_INDEX_FILE=/dev/null`，防止误用用户的 `.git/index`；与任务无关的调用（读默认分支提交）不设 `GIT_WORK_TREE` 和 `GIT_OBJECT_DIRECTORY`；diff 带 `--no-ext-diff --no-textconv`。design 写的是「一律设 `GIT_WORK_TREE`」。
6. **worktree 元数据目录必须叫 `<编号>`。** `.git/worktrees/<编号>` 已被占用时 git 会自动改名为 `<编号>1`，沙箱放开的却是 `<编号>`，所以 `Create` 遇到已存在的条目直接报错。建议写进 design「创建」。
7. **清理前先并入。** 分支的对象可能只在任务对象目录里（例如运行中途崩溃、没来得及并入），所以清理先 `MergeObjects`，失败就不删；worktree 目录已经不在的副本也照此清理。建议写进 design 清理一条。
8. **已知边界：clean 过滤器。** `git add -A` 会对 AI 写的文件执行用户配置里的 clean 过滤器（例如 git-lfs），在沙箱外运行；worktree 里的 `.gitattributes` 能选用用户 global 或仓库配置里定义过的任何过滤器，选不了没定义过的程序。关掉过滤器会把 LFS 文件按原始内容提交，所以保留。建议写进「动作分级与拦截」的已知边界。
9. **代为推送。** design 的代推一节没写推送时要带 `GIT_OBJECT_DIRECTORY`（运行中对象还没并入）；见上面任务 10 的说明。

## 没做的和留给后续任务的

- design 守护表里「代为推送」那一步（伪造的 fsmonitor 不执行）属于任务 10。
- 沙箱能否替换可写范围的根目录本身（「对规格的影响」1、2）没有实测，留给任务 8、9。
- `tasks.md` 的任务 4 没有勾选（按要求不改 tasks.md）。

## 跟进：并入前逐个校验对象，不再跑全库 git fsck（2026-12-07）

design 已改为「先重写 `info/alternates`，再逐个校验任务对象目录里的对象，通过后复制进共用对象库」（`c789a38`，主人已同意）。在分支 `v4/task10-pushproxy`（从 `spec/write-mode-v3` 的 `f7accff` 开出）里改了 `internal/worktree`，提交 `449946c`（实现、测试、基准）和 `0ad342f`（SHA-256 测试）。只有模拟测试。

### 改了什么

`MergeObjects(ctx) error` 的签名和错误值不变（`ErrObjectsCorrupt`、`ErrBranchGone`、`ErrUnsafePath`），`ErrObjectsCorrupt` 的文字改为 `task objects failed verification`。新的步骤：

1. 照旧检查参数和 AI 可写范围里的路径（`checkPaths`），重写 `info/alternates` 为 `<仓库>/.git/objects`（`info` 或 `alternates` 是符号链接、文件时换掉，不跟随），取分支当前提交（分支不在时返回 `ErrBranchGone`，清理依赖这一点）。
2. 加固地运行 `git rev-parse --show-object-format`，SHA-1 仓库认 40 位对象名，SHA-256 仓库认 64 位。
3. 列出任务对象目录里 git 会读的条目：`xx/<其余位数>` 的松散对象，`pack/pack-<哈希>.idx` 加同名 `.pack`。这些名字的条目是符号链接或类型不对时返回 `ErrUnsafePath`；只有 `.pack` 或只有 `.idx` 的跳过（git 也不读），`.rev`、`.bitmap`、`.keep`、`multi-pack-index`、`info/commit-graph` 不复制。
4. 在共用对象库里建私有暂存目录 `objects/tmp_agentrelay_*`，把每个文件用 `O_NOFOLLOW|O_NONBLOCK` 打开（只接受普通文件）复制进去，再校验副本：
   - 松散对象：zlib 解压（含 Adler-32 校验和），头部必须是 `<类型> <长度>\0`（类型只认 `blob`、`tree`、`commit`、`tag`，长度为十进制、没有前导零，头部不超过 32 字节，与 git 的 `MAX_HEADER_LEN` 相同），内容恰好是这个长度，zlib 流之后没有多余字节（与 git fsck 的 `garbage at end of loose object` 相同），对头部加内容算 SHA-1（SHA-256 仓库为 SHA-256），必须等于目录名加文件名。
   - pack：加固的 `git verify-pack <暂存的 .idx>`（`GIT_DIR`、`-c core.fsmonitor=false -c core.hooksPath=/dev/null`、`GIT_CONFIG_NOSYSTEM=1`、`GIT_INDEX_FILE=/dev/null`，不设 `GIT_OBJECT_DIRECTORY`，超时 10 分钟）。它内部运行 `index-pack --verify`：重算每个对象的哈希，按 pack 重新生成的 `.idx` 必须与给的逐字节相同，pack 末尾的校验和必须对。退出码非 0 记为 `ErrObjectsCorrupt`。
5. 全部通过后才把副本硬链接进共用对象库（pack 先 `.pack` 后 `.idx`）；目标已存在（`EEXIST`）就跳过，从不覆盖。任何一个不通过就返回 `ErrObjectsCorrupt`（错误里写是哪个对象），一个都不并入。暂存目录最后删除。

为什么这样做：

- **校验副本，不校验原文件。** 推送前的并入发生在 AI 进程还活着的时候（Codex 挂着确认请求，子 agent 可能还在跑），校验原文件再复制，中间可以被换掉。副本在共用对象库里，AI 写不到，校验的就是最后进库的字节。
- **暂存目录不放在 `objects/pack/`。** git 会加载 pack 目录里任何以 `.idx` 结尾、旁边有同名 `.pack` 的文件（不要求 `pack-` 前缀），放在那里的副本在校验完成之前就会被用户的 git 用到。`objects/` 下的其他目录 git 不当对象读：实测 `count-objects -v` 的 garbage 为 0，`fsck` 不报。`git prune` 会删 `objects/` 下的 `tmp_*` 条目：`git gc` 只删两周以前的，直接运行 `git prune` 不论新旧都删（实测删掉了刚建的目录）。所以崩溃留下的暂存目录会被用户以后的 `git gc` 清掉；用户恰好在并入时手动 `git prune`，并入会报错，已链接进库的都是校验过的副本。
- **已在共用对象库里的对象照样校验，只是不复制。** 任务目录里放一个以默认分支某个对象命名、内容却不同的文件（P14 的替换对准共用库），校验失败、整个并入失败，共用库里的原文件不动。
- **不跑 `git fsck`。** 只读任务对象目录，不读共用对象库，耗时与仓库大小无关（下面的测量）。连通性不再检查：任务分支缺对象时并入照样成功，推送会失败、用户读这个分支会报错，这与 design 一致。

其余改动：`fsckTimeout` 改名 `verifyTimeout`；`git.go` 两处、`cleanup.go` 一处说 fsck 的注释改掉。

### 守护测试

| 要求 | 测试函数（`internal/worktree`） |
| --- | --- |
| 伪造一个内容与文件名不符的松散对象时校验失败（对象只在任务目录里） | `TestMergeRejectsCorruptObject`（原有，断言改为校验失败） |
| 伪造的对象以共用对象库里已有的名字出现时校验失败、什么都不并入，共用库里的同名对象不被覆盖（`os.SameFile` 加逐字节比较，`git show main:a.txt` 不变）；同一个对象换一种压缩级别（合法的重复）并入成功，共用库里的文件同样不被替换 | `TestMergeKeepsSharedObjects`（`forged`、`valid duplicate`） |
| pack 被改坏时失败：pack 数据中间改一个字节（`inflate: data stream error`）、`.idx` 第一个对象名改一个字节（`sha1 file ... validation error`），两种都返回 `ErrObjectsCorrupt`，`.pack`、`.idx` 都不进共用库，用户的 git 读不到分支，没有留下暂存目录 | `TestMergeRejectsCorruptPack` |
| AI 把 `info/alternates` 改成指向别的对象库、或换成符号链接时被重写，链接目标不被写入 | `TestMergeRewritesAlternates` |
| 松散对象校验的各种坏法：别的对象的内容、zlib 流后的多余字节、截断、校验和错、不是 zlib、头部长度偏大偏小、前导零、未知类型、没有 NUL；合法的两种压缩级别和空树通过 | `TestVerifyLoose` |
| SHA-256 仓库：松散对象按 SHA-256 校验，替换的对象失败，pack 并入成功 | `TestMergeObjectsSHA256` |
| 原有的并入、清理、pack、隔离测试全部照旧通过 | `TestObjectDirIsolation`、`TestMergeObjectsCopiesPacks`、`TestCleanup`、`TestFakeGitDirNotExecuted` 等 |

### 测量：800 MB 合成 pack 上的并入耗时

`BenchmarkMergeObjectsLargeRepo`（`internal/worktree/bench_test.go`，不在常规测试里）用 `git fast-import` 建一个仓库：main 的历史里有 800 个 1 MiB 的随机 blob，最新提交里没有，共用对象库是一个 839 MB 的 pack。命令：

```
go test -count=1 -run '^$' -bench MergeObjectsLargeRepo -benchtime 1x -v -timeout 30m ./internal/worktree/
```

Apple M1，git 2.50.1，测量时 load average 约 5–7（别的 agent 在跑测试），跑了两次：

| 情形 | 第一次 | 第二次 |
| --- | --- | --- |
| 一个小提交的任务，用新的 `MergeObjects` 并入 | 49 ms | 48 ms |
| 同一个任务，旧做法的 `git fsck --no-dangling --no-progress <分支提交>`（参考） | 4.4 秒 | 4.9 秒 |
| 任务对象目录里自己有一个 839 MB 的 pack（最坏情况：复制加 `verify-pack` 全部内容） | 5.5 秒 | 5.3 秒 |

新的并入不读共用对象库，49 ms 基本是 4 次 git 进程启动加几个小文件的复制和哈希。fsck 的参考值比原来在真实仓库上测的 64 秒小得多，因为合成 pack 只有 800 个不可压缩、没有 delta 的大对象，fsck 逐字节的代价低；真实仓库有 12 万个对象和 delta 链。任务自己带大 pack 的情况（例如 AI 在 worktree 里 `git fetch` 了大量对象）要按 pack 大小付出复制和校验的时间，而且每次并入都要重新校验（见「对规格的影响」2）。

### 命令和结果

- `gofmt -l internal cmd`：无输出。`go vet ./...`：通过。
- `go test -count=1 -race ./internal/worktree/...`：`ok`（12–14 秒）。
- 全仓命令和结果见 `verification/task-10-v4.md`。

### 反证

在 `git archive HEAD` 解出的临时副本里逐项改一处、只跑对应测试，跑完恢复：

| 改动 | 结果 |
| --- | --- |
| 松散对象不校验 | `TestMergeRejectsCorruptObject`：`err = <nil>, want ErrObjectsCorrupt`；`TestMergeKeepsSharedObjects/forged` 同样失败 |
| pack 不跑 `verify-pack` | `TestMergeRejectsCorruptPack` 两种都是 `err = <nil>` |
| 并入前不重写 `info/alternates` | `TestMergeRewritesAlternates` 两种都报 `alternates not rewritten` |

### 对规格的影响

没有改 `design.md`、`requirements.md`、`tasks.md`。

1. **暂存目录。** 并入时在用户仓库的 `.git/objects/` 下建 `tmp_agentrelay_*` 再删掉。后台在并入中途退出时会留下它：git 不当对象读，用户的 `git gc` 两周后会删，下一次并入不清理旧的。是否让 `doctor` 列出或启动时清掉，请主人定。
2. **已有的对象每次都校验。** 按 design「逐个校验任务对象目录里的对象」，已在共用库里的也校验，所以任务目录里的大 pack 在每次运行结束、自动提交后、推送前和清理时都要重新复制和 `verify-pack`（839 MB 约 5.3 秒）。如果嫌慢，可以记住校验过并已并入的 pack（按名字、大小、修改时间），或者只校验共用库里还没有的对象；后者不再拦「同名但内容不符」的文件，那种文件只影响这个任务自己的视图（带 `GIT_OBJECT_DIRECTORY` 的读取），不影响用户仓库和远端。请主人定。
3. **只复制 git 读对象需要的文件。** 建议在 design 写明：只认成对的 `.pack`、`.idx`，其余（`.rev`、`.bitmap`、`.keep`、`multi-pack-index`、`commit-graph`）不复制；校验的是复制进共用库的副本。
4. **本记录「任务 10」一段已过时。** 那里说推送要带 `GIT_OBJECT_DIRECTORY`；现在推送前先并入，推送只读共用对象库，见 `verification/task-10-v4.md`。
