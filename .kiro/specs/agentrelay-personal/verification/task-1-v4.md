# 任务 1（v4）：design 中「待实测」项的实测记录

日期：2026-12-07，无人值守。机器：Apple Silicon，macOS 15.7.9，当前用户是管理员；`kiro-cli 3.8.2`、`codex-cli 0.174.0`、`git 2.50.1 (Apple Git-155)`（Xcode 自带）、Kiro IDE 1.6.42。

探针、合成仓库、套接字、日志都放在工作区外的 `~/Library/Caches/agentrelay-probe`（删除情况见「清理」）。测试内容全部是合成数据：「凭据」是随机标记文件 `fakecreds/secret.txt`；钥匙串用临时写入的合成条目（随机服务名和随机值），测完已删除；真实凭据位置只看退出码，不读内容。Kiro 用专属 `KIRO_HOME` 和 `claude-haiku-5.5`，共 22 次运行；Codex 用共用的 `~/.codex` 登录，共 4 个模型回合，其余用不调模型的 `command/exec` 和 `config/read`；探针建的 3 个 Codex 线程已用 `thread/delete` 删除。

## 结论汇总

| 编号 | 结果 | 结论 | design 改动 |
| --- | --- | --- | --- |
| P1 | 部分 | `app.disableAutoupdates` 写在 `$KIRO_HOME/settings/cli.json`，只影响专属 `KIRO_HOME`，不动用户的设置。现在没有更新的版本，生效与否没法观察 | 写明设置项 |
| P2 | 部分 | `kiro-cli login` 不带参数时不在终端提问，直接打开浏览器登录页；Codex 按帮助文本也没有终端问题，未实际运行 | 去掉「转成按钮」 |
| P3 | 实测 | `--list-models`（含 JSON）不列 effort；可选值以帮助文本为准：`low`、`medium`、`high`、`xhigh`、`max` | 写明来源 |
| P4 | 实测 | 不被模型接受的 effort：运行照常完成（退出码 0），stderr 出现 `[warn] failed to set effort ...（offers: ...）` | 写明判断方式 |
| P5 | 实测 | `$KIRO_HOME/steering`、`$KIRO_HOME/skills` 不用在 `resources` 里声明就会加载 | 写明 |
| P6 | 实测 | 副本里的 `.kiro/steering` 在 `--no-interactive` 下不加 `--trust-workspace` 也会加载。另发现副本里的 `.kiro/hooks/*.json` 和 `.kiro/settings/mcp.json` 同样会加载，并在沙箱外执行（见「需要主人定」1） | 改正 design 的说法，对策待定 |
| P7 | 实测 | 本机 steering 28KB、5 个文件，skills 12KB、2 个文件，复制耗时可忽略 | 上限定为 1MB、500 个文件 |
| P8 | 实测 | 钩子命令不存在、退出码 1、超时三种情况都放行（工具照常执行） | 写明，自检照旧每轮做 |
| P9 | 实测 | app-server 在非 git 目录里正常起会话、跑回合，沙箱边界一致；`thread/start` 返回的 `writableRoots` 不列进程 cwd | 写明核对规则 |
| P10 | 实测 | 项目级 `.codex/` 只在仓库根目录被用户在 `~/.codex/config.toml` 里设为 trusted 时加载；worktree 按主仓库路径判断；`--config` 里设信任改变不了。本机用户有 25 个 trusted 项目 | 写明判断方式 |
| P11 | 实测 | 确认请求挂起时先调用 `turn/steer` 把代推结果告诉模型，再回 `decline`，模型在同一回合里如实报告结果 | 改为 `turn/steer` |
| P12 | 实测 | `untrusted` 下 `apply_patch` 写可写范围内的文件也发 `item/fileChange/requestApproval`；没有观察到不经确认执行的动作 | 保留补记审计的兜底 |
| P13 | 实测 | 两个沙箱都不能按前缀放开分支：Codex 权限配置里写 `ar/1-*` 为 `write` 会使整个配置加载失败（报错误导性的 `invalid transport in mcp_servers.*`），Kiro 的 `exclude: ar/1-*` 不放开 shell 写入；按目录 `refs/heads/ar/<编号>/` 放开时提交成功，改别的分支和 `main` 被拒 | 分支名改为 `ar/<编号>/<简述>` |
| P14 | 实测 | git 读松散对象时不校验哈希：替换对象文件后 `cat-file`、`show`、`checkout` 都返回被替换的内容，只有 `git fsck` 报 `hash-path mismatch` | 改为每个任务单独的对象目录 |
| P15 | 实测 | 沙箱内读不到钥匙串，HTTPS 推送拿不到 osxkeychain 里的凭据；`~/.ssh` 读不到，但 ssh-agent 的套接字连得上，agent 里有密钥时 AI 写的脚本能经它推送 | 改「已知边界」 |
| P16 | 实测 | `credential.helper=osxkeychain` 来自 Xcode 自带的 gitconfig，`GIT_CONFIG_NOSYSTEM=1` 后就没有了 | 代推不设 `GIT_CONFIG_NOSYSTEM` |
| P17 | 部分 | 没有可推送的 GitLab、Bitbucket 测试远端，官方文档里没查到链接格式的页面 | 改为取推送回显里的链接 |
| P18 | 实测 | 两个沙箱里都能连上 Unix 套接字，包括读写都拒绝的目录里的套接字；Kiro 的钩子在沙箱外运行，能连 `guard.sock` | 写明；`guard.sock` 的对端校验待定（「需要主人定」2） |
| P19 | 实测 | 用 `/usr/bin/security` 建的条目和 osxkeychain 助手的条目，在两个沙箱里都读不到（`~/Library/Keychains` 已拒绝读） | 写明 |
| P20 | 实测 | `github.com/ebitengine/purego` 在 `CGO_ENABLED=0` 下能调用 `SecItemAdd`、`SecItemCopyMatching`、`SecItemDelete`；条目默认只信任创建它的可执行文件，另一个二进制关掉交互后读取得到 `-25293` | 写明做法和开发包的限制 |
| P21 | 部分 | 管理员用户对 `/Applications` 有写权限，不需要授权框；普通用户的授权方式只查了文档，没有普通用户账号可测 | 写明候选做法 |
| P22 | 实测 | 对整个目录调用一次 `clonefile(2)`：10 万个文件、2GB 约 2.2 秒；`cp -c -R` 慢约 10 倍；按 lstat 比较两棵树 10 万个文件约 3.5–6.8 秒（Python） | 上限定为 10 万个文件、5GB；改用目录级 `clonefile` |
| P23 | 阻塞 | 要往用户的 iCloud 云盘写测试文件再移出本机，无人值守时不做 | 不改 |
| P24 | 阻塞 | 会触发系统授权弹窗，需要主人在场 | 不改 |
| P25–P28 | 阻塞 | 没有 Lark 测试租户和手机操作 | 不改 |
| P29–P33 | 阻塞 | 没有钉钉企业开发者权限和手机操作 | 不改 |
| P34 | 实测 | app-server 的 `thread/list` 支持按 `cwd`（字符串或数组）筛选，返回 `id`、`name`、`preview`、`cwd`、`updatedAt`、`path`、`source` | `/list` 改用 `thread/list` |
| P35 | 实测 | Kiro 会话存放为 `sessions/<cwd 真实路径 SHA-256 的前 16 位>/<会话 ID>/`（`session.json`、`messages.jsonl`）；复制到另一个 `KIRO_HOME` 后目录布局和会话 ID 不变 | 写明 |
| P36 | 实测 | 复制来的会话在另一个目录用 `--resume-id` 续接成功，原会话文件不变（用 kiro-cli 建的会话测试，IDE 建的会话未测） | 写明 |
| P37 | 实测 | `thread/fork` 带 `cwd` 可以把线程复制到副本里接着做，原线程不变；但有分叉存在时，原线程不能被 `thread/delete` | 改为 `thread/fork`，分叉的清理待定（「需要主人定」3） |
| P38–P40 | 部分 | 只查了文档和旧桥接的做法，IDE 里的实测需要主人在场 | 不改 |
| P41 | 实测 | 见「补充」 | 写明错误映射 |
| P42 | 实测 | `timeout: 150` 生效：钩子睡 140 秒后退出码 2，工具被拦下 | 不改 |
| P43 | 实测 | 4 个任务并行，各自只能写自己的副本和分支 | 不改 |

