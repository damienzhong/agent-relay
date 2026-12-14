# Claude Code 执行器探路记录

日期：2026-12-14。真实联调，用本机已登录的 Claude Code，在隔离的临时目录里跑合成仓库（一个 `notes.txt`，内容是随机 marker），不勾选任何任务。

## 环境

- Claude Code 2.1.346，原生安装：`~/.local/bin/claude` → `~/.local/share/claude/versions/2.1.346`（真实路径带版本号，升级后换一个文件）。
- 登录用本机 `~/.claude` 的 claude.ai 登录。
- 探针是一个 Node 脚本，按官方 SDK 的做法起进程、收发 stream-json，所有 stdout 行原样记下来。用完删除；仓库里不留。
- 为省钱用 `--model haiku`，行为和默认模型无关。

## 启动方式

```
claude -p --input-format stream-json --output-format stream-json --verbose \
  --permission-prompt-tool stdio --permission-mode default \
  --restricted --tools Bash,Read,Edit,Write \
  --settings '<JSON，见下>' [--resume <session_id>]
```

stdin 每行一个 JSON：
1. `{"type":"control_request","request_id":"init-1","request":{"subtype":"initialize"}}`，回 `control_response`（带可用命令列表）。
2. `{"type":"user","message":{"role":"user","content":"<prompt>"},"parent_tool_use_id":null,"session_id":""}`。prompt 不进 argv。

stdout 依次有 `system/init`（`session_id`、`model`、`tools`、`claude_code_version`、`sandbox_enabled`）、`assistant`（text / tool_use / thinking）、`user`（tool_result）、`rate_limit_event`、最后一条 `result`（`subtype` 为 `success` 或 `error_during_execution`，带 `session_id`、`num_turns`、`result` 文本）。收到 `result` 后关 stdin，进程退出码 0。

## 结果

| # | 试什么 | 结果 |
| --- | --- | --- |
| 1 | 读工作区里的文件，回 marker | 4.9 秒，回复和 marker 一致。工作区内的 Read 默认不问 |
| 2 | 只加 `--permission-prompts host`，不加 `--permission-prompt-tool stdio` | **没有发出任何 `can_use_tool`**：写文件、`git push`、读工作区外都被它自己拒掉（`system/permission_denied`），模型跳过继续 |
| 3 | 加 `--permission-prompt-tool stdio` | 写文件、`git push`、读工作区外各发一条 `control_request`/`can_use_tool`。回 `{"behavior":"allow","updatedInput":<input>}` 就执行；回 `{"behavior":"deny","message":"…"}`，message 原样成为 tool_result，模型读到后跳过 |
| 4 | `--settings` 里 `permissions.ask` 列上 `Bash,Read,Edit,Write` | 工作区内的 Read、`git status` 这类只读命令也都发 `can_use_tool`，没有漏掉的 |
| 5 | 审批拖 150 秒再回 allow（两次） | 一直等，不超时，之后照常执行 |
| 6 | `--restricted` 下 Read 工作区外 | Read 被拒（「outside … --restricted」）。**但模型马上改用 Bash `cat` 读到了**：`--restricted` 只管文件工具 |
| 7 | 再加 `sandbox.enabled: true`、`allowUnsandboxedCommands: false` | Bash `cat` 读 `filesystem.denyRead` 里的文件：`Operation not permitted`。写 `~/Library/Caches/…`：`operation not permitted`。写工作区：成功。写 `/private/tmp/…`：**成功**（沙箱默认放行临时目录） |
| 8 | `--resume <session_id>` 不用工具问上一轮的 marker | 答对，`init` 里的 `session_id` 和原来相同 |
| 9 | 6 秒后发 `{"subtype":"interrupt"}` | 回 `control_response`，`result` 为 `error_during_execution`，退出码 1；它起的后台 Bash 一并结束，没有残留进程 |
| 10 | `claude auth status` | 默认输出 JSON：`loggedIn`、`authMethod`、`email`、`orgName`、`subscriptionType`、`loginExpiresAt`、`configDirectory` |

`can_use_tool` 的字段：`tool_name`、`display_name`、`input`（Bash 是 `command`/`description`，Write 是 `file_path`/`content`）、`description`、`tool_use_id`、`permission_suggestions`（我们不用，回复时不带 `updatedPermissions`，不让它写本地设置）、有时有 `decision_reason_type`。

沙箱打开时 stderr 有一条提示：默认读不到 SSH、AWS 等凭据位置。

## 对实现的影响

- **必须带 `--permission-prompt-tool stdio`**。这个参数 `--help` 里没有，是官方 SDK 用的内部协议，所以要和 Codex 一样维护一份验证过的版本（`VerifiedVersions`），版本对不上就不接活，由第 ① 屏提示「版本没经过验证」。
- **版本会自己变**：原生安装会自动升级，换掉 `versions/<版本>` 这个真实文件。启动前按真实路径重新取版本；不在验证列表里就停下，不能只在引导时查一次。
- **审批走 Codex 的路子**：`can_use_tool` 在进程内交给 `Callbacks.Judge`，一直等到主人在手机上点完，不用 Kiro 那种「先拒、下一轮再来」。`Judgement.Message` 用 deny 的 `message` 送给模型。
- **每一步都要过 policy**：`permissions.ask` 列上所有给它的工具；`--tools` 只给 `Bash,Read,Edit,Write`，别的工具（子 agent、网页、定时、MCP）一律不给。
- **严格模式 = `--restricted` + 沙箱**：两者缺一不可（第 6、7 条）。沙箱要关掉 `allowUnsandboxedCommands`，并把临时目录也收紧到 `Request.Env.TmpDir` 这一个；凭据位置照 `executor` 已有的拦截名单写进 `denyRead`。「和 IDE 一样」模式只去掉沙箱，`ask` 规则和 policy 仍在。
- **后台 Bash**：模型会用 `run_in_background`（第 9 条）。中断时它会一并结束，但正常结束一轮时要确认没有留下的后台进程，按进程组回收。
- **登录检测**：`claude auth status` 读 `loggedIn` 和 `email`，和 Kiro、Codex 的登录检测放在一起；登录用 `claude auth login`。
- **会话**：`Request.SessionID` 存 `init` 里的 `session_id`，下一轮 `--resume`。

## 未测

- launchd 下（没有登录 shell 的环境变量）能否读到钥匙串里的 claude.ai 登录。
- `Edit` 的 `input` 结构和改动清单（`FileChange`）怎么取；`NotebookEdit` 不给。
- 默认模型、`--effort`、额度用完时的 `result` 和 `rate_limit_event` 长什么样。
- 子 agent 和 MCP：本次一律不给，没测边界。
