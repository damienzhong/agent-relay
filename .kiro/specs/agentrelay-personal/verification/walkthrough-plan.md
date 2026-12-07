# 引导页走查说明（任务 20 准备，供主会话用无头 Chrome 截图）

用 `serve --foreground --dev` 起一个只属于这次走查的后台：数据目录在 `/tmp` 下，真实的 Lark 和钉钉不连接，由本机模拟渠道（devchat）扮演手机和聊天工具；选文件夹等窗口请求由 devchat 的接口代答，通知只写进日志。执行器是真的（本机的 kiro-cli 3.8.2、codex-cli 0.174.0），「试跑一次」会真实运行一次。

## 0. 准备（终端，全部在 worktree 根目录运行）

```sh
W=/tmp/ar-walk; mkdir -p $W/bin
go build -o $W/bin/agentrelay ./cmd/agentrelay
# 合成工作区：一个 git 仓库（带本地 bare 远端）和一个普通文件夹
git init -q -b main $W/repo && printf '1\n' > $W/repo/a.txt && git -C $W/repo add a.txt \
  && git -C $W/repo -c user.name=walk -c user.email=walk@example.invalid commit -qm init
git init -q --bare $W/remote.git && git -C $W/repo remote add origin $W/remote.git && git -C $W/repo push -q origin main
mkdir -p $W/notes && printf '第一版\n' > $W/notes/周报.md
# 后台：日志写文件，末尾的 END 是结束标记
( $W/bin/agentrelay serve --foreground --dev --data-dir $W/data > $W/serve.log 2>&1; echo END >> $W/serve.log ) &
```

- 等 `$W/serve.log` 出现 `app: running`，再取 devchat 地址：`DEV=$(sed -n 's/.*devchat (the local simulated channel) at //p' $W/serve.log | tail -1)`；也可以 `$W/bin/agentrelay status --data-dir $W/data`，输出里有「模拟渠道：http://127.0.0.1:<端口>」。
- 下面的 `post` 是 `curl -s -X POST -H 'Content-Type: application/json' "$DEV$1" -d "$2"`。devchat 只接受 `Host` 为它自己的地址、没有 `Origin` 头、JSON 请求体的请求，浏览器里的页面驱动不了它。

## 1. 拿票据打开引导页

```sh
$W/bin/agentrelay setup --no-open --data-dir $W/data   # 打印 http://127.0.0.1:<端口>/setup#<票据>
```

票据 2 分钟内有效、只能用一次；无头 Chrome 打开这个地址后，页面立刻把票据换成会话 cookie 并清掉 `#` 后面的部分。截图过期或换浏览器上下文时重新运行这条命令拿新票据（页面会从最早没通过的一步继续）。

## 2. 逐步走查

