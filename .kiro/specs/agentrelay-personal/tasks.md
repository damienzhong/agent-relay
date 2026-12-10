# AgentRelay 首版实施任务

按依赖执行任务。先读 `requirements.md`、`design.md` 和仓库 `AGENTS.md`。每项任务均为必做项，通过标注的验证后再勾选，记录实际运行的命令和结果。真机联调、模拟测试和实际阻塞分开记录到 `verification/task-<编号>-v4.md`；`verification/` 里已有的 `task-1.md`、`task-1-v3.md`、`tasks-2-4.md`、`task-5.md` 是上一版任务的记录，保留不改。缺少测试账号、权限或发行凭据时，将对应实机检查记为阻塞并继续其余部分。

每完成一个能独立验证的子功能就提交一次，提交前后查看落后 main 多少。改过的 Go 文件跑 gofmt，再跑 `go test ./...`；改了构建流程时跑 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。`design.md`「数据模型」表中的每个守护测试，与它守住的表结构或逻辑在同一个提交里实现；下文各任务列出各自负责的守护测试。任务 1 的结论改动了 design 时，先改 design，再按改过的 design 实现。

## 现有代码的去留

### 上一版任务 1–5 的代码

这些代码按上一版规格实现并通过了各自的验证（`verification/task-1-v3.md`、`tasks-2-4.md`、`task-5.md`），与现在的 requirements 和 design 有下面的差距。改动由表中的任务完成，改完后原有的守护测试改写为新规格的版本，不保留与新规格矛盾的断言。

| 代码 | 现状 | 要改的地方 | 任务 |
| --- | --- | --- | --- |
| `internal/store/migrations/0001_init.sql` | 14 张表，按上一版数据模型 | 首版没有发布过，main 上也没有表结构，所以**直接改写 0001**，不追加 0002。按 design「数据模型」：`workspace` 加名字、检测类型、按普通文件夹处理、`kind`、`plain` 的文件数和大小、IDE 钩子标记、`removed_at`，去掉 `repo_path` 的全表唯一，改为未移除的真实路径唯一；`executor_profile` 加 effort、按工作区类型分别记录真实运行验证；`setup_profile` 去掉 `workspace_id`，状态改为 `draft`、`waiting_for_owner`、`verifying`、`active`、`paused`，加暂停原因和时间；`task` 加 `workspace_id`、来源，`branch` 只在 `git` 时有值且唯一，副本路径和状态替换 `worktree_*`，加 `put_back_state`；`round` 加 `queued` 状态、`replay_count`、`grant_approval_id`、`active_ms`、`last_output_at`、credits、附件引用，去掉 `elapsed_ms`、`clock_started_at`；`run.kind` 加 `replay`，加 credits；`approval` 去掉 `fingerprint`、`grant_used_at` 和 `approval_grant` 索引，加「是否代为执行」和 `(round_id) WHERE state='pending'` 部分唯一索引；`card.kind` 加续页、冲突、验通、IDE 完成推送，加所属任务或 IDE 会话；`intake_state` 加来源；`audit_event` 加拒绝 `UPDATE` 的触发器；删除 `control_action`（控制后台首版不做）；新建 `chat_state`、`proxy_action`、`put_back`、`put_back_file`、`attachment`、`session_import`、`ide_notice`、`ops_state` | 2 |
| `internal/task` 接着做 | `FollowUp` 在任务运行时拒绝（`TestFollowUpWhileRunningIsRefused`） | 运行时插入 `queued` 轮次，按到达顺序排队；轮次进入任何终态时，同一事务把最早的 `queued` 轮次提升为 `accepted` 并插入运行，线路暂停时不提升 | 2 |
| `internal/task` 放行 | `ConsumeGrant` 按动作指纹放行一次（`TestGrantUsedOnce`） | 改为本轮放行：同意时写 `round.grant_approval_id`，这一轮之后的「先问你」都按它放行，下一轮和重放的轮次失效；删除按指纹的放行 | 2 |
| `internal/task` 计时 | `elapsed_ms` 加 `clock_started_at`，`RunLimit` 为 30 分钟总时长 | 改为 `active_ms` 加 `last_output_at`：连续 30 分钟没有输出或总时长超过 6 小时记为 `timed_out`，等确认不计；`RoundsOverLimit` 按两个条件返回 | 2 |
| `internal/task` 重启恢复 | `Recover` 把 `running` 记中断、确认置为 `expired(restart)`，进行中的轮次记 `not_done(interrupted)` | 进行中的轮次在 `replay_count = 0` 时回到 `queued`、排在同任务其他排队轮次之前、清掉本轮放行、prompt 加重启提示；已重放过的记 `not_done(interrupted)`；`running` 的 `proxy_action` 记 `unknown`；`pending` 运行的配置失效时运行记 `cancelled`、轮次记 `not_done(invalid_config)` | 2 |
| `internal/task` 停止 | `Stop` 处理 `pending`、`running` 运行和待确认请求 | 补上把这个任务的 `queued` 轮次置为 `not_done(cancelled)`，结果里返回取消的排队条数 | 2 |
| `internal/task` 新任务 | `NewTask` 只有分支，没有工作区和私聊状态 | 写 `workspace_id` 和来源；`git` 工作区才生成分支；把新任务设为 `chat_state` 的当前任务；「下一条开新任务」标记用条件更新消费。`task.BranchName` 与 `worktree.BranchName` 重复，只保留 `worktree` 里的一份 | 2 |
| `internal/policy` 本机规则 | `rules.go`（`WithLocalRules`、`LoosenError`）、`rules_test.go`，依赖 `github.com/BurntSushi/toml` | 本机自定义拦截规则已从规格删除：删除这些文件，`go mod tidy` 去掉 toml 依赖 | 3 |
| `internal/policy` 整句拒绝 | `message.go` 按关键词拒绝整条消息 | 整条消息直接拒绝首版不做：删除 `message.go` 和对应测试 | 3 |
| `internal/policy` 推送 | `git push` 到远端一律「先问你」，只拦推到本地仓库默认分支 | 推送和开 PR 的「先问你」标为代为执行，`Decision` 带解析出的远端名；推到远端默认分支、`--force` 或 `+` 改写默认分支、`--delete` 默认分支、`--mirror` 判为「不做」；`plain` 工作区任务里的 `git push`、`gh pr create`、`glab mr create` 判为「不做」 | 3 |
| `internal/policy` 环境 | `Env` 只有一个 `Workspace` 和 `Worktree`，`CacheDirs` 含用户自己的缓存 | 改为任务副本（`git` 或 `plain`）、任务自己的工作区和类型、其他已添加的工作区（写入按「副本以外的写入」）、本任务收件目录（只读）、`plain` 的 `base/` 和放回备份（读写都不做）、AgentRelay 的 `cache/`；副本内 `.codex/` 写入判为「不做」；Codex `writeStdin` 判为「无法判定」；规则标题「worktree 以外的写入」改为「副本以外的写入」 | 3 |
| `internal/worktree` 的 git 调用 | `git -C <worktree>`，经 worktree 的 `.git` 找仓库，`rev-parse --git-path index` 取 index | 按 design「AgentRelay 自己的 git 调用」：一律设 `GIT_DIR=<仓库>/.git`（取自数据库）、`GIT_WORK_TREE`、`-c core.fsmonitor=false -c core.hooksPath=/dev/null`、`GIT_CONFIG_NOSYSTEM=1`；index 直接取 `<仓库>/.git/worktrees/<编号>/index` 的副本；`worktree add` 因此不再触发 `post-checkout`（`tasks-2-4.md` 的待定项） | 4 |
| `internal/worktree` 其余 | 统计、重建、按轮次结束时间清理 | 新增轮次正常结束时的自动提交；清理改为按 `task.last_activity_at`、跳过撤回期内的副本、一并删除收件目录和对象目录、`worktree prune` 带加固；分支名改为 `ar/<编号>/<简述>`，取不到简述时为 `ar/<编号>/task`（任务 1 的 P13） | 4 |
| `internal/secret` | 调用 `/usr/bin/security` | 改为 AgentRelay 进程经 Security.framework 读写，不用 cgo，条目访问控制只信任 AgentRelay 的可执行文件（方式按任务 1 的 P19、P20）；`Set`、`Get`、`Delete` 签名不变，旧路径照常编译，旧路径用 `security` 写过的条目需要重新写入一次 | 14 |
| `internal/executor` | `Request.Worktree`；`ActionRequest.Fingerprint` 用于放行；`Result` 没有 credits | `Worktree` 改为副本路径，加工作区类型和收件目录；`Callbacks` 加每行输出的回调（更新 `last_output_at`）；`Judge` 阻塞期间由调度器暂停计时；`Result` 加 credits 和代为执行的结果；指纹只用于审计和日志对照，不再用于放行；更新 `executortest` | 7 |
| `internal/proc` | `Group`、`Tracker`、`StartTime` | 加「某个 PID 是否在受管进程树或已记录的脱离子孙里」的查询，供 `control.sock` 的 `LOCAL_PEERPID` 判定 | 7 |

