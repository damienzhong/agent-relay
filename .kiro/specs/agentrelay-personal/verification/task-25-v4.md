# 任务 25：密钥存文件，「已配置」里可以重新配置 IM 应用（2026-12-09）

分支 `spec/file-secrets`（worktree `~/project/agent-relay-wt/file-secrets`），规格改动在 `dbb87ec`。只做了模拟验证，真机一步留给本人，tasks.md 任务 25 没有勾选。

## 提交

| 提交 | 内容 |
|---|---|
| `24e88cc` | `internal/secret` 的文件实现 `File`（`<数据目录>/secrets.json`，`0600`，同目录 `0600` 临时文件写好、`fsync` 后改名，进程内加锁）和 `Migrate`；钥匙串只剩 `Keychain{}.Get/Delete` 给迁移用。后台启动时迁移（`internal/app/secrets.go`），后台、引导页、CLI（`dingtalk-setup`、`dingtalk-secret`、`run`，接受 `--data-dir` 和 `AGENTRELAY_DATA_DIR`）都用文件。两个渠道读不到密钥时连接状态记 `secret_missing`；去掉 `secret_locked`（文件读不出 -25293） |
| `3fa53d7` | 「重新配置应用」：`setup.Reconfigurable`（Lark、钉钉的 provider 实现），`Flow.Reconfigure`，只含凭据一步的流程，同一应用保存后回「已配置」，换应用走完剩下几步、「是我」时替换绑定；线路卡片在密钥缺失、凭据被拒、连接被拒时直接显示入口 |
| `ee37a8a` | 文案（引导页、README、`docs/EDR-allowlist.md`、代码注释）改成密钥文件；`doctor` 检查 `secrets.json` 的权限，后台启动时把它收紧到 `0600`；读不到密钥的线路在 `doctor` 里指到「重新配置应用」；`Policy`、两个沙箱拒绝 `secrets.json` 的守护测试 |
| `ab9ed9b` | 线路卡片上 Lark 前后的空格 |
| 本次 | 本记录 |

## 模拟验证（合成数据）

- `go test ./...`：见文末「最后一次运行」。
- `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...`：通过。
- 守护测试（tasks.md 任务 25 验证一行）：
  - 密钥文件 `0600`、写入原子：`TestFileModeAndAtomicWrite`（原有 `0644` 的文件写后为 `0600`，文件被改名替换而不是原地写，目录里不留临时文件，写的过程中抓到的临时文件是 `0600`，新建的数据目录 `0700`）、`TestFileDamaged`（坏文件不覆盖）、`TestFileConcurrent`、`TestFileRoundTrip`（格式 `{"<服务>/<账户>": "<密钥>"}`）；`TestFilePermissions`（app：后台启动时把 `0644` 的 `secrets.json` 收紧到 `0600`，`CheckFiles` 报出放宽的权限）。
  - 页面和日志不出现密钥原值：原有的 `server_test.go`、`smoke_test.go` 照旧通过；新加的 `TestReconfigureSameApp`（setup）、`TestReconfigureSameAppRestoresConnection`、`TestReconfigureOtherAppAbandoned`（larksetup，真实 Lark 渠道）检查 `/api/state` 同一份视图和日志；`TestMigrateSecrets` 检查迁移日志只有引用和结果。
  - 迁移读得到的搬进文件并删钥匙串条目、读不到的跳过且线路显示入口：`TestMigrate`（secret：只碰给出的引用，文件里已有的不读钥匙串，删除失败记 `kept`，第二次启动只再试读不到的那条）、`TestMigrateSecrets`（app：未移除的绑定（有线路或草稿）和两个 `pending` 条目搬进文件；已替换的绑定和其他钥匙串条目不碰；之后真实 Lark 渠道上读得到的那条线路在线，读不到的那条 `Status` 为 `failed/secret_missing`）、`TestReconfigureSameAppRestoresConnection`（这时「已配置」里这条线路 `offline=secret_missing`，卡片直接显示「重新配置应用」）。
  - 同一应用重新配置后绑定和私聊状态不变、连接恢复：`TestReconfigureSameAppRestoresConnection`（真实 Lark 渠道和 `larktest`：缺密钥的线路重新填同一个 App ID 后，密钥写到 `agentrelay.lark/<App ID>`，长连接在线，回到「已配置」，`binding`、`setup_profile`、`chat_state` 逐列不变，本人的私聊消息被这条线路收下；开发者后台重置密钥后，卡片显示 `bad_credentials` 的入口，填新密钥后同样恢复）、`TestReconfigureSameApp`（setup：另有任务行也不变，流程只有凭据一步，表单是空的）、`TestReconfigure`（dingtalksetup：`binding.app_id` 是「Client ID/机器人 ID」，同一个 Client ID 认作同一应用）。
  - 换应用中途放弃时旧绑定照旧接单：`TestReconfigureOtherAppAbandoned`（larksetup：填了另一个 App ID 后接着显示 `lm-event`、`lm-pub`、`lm-code`、`menu`，新应用已连上；这时和点「不改了，回到「已配置」」之后，本人发给旧应用的消息都由旧绑定收下，历史不变，旧应用的密钥还在）、`TestReconfigureOtherAppAbandoned`（setup）。
  - 换应用后绑定替换（定数据模型时同时写的守护）：`TestReconfigureOtherAppReplacesBinding`（「是我」之前验证码一步不算已绑定；之后新绑定成为线路，沿用原来的执行器配置；旧绑定的行、任务、`chat_state` 不变但没有线路；通知私聊跟到新绑定）。
