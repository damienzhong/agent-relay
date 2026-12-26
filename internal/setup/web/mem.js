"use strict";
// 技能与记忆 (v7 第 8 步, 12-memory): what the teams remember, global or a
// team's own — rules, preferences, pitfalls, project facts — to see, edit
// and forget; the proposals waiting for the owner. Clicks are data-a="km…".
(function () {
  const { esc } = window.ARW;
  const api = "/api/console/memory";
  const KINDS = [["rule", "规矩"], ["pref", "你的偏好"], ["pit", "踩过的坑"], ["fact", "项目知识"]];
  const ORIGIN = { owner: "你定的", confirmed: "你确认过的", inferred: "AI 提议" };
  let host, M = null, error = "", note = "", busy = "", scope = "all", edit = 0, text = "", adding = null;
  // 配置 (13-config): tab, the list, the file open, and which cards show all.
  let tab = "skills", C = null, cerr = "", open = null, otext = "", more = {}, shown = {};
  const ic = (n) => `<svg class="i s" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  const day = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1} 月 ${d.getDate()} 日`; };
  async function request(payload, url = api) {
    const opts = payload ? { method: "POST", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": host.csrf() }, body: JSON.stringify(payload) } : {};
    let r;
    try { r = await fetch(url, opts); } catch (e) { throw new Error("连不上 AgentRelay 后台，请确认它在运行后重试。"); }
    if (r.status === 401) { host.expired(); throw new Error("页面已过期，请重新打开控制台。"); }
    const out = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(out.error || "出错了，请重试。");
    return out;
  }
  let loading = false;
  async function load() {
    if (loading) return;
    loading = true;
    try { M = await request(); error = ""; } catch (e) { error = e.message; }
    loading = false;
    host.render();
  }
  async function change(key, payload, done) {
    if (busy) return;
    busy = key; error = note = ""; host.render();
    try { M = await request(payload); note = done; edit = 0; adding = null; }
    catch (e) { error = e.message; }
    finally { busy = ""; host.render(); }
  }
  const teamName = (id) => id === 0 ? "全局" : (M.teams.find((t) => t.id === id) || {}).name || "已删除的团队";
  const btn = (a, label, cls = "") => `<button type="button" class="b sm ${cls}" data-a="${esc(a)}" ${busy ? "disabled" : ""}>${esc(busy === a ? "处理中…" : label)}</button>`;
  const link = (a, label) => `<button type="button" class="b link" data-a="${esc(a)}" ${busy ? "disabled" : ""}>${esc(label)}</button>`;
  function row(m) {
    const meta = [m.team ? teamName(m.team) : "", ORIGIN[m.origin], m.source, day(m.at), m.uses ? `带上过 ${m.uses} 次` : "还没带上过"].filter(Boolean).join(" · ");
    if (edit === m.id) {
      return `<div class="ar-mr on"><div class="ar-mrt"><textarea id="km-text" rows="2" maxlength="300" aria-label="改这一条">${esc(text)}</textarea>
        <div class="tm-row ar-left ar-gap6">${btn("kmsave:" + m.id, "保存", "pri")}${link("kmcancel", "取消")}</div></div></div>`;
    }
    return `<div class="ar-mr"><div class="ar-mrt"><div>${esc(m.text)}</div><div class="ar-note">${esc(meta)}</div>${m.quote && m.quote !== m.text ? `<div class="ar-note">原话：「${esc(m.quote)}」</div>` : ""}</div>
      <div class="ar-mra">${link("kmedit:" + m.id, "改")}${link("kmforget:" + m.id, "删")}</div></div>`;
  }
  function card(kind, label, list, sub) {
    const add = adding === kind ? `<div class="ar-mr on"><div class="ar-mrt"><textarea id="km-text" rows="2" maxlength="300" placeholder="${esc(placeholder(kind))}" aria-label="新的一条">${esc(text)}</textarea>
      <div class="tm-row ar-left ar-gap6">${btn("kmadd:" + kind, "记下", "pri")}${link("kmcancel", "取消")}</div></div></div>` : "";
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh"><h2>${esc(label)}</h2><span class="ar-note">${list.length} 条${sub ? " · " + esc(sub) : ""}</span><span class="ar-push">${adding === kind ? "" : link("kmnew:" + kind, "＋ 加一条")}</span></div>
      ${add}${list.length ? list.map(row).join("") : adding === kind ? "" : `<div class="ar-note ar-gap8">${esc(empty(kind))}</div>`}</div>`;
  }
  // 从对话里自动记: what earlier conversations left behind, by project
  // folder; nobody confirmed these, so they stay out of the cards below.
  const TOOL = { kiro: "Kiro", codex: "Codex", claude: "Claude Code" };
  const inFolder = (folder, project) => folder === project || folder.startsWith(project + "/");
  function autoCard() {
    const a = M.auto;
    if (!a || scope === "global") return "";
    const project = scope === "all" ? "" : (M.teams.find((t) => t.id === Number(scope)) || {}).project;
    const by = new Map();
    a.items.filter((m) => scope === "all" || (project && inFolder(m.folder, project))).forEach((m) => by.set(m.folder, [...(by.get(m.folder) || []), m]));
    const wait = a.on && a.paused.length ? `<div class="tm-tip warn ar-gap8" role="alert">${esc(a.paused.map((t) => TOOL[t] || t).join("、"))} 刚才没有回应，它的对话先不记，过一会儿自动再试。 ${btn("ktab:conn", "看看连接")}</div>` : "";
    const groups = [...by].map(([folder, list]) => `<div class="ar-mauto"><div class="ar-row"><b>${esc(folder.split("/").pop())}</b><span class="ar-note">${esc(folder)} · ${list.length} 条</span><span class="ar-push">${busy === "kmaclear:" + folder ? "处理中…" : link("kmaclear:" + folder, "清空")}</span></div>
      ${list.map((m) => `<div class="ar-mr"><div class="ar-mrt"><div>${esc(m.text)}</div><div class="ar-note">${esc(`对话 #${m.number} · ${day(m.at)}`)}</div>${m.quote && m.quote !== m.text ? `<div class="ar-note">原话：「${esc(m.quote)}」</div>` : ""}</div>
        <div class="ar-mra">${busy === "kmaforget:" + m.id ? "处理中…" : link("kmaforget:" + m.id, "删")}</div></div>`).join("")}</div>`).join("");
    const none = a.on ? "还没有。在对话里说过的长期要求，对话停下约 10 分钟后会记到这里。" : "没有记下的内容。";
    return `<div class="card ar-box ar-cview"><div class="ar-boxh"><h2>从对话里自动记</h2><span class="ar-push">${busy === "kmauto" ? "处理中…" : ""}<button type="button" class="tm-sw ${a.on ? "on" : ""}" role="switch" aria-checked="${a.on}" aria-label="从对话里自动记" data-a="kmauto" ${busy ? "disabled" : ""}><i></i></button></span></div>
      <div class="ar-note">你在对话里说过的长期要求，由这个对话用的 AI 助手自己提取，记到所在的项目；这个项目的新对话会带上，用哪个助手都一样。会用一点额度。没经过你确认，所以只给对话用，不给团队，也不写进文件；该问你的操作照样会问。${a.on ? "" : "<b>现在关着：不记新的，下面的也不带。</b>"}</div>
      ${wait}${groups || `<div class="ar-note ar-gap8">${none}</div>`}</div>`;
  }
  const placeholder = (k) => ({ rule: "比如：不在生产上建账号、写数据；查生产只读", pref: "比如：汇报只写四件事，先写结论", pit: "比如：新 worktree 打鸿蒙包报「请配置签名」→ 先拷 .sign 配置", fact: "比如：服务端 user 8091、asset 8092" })[k];
  const empty = (k) => ({ rule: "还没有规矩。在对话里说「记住：……」，或者在这里加。", pref: "还没有记下你的偏好。", pit: "还没有踩过的坑。", fact: "还没有项目知识。建团队时读项目勾选的会出现在这里。" })[k];

  // ---- 配置 · steering / hooks / MCP (需求 78、84, 13-config) ----
  const capi = "/api/console/config";
  const CK = [["steering", "steering · 规矩", "book", "个文件"], ["hooks", "hooks · 自动触发", "bolt", "个"], ["mcp", "MCP · 外接工具", "plug", "个"]];
  const SHOW = 5;
  let cloading = false;
  async function cload() {
    if (cloading) return;
    cloading = true;
    try { C = await request(null, capi); cerr = ""; } catch (e) { cerr = e.message; }
    cloading = false;
    host.render();
  }
  async function cchange(key, payload, done) {
    if (busy) return;
    busy = key; cerr = note = ""; host.render();
    try { C = await request(payload, capi); note = C.note || done; open = null; }
    catch (e) { cerr = e.message; }
    finally { busy = ""; host.render(); }
  }
  async function copen(id) {
    if (busy) return;
    busy = "kcopen:" + id; cerr = note = ""; host.render();
    try { open = await request(null, capi + "?id=" + encodeURIComponent(id)); otext = open.text; }
    catch (e) { cerr = e.message; }
    finally { busy = ""; host.render(); setTimeout(() => document.getElementById("kc-text")?.focus(), 0); }
  }
  const tagOf = (it) => `<span class="ar-cftag ${it.global ? "g" : "p"}">${esc(it.tag || "项目")}</span>`;
  function crow(it) {
    const sw = it.on === undefined ? "" : it.edit
      ? `<button type="button" class="tm-sw ${it.on ? "on" : ""}" role="switch" aria-checked="${it.on}" aria-label="${esc((it.on ? "停用 " : "启用 ") + it.name)}" data-a="kctog:${esc(it.id)}" ${busy ? "disabled" : ""}><i></i></button>`
      : `<span class="pill ${it.on ? "ok" : ""}">${it.on ? "启用中" : "已停用"}</span>`;
    const off = it.on === false && it.edit ? `<span class="pill">已停用</span>` : "";
    const ch = !it.global && (C.changes || []).find((c) => c.shown === it.path && c.state !== "rejected");
    const st = ch ? `<span class="pill ${(ST[ch.state] || [])[1] || ""}" title="${esc(ch.code)}">${esc((ST[ch.state] || [ch.state])[0])}</span>` : "";
    return `<div class="ar-cfr"><span class="ar-cic">${ic(CK.find((k) => k[0] === it.kind)[2])}</span>
      <div class="ar-cfrt"><div class="ar-row"><b>${esc(it.name)}</b>${tagOf(it)}${off}</div><div class="ar-note">${esc(it.note || "")}</div></div>
      <button type="button" class="ar-cpath" data-a="kcopen:${esc(it.id)}" title="${esc(it.path)}" ${busy ? "disabled" : ""}>${esc(busy === "kcopen:" + it.id ? "打开中…" : it.path)}</button>${st}${sw}</div>`;
  }
  function ccard([kind, label, icon, unit], items) {
    const all = more[kind] ? items : items.slice(0, SHOW);
    const rest = items.length - all.length;
    const add = kind === "steering" ? link("kcaddrule", "＋ 加一条全局规矩") : "";
    const foot = add || rest > 0 || (more[kind] && items.length > SHOW) ? `<div class="ar-row ar-cfoot">${add}${rest > 0 ? link("kcmore:" + kind, `还有 ${rest} 个 ›`) : more[kind] && items.length > SHOW ? link("kcless:" + kind, "收起") : ""}</div>` : "";
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic(icon)}<h2>${esc(label)}</h2><span class="ar-note ar-push">${items.length} ${unit}</span></div>
      ${items.length ? all.map(crow).join("") : `<div class="ar-note ar-gap8">没有找到。</div>`}${foot}</div>`;
  }
  const reqId = () => "c" + Date.now().toString(36) + Math.random().toString(36).slice(2, 10);
  const proj = (o) => !o.global && o.rel;
  function cviewer() {
    const o = open;
    const why = o.edit ? "" : o.ours ? "这份是 AgentRelay 按记忆页里的全局规矩写的，到「规矩与记忆」里改。" : o.big ? "文件太大，这里只显示前 256 KB，不能改。" : o.global ? "这个文件在这里只能看。" : C.write ? "这个文件在这里只能看（项目不是 git 仓库，或者这类文件不能写回）。" : "项目里的文件现在只能看。";
    const how = proj(o) && o.edit ? `<div class="ar-note ar-gap8">改的是 ${esc(o.main || "main")} 上的这份${o.exists === false ? "（main 上还没有，写进去就是新文件）" : ""}。不直接写你的工作区：AgentRelay 在本机把它提交到新分支，再按团队的「合进 main 前问我」开 PR、合进 ${esc(o.main || "main")}。你正在用的工作区、暂存区和当前分支都不动。</div>`
      : why ? `<div class="ar-note ar-gap8">${esc(why)}</div>` : `<div class="ar-note ar-gap8">保存后直接写回这个文件，Kiro、Codex 下次读到的就是新的；改之前的内容会在 AgentRelay 的数据目录 config-backup 里留一份。</div>`;
    const steps = proj(o) && o.edit ? `<div class="ar-chow"><b>接下来会怎样</b><ol><li>AgentRelay 在本机把这个文件提交到新分支 <span class="ar-cfmono">agentrelay/config-…</span>。不调用 AI，不花额度，不动你的工作区。</li><li>本机核对：提交只动了这个文件，内容和你写的一字不差。对不上就停下告诉你。</li><li>团队的「合进 main 前问我」开着：手机和这里各来一张卡片，你批了才推分支、开 PR、合进 main。关着就自动做完，再通知你。</li></ol></div>` : "";
    const save = !o.edit ? "" : proj(o) ? btn("kcpropose", "写进项目", "pri") : btn("kcsave", "保存", "pri");
    return `<div class="card ar-box ar-cview"><div class="ar-boxh">${ic(CK.find((k) => k[0] === o.kind)[2])}<h2>${esc(o.name)}</h2>${tagOf(o)}<span class="ar-push ar-note ar-cfmono">${esc(o.path)}</span></div>
      ${how}
      <textarea id="kc-text" class="ar-ctext" rows="18" spellcheck="false" aria-label="文件内容" ${o.edit ? "" : "readonly"}>${esc(otext)}</textarea>
      <div class="tm-row ar-left ar-gap6">${save}${link("kcclose", o.edit ? "取消" : "关上")}${proj(o) && o.edit ? `<span class="ar-note ar-push">提交只动这个文件</span>` : ""}</div>${steps}</div>`;
  }
  const ST = { preparing: ["提交中", "blue"], waiting: ["等你批", "wa"], merging: ["合并中", "blue"], merged: ["已合进", "ok"], failed: ["没合进", "bad"], rejected: ["不要了", ""] };
  const diffBox = (lines) => `<div class="ar-cdiff">${lines.map((l) => l.op === "…" ? `<div class="ar-cdk">…</div>` : `<div class="${l.op === "+" ? "ar-cda" : l.op === "-" ? "ar-cdd" : ""}">${esc(l.op === " " ? "  " : l.op + " ")}${esc(l.text)}</div>`).join("")}</div>`;
  function changeRow(c) {
    const [label, cls] = ST[c.state] || [c.state, ""];
    const what = c.remove ? "删掉这个文件" : `加了 ${c.added} 行、删了 ${c.removed} 行`;
    const meta = [c.team_name, c.code, what, c.pr ? "PR #" + c.pr_number : "", c.auto ? "自动合并" : "", day(c.updated)].filter(Boolean).join(" · ");
    const acts = c.state === "waiting" ? btn("kcappr:" + c.id, "批准合进 main", "pri") + btn("kcrej:" + c.id, "不要")
      : c.state === "failed" ? btn("kcredo:" + c.id, "按最新 main 重做", "pri")
      : c.state === "merged" ? link("kcundo:" + c.id, "撤回") : "";
    return `<div class="ar-mr"><div class="ar-mrt"><div class="ar-row"><b class="ar-cfmono">${esc(c.shown)}</b><span class="pill ${cls}">${esc(label)}</span></div>
      <div class="ar-note">${esc(meta)}</div>${c.problem && c.state === "failed" ? `<div class="ar-note ar-cbad">卡在：${esc(c.problem)}</div>` : ""}
      ${shown["c" + c.id] ? diffBox(c.diff || []) : ""}<div class="tm-row ar-left ar-gap6">${acts}${link("kcdiff:c" + c.id, shown["c" + c.id] ? "收起改动" : "看改动")}</div></div></div>`;
  }
  function changes() {
    const rank = { waiting: 0, failed: 1, preparing: 2, merging: 2, merged: 3 };
    const cs = (C.changes || []).filter((c) => c.state !== "rejected").sort((a, b) => (rank[a.state] ?? 4) - (rank[b.state] ?? 4) || b.id - a.id);
    if (!cs.length) return "";
    const wait = cs.filter((c) => c.state === "waiting").length;
    return `<div class="card ar-box ${wait ? "ar-mprop" : ""} ar-cview"><div class="ar-boxh">${ic(wait ? "hand" : "git")}<h2>${wait ? wait + " 件配置改动等你批" : "写回项目"}</h2><span class="ar-note">只合进 main，不打包、不部署；最近一周的都在这里</span></div>${cs.map(changeRow).join("")}</div>`;
  }
  function pendingBars() {
    return (C.pending || []).map((p, i) => {
      const n = p.missing ? `${p.missing} 条团队规矩还没写进项目` : p.extra ? `项目里的团队规矩比记忆页多 ${p.extra} 条` : "团队规矩和项目里的不一样";
      return `<div class="ar-cbar">${ic("hand")}<div><b>${esc(p.teams.join("、"))}有 ${esc(n)}</b>　写进 <span class="ar-cfmono">${esc(p.path)}</span>${shown["p" + i] ? diffBox(p.diff) : ""}</div>
        <span class="ar-push tm-row ar-left ar-nowrap">${btn("kcdiff:p" + i, shown["p" + i] ? "收起" : "看改动")}${btn("kcrules:" + i, "写进项目", "pri")}</span></div>`;
    }).join("");
  }
  function cpage() {
    if (!C) { if (!busy && !cerr) cload(); return cerr ? `<div class="tm-tip warn" role="alert">${esc(cerr)}</div>` : `<div class="ar-sub">正在读取…</div>`; }
    const inScope = (it) => scope === "all" || it.global || (scope !== "global" && (it.teams || []).includes(teamName(Number(scope))));
    // A team picked: its project's files first.
    const items = C.items.filter(inScope).sort((a, b) => scope === "all" || scope === "global" ? 0 : Number(a.global) - Number(b.global));
    const banner = `<div class="ar-cwb">${ic("swap")}<div>在这里改的配置会<b>写回原来的文件</b>，Kiro、Codex 直接读到，备用的 Kiro IDE 也照样生效。记忆页里的全局规矩会写到 <span class="ar-cfmono">${esc(C.rules)}</span>。项目里的文件由 AgentRelay 提交到新分支，再按团队的「合进 main 前问我」开 PR 合并。</div><span class="ar-note">偏好、踩过的坑、项目知识只留在 AgentRelay</span></div>`;
    const taken = C.rules_taken ? `<div class="tm-tip warn" role="alert">${esc(C.rules)} 是你自己写的文件，AgentRelay 没有覆盖它，全局规矩这次没写进去。把它改个名字，AgentRelay 就会写。</div>` : "";
    return banner + taken + (cerr ? `<div class="tm-tip warn" role="alert">${esc(cerr)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") +
      (open ? cviewer() : "") + pendingBars() + changes() + `<div class="ar-mgrid">${CK.map((k) => ccard(k, items.filter((it) => it.kind === k[0]))).join("")}</div>`;
  }
  function cclick(k, val) {
    switch (k) {
      case "kcopen": copen(val); return true;
      case "kcclose": open = null; host.render(); return true;
      case "kcsave": cchange("kcsave", { action: "save", id: open.id, text: (document.getElementById("kc-text") || {}).value ?? otext, hash: open.hash }, "写回了 " + open.path + "。"); return true;
      case "kctog": { const it = C.items.find((x) => x.id === val); if (it) cchange(k + ":" + val, { action: "toggle", id: val, on: !it.on }, (it.on ? "停用了 " : "启用了 ") + it.name + "，写回了 " + it.path + "。"); return true; }
      case "kcpropose": cchange("kcpropose", { action: "propose", id: open.id, text: (document.getElementById("kc-text") || {}).value ?? otext, hash: open.hash, request: reqId() }, ""); return true;
      case "kcrules": { const p = C.pending[Number(val)]; if (p) cchange(k + ":" + val, { action: "rules", team: p.team, hash: p.hash, request: reqId() }, ""); return true; }
      case "kcappr": cchange(k + ":" + val, { action: "approve", change: Number(val) }, ""); return true;
      case "kcrej": cchange(k + ":" + val, { action: "reject", change: Number(val) }, ""); return true;
      case "kcredo": cchange(k + ":" + val, { action: "redo", change: Number(val) }, ""); return true;
      case "kcundo": if (confirm("撤回：把这个文件改回合并前的样子，再提交一次，同样按团队的开关走。")) cchange(k + ":" + val, { action: "undo", change: Number(val) }, ""); return true;
      case "kcdiff": shown[val] = !shown[val]; host.render(); return true;
      case "kcmore": more[val] = true; host.render(); return true;
      case "kcless": more[val] = false; host.render(); return true;
      case "kcaddrule": tab = "mem"; scope = "global"; adding = "rule"; edit = 0; text = ""; note = cerr = ""; host.render(); setTimeout(() => document.getElementById("km-text")?.focus(), 0); return true;
    }
    return false;
  }

  // ---- 交给它定的事 (需求 34, 13d-delegate) ----
  const dapi = "/api/console/delegate";
  let D = null, derr = "", dloading = false, picks = {};
  async function dload() {
    if (dloading) return;
    dloading = true;
    try { D = await request(null, dapi); derr = ""; } catch (e) { derr = e.message; }
    dloading = false;
    host.render();
  }
  async function dchange(key, payload) {
    if (busy) return;
    busy = key; derr = note = ""; host.render();
    try { D = await request(payload, dapi); note = D.note || "好了。"; picks = {}; }
    catch (e) { derr = e.message; }
    finally { busy = ""; host.render(); }
  }
  const letter = (i) => String.fromCharCode(65 + i);
  const optName = (q, label) => { const i = q.options.findIndex((o) => o.label === label); return i < 0 ? label : `${letter(i)} · ${label}${q.options[i].recommended ? "（推荐）" : ""}`; };
  function useRow(u) {
    const when = new Date(u.at); const t = `${when.getMonth() + 1} 月 ${when.getDate()} 日 ${String(when.getHours()).padStart(2, "0")}:${String(when.getMinutes()).padStart(2, "0")}`;
    const qs = u.questions.map((q, qi) => {
      const chose = (u.answers.find((a) => a.q === q.q) || {}).a;
      const re = (u.rechoice || []).find((a) => a.q === q.q);
      const line = re && re.a !== chose ? `<div class="ar-note ar-dwarn">按习惯选了 ${esc(optName(q, chose))}，你改成了 ${esc(optName(q, re.a))}</div>` : `<div class="ar-dok">按你的习惯选了 <b>${esc(optName(q, chose))}</b></div>`;
      const alt = u.rechoice_state ? "" : q.options.map((o, oi) => o.label === chose ? "" : btn(`kdpick:${u.id}:${qi}:${oi}`, "改选 " + letter(oi), (picks[u.id] || {})[q.q] === o.label ? "pri" : "")).join("");
      return `<div><b>${esc(q.q)}</b></div>${line}${alt ? `<div class="tm-row ar-left ar-gap6">${alt}</div>` : ""}`;
    }).join("");
    const state = u.rechoice_state === "pending" ? `<div class="ar-note">等这一版交上来，产品成员按新的回答重出</div>` : u.rechoice_state === "done" ? `<div class="ar-note">产品成员已按新的回答重出</div>` : "";
    return `<div class="ar-mr"><span class="ar-note ar-dwhen">${esc(t)}</span><div class="ar-mrt"><div class="ar-note">${esc(u.team_name + " · " + u.code + (u.title ? " " + u.title : ""))}</div>${qs}${state}</div></div>`;
  }
  function dpage() {
    if (!D) { if (!busy && !derr) dload(); return derr ? `<div class="tm-tip warn" role="alert">${esc(derr)}</div>` : `<div class="ar-sub">正在读取…</div>`; }
    const props = D.proposals.map((p) => `<div class="ar-cbar">${ic("hand")}<div><b>${esc(p.why)}</b><div class="ar-note">${esc(p.team_name)} · 要不要以后有推荐时就按推荐选，选完告诉你、你可以改？</div></div>
      <span class="ar-push tm-row ar-left ar-nowrap">${btn("kdaccept:" + p.id, "交给它定", "pri")}${btn("kddecline:" + p.id, "还是问我")}</span></div>`).join("");
    const gateWords = { design: ["设计稿不用我看，研发直接做", "就是团队设置里「设计稿要我看」关着。设计稿交来后自动批准，交接记录里写明。", "自动批准过"], release: ["建议上线的自动合进 main", "就是「发布前要我看」关着。只合进 main、打 tag，不打包、不部署。", "自动合过"] };
    const items = D.active.map((d) => `<div class="ar-mr"><div class="ar-mrt"><div class="ar-row"><b>产品成员的问题，有推荐就按推荐选</b><span class="ar-cftag p">${esc(d.team_name)}</span></div>
        <div class="ar-note">每个问题都有一个标了推荐的选项才自动选；有一个没推荐就照样问你。选完告诉你，可以改选。</div>
        <div class="ar-note">${esc(day(d.decided_at || d.at))}你交的 · 替你定过 ${d.uses} 次${d.changed ? `，你改过 ${d.changed} 次` : ""}</div></div>
        <div class="ar-mra">${btn("kdrevoke:" + d.id, "收回")}</div></div>`).join("") +
      D.gates.map((g) => `<div class="ar-mr"><div class="ar-mrt"><div class="ar-row"><b>${esc(gateWords[g.gate][0])}</b><span class="ar-cftag p">${esc(g.team_name)}</span><span class="pill">团队开关</span></div>
        <div class="ar-note">${esc(gateWords[g.gate][1])}</div><div class="ar-note">团队设置里关着 · ${esc(gateWords[g.gate][2])} ${g.uses} 次</div></div>
        <div class="ar-mra">${btn(`kdgate:${g.team}:${g.gate}`, "收回")}</div></div>`).join("");
    const n = D.active.length + D.gates.length;
    const left = `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("check")}<h2>交给它定的事</h2><span class="ar-note ar-push">${n} 条 · 随时能收回</span></div>
      ${n ? items : `<div class="ar-note ar-gap8">还没有交给它定的事。你连着 ${D.habit_run} 次回答产品成员的问题都选了推荐的那个，它会来问你要不要交给它定。</div>`}
      ${n ? `<div class="ar-note ar-gap8">收回后，下一次就照样问你；已经替你定了的不变，要改在右边改。团队开关收回就是把开关打开。</div>` : ""}</div>
      <div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("lock")}<h2>这些永远问你，交不出去</h2></div>
      <div class="ar-dnever">${["发布到生产", "打包、部署", "删除文件、分支、数据", "写生产数据、建生产账号", "给别人发消息、发邮件", "超出单任务或每日额度", "放宽权限"].map((x) => `<span>${esc(x)}</span>`).join("")}</div></div>`;
    const right = `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("bolt")}<h2>最近替你定的</h2><span class="ar-note ar-push">最近一周 · ${D.uses.length} 次</span></div>
      ${D.uses.length ? D.uses.map(useRow).join("") : `<div class="ar-note ar-gap8">最近一周没有替你定过。</div>`}
      <div class="ar-note ar-gap8">改选会作为你的新回答交给产品成员：还没出稿，交上来就按新回答重出；已经出了，马上按新回答重出这一版。</div></div>`;
    return (derr ? `<div class="tm-tip warn" role="alert">${esc(derr)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") + props +
      `<div class="ar-mgrid"><div class="ar-dcol">${left}</div><div class="ar-dcol">${right}</div></div>`;
  }
  function dclick(k, val) {
    const [a, b, c] = String(val).split(":");
    switch (k) {
      case "kdaccept": dchange(k + ":" + val, { action: "accept", id: Number(val) }); return true;
      case "kddecline": dchange(k + ":" + val, { action: "decline", id: Number(val) }); return true;
      case "kdrevoke": if (confirm("收回：以后产品成员问问题都照样问你。已经替你定了的不变。")) dchange(k + ":" + val, { action: "revoke", id: Number(val) }); return true;
      case "kdgate": if (confirm(b === "design" ? "收回：把这个团队的「设计稿要我看」打开，以后设计稿都等你批。" : "收回：把这个团队的「发布前要我看」打开，以后发布都等你批。")) dchange(k + ":" + val, { action: "gate", team: Number(a), gate: b }); return true;
      case "kdpick": {
        const u = D.uses.find((x) => x.id === Number(a)); if (!u) return true;
        const q = u.questions[Number(b)], o = q.options[Number(c)];
        if (confirm(`改选「${q.q}」为 ${letter(Number(c))} · ${o.label}？产品成员会按新的回答重出这一版。`)) dchange(k + ":" + val, { action: "rechoose", id: u.id, answers: { [q.q]: o.label } });
        return true;
      }
    }
    return false;
  }

  // ---- 变聪明了吗 (需求 32, 13e-smarter) ----
  let S = null, serr = "", sloading = false, steam = "0", sweeks = "8";
  async function sload() {
    if (sloading) return;
    sloading = true;
    try { S = await request(null, `/api/console/smarter?team=${encodeURIComponent(steam)}&weeks=${encodeURIComponent(sweeks)}`); serr = ""; } catch (e) { serr = e.message; }
    sloading = false;
    host.render();
  }
  const fmt = (v, d = 1) => v === undefined || v === null ? "—" : (Math.round(v * 10 ** d) / 10 ** d).toString();
  const wk = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1}/${String(d.getDate()).padStart(2, "0")}`; };
  function sTrend(first, title, key, unit, color, digits = 1) {
    const vals = S.weeks.map((w) => w[key]);
    const max = Math.max(0.0001, ...vals.filter((v) => v !== undefined && v !== null));
    const r = S.recent, b = S.before;
    let pill = "";
    if (r && b) {
      const d = r[key] - b[key];
      const pct = key === "credits" && b[key] > 0 ? Math.round(Math.abs(d) / b[key] * 100) + "%" : fmt(Math.abs(d), digits) + " " + unit;
      pill = Math.abs(d) < 0.05 ? `<span class="pill">差不多</span>` : d < 0 ? `<span class="pill ok">降了 ${esc(pct)}</span>` : `<span class="pill wa">多了 ${esc(pct)}</span>`;
    }
    const last = vals.length - 1;
    const bars = vals.map((v, i) => `<div class="ar-sbc" title="${esc(wk(S.weeks[i].start) + " 那周 · " + S.weeks[i].n + " 个需求")}"><span class="ar-sbv">${v === undefined || v === null ? "" : esc(fmt(v, digits))}</span>
      ${v === undefined || v === null ? "" : `<i class="ar-sbb ${color}${i === last ? " on" : ""} h${Math.max(1, Math.round(v / max * 10))}"></i>`}<span class="ar-sbl">${esc(wk(S.weeks[i].start))}</span></div>`).join("");
    return `<div class="card ar-box ar-strend"><div class="ar-row"><b>${esc(title)}</b><span class="ar-push">${pill}</span></div>
      <div class="ar-row ar-sbig"><span>${esc(r ? fmt(r[key], digits) : "—")}</span><small class="ar-note">${esc(unit)} · 这 ${S.half} 周${b ? " · 之前 " + S.half + " 周平均 " + fmt(b[key], digits) : ""}</small></div>
      <div class="ar-sbars">${bars}</div></div>`;
  }
  function spage(tabs) {
    const opts = [["0", "全部团队"], ...((S && S.teams) || []).map((t) => [String(t.id), t.name])];
    const filter = `<label class="ar-note ar-mscope">看：<select data-ks="team" aria-label="看哪个团队">${opts.map(([v, t]) => `<option value="${esc(v)}" ${v === steam ? "selected" : ""}>${esc(t)}</option>`).join("")}</select>
      <select data-ks="weeks" aria-label="看几周">${[["4", "最近 4 周"], ["8", "最近 8 周"], ["12", "最近 12 周"]].map(([v, t]) => `<option value="${v}" ${v === sweeks ? "selected" : ""}>${t}</option>`).join("")}</select></label>`;
    const head = `<div class="ar-mhd"><div><h1>技能与记忆</h1><div class="ar-sub">团队记住的东西，和 Kiro、Codex 用的配置，都在这里看、在这里改。</div></div>${filter}</div>` + tabs;
    if (!S) { if (!serr) sload(); return head + (serr ? `<div class="tm-tip warn" role="alert">${esc(serr)}</div>` : `<div class="ar-sub">正在读取…</div>`); }
    const m = S.memory;
    const mem = `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("book")}<h2>这 ${S.half} 周记住了什么</h2></div>
      ${[["新记住的规矩、偏好、坑、项目知识", m.new + " 条"], ["你采纳的提议（复盘、读项目）", m.accepted + " 条"], ["你不要的提议", m.rejected + " 条"], ["你删掉的", m.forgotten + " 条"], ["替你定了 · 你改选了", m.decided + " 次 · " + m.rechosen + " 次"], ["派活、检查和对话带上记忆", m.carried + " 次"]].map(([a, b]) => `<div class="ar-skv"><span>${esc(a)}</span><b>${esc(b)}</b></div>`).join("")}</div>`;
    const rules = `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("bolt")}<h2>带上次数最多的规矩</h2></div>
      ${S.rules.length ? S.rules.map((r) => `<div class="ar-mr"><div class="ar-mrt"><b>${esc(r.text)}</b><div class="ar-note">${esc([r.team_name, ORIGIN[r.origin], r.source !== ORIGIN[r.origin] ? r.source : ""].filter(Boolean).join(" · "))}</div></div>
        <span class="ar-note ar-nowrap">带上 ${r.uses} 次${r.rework_before !== undefined ? ` · 返工 ${esc(fmt(r.rework_before))}→${esc(fmt(r.rework_after))} 轮` : ""}</span></div>`).join("") : `<div class="ar-note ar-gap8">还没有带上过的规矩。</div>`}
      <div class="ar-note ar-gap8">返工前后只比带上这条之前和之后同一个团队的需求，不说是这条规矩的功劳；两边各不到 ${S.min} 个需求时不比。</div></div>`;
    const how = `<div class="ar-note ar-gap8">怎么算：每个需求做完时复盘记下的数，按做完那天所在的周排；返工是设计稿多出的版本加修复次数，找你是你在关口和问题上做的决定。都在本机算，不调用 AI。做完的需求不到 ${S.min} 个的周不画柱子。</div>`;
    if (!S.recent && !S.before && m.needs_all < S.min) {
      return head + `<div class="card ar-box"><h2>还在攒数据</h2><div class="ar-note">做完的需求有 ${m.needs_all} 个，至少 ${S.min} 个才画趋势。下面是已经有的。</div>
        <ol class="ar-sol"><li>每个需求做完（结束或上线）会自动复盘，记下返工、找你几次、用时、额度。</li><li>攒够 ${S.min} 个，这里就画出按周的柱子，和之前比是升是降。</li></ol></div>` +
        `<div class="ar-mgrid">${mem}${rules}</div>` + how;
    }
    let sum = "";
    if (S.recent && S.before) {
      const d = (k) => S.recent[k] - S.before[k];
      const word = (k, unit, digits = 1) => { const v = d(k); return Math.abs(v) < 0.05 ? "" : (v < 0 ? "少了 " : "多了 ") + fmt(Math.abs(v), digits) + " " + unit; };
      const parts = [["返工", word("rework", "轮")], ["找你", word("asked", "次")], ["用时", word("hours", "小时")], ["额度", S.before.credits > 0 && Math.abs(d("credits")) >= 0.01 ? (d("credits") < 0 ? "少用了 " : "多用了 ") + Math.round(Math.abs(d("credits")) / S.before.credits * 100) + "%" : ""]].filter((p) => p[1]).map((p) => p[0] + p[1]);
      const good = d("rework") <= 0 && d("asked") <= 0;
      sum = `<div class="ar-ssum ${good ? "ok" : "wa"}">${ic("spark")}<div><b>这 ${S.half} 周比之前 ${S.half} 周：${esc(parts.join("，") || "差不多")}</b><div class="ar-note">按 ${S.recent.n + S.before.n} 个做完的需求算（之前 ${S.half} 周 ${S.before.n} 个，这 ${S.half} 周 ${S.recent.n} 个）。</div></div></div>`;
    } else {
      sum = `<div class="ar-ssum">${ic("spark")}<div><b>还不能比</b><div class="ar-note">前后两段各要有 ${S.min} 个做完的需求才比（之前 ${S.half} 周 ${S.before ? S.before.n : "不到 " + S.min} 个，这 ${S.half} 周 ${S.recent ? S.recent.n : "不到 " + S.min} 个）。</div></div></div>`;
    }
    return head + sum + `<div class="ar-sgrid">${sTrend(true, "每个需求返工几轮", "rework", "轮", "b")}${sTrend(false, "每个需求找你几次", "asked", "次", "a")}${sTrend(false, "每个需求用时", "hours", "小时", "p")}${sTrend(false, "每个需求额度", "credits", "额度", "g", 2)}</div>` +
      `<div class="ar-mgrid">${mem}${rules}</div>` + how;
  }

  // ---- 成员表现 (需求 27、29、33, 13g-members) ----
  let P = null, perr = "", ploading = false, pteam = "0", pdays = "30";
  const TOOLS = { kiro: "Kiro", codex: "Codex", claude: "Claude Code" };
  const KIND = { design: "方案和设计稿", develop: "开发", fix: "修复", acceptance: "测试", recheck: "复验" };
  const ROLE = { product: "产品", dev: "研发", qa: "质量", custom: "自定义" };
  async function mload(payload) {
    if (ploading) return;
    ploading = true;
    try { P = await request(payload, `/api/console/members?team=${encodeURIComponent(pteam)}&days=${encodeURIComponent(pdays)}`); perr = ""; if (payload) note = P.note || "好了。"; } catch (e) { perr = e.message; }
    ploading = false; busy = "";
    host.render();
  }
  const unitOf = (k) => k === "design" ? "版" : "轮";
  function mpage(tabs) {
    const opts = [["0", "全部团队"], ...((P && P.teams) || []).map((t) => [String(t.id), t.name])];
    const filter = `<label class="ar-note ar-mscope">看：<select data-kp="team" aria-label="看哪个团队">${opts.map(([v, t]) => `<option value="${esc(v)}" ${v === pteam ? "selected" : ""}>${esc(t)}</option>`).join("")}</select>
      <select data-kp="days" aria-label="看多久">${[["7", "近 7 天"], ["30", "近 30 天"], ["90", "近 90 天"]].map(([v, t]) => `<option value="${v}" ${v === pdays ? "selected" : ""}>${t}</option>`).join("")}</select></label>`;
    const head = `<div class="ar-mhd"><div><h1>技能与记忆</h1><div class="ar-sub">团队记住的东西，和 Kiro、Codex 用的配置，都在这里看、在这里改。</div></div>${filter}</div>` + tabs;
    if (!P) { if (!perr) mload(); return head + (perr ? `<div class="tm-tip warn" role="alert">${esc(perr)}</div>` : `<div class="ar-sub">正在读取…</div>`); }
    const props = P.proposals.map((p) => {
      const unit = unitOf(p.kind), where = p.to_team === p.team_name ? "同一团队" : p.to_team;
      const body = `近 30 天「${p.member_name}」用 ${TOOLS[p.from_tool]} 做了 ${p.from_n} 个需求的${KIND[p.kind]}，平均 ${p.from_v} ${unit}；${where}用 ${TOOLS[p.to_tool]} 做了 ${p.to_n} 个，平均 ${p.to_v} ${unit}。`;
      if (p.state === "proposed") return `<div class="ar-cbar">${ic("hand")}<div><b>分工提议：${esc(p.team_name)}的「${esc(p.member_name)}」做${esc(KIND[p.kind])}，换成 ${esc(TOOLS[p.to_tool])}？</b><div class="ar-note">${esc(body)}换了以后在 ${esc(TOOLS[p.to_tool])} 里开新会话，交接包照旧带上记忆和规矩；原来的会话留着不删。</div></div>
        <span class="ar-push tm-row ar-left ar-nowrap">${btn("kpok:" + p.id, "换成 " + TOOLS[p.to_tool], "pri")}${btn("kpno:" + p.id, "不换")}</span></div>`;
      if (p.state === "accepted") return `<div class="ar-cbar">${ic("swap")}<div><b>「${esc(p.member_name)}」手上的活做完就换成 ${esc(TOOLS[p.to_tool])}</b><div class="ar-note">${esc(p.team_name)} · 你点了换，不打断它手上的。</div></div></div>`;
      if (p.state === "applied") return `<div class="ar-ssum">${ic("check")}<div><b>「${esc(p.member_name)}」已换成 ${esc(TOOLS[p.to_tool])}</b><div class="ar-note">${esc(p.team_name)} · ${esc(day(p.decided_at))}你点的。原来 ${esc(TOOLS[p.from_tool])} 的会话留着。</div></div><span class="ar-push">${btn("kprev:" + p.id, "换回去")}</span></div>`;
      return "";
    }).join("");
    const rows = P.members.map((m) => `<tr class="${m.worse ? "ar-pw" : ""}"><td><b>${esc(m.name)}</b><div class="ar-note">${esc(m.team_name + " · " + (ROLE[m.role] || m.role))}</div></td>
      <td class="ar-pnw"><span class="pill">${esc(TOOLS[m.tool] || m.tool)}</span> <span class="ar-note">${esc(m.model || "默认")}</span></td>
      <td class="ar-pm">${m.steps}</td><td class="ar-pm">${m.rework === null || m.rework === undefined ? "—" : esc(m.rework + " " + unitOf(m.kind))}${m.kind ? `<div class="ar-note">${esc(KIND[m.kind] || m.kind)}</div>` : ""}</td><td class="ar-pm">${m.failures}</td>
      <td class="ar-pm">${m.steps ? esc(m.minutes + " 分") : "—"}</td><td class="ar-pm">${m.credits === null || m.credits === undefined ? "—" : esc(m.credits)}</td></tr>`).join("");
    const table = `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("users")}<h2>每个成员 · 近 ${P.days} 天</h2></div>
      ${P.members.length ? `<div class="ar-ptw"><table class="ar-pt"><tr><th>成员</th><th>工具 · 模型</th><th>步数</th><th>返工</th><th>出问题</th><th>每步</th><th>额度</th></tr>${rows}</table></div>` : `<div class="ar-note ar-gap8">还没有成员。</div>`}
      <div class="ar-note ar-gap8">返工：设计稿是每个需求交了几版才通过；开发是交出去后回头修了几轮；修复是每个需求修了几轮。出问题：没正常结束、没能开始、结果不明的次数（你停下的不算）。Codex、Claude Code 的额度 AgentRelay 统计不到，写「—」。</div></div>`;
    const kinds = ["design", "develop", "fix"].map((k) => {
      const list = P.kinds.filter((x) => x.kind === k);
      if (!list.length) return "";
      return `<div class="ar-pk"><b>${esc(KIND[k])}</b><div class="ar-pkc">${list.map((x) => `<div class="ar-pcd ${x.best ? "best" : ""}"><div class="ar-row"><span class="pill">${esc(TOOLS[x.tool] || x.tool)}</span><span class="ar-note">${esc(x.team_name)}</span></div>
        <div class="ar-sbig"><span>${esc(x.rework)}</span> <small class="ar-note">${esc(unitOf(k))}</small></div><div class="ar-note">${x.steps} 步 · ${x.needs} 个需求${x.needs < P.min ? " · 太少不比" : ""}</div></div>`).join("")}</div></div>`;
    }).join("");
    const cmp = `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("swap")}<h2>同一类活，不同工具</h2></div>
      ${kinds || `<div class="ar-note ar-gap8">近 ${P.days} 天还没有做完的方案、开发或修复。</div>`}
      <div class="ar-note ar-gap8">一类活两边各有 ${P.min} 个需求以上才比。差距不到 1 轮或不到一半时不提议。只提议，你点了才换；换了也能换回去。</div></div>`;
    return head + (perr ? `<div class="tm-tip warn" role="alert">${esc(perr)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") + props + `<div class="ar-pgrid">${table}${cmp}</div>`;
  }
  function pclick(k, val) {
    const act = { kpok: "accept", kpno: "decline", kprev: "revert" }[k];
    if (!act || busy) return !!act;
    if (act === "revert" && !confirm("换回去：这个成员又用原来的工具和会话。")) return true;
    busy = k + ":" + val; note = perr = ""; host.render();
    mload({ action: act, id: Number(val) });
    return true;
  }
  function page() {
    const tabs = `<div class="ar-ctabs" role="tablist">${[["skills", "技能 · skills"], ["mem", "规矩与记忆"], ["conf", "配置 · steering / hooks / MCP"], ["dlg", "交给它定的事"], ["smt", "变聪明了吗"], ["mbr", "成员表现"]].map(([v, t]) => `<button type="button" role="tab" class="ar-ctab ${tab === v ? "on" : ""}" aria-selected="${tab === v}" data-a="kmtab:${v}">${esc(t)}</button>`).join("")}</div>`;
    if (tab === "smt") return spage(tabs);
    if (tab === "mbr") return mpage(tabs);
    if (tab === "dlg") return `<div class="ar-mhd"><div><h1>技能与记忆</h1><div class="ar-sub">团队记住的东西，和 Kiro、Codex 用的配置，都在这里看、在这里改。</div></div></div>` + tabs + dpage();
    if (tab === "skills") return `<div><h1>技能与记忆</h1><div class="ar-sub">每个 AI 助手能用哪些 skill，在这里开关。</div></div>` + tabs + window.ARSkills.page();
    if (tab === "conf") {
      const opts = [["all", "全部"], ["global", "只看全局"], ...(M ? M.teams.map((t) => [String(t.id), t.name]) : [])];
      if (!M && !loading && !error) load();
      const filter = `<label class="ar-note ar-mscope">看：<select data-km="scope" aria-label="看哪个范围">${opts.map(([v, t]) => `<option value="${esc(v)}" ${v === scope ? "selected" : ""}>${esc(t)}</option>`).join("")}</select></label>`;
      return `<div class="ar-mhd"><div><h1>技能与记忆</h1><div class="ar-sub">团队记住的东西，和 Kiro、Codex 用的配置，都在这里看、在这里改。</div></div>${filter}</div>` + tabs + cpage();
    }
    return memPage(tabs);
  }
  function memPage(tabs) {
    if (!M) { if (!busy && !error) load(); return `<h1>技能与记忆</h1>${error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : `<div class="ar-sub">正在读取…</div>`}`; }
    const live = M.memories.filter((m) => m.state === "active");
    const props = M.memories.filter((m) => m.state === "proposed");
    const inScope = (m) => scope === "all" || (scope === "global" ? m.team === 0 : m.team === Number(scope) || m.team === 0);
    const shown = live.filter(inScope);
    const opts = [["all", "全部"], ["global", "只看全局"], ...M.teams.map((t) => [String(t.id), t.name])];
    const filter = `<label class="ar-note ar-mscope">看：<select data-km="scope" aria-label="看哪个范围">${opts.map(([v, t]) => `<option value="${esc(v)}" ${v === scope ? "selected" : ""}>${esc(t)}</option>`).join("")}</select></label>`;
    const banner = props.length ? `<div class="card ar-box ar-mprop"><div class="ar-boxh">${ic("hand")}<h2>${props.length} 条等你确认</h2><span class="ar-note">确认了才生效；不要的就删掉</span></div>
      ${props.map((m) => `<div class="ar-mr"><div class="ar-mrt"><div><span class="pill">${esc((KINDS.find((k) => k[0] === m.kind) || [])[1] || m.kind)}</span> ${esc(m.text)}</div><div class="ar-note">${esc([teamName(m.team), m.source, m.why].filter(Boolean).join(" · "))}</div></div>
        <div class="ar-mra">${btn("kmaccept:" + m.id, "采纳", "pri")}${btn("kmreject:" + m.id, "不要")}</div></div>`).join("")}</div>` : "";
    const target = scope === "all" || scope === "global" ? 0 : Number(scope);
    const by = (k) => shown.filter((m) => m.kind === k);
    const rules = by("rule");
    const cards = card("rule", target ? "规矩 · 全局和 " + teamName(target) : scope === "global" ? "全局规矩" : "规矩", rules, "全局的所有团队、对话都遵守") +
      card("pref", "你的偏好", by("pref")) + card("pit", "踩过的坑", by("pit")) + card("fact", "项目知识", by("fact"), target ? teamName(target) : "");
    const add = `<div class="ar-note">新加的记到：<b>${esc(target ? teamName(target) : "全局")}</b>${target ? "" : "（要只给某个团队，先在右上角选那个团队）"}</div>`;
    return `<div class="ar-mhd"><div><h1>技能与记忆</h1><div class="ar-sub">团队记住的东西都在这里，都能看、能改、能删。派活、长期团队检查、对话的新会话都会带上；你定的排在最前面。全局规矩也会写到 ~/.kiro/steering，Kiro 直接读到。</div></div>${filter}</div>` + tabs +
      (error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") +
      banner + autoCard() + add + `<div class="ar-mgrid">${cards}</div>`;
  }
  function click(k, val) {
    if (window.ARSkills.click(k, val)) return true;
    if (k.startsWith("kc")) return cclick(k, val);
    if (k === "kmtab") { tab = val; open = null; note = error = cerr = derr = ""; if (val === "conf") { C = null; cload(); } if (val === "dlg") { D = null; dload(); } if (val === "smt") { S = null; sload(); } if (val === "mbr") { P = null; mload(); } if (val === "skills") window.ARSkills.load(); host.render(); return true; }
    if (k.startsWith("kp")) return pclick(k, val);
    if (k.startsWith("kd")) return dclick(k, val);
    if (!k.startsWith("km")) return false;
    const id = Number(val), m = M && M.memories.find((x) => x.id === id);
    const target = scope === "all" || scope === "global" ? 0 : Number(scope);
    const typed = () => (document.getElementById("km-text") || {}).value || "";
    switch (k) {
      case "kmnew": adding = val; edit = 0; text = ""; host.render(); setTimeout(() => document.getElementById("km-text")?.focus(), 0); return true;
      case "kmedit": edit = id; adding = null; text = m ? m.text : ""; host.render(); setTimeout(() => document.getElementById("km-text")?.focus(), 0); return true;
      case "kmcancel": edit = 0; adding = null; host.render(); return true;
      case "kmadd": change(k + ":" + val, { action: "add", kind: val, team: target, text: typed() }, "记下了，下一次派活起就带上。"); return true;
      case "kmsave": change(k + ":" + val, { action: "edit", id, kind: m.kind, text: typed() }, "改好了。"); return true;
      case "kmforget": if (confirm("删掉这一条？之后派活不再带上它。")) change(k + ":" + val, { action: "forget", id }, "删掉了。"); return true;
      case "kmaccept": change(k + ":" + val, { action: "accept", id }, "采纳了，下一次派活起就带上。"); return true;
      case "kmauto": change(k, { action: "auto", on: !M.auto.on }, M.auto.on ? "关掉了，以后的对话不再自动记，记下的也不带。" : "打开了，从现在起的对话会自动记。"); return true;
      case "kmaforget": if (confirm("删掉这一条？之后的新对话不再带上它，删掉后找不回来。")) change(k + ":" + val, { action: "auto_forget", id }, "删掉了，新对话起不再带上。"); return true;
      case "kmaclear": { const n = M.auto.items.filter((x) => x.folder === val).length; if (confirm(`清空「${val}」自动记下的 ${n} 条？之后的新对话不再带上，删掉后找不回来。`)) change(k + ":" + val, { action: "auto_clear", folder: val }, "清空了，新对话起不再带上。"); return true; }
      case "kmreject": change(k + ":" + val, { action: "reject", id }, "不要了。"); return true;
    }
    return false;
  }
  document.addEventListener("change", (e) => {
    const el = e.target;
    if (el.dataset && el.dataset.km === "scope") { scope = el.value; adding = null; edit = 0; host.render(); }
  });
  document.addEventListener("change", (e) => {
    const el = e.target;
    if (el.dataset && el.dataset.kp) { if (el.dataset.kp === "team") pteam = el.value; else pdays = el.value; P = null; mload(); host.render(); }
    if (el.dataset && el.dataset.ks) { if (el.dataset.ks === "team") steam = el.value; else sweeks = el.value; S = null; sload(); host.render(); }
  });
  document.addEventListener("input", (e) => { if (e.target.id === "km-text") text = e.target.value; if (e.target.id === "kc-text") otext = e.target.value; });
  window.ARMem = { init: (h) => { host = h; window.ARSkills.init({ request, render: () => host.render() }); }, page, click, load: () => { tab = window.ARMem.proposed() ? "mem" : "skills"; if (tab === "skills") window.ARSkills.load(); M = null; C = null; D = null; open = null; error = cerr = derr = note = ""; load(); }, proposed: () => { if (!M && !loading && !error && host) setTimeout(load, 0); return M ? M.memories.filter((m) => m.state === "proposed").length : 0; } };
})();
