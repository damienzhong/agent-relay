"use strict";
// The console (控制台): what the owner sees after setup. 概览、任务、权限、
// 连接、通知、记录、帮助. The configured view (/api/state) carries lines,
// workspaces and settings; /api/console carries tasks, approvals and
// permissions; /api/console/audit the records.
(function () {
  const W = window.ARW, C = window.ARC;
  const { esc, req, pill } = W;
  const K = { tab: "home", data: null, audit: null, filter: "all", folder: 0, modal: null, toast: "", loading: false, teams: null, teamsAt: 0 };

  // The pages (v7): 总览, 对话, 等你拍板, a team, 工作站点, 记录 and 设置, whose
  // tabs are 通用, 权限, 连接, 通知 and 帮助 (the earlier pages, kept whole).
  const SETTINGS = [["general", "通用"], ["perm", "权限"], ["conn", "连接"], ["notify", "通知"], ["help", "帮助"]];
  const inSettings = (t) => SETTINGS.some(([k]) => k === t);
  const TITLES = { home: "", chat: "对话", inbox: "等你拍板", teams: "AI 团队", mem: "技能与记忆", evo: "进化", wt: "工作站点", log: "记录" };
  const ic = (n, cls) => `<svg class="i ${cls || ""}" aria-hidden="true"><use href="#i-${n}"/></svg>`;

  // ---- formatting
  const pad = (n) => String(n).padStart(2, "0");
  function when(ms) {
    if (!ms) return "";
    const d = new Date(ms), now = new Date();
    const hm = pad(d.getHours()) + ":" + pad(d.getMinutes());
    return d.toDateString() === now.toDateString() ? hm : `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
  }
  function dur(sec) {
    if (!sec) return "—";
    if (sec < 60) return sec + " 秒";
    const m = Math.floor(sec / 60), s = sec % 60;
    if (m < 60) return s ? `${m} 分 ${s} 秒` : `${m} 分钟`;
    return `${Math.floor(m / 60)} 小时 ${m % 60} 分`;
  }
  const credits = (c) => (c ? (Math.round(c * 100) / 100).toString() : "0");
  const waited = (ms) => { const m = Math.max(0, Math.round((Date.now() - ms) / 60000)); return m < 1 ? "刚刚发出" : m >= 60 ? `等了 ${Math.floor(m / 60)} 小时 ${m % 60} 分钟` : `等了 ${m} 分钟`; };
  function result(r) {
    if (r.state === "done") return pill("做完了", "ok");
    if (r.state === "needs_owner") return pill("要你回到电脑前", "bad");
    if (r.state === "not_done") return pill({ cancelled: "已中止", timed_out: "超时了", interrupted: "中断了", invalid_config: "配置有问题" }[r.reason] || "出错了", r.reason === "cancelled" ? "" : "bad");
    if (r.stopping) return pill("正在停下");
    if (r.state === "waiting_approval") return pill("等你确认", "wa");
    if (r.state === "queued") return pill("排队中");
    return pill("正在做", "blue");
  }
  const title = (r) => `#${r.number} ${esc(r.title || "（没有标题）")}`;

  // ---- data
  async function load(render) {
    if (K.loading) return;
    K.loading = true;
    try {
      const r = await fetch("/api/console", { credentials: "same-origin" });
      if (r.ok) K.data = await r.json();
      if (Date.now() - K.teamsAt > 8000 || !K.teams) await loadTeams();
      await loadPeer();
      // A saved form's message goes where the list is (savedNote); others up top.
      if (K.data && K.data.wt_note) { if (K.wtSaved && !K.wtSaved.note) K.wtSaved.note = K.data.wt_note; else K.toast = K.data.wt_note; }
      if (K.tab === "log" && K.filter !== "usage") await loadAudit(false);
    } catch (e) { /* the state request reports a lost connection */ }
    K.loading = false;
    render();
    // 工作站点 while a background check runs: read again until it is done.
    clearTimeout(K.wtTimer);
    if (K.tab === "wt" && live()) K.wtTimer = setTimeout(() => { if (K.tab === "wt") load(render); }, 3000);
  }
  // loadTeams reads the AI teams for 总览, 等你拍板 and the sidebar.
  async function loadTeams() {
    try {
      const r = await fetch("/api/console/teams/digest", { credentials: "same-origin" });
      if (r.ok) { K.teams = await r.json(); K.teamsAt = Date.now(); }
    } catch (e) { /* the state request reports a lost connection */ }
  }
  // loadPeer reads 另一台电脑 (两台电脑平级): the cards the owner's other
  // computer waits on, through the owner's private chat with its bot.
  async function loadPeer(fresh) {
    try {
      const r = await fetch("/api/console/peer" + (fresh ? "?fresh=1" : ""), { credentials: "same-origin" });
      if (r.ok) K.peer = Object.assign({}, await r.json(), { bots: K.peer && K.peer.bots });
    } catch (e) { /* the state request reports a lost connection */ }
  }
  async function peerPost(body) {
    const r = await fetch("/api/console/peer", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": window.ARChat.csrf() }, body: JSON.stringify(body) });
    const v = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(v.error || "没有成功，再试一次。");
    return v;
  }
  // peerClick handles 另一台电脑's buttons: the result is said next to them
  // (K.peerNote), and a button being sent cannot be pressed again.
  function peerClick(val, render) {
    const [op, i, j] = val.split(":");
    const p = K.peer || {}, item = (p.items || [])[Number(i)];
    const run = (busy, body) => {
      if (K.peerBusy) return;
      K.peerBusy = busy; K.peerNote = null; render();
      peerPost(body).then((v) => { K.peer = Object.assign({}, v, { bots: null }); K.peerNote = { at: busy, ok: true, text: v.notice || "好了。" }; })
        .catch((e) => { K.peerNote = { at: busy, ok: false, text: e.message, keep: body.text }; })
        .finally(() => { K.peerBusy = ""; render(); });
    };
    switch (op) {
      case "tap": if (item && item.buttons[Number(j)]) run(`tap:${i}:${j}`, { op: "tap", message_id: item.message_id, button: item.buttons[Number(j)].text }); return;
      case "say": {
        const el = document.getElementById(item ? `peer-say-${i}` : "peer-say-new"), text = el ? el.value.trim() : "";
        if (!text) { K.peerNote = { at: `say:${i || ""}`, ok: false, text: "先写一句话。" }; render(); return; }
        run(`say:${i || ""}`, item ? { op: "say", message_id: item.message_id, text } : { op: "say", text });
        return;
      }
      case "refresh": K.peerBusy = "refresh"; render(); loadPeer(true).finally(() => { K.peerBusy = ""; render(); }); return;
      case "bots":
        K.peerBusy = "bots"; K.peerNote = null; render();
        fetch("/api/console/peer?bots=1", { credentials: "same-origin" }).then((r) => r.json()).then((v) => {
          K.peer = Object.assign({}, K.peer, { bots: v.bots || [] });
          if (v.error) K.peerNote = { at: "bots", ok: false, text: v.error };
        }).catch(() => { K.peerNote = { at: "bots", ok: false, text: "连不上 AgentRelay 后台，确认它在运行后再试。" }; }).finally(() => { K.peerBusy = ""; render(); });
        return;
      case "connect": {
        const chat = (document.getElementById("peer-bot") || {}).value, name = (document.getElementById("peer-name") || {}).value || "";
        if (!chat) { K.peerNote = { at: "connect", ok: false, text: "先选一个机器人。" }; render(); return; }
        run("connect", { op: "connect", chat_id: chat, name });
        return;
      }
      case "disconnect":
        if (confirm(`断开「${p.name || "另一台电脑"}」？这台电脑不再显示它等你处理的事；那台电脑照常干活，手机上照样能控制它。`)) run("disconnect", { op: "disconnect" });
        return;
    }
  }
  const peerNoteAt = (at) => { const n = K.peerNote; return n && n.at === at ? `<span class="ar-pn ${n.ok ? "ok" : "bad"}">${esc(n.text)}</span>` : ""; };
  // peerItems are the other computer's cards in 等你拍板's rows.
  function peerItems() {
    const p = K.peer;
    if (!p || !p.set) return [];
    return (p.items || []).map((x) => ({ icon: "mac", title: `${p.name} · ${x.title}`, note: x.subtitle || (x.body || "").split("\n")[0], btn: "去看看", a: "ktab:inbox", full: true }));
  }
  // peerBox is 另一台电脑 on 等你拍板: each card it waits on with its
  // buttons and a line to say something under it.
  function peerBox() {
    const p = K.peer;
    if (!p || !p.set) return "";
    const busy = K.peerBusy || "";
    let h = `<div class="ar-sec"><h2>${ic("mac", "s")} ${esc(p.name)}</h2><span class="ar-note">经 Lark 转给「${esc(p.bot)}」 · 以你的身份发，手机 Lark 里也看得到</span><button class="ar-more" data-a="kpeer:refresh" ${busy ? "disabled" : ""}>${busy === "refresh" ? "正在读…" : "刷新"}</button></div>`;
    if (p.error) h += `<div class="card ar-empty ar-warnbox">${ic("alert")}<div><b>读不到「${esc(p.name)}」的消息</b><p>${esc(p.error)}</p></div><button class="b sm" data-a="kpeer:refresh" ${busy ? "disabled" : ""}>再试一次</button></div>`;
    else if (!(p.items || []).length) h += `<div class="card ar-empty">${ic("check", "l")}<div><b>「${esc(p.name)}」没有等你处理的事</b><p>它发来要你定的卡片会出现在这里。</p></div></div>`;
    (p.items || []).forEach((x, i) => {
      const btns = (x.buttons || []).map((b, j) => `<button class="b sm ${j === 0 ? "pri" : ""}" data-a="kpeer:tap:${i}:${j}" ${b.disabled || busy ? "disabled" : ""}>${busy === `tap:${i}:${j}` ? "正在发…" : esc(b.text)}</button>`).join("");
      const tapNote = (x.buttons || []).map((b, j) => peerNoteAt(`tap:${i}:${j}`)).join("");
      const kept = K.peerNote && K.peerNote.at === `say:${i}` && !K.peerNote.ok ? K.peerNote.keep || "" : "";
      h += `<div class="card ar-peer"><div class="ar-ph"><b>${esc(x.title)}</b>${x.subtitle ? `<span class="ar-note">${esc(x.subtitle)}</span>` : ""}<span class="ar-note ar-push">${esc(ago(x.at))}</span></div>
        ${x.body ? `<div class="ar-pb">${esc(x.body)}</div>` : ""}
        <div class="row">${btns || `<span class="ar-note">这件事要在「${esc(p.name)}」上处理，也可以回一句给它</span>`}${tapNote}</div>
        <div class="row ar-ps"><input id="peer-say-${i}" class="grow" maxlength="2000" placeholder="回一句给它……" value="${esc(kept)}"><button class="b sm" data-a="kpeer:say:${i}" ${busy ? "disabled" : ""}>${busy === `say:${i}` ? "正在发…" : "发送"}</button>${peerNoteAt(`say:${i}`)}</div></div>`;
    });
    return h;
  }
  // peerCard is 另一台电脑 in 设置 → 通用: connect the other computer by
  // its bot, or say which one is connected.
  function peerCard() {
    const p = K.peer || {}, busy = K.peerBusy || "";
    let h = `<div class="card ar-bx"><h2>${ic("link", "s")} 另一台电脑</h2>`;
    if (p.set) {
      h += `<div class="ar-mc">${ic("mac")}<div><b>${esc(p.name)}</b><div class="ar-note">经 Lark 转给「${esc(p.bot)}」${p.error ? " · " + esc(p.error) : ` · ${(p.items || []).length} 件等你处理`}</div></div><button class="b sm" data-a="kpeer:disconnect" ${busy ? "disabled" : ""}>${busy === "disconnect" ? "正在断开…" : "断开"}</button></div>`;
      h += `<div class="ar-note ar-gap8">它等你处理的事在「等你拍板」里，点选项、回一句都以你的身份发到它的机器人，跟你在手机上点一样。那台电脑也要装新版 AgentRelay，才认这里点的按钮。</div>${peerNoteAt("disconnect")}${peerNoteAt("connect")}</div>`;
      return h;
    }
    h += `<div class="ar-note">另一台电脑也装了 AgentRelay、连着同一个 Lark 时，在这里选它的机器人。之后它等你处理的事会出现在这台的「等你拍板」里，在这里就能点、能回一句，不用切过去。</div>`;
    if (!p.bots) h += `<div class="row ar-gap8"><button class="b sm pri" data-a="kpeer:bots" ${busy ? "disabled" : ""}>${busy === "bots" ? "正在读你的 Lark 私聊…" : "选另一台电脑的机器人"}</button>${peerNoteAt("bots")}</div>`;
    else if (!p.bots.length && K.peerNote && K.peerNote.at === "bots" && !K.peerNote.ok) h += `<div class="row ar-gap8">${peerNoteAt("bots")}<button class="b sm" data-a="kpeer:bots" ${busy ? "disabled" : ""}>${busy === "bots" ? "正在读你的 Lark 私聊…" : "补好了，再试一次"}</button></div>`;
    else if (!p.bots.length) h += `<div class="row ar-gap8"><span class="ar-note">你的 Lark 里没找到别的机器人私聊。先在手机 Lark 里给另一台电脑的机器人发一句话，再</span><button class="b sm" data-a="kpeer:bots" ${busy ? "disabled" : ""}>重新找</button>${peerNoteAt("bots")}</div>`;
    else h += `<div class="ar-li"><div class="grow"><b>它的机器人</b><div class="ar-note">你和它的私聊；这台电脑自己的机器人不在里面</div></div><select id="peer-bot">${p.bots.map((b) => `<option value="${esc(b.chat_id)}">${esc(b.name)}</option>`).join("")}</select></div>
      <div class="ar-li"><div class="grow"><b>叫它什么</b><div class="ar-note">写在每件事前面，例如「公司电脑」</div></div><input id="peer-name" maxlength="20" placeholder="另一台电脑"></div>
      <div class="row ar-gap8"><button class="b sm pri" data-a="kpeer:connect" ${busy ? "disabled" : ""}>${busy === "connect" ? "正在连…" : "连上"}</button>${peerNoteAt("connect")}${peerNoteAt("bots")}</div>`;
    return h + `</div>`;
  }
  // 安全概览 (借鉴清单 48): read when the 权限 page opens.
  async function loadSec() {
    try { const r = await fetch("/api/console/security", { credentials: "same-origin" }); K.sec = r.ok ? await r.json() : { error: true }; }
    catch (e) { K.sec = { error: true }; }
  }
  function secBox() {
    const s = K.sec;
    if (!s) return `<div class="card k-sec"><span class="small muted">正在读安全概览…</span></div>`;
    if (s.error) return `<div class="card k-sec"><span class="small muted">安全概览读不到，刷新页面再试一次。</span></div>`;
    const a = s.audit || {};
    const chain = !a.hashed ? ["还没有带哈希的记录", "升级后写的第一条记录开始上链", ""] : a.ok ? ["审计记录完整", `${a.hashed} 条都对得上哈希链${a.rows > a.hashed ? `（另有 ${a.rows - a.hashed} 条是升级前写的，没有哈希）` : ""}`, "ok"] : ["审计记录对不上", `${a.why || "哈希链断了"}（第 ${a.broken} 条）。记录可能被人删过或改过。`, "bad"];
    const n = (v, t, sub, cls = "") => `<div class="k-secn ${cls}"><b>${v}</b><span>${t}</span>${sub ? `<small>${sub}</small>` : ""}</div>`;
    return `<div class="card k-sec"><div class="ct"><span>${ic("shield", "s")} 安全概览</span><span class="small muted">这 7 天 · 本机直接查的</span></div>
      <div class="k-secg">${n(s.red_lines.length, "条红线", s.full_access ? "完全权限开着，现在不生效" : "不管开关怎么设都不做", s.full_access ? "warn" : "")}${n(s.denied, "次拦下", "按规矩不做的")}${n(s.asked, "次先问你", s.declined ? `你拒了 ${s.declined} 次` : "")}${n(s.files, "个文件没发出去", "被挡下，没发到手机")}</div>
      <div class="k-secc ${chain[2]}">${ic(chain[2] === "bad" ? "alert" : chain[2] === "ok" ? "check" : "lock", "s")}<div><b>${esc(chain[0])}</b><span>${esc(chain[1])}</span></div></div>
      <details class="k-secd"><summary>看是哪几条红线</summary><div>${s.red_lines.map((t) => `<span class="pill">${esc(t)}</span>`).join("")}</div></details></div>`;
  }

  async function loadAudit(more) {
    const rows = more && K.audit ? K.audit.rows : [];
    const before = more && rows.length ? rows[rows.length - 1].id : 0;
    const r = await fetch(`/api/console/audit?filter=${encodeURIComponent(K.filter)}&before=${before}`, { credentials: "same-origin" });
    if (!r.ok) return;
    const v = await r.json();
    K.audit = { rows: rows.concat(v.rows || []), more: v.more };
  }

  // ---- status
  function status(v) {
    const c = v.configured, lines = c.lines || [];
    const bad = lines.find((l) => l.state === "paused" || l.reconfigure_text || l.no_workspace);
    if (bad) {
      const what = bad.state === "paused" ? (bad.reason_text || "需要回到电脑前处理") : bad.reconfigure_text ? "连不上 " + bad.channel_name : "还没有给 AI 选文件夹";
      return { kind: "bad", title: what, text: bad.state === "paused" ? "手机上派的活会先排着，处理好以后接着做。" : "处理好之前不接新的活。", line: bad };
    }
    if (c.intake !== "open") return { kind: "off", title: "已暂停接活", text: "手机上发来的新活会回一句「暂停中」，不会去做。停止和确认照常处理。" };
    const l = lines[0] || {};
    const folders = (c.workspaces || []).reduce((n, w) => n + (w.folders || []).length, 0);
    return { kind: "ok", title: `正在运行，可以在 ${esc(l.channel_name || "聊天工具")} 上派活了`, text: `${esc(l.channel_name || "")} · ${esc(l.executor_name || "")} · ${folders} 个文件夹` };
  }

  // ---- the shell (v7): a top bar, the sidebar, the page.
  const homePath = (p) => { const h = (K.view && K.view.configured && K.view.configured.home) || ""; return h && p && p.startsWith(h) ? "~" + p.slice(h.length) : p || ""; };
  // projects are the AI teams by project folder, each with its color (the
  // order the projects first appear in) and its name: the workspace's
  // when one has the folder, else the folder's.
  function projects() {
    const out = [], c = (K.view && K.view.configured) || {};
    for (const t of K.teams || []) {
      let p = out.find((x) => x.path === t.project);
      if (!p) {
        const ws = (c.workspaces || []).find((w) => (w.folders || []).some((f) => f.path === t.project));
        p = { path: t.project, name: ws ? ws.name : t.project.split("/").filter(Boolean).pop() || t.project, color: out.length % 5, teams: [] };
        out.push(p);
      }
      p.teams.push(t);
    }
    return out;
  }
  const projectOf = (tid) => projects().find((p) => p.teams.some((t) => t.id === tid));
  const activeWork = (w) => !["closed", "cancelled", "draft"].includes(w.state);
  const busyTeams = () => (K.teams || []).filter((t) => t.works.some(activeWork));
  function quotaLeft() {
    const q = K.data && K.data.quota;
    if (!q || !q.known || !q.limit) return null;
    return Math.max(0, Math.round(((q.limit - q.used) / q.limit) * 100));
  }
  function topBar(v) {
    const s = status(v), title = inSettings(K.tab) ? "设置" : K.tab === "teams" ? teamName() : TITLES[K.tab];
    const c = (K.data && K.data.counts) || {};
    let pill;
    if (s.kind === "bad") pill = `<a href="#" class="pill warn" data-a="ktab:conn" title="${esc(s.text)}"><span class="dot o"></span>${esc(s.title)}</a>`;
    else if (s.kind === "off") pill = `<a href="#" class="pill" data-a="ktab:general"><span class="dot g"></span>已暂停接活</a>`;
    else if (busyTeams().length) pill = `<a href="#" class="pill ok" data-a="ktab:home"><span class="dot"></span>${busyTeams().length} 个团队在干活</a>`;
    else if (c.running) pill = `<a href="#" class="pill blue" data-a="ktab:chat"><span class="dot c2"></span>${c.running} 件在做</a>`;
    else pill = `<span class="pill ok"><span class="dot"></span>正在运行</span>`;
    const act = activity().find((a) => a[2] && a[0] === "wt");
    const left = quotaLeft();
    // In AgentRelay's own window the title is the window's; the status stays here.
    appTitle("AgentRelay" + (title ? " · " + title : ""), []);
    const d = K.data || {};
    const cmd = `<button type="button" class="ar-cmdk" data-a="kzpal" title="搜对话、团队、设置，或者直接说一句（⌘K）">${ic("eye", "s")}<span>搜对话、团队、设置，或说一句…</span><kbd>⌘K</kbd></button>`
      + (d.shot ? `<button type="button" class="ar-shot" data-a="kzshot" ${K.shooting ? "disabled" : ""} title="拖一个框截屏，图直接附到对话的输入框">${ic("mac", "s")} ${K.shooting ? "截屏中…" : "截屏"}</button>` : "");
    const e = d.evo;
    const evo = e ? `<a href="#" class="ar-evop ${e.kind === "switch" ? "org" : ""}" data-a="ktab:evo" title="到「进化」页">${ic(e.kind === "up" ? "spark" : e.kind === "trial" ? "swap" : "hand", "s")}${esc(e.text)}</a>` : "";
    return `<header class="ar-top"><div class="ar-tt">AgentRelay${title ? " · " + esc(title) : ""}</div><div class="ar-tc">${cmd}</div><div class="ar-tr">${act ? `<a href="#" data-a="ktab:wt"><span class="spin"></span> ${esc(act[1])}</a>` : ""}${connChips(v)}${evo}${pill}${left == null ? "" : `<span>额度剩 ${left}%</span>`}</div></header>`;
  }
  // shot is 截屏: the owner drags a box; the picture goes to the message
  // box of 对话 (the open conversation, else a new one).
  async function shot(render) {
    if (K.shooting) return;
    K.shooting = true; K.toast = ""; render();
    try {
      const r = await fetch("/api/console/screenshot", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": window.ARChat.csrf() }, body: "{}" });
      const v = await r.json().catch(() => ({}));
      if (!r.ok) K.toast = v.error || "没截成，再试一次。";
      else if (!v.cancelled && v.data) {
        if (K.tab !== "chat") { K.tab = "chat"; window.ARChat.load(); }
        window.ARChat.attach({ name: v.name, kind: "image", data: v.data });
      }
    } catch (e) { K.toast = "连不上 AgentRelay 后台，确认它在运行后再试。"; }
    K.shooting = false;
    render();
  }
  // conn are the top bar's connections: each chat app of a line (手机) and
  // each AI helper a line uses, a green dot when fine; a click goes to 设置
  // → 连接.
  function connChips(v) {
    const c = (v && v.configured) || {}, lines = c.lines || [];
    const out = [], seen = {};
    for (const l of lines) {
      if (seen["c" + l.channel]) continue;
      seen["c" + l.channel] = 1;
      const bad = l.reconfigure_text || l.offline || l.state === "paused";
      out.push(`<a href="#" class="ar-conn" data-a="ktab:conn" title="${esc(bad ? (l.reconfigure_text || l.reason_text || "手机 " + l.channel_name + " 连不上") : "手机 " + l.channel_name + " 已连")}"><i class="${bad ? "bad" : ""}"></i><span>手机 · ${esc(l.channel_name)}</span></a>`);
    }
    for (const x of c.executors || []) {
      if (!lines.some((l) => l.executor === x.executor) || seen["e" + x.executor]) continue;
      seen["e" + x.executor] = 1;
      const ok = x.ready;
      const left = x.executor === "kiro" ? quotaLeft() : null;
      out.push(`<a href="#" class="ar-conn" data-a="ktab:conn" title="${esc(ok ? x.name + " 已登录" + (left == null ? "" : " · 额度剩 " + left + "%") : x.name + " 没登录或登录过期，点了去重新登录")}"><i class="${ok ? "" : "warn"}"></i><span>${esc(x.name)}</span></a>`);
    }
    return out.join("");
  }
  // appTitle tells AgentRelay's own window what its title bar shows (the
  // page's top bar is hidden there): the page, and the status on the right.
  let appTitled = "";
  function appTitle(title, parts) {
    const h = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.agentrelay;
    if (!h) return;
    const div = document.createElement("div");
    const status = parts.filter(Boolean).map((p) => { div.innerHTML = p; return div.textContent.trim(); }).filter(Boolean).join("　");
    const key = title + "|" + status;
    if (key === appTitled) return;
    appTitled = key;
    try { h.postMessage({ op: "title", title, status }); } catch (e) { /* the window is closing */ }
  }
  const teamName = () => { const t = (K.teams || []).find((x) => x.id === window.ARTeams.current()); return t ? t.name : "AI 团队"; };
  function nav(v) {
    const n = inboxItems(v).length;
    const b = (tab, icon, text, extra, on) => `<button class="${on ?? K.tab === tab ? "on" : ""}" data-a="ktab:${tab}">${ic(icon)}<span>${text}</span>${extra || ""}</button>`;
    let h = b("home", "home", "总览") + b("chat", "msg", "对话") + b("inbox", "hand", "等你拍板", n ? `<span class="ar-bd">${n}</span>` : "");
    h += `<div class="ar-grp">项目 · 团队</div>`;
    for (const p of projects()) for (const t of p.teams) {
      const on = K.tab === "teams" && window.ARTeams.current() === t.id;
      h += `<button class="ar-team ${on ? "on" : ""}" data-a="kteam:${t.id}">${ic("users")}<span>${esc(t.name)}<small>${esc(t.modules.join(" · ") || p.name)}</small></span><span class="ar-sd c${p.color}"></span></button>`;
    }
    h += `<button class="ar-add" data-a="kteam:new">${ic("plus")}<span>新建团队</span></button><div class="ar-grp"></div>`;
    const mp = window.ARMem.proposed();
    h += b("mem", "book", "技能与记忆", mp ? `<span class="ar-bd blue">${mp}</span>` : "") + b("evo", "spark", "进化") + b("wt", "link", "工作站点") + b("log", "doc", "记录") + b("general", "set", "设置", "", inSettings(K.tab));
    return `<nav class="ar-nav">${h}</nav>`;
  }
  function who(v) {
    const d = K.data || {}, c = v.configured, s = status(v);
    const name = d.computer || "这台 Mac";
    const chans = (c.lines || []).filter((l) => !l.reconfigure_text && !l.offline).map((l) => l.channel_name);
    const text = s.kind === "bad" ? esc(s.title) : `在线${chans.length ? " · 手机已连 " + esc(chans.join("、")) : ""}`;
    const av = (d.owner || name).trim().charAt(0) || "我";
    return `<div class="ar-who"><div class="ar-av">${esc(av)}</div><div><b>${esc(name)}</b><small><span class="dot ${s.kind === "bad" ? "o" : s.kind === "off" ? "g" : ""}"></span>${text}</small></div></div>`;
  }

  // ---- shared blocks
  // SITE_WRITE starts the summary of a work site write (wt.ConfirmPrefix):
  // its first line is the site and environment, then the request.
  const SITE_WRITE = "工作站点写操作：";
  function approvalWhat(p) {
    const s = p.summary || "";
    if (!s.startsWith(SITE_WRITE)) return `<div class="k-what mono">${esc(p.workspace)} · ${esc(s)}</div>`;
    const [site, ...req] = s.slice(SITE_WRITE.length).split("\n");
    const prod = /· 生产$/.test(site);
    return `<div class="k-what"><div class="${prod ? "k-prod" : ""}">站点：${prod ? "<b>" : ""}${esc(site)}${prod ? "</b>" : ""}</div><pre class="mono k-req">${esc(req.join("\n"))}</pre><div class="small muted">这是 AgentRelay 按 AI 真正要发的请求列出来的。同意只放行这一个请求；10 分钟没回按不同意。</div></div>`;
  }
  function approvalCard(p) {
    return `<div class="k-appr"><div class="k-ah">${pill("等你确认", "wa")}<b>${title(p)}</b><span class="small muted">${waited(p.since)}，等你回复</span></div>
      <p>AI 想做：${esc(p.rule_title)}${p.proxied ? "（同意后由 AgentRelay 代为执行）" : ""}</p>${approvalWhat(p)}
      <div class="row"><button class="b pri" data-a="kappr:${p.approval_id}:approved">同意</button><button class="b" data-a="kappr:${p.approval_id}:declined">不同意</button><span class="small muted">在这里点和在聊天工具里点一样，只认第一次。</span></div></div>`;
  }
  function runningCard(r) {
    return `<div class="card k-run"><div class="row">${result(r)}<b class="grow">${title(r)}</b><span class="small muted">${esc(r.workspace)} · ${r.stopping ? "等 AI 停下来，停好后显示「已中止」" : r.state === "queued" ? "排队中" : "已经做了 " + dur(r.seconds)}</span>${r.state === "queued" || r.stopping ? "" : `<button class="b k-danger" data-a="kstop:${r.task_id}">中止</button>`}</div></div>`;
  }
  function table(rows) {
    if (!rows.length) return `<div class="small muted">还没有做完的事。</div>`;
    return `<table class="k-t"><tr><th>时间</th><th>任务</th><th>文件夹</th><th>结果</th><th>耗时</th><th>credits</th></tr>${rows.map((r) => `<tr><td>${when(r.at)}</td><td>${title(r)}${r.model || r.route ? `<div class="small muted">${esc([r.model, r.effort, r.route].filter(Boolean).join(" · "))}</div>` : ""}</td><td>${esc(r.workspace)}</td><td>${result(r)}</td><td>${dur(r.seconds)}</td><td>${credits(r.credits)}</td></tr>`).join("")}</table>`;
  }

  // ---- 总览: only to look at (v7 05-home). Talking, asking and new work
  // are on 对话.
  const greet = () => { const h = new Date().getHours(); return h < 5 ? "夜深了" : h < 11 ? "早上好" : h < 13 ? "中午好" : h < 18 ? "下午好" : "晚上好"; };
  function ago(ms) {
    if (!ms) return "";
    const m = Math.round((Date.now() - ms) / 60000);
    if (m < 2) return "刚刚";
    const d = new Date(ms), now = new Date();
    if (d.toDateString() === now.toDateString()) return pad(d.getHours()) + ":" + pad(d.getMinutes());
    const y = new Date(now); y.setDate(now.getDate() - 1);
    if (d.toDateString() === y.toDateString()) return "昨天";
    return `${d.getMonth() + 1} 月 ${d.getDate()} 日`;
  }
  // convTag is a conversation's tag: 在聊, 等你, 做完了, or how it ended.
  function convTag(r) {
    if (r.state === "waiting_approval" || r.state === "needs_owner") return ["等你", "wa"];
    if (r.state === "done") return ["做完了", "ok"];
    if (r.state === "not_done") return r.reason === "cancelled" ? ["已中止", ""] : ["出错了", "bad"];
    return ["在聊", "blue"];
  }
  // conversations are the tasks, newest first, each with its last round.
  function conversations() {
    const d = K.data || {}, seen = new Set(), out = [];
    for (const r of [...(d.running || []), ...(d.recent || [])].sort((a, b) => b.at - a.at)) {
      if (seen.has(r.task_id)) continue;
      seen.add(r.task_id);
      out.push(r);
    }
    return out;
  }
  // inboxItems are 等你拍板: everything only the owner can do, across the
  // phone tasks, the work sites, the lines and the AI teams. Each has the
  // one button that handles it.
  function inboxItems(v) {
    const d = K.data || {}, w = d.wt || {}, out = [];
    for (const p of d.pending || []) out.push({ icon: "send", title: `对话 · ${p.title || "#" + p.number}`, note: `AI 想做：${p.rule_title}，等你点头`, btn: "去看看", a: `kconv:${p.task_id}`, full: true });
    for (const x of w.writes || []) out.push({ icon: "alert", title: `工作站点 · ${x.name}`, note: x.env === "prod" ? "电脑上的 AI 想在生产上做写操作" : "电脑上的 AI 想做写操作", btn: "去看看", a: "ktab:inbox", full: true });
    for (const x of w.codes || []) out.push({ icon: "lock", title: `工作站点 · ${x.name}`, note: "自动登录要 OTP 验证码", btn: "填验证码", a: "ktab:inbox", full: true });
    if (w.enabled) for (const x of w.sites || []) if (x.login && x.login.state === "login") out.push({ icon: "link", title: `工作站点 · ${x.name}`, note: x.browser === "curl" ? "要粘贴 curl" : "要登录，AI 用到它时拿不到内容", btn: "去登录", a: "ktab:wt", full: true });
    for (const l of (v && v.configured && v.configured.lines) || []) {
      if (l.state !== "paused" && !l.reconfigure_text) continue;
      out.push({ icon: "alert", title: `${l.channel_name} · ${l.executor_name || ""}`, note: l.state === "paused" ? (l.reason_text || "要回到电脑前处理") : "连不上 " + l.channel_name + "，手机上派的活先排着", btn: "去处理", a: "ktab:conn", full: true });
    }
    out.push(...peerItems());
    for (const p of projects()) for (const t of p.teams) for (const x of t.works) {
      const r = window.ARTeams.digestRow(x);
      if (!r.owner) continue;
      const btn = /方案/.test(r.label) ? "看方案" : /审核|审稿/.test(r.label) ? "看设计稿" : /体验/.test(r.label) ? "去体验" : /授权/.test(r.label) ? "去授权" : /决定|回复/.test(r.label) ? "去决定" : "去处理";
      out.push({ icon: /审核/.test(r.label) ? "doc" : /决定/.test(r.label) ? "alert" : "users", title: `${p.name} · ${x.title}`, note: r.next || r.label, btn, a: `kwork:${t.id}:${x.id}`, project: p.path, gate: r.label, since: x.updated || 0 });
    }
    return out;
  }
  const inboxRow = (x) => `<div class="ar-wt"><div class="ar-ic">${ic(x.icon, "s")}</div><div><b>${esc(x.title)}</b><div class="ar-note">${esc(x.note)}</div></div><button class="b sm acc" data-a="${esc(x.a)}">${esc(x.btn)}</button></div>`;
  function projectCard(p, items) {
    const waiting = items.filter((x) => x.project === p.path).length;
    const rows = [];
    for (const t of p.teams) for (const w of t.works) {
      const r = window.ARTeams.digestRow(w);
      const cls = r.tone === "wa" ? "stuck" : r.tone === "ac" ? "run" : r.tone === "ok" ? "ok" : r.tone === "bad" ? "bad" : "";
      const dots = r.stages.map((x) => `<i class="${x.done ? "d" : x.now ? "n" : ""} ${x.gate ? "g" : ""}" title="${esc(x.t)}"></i>`).join("");
      rows.push(`<div class="ar-tr3" data-a="kwork:${t.id}:${w.id}"><span class="ar-tchip" title="${esc(t.name + " · " + (w.module_name || ""))}">${esc(w.module_name || t.name)}</span><span class="ar-gl" title="${esc(w.title)}">${esc(w.title)}</span><span class="dts">${dots}</span><span class="ar-ss ${cls}" title="${esc(r.next)}">${esc(r.label)}${r.next && r.next !== r.label ? " · " + esc(r.next) : ""}</span></div>`);
    }
    const first = p.teams[0];
    const body = rows.length ? rows.slice(0, 6).join("") + (rows.length > 6 ? `<div class="ar-tr3 ar-moreline" data-a="kteam:${first.id}"><span></span><span class="ar-note">还有 ${rows.length - 6} 件 ›</span></div>` : "")
      : `<div class="ar-tr3" data-a="kteam:${first.id}"><span class="ar-tchip">空闲</span><span class="ar-gl ar-note">没有在做的目标</span><span></span><span class="ar-ss">在「对话」里说一句，或者进项目交给团队</span></div>`;
    return `<div class="card ar-pj"><div class="ar-pjh"><span class="dot c${p.color}"></span><b>${esc(p.name)}</b><span class="ar-note" title="${esc(p.path)}">${esc(homePath(p.path))}</span>${waiting ? `<span class="pill warn">${waiting} 件等你</span>` : ""}<button class="ar-more ${waiting ? "" : "ar-push"}" data-a="kteam:${first.id}">进项目 ›</button></div>${body}</div>`;
  }
  function todayBox() {
    const d = K.data || {}, t = d.today || {}, q = d.quota;
    let h = `<div class="card ar-box"><h3>今天</h3>`;
    if ((K.teams || []).length) h += `<div class="ar-big"><b>${t.handoffs || 0}</b><span>次交接，你一次都没复制</span></div>`;
    h += `<div class="ar-big"><b>${t.done || 0}</b><span>轮对话做完了</span></div>`;
    h += `<div class="ar-zt">${ic("bolt", "s")}<div><b>本地处理了 ${t.local || 0} 件事，没花 token</b><br>查进度、确认、停止这类指令</div></div>`;
    if (q) {
      const left = quotaLeft();
      if (!q.known) h += `<div class="ar-qt"><b>Kiro 额度</b><span class="ar-note">查不到，kiro-cli 下次运行时刷新</span></div>`;
      else if (left == null) h += `<div class="ar-qt"><b>Kiro 额度</b><span class="ar-note">本月用了 ${credits(q.used)} credits</span></div>`;
      else {
        const today = Math.round(((d.counts && d.counts.credits_today) || 0) / q.limit * 100);
        h += `<div class="ar-qt"><b>Kiro 额度</b><span class="ar-note">今天用了 ${today}% · 还剩 ${left}%</span></div><progress class="ar-bar ${left <= 10 ? "wa" : ""}" max="100" value="${left}"></progress>`;
      }
    }
    return h + `</div>`;
  }
  function home(v) {
    const d = K.data, s = status(v);
    if (!d) return `<div class="ar-note">正在读取…</div>`;
    const items = inboxItems(v), ps = projects(), busy = busyTeams().length, c = d.counts || {};
    const name = d.owner ? "，" + esc(d.owner) : "";
    const lead = ps.length ? `${ps.length} 个项目、${busy} 个团队在干活` : c.running ? `${c.running} 件在做` : "现在没有在做的事";
    const ask = items.length ? `，<b>${items.length} 件事等你拍板</b>。` : "，没有要你拍板的事。";
    let l = `<div class="ar-hd"><div><h1>${greet()}${name}</h1><div class="ar-sub">${lead}${ask}</div></div><button class="b pri" data-a="knew">${ic("msg", "s")} 新对话</button></div>`;
    l += `<div class="ar-note ar-gap10">这一页只用来看。要说点什么、派活、问问题，都去「对话」。</div>`;
    if (s.kind === "bad") l += `<div class="card ar-empty ar-warnbox">${ic("alert")}<div><b>${esc(s.title)}</b><p>${esc(s.text)}</p></div><button class="b sm acc" data-a="ktab:conn">去处理</button></div>`;
    l += `<div class="ar-sec"><h2>项目</h2><span class="ar-note">一个项目可以有好几个团队 · 每个目标的阶段是按活配的</span></div>`;
    l += ps.length ? ps.map((p) => projectCard(p, items)).join("") : `<div class="card ar-empty">${ic("users", "l")}<div><b>还没有 AI 团队</b><p>给一个项目建团队，大活交给团队按流程做；小活在「对话」里直接做完。</p></div><button class="b" data-a="kteam:new">${ic("plus", "s")} 新建团队</button></div>`;
    const convs = conversations().slice(0, 3);
    l += `<div class="ar-sec"><h2>最近的对话</h2><span class="ar-note">小活在对话里直接做完</span><button class="ar-more" data-a="ktab:chat">去对话 ›</button></div>`;
    l += `<div class="card ar-solo">${convs.length ? convs.map((r) => { const [t, k] = convTag(r); return `<div class="ar-rw" data-a="kconv:${r.task_id}"><span class="pill ${k}">${t}</span><span>${esc(r.workspace)} · ${esc(r.title || "（没有标题）")}</span><span class="ar-note">${ago(r.at)}</span></div>`; }).join("") : `<div class="ar-rw ar-none"><span class="ar-note">还没有对话。点右上角「新对话」，或者在手机上给机器人发一句话。</span></div>`}</div>`;
    const top = items.slice(0, 5);
    let r = `<div class="card ar-box"><h3>等你拍板</h3>${top.length ? top.map(inboxRow).join("") : `<div class="ar-wt calm"><div class="ar-ic">${ic("check", "s")}</div><div><b>没有要你拍板的事</b><div class="ar-note">有了会推到手机，也会出现在这里</div></div></div>`}${items.length > top.length ? `<button class="ar-more ar-gap10" data-a="ktab:inbox">还有 ${items.length - top.length} 件 ›</button>` : ""}</div>`;
    r += todayBox();
    return `<div class="ar-cols"><div class="ar-l">${l}</div><div class="ar-r">${r}</div></div>`;
  }
  // inbox is 等你拍板 on its own page: the confirmations in full, then the rest.
  function inbox(v) {
    const d = K.data;
    if (!d) return `<div class="ar-note">正在读取…</div>`;
    const items = inboxItems(v);
    let h = `<h1>等你拍板</h1><div class="ar-sub">只有你能处理的事都在这里：手机任务的确认、工作站点、线路和 AI 团队的关口。处理完就从这里消失。</div><div class="ar-inbox">`;
    h += (d.pending || []).map(approvalCard).join("") + todos(v).join("");
    const rest = items.filter((x) => !x.full);
    if (rest.length) h += `<div class="card ar-box">${rest.map(inboxRow).join("")}</div>`;
    if (!items.length) h += `<div class="card ar-empty">${ic("check", "l")}<div><b>没有要你拍板的事</b><p>有新的会推到手机，也会出现在这里。</p></div></div>`;
    h += peerBox();
    return h + `</div>`;
  }
  // todo is 「等你处理」: what only the owner can do, in one place, each
  // with the button that does it: writes from the IDE on work sites
  // (answered here, on the phone or in the dialog, the first counts),
  // sites that need a login on this computer, lines that need the
  // computer. Task approvals have their own 「等你确认」 below.
  function todos(v) {
    const d = K.data || {}, w = d.wt || {}, out = [];
    for (const x of w.writes || []) {
      const prod = x.env === "prod";
      out.push(`<div class="k-appr"><div class="k-ah">${pill(prod ? "生产 · 写操作" : "写操作", prod ? "bad" : "wa")}<b>电脑上的 AI 想在「${esc(x.name)}」上做写操作</b><span class="small muted">${waited(x.since)}</span></div>
        <pre class="mono k-req">${esc(x.summary.split("\n").slice(1).join("\n"))}</pre>
        <div class="row"><button class="b" data-a="kwt:write:${x.id}:approve">允许</button><button class="b pri" data-a="kwt:write:${x.id}:decline">不允许</button><span class="small muted">电脑上的确认框和手机上的卡片也能点，只认第一次；10 分钟没人点按不允许处理。</span></div></div>`);
    }
    for (const x of (w && w.codes) || []) {
      out.push(`<div class="card k-todo"><div class="row"><span class="grow"><b>「${esc(x.name)}」自动登录要 OTP 验证码</b><span class="small muted"> · ${waited(x.since)} · 也可以在 Lark 里直接回复数字</span></span><input id="wt-code-${x.id}" class="mono k-code" inputmode="numeric" autocomplete="one-time-code" maxlength="8" placeholder="验证码"><button class="b pri" data-a="kwt:code:${x.id}">提交</button></div></div>`);
    }
    if (w.enabled) for (const x of w.sites || []) {
      if (!x.login || x.login.state !== "login") continue;
      const imp = wantsImport(x);
      if (x.browser === "everyday") { out.push(`<div class="card k-todo"><div class="row"><span class="grow"><b>「${esc(x.name)}」要登录</b><span class="small muted"> · 它用的是你平时的 Chrome</span></span><button class="b pri" data-a="kwt:show:${esc(x.id)}">在平时的 Chrome 里打开</button></div></div>`); continue; }
      if (x.browser === "curl") { out.push(`<div class="card k-todo"><div class="row"><span class="grow"><b>「${esc(x.name)}」${x.imported ? "要重新粘贴 curl" : "还没粘贴 curl"}</b><span class="small muted"> · ${x.imported ? esc((x.login && x.login.short) || "保存的 curl 用不了了") : "粘贴一条它的请求，AI 才能访问它"}</span></span><button class="b pri" data-a="kwt:import:${esc(x.id)}">粘贴 curl</button></div></div>`); continue; }
      out.push(`<div class="card k-todo"><div class="row"><span class="grow"><b>「${esc(x.name)}」要登录</b><span class="small muted"> · ${imp ? esc(x.login.short || "") : "AI 用到它时拿不到内容"}</span></span>${imp ? `<button class="b pri" data-a="kwt:import:${esc(x.id)}">粘贴 curl 导入登录</button>` : `<button class="b pri" data-a="kwt:login:${esc(x.id)}">在电脑上登录一次</button>`}</div></div>`);
    }
    for (const l of (v && v.configured && v.configured.lines) || []) {
      if (l.state !== "paused" && !l.reconfigure_text) continue;
      const what = l.state === "paused" ? (l.reason_text || "要回到电脑前处理") : "连不上 " + l.channel_name;
      out.push(`<div class="card k-todo"><div class="row"><span class="grow"><b>${esc(l.channel_name)} · ${esc(l.executor_name || "")}：${esc(what)}</b><span class="small muted"> · 手机上派的活先排着</span></span><button class="b pri" data-a="ktab:conn">去处理</button></div></div>`);
    }
    return out;
  }
  function todo(v) {
    const t = todos(v);
    return t.length ? `<h3>等你处理</h3>${t.join("")}` : "";
  }
  // quota is the 「Kiro 额度」 figure: what is left of the month's credits.
  function quota(q) {
    if (!q) return "";
    if (!q.known) return `<div><small>Kiro 额度</small><b>—</b><span>查不到（kiro-cli 登录过期时，等它下次运行刷新）</span></div>`;
    const reset = q.reset ? `，${new Date(q.reset).getMonth() + 1} 月 ${new Date(q.reset).getDate()} 日重置` : "";
    if (!q.limit) return `<div><small>Kiro 额度</small><b>${credits(q.used)}<em>credits</em></b><span>本月用了${reset}</span></div>`;
    const over = q.used > q.limit, pctUsed = Math.min(100, Math.round((q.used / q.limit) * 100));
    const bar = `<progress class="k-bar ${over || pctUsed >= 90 ? "wa" : ""}" max="100" value="${pctUsed}"></progress>`;
    if (over) return `<div><small>Kiro 额度</small><b class="wa">超出 ${credits(q.used - q.limit)}</b>${bar}<span>本月用了 ${credits(q.used)} / ${credits(q.limit)}${reset}</span></div>`;
    return `<div><small>Kiro 额度</small><b>${credits(q.limit - q.used)}<em>/ ${credits(q.limit)}</em></b>${bar}<span>本月还剩${reset}</span></div>`;
  }
  // hrow is a row of 这台 Mac: the part, its state (a pill), and the note
  // or button that handles a problem.
  function hrow(name, text, cls, why, title) {
    const k = cls === "bad" ? "bad" : cls === "wa" ? "warn" : "ok";
    const btns = /<button/.test(why || "") ? why.match(/<button[\s\S]*<\/button>/)[0] : "";
    const note = (why || "").replace(btns, "");
    return `<div class="ar-li ${note ? "top" : ""}" ${title ? `title="${esc(title)}"` : ""}><div class="grow"><b>${esc(name)}</b>${note}</div>${btns}<span class="pill ${k}">${esc(text)}</span></div>`;
  }
  function health(v) {
    // The rows of 设置 → 通用 → 这台 Mac: each part, how it is, what to do.
    const c = v.configured;
    const cells = [];
    for (const l of c.lines || []) {
      const ok = !l.reconfigure_text && !l.offline;
      cells.push(hrow(l.channel_name, ok ? "连接在线" : "连不上", ok ? "" : "bad", ok ? "" : `<button class="b sm" data-a="ktab:conn">去处理</button>`));
    }
    for (const e of c.executors || []) {
      if (!(c.lines || []).some((l) => l.executor === e.executor)) continue;
      const paused = (c.lines || []).some((l) => l.executor === e.executor && l.state === "paused");
      const ok = e.ready && !paused;
      cells.push(hrow(e.name, ok ? "已登录" + (e.found && e.found.version ? " · " + e.found.version : "") : paused ? "需要处理" : "没登录", ok ? "" : "bad", ok ? "" : `<button class="b sm" data-a="ktab:conn">去处理</button>`));
    }
        const ws = wtHealth();
    if (ws) cells.push(ws);
    // The model services and the power (checked in the background, a minute old at most).
    for (const f of (K.data && K.data.health) || []) {
      const model = f.name.startsWith("模型服务"), cls = f.level === "fail" ? "bad" : f.level === "warn" ? "wa" : "";
      const text = model ? (f.level === "ok" ? "连得上" : "连不上") : f.text;
      // A model service that cannot be reached says why in words and can
      // be checked again now (it is checked again every minute anyway).
      let why = "";
      if (model && f.level === "fail") {
        const who = f.name.replace(/^模型服务\s*/, "");
        why = f.text.startsWith("连不上代理") ? "连不上代理软件：打开它，或在系统设置里关掉代理。"
          : f.text.startsWith("经代理") ? `代理软件开着，但它的线路连不上 ${who}，换一条线路试试。`
          : `这台 Mac 连不上 ${who}，检查一下网络。`;
        why = `<small class="k-why">${esc(why)}1 分钟后会自动再查。</small>${K.rechecking ? `<small class="k-why">正在查…</small>` : `<button class="b sm" data-a="khealth">再查一次</button>`}`;
      }
      if (f.action === "stop_bridge") why = `<small class="k-why">${esc(f.hint)}</small>${K.stoppingBridge ? `<small class="k-why">正在停…</small>` : `<button class="b sm" data-a="kbridge">帮我停掉旧桥接</button>`}`;
      cells.push(hrow(f.name, text, cls, why, f.hint || f.text));
    }
    return cells.join("");
  }
  // wtHealth is the 工作站点 cell: how many sites hold their login; yellow
  // when one needs a login or cannot be reached, with a link to the page.
  function wtHealth() {
    const w = K.data && K.data.wt;
    if (!w || !w.enabled || !(w.sites || []).length) return "";
    const ss = w.sites, ok = ss.filter((s) => s.login && s.login.state === "ok").length;
    const bad = ss.filter((s) => s.login && s.login.state !== "ok");
    const unknown = ss.length - ok - bad.length;
    let text = `${ok}/${ss.length} 个已登录`;
    if (bad.length) text = bad.length === 1 ? `${bad[0].name} 要处理` : `${bad.length} 个站点要处理`;
    else if (unknown) text += `，${unknown} 个在检查`;
    const why = bad.length ? `<small class="k-why">${esc(bad.map((s) => s.name + "：" + (s.login.state === "login" ? "要登录" : s.login.state === "unreachable" ? "访问不到" : "出错了")).join("；"))}</small><button class="b sm" data-a="ktab:wt">去处理</button>` : "";
    return hrow("工作站点", text, bad.length ? "wa" : "", why);
  }
  // ---- 设置 → 通用 (v7 16-settings): 外观, 这台 Mac, the AI assistants
  // and chat tools, and what members may do; each card links to its tab.
  function general(v) {
    const c = v.configured, d = K.data || {}, g = d.global || {};
    const pref = v.appearance || "system";
    const seg = [["system", "跟随系统"], ["light", "浅色"], ["dark", "深色"]].map(([k, t]) => `<button class="${pref === k ? "on" : ""}" data-a="ktheme:${k}" aria-pressed="${pref === k}">${t}</button>`).join("");
    const look = `<div class="card ar-bx"><h2>${ic("eye", "s")} 外观</h2><div class="ar-li"><div class="grow"><b>跟着系统切换浅色和深色</b><div class="ar-note">macOS 换成深色，AgentRelay 也跟着换；选了浅色或深色就一直用它</div></div><span class="ar-seg">${seg}</span></div></div>`;
    const s = status(v), on = c.intake === "open";
    const power = (d.health || []).find((f) => /电源/.test(f.name));
    const mac = `<div class="card ar-bx"><h2>${ic("mac", "s")} 这台 Mac</h2>
      <div class="ar-mc">${ic("mac")}<div><b>${esc(d.computer || "这台 Mac")}</b><div class="ar-note">${s.kind === "bad" ? esc(s.title) : "在线"}${power ? " · " + esc(power.text) : ""}${busyTeams().length ? ` · ${busyTeams().length} 个团队在这台上干活` : ""}</div></div><span class="pill ${s.kind === "bad" ? "warn" : "ok"}">${s.kind === "bad" ? "要处理" : "在线"}</span></div>
      <div class="ar-li"><div class="grow"><b>接活</b><div class="ar-note">关掉后，手机上发来的新活会回一句「暂停中」，不会去做；停止和确认照常处理</div></div><input type="checkbox" class="k-sw" data-c="req" data-req="${req({ action: "settings" })}" data-arg="intake" data-on="open" data-off="paused" ${on ? "checked" : ""} aria-label="接活"></div>
      <div class="ar-hl">${health(v)}</div>
</div>`;
    const execs = (c.executors || []).filter((e) => (c.lines || []).some((l) => l.executor === e.executor) || e.ready);
    let tools = execs.map((e) => {
      const paused = (c.lines || []).some((l) => l.executor === e.executor && l.state === "paused");
      const ok = e.ready && !paused;
      return `<div class="ar-li"><span class="ar-tool ${esc(e.executor)}">${esc(e.executor === "kiro" ? "kiro-cli" : e.name)}</span><span class="grow">${ok ? "已登录" + (e.found && e.found.version ? " · " + esc(e.found.version) : "") : paused ? "要处理" : "没登录"}</span><span class="pill ${ok ? "ok" : "warn"}">${ok ? "正常" : "要处理"}</span></div>`;
    }).join("");
    if (c.kiro) tools += `<div class="ar-li"><span class="ar-tool ide">Kiro IDE</span><span class="grow">${c.features && c.features.ide_push ? "做完推到手机（备用）" : "可接手空闲会话"}</span><span class="pill ok">正常</span></div>`;
    tools += (c.lines || []).map((l) => { const ok = !l.reconfigure_text && !l.offline && l.state !== "paused"; return `<div class="ar-li"><span class="ar-tool chat">聊天工具</span><span class="grow">${esc(l.channel_name)} · 只有一个私聊</span><span class="pill ${ok ? "ok" : "warn"}">${ok ? "正常" : "要处理"}</span></div>`; }).join("");
    tools += `<div class="ar-li"><span class="ar-tool chat">模型</span><span class="grow">${g.auto_model === false ? "固定模型" : "模型和思考强度自动选"}</span><button class="b sm" data-a="ktab:conn">去连接</button></div>`;
    const ai = `<div class="card ar-bx"><h2>${ic("spark", "s")} AI 助手和聊天工具</h2>${tools}</div>`;
    const mode = g.full_access ? "完全权限" : g.strict ? "严格模式" : "和 IDE 一样";
    const allow = g.allow || {};
    const ask = [["push", "推送和合并"], ["deploy", "部署、连服务器"], ["upload", "上传文件、写数据库"], ["delete", "删除文件夹以外的东西"], ["sudo", "sudo"]].filter(([k]) => g.strict || !allow[k]).map(([, t]) => t);
    const perm = `<div class="card ar-bx"><h2>${ic("shield", "s")} 成员能做什么</h2>
      <div class="ar-li top"><span class="ar-zone z1">直接做</span><div class="ar-tl">${g.full_access ? "所有事，不再问你" : g.strict ? "在选的文件夹里改文件、跑测试、装依赖、本地提交" : "改文件、跑测试、装依赖、切分支、本地提交、跑模拟器"}</div></div>
      ${g.full_access ? "" : `<div class="ar-li top"><span class="ar-zone z3">先问你</span><div class="ar-tl">${esc(ask.join(" · ") || "都放开了")}<div class="ar-note">在手机上点同意才做；「权限」里可以按类放开</div></div></div>
      <div class="ar-li top"><span class="ar-zone z4">始终问你</span><div class="ar-tl">读写密码和密钥 · 删工作区或它的上级文件夹 · 改 AgentRelay 自己</div></div>`}
      <div class="ar-li"><div class="grow"><b>现在：${mode}</b><div class="ar-note">${g.strict ? "AI 在 macOS 沙箱里跑，只能改选的文件夹。适合公司电脑" : g.full_access ? "和你自己在 Mac 上用 IDE 一样，什么都直接做" : "AI 不在沙箱里跑，和你在电脑上用 Kiro IDE 一样"}</div></div><button class="b sm" data-a="ktab:perm">改权限</button></div></div>`;
    return `<div class="ar-scols"><div class="ar-sc">${perm}${look}</div><div class="ar-sc">${ai}${mac}${peerCard()}</div></div>`;
  }
  function settings(v) {
    const tab = K.tab;
    const body = { general, perm, conn, notify, help }[tab](v);
    return `<h1>设置</h1><div class="ar-sub">对这台 Mac 上所有的对话和团队生效。每个团队还能在「团队设置」里单独调。</div>
      <div class="ar-stabs" role="tablist">${SETTINGS.map(([k, t]) => `<button role="tab" aria-selected="${tab === k}" class="${tab === k ? "on" : ""}" data-a="ktab:${k}">${t}</button>`).join("")}</div>
      ${tab === "general" ? body : `<div class="ar-sub2">${body}</div>`}`;
  }
  function perm() {
    const d = K.data;
    if (!d) return `<div class="small muted">正在读取…</div>`;
    const g = d.global;
    const mode = g.full_access ? "full" : g.strict ? "strict" : "ide";
    let h = `<h1>权限</h1><p class="lead">AI 怎么在这台 Mac 上干活，哪些事要先在手机上问你。「和 IDE 一样」「严格模式」只对 Kiro 生效，Codex、Claude Code 在这两档下都在自己的沙箱里；开了完全权限，Kiro、Codex、Claude Code 都不套沙箱，和你自己在 Mac 上用 IDE 一样。</p>` + secBox();
    const opt = (id, title, text) => `<button class="k-mode ${mode === id ? "on" : ""}" data-a="kmode:${id}"><b>${title}</b><span>${text}</span></button>`;
    h += `<div class="k-modes">${opt("ide", "和 IDE 一样（推荐）", "AI 不在沙箱里跑，模拟器、钥匙串这些都能用，和你在电脑上用 Kiro IDE 一样。下面列的事先问你，其他直接做。")}${opt("strict", "严格模式", "AI 在 macOS 的沙箱里跑，只能改选的文件夹，碰不到这台 Mac 上的其他东西（比如模拟器）。问得更多，有些事不做。适合公司电脑或有重要数据的电脑。")}${opt("full", "完全权限", "和 IDE 一样，而且所有事直接做，不再问你。AI 做过的事照样记在「记录」里。")}</div>`;
    if (g.managed && mode !== "strict") h += `<div class="pend"><b>这台电脑由公司管理，建议用严格模式。</b> 公司电脑上一般有工作数据和公司的安全软件；严格模式下 AI 的命令在沙箱里运行、只能改选的文件夹，要紧的事都先问你。<div class="row"><button class="b pri" data-a="kmode:strict">换成严格模式</button><span class="small muted">不换也照常能用；随时可以在这里换回来。</span></div></div>`;
    if (mode === "full") h += `<div class="card small muted">完全权限开着：AI 所有事直接做，下面的设置现在不生效。卡片最下面一行写「完全权限」。</div>`;
    const fs = d.folders || [];
    // A fixed row says what it is instead of a switch that cannot be moved.
    const locked = (t, why) => `<div class="k-sw-row locked"><div class="grow"><b>${t}</b><span>${why}</span></div><span class="k-lv q">🔒 先问你</span></div>`;
    const allow = g.allow || {};
    const sw = (key, t, why) => { const on = !!allow[key]; return `<div class="k-sw-row"><div class="grow"><b>${t}</b><span>${why}</span></div><span class="k-lv ${on ? "a" : "q"}">${on ? "直接做" : "先问你"}</span><input type="checkbox" class="k-sw" data-c="kallow" data-key="${key}" ${on ? "checked" : ""}></div>`; };
    if (mode !== "strict") {
      h += `<div class="card"><div class="ct"><span><span class="k-lv q">先问你</span> 这些事默认先在手机上问你</span><span class="small muted">其他的直接做：改文件、装依赖、切分支、跑模拟器……</span></div>`;
      if (mode === "ide") {
        h += sw("push", "推送和合并", "包括推到 main 这类默认分支、强推、合并 PR。打开后 AI 自己推送，不再问你。");
        h += sw("deploy", "部署、改服务器或集群、连服务器（ssh）", "出了事很难收回。");
        h += sw("upload", "上传文件到网上、写数据库", "数据一旦发出去就收不回来。");
        h += sw("delete", "删除这个文件夹以外的文件、删除分支", "删了不容易找回来。");
        h += sw("sudo", "用管理员权限（sudo）", "会影响整台 Mac。");
      }
      h += locked("删除工作区或它的上级文件夹", "例如 rm -rf .、rm -rf ~/workspace、rm -rf ../*：上级文件夹里的其他项目会一起删掉。「删除」开关打开也照样先问；删这个文件夹里的文件照常直接做。");
      h += locked("丢弃别的仓库的改动", "例如 git -C ../另一个项目 reset --hard、clean、checkout -- .：那边没提交的改动会丢掉。这个文件夹自己的照常直接做。");
      h += locked("读写密码、密钥、登录信息", "例如 ~/.ssh、钥匙串、AI 助手的登录文件。不能单独放开：网页或文件里混进的一句指令就可能让 AI 把密钥发出去。");
      h += locked("改 AgentRelay 自己，或在任务里再开一个 AI 助手", "不能单独放开：这等于把确认本身关掉。这两项也想直接做，选最上面的「完全权限」。");
      h += `<div class="small muted">AgentRelay 是看命令本身来判断的，写得明白的命令都认得出来。AI 先写一个脚本再运行这种，认不出来，就和在 IDE 里一样，靠 AI 自己守规矩。</div></div>`;
    }
    if (fs.length && mode !== "full") {
      if (!fs.some((f) => f.root_id === K.folder)) K.folder = fs[0].root_id;
      const both = new Set(fs.map((f) => f.executor)).size > 1;
      const f = fs.find((x) => x.root_id === K.folder);
      const keys = (f.executor === "kiro" && mode === "ide") ? ["push", "delete_merged"] : null;
      const rows = d.perms.filter((p) => (p.key === "dependency" || f.kind === "git") && (!keys || keys.includes(p.key)));
      if (rows.length) {
        h += `<div class="k-tabs">${fs.map((x) => `<button class="${x.root_id === K.folder ? "on" : ""}" data-a="kfold:${x.root_id}">${esc(x.workspace)}${both ? `<small>${({ kiro: "Kiro", codex: "Codex", claude: "Claude Code" })[x.executor] || x.executor}</small>` : ""}</button>`).join("")}</div>`;
        h += `<div class="card"><div class="ct"><span><span class="k-lv q">先问你</span> 可以改成直接做</span><span class="small muted">只对「${esc(f.workspace)}」生效 · <span class="mono">${esc(f.path)}</span></span></div>`;
        for (const p of rows) {
          const on = !!f.allowed[p.key];
          const text = keys && p.key === "push" ? "推到 main 这类默认分支仍然先问你。放开后由 AgentRelay 直接代为推送，不再发确认卡片。" : p.text;
          h += `<div class="k-sw-row"><div class="grow"><b>${esc(p.title)}</b><span>${esc(text)}</span></div><span class="k-lv ${on ? "a" : "q"}">${on ? "直接做" : "先问你"}</span><input type="checkbox" class="k-sw" data-c="kperm" data-root="${f.root_id}" data-key="${esc(p.key)}" ${on ? "checked" : ""}></div>`;
        }
        if (f.kind !== "git" && !keys) h += `<div class="small muted">这是普通文件夹，没有分支和推送，只有「安装新的依赖包」可以放开。</div>`;
        h += `</div>`;
      }
    }
    if (mode === "strict") {
      h += `<div class="card"><div class="ct"><span><span class="k-lv q">先问你</span> 只能先问你</span><span class="small muted">🔒 不能改</span></div>${locked("部署、改服务器或集群、连服务器（ssh）", "出了事很难收回。")}${locked("上传文件到网上、写数据库", "数据一旦发出去就收不回来。")}${locked("改这个文件夹以外的文件、sudo", "会影响这台 Mac 上的其他东西。")}${locked("看不出会做什么的命令（例如内联脚本）", "判断不了的，一律先问你。")}</div>`;
      h += `<div class="card"><div class="ct"><span><span class="k-lv n">不做</span> 严格模式下不做</span><span class="small muted">🔒 不能单独放开</span></div><ul class="small k-ul"><li>读写密码、密钥、登录信息（~/.ssh、钥匙串、AI 助手的登录文件等）</li><li>改 AgentRelay 自己的设置和规则，以及文件夹里的 .kiro、.codex、git 配置和钩子</li><li>推送到默认分支、强推、删除默认分支</li><li>关掉沙箱或跳过确认（例如在任务里再调用 kiro-cli、codex）</li></ul><div class="small muted">这些一旦放开，一条混进网页或文件里的指令就可能让 AI 把密钥发出去，或者把保护本身关掉。要做这些，换成上面的「和 IDE 一样」，它们会改成先问你。</div></div>`;
    }
    if (!fs.length) h += `<div class="card small muted">还没有文件夹。在「连接」里添加一个。</div>`;
    h += `<h3>所有文件夹通用</h3><div class="card"><div class="k-sw-row"><div class="grow"><b>同意一次后，这一轮里别的「先问你」也直接做</b><span>关掉后，每一项都单独问你。</span></div><input type="checkbox" class="k-sw" data-c="kset" data-key="round_grant" ${g.round_grant ? "checked" : ""}></div>
      <div class="k-sw-row"><div class="grow"><b>确认卡片一直等你回复</b><span>不会因为没回就当成不同意。等了 1 小时还没回，会在聊天里再提醒你一次；不想做了，回「不同意」或发「停止」。</span></div></div></div>`;
    return h;
  }
  function conn(v) {
    const c = v.configured;
    let h = `<h1>连接</h1><p class="lead">通过哪个聊天工具接活、用哪个 AI 干活、在哪些文件夹里干活。</p>`;
    h += `<h3>聊天工具和 AI 助手</h3>` + (c.lines || []).map((l) => C.line(l, c)).join("") + C.othersCard(c) + C.missingCards(c) + proxyCard() + modelChoice(c);
    h += `<h3>文件夹</h3>` + C.workspaces(c, "kiro", "Kiro") + C.workspaces(c, "codex", "Codex") + C.workspaces(c, "claude", "Claude Code");
    return h + more() + C.moreCard(c);
  }
  // proxyCard is 「网络代理」: follow the system proxy, or the address the
  // owner's proxy app listens on when only the terminal uses it.
  function proxyCard() {
    const g = (K.data && K.data.global) || {};
    const sys = g.system_proxy ? `系统代理现在是 ${esc(g.system_proxy)}。` : "系统代理现在是关的。";
    return `<div class="card"><div class="k-sw-row"><div class="grow"><b>网络代理</b><span>AI 助手连 Kiro、OpenAI、Claude 的服务时走的代理。留空就跟随系统代理；${sys}代理只在终端里设置（比如 export HTTPS_PROXY=…）时，在这里填代理软件的地址，例如 127.0.0.1:7890。按回车保存，保存前会先试连一下。</span></div><input data-c="kset" data-key="proxy_addr" placeholder="跟随系统" value="${esc(g.proxy_addr || "")}" size="18"></div></div>`;
  }
  // modelChoice is how Kiro's model is picked: by the task (the default,
  // kiro-bridge's router) or the fixed model and effort below it.
  function modelChoice(c) {
    if (!c.kiro) return "";
    const g = (K.data && K.data.global) || {};
    const auto = !!g.auto_model;
    const sw = `<div class="k-sw-row"><div class="grow"><b>按任务自动选模型和思考深度（推荐）</b><span>每一轮开始前先让 Haiku 花约 10 秒、一点 credits 看一眼任务：简单的查询、看状态、列清单用 Haiku · low；一般的改代码、修小 bug、写脚本用 Sonnet · medium；设计方案、跨模块改动、排查疑难、发布部署、碰生产数据用 Opus · high，特别难的用 xhigh。拿不准时往高一档选，判断不出来用 Opus · high；同一件事只升不降。消息开头写 /opus、/sonnet、/haiku 指定档位，写「强度 xhigh」指定思考深度。卡片最下面写这一轮用了哪个。</span></div><input type="checkbox" class="k-sw" data-c="kset" data-key="auto_model" ${auto ? "checked" : ""}></div>`;
    return `<div class="card"><div class="ct"><span>Kiro 用哪个模型</span></div>${sw}${auto ? allowCard(c, g) : ""}</div>` + (auto ? "" : C.modelCard(c)) + fallbackCard(c, g);
  }
  // allowCard lets the owner limit 自动选模型 to a few models, so a task
  // (including one that took over an IDE session) never runs on a model
  // outside the range.
  function allowCard(c, g) {
    const models = (c.kiro && c.kiro.models) || [];
    if (!models.length) return `<div class="small muted" style="margin-top:10px">可用模型范围：拿不到模型列表，在「连接」页刷新一下模型列表。</div>`;
    const allow = g.models_allowed || [];
    const on = (id) => allow.length === 0 || allow.includes(id);
    const rows = models.map((m) => `<label class="k-chk"><input type="checkbox" class="k-allow" value="${esc(m.id)}" ${on(m.id) ? "checked" : ""}> ${esc(m.name)}<span class="small muted mono"> ${esc(m.id)}</span></label>`).join("");
    return `<div style="margin-top:12px;border-top:1px solid var(--ln);padding-top:12px"><b>可用模型范围</b><div class="small muted">只让上面的自动选在勾中的模型里挑。接手 IDE 会话时，如果会话用的模型不在范围内，就改成在范围内自动选，不会漂出去。全勾或全不勾都表示不限。</div>${rows}<div class="row"><button class="b pri" data-a="kallow">保存范围</button></div></div>`;
  }
  // fallbackCard is 「代理断了时」: the model Kiro tasks run on without the
  // proxy until it works again (kiro-bridge's grok); not Claude, not auto.
  function fallbackCard(c, g) {
    const cur = g.proxy_fallback || "";
    const ids = (c.kiro.models || []).map((m) => m.id).filter((id) => id && id !== "auto" && !/^claude/i.test(id));
    if (cur && !ids.includes(cur)) ids.unshift(cur);
    const opts = `<option value="" ${cur ? "" : "selected"}>不换（任务等代理恢复）</option>` + ids.map((id) => `<option value="${esc(id)}" ${id === cur ? "selected" : ""}>临时用 ${esc(id)}</option>`).join("");
    return `<div class="card"><div class="k-sw-row"><div class="grow"><b>代理断了时</b><span>不走代理时 Kiro 用不了 Claude 模型。选一个模型后，代理连不上时手机上的 Kiro 任务临时用它，不走代理、不带思考深度；代理恢复后自动用回原来的模型。代理断开 10 分钟会在聊天里提醒你，也能在提醒里选。</span></div><select data-c="kset" data-key="proxy_fallback">${opts}</select></div></div>`;
  }
  // more is 「更多设置」 of the AI assistants.
  function more() {
    const g = (K.data && K.data.global) || {};
    if (!K.data) return "";
    const sw = (key, on, title, desc) => `<div class="k-sw-row"><div class="grow"><b>${title}</b><span>${desc}</span></div><input type="checkbox" class="k-sw" data-c="kset" data-key="${key}" ${on ? "checked" : ""}></div>`;
    const ide = g.ide_present || g.ide_login ? sw("ide_login", g.ide_login, "复用 Kiro IDE 的登录（Kiro）", "kiro-cli 跟着 Kiro IDE 用同一个账号：IDE 里换了账号或重新登录，每次派活前都会同步过来，打开控制台时也会（最多每 10 分钟一次）。会读取 IDE 的登录文件，写入 kiro-cli 的登录库（写之前先备份）。") : "";
    return `<h3>更多设置</h3><div class="card">${ide}
      ${sw("handoff", g.handoff, "上下文太长时自动换新会话（Kiro）", "会话的上下文到了 60% 时，先让它写一份交接说明，再换到新会话接着做，避免到 80% 时被自动压缩丢掉细节。消息开头写 /keep 就留在原会话。")}
      <div class="k-sw-row"><div class="grow"><b>同时最多做几个任务</b><span>超过的排队，前面有一件做完就开始。同一个任务的几轮总是一轮接一轮做。</span></div><select data-c="kset" data-key="max_runs">${(g.max_runs_choices || []).map((n) => `<option value="${n}" ${n === g.max_runs ? "selected" : ""}>${n < 0 ? "不限" : n + " 件"}</option>`).join("")}</select></div></div>`;
  }
  function notify(v) {
    const c = v.configured;
    const g = (K.data && K.data.global) || {};
    const hours = (g.daily_hours || []).map((h) => `<option value="${h}" ${h === g.daily_hour ? "selected" : ""}>${h} 点后</option>`).join("");
    const daily = hours ? `<div class="card"><div class="k-sw-row"><div class="grow"><b>每日小结的时间</b><span>到了这个时间后，后台下一次检查时发出（每 10 分钟检查一次）。</span></div><select data-c="kset" data-key="daily_hour">${hours}</select></div></div>` : "";
    const qn = (q) => q === "" ? "23:00 到 8:00" : q === "off" ? "不区分，照常发" : q.replace(/^(\d+)-(\d+)$/, "$1:00 到 $2:00");
    const night = (g.quiet_choices || []).length ? `<div class="card"><div class="k-sw-row"><div class="grow"><b>夜里</b><span>团队夜里照常干活。这段时间只发要你拍板的和出问题的；开工、做完一个阶段这类进度先攒着，到点合成一条「早报」发出。额度只剩 20% 和 5% 时各提醒一次，夜里也发。</span></div><select data-c="kset" data-key="quiet">${g.quiet_choices.map((q) => `<option value="${q}" ${q === (g.quiet || "") ? "selected" : ""}>${qn(q)}</option>`).join("")}</select></div></div>` : "";
    return `<h1>通知</h1><p class="lead">AgentRelay 主动发给你的消息。</p>${C.notifyChatCard(c)}${night}${C.featuresCard(c)}${daily}`;
  }
  const LV = { allow: ["a", "直接做"], ask: ["q", "先问你"], deny: ["n", "不做"] };
  const TYPE = { task_created: "新任务", follow_up: "接着做", round_requeued: "重新排队", proxy_executed: "代为推送", wt_access: "访问工作站点", egress_blocked: "外发限制", task_stopped: "中止", session_imported: "接手会话",
    line_paused: "暂停接活（自动）", line_resumed: "恢复接活（自动）", intake_paused: "暂停接活", intake_resumed: "恢复接活", file_received: "收到文件", file_sent: "发回文件" };
  function auditResult(r) {
    switch (r.type) {
      case "action_judged":
        return { auto_allowed: "直接做", owner_allowed: "直接做（你放开了）", denied: "不做，已拦下", round_approved: "这一轮已同意过", blocked: "等你确认", executor_auto: "直接做" }[r.decision] || r.decision;
      case "approval_requested": return "问你了";
      case "approval_decided":
        if (r.decision === "approved") return r.source === "console" ? "你在电脑上同意了" : "你同意了";
        if (r.decision === "declined") return r.source === "console" ? "你在电脑上不同意" : "你不同意";
        return { timeout: "没回，按不同意处理", stop: "任务停了，确认失效", restart: "后台重启，确认失效" }[r.source] || "确认失效";
      case "setting_changed": return r.decision === "allow" ? "放开了" : r.decision === "ask" ? "改回先问你" : "改成：" + r.decision;
      case "egress_blocked": return "拦下了手机任务连这个网站";
      case "wt_access": return ({ read: "读了", written: "写了（你同意过）", write_approved: "你同意了这次写操作", write_declined: "写操作没放行", refused: "拒绝了", login_needed: "要登录", unreachable: "访问不到", failed: "出错了" }[r.decision] || r.decision) + (r.source === "phone" ? "（手机任务）" : r.source === "ide" ? "（IDE）" : "");
    }
    return TYPE[r.type] || r.type;
  }
  // targetHTML is the 动作 column: the target in words (a command as code,
  // what it touched after it), the raw target on hover.
  function targetHTML(r) {
    if (!r.target) return esc(TYPE[r.type] || "");
    if (!r.target_text && !r.target_code) return `<code>${esc(r.target)}</code>`;
    const parts = [r.target_text ? esc(r.target_text) : "", r.target_code ? `<code>${esc(r.target_code)}</code>` : ""].filter(Boolean).join(" ");
    return `<span title="${esc(r.target)}">${parts}${r.target_note ? `<span class="small muted">（${esc(r.target_note)}）</span>` : ""}</span>`;
  }
  function log() {
    const fs = [["all", "全部"], ["denied", "被拦下的"], ["asked", "问过你的"], ["settings", "改了设置"], ["usage", "对话用量"]];
    let h = `<h1>记录</h1><p class="lead">AI 做过的事、被拦下的事、你同意和拒绝过的事，以及设置的改动。只记动作，不记消息原文和文件内容，保留 90 天。「对话用量」是最近 30 天每一轮用的模型、耗时和 credits。</p>`;
    h += `<div class="row k-filter">${fs.map(([k, t]) => `<button class="b ${K.filter === k ? "pri" : ""}" data-a="kfilter:${k}">${t}</button>`).join("")}<span class="grow"></span>${K.filter === "usage" ? "" : `<a class="b" href="/api/console/audit.csv?filter=${K.filter}" download>导出</a>`}</div>`;
    if (K.filter === "usage") return h + `<div class="card">${table((K.data && K.data.recent) || [])}</div>`;
    const a = K.audit;
    if (!a) return h + `<div class="small muted">正在读取…</div>`;
    if (!a.rows.length) return h + `<div class="card small muted">没有记录。</div>`;
    h += `<div class="card"><table class="k-t"><tr><th>时间</th><th>文件夹</th><th>动作</th><th>级别</th><th>结果</th><th>规则</th></tr>${a.rows.map((r) => {
      const lv = r.type === "setting_changed" ? `<span class="k-lv s">设置</span>` : LV[r.level] ? `<span class="k-lv ${LV[r.level][0]}">${LV[r.level][1]}</span>` : "";
      return `<tr><td>${when(r.at)}</td><td>${esc(r.workspace || "—")}</td><td>${targetHTML(r)}${r.task_number ? ` <span class="small muted">#${r.task_number}</span>` : ""}</td><td>${lv}</td><td>${esc(auditResult(r))}</td><td class="small muted">${esc(r.rule_title || r.rule || "")}</td></tr>`;
    }).join("")}</table>${a.more ? `<div class="row"><button class="b" data-a="kmore">再多看一些</button></div>` : ""}</div>`;
    return h;
  }
  // doctorHTML is the last 「一键体检」: each check with ✓ or what to do.
  function doctorHTML() {
    if (K.doctoring) return `<div class="small muted">正在体检，大约要半分钟…</div>`;
    const d = K.data && K.data.doctor;
    if (!d) return "";
    const mark = { ok: ["okc", "✓"], warn: ["wac", "!"], fail: ["badc", "✗"] };
    const rows = d.findings.map((f) => {
      const [cls, m] = mark[f.level] || mark.warn;
      const fix = f.level === "ok" ? "" : `${f.hint || f.fix ? `<div class="small muted">${esc(f.hint || f.fix)}</div>` : ""}${f.action ? `<button class="b" data-a="ktab:conn">去处理</button>` : ""}`;
      return `<div class="k-sw-row k-dr"><span class="k-mk ${cls}">${m}</span><div class="grow"><b>${esc(f.name)}</b><span>${esc(f.text)}</span>${fix}</div></div>`;
    }).join("");
    const warned = d.findings.some((f) => f.level === "warn");
    const head = d.failed ? "有几项要处理，按每一项下面的提示做。" : warned ? "没有要处理的，标 ! 的是提醒。" : "都正常。";
    return `<div class="small muted">${when(d.at)} 体检：${head}</div>${rows}`;
  }
  function help() {
    const d = K.data || {};
    const ver = d.version ? `<div class="card k-ver"><b>AgentRelay 版本 ${esc(d.version)}</b><div class="small muted mono">${esc(d.program || "")}</div><div class="small muted">新版本的安装包由帮你安装的人发给你：解压后运行里面的 install.sh，或者双击新的 AgentRelay.app，选「升级，保留配置」，不用先卸载。</div></div>` : "";
    return `<h1>帮助</h1><p class="lead">出问题时先看「概览」里的健康状态，红色的那一项点「去处理」。</p>${ver}${glossary()}
      <div class="card"><div class="k-sw-row"><div class="grow"><b>一键体检</b><span>检查后台、聊天工具、AI 助手的登录和模型服务、文件夹、登录项、电源。只读，不改任何设置。</span></div><button class="b pri" data-a="kdoctor" ${K.doctoring ? "disabled" : ""}>${K.data && K.data.doctor ? "再查一次" : "开始体检"}</button></div>${doctorHTML()}</div><div class="card">
      <div class="k-sw-row"><div class="grow"><b>导出诊断包</b><span>出问题时把这个文件发给帮你安装的人：版本、线路和 AI 助手的状态、体检结果、工作站点的登录状态和后台日志的最后一段。已经去掉密钥、密码、账号名和消息内容。</span></div><a class="b pri" href="/api/console/diagnostics.zip" download>导出</a></div>
      <div class="k-sw-row"><div class="grow"><b>复制诊断信息</b><span>只是一小段文字，适合直接贴进聊天；已经去掉密钥和消息内容。</span></div><button class="b" data-a="diag">复制</button></div>
      <div class="k-sw-row"><div class="grow"><b>重新检测这台 Mac</b><span>装了新的 AI 助手之后用。</span></div><button class="b" data-a="req" data-req="${req({ action: "line", args: { op: "detect" } })}">重新检测</button></div></div>`;
  }

  // ---- modal and toast
  function modal() {
    if (K.wtEdit && K.wtEdit.type === "site") {
      const w = K.data && K.data.wt;
      return `<div class="k-modal-bg"><div class="k-modal k-modal-wide" id="wt-form">${siteForm(w || {}, K.wtEdit)}</div></div>`;
    }
    const m = K.modal;
    if (m && m.allow) return `<div class="k-modal-bg"><div class="k-modal"><h4>「${esc(m.title)}」改成直接做？</h4><p>打开以后，所有文件夹里的这类事 AI 直接做，不再发确认卡片，从下一轮开始。AI 做过的事照样记在「记录」里。</p><p class="small muted">网页或文件里混进的指令也可能让 AI 照着做。随时可以在这里关掉。</p><div class="row" style="justify-content:flex-end"><button class="b" data-a="kmodal:no">取消</button><button class="b pri" data-a="kmodal:yes">改成直接做</button></div></div></div>`;
    if (m && m.full) return `<div class="k-modal-bg"><div class="k-modal"><h4>打开完全权限？</h4><p>打开以后，和你自己在 Mac 上用 IDE 一样：</p><ul><li>Kiro、Codex、Claude Code 都不在沙箱里运行，能读写这台 Mac 上你能碰的所有地方，包括密码、密钥和登录信息</li><li>所有动作直接做，不再发确认卡片：推送到默认分支、强推、部署、上传、sudo、改钩子都一样</li><li>工作站点的写操作（生产也一样）不再问你，AI 也可以带你给的 cookie 直接请求这些站点；手机任务不再限制能连的网站</li><li>推送由 AI 自己执行，用你的 git 凭据</li><li>从下一轮开始生效，正在做的那一轮不变</li><li>AI 做过的事照样记进「记录」，卡片最下面一行写「完全权限」；这次改动聊天工具里也会收到通知</li></ul><p class="small muted">网页或文件里混进的指令也可能让 AI 照着做。随时可以在这里关掉。</p><div class="row" style="justify-content:flex-end"><button class="b" data-a="kmodal:no">取消</button><button class="b pri" data-a="kmodal:yes">打开完全权限</button></div></div></div>`;
    if (!m) return "";
    return `<div class="k-modal-bg"><div class="k-modal"><h4>在「${esc(m.folder)}」里放开：${esc(m.title)}？</h4><p>放开以后：</p><ul><li>AI 在「${esc(m.folder)}」里做这件事时不再发确认卡片，直接做</li><li>只对「${esc(m.folder)}」生效，其他文件夹照旧先问你</li><li>这次改动会记进「记录」，聊天工具里也会收到一条通知</li></ul><p class="small muted">随时可以在这里改回「先问你」。</p><div class="row" style="justify-content:flex-end"><button class="b" data-a="kmodal:no">取消</button><button class="b pri" data-a="kmodal:yes">放开</button></div></div></div>`;
  }

  // ---- 正在做: what the background is doing now, under the header on
  // every tab; each part opens the tab that shows it. Gone when idle.
  function activity() {
    const d = K.data, out = [];
    if (!d) return out;
    const c = d.counts || {}, w = d.wt || {};
    const run = (d.running || []).filter((r) => r.state !== "waiting_approval");
    if (run.length === 1) out.push(["tasks", `#${run[0].number} ${run[0].title}`, true]);
    else if (run.length) out.push(["tasks", `${run.length} 件任务在做`, true]);
    if (c.queued) out.push(["tasks", `${c.queued} 件排队`]);
    if (c.pending) out.push(["tasks", `${c.pending} 件等你确认`, false, "wa"]);
    const todoN = todos(K.view).length;
    if (todoN) out.push(["home", `${todoN} 件等你处理`, false, "wa"]);
    const checking = (w.sites || []).filter((x) => x.checking).length;
    if (checking) out.push(["wt", `正在检查 ${checking} 个站点`, true]);
    if (w.headed) out.push(["wt", "专用 Chrome 开着窗口等你登录", false, "wa"]);
    else if (w.running) out.push(["wt", "专用 Chrome 在后台开着"]);
    if (K.rechecking) out.push(["home", "正在重新检查连接", true]);
    return out;
  }
  function activityBar() {
    const a = activity();
    if (!a.length) return "";
    return `<div class="k-act"><b>正在做</b>${a.map(([tab, text, spin, kind]) => `<a href="#" class="k-act-i ${kind || ""}" data-a="ktab:${tab}">${spin ? '<span class="spin"></span>' : ""}${esc(text)}</a>`).join("")}</div>`;
  }
  // pulse reads the data on tabs that do not refresh themselves and
  // redraws only the bar, so typing on the page is never disturbed.
  async function pulse() {
    if (K.loading || live() || document.hidden || !K.data) return;
    try {
      const r = await fetch("/api/console", { credentials: "same-origin" });
      if (!r.ok) return;
      const d = await r.json();
      if (d.wt_note) K.toast = d.wt_note; // shown at the next drawing
      K.data = Object.assign({}, K.data, { counts: d.counts, running: d.running, pending: d.pending, wt: d.wt, evo: d.evo, shot: d.shot, global: d.global });
    } catch (e) { return; }
    const top = document.querySelector(".ar-top");
    if (top && K.view) top.outerHTML = topBar(K.view);
    const nv = document.querySelector(".ar-nav");
    if (nv && K.view) nv.outerHTML = nav(K.view);
  }
  // errBox is an error: its first sentence (what happened, what to do),
  // and what comes after it (addresses, the original error) folded.
  function errBox(text) {
    const t = String(text || "");
    const tech = /[A-Za-z0-9_\-\/.:]{12,}|exit status|error/i;
    const main = [], more = [];
    for (const part of t.split(/(?<=。)/)) {
      if (!tech.test(part)) { main.push(part); continue; }
      const i = part.search(/[：:]/);
      if (i > 2) { main.push(part.slice(0, i) + "。"); more.push(part.slice(i + 1).trim()); } else more.push(part.trim());
    }
    if (!more.length || !main.join("").trim()) return `<div class="err">${esc(t)}</div>`;
    return `<div class="err">${esc(main.join(""))}${fold(esc(more.join(" ")))}</div>`;
  }
  // GLOSSARY is what the words of the console mean, in a sentence each.
  const GLOSSARY = [
    ["任务（#编号）", "你在聊天里派的一件活。直接发消息接着当前任务做，发 /new 开新任务，长按某张卡片回复接着那个任务做。"],
    ["会话", "AI 记得前面聊过什么的那段对话，和 Kiro IDE 里的会话是同一个东西。一个任务用一个会话；/list 列出最近的会话，/use 接着用。"],
    ["工作区", "AI 默认开工的文件夹（Kiro 可以是几个文件夹）。在聊天里发 /ws 换。"],
    ["线路", "一个聊天工具配一个 AI 助手，比如「Lark → Kiro」。线路暂停时手机上派的活先排着。"],
    ["先问你 / 直接做 / 不做", "AI 每做一个动作前 AgentRelay 先判一次：要紧的先在手机上问你，平常的直接做，危险的不做。在「权限」里看和改。"],
    ["和 IDE 一样 / 严格模式 / 完全权限", "AI 的三种干活方式：和你在电脑上用 Kiro IDE 一样；在沙箱里、问得更多；什么都直接做。"],
    ["工作站点", "公司内部的网站（日志、配置中心、发布系统）。登记过的站点 AI 用你在专用 Chrome 里的登录去看，写操作先问你。"],
  ];
  function glossary() {
    return `<div class="card"><b>这些说法是什么意思</b><dl class="k-gl">${GLOSSARY.map(([k, v]) => `<dt>${esc(k)}</dt><dd class="small muted">${esc(v)}</dd>`).join("")}</dl></div>`;
  }
  // gateBar (10b ①): a team checkpoint waiting for the owner, at the top
  // of every page but 等你拍板 itself and 对话: the one waiting longest,
  // with 「去看」 to it and how many more.
  const gateWaited = ms => { const m = Math.max(0, Math.round((Date.now() - ms) / 60000)); return m < 1 ? "刚到" : m < 60 ? `等了 ${m} 分钟` : m < 1440 ? `等了 ${Math.floor(m / 60)} 小时` : `等了 ${Math.floor(m / 1440)} 天`; };
  function gateBar(v) {
    const gs = inboxItems(v).filter(x => x.gate).sort((a, b) => (a.since || Infinity) - (b.since || Infinity));
    if (!gs.length) return "";
    const g = gs[0];
    return `<div class="ar-gbar" role="status">${ic("hand", "s")}<span class="ar-gbt"><b>${esc(g.title)}</b>　${esc(g.gate)}${g.since ? "，" + esc(gateWaited(g.since)) : ""}</span>${gs.length > 1 ? `<button class="ar-gbm" data-a="ktab:inbox">还有 ${gs.length - 1} 件 ›</button>` : ""}<button class="ar-gbgo" data-a="${esc(g.a)}">${esc(g.btn)} →</button></div>`;
  }
  function page(v, error) {
    K.view = v;
    if (!K.pulseTimer) K.pulseTimer = setInterval(pulse, 10000);
    if (K.tab === "tasks") K.tab = "chat";
    const fn = inSettings(K.tab) ? settings : { home, chat: window.ARChat.page, inbox, teams: window.ARTeams.page, mem: window.ARMem.page, evo: window.AREvo.page, wt: wtPage, log }[K.tab] || home;
    const body = fn(v);
    const chat = K.tab === "chat";
    const notes = chat ? "" : `${K.tab === "inbox" ? "" : gateBar(v)}${error ? errBox(error) : ""}${K.toast ? `<div class="good">${esc(K.toast)}</div>` : ""}`;
    return `<div class="k-wrap ar">${topBar(v)}<div class="ar-body"><aside class="ar-side"><div class="ar-brand"><div class="ar-logo">R</div><b>AgentRelay</b></div>${nav(v)}${who(v)}</aside><main class="ar-main k-main ar-tab-${K.tab} ${chat ? "ar-flush" : ""}" id="ar-main">${notes}${body}</main></div></div>${modal()}`;
  }

  // ---- 工作站点: the work sites the AI reaches with the owner's login.
  const KINDS = { okta: "Okta", google: "Google", form: "LDAP / 登录表单", manual: "在电脑上手动登录（不存密码）", none: "不用登录" };
  const needsPassword = (k) => k === "okta" || k === "google" || k === "form";
  // more is a folded block of the longer explanation under a short one.
  const fold = (text) => `<details class="small muted k-more"><summary>详细说明</summary>${text}</details>`;
  // wantsImport: the site's login comes by 粘贴 curl 导入登录 (it was
  // imported before, or the login wants a Touch ID the dedicated Chrome
  // does not have).
  const wantsImport = (s) => !!(s.imported || (s.login && /Touch ID/.test(s.login.text || "") && /粘贴 curl/.test(s.login.text || "")));
  // loginCell is a site's login: its state, when it was seen, and the
  // things to do about it.
  function loginCell(s) {
    let st;
    if (s.checking || K.wtChecking === s.id) st = `${pill("正在检查", "ac")}<div class="small muted">要自动登录时会多等一会儿</div>`;
    else if (!s.login) st = `${pill("还没检查")}`;
    else {
      // One line: what it is and what to do; the whole text folded under it.
      const ok = s.login.state === "ok";
      const word = ok ? "已登录" : s.login.state === "login" ? "要登录" : s.login.state === "unreachable" ? "访问不到" : "出错了";
      const short = !ok && s.login.short && s.login.short !== word ? s.login.short : "";
      st = `${pill(word, ok ? "ok" : "wa")}<div class="small muted">${short ? esc(short) + " · " : ""}${when(s.login.at)}</div>${ok || !s.login.text ? "" : fold(esc(s.login.text))}`;
    }
    if (s.browser === "everyday") return st + `<div class="k-acts"><button class="b link" data-a="kwt:check:${esc(s.id)}" ${s.checking || K.wtChecking === s.id ? "disabled" : ""}>检查</button><button class="b link" data-a="kwt:show:${esc(s.id)}">在平时的 Chrome 里打开</button></div>`;
    if (s.browser === "curl") {
      if (s.imported) st += `<div class="small muted">用 ${when(s.imported)} 粘贴的 curl 发请求，不开浏览器${s.keep ? "；每 20 分钟用它请求一次保持登录" : ""}</div>`;
      return st + `<div class="k-acts"><button class="b link" data-a="kwt:check:${esc(s.id)}" ${s.checking || K.wtChecking === s.id || !s.imported ? "disabled" : ""}>检查</button><button class="b link" data-a="kwt:import:${esc(s.id)}">${s.imported ? "重新粘贴 curl" : "粘贴 curl"}</button></div>`;
    }
    if (s.imported) st += `<div class="small muted">登录是 ${when(s.imported)} 粘贴 curl 导入的${s.keep ? "，每 20 分钟在后台访问一次保持登录" : ""}</div>`;
    const login = s.account || (s.login && s.login.state === "login") ? `<button class="b link" data-a="kwt:login:${esc(s.id)}">在电脑上登录一次</button>` : "";
    const imp = `<button class="b link" data-a="kwt:import:${esc(s.id)}">粘贴 curl 导入登录</button>`;
    const acts = `<div class="k-acts"><button class="b link" data-a="kwt:check:${esc(s.id)}" ${s.checking || K.wtChecking === s.id ? "disabled" : ""}>检查</button>${wantsImport(s) ? imp + login : login + imp}</div>`;
    return st + acts;
  }
  function wtPage() {
    const w = K.data && K.data.wt;
    if (!w) return `<h1>工作站点</h1><p class="lead">读取中…</p>`;
    let h = `<h1>工作站点</h1><p class="lead">让 AI 带着你的登录态访问工作上的站点（日志、查库、配置中心、任务调度等）。读直接做；写操作要你确认——开了「完全权限」时和你自己在 Mac 上用 IDE 一样：写操作（生产也一样）直接放行、不再问，AI 也可以带你给的 cookie 直接请求这些站点，手机任务不再限制能连的网站。电脑上的 Kiro IDE 和手机上的任务都能用。</p>`;
    const run = w.headed ? `专用 Chrome 开着窗口等你登录，登录好了窗口会自己关掉（最多开 10 分钟）；这期间 AI 要用站点会先等你登完（最多 2 分钟）。不想登了可以点 <button class="b" data-a="kwt:login-done">关掉窗口</button>` : w.running ? "专用 Chrome 在后台运行，10 分钟没用会自己关掉。" : "专用 Chrome 没在运行，用到时在后台打开。";
    h += `<div class="card"><div class="k-sw-row"><div class="grow"><b>打开工作站点</b><span>登录态存在 AgentRelay 自己的专用 Chrome 里，和你平时用的 Chrome 分开，AI 拿不到 cookie 和密码。</span>${fold(`打开后，AgentRelay 在 <code>${esc(w.skill_path)}</code> 放一份说明（skill），告诉 AI 有哪些站点、怎么用 <code>agentrelay wt</code> 访问；关掉时移走。<br>写操作（POST、PUT、DELETE，以及路径里带 delete、restart、deploy 这类词的 GET）要你确认：手机上的任务在聊天里发确认卡片，10 分钟没回算不同意；电脑上（Kiro IDE）用时弹出确认框，同时在通知聊天里发一张确认卡片、在「概览」的「等你处理」里列出来，哪边先点算哪边，10 分钟没人点算不同意。上面写的是 AI 真正要发的请求，同意只放行那一个。<br>生产环境的输出里，邮箱和手机号会打码。<br>开了「完全权限」后，所有站点（生产也一样）的写操作直接放行、不再弹确认，AI 也可以带你给的 cookie 直接请求这些站点。`)}</div><input type="checkbox" class="k-sw" data-c="kwt-enable" ${w.enabled ? "checked" : ""}></div>`;
    if (!w.chrome) h += `<div class="pend">这台电脑没有装 Google Chrome。工作站点要用 Chrome 保存登录态，请先安装 Chrome。</div>`;
    if (w.skill === "conflict") h += `<div class="pend">${esc(w.skill_path)} 已经有一个不是 AgentRelay 写的 skill（可能是你以前自己配的 wt），AgentRelay 不会覆盖它。<div class="row"><button class="b" data-a="kwt:replace-skill">把它挪进废纸篓，换成 AgentRelay 的并打开</button></div></div>`;
    h += `<div class="small muted">${run}</div></div>`;
    const ed = K.wtEdit;
    h += `<h3>账号</h3><div class="card"><div class="small muted">一个账号可以给好几个站点用。存了密码的账号，登录失效时会自动重新登录。</div>${fold("密码存在 AgentRelay 的密钥文件里（和聊天工具的凭据一样），页面上不显示。Okta、Google、LDAP 和其他表单登录的账号会用这里的用户名和密码自动重新登录：同一个账号同时只登录一次，密码不对不会反复试，免得账号被锁。登录不上（比如要手机验证码）会在聊天里提醒你，这时点站点的「在电脑上登录一次」。AgentRelay 每 4 小时自动检查一遍各站点的登录。")}`;
    const accs = w.accounts || [];
    h += accs.length ? `<table class="k-t"><tr><th>名称</th><th>登录方式</th><th>用户名</th><th>密码</th><th>二次验证</th><th>站点</th><th></th></tr>${accs.map((a) => `<tr class="${K.wtSaved && K.wtSaved.type === "account" && K.wtSaved.id === a.id ? "k-new" : ""}"><td><b>${esc(a.name)}</b><div class="small muted mono">${esc(a.id)}</div></td><td>${esc(KINDS[a.kind] || a.kind)}</td><td>${esc(a.username || "—")}</td><td>${needsPassword(a.kind) ? (a.has_password ? pill("已保存", "ok") : pill("没存密码，不能自动登录", "wa")) : "—"}</td><td>${!needsPassword(a.kind) ? "—" : a.two_factor === "totp" ? (a.has_otp ? pill("用密钥自动算", "ok") : pill("没存 OTP 密钥", "wa")) : a.two_factor === "ask" ? pill("每次问我要") : `<span class="small muted">不处理</span>`}</td><td>${a.sites} 个</td><td><div class="k-acts"><button class="b link" data-a="kwt:edit-account:${esc(a.id)}">编辑</button><button class="b link k-danger" data-a="kwt:del-account:${esc(a.id)}">删除</button></div></td></tr>`).join("")}</table>` : `<div class="small muted">还没有账号。</div>`;
    h += savedNote("account");
    if (ed && ed.type === "account") h += accountForm(w, ed);
    else h += `<div class="row"><button class="b" data-a="kwt:new-account">添加账号</button></div>`;
    h += `</div><h3>站点</h3><div class="card"><div class="small muted">只有登记在这里的站点 AI 才能访问。保存后会在后台检查一次登录。</div>`;
    const sites = w.sites || [];
    const accName = (id) => { const a = accs.find((x) => x.id === id); return a ? a.name : id ? id : "不用登录"; };
    // Sites by their account: one login of an account (one Okta) holds for
    // all its sites, so its row says how many hold and logs in once.
    const row = (s) => `<tr class="${K.wtSaved && K.wtSaved.type === "site" && K.wtSaved.id === s.id ? "k-new" : ""}"><td><b>${esc(s.name)}</b> ${s.env === "prod" ? pill("生产", "bad") : pill("非生产")}${s.browser === "everyday" ? " " + pill("平时的 Chrome", "ac") : ""}${s.browser === "curl" ? " " + pill("粘贴 curl", "ac") : ""}${s.token_auth ? " " + pill("单页应用令牌") : ""}<div class="small muted mono">${esc(s.id)}</div></td><td class="mono small">${esc(s.url)}</td><td>${loginCell(s)}</td><td><div class="k-acts"><button class="b link" data-a="kwt:edit-site:${esc(s.id)}">编辑</button><button class="b link k-danger" data-a="kwt:del-site:${esc(s.id)}">删除</button></div></td></tr>`;
    const groups = [];
    for (const s of sites) {
      // 粘贴 curl sites have no account: the pasted request is the login.
      const key = s.browser === "curl" ? "\u0000curl" : s.account || "";
      let g = groups.find((x) => x.account === key);
      if (!g) groups.push((g = { account: key, sites: [] }));
      g.sites.push(s);
    }
    const head = (g) => {
      if (g.account === "\u0000curl") return `<tr class="k-grp"><td colspan="4"><div class="row"><b>粘贴 curl</b><span class="small muted">不开浏览器，用你粘贴的请求访问；失效了在那一行重新粘贴</span></div></td></tr>`;
      const a = accs.find((x) => x.id === g.account);
      const ok = g.sites.filter((s) => s.login && s.login.state === "ok").length;
      const need = g.sites.filter((s) => s.login && s.login.state === "login");
      const what = g.account ? `${a ? esc(KINDS[a.kind] || a.kind) + " · " : ""}${g.sites.length} 个站点${g.sites.length > 1 ? `，${ok} 个已登录` : ""}${need.length ? `，<span class="wac">${need.length} 个要登录</span>` : ""}` : "这些站点不用登录";
      const login = need.length ? (need[0].browser === "everyday" ? `<button class="b link" data-a="kwt:show:${esc(need[0].id)}">在平时的 Chrome 里打开</button>` : wantsImport(need[0]) ? `<button class="b link" data-a="kwt:import:${esc(need[0].id)}">粘贴 curl 导入登录</button>` : `<button class="b link" data-a="kwt:login:${esc(need[0].id)}">在电脑上登录一次</button>${g.sites.length > 1 ? `<span class="small muted">登录好以后，这个账号下的站点都会重新检查</span>` : ""}`) : "";
      return `<tr class="k-grp"><td colspan="4"><div class="row"><b>${g.account ? esc(accName(g.account)) : "不用登录"}</b><span class="small muted">${what}</span>${login}</div></td></tr>`;
    };
    if (sites.some((s) => s.browser === "everyday")) h += `<div class="pend small">有站点用你平时的 Chrome：先在平时的 Chrome 菜单「显示 → 开发者」里勾上「允许 Apple 事件中的 JavaScript」（用到的每个 Chrome 个人资料各勾一次）；第一次用时 macOS 会问「AgentRelay 想控制 Google Chrome」，点「允许」。AI 访问时会在你的 Chrome 里开一个标签页，读完就关，不切走你正在看的标签页。${fold("用平时的 Chrome 的站点：不用在 AgentRelay 里登录，你在平时的 Chrome 里登着就行，Touch ID 也能用；AgentRelay 不替你自动登录，截不了图；接口在别的域名上时浏览器可能不让跨域读。AgentRelay 可以在你平时 Chrome 的网页里运行脚本，碰得到那里的登录状态。")}</div>`;
    h += sites.length ? `<table class="k-t k-sites"><tr><th>站点</th><th>地址</th><th>登录</th><th></th></tr>${groups.map((g) => head(g) + g.sites.map(row).join("")).join("")}</table>` : `<div class="small muted">还没有站点。</div>`;
    h += savedNote("site");
    if (K.wtBusy) h += `<div class="small muted k-saved">${esc(K.wtBusy)}</div>`;
    if (ed && ed.type === "import") h += importForm(w, ed);
    else h += `<div class="row"><button class="b" data-a="kwt:new-site">添加站点</button>${sites.length ? (sites.some((s) => s.checking) || K.wtChecking ? `<button class="b" disabled>正在检查…</button>` : `<button class="b" data-a="kwt:check-all">全部检查一遍</button>`) : ""}</div>`;
    h += `</div>`;
    const defs = w.egress_defaults || [], blocked = w.egress_blocked || [];
    h += `<h3>手机任务能连的网站</h3><div class="card"><div class="k-sw-row"><div class="grow"><b>手机任务只能连名单里的网站</b><span>免得 AI 被网页里的话骗着把查到的数据发出去。别的网站一律拒绝，记在「记录」里。电脑上的 Kiro IDE 不受影响。</span>${fold("手机上派的任务联网都经过 AgentRelay，只放行一直放行的网站（AI 服务、Lark、GitHub、常用的包仓库）、任务所在仓库的远端和你在下面加的网站。登记的工作站点也不能直连，要用 <code>agentrelay wt</code>。改了以后，下一轮任务开始生效。")}</div><input type="checkbox" class="k-sw" data-c="kwt-egress" ${w.egress ? "checked" : ""}></div>`;
    if (blocked.length) {
      h += `<div class="k-blocked"><b class="small">最近被拦下的</b>${blocked.map((x) => `<div class="k-sw-row"><div class="grow"><b class="mono">${esc(x.host)}</b><span>#${x.task} · ${when(x.at)}${x.times > 1 ? ` · 拦了 ${x.times} 次` : ""}</span></div><button class="b" data-a="kwt:allow-host:${esc(x.host)}">放行</button></div>`).join("")}<div class="small muted">放行前想一下这个网站是不是任务真的需要的；后台重启后这里清空，完整的在「记录」里。</div></div>`;
    }
    h += `<div class="fld"><label for="wt-e-allow">你加的网站（一行一个，例如 <span class="mono">example.com</span> 或 <span class="mono">*.example.com</span>；子域名自动包含）</label><textarea id="wt-e-allow" class="mono k-ta" rows="3">${esc((w.egress_allow || []).join("\n"))}</textarea></div>`;
    h += `<details class="small muted"><summary>一直放行的网站（${defs.length} 个：AI 服务、Lark、GitHub、常用的包仓库）</summary><div class="mono">${defs.map(esc).join("、")}</div></details>`;
    h += `<div class="row"><button class="b pri" data-a="kwt:save-egress">保存名单</button></div></div>`;
    return h;
  }
  const fld = (id, label, val, extra) => `<div class="fld"><label for="${id}">${label}</label><input id="${id}" value="${esc(val || "")}" ${extra || ""}></div>`;
  function accountForm(w, ed) {
    const a = Object.assign({ kind: "okta" }, (w.accounts || []).find((x) => x.id === ed.id) || {}, ed.draft || {});
    const kind = ed.kind || a.kind;
    const opts = (w.login_kinds || []).map((k) => `<option value="${k}" ${k === kind ? "selected" : ""}>${esc(KINDS[k] || k)}</option>`).join("");
    let h = `<div class="card" id="wt-form"><div class="ct"><span>${ed.id ? "编辑账号" : "添加账号"}</span></div><div class="fld-row">${fld("wt-a-name", "名称", a.name, 'placeholder="例如：公司 Okta"')}${fld("wt-a-id", "代号（可不填）", a.id, 'placeholder="不填就按名称起" class="mono"')}<div class="fld"><label for="wt-a-kind">登录方式</label><select id="wt-a-kind" data-c="kwt-kind">${opts}</select></div></div>`;
    if (needsPassword(kind)) {
      const tf = ed.tf !== undefined ? ed.tf : a.two_factor || "";
      h += `<div class="fld-row">${fld("wt-a-user", "用户名", a.username, 'autocomplete="off"')}${fld("wt-a-pass", "密码", a.password || "", `type="password" autocomplete="new-password" placeholder="${a.has_password ? "已保存，不改就留空" : ""}"`)}${fld("wt-a-login", "登录地址（可不填）", a.login_url, 'placeholder="站点自己会跳过去时不用填"')}</div>`;
      h += `<div class="fld-row"><div class="fld"><label for="wt-a-2fa">二次验证（提交密码后要 OTP 验证码时）</label><select id="wt-a-2fa" data-c="kwt-2fa"><option value="" ${tf === "" ? "selected" : ""}>不处理（停下来提醒我）</option><option value="ask" ${tf === "ask" ? "selected" : ""}>每次问我要验证码（发到通知私聊和「等你处理」）</option><option value="totp" ${tf === "totp" ? "selected" : ""}>用密钥自动算（不用我动手）</option></select></div>${tf === "totp" ? fld("wt-a-otp", "OTP 密钥", a.otp || "", `type="password" autocomplete="off" class="mono" placeholder="${a.has_otp ? "已保存，不改就留空" : "粘贴 otpauth://totp/… 链接，或 secret 那串字母数字"}"`) : ""}</div>`;
      if (tf === "totp") h += `<div class="small muted">密钥在绑定验证器时的二维码里：二维码内容是 <span class="mono">otpauth://totp/…?secret=…</span>，粘贴整条或只粘贴 secret 都行。和密码一样存在 AgentRelay 的密钥文件里，页面上不显示；AgentRelay 用它算出和手机验证器 App 一样的 6 位码。</div>`;
      else if (tf === "ask") h += `<div class="small muted">AI 用到站点、需要重新登录时，在通知私聊里问你要验证码：直接回复数字，或者在电脑上的「概览 → 等你处理」里填，3 分钟内有效。后台定时检查时不问你。</div>`;
    }
    else h += `<div class="small muted">${kind === "manual" ? "这种账号不存密码：登录失效时，点站点的「在电脑上登录一次」，在弹出的 Chrome 里自己登录（适合要两步验证的站点）。" : "站点不需要登录。"}</div>`;
    return h + `${formErr(ed)}<div class="row"><button class="b pri" data-a="kwt:save-account">保存</button><button class="b" data-a="kwt:cancel">取消</button></div></div>`;
  }
  // savedNote says, under the list, what the last saved form saved.
  function savedNote(type) {
    const s = K.wtSaved;
    return s && s.type === type && s.note ? (s.check ? `<div class="small k-saved">${esc(s.note)}</div>` : `<div class="good k-saved">✓ ${esc(s.note)}</div>`) : "";
  }
  // formErr is the reason the last save of this form failed, shown right
  // above its buttons (the page's own error line is out of sight up top).
  const formErr = (ed) => (ed.err ? `<div class="err">${esc(ed.err)}</div>` : "");
  const listText = (x) => (Array.isArray(x) ? x.join(", ") : x || "");
  // importForm is 粘贴 curl 导入登录 for one site.
  function importForm(w, ed) {
    const s = (w.sites || []).find((x) => x.id === ed.id) || { name: ed.id, url: "" };
    const cv = s.browser === "curl";
    if (cv) return `<div class="card" id="wt-form"><div class="ct"><span>给「${esc(s.name)}」粘贴 curl</span></div>
      <div class="small">把你平时 Chrome 里这个站点的一条请求整条存下来，之后 AI 访问这个站点都用它发请求，不开浏览器：</div>
      <ol class="small k-steps"><li>在平时的 Chrome 里打开 <span class="mono">${esc(s.url)}</span>，确认已经登录。</li><li>按 <b>F12</b>（或 ⌥⌘I）打开开发者工具，点「网络」，刷新一下页面；只看接口请求时点上面的「Fetch/XHR」。</li><li>右键一个这个站点的接口请求，选「复制 → 以 cURL 格式复制」。选 AI 要调的那类接口最稳：它带着接口要的令牌和请求头。</li><li>粘贴到下面。</li></ol>
      <div class="fld"><textarea id="wt-i-curl" class="mono k-ta" rows="7" placeholder="curl 'https://…' -H '…' -b '…'"></textarea><small>cookie、Authorization 令牌和其他请求头（比如 CSRF、站点自己的头）都存进 AgentRelay 的密钥文件，不显示、不进日志；粘贴的原文用完就丢。再粘贴一次会整条换掉。</small></div>
      ${formErr(ed)}<div class="row"><button class="b pri" data-a="kwt:save-import">保存并检查</button><button class="b" data-a="kwt:cancel">取消</button></div></div>`;
    return `<div class="card" id="wt-form"><div class="ct"><span>给「${esc(s.name)}」粘贴 curl 导入登录</span></div>
      <div class="small">专用 Chrome 自己登录不上时（比如登录要 Touch ID），把你平时 Chrome 里的登录搬过来：</div>
      <ol class="small k-steps"><li>在平时的 Chrome 里打开 <span class="mono">${esc(s.url)}</span>，确认已经登录。</li><li>按 <b>F12</b>（或 ⌥⌘I）打开开发者工具，点「网络」，刷新一下页面。</li><li>在列表里右键第一个请求（名字通常是网址的最后一段），选「复制 → 以 cURL 格式复制」。</li><li>粘贴到下面。站点会跳到 Okta 登录的，再打开 Okta 的页面复制一条一起粘贴，站点的登录过期时能自动续上。</li></ol>
      <div class="fld"><textarea id="wt-i-curl" class="mono k-ta" rows="7" placeholder="curl 'https://…' -H '…' -b '…'"></textarea><small>只取里面的 cookie 放进专用 Chrome，粘贴的内容用完就丢，不存、不进日志。导入后每 20 分钟在后台访问一次，让登录一直有效；过期了会在通知里提醒你重新粘贴。接口要 Authorization 令牌时，把站点改成「粘贴 curl（不开浏览器）」。</small></div>
      ${formErr(ed)}<div class="row"><button class="b pri" data-a="kwt:save-import">导入并检查</button><button class="b" data-a="kwt:cancel">取消</button></div></div>`;
  }
  function siteForm(w, ed) {
    const s = Object.assign({ env: "nonprod" }, (w.sites || []).find((x) => x.id === ed.id) || {}, ed.draft || {});
    // Checkboxes: the server sends booleans, a redrawn draft sends "1"/"0".
    const on = (v) => v === true || v === "1";
    const ev = s.browser === "everyday", cv = s.browser === "curl";
    const accs = `<option value="">不用登录</option>` + (w.accounts || []).map((a) => `<option value="${esc(a.id)}" ${a.id === s.account ? "selected" : ""}>${esc(a.name)}</option>`).join("");
    return `<div class="ct"><span>${ed.id ? "编辑站点" : "添加站点"}</span></div><div class="fld-row">${fld("wt-s-name", "名称", s.name, 'placeholder="例如：日志 QA"')}${fld("wt-s-id", "代号（AI 用它来指这个站点，可不填）", s.id, 'placeholder="不填就按名称或地址起" class="mono"')}</div>
      <div class="fld-row">${fld("wt-s-url", "地址", s.url, 'placeholder="https://…" class="mono"')}<div class="fld"><label for="wt-s-env">环境</label><select id="wt-s-env"><option value="nonprod" ${s.env !== "prod" ? "selected" : ""}>非生产</option><option value="prod" ${s.env === "prod" ? "selected" : ""}>生产</option></select></div>${cv ? `<div class="fld"><label>账号</label><div class="small muted">用粘贴的 curl 访问时不用账号：登录信息就在 curl 里。</div></div>` : `<div class="fld"><label for="wt-s-acc">账号</label><select id="wt-s-acc">${accs}</select></div>`}</div>
      <div class="fld-row">${fld("wt-s-check", "检查登录用的路径（可不填）", s.check, 'placeholder="不填就打开首页" class="mono"')}${fld("wt-s-hosts", "其他域名（可不填）", listText(s.hosts), 'placeholder="接口在别的子域名时填，逗号隔开" class="mono"')}</div>
      <div class="fld"><label for="wt-s-browser">怎么访问</label><select id="wt-s-browser" data-c="kwt-browser"><option value="" ${s.browser !== "everyday" ? "selected" : ""}>专用 Chrome（默认：在后台，能自动登录、能截图）</option><option value="everyday" ${s.browser === "everyday" ? "selected" : ""}>平时的 Chrome（用你已经登着的登录，Touch ID 也能用；会在你的 Chrome 里开标签页，不能截图）</option><option value="curl" ${cv ? "selected" : ""}>粘贴 curl（不开浏览器：保存你粘贴的请求，之后都用它发请求；不能截图）</option></select>${cv ? `<small>保存后粘贴一条这个站点的请求：cookie、令牌和其他请求头都存下来，AI 访问这个站点时每次都带上。服务器发回的新 cookie 也会存回去；要重新登录时提醒你再粘贴一次。</small>` : ""}</div>
      ${ev ? `<label class="k-chk"><input type="checkbox" id="wt-s-token" data-c="kwt-token" ${on(s.token_auth) ? "checked" : ""}> 单页应用：登录态是浏览器 localStorage 里的令牌（接口靠 Authorization 头带上，不是 cookie）。AI 会自动取出令牌带上，登录检查也看令牌在不在。</label>
      ${on(s.token_auth) ? fld("wt-s-tokenkey", "令牌在 localStorage 里的键名（可不填，自动找 JWT）", s.token_key, 'class="mono" placeholder="不填就自动找 eyJ… 开头的那串"') : ""}` : `<label class="k-chk"><input type="checkbox" id="wt-s-keep" ${on(s.keep) ? "checked" : ""}> ${cv ? "保持登录：每 20 分钟用保存的 curl 请求一次，免得登录因为闲置过期（粘贴后自动打开）" : "保持登录：每 20 分钟在后台访问一次，免得登录因为闲置过期（粘贴 curl 导入登录后自动打开）"}</label>`}
      <div class="fld"><label for="wt-s-read">其实只是读的 POST 接口（可不填）</label><input id="wt-s-read" class="mono" value="${esc(listText(s.read_post))}" placeholder="例如 /api/search, /query/*（* 表示后面随便）"><small>GET 请求本来就能读；搜索、查询这类用 POST 发的读请求，写在这里才放行。其他 POST、PUT、DELETE，以及路径里带 delete、restart、deploy 这类词的 GET 都算写，每次都要你确认。</small></div>
      ${formErr(ed)}<div class="row" style="justify-content:flex-end"><button class="b" data-a="kwt:cancel">取消</button><button class="b pri" data-a="kwt:save-site">保存</button></div>`;
  }
  const val = (id) => { const e = document.getElementById(id); return e ? e.value : ""; };
  // scrollToForm brings the just-opened edit/add form into view: the
  // sites and accounts lists can be long, so the form (drawn after the
  // list) would otherwise open below the fold.
  function scrollToForm() {
    requestAnimationFrame(() => { const e = document.getElementById("wt-form"); if (e) e.scrollIntoView({ block: "center", behavior: "smooth" }); });
  }
  function wtClick(val0, act, render) {
    const i = val0.indexOf(":"), op = i < 0 ? val0 : val0.slice(0, i), id = i < 0 ? "" : val0.slice(i + 1);
    // save sends a form: what was typed stays in the form until it is
    // saved (an error keeps it, shown right above the form); saved, the
    // form closes and the page says what was saved where the list is.
    const save = (ed, draft, args) => {
      K.wtEdit = Object.assign({}, ed, { draft, kind: draft.kind || ed.kind, err: "" });
      return act({ action: "wt", args }).then(() => {
        const e = document.querySelector(".k-main .err");
        if (e) { K.wtEdit.err = e.textContent; render(); return; }
        K.wtEdit = null;
        K.wtSaved = { type: ed.type, id: draft.id };
        load(render);
      });
    };
    const send = (args, busy) => { if (busy) { K.wtBusy = busy; render(); } return act({ action: "wt", args }).finally(() => { K.wtBusy = ""; load(render); }); };
    switch (op) {
      case "new-account": K.wtEdit = { type: "account" }; K.wtSaved = null; render(); return scrollToForm();
      case "edit-account": K.wtEdit = { type: "account", id }; K.wtSaved = null; render(); return scrollToForm();
      case "new-site": K.wtEdit = { type: "site" }; K.wtSaved = null; return render();
      case "edit-site": K.wtEdit = { type: "site", id }; K.wtSaved = null; return render();
      case "show": return send({ op: "show_everyday", id }, "正在平时的 Chrome 里打开…");
      case "import": K.tab = "wt"; K.wtEdit = { type: "import", id }; K.wtSaved = null; render(); { const e = document.getElementById("wt-i-curl"); if (e) { e.scrollIntoView({ block: "center" }); e.focus(); } } return;
      case "save-import": {
        const ed = K.wtEdit || {};
        const curl = val("wt-i-curl");
        K.wtBusy = "正在导入并打开这个站点检查登录…"; render();
        { const e = document.getElementById("wt-i-curl"); if (e) e.value = curl; }
        return act({ action: "wt", args: { op: "import_curl", id: ed.id, curl } }).then(() => {
          K.wtBusy = "";
          const e = document.querySelector(".k-main .err");
          if (e) { K.wtEdit = Object.assign({}, ed, { err: e.textContent }); render(); { const t = document.getElementById("wt-i-curl"); if (t) t.value = curl; } return; }
          K.wtEdit = null; K.wtSaved = { type: "site", id: ed.id }; load(render);
        });
      }
      case "cancel": K.wtEdit = null; K.wtSaved = null; return render();
      case "save-account": {
        const ed = K.wtEdit || {};
        const draft = { id: val("wt-a-id"), name: val("wt-a-name"), kind: val("wt-a-kind"), username: val("wt-a-user"), password: val("wt-a-pass"), login_url: val("wt-a-login"), two_factor: val("wt-a-2fa"), otp: val("wt-a-otp") };
        return save(ed, draft, Object.assign({ op: "save_account", old_id: ed.id || "" }, draft));
      }
      case "save-site": {
        const ed = K.wtEdit || {};
        const keepBox = document.getElementById("wt-s-keep");
        const draft = { id: val("wt-s-id"), name: val("wt-s-name"), url: val("wt-s-url"), env: val("wt-s-env"), account: val("wt-s-acc"), check: val("wt-s-check"), hosts: val("wt-s-hosts"), read_post: val("wt-s-read"), keep: keepBox && keepBox.checked ? "1" : "0", browser: val("wt-s-browser"),
          token_auth: (document.getElementById("wt-s-token") || {}).checked ? "1" : "0", token_key: val("wt-s-tokenkey") };
        return save(ed, draft, Object.assign({ op: "save_site", old_id: ed.id || "" }, draft, { hosts: draft.hosts, read_post: draft.read_post }));
      }
      case "del-account": if (confirm("删除这个账号？它的密码也会删掉。")) send({ op: "delete_account", id }); return;
      case "del-site": if (confirm("删除这个站点？AI 之后就不能访问它了。")) send({ op: "delete_site", id }); return;
      case "check": K.wtSaved = { type: "site", id, check: true }; K.wtChecking = id; return send({ op: "check", id }, "正在打开这个站点看登录还在不在，要自动登录时会多等一会儿…").finally(() => { K.wtChecking = ""; render(); });
      case "check-all": K.wtSaved = { type: "site", id: "", check: true }; return send({ op: "check" });
      case "login": return send({ op: "login", id }, "正在打开专用 Chrome…");
      case "login-done": return send({ op: "login_done" });
      case "write": { const [n, dec] = id.split(":"); return send({ op: "decide_write", id: n, value: dec }); }
      case "code": return send({ op: "answer_code", id, code: val("wt-code-" + id) });
      case "allow-host": return send({ op: "allow_host", host: id });
      case "replace-skill": if (confirm("把 " + (K.data.wt.skill_path || "这个 skill") + " 所在的文件夹挪进废纸篓，换成 AgentRelay 写的，并打开工作站点？想恢复时从废纸篓拖回来。")) send({ op: "replace_skill" }); return;
      case "save-egress": return send({ op: "save_egress", value: (K.data && K.data.wt && K.data.wt.egress) ? "1" : "0", allow: val("wt-e-allow") });
    }
  }
  // ---- events; act posts /api/action and re-renders, render redraws.
  function click(k, val, act, render) {
    if (window.ARChat.click(k, val)) return true;
    if (window.ARMem.click(k, val)) return true;
    if (window.AREvo.click(k, val)) return true;
    switch (k) {
      case "ktheme": window.ARTheme.set(val); act({ action: "console_setting", args: { key: "appearance", value: val } }); return true;
      case "knewteam": K.toast = ""; K.tab = "teams"; window.ARTeams.create(K.view, val); render(); return true;
      case "kteam": K.toast = ""; if (val === "new") { K.tab = "teams"; window.ARTeams.create(K.view); } else { K.tab = "teams"; window.ARTeams.show(Number(val)); } render(); return true;
      case "kwork": { const [t, w] = val.split(":").map(Number); K.toast = ""; K.tab = "teams"; window.ARTeams.show(t, w); render(); return true; }
      case "knew": K.tab = "chat"; K.toast = ""; window.ARChat.open({ kind: "new" }); render(); return true;
      case "kzpal": window.ARPal.open(); return true;
      case "kzshot": shot(render); return true;
      case "kconv": K.tab = "chat"; K.toast = ""; window.ARChat.open({ kind: "task", id: Number(val) }); render(); return true;
      case "ktab": if (val === "perm") { K.sec = null; loadSec().then(render); } K.tab = val; if (val === "teams") window.ARTeams.open(); if (val === "chat") window.ARChat.load(); if (val === "mem") window.ARMem.load(); if (val === "evo") window.AREvo.load(); K.toast = ""; K.wtSaved = null; if (val === "log" && K.filter !== "usage") { K.audit = null; loadAudit(false).then(render); } if (val === "wt") load(render); render(); return true;
      case "kfold": K.folder = Number(val); render(); return true;
      case "kwt": wtClick(val, act, render); return true;
      case "kpeer": peerClick(val, render); return true;
      case "kallow": {
        const boxes = [...document.querySelectorAll(".k-allow")];
        const checked = boxes.filter((b) => b.checked).map((b) => b.value);
        // All or none checked means no limit (send empty).
        const ids = checked.length === boxes.length ? [] : checked;
        act({ action: "console_setting", args: { key: "models_allowed", value: ids.join(",") } }).then((ok) => { if (ok) K.toast = ids.length ? "已限定自动选模型的范围。" : "已取消限定，自动选可用全部模型。"; load(render); });
        return true;
      }
      case "kfilter": K.filter = val; K.audit = null; render(); if (val !== "usage") loadAudit(false).then(render); return true;
      case "kmore": loadAudit(true).then(render); return true;
      case "kappr": { const [id, dec] = val.split(":"); act({ action: "approve", args: { approval_id: id, decision: dec } }).then((ok) => { if (ok) K.toast = dec === "approved" ? "已同意，聊天工具里的确认卡片也改好了。" : "已拒绝，这一步不做。"; load(render); if (K.tab === "chat") window.ARChat.load(); }); return true; }
      case "kstop": act({ action: "stop_task", args: { task_id: val } }).then((ok) => { if (ok) K.toast = "已经让它停下，已经做的改动留在文件夹里。"; load(render); if (K.tab === "chat") window.ARChat.load(); }); return true;
      case "kmode": {
        // 和 IDE 一样 / 严格模式 / 完全权限 (完全权限 asks first, in its modal).
        const g = (K.data && K.data.global) || {};
        if (val === "full") { if (!g.full_access) { K.modal = { full: true }; render(); } return true; }
        const strict = val === "strict";
        if (!g.full_access && !!g.strict === strict) return true;
        (g.full_access ? act({ action: "console_setting", args: { key: "full_access", value: "0" } }) : Promise.resolve())
          .then(() => act({ action: "console_setting", args: { key: "strict", value: strict ? "1" : "0" } }))
          .then((ok) => { if (ok) K.toast = strict ? "已换成严格模式，下一轮开始生效。" : "已换成「和 IDE 一样」，下一轮开始生效。"; load(render); });
        return true;
      }
      case "kbridge": K.stoppingBridge = true; render(); act({ action: "stop_bridge" }).then((ok) => { if (ok) K.toast = "已经停掉旧桥接，之后的消息和按钮都交给 AgentRelay。"; }).finally(() => { K.stoppingBridge = false; load(render); }); return true;
      case "khealth": K.rechecking = true; render(); act({ action: "health_recheck" }).finally(() => { K.rechecking = false; load(render); }); return true;
      case "kdoctor": K.doctoring = true; render(); act({ action: "doctor" }).finally(() => { K.doctoring = false; load(render); }); return true;
      case "ctest": act({ action: "test_notify" }).then((ok) => { if (ok) K.toast = "测试消息已发出，看一眼聊天工具。"; render(); }); return true;
      case "kmodal":
        if (val === "yes" && K.modal && K.modal.allow) { const a = K.modal.allow; K.modal = null; act({ action: "console_setting", args: { key: "allow_" + a, value: "1" } }).then((ok) => { if (ok) K.toast = "已改成直接做，下一轮开始生效。"; load(render); }); }
        else if (val === "yes" && K.modal && K.modal.full) { K.modal = null; act({ action: "console_setting", args: { key: "full_access", value: "1" } }).then((ok) => { if (ok) K.toast = "完全权限已打开，下一轮开始生效。"; load(render); }); }
        else if (val === "yes" && K.modal) { const m = K.modal; K.modal = null; act({ action: "perm", args: { root_id: String(m.root), key: m.key, allowed: "1" } }).then((ok) => { if (ok) K.toast = "已放开，聊天工具里也发了通知。"; load(render); }); }
        else { K.modal = null; render(); }
        return true;
    }
    return false;
  }
  function change(el, act, render) {
    if (el.dataset.c === "kperm") {
      const root = Number(el.dataset.root), key = el.dataset.key;
      if (!el.checked) { act({ action: "perm", args: { root_id: String(root), key, allowed: "0" } }).then((ok) => { if (ok) K.toast = "已改回先问你。"; load(render); }); return true; }
      el.checked = false;
      const f = (K.data.folders || []).find((x) => x.root_id === root), p = K.data.perms.find((x) => x.key === key);
      K.modal = { root, key, folder: f ? f.workspace : "", title: p ? p.title : key };
      render();
      return true;
    }
    if (el.dataset.c === "kallow") {
      const key = el.dataset.key;
      if (!el.checked) { act({ action: "console_setting", args: { key: "allow_" + key, value: "0" } }).then((ok) => { if (ok) K.toast = "已改回先问你。"; load(render); }); return true; }
      el.checked = false;
      const row = el.closest(".k-sw-row"), b = row && row.querySelector("b");
      K.modal = { allow: key, title: b ? b.textContent : key };
      render();
      return true;
    }
    if (el.dataset.c === "kwt-enable") {
      act({ action: "wt", args: { op: "enable", value: el.checked ? "1" : "0" } }).then(() => load(render));
      return true;
    }
    if (el.dataset.c === "kwt-egress") {
      const allow = val("wt-e-allow");
      act({ action: "wt", args: { op: "save_egress", value: el.checked ? "1" : "0", allow } }).then(() => load(render));
      return true;
    }
    if (el.dataset.c === "kwt-kind") {
      // Keep what was typed, show the fields of the chosen kind.
      K.wtEdit = Object.assign({}, K.wtEdit, { kind: el.value, draft: { name: val("wt-a-name"), id: val("wt-a-id"), username: val("wt-a-user"), login_url: val("wt-a-login") } });
      render();
      return true;
    }
    if (el.dataset.c === "kwt-token") {
      const b = (id) => (document.getElementById(id) || {}).checked ? "1" : "0";
      K.wtEdit = Object.assign({}, K.wtEdit, { draft: { name: val("wt-s-name"), id: val("wt-s-id"), url: val("wt-s-url"), env: val("wt-s-env"),
        account: val("wt-s-acc"), check: val("wt-s-check"), hosts: val("wt-s-hosts"), read_post: val("wt-s-read"), browser: val("wt-s-browser"),
        keep: b("wt-s-keep"), token_auth: el.checked ? "1" : "0", token_key: val("wt-s-tokenkey") } });
      render();
      return true;
    }
    if (el.dataset.c === "kwt-browser") {
      // Keep what was typed; the checkboxes shown depend on the browser.
      const b = (id) => (document.getElementById(id) || {}).checked ? "1" : "0";
      K.wtEdit = Object.assign({}, K.wtEdit, { draft: { name: val("wt-s-name"), id: val("wt-s-id"), url: val("wt-s-url"), env: val("wt-s-env"),
        account: val("wt-s-acc"), check: val("wt-s-check"), hosts: val("wt-s-hosts"), read_post: val("wt-s-read"), browser: el.value,
        keep: b("wt-s-keep"), token_auth: b("wt-s-token"), token_key: val("wt-s-tokenkey") } });
      render();
      return true;
    }
    if (el.dataset.c === "kwt-2fa") {
      // Keep what was typed, show the secret box for 用密钥自动算.
      K.wtEdit = Object.assign({}, K.wtEdit, { tf: el.value, draft: { name: val("wt-a-name"), id: val("wt-a-id"), kind: val("wt-a-kind"), username: val("wt-a-user"), password: val("wt-a-pass"), login_url: val("wt-a-login") } });
      render();
      return true;
    }
    if (el.dataset.c === "kset" && el.dataset.key === "full_access" && el.checked) {
      el.checked = false;
      K.modal = { full: true };
      render();
      return true;
    }
    if (el.dataset.c === "kset") {
      const value = el.type === "checkbox" ? (el.checked ? "1" : "0") : el.value;
      // On an error the field keeps what was typed (the page draws it from the saved value).
      act({ action: "console_setting", args: { key: el.dataset.key, value } }).then((ok) => {
        if (ok) K.toast = "已保存。";
        load(render).then(() => {
          const i = !ok && el.type !== "checkbox" && document.querySelector(`[data-c="kset"][data-key="${el.dataset.key}"]`);
          if (i) i.value = value;
        });
      });
      return true;
    }
    return false;
  }

  // live says whether the open tab shows something that changes by itself:
  // 概览 and 任务 always, 工作站点 while a site is being checked and no form
  // is open (a redraw would drop what is typed).
  function live() {
    if (["home", "tasks", "chat", "inbox"].includes(K.tab)) return true;
    const w = K.data && K.data.wt;
    return K.tab === "wt" && !K.wtEdit && !!w && (w.headed || (w.sites || []).some((s) => s.checking));
  }
  // projectColor is a project folder's dot color on 总览 (-1: no team has it).
  const projectColor = (path) => { const p = projects().find((x) => x.path === path); return p ? p.color : -1; };
  window.ARK = { K, page, load, click, change, live, projectColor };
})();
