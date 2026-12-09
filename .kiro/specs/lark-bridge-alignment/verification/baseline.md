# 基线测试（改动前）

- 提交：25108cd（main，比 origin/main 多 13 个提交，未推送）
- 命令：`go test ./...`，后台运行，日志末尾写 `END`
- 结果：37 个包 `ok`，无失败；其余为 `[no test files]`。`END exit=0`。
- 环境：Go 1.27.4，darwin/arm64。
