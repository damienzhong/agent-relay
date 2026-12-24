"use strict";
// 记忆与规矩 (v7 第 8 步, 12-memory): what the teams remember, global or a
// team's own — rules, preferences, pitfalls, project facts — to see, edit
// and forget; the proposals waiting for the owner. Clicks are data-a="km…".
(function () {
  const { esc } = window.ARW;
  const api = "/api/console/memory";
  const KINDS = [["rule", "规矩"], ["pref", "你的偏好"], ["pit", "踩过的坑"], ["fact", "项目知识"]];
  const ORIGIN = { owner: "你定的", confirmed: "你确认过的", inferred: "AI 提议" };
  let host, M = null, error = "", note = "", busy = "", scope = "all", edit = 0, text = "", adding = null;
  const ic = (n) => `<svg class="i s" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  const day = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1} 月 ${d.getDate()} 日`; };
  async function request(payload) {
    const opts = payload ? { method: "POST", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": host.csrf() }, body: JSON.stringify(payload) } : {};
    let r;
    try { r = await fetch(api, opts); } catch (e) { throw new Error("连不上 AgentRelay 后台，请确认它在运行后重试。"); }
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
        <div class="tm-row" style="justify-content:flex-start;gap:8px;margin-top:6px">${btn("kmsave:" + m.id, "保存", "pri")}${link("kmcancel", "取消")}</div></div></div>`;
    }
    return `<div class="ar-mr"><div class="ar-mrt"><div>${esc(m.text)}</div><div class="ar-note">${esc(meta)}</div>${m.quote && m.quote !== m.text ? `<div class="ar-note">原话：「${esc(m.quote)}」</div>` : ""}</div>
      <div class="ar-mra">${link("kmedit:" + m.id, "改")}${link("kmforget:" + m.id, "删")}</div></div>`;
  }
  function card(kind, label, list, sub) {
    const add = adding === kind ? `<div class="ar-mr on"><div class="ar-mrt"><textarea id="km-text" rows="2" maxlength="300" placeholder="${esc(placeholder(kind))}" aria-label="新的一条">${esc(text)}</textarea>
      <div class="tm-row" style="justify-content:flex-start;gap:8px;margin-top:6px">${btn("kmadd:" + kind, "记下", "pri")}${link("kmcancel", "取消")}</div></div></div>` : "";
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh"><h2>${esc(label)}</h2><span class="ar-note">${list.length} 条${sub ? " · " + esc(sub) : ""}</span><span style="margin-left:auto">${adding === kind ? "" : link("kmnew:" + kind, "＋ 加一条")}</span></div>
      ${add}${list.length ? list.map(row).join("") : adding === kind ? "" : `<div class="ar-note ar-gap8">${esc(empty(kind))}</div>`}</div>`;
  }
  const placeholder = (k) => ({ rule: "比如：不在生产上建账号、写数据；查生产只读", pref: "比如：汇报只写四件事，先写结论", pit: "比如：新 worktree 打鸿蒙包报「请配置签名」→ 先拷 .sign 配置", fact: "比如：服务端 user 8091、asset 8092" })[k];
  const empty = (k) => ({ rule: "还没有规矩。在对话里说「记住：……」，或者在这里加。", pref: "还没有记下你的偏好。", pit: "还没有踩过的坑。", fact: "还没有项目知识。建团队时读项目勾选的会出现在这里。" })[k];
  function page() {
    if (!M) { if (!busy && !error) load(); return `<h1>记忆与规矩</h1>${error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : `<div class="ar-sub">正在读取…</div>`}`; }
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
    return `<div class="ar-mhd"><div><h1>记忆与规矩</h1><div class="ar-sub">团队记住的东西都在这里，都能看、能改、能删。派活、长期团队检查、对话的新会话都会带上；你定的排在最前面。</div></div>${filter}</div>` +
      (error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") +
      banner + add + `<div class="ar-mgrid">${cards}</div>`;
  }
  function click(k, val) {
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
      case "kmreject": change(k + ":" + val, { action: "reject", id }, "不要了。"); return true;
    }
    return false;
  }
  document.addEventListener("change", (e) => {
    const el = e.target;
    if (el.dataset && el.dataset.km === "scope") { scope = el.value; adding = null; edit = 0; host.render(); }
  });
  document.addEventListener("input", (e) => { if (e.target.id === "km-text") text = e.target.value; });
  window.ARMem = { init: (h) => { host = h; }, page, click, load: () => { M = null; error = note = ""; load(); }, proposed: () => { if (!M && !loading && !error && host) setTimeout(load, 0); return M ? M.memories.filter((m) => m.state === "proposed").length : 0; } };
})();
