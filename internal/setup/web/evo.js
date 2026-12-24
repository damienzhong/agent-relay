"use strict";
// 进化 (v7 第 9 步, 13h-evolve): the generations of AgentRelay itself
// (upgrade, 回到上一代), the week's signals, the improvement plan the
// evolution team's product member writes (交给研发 / 不做), the boundaries
// and the week's budget. Clicks are data-a="ke…".
(function () {
  const { esc } = window.ARW;
  const api = "/api/console/evolve";
  let host, E = null, error = "", note = "", busy = "", loading = false;
  const ic = (n) => `<svg class="i s" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  const when = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1} 月 ${d.getDate()} 日 ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`; };
  async function request(payload, fetch1) {
    const opts = payload ? { method: "POST", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": host.csrf() }, body: JSON.stringify(payload) } : {};
    let r;
    try { r = await fetch(api + (fetch1 ? "?fetch=1" : ""), opts); } catch (e) { throw new Error("连不上 AgentRelay 后台，请确认它在运行后重试。"); }
    if (r.status === 401) { host.expired(); throw new Error("页面已过期，请重新打开控制台。"); }
    const out = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(out.error || "出错了，请重试。");
    return out;
  }
  async function load(fetch1) {
    if (loading) return;
    loading = true;
    try { E = await request(null, fetch1); error = ""; } catch (e) { error = e.message; }
    loading = false;
    host.render();
  }
  async function act(key, payload, ask) {
    if (busy) return;
    if (ask && !confirm(ask)) return;
    busy = key; error = note = ""; host.render();
    try { E = await request(payload); note = E.note || "好了。"; } catch (e) { error = e.message; }
    finally { busy = ""; host.render(); }
  }
  const btn = (a, label, cls = "") => `<button type="button" class="b sm ${cls}" data-a="${esc(a)}" ${busy ? "disabled" : ""}>${esc(busy === a ? "处理中…" : label)}</button>`;
  const pill = (t, c = "") => `<span class="pill ${c}">${esc(t)}</span>`;
  function gens() {
    const cur = E.gens.find((g) => g.version === E.version), prev = E.gens.find((g) => g.version !== E.version && g.backup);
    const running = E.events.find((e) => e.state === "started");
    const curBox = `<div class="card ar-box ar-egen on"><div class="ar-row">${pill("正在用", "ok")}</div><div class="ar-ever">${esc(E.version || "开发版")}</div>
      <div class="ar-note">${cur ? esc(when(cur.at) + " 第一次启动 · 已跑 " + Math.max(0, Math.round(cur.hours)) + " 小时 · 故障 " + cur.failures + " 次") : "开发版不记代数"}</div>
      ${prev && !running ? `<div class="tm-row ar-left ar-gap6">${btn("keback", "回到上一代")}</div>` : ""}</div>`;
    const prevBox = `<div class="card ar-box ar-egen"><div class="ar-note">上一代</div><div class="ar-ever">${esc(prev ? prev.version : "没有留着的")}</div>
      <div class="ar-note">${prev ? esc(when(prev.at) + " 装的 · 留着，随时能回去") : "以后每次装新版，换下来的那一代都会留一份（只留最近两代）。"}</div></div>`;
    let next;
    if (running) next = `<div class="ar-ever">${esc(running.to || "…")}</div><div class="ar-note">${esc(running.kind === "upgrade" ? "正在升级：跑测试、打包，过了等手上的活做完再换" : "正在回到上一代：等手上的活做完再换")}</div>`;
    else if (!E.source) next = `<div class="ar-ever ar-mute">—</div><div class="ar-note">没有研发 AgentRelay 自己的团队（项目是 AgentRelay 的源码、有产品成员），没法升级。</div>`;
    else if (E.ahead > 0) next = `<div class="ar-ever">${esc(E.main)}</div><div class="ar-note">main 比这一代新 ${E.ahead} 个提交。升级会在 main 的副本里跑测试、打包，过了等手上的活做完再换。</div><div class="tm-row ar-left ar-gap6">${btn("keup", "升级", "pri")}${btn("kefetch", "看看有没有新的")}</div>`;
    else next = `<div class="ar-ever ar-mute">还没有</div><div class="ar-note">改进计划里交给研发的做完、合进 main 后，在这里点「升级」。</div><div class="tm-row ar-left ar-gap6">${btn("kefetch", "看看有没有新的")}</div>`;
    return `<div class="ar-egens">${prevBox}${curBox}<div class="card ar-box ar-egen next"><div class="ar-note">下一代</div>${next}</div></div>`;
  }
  function signals() {
    const s = E.signals;
    const row = (icon, title, list, sub) => `<div class="ar-esig"><div class="ar-row">${ic(icon)}<b>${esc(title)}</b><span class="ar-push ar-ebig">${esc(String(list))}</span></div>${sub ? `<div class="ar-note">${esc(sub)}</div>` : ""}</div>`;
    const first = (xs) => xs && xs.length ? "最近的：" + xs[xs.length - 1] : "";
    const quota = s.limit > 0 ? (s.used / s.limit * 100).toFixed(1) + "%" : "—";
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("bolt")}<h2>这一周的信号</h2></div>
      ${row("book", "复盘里卡住的地方", (s.stuck || []).length, first(s.stuck))}${row("alert", "故障", (s.failures || []).length, first(s.failures))}
      ${row("msg", "你的修改意见", (s.revisions || []).length, first(s.revisions))}${row("x", "你点了「不要」的", (s.rejected || []).length, first(s.rejected))}
      ${row("spark", "额度", quota, s.limit > 0 ? "本月 Kiro 额度用了这么多" : "读不到本月 Kiro 额度")}
      <div class="ar-note ar-gap8">都从本机记录里数，不调用 AI。每周一 9 点（或你点「现在出计划」）把这些交给产品成员出计划。</div></div>`;
  }
  function plan() {
    const p = E.plan;
    let body = "";
    if (!p) body = `<div class="ar-note ar-gap8">还没出过计划。${E.team ? "每周一 9 点自动出，也可以现在点。" : "要先有研发 AgentRelay 自己的团队。"}</div>`;
    else if (p.state === "running") body = `<div class="ar-note ar-gap8">产品成员正在写（${esc(when(p.at))} 开始）。</div>`;
    else if (p.state !== "done") body = `<div class="tm-tip warn" role="alert">${esc(when(p.at))} 没出成：${esc(p.error)}</div>`;
    else if (!p.items.length) body = `<div class="ar-note ar-gap8">${esc(when(p.at))} 出的：这周的信号里没有值得改的。</div>`;
    else body = p.items.map((it) => {
      const right = it.state === "proposed" ? btn("kehand:" + it.id, "交给研发", "pri") + btn("kedecl:" + it.id, "不做")
        : it.state === "handed" ? pill("已交给研发 · " + (it.code || ""), "blue") : pill("不做");
      return `<div class="ar-mr"><div class="ar-mrt"><b>${esc(it.title)}</b><div class="ar-note">来自：${esc(it.source)}</div><div class="ar-note">${esc(it.size)}</div></div><div class="ar-mra">${right}</div></div>`;
    }).join("");
    const last = p && p.state !== "running" ? `上次：${when(p.at)}${p.credits ? " · 用了 " + p.credits.toFixed(1) + " 额度" : ""}` : "";
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("doc")}<h2>改进计划 · 本周</h2></div>
      <div class="ar-note">${esc(E.team || "研发 AgentRelay 自己的团队")}的产品成员按上面的信号只读地写，不改代码。你点「交给研发」才变成一个需求，照团队的关口走（方案、设计稿、发布都问你）。</div>
      ${body}<div class="tm-row ar-left ar-gap6">${E.team && !(p && p.state === "running") ? btn("keplan", "现在出计划") : ""}<span class="ar-note">${esc(last)}</span></div></div>`;
  }
  function bounds() {
    const pct = E.cap > 0 ? Math.min(100, Math.round(E.spent / E.cap * 100)) : 0;
    const used = E.cap > 0 ? `本周进化用了 ${E.spent.toFixed(1)} 额度 · 上限 ${E.cap.toFixed(1)}（本月额度的 10%）` : "读不到本月额度，这周没法算上限";
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("lock")}<h2>进化的边界</h2></div>
      ${["不改红线和关口：始终问你的事、你看的关口、全局规矩里「不许做」的", "不自己换掉这一代：升级、回到上一代都要你点（升级后 " + E.watch_minutes / 60 + " 小时里故障比上一代平均多 " + E.extra + " 次以上，自动回到上一代）", "不删记录，不改你采纳过的规矩", "每周最多用本月额度的 10%，用满就停，下周接着"].map((t) => `<div class="ar-ebd">✕ ${esc(t)}</div>`).join("")}
      <div class="ar-note ar-gap8">${esc(used)}</div><div class="ar-emeter"><i class="w${Math.round(pct / 10)}"></i></div></div>`;
  }
  function history() {
    const evs = E.events.filter((e) => e.state !== "started");
    if (!evs.length) return "";
    const kind = { upgrade: "升级", rollback: "回到上一代", auto_rollback: "自动回到上一代" };
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("git")}<h2>换代记录</h2></div>${evs.map((e) => `<div class="ar-mr"><div class="ar-mrt"><b>${esc(kind[e.kind] + " · " + e.from + " → " + (e.to || "?"))}</b>
      <div class="ar-note">${esc(when(e.at) + (e.why ? " · " + e.why : ""))}</div>${e.problem ? `<div class="ar-note ar-cbad">${esc(e.problem)}</div>` : ""}</div><div class="ar-mra">${pill(e.state === "done" ? "换好了" : "没成功", e.state === "done" ? "ok" : "bad")}</div></div>`).join("")}</div>`;
  }
  function page() {
    const head = `<h1>进化</h1><div class="ar-sub">AgentRelay 用自己的研发团队研发下一代自己。这一段先做：攒信号、出改进计划、你点了才交给研发；升级和回到上一代都由你点。</div>`;
    if (!E) { if (!loading && !error) load(true); return head + (error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : `<div class="ar-sub">正在读取…</div>`); }
    return head + (error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") + gens() +
      `<div class="ar-egrid"><div class="ar-dcol">${signals()}${bounds()}</div><div class="ar-dcol">${plan()}${history()}
      <div class="card ar-box ar-mcard ar-etodo"><div class="ar-boxh">${ic("eye")}<h2>回放评测、先灰度一个团队</h2></div><div class="ar-note">下两段做：拿过去的真实需求回放，和这一代逐项比，赢了才找你升级；先给一个团队用一天再全部换。回放考题已经在存（需求做完就存）。</div></div></div></div>`;
  }
  function click(k, val) {
    if (!k.startsWith("ke")) return false;
    switch (k) {
      case "keup": act(k, { action: "upgrade" }, "升级：在 main 的副本里跑测试、打包，过了就等手上的活做完，换成新的一代。上一代留着。"); return true;
      case "keback": act(k, { action: "back" }, "回到上一代：等手上的活做完，换回上一代。现在这一代留着，之后还能再升级。"); return true;
      case "kefetch": E = null; load(true); return true;
      case "keplan": act(k, { action: "plan" }); return true;
      case "kehand": act(k + ":" + val, { action: "hand", id: Number(val) }); return true;
      case "kedecl": act(k + ":" + val, { action: "decline", id: Number(val) }); return true;
    }
    return false;
  }
  window.AREvo = { init: (h) => { host = h; }, page, click, load: () => { E = null; error = note = ""; load(true); } };
})();
