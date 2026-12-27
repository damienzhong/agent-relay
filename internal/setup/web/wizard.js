"use strict";
// The setup wizard's three screens, the simple version
// (prototypes/onboarding-s1-simple.html and onboarding-s23-simple.html):
// 确认 → 连上 Lark / 钉钉 → 发消息试试. One question per screen, little
// text: what is fine shrinks to one line, what needs the owner is one row
// with one button, and only then. Data driven like the rest of the page:
// the server owns the steps and their results; this file only draws them
// and posts the owner's choices. No inline styles or handlers (CSP).
(function () {
  const W = window.ARW;
  const { esc, rich } = W;
  const Z = { st: null, act: null, send: null, render: null, reload: null };
  const order = ["env", "chat", "try"];
  const L = () => Z.st.local.z || (Z.st.local.z = { open: "", started: {}, how: {} });

  const steps = (v) => (v.stages || []).flatMap((g) => g.steps || []);
  const find = (v, key) => steps(v).find((s) => s.key === key);
  const stageOf = (v, key) => { const s = find(v, key); return s ? s.stage : "env"; };
  const stage = (v, id) => (v.stages || []).find((g) => g.id === id);
  const btn = (label, a, cls, extra) => `<button class="btn ${cls || ""}" data-a="z:${a}" ${extra || ""}>${esc(label)}</button>`;
  const link = (label, a, extra) => `<button class="link" data-a="z:${a}" ${extra || ""}>${esc(label)}</button>`;
  const ext = (label, url, cls) => `<a class="btn sm ${cls || ""}" href="${esc(url)}" target="_blank" rel="noopener noreferrer">${esc(label)}</a>`;
  const extLink = (label, url) => `<a class="link" href="${esc(url)}" target="_blank" rel="noopener noreferrer">${esc(label)}</a>`;
  const chip = (t) => `<button class="chip" data-a="copy" data-text="${esc(t)}">${esc(t)}</button>`;
  const spin = `<span class="spin"></span>`;
  const chatName = (id) => ({ lark: "Lark", dingtalk: "钉钉" }[id] || "聊天工具");
  const inChat = (id) => chatName(id) === "Lark" ? " Lark " : chatName(id);
  const chatFull = (id) => ({ lark: "Lark 国际版", dingtalk: "钉钉" }[id] || "");
  const execName = (id) => ({ kiro: "Kiro", codex: "OpenAI Codex", claude: "Claude Code" }[id] || "AI 助手");
  const H = (title, lead) => `<h1>${esc(title)}</h1>${lead ? `<p class="lead">${lead}</p>` : ""}`;
  const fixRow = (text, buttons, bad) => `<div class="fix ${bad ? "bad" : ""}"><span>${text}</span>${buttons || ""}</div>`;
  const note = (text, cls) => `<div class="note ${cls || ""}">${text}</div>`;

  function when(ms) {
    if (!ms) return "";
    const d = new Date(ms), now = new Date();
    const days = Math.floor((new Date(now.getFullYear(), now.getMonth(), now.getDate()) - new Date(d.getFullYear(), d.getMonth(), d.getDate())) / 864e5);
    if (days <= 0) return "今天";
    if (days === 1) return "昨天";
    if (days < 7) return days + " 天前";
    return `${d.getMonth() + 1} 月 ${d.getDate()} 日`;
  }
  const failed = (r) => r && (r.items || []).find((i) => i.status === "fail");
  const failures = (r) => (r && r.items ? r.items.filter((i) => i.status === "fail") : []);
  const passedR = (r) => r && (r.items || []).length && r.items.every((i) => ["pass", "recorded", "later"].includes(i.status));

  // fixButtons are a failure's buttons: open the page that fixes it, run
  // the fix, or go back to the screen it belongs to.
  function fixButtons(it, key) {
    const f = it.fix || {}, out = [];
    if (f.url) out.push(ext("去改", f.url));
    if (f.action) out.push(btn(f.button || "处理", "act", "sm", `data-step="${esc(key)}" data-v="${esc(f.action)}"`));
    if (f.jump) out.push(btn("回去改", "screen", "sm ghost", `data-v="${esc(stageOf(Z.st.view, f.jump))}"`));
    return out.join("");
  }
  // failRows are a result's failures, one row each; copyable commands go
  // under them.
  function failRows(r, key, bad) {
    return failures(r).map((it) => {
      const f = it.fix || {};
      const copy = (f.copy || []).length ? `<div class="copy">${f.copy.map(chip).join("")}</div>` : "";
      return fixRow(`<b>${esc(f.title || it.label)}</b>${f.text ? " " + esc(f.text) : ""}${copy}`, fixButtons(it, key), bad);
    }).join("");
  }

  function formHTML(s, values) {
    return (s.form || []).map((f) => `<label class="fld"><span>${esc(f.label)}</span><input data-zf="${esc(f.name)}" ${f.secret ? 'type="password" autocomplete="off"' : ""} placeholder="${esc(f.saved ? "已保存 " + f.saved : f.placeholder || "")}" value="${esc((values || {})[f.name] || "")}"></label>`).join("");
  }

  /* ---------- this Mac: the old banners as rows in the page ---------- */
  const bannerText = {
    moving: "正在把 AgentRelay 放进「应用程序」…",
    move_required: "先放进「应用程序」，重启电脑后才能接着接活",
    not_in_applications: "放进「应用程序」更稳妥，安全软件不容易拦",
  };
  function macRows(v) {
    return (v.banner || []).map((b) => {
      const main = b.button ? btn(b.button, "banner", "sm", `data-step="${esc(b.step)}" data-v="${esc(b.action || "")}"`) : "";
      const alt = b.alt ? link(b.alt, "banner", `data-step="${esc(b.step)}" data-v="${esc(b.alt_act || "")}"`) : "";
      const text = bannerText[b.code] || b.title;
      return fixRow((b.code === "moving" ? spin : "") + esc(text), main + alt, b.level === "bad");
    }).join("");
  }
  // macBlocks: a row that must be handled before 「下一步」.
  const macBlocks = (v) => (v.banner || []).some((b) => b.level === "bad" || b.code === "moving" || (b.button && b.code !== "not_in_applications"));

  /* ---------- screen 1: AI 在哪个文件夹干活？ ---------- */
  function envSel(d) { const z = L(); return { chat: z.chat || d.channel || "", exec: d.executor || "" }; }

  function folderPart(d) {
    const g = d.folder, z = L();
    const pickMore = d.no_window
      ? `<div class="pathin"><input id="z-path" placeholder="文件夹的完整路径，例如 /Users/你/项目">${btn("用这个", "pickpath", "sm ghost")}</div>`
      : link("选别的文件夹…", "pick");
    if (!g) return { html: `<div class="empty">还没选文件夹<div>${d.no_window ? "" : btn("选择文件夹…", "pick")}</div>${d.no_window ? pickMore : ""}</div>`, ok: false };
    if (g.pending) return { html: `<div class="sk"></div>`, ok: false };
    if ((g.projects || []).length) {
      const items = g.projects.map((p) => `<button class="proj" data-a="z:folder" data-v="${esc(p.path)}"><b>${esc(p.name)}</b><small>${p.source === "child_git" ? "git 仓库" : "普通文件夹"}${p.at ? " · " + esc(when(p.at)) : ""}</small></button>`).join("");
      return { html: `<div class="projs">${items}</div><div class="more">${pickMore}</div>`, ok: false, pick: true };
    }
    const info = g.info || {}, bad = failed(info.result);
    const git = info.detected === "git";
    const tag = info.detected ? `<span class="tag ${git ? "" : "w"}">${git ? "git 仓库" : "普通文件夹"}</span>` : "";
    const broken = g.broad || !!bad;
    let h = `<div class="folder ${broken ? "bad" : ""}"><span class="fi ${g.broad ? "home" : ""}"></span><div class="t"><b>${esc(g.name)}</b>${tag}<div class="path">${esc(g.path)}</div></div>${link("换一个", "toggle", 'data-v="folder"')}</div>`;
    if (z.open === "folder") {
      h += `<div class="dlg">${(d.folders || []).map((r) => `<button class="${r.path === g.path ? "sel" : ""}" data-a="z:folder" data-v="${esc(r.path)}"><b>${esc(r.name)}</b><small>${esc(when(r.at))}</small></button>`).join("")}<div class="dlgmore">${pickMore}</div></div>`;
    }
    if (g.broad) h += note("不能把整个主目录交给 AI，选一个具体的项目。", "bad");
    else if (bad) h += fixRow(`<b>${esc((bad.fix || {}).title || "这个文件夹用不了")}</b> ${esc((bad.fix || {}).text || "")}`, fixButtons(bad, "env"), true);
    else {
      if (!git && info.detected) h += note("不是 git 仓库：AI 改了的文件没法一键撤回。", "w");
      if (g.dirty > 0 && !z.dirtyOK) h += note(`有 ${g.dirty} 个文件还没提交，建议先提交再开始。${link("提交好了", "relook")} · ${link("不管它", "dirtyok")}`, "w");
      if (g.guarded && !g.added) h += note("macOS 会问一次能不能访问这个文件夹，点「允许」。", "w");
      if (info.icloud) h += note("在 iCloud 云盘里：没下载到这台 Mac 的文件，AI 看不到。");
      if (info.duplicate && !g.added) h += note("这个文件夹已经在别的工作区里了，换一个。", "bad");
      if (git && !info.default_branch && !g.added) h += `<label class="fld"><span>默认分支</span><select id="z-branch">${(info.branches || []).map((b) => `<option>${esc(b)}</option>`).join("")}</select></label>`;
      if ((g.config || []).length) h += configBox(g.config, "env", true);
    }
    return { html: h, ok: !broken && !(info.duplicate && !g.added) && !(g.config || []).length };
  }

  // configBox is the folder's Kiro hook and MCP files not let run yet, in
  // words for people who never heard of either: commands set up to run by
  // themselves while the AI works, outside AgentRelay's limits. Kiro does
  // not start in the folder until each is let run. where says whose list it
  // is (the first screen's folder or the third screen's workspace).
  function configBox(files, where, canSwitch) {
    const n = files.length, blocked = files.filter((f) => f.state === "blocked");
    const changed = files.some((f) => f.state === "changed");
    let h = `<div class="cfgbox"><b>${changed && n === 1 ? "这个文件夹里给 Kiro 配的自动运行的命令改过了" : `这个文件夹里给 Kiro 配了 ${n} 个自动运行的命令`}</b>`;
    h += `<p>AI 干活时，${n > 1 ? "它们" : "它"}会自己运行，不受 AgentRelay 的安全限制。是你自己配的、确认没问题，就点「允许」；不确定的话，换一个文件夹。下面的说明是配置的人写在文件里的。</p>`;
    h += `<ul>${files.map((f) => `<li>${W.configItem(f)}${(f.refs || []).length ? `<small class="w">它会用到这个文件夹里的 ${f.refs.map(esc).join("、")}。AI 能改这些文件，等于能借它运行任何命令。</small>` : ""}</li>`).join("")}</ul>`;
    const acts = [];
    if (!blocked.length) acts.push(btn(n > 1 ? "都允许" : "允许", "trustall", "sm", `data-v="${where}"`));
    if (canSwitch) acts.push(link("换一个文件夹", "toggle", 'data-v="folder"'));
    if (blocked.length) h += `<p class="bad">有 ${blocked.length} 个 AgentRelay 看不了内容，不能允许，Kiro 用不了这个文件夹。换一个文件夹，或者改用 Codex。</p>`;
    return h + `<div class="row">${acts.join("")}</div></div>`;
  }

  // mark is the official mark of a chat app or AI helper (web/icons/).
  const mark = (id, cls) => `<img class="mark ${cls || ""}" alt="" src="/setup/icons/${esc(id)}.${id === "lark" || id === "dingtalk" ? "png" : "svg"}">`;
  // change is the small 「更换 ▼」 button after a line; open, it turns blue
  // and shows ▲.
  const change = (what, open) => `<button class="btn sm ghost chg ${open ? "on" : ""}" data-a="z:toggle" data-v="${what}">更换<i class="caret">${open ? "▲" : "▼"}</i></button>`;

  function chatPart(d) {
    const sel = envSel(d).chat, z = L();
    const opts = () => `<div class="choose">${(d.channels || []).map((c) => `<button class="${c.id === sel ? "sel" : ""}" data-a="z:chat" data-v="${esc(c.id)}">${mark(c.id, "ic")}<span><b>${esc(chatFull(c.id) || c.title)}</b><small>${esc(c.id === "dingtalk" ? "需要组织的开发者权限" : d.im.lark ? "这台 Mac 上装了" : "手机扫码就能建机器人")}</small></span></button>`).join("")}</div>`;
    if (!sel) {
      return { item: "", block: opts() + note(d.im.feishu ? "检测到的是飞书。AgentRelay 只支持 Lark 国际版，手机上装 Lark 国际版就行。" : "手机上装好 Lark 国际版或钉钉就行，Mac 上不装也可以。"), ok: false };
    }
    const open = z.open === "chat";
    return { item: `<span class="ok">${esc(chatFull(sel))}${(d.channels || []).length > 1 ? change("chat", open) : ""}</span>`, block: open ? opts() : "", ok: true };
  }

  // aiList is the AI helper list under the line (prototype: 「点了 AI 助手
  // 的「更换」」): every helper, the chosen one marked; the ones found can
  // be picked, the others are greyed with their official install page.
  function aiList(d, sel) {
    const rows = (d.executors || []).map((e) => {
      const id = e.executor, recent = e.recent ? " · 最近用过" : "";
      const name = `${mark(id)}<b>${esc(execName(id))}</b>`;
      if (!e.found) return `<div class="off">${name}<small>没装 · ${extLink("去装", e.install_url || "")}</small></div>`;
      const state = !e.found.verified ? "版本太旧" : e.logged_in ? "已登录" : "还没登录";
      const tick = id === sel && e.ready ? "✓ " : "";
      return `<button class="${id === sel ? "sel" : ""}" data-a="z:exec" data-v="${esc(id)}">${name}<small class="${tick ? "ok" : ""}">${tick}${state}${recent}</small></button>`;
    }).join("");
    return `<div class="dlg ai">${rows}${modelRows(d, sel)}${addCard(d)}<div class="dlgmore">${link("装好了，再找一次", "redetect")}</div></div>`;
  }

  // modelRows are the owner's custom models, each an AI helper by its name
  // (第 6 版 04), with 「改名字」 in place; addCard is 「添加自定义模型」: a
  // DeepSeek key and 「检查并保存」 (or another provider's address).
  const cmIc = (n) => `<span class="cm-ic">${esc((n || "?").slice(0, 1).toUpperCase())}</span>`;
  function modelRows(d, sel) {
    const z = L();
    return (d.models || []).filter((m) => m.id !== "auto").map((m) => {
      const id = "custom:" + m.id;
      if (z.rename === m.id) return `<div class="cmrn">${cmIc(m.name)}<input id="z-rn" value="${esc(m.name)}" maxlength="24" aria-label="新名字">${btn("保存", "cmrename", "sm", `data-v="${esc(m.id)}"`)}${link("取消", "cmrenameoff")}</div>`;
      const st = !m.complete ? "没配完整" : m.ready ? "已连上" : "连不上";
      return `<div class="cmrow"><button class="${id === sel ? "sel" : ""}" data-a="z:exec" data-v="${esc(id)}" ${m.complete ? "" : "disabled"}>${cmIc(m.name)}<b class="cm-name" title="${esc(m.name)}">${esc(m.name)}</b><small class="${m.ready ? "ok" : ""}">${id === sel ? "✓ " : ""}${st}</small></button>${link("改名字", "cmrenameon", `data-v="${esc(m.id)}"`)}</div>`;
    }).join("");
  }
  function addCard(d) {
    const z = L(), p = z.prov || "deepseek", at = (d.added && d.added.at) || 0;
    // Added: the form folds away, the new name card is selected above it.
    if (z.cmsent && d.added && !d.adding && (d.added.items || []).every((i) => i.status === "pass")) { z.cmopen = false; z.cmsent = false; }
    const head = `<button class="cmadd" data-a="z:cmopen">${cmIc("+")}<span><b>添加自定义模型</b><small>DeepSeek 等模型的 API key，或本机的 Ollama，不用安装别的。只支持 OpenAI 兼容协议 API</small></span></button>`;
    if (!z.cmopen) return head;
    const provs = [["deepseek", "DeepSeek"], ["local", "本机模型"], ["custom", "自定义"]].map(([k, t]) => `<button class="btn sm ${k === p ? "" : "ghost"}" data-a="z:cmprov" data-v="${k}">${t}</button>`).join("");
    let f = `<div class="acts">${provs}</div>`;
    if (p !== "local") f += `<input id="z-cmkey-${at}" type="password" autocomplete="off" placeholder="API key，例如 sk-…">`;
    if (p !== "deepseek") f += `<input id="z-cmurl" placeholder="${p === "local" ? "http://localhost:11434/v1（留空用这个）" : "接口地址，例如 https://api.example.com/v1"}"><input id="z-cmmodel" placeholder="${p === "local" ? "模型名，留空用列表里的第一个" : "模型名"}">`;
    f += `<div class="acts">${btn(d.adding ? "检查中…" : "检查并保存", "cmadd", "sm", d.adding ? "disabled" : "")}${p === "deepseek" ? ext("去哪里拿 key", "https://platform.deepseek.com/api_keys", "ghost") : ""}</div>`;
    f += `<small class="cmnote">key 只存在这台 Mac 的钥匙串里。</small>`;
    const r = d.added;
    if (r && !d.adding) {
      const fail = (r.items || []).find((i) => i.status === "fail");
      f += fail ? fixRow(`<b>${esc((fail.fix && fail.fix.title) || fail.label)}</b> ${esc((fail.fix && fail.fix.text) || "")}${fail.detail ? `<details><summary>详细说明</summary>${esc(fail.detail)}</details>` : ""}`, "", true) : note(esc(r.note || "已添加"), "ok");
    }
    return head + `<div class="cmform">${f}</div>`;
  }

  function aiPart(d) {
    const sel = envSel(d).exec, z = L();
    if (sel.startsWith("custom:")) {
      const m = (d.models || []).find((x) => "custom:" + x.id === sel);
      const open = z.open === "ai", list = open ? aiList(d, sel) : "", chg = change("ai", open);
      if (!m) return { item: `<span class="x">选的 AI 助手已经删掉了${chg}</span>`, block: list, ok: false };
      return { item: `<span class="${m.complete ? "ok" : "x"}"><span class="cm-name" title="${esc(m.name)}">${esc(m.name)}</span>${m.complete ? "" : " 还没配完整"}${chg}</span>`, block: list, ok: m.complete };
    }
    const r = (d.executors || []).find((e) => e.executor === sel);
    const open = z.open === "ai";
    const list = open ? aiList(d, sel) : "";
    const chg = change("ai", open);
    if (!r || !r.found) {
      if (d.scanning) return { item: `<span class="wait">${spin}正在找 AI 助手</span>`, block: "", ok: false };
      return { item: `<span class="x">还没有 AI 助手<button class="btn sm" data-a="z:toggle" data-v="ai">选一个装<i class="caret">${open ? "▲" : "▼"}</i></button></span>`, block: list, ok: false };
    }
    if (!r.found.verified) return { item: `<span class="x">${esc(execName(sel))} 版本太旧${ext("去更新", r.install_url || "")}${link("更新好了，再找一次", "redetect")}${chg}</span>`, block: list, ok: false };
    if (!r.logged_in) {
      const ls = d.login || {};
      if (ls.running) return { item: `<span class="wait">${spin}在浏览器里登录完会自动继续</span>`, block: "", ok: false };
      return { item: `<span class="x">${esc(execName(sel))} 还没登录${btn("登录", "login", "sm")}${chg}</span>`, block: list, ok: false };
    }
    let item = `<span class="ok">${esc(execName(sel))}${r.account ? " · " + esc(r.account) : ""}${chg}</span>`;
    let extra = "";
    const q = d.quota;
    if (sel === "kiro" && q && q.known && q.limit > 0) {
      const left = q.limit - q.used;
      if (left <= 0) extra = note("Kiro 这个月的额度用完了，接下来按超额计费；超额上限也用完就做不了事。", "w");
      else if (left < q.limit * 0.1) item = `<span class="ok w">${esc(execName(sel))}${r.account ? " · " + esc(r.account) : ""} · 只剩 ${Math.floor(left)} credits${chg}</span>`;
    }
    return { item, block: list + extra, ok: true };
  }

  function screen1(v) {
    const s = find(v, "env"), d = s.data || {}, z = L();
    if (d.scanning && !d.folder && !(d.executors || []).some((e) => e.found)) {
      return H("AI 默认在哪个项目干活？", `${spin}正在看这台 Mac…`) + `<div class="sk"></div><div class="sk s"></div>` + `<div class="foot">${btn("下一步", "next1", "", "disabled")}</div>`;
    }
    // The login started here ended: look again.
    if (d.login && d.login.started && !d.login.running && !z.loginLooked) { z.loginLooked = true; setTimeout(() => Z.act({ action: "check", step: "ai" }), 0); }
    if (d.login && d.login.running) z.loginLooked = false;
    const f = folderPart(d), c = chatPart(d), a = aiPart(d);
    let h = H(f.pick ? "选一个让 AI 默认干活的项目" : "AI 默认在哪个项目干活？", "AI 从这里开工，直接改里面的文件，需要时也能去别的地方；要紧的事先在手机上问你。以后在 Lark 里发「/ws 项目名」就能换。");
    if (Z.st.error) h += fixRow(esc(Z.st.error), "", true);
    h += f.html;
    h += `<div class="sum">${c.item}${a.item}</div>${c.block}${a.block}`;
    h += macRows(v);
    const ready = f.ok && c.ok && a.ok && s.can_next && !macBlocks(v);
    const trouble = !ready && !d.scanning && (!a.ok || failed(((d.folder || {}).info || {}).result) || macBlocks(v));
    h += `<div class="foot">${btn("下一步", "next1", "", ready ? "" : "disabled")}${trouble ? help() : ""}</div>`;
    return h;
  }
  const help = () => `<div class="help">遇到问题？<a href="#" class="link" data-a="diag">复制诊断信息</a></div>`;
  /* ---------- the third screen's failures: every one has a way out ---------- */
  // ways are a failure's buttons on the third screen: 「重试」 (what the
  // failure says to retry), 「← 返回上一步」 (to 「连上 Lark」) and 「复制诊断信息」.
  const diagBtn = () => `<button class="btn sm ghost" data-a="diag">复制诊断信息</button>`;
  const ways = (retry) => `<div class="acts">${retry || btn("重试", "reload", "sm")}${btn("← 返回上一步", "screen", "sm ghost", 'data-v="chat"')}${diagBtn()}</div>`;
  // fail3 are a result's failures on the third screen: the fix's own
  // buttons, its 「重试」 (Action; a failure without one gets a new try of
  // the verification) and the two ways back.
  function fail3(r, key) {
    return failures(r).map((it) => {
      const f = it.fix || {};
      const copy = (f.copy || []).length ? `<div class="copy">${f.copy.map(chip).join("")}</div>` : "";
      const retry = (f.url ? ext("去改", f.url) : "") + btn(f.action ? f.button || "重试" : "重试", "act", "sm", `data-step="${esc(key)}" data-v="${esc(f.action || "retry")}"`);
      return fixRow(`<b>${esc(f.title || it.label)}</b>${f.text ? " " + esc(f.text) : ""}${copy}`, ways(retry), true);
    }).join("");
  }

  /* ---------- screen 2: 连上 Lark / 钉钉 ---------- */
  function aiLine(v) {
    const inst = find(v, "ai-inst"), login = find(v, "ai-login"), rc = find(v, "ws-verify");
    if (!inst) return "";
    const ex = (inst.data || {}).executor || "kiro", name = execName(ex);
    const line = (cls, body) => `<div class="sum"><span class="${cls}">${body}</span></div>`;
    if (!inst.done) {
      const d = inst.data || {};
      if (inst.running || d.installing) return line("wait", `${spin}正在安装 ${esc(name)}`);
      const acts = (inst.alt || []).map((a) => a.kind === "ext" ? ext(a.label, a.url) : btn(a.label, "act", "sm", `data-step="ai-inst" data-v="${esc(a.id)}"`)).join("");
      return line("x", `还没装 ${esc(name)}${acts}${link("再找一次", "check", 'data-step="ai-inst"')}`);
    }
    if (!login.done) {
      const ls = (login.data || {}).login || {};
      if (ls.running) return line("wait", `${spin}在浏览器里登录完会自动继续${link("我登录好了", "check", 'data-step="ai-login"')}`);
      return line("x", `${esc(name)} 还没登录${btn("登录", "act", "sm", 'data-step="ai-login" data-v="login"')}`);
    }
    if (!rc || rc.done) return line("ok", `${esc(name)} 安全检查通过`);
    const bad = failed(rc.result);
    if (bad && !rc.running) {
      const why = bad.fix ? `${esc(bad.fix.title)}：${esc(bad.fix.text)}` : "";
      const open = L().why;
      // Blocked by the network: the proxy can be typed in right here.
      const net = bad.code === "network_blocked" || bad.code === "turn_failed";
      const proxy = net ? `<div class="pathin"><input id="z-proxy" placeholder="代理地址，例如 127.0.0.1:7890">${btn("用这个代理再试", "proxy", "sm ghost")}</div>` : "";
      return line("x", `${esc(name)} 安全检查没通过${link(open ? "收起" : "看原因", "why")}${link("再试一次", "check", 'data-step="ws-verify"')}`) + (open && why ? note(why, "bad") : "") + proxy;
    }
    return line("wait", `${spin}${esc(name)} 安全检查中，不用等`);
  }

  const ALT = (key) => `<div class="alt">已经有 Lark 应用？${link("用已有的", "act", `data-step="${esc(key)}" data-v="mode_own"`)} · 扫不了？${link("手动创建", "act", `data-step="${esc(key)}" data-v="existing"`)}</div>`;

  function scanHTML(s, pub) {
    const d = s.data || {}, z = L();
    if (s.done) {
      let h = `<div class="okbox"><span class="ck">✓</span><div><b>${pub && !pub.done && !pub.skipped ? "建好了机器人" : "连上了机器人"}</b><small>只有你能用，密钥只存在这台 Mac 上</small></div></div>`;
      if (pub && !pub.done && !pub.skipped && (pub.alt || []).some((a) => a.id === "approved")) {
        h += fixRow("公司要求先把机器人发布给你自己", (pub.ext ? ext("打开发布页", pub.ext.url) : "") + btn("发布好了", "act", "sm ghost", `data-step="${esc(pub.key)}" data-v="approved"`));
        h += note(`不确定要不要发布？${link("先下一步", "act", `data-step="${esc(pub.key)}" data-v="skip"`)}，收不到消息时再回来。`);
      }
      return h;
    }
    if (!s.result && !s.running && !d.image && !z.started[s.key]) {
      z.started[s.key] = true;
      setTimeout(() => Z.act({ action: "check", step: s.key }), 0);
    }
    const bad = failed(s.result);
    let h = "";
    if (d.image) {
      h += `<div class="qrrow"><div class="qr"><img alt="用手机 Lark 扫这个二维码建机器人" src="${esc(d.image)}"></div><ol><li>打开手机 Lark，点右上角 <b>＋ → 扫一扫</b></li><li>手机上点 <b>创建</b></li></ol></div><div class="st">${spin}等你扫码${link("重新生成", "act", `data-step="${esc(s.key)}" data-v="regen"`)}</div>`;
    } else if (bad) {
      const code = bad.code || "";
      const expired = /expire|timeout/.test(code);
      h += `<div class="qrrow"><div class="qr dim"></div><div><b>${esc(expired ? "二维码过期了" : (bad.fix || {}).title || "二维码没有生成")}</b>${!expired && bad.fix && bad.fix.text ? `<div class="note">${esc(bad.fix.text)}</div>` : ""}<div class="row">${btn(expired ? "重新生成" : "再试一次", "act", "sm", `data-step="${esc(s.key)}" data-v="regen"`)}</div></div></div>`;
    } else {
      h += `<div class="qrrow"><div class="qr dim"></div><div class="st">${spin}正在生成二维码</div></div>`;
    }
    return h + ALT(s.key);
  }

  function ownHTML(s) {
    const d = s.data || {}, r = s.result, z = L();
    const values = { app_id: d.app_id || d.prefill || "" };
    const ok = r && passedR(r) && !s.running;
    if (ok && !z.ownEdit) {
      return `<div class="okbox"><span class="ck">✓</span><div><b>连上了你的 Lark 应用</b><small>事件订阅和发布，下一屏发消息时会确认</small></div></div>` + note(link("换一个应用", "ownedit"));
    }
    let h = `<div data-zscope="${esc(s.key)}" class="flds">${formHTML(s, values)}</div>`;
    h += note(`在 Lark 开发者后台打开你的应用 →「凭证与基础信息」。${s.ext ? extLink("打开开发者后台", s.ext.url) : ""}`);
    if (d.old_bridge && d.prefill && (!d.app_id || d.app_id === d.old_bridge) && !r) h += note("已填好以前桥接（kiro-bridge）用的应用。");
    h += `<div class="row">${btn(r ? "再连一次" : "连上", "save", "sm", `data-step="${esc(s.key)}" ${s.running ? "disabled" : ""}`)}${link("← 改用扫码新建", "act", `data-step="${esc(s.key)}" data-v="mode_new"`)}</div>`;
    if (s.running) h += `<div class="st">${spin}正在连 Lark，检查这个应用…</div>`;
    else if (r && !passedR(r)) {
      const bridge = failures(r).find((i) => i.code === "old_bridge_running");
      h += `<div class="miss">${failRows(r, s.key, failures(r).some((i) => i.id === "cred"))}</div>`;
      if (bridge) h += note(`不想停？${link("改成新建一个机器人", "act", `data-step="${esc(s.key)}" data-v="mode_new"`)}`);
      else h += note(link("改好了，再查一次", "check", `data-step="${esc(s.key)}"`));
    }
    return h;
  }

  // compactSteps are a channel's steps one row each (手动创建, 钉钉): done
  // rows tick, the current one has its button, its form and checks, and
  // 「怎么做」 opens the details.
  const shortTitle = {
    "lm-app": "建应用、加机器人", "lm-cred": "贴 App ID 和 App Secret", "lm-event": "开 3 个权限、订阅收消息和按钮事件", "lm-pub": "发布给自己",
  };
  // scoped points the old wizard's widget buttons (「是我」「不是我」「看到了」…)
  // at their own step: app.js would send them to the old wizard's current
  // step, which the three screens don't have.
  const scoped = (html, key) => html
    .replace(/data-a="act:([^"]*)"/g, (_, v) => `data-a="z:act" data-step="${esc(key)}" data-v="${v}"`)
    .replace(/data-a="check"/g, `data-a="z:check" data-step="${esc(key)}"`);
  function compactSteps(list) {
    const items = list.filter((s) => !s.optional || !s.done);
    const cur = items.find((s) => !s.done && !s.skipped);
    let h = `<div class="list">`;
    items.forEach((s, i) => {
      const ok = s.done || s.skipped, on = s === cur;
      const id = s.key.split("/")[1] || s.key;
      const title = shortTitle[id] || s.t || s.h;
      h += `<div class="li ${ok ? "ok" : on ? "now" : ""}"><span class="n">${ok ? "✓" : i + 1}</span><span class="lt">${esc(title)}</span>${on && s.ext ? ext(s.ext.label, s.ext.url) : ""}</div>`;
      if (!on) return;
      let body = "";
      if (id === "lm-event") body += `<div class="copy">${["im:message.p2p_msg:readonly", "im:message:send_as_bot", "im:resource", "im.message.receive_v1", "card.action.trigger"].map(chip).join("")}</div>` + note("保存订阅时 Lark 会检查这台 Mac 在不在线，这个页面先别关。", "w");
      body += scoped(W.widget(s, Z.st.view, Z.st), s.key);
      if ((s.form || []).length) body += `<div data-zscope="${esc(s.key)}" class="flds">${formHTML(s)}</div><div class="row">${btn("保存", "save", "sm", `data-step="${esc(s.key)}"`)}</div>`;
      const acts = (s.alt || []).filter((a) => a.id !== "scan").map((a) => a.kind === "ext" ? ext(a.label, a.url) : btn(a.id === "done" ? "做好了" : a.label, "act", "sm ghost", `data-step="${esc(s.key)}" data-v="${esc(a.id)}"`));
      if (s.check && !(s.form || []).length) acts.push(btn(s.result ? "再查一次" : s.check, "check", "sm ghost", `data-step="${esc(s.key)}" ${s.running ? "disabled" : ""}`));
      const how = L().how[s.key];
      if (s.why || (s.how || []).length) acts.push(link(how ? "收起" : "怎么做", "how", `data-step="${esc(s.key)}"`));
      if (acts.length) body += `<div class="row">${acts.join("")}</div>`;
      if (how) body += `<div class="howbox">${s.why ? `<p>${rich(s.why)}</p>` : ""}${(s.how || []).length ? `<ol>${s.how.map((x) => `<li>${rich(x)}</li>`).join("")}</ol>` : ""}</div>`;
      if (s.running) body += `<div class="st">${spin}正在检查…</div>`;
      body += failRows(s.result, s.key);
      h += `<div class="libody">${body}</div>`;
    });
    return h + `</div>`;
  }

  function screen2(v) {
    const g = stage(v, "chat");
    const chatSteps = (g ? g.steps : []).filter((s) => !["ai-inst", "ai-login", "ws-verify"].includes(s.key));
    const ch = (v.flow || {}).channel;
    const ids = chatSteps.map((s) => ({ ...s, id: s.key.split("/")[1] }));
    let h = H(`连上${ch === "dingtalk" ? "钉钉" : " Lark"}`, `AgentRelay 用一个${ch === "dingtalk" ? "钉钉" : " Lark "}机器人和你${ch === "dingtalk" ? "单聊" : "私聊"}，以后就在这里派活。`);
    if (Z.st.error) h += fixRow(esc(Z.st.error), "", true);
    if (ch === "lark" && ids.some((s) => ["lk-scan", "lm-app", "lo-own"].includes(s.id))) {
      const scan = ids.find((s) => s.id === "lk-scan"), own = ids.find((s) => s.id === "lo-own");
      const pub = ids.find((s) => s.id === "lk-pub");
      if (own) h += ownHTML(own);
      else if (scan) h += scanHTML(scan, pub);
      else {
        const app = ids.find((s) => s.id === "lm-app");
        h += compactSteps(ids.filter((s) => s.id && s.id.startsWith("lm-"))) + (app ? note(link("← 改回扫码", "act", `data-step="${esc(app.key)}" data-v="scan"`)) : "");
      }
    } else {
      h += compactSteps(chatSteps);
    }
    h += aiLine(v);
    const ready = g && g.done;
    const anyFail = chatSteps.some((s) => failed(s.result));
    h += `<div class="foot">${btn("下一步", "screen", "", `data-v="try" ${ready ? "" : "disabled"}`)}${link("← 上一步", "screen", 'data-v="env"')}${anyFail ? help() : ""}</div>`;
    return h;
  }

  /* ---------- screen 3: 发一句话试试 ---------- */
  function timeline(at, mark, labels) {
    const items = labels || ["收到你的消息", "确认是你本人", "AI 在这台 Mac 上干活", "做完了，结果发到 Lark"];
    return `<ul class="tl">${items.map((t, i) => {
      const cls = i < at ? "ok" : i === at ? (mark && mark.warn ? "w" : "on") : "";
      return `<li class="${cls}"><i>${i < at ? "✓" : ""}</i>${esc(t)}${i === at && mark && mark.text ? esc(mark.text) : ""}</li>`;
    }).join("")}</ul>`;
  }
  function openChat(cv) {
    return `<div class="qrrow">${cv.qr ? `<div class="qr small"><img alt="用手机 Lark 扫码打开和机器人的私聊" src="${esc(cv.qr)}"></div>` : ""}<div><b>用手机 Lark 扫码，打开和「${esc(cv.bot || "机器人")}」的私聊</b>${cv.link && cv.lark_app ? `<div class="st">或者 ${extLink("打开电脑上的 Lark", cv.link)}</div>` : ""}</div></div>`;
  }
  // verifyHTML is the verification message (钉钉 and the simulated
  // channel): the phrase to send, then a timeline of what came back.
  function verifyHTML(t, v) {
    const d = t.data || {}, z = L();
    if (!d.challenge) return `<div class="st">${spin}正在准备验证消息…</div>`;
    const items = ((t.result || {}).items || []);
    const pass = (id) => items.some((i) => i.id === id && i.status === "pass");
    const hasBtn = items.some((i) => i.id === "button");
    const labels = ["收到你的消息", "卡片发出并原地更新"].concat(hasBtn ? ["在卡片上点「收到了」"] : [], ["你在手机上看到「已验通」"]);
    let at = pass("message") ? (pass("card_sent") && pass("card_updated") ? 2 : 1) : 0;
    if (at === 2 && hasBtn && pass("button")) at = 3;
    let h = "";
    if (d.ask_seen) {
      h += `<div class="who"><div class="row st-mt0">${btn("看到了", "act", "sm", 'data-step="t-first" data-v="seen"')}${btn("没看到", "act", "sm ghost", 'data-step="t-first" data-v="not_seen"')}</div></div>`;
      if (d.not_seen) h += fixRow("<b>这边显示卡片已经更新了</b> 在手机上下拉刷新一下聊天。还是没有，点「重试」换一条重新验证，或者点「复制诊断信息」发给帮你安装的人。", ways(btn("重试", "act", "sm", 'data-step="t-first" data-v="restart"')));
      at = labels.length - 1;
    } else {
      h += `<div class="code"><span>${esc(d.challenge.text)}</span><button class="btn sm ghost" data-a="copy" data-text="${esc(d.challenge.text)}">复制</button></div>`;
      h += `<div class="alt">${d.challenge.hint ? `<span>${esc(d.challenge.hint)}</span> · ` : ""}${link("换一条", "act", 'data-step="t-first" data-v="restart"')}</div>`;
    }
    h += timeline(at, null, labels);
    h += fail3(t.result, t.key);
    return h;
  }
  function screen3(v) {
    const t = find(v, "t-first"), done = find(v, "t-done"), z = L();
    const ch = (v.flow || {}).channel;
    const cv = (t && t.data) || {};
    let h = "";
    // An action that did not go through (the server's message).
    const err = Z.st.error ? fixRow(esc(Z.st.error), ways(), true) : "";
    if (t && t.done && done) {
      const ft = (done.data || {}).first;
      const state = ft ? ft.state : "done";
      const fin = !ft || ["done", "not_done", "needs_owner"].includes(state);
      const notDone = state === "not_done" || state === "needs_owner";
      if (!fin) {
        const waiting = state === "waiting_approval";
        h += H(`在${inChat(ch)}里发一句话试试`, waiting ? "手机上来了一张确认卡片。" : "AI 在干活，卡片会从「正在做」变成「做完了」。");
        h += err + timeline(2, waiting ? { warn: true, text: " · 等你在手机上确认" } : null);
        return h;
      }
      // The AI helper never started (Kiro files not let run, for one): the
      // line works, the third step did not happen.
      const notStarted = notDone && ft && !ft.started;
      const dd = done.data || {}, cfg = dd.config || [];
      if (notStarted && ft.code === "kiro_config_in_workspace") {
        h += H("连上了，AI 这次没开始", cfg.length ? "AI 开工前，要你先允许这个文件夹里的几个命令。" : "");
        if (cfg.length) h += configBox(cfg, "done", false);
        else h += `<div class="okbox"><span class="ck">✓</span><div><b>允许好了</b><small>在手机上把刚才那句话再发一次，AI 就会开始。</small></div></div>`;
      } else {
        h += H(notStarted ? "连上了，AI 这次没开始" : notDone ? "连上了，这一次没做完" : "可以用了", notDone ? "看手机上卡片写的原因，可以接着发别的事。" : `以后在${inChat(ch)}里直接说要做什么就行。`);
      }
      // Without a first task the line was checked with the verification
      // message (钉钉): its own three steps, all ticked.
      const vlabels = ["收到你的消息", "卡片发出并原地更新", "你在手机上看到「已验通」"];
      h += !ft ? timeline(3, null, vlabels)
        : notStarted ? timeline(2, { warn: true }, ["收到你的消息", "确认是你本人", "AI 没开始，原因写在卡片上"])
        : timeline(notDone ? 3 : 4, notDone ? { warn: true } : null, notDone ? ["收到你的消息", "确认是你本人", "AI 在这台 Mac 上干活", "没做完，原因写在卡片上"] : null);
      if (!(notStarted && ft.code === "kiro_config_in_workspace")) h += note("接着说就是接着这个任务做；发「/new 内容」开一个新任务；发「停止」停下来。");
      h += err + `<div class="foot">${btn("完成", "finish")}</div>`;
      return h;
    }
    if (cv.mode !== "contact") {
      // DingTalk: the verification message.
      h += H(`在${inChat(ch)}里发一串验通码`, t && (t.data || {}).ask_seen ? "手机上的卡片变成「已验通」了吗？" : "把下面这串码发给机器人，看手机上的卡片。");
      // The verification message waits for the AI helper's safety check
      // (「先在…试跑一次」); other blocks are said as they are.
      if (t && t.block) {
        const ex = execName((v.flow || {}).executor);
        h += err + (/试跑/.test(t.block) ? `<div class="st">${spin}${esc(ex)} 安全检查还没做完，做完就能发</div>` : fixRow(esc(t.block), ways(btn("重试", "check", "sm", `data-step="${esc(t.key)}"`)), true));
        return h;
      }
      h += err;
      if (t) h += verifyHTML(t, v);
      return h;
    }
    const H3 = (title, lead) => H(title, lead) + err;
    const bad3 = t && failed(t.result) ? fail3(t.result, t.key) : "";
    const c = cv.candidate;
    if (cv.phase === "wait") {
      if (!z.waitSince) z.waitSince = Date.now();
      const late = Date.now() - z.waitSince > 120000;
      if (z.rejected) {
        h += H3("在 Lark 里发一句话试试", "刚才那条不是你发的，已经忽略。");
        h += fixRow("用你自己的 Lark 账号，在和机器人的私聊里再发一句", "", true) + openChat(cv);
      } else {
        h += H3("在 Lark 里发一句话试试", late ? "还没收到你的消息。" : "手机或电脑上的 Lark 都行。");
        h += openChat(cv);
        if (late) {
          h += `<div class="miss">${fixRow(`确认发到了和「${esc(cv.bot || "机器人")}」的私聊，不是群聊`, "")}${fixRow("用自己的应用时：订阅收消息事件、发布给自己", btn("回去看看", "screen", "sm ghost", 'data-v="chat"'))}</div>`;
        } else {
          h += `<div class="say">${(cv.says || []).map((x) => `<button data-a="copy" data-text="${esc(x)}"><span>「${esc(x)}」</span><small>点一下复制</small></button>`).join("")}</div>`;
        }
      }
      h += timeline(0) + (late ? `<div class="foot">${help()}</div>` : "");
      return h;
    }
    z.waitSince = 0; z.rejected = false;
    if (cv.phase === "got" && c && c.fail) {
      // The card did not go out: nothing to tap on the phone.
      h += H3("在 Lark 里发一句话试试", "收到你的消息了，但机器人没能回你卡片。");
      return h + bad3 + timeline(1, { warn: true });
    }
    if (cv.phase === "got" && c && (c.auto || !c.phone)) {
      h += H3("在 Lark 里发一句话试试", "看手机：机器人回了一张卡片。");
      h += fixRow("在手机上点 <b>是我，开始干活</b>", c.auto ? "" : "");
      if (!c.auto) h += whoBox(c, "也可以在这里确认是你：");
      return h + bad3 + timeline(1);
    }
    if (c && (cv.phase === "confirm" || cv.phase === "got")) {
      h += H3("在 Lark 里发一句话试试", "Lark 上点好了。是你刚发的这句吗？");
      return h + whoBox(c, "") + bad3 + timeline(1);
    }
    // bound: waiting for the card and the AI helper's check.
    h += H3("在 Lark 里发一句话试试", bad3 ? "确认好了，但中间有一步出错了。" : "确认好了。");
    if (cv.checking && cv.check_err) h += fixRow(`<b>AI 助手的安全检查没通过</b> ${esc(cv.check_err)}`, ways(btn("重试", "check", "sm", 'data-step="ws-verify"')), true);
    h += bad3;
    // A failure stops the clock: no spinner on the step after it.
    h += bad3 ? timeline(2, { warn: true, text: " · 还没开始，先处理上面的问题" }) : timeline(2, cv.checking && !cv.check_err ? { text: " · 安全检查做完就开始（约 1 分钟）" } : null);
    return h;
  }
  function whoBox(c, lead) {
    return `<div class="who">${lead ? `<div class="note">${esc(lead)}</div>` : ""}<b>「${esc(c.text || c.summary)}」</b><div class="note">${esc(c.summary)}</div><div class="row">${btn("是我", "act", "sm", 'data-step="t-first" data-v="yes"')}${btn("不是我", "notme", "sm ghost")}</div></div>`;
  }

  /* ---------- the phone on the side: only when the phone is in play ---------- */
  function phone(v, scr) {
    const bar = (t) => `<div class="bar">${esc(t)}</div>`;
    const me = (t) => `<div class="me">${esc(t)}</div>`;
    const card = (color, t, p, b) => `<div class="pcard"><b class="${color}">${esc(t)}</b><p>${esc(p)}</p>${b ? `<div class="pb">${esc(b)}</div>` : ""}</div>`;
    if (scr === "chat") {
      const scan = steps(v).find((s) => s.key === "lark/lk-scan");
      if (scan && !scan.done && (scan.data || {}).image) return bar("扫一扫") + `<div class="scan"><i></i></div>`;
      return "";
    }
    if (scr !== "try") return "";
    const t = find(v, "t-first"), cv = (t && t.data) || {}, c = cv.candidate;
    if (!t || t.done) return "";
    if (cv.mode !== "contact") {
      if (!cv.challenge) return "";
      const items = ((t.result || {}).items || []), got = items.some((i) => i.id === "message" && i.status === "pass");
      const pass = (id) => items.some((i) => i.id === id && i.status === "pass");
      // Lark-style cards wait for 「收到了」 before they turn 「已验通」.
      const tap = items.some((i) => i.id === "button") && !pass("button");
      const ok = pass("card_updated") && !tap;
      return bar("AgentRelay") + `<div class="in">${got ? me(cv.challenge.text) + (ok ? card("green", "已验通", "卡片发送和更新都正常") : card("blue", "验通：卡片能更新", tap && pass("card_updated") ? "点下面的「收到了」" : "收到了，正在更新卡片", tap && pass("card_updated") ? "收到了" : "")) : `<div class="hint">发「${esc(cv.challenge.text)}」</div>`}</div>`;
    }
    const said = c ? c.text : "";
    const bad = failed(t.result);
    if (bad && bad.id === "card_sent") return bar(cv.bot || "AgentRelay") + `<div class="in">${me(said)}<div class="hint">机器人没回卡片</div></div>`;
    if (bad && bad.id === "card_updated") return bar(cv.bot || "AgentRelay") + `<div class="in">${me(said)}${card("blue", "连上了你的 Mac", "卡片没能变成「✓ 是我」")}</div>`;
    if (cv.phase === "wait") return bar(cv.bot || "AgentRelay") + `<div class="in"><div class="hint">发一句话试试</div></div>`;
    if (cv.phase === "got" || cv.phase === "confirm") return bar(cv.bot || "AgentRelay") + `<div class="in">${me(said)}${card("blue", "连上了你的 Mac", "是你本人在用吗？", c && c.phone ? "已确认" : "是我，开始干活")}</div>`;
    return bar(cv.bot || "AgentRelay") + `<div class="in">${me(said)}${card("blue", "正在做", "确认好了，马上开始")}</div>`;
  }

  /* ---------- page ---------- */
  function current(v) {
    const z = L(), resume = stageOf(v, v.resume);
    if (!z.screen || order.indexOf(resume) < order.indexOf(z.screen)) z.screen = resume;
    return z.screen;
  }
  function page(v) {
    const scr = current(v);
    const ch = (v.flow || {}).channel || L().chat || ((find(v, "env") || {}).data || {}).channel || "";
    const names = { env: "确认", chat: `连上${chatName(ch) === "Lark" ? " Lark" : chatName(ch)}`, try: "发消息试试" };
    const done = (id) => { const g = stage(v, id); return g && g.done; };
    const prog = order.map((id, i) => { const on = id === scr, dn = !on && order.indexOf(id) < order.indexOf(scr) && done(id); return `<span class="${on ? "on" : dn ? "done" : ""}"><b>${dn ? "✓" : i + 1}</b>${esc(names[id])}</span>`; }).join("<em>·</em>");
    const main = scr === "env" ? screen1(v) : scr === "chat" ? screen2(v) : screen3(v);
    const ph = phone(v, scr);
    return `<div class="w3"><div class="w3-app"><div class="w3-h"><div class="logo"><i>AR</i>AgentRelay</div><div class="prog">${prog}</div></div><div class="body ${ph ? "" : "solo"}"><div class="main">${main}</div>${ph ? `<div class="side"><div class="phone">${ph}</div></div>` : ""}</div></div></div>`;
  }

  // fast: the third screen follows the phone closely.
  function fast(v) { return v && v.mode === "wizard" && L().screen === "try"; }

  function values(scope) {
    const out = {};
    document.querySelectorAll(`[data-zscope="${CSS.escape(scope)}"] [data-zf]`).forEach((i) => { if (i.value !== "") out[i.dataset.zf] = i.value; });
    return out;
  }
  const val = (sel) => { const el = document.querySelector(sel); return el ? el.value : ""; };

  async function click(op, el) {
    const v = Z.st.view, z = L(), step = el.dataset.step || "", value = el.dataset.v || "";
    const env = find(v, "env"), d = (env && env.data) || {};
    switch (op) {
      case "toggle": z.open = z.open === value ? "" : value; return Z.render();
      case "chat": z.chat = value; z.open = ""; return Z.render();
      case "exec": z.open = ""; return Z.act({ action: "choose", step: "ai", value });
      case "cmopen": z.cmopen = !z.cmopen; return Z.render();
      case "cmprov": z.prov = value; return Z.render();
      case "cmrenameon": z.rename = value; return Z.render();
      case "cmrenameoff": z.rename = ""; return Z.render();
      case "cmrename": { await Z.act({ action: "models", args: { op: "rename", id: value, name: val("#z-rn") } }); if (!Z.st.error) { z.rename = ""; Z.render(); } return; }
      case "cmadd": {
        const p = z.prov || "deepseek", at = (d.added && d.added.at) || 0;
        const args = { op: "add", provider: p, select: "1" };
        if (p !== "local") args.key = val("#z-cmkey-" + at);
        if (p !== "deepseek") { args.url = val("#z-cmurl"); args.models = val("#z-cmmodel"); }
        z.cmsent = true;
        return Z.act({ action: "models", args });
      }
      case "folder": z.open = ""; z.dirtyOK = false; return Z.act({ action: "act", step: "env", value: "folder", args: { path: value } });
      case "pick": z.open = ""; return Z.act({ action: "act", step: "env", value: "pick", args: { executor: envSel(d).exec } });
      case "pickpath": z.open = ""; return Z.act({ action: "act", step: "env", value: "pickpath", args: { executor: envSel(d).exec, path: val("#z-path") } });
      case "relook": return Z.act({ action: "act", step: "env", value: "relook" });
      case "dirtyok": z.dirtyOK = true; return Z.render();
      case "trustall": {
        // 「允许」: each file the box listed, with the content it showed.
        const dn = find(v, "t-done"), dd = (dn && dn.data) || {};
        const [folder, files] = value === "done" ? [dd.config_folder, dd.config] : [d.folder && d.folder.info ? d.folder.info.path : "", d.folder && d.folder.config];
        for (const f of files || []) {
          await Z.act({ action: "act", step: "env", value: "trust_config", args: { folder: folder || "", path: f.path, sha256: f.sha256 || "" } });
          if (Z.st.error) return;
        }
        return;
      }
      case "redetect": return Z.act({ action: "check", step: "ai" });
      case "proxy": {
        await Z.act({ action: "console_setting", args: { key: "proxy_addr", value: val("#z-proxy") } });
        if (!Z.st.error) return Z.act({ action: "check", step: "ws-verify" });
        return;
      }
      case "login": {
        // 「登录」 on the first screen: the AI helper becomes the flow's, then
        // its official login opens in the browser.
        const ex = envSel(d).exec;
        z.loginLooked = false;
        await Z.act({ action: "choose", step: "ai", value: ex });
        if (!Z.st.error) await Z.act({ action: "act", step: "ai-login", value: "login" });
        return;
      }
      case "next1": {
        const sel = envSel(d);
        await Z.act({ action: "act", step: "env", value: "confirm", args: { channel: sel.chat, executor: sel.exec, folder: d.folder ? d.folder.path : "", branch: val("#z-branch") } });
        if (!Z.st.error) { z.screen = "chat"; window.scrollTo(0, 0); Z.render(); }
        return;
      }
      case "screen": z.screen = value; window.scrollTo(0, 0); return Z.render();
      case "reload": return Z.reload();
      case "banner": return value ? Z.act({ action: "act", step, value }) : Z.act({ action: "check", step });
      case "act": {
        await Z.act({ action: "act", step, value });
        // After the earlier bridge stopped, connect the app again.
        if (value === "stop_bridge" && !Z.st.error) return Z.act({ action: "check", step });
        if (value === "mode_own" || value === "mode_new") z.ownEdit = false;
        return;
      }
      case "check": return Z.act({ action: "check", step });
      case "save": z.ownEdit = false; return Z.send("/api/credentials", { step, values: values(step) });
      case "ownedit": z.ownEdit = true; return Z.render();
      case "how": z.how[step] = !z.how[step]; return Z.render();
      case "why": z.why = !z.why; return Z.render();
      case "notme": z.rejected = true; z.waitSince = Date.now(); return Z.act({ action: "act", step: "t-first", value: "no" });
      case "finish": z.screen = ""; return Z.act({ action: "act", step: "t-done", value: "finish" });
    }
  }

  function init(o) { Object.assign(Z, o); }
  // isNew: the wizard has the three screens (not 「重新配置应用」 or
  // installing another AI helper from the console, which keep the steps).
  const isNew = (v) => v && v.mode === "wizard" && (v.stages || []).some((g) => g.id === "env");
  window.ARZ = { init, page, click, isNew, fast };
})();
