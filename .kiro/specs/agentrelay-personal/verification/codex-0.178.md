# ChatGPT.app 自带的 codex-cli 0.178.0-alpha.5

2026-12-16。本人用的是 ChatGPT 桌面应用里的 Codex，没有单独装 `codex`：引导页找不到（只找 Homebrew、`~/.local/bin`、PATH），找到了也因为版本不在 `codexapp.VerifiedVersions` 里被拦。本人选「改 AgentRelay」：认出 ChatGPT 自带的 codex，验证它的版本后放进白名单。

## 位置

- 可执行文件：`/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex`（`codex-package.json`：`version 0.178.0-alpha.5`，`target aarch64-apple-darwin`）。同目录 `bin/codex` 是一个 sh 包装，只是 `exec` 上面这个文件，所以直接用它，少一层 shell。
- 加进 `setup.DefaultLocations` 的 Codex 一组，排在单独安装的几处后面；`~/Applications` 下的也算。
- 一键安装和「去装」仍然给单独发布的 0.174.0（`codexapp.InstallVersion`）：ChatGPT 自带的版本没有单独的发布包。

## 协议对比（不调模型）

`codex app-server generate-json-schema` 分别用 0.174.0（官方 release 包，下载到临时目录）和 0.178.0-alpha.5 生成，按定义逐个比较：

- 方法：`ClientRequest` 110 个、`ServerRequest` 10 个，两版一样；`ServerNotification` 多一个 `thread/sample/textDelta`，没有删的。
- 720 → 749 个定义，没有删的；没有任何定义多出必填字段、删掉字段或删掉枚举值。改了的只有新增可选字段和枚举值（例如 `Turn.clientTurnId`、`ThreadResumeResponse.itemsRevision`、`CodexErrorInfo` 的 `gatewaySpendLimitExceeded`），以及说明文字。
- `thread/turns/list` 的 `data` 元素从 `Turn` 换成 `ThreadTurnsListTurn`：必填字段相同（`id`、`items`、`status`），只多了 `clientTurnId`。

## 实测

- `TestRealConfigRecordings`（合成 CODEX_HOME，没有登录，不调模型）：四个用例全过，app-server 进程数、MCP 重启和旧名字重试都和 0.174.0 一样。重新录下的交换和现有录音比，只差占位符（`{{GITDIR}}` 对手工改过的 `{{WORKSPACE}}/.git`）和 `configWarning` 与 `initialized` 的先后，协议内容相同；录音没有替换。
- `TestRealRun`（共用 `~/.codex` 的 ChatGPT 登录，effort low，合成仓库在临时目录，做完删掉会话）：git 和普通文件夹两种都 `succeeded`。判定与 task-8-v4 的表一样：`apply_patch`、`go test` 直接做；`git branch -D` 问本人，同意后在沙箱里失败（`Operation not permitted`，和 0.174.0 相同）；`git push` 本轮放行后由 AgentRelay 代推，回复里带回推送标记；普通文件夹的 `git tag -d` 走本轮放行。没有未经判定的动作，`go test` 结果读到，会话删掉后没有残留。
- 会话列表（`idesessions.AppServer`）：在本人真实的 `~/.codex` 上只读地 `List` 和 `Turns`，能列出会话、读出最近两轮。

## 风险

ChatGPT 会自动更新，自带的 codex 版本跟着变；变成没验证过的版本时，线路照旧按「执行器版本未经验证」暂停，要再验证一次并加进白名单。
