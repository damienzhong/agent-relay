# Codex 版本：0.174.0 及更新的都认

2026-12-25。以前只认 0.174.0 和 0.178.0-alpha.5 两个版本。Codex 和 ChatGPT 都会自己更新，一更新线路就断（用户这台 Mac 上是 0.177.4 和 ChatGPT 自带的 0.180.0-alpha.5，都连不上）。用户要求动态识别，改成和 Kiro 一样：`codexapp.MinVersion`（0.174.0）及更新的都认，预发布版也算；更旧的、读不懂的不认。

## 为什么可以放开

每次运行本来就在开工前核对 app-server 实际生效的东西，对不上就停：`config/read` 里的配置（关掉的功能、MCP、权限），`thread/start` 返回的沙箱类型、可写范围、联网、审批方式、工作目录。不认识的服务端请求一律拒绝。

## 协议对比（不调模型）

`generate-json-schema` 比 0.174.0：0.177.4 和 0.180.0-alpha.5 都没有删方法、删定义、删字段、删枚举值，也没有新增必填字段。`ServerRequest`（要回答的请求，审批在里面）三版都是同样的 10 个。`features list` 里新增或变成默认打开的，从名字看没有绕开审批的执行方式。

## 实测

| | 0.174.0 | 0.177.4 | 0.180.0-alpha.5 |
| --- | --- | --- | --- |
| `TestRealConfigRecordings`（不登录、不调模型） | 以前通过 | 通过 | 通过 |
| `TestRealGate`（真的 codex，本机假模型） | 通过 | 通过 | 通过 |
| `TestRealRun`（真模型） | 以前通过 | 没跑成 | 没跑成 |

- `TestRealGate` 是这次加的：让真的 app-server 照着本机假模型改文件、跑命令，不用账号、不花额度，约 2 秒。每个动作都先来判断，拒绝的没有执行，同意了的写到范围外和改 `.git` 仍被沙箱拦下。三个版本结果一样。
- `TestRealRun`：账号、建会话、沙箱核对都通过，到开始这一轮时 ChatGPT 账号额度用完（`usage_limit`），所以真模型下的整轮任务没有验证。

## 更新以后

Codex 自己的安装器把版本放在 `~/.codex/packages/standalone/releases/<版本>/`，`current` 指向在用的。存下的路径随更新没了时，改用 `current` 里的（`codexapp.Current`）。

`codex exec` 的只读入口（`internal/executor/codex`）没有上面的开工前核对，仍只认原来两个版本。

## 新版本怎么验

```
AGENTRELAY_CODEX_BIN=<codex 路径> go test -tags codexreal -run 'TestRealConfigRecordings|TestRealGate' -v ./internal/executor/codexapp
```