### 旧的钉钉 → Codex 链路

main 上的钉钉 → Codex 只读最小链路（`verification/probe-dingtalk-codex.md`）保留到新路径跑通再删：任务 16 在新路径上真机跑通钉钉 → Codex 后，同一个提交删除旧路径。在此之前旧路径保持可运行，只做编译适配，不改行为。

| 代码 | 去留 | 任务 |
| --- | --- | --- |
| `cmd/agentrelay` 的 `dingtalk-setup`、`codex-login`、`run`、`--accept-codex-subagent-risk` | 删除，由 `setup`、`start`、`stop`、`status`、`doctor`、`guard`、`ide-notify` 取代 | 14 新增，16 删除旧的 |
| `internal/relay` 的 `Redact`、`Truncate` | 复制到 `internal/redact` 后由 `relay` 改为调用它 | 12 |
| `internal/relay` 其余、`internal/snapshot` | 删除，由调度器和副本取代 | 16 |
| `internal/executor/codex` 的 `Resolve`（真实路径和版本门禁） | 移到 `internal/executor/codexapp` | 8 |
| `internal/executor/codex` 的 `Args`、`Env`、`Run`、`parse`（`codex exec`） | 删除，由 app-server 执行器取代 | 16 |
| `internal/core`（`Dispatcher`） | 旧路径不引用它。四种组合的测试迁到调度器后删除 | 11 |
| `internal/im`（`Adapter`、`Registry`）、`internal/im/imtest` | 保留注册入口；`Adapter` 扩展为入站事件（消息、引用回复、按钮回调、菜单、附件）和多种卡片 | 11 |
| `internal/im/dingtalk` 的 `owner.go`、`stream.go` | 保留，扩展卡片、引用回复、附件和事件字段 | 16 |

## 任务

