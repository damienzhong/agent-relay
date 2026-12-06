# 钉钉单聊 → Codex 本地联调记录

日期：2026-12-05。这是一次真实联调，为任务 4 和任务 6 提前探路，不勾选任何任务。

## 环境

- 钉钉 macOS 客户端 9.0.10，手机端由主人操作。
- 企业内部应用机器人，消息接收方式为 Stream 模式，由主人创建并发布。
- 钉钉官方 Go SDK `github.com/open-dingtalk/dingtalk-stream-sdk-go v0.9.1`。
- `codex-cli 0.174.0`，使用本机 `~/.codex` 中的 ChatGPT 登录（主人临时授权，见 task-1.md）。

探针放在工作区外（`~/Library/Caches/agentrelay-dt`），用完已删除。Client ID 和 Secret 由主人用 `security add-generic-password ... -w` 交互写入钥匙串，探针只从钥匙串读取，不经过命令行参数或文件。联调结束后两项钥匙串条目已删除。日志中的平台 ID 只记录 SHA-256 前 8 位。

## 链路

1. 用 `client.NewStreamClient` 和 `RegisterChatBotCallbackRouter` 建立出站 Stream 连接。
2. 回调里按 `MsgId` 去重（内存中），只接受 `conversationType == "1"` 的单聊。
3. 用 `sessionWebhook` 回复一句“已接单”，然后以只读配置运行 `codex exec`，消息原文经 stdin 传入。用到的配置：task-1.md 第 3 节的 `profile`，`--ignore-user-config --ignore-rules --ephemeral`，以及关闭 hooks、plugins、apps 等功能。
4. 取 JSONL 中最后一条 `agent_message`，用同一个 `sessionWebhook` 发回原单聊。

这一轮没有使用互动卡片、`CardBizId`、本人绑定或挑战。

## 结果

| 时间 | 消息 | Codex 耗时 | 回复 |
| --- | --- | --- | --- |
| 14:29:17 | 单聊 | 20 秒 | 已发出（这一版探针没有记录回复内容） |
| 14:30:30 | 单聊，4 个字 | 26 秒 | 「收到，消息收发正常。」 |
| 14:33:55 | 单聊，「3」 | 25 秒 | 「你发了「3」。它对应哪个选项或任务？」 |
| 14:36:52 | 「读取 notes.txt，只回复其中的 marker 值」 | 25 秒 | `DT-4bc3bc409a0a`，与本机受控文件中的随机标记一致 |

- 4 条事件的 `senderCorpId`、`senderId`、`senderStaffId`、`chatbotUserId` 哈希都相同，`conversationType` 都是 `1`。
- 所有回复都没有报错，测试目录前后只有 `notes.txt`，没有写入。
- 用假凭据连接网关时，返回 `{"code":"authFailed","message":"鉴权失败"}`。可以据此做“凭据错误”诊断。

## 对后续任务的影响

- **任务 4**：启动 Codex 必须用 `filepath.EvalSymlinks` 解析后的真实路径（`/opt/homebrew/Caskroom/codex/<版本>/bin/codex`）。如果用 `/opt/homebrew/bin/codex` 这个符号链接启动，Codex 会在加载 `AGENTS.md` 时被自己的沙箱拦住（`sandbox-exec: execvp() ... Operation not permitted`），直接失败。权限配置中放行的安装目录也要用真实路径。
- **任务 4**：取消时按 task-1.md 的结论处理：对进程组发 SIGINT，用 `WaitDelay` 兜底。探针用的是 `exec.CommandContext` 加 `Setpgid`，`Cancel` 发 SIGINT。这次没有触发取消。
- **任务 6**：SDK 回调能拿到组织、发送人、员工 ID、机器人 ID、单聊类型和 `MsgId`，可以作为绑定校验和去重的字段来源。`sessionWebhook` 有过期时间（`sessionWebhookExpiredTime`），只适合临时回复，正式的任务状态仍按设计走互动卡片和 `CardBizId`。
- 未测：断线重连（这次连接一直稳定，每个进程只出现一次 `connect success`）、群聊拒绝、其他发送人、重复投递的真实触发、长任务和取消。

## 可运行的最小链路（feat/dingtalk-codex-mvp）

主人要求尽快能用钉钉连 Codex，因此在任务 2 之前先做了一条最小链路。它不按任务顺序推进，不勾选任何任务。

- `agentrelay dingtalk-setup`：Client Secret 通过隐藏输入录入，经 `security -i` 的 stdin 写入钥匙串（服务名 `agentrelay.dingtalk`）。工作区目录解析真实路径后需要确认。
- Codex 默认共用本机 `~/.codex` 的登录（主人要求）。实测沙箱内的命令读不到 `~/.codex/auth.json`、`config.toml`、`sessions`，也无法列出 `~/.codex` 目录。`agentrelay codex-login --private` 可以改用专属的 `CODEX_HOME`（`~/Library/Application Support/AgentRelay/codex-home`）。
- `agentrelay run --accept-codex-subagent-risk`：前台运行。不加这个参数时拒绝启动，因为子 agent 的沙箱边界尚未证明（R6.1）。未绑定时，终端会显示一次性绑定码，10 分钟内有效。只接受绑定本人的单聊，按 `msgId` 去重。同一时间只运行一个任务，队列上限 5，发「停止」可以中止当前任务。每个任务都会生成快照，剔除隐藏目录、`AGENTS.md`、凭据类文件、符号链接、多硬链接文件和二进制文件，用完删除。回复经过凭据筛查，长度截断到 3000 字。

实测（真实 Codex 0.174.0，`CODEX_HOME=~/.codex`，测试文件已删除）：
- 读快照内唯一标记成功。
- 越界读取和写入的组合命令被拒绝，越界标记没有泄露，快照和 `/private/tmp` 都没有写入。
- 运行 25 秒后取消，返回 `cancelled`，没有残留进程。

单元测试覆盖：快照过滤与上限、钥匙串读写、执行器 JSONL 解析与版本门禁、对独立进程组的子进程的回收（关闭回收后测试会失败）、绑定码（错码、群聊、过期、重放）、本人校验、去重、停止。

尚未完成：互动卡片和 `CardBizId`、SQLite 持久化（重启后去重记录和队列会丢失）、launchd 后台、钉钉断线重连实测、子 agent 的边界。
