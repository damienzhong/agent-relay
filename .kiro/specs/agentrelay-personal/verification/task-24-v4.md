# 任务 24：工作区按执行器分别配置，Kiro 工作区可以有多个文件夹（2026-12-08）

分支 `spec/per-executor-workspace`（worktree `~/project/agent-relay-wt/per-executor-ws`），规格改动在 `ad26ecd`。

## 提交

| 提交 | 内容 |
|---|---|
| `4560b71` | 迁移 `0004_workspace_roots.sql` 和全部后端：`workspace.executor`、`workspace_root`，旧工作区记为已移除；`task` 的工作区读法（文件夹、主文件夹、旧列兜底）、私聊当前工作区跟着线路的执行器走；`Policy`、Kiro 沙箱和提示、文件清单、附件按全部文件夹；git 规则、推送卡片和代为推送按命令所在的文件夹；`/ws`、`/list`、`/use` 只看所选执行器；IDE 完成推送的钩子按文件夹；引导页后端按执行器添加、改名、移除工作区，Kiro 工作区添加、移除文件夹；切换执行器时私聊换到新执行器的第一个工作区 |
| `2250390` | 引导页前端：「已配置」分 Kiro、Codex 两块列工作区和各文件夹；Kiro 工作区「添加文件夹…」「移除这个文件夹」；线路在执行器没有工作区时显示「还没有工作区，不接单」 |
| 本次 | 真实端到端加 `folders` 一步；本记录；勾选 tasks.md 任务 24 |

后端没有再按「store / policy / 调度器」拆成几个提交：`task.Store.Workspaces` 的签名一改，调度器、会话、引导页同时编译不过，拆开的中间提交编译不了。

## 环境

kiro-cli 3.8.2（模型 `claude-haiku-5.5`），codex-cli 0.174.0（effort low），go1.27.4，macOS arm64。main 上迁移只有 0001–0003，0004 没有撞号。

## 模拟验证（合成数据）

- `go test ./...`：37 个包全部通过。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- 守护测试（tasks.md 任务 24 验证一行）：
  - Kiro 工作区第二个文件夹里的写入放行：`TestMoreFoldersAreTheTasksWorkspace`（policy：第二、第三个文件夹读写放行，`.kiro`、`.codex`、`.git/config`、`.git/hooks` 各自拒写，`rm -rf` 文件夹本身拒绝）、`TestKiroWorkspaceSecondFolder`（调度器：`Request.MoreFolders`、两个文件夹的写入都放行并进文件清单）、`TestAgentConfigMoreFolders`（Kiro 权限规则和提示）。
  - 另一个执行器的同一文件夹按工作区以外判定：`TestOtherExecutorsFolderIsOutside`（policy）、`TestOtherExecutorsSecondFolderOutside`（调度器：Codex 任务和 Kiro 工作区共用 repo 文件夹时，repo 放行，Kiro 工作区的另一个文件夹为 `ask.outside-write`）。
  - `/ws` 只列所选执行器的工作区：`TestWorkspaceListOnlyLineExecutor`（调度器：两个私聊各列各的，`/ws 3` 切不到另一个执行器的工作区）、`TestWorkspacesPerExecutor`（task：同一文件夹的 Kiro 工作区也切不过去）。
  - 迁移后旧工作区已移除且旧任务仍能读到：`TestMigration0004RemovesOldWorkspaces`（store：从 0003 迁上来，旧工作区都有 `removed_at`、旧列不变，私聊当前工作区清空，旧任务仍指向原工作区）、`TestOldWorkspaceTaskReadable`（task：旧任务和旧工作区按旧列读出，不在列表里，不能接着做）。
- 其余新增：`TestGitRulesFollowTheFolder`（默认分支、普通文件夹不推、`Decision.Folder`、`OnBranch` 按文件夹）、`TestPushInSecondFolder`（主文件夹是普通文件夹、第二个是 git 仓库时，卡片和代为推送都用第二个文件夹的分支）、`TestChatFollowsLineExecutor`、`TestWorkspaceFolders`、`TestWorkspacesPerExecutorAndFolders`（引导页：两个执行器各加同一文件夹、Codex 不能加第二个、至少留一个、移除后可再加）、`TestMessagesBeforeSwitchUseEffectiveLine`（切换执行器后私聊换到新执行器的第一个工作区，下一条开新任务）、`TestKiroWorkspaceWithSeveralFolders`（`/list`、`/use` 认第二个文件夹，会话复制到主文件夹的哈希目录；钩子按文件夹，Codex 工作区不写）、`TestWorkspaceColumnsAndFolders`。
- 引导页前端没有自动化测试。用 node 对 `cfg.js`、`parts.js` 渲染了一份合成视图（两个 Kiro 工作区，其中一个有两个文件夹；Codex 线路没有工作区；待加入 Kiro 工作区的文件夹），检查了两块标题、「还没有工作区，不接单」、只在多文件夹工作区出现「移除这个文件夹」、加入已有工作区时不显示名字输入框。脚本放在临时目录，没有入库。

## 真实运行（开发包，合成目录）

