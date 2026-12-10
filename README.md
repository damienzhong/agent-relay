# AgentRelay

在手机的 Lark 国际版或钉钉私聊里，给自己 Mac 上的 AI 助手（Kiro CLI 或 OpenAI Codex）派活。AI 直接在你选的文件夹里改文件、跑命令；推送、装依赖这类要紧的事先在私聊里问你；做完把结果发回手机。

![AgentRelay 的工作方式：手机派活，Mac 上的 AgentRelay 把关，AI 助手直接改你的文件夹，结果发回手机](docs/images/overview.svg)

## 准备

- Apple 芯片的 Mac，macOS 13 或更新。一台 Mac 给一个人用。
- 手机上装好 Lark 国际版或钉钉。钉钉需要组织给你开发者权限。
- 一个 Kiro 账号或 ChatGPT 账号。AgentRelay 用你自己的登录，不经手密码。
- 大约 15 分钟。

## 安装

1. 解压 `AgentRelay-macOS-arm64.zip`，把 `AgentRelay.app` 拖进「应用程序」。公司电脑上的安全软件按固定位置放行，放在「下载」里可能被拦下。
2. 双击打开。macOS 问「是从互联网下载的 App」时点「打开」；右上角出现「已添加后台项目」不用管，它让 AgentRelay 在后台一直接活。
3. 浏览器自动打开引导页，按下面 4 个阶段做完。中途关掉页面没关系，再双击应用会回到没做完的那一步。

### 1. 连接聊天工具

选 Lark 或钉钉，按页面在开放平台建好机器人。然后从手机私聊把页面上的验证码发给机器人，页面上点「是我」，机器人回一条欢迎语，就绑定好了。

<img src="docs/images/setup-1-bind.png" width="320" alt="手机私聊发验证码，机器人回复绑定好了">

### 2. 连接 AI 助手

选 Kiro 或 Codex。已经装好、登录好的会自动标出来；没登录的，按页面在浏览器里登录一次。

<img src="docs/images/setup-2-assistant.png" width="720" alt="引导页：选 AI 助手">

### 3. 选工作文件夹

选一个让 AI 干活的文件夹，项目、文档、资料都行。**AI 的改动直接写进这个文件夹**，没有副本，也不能一键撤回；git 仓库建议先提交手头的改动。选完看一眼「AI 能做什么」，再「试跑一次」，确认登录有效、安全限制生效。

<img src="docs/images/setup-3-folder.png" width="560" alt="引导页：选好的文件夹和检查结果">

### 4. 试一下

把页面上的「验通 XXXX」从手机发给机器人。卡片变成「已验通」（Lark 上再点一次「收到了」），回页面点「看到了」，就可以接活了。

<img src="docs/images/setup-4-verify.png" width="320" alt="手机上的验通卡片">

以后再双击应用，打开的是「已配置」页面：换 AI 助手、添加文件夹、暂停接单都在这里。

<img src="docs/images/configured.png" width="720" alt="已配置页面：线路、接单开关、Kiro 和 Codex 各自的工作区">

## 在手机上用

直接说要做什么，比如「修一下登录页的报错，跑一遍测试」。机器人回一张任务卡片，原地从「正在做」变成「做完了」。遇到要紧的事，另发一张确认卡片，你点「同意」才做，30 分钟没回就当不同意。

<img src="docs/images/phone-confirm.png" width="320" alt="任务卡片等你确认，确认卡片写明要把哪个分支推到哪里"> <img src="docs/images/phone-done.png" width="320" alt="做完了的卡片：AI 的回复、改了哪些文件、分支和代为推送的结果">

做完的卡片写 AI 的回复、改了哪些文件；git 仓库另写当前分支，推送和开 PR 由 AgentRelay 代你执行，结果也写在卡片上。

| 说法 | 作用 |
| --- | --- |
| 直接发消息 | 默认接着当前这件事做；长按某张卡片回复，接着那一件做 |
| `/new 内容` | 开一件新的事 |
| `停止` | 停下最近一件，已做的改动留在文件夹里 |
| `/ws` | 看有哪些工作区，`/ws 编号` 换一个 |
| `帮助` | 列出所有说法 |

完整的说法表见 [详细说明](docs/user-guide.md#手机上的说法)。

## AI 能做什么

AI 的每个动作，AgentRelay 先判定再放行，AI 的命令还跑在 macOS 沙箱里。你点了「同意」的动作也照样受沙箱约束。

<img src="docs/images/rules.png" width="640" alt="三类：直接做、先问你、不做">

完整规则和已知边界见 [详细说明](docs/user-guide.md#ai-能做什么)。

## 出问题时

在「终端」里运行：

```
/Applications/AgentRelay.app/Contents/MacOS/agentrelay doctor
```

它逐项检查后台、线路、AI 助手、文件夹和权限，并写出怎么办。手机上看到「需要你回到电脑前」时，双击 AgentRelay，按页面提示处理。Lark 上发了消息或点了按钮没反应时，先确认没有别的程序（例如以前的桥接）连着同一个 Lark 应用：Lark 只把消息发给其中一个。安全软件拦下或隔离了应用时，把 [安全团队放行说明](docs/EDR-allowlist.md) 发给公司安全团队，不要自己重装绕过。

## 更多

- [详细说明](docs/user-guide.md)：工作区、确认规则、沙箱、代为推送、停止、诊断、卸载
- [安全团队放行说明](docs/EDR-allowlist.md)
- [开发者](docs/development.md)：构建、打包、测试