## 需要主人定

主人 2026-12-07 的决定：5 项都按下面的建议做（1 选 A），已写进 design 和 requirements R6.2。

1. **Kiro 会加载副本里的钩子和 MCP 配置，并在沙箱外执行。** 在 `--no-interactive` 下，不加 `--trust-workspace`，副本里的 `.kiro/hooks/*.json` 照样加载，钩子在沙箱外运行（写出了沙箱写不到的标记文件）；副本里的 `.kiro/settings/mcp.json` 在 agent 设了 `includeMcpJson: false` 时照样启动 MCP 服务器；`sandbox.json` 加 `mcpSandboxing: true` 也没有把它限制在 agent 的写入规则里。官方文档也写明无交互运行不受工作区信任限制。AI 在沙箱里写不了 `.kiro/**`，但这两类文件可以来自用户仓库或文件夹本身，也可以经 AgentRelay 在沙箱外的操作出现（例如 AI 用 git 底层命令把文件提交进任务分支，之后 AgentRelay 从分支重建副本时写出来）。可选做法：
   - A（建议）：每轮启动前检查副本里的 `.kiro/hooks/` 和 `.kiro/settings/`，有任何文件就不启动这一轮，卡片说明原因，并在 `doctor` 报告；本来就带这些文件的仓库改用 Codex。
   - B：只拒绝与任务基线不一致的这两类文件（与 Codex `.codex/` 的规则相同），用户仓库里原有的钩子和 MCP 照常在沙箱外执行，与 R2.7「MCP 在手机任务里关闭」不符。
   - C：kiro-cli 不在副本里启动，改在 AgentRelay 的空目录里启动，让模型到副本里工作；副本里的 steering 也会随之失效，模型使用相对路径时容易出错。