命令：`AGENTRELAY_E2E_REAL=1 go test ./internal/app -run TestRealE2E -count=1 -v -timeout 90m`。IM 用本地模拟通道 devchat（Lark）。

结果：PASS，530 秒，两个执行器各 8 步全过（kiro 262 秒，codex 266 秒）。测试建的 9 个 Codex 线程已删除。原有 7 步（`edit_and_test`、`two_at_once`、`ask_twice`、`push`、`stop`、`restart_replay`、`plain`）照旧通过。新增一步：

| 步骤 | 内容 | Kiro | Codex |
|---|---|---|---|
| `folders` | `/ws multi` 切到这个执行器的工作区 `multi`，用写文件工具按绝对路径新建文件 | 工作区有 `multi-api`、`multi-web` 两个文件夹，各新建一个文件，没有确认卡片，文件清单 `multi-api/api.txt`、`multi-web/web.txt` | 工作区只有 `multi-api`，新建 `api.txt`，没有确认卡片 |

Kiro 的卡片：

```
已新建两个文件：`api.txt`（内容 api）和 `web.txt`（内容 web），其他文件未动。
+ 新建　multi-api/api.txt
+ 新建　multi-web/web.txt
命令改动的文件没有列出
```

kiro-cli 在 `multi-api` 里运行，`fs_write` 写 `multi-web` 的绝对路径成功，和规格记的实测一致。

## 实现时的取舍（规格没写死的地方）

- **同一执行器文件夹唯一，在写事务里检查，没有建索引。** 执行器记在 `workspace` 上，部分唯一索引写不出「同一执行器」；引导页添加时在同一个写事务里查（store 用 `BEGIN IMMEDIATE`，并发添加会排队）。旧的 `workspace_live_path` 索引删掉了，因为新工作区的旧列只填占位值。
- **旧列的占位值。** `workspace` 旧的单文件夹列是 NOT NULL，新行写 `real_path=''`、`kind='plain'`、`detected_kind='plain'`、`copy_root=''`，此外不写。SQLite 改不了列的 NOT NULL，重建表要关外键，没做。
- **迁移同时设了「下一条开新任务」。** 规格只说清空 `chat_state.current_workspace_id`。私聊的当前任务属于已移除的旧工作区，不设标记的话，重新添加工作区后的第一条消息会回「工作区已移除，发 /new」。私聊没有当前工作区时，下一条消息自动取线路执行器的第一个工作区（任务包 `loadChat`）。
- **主文件夹是序号最小的未移除文件夹。** 移除 Kiro 工作区的第一个文件夹后，第二个成为工作目录。已有任务的 Kiro 会话记在旧工作目录的哈希下，换了工作目录后 `--resume-id` 可能找不到会话，届时开新会话。规格允许移除任意文件夹，没有禁止移除第一个。
- **多文件夹工作区的文件清单带文件夹名。** 文件清单原来是相对工作区的路径；有几个文件夹时写成「文件夹名/相对路径」（上面卡片的 `multi-api/api.txt`），只有一个文件夹时不变。两个文件夹同名（不同上级目录）时分不出来，概率低，没处理。
- **文件夹列表放在 Kiro 专属 agent 的 prompt 里**（和「发回文件」的说明在一起），不放进每一轮的用户消息，续接会话时也一直在。
- **`/ws` 的格式。** 只有一个文件夹且文件夹名和工作区名相同：`1. repo（git 仓库）`，和原来一样；否则列各文件夹：`3. app（api：git 仓库、web：普通文件夹）`。`/status` 和切换后的回复用同样写法。
- **欢迎语的工作区** 取绑定的线路（或最新草稿）所选执行器的第一个工作区，没有时取最早添加的一个。
- **IDE 完成推送的钩子只写进 Kiro 工作区的文件夹**（只有 Kiro IDE 会运行它）。钩子的 ID 改为文件夹 ID。旧工作区上已写的钩子：关闭推送时照样删除文件和 exclude 行，但旧列 `ide_hook_written` 不清（旧列只读），之后每次关闭都会再看一遍，不会重复删到别的东西。
- **切换执行器** 在新线路生效的同一个事务里改私聊的当前工作区并设标记；新执行器没有工作区时当前工作区为空，线路在引导页显示「还没有工作区，不接单」，私聊发消息回「还没有可用的文件夹」。
- 引导页「完成」一步原来的说明还是副本时代的（「任务在单独的副本里做…」），这次改数据结构顺带换成现在的说法。

## 没做、要主人在场的

- 打包后的 `.app` 上走一次新的「已配置」页面：分执行器添加工作区、给 Kiro 工作区添加和移除文件夹、改名。
- 升级后的数据库：已有工作区全部记为已移除，要到引导页按执行器重新添加（规格 2026-12-08 定）。
- 真机 IM（Lark、钉钉）上看 `/ws` 的新列表格式和多文件夹的文件清单。
- 两个文件夹的 Kiro 工作区对应 Kiro IDE 多根工作区的 `/list`、`/use`（`workspacePaths` 有几个路径）只用合成会话测过，没有用 IDE 真实建的多根会话测。
