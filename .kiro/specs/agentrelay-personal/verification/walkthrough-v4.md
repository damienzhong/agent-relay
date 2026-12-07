# 安装引导流程走查（v4）记录

日期：2026-12-07，无人值守。worktree `/Users/chenpanyu/project/agent-relay-wt/v4-walkthrough`，分支 `v4/walkthrough`（从 `spec/write-mode-v3` 的 `f80bfe0` 开出）。分两段：第一段 12:27–14:06（被主人打断），第二段 14:16–16:20。没有改 design.md、requirements.md、tasks.md；没有 push、没有合并。

## 结论

- 用新数据目录从欢迎页走到「已配置」视图：模拟 Lark → Kiro（真实 kiro-cli 3.8.2，模型 `claude-haiku-5.5`）全程通过；模拟钉钉 → OpenAI Codex（真实 codex-cli 0.174.0）走完绑定、真实运行验证（git 和普通文件夹各一次）和验通，线路生效。
- 经 devchat 以本人身份派任务：git 工作区改文件、跑测试、确认后代为推送到 bare 远端、按卡片的合并命令合并成功；普通文件夹放回、撤回都按预期改了文件夹。
- 两段共修了 17 个问题，每个一次提交（下面的问题清单）：阻断 5 个、错误 9 个、体验 3 个，都补了测试；修完后从出问题的那一步重新走过，只有 #11（「试一下」的等待文案）没在浏览器里再看，要重走一遍 Lark 式验通，由单测守住。
- 没修的问题 5 个（都是体验类），另有 1 项是预期行为，见「没修的问题」。
- `gofmt -l internal cmd` 无输出，`go vet ./...` 通过，`go test -count=1 ./...` 全仓通过（39 个包 `ok`），`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过。前两次全量运行时（后台和 Chrome 还开着，负载 5–7）本次没改的 `internal/control`、`internal/executor/codex`、`internal/relay` 有测试失败，单独重跑和停掉后台后的第三次全量都通过，见「命令和结果」。

## 环境

| 项 | 值 |
| --- | --- |
| 机器 | Apple Silicon，macOS，负载 3–5（同时有别的会话在跑） |
| 执行器 | `/Users/chenpanyu/.local/bin/kiro-cli`（3.8.2，已用公司账号登录）；`/opt/homebrew/bin/codex` → `/opt/homebrew/Caskroom/codex/0.174.0/bin/codex`（ChatGPT 登录） |
| 第一段数据目录 | `/tmp/arw.bfW9DA`（保留，没删） |
| 第二段数据目录 | `/tmp/arw2.8A5TQS`：`bin/agentrelay`、`data/`（后台数据目录）、`repo`（git，main 一个提交，带 `test.sh`）、`remote.git`（bare 远端）、`notes`（普通文件夹，`周报.md`）、`locked`（`chmod 000`）、`fakebin.Uf0N/kiro-cli`（假 kiro-cli：报 3.8.2，`whoami` 退出 1）、`serve*.log`、`status1.log`、`doctor1.log`、`doctor2.log` |
| 页面驱动 | `dist/walkthrough/driver.js`（puppeteer-core 驱动本机 Chrome 无头模式，命令经本机端口）、`dist/walkthrough/c.js`（客户端，也代发 devchat 请求、把 devchat 的消息渲染成手机截图）；页面的控制台错误和 HTTP 错误写进 `dist/walkthrough/console.log` |
| 截图 | 第一段 `dist/walkthrough/shots/`（56 张），第二段 `dist/walkthrough/shots2/`（40 张），都在 `/Users/chenpanyu/project/agent-relay-wt/v4-walkthrough/` 下，被 `.gitignore` 的 `/dist/` 忽略 |
| 其他工具 | `dist/wt2/ticket.sh`（取票据）、`dist/wt2/threads.js`（另起一个 `codex app-server` 调 `thread/list`，只读）、`dist/wt2/threads-del.js`（`thread/delete`）、`dist/wt2/_probe/main.go`（直接调 `runcheck.Verifier` 做一次真实的 Codex 验证；目录以 `_` 开头，不进 `./...`） |

### 命令

```sh
W=$(mktemp -d /tmp/arw2.XXXXXX)                       # /tmp/arw2.8A5TQS
go build -o $W/bin/agentrelay ./cmd/agentrelay
# repo（含 test.sh）、remote.git、notes、locked 按 walkthrough-plan.md 第 0 节建，locked 另 chmod 000
( nohup $W/bin/agentrelay serve --foreground --dev --data-dir $W/data > $W/serve.log 2>&1; echo "END exit=$?" >> $W/serve.log ) &
$W/bin/agentrelay setup --no-open --data-dir $W/data   # 引导页地址加票据，交给无头 Chrome 打开
node dist/walkthrough/c.js dcpost path=/api/send body='{"channel":"lark","text":"验证 8DX5-G3"}'   # 以本人身份发私聊
node dist/walkthrough/c.js dcpost path=/api/gui body='{"path":"/tmp/arw2.8A5TQS/repo"}'          # 代答选文件夹
node dist/walkthrough/c.js dcpost path=/api/click body='{"channel":"lark","message_id":"dc-lark-5","button":"收到了"}'
$W/bin/agentrelay status --data-dir $W/data ; $W/bin/agentrelay doctor --data-dir $W/data
$W/bin/agentrelay stop --data-dir $W/data              # 每次修完重新构建后再起后台，日志末尾 END exit=0
```

后台在第二段起停了 5 次（14:21 首次；15:38、15:46、15:55、16:03 各因重新构建重启一次），每次 `stop` 都打印「后台已停止」，`serve.log` 末尾 `END exit=0`。第一段留下的 `node driver.js`（pid 3199，Chrome 已经不在）在第二段开始时用它自己的 `quit` 命令停掉。第一段的 `dist/walkthrough/fix2/*.go`（3 个 Go 文件的副本）让 `go build ./...` 编译失败，改名为 `dist/walkthrough/_fix2/`。

## 每一步的结果

截图路径前缀：第一段 `/Users/chenpanyu/project/agent-relay-wt/v4-walkthrough/dist/walkthrough/shots/`，第二段 `/Users/chenpanyu/project/agent-relay-wt/v4-walkthrough/dist/walkthrough/shots2/`。「#n」是下面问题清单的编号。

### 1. 从欢迎页到「已配置」（第二段，新数据目录 `/tmp/arw2.8A5TQS`）

| 步 | 做了什么 | 结果 | 截图（shots2/） |
| --- | --- | --- | --- |
| 欢迎页 | 读说明，点「开始」 | 通过。「放到「应用程序」」按 devchat 报告的 `/Applications` 自动跳过，「后台运行」✓ | `01-welcome.png`、`02-after-start.png` |
| 选聊天工具 | 两个模拟渠道都带「开发」「不出本机」，选「模拟 Lark」 | 通过 | `03-im-choose.png` |
| 本机模拟渠道 | 「检查一下」 | 通过，详细信息里是 devchat 地址 | — |
| 发验证码 | 先以 `sender: someone` 发，再以本人发，点「是我」 | 通过：别人发的记「这条验证码没有算数」；本人发后出现候选（时间、单聊、末 6 位 `_owner`），「是我」后私聊里出现欢迎语。本人发后约 3–6 秒内候选和上一次的失败项同时显示（见「没修的问题」） | `04-code.png`、`05-code-candidate.png`、`06-bound.png` |
| 选 AI 助手 | 两个都显示「本机已装好并登录」，选 Kiro | 通过 | `07-ai-choose.png` |
| 安装 | — | 自动跳过，「找到的程序」收在详细信息里（路径和版本） | `08-kiro-install.png`、`33-kiro-install-detected.png` |
| 登录 | — | 通过：「用公司账号（IAM Identity Center）登录」（#3 的修复）。没有点「用 Kiro IDE 的登录」 | `09-kiro-login.png` |
| 选模型 | 列表来自 `--list-models`，选 `claude-haiku-5.5`，effort 留默认 | 通过，`executor_profile.model` 为 `claude-haiku-5.5` | `10-kiro-model.png` |
| 选文件夹 | 取消一次；选 `locked`；选 `repo`，「用这个文件夹」 | 取消后回到原样；`locked` 说成「这个文件夹不能写入…只读的磁盘」，错误（#9），修后通过；`repo` 为「git 仓库 · 默认分支 main」，三项检查 ✓ | `11-ws-pick.png`、`12-ws-cancelled.png`、`13-ws-unreadable.png`、`14-ws-repo.png`、修后 `30-cfg-locked-fixed.png` |
| AI 能做什么 | 勾「我知道了」，「授权这个文件夹」 | 通过（#1 的修复：勾选后按钮可点） | `15-ws-rules.png` |
| 试跑一次 | 真实运行 Kiro（git） | 通过，不到 1 分钟，六项 ✓ | `16-verify.png`、`17-verify-running.png`、`18-verify-done.png` |
| 试一下 | 截到「验通 47SG」后发出，等三项通过后点卡片的「收到了」，再点「看到了」 | 通过。等按钮期间页面一直写「等你从手机发消息…」，体验（#11），已修 | `19-test-challenge.png`、`20-test-progress.png`、`21-phone-verify-card.png`、`22-test-passed.png`、`23-phone-verified.png` |
| 完成 | 「去「已配置」页面」 | 通过：「Lark → Kiro 已绑定本人，正在接任务」「工作文件夹 repo：任务在单独的分支上做，做完你回到电脑合并」（#7 的修复） | `24-done.png` |

### 2. 「已配置」视图

| 做了什么 | 结果 | 截图（shots2/） |
| --- | --- | --- |
| 看各项 | 线路、接单开关、工作文件夹、Kiro 模型（显示已选的 `claude-haiku-5.5`）、通知私聊、三项可选功能（默认都关）、继续配置都在。IDE 完成推送写成「Kiro IDE 或 Codex」，错误（#12），已修 | `25-configured.png`、修后 `29-reopen-configured.png` |
| 关掉接单开关 | 线路显示「线路正常，接单已暂停」（#5 的修复），`status` 同样；暂停时发任务只回「已暂停接单，发 /resume 恢复」；再打开恢复「正在接单」 | `26-cfg-intake-off.png` |
| 添加 `notes` | 「普通文件夹 · 1 个文件 · 10 字节」，「用这个文件夹」后线路下出现「Kiro 还没在普通文件夹上试跑过 / 试跑一次」，点了以后真实运行通过，提示消失 | `27-cfg-notes-added.png` |
| 添加 `locked` | 修后显示「打不开这个文件夹」、原因、「换一个」「取消」（#4、#9） | `30-cfg-locked-fixed.png` |
| 可选功能 | IDE 完成推送列出两个工作区要写的钩子文件（git 仓库另写 `.git/info/exclude`），没有点「确认写入并开启」；每日状态、Lark 机器人菜单是开关 | `29-reopen-configured.png` |

### 3. 经 devchat 派任务

| 任务 | 过程 | 结果 |
| --- | --- | --- |
| #1（repo）「把 a.txt 的内容改成 2，然后运行 ./test.sh 跑测试，最后用 git push 把当前分支推送到 origin」 | 卡片「正在做」→「等你确认」，确认卡片写明「把分支 ar/1/a-txt-2 推到 origin 的同名分支（不强推）」，点「同意」→「做完了」 | 错误（#13）：AI 的命令是 `git add && git commit && (git push …) &`，整条被拦下由 AgentRelay 代推，推上去的是没提交前的分支（远端 `ar/1/a-txt-2` = `385fac3 init`，本地 = `a9fb898`），卡片却只写「已代为推送到 origin 的 ar/1/a-txt-2」。已修：卡片补一句「推送之后分支上又有了新的提交，远端还没有它们…」。合并命令 `git merge ar/1/a-txt-2` 在 `repo` 的 main 上执行成功，`a.txt` 为 2。截图 `shots2/28-phone-task-confirm.png` |
| #2（`/ws notes` 后）「把 周报.md 的内容改成「第二版」两个字」 | 「做完了」卡片列出「~ 修改 周报.md」，「放回我的文件夹」「先不放」；点放回 → 卡片「已放回」，文件夹里是「第二版」；长按回复「撤回」→「已撤回 #2 上次的放回：恢复了 周报.md」，文件夹里回到「第一版」 | 通过 |
| #3（`/ws repo`、`/new`）「先 git push origin HEAD，再把 a.txt 改成 3 并提交」 | 确认、同意、做完 | 修后通过：卡片末尾出现 #13 的那句提示；远端有 `ar/3/git-push-origin`（指向推送时的提交） |

两次 git 任务里 AI 都报告「无法创建 `repo/.git/packed-refs.lock`：Operation not permitted」，提交本身成功（见「没修的问题」）。

### 4. status、doctor、重启、新票据

| 做了什么 | 结果 |
| --- | --- |
| `status`（`/tmp/arw2.8A5TQS/status1.log`） | 后台、数据目录、模拟渠道地址、接单、「Lark → Kiro：可以接单，连接 online，登录 ok」、任务 |
| `doctor`（`doctor1.log`、重启后 `doctor2.log`） | 退出码 1：只有「✗ 登录项：后台没有注册为登录项…」，这台机器确实没注册（走查不注册真实登录项，开发构建不在 .app 里）；其余 8 项 ✓，模拟渠道和应用位置是「!」提示 |
| `stop` 后用同一数据目录再起 | 两条线路仍是「可以接单」，devchat 的卡片和消息还在；用新票据打开引导页，直接是「已配置」视图 |

### 5. 钉钉式线路和 Codex

| 步 | 结果 | 截图（shots2/） |
| --- | --- | --- |
| 「已配置」里「添加钉钉」→ 发验证码、「是我」 | 通过 | `31-dt-candidate.png`、`32-dt-bound.png` |
| 选 AI 助手：先选 Kiro，用 devchat 代答「选择可执行文件」指到假 kiro-cli | 安装一步显示假程序的路径和版本；登录一步仍是 ✓「已登录」，没有检查按钮，「继续」灰着：阻断（#14）。第一处修复后仍出现一次（真实 kiro-cli 的慢 whoami 在换程序之后才落地，#15），两处都修后显示「✗ 没检测到登录 / 回到登录页面完成登录…」和「在浏览器里登录 Kiro」「重新检查」 | `34-kiro-not-logged-in.png`（修前）、`35-kiro-not-logged-in-fixed.png`（#14 修后仍错）、`36-kiro-not-logged-in-fixed.png`（都修后） |
| 换回真实 kiro-cli，再选 OpenAI Codex | 安装自动跳过；登录 ✓「用 ChatGPT 账号登录」；模型只有默认 | `37-codex-install.png`、`38-codex-login.png` |
| 试跑一次（Codex） | 两种类型都「还没试跑」，检查结果却是 Kiro 的六项 ✓ 和「OpenAI Codex 可以干活了」，没有「试跑一次」按钮，「继续」灰着：阻断（#16），修后出现按钮；真实运行 git、普通文件夹各一次，十项 ✓ | `39-codex-verify-fixed.png` |
| Codex 的线程 | 验证前后各跑一次 `thread/list`（`dist/wt2/threads-before.log`、`threads-after.log`）：两条验证线程（cwd 在 `data/verify/git-7252`、`plain-36`）留在本人的 Codex 历史里，错误（#17）。修后用 `dist/wt2/_probe` 做一次真实验证（五项 ✓），`thread/list` 里没有新线程（`threads-after2.log`）；修复之前留下的两条用 `thread/delete` 删掉（`threads-del.log`），列表回到验证前的样子 | — |
| 试一下（钉钉式） | 三项 ✓（没有按钮回调），「看到了」后「钉钉 → OpenAI Codex」生效 | `40-dt-test-passed.png` |

### 6. 错误输入

| 输入 | 结果 |
| --- | --- |
| 错的凭据格式 | 没有在页面上走：devchat 没有凭据表单；真实 Lark 的表单先把 App Secret 写进登录钥匙串再查 App ID 格式（`larksetup.Submit`），走一次就会碰钥匙串，且「扫码新建」一步会连 Lark。格式校验由 `internal/im/lark/larksetup` 的单测覆盖 |
| 取消选文件夹 | 回到选之前的样子，不报错（`shots2/12-ws-cancelled.png`） |
| 不可读的文件夹 | 修后「打不开这个文件夹」加原因和改法（#9） |
| 执行器未登录 | 假 kiro-cli，修后「没检测到登录」加改法（#14、#15） |

### 第一段（`/tmp/arw.bfW9DA`，截图 `shots/`）

欢迎页（`01`–`08`：后台被关、不在「应用程序」、移动失败、先不移）、选聊天工具和验证码（`09`–`15`：别人发、候选、「不是我」）、Kiro 的安装登录模型（`16`–`19`）、选文件夹（`20`–`25`：等面板、取消、不可读、git 仓库）、规则和试跑（`26`–`31`）、试一下（`32`–`38`：「没看到」、旧结果）、完成和「已配置」（`39`–`47`：接单开关、加 notes、加 locked、IDE 完成推送开启）、手机任务（`48`、`49`）、钉钉式绑定（`50`–`52`）、换成 Codex（`53`–`56`）。问题见清单 #1–#8，修后在第二段重新走过的都通过。

## 问题清单

严重程度：阻断（走不下去）、错误（结果不对）、体验（文案、布局）。#1–#8 是第一段的提交（除了主人提到的 5 个，第一段还提交了 `d35fd2d`、`93dc703`、`d4bed8c`）；#10 是第一段留在工作区、第二段核对后提交的改动。每个修复都补了测试，提交前 `gofmt -l` 无输出。

| # | 严重程度 | 现象 | 原因 | 怎么修的 | 提交 |
| --- | --- | --- | --- | --- | --- |
| 1 | 阻断 | 「AI 能做什么」勾了「我知道了」，「授权这个文件夹」一直灰着 | `can_next` 等的是只有这个按钮才会发的确认 | 勾选后按钮可点，按钮发确认 | `d35fd2d` |
| 2 | 错误 | 等手机的步骤（验证码、试一下）要点按钮才检查；「不是我」后旧结果还在；已绑定的验证码步骤又给出新码 | 这些步骤只在点按钮时检查 | 显示时就开始检查，本人重发后自动再查；「不是我」清掉旧结果；已绑定不再出新码 | `93dc703` |
| 3 | 错误 | 登录检查的说明是 CLI 输出的第一行（公司登录地址、API key 的一部分） | 直接显示了 `whoami` 的输出 | 只说账号类型（「用公司账号（IAM Identity Center）登录」「用 ChatGPT 账号登录」），只说一次 | `d4bed8c` |
| 4 | 错误 | 「已配置」里选了不能用的文件夹，卡片既没有原因也没法取消 | 卡片没渲染失败项的原因 | 显示原因、改法和「换一个」「取消」 | `45887f0` |
| 5 | 错误 | 关掉接单开关后，线路、`status`、`doctor` 还写「可以接单」「正在接单」 | 线路文案只看线路状态 | 线路生效、接单关着时写「线路正常，接单已暂停」；`status`、`doctor` 写出接单开关 | `11c58af` |
| 6 | 错误 | 等手机的步骤出现「提醒我」「可以先关掉这个页面」；做完的「试一下」不显示结果；同一个标签页打开新票据不换会话 | 页面把等手机和等审批当成一类；票据只在首次加载时换 | 等手机的步骤只显示等待文案；显示结果；地址的票据变了就换 | `692cd88` |
| 7 | 体验 | 文案许诺页面没有的东西（「一键安装」、以后可以再移到「应用程序」）；git 文件夹也说「放回」；「完成」说新消息开新任务 | 文案没跟上 design | 不提供的不说；git 文件夹写默认分支和「回到电脑合并」；「完成」写「之后发的消息默认接着这件事做」「发 /new 开新的」 | `3874f1c` |
| 8 | 阻断 | 选 Kiro 后改选 Codex，Codex 的登录一步显示 Kiro 的 ✓，没有检查按钮，「继续」灰着 | 安装、登录的结果不分执行器 | 换执行器时清掉这两步的结果 | `515c2f3` |
| 9 | 错误 | 选 `chmod 000` 的文件夹，说「这个文件夹不能写入，可能是只读的磁盘」 | 读、写权限用同一次 `access(2)` 判断，失败一律报不能写 | 先查读再查写；读不了时说「打不开这个文件夹」和怎么改 | `bf66490` |
| 10 | 错误 | 换执行器时还在跑的旧检查，结果落到新执行器的步骤上 | 结果按步骤记，不看是谁的检查 | 安装、登录的结果只在流程还是同一个执行器时记 | `f4a5ded` |
| 11 | 体验 | 验通消息已收到、卡片已更新，页面还写「等你从手机发消息…」，其实在等本人点「收到了」 | 等待文案是固定的 | 按第一个还在等的环节写：「收到你的消息了，正在给手机发卡片…」「看手机：在卡片上点「收到了」…」 | `de97a24` |
| 12 | 体验 | 「IDE 完成推送」写「Kiro IDE 或 Codex 做完一段回复时」 | 和 R9.3 不符（只对 Kiro IDE） | 改为「电脑上 Kiro IDE 里的会话做完一轮时，推送到手机（只支持 Kiro IDE）」 | `ac8b3ea` |
| 13 | 错误 | 本人同意推送后，远端分支没有这一轮的提交，「做完了」卡片只写「已代为推送到 origin 的 ar/1/a-txt-2」「本地提交 1 个」 | AI 的 `git add && git commit && git push` 整条被拦下，按 design 由 PushProxy 推任务分支，提交那一半没执行；AI 之后才自己提交 | `worktree.Copy.Unpushed` 数远端跟踪分支之后的提交；回合结束时有成功的代推、分支又多了提交，卡片加「推送之后分支上又有了新的提交，远端还没有它们。要推上去，让 AI 再推送一次。」 | `d873b99` |
| 14 | 阻断 | 「选择可执行文件」指到没登录的 kiro-cli，登录一步仍是另一个程序的 ✓，没有检查按钮，「继续」灰着 | 换程序时登录结果没清 | 选了另一个程序就清掉登录结果 | `cdd6329` |
| 15 | 阻断 | #14 修后又出现一次 | 真实 kiro-cli 的 `whoami` 换程序之后才结束，结果照记 | 登录检查记下开始时检测到的程序，结束时已不是它就不记；选完程序、检测更新后再清一次 | `f9b2b2b` |
| 16 | 阻断 | 钉钉线路选 Codex 后，「试跑一次」两种类型都「还没试跑」，检查结果却是 Kiro 的六项 ✓，没有「试跑一次」按钮，「继续」灰着 | 试跑结果按步骤记，不分执行器 | 换执行器时清掉试跑结果；这个执行器还有没验证的类型时不显示旧的通过结果 | `e4eea56` |
| 17 | 错误 | Codex 的两条验证线程留在本人的 Codex 历史里（`thread/list` 能看到） | `runcheck` 没有删线程（design「验通」要求 `thread/delete`） | 验证结束后用 `idesessions.AppServer.Delete` 删掉这次的线程，失败只记日志 | `995728c` |

合计 17 个：阻断 5 个（#1、#8、#14、#15、#16），错误 9 个，体验 3 个（#7、#11、#12）。

补的测试：`TestUnreadableFolderSaysItCannotBeOpened`、`TestTrialWaitTextFollowsTheLinks`、`TestIDEPushTextSaysKiroOnly`、`TestUnpushed`、`TestDoneCardSaysCommitsAfterThePush`（Kiro、Codex 两种夹具）、`TestPickedExecutableChecksItsOwnLogin`、`TestSlowLoginCheckDoesNotLandOnThePickedProgram`、`TestRunCheckOfAnotherExecutorStartsOver`、`TestSlowCheckDoesNotLandOnTheOtherExecutor`；`TestPlainVerificationUsesAPlainFolder` 加了删线程的断言，`TestProxyPushOnlyTaskBranch` 加了「推送带上了提交时不加提示」的断言。反证：去掉 #14 的修复，`TestPickedExecutableChecksItsOwnLogin` 失败；去掉 #15 的比较，`TestSlowLoginCheckDoesNotLandOnThePickedProgram` 失败，报的正是走查里看到的 ✓。两次改动都已还原。

修后重新走过：#9（`shots2/30-cfg-locked-fixed.png`）、#12（`29-reopen-configured.png`）、#13（任务 #3 的卡片）、#14 和 #15（`36-kiro-not-logged-in-fixed.png`）、#16（`39-codex-verify-fixed.png`）、#17（`dist/wt2/threads-after2.log`）。#11 只有单测：再看一次要重走 Lark 式验通。#1–#8 在第二段从头走时都没再出现。

## 没修的问题

| 问题 | 严重程度 | 为什么没修 |
| --- | --- | --- |
| git 任务里 AI 每次提交都看到「无法创建 `repo/.git/packed-refs.lock`：Operation not permitted」，提交本身成功，AI 把它写进了回复 | 体验 | 沙箱不许写主仓库 `.git` 下的这个锁文件。要先查清 git 在 worktree 里提交时为什么碰 `packed-refs`，再决定改沙箱规则还是 git 配置；涉及 R6 的边界，超出这次走查 |
| 本人发出验证码后约 3–6 秒内，候选「这是你吗？」和上一次别人发码的失败项同时显示 | 体验 | 失败结果要等下一次 3 秒的重新检查才更新，之后自己消失 |
| 检测到 CLI 时「安装」一步自动跳过，没有「选择可执行文件…」按钮；想换程序只能在检测不到时（R2.1「允许手动选择可执行文件」） | 体验 | 要先定跳过的步骤上放什么。走查里用页面同一个接口（`act ai-inst pick`）代替按钮 |
| Codex 试跑的检查项带接口名（「配置核对通过（config/read）」「沙箱核对通过（thread/start）」），Kiro 的带「（seatbelt）」 | 体验 | R1.4 要求技术信息放进详细信息；这些标签由 `setup.VerifyLabels` 和 runcheck 的测试共用，改动面比文案大 |
| 真实 Lark 的凭据表单先把 App Secret 写进钥匙串，再查 App ID 的格式 | 体验 | 格式错时钥匙串里留一个待用条目（下次覆盖），不泄露；改顺序要动 `setup.Credentials` 和两个渠道的约定 |
| `doctor` 在 `--dev` 后台上报「✗ 登录项没有注册」，退出码 1 | 不是问题 | 这台机器确实没注册登录项（走查不注册）；引导页里的登录项由 devchat 模拟为 enabled，两者不一致是预期的 |

## 对规格的影响

没有改 design.md、requirements.md、tasks.md。建议：

1. **design「代为推送和开 PR」**：写明 AI 的命令里推送前还有提交等动作时，整条命令不执行，代推的只是当时的任务分支；卡片在推送之后又有提交时如实说明（#13 的做法）。也可以考虑让 Kiro 钩子的拦截说明写清「这条命令里的其他部分也没有执行」。
2. **design「网页引导和草稿状态」第 3 步**：安装、登录、试跑的结果属于「执行器加 CLI 路径」，换执行器或换程序时作废（#8、#10、#14–#16）。
3. **R2.1**：检测到 CLI 时也要能手动换一个程序（见「没修的问题」），现在的页面做不到。
4. **design「验通」**：Codex 验证线程的删除现在由 `runcheck` 做（`idesessions.AppServer.Delete`），删除失败只记日志、不影响验证结果，可以写进 design。

## 需要主人在场才能走的部分

| 部分 | 为什么 | 建议的走法 |
| --- | --- | --- |
| 真机双击 `AgentRelay.app`（「从互联网下载」确认、「已添加后台项目」通知、默认浏览器打开引导页） | 走查不双击 .app、不注册登录项 | 用任务 21 的发布包，在一台干净的用户账号里解压、双击，按 README「第一次打开」对照截图；之后 `agentrelay status`、`doctor` |
| 登录项（「系统设置 → 通用 → 登录项」关掉再打开） | 不注册真实登录项 | 双击后在系统设置里关掉 AgentRelay，看欢迎页「后台运行」和 `doctor` 的提示和按钮，再打开 |
| 移到「应用程序」（管理员密码框、取消时移到 `~/Applications`、App Translocation） | 不移动应用 | 从「下载」里直接双击，点「帮我移过去」，分别试输入密码、点取消；`/Applications` 已有同名应用时看提示 |
| 文件夹授权弹窗（「桌面」「文稿」「下载」里的文件夹）和 iCloud 云盘里的文件夹 | 弹窗属于真实的 GUI 进程，devchat 只代答选择结果 | 选「文稿」里的文件夹，分别点「允许」「不允许」，看「后台运行时也能访问」和「打开系统设置」；再选一个 iCloud 里的文件夹看提示 |
| 真实 Lark（扫码新建、已有应用、事件订阅、发布）和钉钉（开发者权限、Stream、发布、可见范围） | 不连真实 Lark 和钉钉 | 按 `task-20-v4.md`「真机项」逐条走；同时在真实表单上试一次错的 App ID 格式 |
| 真实登录（`kiro-cli login`、`codex login`、「用 Kiro IDE 的登录」） | 会打开浏览器、会改 kiro-cli 的登录库 | 在一台没登录的 Mac 上点「在浏览器里登录 Kiro」，登录后回来点「我已登录，检查一下」；Codex 同样 |

## 命令和结果

全部在 worktree 根目录运行，长命令放后台，日志在 `dist/wt2/`。

| 命令 | 结果 |
| --- | --- |
| `go build ./... && go vet ./internal/setup/ && go test -count=1 ./internal/setup/`（核对第一段留下的 3 个改动） | 通过（`internal/setup` 32.9 秒），整理后提交为 `f4a5ded` |
| 每个修复的定向测试（`go test -count=1 -run '<新测试和相关测试>' ./internal/<包>/`） | 都通过，见各提交 |
| `go test -count=1 ./internal/card/ ./internal/scheduler/ ./internal/worktree/` | 全部 `ok` |
| `go test -count=1 ./internal/setup/...` | 全部 `ok` |
| `gofmt -l internal cmd` | 无输出 |
| `go vet ./...` | 退出码 0 |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` | 退出码 0 |
| `go test -count=1 ./...` 第一次（16:13，走查后台和 Chrome 开着，负载约 5） | 失败：`internal/control` 的 `TestPeerChecks`（5 个子测试：被拒的对端被处理了）、`internal/executor/codex` 的 `TestCancelReapsDetachedChildren`（分离的子进程还在）、`internal/relay` 的 `TestStopCancelsCurrent`；其余包 `ok`。这三个包本次没改，依赖里也没有本次改过的包 |
| 只跑这三个包 | 全部 `ok` |
| `go test -count=1 ./...` 第二次（16:21，同样条件） | `TestPeerChecks`、`TestCancelReapsDetachedChildren` 又失败，其余 `ok` |
| `go test -count=1 ./...` 第三次（16:27，后台和 Chrome 已停，负载约 7） | 退出码 0，39 个包 `ok`，没有 FAIL（`dist/wt2/final3.log`） |

前两次的失败只在走查后台和无头 Chrome 开着时出现，像是和它们的进程或负载有关，没有再查；如果以后在别的机器上复现，应当单独查这两个测试。

## 清理

- 停掉了自己起的进程：第二段的后台（最后一次 pid 24192，`stop` 后 `serve.log` 末尾 `END exit=0`）、`node driver.js` 和它的 Chrome（`quit`）；第一段留下的 `node driver.js`（pid 3199）在开头停掉。没有动本机的 `codex app-server` 守护进程，`thread/list` 和 `thread/delete` 用的是自己另起、用完即关的 `codex app-server`。
- 临时数据都留着没删：`/tmp/arw.bfW9DA`、`/tmp/arw2.8A5TQS`、`dist/walkthrough/`、`dist/wt2/`（被 `.gitignore` 忽略）。`dist/wt2/zz_debug_test.go.txt` 是调试用的测试副本，没进 `internal/`。
- 没有注册登录项、没有移动应用、没有双击 .app、没有连真实的 Lark 和钉钉、没有碰登录钥匙串、没有改 `~/.kiro` 和 `~/.codex` 的配置，没有运行 `kiro-cli login`、`codex login`。删掉的只有这次走查自己在 `~/.codex` 里留下的两条验证线程。