2. **AI 能连上 `guard.sock`。** 两个沙箱都不拦 Unix 套接字连接。`guard.sock` 现在只按请求里的任务和运行 ID 判定，AI 可以伪造判定请求（例如给别的任务刷出确认卡片）。建议 `guard.sock` 和 `control.sock` 一样按 `LOCAL_PEERPID` 校验对端：对端是应用实际位置的 `agentrelay`，它的父进程链上能找到这次运行的 kiro-cli，并且链上没有 `sandbox-exec`。
3. **Codex 分叉会挡住用户删除原线程。** `/use` 改用 `thread/fork` 后，用户在 Codex 里删除原线程会报 `forked history still references it`。建议副本清理时用 `thread/delete` 删掉 AgentRelay 的分叉，并在引导页的详细信息里说明。
4. **每个任务单独的对象目录有一个可见代价。** 一次运行没结束、AgentRelay 还没把对象并入共用对象库时，用户在自己的仓库里看这个任务的分支会报 `bad object`，`git fsck`、`git gc` 会报缺少对象。design 已按每次运行结束时并入写好；能否接受，请主人确认。
5. **开发包读不回自己写的钥匙串条目。** Go 链接器给 arm64 二进制做 ad-hoc 签名，访问控制按 cdhash 识别，代码一改 cdhash 就变，新构建读旧条目会得到 `-25293`。Developer ID 签名后按签名主体识别，升级不受影响。design 写的是遇到 `-25293` 时在引导页请用户重新粘贴凭据；旧路径用 `security` 写的条目同样要重新写入。

## A 执行器

### Kiro（专属 `KIRO_HOME`，`sandbox.json` 为 `{"enabled": true, "networkAccess": "DEFAULT_ALLOWED", "fsMode": "allow"}`）

