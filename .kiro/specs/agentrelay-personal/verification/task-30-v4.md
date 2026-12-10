# 任务 30：工作区里的 Kiro 钩子和 MCP 配置由本人逐个放行

分支 `feat/workspace-config-approval`，基于 main 的 `0ebb9a1`。只做了自动化验证，真机一步留给本人，tasks.md 任务 30 没有勾选。

## 自动化验证（2026-12-10）

- `go test ./...` 全部通过（`TEST_EXIT=0`），`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过（`BUILD_EXIT=0`）。
- 新增的守护测试：
  - `internal/kiroconfig`：`TestScanListsHooksAndSettings`、`TestScanProblems`、`TestUntrusted`、`TestRefs`、`TestCommandsIgnoresNonJSON`。
  - `internal/executor/kiro`：`TestTrustedConfigFiles`（都放行时启动；少放一个、放行后改过、多一个文件、符号链接都不启动）。原有的 `TestCopyChecksRefuse` 各项照旧不启动（没有放行记录）。
  - `internal/setup`：`TestKiroConfigTrust`（只列 Kiro 工作区；用页面没显示过的内容放行被拒；放行、改过、取消放行的状态；工作区外的路径被拒）。
  - `internal/scheduler`：`TestRunCarriesTrustedKiroConfig`。
  - `internal/store`：表清单加 `kiro_config_trust`，`user_version` 为 5。

## 本人在真机上要做的

1. 用 `scripts/build-app.sh --install` 装这个分支。
2. 在一个 Kiro 工作区的第一个文件夹里放一个钩子，例如 `.kiro/hooks/fmt.json`（命令写 `/usr/bin/true`）。
3. 手机上派一件事：卡片是「没做完」，原因写「还没放行的 Kiro 钩子或 MCP 配置」。`agentrelay doctor` 里这个工作区是 ✗。
4. 打开 AgentRelay，「已配置」的这个工作区下出现「Kiro 钩子和 MCP 配置」，列出文件和命令。点「放行」，再派一件事：照常开工。
5. 改一下这个钩子文件：页面变成「放行后改过」，手机上派活又被挡住。
6. 点「取消放行」或删掉文件，结果记到本文件。

## 已知边界

- 放行后的钩子和 MCP 服务器在沙箱外、用本人的全部权限运行。页面会标出命令里写明的、在文件夹里的文件；`npm run lint`、`make` 这类读文件夹配置的命令标不出来，说明文档写了这一点。
- 只检查第一个文件夹（kiro-cli 的工作目录）。其他文件夹的 `.kiro` 不被 kiro-cli 加载，和原来一样。
