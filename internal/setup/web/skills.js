"use strict";
// 技能 (the first tab of 技能与记忆): every skill on this Mac with a switch
// per AI helper, for AgentRelay's own conversations and teams. mem.js draws
// the tabs and hands over what is below them. Clicks are data-a="ks…".
(function () {
  const { esc } = window.ARW, plugins = window.ARPlugins;
  const api = "/api/console/skills";
  const GROUP = 4; // this many skills with one prefix are folded into a row
  let io, D = null, loading = false, error = "", note = "", busy = "";
  let q = "", scope = "all", only = false, folds = {}, open = "", file = null, text = "";
  // acts: what the switches drawn last do, by number (data-a="kssw:<n>").
  let acts = [];
  async function load() {
    if (loading) return;
    loading = true;
    try { D = await io.request(null, api); error = ""; } catch (e) { error = e.message; }
    loading = false;
    io.render();
  }
  async function change(key, payload, done) {
    if (busy) return;
    busy = key; error = note = ""; io.render();
    try { D = await io.request(payload, api); note = done; if (payload.action === "save") file = null; }
    catch (e) { error = e.message; }
    finally { busy = ""; io.render(); }
  }
  // propose writes a project's file back the way 配置 does; its progress and
  // the approval are on that tab.
  async function propose() {
    if (busy) return;
    const body = { action: "propose", id: file.id, text: (document.getElementById("ks-text") || {}).value ?? text, hash: file.hash, request: file.request };
    busy = "kspropose"; error = note = ""; io.render();
    try { const r = await io.request(body, "/api/console/config"); note = (r.note || "") + "进度在「配置」标签里看。"; file = null; }
    catch (e) { error = e.message; }
    finally { busy = ""; io.render(); }
  }
  async function openFile(id, root) {
    if (busy) return;
    busy = "ksfile"; error = note = ""; io.render();
    try { file = await io.request(null, `${api}?id=${encodeURIComponent(id)}&root=${encodeURIComponent(root)}`); file.of = id; file.root = root; file.request = "s" + Date.now().toString(36) + Math.random().toString(36).slice(2, 10); text = file.text; }
    catch (e) { error = e.message; }
    finally { busy = ""; io.render(); setTimeout(() => document.getElementById("ks-text")?.focus(), 0); }
  }
  const dis = () => busy ? "disabled" : "";
  const byId = (id) => D.skills.find((s) => s.id === id);
  // sw is the switch of a tool for one skill or a group: on when any is.
  function sw(list, t, label, key) {
    const free = list.filter((s) => !(s.fixed || {})[t.id]);
    const n = list.filter((s) => s.on[t.id]).length, part = n > 0 && n < list.length;
    if (!free.length) return `<div class="sk-c"><span class="ar-note" title="Kiro 自己会读项目里的 .kiro/skills，这里关不掉">总是开</span></div>`;
    const on = !free.every((s) => s.on[t.id]);
    acts.push({ key: key + t.id, tool: t, list: free, on, label });
    const waiting = busy === key + t.id;
    return `<div class="sk-c">${waiting ? `<span class="spin sk-n"></span>` : part ? `<span class="ar-note sk-n">${n}/${list.length}</span>` : ""}<button type="button" class="tm-sw ${n ? "on" : ""} ${part ? "part" : ""}" role="switch" aria-checked="${part ? "mixed" : n > 0}" aria-label="${esc(`${label} 给 ${t.name} 用`)}" data-a="kssw:${acts.length - 1}" ${dis()}><i></i></button></div>`;
  }
  const cols = (list, label, key) => D.tools.map((t) => sw(list, t, label, key)).join("");
  function detail(s) {
    if (file && file.of === s.id) {
      const mine = file.edit && !file.global; // written back into the project
      const why = file.big ? "文件太大，这里只显示前 256 KB，不能改。" : mine ? `改的是 ${file.main || "main"} 上的这份${file.exists === false ? "（main 上还没有，写进去就是新文件）" : ""}。不直接写你的工作区：AgentRelay 在本机把它提交到新分支，再按团队的「合进 main 前问我」开 PR、合进 ${file.main || "main"}。` : file.edit ? "保存后直接写回这个文件，终端和 IDE 里用的也会变；改之前的内容会在 AgentRelay 的数据目录 config-backup 里留一份。" : "项目里的 skill 在这里只能看，要改请到项目里改。";
      return `<div class="sk-d"><div class="ar-note">${esc(file.path)}　${esc(why)}</div><textarea id="ks-text" class="ar-ctext" rows="18" spellcheck="false" aria-label="SKILL.md 的内容" ${file.edit ? "" : "readonly"}>${esc(text)}</textarea>
        <div class="tm-row ar-left ar-gap6">${file.edit ? `<button type="button" class="b sm pri" data-a="${mine ? "kspropose" : "kssave"}" ${dis()}>${busy === "kssave" || busy === "kspropose" ? "保存中…" : mine ? "写进项目" : "保存"}</button>` : ""}<button type="button" class="b link" data-a="ksclose" ${dis()}>${file.edit ? "取消" : "关上"}</button></div></div>`;
    }
    const fixed = (s.fixed || {}).kiro;
    const pick = s.differ ? `<div class="tm-tip warn">这几个文件夹里都有这个 skill，但内容不一样。选一份给 AI 用，文件都不会改。${fixed ? "Kiro 总是用 .kiro/skills 里的那份。" : ""}
      <div class="sk-pick">${s.copies.map((c) => `<button type="button" class="b sm ${s.pick === c.root ? "pri" : ""}" data-a="kspick:${esc(c.root)}" aria-pressed="${s.pick === c.root}" ${dis()}>${busy === "kspick:" + c.root ? "处理中…" : (s.pick === c.root ? "正在用 " : "用 ") + esc(c.path)}</button>`).join("")}</div></div>` : "";
    return `<div class="sk-d"><p>${esc(s.note || "这个 skill 没有写说明。")}</p>${pick}<div class="sk-pick">${s.copies.map((c) => `<button type="button" class="ar-cpath" data-a="ksfile:${esc(c.root)}" title="打开 ${esc(c.path)}/SKILL.md" ${dis()}>${esc(c.path)}</button>`).join("")}<span class="ar-note">${s.scope ? "点开看内容" : "点开看内容、修改"}</span></div></div>`;
  }
  function row(s, sub) {
    const on = open === s.id;
    return `<div class="sk-r ${sub ? "sub" : ""}"><button type="button" class="sk-t" data-a="ksopen:${esc(s.id)}" aria-expanded="${on}"><b>${esc(s.name)}</b>${s.manual ? `<span class="ar-cftag g" title="作者写明只能由人点名：在消息里写 /${esc(s.name)}，或者直接说用它">点名才用</span>` : ""}${s.differ && !s.pick ? `<span class="pill warn">内容不同 · 去选</span>` : ""}<span class="ar-note">${esc(s.note)}</span></button>${cols([s], s.name, s.id + "|")}</div>${on ? detail(s) : ""}`;
  }
  function group(title, list, key) {
    if (!list.length) return "";
    const pre = (s) => s.name.split("-")[0], by = {};
    list.forEach((s) => (by[pre(s)] = by[pre(s)] || []).push(s));
    let h = "";
    const done = {};
    for (const s of list) {
      const p = pre(s), g = by[p], k = key + "|" + p;
      if (g.length < GROUP || q) { h += row(s); continue; }
      if (done[p]) continue;
      done[p] = true;
      h += `<div class="sk-r"><button type="button" class="sk-t" data-a="ksfold:${esc(k)}" aria-expanded="${!!folds[k]}"><b>${esc(p)}-*</b><span class="ar-cftag g">${g.length} 个</span><span class="ar-note">${esc(g.slice(0, 5).map((x) => x.name.slice(p.length + 1) || x.name).join("、"))} 等，点开${folds[k] ? "收起" : "逐个选"}</span></button>${cols(g, p + " 开头的 " + g.length + " 个", k + "|*")}</div>${folds[k] ? g.map((x) => row(x, true)).join("") : ""}`;
    }
    return `<div class="card ar-box"><div class="sk-r sk-h"><div class="sk-t"><h2>${esc(title)}</h2><span class="ar-note">${list.length} 个</span></div>${D.tools.map((t) => `<div class="sk-c sk-hc">${esc(t.name)}</div>`).join("")}</div>${h}</div>`;
  }
  function summary(t) {
    const who = !t.connected ? `还没连接，选好先存着 · <button type="button" class="b link" data-a="ktab:conn">去连接</button>` : t.members ? `${t.members} 位团队成员和对话在用` : "对话在用";
    return `<div class="card ar-box"><b>${esc(t.name)}</b><div class="sk-big">${D.skills.filter((s) => s.on[t.id]).length}<span> 个开着${plugins.on(t.id) ? `、${plugins.on(t.id)} 个插件` : ""}</span></div><div class="ar-note">${who}</div></div>`;
  }
  // rows is what the search and the filters leave, below the bar.
  function rows() {
    acts = [];
    const need = q.trim().toLowerCase();
    const list = D.skills.filter((s) => (scope === "all" || s.scope === (scope === "global" ? "" : scope)) && (!only || D.tools.some((t) => s.on[t.id])) && (!need || (s.name + " " + s.note).toLowerCase().includes(need)));
    const groups = (scope === "all" || scope === "plugin" ? plugins.card(D.tools, need, only) : "") + (scope === "plugin" ? "" : D.projects.map((p) => group(p.name + " 项目", list.filter((s) => s.scope === p.dir), p.dir)).join("") + group("全局", list.filter((s) => !s.scope), ""));
    return groups || `<div class="card ar-box ar-note">${scope === "plugin" ? "还没有插件。点「添加」，从 GitHub 或者你已有的市场里加。" : D.skills.length ? "没有符合条件的 skill。" : "这台 Mac 上还没有 skill。点「添加」，或者放进 ~/.claude/skills、~/.kiro/skills、~/.agents/skills，或者项目里的同名文件夹，就会列在这里。"}</div>`;
  }
  function page() {
    if (!D) { if (!loading && !error) setTimeout(() => { load(); plugins.load(); }, 0); return error ? `<div class="tm-tip warn" role="alert">${esc(error)} <button type="button" class="b link" data-a="ksload">再试一次</button></div>` : `<div class="ar-sub">正在读取…</div>`; }
    const opts = [["all", "全部"], ...D.projects.map((p) => [p.dir, p.name + " 项目"]), ["global", "全局"], ["plugin", "插件"]];
    return `<div class="sk-sum">${D.tools.map(summary).join("")}</div>
      <div class="ar-cwb"><div>开关只管 AgentRelay 里的对话和团队，从下一次任务开始生效。打开就是允许 AI 用它、按它派子任务，不会再问一遍。你在终端和 IDE 里用的 skill 不受影响。</div></div>
      <div class="sk-bar"><input id="ks-q" type="search" placeholder="搜 skill" value="${esc(q)}" aria-label="搜 skill"><select data-sk="scope" aria-label="看哪个范围">${opts.map(([v, t]) => `<option value="${esc(v)}" ${v === scope ? "selected" : ""}>${esc(t)}</option>`).join("")}</select><label><input type="checkbox" data-sk="only" ${only ? "checked" : ""}> 只看开着的</label>${error ? `<span class="sk-err" role="alert">${esc(error)}</span>` : note ? `<span class="sk-ok" role="status">${esc(note)}</span>` : ""}<span class="pl-end">${plugins.button()}</span></div>
      ${plugins.panel()}
      <div id="ks-list">${rows()}</div>`;
  }
  function click(k, val) {
    if (plugins.click(k, val)) return true;
    if (!k.startsWith("ks")) return false;
    note = error = "";
    switch (k) {
      case "ksload": load(); break;
      case "kssw": {
        const a = acts[Number(val)];
        if (a) change(a.key, { action: "set", tool: a.tool.id, on: a.on, ids: a.list.map((s) => s.id) }, `${a.on ? "已开给" : "已关掉"} ${a.tool.name}：${a.list.length > 1 ? a.list.length + " 个" : a.list[0].name}`);
        break;
      }
      case "ksopen": open = open === val ? "" : val; file = null; io.render(); break;
      case "ksfold": folds[val] = !folds[val]; io.render(); break;
      case "kspick": change(k + ":" + val, { action: "pick", ids: [open], root: val }, "选好了，下一次任务起用这份。"); break;
      case "ksfile": openFile(open, val); break;
      case "kspropose": propose(); break;
      case "ksclose": file = null; io.render(); break;
      case "kssave": change(k, { action: "save", ids: [file.of], root: file.root, text: (document.getElementById("ks-text") || {}).value ?? text, hash: file.hash }, "写回了 " + file.path + "。"); break;
    }
    return true;
  }
  document.addEventListener("change", (e) => {
    const f = e.target.dataset && e.target.dataset.sk;
    if (f === "scope") scope = e.target.value; else if (f === "only") only = e.target.checked; else return;
    io.render();
  });
  // Not while an input method is composing: drawing again would cut it off.
  // Only the rows are drawn again: a new search box loses fast typing.
  const search = (el) => { q = el.value; const l = document.getElementById("ks-list"); if (l && D) l.innerHTML = rows(); };
  const typed = (e) => { if (e.target.id === "ks-q" && !e.isComposing) search(e.target); else if (e.target.id === "ks-text") text = e.target.value; };
  document.addEventListener("input", typed);
  document.addEventListener("compositionend", (e) => { if (e.target.id === "ks-q") search(e.target); });
  window.ARSkills = { init: (x) => { io = x; plugins.init(x); }, page, click, load: () => { D = null; file = null; error = note = ""; load(); plugins.load(); } };
})();