| 步 | 页面上点什么 | 终端里代答什么 | 期望看到 |
| --- | --- | --- | --- |
| 欢迎页 | 「开始」 | — | 欢迎页说明；`w-move`（放到「应用程序」）直接通过：devchat 报告应用在 `/Applications`；`w-bg`（后台运行）点「检查后台运行」通过：登录项报告 enabled。要看「没在应用程序」或「后台被关掉」的样子：`post /api/gui/app '{"in_applications":false}'`、`post /api/gui/app '{"login_item":"requires_approval"}'`，再点检查 |
| 选聊天工具 | 「模拟 Lark」（或「模拟钉钉」） | — | 两个选项都带「开发」「不出本机」标签；真实渠道不出现 |
| 本机模拟渠道 | 「检查一下」 | — | 一项「模拟渠道的接口在运行」通过，详细信息里是 devchat 地址 |
| 发验证码 | 先截图看到「验证 XXXX-XX」，再「我已发送，检查一下」 | `post /api/send '{"channel":"lark","text":"验证 XXXX-XX"}'`（验证码也可以从 `GET $DEV/api/state` 的 `styles.lark.setup.code` 读） | 候选：收到的时间、单聊、发送人末 6 位 `_owner`；点「是我」后 `GET $DEV/api/messages` 里出现一条欢迎语。反例：`"sender":"someone"` 发同一个码，检查项失败为 `other_sender` |
| 选 AI 助手 | 选 Kiro 或 Codex；「重新检测」 | — | 检测到官方位置的 CLI 和版本（3.8.2 / 0.174.0，已验证）；没装的那个显示没找到和「我自己装」 |
| 登录 | 「我已登录，检查一下」 | 本机已登录时直接通过；没登录时页面的登录按钮会在伪终端里运行官方 login 并打开浏览器（无头走查跳过这一步，改在终端里先登录） | 登录项通过，Note 写账号类型 |
| 选模型 | Kiro：选模型和 effort（可留默认）；Codex 只有默认 | — | 模型列表来自 `kiro-cli chat --list-models` |
| 选文件夹 | 「选文件夹」 | 页面等面板时：`post /api/gui '{"path":"/tmp/ar-walk/repo"}'`（也可以在点按钮之前先发，devchat 会留给下一个面板）；取消：`'{"cancel":true}'` | 分析结果：git 仓库、默认分支 main、后台能读写；再选一次 `/tmp/ar-walk/notes` 得到普通文件夹、文件数和大小 |
| AI 能做什么 | 「授权这个文件夹」 | — | 规则说明 |
| 试跑一次 | 「试跑一次」 | — | 真实运行一次（1–3 分钟），各项：Kiro 为版本、钩子自检、登录、engine v3、沙箱 active、guard 判定请求；Codex 为版本、config/read、登录、thread/start 沙箱、requestApproval。Codex 留下的线程按 design 用 thread/delete 删 |
| 试一下 | 先截图看到「验通 XXXX」 | `post /api/send '{"channel":"lark","text":"验通 XXXX"}'`；等页面显示前三项通过后，找验通卡片：`GET $DEV/api/messages` 里 `card.title` 以「验通」开头的那条，`post /api/click '{"channel":"lark","message_id":"<它的 id>","button":"收到了"}'` | 依次出现「收到你的消息（身份匹配）」「卡片已发出」「卡片已更新」「按钮回调已收到」；卡片变成「已验通」；本人点「看到了」后线路生效。模拟钉钉没有按钮，前三项通过即可 |
| 完成 / 已配置 | 「去「已配置」页面」 | — | 线路「模拟 Lark → Kiro：可以接单」；工作区列表、接单开关、模型、通知私聊、可选功能（IDE 完成推送开启前列出要写的钩子文件，「确认写入并开启」才写） |

通知（等待类检查状态变化时）不会弹 macOS 通知，写在 `$W/serve.log` 里，形如 `devchat gui: notify: <标题>｜<正文>（<步骤>）`；走查时 `grep 'devchat gui' $W/serve.log` 核对。

## 3. 配置完以后试一个任务（可选）

```sh
post /api/send '{"channel":"lark","text":"把 a.txt 的内容改成 2"}'
curl -s "$DEV/api/messages?channel=lark"      # 任务卡片「正在做」→「做完了」，带分支 ar/1/...、提交数、合并命令
```

确认卡片用 `post /api/click`（按钮「同意」「不同意」）；模拟钉钉用引用回复：`post /api/send '{"channel":"dingtalk","text":"同意","quote":"<确认卡片的 id>"}'` 或文本「同意 #1」。

## 4. 收尾

```sh
$W/bin/agentrelay stop --data-dir $W/data      # 先停接单，再停运行中的任务；日志末尾出现 END
cd /tmp && rm -r ar-walk                       # 用相对路径删
```

## 注意

- 只在 `--foreground --dev` 下有 devchat；不带 `--dev` 时引导页显示真实的 Lark（钉钉合并后也会出现），选文件夹等请求发给 `AgentRelay.app` 的窗口进程，开发构建不在应用包里时页面会提示「窗口进程没在运行」。
- 这个后台和正式后台的数据目录不同，`control.sock` 也不同；不要用默认数据目录跑 `--dev`。
- devchat 的消息存在 `$W/data/devchat.json`，后台重启后仍在，已发的卡片能继续更新。
