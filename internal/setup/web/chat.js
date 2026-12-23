"use strict";
// 对话 (v7 06-chat): the conversations, grouped by project, and the open
// one. A message typed here goes the way a phone message goes (the same
// scheduling, the task card in the chat), so the phone shows the same
// conversation. Answers show their conclusion; 证据 opens the rest. No
// inline styles or handlers: the page's CSP allows neither.
(function () {
  const { esc } = window.ARW;
  const API = "/api/console/chats";
  // open: { kind: "new" } | { kind: "task", id } | { kind: "ide", id }.
  const CH = { list: null, open: null, view: null, filter: "all", q: "", files: [], sending: false, error: "", note: "",
    ev: {}, more: {}, loading: false, timer: 0, stick: true, ws: 0, last: "" };
  let host = null;
  const ic = (n, cls) => `<svg class="i ${cls || ""}" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  const pad = (n) => String(n).padStart(2, "0");
  const sameDay = (a, b) => a.toDateString() === b.toDateString();
  function when(ms, withTime) {
    if (!ms) return "";
    const d = new Date(ms), now = new Date();
    const hm = pad(d.getHours()) + ":" + pad(d.getMinutes());
    if (Date.now() - ms < 120000 && !withTime) return "刚刚";
    if (sameDay(d, now)) return "今天 " + hm;
    const y = new Date(now); y.setDate(now.getDate() - 1);
    if (sameDay(d, y)) return withTime ? "昨天 " + hm : "昨天";
    return `${d.getMonth() + 1} 月 ${d.getDate()} 日` + (withTime ? " " + hm : "");
  }
  const mins = (ms) => { const m = Math.max(0, Math.round((Date.now() - ms) / 60000)); return m < 1 ? "不到 1 分钟" : m >= 60 ? `${Math.floor(m / 60)} 小时 ${m % 60} 分钟` : `${m} 分钟`; };
  // tag is a conversation's tag (the same words as 总览).
  function tag(c) {
    if (c.state === "waiting_approval" || c.state === "needs_owner") return ["等你", "wa"];
    if (c.state === "done") return ["做完了", "ok"];
    if (c.state === "not_done") return c.reason === "cancelled" ? ["已中止", ""] : ["出错了", "bad"];
    if (c.state === "queued" || c.state === "running") return ["在聊", "blue"];
    return ["做完了", "ok"];
  }
  const REASON = { cancelled: "你让它停下了，已经做的改动留在文件夹里。", timed_out: "做得太久，超时停下了。", interrupted: "后台重启打断了这一轮。",
    invalid_config: "AI 助手的配置有问题，去「设置 → 连接」看看。", failed: "AI 助手出错了，没做完。" };

  // ---- data
  async function get(url) {
    const r = await fetch(url, { credentials: "same-origin" });
    if (r.status === 401) { host.expired(); throw new Error("expired"); }
    if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || "读不出来，刷新一下再试。");
    return r.json();
  }
  async function load() {
    if (CH.loading) return;
    CH.loading = true;
    try {
      CH.list = await get(API);
      // 对话 opens on the latest conversation, else on a new one.
      if (!CH.open) CH.open = CH.list.chats.length ? { kind: "task", id: CH.list.chats[0].task_id } : { kind: "new" };
      if (CH.open.kind === "task") CH.view = await get(API + "?task=" + CH.open.id);
      else if (CH.open.kind === "ide") CH.view = await get(API + "?session=" + encodeURIComponent(CH.open.id));
      else CH.view = null;
      CH.error = CH.error === "读不出来，刷新一下再试。" ? "" : CH.error;
    } catch (e) { if (e.message !== "expired") CH.error = e.message; }
    CH.loading = false;
    if (window.ARK.K.tab === "chat") host.render();
    schedule();
  }
  function schedule() {
    clearTimeout(CH.timer);
    if (window.ARK.K.tab !== "chat") return;
    const live = CH.view && CH.view.live;
    CH.timer = setTimeout(() => { if (!document.hidden) load(); else schedule(); }, live ? 2000 : 6000);
  }
  function open(o) {
    CH.open = o; CH.view = null; CH.error = ""; CH.note = ""; CH.stick = true;
    if (o.kind !== "task" || !CH.list) CH.files = CH.files;
    load();
  }

  // ---- the list
  function groups() {
    const L = CH.list || { chats: [], sessions: [] }, q = CH.q.trim().toLowerCase();
    const items = [];
    for (const c of L.chats) {
      const [t, k] = tag(c);
      if (CH.filter === "wait" && t !== "等你") continue;
      if (CH.filter === "live" && t !== "在聊") continue;
      if (CH.filter === "done" && t !== "做完了") continue;
      if (q && !(c.title + " " + c.workspace).toLowerCase().includes(q)) continue;
      items.push({ ws: c.workspace_id, name: c.workspace, at: c.last, html: row(`ctask:${c.task_id}`, c.title || "（没有标题）", when(c.last), t, k, isOpen("task", c.task_id)) });
    }
    if (CH.filter === "all") for (const x of L.sessions) {
      if (q && !(x.title + " " + x.workspace).toLowerCase().includes(q)) continue;
      items.push({ ws: x.workspace_id, name: x.workspace, at: x.updated, html: row(`cide:${x.id}`, x.title, when(x.updated) + (x.ide_open ? " · IDE 开着" : ""), "Kiro IDE", "ide", isOpen("ide", x.id)) });
    }
    const by = new Map();
    for (const it of items) {
      if (!by.has(it.ws)) by.set(it.ws, { name: it.name, at: it.at, items: [] });
      const g = by.get(it.ws); g.items.push(it); g.at = Math.max(g.at, it.at);
    }
    for (const g of by.values()) g.items.sort((a, b) => b.at - a.at);
    return [...by.entries()].sort((a, b) => b[1].at - a[1].at);
  }
  const isOpen = (kind, id) => !!CH.open && CH.open.kind === kind && CH.open.id === id;
  function row(a, title, sub, t, k, on) {
    return `<button class="ar-cv ${on ? "on" : ""}" data-a="${esc(a)}"><div><div class="ar-ct">${esc(title)}</div><div class="ar-note">${esc(sub)}</div></div><span class="ar-ctag ${k}">${esc(t)}</span></button>`;
  }
  // colors are the projects' dots, the same as on 总览 when a team has the folder.
  function dot(wsID, i) {
    const L = CH.list || {};
    const p = (L.places || []).find((x) => x.id === wsID);
    const k = (window.ARK.projectColor && p) ? window.ARK.projectColor(p.path) : -1;
    return `<span class="dot c${k >= 0 ? k : i % 5}"></span>`;
  }
  function list() {
    const L = CH.list;
    const waiting = L ? L.chats.filter((c) => tag(c)[0] === "等你").length : 0;
    const f = (k, t) => `<button class="${CH.filter === k ? "on" : ""}" data-a="cflt:${k}">${t}</button>`;
    let body = "";
    if (!L) body = `<div class="ar-note ar-pad">正在读取…</div>`;
    else {
      const gs = groups();
      if (!gs.length) body = `<div class="ar-note ar-pad">${CH.q || CH.filter !== "all" ? "没有找到。" : "还没有对话。点「新对话」，说一句要做什么。"}</div>`;
      gs.forEach(([ws, g], i) => {
        const max = CH.more[ws] ? g.items.length : 8;
        body += `<div class="ar-cg"><div class="ar-cgh">${dot(ws, i)}${esc(g.name)}</div>${g.items.slice(0, max).map((x) => x.html).join("")}${g.items.length > max ? `<button class="ar-more ar-cgmore" data-a="cmore:${ws}">还有 ${g.items.length - max} 个 ›</button>` : ""}</div>`;
      });
    }
    return `<div class="ar-cl"><div class="ar-clh"><h2>对话</h2><button class="b sm pri" data-a="cnew">${ic("plus", "s")} 新对话</button></div>
      <label class="ar-srch">${ic("eye", "s")}<input id="c-q" placeholder="找以前的对话" value="${esc(CH.q)}" autocomplete="off"></label>
      <div class="ar-flt">${f("all", "全部")}${f("wait", "等你" + (waiting ? " " + waiting : ""))}${f("live", "在聊")}${f("done", "做完了")}</div>
      <div class="ar-cgs ar-keep" id="c-list">${body}</div>
      <div class="ar-note ar-clfoot">新活、小活、问问题，都从这里开始。小活在对话里直接做完。</div></div>`;
  }

  // ---- the thread
  // md is the little markdown an answer uses: code blocks, inline code,
  // bold, headings and lists, links shown as text.
  function md(text) {
    const parts = String(text || "").split(/```[^\n]*\n?/);
    return parts.map((p, i) => {
      if (i % 2) return `<pre class="ar-code"><code>${esc(p.replace(/\n$/, ""))}</code></pre>`;
      return p.split(/\n{2,}/).map((para) => {
        const lines = para.split("\n").filter((l) => l.trim() !== "");
        if (!lines.length) return "";
        const inline = (s) => esc(s).replace(/`([^`]+)`/g, "<code>$1</code>").replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>");
        if (lines.every((l) => /^\s*([-*•]|\d+[.)、])\s+/.test(l))) {
          const ordered = /^\s*\d/.test(lines[0]);
          return `<${ordered ? "ol" : "ul"}>${lines.map((l) => `<li>${inline(l.replace(/^\s*([-*•]|\d+[.)、])\s+/, ""))}</li>`).join("")}</${ordered ? "ol" : "ul"}>`;
        }
        return `<p>${lines.map((l) => /^#{1,6}\s/.test(l) ? `<b>${inline(l.replace(/^#{1,6}\s+/, ""))}</b>` : inline(l)).join("<br>")}</p>`;
      }).join("");
    }).join("");
  }
  // evidence is what 证据 holds: the AI's own 「## 证据」 part, then what
  // AgentRelay saw (tests, files, branch, pushes and PRs).
  function evidence(m) {
    const e = m.evidence || {}, items = [];
    if (m.detail) items.push("复现步骤和细节");
    if (e.test) items.push(e.test.exit_code === 0 ? "测试通过" : "测试没过");
    if (e.files_total) items.push(`改了 ${e.files_total} 个文件`);
    for (const p of e.proxies || []) if (p.kind === "pr" && p.state === "succeeded") items.push("PR");
    if (e.branch && !items.includes("PR")) items.push("分支 " + e.branch);
    return { items, failed: !!(e.test && e.test.exit_code !== 0) };
  }
  function evidenceBody(m) {
    const e = m.evidence || {};
    let h = m.detail ? `<div class="ar-evd">${md(m.detail)}</div>` : "";
    const li = [];
    if (e.test) li.push(`<li><b>测试</b><code>${esc(e.test.command)}</code> ${e.test.exit_code === 0 ? "通过" : e.test.exit_code < 0 ? "结果不明" : "没通过（退出码 " + e.test.exit_code + "）"}</li>`);
    if (e.files_total) li.push(`<li><b>改了 ${e.files_total} 个文件</b>${(e.files || []).map((f) => `<code>${esc(f.Path || f.path)}</code>${(f.Change || f.change) === "added" ? "（新增）" : (f.Change || f.change) === "deleted" ? "（删除）" : ""}`).join(" ")}${e.files_total > (e.files || []).length ? " …" : ""}</li>`);
    if (e.branch) li.push(`<li><b>分支</b><code>${esc(e.branch)}</code></li>`);
    for (const p of e.proxies || []) {
      const what = p.kind === "pr" ? "开 PR" : "推送";
      const res = p.state === "succeeded" ? (/^https?:\/\//.test(p.result || "") ? `<a href="${esc(p.result)}" target="_blank" rel="noreferrer">${esc(p.result)}</a>` : "做好了") : p.state === "failed" ? "没成功" : "结果不明";
      li.push(`<li><b>${what}</b><code>${esc(p.branch)}</code> ${res}</li>`);
    }
    if (e.not_sent && e.not_sent.length) li.push(`<li><b>没发出的文件</b>${e.not_sent.map(esc).join("、")}</li>`);
    if (li.length) h += `<ul class="ar-evl">${li.join("")}</ul>`;
    const meta = [e.model, e.effort, e.elapsed_ms ? "用了 " + Math.max(1, Math.round(e.elapsed_ms / 60000)) + " 分钟" : "", e.credits ? (Math.round(e.credits * 100) / 100) + " credits" : ""].filter(Boolean);
    if (meta.length) h += `<div class="ar-note">${esc(meta.join(" · "))}</div>`;
    return h || `<div class="ar-note">这一轮没有留下证据。</div>`;
  }
  function aiBubble(m, i) {
    const notDone = m.state && m.state !== "done";
    let head = "";
    if (m.state === "needs_owner") head = `<span class="pill wa">要你回到电脑前</span> `;
    else if (m.state === "not_done") head = `<span class="pill ${m.reason === "cancelled" ? "" : "bad"}">${m.reason === "cancelled" ? "已中止" : "没做完"}</span> `;
    let text = m.text ? md(m.text) : notDone ? `<p>${esc(REASON[m.reason] || (m.state === "needs_owner" ? "要你回到电脑前处理一下，处理好后接着做。" : "这一轮没做完。"))}</p>` : `<p class="ar-note">（没有回复）</p>`;
    const ev = evidence(m), open = !!CH.ev[i];
    const evb = ev.items.length || m.detail ? `<button class="ar-evb ${ev.failed ? "bad" : ""} ${open ? "on" : ""}" data-a="cev:${i}" aria-expanded="${open}">${ic(ev.failed ? "alert" : "check", "s")} 证据 ${open ? "▴" : "▾"}<span class="ar-note">${esc(ev.items.join(" · "))}</span></button>` : "";
    return `<div class="m-ai">${head}${text}${evb}${open ? `<div class="ar-evbox">${evidenceBody(m)}</div>` : ""}</div>`;
  }
  function liveBubble(lv, chat) {
    if (lv.approval_id) {
      return `<div class="m-ai ar-ask"><div class="ar-askh">${ic("hand", "s")} <b>AI 想做：${esc(lv.rule_title || "一件要你点头的事")}</b>${lv.proxied ? `<span class="ar-note">（同意后由 AgentRelay 代为执行）</span>` : ""}</div>
        ${lv.summary ? `<pre class="ar-req">${esc(lv.summary)}</pre>` : ""}<div class="ar-row"><button class="b sm ok" data-a="kappr:${lv.approval_id}:approved">同意</button><button class="b sm" data-a="kappr:${lv.approval_id}:declined">不同意</button><span class="ar-note">在这里点和在手机上点一样，只认第一次</span></div></div>`;
    }
    if (lv.state === "queued") return `<div class="m-ai ar-live"><span class="ar-note">排着队，前面那一轮做完就开始</span></div>`;
    return `<div class="m-ai ar-live"><span class="spin"></span><span>${lv.stopping ? "正在停下…" : "正在做 · 已经 " + mins(lv.started)}</span>${lv.stopping ? "" : `<button class="b sm k-danger" data-a="kstop:${chat.task_id}">中止</button>`}</div>`;
  }
  function thread() {
    const L = CH.list || {}, v = CH.view;
    const auto = L.auto_model !== false ? `<span class="ar-auto">${ic("spark", "s")} 模型和思考强度自动选</span>` : "";
    if (CH.open.kind === "new") {
      return `<div class="ar-chd"><div><b>新对话</b><div class="ar-note">说一句要做什么；选好项目，AI 在那个文件夹里做</div></div>${auto}</div>
        <div class="ar-thread ar-keep" id="c-thread"><div class="ar-hello">${ic("msg", "l")}<b>想让 AI 做什么？</b><span class="ar-note">查问题、改代码、整理文件都行。做完它把结论发回来，细节在「证据」里。<br>手机上也会收到这条对话的卡片，长按卡片回复就能接着聊。</span></div></div>`;
    }
    if (!v) return `<div class="ar-chd"><div><b>正在读取…</b></div>${auto}</div><div class="ar-thread" id="c-thread"></div>`;
    if (CH.open.kind === "ide") {
      const s = v.session, turns = v.turns || [];
      return `<div class="ar-chd"><div><b>${esc(s.title)}</b><div class="ar-note">Kiro IDE 里的会话 · ${esc(when(s.updated, true))} 更新</div></div>${auto}</div>
        <div class="ar-thread ar-keep" id="c-thread"><div class="ar-daysep">只读 · 在下面说一句，就在这里接着聊（AgentRelay 会从 IDE 接过这个会话）</div>${turns.map((m, i) => m.role === "owner" ? `<div class="m-me">${esc(m.text)}</div>` : aiBubble(m, "s" + i)).join("") || `<div class="ar-note">这个会话还没有内容。</div>`}</div>`;
    }
    const c = v.chat, ms = v.messages || [];
    let h = "", prev = null, earlier = false;
    ms.forEach((m, i) => {
      const d = new Date(m.at);
      if (!prev || !sameDay(prev, d) || m.at - prev.getTime() > 3 * 3600 * 1000) h += `<div class="ar-daysep">${esc(when(m.at, true))}</div>`;
      prev = d;
      if (m.earlier && !earlier) { earlier = true; h += `<div class="ar-daysep">以前的对话只留下了开头和结论的第一页</div>`; }
      h += m.role === "owner" ? `<div class="m-me" title="${m.source === "phone" ? "在手机上说的" : m.source === "console" ? "在电脑上说的" : ""}">${esc(m.text)}</div>` : aiBubble(m, i);
    });
    if (v.live) h += liveBubble(v.live, c);
    return `<div class="ar-chd"><div><b>${esc(c.title || "（没有标题）")}</b><div class="ar-note">${esc(c.workspace)} · ${esc(when(c.started, true))} 开始${c.imported ? " · 从 Kiro IDE 接过来的" : ""}</div></div>${auto}</div>
      <div class="ar-thread ar-keep" id="c-thread">${h}</div>`;
  }
  function composer() {
    const L = CH.list || { places: [] }, v = CH.view;
    let place;
    if (CH.open.kind === "task" && v) place = `<span class="chip">${ic("folder", "s")} ${esc(v.chat.workspace)}</span>`;
    else if (CH.open.kind === "ide") place = `<span class="chip">${ic("folder", "s")} ${esc((L.sessions.find((s) => s.id === CH.open.id) || {}).workspace || "")}</span>`;
    else {
      const ws = CH.ws || L.current || (L.places[0] || {}).id || 0;
      CH.ws = ws;
      place = `<label class="chip ar-pick">${ic("folder", "s")}<select id="c-ws" aria-label="在哪个项目里做">${L.places.map((p) => `<option value="${p.id}" ${p.id === ws ? "selected" : ""}>${esc(p.name)}</option>`).join("")}</select></label>`;
    }
    const files = CH.files.map((f, i) => `<span class="ar-file">${ic(f.kind === "image" ? "eye" : "doc", "s")}${esc(f.name)}<button data-a="cunfile:${i}" aria-label="去掉 ${esc(f.name)}">${ic("x", "s")}</button></span>`).join("");
    const ph = CH.open.kind === "new" ? "说一句要做什么…" : "接着说，或者开一件新活…";
    const can = CH.list && CH.list.can_send;
    return `<div class="ar-cmsg">${CH.error ? `<div class="ar-cerr" role="alert">${esc(CH.error)}</div>` : CH.note ? `<div class="ar-cnote" role="status">${esc(CH.note)}</div>` : ""}</div>
      <div class="card ar-comp"><div class="ar-files">${files}</div><div class="ar-row"><textarea id="c-text" rows="1" placeholder="${ph}" aria-label="消息"></textarea>
      <button class="chip" data-a="cfile" title="选文件或截图；也可以直接把截图粘贴进来，链接写在话里">${ic("clip", "s")} 文件 / 截图 / 链接</button><span class="ar-place">${place}</span>
      <button class="b pri sm ar-send" data-a="csend" ${CH.sending || !can ? "disabled" : ""} aria-label="发送" title="${can ? "发送（回车）" : "后台还没准备好"}">${CH.sending ? `<span class="spin"></span>` : ic("send", "s")}</button></div>
      <input type="file" id="c-file" class="hidden" multiple></div>`;
  }
  function page() {
    if (!CH.list && !CH.loading) load();
    if (!CH.open) return `<div class="ar-chat">${list()}<div class="ar-cr"><div class="ar-chd"><div><b>正在读取…</b></div></div><div class="ar-thread" id="c-thread"></div></div></div>`;
    return `<div class="ar-chat">${list()}<div class="ar-cr">${thread()}${composer()}</div></div>`;
  }
  // patch draws the page again around the message box, which stays as it
  // is: the page is drawn every few seconds, and replacing the box would
  // drop what is being typed (and an input method's composition).
  // It returns false when the page has no message box yet (the first
  // drawing was 「正在读取」): the caller then draws the whole page.
  function patch(app, html) {
    const tmp = document.createElement("div");
    tmp.innerHTML = html;
    if (!app.querySelector("#c-text") || !tmp.querySelector("#c-text")) return false;
    const swap = (sel) => { const a = app.querySelector(sel), b = tmp.querySelector(sel); if (a && b) a.replaceWith(b); };
    const listTop = (app.querySelector("#c-list") || {}).scrollTop || 0;
    [".ar-top", ".ar-side", ".ar-cl", ".ar-chd", ".ar-cmsg", ".ar-files", ".ar-place", ".ar-send"].forEach(swap);
    const l = app.querySelector("#c-list");
    if (l) l.scrollTop = listTop;
    const t = app.querySelector("#c-thread"), nt = tmp.querySelector("#c-thread");
    if (t && nt) { const top = t.scrollTop; t.innerHTML = nt.innerHTML; t.scrollTop = top; }
    const ta = app.querySelector("#c-text"), nta = tmp.querySelector("#c-text");
    if (ta && nta) ta.placeholder = nta.placeholder;
    const m = app.querySelector(".k-modal-bg"), nm = tmp.querySelector(".k-modal-bg");
    if (m && !nm) m.remove(); else if (!m && nm) app.appendChild(nm); else if (m && nm) m.replaceWith(nm);
    return true;
  }
  // after keeps the thread at its end while the owner is there, and sizes
  // the message box.
  function after() {
    const t = document.getElementById("c-thread");
    if (t && CH.open) {
      const key = CH.open.kind + ":" + (CH.open.id || "") + ":" + t.childElementCount;
      if (CH.stick && key !== CH.last) t.scrollTop = t.scrollHeight;
      CH.last = key;
    }
    size();
  }
  function size() {
    const ta = document.getElementById("c-text");
    if (!ta) return;
    ta.style.height = "auto";
    ta.style.height = Math.min(ta.scrollHeight, 200) + "px";
  }

  // ---- sending
  const b64 = (file) => new Promise((res, rej) => { const r = new FileReader(); r.onload = () => res(String(r.result).split(",")[1] || ""); r.onerror = () => rej(r.error); r.readAsDataURL(file); });
  async function addFiles(list) {
    for (const f of list) {
      if (CH.files.length >= 9) { CH.error = "一次最多发 9 个文件。"; break; }
      if (f.size > 30 << 20) { CH.error = `「${f.name}」太大了，超过 30 MB。`; continue; }
      try { CH.files.push({ name: f.name || "截图.png", kind: /^image\//.test(f.type) ? "image" : "file", data: await b64(f) }); }
      catch (e) { CH.error = `「${f.name}」没读出来，重新选一次。`; }
    }
    host.render();
  }
  async function send() {
    const ta = document.getElementById("c-text");
    const text = (ta ? ta.value : "").trim();
    if (CH.sending) return;
    if (!text && !CH.files.length) { CH.error = "先写一句要做什么。"; host.render(); return; }
    CH.sending = true; CH.error = ""; CH.note = "";
    host.render();
    const body = { key: (crypto.randomUUID ? crypto.randomUUID() : String(Date.now()) + Math.random()).slice(0, 64), text, files: CH.files };
    if (CH.open.kind === "task") body.task_id = CH.open.id;
    else if (CH.open.kind === "ide") body.session = CH.open.id;
    else body.workspace_id = Number((document.getElementById("c-ws") || {}).value || CH.ws || 0);
    let ok = false;
    try {
      const r = await fetch(API, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": host.csrf() }, body: JSON.stringify(body) });
      if (r.status === 401) return host.expired();
      const v = await r.json().catch(() => ({}));
      if (!r.ok) CH.error = v.error || "没有发出去，再试一次。";
      else {
        ok = true;
        CH.files = [];
        if (v.refused && v.refused.length) CH.note = "这几个文件没收下：" + v.refused.join("、");
        const t = document.getElementById("c-text");
        if (t) t.value = "";
        CH.open = { kind: "task", id: v.task_id }; CH.stick = true;
      }
    } catch (e) { CH.error = "连不上 AgentRelay 后台，确认它在运行后再发。"; }
    CH.sending = false;
    if (ok) { await load(); const t = document.getElementById("c-text"); if (t) { t.value = ""; t.focus(); } }
    else { host.render(); }
  }

  // ---- events (the console's click handler passes ours here)
  function click(k, val) {
    switch (k) {
      case "cnew": CH.files = []; open({ kind: "new" }); return true;
      case "ctask": open({ kind: "task", id: Number(val) }); return true;
      case "cide": open({ kind: "ide", id: val }); return true;
      case "cflt": CH.filter = val; host.render(); return true;
      case "cmore": CH.more[val] = true; host.render(); return true;
      case "cev": CH.ev[val] = !CH.ev[val]; CH.stick = false; host.render(); return true;
      case "cfile": { const f = document.getElementById("c-file"); if (f) f.click(); return true; }
      case "cunfile": CH.files.splice(Number(val), 1); host.render(); return true;
      case "csend": send(); return true;
    }
    return false;
  }
  document.addEventListener("input", (e) => {
    if (e.target.id === "c-q") { CH.q = e.target.value; const l = document.getElementById("c-list"); if (l) { const tmp = document.createElement("div"); tmp.innerHTML = list(); l.innerHTML = tmp.querySelector("#c-list").innerHTML; } }
    if (e.target.id === "c-text") size();
  });
  document.addEventListener("change", (e) => {
    if (e.target.id === "c-file") { addFiles([...e.target.files]); e.target.value = ""; }
    if (e.target.id === "c-ws") CH.ws = Number(e.target.value);
  });
  document.addEventListener("keydown", (e) => {
    if (e.target.id === "c-text" && e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); send(); }
  });
  document.addEventListener("paste", (e) => {
    if (e.target.id !== "c-text" || !e.clipboardData) return;
    const imgs = [...e.clipboardData.files].filter((f) => /^image\//.test(f.type));
    if (imgs.length) { e.preventDefault(); addFiles(imgs.map((f, i) => new File([f], f.name && f.name !== "image.png" ? f.name : `截图-${new Date().toTimeString().slice(0, 8).replace(/:/g, "")}${i ? "-" + i : ""}.png`, { type: f.type }))); }
  });
  document.addEventListener("scroll", (e) => {
    if (e.target.id !== "c-thread") return;
    const t = e.target;
    CH.stick = t.scrollHeight - t.scrollTop - t.clientHeight < 40;
  }, true);

  window.ARChat = { init: (h) => { host = h; }, page, patch, click, after, load, open: (o) => { open(o); }, state: CH };
})();