- [x] 1. 实测 design 中全部「待实测」项
  - 不依赖其他任务。只写探针和验证记录，不写产品代码。探针、临时仓库、临时应用和日志放在工作区外，结束后删除；测试内容全部为合成数据，真实凭据位置只看退出码，不读内容。
  - 逐项实测下表，每项记实际命令或操作、结果和结论。结论与 design 写法不同、或结果不成立时，按「不成立或测不了时」一列改 design（「回改 design」的项先停下与主人确认做法），并在表中标出改了哪一节。需要测试租户、企业权限或另一个 macOS 账号的项（C、D、E 组）拿不到条件时记为阻塞，相应任务先按「不成立或测不了时」一列实现，条件具备后补测。
  - 本机即可完成的 A、B、F 组先做，它们决定任务 4、5、8、9、10、18 的写法。
  - 验证：`verification/task-1-v4.md` 覆盖下表每一项（实测结论、阻塞或已改的 design 位置），没有遗漏的编号。
  - 进展（2026-12-07，无人值守）：A、B 组和 F 组的 P34–P37 已实测，C 组只测了 P22 和 P21 的管理员部分；C 组其余、D、E 组和 F 组的 IDE 部分（P38–P40）阻塞。已按上表的结论修改 design 和 requirements R5.2（分支名改为 `ar/<编号>/<简述>`），记录在 `verification/task-1-v4.md`。记录里「需要主人定」的 5 项，主人在 2026-12-07 按建议定下，已写进 design 和 requirements R6.2。阻塞的项在条件具备后补测，结果补进同一份记录。
  - _Requirements: R1.1, R2, R5.2, R5.13, R5.14, R6.2, R6.5, R9_

  **A 执行器**（`kiro-cli 3.8.2`、`codex-cli 0.174.0`）

  | 编号 | 待实测项 | design 位置 | 用到的任务 | 不成立或测不了时 |
  | --- | --- | --- | --- | --- |
  | P1 | AgentRelay 自己装的 kiro-cli 怎样关闭自动更新 | 「网页引导」第 3 步；「Kiro 执行器」版本 | 9、15 | 依靠每轮启动前的版本检查兜底，引导页说明自动更新会使线路暂停 |
  | P2 | `kiro-cli login`、`codex login` 在伪终端里会提哪些问题，能否转成引导页按钮 | 「网页引导」第 3 步 | 15 | 引导页原样显示伪终端的提示，并提供输入框 |
  | P3 | `--effort` 的可选值从哪里取（`--list-models` 是否列出） | 「Kiro 执行器」effort | 9、15 | 引导页不提供 effort 设置 |
  | P4 | 3.8.2 上所选模型不支持 effort 时的行为 | 「Kiro 执行器」effort | 9、15 | 与 P3 同 |
  | P5 | 专属 `KIRO_HOME` 下的 `steering/`、`skills/` 能否被当作全局 steering 和 skills 加载，是否要在 agent 的 `resources` 里声明 | 「Kiro 执行器」steering 和 skills | 9 | 回改 design |
  | P6 | 副本里的 `.kiro/steering` 在不加 `--trust-workspace` 时会不会加载 | 「Kiro 执行器」steering 和 skills | 9、15 | 只影响引导页的说明 |
  | P7 | steering 和 skills 同步的总大小上限（design 写「数值待定」）：统计本机 `~/.kiro/steering`、`~/.kiro/skills` 的实际大小和复制耗时后定数值 | 「Kiro 执行器」steering 和 skills | 9 | 本机可测，按实测结果定数值 |
  | P8 | kiro-cli 在钩子命令不存在、退出码不是 0 或 2、超时三种情况下拦截还是放行 | 「Kiro 执行器」钩子自检 | 9 | 不影响做法（每轮都自检），只记录 |
  | P9 | app-server 在非 git 目录（`plain` 副本）里能否起会话，沙箱边界是否与 git 副本一致 | 「Codex 执行器」进程 | 8 | Codex 不接 `plain` 工作区，`executor_profile` 的 `plain` 验证保持未通过 |
  | P10 | app-server 以副本为 cwd 时会不会加载副本里的 `.codex/config.toml` | 「Codex 执行器」副本里的 `.codex/` | 8 | 按「会加载」处理：`.codex/` 与基线不一致就不启动 |
  | P11 | 推送请求回 `decline` 后，能否在同一回合把代为执行的结果告诉模型（例如追加一条消息） | 「Codex 执行器」确认请求 | 8、10 | 结果写在任务卡片上，并放进这个任务下一轮的 prompt |
  | P12 | `approvalPolicy=untrusted` 下有没有不发确认请求就执行的动作（例如可写范围内的文件改动） | 「Codex 执行器」不经确认执行的动作；「审计」 | 8 | 从 `item/completed` 补记审计，决定来源 `executor_auto` |

  **B git、沙箱和钥匙串**

  | 编号 | 待实测项 | design 位置 | 用到的任务 | 不成立或测不了时 |
  | --- | --- | --- | --- | --- |
  | P13 | 两个沙箱能否按前缀放开本任务的分支 `refs/heads/ar/<编号>-*` 和 `logs/` 下对应部分 | 「两个执行器共用的约定」沙箱 | 2、4、8、9 | 分支名改为 `ar/<编号>/<简述>`，按目录放开 |
  | P14 | git 读对象时是否校验哈希（AI 替换 `objects/` 里已有的松散对象会怎样） | 「两个执行器共用的约定」沙箱 | 4、8、9 | 改为每个任务单独的对象目录（`GIT_OBJECT_DIRECTORY`），共用对象库只读，轮次结束时校验后并入 |
  | P15 | 沙箱内用户的 git 凭据是否可用（AI 写进脚本的 `git push` 能否成功） | 「动作分级与拦截」已知边界 | 3、21 | 只影响已知边界和 EDR 说明的写法 |
  | P16 | 加固设了 `GIT_CONFIG_NOSYSTEM=1` 后，代为推送能否拿到系统配置里的 `credential.helper=osxkeychain` | 「代为推送和开 PR」怎么调用 git | 10 | 只对推送放开系统配置 |
  | P17 | GitHub 以外的托管平台（GitLab、Gitee、Bitbucket）在网页上开 PR 的链接格式（查官方文档即可） | 「代为推送和开 PR」开 PR | 10 | 卡片只写分支名 |
  | P18 | `control.sock`、`guard.sock` 在两个执行器的沙箱里能否连上；Kiro 的钩子进程能否连上 `guard.sock` | 「macOS 分发及启动」socket | 9、14 | `guard.sock` 连不上时回改 design；`control.sock` 连得上时仍靠 `LOCAL_PEERPID` 拒绝，并写进守护测试 |
  | P19 | 用 `/usr/bin/security` 创建的钥匙串条目，AI 在沙箱里用 `security find-generic-password` 能否读出 | 「macOS 分发及启动」钥匙串 | 14 | 不影响做法（一律改用 Security.framework），用来确认这项改动的必要性 |
  | P20 | 不用 cgo 调用 Security.framework 的方式，以及条目访问控制能否只信任 AgentRelay 的可执行文件 | 「macOS 分发及启动」钥匙串 | 14 | 回改 design（例如钥匙串读写放进随包的 Swift 代码） |

  **C macOS 系统**（需要 GUI 会话；P21 需要一个普通用户账号，P23 需要开启 iCloud 云盘）

  | 编号 | 待实测项 | design 位置 | 用到的任务 | 不成立或测不了时 |
  | --- | --- | --- | --- | --- |
  | P21 | 普通用户把应用移到 `/Applications` 时请求管理员授权的方式 | 「macOS 分发及启动」 | 14 | 只提供移到 `~/Applications` |
  | P22 | `clonefile` 复制和 `files/`、`base/` 比较的耗时（按文件数和总大小取几档），据此定 `plain` 工作区的上限 | 「网页引导」第 4 步；「`plain` 工作区」创建 | 5、15 | 本机可测，按实测结果定数值 |
  | P23 | 克隆遇到 iCloud 云盘里只在云端、没下载到本机的文件时的行为 | 「网页引导」第 4 步 | 5、15 | 引导页对 iCloud 云盘里的文件夹只提示影响，克隆失败的文件让这一轮记为「没做完」并说明 |
  | P24 | 后台进程和执行器子进程访问「文稿」「桌面」「下载」里的工作区时，是否再次触发文件夹访问授权 | 「网页引导」第 4 步 | 14、15 | 按 design：由后台实读一次判断，失败时引导到「系统设置 → 隐私与安全性 → 文件与文件夹」 |

  **D Lark**（需要 Lark 国际版测试租户）

  | 编号 | 待实测项 | design 位置 | 用到的任务 | 不成立或测不了时 |
  | --- | --- | --- | --- | --- |
  | P25 | 最小模板能否预置机器人菜单 | 「Lark 国际版」扫码新建 | 17 | 引导本人在开放平台手动配置菜单 |
  | P26 | 扫码新建后能否用接口查到应用已可用；已有应用的事件订阅和版本状态能否用应用凭据查到 | 「Lark 国际版」扫码新建、已有应用 | 17 | 只记录用户的确认，验通时由真实私聊判断 |
  | P27 | `RegisterApp` 返回的扫码人是不是新应用下的 `open_id` | 「Lark 国际版」绑定 | 17 | 不做扫码人核对，只用验证码加「是我」 |
  | P28 | 收发图片和文件的接口和大小上限的实际行为（含富文本里的图片） | 「Lark 国际版」附件；「附件」 | 13、17 | 按开放平台文档的上限（图片 10MB、文件 30MB） |

  **E 钉钉**（需要企业内部应用的开发者权限）

  | 编号 | 待实测项 | design 位置 | 用到的任务 | 不成立或测不了时 |
  | --- | --- | --- | --- | --- |
  | P29 | 机器人能力、消息接收模式、权限和发布状态能否用应用凭据查到 | 「钉钉企业应用机器人」引导顺序 | 16 | 只记录用户的确认，验通时由真实消息判断 |
  | P30 | 卡片更新的频率限制，更新是否推送提醒 | 「钉钉企业应用机器人」卡片 | 12、16 | 按「不提醒」处理，进度更新至少间隔 1 秒 |
  | P31 | 长按回复的消息里能否拿到被引用消息的标识 | 「钉钉企业应用机器人」确认和接着做 | 11、16 | 用「同意 #n」「#n 内容」「#n 放回」等文本格式 |
  | P32 | 收发图片和文件的字段、权限和大小上限 | 「钉钉企业应用机器人」附件；「附件」 | 13、16 | 收到附件时回复说明拿不到，文字照常处理；不发回文件 |
  | P33 | `StandardCard` 的内容长度上限 | 「卡片」完整回复 | 12、16 | 每页取 2000 字 |

  **F IDE 会话和钩子**（需要本机 Kiro IDE；用合成会话）

  | 编号 | 待实测项 | design 位置 | 用到的任务 | 不成立或测不了时 |
  | --- | --- | --- | --- | --- |
  | P34 | `~/.codex` 里会话记录的位置和字段（工作目录、标题、更新时间） | 「接手 IDE 会话」列出 | 18 | Codex 私聊的 `/list` 回复暂不支持 |
  | P35 | 把 IDE 会话目录复制进专属 `KIRO_HOME` 后，目录布局和会话 ID 是否保持不变 | 「接手 IDE 会话」接手第 2 步 | 18 | 复制后改写为新的会话 ID，再按 P36 续接 |
  | P36 | 复制来的会话能否在另一个目录（副本）用 `--resume-id` 续接 | 「接手 IDE 会话」接手第 4 步 | 18 | 开新会话，附上原会话最后 3 轮的文字 |
  | P37 | Codex 会话的复制方式（`thread/fork`，或复制会话记录后 `thread/resume`） | 「接手 IDE 会话」接手第 5 步 | 18 | 与 P36 的退路相同 |
  | P38 | Kiro IDE 是否加载全局钩子目录 `~/.kiro/hooks/` | 「接手 IDE 会话」钩子放在哪 | 18 | 每个工作区写一份钩子文件（先在引导页问过） |
  | P39 | 全局钩子也在用户自己的 kiro-cli V3 会话里触发时，怎样从会话记录区分 IDE 会话（P38 成立时才测） | 「接手 IDE 会话」钩子放在哪 | 18 | 改用每个工作区一份钩子文件 |
  | P40 | IDE 的 `Stop` 钩子从 stdin 给出哪些字段（会话 ID、`cwd` 等） | 「接手 IDE 会话」`agentrelay ide-notify` | 18 | 按 `cwd` 找最近更新的会话 |

  **补充**：上一版实测没有覆盖、新 design 又依赖的三项，一并记录。

  | 编号 | 项目 | 用到的任务 | 不成立时 |
  | --- | --- | --- | --- |
  | P41 | 两个 CLI 在未登录和登录过期时的退出码、stream-json 的 `runError` 或 app-server 的错误，用来映射「需要你回到电脑前」（用临时 `HOME` 或测试账号，不动本机的共享登录） | 8、9 | 回改 design 的错误映射 |
  | P42 | Kiro 钩子的 `timeout: 150` 是否被接受、是否按 150 秒生效（上一版实测用的是 10） | 9 | 回改 design：代为推送改为钩子先拦截、推送结果放进确认后的继续 prompt |
  | P43 | Kiro 本地命令沙箱下 4 个任务并行（各自不同的可写范围）时，边界互不串 | 9 | 回改 design |

