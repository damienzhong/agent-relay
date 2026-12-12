"use strict";
// The setup wizard's three screens (prototypes/onboarding.html): 确认环境,
// 连上 Lark / 钉钉, 发消息试试. Data driven like the rest of the page: the
// server owns the steps and their results; this file only draws them and
// posts the owner's choices. No inline styles or handlers (CSP).
(function () {
  const W = window.ARW;
  const { esc, rich } = W;
  const Z = { st: null, act: null, send: null, render: null };
  const order = ["env", "chat", "try"];
  const L = () => Z.st.local.z || (Z.st.local.z = { open: "", started: {} });

  const steps = (v) => (v.stages || []).flatMap((g) => g.steps);
  const find = (v, key) => steps(v).find((s) => s.key === key);
  const stageOf = (v, key) => { const s = find(v, key); return s ? s.stage : "env"; };
  const stage = (v, id) => (v.stages || []).find((g) => g.id === id);
  const btn = (label, a, cls, extra) => `<button class="btn ${cls || ""}" data-a="z:${a}" ${extra || ""}>${esc(label)}</button>`;
  const link = (label, a, extra) => `<button class="link" data-a="z:${a}" ${extra || ""}>${esc(label)}</button>`;
  const ext = (label, url, cls) => `<a class="btn ghost sm ${cls || ""}" href="${esc(url)}" target="_blank" rel="noopener noreferrer">${esc(label)} ↗</a>`;
  const chip = (t) => `<button class="chip" data-a="copy" data-text="${esc(t)}">${esc(t)}</button>`;
  const spin = `<span class="spin"></span>`;
  const icons = { lark: ["lark", "L"], dingtalk: ["ding", "钉"], kiro: ["kiro", "K"], codex: ["codex", "C"] };
  const ic = (k) => { const [c, t] = icons[k] || ["none", "?"]; return `<span class="ic ${c}">${esc(t)}</span>`; };
  const chatName = (id) => ({ lark: "Lark", dingtalk: "钉钉" }[id] || "聊天工具");
  const upTo = (id) => (id === "dingtalk" ? "连上钉钉" : id === "lark" ? "连上 Lark" : "连上聊天工具");
  const inChat = (id) => (id === "dingtalk" ? "钉钉" : " Lark ");
  const execName = (id) => ({ kiro: "Kiro", codex: "OpenAI Codex" }[id] || "AI 助手");

  function when(ms) {
    if (!ms) return "";
    const d = new Date(ms), now = new Date();
    const days = Math.floor((new Date(now.getFullYear(), now.getMonth(), now.getDate()) - new Date(d.getFullYear(), d.getMonth(), d.getDate())) / 864e5);
    if (days <= 0) return "今天";
    if (days === 1) return "昨天";
    if (days < 7) return days + " 天前";
    if (days < 14) return "上周";
    return `${d.getMonth() + 1} 月 ${d.getDate()} 日`;
  }
  const srcText = (r) => (r.source === "cli" ? "kiro-cli 里用过" : r.source === "picked" ? "你选的" : r.source === "workspace" ? "已经是工作文件夹" : "Kiro IDE 里最近打开") + (r.at ? " · " + when(r.at) : "");

  // fix renders a failure's reason with its buttons.
  function fixHTML(it, key) {
    const f = it.fix;
    if (!f) return "";
    let h = `<div class="fixbox"><b>${esc(f.title)}</b>${rich(f.text)}`;
    if ((f.copy || []).length) h += `<div>${f.copy.map(chip).join("")}</div>`;
    const row = [];
    if (f.url) row.push(ext("去改", f.url));
    if (f.action) row.push(btn(f.button || "处理", `act`, "ghost sm", `data-step="${esc(key)}" data-v="${esc(f.action)}"`));
    if (f.jump) row.push(btn("回去改", "screen", "ghost sm", `data-v="${esc(stageOf(Z.st.view, f.jump))}"`));
    if (row.length) h += `<div class="row">${row.join("")}</div>`;
    return h + `</div>`;
  }
  const statusText = { pass: ["ok", "✓ 好了"], recorded: ["ok", "✓ 记下了"], fail: ["bad", "要改"], later: ["later", "发消息时确认"], waiting: ["run", "检查中…"], todo: ["later", "—"] };
  function itemsHTML(r, key) {
    if (!r || !(r.items || []).length) return "";
    return `<ul class="ck">${r.items.map((it) => {
      const [cls, txt] = statusText[it.status] || statusText.todo;
      return `<li><div class="l"><b>${esc(it.label)}</b><span class="s ${cls}">${txt}</span></div>${it.status === "fail" ? fixHTML(it, key) : ""}</li>`;
    }).join("")}</ul>`;
  }
  const failed = (r) => r && (r.items || []).find((i) => i.status === "fail");
  const passedR = (r) => r && (r.items || []).length && r.items.every((i) => ["pass", "recorded", "later"].includes(i.status));

  function formHTML(s, values) {
    return (s.form || []).map((f) => `<div class="field">${esc(f.label)}<input data-zf="${esc(f.name)}" ${f.secret ? 'type="password" autocomplete="off"' : ""} placeholder="${esc(f.saved ? "已保存 " + f.saved : f.placeholder || "")}" value="${esc((values || {})[f.name] || "")}"></div>`).join("");
  }

  /* ---------- banners ---------- */
  function banners(v) {
    return (v.banner || []).map((b) => {
      const main = b.button ? btn(b.button, "banner", "sm", `data-step="${esc(b.step)}" data-v="${esc(b.action || "")}"`) : "";
      const alt = b.alt ? link(b.alt, "banner", `data-step="${esc(b.step)}" data-v="${esc(b.alt_act || "")}"`) : "";
      return `<div class="banner">${b.code === "moving" ? spin : "⚠"} <span><b>${esc(b.title)}</b>${esc(b.text)}</span>${main}${alt}</div>`;
    }).join("");
  }

  /* ---------- screen 1 ---------- */
  function envSel(d) {
    const z = L();
    return { chat: z.chat || d.channel || "", exec: d.executor || "" };
  }
  function chatRow(d) {
    const sel = envSel(d).chat, z = L();
    let b, sm, pill;
    if (sel === "lark") {
      b = "Lark 国际版";
      sm = d.im.lark && d.im.dingtalk ? `<small>这台 Mac 上装了 Lark 和钉钉。默认用 Lark，钉钉要找管理员开权限</small>` : d.im.lark ? `<small>这台 Mac 上装了 Lark</small>` : `<small>手机上有 Lark 国际版就行，电脑上不装没关系</small>`;
      pill = `<span class="pill ok">✓ 已选好</span>`;
    } else if (sel === "dingtalk") {
      b = "钉钉";
      sm = `<small class="w">要在钉钉开发者后台建应用，一般要公司管理员开权限，约 15 分钟</small>`;
      pill = `<span class="pill ok">✓ 已选好</span>`;
    } else {
      b = d.im.feishu ? "检测到飞书" : "没检测到 Lark";
      sm = d.im.feishu ? `<small class="w">AgentRelay 只支持 Lark 国际版，飞书暂不支持。手机上有 Lark 国际版的话，选它就行</small>` : `<small class="w">手机上有 Lark 国际版也可以，电脑上不装没关系</small>`;
      pill = `<span class="pill w">请选一个</span>`;
    }
    let h = `<div class="det"><div class="h"><span class="k">聊天工具</span>${ic(sel)}<div class="t"><b>${esc(b)}</b>${sm}</div>${pill}${link(sel ? "换一个" : "选一个", "toggle", 'data-v="chat"')}</div>`;
    if (z.open === "chat" || !sel) {
      h += `<div class="opts">${(d.channels || []).map((c) => `<label class="opt" data-a="z:chat" data-v="${esc(c.id)}"><input type="radio" name="zc" ${c.id === sel ? "checked" : ""}><div class="t"><b>${esc(c.title)}</b><span>${esc((c.tags || []).join(" · "))}</span></div></label>`).join("")}</div>`;
    }
    return h + `</div>`;
  }
  function execState(r) {
    if (!r) return ["w", "请选一个", "选一个你有账号的，下一步自动装好"];
    if (r.ready) return ["ok", "✓ 已选好", "已经装好、登录好了"];
    if (r.found && r.found.verified) return ["w", "下一步登录", "已经装好，还没登录。下一步在浏览器里登录一次"];
    if (r.found) return ["w", "下一步安装", "装的版本太旧。下一步装一份新的，不影响你已有的那份"];
    return ["w", "下一步安装", r.executor === "codex" ? "下一步自动安装，再用 ChatGPT 账号登录" : "下一步自动安装，再用 Kiro 账号登录"];
  }
  function aiRow(d) {
    const sel = envSel(d).exec, z = L();
    const r = (d.executors || []).find((e) => e.executor === sel);
    const [k, pill, sm] = execState(r);
    let h = `<div class="det"><div class="h"><span class="k">AI 助手</span>${ic(sel)}<div class="t"><b>${esc(sel ? execName(sel) : "没找到 AI 助手")}</b><small class="${k === "ok" ? "" : "w"}">${esc(sm)}</small></div><span class="pill ${k}">${esc(pill)}</span>${link(sel ? "换一个" : "选一个", "toggle", 'data-v="ai"')}</div>`;
    if (z.open === "ai" || !sel) {
      h += `<div class="opts">${(d.executors || []).map((e) => `<label class="opt" data-a="z:exec" data-v="${esc(e.executor)}"><input type="radio" name="ze" ${e.executor === sel ? "checked" : ""}><div class="t"><b>${esc(execName(e.executor))}</b><span>${esc(execState(e)[2])}</span></div></label>`).join("")}</div>`;
    }
    return h + `</div>`;
  }
  function folderRow(d) {
    const g = d.folder, z = L();
    let h = `<div class="det sel"><div class="h"><span class="k">干活的<br>文件夹</span><span class="ic folder"></span>`;
    if (!g) {
      h += `<div class="t"><b>还没选</b><small class="w">选一个放着你想让 AI 处理的文件的文件夹</small></div><span class="pill w">请选一个</span>${link("选一个", "toggle", 'data-v="folder"')}</div>`;
    } else {
      const info = g.info || {};
      const kind = info.detected === "git" ? "git 仓库" : info.detected ? "普通文件夹" : "";
      const bad = failed(info.result);
      const pill = g.pending ? `<span class="pill">${spin}</span>` : bad ? `<span class="pill w">要换一个</span>` : `<span class="pill ok">✓ 已选好</span>`;
      h += `<div class="t"><b>${esc(g.name)}</b><span class="path">${esc(g.path)}</span><small>${esc([kind, g.added ? "已经是 " + execName(d.executor) + " 的工作文件夹" : srcText(g)].filter(Boolean).join(" · "))}</small></div>${pill}${link("换一个", "toggle", 'data-v="folder"')}</div>`;
    }
    if (z.open === "folder" || !g) {
      h += `<div class="opts">${(d.folders || []).map((r) => `<label class="opt" data-a="z:folder" data-v="${esc(r.path)}"><input type="radio" name="zf" ${g && r.path === g.path ? "checked" : ""}><div class="t"><b>${esc(r.name)}</b><span>${esc(r.path)}</span></div><small class="muted">${esc(srcText(r))}</small></label>`).join("")}`;
      h += d.no_window ? `<div class="field">文件夹的完整路径<input id="z-path" placeholder="例如 /Users/你/项目"></div><div class="row">${btn("用这个文件夹", "pickpath", "ghost sm")}</div>` : `<div class="row">${btn("选别的文件夹…", "pick", "ghost sm")}</div>`;
      h += `</div>`;
    }
    h += `</div>`;
    if (!g || g.pending) return h;
    const info = g.info || {};
    const bad = failed(info.result);
    if (bad && bad.fix) h += `<div class="tip w"><b>${esc(bad.fix.title)}</b>${esc(bad.fix.text)}</div>`;
    if (info.duplicate && !g.added) h += `<div class="tip w"><b>这个文件夹已经在别的工作区里了</b>换一个文件夹。</div>`;
    if (info.detected === "git" && !info.default_branch && !g.added) {
      h += `<div class="field">这个仓库的默认分支（推送和开 PR 时不碰它）<select id="z-branch">${(info.branches || []).map((b) => `<option>${esc(b)}</option>`).join("")}</select></div>`;
    }
    if (info.icloud) h += `<div class="tip info">这个文件夹在 iCloud 云盘里。只在云端、没下载到这台 Mac 的文件，AI 可能看不到。</div>`;
    if (g.dirty > 0 && !z.dirtyOK) {
      h += `<div class="tip w"><b>${esc(g.name)} 里有 ${g.dirty} 个改动还没提交</b>AI 的改动会和它们混在一起，分不清。建议先提交，或者不管它直接用。<div class="row">${btn("我提交了，再看一眼", "relook", "ghost sm")}${link("不管它，直接用", "dirtyok")}</div></div>`;
    }
    return h;
  }
  function screen1(v) {
    const s = find(v, "env"), d = s.data || {};
    const sel = envSel(d);
    let h = `<h1>欢迎使用 AgentRelay</h1><p class="lead">在手机${sel.chat === "dingtalk" ? "钉钉" : " Lark "}里说一句话，这台 Mac 上的 AI 就会去干活，做完把结果发回手机。</p>`;
    if (Z.st.error) h += `<div class="err">${esc(Z.st.error)}</div>`;
    const ready = sel.chat && sel.exec && d.folder && !d.folder.pending && !failed((d.folder.info || {}).result);
    h += d.scanning ? `<div class="scanline">${spin}正在检查这台 Mac 上装了什么…</div>` : `<div class="scanline ok">✓ 检查好了，已经替你选好。${ready ? "没问题就点「下一步」。" : "还差一项要你选。"}</div>`;
    h += chatRow(d) + aiRow(d) + folderRow(d);
    if (d.system_ok) h += `<div class="sys">✓ 应用位置、后台运行都正常</div>`;
    const r = (d.executors || []).find((e) => e.executor === sel.exec);
    const more = !r ? "" : !r.found || !r.found.verified ? `、安装 ${execName(sel.exec)}` : !r.ready ? `、登录 ${execName(sel.exec)}` : "";
    h += `<div class="foot">${btn(s.next || "下一步", "next1", "", ready && s.can_next ? "" : "disabled")}<span class="hint">${s.block ? esc(s.block) : `下一步：${esc(upTo(sel.chat))}${esc(more)}`}</span></div>`;
    h += `<p class="rules">${esc(d.rules)}</p>`;
    h += `<details><summary>看完整规则</summary><div class="cols"><div><h4 class="ok">直接做</h4><ul><li>看、改、新建、删除文件夹里的文件</li><li>跑测试、构建、检查</li><li>git 仓库：在当前分支上提交</li></ul></div><div><h4 class="w">先问你</h4><ul><li>推送和开 PR</li><li>丢掉没提交的改动、切换分支</li><li>安装新的软件包</li><li>上传、发布、连服务器</li><li>改文件夹以外的文件</li></ul></div><div><h4 class="bad">不做</h4><ul><li>读写密码、密钥、登录信息</li><li>推送到主分支</li><li>改 AgentRelay 自己的设置</li><li>关掉安全限制</li></ul></div></div></details>`;
    if (s.adv) h += `<details class="adv"><summary>详细信息（给技术人员看）</summary><div>${rich(s.adv)}</div></details>`;
    return h;
  }

  /* ---------- screen 2 ---------- */
  function seg(v, chat, key) {
    const own = chat.some((s) => s.id === "lo-own");
    return `<div class="seg"><button class="${own ? "" : "on"}" data-a="z:act" data-step="${esc(key)}" data-v="mode_new"><i></i><div><b>新建一个机器人</b><span>手机扫码就建好，什么都不用填 · 约 2 分钟</span></div></button><button class="${own ? "on" : ""}" data-a="z:act" data-step="${esc(key)}" data-v="mode_own"><i></i><div><b>用我已经有的 Lark 应用</b><span>填 App ID 和 App Secret，缺什么这里会告诉你</span></div></button></div>`;
  }
  function scanHTML(s) {
    const d = s.data || {}, z = L();
    if (s.done) return `<div class="done-line">机器人建好了。下一步在 Lark 里和它说话</div>`;
    if (!s.result && !s.running && !d.image && !z.started[s.key]) {
      z.started[s.key] = true;
      setTimeout(() => Z.act({ action: "check", step: s.key }), 0);
    }
    let h = "";
    const bad = failed(s.result);
    if (d.image) {
      h += `<div class="qrwrap"><div class="qr"><img alt="用手机 Lark 扫这个二维码建机器人" src="${esc(d.image)}"></div><div><ul class="steps"><li>打开手机 Lark，点右上角 <b>＋</b> → <b>扫一扫</b></li><li>扫左边的码。手机上会显示「创建 Lark CLI 应用」，名字可以改成 AgentRelay，点「创建」</li></ul><div class="scanline">${spin}等你扫码…${d.expires ? "（" + esc(d.expires) + "）" : ""}</div>${link("重新生成二维码", "act", `data-step="${esc(s.key)}" data-v="regen"`)}</div></div>`;
    } else if (bad) {
      h += `<div class="tip w"><b>${esc((bad.fix || {}).title || "二维码没有生成")}</b>${esc((bad.fix || {}).text || "")}<div class="row">${btn("再试一次", "check", "ghost sm", `data-step="${esc(s.key)}"`)}</div></div>`;
    } else {
      h += `<div class="scanline">${spin}正在生成二维码…</div>`;
    }
    if (s.result && (s.result.items || []).some((i) => i.id === "created" && i.status === "pass")) h += itemsHTML(s.result, s.key);
    return h + link("扫了没反应？改用手动创建（约 10 分钟）", "act", `data-step="${esc(s.key)}" data-v="existing"`);
  }
  const manualText = {
    "lm-app": ["建一个应用，加上机器人", "在开发者后台点「创建企业自建应用」，名字填 AgentRelay，再在「添加应用能力」里加上「机器人」。"],
    "lm-cred": ["把两串钥匙贴过来", "在应用的「凭证与基础信息」里复制。贴好后 AgentRelay 会当场连上 Lark。"],
    "lm-event": ["开 3 个权限、订阅 2 个事件", "在「权限管理」逐个搜索开通；在「事件与回调」选「使用长连接接收事件」后添加。现在已经连上 Lark，可以保存了。"],
    "lm-pub": ["发布，只给自己用", "在「版本管理与发布」创建版本，可用范围选「仅自己」。公司要审核的，通过后再回来。"],
  };
  function manualHTML(chat) {
    const items = chat.filter((s) => manualText[s.id]);
    const cur = items.find((s) => !s.done && !s.skipped);
    let h = `<div class="tip info">按顺序做下面 4 件事，做完一件打一个勾。</div>`;
    for (const s of items) {
      const ok = s.done || s.skipped;
      const on = s === cur;
      h += `<div class="mi ${on ? "cur" : ""}"><div class="h"><span class="pill ${ok ? "ok" : on ? "w" : ""}">${ok ? "✓ 好了" : on ? "下一步" : "待做"}</span><b>${esc(manualText[s.id][0])}</b>${!ok && s.ext ? ext(s.ext.label, s.ext.url) : ""}</div>`;
      if (on) {
        h += `<p>${esc(manualText[s.id][1])}</p>`;
        if (s.id === "lm-event") h += `<div>${["im:message.p2p_msg:readonly", "im:message:send_as_bot", "im:resource", "im.message.receive_v1", "card.action.trigger"].map(chip).join("")}</div>`;
        if ((s.form || []).length) h += `<div data-zscope="${esc(s.key)}">${formHTML(s)}</div><div class="row">${btn("保存并连上", "save", "sm", `data-step="${esc(s.key)}"`)}</div>`;
        const acts = (s.alt || []).filter((a) => a.id !== "scan").map((a) => btn(a.id === "done" ? "好了" : a.label, "act", "ghost sm", `data-step="${esc(s.key)}" data-v="${esc(a.id)}"`));
        if (s.check && !(s.form || []).length) acts.push(btn(s.id === "lm-event" ? "好了，检查一下" : s.check, "check", "ghost sm", `data-step="${esc(s.key)}"`));
        if (acts.length) h += `<div class="row">${acts.join("")}</div>`;
        h += itemsHTML(s.result, s.key);
      }
      h += `</div>`;
    }
    const app = items.find((s) => s.id === "lm-app");
    return h + (app ? link("← 回到扫码", "act", `data-step="${esc(app.key)}" data-v="scan"`) : "");
  }
  function ownHTML(s) {
    const d = s.data || {}, r = s.result;
    let h = "";
    if (d.old_bridge && (!d.app_id || d.app_id === d.old_bridge)) h += `<div class="tip w"><b>找到了以前的桥接（kiro-bridge）用的应用${d.prefill ? "，已经替你填好 App ID" : ""}</b>一个 Lark 应用只能给一个程序用，两个程序同时连着时，Lark 会把消息随机发给其中一个。所以以前的桥接还开着时，AgentRelay 先不连这个应用，会给你停掉它的命令；不想停，就新建一个机器人。</div>`;
    const values = { app_id: d.app_id || d.prefill || "" };
    h += `<div data-zscope="${esc(s.key)}">${formHTML(s, values)}</div>`;
    h += `<p class="small muted">在 Lark 开发者后台打开你的应用，在「凭证与基础信息」里复制。${s.ext ? `<a href="${esc(s.ext.url)}" target="_blank" rel="noopener noreferrer">打开开发者后台 ↗</a>` : ""}</p>`;
    h += `<div class="row">${btn(r ? "重新连上并检查" : "连上并检查", "save", "ghost", `data-step="${esc(s.key)}" ${s.running ? "disabled" : ""}`)}${r && d.app_id ? link("再查一次", "check", `data-step="${esc(s.key)}"`) : ""}</div>`;
    if (s.running) h += `<div class="scanline">${spin}正在连上并检查…</div>`;
    if (r) {
      h += itemsHTML(r, s.key);
      if (passedR(r)) h += `<p class="small">标「发消息时确认」的几项用应用凭据查不到，下一步你在 Lark 里发消息时，收到了就说明没问题。</p>`;
    }
    return h;
  }
  function genericStep(s) {
    let h = `<div class="mi ${s.done ? "" : "cur"} stepcard"><div class="h"><span class="pill ${s.done || s.skipped ? "ok" : "w"}">${s.done || s.skipped ? "✓ 好了" : "要做"}</span><b>${esc(s.h || s.t)}</b>${s.ext && !s.done ? ext(s.ext.label, s.ext.url) : ""}</div>`;
    if (s.done || s.skipped) return h + (s.skipped ? `<p>${esc(s.skipped)}</p>` : "") + `</div>`;
    if (s.why) h += `<p>${rich(s.why)}</p>`;
    if ((s.how || []).length) h += `<ol>${s.how.map((x) => `<li>${rich(x)}</li>`).join("")}</ol>`;
    h += W.widget(s, Z.st.view, Z.st);
    if ((s.form || []).length) h += `<div data-zscope="${esc(s.key)}">${formHTML(s)}</div><div class="row">${btn("保存", "save", "sm", `data-step="${esc(s.key)}"`)}</div>`;
    const acts = (s.alt || []).map((a) => a.kind === "ext" ? ext(a.label, a.url) : btn(a.label, "act", "ghost sm", `data-step="${esc(s.key)}" data-v="${esc(a.id)}"`));
    if (s.check) acts.push(btn(s.result ? "重新检查" : s.check, "check", "ghost sm", `data-step="${esc(s.key)}" ${s.running ? "disabled" : ""}`));
    if (acts.length) h += `<div class="row">${acts.join("")}</div>`;
    if (s.running) h += `<div class="scanline">${spin}正在检查…</div>`;
    h += itemsHTML(s.result, s.key);
    return h + `</div>`;
  }
  function aiPanel(v) {
    const inst = find(v, "ai-inst"), login = find(v, "ai-login"), rc = find(v, "ws-verify");
    if (!inst) return "";
    const ex = (inst.data || {}).executor || "kiro", name = execName(ex);
    const mini = (body, right) => `<div class="mini">${ic(ex)}<div class="grow">${body}</div>${right || ""}</div>`;
    if (!inst.done) {
      const d = inst.data || {}, bad = failed(inst.result);
      if (inst.running || d.installing) return mini(`<b>正在安装 ${esc(name)}</b>，装好后会接着登录`, spin);
      let h = mini(`<b>还没装 ${esc(name)}</b>${bad && bad.fix ? "：" + esc(bad.fix.text) : ""}`);
      const acts = (inst.alt || []).map((a) => a.kind === "ext" ? ext(a.label, a.url) : btn(a.label, "act", "ghost sm", `data-step="ai-inst" data-v="${esc(a.id)}"`));
      return h + `<div class="row">${acts.join("")}${btn("重新检测", "check", "ghost sm", 'data-step="ai-inst"')}</div>`;
    }
    if (!login.done) {
      const d = login.data || {}, ls = d.login || {}, bad = failed(login.result);
      if (login.block) return mini(esc(login.block));
      if (login.running) return mini(`正在检查 ${esc(name)} 的登录…`, spin);
      let h = mini(ls.running ? `<b>已经在浏览器里打开登录页</b>：登录完这里自动打勾` : `<b>${esc(name)} 还没登录</b>：在浏览器里登录一次，登录完这里自动打勾${bad && bad.code !== "not_logged_in" && bad.fix ? "（" + esc(bad.fix.title) + "）" : ""}`,
        ls.running ? spin : btn(ex === "codex" ? "用 ChatGPT 账号登录" : "在浏览器里登录", "act", "ghost sm", 'data-step="ai-login" data-v="login"'));
      const more = [];
      if (ls.running || ls.started) more.push(btn("我已登录，检查一下", "check", "ghost sm", 'data-step="ai-login"'));
      if (d.ide && d.ide.present && !d.ide.enabled) more.push(link("用 Kiro IDE 的登录", "act", 'data-step="ai-login" data-v="use_ide"'));
      return h + (more.length ? `<div class="row">${more.join("")}</div>` : "");
    }
    if (!rc) return mini(`${esc(name)} 已登录`, `<span class="pill ok">✓</span>`);
    if (rc.done) return mini(`${esc(name)} 安全检查通过：只能在你选的文件夹里干活`, `<span class="pill ok">✓</span>`);
    const bad = failed(rc.result);
    if (bad && !rc.running) return mini(`<b>${esc(name)} 的安全检查没通过</b>：${esc((bad.fix || {}).title || "")}${bad.fix ? "。" + esc(bad.fix.text) : ""}`, btn("再试一次", "check", "ghost sm", 'data-step="ws-verify"'));
    return mini(`${esc(name)} 正在做安全检查（约 1 分钟），不用等`, spin);
  }
  function screen2(v) {
    const g = stage(v, "chat");
    const chatSteps = (g ? g.steps : []).filter((s) => !["ai-inst", "ai-login", "ws-verify"].includes(s.key));
    const ch = (v.flow || {}).channel;
    const ids = chatSteps.map((s) => ({ ...s, id: s.key.split("/")[1] }));
    let h = `<h1>${esc(upTo(ch))}</h1><p class="lead">AgentRelay 通过一个${ch === "dingtalk" ? "钉钉" : " Lark "}机器人和你私聊，以后就在这个私聊里派活。</p>`;
    if (Z.st.error) h += `<div class="err">${esc(Z.st.error)}</div>`;
    const larkIDs = ["lk-scan", "lm-app", "lo-own"];
    if (ch === "lark" && ids.some((s) => larkIDs.includes(s.id))) {
      const scan = ids.find((s) => s.id === "lk-scan"), own = ids.find((s) => s.id === "lo-own");
      const chatDone = ids.filter((s) => !s.optional && s.id !== "menu").every((s) => s.done || s.skipped);
      if (!chatDone || own) h += seg(v, ids, (scan || own || ids[0]).key);
      if (own) h += ownHTML(own);
      else if (scan) h += scanHTML(scan);
      else h += manualHTML(ids);
      const pub = ids.find((s) => s.id === "lk-pub");
      if (scan && scan.done && pub && !pub.done && (pub.alt || []).some((a) => a.id === "approved")) h += genericStep(pub);
    } else {
      h += chatSteps.map(genericStep).join("");
    }
    h += `<div class="muted small zlabel">AI 助手</div>${aiPanel(v)}`;
    const ready = g && g.done;
    h += `<div class="foot">${btn("下一步", "screen", "", `data-v="try" ${ready ? "" : "disabled"}`)}<span class="hint">${ready ? `下一步：在${esc(inChat(ch))}里发一句话试试` : "机器人连上、AI 助手登录好就能继续"}</span>${link("← 上一步", "screen", 'data-v="env"')}</div>`;
    return h;
  }

  /* ---------- screen 3 ---------- */
  function timeline(at, extra) {
    const items = ["收到你的消息", "确认是你本人", "AI 正在这台 Mac 上干活", "做完了，结果已经发到 Lark"];
    return `<ul class="tl">${items.map((t, i) => `<li class="${i < at || at >= 4 ? "ok" : i === at ? "on" : ""}"><i></i>${esc(t)}${i === 2 && extra ? esc(extra) : ""}</li>`).join("")}</ul>`;
  }
  function screen3(v) {
    const t = find(v, "t-first"), done = find(v, "t-done");
    const ch = (v.flow || {}).channel;
    let h = "";
    if (Z.st.error) h += `<div class="err">${esc(Z.st.error)}</div>`;
    const cv = (t && t.data) || {};
    if (t && t.done && done) {
      const ft = (done.data || {}).first;
      const state = ft ? ft.state : "done";
      const at = !ft ? 4 : state === "done" ? 4 : ["running", "waiting_approval"].includes(state) ? 2 : state === "not_done" || state === "needs_owner" ? 3 : 2;
      const fin = !ft || ["done", "not_done", "needs_owner"].includes(state);
      h += `<h1>${fin ? "可以用了" : `在${esc(inChat(ch))}里发一句话试试`}</h1><p class="lead">${fin ? `结果已经在${esc(inChat(ch))}上了。` : `看${esc(inChat(ch))}：卡片会从「正在做」变成「做完了」。`}</p>`;
      if (ft) h += timeline(at, state === "waiting_approval" ? " · 等你在手机上确认" : "");
      if (state === "not_done" || state === "needs_owner") h += `<div class="tip w"><b>这一次没做完</b>看手机上的卡片写了什么原因。连接本身没问题，可以接着发别的事。</div>`;
      if (fin) h += `<div class="done-line">可以用了。以后在${esc(inChat(ch))}里直接说要做什么就行。</div><div class="tip info">接着说，就是接着这件事做；发 <b>/new 内容</b> 开一件新的事；发 <b>停止</b> 停下来；忘了就发「帮助」。</div>`;
      h += `<div class="foot">${btn("完成", "finish", fin ? "" : "ghost")}<span class="hint">之后双击 AgentRelay 打开的就是控制台</span></div>`;
      return h;
    }
    if (cv.mode !== "contact") {
      // DingTalk: the verification code, unchanged.
      h += `<h1>在${esc(inChat(ch))}里发一句话试试</h1><p class="lead">把下面这句话发给机器人，看手机上的卡片。</p>`;
      if (t) h += genericStep(t);
      return h;
    }
    const lead = { wait: "手机或电脑上的 Lark 都行。不知道说什么，可以照抄下面一句：", got: "看 Lark：机器人回了一张卡片，点上面的「是我，开始干活」。", confirm: "Lark 上点好了。是你刚发的话吗？在这里也点一下「是我」。", bound: "确认好了，马上开始干活。" }[cv.phase] || "";
    h += `<h1>在 Lark 里发一句话试试</h1><p class="lead">${esc(lead)}</p>`;
    if (cv.phase === "wait") {
      h += `<div class="open">${cv.qr ? `<div class="qr"><img alt="用手机 Lark 扫码打开和机器人的私聊" src="${esc(cv.qr)}"></div>` : ""}<div class="grow"><b>打开和 ${esc(cv.bot || "机器人")} 的私聊</b>用手机 Lark 扫这个码；或者用这台 Mac 上的 Lark。</div>${cv.link && cv.lark_app ? ext("打开电脑上的 Lark", cv.link) : ""}</div>`;
      h += `<div class="say">${(cv.says || []).map((x) => `<button data-a="copy" data-text="${esc(x)}"><span class="t">「${esc(x)}」</span><em>点一下复制，再到 Lark 里发出</em></button>`).join("")}</div>`;
    }
    const c = cv.candidate;
    if (c && (cv.phase === "got" || cv.phase === "confirm")) {
      h += `<div class="cand"><b>${esc(c.summary)}</b>${c.auto ? `<div class="small">在 Lark 上点一下卡片上的「是我，开始干活」就行。</div>` : `<div class="small">${c.phone ? "Lark 上已经点了「是我」。" : "在 Lark 上点卡片上的「是我，开始干活」，"}也在这里确认一下是你本人。确认后只处理这个账号的消息。</div><div class="row">${btn("是我", "act", "sm", 'data-step="t-first" data-v="yes"')}${btn("不是我", "act", "ghost sm", 'data-step="t-first" data-v="no"')}</div>`}</div>`;
    }
    if (cv.checking) h += `<div class="tip ${cv.check_err ? "w" : "info"}">${cv.check_err ? `<b>AI 助手的安全检查没通过</b>${esc(cv.check_err)}<div class="row">${btn("回去看看", "screen", "ghost sm", 'data-v="chat"')}</div>` : "AI 助手的安全检查还在做，做完就开始干活（约 1 分钟）。"}</div>`;
    const bad = failed(t.result);
    if (bad) h += fixHTML(bad, t.key);
    const at = { wait: 0, got: 1, confirm: 1, bound: 2 }[cv.phase] || 0;
    h += timeline(at);
    if (cv.phase === "wait") h += `<p class="small muted">收不到回复？检查机器人的私聊是不是发对了；用自己的应用时，确认事件订阅和发布都做好了。</p>`;
    return h;
  }

  /* ---------- the phone on the side ---------- */
  function phone(v, scr) {
    const top = `<div class="notch">9:41</div><div class="ph-top"><span class="av">AR</span>AgentRelay</div>`;
    const input = (t) => `<div class="ph-in"><div>${esc(t || "发消息…")}</div></div>`;
    if (scr === "env") return `<div class="notch">9:41</div><div class="home-ph"><div class="big">📱</div>这一步不用动手机</div>`;
    if (scr === "chat") {
      const scan = steps(v).find((s) => s.key === "lark/lk-scan");
      if (scan && !scan.done) return `<div class="notch">9:41</div><div class="scan"><div class="fr"></div>对准电脑上的二维码</div>`;
      return `<div class="notch">9:41</div><div class="home-ph"><div class="big">💻</div>这一步在电脑上做</div>`;
    }
    const t = find(v, "t-first"), cv = (t && t.data) || {}, c = cv.candidate;
    const said = c ? c.text : "看看这个项目是做什么的";
    if (!t || cv.mode !== "contact") return top + `<div class="ph-body"></div>` + input();
    if (t.done) return top + `<div class="ph-body"><div class="bub me">${esc(said)}</div><div class="pcard"><div class="hd blue">连上了你的 Mac</div><div class="bd"><p>确认是你本人。</p></div><button class="bt dis">✓ 是我</button></div><div class="pcard"><div class="hd green">正在做 / 做完了</div><div class="bd"><p>进度和结果都在这张卡片上。</p></div></div></div>` + input();
    if (cv.phase === "wait") return top + `<div class="ph-body"><div class="hint-ph">机器人建好了，发一句话试试</div></div>` + input("看看这个项目是做什么的…");
    return top + `<div class="ph-body"><div class="bub me">${esc(said)}</div><div class="pcard"><div class="hd blue">连上了你的 Mac</div><div class="bd"><p>收到。开始之前确认一下：是你本人在用吗？</p></div><button class="bt ${c && c.phone ? "dis" : "tap"}">${c && c.phone ? "已在 Lark 上确认" : "是我，开始干活"}</button></div></div>` + input();
  }

  /* ---------- page ---------- */
  function current(v) {
    const z = L(), resume = stageOf(v, v.resume);
    if (!z.screen || order.indexOf(resume) < order.indexOf(z.screen)) z.screen = resume;
    return z.screen;
  }
  function page(v) {
    const scr = current(v);
    const names = { env: "确认环境", chat: upTo((v.flow || {}).channel || L().chat || ""), try: "发消息试试" };
    const done = (id) => { const g = stage(v, id); return g && g.done; };
    const prog = order.map((id, i) => { const on = id === scr, dn = !on && order.indexOf(id) < order.indexOf(scr) && done(id); return `<span class="${on ? "on" : dn ? "done" : ""}"><b>${dn ? "✓" : i + 1}</b>${esc(names[id])}</span>`; }).join("");
    const main = scr === "env" ? screen1(v) : scr === "chat" ? screen2(v) : screen3(v);
    return `<div class="w3"><div class="w3-app">${banners(v)}<div class="w3-h"><div class="logo"><i>AR</i>AgentRelay</div><div class="prog">${prog}</div><div class="saved">✓ 进度会自动保存</div></div><div class="body"><div class="main">${main}<p class="small muted help">遇到问题？<a href="#" data-a="diag">复制诊断信息</a>，发给帮你安装的人。</p></div><div class="side"><div class="cap">你的手机上会看到</div><div class="phone"><div class="scr">${phone(v, scr)}</div></div></div></div></div></div>`;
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
      case "folder": z.open = ""; z.dirtyOK = false; return Z.act({ action: "act", step: "env", value: "folder", args: { path: value } });
      case "pick": z.open = ""; return Z.act({ action: "act", step: "env", value: "pick", args: { executor: envSel(d).exec } });
      case "pickpath": z.open = ""; return Z.act({ action: "act", step: "env", value: "pickpath", args: { executor: envSel(d).exec, path: val("#z-path") } });
      case "relook": return Z.act({ action: "act", step: "env", value: "relook" });
      case "dirtyok": z.dirtyOK = true; return Z.render();
      case "next1": {
        const sel = envSel(d);
        await Z.act({ action: "act", step: "env", value: "confirm", args: { channel: sel.chat, executor: sel.exec, folder: d.folder ? d.folder.path : "", branch: val("#z-branch") } });
        if (!Z.st.error) { z.screen = "chat"; window.scrollTo(0, 0); Z.render(); }
        return;
      }
      case "screen": z.screen = value; window.scrollTo(0, 0); return Z.render();
      case "banner": return value ? Z.act({ action: "act", step, value }) : Z.act({ action: "check", step });
      case "act": return Z.act({ action: "act", step, value });
      case "check": return Z.act({ action: "check", step });
      case "save": return Z.send("/api/credentials", { step, values: values(step) });
      case "finish": z.screen = ""; return Z.act({ action: "act", step: "t-done", value: "finish" });
    }
  }

  function init(o) { Object.assign(Z, o); }
  // isNew: the wizard has the three screens (not 「重新配置应用」 or
  // installing another AI helper from the console, which keep the steps).
  const isNew = (v) => v && v.mode === "wizard" && (v.stages || []).some((g) => g.id === "env");
  window.ARZ = { init, page, click, isNew, fast };
})();
