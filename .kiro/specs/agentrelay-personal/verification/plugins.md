# 技能页添加 skill 和插件、Claude Code 派子任务：验证记录

日期：2026-12-25。分支 `feature/plugins`。全部用合成数据和临时目录，模型是本机脚本，不用账号、不花额度。

## 真实 CLI

| 检查 | Claude Code 2.1.354、2.1.358 | Codex 0.177.4、0.180.0 | Kiro |
| --- | --- | --- | --- |
| 插件的 skill 能被找到并打开 | 是（`插件:名字`） | 是，两个插件有同名 skill 也分得开 | 没有真跑，只有单测 |
| skill 用 `../../docs` 引用的文件读得到 | 是 | 是 | 没有真跑 |
| 点名才用的 skill | 消息开头写 `/名字` 会展开；提示词里另列了位置 | 提示词里说明 | 提示词里列出位置 |
| 子任务 | 要求后台也改成前台，做完才回主任务；里面每个命令都来问，拒绝的没有执行 | 它自己的，没改 | — |
| 插件的 hooks | 没有运行 | 不加载 | 不加载 |
| 关着的 skill | 模型看不到 | 看不到 | — |

- 重跑：`AGENTRELAY_CLAUDE_GATE=<claude> go test -run 'TestReal' ./internal/executor/claude`；`AGENTRELAY_CODEX_BIN=<codex> go test -tags codexreal -run 'TestRealPlugin|TestRealGate' ./internal/executor/codexapp`。
- Codex 0.177.4 给模型的 skill 清单只有名字和路径，没有说明；不经 AgentRelay 直接运行也这样。
- pstack 0.15.51 的子助手写着 `model: claude-opus-5-5-xhigh-fast`，不是 Claude Code 认的模型名，会原样发给 API。加载时去掉认不出的模型，用这一轮的模型。

## 下载

- 从 GitHub 添加 `cursor/plugins` 里的 pstack（60 个 skill、2 个子助手），查看加添加 6.7 秒；随后在真实 Claude Code 里展开 `/architect`、派出 `pstack:poteto-agent`，子任务的文件写到了工作区。
- 不存在的仓库：提示「没找到这个仓库，或者它是私有的……」。
- 同一个仓库的几份市场清单合起来列：Cursor 的仓库给 Claude Code 的清单有 2 个，给 Cursor 的有 467 个，其中 440 个只带 MCP 之类，排在最后并说明用不上。

## 页面

合成主目录，无头 Chrome，深色、浅色、900 宽：查看、添加（包括在另一个仓库里的）、点开、开关、更新、移除（先说明后果）、地址写错、仓库不存在，都有就近的反馈，没有横向滚动。

## 没做的

- 插件的 hooks 和 MCP 不加载。
- Kiro 没有真跑过插件。