- AI 读不到 `secrets.json`：`policy` 表格加了读、写、`cat "{app}/secrets.json"` 三格，都是 `deny`（`agentrelay` 规则）；Codex 沙箱 `TestAccess` 加 `secrets.json → deny`；Kiro `TestAgentConfig` 检查应用数据目录的读拒绝规则没有哪条排除项放过 `secrets.json`。
- `doctor`：`TestDoctorLineWithoutSecret`。
- 引导页前端没有自动化测试。用 node 对 `parts.js`、`cfg.js` 渲染了一份合成的「已配置」视图（正常线路、缺密钥的线路、刚重新配置过的线路）：正常线路有链接样式的「重新配置应用」，缺密钥的线路是红色的「连不上 Lark」、原因说明和主按钮，重新配置过的线路显示检查结果。脚本放在临时目录，没有入库。

## 实现时的取舍（规格没写死的地方）

- **「验证码确认后新绑定替换旧绑定」按「是我」那一下替换，不再走「试一下」。** R3.5 列的剩下步骤是事件订阅、发布、验证码；新绑定沿用旧线路的执行器配置（已经试跑过），所以「是我」时直接 `storeBinding` 加 `activate`，回到「已配置」。新绑定的 `verify_state` 记为 `verified`，没有单独做卡片更新和按钮回调的验通。要改成先「试一下」再替换，只需把 `replaceLine` 换成普通的草稿路径。
- **「旧绑定记为已替换」没有加列。** 现有模型里绑定没有线路（`setup_profile` 行）就是已替换：`activate` 删掉同渠道的旧 `setup_profile`，`binding` 行、任务、卡片、`chat_state` 都留着。迁移里「未移除的绑定」也按「有线路或草稿」判断。没有新迁移号。
- **同一应用怎么判断。** provider 记着这次接受的 App ID（`Reconfigurable.Entered`）；Lark 和 `binding.app_id` 比，钉钉和 `binding.app_id` 的 Client ID 部分比。同一应用时凭据一步的检查全部通过（含连接在线）才结束流程；检查还在等连接时，页面停在这一步，后面的自动复查通过后再结束。结果记在线路卡片上（`reconfigure_result`）。
- **开始重新配置时 provider 回到「没有正在配置的应用」。** Lark 同时切到「创建或选择应用」路径（扫码建的应用也能在开发者后台找到 App ID 和 Secret）。旧线路的连接靠渠道自己的线路对账保持，不依赖引导页的 Hold。放弃后 provider 里留着新应用（还连着），不影响旧线路；下次重新配置会清掉。
- **换应用的流程不含机器人菜单一步。** 菜单一步排在验证码后面，「是我」时流程已经结束。开着「Lark 机器人菜单」的话，新应用的菜单要在开放平台另配。
- **`secret_locked` 去掉了。** 文件实现不会返回 `ErrAccessDenied`；读不出（缺失、文件损坏、权限）一律是 `secret_missing`，钉钉那格旧测试改成期望 `secret_missing`。渠道连接码 `ConnNoSecret` 的值从 `no_secret` 改成 `secret_missing`，和规格一致；`control.Line` 加了 `connection_code`，`doctor` 用它。
- **迁移的范围。** 未移除绑定的 `keychain_ref`，加上 `agentrelay.lark/pending`、`agentrelay.dingtalk/pending`。引导页里已经接受、但还没绑定的应用（扫码建好、没发验证码）的密钥不在范围里，升级后要重新扫码或贴一次。只有后台用文件时（`Assembly.Secrets` 为空）才迁移；测试注入了 `Secrets` 又没给 `Keychain` 时不迁移，不会碰登录钥匙串。
- **密钥文件每次读写都读整个文件。** 后台和 CLI 是两个进程，`dingtalk-secret` 写进去的值后台下一次对账（30 秒内）就能读到。两个进程同时写时后写的赢，没有加文件锁（规格只要求进程内安全）。坏文件时 `Set` 报错，不覆盖。
- **钥匙串条目读不到时（别的签名写的）留在钥匙串里。** 每次启动会再试读一次（不弹框），直到本人重新配置后文件里有了它。README 写了怎么在「钥匙串访问」里手动删。

