工作项来源：PR #72

送验版本：d7214320e0be1076658476077ed1cd4b68df6d7d

验收依据：本条消息「要做的」四条（2026-12-21 产品负责人）

轮次：1

交付物：
1. 普通任务（手机派活）：删除工作区的上级文件夹（按主人 2026-12-21 的决定，也包括删工作区本身）、用 git 清掉其他仓库的改动，这两类命令改成先在手机上问主人，主人同意才做。
2. 团队任务：这两类命令一律拒绝。
3. 工作区自己的 git 操作、删除工作区里的文件，行为不变。
4. 测试：覆盖绝对路径、相对路径、`~` 写法、带尾斜杠、软链接；也覆盖不该拦的情况（`rm -rf ./build`、当前仓库的 `git reset --hard` 等）。

# 送验单 · 危险的删除和 git 操作先问主人 · 第 1 轮

- 仓库：`/Users/mingzhong/workspace/agent-relay`
- 分支：`fix/policy-ancestor-and-git-other-repo`，基于 main `d9908067bce2bbf8fbb43d4615f341ba1c496d21`
- PR：https://github.com/damienzhong/agent-relay/pull/72（未合并），两个提交：`d2709ea`（两条规则）、`d7214320`（删工作区本身也归进来）
- 主人 2026-12-21 的补充决定：① 「同意一次后这一轮里别的也直接做」这次不改，另开 issue #73；② 删工作区本身也先问；③ 别的仓库里的 `git rm -f`、`update-ref` 等不扩大范围。验收按「要做的」四条加这三条决定。

## 改了什么

判定层（`internal/policy`）新增两条规则：

- **`ask.delete-ancestor`（删除工作区或它的上级文件夹）**：删除或移走工作区文件夹本身，或一个包含它的路径时命中。工作区本身包括 `rm -rf <工作区>`、在工作区根目录 `rm -rf .`、`mv <工作区> …`。覆盖 `rm`、`rm -r`、`mv` 的源、`rsync --delete` 的目标、`find <上级目录> -delete` 的起点，以及文件工具的删除。路径按两种形式判断：写法整理后的形式（尾斜杠、`a/../x` 都算）和真实路径（解开软链接）。`~`、相对路径、`cd` 之后的路径都覆盖。实现在 `eval.go` 的 `ancestorDelete`，在 `pathAt` 和 `shell.go` 的 `find -delete` 里调用。
- **`ask.discard-other`（丢弃工作区以外仓库的改动）**：原来 `ask.discard` 这一类操作，包括 `reset --hard/--keep/--merge`、`clean`、`checkout`、`restore`、`switch`、`stash`、`rebase`、`commit --amend`、`symbolic-ref`。git 跑在工作区以外的仓库，或者认不出是哪个仓库（例如 `git -C "$DIR"`）时，命中这条。仓库位置看 `-C`、`cd`、`--git-dir`、`--work-tree`、`GIT_DIR` 等。`$TMPDIR` 和缓存里的临时仓库不算其他仓库。实现在 `git.go`。

这两条在「和 IDE 一样」下也是先问你。它们不在「直接做」的五个开关里，按文件夹的权限也放不开，只有完全权限能放开。

- 普通任务：走现有的确认卡片，主人同意才做。Kiro 先停下，同意后续接。
- 团队任务：团队的判定（`internal/teamrun/judge.go`）把「先问你」一律拒绝，所以这两类命令都被拒。团队判定的代码没改。
- 严格模式：删上级文件夹原来就是「不做」（`deny.workspace-config`），没变。别的仓库里的丢弃从 `ask.discard` 换成 `ask.discard-other`，仍是先问你。
- 不变：工作区自己的 git 操作，以及删除工作区里的文件（`rm -rf ./build`、`rm -rf ./*`、`find . -delete`、`git clean -fdx`）。

同步改了卡片文案（`internal/card/reasons.go`）、`docs/user-guide.md`「和 IDE 一样」一节、`docs/EDR-allowlist.md`。

## 自测结果

闸门（研发在 `d7214320` 上跑过）：`gofmt -l internal cmd` 无输出，`go vet ./...` 通过，`go test -count=1 ./...` 全部通过，`git diff --check` 无输出。

模拟（新增测试，全部用合成临时目录）：