- [x] 2. 数据模型和状态转换改到新规格
  - 不依赖其他任务；分支名按 `ar/<编号>/<简述>`（任务 1 的 P13）。改已有代码：「现有代码的去留」中 `0001_init.sql` 和 `internal/task` 的各行。
  - 在 `internal/task` 实现 design「任务、确认和卡片」的状态转换，全部走条件更新：新任务、接着做和排队、`/new` 标记、`/ws` 切换当前工作区、领取、本轮放行、确认请求的创建和决定、停止、计时、重启恢复、接单开关和线路暂停的检查、`proxy_action` 的状态。
  - 守护测试（design「数据模型」表中只涉及表和条件更新的各行）：两次领取只成功一次；运行中并发 3 条接着做按序排队、逐个执行；`/new` 后并发两条只开一个新任务；两个私聊各自 `/ws` 互不影响；确认并发决定只生效一次、继续运行只有一个；一轮最多一个待确认请求；本轮放行只在本轮有效；10 个新任务同时 `running`；编号和分支名并发唯一；重复入站事件不新建、不重复决定；停止时排队轮次一并取消；计时（有输出 5 小时不超时、31 分钟无输出超时、Codex 等确认 40 分钟不计、6 小时 1 分超时）；重启重放且只重放一次、旧确认失效；`proxy_action` 重启记 `unknown`；放回决定的条件更新和部分唯一索引；工作区移除后拒绝放回和接着做；接单暂停时 `refused` 在恢复后重投仍不建任务；`ide_notice` 去重；`audit_event` 拒绝 `UPDATE`。
  - 验证：`go test ./internal/store/... ./internal/task/...`，并发测试加 `-race -count=20`。
  - _Requirements: R4.3, R5.1, R5.3, R5.5, R5.6, R5.7, R5.11, R7.1, R7.2, R10.1_

- [x] 3. 动作分级改到新规格
  - 不依赖其他任务。改已有代码：「现有代码的去留」中 `internal/policy` 的各行（删除本机规则和整句拒绝，补代为执行、默认分支推送、`plain` 推送、多工作区、收件目录、`base/`、`.codex/`、`writeStdin`）。
  - 守护测试：规则表逐行至少一个命中和一个不命中的用例（含新增和改动的行）；`git push origin HEAD:main`、`--force`、`--delete main`、`--mirror` 为「不做」，`git push origin HEAD:other` 为「先问你」且标为代为执行、带远端名；`plain` 任务的 `git push`、`gh pr create` 为「不做」；写任务自己的工作区为「不做」，写另一个已添加的工作区为「先问你」；写收件目录、读写 `base/` 和放回备份为「不做」；原有的复合命令、内联脚本和旧桥接场景用例全部保留通过。
  - 验证：`go test ./internal/policy/...`；`go mod tidy` 后 `go.mod` 不含 `github.com/BurntSushi/toml`。
  - _Requirements: R5.13, R6.1_

- [x] 4. `git` 副本：加固、自动提交和清理
  - 依赖任务 1（P13、P14）、2。改已有代码：「现有代码的去留」中 `internal/worktree` 的两行。按任务 1 的 P14 实现每个任务单独的对象目录（`GIT_OBJECT_DIRECTORY` 加 `info/alternates`）和每次运行结束时的 `git fsck` 校验并入。
  - 守护测试：伪造 worktree 的 `.git` 指向配置了 `core.fsmonitor` 的仓库后，统计、自动提交、清理都不执行它；正常结束的轮次自动提交、worktree 变干净，停止的轮次不提交、改动仍在；停止后分支和改动保留、本地 bare 远端 refs 不变；只删干净且超过 7 天的副本，6 天前放回过的不删，被删副本的收件目录一并删除；分支被删后重建返回明确错误；用户工作目录的文件、当前分支和未提交改动在全部操作前后不变；用户仓库的 `post-checkout` 钩子不被执行。
  - 验证：`go test -race ./internal/worktree/...`，仓库建在 `t.TempDir()`。
  - _Requirements: R2.4, R5.2, R6.2_

- [x] 5. 普通文件夹副本和改动清单
  - 依赖任务 1（P22、P23）、2。新建 `internal/plaincopy`：用 `clonefile` 复制 `files/` 和 `base/`（不支持时退回普通复制并返回说明）、复制前检查剩余空间、跳过 IDE 完成推送的钩子文件、符号链接原样复制；按 lstat 比较 `files/` 和 `base/` 得到新建、修改、删除清单；接着做时副本已清理就从工作区当前状态重建；按 `task.last_activity_at` 的 7 天清理只删没有未放回改动的副本。按 P22 的实测定文件数和大小上限，写回 design。
  - 守护测试：完整跑一个改文件、删文件、接着做、停止的任务且不放回，工作区目录树和内容与开始时一致、没有出现 `.git`；有未放回改动的副本不被清理；对一个选了「按普通文件夹处理」的 git 仓库建副本，仓库里没有新的 worktree 记录和 `ar/*` 分支。
  - 验证：`go test -race ./internal/plaincopy/...`。
  - _Requirements: R2.4, R5.2_

- [x] 6. 放回和撤回
  - 依赖任务 2、5。新建 `internal/putback`，按 design「放回（R5.10）」实现：按工作区的互斥、冲突检测、备份、逐文件写回和标记、冲突的一次性选择、基线更新、7 天内撤回和撤回的冲突、中途重启和写入出错时的恢复、只放回普通文件、路径不跟随符号链接且必须在工作区内。
  - 守护测试：并发两次按钮和一条回复只写回一次；两个任务并发放回同一文件时后到的进入冲突；工作区里改过的文件不被覆盖并出现冲突卡片；符号链接、FIFO、`.git/hooks/pre-commit` 列为「没有放回」且不阻塞其余文件；写到第 k 个文件时崩溃，重启后工作区逐字节恢复、状态为 `rolled_back`，写入出错记为 `failed`，两者的放回状态都退回 `offered`；撤回只恢复涉及的文件，之后又改过的进入冲突；放回后待放回清单为空，撤回后恢复，放回后 AI 再改同一文件会重新出现；有进行中或排队中的轮次时拒绝放回。
  - 验证：`go test -race ./internal/putback/...`。
  - _Requirements: R5.10, R7.2_

- [x] 7. 执行器接口和进程回收改到新规格
  - 不依赖其他任务。改已有代码：「现有代码的去留」中 `internal/executor` 和 `internal/proc` 两行。旧路径（`internal/relay`、`internal/executor/codex`）只做编译适配。实现两个执行器共用的进程环境（记录的 `PATH`、`GIT_CONFIG_GLOBAL` 文件、`cache/` 缓存变量、`AGENTRELAY_*`），以及测试命令的识别（`go test`、`npm test`、`pytest`、`make test` 等，取最后一条的退出码）。
  - 守护测试：环境里只有 design「环境」列出的变量；`proc` 能判定已脱离进程组的孙进程属于受管进程树、无关进程不属于；原有回收测试保留，关闭回收逻辑时失败。
  - 验证：`go test -race ./internal/executor/... ./internal/proc/...`；`go test ./...` 证明旧路径仍可编译运行。
  - _Requirements: R5.3, R5.7, R6.2_

- [x] 8. Codex app-server 执行器
  - 依赖任务 1（P9–P12、P41）、3、7。在 `internal/executor/codexapp` 实现：版本门禁（从 `internal/executor/codex` 移来 `Resolve`）、app-server 在任务副本中启动、`--config` 覆盖（权限配置含收件目录只读和 `<副本>/.codex` 拒绝写、功能开关、逐个关闭 MCP）、`config/read` 和 `thread/start` 响应的沙箱核对、每轮启动前的 `.codex/` 检查、`thread/start` 和 `thread/resume`（不传 `sandbox`、`sandboxPolicy`）、三种确认请求转成 `Action`、「先问你」时挂起 JSON-RPC 回复和同一回合的等待队列、本轮放行时直接 `accept`、推送和开 PR 交给代为执行的回调后回 `decline` 并按 P11 告诉模型结果、`turn/interrupt` 后关闭进程并回收、事件映射为进度步骤、最终回复和测试结果、登录失效映射为「需要你回到电脑前」。
  - 先对真实 Codex 录制脱敏夹具，再写 design「Codex 执行器」契约测试一节列出的全部用例，另加 `plain` 副本（按 P9 结论）。
  - 验证：`go test ./internal/executor/codexapp/...`；用真实 Codex 在合成 git 仓库和合成普通文件夹上各跑一次「改文件、跑测试、触发一次先问你、同意后本轮另一个先问你直接做」，记录到 `verification/task-8-v4.md`。
  - _Requirements: R2.5, R2.7, R5.4, R5.5, R6.2, R6.6_