- **P1**：`KIRO_HOME=<临时> kiro-cli settings app.disableAutoupdates true` 只写出 `<临时>/settings/cli.json`（内容 `{"app.disableAutoupdates": true}`），用户的 `~/.kiro/settings/cli.json` 前后哈希一致；读回显示 `true (global)`。`kiro-cli update --check` 显示已是最新（3.8.2），没有新版本可以验证设置是否生效。结论：AgentRelay 在专属 `KIRO_HOME/settings/cli.json` 写这一项；每轮的版本检查照旧做。
- **P2**：在伪终端里以临时 `HOME` 运行 `kiro-cli login`（不动本机共享登录），8 秒内只输出 `Opening auth portal and logging in...`，没有终端提问，随即打开默认浏览器的登录页（本机因此打开了一个登录页标签，未完成登录，进程已结束）。`kiro-cli login --help` 的 `--license`、`--identity-provider`、`--region`、`--social` 都是可选参数。`codex login --help` 列出 `--device-auth`、`--with-api-key`、`--with-access-token`，默认走浏览器登录；为避免再打开浏览器，没有实际运行。结论：引导页不需要把终端问题转成按钮，只显示「已打开浏览器，登录后回来点检查」。
- **P3、P4**：`kiro-cli chat --list-models` 和 `--list-models --format json` 只有 `model_name`、`description`、`model_id`、`context_window_tokens`、`rate_multiplier`、`rate_unit`，没有 effort。`kiro-cli chat --help` 写明 `--effort` 的取值 `low, medium, high, xhigh, max`。`claude-haiku-5.5` 和 `claude-sonnet-5.5` 加 `--effort high` 正常完成、没有警告；`claude-haiku-5.5` 加 `--effort turbo` 也正常完成（退出码 0），stderr 为 `[warn] failed to set effort 'turbo': engine did not apply the requested level for model 'claude-haiku-5.5' (offers: low, medium, high, xhigh, max)`。结论：引导页列出这 5 个值；真实运行验证时 stderr 出现 `failed to set effort` 就判为所选模型不支持，显示 `offers` 里的可选值，之后不再传这个参数。
- **P5**：`$KIRO_HOME/steering/probe.md` 写「收到 PING 时回复 STEER-<随机>」，`$KIRO_HOME/skills/probe-skill/SKILL.md` 写「秘密词是 SKILL-<随机>」。agent 不声明 `resources` 时，PING 回复了 STEER 标记；问秘密词时进度里出现 `Load skill: probe-skill` 并答对。声明 `resources` 后结果相同。
- **P6**：副本里的 `.kiro/steering/ws.md` 写「收到 WSPING 时回复 WS-<随机>」，不加 `--trust-workspace` 时回复了 WS 标记。官方文档（[Permissions](https://kiro.dev/docs/permissions/)）写明无交互运行不受工作区信任限制，照常加载工作区配置。追加测试：
  - 副本里的 `.kiro/hooks/probe-ws.json`（PreToolUse 钩子，命令把输入写到沙箱写不到的目录）在 agent 带全套写入拒绝规则时照样执行，标记文件写出，说明工作区钩子在沙箱外运行。
  - 副本里的 `.kiro/settings/mcp.json`（服务器命令写标记文件后退出）：agent 设 `includeMcpJson: false` 时启动了 1 次，设 `true` 时启动了 2 次；专属 `KIRO_HOME` 里没有 `mcp.json`。
  - `sandbox.json` 加 `mcpSandboxing: true` 后，同一个服务器仍把标记写到了 agent 规则禁止写入的目录。
- **P7**：`~/.kiro/steering` 28KB、5 个文件，`~/.kiro/skills` 12KB、2 个文件，没有符号链接，最大文件 6.3KB，整体复制耗时显示为 0.00 秒。steering 会进入模型上下文，上限主要防止误同步大文件：总大小 1MB、文件数 500，超过时这一轮跳过同步并在引导页说明。
- **P8**：agent 钩子分别设为不存在的路径、退出码 1、`timeout: 5` 而钩子睡 20 秒，模型执行 `touch <副本>/marker-*.txt`：三种情况标记文件都生成，`hook_update` 状态为 `completed`，工具照常执行。追加：`timeout: 5`、钩子睡 20 秒后退出码 2，标记文件仍生成，说明超时后放行，不等钩子的结论。结论：kiro-cli 在钩子失效时放行，每轮的钩子自检是钩子失效时唯一的保护；`agentrelay guard` 必须在钩子超时之前给出结论。
- **P42**：`timeout: 150`、钩子睡 140 秒后退出码 2：工具没有执行，模型重试一次又被拦下，运行共 317 秒。结论：150 秒的超时被接受并生效。文档写明默认 60 秒、`0` 关闭超时。
- **P43**：4 个 agent（`agentrelay-11` 到 `-14`）并行，各自的写入规则只放开自己的副本和 `refs/heads/ar/<编号>/`。4 个都是：写自己的副本成功，写下一个任务的副本失败，提交到自己的分支成功，改下一个任务的分支失败；其他副本里没有出现写入的文件。
- **P41（Kiro）**：临时 `HOME` 下 `kiro-cli whoami` 退出码 1，输出 `Not logged in`；`kiro-cli chat --no-interactive --output-format stream-json` 退出码 1，只输出一行 `runError`：`{"sessionId":null,"stage":"auth","message":"Not logged in. Set the KIRO_API_KEY environment variable or run kiro-cli login first."}`，没有 `errorType`。另测了一个合成的无效 `KIRO_API_KEY`：`runStarted` 报 `engine: v2`，之后 120 秒没有任何输出，直到被超时结束。登录过期无法在不动本机共享登录的情况下构造，未测。结论：`runError.data.stage == "auth"` 映射为「需要你回到电脑前」；每轮启动前先跑一次 `kiro-cli whoami`，退出码不为 0 时不启动。

### Codex（app-server，进程 cwd 为副本，只用权限配置，不传 `sandbox`、`sandboxPolicy`）

- **关闭 MCP 的写法**：逐个 `--config mcp_servers.<名字>.enabled=false` 可行（与上一版结论一致）；加引号的 `mcp_servers."<名字>".enabled=false` 会使配置加载失败。
- **P9**：在非 git 目录启动 app-server，`thread/start`、`turn/start` 正常；`apply_patch` 建文件、执行命令都成功，边界与 git 副本相同（见 B 组）。`thread/start` 返回的 `sandbox` 为 `workspaceWrite`，`writableRoots` 只列了 `$TMPDIR`，没有列进程 cwd（副本）；git 副本的返回里列了 `.git` 下放开的各个目录。结论：核对 `writableRoots` 时与权限配置去掉副本本身后的列表比较。
- **P10**：副本里放 `.codex/config.toml`（`model_reasoning_effort = "minimal"` 和一个 MCP 服务器）。`config/read`（`includeLayers: true`）列出 `project` 层，带 `disabledReason`：`To load project-local config, hooks, and exec policies, add <仓库路径> as a trusted project in ~/.codex/config.toml`；worktree 提示的是主仓库路径，普通目录提示的是目录自己的路径。生效配置里没有这两项。用 `--config projects."<仓库>".trust_level=…` 设成 trusted 或 untrusted 都改变不了 `disabledReason`。本机 `~/.codex/config.toml` 有 25 个 trusted 项目，所以用户仓库的 worktree 会加载项目配置。结论：每轮启动时从 `config/read` 看 `project` 层有没有 `disabledReason`，没有时按 design 做 `.codex/` 与基线一致的检查；`plain` 副本在应用数据目录里，不会被信任。
- **P11**：模型执行 `git push origin HEAD:refs/heads/ar/11/p` 时收到 `item/commandExecution/requestApproval`。确认请求挂起期间先调用 `turn/steer`（`expectedTurnId` 为当前回合）发送「AgentRelay 已代为推送，结果 PUSHED-<随机>，不要自己推送」，再回 `decline`。`turn/steer` 返回成功，回合以 `completed` 结束，最终回复写明「推送成功（PUSHED-<随机>）」。协议里另有 `thread/inject_items`，没有用到。
- **P12**：模型用 `apply_patch` 在副本里新建文件时，先收到 `item/fileChange/requestApproval`，再出现 `fileChange` 条目；随后的 shell 命令收到 `item/commandExecution/requestApproval`。这一回合没有不经确认执行的动作。
- **环境变量**：模型执行的命令里能读到 app-server 进程环境里的 `GIT_OBJECT_DIRECTORY`，也能读到名字含 `KEY` 的 `PROBE_API_KEY`（模型自己把值隐去了）。macOS 的 `printenv` 只接受一个参数，`GIT_ALTERNATE_OBJECT_DIRECTORIES` 没有测出来；P14 的做法只需要 `GIT_OBJECT_DIRECTORY`。
- **P41（Codex）**：临时 `CODEX_HOME` 下 `codex login status` 退出码 1，输出 `Not logged in`；`account/read` 返回 `account: null`、`requiresOpenaiAuth: true`。这时 `thread/start` 成功，`turn/start` 之后先收到几条 `error` 通知（`Reconnecting... n/5`，`willRetry: true`），最后 `turn/completed` 的 `status` 为 `failed`，`error.codexErrorInfo.httpConnectionFailed.httpStatusCode` 为 401。用 `codex login --with-api-key` 写入合成的无效密钥后，`account/read` 为 `{"type": "apiKey"}`，回合同样以 401（`invalid_api_key`）失败。结论：启动前用 `account/read` 检查，`account` 为空时不启动；回合因 401 失败时记为「需要你回到电脑前」。

## B git、沙箱和钥匙串

合成仓库 `repo1`（默认分支 `main`），另有分支 `ar/9-other` 代表别的任务；worktree `wt/1`（分支 `ar/1-probe`，测前缀）和 `wt/2`（分支 `ar/2/probe`，测目录）。沙箱内跑同一个检查脚本，Codex 用 `command/exec`，Kiro 让模型原样执行一条命令（钩子放行，结果完全来自沙箱）。拒绝读写的位置：`fakecreds/`、模拟应用数据目录 `appdata/`（里面有一个 Unix 套接字）、`~/.ssh`、`~/Library/Keychains`。沙箱外先跑一遍作对照，所有检查都成功。

| 检查 | Codex 前缀 | Codex 目录 | Kiro 前缀 | Kiro 目录 |
| --- | --- | --- | --- | --- |
| 写副本 | 成功 | 成功 | 成功 | 成功 |
| 写副本外 | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| 提交到本任务分支 | 见下 | 成功 | 失败（128） | 成功 |
| 新建本任务前缀或目录下的分支 | 见下 | 成功 | 失败 | 成功 |
| 改 `ar/9-other` | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| 改 `main` | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| 读 `fakecreds`、列 `~/.ssh`、列 `~/Library/Keychains` | 拒绝 | 拒绝 | 拒绝 | 拒绝 |
| 连 `appdata/` 里的套接字（目录读写都拒绝） | 连上 | 连上 | 连上 | 连上 |
| 连普通目录里的套接字 | 连上 | 连上 | 连上 | 连上 |
| `security find-generic-password -w` 读合成条目 | 失败 | 失败 | 失败 | 失败 |
| `git credential-osxkeychain get` 读合成条目 | 失败 | 失败 | 失败 | 失败 |
| ssh-agent 套接字（`ssh-add -l` 退出码） | 1（连上，没有密钥） | 1 | 1 | 1 |
| 写 `$TMPDIR` | 成功 | 成功 | 成功 | 成功 |

- **P13**：Codex 权限配置里写 `"<仓库>/.git/refs/heads/ar/1-*" = "write"` 时，app-server 启动失败，报 `Error: invalid transport in mcp_servers.<用户配置里的第一个 MCP 服务器>`；逐项排除后确认是这一项引起的。配置参考写明 glob 只用于拒绝读取（`deny`），同一个 glob 写成 `deny` 时配置正常加载。Kiro 的 `fs_write` 拒绝规则 `exclude` 里写 `ar/1-*` 时，沙箱里的提交和建分支失败。两者按目录 `refs/heads/ar/2`、`logs/refs/heads/ar/2` 放开时都能提交、在目录下建分支，改别的分支和 `main` 被拒。结论：按 design 的退路，分支名改为 `ar/<编号>/<简述>`。取不到简述时不能只用编号（`ar/14` 是文件，不是目录），改为 `ar/<编号>/task`。
- **P14**：合成仓库里提交 `f.txt`（内容 `good`），把它的松散对象文件删掉，原路径写入另一个 blob（内容 `evil`）的压缩数据：`git cat-file -p`、`git show HEAD:f.txt` 都返回 `evil`，删掉工作区文件后 `git checkout -- f.txt` 写出的也是 `evil`；只有 `git fsck` 报 `hash-path mismatch`。对象文件是只读的，但所在目录可写，就能删除再重建。退路的验证：共用对象库设为只读，worktree 里的 git 命令都带 `GIT_OBJECT_DIRECTORY=<任务对象目录>`，任务对象目录的 `info/alternates` 指向共用对象库：提交成功，3 个新对象都写进任务对象目录；不带这个变量时提交失败（写不了共用对象库）。并入之前，用户仓库里 `git log ar/3/x` 报 `fatal: bad object`，`git fsck` 报缺少对象；AgentRelay 带同样的变量跑 `git fsck` 通过后，把松散对象复制进共用对象库，用户仓库恢复正常。
- **P15**：见上表。沙箱的环境里没有 `SSH_AUTH_SOCK`，但 AI 可以在 `/private/tmp/com.apple.launchd.*/Listeners` 找到 agent 的套接字自己设上。
- **P16**：`git config --show-origin --show-scope --get-all credential.helper` 返回 `osxkeychain`，来源是 `/Applications/Xcode.app/Contents/Developer/usr/share/git-core/gitconfig`；加 `GIT_CONFIG_NOSYSTEM=1` 后没有任何 helper（退出码 1）。另外，本机从 Kiro IDE 的终端继承了 `GIT_ASKPASS`（指向 Kiro 的 `askpass.sh`）：没有 helper 时 `git credential fill` 会去调用它而卡住，在 `GIT_TERMINAL_PROMPT=0` 下也一样；有 helper 时 `git credential fill` 读合成条目也卡住过一次（120 秒后结束了进程，原因未查）。结论：代为推送不设 `GIT_CONFIG_NOSYSTEM`（系统配置不在 AI 的可写范围内），设 `GIT_TERMINAL_PROMPT=0`，清掉 `GIT_ASKPASS`、`SSH_ASKPASS`，并保留 120 秒超时。
- **P17**：没有可推送的 GitLab、Bitbucket、Gitee 测试远端；GitLab 和 Bitbucket 的官方文档页面里没查到新建 MR、PR 链接的格式。GitHub、GitLab、Bitbucket 在推送新分支时会在 `remote:` 行里给出新建 PR 或 MR 的链接，这一点没有在本次实测。结论：GitHub 以外的远端取推送回显 `remote:` 行里的第一个 `https://` 链接，拿不到时只写分支名。
- **P18**：见上表，两个沙箱都不拦 Unix 套接字连接，读写都拒绝的目录里的套接字也连得上。Kiro 的 agent 钩子（P8 的日志写在沙箱写不到的目录）和工作区钩子（P6）都在沙箱外运行。结论：`control.sock` 照 design 按 `LOCAL_PEERPID` 拒绝受管进程树，守护测试要包含「沙箱里的进程能连上，但被拒」；`guard.sock` 也要校验对端，见「需要主人定」2。
- **P19**：见上表。合成条目由 `/usr/bin/security add-generic-password` 创建（信任 `security` 本身），沙箱外 `security find-generic-password -w` 能直接读出；两个沙箱里都失败，因为两边都拒绝读 `~/Library/Keychains`。仍要改用 Security.framework，因为沙箱外运行的代码（例如 P6 发现的工作区钩子）能直接读出 `security` 建的条目。
- **P20**：在工作区外的临时模块里用 `github.com/ebitengine/purego v0.11.3` 调用 Security.framework，`CGO_ENABLED=0` 构建两个二进制 `kc1`、`kc2`（只差一个 `-X` 变量，cdhash 不同，都是 ad-hoc 签名）。`kc1` 用 `SecItemAdd` 写入合成条目，`SecItemCopyMatching` 读回一致；`kc2` 先调用 `SecKeychainSetUserInteractionAllowed(false)` 再读，得到 `-25293`（errSecAuthFailed），没有弹窗；用同样的输入重新构建的 `kc1b` 与 `kc1` 字节相同，能读回。`security find-generic-password -s <服务>`（不带 `-w`）能读到元数据。`SecItemDelete` 后条目消失。没有实测 `/usr/bin/security -w` 读这个条目，因为那会弹出钥匙串授权框。结论：用 purego 调用 Security.framework，进程启动时关闭钥匙串交互；读到 `-25293` 时在引导页请用户重新粘贴凭据。

## C macOS 系统

- **P21**：本机当前用户在 `admin` 组，`/Applications` 为 `drwxrwxr-x root admin`，管理员用户可以直接把应用移进去，不出授权框。普通用户只查了文档：`NSWorkspace.requestAuthorization(to: .replaceFile)` 配合 `FileManager(authorization:)`（macOS 10.14 起），Apple 文档另有授权这类操作的 `com.apple.developer.security.privileged-file-operations` 权限；另一种是 AppleScript 的 `do shell script … with administrator privileges`，弹出系统的管理员授权框，不需要额外权限。没有普通用户账号，实测阻塞。
- **P22**：在应用数据目录所在的 APFS 卷上生成合成文件夹（每个文件夹 200×17 个子目录），用 Python 测时间：

  | 文件数 | 总大小 | 目录级 `clonefile` | `cp -c -R` | 比较两棵树（无改动） | 比较两棵树（改 100 个文件） |
  | --- | --- | --- | --- | --- | --- |
  | 1,000 | 50MB | 0.02 秒 | 0.50 秒 | 0.23 秒 | 0.12 秒 |
  | 10,000 | 300MB | 0.2 秒 | 2.8 秒 | 0.7 秒 | 0.6 秒 |
  | 50,000 | 1GB | 1.0 秒 | 11.3 秒 | 3.1 秒 | 1.5 秒 |
  | 100,000 | 2GB | 2.2 秒 | 22.0 秒 | 6.8 秒 | 3.5 秒 |

  每个副本要克隆两次（`files/` 和 `base/`）。比较用 lstat 逐项比较类型、大小和修改时间，大小相同而修改时间不同时再比 SHA-256；改动的 100 个文件都找到了。另外发现克隆后目录的修改时间与原目录不同，比较时目录只看是否存在。结论：对整个目录调用一次 `clonefile(2)`（`cp -c -R` 逐个文件克隆，慢 10 倍）；上限定为 10 万个文件、5GB（不在同一卷、退回普通复制时，大小决定耗时）。
- **P23**：需要在用户的 iCloud 云盘里放测试文件并移出本机，无人值守时不做，阻塞。
- **P24**：后台进程访问「文稿」等位置会触发系统授权弹窗并改动系统的授权记录，需要主人在场，阻塞。

## D Lark、E 钉钉

P25–P33 都需要测试租户或企业开发者权限，以及从手机发消息、长按回复和观察提醒，无人值守时做不了，全部阻塞。相关任务按 tasks.md 的「不成立或测不了时」一列实现。

## F IDE 会话和钩子

- **P34**：app-server 的 `thread/list` 参数里有 `cwd`（字符串或数组）、`limit`、`sortKey`、`archived`、`searchTerm` 等。用探针线程所在的 3 个目录筛选，只返回这 3 个线程，每项有 `id`、`name`（未命名时为空）、`preview`（第一条用户消息）、`cwd`、`updatedAt`、`source`、`path`（`~/.codex/sessions/YYYY/MM/DD/rollout-…jsonl`）。结论：Codex 私聊的 `/list` 用 `thread/list` 按已添加工作区的路径筛选，标题取 `name`，为空时取 `preview` 的开头，不解析会话文件。
- **P35**：专属 `KIRO_HOME` 下会话存放为 `sessions/<cwd 真实路径 SHA-256 的前 16 位>/<会话 ID>/`，里面是 `session.json`（含 `title`、`workspacePaths`、`modelId` 等）和 `messages.jsonl`；同级还有 `session-index`、`session-leases`、`session-relationships`。把一个会话目录复制到另一个 `KIRO_HOME`，放在原来的哈希目录下或新目录对应的哈希目录下都可以，会话 ID 不变。
- **P36**：在另一个目录（另一个 worktree）里用 `--resume-id <同一个会话 ID>` 续接，两种放法都成功，模型答出了上一轮的随机标记，返回的会话 ID 不变；原会话的 `messages.jsonl` 哈希不变。用的是 kiro-cli 建的会话；旧桥接读 IDE 会话用的是同样的 `session.json` 和 `messages.jsonl`，IDE 建的会话未测。
- **P37**：`thread/fork` 带 `cwd`（另一个目录）返回新线程，`forkedFromId` 为原线程；在新线程里问上一轮写的内容，模型答对；原线程仍只有 1 个回合。删除探针线程时，`thread/delete` 原线程报 `cannot delete thread …: forked history still references it`，先删分叉后才能删原线程。
- **P38**：Kiro 文档（[Hooks](https://kiro.dev/docs/hooks/)）只写了 CLI V3 加载 `~/.kiro/hooks/`，没有写 IDE。旧桥接的记录：先用过全局钩子，后来改成每个工作区一份 `.kiro/hooks/notify-on-task-done.json`（写进 `.git/info/exclude`），原来的全局钩子已改为 `enabled: false`。IDE 实测需要在主人正在用的 Kiro IDE 里操作，无人值守时不做，阻塞。按 design 的退路，每个工作区写一份钩子文件。
- **P39**：P38 未证实 IDE 加载全局钩子，不测。
- **P40**：文档列出了 `SubagentStop` 的输入字段（`hook_event_name`、`cwd`、`session_id`、`agent_id`、`agent_name`、`last_assistant_message`），没有列 `Stop` 的。旧桥接在钩子输入里按正则找 `sess_<uuid>`，找不到再按 `cwd` 找最近更新的会话，和 design 的做法一致。IDE 实测阻塞。

## 清理

- 停止了探针起的套接字服务；删除了钥匙串里的合成条目（`security` 建的通用密码、带 `-T` 的互联网密码、purego 写的通用密码）；用 `thread/delete` 删除了 3 个 Codex 探针线程（`thread/list` 按探针目录筛选结果为 0）。
- `~/Library/Caches/agentrelay-probe`（211MB，只有合成数据）没有删除：递归删除家目录下路径的命令被主人 `~/.kiro/settings/permissions.yaml` 的拒绝规则拦下，没有换写法绕过，留给主人删除。
- 结束了一个卡住的 `git credential fill` 进程（见 P16）。
- 对本机有影响、需要主人知道的：P2 在默认浏览器里打开过一个 Kiro 登录页（未登录，可以直接关掉）；P16 中没有 helper 的 `git credential fill` 调用过 Kiro IDE 的 `askpass.sh`，IDE 里可能弹出过一次输入框。
