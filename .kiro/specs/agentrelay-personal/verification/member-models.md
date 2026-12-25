# 成员单独设模型和思考强度

2026-12-25。团队成员以前只有 Kiro 能设强度，Codex 连模型都不能设。现在 Claude Code 和 Codex 的成员都能单独设，两样互相独立；Kiro 和以前一样（先指定模型，再选强度）。

## 列表从哪来

不写死，每次向命令行程序自己要，10 分钟内不重复要：

- Claude Code：`claude -p` 的 `initialize` 应答里的 `models`（带每个模型的 `supportedEffortLevels`）。只发 `initialize`，不发消息，不产生会话、不用额度。和正式运行一样不读用户的 `~/.claude/settings.json`，所以「默认」一项就是成员不设模型时真正用的。
- Codex：`codex app-server` 的 `model/list`，默认模型以 `config/read` 里用户自己配的为准。

## 实测（真的命令行程序，配本机假模型，不用账号、不花额度）

看的是假模型收到的请求里写的模型和强度。Codex 0.177.4、0.180.0，Claude Code 2.1.354、2.1.358，结果一致：

| 成员的设置（同一个会话里依次改） | Codex 实际用的 | Claude Code 实际用的 |
| --- | --- | --- |
| 都不设 | 配置里的模型和强度 | 默认模型和强度 |
| 设了模型和强度 | 设的 | 设的 |
| 改回都不设 | 配置里的 | 默认的 |

**续接会话时，两个工具都会沿用会话上一次的模型。** 只是「不传参数」的话，改回默认不起作用。所以成员没有设时明确说出来：Codex 在 `turn/start` 里写上配置的（没配就用 `model/list` 标的默认）模型和强度，Claude Code 加 `--model default`。只对团队成员这样做（`Request.OwnModel`），手机对话接着用会话自己的模型。

其他结果：

- 账号没有的模型：Codex 报 `modelNotFound`，Claude Code 报 `There's an issue with the selected model`，都记成 `invalid_model`，告诉用户去成员的「模型与强度」里换。
- Claude Code 遇到不能调强度的模型（Haiku 4.5）直接忽略 `--effort`；页面上这种模型不给选强度。

## 没有验证的

- 没有用真模型跑过一次带设置的派活。
- Kiro 没有环境，这次没有改它的运行。有一点存疑：kiro-cli 会把模型写进会话的 `session.json`，专属会话设过模型再改回默认时，可能也会沿用旧的。有 Kiro 的人可以这样看：给成员指定一个模型派一次活，改回默认再派一次，看结果里写的模型。

## 新版本怎么验

```
AGENTRELAY_CLAUDE_GATE=<claude 路径> go test -run TestRealModel -v ./internal/executor/claude
AGENTRELAY_CODEX_BIN=<codex 路径> go test -tags codexreal -run TestRealModel -v ./internal/executor/codexapp
```
