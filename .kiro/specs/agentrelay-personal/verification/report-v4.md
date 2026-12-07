# v4 实施报告（2026-12-07，无人值守）

分支 `spec/write-mode-v3`，比本地 main 多 213 个提交，没有合进 main。本轮从 `184d520`（主人定下任务 1 的 5 项决定）开始，共 182 个提交，Go 代码和脚本约 8.8 万行（含测试）。每个任务在自己的 worktree（`~/project/agent-relay-wt/v4-*`）里完成，逐波合并，合并后跑全仓 `go test -race ./...`。各任务的细节、守护测试对照、反证和接口说明在同目录的 `task-<n>-v4.md`，走查在 `walkthrough-v4.md`，打包在 `release-v4.md`。

## 任务状态

| 任务 | 状态 | 没勾的原因 |
| --- | --- | --- |
| 1–13、19 | 已勾选 | — |
| 14 后台、socket、钥匙串、macOS 入口 | 代码完成，开发包构建和 `--foreground` 实测通过 | 从 Finder 双击、登录项、重启后自启、关掉登录项后 doctor 的提示，需要主人在场 |
| 15 网页引导 | 代码完成，用本机模拟渠道（devchat）和真实执行器走完全程 | 「从双击应用开始」的实测同上 |
| 16 钉钉 | 新路径完成，契约测试通过 | 没有企业租户和手机；旧的钉钉 → Codex 链路按规定等真机跑通后再删，现在保留 |
| 17 Lark | 完成，契约测试通过 | 没有测试租户和手机 |
| 18 IDE 会话和完成推送 | 完成，合成会话测试通过 | P38–P40 要在主人正在用的 Kiro IDE 里实测 |
| 20 四种组合真机验收 | 本机端到端通过：四种组合用夹具全流程，真实 Kiro、Codex 经 devchat 各 6 项通过 | 手机上的四种组合验收需要真实租户 |
| 22 钉钉卡片按钮（高级版卡片，普通版兜底） | 代码和模拟测试完成，分支 `v4/dingtalk-buttons`，见 `task-22-v4.md` | 还没有导出的卡片模板 JSON；真机点按钮要企业租户和手机 |
| 21 打包和整体验收 | 开发包 ZIP、随包图片、README、EDR 说明、下载页说明完成 | 本机没有 Developer ID 证书和公证配置；干净机器、EDR 机器、首次成功用时都要真机 |

## 需要主人做的事

1. **真机验收**（任务 16、17、20）：一个 Lark 国际版测试租户、一个有开发者权限的钉钉企业，加手机。逐项步骤在 `task-16-v4.md`、`task-17-v4.md`、`task-20-v4.md` 的「真机项」。顺带补测 P25–P33。
2. **需要你在场的本机项**（任务 14、15、18）：解压 `~/project/agent-relay-wt/spec-write-mode/dist/AgentRelay-macOS-arm64-dev.zip`（开发包，已用 `scripts/package.sh` 打好），双击里面的 `AgentRelay.app` 走一遍引导（会注册登录项、弹「后台项目已添加」）；移到「应用程序」；「文稿」里的文件夹授权弹窗（P24）；iCloud 云盘文件夹（P23）；Kiro IDE 的完成推送钩子（P38–P40）。步骤在 `walkthrough-v4.md` 的最后一节。
3. **发行凭据**（任务 21）：Developer ID Application 证书和 notarytool 钥匙串配置；之后 `scripts/package.sh --sign … --notarize …`。签名主体、Team ID 和一键安装的 SHA-256 在发版时填。
4. **钉钉卡片模板**（任务 22）：登录钉钉卡片平台，按 `assets/dingtalk/agentrelay-card.md` 搭一次 AgentRelay 模板，导出 JSON 放进 `assets/dingtalk/agentrelay-card.json`；之后真机按 `task-22-v4.md` 的真机项走。
5. **请过目的措辞**：原型里没有的文本回复（`/status`、`/ws`、`/pause`、各种拒绝）在 `internal/card/testdata/replies-*.txt`。
6. **手动删除的临时目录**（`rm -rf` 被你的权限规则拦了，我没有换写法绕过）：`~/Library/Caches/agentrelay-probe`（211MB，合成数据）、`/tmp/t2anti.*`、`/tmp/ar-task4-new`、`/tmp/arw.*`（走查数据）。合并完的任务 worktree 已用 `git worktree remove` 清掉，只留 `v4-walkthrough`（走查截图在它的 `dist/walkthrough/` 里）；`dist/` 都被 .gitignore 忽略。

## 风险和已知限制

- **钉钉的普通版卡片**：钉钉文档写 StandardCard 接口「不支持新增」。2026-12-07 主人真机截图里新建的应用发出了普通版卡片。任务 22 把它改成兜底，首选带按钮的高级版卡片。
- **钉钉发回文件**：上传接口只收办公文档、PDF、zip、rar，`.md`、`.txt` 发不回去；文本消息没有幂等字段，重试可能多发一条。
- **钉钉 SDK 0.9.1**：保活 ping 没回应时整个进程崩溃。新路径已绕开，旧路径仍受影响。
- **Lark**：文档写下载附件要 `im:message` 类权限，不是 `im:resource`（P28 待实测）；扫码注册的端点没实测。
- **Kiro**：副本里有 `.kiro/hooks/` 或 `.kiro/settings/` 的文件夹不运行 Kiro 任务（无交互运行会在沙箱外执行它们），这类仓库要用 Codex。
- **git 任务**：每个任务用自己的对象目录，运行中、并入前，在你自己的仓库里看这个分支会报 `bad object`。AI 每次提交会多一行 `packed-refs.lock` 的权限报错（无害，走查记为没修的体验问题）。
- **开发包和钥匙串**：开发包重新构建后读不回旧条目，要先在「钥匙串访问」里删掉 `agentrelay.*` 再粘贴凭据；签名的发行包不受影响。
- **测试稳定性**：机器负载很高（多个 agent 并行跑 race 测试）时，`internal/control`、`internal/executor/codex` 偶发超时，单独重跑通过；`control` 里两个靠固定等待的测试已改成按条件等待。

## 对本机的影响

- 任务 1 的 P2 在默认浏览器打开过一个 Kiro 登录页（没有登录，可以关掉）；P16 里有一次 git 调用了 Kiro IDE 的 askpass，IDE 可能弹过一次输入框。
- Codex 的探针、验证和端到端线程都已用 `thread/delete` 删除，按合成目录 `thread/list` 核对为 0。
- 钥匙串里没有留下测试条目（按 `agentrelay-test-`、`agentrelay-probe` 前缀核对）。
- 没有注册登录项，没有移动应用，没有改 `~/.kiro`、`~/.codex` 的配置。