- [x] 9. Kiro 执行器、`agentrelay guard` 和登录同步
  - 依赖任务 1（P1、P3–P8、P13、P18、P41–P43）、3、7。在 `internal/executor/kiro` 实现 design「Kiro 执行器」：版本门禁、按任务生成专属 agent 配置（含收件目录和 `.kiro/**` 的 deny 规则、按应用实际位置加引号的钩子命令）和 `sandbox.json`、每轮启动前的检查（`kiro-cli whoami`、配置哈希、副本内同名 agent、副本里 `.kiro/hooks/` 或 `.kiro/settings/` 有文件时不启动、钩子自检）、`sandboxStatus` 必须为 active、steering 和 skills 的单向同步（按 P5、P7）、启动参数（`--model`、`--effort` 按 P3、P4）、prompt 走 stdin、stream-json 解析（进度、最终回复、credits、错误类型）、`--resume-id` 续接、确认后的继续 prompt 三种写法。实现 `agentrelay guard` 和后台的 `guard.sock` 判定服务（对端校验：应用实际位置的 `agentrelay`、不在沙箱里、父进程链上有这次运行的 kiro-cli；直接做、不做、先问你的三种情况、本轮已放行、代为推送最长 130 秒、出错按拦截）。实现 IDE 登录同步（独立实现，参考旧桥接 `sync_auth.py` 的规则，不复制代码）。
  - 先对真实 Kiro 录制脱敏的 stream-json 和钩子输入夹具。
  - 守护测试：副本内有 `agentrelay*` agent 时拒绝启动；沙箱未激活时取消；钩子自检的四个条件任一不满足时不启动、线路进入 `paused(guard_selfcheck_failed)`；guard 覆盖直接做、不做、先问你（无待确认、已有待确认、本轮已放行）、代为推送、socket 不通；登录同步覆盖 IDE 未登录、IDE 未变而库中不同时不覆盖、写前备份和写后核对、输出不含令牌。
  - 验证：`go test ./internal/executor/kiro/... ./cmd/...`；用真实 Kiro 在合成 git 仓库和合成普通文件夹上各跑一次「改文件、跑测试、触发一次先问你、同意后继续且本轮另一个先问你直接做」，记录到 `verification/task-9-v4.md`。
  - _Requirements: R2.2, R2.3, R2.7, R5.4, R5.5, R6.2_

- [x] 10. 代为推送和开 PR
  - 依赖任务 1（P16、P17）、2、3、4。新建 `internal/pushproxy`，按 design「代为推送和开 PR」：只推 `refs/heads/<任务分支>:refs/heads/<任务分支>`、远端必须是已配置的、带 git 加固、超时 120 秒、远端拒绝时如实返回；`gh` 已登录且远端是 GitHub 时开 PR，否则给出网页链接（其他平台按 P17）；`proxy_action` 的状态和审计 `proxy_executed`。
  - 守护测试：临时仓库加本地 bare 远端，`git push origin HEAD:other` 同意后远端只多出 `ar/<编号>/*`，`main` 和 `other` 不变；伪造的 `core.fsmonitor` 和用户的 `pre-push` 钩子都不执行；没有 `gh` 时返回网页链接；推送进行中重启后不重复推送（与任务 2 的 `unknown` 测试配合）。
  - 验证：`go test -race ./internal/pushproxy/...`。
  - _Requirements: R5.13_

- [x] 11. 调度、路由、确认和审计
  - 依赖任务 1（P31）、2、3、4、5、6、7、10。在 `internal/task` 之上实现调度器，新建 `internal/router`、`internal/approval`、`internal/audit`，扩展 `internal/im` 的 `Adapter`（见「现有代码的去留」）。实现 design「入站路由」整张表（私聊指令 `/new`、`/ws`、`/status`、`/pause`、`/resume`、帮助，引用回复和 `#n` 文本回退，指令词单独出现时回复用法）、新任务立即启动、接着做和排队、副本的创建和接着做时的重建、停止的三种目标和回复文案、确认请求的创建和决定、30 分钟确认超时、30 分钟无输出和 6 小时总时长、本轮放行接到两个执行器、代为执行接到 `PushProxy`、重启恢复和重放、线路暂停和恢复、接单开关、审计写入和 90 天清理。`/list`、`/use` 在任务 18 实现，这里只留路由。删除 `internal/core`，四种组合的测试迁到这里。
  - 守护测试：指令词单独出现不建任务、也不接着当前任务，每条都回复用法；线路暂停只挡新任务和接着做，停止、确认、放回、撤回照常，排队的轮次恢复后执行；没验证过的工作区类型不接单；停止目标解析（当前任务、最近发起、引用卡片、`#n`），其他私聊的停止被拒；停止后排队的消息不会马上跑起来；用含随机标记的消息、命令和附件文件名跑完整流程，`audit_event` 全表不含标记；暂停接单时正在运行的轮次照常完成。
  - 验证：`go test -race ./...`；四种组合用渠道和执行器夹具各跑一遍完整流程（新任务、接着做和排队、`/new`、`/ws`、先问你、同意后本轮放行、不同意、超时、停止、重启重放、代为推送）。
  - _Requirements: R5, R6.3, R6.4, R7.1, R7.2, R10.1_

- [x] 12. 卡片、完整回复和投递
  - 依赖任务 1（P30、P33）、11。新建 `internal/card`；`Redact`、`Truncate` 复制到 `internal/redact`，`internal/relay` 改为调用它。实现 design「卡片」：七种卡片和文本回复的内容（按 `interaction-v4.html` 的文案）、五种用户可见状态、文件清单和统计来自副本、完整回复分页和续页、逐页凭据筛查（私钥块、常见令牌格式、JWT、钥匙串里应用密钥的原值）、期望和已发修订号、同一卡片串行更新、进度至少间隔 1 秒、Lark 每秒不超过 5 次、终态优先、超过 14 天的 Lark 卡片改发文本、完成提醒、卡片重试不重新执行。
  - 守护测试：最终回复含合成私钥、`ghp_` 令牌和合成应用密钥原值，分页后所有出站消息都不含它们；卡片更新失败只重试卡片，不重新执行、不重新发起确认；终态更新覆盖排队中的进度更新。
  - 验证：`go test -race ./internal/card/... ./internal/redact/...`。
  - _Requirements: R5.8, R7.3_

- [x] 13. 附件收发
  - 依赖任务 1（P28、P32）、11、12。新建 `internal/attachments`，按 design「附件」：收件目录、安全文件名、大小上限（按 P28、P32 定数值写回 design）、新任务的临时目录、prompt 追加文件路径、只有附件时的 prompt；发回时的路径、逐级 lstat、普通文件、大小、凭据文件名和内容筛查、`O_NOFOLLOW` 打开后再核对、`attachment` 记录和审计。平台的下载和上传接口在任务 16、17 接入。
  - 守护测试：AI 写收件目录被拒，`plain` 任务的待放回清单和 `git` 任务的自动提交里都没有附件；指向合成凭据文件的符号链接、中间一级是符号链接、FIFO、副本外路径、超过上限的文件都被拒并在卡片上列出，副本里的普通文件发出。
  - 验证：`go test -race ./internal/attachments/...`。
  - _Requirements: R5.14_

