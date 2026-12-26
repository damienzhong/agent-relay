"use strict";
// Widgets of the setup page. Every string from the server goes through
// esc(); `backticks` in texts become <code>. No inline styles or handlers:
// the page's CSP allows neither.
(function () {
  const esc = (s) => String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const rich = (s) => esc(s).replace(/`([^`]+)`/g, "<code>$1</code>");
  const host = (u) => { try { return new URL(u).host; } catch (e) { return u; } };
  const req = (o) => esc(JSON.stringify(o));
  const MAC = (ic, title, text, btns, pri) => `<div class="mac"><div class="ic">${ic}</div><b>${esc(title)}</b>${esc(text)}${btns.length ? `<div class="bt">${btns.map((b) => `<span class="${b === pri ? "p" : ""}">${esc(b)}</span>`).join("")}</div>` : ""}</div>`;
  const SYS = (lead, mac) => `<div class="sysd">${mac}<div><b class="sys-t">接下来 macOS 会弹出这样一个窗口</b>${lead}</div></div>`;
  // codeBox is a code the owner sends from the phone: the code alone (no word
  // in front of it) and a copy button that copies exactly that.
  const codeBox = (t) => `<div class="big-code"><span class="cd">${esc(t)}</span><button class="b pri" data-a="copy" data-text="${esc(t)}">复制</button></div>`;
  const cp = (t) => `<span class="cp">${esc(t)}<button data-a="copy" data-text="${esc(t)}">复制</button></span>`;
  const pill = (t, k) => `<span class="pill ${k || ""}">${esc(t)}</span>`;
  const opt = (id, on, icon, cls, title, desc, tags, rec) => `<div class="oc ${on ? "on" : ""}" data-a="choose:${esc(id)}">${rec ? `<span class="pill ok rec">${esc(rec)}</span>` : ""}<div class="ot"><span class="oi ${esc(cls)}">${esc(icon)}</span>${esc(title)}</div><p>${esc(desc)}</p><div class="tags">${(tags || []).map((t) => pill(t)).join("")}</div></div>`;
  const kindText = (k) => (k === "git" ? "git 仓库" : "普通文件夹");
  const bytes = (n) => (n >= 1e9 ? (n / 1e9).toFixed(1) + " GB" : n >= 1e6 ? (n / 1e6).toFixed(1) + " MB" : n >= 1e3 ? (n / 1e3).toFixed(1) + " KB" : n + " 字节");

  function welcome() {
    return `<div class="tier"><div><b>1 · 连接聊天工具</b>Lark 扫一次码，或在钉钉里建一个机器人</div><div><b>2 · 连接 AI 助手</b>安装 Kiro、Codex 或 Claude Code，用你的账号登录</div><div><b>3 · 选工作文件夹 → 4 · 试一下</b>选一个文件夹，从手机发一条验证消息</div></div>
<details class="adv"><summary>你的数据会去哪</summary><ul><li>任务内容和 AI 需要看的文件，发给你选的 AI 服务（Kiro、OpenAI 或 Anthropic）</li><li>Lark 或钉钉会保存私聊记录和结果摘要</li><li>机器人的密钥存在这台 Mac 上 AgentRelay 的数据目录里，只有你能读，完整记录只留在本机</li></ul></details>`;
  }

  function executors(s) {
    const d = s.data || {};
    const meta = { kiro: ["K", "用 Kiro 账号登录，支持 Google、GitHub 等方式。"], codex: ["C", "用 ChatGPT 账号登录。"], claude: ["C", "用 Claude 账号登录（Pro、Max、Team 或 Enterprise）。"] };
    return `<div class="opts">${(d.executors || []).map((e) => {
      const tags = [];
      if (e.ready) tags.push("本机已装好并登录");
      else if (e.found && e.found.verified) tags.push("已装好，还没登录");
      else if (e.found) tags.push("装的版本不能用");
      else tags.push(s.running ? "正在检测…" : "本机没装");
      return opt(e.executor, d.chosen === e.executor, meta[e.executor][0], e.executor, e.name, meta[e.executor][1], tags, e.ready ? "已检测到" : "");
    }).join("")}</div>`;
  }

  function install(s) {
    const d = s.data || {};
    const found = (d.found || []).map((f) => `<li><code>${esc(f.real_path)}</code> ${f.version ? esc(f.version) : "读不出版本"}${f.verified ? " ✓" : ""}</li>`).join("");
    return `<div class="small muted">需要 ${esc(d.name)} ${esc(d.version)} 或更新的版本。${d.offered ? "一键安装装在 AgentRelay 自己的目录，不改 PATH，不改 shell 配置。" : ""}</div>${found ? `<details class="adv"><summary>找到的程序</summary><ul>${found}</ul></details>` : ""}${d.installing ? `<div class="pend"><span class="spin"></span>&nbsp; 正在下载并安装…</div>` : ""}`;
  }

  function login(s) {
    const d = s.data || {};
    let h = "";
    if (d.login && d.login.started && d.login.running) h += `<div class="opened">已打开浏览器，登录后回来点「我已登录，检查一下」。</div>`;
    else if (d.login && d.login.started && d.login.exit > 0) h += `<div class="fix"><b>登录程序提前退出了</b>再点一次登录按钮；还是不行，点「复制诊断信息」。</div>`;
    if (d.ide && d.ide.present) {
      h += d.ide.enabled
        ? `<div class="chk soft"><div class="ct"><span>正在用 Kiro IDE 的登录</span></div><div class="small">每次开工前，AgentRelay 把 Kiro IDE 的登录同步给 kiro-cli（先备份，不覆盖更新的登录，不输出令牌）。</div><div class="btnrow"><button class="b" data-a="act:ide_off">改用浏览器登录</button></div></div>`
        : `<div class="chk soft"><div class="ct"><span>或者，直接用 Kiro IDE 的登录</span></div><div class="small">这台 Mac 上有 Kiro IDE 的登录。用它的话，不用再登录一次。</div><div class="btnrow"><button class="b" data-a="act:use_ide">用 Kiro IDE 的登录</button></div></div>`;
    }
    return h;
  }

  function model(s) {
    const d = s.data || {};
    let h = "";
    if (d.executor === "kiro") {
      const ms = d.models || [];
      h += `<div class="fld-row"><div class="fld"><label>模型</label><select id="m-model"><option value="">默认（推荐）</option>${ms.map((m) => `<option value="${esc(m.id)}" ${m.id === d.model ? "selected" : ""}>${esc(m.name)}</option>`).join("")}</select>${s.running ? "<small>正在取模型列表…</small>" : ""}</div>
<div class="fld"><label>effort</label><select id="m-effort"><option value="">默认</option>${(d.efforts || []).map((e) => `<option value="${esc(e)}" ${e === d.effort ? "selected" : ""}>${esc(e)}</option>`).join("")}</select><small>所选模型不支持时，试跑会告诉你，并改回默认</small></div></div>`;
    } else {
      h += `<div class="fld"><label>模型</label><select disabled><option>默认（推荐）</option></select></div>`;
    }
    return h + `<div class="good">${rich(d.habits)}</div>`;
  }

  function folderCard(f, ctx) {
    if (!f) return "";
    const n = ctx === "cfg" ? "c" : "f";
    let h = `<div class="folder"><span class="fic"></span><div class="grow"><b>${esc(f.name)}</b><div class="small muted mono">${esc(f.path)}</div><div class="small">${esc(kindText(f.detected))}${f.detected === "git" && f.default_branch ? ` · 默认分支 ${esc(f.default_branch)}` : ""}</div></div></div>`;
    h += `<div class="banner">AI 的改动直接写进这个文件夹，没有副本，也不能一键撤回。${f.detected === "git" ? "AI 在当前检出的分支上改，可以提交到这个分支；建议先提交手头的改动。" : ""}同一个文件夹上的几个任务同时改同一个文件时，后写的会覆盖先写的。</div>`;
    if (f.duplicate) h += `<div class="fix"><b>这个文件夹已经在 ${({ kiro: "Kiro", codex: "Codex", claude: "Claude Code" })[f.executor] || "Kiro"} 的工作区里了</b>换一个文件夹。</div>`;
    if (f.icloud) h += `<div class="banner">这个文件夹在 iCloud 云盘里。只在云端、没下载到这台 Mac 的文件，AI 可能看不到；同步中的改动可能和 AI 的改动冲突。</div>`;
    if (f.git_missing) h += `<div class="small muted">这是一个 git 仓库，但这台 Mac 上没有可用的 git，按普通文件夹处理：推送和开 PR 不做。</div>`;
    if (f.detected === "git") {
      if (!f.default_branch) h += `<div class="fld"><label>默认分支（本地同时有或都没有 main、master，请选一个）</label><select id="${n}-branch">${(f.branches || []).map((b) => `<option>${esc(b)}</option>`).join("")}</select></div>`;
    }
    if (!f.into) h += `<div class="fld"><label>工作区的名字${f.name_taken ? "（已经有一个同名的工作区，换个名字）" : ""}</label><input id="${n}-name" value="${esc(f.name)}" maxlength="64"></div>`;
    const ok = f.result && !(f.result.items || []).some((i) => i.status === "fail") && !f.duplicate;
    if (ok) h += `<div class="btnrow"><button class="b pri" data-a="${ctx === "cfg" ? "cfgadd" : "act:add"}">${f.into ? "加进这个工作区" : "用这个文件夹"}</button><button class="b" data-a="${ctx === "cfg" ? "cfgpick" : "act:pick"}">换一个</button><button class="b link" data-a="${ctx === "cfg" ? "cfgcancel" : "act:cancel"}">取消</button></div>`;
    return h;
  }

  function folder(s) {
    const d = s.data || {};
    let h = "";
    if (!d.folder && d.no_window) {
      h += `<div class="fld"><label>文件夹的完整路径</label><input id="f-path" placeholder="例如 /Users/你/项目" size="40"></div>`;
    } else if (!d.folder) {
      h += SYS("文件夹在「桌面」「文稿」「下载」里时，macOS 会问一次。请点<b>「允许」</b>。点了「不允许」，AI 就看不到这个文件夹。", MAC("📁", "“AgentRelay”想访问“文稿”文件夹中的文件。", "", ["不允许", "允许"], "允许"));
    } else {
      h += folderCard(d.folder, "wizard");
    }
    if (d.name) h += `<div class="small muted">这个文件夹给 ${esc(d.name)} 用。Kiro 和 Codex 的工作区分开配置，以后换 AI 助手时再给它添加。</div>`;
    if ((d.workspaces || []).length) h += `<div class="good">已添加：${d.workspaces.map((w) => esc(w.name) + "（" + w.folders.map((f) => kindText(f.kind)).join("、") + "）").join("、")}。以后可以在「已配置」页面再添加、改名或移除。</div>`;
    return h;
  }

  function rules(s, st) {
    const acked = (s.data && s.data.acked) || st.local.ack;
    return `<div class="tier"><div class="t1"><b>直接做</b><ul><li>看文件、改文件、新建和删除文件（直接在这个文件夹里）</li><li>运行文件夹里自带的检查，比如程序的测试</li><li>git 仓库：在当前分支上提交</li></ul></div><div class="t2"><b>先问你</b><ul><li>推送和开 PR（同意后由 AgentRelay 代为执行）</li><li>丢掉没提交的改动、改写提交历史、切换分支</li><li>丢掉别的仓库里没提交的改动</li><li>删掉这个文件夹本身或包含它的上级文件夹</li><li>安装新的软件组件</li><li>上传到网上、发布，连服务器</li><li>改这个文件夹以外的文件</li></ul></div><div class="t3"><b>不做</b><ul><li>读写密码、密钥、登录信息</li><li>改 AgentRelay 自己的设置和规则，以及文件夹里的 .kiro、.codex 和 git 配置、钩子</li><li>推送到默认分支</li><li>关掉安全限制</li></ul></div></div>
<label class="switch"><input type="checkbox" data-a="local:ack" ${acked ? "checked" : ""}> 我知道了。只有我本人发的消息会被处理，确认只认第一次点击。</label>`;
  }

  function runcheck(s) {
    const d = s.data || {};
    const ks = d.kinds || [];
    if (!ks.length) return "";
    const state = { passed: "已通过", failed: "没通过", unverified: "还没试跑" };
    return `<div class="chk"><div class="ct"><span>要试跑的文件夹类型</span></div>${ks.map((k) => `<div class="ci ${k.state === "passed" ? "ok" : k.state === "failed" ? "bad" : "wait"}"><span class="ic">${k.state === "passed" ? "✓" : k.state === "failed" ? "✗" : "○"}</span><div>${esc(k.label)}<small>${esc(state[k.state] || k.state)}</small></div></div>`).join("")}</div>`;
  }

  function verify(s) {
    const d = s.data || {};
    if (!d.challenge) return "";
    let h = `${codeBox(d.challenge.text)}<div class="btnrow">${d.challenge.hint ? `<span class="small muted">${esc(d.challenge.hint)}</span>` : ""}<button class="b link" data-a="act:restart">换一条</button></div>`;
    if (d.ask_seen) {
      h += `<div class="chk who"><div class="ct">看一眼手机</div><div>手机上的卡片变成「已验通」了吗？</div><div class="btnrow"><button class="b pri" data-a="act:seen">看到了</button><button class="b" data-a="act:not_seen">没看到</button></div>${d.not_seen ? `<div class="fix"><b>我们这边显示卡片已经更新了</b>下拉刷新一下聊天。还是没有的话，点「复制诊断信息」发给帮你安装的人。</div>` : ""}</div>`;
    }
    return h;
  }

  function done(s) {
    const d = s.data || {};
    const l = d.line;
    return `<div class="chk">${l ? `<div class="ci ok"><span class="ic">✓</span><div>${esc(l.channel_name)} → ${esc(l.executor_name)}<small>已绑定本人，正在接任务</small></div></div>` : ""}${(d.workspaces || []).map((w) => `<div class="ci ok"><span class="ic">✓</span><div>工作区 ${esc(w.name)}<small>${w.folders.some((f) => f.kind === "git") ? "AI 直接在当前分支上改，推送和开 PR 先问你" : "AI 直接改这个文件夹里的文件"}</small></div></div>`).join("")}</div>
<div class="btnrow"><button class="b pri lg" data-a="act:finish">去「已配置」页面</button></div>`;
  }

  function channel(s) {
    const d = s.data || {};
    let h = "";
    const pd = s.widget === "bind" && d.candidate ? d.step || {} : d;
    if (pd.code) h += `${codeBox(pd.code)}${pd.hint ? `<div class="btnrow"><span class="small muted">${esc(pd.hint)}</span></div>` : ""}`;
    if (pd.image) h += `<div class="qrbox"><img alt="二维码" src="${esc(pd.image)}"><div class="small">${pd.title ? `<b>${esc(pd.title)}</b><br>` : ""}${pd.expires ? esc(pd.expires) + "<br>" : ""}${pd.url ? `手机不在身边？${cp(pd.url)}` : ""}</div></div>`;
    if (s.widget === "bind" && d.candidate) {
      h += `<div class="chk who"><div class="ct">这是你吗？</div><div>${esc(d.candidate.summary)}</div>${d.candidate.details ? `<details class="adv"><summary>详细信息</summary>${esc(d.candidate.details)}</details>` : ""}<div class="small muted">确认后，只有这个账号发的消息会被处理。不是你就点「不是我」，验证码会作废。</div><div class="btnrow"><button class="b pri" data-a="act:yes">是我</button><button class="b" data-a="act:no">不是我</button></div></div>`;
    }
    return h;
  }

  function widget(s, v, st) {
    switch (s.widget) {
      case "welcome": return welcome();
      case "move": return s.skipped ? "" : SYS((s.data && !s.data.admin) ? "你的账号不是管理员，macOS 会要<b>管理员</b>的用户名和密码。没有的话，请管理员来输，或者点「先不移，继续」。" : "如果 macOS 要求输入密码，输入你登录这台 Mac 用的密码。不要求的话就直接移好了。", MAC("🔒", "AgentRelay 想要进行更改。", "输入密码以允许此操作。", ["取消", "好"], "好"));
      case "bg": return s.result ? "" : SYS("这个通知不需要你做选择，只是告诉你 AgentRelay 会在后台运行。不用点它，它会自己消失。", MAC("⚙️", "已添加后台项目", "“AgentRelay”添加了可在后台运行的项目。你可以在“登录项”设置中管理。", [], ""));
      case "channels": return `<div class="opts">${((s.data && s.data.choices) || []).map((c) => opt(c.id, c.on, c.icon, c.color, c.title, c.desc, c.tags, c.rec)).join("")}</div>`;
      case "executors": return executors(s);
      case "install": return install(s);
      case "login": return login(s);
      case "model": return model(s);
      case "folder": return folder(s);
      case "rules": return rules(s, st);
      case "runcheck": return runcheck(s);
      case "verify": return verify(s);
      case "done": return done(s);
      default: return channel(s);
    }
  }

  function form(s) {
    return (s.form || []).map((f) => `<div class="fld"><label>${esc(f.label)}</label><input data-field="${esc(f.name)}" ${f.secret ? 'type="password" autocomplete="off"' : ""} placeholder="${esc(f.placeholder || (f.saved ? "已保存 " + f.saved : ""))}">${f.saved ? `<span class="saved">已保存 ${esc(f.saved)}</span>` : ""}</div>`).join("") +
      `<div class="small muted">🔒 密钥只保存在这台 Mac 上 AgentRelay 的数据目录里（只有你能读，AI 读不到），页面上不会再显示，只显示末 4 位。</div><div class="btnrow"><button class="b pri" data-a="save">保存</button></div>`;
  }

  // configItem says in words what one Kiro hook or MCP file of a folder
  // does and when it runs, for owners who never heard of either: the
  // author's own description (the list says it is theirs: a file can claim
  // anything), when it runs from the trigger, and the raw commands folded
  // under 「技术细节」. A file that says nothing says so.
  const triggers = {
    UserPromptSubmit: "你每次发消息时", promptSubmit: "你每次发消息时", PreToolUse: "AI 每次动手之前", PostToolUse: "AI 每次动手之后",
    Stop: "AI 每次做完时", AgentStop: "AI 每次做完时", agentStop: "AI 每次做完时", AgentSpawn: "每次开始干活时", SessionStart: "每次开始干活时",
    PostFileSave: "保存文件时", fileEdited: "改文件时", fileCreated: "新建文件时", fileDeleted: "删除文件时", userTriggered: "你手动点它时",
  };
  const tools = [[/read|fs_read/, "读文件"], [/write|fs_write/, "写文件"], [/bash|shell|execute/, "运行命令"]];
  function whenText(h) {
    const base = triggers[h.trigger] || (h.trigger ? `在「${h.trigger}」时` : "");
    const m = h.matcher || "";
    if (/^(PreToolUse|PostToolUse)$/.test(h.trigger) && m && m !== "*") {
      const what = tools.filter(([re]) => re.test(m)).map(([, w]) => w);
      if (what.length) return `AI 每次${what.join("、")}${h.trigger === "PreToolUse" ? "之前" : "之后"}`;
    }
    const exts = (m.match(/\.\w+/g) || []).map((x) => x.replace(/^\\/, ""));
    if (/file|File/.test(h.trigger) && exts.length) return base.replace("文件时", ` ${exts.join("、")} 文件时`);
    return base;
  }
  function configItem(f) {
    const tech = `<details class="tech"><summary>技术细节</summary><small>${esc(f.rel)}</small>${(f.commands || []).map((c) => `<code>${esc(c)}</code>`).join("")}</details>`;
    if (f.problem) return `<b>${esc(f.rel)}</b><small>AgentRelay 看不了它的内容（${esc(f.problem.replace(/，不能放行$/, ""))}），不能允许。</small>`;
    if ((f.servers || []).length) return `<b>给 Kiro 接的外部工具：${f.servers.map(esc).join("、")}</b><small>AI 需要时会启动${f.servers.length > 1 ? "它们" : "它"}。</small>${tech}`;
    const hooks = f.hooks || [], file = f.rel.replace(/^\.kiro\/(hooks|settings)\//, "").replace(/\.json$/, "");
    if (!hooks.length) return `<b>${esc(file)}</b><small class="w">文件里没写它是做什么的，不确定就别允许。</small>${tech}`;
    return hooks.map((h) => {
      // The first sentence, without the parts in brackets (paths, defaults).
      const said = (h.description || "").split(/(?<=[。！？!?])/)[0].replace(/（[^）]*）|\([^)]*\)/g, "").trim();
      const when = whenText(h);
      return `<b>${esc(said || h.name || file)}</b>${when ? `<small>什么时候运行：${esc(when)}</small>` : ""}${said ? "" : `<small class="w">文件里没写它是做什么的，不确定就别允许。</small>`}`;
    }).join("") + tech;
  }
  window.ARW = { esc, rich, host, req, MAC, SYS, cp, pill, kindText, bytes, widget, form, folderCard, configItem };

  // 按钮防重复点击: a quick second click on the same button (a double
  // click, or the same button drawn anew within half a second) is dropped
  // before any page's handler sees it; and while a POST is on its way, the
  // same POST again (same address, same body) gets the first one's answer
  // instead of being sent twice.
  let lastKey = "", lastAt = 0;
  const keyOf = (b) => [b.tagName, b.dataset.a || "", b.dataset.team || "", b.dataset.c || "", b.dataset.req || "", b.id || "", b.textContent.trim().slice(0, 40)].join("|");
  document.addEventListener("click", (e) => {
    const b = e.target.closest && e.target.closest("button,a[data-a]");
    if (!b || b.closest("[data-repeat]")) return;
    const now = Date.now(), key = keyOf(b);
    if (e.detail > 1 || (key === lastKey && now - lastAt < 500)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      return;
    }
    lastKey = key; lastAt = now;
  }, true);
  const send = window.fetch.bind(window), flying = new Map();
  window.fetch = (url, opts) => {
    if (!opts || String(opts.method || "GET").toUpperCase() !== "POST" || typeof opts.body !== "string") return send(url, opts);
    const key = String(url) + "\n" + opts.body;
    let p = flying.get(key);
    if (!p) {
      p = send(url, opts);
      flying.set(key, p);
      const done = () => { if (flying.get(key) === p) flying.delete(key); };
      p.then(done, done);
    }
    return p.then((r) => r.clone());
  };
})();