## 没做的

- 真机部分（见下）。
- 与 main 的合并：写完时 main 多了两个提交（`4ffb917` README 改版、`8d63e0c` package.sh），没有合进来。`README.md` 里改的四处（开发联调包一段、「应用密钥只经本机网页…」、诊断的「钥匙串」一条、卸载第 6 步）在 main 上换了位置和措辞，合并时会冲突，要按 main 的新结构重写；`docs/development.md` 里 `build-app.sh --install` 一行的「钥匙串里的密钥照常可用」也要改。

## 本人在真机上要做的

1. 合并前先把 main 合进来，按上面「没做的」改 README 和 `docs/development.md`。
2. `scripts/build-app.sh --install` 装新版。启动后看 `~/Library/Application Support/AgentRelay/logs/serve.log` 里 `app: secret … from the keychain: …` 几行：两条线路的 `agentrelay.lark/<App ID>`、`agentrelay.dingtalk/<Client ID>` 是 `moved`，或者是 `locked`（旧开发包写的）。`ls -l ~/Library/Application\ Support/AgentRelay/secrets.json` 应为 `-rw-------`。
3. `agentrelay doctor` 和引导页「已配置」：不再出现 `secret_locked`。`locked` 的线路卡片显示「连不上 …」和「重新配置应用」；点它，贴同一个应用的 App ID（Client ID）和 Secret，保存后回到「已配置」，手机上发一条消息，看任务照常建在原来的私聊里（`/status` 里当前工作区和任务没变）。
4. 「钥匙串访问」里搜 `agentrelay`：`moved` 的条目已经没了，其他条目没动。
5. 再 `scripts/build-app.sh --install` 装一次（签名变了）。不用重输密钥，两条线路都在线（`agentrelay status`、引导页、手机上各发一条）。
6. 可选：在 Lark 的「重新配置应用」里换一个应用，走到验证码一步时点「不改了，回到「已配置」」，确认旧线路照常接单；再完整走一遍，确认「是我」后新应用接单、旧私聊的历史卡片还在。
7. 结果记到本文件，再勾选 tasks.md 任务 25。

## 最后一次运行

2026-12-09 00:05，提交 `ab9ed9b`：`go test ./...` 37 个包全部通过；`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过。

中途有两次整套跑在机器负载 20–46 时 `internal/control` 的 `TestPeerChecks/executor_process` 失败（后台把任务里的进程当成了普通客户端）。在 `dbb87ec`（本任务之前）的临时 worktree 里同样负载下也失败 3/8，和本任务无关；负载降下来后通过。