- [ ] 14. 后台、socket、钥匙串和 macOS 启动入口
  - 依赖任务 1（P18–P21、P24）、2、11。实现 launchd 当前用户服务和 `start`、`stop`、`status`、`doctor`；`control.sock`（票据、启停、状态、`ide-notify`）和 `guard.sock`，权限只给当前用户，`control.sock` 按 `LOCAL_PEERPID` 拒绝受管进程树；`stop` 先停接单再按停止路径回收；改写 `internal/secret`（见「现有代码的去留」）。用少量 Swift 或 AppKit 代码做 `.app` 的 GUI 进程（`LSUIElement`）：确保后台在运行、申请票据后用默认浏览器打开引导页、`NSOpenPanel`、移动应用（按 P21）、App Translocation 检测、通知、`SMAppService` 登录项。所有引用应用路径的地方取实际位置。`cmd/agentrelay` 新增 `setup`（只打印并打开地址）、`start`、`stop`、`status`、`doctor`、`guard`、`ide-notify`，旧子命令留到任务 16。
  - 守护测试：受管执行器进程、它的子进程和脱离进程组的孙进程连 `control.sock` 都被拒，非受管进程能连上；重复 `start`、`stop` 无副作用。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；实测从 Finder 双击含空格路径的应用打开引导页、不打开 Terminal，关闭页面后后台继续运行，重启电脑后登录项拉起后台，在「登录项」里关掉时 `doctor` 提示。记录到 `verification/task-14-v4.md`。
  - _Requirements: R1.1, R1.2, R1.5, R4.2, R4.3, R6.5_

- [ ] 15. 网页引导
  - 依赖任务 1（P1–P4、P22–P24）、4、5、8、9、14。在后台的 HTTP 服务上用 `go:embed` 提供引导页，按 `setup-web-v4.html` 和 design「网页引导和草稿状态」实现：欢迎页和 4 个阶段、每一步的检查函数（通过、失败原因代码、等待中、只记录确认）、外链和系统授权预告、等待类检查每 30 秒一次和 macOS 通知、线路状态和草稿的原子切换、执行器的检测（含 Finder 环境）、一键安装（核对签名或 SHA-256，装进 `tools/`）、登录和真实运行验证（按工作区类型）、添加和移除工作区（git 检测不触发安装弹窗、默认分支、按普通文件夹处理、大小上限、iCloud 提示、后台实读一次）、记录登录 shell 的 `PATH`、「已配置」视图（工作区、接单开关、模型和 effort、通知私聊、三项可选功能）、访问限制（回环、一次性票据换会话 cookie、`Host`、`Origin`、防跨站请求凭据、凭据只返回末 4 位）。渠道的步骤在任务 16、17 接入。
  - 守护测试：其他机器、过期会话、跨站写请求被拒；页面和接口不含凭据原值；只更换执行器时复用已验证的绑定；切换完成前收到的消息仍走生效配置。
  - 验证：`go test ./...`；实测从双击应用开始走完执行器和工作区两个阶段，退出重开从最早没通过的一步继续，记录每一步检查按钮的实际结果和触发的系统弹窗到 `verification/task-15-v4.md`。
  - _Requirements: R1, R2.1–R2.6, R4.3_

- [ ] 16. 钉钉渠道，删除旧路径
  - 依赖任务 1（P29–P33）、8、11、12、13、15。扩展 `internal/im/dingtalk`，按 design「钉钉企业应用机器人」：引导页的开发者权限确认、逐步跳转和一次粘贴凭据、Stream 连接和各项检查（按 P29）、一次性验证码绑定（沿用 `owner.go`）、`StandardCard` 加 `cardBizId` 的发送和覆盖更新、引用回复（按 P31）和文本回退、附件的下载和上传（按 P32）、验通、绑定后的欢迎语、断线重连。钉钉 → Codex 在新路径上真机跑通后，同一个提交删除 `internal/relay`、`internal/snapshot`、`internal/executor/codex` 的 exec 部分和 `cmd/agentrelay` 的旧子命令。
  - 验证：`go test ./...`；真机记录到 `verification/task-16-v4.md`：本人私聊派任务、接着做和排队、确认卡片长按回复同意和不同意、`#n` 文本回退、停止、群聊和其他账号被拒、收发附件、重连后新消息和已知原卡的更新重试。缺少企业权限时记为阻塞，旧路径不删，留到真机跑通。
  - _Requirements: R3.3, R3.4, R4.1, R5, R7.3, R7.4_

- [ ] 17. Lark 渠道
  - 依赖任务 1（P25–P28）、11、12、13、15，可与任务 16 并行。新建 `internal/im/lark`，按 design「Lark 国际版」：设备授权注册和品牌校验、屏蔽 SDK 的 stdout 输出、需要发布和审核中两种情况（按 P26）、已有应用「先建长连接再保存订阅」的顺序、一次性验证码绑定和扫码人核对（按 P27）、卡片 JSON 2.0 和 `update_multi`、`card.action.trigger` 回调的核对和回调响应更新（确认、放回、停止、冲突、验通五种按钮）、`parent_id` 引用回复、可选的机器人菜单（按 P25）、附件（按 P28）、验通。
  - 验证：`go test ./...`；真机记录到 `verification/task-17-v4.md`：扫码新建和已有应用两条路径、按钮同意和不同意、他人点击和重复点击无效、停止按钮、长按回复接着做和停止、放回按钮、锁屏时收到确认提醒、收发附件、菜单。受租户限制时记录阻塞条件。
  - _Requirements: R3.1, R3.2, R3.3, R4.1, R5, R7_

- [ ] 18. 接手 IDE 会话和 IDE 完成推送
  - 依赖任务 1（P34–P40）、9、11、14、15。新建 `internal/idesessions`，按 design「接手 IDE 会话和 IDE 完成推送」：`/list` 按私聊所选执行器列出会话（Codex 按 P34）、`/use` 复制会话后建任务并续接（按 P35–P37 和退路）、IDE 完成推送的钩子文件（位置按 P38、P39，写之前在引导页列出并确认，`git` 仓库写 `.git/info/exclude`）、`agentrelay ide-notify`（按 P40）、去重和发送、引用这条消息回复等同 `/use`、关闭时只删 AgentRelay 写过的内容、副本清理时用 `thread/delete` 删掉 Codex 的分叉。
  - 守护测试：用合成会话目录 `/use` 并接着做两轮，原会话目录逐字节不变；会话的工作目录不是已添加工作区时不建任务；同一事件并发投递 3 次只发一条，回复内容变化后再发一条；关闭推送后工作区里没有 AgentRelay 的钩子文件，`.git/info/exclude` 里其他内容不变。
  - 验证：`go test ./internal/idesessions/...`；实测在本机 Kiro IDE 上用合成项目跑一次 `/list`、`/use` 和一次完成推送，记录到 `verification/task-18-v4.md`。
  - _Requirements: R9_

- [x] 19. 运行状态通知
  - 依赖任务 11、12、14。新建 `internal/ops`，按 design「接单开关和运行状态通知」：心跳和「恢复在线」、每 10 分钟的依赖检查（不触发 git 安装弹窗，`gh` 缺失不提醒）、`dependency_missing` 暂停和自动恢复、可选的每日状态、通知私聊。
  - 守护测试：连续 3 次缺同一组依赖只提醒一次，线路为 `paused(dependency_missing)`，恢复后提醒一次并回到 `active`；心跳停 6 分钟后恢复发一次「恢复在线」，停 4 分钟不发；重启后不重发当天的每日状态。
  - 验证：`go test ./internal/ops/...`。
  - _Requirements: R4.3, R10.2, R10.3, R10.4_

- [ ] 20. 四种组合的真机联调和诊断
  - 依赖任务 6、8、9、10、13、16、17、18、19。用开发包完成 Lark → Kiro、Lark → Codex、钉钉 → Kiro、钉钉 → Codex 的验通，各自在合成 git 仓库上跑通 R8.2 列出的流程，并各做一次 R4.4 的运行中停止验收（进程释放、副本和改动保留、没有放回和推送、原卡更新）；在一个合成普通文件夹上验证放回、冲突选择和撤回。完善 `doctor` 和「需要你回到电脑前」卡片，覆盖执行器登录过期、版本不在列表、钩子自检失败、依赖缺失。
  - 验证：执行器版本和每个组合的结果记录到 `verification/task-20-v4.md`，真机、模拟和阻塞分开写。
  - _Requirements: R4, R5, R8.2_

