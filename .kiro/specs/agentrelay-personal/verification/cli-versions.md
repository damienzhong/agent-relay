# AI 助手的版本：最低版本及更新的都认

2026-12-25，用户要求「全部东西都动态识别」。代码里不再有版本白名单，三个助手各有一个最低版本（`MinVersion`），由 `executor.AtLeast` 统一比较：更新的都认，预发布版也算；更旧的、读不懂的不认。

| | 最低版本 | 以前 | 每次运行靠什么兜底 |
| --- | --- | --- | --- |
| Claude Code | 2.1.346 | 只认 2.1.x | 开工前核对工具清单、沙箱、权限模式、MCP；**新加**：有动作没来问就做成了，马上停 |
| Codex（app-server） | 0.174.0 | 上一次已放开 | 见 [codex-versions.md](codex-versions.md) |
| Codex（`codex exec` 只读入口） | 0.174.0 | 只认两个版本 | **新加**：每次运行前用 `codex sandbox` 套上同一套权限试一次，读范围外、写文件、联网有一样没拦住就不运行 |
| Kiro | 3.8.2 | 已放开，但不认预发布版 | 钩子、沙箱、引擎自检（没有改） |

对不上时停下来告诉用户，不会照旧跑。

## 路径

助手更新后会删掉旧版本的文件夹，存下的路径跟着失效。Claude Code 和 Codex 自己的安装器以前已经处理；这次加上 Homebrew 装的（`<前缀>/Caskroom|Cellar/…` 没了就用 `<前缀>/bin/` 里的链接）。

## 实测

都不用账号、不花额度：真的命令行程序配本机假模型。

- Claude Code 2.1.354、2.1.355、2.1.356、2.1.357、2.1.358，沙箱和完全权限各一轮：读、改、写、命令共 9 个动作全部先来判断，包括它平时会自己放行的 `ls` 和读自己存的长输出；拒绝的没有执行；沙箱里写到范围外被拦下。
- `codex exec` 0.177.4、0.180.0-alpha.5：读得到快照；读范围外、写文件、联网都被拦下。
- Claude Code 2.2 还没有发布（当天 npm 上最新是 2.1.358），所以没有在更大的版本上实测过，靠上面的兜底。
- Kiro 没有真实运行过，本机没装。

## 新版本怎么验

```
AGENTRELAY_CLAUDE_GATE=<claude 路径> go test -run TestRealGate -v ./internal/executor/claude
AGENTRELAY_CODEX_BIN=<codex 路径> go test -tags codexreal -run TestRealGate -v ./internal/executor/codex ./internal/executor/codexapp
```

## 仍然固定的

一键安装（`DefaultInstall`）按 SHA-256 核对下载的文件，只能指定版本；现在没有填哈希，页面上不提供。