| 测试 | 覆盖 |
|---|---|
| `internal/policy/ancestor_test.go` `TestDeleteAncestor` | 删上级文件夹的写法：绝对路径、尾斜杠、`ws/..`、`mv`、`find -delete`、命令链、`..`、`../`、`internal/../..`、`cd .. && rm -rf .`、在另一个工作区里执行、`~/project`、`~/project/`、`~`、软链接（带和不带尾斜杠）、工作区里指向 `..` 的软链接、文件工具删除，都是先问你。删工作区本身：绝对路径、尾斜杠、`.`、`./`、`internal/..`、`~/project/app`、从旁边的工作区 `rm -rf ../app`、`mv`、指向工作区的软链接、文件工具删除，都是先问你。不该拦的直接做：`rm -rf ./build`、`build/`、工作区子目录、`rm main.go`、`find . -delete`、`find <工作区> -delete`、`rm -rf ./*`、`git clean -fdx`、临时目录、经指向工作区的软链接删 build。 |
| 同文件 `TestDiscardOtherRepo` | 别的仓库：相对路径的 reset、clean、checkout、restore、stash，`cd ../projB && reset`，`--git-dir/--work-tree`，绝对路径，尾斜杠，另一个工作区，`~`，指向 projB 的软链接，`$DIR`，都是先问你。不该拦的直接做：当前仓库的 reset、clean、checkout，`-C <工作区>`，`-C internal`，指向工作区的软链接，cd 回工作区，临时仓库，别的仓库里的 status、log、add。 |
| 同文件 `TestAncestorAndDiscardOtherNotSwitchable` | 五个「直接做」开关全开时仍是先问你；严格模式下的结果；先问你的记录不带任务文件夹，按文件夹的权限放不开。 |
| `internal/scheduler/loose_test.go` `TestLooseAsksAncestorAndDiscardElsewhere` | 普通 Kiro 任务，开关和按文件夹的权限全开。工作区里的 `git reset --hard`、`rm -rf ./build` 直接做。删上级文件夹、删工作区本身、别的仓库 checkout 和 clean（绝对路径和相对路径）各发一张确认卡片，规则正确，Kiro 停下等主人。 |
| `internal/teamrun/parent_test.go` `TestTeamRefusesAncestorAndDiscardElsewhere` | 团队任务，会话分别在项目和上级文件夹里打开。删上级文件夹（绝对路径、尾斜杠、`~`、`..`、软链接）、删项目本身（绝对路径、`.`、`~` 加尾斜杠）、别的仓库的 reset、clean、checkout 都被拒。项目里的 `rm -rf ./build`、`git reset --hard`、`git -C <项目> clean -fd`、别的仓库里的 `status` 照常放行。 |

另外做了反向检查：把 `eval.go`、`git.go`、`shell.go` 改回 main 的版本，再跑 policy 的三个新测试，有 39 项失败，全是「应先问你却直接做」，不该拦的项全部通过。只关掉「工作区本身」这一条再跑，新加的删工作区用例在 policy、团队、普通任务三层的测试里全部失败。

实测：没有用真实 kiro-cli 跑。改动只在判定层，以上都是模拟结果。

## 已知边界（研发自己列出，供验收参考）

- 「同意一次后，这一轮里别的『先问你』也直接做」默认开着。同一轮里主人已经同意过别的事，这两类命令就不再问。主人定这次不改，另开 #73。
- `rm -rf ./*` 删光工作区里的文件但留下文件夹，按「删除工作区里的文件不变」仍直接做。
- 软链接按真实路径判断：`rm -rf <指向上级文件夹或工作区的链接>` 实际只删链接，也会先问。这比实际危险更严。
- 别的仓库里的 `git rm -f`、`update-ref`、`reflog expire`、`gc --prune` 这类操作没有归进这条规则（主人定不扩大范围）。
- 只看命令文本：写进脚本再运行的操作认不出来，和原来一样。

## 验收的规矩

- 只用临时目录和合成数据：在 `$TMPDIR` 或 `t.TempDir()` 里建工作区、上级文件夹和别的仓库，不碰 `/Users/mingzhong/workspace` 下的真实项目。不在真实目录上跑 `rm -rf`、`git reset --hard` 这类命令。
- 不改源码，不提交，不推送，不合并。临时测试文件放在仓库之外，或者验收完删掉，`git status` 保持干净。
- 不重启正式服务，不动正在运行的 AgentRelay 及其数据目录。
- 需要真实 kiro-cli 时，只用新建的测试会话，做完删掉；不登录、不写生产。