- [ ] 21. 打包、签名、EDR 说明和整体验收
  - 依赖任务 1（P15）、14–20。提供可重复的打包命令，构建 `AgentRelay.app` 和 `AgentRelay-macOS-arm64.zip`，附带钉钉机器人图标和预览图；开发包和公开分发包的命名可区分。README 说明解压、首次运行、渠道绑定与执行器切换、按执行器配置的工作区（AI 直接在里面改，见任务 23、24）、沙箱边界（同意过的动作仍受沙箱约束）、代为推送、停止、诊断和卸载。按 design「macOS 分发及启动」编写 EDR 放行说明。获得发行凭据后完成签名、公证、装订和解压后校验（`codesign --verify --deep --strict`、`xcrun stapler validate`）；缺少凭据时保留开发包和检查结果。
  - 验证：在干净的 Apple Silicon Mac 上从下载 ZIP 开始，按 R8.2 逐个组合提交真机证据；在装有 EDR 的公司电脑上记录 R8.4 的结果；按 R8.3 记录总耗时和外部审批等待时间。再次运行 `go test ./...` 和 macOS arm64 构建检查。结果记录到 `verification/release-v4.md`。
  - _Requirements: R1, R8_

- [ ] 22. 钉钉卡片按钮（高级版卡片，普通版兜底）
  - 依赖任务 12、16。按 design「钉钉企业应用机器人」的「卡片」：`binding.card_template_id` 和 `dingtalk_card` 表（迁移 0002）；有模板 ID 的线路用 `createAndDeliver` 和 `PUT /v1.0/card/instances` 发送和更新，`cardParamMap` 按模板约定；Stream 连接订阅 `/v1.0/card/instances/callback`，按 `slot` 和卡片现状还原按钮的 `Callback`，核对操作人、组织和私聊后交给调度器，响应带回更新后的卡片；卡片渲染按私聊决定钉钉卡片带不带按钮（`im.ButtonCards`）；模板或权限错误时本次运行内退回普通版，当场重发并把按钮换成长按回复的提示；普通版卡片的排版按 kiro-bridge 的 Lark 卡片收紧（标题带状态符号、提示不加粗、页脚只留编号、执行器、用时）；引导页「卡片按钮」一步（模板 ID 的格式检查、「先不用按钮」）和带按钮的验通；随包的模板搭建说明。
  - 守护测试：按钮回调的他人点击、其他组织、重复投递、置灰按钮、不存在的 `slot` 都不生效；同一张卡片带按钮发出后，更新仍走高级版接口，退回普通版之后的卡片更新走普通版接口；模板错误后同一张卡片只按普通版重发一次。
  - 验证：`go test ./...`；真机（需要钉钉企业开发者权限和手机）：导入模板，验通点「收到了」，确认卡片的同意和不同意、停止各点一次，他人点击无效；删掉模板 ID 后退回普通版。记录到 `verification/task-22-v4.md`。
  - _Requirements: R3.4, R4.1, R5.5, R5.7, R5.8_
- [x] 23. 去掉副本：任务直接在工作区里做
  - 依据 2026-12-08 的规格改动（requirements R2.4、R5.2、R5.8、R5.10 取消、R5.13、R6.1、R6.2，design「工作区」）。任务 4、5、6 的副本、放回和撤回被这一项取代；它们的勾选和验证记录保留为历史。
  - 依赖任务 20。按层做，每层单独提交、单独跑 `go test ./...`：
    1. 执行器和调度器：`internal/scheduler` 的 `prepare` 改为直接给工作区真实路径，删掉副本创建、恢复、统计、自动提交和 7 天副本清理；清理改为只删 7 天没有新轮次的任务的收件目录、专属 agent 配置和 Codex 分叉线程。Kiro 的钩子和配置检查、Codex 的 `cwd` 和权限配置改按工作区，删掉 `CheckCodexDir` 的基线比对，`.kiro/hooks/agentrelay-ide-done.json` 不挡 Kiro 启动。
    2. 判定和沙箱：`internal/policy` 按 design「动作分级与拦截」改规则表和可写范围（工作区可写，`.kiro/`、`.codex/`、`.git/config`、`.git/hooks/` 拒写；新增「丢弃改动、改写历史、切换分支」为「先问你」；删掉「改动工作区」的「不做」）；Kiro 权限规则和 Codex 权限配置同步。
    3. 代为推送：`internal/pushproxy` 改推同意时检出的当前分支，默认分支和 detached HEAD 为「不做」，去掉对象目录并入。
    4. 文件清单：执行器把放行的文件改动（Codex `fileChange`，Kiro 放行的 `fs_write`、`str_replace`）交给调度器，记在 `round` 上，卡片从这里取；删掉从副本计算的统计。
    5. IM 和卡片：`internal/card`、`internal/router` 删掉放回、先不放、撤回、冲突卡片和合并命令，「做完了」卡片按 design「卡片」改；指令词只剩「同意」「不同意」「停止」。
    6. 引导页和工作区：`internal/setup` 删掉「按普通文件夹处理」、大小上限和按工作区类型分开的真实运行验证，加上直接改动的说明；`doctor` 不再列副本。
    7. 删除 `internal/worktree`、`internal/plaincopy`、`internal/putback` 和只为它们存在的代码；数据库里的旧列保留不用，不写迁移。
  - 守护测试：design「数据模型」表中新增和改写的各行（同一工作区并发、文件清单、收件目录清理、`.kiro/` 等四处拒写、丢弃改动的 git 操作、代推当前分支、git 调用加固、停止后改动留在工作区、移除工作区后不能接着做）。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；用开发包在一个合成 git 仓库上，两个执行器各跑一次同一工作区上 2 个并发任务和一次代为推送，记录到 `verification/task-23-v4.md`。
  - _Requirements: R2.4, R5.2, R5.8, R5.13, R5.14, R6.1, R6.2, R7.2, R9.2_
- [x] 24. 工作区按执行器分别配置，Kiro 工作区可以有多个文件夹
  - 依赖任务 23。按 design「工作区」和「数据模型」：迁移 0004（`workspace.executor`、`workspace_root`，已有工作区记为已移除）；引导页按执行器分别添加、改名、移除工作区，Kiro 工作区添加和移除文件夹（至少留一个），Codex 只能一个；`Policy`、沙箱和提示按工作区的全部文件夹；git 相关按所在文件夹；`/ws`、`/list`、`/use` 只看所选执行器的工作区；切换执行器后当前工作区改为新执行器的第一个；IDE 完成推送的钩子按文件夹写。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；守护测试：Kiro 工作区第二个文件夹里的写入放行、另一个执行器的同一文件夹按工作区以外判定、`/ws` 只列所选执行器的工作区、迁移后旧工作区已移除且旧任务仍能读到；真实运行：Kiro 在两个文件夹的工作区里各改一个文件，Codex 在单文件夹工作区里改一个文件，记录到 `verification/task-24-v4.md`。
  - _Requirements: R2.4, R2.6, R5.11, R6.1, R9.1, R9.2_

- [ ] 25. 密钥存文件，「已配置」里可以重新配置 IM 应用
  - 依赖任务 24。按 design「密钥文件和重新配置应用」：`internal/secret` 的文件实现和启动时从钥匙串迁移；后台、引导页、CLI 改用文件；「已配置」视图每条线路的「重新配置应用」，同一应用只换密钥，换应用走完剩下步骤后替换绑定；密钥读不到时线路卡片显示入口。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；守护测试：密钥文件 `0600`、写入原子、页面和日志不出现密钥原值；迁移读得到的搬进文件并删钥匙串条目、读不到的跳过且线路显示入口；同一应用重新配置后绑定和私聊状态不变、连接恢复；换应用中途放弃时旧绑定照旧接单。真机：装新版后不再出现 `secret_locked`，重新构建再装一次，两条线路不用重输密钥就在线，记录到 `verification/task-25-v4.md`。
  - _Requirements: R1.1, R3.5, R6.5_

