"use strict";
// 命令框 (⌘K, 借鉴 Kiro Crew, 13k-palette): one box that finds the
// conversations, the AI teams' needs, the settings and the pages, and
// can send what was typed as a new conversation. It searches what the
// console has already read, on this Mac; no AI is called. It is its own
// layer over the page (the page redraws often; the box keeps its focus).
// Its rows carry data-a, so a pick goes through the console's clicks.
(function () {
  const { esc } = window.ARW;
  const ic = (n) => `<svg class="i s" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  let root = null, q = "", sel = 0, rows = [], host = null;
  const SETTINGS = [["general", "设置 · 通用", "这台 Mac、外观、接活"], ["perm", "设置 · 权限", ""], ["conn", "设置 · 连接", "手机、AI 助手、登录"], ["notify", "设置 · 通知", ""], ["help", "设置 · 帮助", ""]];
  const PAGES = [["home", "总览", "home"], ["chat", "对话", "msg"], ["inbox", "等你拍板", "hand"], ["mem", "技能与记忆", "book"], ["evo", "进化", "spark"], ["wt", "工作站点", "link"], ["log", "记录", "doc"]];
  const norm = (s) => String(s || "").toLowerCase();
  // hit: every word of the query is in text.
  const hit = (text, words) => words.every((w) => norm(text).includes(w));
  const mark = (text, words) => {
    let h = esc(text);
    for (const w of words) if (w) h = h.replace(new RegExp(w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "gi"), (m) => `<mark>${m}</mark>`);
    return h;
  };
  function build() {
    const words = norm(q).split(/\s+/).filter(Boolean);
    const out = [];
    const add = (group, a, icon, title, note) => out.push({ group, a, icon, title, note });
    const L = window.ARChat.state.list;
    const chats = (L && L.chats) || [];
    for (const c of chats) if (!words.length ? out.length < 6 : hit(c.title + " " + c.workspace, words)) add("对话", "kconv:" + c.task_id, "msg", c.title || "（没有标题）", c.workspace + (c.wait ? " · 等你 · " + c.wait : ""));
    const K = window.ARK.K;
    if (words.length) {
      for (const t of K.teams || []) for (const w of t.works || []) {
        const code = "T-" + w.id;
        if (hit(code + " " + w.title + " " + t.name, words)) add("团队和需求", `kwork:${t.id}:${w.id}`, "users", code + " " + w.title, t.name);
      }
      for (const [k, t, n] of SETTINGS) if (hit(t + " " + n, words)) add("设置和页面", "ktab:" + k, "set", t, n);
      for (const [k, t, i] of PAGES) if (hit(t, words)) add("设置和页面", "ktab:" + k, i, t, "");
      const place = window.ARChat.place();
      add("直接做", "kpalnew", "send", "新对话：「" + q.trim() + "」", place ? "在「" + place + "」里，回车发出" : "回车发出");
    } else {
      for (const [k, t, i] of PAGES) add("页面", "ktab:" + k, i, t, "");
    }
    return out.slice(0, 40).map((r) => Object.assign(r, { html: mark(r.title, words) }));
  }
  function draw() {
    if (!root) return;
    rows = build();
    if (sel >= rows.length) sel = Math.max(0, rows.length - 1);
    let g = "", h = "";
    rows.forEach((r, i) => {
      if (r.group !== g) { g = r.group; h += `<div class="ar-pg">${esc(g)}</div>`; }
      h += `<button type="button" class="ar-pkr ${i === sel ? "on" : ""}" data-a="${esc(r.a)}" data-i="${i}">${ic(r.icon)}<span>${r.html}</span>${r.note ? `<span class="ar-note">${esc(r.note)}</span>` : ""}</button>`;
    });
    root.querySelector(".ar-pres").innerHTML = h || `<div class="ar-note ar-pad">没有找到。</div>`;
    const on = root.querySelector(".ar-pkr.on");
    if (on) on.scrollIntoView({ block: "nearest" });
  }
  function open() {
    if (root) return;
    if (!window.ARChat.state.list) window.ARChat.load();
    q = ""; sel = 0;
    root = document.createElement("div");
    root.innerHTML = `<div class="ar-palbg" data-pal="close"></div><div class="ar-pal" role="dialog" aria-label="命令框">
      <div class="ar-pin">${ic("eye")}<input id="ar-palq" placeholder="搜对话、团队、设置，或者直接说一句…" autocomplete="off" aria-label="搜索"><kbd>esc</kbd></div>
      <div class="ar-pres" id="ar-pres"></div>
      <div class="ar-pfoot"><span>↑↓ 选</span><span>回车 打开</span><span>⌘K 随时打开</span><span>只在本机搜，不调用 AI</span></div></div>`;
    document.body.appendChild(root);
    draw();
    const inp = root.querySelector("#ar-palq");
    inp.focus();
    inp.addEventListener("input", () => { q = inp.value; sel = 0; draw(); });
  }
  function close() {
    if (root) root.remove();
    root = null;
  }
  // pick runs row i: the console's click, after the box is gone.
  function pick(i) {
    const r = rows[i];
    if (!r) return;
    const text = q.trim();
    close();
    if (r.a === "kpalnew") { window.ARChat.startNew(text); return; }
    const [k, ...rest] = r.a.split(":");
    window.ARK.click(k, rest.join(":"), host.act, host.render);
  }
  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "k") {
      if (!host || !host.ready()) return;
      e.preventDefault();
      if (root) close(); else open();
      return;
    }
    if (!root) return;
    if (e.key === "Escape") { e.preventDefault(); close(); }
    else if (e.key === "ArrowDown") { e.preventDefault(); sel = Math.min(rows.length - 1, sel + 1); draw(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); sel = Math.max(0, sel - 1); draw(); }
    else if (e.key === "Enter" && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); pick(sel); }
  }, true);
  // A click inside the box: a row, or the backdrop (closes). Before the
  // page's own click handler sees it.
  document.addEventListener("click", (e) => {
    if (!root || !root.contains(e.target)) return;
    e.preventDefault(); e.stopPropagation();
    if (e.target.closest("[data-pal=close]")) { close(); return; }
    const b = e.target.closest(".ar-pkr");
    if (b) pick(Number(b.dataset.i));
  }, true);
  window.ARPal = { init: (h) => { host = h; }, open, close };
})();
