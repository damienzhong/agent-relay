"use strict";
// 进化 (v7 第 9 步, 13h-evolve): the generations of AgentRelay itself
// (upgrade, 回到上一代), the week's signals, the improvement plan the
// evolution team's product member writes (交给研发 / 不做), the boundaries
// and the week's budget; 13i-replay: the exams, the next generation built
// from main and its replay against this one (交给研发修 / 仍然升级);
// 13j-pilot: the next generation on trial for one team for a day (全部换 /
// 停止试用 / 再试一天), the trial team, the trial's rules.
// Clicks are data-a="ke…".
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
    const c = live();
    const tp = trial();
    if (!running && tp) next = `<div class="ar-row">${pill("试用中", "blue")}</div><div class="ar-ever">${esc(tp.version)}</div><div class="ar-note">只给「${esc(tp.team_name)}」用 · 到 ${esc(when(tp.ends_at))}</div>`;
    else if (!running && c) {
      const score = `进步 ${c.up}，持平 ${c.same}，退步 ${c.down}` + (c.skipped ? `，跳过 ${c.skipped}` : "");
      if (c.state === "building") next = `<div class="ar-row">${pill("正在打包", "warn")}</div><div class="ar-ever">${esc(c.version)}</div><div class="ar-note">交给研发的改进做完了：在 main 的副本里跑测试、打包（不装），打好了拿考题回放。</div>`;
      else if (c.state === "built" || c.state === "replaying") next = `<div class="ar-row">${pill("正在评测", "warn")}</div><div class="ar-ever">${esc(c.version)}</div><div class="ar-note">测试都过了，正在拿考题回放、和这一代比。</div>`;
      else if (c.state === "passed") next = `<div class="ar-row">${pill("评测过了", "ok")}</div><div class="ar-ever">${esc(c.version)}</div><div class="ar-note">${esc(c.gates.length ? "回放 " + score + "，没有退步。" : "还没有考题，这次没有回放。")}升级装的就是评测过的这一份。</div><div class="tm-row ar-left ar-gap6">${btn("keup", "升级", "pri")}</div>`;
      else if (c.state === "regressed") next = `<div class="ar-row">${pill("评测没过", "bad")}</div><div class="ar-ever">${esc(c.version)}</div><div class="ar-note">回放 ${esc(score)}。有退步，没有找你升级，看下面「这一次评测」。</div>`;
      else if (c.state === "failed" && c.app_kept) next = `<div class="ar-row">${pill("没评成", "bad")}</div><div class="ar-ever">${esc(c.version)}</div><div class="ar-note">${esc(c.problem)}</div>`;
    }
    if (next) {}
    else if (running) next = `<div class="ar-ever">${esc(running.to || "…")}</div><div class="ar-note">${esc(running.kind === "upgrade" ? "正在升级：跑测试、打包，过了等手上的活做完再换" : "正在回到上一代：等手上的活做完再换")}</div>`;
    else if (!E.source) next = `<div class="ar-ever ar-mute">—</div><div class="ar-note">没有研发 AgentRelay 自己的团队（项目是 AgentRelay 的源码、有产品成员），没法升级。</div>`;
    else if (E.ahead > 0) next = `<div class="ar-ever">${esc(E.main)}</div><div class="ar-note">main 比这一代新 ${E.ahead} 个提交。升级会在 main 的副本里跑测试、打包，过了等手上的活做完再换。</div><div class="tm-row ar-left ar-gap6">${btn("keup", "升级", "pri")}${btn("kefetch", "看看有没有新的")}</div>`;
    else next = `<div class="ar-ever ar-mute">还没有</div><div class="ar-note">改进计划里交给研发的做完、合进 main 后，在这里点「升级」。</div><div class="tm-row ar-left ar-gap6">${btn("kefetch", "看看有没有新的")}</div>`;
    const tone = tp && !running ? " try" : c && !running ? ({ building: " warn", built: " warn", replaying: " warn", regressed: " bad", failed: c.app_kept ? " bad" : "" }[c.state] || "") : "";
    return `<div class="ar-egens">${prevBox}${curBox}<div class="card ar-box ar-egen next${tone}"><div class="ar-note">下一代</div>${next}</div></div>`;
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
      <div class="ar-note">${esc(E.team || "研发 AgentRelay 自己的团队")}的产品成员按上面的信号只读地写，不改代码。你点「交给研发」才变成一个需求，默认按「一个人干」：研发做完自测给你看，你同意了才合进 main。</div>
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
  // trial is the trial under way (null: none).
  const trial = () => E.pilot && E.pilot.state === "running" ? E.pilot : null;
  const hm = (ms) => { const m = Math.max(0, Math.round(ms / 60000)); return Math.floor(m / 60) + " 小时 " + (m % 60) + " 分"; };
  function pilot() {
    const p = E.pilot;
    if (!p) return "";
    if (p.state !== "running") {
      if (p.state === "switched" || Date.now() - (p.ended_at || 0) > 7 * 864e5) return "";
      const what = p.state === "stopped" ? "试用停了" : "没能试用";
      return `<div class="card ar-box ar-mcard">${`<div class="ar-boxh">${ic("swap")}<h2>${what} · ${esc(p.version)}</h2></div>`}
        <div class="tm-tip warn" role="alert">${esc(p.why)}</div><div class="ar-note">「${esc(p.team_name)}」回到这一代 ${esc(p.from)} 接着做。试用期间故障 ${p.failures} 次，平时每天 ${p.base.toFixed(1)} 次。</div>
        ${p.state === "stopped" ? `<div class="tm-row ar-left ar-gap6">${btn("kepfix:" + p.id, "交给研发修", "pri")}</div>` : ""}</div>`;
    }
    const total = p.ends_at - p.at, done = Math.min(total, Date.now() - p.at), pct = total > 0 ? Math.round(done / total * 10) : 0;
    const over = Date.now() >= p.ends_at;
    const kv = (k, v) => `<div class="ar-plkv"><span>${esc(k)}</span><b>${esc(v)}</b></div>`;
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("swap")}<h2>试用一天 · ${over ? "满一天了" : "还剩 " + hm(p.ends_at - Date.now())}</h2></div>
      <div class="ar-note">${esc(when(p.at))} 开始，${esc(when(p.ends_at))} 满一天。两代同时在跑，各管各的：</div>
      <div class="ar-plsplit"><div><b>${esc(p.from)} · 这一代</b><div>连手机：卡片、按钮、手机任务</div><div>控制台、对话、发布</div><div>其他团队的派活、检查、复盘</div></div>
      <div class="try"><b>${esc(p.version)} · 下一代</b><div>只接「${esc(p.team_name)}」</div><div>这个团队的派活、检查、复盘</div><div>要发给你的卡片交给这一代发</div></div></div>
      <div class="ar-emeter"><i class="w${pct}"></i></div><div class="ar-note">已试 ${esc(hm(done))}${p.alive ? "" : " · 试用进程没在跑，5 分钟内会停试用"}</div>
      ${kv("这个团队试用期间的故障", p.failures + " 次")}${kv("这个团队平时每天", p.base.toFixed(1) + " 次")}${kv("自动停试用的线", "平时 + " + E.extra + " 次（" + (p.base + E.extra).toFixed(1) + " 次）")}${kv("试用期间派活", p.runs + " 次")}
      <div class="ar-ryverd ok">${ic("check")}<div><b>${over ? "满一天、没有超线，可以全部换。" : "满一天、没有超线，手机上问你「全部换」。"}</b><div class="ar-note">点了才把整个 AgentRelay 换成下一代（等手上的活做完）；这一代留着当上一代。</div></div>
      ${btn("keswitch", "现在全部换", over ? "pri" : "")}${over ? btn("keagain", "再试一天") : ""}${btn("kepstop", "停止试用")}</div></div>`;
  }
  function pilotTeam() {
    const ts = E.teams || [];
    const opts = ts.map((t) => `<option value="${t.id}" ${t.id === E.pilot_team ? "selected" : ""}>${esc(t.name)}</option>`).join("");
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("users")}<h2>试用团队</h2></div>
      <div class="ar-note">每次升级先给这个团队用一天。默认是研发 AgentRelay 自己的团队：出了问题只耽误 AgentRelay 自己的开发，不碰你别的项目。</div>
      ${ts.length ? `<div class="ar-gap8"><select data-ke="pteam" aria-label="试用团队" ${busy || trial() ? "disabled" : ""}>${opts}</select></div>` : `<div class="ar-note ar-gap8">还没有团队。</div>`}
      ${ts.length === 1 ? `<div class="ar-note ar-gap8">只有一个团队时，试用的就是全部团队工作；对话和手机任务仍在这一代。</div>` : ""}${trial() ? `<div class="ar-note ar-gap8">试用中，换团队要等这次试用结束。</div>` : ""}</div>`;
  }
  function rules() {
    const rs = [`试用团队一天里故障比平时每天多 ${E.extra} 次以上，自动停试用：下一代停下，这个团队回到这一代接着做，手上那一步重新核对，不重派。`,
      "你随时可以点「停止试用」，效果一样。",
      "下一代不连手机、不开控制台：它要发给你的卡片写进本机库，由这一代发；你点的按钮由这一代收，下一代读到再接着做。",
      "下一代先把本机库升级到它的格式。只加表和列的升级，这一代照样能用；要改已有表的，不试用，直接换。",
      "满一天才问你全部换；全部换以后，原来的「升级后 2 小时故障变多自动回到上一代」照常管着。"];
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("shield")}<h2>试用期间的规矩</h2></div>${rs.map((t, i) => `<div class="ar-ryst"><i>${i + 1}</i><span>${esc(t)}</span></div>`).join("")}</div>`;
  }
  // live is the newest next generation, unless it is the one in use.
  const live = () => E.candidate && E.candidate.version !== E.version ? E.candidate : null;
  const verdict = { up: ["进步", "up"], same: ["持平", ""], down: ["退步", "bad"], skip: ["跳过", ""] };
  function exams() {
    const xs = E.exams || [];
    const rows = xs.map((x) => `<div class="ar-ryx"><div class="ar-row"><span class="ar-ryc">${esc(x.code)}</span><b>${esc(x.title || "（没有标题）")}</b>${pill((x.origin === "backfill" ? "补存 · " : "") + x.outcome, x.origin === "backfill" ? "" : "blue")}</div>
      <div class="ar-note">${x.gates} 个关口 · 你提了 ${x.revised} 次修改</div></div>`).join("");
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("doc")}<h2>考题 · ${E.exams_total || 0} 个</h2></div>
      <div class="ar-note">需求做完（结束、上线或取消）就存一份：你的原话、你一路上的决定和修改意见。每个关口当时交出来的报告和文件按交付记录核对，回放时原样读；后来找不到或被改过的关口不考，写明跳过。只在本机存，不花额度。</div>
      ${rows || `<div class="ar-note ar-gap8">还没有考题：需求做完就会有。</div>`}
      ${E.exams_total > xs.length ? `<div class="ar-note ar-gap8">只列最近 ${xs.length} 个。</div>` : ""}</div>`;
  }
  function how() {
    const steps = ["交给研发的改进做完、合进 main 后，AgentRelay 在副本里打出下一代、跑完测试（不装）。正在用的这一代照常干活。",
      "两代各读一份数据库副本，把考题里每个关口（你看过、拍过板的那一版）按自己的做法交一遍：页面上给你看的内容、交给你之前本机核对出的问题、给成员的任务包。",
      "两代交的一样就记持平，不花额度。不一样的交给团队里的质量成员，开新会话、只读，对照你当时说的话逐关评判：进步、持平、退步。",
      "没有退步，手机上发「可以升级了」，升级装的就是评测过的这一份。有退步，不找你升级，写明在哪。"];
    return `<div class="card ar-box ar-mcard"><div class="ar-boxh">${ic("eye")}<h2>怎么回放</h2></div>
      ${steps.map((t, i) => `<div class="ar-ryst"><i>${i + 1}</i><span>${esc(t)}</span></div>`).join("")}
      <div class="ar-note ar-gap8">评判的额度算进每周 10%。每次最多考最近的 ${E.max_gates || 20} 个关口。</div></div>`;
  }
  function replay() {
    const c = live();
    if (!c || !["passed", "regressed", "failed"].includes(c.state)) return "";
    const head = `<div class="ar-boxh">${ic("check")}<h2>这一次评测 · ${esc(c.from)} → ${esc(c.version)}</h2></div>`;
    const meta = `${when(c.ended_at || c.at)} · 考了 ${c.up + c.same + c.down} 个关口${c.skipped ? "，跳过 " + c.skipped + " 个" : ""}${c.credits ? " · 评判用了 " + c.credits.toFixed(1) + " 额度" : " · 没有用额度"}`;
    if (c.state === "failed") {
      return `<div class="card ar-box ar-mcard">${head}<div class="tm-tip warn" role="alert">没评成：${esc(c.problem)}</div>
        ${c.app_kept ? `<div class="tm-row ar-left ar-gap6">${btn("keforce", "仍然升级")}<span class="ar-note">没有评测就升级，要你再确认一次。</span></div>` : ""}</div>`;
    }
    if (!c.gates.length) return `<div class="card ar-box ar-mcard">${head}<div class="ar-note">还没有考题，这次没有回放。</div></div>`;
    const sum = `<div class="ar-rysum"><div class="up"><b>${c.up}</b><span class="ar-note">进步</span></div><div><b>${c.same}</b><span class="ar-note">持平</span></div><div class="bad"><b>${c.down}</b><span class="ar-note">退步</span></div><div><b>${c.skipped}</b><span class="ar-note">跳过</span></div></div>`;
    const rows = c.gates.map((g) => {
      const v = verdict[g.verdict] || verdict.skip;
      const said = g.decision === "approve" ? (g.kind === "product" ? "你直接通过了" : "你直接批准了") : "「" + (g.said || "") + "」";
      const both = g.cur && g.next ? `<details><summary>两代交给你的</summary><div class="ar-rytwo"><div><div class="ar-note">这一代</div><div class="ar-rypre">${esc(g.cur)}</div></div><div><div class="ar-note">下一代</div><div class="ar-rypre">${esc(g.next)}</div></div></div></details>` : "";
      return `<tr class="${g.verdict === "down" ? "bad" : ""}"><td><span class="ar-ryc">${esc(g.code)}</span><div class="ar-note">${esc(g.kind === "product" ? "成品第 " + g.round + " 版" : "设计第 " + g.round + " 版")}</div></td>
        <td>${esc(said)}</td><td><span class="ar-ryv ${v[1]}">${v[0]}</span>${esc(g.why)}${g.local ? `<span class="ar-ryz">本机 · 0 额度</span>` : ""}${both}</td></tr>`;
    }).join("");
    let end;
    if (c.state === "regressed") {
      const right = c.decided === "fix" ? pill("已交给研发修 · " + (c.fix_code || ""), "blue") : btn("kefix:" + c.id, "交给研发修", "pri") + btn("keforce", "仍然升级");
      end = `<div class="ar-ryverd">${ic("x")}<div><b>有 ${c.down} 处退步，这一代先不升。</b><div class="ar-note">「交给研发修」会按「一个人干」建一个需求，修好后再打一次下一代、再评测。「仍然升级」只在电脑上有，要你再确认一次。</div></div>${right}</div>`;
    } else end = `<div class="ar-ryverd ok">${ic("check")}<div><b>没有退步。</b><div class="ar-note">手机上已经问你要不要升级；这里点上面的「升级」也一样，装的就是这一份。</div></div></div>`;
    return `<div class="card ar-box ar-mcard">${head}<div class="ar-note">${esc(meta)}</div>${sum}
      <table class="ar-rytb"><tr><th class="w1">关口</th><th class="w2">你当时说的</th><th>评判</th></tr>${rows}</table>${end}</div>`;
  }
  function page() {
    const head = `<h1>进化</h1><div class="ar-sub">AgentRelay 用自己的研发团队研发下一代自己：攒信号、出改进计划，你点了才交给研发；做完后先拿过去的真实需求回放评测，没有退步才找你升级。升级和回到上一代都由你点。</div>`;
    if (!E) { if (!loading && !error) load(true); return head + (error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : `<div class="ar-sub">正在读取…</div>`); }
    return head + (error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : "") + (note ? `<div class="good" role="status">${esc(note)}</div>` : "") + gens() +
      (trial() ? `<div class="ar-egrid"><div class="ar-dcol">${pilotTeam()}${exams()}${how()}${signals()}${bounds()}</div><div class="ar-dcol">${pilot()}${rules()}${replay()}${plan()}${history()}</div></div>`
        : `<div class="ar-egrid"><div class="ar-dcol">${exams()}${how()}${signals()}${bounds()}</div><div class="ar-dcol">${pilot()}${replay()}${pilotTeam()}${plan()}${history()}${rules()}</div></div>`);
  }
  function click(k, val) {
    if (!k.startsWith("ke")) return false;
    switch (k) {
      case "keup": { const c = live(); act(k, { action: "upgrade" }, c && c.state === "passed" ? "升级：装上评测过的下一代 " + c.version + "，等手上的活做完再换。上一代留着。" : "升级：在 main 的副本里跑测试、打包，过了就等手上的活做完，换成新的一代。这次没有回放评测。上一代留着。"); return true; }
      case "keforce": { const c = live(); act(k, { action: "force" }, "仍然升级：下一代 " + (c ? c.version : "") + (c && c.state === "regressed" ? " 回放有 " + c.down + " 处退步" : " 没有评测完") + "，确定要装上吗？等手上的活做完再换，上一代留着，出问题能回去。"); return true; }
      case "kefix": act(k + ":" + val, { action: "fix", id: Number(val) }); return true;
      case "keswitch": act(k, { action: "switch" }, "全部换：先停下试用进程，再等手上的活做完，把整个 AgentRelay 换成下一代。这一代留着当上一代。"); return true;
      case "kepstop": act(k, { action: "pstop" }, "停止试用：下一代停下，这个团队回到这一代接着做，手上那一步先核对、不重派。"); return true;
      case "keagain": act(k, { action: "again" }); return true;
      case "kepfix": act(k + ":" + val, { action: "pfix", id: Number(val) }); return true;
      case "keback": act(k, { action: "back" }, "回到上一代：等手上的活做完，换回上一代。现在这一代留着，之后还能再升级。"); return true;
      case "kefetch": E = null; load(true); return true;
      case "keplan": act(k, { action: "plan" }); return true;
      case "kehand": act(k + ":" + val, { action: "hand", id: Number(val) }); return true;
      case "kedecl": act(k + ":" + val, { action: "decline", id: Number(val) }); return true;
    }
    return false;
  }
  document.addEventListener("change", (e) => {
    const el = e.target;
    if (el.dataset && el.dataset.ke === "pteam") act("kepteam", { action: "pteam", id: Number(el.value) });
  });
  window.AREvo = { init: (h) => { host = h; }, page, click, load: () => { E = null; error = note = ""; load(true); } };
})();