- [x] 26. 后台改用普通 LaunchAgent，覆盖安装后不用手动处理
  - 依赖任务 14、21。按 design「macOS 分发及启动」：GUI 进程写 `~/Library/LaunchAgents/com.agentrelay.agent.plist`（绝对路径 `ProgramArguments`，内容不变不重写）并用 `launchctl bootstrap` 加载，不再用 `SMAppService`；已加载但后台不应答时 `kickstart -k`，定义或程序路径和当前应用不一致时先 `bootout` 再加载；`login_item` 的 `status`、`register`、`unregister` 按定义文件和加载状态回答；以前的 `SMAppService` 注册注销一次；「帮我移过去」改写定义文件；`--unregister-login-item` 改为卸下服务、删定义文件并注销旧注册。`scripts/build-app.sh --install` 去掉只为 `SMAppService` 存在的等待和旧副本注销，等到新装的 `agentrelay status` 报告 `/Applications` 的程序和刚构建的版本。`start`、`doctor`、引导页「后台运行」一步、卸载说明和 EDR 放行说明按新做法改。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；`swiftc -typecheck` 应用源码；真机连续三次 `scripts/build-app.sh --install`（版本各不相同），每次不做任何手动操作：后台在脚本等待内应答，`agentrelay status` 显示 `/Applications` 的程序和新版本，`launchctl print gui/<uid>/com.agentrelay.agent` 为 `state = running` 且路径在 `/Applications`，`agentrelay doctor` 的后台和登录项为 ✓；第一次安装从旧 `SMAppService` 注册迁移过来；`agentrelay stop` 后 `start` 能拉起，出错退出时 `KeepAlive` 拉起，退出 GUI 进程不影响后台。记录到 `verification/task-26-v4.md`。
  - _Requirements: R1.2, R4.2_
- [x] 27. 不需要管理员权限的安装：安装脚本和去掉管理员授权框
  - 依赖任务 26。按 requirements R8.5 和 design「安装脚本」：压缩包里附带 `install.sh`（`--check` 只检查）；「帮我移过去」不再请求管理员授权，不能写 `/Applications` 时移到 `~/Applications`；文档和放行说明同步。
  - 验证：`shellcheck` 或 `bash -n`；`swiftc -typecheck`；`go test ./...`；`package.sh` 打包后解压，在本机用 `install.sh --check` 和 `install.sh` 各跑一次（覆盖已装的版本），后台从新装的应用运行；用一个不能写的目标位置模拟没有管理员权限，确认装到 `~/Applications` 且全程没有授权框。记录到 `verification/task-27-v4.md`。
  - _Requirements: R1.5, R8.4, R8.5_

- [x] 28. Lark 指令回复改成卡片，`/list` 和 `/ws` 带按钮；指令回复只说这条线路
  - 依赖任务 18、24。起因：主人真机看到 Lark 上 `/status`、`/list` 是纯文本，比旧桥接的卡片难看，`/status` 还列出钉钉 · Codex 线路。按 requirements R5.11、R5.12、R9.1、R9.2 和 design「卡片」的「指令回复」、「按钮回调」，分两步，各自提交：
    1. `/status` 只列这个私聊所在的线路；暂停原因、`/ws` 没有工作区、帮助里的「AI 助手」「AI」在知道执行器时写执行器名。
    2. Lark 上的指令回复发成卡片（`im.Card` 加副标题和逐行列表，`internal/card/lark` 画成旧桥接的样式），不记入 `card` 表，带幂等键重试，超过请求体上限退回文本分页；`scheduler.Sessions.List` 改为返回结构化列表；按钮值 `session_id`、`workspace_id` 和对应的路由；「接着做」只认最新 `/list` 里的会话；当前任务就是从这个会话接手的时，点按钮不再接手（`/use <编号>` 照旧）。钉钉照旧发文本。
  - 守护测试：Lark 私聊的 `/status` 回复不出现「钉钉」「Codex」；每种指令回复的 Lark 卡片 JSON 存快照（`internal/card/testdata/lark/replies/`），钉钉文本快照不变（除第 1 步的改动）；按钮值只接受这两种单键形状；旧列表的「接着做」、已移除工作区的「切换」不生效；连点两次「接着做」只建一个任务；他人点击、重复投递不生效（沿用适配器和去重键）。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；真机（Lark 私聊）：`/status`、`/list`、点「接着做」、`/ws`、点「切换」、`/new`、`/help` 各一次截图，记录到 `verification/task-28-v4.md`。
  - _Requirements: R5.9, R5.11, R5.12, R9.1, R9.2_
- [ ] 29. Lark 交互对齐旧桥接：结果另发新消息、标题带原消息、按钮样式、接着这件事、IDE 推送按钮、运行状态通知卡片
  - 依赖任务 28。按 requirements R5.6、R5.8、R9.3 和 design「卡片」的「结果消息」「运行状态通知」「Lark 排版」，分步提交：
    1. 运行状态通知（恢复在线、依赖缺失和恢复、每日状态）、有文件没收到、工作区已移除这几种回复补上文字（之前没有文字，发不出去）；Lark 上运行状态通知发成卡片。
    2. 结果消息：调度器在轮次结束（本人停止除外）时登记结果卡片（`card.kind` 沿用 `reminder`），不再发完成提醒；卡片层把结束时的内容画在结果卡片上，续页和文件跟在它后面，原任务卡片改为「结果在下面一条消息」。
    3. 标题带本人消息前 24 字、正在做和排队中引用原消息（轮次结束时去掉）；按钮小号靠左、停止和不同意红色。
    4. 「接着这件事」（`task_id` + `continue`）和 IDE 推送的「在手机上接着做」（`notice_id`），以及路由和调度。
  - 守护测试：运行状态通知每种都有文字；结果卡片回复在本人消息下面、续页跟在结果卡片后、原卡片只剩一行；本人停止时不另发；长按结果卡片回复接着那个任务；轮次结束后 `card.content` 里没有原消息全文；按钮值只接受规定形状；别的私聊的任务、推送卡片不生效；重复投递不生效。Lark 卡片快照更新，钉钉快照只随第 1、2 步变化。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`；真机（Lark 私聊）：一件 1 分钟内做完的事（结果消息响提醒）、一件中途点停止的事、点「接着这件事」、IDE 推送点「在手机上接着做」，截图记录到 `verification/task-29-v4.md`。
  - _Requirements: R5.6, R5.7, R5.8, R9.3, R10.2, R10.3, R10.4_
- [ ] 30. 工作区里的 Kiro 钩子和 MCP 配置由本人逐个放行
  - 起因（2026-12-10）：原来工作区第一个文件夹的 `.kiro/hooks/`、`.kiro/settings/` 里有任何文件就不运行，带团队钩子或 MCP 配置的仓库都不能交给 Kiro。按 requirements R6.2 和 design「Kiro 执行器」的「工作区里的钩子和 MCP 配置」：`internal/kiroconfig` 列文件、算 SHA-256、取出命令和命令里用到的文件夹内路径；迁移 0005 的 `kiro_config_trust`；`executor.Request.TrustedConfig` 由调度器每轮带上，Kiro 执行器启动前比对；「已配置」页面列出文件、命令和提醒，「放行」「取消放行」；`doctor` 报告没放行的文件。
  - 守护测试：`kiroconfig` 的列举、符号链接和超大文件、比对、命令里的路径；Kiro 执行器放行后启动，少放一个、放行后改过、多一个文件、符号链接都不启动；引导页放行只认页面显示的内容，改过后要重新放行，取消放行生效，工作区外的路径不能放行；调度器把放行记录带给执行器。
  - 验证：`go test ./...`；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`。真机：在带钩子的 Kiro 工作区里，放行前手机派活卡片说明原因、放行后开工、改一下钩子文件后再次被挡，记录到 `verification/task-30-v4.md`。
  - _Requirements: R6.2_
## 已定事项

- 重启时 `pending` 运行的绑定或执行器配置已失效：运行记 `cancelled`，轮次记 `not_done(invalid_config)`（2026-12-07 定，已写进 design「状态」和「重启恢复」）。
