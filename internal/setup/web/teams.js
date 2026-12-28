"use strict";
// Owner-only console. Drafts stay in this window, never localStorage.
// Listing and binding a session must not start a turn or import its history.
(function () {
  const { esc, pill } = window.ARW;
  const tools = { kiro: "Kiro", codex: "Codex", claude: "Claude Code" };
  const roles = {
    product: ["产品与设计", "任务书和设计稿", "提出产品建议，整理需求与设计依据，交给我审批。", "产品与设计材料", "✎", "澄清需求，交付设计稿"],
    dev: ["研发实现", "实现和自测报告", "依据已批准的任务书实现功能，提交变更和自测结果。", "独立研发副本和自测结果", "‹/›", "编写代码，交付成品"],
    qa: ["独立验收", "验收报告与复现证据", "独立核对验收标准，记录问题和复现步骤。禁止修改业务代码。", "验收报告和复现证据", "✓", "独立测试，给出验收结论"],
    research: ["调研整理", "调研报告（docs/调研/）", "读代码、文档和公开资料，整理成报告：先写结论，再写对比表和依据。只读，不改项目里的文件。", "调研报告", "◎", "只读调研，交一份报告"],
    ops: ["运维&支持", "巡检报告与改进建议", "定期巡检运行日志、操作日志和近期代码改动，找出异常、阻断性问题和安全隐患，结合代码定位原因，按严重程度给出建议和优化方案，交给我决策。禁止修改业务代码。", "巡检报告", "⚙", "巡检日志，给出改进建议"],
    custom: ["自定义角色", "", "", "成员专属交付目录", "◇", "按职责交付"],
  };
  const api = "/api/console/teams";
  let host, view, teams, team, mod, draft, member, mode = "", step = 0, source, strategy;
  let error = "", note = "", busy = "", sessions = [], query = "", sessionError = "", conflict = false;
  // 协作任务: section picks the team page's tab; works is the list, work the
  // open task, intake the 新建协作任务 form. Nothing here starts an AI.
  let rc = null;
  let section = "bench", works = null, work = null, intake = null, reportText = "", fallbackOpen = false;
  // 验证已有成果 (verify: the picked commit, the goal, the confirmation),
  // the team just created (created), 安排补验 in a task (supp), the whole
  // record shown (allLog) and the report shown (showReport).
  let verify = null, created = false, supp = null, allLog = false, showReport = false, moreOpen = false;
  // 进入成员会话 (v7 10-session): the member watched and what was read.
  let watch = null;
  const draw = () => { if (window.ARK.K.tab === "teams" && document.getElementById("app")?.querySelector(".k-wrap")) host.render(); };
  const folders = () => [...new Set((view.configured.workspaces || []).flatMap(w => w.folders.map(f => f.path)))];
  // A tool is usable for the project when one of its workspaces holds the
  // project and either a line runs it (and is not paused), or, with no line
  // of its own, it passed the real run and is logged in (「/codex 内容」 works
  // without an IM line). This only says the tool is set up: P1 dispatches
  // nothing.
  const ready = (tool, project, model) => {
    const c = view.configured;
    if (tool === "custom") return !!cmodel(model)?.ready && (c.workspaces || []).some(w => w.executor === "custom" && (w.folders || []).some(f => f.path === project));
    if (!(c.workspaces || []).some(w => w.executor === tool && (w.folders || []).some(f => f.path === project))) return false;
    const lines = (c.lines || []).filter(l => l.executor === tool);
    if (lines.length) return lines.some(l => l.state === "active");
    return (c.executors || []).some(e => e.executor === tool && e.verified && e.ready);
  };
  // The owner's custom models (「你加的模型」): a member on one has tool
  // custom and the model's internal ID, and is called by the model's name
  // everywhere (第 6 版 02, 03).
  const cmodels = () => view.configured.models || [];
  const cmodel = id => cmodels().find(m => m.id === id);
  const toolOf = a => !a ? "" : a.tool === "custom" ? (cmodel(a.model)?.name || "已删除的 AI 助手") : tools[a.tool] || "";
  const models = () => view.configured.kiro?.models || [];
  // What Claude Code and Codex themselves list (GET /api/console/models):
  // tool → {models, error, busy}. typed: the model ID is typed by hand.
  const toolLists = {};
  let typed = false;
  const listOf = tool => tool === "kiro" ? models() : toolLists[tool]?.models || [];
  const modelName = a => listOf(a.tool).find(m => m.id && m.id === a.model)?.name || a.model;
  const customEffort = a => a.effort ? "强度 " + a.effort : "沿用 " + toolOf(a) + " 的设置" + (cmodel(a.model)?.effort ? "（" + cmodel(a.model).effort + "）" : "");
  const model = a => a.tool === "custom" ? customEffort(a) : modelName(a) || (a.session ? "沿用会话模型" : "工具默认模型");
  const memberModel = a => a.tool === "custom" ? customEffort(a) : (modelName(a) || "工具默认模型") + (a.effort ? " · " + a.effort : "");
  const unit = tool => tool === "kiro" ? "credits" : "tokens";
  const btn = (id, text, cls = "", off = false) => `<button type="button" class="b ${cls}" data-team="${esc(id)}" ${busy || off ? "disabled" : ""}>${esc(busy === id ? "处理中…" : text)}</button>`;
  const input = (key, label, value, max = 64, hint = "") => `<label>${label}<input data-tf="${key}" value="${esc(value)}" maxlength="${max}" placeholder="${esc(hint)}" autocomplete="off"></label>`;
  const select = (key, label, value, options) => `<label>${label}<select data-tf="${key}" ${busy ? "disabled" : ""}>${options.map(([v, t]) => `<option value="${esc(v)}" ${v == value ? "selected" : ""}>${esc(t)}</option>`).join("")}</select></label>`;
  const box = (title, body, action = "") => `<section><div class="tm-line"><h2>${title}</h2>${action}</div>${body}</section>`;
  const tip = (text, warn = "") => `<div class="tm-tip ${warn}">${esc(text)}</div>`;
  const pair = (key, value) => `<div class="tm-line tm-pair"><span>${esc(key)}</span><b>${esc(value)}</b></div>`;
  const badge = a => `<span class="tm-badge ${a.role}">${roles[a.role][4]}</span>`;
  const person = (a, subtitle) => `<div class="tm-person">${badge(a)}<div><b>${esc(a.name || roles[a.role][0])}</b><small title="${esc(subtitle)}">${esc(subtitle)}</small></div></div>`;
  const head = (crumb, title, actions) => `<header><div><small>AI 团队　›　${esc(crumb)}</small><h1>${esc(title)}</h1></div><div class="tm-row">${actions}</div></header>`;
  const foot = (text, actions) => `<footer><small>${esc(text)}</small><div class="tm-row">${actions}</div></footer>`;
  const steps = labels => `<div class="tm-steps">${labels.map((label,i) => `<div class="${i === step ? "current" : i < step ? "done" : ""}"><i>${i < step ? "✓" : i + 1}</i>${label}</div>`).join("")}</div>`;
  // 什么时候找你：the team's checkpoints (关口开关). The release ones come
  // with the release step; until then they stay as they are, shown locked.
  const gateRow = (key, label, desc, on, locked = "") => `<div class="tm-gate"><div><b>${esc(label)}</b><small>${esc(desc)}</small>${locked ? `<small class="tm-later">${esc(locked)}</small>` : ""}</div>
    <button type="button" class="tm-sw ${on ? "on" : ""}" role="switch" aria-checked="${on}" aria-label="${esc(label)}" ${locked ? "" : `data-team="${esc(key)}"`} ${busy || locked ? "disabled" : ""}><i></i></button></div>`;
  const gatesBox = () => box("什么时候找你", `<small>配了这些阶段时，按下面的开关决定要不要你看。改了只对之后交上来的方案和设计稿生效。</small>` +
    gateRow("gplan", "方案要我看", "做什么、不做什么、交互流程。手机上看摘要批准，细看回电脑", draft.gates.plan) +
    gateRow("gdesign", "设计稿要我看", draft.gates.design ? "手机上看图批准，批准后才开发" : "关着时：设计稿交上来就自动批准、交给研发，记在交接记录里", draft.gates.design) +
    gateRow("grelease", "发布前要我看", draft.gates.release ? "测试、体验都过了再交给你，打包和部署由你勾选" : "关着时：上线评估是「建议上线」就自动合进 main、打 tag，不打包也不部署，然后通知你", draft.gates.release) +
    gateRow("", "合进 main 前问我", draft.gates.release ? "跟着「发布前要我看」：开着时合进 main 也由你批" : "跟着「发布前要我看」：已关，建议上线后自动合进 main", draft.gates.release, "跟着上一项走") +
    gateRow("", "评审来回、改了几轮告诉我", "关着时：只在最后告诉你结果", false, "随通知一起做"));
  // 长期团队 (v7 第 7 步): the long-term goal, its key results and the
  // regular checks, in 团队设置. Times are minutes of the day.
  const hhmm = m => String(Math.floor(m / 60)).padStart(2, "0") + ":" + String(m % 60).padStart(2, "0");
  const minutes = v => { const m = /^(\d{1,2}):(\d{2})$/.exec(v || ""); return m && +m[1] < 24 && +m[2] < 60 ? +m[1] * 60 + +m[2] : null; };
  const WEEK = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];
  const OPS = [["<", "低于"], ["<=", "不高于"], [">", "高于"], [">=", "不低于"]];
  const opText = op => (OPS.find(o => o[0] === op) || OPS[0])[1];
  const num = v => String(Math.round(v * 1e6) / 1e6);
  const longDraft = l => l ? { goal: l.goal, krs: l.krs.map(k => ({ id: k.id, name: k.name, op: k.op, target: num(k.target), unit: k.unit })), daily: l.daily, quiet: !!l.quiet, week_day: l.week_day, week_at: l.week_at, night: !!l.night, paused: !!l.paused }
    : { goal: "", krs: [], daily: 540, quiet: false, week_day: 1, week_at: 545, night: true, paused: false };
  // longOut is what is saved; a problem is thrown in the owner's words.
  function longOut(d) {
    if (!d.goal.trim()) return { goal: "", krs: [], daily: -1, quiet: false, week_day: -1, week_at: 0, night: false, paused: false };
    const krs = d.krs.map(k => {
      const t = Number(String(k.target).trim());
      if (!k.name.trim()) throw new Error("请给每个关键结果填一个名称，或删掉空的那一行。");
      if (String(k.target).trim() === "" || !isFinite(t)) throw new Error("关键结果「" + k.name.trim() + "」的目标值请填一个数。");
      return { id: k.id || 0, name: k.name, op: k.op, target: t, unit: k.unit };
    });
    return { goal: d.goal, krs, daily: d.daily, quiet: d.quiet, week_day: d.week_day, week_at: d.week_at, night: d.night, paused: d.paused };
  }
  function longBox() {
    const l = draft.long, on = !!l.goal.trim();
    const krs = l.krs.map((k, i) => `<div class="tm-kr"><input data-lf="kname-${i}" value="${esc(k.name)}" maxlength="32" placeholder="比如 闪退率" aria-label="关键结果名称" autocomplete="off">
      <select data-lf="kop-${i}" aria-label="比较方式" ${busy ? "disabled" : ""}>${OPS.map(([v, t]) => `<option value="${esc(v)}" ${v === k.op ? "selected" : ""}>${t}</option>`).join("")}</select>
      <input data-lf="ktarget-${i}" value="${esc(k.target)}" inputmode="decimal" maxlength="16" placeholder="目标值" aria-label="目标值" autocomplete="off">
      <input data-lf="kunit-${i}" value="${esc(k.unit)}" maxlength="8" placeholder="单位" aria-label="单位" autocomplete="off">${btn("lkdel:" + i, "删除", "link")}</div>`).join("");
    const time = (key, m, label, off) => `<input type="time" data-lf="${key}" value="${hhmm(m)}" aria-label="${label}" ${busy || off ? "disabled" : ""}>`;
    const sched = on ? `<h3 class="tm-sub">关键结果</h3><small>每次检查时它读一遍，越线就告诉你。最多 8 项。</small>${krs}
      <div class="tm-row">${btn("lkadd", "添加一项", "link", l.krs.length >= 8)}</div>
      <h3 class="tm-sub">定期检查</h3>
      ${gateRow("ldaily", "每天检查", l.daily < 0 ? "关着：不做每日检查" : "每天这个时间检查一次", l.daily >= 0)}
      ${l.daily >= 0 ? `<div class="tm-row tm-when">${time("daily", l.daily, "每天检查的时间")}</div>` + gateRow("lquiet", "正常也发一条", l.quiet ? "关着：读数都在目标内时不发，越线才发" : "读数都在目标内也发一条每日汇报", !l.quiet) : ""}
      ${gateRow("lweek", "每周小结", l.week_day < 0 ? "关着：不发每周小结" : "这一周的读数、交出去的活和建议", l.week_day >= 0)}
      ${l.week_day >= 0 ? `<div class="tm-row tm-when"><select data-lf="week_day" aria-label="每周哪天" ${busy ? "disabled" : ""}>${WEEK.map((w, i) => `<option value="${i}" ${i === l.week_day ? "selected" : ""}>${w}</option>`).join("")}</select>${time("week_at", l.week_at, "每周小结的时间")}</div>` : ""}
      ${gateRow("lnight", "越线时夜里也发", l.night ? "越线马上告诉你，夜里也发" : "关着：夜里越线留到早上再发", l.night)}
      <small>时间到了由 AgentRelay 在本地叫醒团队的第一位成员，在它自己的会话里只读检查一次，不到点不花 token。AgentRelay 没开着错过了，开起来 6 小时内补查一次。</small>` : "";
    return box("长期目标", `<small>写下长期目标，这个团队就是长期团队（比如运维）：它不会「做完」，一直盯着，按时检查、给你汇报。不写就是按需求干活的团队，删掉目标就变回来。</small>
      <label>长期目标<input data-lf="goal" value="${esc(l.goal)}" maxlength="200" placeholder="比如 线上稳定：出问题当天发现、当天给出处理建议" autocomplete="off"></label>${sched}`);
  }
  const choice = (key, label, selected, desc = "", off = false) => `<button class="tm-choice ${selected ? "selected" : ""}" data-team="${esc(key)}" aria-pressed="${selected}" ${busy || off ? "disabled" : ""}><i></i><span>${esc(label)}${desc ? `<small>${esc(desc)}</small>` : ""}</span></button>`;
  const chips = html => `<div class="tm-options">${html}</div>`;

  async function request(url, payload) {
    const opts = payload ? { method: "POST", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": view.csrf }, body: JSON.stringify(payload) } : {};
    let r;
    try { r = await fetch(url, opts); }
    catch (e) { throw new Error("连不上 AgentRelay 后台，请确认它在运行后重试。"); }
    if (r.status === 401) { host.expired(); throw new Error("页面已过期，请重新打开控制台。"); }
    if (r.status === 403) throw new Error("页面已过期，请刷新控制台后重试。");
    const result = await r.json().catch(() => ({}));
    if (r.status === 409) conflict = true;
    if (!r.ok) throw new Error(result.error || "读取配置失败，请重试。");
    return result;
  }

  function reset() {
    mode = ""; member = draft = null; step = 0; query = sessionError = error = note = ""; sessions = []; conflict = false;
  }
  function pick(tid, mid) {
    team = teams.find(t => t.id === tid) || teams[0];
    mod = team?.modules.find(m => m.id === mid) || team?.modules[0];
  }
  async function load(tid, mid, last = false) {
    teams = await request(api);
    pick(tid, mid);
    if (last) mod = team.modules.at(-1);
    if (section === "work" && team) await loadWorks();
  }
  async function perform(id, fn) {
    if (busy) return;
    busy = id; error = note = "";
    draw();
    try { await fn(); }
    catch (e) { error = e.message || "连接失败，请重试。"; }
    finally { busy = ""; draw(); }
  }
  function open(refreshState = false) {
    if (mode || busy) return;
    // Tab navigation already refreshes /api/state in app.js. The in-page
    // refresh button must update both the team list and executor readiness.
    perform("reload", async () => {
      await Promise.all([load(team?.id, mod?.id), refreshState && host.refresh()]);
      if (section === "bench") loadStats();
      if (section === "rules") loadRules();
      if (section === "members") loadMstats();
    });
  }
  async function save(id, payload, success) {
    await perform(id, async () => {
      const r = await request(api, { team: team?.id, module: mod?.id, revision: team?.revision, ...payload });
      const mid = mod?.id;
      reset(); teams = null;
      note = success;
      await load(r.id, mid, payload.action === "addModule");
    });
  }
  async function readSessions() {
    sessionError = ""; sessions = [];
    await perform("sessions", async () => {
      try { sessions = await request(api + "?sessions=" + encodeURIComponent(team.project)); }
      catch (e) { sessionError = e.message; }
    });
  }
  function baseMember(role, name, delivery) {
    const r = roles[role];
    return { id: 0, role, name: name || (role === "custom" ? "" : r[0]), deliverable: delivery || r[1],
      prompt: name ? `负责${name}，交付${delivery}。如有分歧，请交由我确认。` : r[2],
      tool: "kiro", session: "", model: "", effort: "", per_task: 0, daily: 0 };
  }
  function startMember(a) {
    reset(); mode = "member"; member = a;
    source = a.session ? "existing" : "private";
    strategy = a.model ? "fixed" : "default"; typed = false;
  }

  function overview() {
    if (!team) return head("我的团队", "AI 团队", "") + `<div class="card ar-empty"><div><b>还没有 AI 团队</b><p>选一个项目文件夹、起个名字就建好；接第一件事时再按这件事招人。</p></div>${btn("create", "新建团队", "pri")}</div>`;
    if (section === "flow") return flowPage();
    if (section === "rules") return rulesPage();
    if (section === "work") return taskBoard();
    if (section === "members") return memberCards();
    if (section !== "modules") return bench();
    const members = mod.members;
    const rows = members.map(a => `<tr>
      <td>${person(a,a.deliverable)}</td><td>${toolOf(a)}</td>
      <td>${esc(model(a))}<small>${esc(a.effort || (a.model ? "固定模型" : "跟随工具或会话"))}</small></td>
      <td>${a.session ? `<span title="${esc(a.session)}">已绑定 · …${esc(a.session.slice(-6))}</span>` : "专属会话"}</td>
      <td>${ready(a.tool, team.project, a.model) ? pill("已配置","ok") : pill("待连接","wa")}</td>
      <td>${btn("watch:"+a.id,"看会话","link")} ${btn("member:"+a.id,"配置","link")} ${btn("copy:"+a.id,"复制","link")}</td></tr>`).join("");
    const toolbar = `<div class="tm-row">${select("module","当前模块",mod.id,team.modules.map(m => [m.id,m.name]))}<span>${members.length} 位成员</span></div>
      <div class="tm-row">${btn("renameModule","模块设置","link")}${btn("addModule","添加模块")}${btn("copyModule","复制模块配置")}${btn("member:0","招人","pri")}</div>`;
    const table = `<div class="tm-table"><table><thead><tr>${["成员与职责","AI 工具","模型","独立会话","状态","操作"].map(s => `<th>${s}</th>`).join("")}</tr></thead><tbody>${rows}</tbody></table>
      ${members.length ? "" : `<p>还没有成员。交活时会按那件事招人，也可以${btn("member:0","先招一位","link")}。</p>`}</div>`;
    return benchHead("members") + `<div class="tm-row wb-sub">${btn("section:members", "‹ 回到成员")}</div><div class="tm-line">${toolbar}</div>${table}` +
      (members.some(a => !ready(a.tool, team.project, a.model)) ? `<div>部分工具还没有连接到该项目。 <button class="b link" data-a="ktab:conn">管理连接</button></div>` : "");
  }

  function teamForm() {
    const info = box("团队信息", `<div class="tm-grid">${input("name","团队名称",draft.name)}</div>${pair("项目目录",team.project)}
      ${input("handoff","交接目录 · 可选",draft.handoff,2048,"已有文件夹的完整路径")}
      <small>只记录目录位置，不读取历史任务，也不授予成员目录权限。</small>`);
    return benchHead("set") + info + longBox() + gatesBox() + releaseCfgBox() + box("权限与执行方式", choice("visible", "要求在 IDE 里实时看到过程", !!draft.visible, "开启后只生成交接指令，由你在 IDE 里发出；AgentRelay 不在后台派发，已排着的任务会停下等你改为手动。")) + foot("删除仅移除团队配置，保留原会话和文件。",btn("delete","删除团队","k-danger")+btn("cancel","取消")+btn("submit","保存设置","pri"));
  }
  // releaseCfgBox is the team's release program (P3): an absolute path to
  // a local executable and the environments it may release to. Saving
  // checks the file and records its SHA-256; AgentRelay never runs it here.
  function releaseCfgBox() {
    if (!rc) return box("发布执行程序", "<small>正在读取发布配置…</small>");
    const sv = rc.saved;
    const state = !sv ? "<small>还没有配置。没有配置时，「准备发布」只写明缺什么条件，不出计划。</small>" :
      sv.problem ? tip("现在不能调用：" + sv.problem + "重新保存后才能准备发布。", "warn") :
      pair("已记录", "SHA-256 " + sv.sha256.slice(0, 12) + "… · " + sv.size + " 字节 · " + when(sv.at));
    const rows = rc.envs.map((e, i) => `<div class="tm-row st-rc"><label class="st-w320">环境名称<input data-rf="env-${i}" value="${esc(e.name)}" maxlength="32" placeholder="例如 生产环境" autocomplete="off"></label>${btn("rcprod:" + i, e.production ? "✓ 生产环境" : "不是生产环境", e.production ? "pri" : "")}${btn("rcdel:" + i, "删除", "link")}</div>`).join("");
    return box("发布执行程序", `<small>合并、部署、验证和回滚都由这个本机程序完成，AgentRelay 只编排、核对和记录。每次调用前都会核对它的 SHA-256，文件变了就停下，要你重新保存。</small>
      <label>程序路径 · 绝对路径<input data-rf="program" value="${esc(rc.program)}" maxlength="1024" placeholder="例如 /Users/you/bin/release-tool" autocomplete="off"></label>${state}
      <div class="tm-line"><b>环境</b>${btn("rcadd", "添加环境", "link", rc.envs.length >= 8)}</div>${rows || "<small>至少要有一个环境。</small>"}
      <div class="tm-row"><small>保存时检查：文件存在、是普通文件、不是符号链接、可执行、别人不能改。</small>${btn("rcsave", "保存发布配置", "pri", !rc.program.trim() || !rc.envs.length)}</div>`);
  }
  async function loadRc() {
    const r = await wpost({ op: "release_config" });
    const c = r.config;
    rc = { program: c?.program || "", envs: (c?.envs?.length ? c.envs : [{ name: "生产环境", production: true }]).map(e => ({ ...e })), saved: c };
  }
  function moduleForm() {
    const copy = mode === "copyModule", edit = mode === "renameModule";
    return head(team.name,edit ? "模块设置" : copy ? "复制模块配置" : "添加模块","") +
      box("模块信息",input("module_name","模块名称",draft.module_name) + (copy ? tip("复制职责、工具、模型和预算。所有成员使用新的专属会话，不继承授权或对话记录。") : "")) +
      foot(edit && team.modules.length === 1 ? "团队至少保留一个模块。" : "", (edit && team.modules.length>1 ? btn("deleteModule","删除模块","k-danger") : "")+btn("cancel","取消")+btn("submit","保存模块","pri"));
  }

  function sessionList() {
    const list = sessions.map((s,i)=>{
      if (!(s.title+" "+s.id).toLowerCase().includes(query.toLowerCase())) return "";
      const lock = s.owner > 0 && s.owner !== member.id ? "已绑定其他成员" : s.block;
      return choice("bind:"+i,s.title||s.id,s.id===member.session,
        `…${s.id.slice(-6)} · ${s.model || "默认模型"} · ${new Date(s.updated).toLocaleString()} · ${lock || (s.ide ? "Kiro IDE 占着，派活时 AgentRelay 会接过来" : "空闲")}${s.parent ? " · 在上级文件夹 " + s.parent + " 打开" : ""}`,!!lock);
    }).join("");
    return list || `<small>${esc(sessionError || (busy === "sessions" ? "正在读取…" : "未找到匹配的会话，可以创建专属会话。"))}</small>`;
  }
  function sessionStep(a) {
    const selected = sessions.find(s=>s.id===a.session);
    const kiro = a.tool === "kiro";
    // 「AI 工具」 in two groups (第 6 版 02): the AI helpers, and the owner's
    // models by name. A name picks the model; one not configured fully is
    // greyed and opens its configuration; one that does not connect can be
    // picked, and the card says 待连接.
    const mine = cmodels().map(m => {
      const on = a.tool === "custom" && a.model === m.id;
      if (!m.complete) return `<button class="tm-choice tm-dim" data-a="kcm:${m.id === "auto" ? "tiers" : "edit:" + esc(m.id)}" title="${esc(m.name)}：没填接口地址或 API key，去配置后再用"><i></i><span class="tm-cname">⚠ ${esc(m.name)}<small>没配完整，点了去配置</small></span></button>`;
      return `<button class="tm-choice ${on ? "selected" : ""}" data-team="cm:${esc(m.id)}" aria-pressed="${on}" title="${esc(m.name)}" ${busy ? "disabled" : ""}><i></i><span class="tm-cname">${esc(m.name)}${m.ready ? "" : ` <em class="tm-cbad">连不上</em>`}<small>${esc(m.state)}</small></span></button>`;
    }).join("");
    const picked = a.tool === "custom" ? cmodel(a.model) : null;
    const tool = box("选择 AI 工具",`<small class="tm-gt">AI 助手</small>`+chips(Object.entries(tools).map(([k,name])=>choice("tool:"+k,name,a.tool===k)).join(""))+
      `<small class="tm-gt">你加的模型</small><div class="tm-options tm-cms">${mine}<button class="b link" data-a="kcm:add">＋ 添加自定义模型</button></div>`+
      (picked ? `<small>${esc(picked.name)}：${esc(picked.state)} · 专属会话，第一次派活时才建。要换模型就换名字。</small>` : "")+
      // A custom model has no IDE (第 4 版 07): the conflict and its two ways out.
      (a.tool === "custom" && team.ide_visible ? `<div class="tm-tip warn"><span>这个团队要求在 IDE 里实时看到过程，${esc(toolOf(a))}没有 IDE，这位成员接不了活。${btn("edit", "去团队设置关掉这项", "link")}或${btn("tool:kiro", "换成 Kiro", "link")}。</span></div>` : "")+
      (ready(a.tool, team.project, a.model) ? pill("已配置","ok") : tip(a.tool === "custom" ? "可以先保存，成员卡片标「待连接」。派活前要让这个模型连得上，并在「连接」里给它加上这个项目。" : "可先保存偏好。派发前需要在「连接」里配置此工具和项目。","warn")) +
      "<hr><b>会话来源</b>" + chips(choice("source:existing","绑定已有会话",source==="existing","",!kiro)+choice("source:private","创建专属会话",source==="private"))+
      (source === "private" ? tip(kiro ? "首次派发任务时创建独立会话。" : "此工具当前仅支持专属会话，首次派发时创建。") :
        `<div class="tm-line">${input("query","搜索会话名称或 ID",query,128)}${btn("sessions","刷新列表","link")}</div><div id="tm-sessions">${sessionList()}</div>
        <small>列出在项目里、或在包含项目的上级文件夹里打开的会话（主目录和系统目录除外），只读标题和状态。</small>`));
    return [tool, box("绑定预览",person(a,mod.name)+pair("项目目录",team.project)+
      pair("所选会话",source==="private"?"专属会话":selected?.title||a.session||"待选择")+
      (selected ? pair("会话当前模型",selected.model||"未知")+pair("思考强度",selected.effort||"默认") : "")+
      (selected?.parent ? pair("会话打开的文件夹","上级文件夹 "+selected.parent)+`<small>AgentRelay 在 ${esc(selected.parent)} 里续接这个会话，但只让它在项目目录里工作。</small>` : ""))+
      (selected?.ide ? tip("这个会话现在被 Kiro IDE 占着（打开过的对话 IDE 一直占着，关掉标签也不放）。绑定不动它；派活时 AgentRelay 等它空闲后从 IDE 接过来，做完你在 IDE 里关掉标签再打开就能看到。") : "")+
      tip("绑定时不抢占 IDE 会话。保存前会再次检查，状态无法确认时请稍后刷新。")];
  }
  function modelStep(a) {
    if (a.tool === "custom") {
      // The name already fixed the model: only the effort, by default the
      // model's own (「沿用 名字 的设置」).
      const m = cmodel(a.model) || {};
      const effs = (m.efforts || []);
      const html = (effs.length ? select("effort","思考强度",a.effort,[["","沿用 "+toolOf(a)+" 的设置"+(m.effort ? "（"+m.effort+"）" : "")],...effs.map(v=>[v,v])]) : tip("这个模型没有可选的思考强度。")) +
        tip("选了名字就定下了模型，要换模型就回上一步换名字。");
      return [box("思考强度",html),box("本次配置",person(a,toolOf(a))+pair("执行模型",toolOf(a))+pair("思考强度",customEffort(a)))];
    }
    const kiro = a.tool==="kiro";
    const picks = models().map(m=>[m.id,m.name||m.id]);
    const fixed = strategy==="fixed";
    if (!kiro) return toolModelStep(a,fixed);
    let html = choice("strategy:default",a.session ? "沿用会话模型" : "使用工具默认模型",!fixed,"跟随所选工具或会话的设置。") +
      choice("strategy:fixed","指定固定模型",fixed,"仅对这位成员生效。");
    if (fixed) {
      if (a.model && !picks.some(([id])=>id===a.model)) picks.unshift([a.model,a.model+" · 待核对"]);
      html += select("model","Kiro 当前账号可用模型",a.model,[["","请选择模型"],...picks]) +
        select("effort","思考强度",a.effort,[["","工具默认"],...(view.configured.kiro?.efforts||[]).map(v=>[v,v])]) +
        tip("强度选项来自 Kiro CLI，具体支持情况需由所选模型确认。");
      if (!models().length) html += tip("未获取到可用模型，请检查 Kiro 连接后刷新。","warn");
    }
    const refresh = view.configured.kiro ? `<button class="b link" data-a="req" data-req="${window.ARW.req({action:"settings",args:{refresh_models:String(view.configured.kiro.profile)}})}">刷新可用模型</button>` : "";
    return [box("如何选择模型？",html,refresh),box("本次配置",person(a,toolOf(a))+pair("执行模型",fixed ? a.model||"待选择" : model(a))+pair("思考强度",a.effort||"默认"))+
      tip("空闲时不调用模型。更换工具后需重新选择模型与强度。")];
  }
  // Claude Code and Codex: the models and efforts are the ones the CLI
  // lists; a model it does not list can be typed.
  async function loadModels(tool, again) {
    const was = toolLists[tool];
    if (was?.busy || was?.models.length && !again) return;
    toolLists[tool] = { models: was?.models || [], error: "", busy: true };
    let v;
    try { v = await request("/api/console/models?tool=" + tool + (again ? "&refresh=1" : "")); }
    catch (e) { v = { models: [], error: e.message }; }
    toolLists[tool] = { models: v.models.length ? v.models : was?.models || [], error: v.error || "", busy: false };
    // A model saved earlier that the CLI does not list is shown as typed.
    if (mode === "member" && member?.tool === tool && member.model && toolLists[tool].models.length && !picked(member)) typed = true;
    draw();
  }
  // What an effort means; one that is not here says what the CLI says.
  const effortNotes = { low: "想得少，最快也最省额度。", medium: "速度和深度折中，适合日常的活。", high: "想得更深，适合难一点的活，更慢也更费额度。",
    xhigh: "比 high 再深一档，更慢也更费额度。", max: "想得最深，留给最难的活，额度用得快。", ultra: "想得最深，还会自己把活拆给几个子任务，额度用得最快。",
    persistent: "会一直做下去，留给很长的任务；超过一次派活的时限照样会停。" };
  const picked = a => listOf(a.tool).find(m => a.model ? m.id === a.model : m.default);
  // The efforts to offer: the model's, or for a typed one every effort the
  // CLI lists; the saved one always stays in sight.
  const effortsOf = a => {
    const m = picked(a), seen = new Map();
    for (const e of m ? m.efforts || [] : listOf(a.tool).flatMap(x => x.efforts || [])) if (!seen.has(e.id)) seen.set(e.id, e);
    if (a.effort && !seen.has(a.effort)) seen.set(a.effort, { id: a.effort });
    return [...seen.values()];
  };
  const keepEffort = a => { const m = picked(a); if (m && a.effort && !(m.efforts || []).some(e => e.id === a.effort)) a.effort = ""; };
  function toolModelStep(a, fixed) {
    const name = tools[a.tool], l = toolLists[a.tool] || { models: [], error: "", busy: true };
    const d = l.models.find(m => m.default), m = !fixed || a.model ? picked(a) : null, reading = l.busy && !l.models.length;
    let html = choice("strategy:default","使用工具默认模型",!fixed,d ? "现在是 " + d.name + "。" : "跟随 " + name + " 自己的默认。") +
      choice("strategy:fixed","指定固定模型",fixed,"仅对这位成员生效。");
    if (reading) html += `<small role="status">正在向 ${name} 读取你账号能用的模型…</small>`;
    else {
      const byHand = typed || !l.models.length;
      if (fixed && l.models.length) html += select("model_pick",name + " 里你账号能用的模型",byHand ? "other:" : a.model,[["","请选择模型"],
        ...l.models.filter(x => x.id).map(x => [x.id, x.name === x.id ? x.id : x.name + "（" + x.id + "）"]),["other:","列表里没有，手动填模型 ID"]]);
      if (fixed && byHand) html += input("model","模型 ID",a.model,128,"例如 " + (l.models.find(x => x.id)?.id || (a.tool === "claude" ? "opus" : "gpt-…"))) + `<small>只检查写法；账号能不能用，派活时才知道。</small>`;
      else if (fixed && a.tool === "claude" && m && !m.id.startsWith("claude-")) html += `<small>「${esc(m.id)}」跟着 Claude Code 更新，总是这一档里最新的；要固定在某一版，选带完整 ID 的。</small>`;
      const es = effortsOf(a), e = es.find(x => x.id === a.effort);
      if (m && !es.length) html += tip("「" + m.name + "」不能调思考强度。");
      else if (es.length) html += select("effort","思考强度",a.effort,[["","默认" + (m?.default_effort ? "（" + m.default_effort + "）" : "")],...es.map(x => [x.id,x.id])]) +
        (e ? `<small>${esc(effortNotes[e.id] || e.description || "")}</small>` : "");
      if (l.error) html += tip(l.error,"warn");
    }
    if (a.tool === "claude" && (!fixed || m?.efforts?.length && !a.effort)) html += tip("这里的默认和你终端里的不一定一样：AgentRelay 不读 ~/.claude/settings.json 里的模型和思考强度，想一样就在这里选。");
    const again = `<button type="button" class="b link" data-team="models" ${l.busy ? "disabled" : ""}>${l.busy ? "正在读取…" : l.error ? "再试一次" : "刷新模型列表"}</button>`;
    return [box("如何选择模型？",html,again),box("本次配置",person(a,name)+pair("执行模型",fixed ? modelName(a)||"待选择" : d ? "默认（" + d.name + "）" : "工具默认模型")+pair("思考强度",a.effort||(m?.default_effort ? "默认（" + m.default_effort + "）" : "默认")))+
      tip("空闲时不调用模型。更换工具后需重新选择模型与强度。")];
  }
  function memberForm() {
    const a = member;
    const titles = ["角色与职责","工具与会话","模型与强度","权限与预算"];
    let left, right;
    if (!step) {
      left = box("这个成员负责什么？",`<div class="tm-grid">${input("name","成员名称",a.name)}${select("role","角色模板",a.role,Object.entries(roles).map(([k,r])=>[k,r[0]]))}</div>
        ${input("deliverable","交付物",a.deliverable,200)}<label>角色提示词<textarea rows="6" maxlength="4000" data-tf="prompt">${esc(a.prompt)}</textarea></label>
        <small>角色模板决定写入范围，提示词不能增加权限。</small>`);
      right = box(esc(mod.name)+" · "+mod.members.length+" 位成员",mod.members.map(m=>person(m,toolOf(m))).join("") || "这是模块的第一位成员。") + tip("仅在当前模块生效。复制成员时保留职责和偏好，使用新会话。");
    }
    if (step===1) [left,right]=sessionStep(a);
    if (step===2) [left,right]=modelStep(a);
    if (step===3) {
      const old = mod.members.find(v=>v.id===a.id);
      const changed = old && (a.tool!==old.tool || a.session!==old.session);
      left = box("工作目录与权限",pair("项目目录",team.project)+pair("权限模板",roles[a.role][0])+
        pair("已批准的输入材料","只读")+pair(roles[a.role][3],"可读写")+
        (a.role==="dev" ? pair("原始项目和验收报告","禁止写入") : pair("业务源码","禁止写入"))+
        tip("禁止访问生产凭据、直接推送和合并。保存配置不启动执行器；协作任务按这里的权限执行，不跟随「完全权限」。")+
        (changed ? tip("保存后解除原会话的绑定，保留历史和文件。新会话不继承授权。","warn"):""));
      right=box("成员预算 · "+unit(a.tool),`<div class="tm-grid">${input("per_task","单任务上限",a.per_task||"",10,"未设置") + input("daily","每日上限",a.daily||"",10,"未设置")}</div><small>填整数，留空表示未设置。更换工具会清空预算。</small>`)+
        box("保存前确认",person(a,toolOf(a))+pair("模型",model(a))+pair("思考强度",a.effort||"默认")+pair("会话",a.session ? "…"+a.session.slice(-6) : "专属会话"));
    }
    return head(team.name+"　/　"+mod.name+"　/　成员与会话",a.id ? "配置成员 · "+(mod.members.find(v=>v.id===a.id)?.name||"") : "添加成员",btn("cancel","返回成员列表"))+
      steps(titles)+`<div class="tm-split"><div>${left}</div><aside>${right}</aside></div>`+
      foot("保存配置不会向 AI 发送消息。",(a.id&&!step ? btn("remove","移除成员","k-danger"):"")+btn(step?"back":"cancel",step?"上一步":"取消")+
        (step===3 ? btn("submit",a.id?"保存设置":"添加成员","pri") : btn("next","下一步 · "+titles[step+1],"pri")));
  }

  // ---- 协作任务
  const workAPI = "/api/console/teams/work";
  const states = { draft: ["草稿", ""], review: ["待核对", "wa"], ready: ["自动开始", "ac"], running: ["执行中", "ac"], waiting: ["等待报告", "ac"],
    unclear: ["待核对", "wa"], pending: ["待处理", "wa"], paused: ["已暂停", "wa"], cancelled: ["已取消", ""], closed: ["已结束", "ok"] };
  const statePill = w => w.state === "ready" && manual(w) ? pill("待在 IDE 开始", "ac") : pill(states[w.state][0], states[w.state][1]);
  // A task left in 待核对 with no reason: the check did not finish (for
  // example AgentRelay stopped in between).
  const unfinished = "核对没有完成，可能是 AgentRelay 中途停过。请点「重新核对」，已发布的文件会核对后沿用。";
  // manual: a task carried by hand in the IDE, never started by AgentRelay:
  // its attempt's mode; before there is an attempt (a draft) the task's
  // choice (team_task.mode) and the team's 要求在 IDE 里实时看到过程,
  // which makes every new attempt manual.
  const manual = w => w.step.attempt ? w.step.attempt.mode === "manual" : w.mode === "manual" || !!team?.ide_visible;
  const nextStep = w => ({ draft: manual(w) ? "确认草稿后生成验收任务包和交接指令，由你在 IDE 里开始" : "确认草稿后生成验收任务包，AgentRelay 自动开始", review: w.reason || unfinished,
    ready: manual(w) ? "复制交接指令，在 IDE 里由验收成员开始" : w.reason || "成员的工具和会话可用时，AgentRelay 自动开始",
    running: "「" + w.step.member.name + "」正在做，做完自动收报告", unclear: w.reason || "执行结果不明，请到 IDE 里看看再决定",
    waiting: w.reason || "验收成员写好报告后，回填并核对", pending: pendingStep(w), paused: w.reason || "恢复前会重新核对",
    cancelled: "已取消，迟到的结果只记入历史", closed: "已结束" })[w.state];
  // pendingStep is the next step of a task waiting for the owner: what its
  // evidence says now (resultOf, as the detail's headline), with the
  // report's own conclusion after it and named as the report's (once, when
  // the headline is that conclusion). Without evidence to read it stays
  // neutral.
  const pendingStep = w => {
    const head = w.evidence ? resultOf(w).head : "查看验收结果";
    return !w.reason ? head : /^验收结论：/.test(head) && w.reason.startsWith(head) ? w.reason : head + "；原报告" + w.reason;
  };
  // listStep is the next step for the list: the first sentence (the whole
  // text is the cell's title and in the detail). A pending task shows only
  // what its evidence says, never the report's conclusion alone.
  const listStep = w => w.state === "unclear" ? "执行结果不明，请到 IDE 里看看再决定" : w.state === "pending" ? (w.evidence ? resultOf(w).head : "查看验收结果") :
    (nextStep(w) || "").replace(/^(.{12,}?[。；]).+$/, "$1");
  const needNext = w => ({ draft: "确认草稿后交给产品成员", review: w.reason || unfinished, waiting: w.reason || "回填报告", unclear: "执行结果不明，请到 IDE 里看看再决定",
    paused: w.reason || "恢复前会重新核对", cancelled: "已取消", closed: "已结束" })[w.state] ||
    ({ "等你审核": "审核设计稿：提出修改或批准", "等你体验": "体验研发交付的成品", "等你看结论": "看调研报告的结论：收下或反馈", "等你选下一步": "只读的回答交上来了：看结论，选下一步", "调研中": "调研成员在只读调研", "等调研开始": w.reason || "调研成员的工具和会话可用时自动开始", "待你发送": "复制交接指令，在 IDE 里发送", "设计中": "产品成员在出设计稿", "研发中": "研发成员在独立副本里实现",
      "等产品开始": w.reason || "产品成员的工具和会话可用时自动开始", "等研发开始": w.reason || "研发成员的工具和会话可用时自动开始",
      "等测试开始": w.reason || "质量成员的工具和会话可用时自动开始", "测试中": "质量成员在测试副本里测试", "测试有结论": "查看测试报告",
      "等你审核设计": "研发改动超出设计：交回产品或按设计重做",
      "修复中": "修复成员在隔离副本里修复", "复验中": "独立质量成员在复验受影响的检查项", "暂缓上线": w.assessment?.head || "查看评估：交研发处理或重新核对",
      "复验通过": "问题已修复：看还缺哪几项，再补验或结束需求", "需要补验": "安排补验缺条件的检查项", "需要决定": "补验或交研发处理", "等你决定": "选一个选项，写进验收要求", "评估完成": "建议上线：准备发布，生成发布计划",
      "待你授权": "核对发布计划，批准或暂不发布", "待你确认回滚": "核对回滚方案，确认回滚或人工接管", "发布中": "发布执行程序在执行已批准的计划",
      "已暂停": "核对现状后继续或人工接管", "待核对": "向发布执行程序查询上一个请求的结果", "待你重新确认": "程序确认上一个请求没执行：重新确认后再执行",
      "人工接管": "由你在发布平台处理并记录结果", "转人工接管": "回滚条件不满足：由你处理", "发布失败": "查看失败原因，处理后重新准备发布",
      "验证失败": "查看回滚方案，确认回滚或人工接管", "已上线": "已上线，本次授权已用完", "已回滚": "应用已恢复：交给团队重新核验",
      "计划已失效": w.release_void === "expired" ? "计划已过期：重新生成计划" : "主分支或环境变了：交给团队重新核验" })[w.label] || "";
  // relLabels are the list states a release owns: the release program
  // does the work, not the member of the last step.
  const relLabels = ["待你授权", "待你确认回滚", "发布中", "已暂停", "待核对", "待你重新确认", "人工接管", "转人工接管", "发布失败", "验证失败", "已上线", "已合进 main", "已回滚", "计划已失效"];
  const clock = ms => ms ? new Date(ms).toLocaleString([], { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "—";
  const credits = r => r.used ? String(Math.round(r.used * 100) / 100) : r.state === "sent" ? "结束后统计" : "0";
  const shortV = v => /^[0-9a-f]{40}$/.test(v || "") ? v.slice(0, 7) : (v || "").replace(/^sha256:/, "摘要 ").slice(0, 14);
  const when = ms => new Date(ms).toLocaleString();
  const rid = () => (crypto.randomUUID ? crypto.randomUUID() : Date.now().toString(36) + Math.random().toString(36).slice(2, 12));
  const finput = (key, label, value, max = 200, hint = "") => `<label>${label}<input data-wf="${key}" value="${esc(value ?? "")}" maxlength="${max}" placeholder="${esc(hint)}" autocomplete="off"></label>`;
  const memberLine = a => toolOf(a) + " · " + memberModel(a) + " · " + (a.session ? "会话 …" + a.session.slice(-6) : "专属会话");
  // permBox is the reviewer's permissions: the package states them, and an
  // AgentRelay dispatch enforces what it can (the team's own rules).
  const permBox = (report, hand) => box("权限", pair("验收依据、送验单快照", "只读") + pair("验收报告", "只写这一份") +
    (report ? `<small>${esc(report)}</small>` : "") + pair("业务代码", "禁止修改") + pair("推送、合并、部署、上传、提权", "禁止") + pair("模型与预算", "按成员配置，不自动换") +
    `<small>${hand ? "手动交接：写在任务包里，由验收成员在 IDE 里遵守，AgentRelay 不能控制用量。" :
      "按团队配置执行，不跟随「完全权限」。AgentRelay 拦下报告以外的写文件和上面禁止的操作；测试等命令可以运行，命令里的改动拦不住，靠任务包约束。"}</small>`);
  const handoffWarn = () => !team.handoff ? `<div class="tm-tip warn" role="alert">还没有设置交接目录。协作任务要在项目之外的专用交接目录里读送验单、写任务包。 ${btn("edit","去团队设置","link")}</div>` :
    team.handoff_problem ? `<div class="tm-tip warn" role="alert">交接目录「${esc(team.handoff)}」不再符合要求：${esc(team.handoff_problem)}已暂停读写，原有文件不会搬动。 ${btn("edit","去团队设置","link")}</div>` : "";

  async function loadWorks() { works = (await request(workAPI + "?team=" + team.id)).map(w => ({ ...w, evidence: evidenceOf(w.evidence) })); }
  // evidenceOf makes a task's evidence safe to read: an empty table, a
  // saved one without some fields or an older report all come out with
  // arrays and numbers (never null).
  const evidenceOf = e => !e ? e : { ...e, checks: Array.isArray(e.checks) ? e.checks : [], gaps: Array.isArray(e.gaps) ? e.gaps : [],
    tested: e.tested || 0, total: e.total || 0, passed: e.passed || 0, failed: e.failed || 0, manual: e.manual || 0, omitted: e.omitted || 0,
    open: Array.isArray(e.open) ? e.open : [], ambiguous: Array.isArray(e.ambiguous) ? e.ambiguous : [], unplaced: e.unplaced || 0 };
  async function loadWork(id) {
    const w = await request(workAPI + "?team=" + team.id + "&task=" + id); w.evidence = evidenceOf(w.evidence);
    if (isNeed(w) && ["closed"].includes(w.state) || relLabels.includes(w.label)) w.retro = await request("/api/console/teams/retro?task=" + id).catch(() => null);
    work = w;
  }
  // retroBox (11-retro): a done need's retro — the numbers from the
  // records, where it got stuck, what went well, the proposals to accept.
  function retroBox(w) {
    const r = w.retro;
    if (!r) return "";
    const s = r.stats, a = s.avg;
    const cmp = (now, avg, unit) => { if (!a) return `<small class="tm-muted">第一次复盘，还没有平均可比</small>`; const d = Math.round((now - avg) * 10) / 10;
      return d > 0.05 ? `<small class="ar-worse">比平均多 ${d}${unit}</small>` : d < -0.05 ? `<small class="ar-better">比平均少 ${-d}${unit}</small>` : `<small class="tm-muted">和平均差不多</small>`; };
    const tile = (k, v, sub) => `<div class="card ar-rt"><small>${k}</small><b>${v}</b>${sub}</div>`;
    const tiles = `<div class="ar-rts">${tile("用时", s.hours + " 小时", cmp(s.hours, a?.hours, " 小时"))}${tile("返工", s.rework + " 轮", cmp(s.rework, a?.rework, " 轮"))}${tile("找你", s.asked + " 次", cmp(s.asked, a?.asked, " 次"))}${tile("额度", s.credits, cmp(s.credits, a?.credits, ""))}${tile("故障", s.failures + " 次", `<small class="tm-muted">派活 ${s.dispatches} 次</small>`)}</div>`;
    const max = Math.max(1, ...s.stages.map(x => x.hours));
    const stages = s.stages.length ? s.stages.map(x => `<div class="ar-rs"><b>${esc(x.name)}</b><span class="ar-rbar"><span class="ar-rfill rf${Math.max(1, Math.round(x.hours / max * 10))}"></span></span><span>${x.hours} 小时 · ${x.turns} 次</span></div>`).join("") : `<p class="tm-muted">没有派活记录。</p>`;
    const kindName = { rule: "新规矩", pref: "偏好", pit: "踩过的坑", fact: "项目知识" };
    const props = r.proposed.length ? r.proposed.map(m => `<div class="ar-mr"><div class="ar-mrt"><div><span class="pill">${m.team === 0 && m.kind === "rule" ? "升全局" : kindName[m.kind]}</span> ${esc(m.text)}</div></div><div class="ar-mra">${m.state === "proposed" ? btn("rprop:" + m.id + ":accept", "采纳", "pri") + btn("rprop:" + m.id + ":reject", "不要") : `<small class="tm-muted">${m.state === "active" ? "已采纳" : ""}</small>`}</div></div>`).join("") + `<small class="tm-muted">规矩要你确认才生效；采纳后在「技能与记忆」里随时能删。</small>` : `<p class="tm-muted">这次没有提议。</p>`;
    const note = r.state === "running" ? tip("产品成员正在写「卡在哪」和提议，写完会发到手机。") : r.error ? tip(r.error, r.state === "failed" ? "warn" : "") : "";
    return `<section class="ar-retro"><div class="tm-line"><h2>复盘 · ${esc(s.outcome)}</h2><small>${r.doc ? "已存到交接目录的 " + esc(r.doc) : ""}</small></div>${note}${tiles}
      <div class="tm-split"><div>${box("时间花在哪", `<small>成员干活的时间；从提出到做完一共 ${s.hours} 小时，其余是排队和等你。</small>` + stages)}${r.stuck ? box("卡在哪", `<p>${esc(r.stuck)}</p>`) : ""}</div>
      <aside>${box("它的提议", props)}${r.good.length ? box("做得好的", `<ul class="ar-good">${r.good.map(g => `<li>${esc(g)}</li>`).join("")}</ul>`) : ""}</aside></div></section>`;
  }
  const wpost = body => request(workAPI, { team: team.id, ...body });

  function workList() {
    if (!works) return `<p>${busy ? "正在读取协作任务…" : ""}</p>`;
    const rows = works.map(w => isNeed(w) ? `<tr><td><b>${esc(w.code)}</b> ${esc(w.title)}<small>需求 · ${w.step.kind === "develop" ? "研发第 " + w.step.round + " 轮" : w.step.kind === "acceptance" ? "测试第 " + w.step.round + " 轮" : w.step.kind === "fix" ? "修复第 " + w.step.round + " 轮" : w.step.kind === "recheck" ? "复验第 " + w.step.round + " 次" : (String(w.step.input_version || "").startsWith("plan-v") ? "方案第 " : "设计第 ") + w.step.round + " 版"}</small></td>
      <td>${esc(w.module_name || "已删除的模块")}</td><td>${needPill(w)}${w.mode === "manual" || team.ide_visible ? "<small>在 IDE 手动开始</small>" : ""}</td><td>${relLabels.includes(w.label) ? "发布执行程序<small>团队设置里配置的本机程序</small>" : esc(w.step.member.name) + "<small>" + esc(toolOf(w.step.member) || "") + "</small>"}</td>
      <td title="${esc(w.reason || "")}">${esc(needNext(w))}</td><td>${btn("workOpen:" + w.id, "查看", "link")}</td></tr>` : `<tr><td><b>${esc(w.code)}</b> ${esc(w.title)}<small>${esc(w.source)} · 第 ${w.round} 轮 · ${esc(shortV(w.version))}</small></td>
      <td>${esc(w.module_name || "已删除的模块")}</td><td>${statePill(w)}${w.mode === "manual" ? "<small>在 IDE 手动开始</small>" : ""}</td><td>${esc(w.step.member.name)}<small>${esc(toolOf(w.step.member) || "")}</small></td>
      <td title="${esc(nextStep(w))}">${esc(listStep(w))}</td><td>${btn("workOpen:" + w.id, "查看", "link")}</td></tr>`).join("");
    return handoffWarn() + `<div class="tm-table"><table><thead><tr>${["任务", "模块", "当前状态", "负责人", "下一步", "操作"].map(t => `<th>${t}</th>`).join("")}</tr></thead><tbody>${rows}</tbody></table>
      ${works.length ? "" : `<p>还没有协作任务。${btn("needNew", "交给 AI 团队", "link")}　${btn("verifyNew", "验证已有成果", "link")}</p>`}</div>` +
      tip(team.ide_visible ? "这个团队要求在 IDE 里实时看到过程：确认任务后只生成交接指令，复制到 IDE 里由你发出，再点「我已在 IDE 开始」；做完后回填报告。AgentRelay 不在后台派发，也不能控制用量。" :
        "确认任务后，AgentRelay 在验收成员的会话里自动开始，做完自动收报告；标着「在 IDE 手动开始」的任务由你在 IDE 里开始，做完后回填报告。只有一条可执行的新工作才调用模型；空闲、等待、暂停和额度用完时不调用。开不了时可以复制交接指令手动交接。");
  }

  function startIntake() {
    intake = { module: mod.id, file: "", preview: null, fields: null, request: rid(), dupe: null };
  }
  function previewFields(pv) {
    const n = pv.note;
    return { title: n.title || "", source: n.source || "", version: n.version || "", basis: n.basis || "", round: n.round || "",
      deliverables: (n.deliverables || []).join("\n"), member: pv.members[0]?.id || 0 };
  }
  function intakeProblem() {
    const f = intake.fields;
    if (!f) return "请先读取送验单。";
    if (!f.title.trim() || !f.source.trim() || !f.basis.trim()) return "请填写任务名称、工作项来源和验收依据。";
    if (!/^\d{1,3}$/.test(String(f.round)) || Number(f.round) < 1) return "请填写送验轮次（1–999）。";
    if (f.version.trim() && !/^[0-9a-fA-F]{40}$|^[0-9a-fA-F]{64}$/.test(f.version.trim())) return "送验版本请填写完整提交号（40 位），或留空改用送验单内容摘要。";
    if (!f.deliverables.split("\n").some(x => x.trim())) return "请列出交付物，每行一项。";
    if (!f.member) return "这个模块还没有独立验收成员，请先在「成员与会话」里添加。";
    return "";
  }
  function newWork() {
    const pv = intake.preview, f = intake.fields;
    const mods = select("wmodule", "所属模块", intake.module, team.modules.map(m => [m.id, m.name]));
    const start = `<b>从哪一步开始？</b>` + choice("noop:need", "提出新需求", false, "后续版本提供", true) + choice("noop:spec", "按已批准的任务书研发", false, "后续版本提供", true) +
      choice("noop:accept", "接收已有送验单", true, "从指定版本开始独立验收，已有工作不会重做。");
    const file = `<div class="tm-line tm-file">${finput("file", "送验单 · 交接目录里的文件", intake.file, 512, "例如 v6/handoff.md")}${btn("wpreview", pv ? "重新读取" : "读取送验单", "", !team.handoff || !!team.handoff_problem)}</div>
      <small>交接目录：${esc(team.handoff || "未设置")}。只读取你填的这一个文件，原文件保持原状，不扫描目录里的其他文件。</small>`;
    let fields = "";
    if (pv) {
      const missing = pv.note.missing.length ? tip("送验单里没写：" + pv.note.missing.join("、") + "。请在下面补上并核对。", "warn") : "";
      const cut = (pv.note.warnings || []).map(w => tip(w, "warn")).join("");
      fields = box("核对送验内容", missing + cut + `<div class="tm-grid">${finput("title", "任务名称", f.title, 64)}${finput("source", "工作项来源", f.source, 120, "例如 PR #1329")}</div>
        ${finput("version", "送验版本 · 完整提交号", f.version, 64, "留空则用送验单内容摘要")}<small>${esc(pv.version_tip || "")}</small>
        <div class="tm-grid">${finput("basis", "验收依据及版本", f.basis, 200, "例如 已批准的设计稿 v3")}${finput("round", "轮次", f.round, 3)}</div>
        <label>交付物 · 每行一项<textarea data-wf="deliverables" rows="4" maxlength="4200">${esc(f.deliverables)}</textarea></label>
        ${pv.members.length ? select("wmember", "独立验收成员", f.member, pv.members.map(a => [a.id, a.name + " · " + toolOf(a)])) :
          `<div class="tm-tip warn">这个模块还没有独立验收成员。 ${btn("section:members", "去成员与会话", "link")}</div>`}`);
    }
    const dupe = pv?.duplicate || intake.dupe;
    const checks = pv ? box("派发前核对", pv.checks.map(c => `<div class="tm-line tm-pair"><span>${c.ok ? "✓" : "!"} ${esc(c.label)}</span><b>${esc(c.text)}</b></div>`).join("") +
      pair("送验版本", f.version.trim() ? shortV(f.version.trim()) + (pv.local ? " · 本地已找到，远端待核对" : " · 版本待核对") : "送验单内容摘要") +
      (dupe ? `<div class="tm-tip warn">这个版本已经送验过：${esc(dupe.code)}（${esc(states[dupe.state][0])}）。 ${btn("workOpen:" + dupe.id, "打开原任务", "link")}</div>` : "")) : "";
    const member = pv && pv.members.find(a => a.id === Number(f.member));
    const next = box("接下来", (member ? person(member, "独立验收 · " + memberLine(member)) : "<small>选定验收成员后显示。</small>") +
      tip(team.ide_visible ? "确认后只创建这一件任务，在交接目录里生成验收任务包和交接指令。这个团队要求在 IDE 里实时看到过程：由你把指令发到验收成员的 IDE 会话，AgentRelay 不在后台派发。" :
        "确认后只创建这一件任务，在交接目录里生成验收任务包，并在验收成员的会话里自动开始（工具已连上、会话空闲时）。Kiro 的会话由 AgentRelay 从 IDE 接过来做，做完后在 IDE 里关掉标签再打开就能看到。") +
      `<small>验收成员先读验收依据、写检查清单，再看研发自测材料。做完后 AgentRelay 读取报告，核对任务、尝试、验收人和版本后转为待处理。</small>`);
    return head(team.name + "　/　协作任务", "新建协作任务", btn("workBack", "返回协作任务")) + handoffWarn() +
      `<div class="tm-split"><div>${box("任务来源", mods + pair("工作流程", team.ide_visible ? "独立验收 · 在 IDE 手动开始" : "独立验收 · 自动开始") + start + file)}${fields}</div><aside>${checks}${next}${permBox("")}</aside></div>` +
      near() + foot("只接收这一份送验单，其他历史文件保持原状。", btn("workBack", "取消") + btn("wdraft", "存为草稿", "", !pv || !!dupe) + btn("wcreate", "确认创建验收任务", "pri", !pv || !!dupe));
  }

  // handover is the copied instruction, the fallback when AgentRelay does
  // not start the task (and the only way for a hand-carried task).
  const handover = (w, primary) => `<label>交接指令 · 发给「${esc(w.step.member.name)}」<textarea id="tm-instruction" rows="9" readonly>${esc(w.instruction)}</textarea></label>
    <div class="tm-row">${btn("wcopy", "复制交接指令", primary ? "pri" : "")}${w.state === "ready" ? btn("wact:start", "我已在 IDE 开始") : ""}</div>
    <small>复制不等于已派发。请在 IDE 里打开验收成员的会话，粘贴后由你发出，再点「我已在 IDE 开始」。手动执行时 AgentRelay 不能控制用量。</small>`;
  // runBox is the latest dispatch: who, which session, when, the last
  // activity and what it used.
  function runBox(w) {
    const r = w.run, a = w.step.member;
    if (!r) return "";
    const st = { recorded: "正在准备", sent: "正在执行", ended: "已做完", not_sent: "没有发出去", unclear: "结果不明", stopped: "已停下" }[r.state] || r.state;
    return box("执行情况", pair("谁在做", a.name + "（" + toolOf({ tool: r.tool, model: a.model }) + " · " + memberModel({ ...a, tool: r.tool }) + "）") +
      `<div class="tm-line tm-pair"><span>在哪个会话</span><b title="${esc(r.session)}">${esc(r.session ? "…" + r.session.slice(-12) : "新的专属会话")}</b></div>` +
      (r.tool === "kiro" && r.folder ? pair("到哪里找", "在 Kiro IDE 里打开文件夹 " + r.folder + " 的窗口，在会话列表里找「…" + r.session.slice(-6) + "」") : "") +
      pair("开始时间", clock(r.started || r.created)) + pair("最后活动", clock(r.last || r.ended)) + (r.step ? pair("最近一步", r.step) : "") +
      pair("已用额度", credits(r) + (r.tool === "kiro" ? "" : " · " + toolOf({ tool: r.tool, model: a.model }) + " 的用量统计不到")) + pair("这次派发", st + (r.auto ? " · 自动重试" : "")), pill(st, r.state === "sent" ? "ac" : r.state === "ended" ? "ok" : "wa"));
  }
  // startText is when the attempt started: the run's start, or for an
  // attempt carried by hand the time the owner marked it started; when
  // neither is known it says so.
  function startText(w, hand) {
    const r = w.run, att = w.step.attempt;
    if (r?.started && (!att || r.attempt === att.id)) return dayText(r.started);
    if (hand && att?.marked) return dayText(att.marked) + " · 你标记的时间";
    if (hand && ["waiting", "unclear", "pending", "closed"].includes(w.state === "paused" ? w.paused_from : w.state)) return "无法确认 · 在 IDE 里手动执行";
    return "还没开始";
  }
  function workDetail() {
    const w = work, a = w.step.member, att = w.step.attempt, hand = manual(w);
    const pos = { review: 1, ready: 2, running: 3, waiting: 3, unclear: 3, pending: 4 };
    const at = pos[w.state === "paused" ? w.paused_from : w.state] ?? 1;
    const labels = ["接收送验单", "待核对", hand ? "待在 IDE 开始" : "自动开始", hand ? "等待报告" : "执行中", "待处理"];
    const done = w.state === "closed" ? 5 : w.state === "draft" ? 0 : at;
    const stepper = `<div class="tm-steps">${labels.map((l, i) => `<div class="${i < done ? "done" : i === done ? "current" : ""}"><i>${i < done ? "✓" : i + 1}</i>${l}</div>`).join("")}</div>`;
    const kiroRun = w.run && w.run.tool === "kiro";
    const ideHint = "在 IDE 里关掉这个会话的标签，再从会话列表打开，就能看到 AgentRelay 做的这一轮。";
    let todo = "";
    if (w.state === "draft") todo = `<p>草稿还没有生成任务包。${hand ? "确认后生成任务包和交接指令，由你在 IDE 里开始，AgentRelay 不在后台派发。" : "确认后生成任务包，AgentRelay 在验收成员的会话里自动开始。"}</p>` + btn("wact:confirm", hand ? "确认并生成交接指令" : "确认并生成任务包", "pri");
    if (w.state === "review") todo = tip(w.reason || unfinished, "warn") + btn("wact:recheck", "重新核对", "pri");
    if (w.state === "ready" && hand) todo = handover(w, true) + (w.mode === "manual" || team.ide_visible ? `<small>你选了在 IDE 里手动开始：AgentRelay 不在后台派发，也不能控制用量。做完后在下面回填报告。</small>` :
      `<small>这个任务创建于手动交接的版本。要让 AgentRelay 自动开始，点「换一次尝试」。</small>` + btn("wact:retry", "换一次尝试", "link"));
    if (w.state === "ready" && !hand) {
      todo = (w.reason ? tip(w.reason, "warn") + `<div class="tm-row">${btn("wact:dispatch", "再试一次", "pri")}${/成员配置|会话/.test(w.reason) ? btn("section:members", "去成员与会话", "link") : ""}${/连接/.test(w.reason) ? `<button class="b link" data-a="ktab:conn">去连接</button>` : ""}</div>` :
        `<p>正在自动开始：AgentRelay 核对验收成员的工具、会话和额度后，在「${esc(a.name)}」的会话里开始。</p>`) +
        `<details class="tm-fallback" ${fallbackOpen ? "open" : ""}><summary>开不了时：手动交接</summary>${handover(w, false)}</details>`;
    }
    if (w.state === "running") {
      const r = w.run || {};
      todo = `<p>「${esc(a.name)}」正在${kiroRun ? " Kiro 会话里" : ""}做这一步，做完后 AgentRelay 自动读取报告。</p>` +
        (kiroRun ? tip("AI 团队正在使用这个会话，先别在 IDE 里发消息：IDE 会拒收，面板上却像已发出。", "warn") : "") +
        (r.pause_after ? tip("已要求暂停：这一轮做完后停下。") : "") +
        `<div class="tm-row">${r.pause_after ? "" : btn("wact:pause", "暂停（这一轮做完后）")}${btn("wact:stop", "停止（立即中断）", "k-danger")}</div>` +
        (kiroRun ? `<small>停止后要接管：在 IDE 里关掉这个会话的标签，再从会话列表打开，就能接着做。</small>` : "");
    }
    if (w.state === "unclear") todo = tip(w.reason || "执行结果不明。", "warn") +
      `<div class="tm-row">${btn("wreport:file", "从任务目录读取报告", "pri")}${btn("wact:retry", "换一次尝试")}</div><small>报告应写到：${esc(w.report || "")}。AgentRelay 不会自己重发。</small>`;
    if (w.state === "waiting") {
      todo = (w.reason ? tip(w.reason, "warn") : "") + (w.instruction && (hand || !w.run || w.run.attempt !== att?.id) ? handover(w, false) + "<hr>" : "") +
        `<b>回填验收报告</b><small>报告应写到：${esc(w.report)}</small>
        <div class="tm-row">${btn("wreport:file", "从任务目录读取报告", "pri")}${btn("wact:retry", "换一次尝试", "link")}</div>
        <label>或粘贴报告内容<textarea data-wr="1" rows="6" maxlength="524288" placeholder="开头保留任务、步骤、尝试、验收人、送验版本和结论">${esc(reportText)}</textarea></label>
        ${btn("wreport:paste", "核对并回填粘贴的报告", "", !reportText.trim())}`;
    }
    const executed = (w.artifacts || []).some(f => f.kind === "report" && f.origin === "executed" && !f.late);
    if (w.state === "pending") todo = tip(w.reason || "验收报告已回填。", "warn") +
      `<small>报告：${esc(w.report || "见下方文件")}。${executed ? "AgentRelay 执行并核对了报告" + (kiroRun ? "；" + ideHint : "。") : "手动回填的报告没有可信的执行证据。"}报告只供你核对，不会自动推进或授权。</small>` +
      `<div class="tm-row">${btn("wact:close", "处理完了，结束任务", "pri")}</div>`;
    if (w.state === "paused") todo = tip(w.reason || "任务已暂停。", "warn") +
      (w.paused_from === "waiting" && hand ? `<small>暂停前已在 IDE 里开始的工作，AgentRelay 停不了，请你自己停下或接管。</small>` : "") +
      (w.run && w.run.state === "stopped" && kiroRun ? `<small>接管：${esc(ideHint)}接着做。${w.run.took_ide && !w.run.gave_back ? "如果 IDE 里发不出消息，回到 IDE 在这个会话里发一句话即可恢复。" : ""}</small>` : "") +
      `<div class="tm-row">${btn("wact:resume", "恢复", "pri")}</div><small>恢复前会重新核对验收成员、模型和交接目录${w.paused_from === "ready" ? (hand ? "，再回到「待在 IDE 开始」，由你在 IDE 里开始" : "，再自动开始一次") : ""}。</small>`;
    if (w.state === "cancelled") todo = `<p>任务已取消。之后送回的报告只记入历史。</p>` + (att ? btn("wreport:file", "把迟到的报告记入历史", "link") : "");
    if (w.state === "closed") todo = `<p>任务已结束。</p>`;
    const events = [...(w.events || [])].reverse();
    const shown = allLog ? events : events.slice(0, 3);
    const timeline = `<ol class="tm-log tm-dots">${shown.map((e, i) => `<li class="${i === 0 ? "now" : ""}"><b>${esc(e.text)}</b><time>${esc(when(e.at))}</time></li>`).join("")}</ol>`;
    const files = (w.artifacts || []).map(f => `<div class="tm-line tm-pair"><span>${esc({ source: "送验单快照", package: "验收任务包", report: "验收报告", material: "附件", evidence: "补验证据" }[f.kind])}${f.late ? " · 迟到" : ""}<small>${esc(f.path)}</small></span><b title="${esc(f.sha256)}">${esc(f.sha256.slice(0, 8))} · ${esc({ imported: "导入", generated: "生成", manual: w.state === "pending" && f.kind === "evidence" ? "手动提交" : "手动", executed: "AgentRelay 执行" }[f.origin])}</b></div>`).join("");
    const live = !["cancelled", "closed"].includes(w.state);
    const [label, tone] = showState(w);
    const r = w.run;
    const commit = w.source_kind === "commit";
    const infoBox = `<section><div class="tm-line"><h2>验收信息</h2></div>${person(a, toolOf(a) + " · " + memberModel(a))}<hr>` +
      pair("项目", projectName(team.project)) + pair(commit ? "本地版本" : "送验版本", shortV(w.version) + (commit ? "" : w.version_kind === "digest" ? " · 内容摘要" : w.version_check === "local" ? " · 本地已找到" : " · 待核对")) +
      (commit && w.branch ? pair("分支", w.branch) : "") + pair("执行方式", hand ? "在 IDE 手动开始" : "AgentRelay 自动执行") +
      pair("会话", r?.session ? "…" + r.session.slice(-6) : a.session ? "会话 …" + a.session.slice(-6) : "验收专属会话") +
      pair("开始时间", startText(w, hand)) + pair("本次用量", r ? (r.state === "sent" ? "结束后统计" : credits(r) + (r.tool === "kiro" ? " credits" : " · 统计不到")) : "—") +
      (r?.tool === "kiro" && r.folder ? `<small>到哪里找：在 Kiro IDE 里打开文件夹 ${esc(r.folder)} 的窗口，在会话列表里找「…${esc((r.session || "").slice(-6))}」</small>` : "") + `</section>`;
    const logBox = `<section><div class="tm-line"><h2>协作记录</h2>${events.length > 3 ? btn("alllog", allLog ? "收起" : "查看全部", "link") : ""}</div>${timeline}</section>`;
    const tipBox = w.state === "running" ? `<div class="tm-tip">${icon("info")}<b>请在这里或手机上查看实时进度</b><br>${r?.tool === "kiro" ? "Kiro IDE 不会实时同步。若要接管，请先停止，等会话释放后再打开。" : "做完后 AgentRelay 自动读取报告。"}</div>` :
      w.state === "pending" && suppItems(w).length && !supp ? `<div class="tm-tip">${icon("check")}<b>本轮已结束，等待你安排补验</b><br>只需在能实测的环境里核对：${esc(suppItems(w).map(c => c.item).join("、"))}，再把结果和截图交上来。</div>` : "";
    const report = showReport && w.evidence?.text ? box(w.evidence.changed ? "验收报告 · 现在的文件（收下后改过，不是验收结果）" : "验收报告", `<small>${esc(w.evidence.path || w.report || "")}</small><pre class="tm-pre">${esc(w.evidence.text)}</pre>`) : "";
    const material = `<details class="tm-adv tm-more" ${moreOpen ? "open" : ""}><summary><b>查看验收目标与原始材料</b>›</summary><div class="tm-advbody">` +
      box(commit ? "验收目标" : "验收依据", commit ? `<p class="tm-goaltext">${esc(w.goal)}</p>` + (w.snapshot ? `<small>版本副本：${esc(w.snapshot)}</small>` : "") : pair("验收依据", w.basis) + pair("工作项", w.source) + pair("轮次", "第 " + w.round + " 轮")) +
      box("交付物", (w.deliverables || []).map(d => `<div>· ${esc(d)}</div>`).join("")) + stepper + runBox(w) +
      box("谁负责", person(a, "独立验收 · " + memberLine(a)) + pair("模块", w.module_name || "已删除的模块") +
        (w.replaces ? `<div class="tm-line tm-pair"><span>重新送验</span><b>取代已取消的 ${btn("workOpen:" + w.replaces, "T-" + w.replaces, "link")}</b></div>` : "") +
        pair("尝试", att ? "A-" + att.id + "（第 " + att.n + " 次 · " + (hand ? "手动" : "自动开始") + "）" : "未生成") + pair("下一步", nextStep(w))) +
      permBox(w.report, hand) + box("文件", files || "<small>还没有文件。</small>") + `</div></details>`;
    const actions = (["review", "ready", "waiting"].includes(w.state) ? btn("wact:pause", "暂停") : "") + (live ? btn("wact:cancel", "取消任务", "k-danger") : "") + btn("wrefresh", "↻ 刷新") + btn("workBack", "返回任务列表");
    return `<header><div><small>AI 团队　/　${esc(team.name)}　/　协作任务　/　${esc(w.code)}</small><div class="tm-row"><h1>${esc(w.title)}</h1>${pill(label, tone)}</div></div><div class="tm-row">${actions}</div></header>` + handoffWarn() +
      `<div class="tm-split"><div>${bannerOf(w, todo)}${suppBox(w)}${evidenceBox(w)}${tipBox}${report}${material}</div><aside>${infoBox}${logBox}</aside></div>`;
  }

  async function workAct(id, kind, extra = {}) {
    await perform(id, async () => {
      try { await wpost({ op: "act", action: { task: work.id, revision: work.revision, kind, request: rid(), ...extra } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      if (kind === "report") reportText = "";
      note = { start: "已记为在 IDE 里开始（手动）。", report: "报告已核对并回填。", pause: work.state === "running" ? "这一轮做完后暂停。" : "任务已暂停。",
        resume: "任务已恢复。", cancel: "任务已取消。", close: "任务已结束。", stop: "正在停止这次执行…", dispatch: "已让 AgentRelay 再试一次。",
        retry: manual(work) ? "已换一次尝试，生成了新的任务包和交接指令。复制后在 IDE 里由你发出，复制不算已派发。" : "已换一次尝试，AgentRelay 会用新的任务包自动开始。",
        confirm: work.state === "review" ? "已确认草稿，核对还没有通过，见下方原因。" : manual(work) ? "已确认草稿，生成了任务包和交接指令。复制后在 IDE 里由你发出，复制不算已派发。" : "已确认草稿，正在生成任务包并自动开始。",
        recheck: "已重新核对。" }[kind] || "";
      if (kind === "resume" && work.state === "ready" && manual(work)) note = "任务已恢复，回到「待在 IDE 开始」。";
      if (work.state === "paused" && kind !== "pause" && kind !== "stop") note = "";
    });
  }

  // near is the feedback shown next to the controls of a work view.
  const near = () => error ? `<div role="alert" class="tm-tip warn">${esc(error)}${conflict ? " " + btn(mode === "workView" ? "wrefresh" : "reload", "重新加载", "link") : ""}</div>` :
    note ? `<div role="status" class="good">${esc(note)}</div>` : "";

  // ---- P2.3.1：创建团队、验证已有成果、验收详情
  const projectName = p => (view.configured.workspaces || []).find(w => (w.folders || []).some(f => f.path === p))?.name || (p || "").split("/").filter(Boolean).at(-1) || "";
  const home = () => view.configured.home || "";
  const tilde = p => { const h = home(); return h && p && (p === h || p.startsWith(h + "/")) ? "~" + p.slice(h.length) : p; };
  const icon = name => `<span class="tm-ico tm-ico-${name}" aria-hidden="true"></span>`;
  // 验证已有成果
  const dayText = ms => {
    if (!ms) return "";
    const d = new Date(ms), now = new Date(), t = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    const days = Math.round((new Date(now.toDateString()) - new Date(d.toDateString())) / 864e5);
    return days === 0 ? "今天 " + t : days === 1 ? "昨天 " + t : d.toLocaleDateString([], { month: "2-digit", day: "2-digit" }) + " " + t;
  };
  const vsteps = n => `<div class="tm-vsteps">${["选择成果", "确认验收"].map((l, i) => `<span class="${i + 1 === n ? "on" : i + 1 < n ? "done" : ""}"><i>${i + 1}</i>${l}</span>`).join("<em>›</em>")}</div>`;
  function startVerify() {
    verify = { step: 1, tab: "local", branch: "", list: null, sel: null, goal: "", files: [], shows: {}, dirtyOpen: false, request: rid(), info: null, member: 0, manual: null, pr: "" };
  }
  async function loadCommits() {
    const list = await wpost({ op: "commits", branch: verify.branch });
    verify.list = list; verify.branch = list.branch;
    if (!verify.sel || !list.commits.some(c => c.commit === verify.sel.commit)) verify.sel = list.commits[0] || null;
  }
  function verifyPick() {
    const v = verify, l = v.list;
    const tabs = [["local", "本地提交"], ["done", "已有交付"], ["note", "导入送验单"], ["pr", "PR 链接"]];
    let body = "";
    if (v.tab === "local") {
      if (!l) body = `<p class="tm-pad">${busy ? "正在读取本地提交…" : ""}</p>`;
      else if (!l.git || !l.commits.length) body = `<div class="tm-pad">${tip(l.problem || "没有可选的提交。", "warn")}<div class="tm-row">${btn("vtab:note", "改用导入送验单", "link")}${btn("vrefresh", "刷新版本", "link")}</div></div>`;
      else body = `<div class="tm-line tm-pad"><label class="tm-branch">${icon("branch")}<select data-tf="vbranch" aria-label="分支" ${busy ? "disabled" : ""}>${(l.branches.length ? l.branches : [""]).map(b => `<option value="${esc(b)}" ${b === v.branch ? "selected" : ""}>${esc(b || "（没有分支）")}</option>`).join("")}</select></label>${btn("vrefresh", "刷新版本 ↻", "link")}</div>
        <div class="tm-commits" role="radiogroup" aria-label="提交">${l.commits.map((c, i) => `<div class="tm-commit ${v.sel?.commit === c.commit ? "on" : ""}">
          <button type="button" class="tm-radio" role="radio" aria-checked="${v.sel?.commit === c.commit}" data-team="vsel:${i}" ${busy ? "disabled" : ""}><i></i><span><b>${esc(c.subject || "（没有说明）")}</b>${i === 0 ? `<em class="tm-new">最新</em>` : ""}<small>${esc(c.short)}　·　${esc(dayText(c.at))}</small></span></button>
          ${btn("vshow:" + i, v.shows[c.commit] ? "收起改动" : "查看改动", "link")}</div>
          ${v.shows[c.commit] ? `<pre class="tm-pre">${esc(v.shows[c.commit])}</pre>` : ""}`).join("")}</div>`;
    } else if (v.tab === "done") {
      const list = (works || []).filter(w => w.version_kind === "commit");
      body = `<div class="tm-pad">${list.length ? `<div class="tm-commits">${list.map(w => `<div class="tm-commit"><span><b>${esc(w.code)} · ${esc(w.title)}</b><small>${esc(shortV(w.version))}　·　${esc(states[w.state][0])}　·　${esc(w.source)}</small></span>
          <div class="tm-row">${btn("workOpen:" + w.id, "打开原任务", "link")}${w.source_kind === "commit" ? btn("vagain:" + w.id, "再验这个版本", "link") : ""}</div></div>`).join("")}</div>` :
        `<p>这个团队还没有交付记录。先从「本地提交」选一个版本。</p>`}
        <small>重新送验同一版本和同一个验收目标，会打开原来的任务，不会重复派发。</small></div>`;
    } else if (v.tab === "note") {
      body = `<div class="tm-pad"><p>读取交接目录里一份研发写好的送验单（.md），读出来后逐项核对，再交给独立验收。</p>
        <small>只读你选的这一个文件，原文件保持原状。读不准的地方会标出来，请你核对。</small><div class="tm-row">${btn("workNew", "导入送验单", "pri", !team.handoff || !!team.handoff_problem)}</div></div>`;
    } else {
      body = `<div class="tm-pad"><label>PR 链接<input data-vf="pr" value="${esc(v.pr)}" placeholder="例如 https://github.com/you/demo-app/pull/12" maxlength="512"></label>
        ${tip("AgentRelay 现在核实不了 PR：它不读远端仓库。请改选「本地提交」，只验本地版本。", "warn")}${btn("vtab:local", "改选本地提交", "link")}</div>`;
    }
    const dirty = v.tab === "local" && l?.git && v.sel ? (l.dirty_count ? `<div class="tm-tip warn tm-line"><span>本地还有 ${l.dirty_count} 个文件未提交。本次只验 ${esc(v.sel.short)}，不包含这 ${l.dirty_count} 个文件。</span>${btn("vdirty", v.dirtyOpen ? "收起" : "查看文件", "link")}</div>` +
      (v.dirtyOpen ? `<pre class="tm-pre">${esc(l.dirty.join("\n") + (l.dirty_count > l.dirty.length ? "\n…" : ""))}</pre>` : "") :
      tip("将使用所选提交的独立副本，保留当前工作区。只核对本地版本。")) : "";
    const files = v.files.map((f, i) => `<span class="tm-file-chip">${esc(f.name)}<button type="button" class="b link" data-team="vunfile:${i}" aria-label="去掉 ${esc(f.name)}">✕</button></span>`).join("");
    const goal = v.tab === "local" && l?.git && l.commits.length ? `<div class="tm-goal"><h2>想验收什么？</h2><div class="tm-area"><textarea data-vf="goal" rows="3" maxlength="2000" placeholder="例如：检查中文列名和空数据导出，确认在 Excel 中打开后没有乱码。">${esc(v.goal)}</textarea>
        <div class="tm-row tm-attach">${files}<label class="b link tm-upl">添加附件 📎<input type="file" data-up="material" multiple hidden ${busy ? "disabled" : ""}></label></div></div>
        <small>只读取你选的文件；图片、PDF、表格、文本或录屏，每个最多 8 MB。</small></div>` : "";
    const can = v.tab === "local" && v.sel && v.goal.trim();
    return `<header><div><small>AI 团队　/　${esc(team.name)}　/　协作任务</small><h1>验证已有成果</h1></div>${vsteps(1)}</header>` + handoffWarn() + near() +
      `<section class="tm-flush"><div class="tm-tabs tm-pad" role="tablist">${tabs.map(([k, t]) => `<button type="button" role="tab" aria-selected="${v.tab === k}" class="tm-tab ${v.tab === k ? "on" : ""}" data-team="vtab:${k}" ${busy ? "disabled" : ""}>${t}</button>`).join("")}</div>${body}</section>` +
      dirty + goal + foot("下一步核对验收人和执行方式，暂不调用 AI。", btn("workBack", "取消") + btn("vnext", "下一步 · 确认验收", "pri", !can || !team.handoff || !!team.handoff_problem));
  }
  function verifyConfirm() {
    const v = verify, info = v.info, c = v.sel;
    const a = info?.members.find(m => m.id === v.member);
    const st = info?.states.find(s => s.id === v.member) || {};
    const autoOff = info?.visible ? "你要求在 IDE 中实时查看过程，已关闭后台执行。" : st.auto_problem || "";
    const manual = v.manual || !!autoOff;
    const tool = a ? toolOf(a) : "";
    const exec = box("执行方式", `<div class="tm-choices">` +
      `<button type="button" class="tm-choice tm-big ${!manual ? "selected" : ""}" data-team="vmode:auto" aria-pressed="${!manual}" ${busy || autoOff ? "disabled" : ""}>${autoOff ? icon("lock") : "<i></i>"}<span>由 AgentRelay 自动开始<small>${esc(autoOff || `在手机与控制台查看进度，${tool} IDE 不会实时同步。`)}</small></span></button>` +
      `<button type="button" class="tm-choice tm-big ${manual ? "selected" : ""}" data-team="vmode:manual" aria-pressed="${manual}" ${busy ? "disabled" : ""}><i></i><span>在 ${esc(tool || "IDE")}${tool === "Kiro" ? " IDE" : ""} 手动开始<small>只生成指令，由你在 IDE 里发送并查看过程。</small></span></button></div>` +
      (manual ? `<div class="tm-tip"><b>${info?.visible ? "已按你的偏好选择手动交接，不会切换到后台。" : "手动交接：复制指令不算已派发。"}</b><br>生成或复制指令不消耗额度。外部执行的用量不受 AgentRelay 控制。</div>` :
        a?.tool === "kiro" ? `<div class="tm-tip warn"><b>开始后请勿在同一 IDE 会话里发消息，以免发送失败。</b><br>完成后请在 IDE 里关闭并重新打开会话标签，查看完整记录。</div>` : ""));
    const who = box("谁来验收", a ? `<div class="tm-person">${badge(a)}<div><b>${esc(a.name)}</b><small>${esc(tool + " · " + memberModel(a))}</small></div></div>
      ${info.members.length > 1 ? select("vmember", "换一位独立验收", v.member, info.members.map(m => [m.id, m.name + " · " + toolOf(m)])) : ""}<hr>
      ${pair("会话", a.session ? "会话 …" + a.session.slice(-6) : "验收专属会话")}${pair("当前状态", st.busy || "空闲")}${pair("进度查看", manual ? tool + (tool === "Kiro" ? " IDE" : "") : "手机与控制台")}
      ${st.busy ? tip(st.busy + "：这件任务会排在后面，等它做完再开始。", "warn") : ""}` :
      `<div class="tm-tip warn">这个模块还没有独立验收成员。 ${btn("members", "去成员与会话", "link")}</div>`, a ? btn("members", "更换", "link") : "");
    let budget = "";
    if (a && manual) budget = `<b>手动执行</b><small>请在 ${esc(tool)} 中查看实际用量。工具实际权限以 IDE 的设置为准。</small>`;
    else if (a && a.tool === "kiro") {
      const left = a.daily ? Math.max(0, a.daily - (st.today || 0)) : null;
      budget = `<b>启动前检查预算</b><small>${a.per_task ? "本次最多 " + a.per_task + " credits" : "没有设置单任务上限"}，${left === null ? "没有设置每日上限" : "今日剩余 " + Math.round(left * 100) / 100 + " credits"}。执行中可能超出预算，不会自动中止。</small>` +
        (left === 0 ? tip("今天的额度已经用完：任务会停在「自动开始」等你处理，不会调用模型。", "warn") : "");
    } else if (a) budget = `<b>用量</b><small>${esc(tool)} 的用量 AgentRelay 统计不到，按工具自己的额度计。</small>`;
    const perm = box("权限与用量", `<ul class="tm-perms"><li>${icon("doc")}读取所选版本，运行测试</li><li>${icon("check")}交付验收报告与证据</li><li>${icon("lock")}不授权改业务代码、推送或发布</li></ul><hr>${budget}`);
    const what = box("本次验收", `<div class="tm-vtitle">${icon("commit")}<b>${esc(c.subject || c.short)}</b></div>
      <div class="tm-line"><small>${esc(projectName(team.project))}　/　${esc(v.branch || "（游离提交）")}　/　${esc(c.short)}</small>${pill("仅本地", "")}</div><hr>
      <small>验收目标</small><p class="tm-goaltext">${esc(v.goal)}</p>${v.files.length ? `<small>附件：${esc(v.files.map(f => f.name).join("、"))}</small>` : ""}`, btn("vback", "更换版本", "link"));
    const ok = !!a;
    return `<header><div><small>AI 团队　/　${esc(team.name)}　/　协作任务</small><h1>确认验收</h1></div>${vsteps(2)}</header>` + near() +
      `<div class="tm-split"><div>${what}${exec}</div><aside>${who}${perm}</aside></div>` +
      foot(manual ? "下一步生成交接指令，仍需你在 IDE 里发送。" : `确认后立即在独立验收会话中执行${a?.tool === "kiro" ? "，将使用 Kiro 额度" : ""}。`,
        btn("vback", "上一步") + btn("vdraft", "存为草稿", "", !ok) + btn("vstart", manual ? "生成 IDE 交接指令" : "开始独立验收", "pri", !ok));
  }
  async function uploadFiles(input, task, request) {
    const files = [...input.files];
    input.value = "";
    if (!files.length) return [];
    const out = [];
    for (const f of files) {
      if (f.size > 8 << 20) throw new Error("「" + f.name + "」超过 8 MB，请换一个小一点的文件。");
      const data = await new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(String(r.result).split(",")[1] || ""); r.onerror = () => bad(new Error("读不出「" + f.name + "」。")); r.readAsDataURL(f); });
      const req = task ? rid() : request || verify.request;
      out.push(await request("/api/console/teams/upload", { team: team.id, task: task || 0, request: req, name: f.name, data }));
    }
    return out;
  }

  // 验收详情：结论、检查项与证据、补验
  const resultPill = c => pill(c.manual ? (c.result === "measured" ? "实测通过 · 手动" : "失败 · 手动") : ({ measured: "实测通过", simulated: "模拟通过", failed: "失败", unverified: "未验证", running: "执行中", pending: "待执行", unknown: "无法识别" })[c.result],
    ({ measured: "ok", failed: "bad", running: "ac", pending: "" })[c.result] ?? "wa");
  // accepted: w's evidence is an accepted report's table of checks.
  const accepted = w => !!w.evidence && !w.evidence.live && !!w.evidence.table;
  const gapsOf = w => accepted(w) ? w.evidence.gaps || [] : [];
  // failsOf is the failed checks listed in an accepted report (the
  // report's or handed in by hand); failCount counts the rows not listed
  // too.
  const failsOf = w => accepted(w) ? (w.evidence.checks || []).filter(c => c.result === "failed") : [];
  const failCount = w => accepted(w) ? Math.max(w.evidence.failed || 0, failsOf(w).length) : 0;
  const omittedOf = w => accepted(w) ? w.evidence.omitted || 0 : 0;
  // suppItems are the checks 安排补验 lists: the gaps the server says it
  // can take (open: never a name used by more than one row, nothing after
  // the report file changed).
  const suppItems = w => accepted(w) ? (w.evidence.checks || []).filter(c => !c.same && (w.evidence.open || []).includes(c.item)) : [];
  // changedOf: the accepted report's file was changed or is gone.
  const changedOf = w => !!w.evidence && !w.evidence.live && !!w.evidence.changed;
  const emptyOf = w => accepted(w) && !w.evidence.total;
  const showState = w => w.state === "pending" && changedOf(w) ? ["需要核对", "wa"] : w.state === "pending" && emptyOf(w) ? ["缺少证据", "wa"] : w.state === "pending" && failCount(w) ? [failCount(w) + " 项失败", "bad"] : w.state === "pending" && gapsOf(w).length ? ["需要补验", "wa"] : w.state === "ready" && manual(w) ? ["待在 IDE 开始", "ac"] : states[w.state];
  function evidenceBox(w) {
    const e = w.evidence;
    if (!e) return box("检查项与证据", `<small>${w.state === "running" ? "验收成员写进报告的检查项会显示在这里。" : "报告送回后在这里逐项列出：实测、模拟、失败和未验证分开显示。"}</small>`);
    // A report changed or gone after it was accepted: what is shown is the
    // file as it is now, never the acceptance's result.
    const changedTip = e.changed ? `<div class="tm-tip warn" role="alert">${esc(e.missing ? "报告文件在收下后被删掉或读不到了，AgentRelay 没有留原件副本，下面没有可核对的内容。请找回收下时的报告。" :
      "报告文件在收下后被改过。下面是现在文件里的内容，不是收下时的验收结果，不计入验收；AgentRelay 没有留原件副本，请核对。")}${e.unplaced ? esc("你手动提交的 " + e.unplaced + " 条补验记录都保留着，报告文件恢复成收下时的样子后重新计入。") : ""}</div>` : "";
    if (e.missing) return box("检查项与证据", changedTip);
    if (!e.table) return box("检查项与证据", changedTip +
      `<small>${e.changed ? "现在的文件里没有逐项证据。下面是现在文件的原文：" : "这份报告没有逐项证据（较早的报告格式），AgentRelay 不猜哪些通过了。下面是报告原文："}</small><pre class="tm-pre">${esc(e.text || "")}</pre>`);
    const rows = (e.checks || []).map(c => `<tr class="${c.result === "failed" ? "tm-fail" : ""}" ${c.result === "failed" ? `tabindex="-1"` : ""}><td>${esc(c.item)}</td><td>${resultPill(c)}</td><td class="${c.result === "measured" ? "" : c.result === "failed" ? "tm-badt" : "tm-warnt"}">${esc(c.raw && c.result === "unknown" ? "写的是「" + c.raw + "」。" : "")}${esc(c.record || "")}
      ${c.manual ? `<small>手动提交 · ${esc(clock(c.at))}${c.was ? " · 原报告：" + esc(({ simulated: "模拟通过", unverified: "未验证", unknown: "无法识别", running: "执行中", pending: "待执行" })[c.was] || c.was) : ""}${c.file ? " · 附件 " + esc(c.file.split("/").at(-1)) : ""}</small>` : ""}
      ${c.same && !e.changed && !["measured", "failed"].includes(c.result) ? `<small class="tm-warnt">报告里有不止一行叫这个名字，分不清是哪一行，不能按名称补验。</small>` : ""}</td></tr>`).join("");
    const unclear = !e.changed && (e.ambiguous.length || e.unplaced) ? `<div class="tm-pad"><div class="tm-tip warn" role="alert">${esc((e.ambiguous.length ? "「" + e.ambiguous.join("」「") + "」在报告里不止一行，分不清是哪一行，不能按名称补验，这几项仍算缺口；要补验，请让验收成员改成不同的名字后重新送验。" : "") +
      (e.unplaced ? "另有 " + e.unplaced + " 条手动补验记录对应的检查项在报告里不止一行，分不清是哪一行，没有计入（记录都保留着）。" : ""))}</div></div>` : "";
    return `<section class="tm-flush tm-ev"><div class="tm-line tm-pad"><h2>${e.changed ? "检查项与证据 · 现在的文件" : "检查项与证据"}</h2><span class="tm-count">完成检查 <b>${e.tested} / ${e.total}</b>　· 通过 <b>${e.passed ?? 0}</b>　· 失败 <b class="${e.failed ? "tm-badt" : ""}">${e.failed ?? 0}</b>${e.manual ? "　· 手动提交 " + e.manual + " 项" : ""}${e.live ? "　· 来自正在写的报告" : ""}</span></div>
      ${changedTip ? `<div class="tm-pad">${changedTip}</div>` : ""}${unclear}
      ${e.omitted ? `<div class="tm-pad"><div class="tm-tip warn" role="alert">证据不完整：报告里另有 ${e.omitted} 项没有在下面逐项列出（超过 50 项，或没写检查内容），已计入上面的数字，不能算验收通过。 ${btn("report", showReport ? "收起报告" : "查看报告原文", "link")}</div></div>` : ""}
      <div class="tm-table tm-bare"><table><thead><tr><th>检查内容</th><th>结果</th><th>验证记录</th></tr></thead><tbody>${rows || `<tr><td colspan="3">报告的检查项是空的，没有可核对的证据。</td></tr>`}</tbody></table></div></section>`;
  }
  // suppOf is what the owner entered for check item in 安排补验: no result
  // is chosen until the owner picks one.
  const suppOf = item => supp.items[item] || (supp.items[item] = { result: "", record: "", file: null });
  // suppTouched: the owner entered something for the check (a result, a
  // record or a file); a check left alone waits for a later 补验.
  const suppTouched = s => !!s && (!!s.result || !!s.record.trim() || !!s.file);
  // suppProblem is what a touched check still lacks, "" when it can be
  // handed in.
  const suppProblem = s => !suppTouched(s) ? "" : !s.result && !s.record.trim() ? "请选「实测通过」或「失败」，并写明怎么核对的、看到了什么。" :
    !s.result ? "请选「实测通过」或「失败」。" : !s.record.trim() ? "请写明怎么核对的、看到了什么。" : "";
  function suppBox(w) {
    if (!supp) return "";
    const e = w.evidence;
    const items = suppItems(w);
    const open = items.filter(c => suppProblem(supp.items[c.item])).length;
    return box("安排补验", `<small>只补这几项，原有 ${e.tested} 项检查结果保留。请用同一版本（${esc(shortV(w.version))}）核对。没填的项留到下次补验。</small>` + items.map((c, i) => {
      const s = suppOf(c.item);
      const problem = supp.tried ? suppProblem(s) : "";
      return `<div class="tm-suppitem${problem ? " tm-suppbad" : ""}"><b>${esc(c.item)}</b><small>报告里写的：${esc(c.record || ResultName(c.result))}</small>
        <div class="tm-options" role="group" aria-label="${esc(c.item)} 的补验结果">${choice("sres:" + i + ":measured", "实测通过", s.result === "measured")}${choice("sres:" + i + ":failed", "失败", s.result === "failed")}</div>
        <label>怎么核对的、看到了什么<textarea data-sf="${i}" rows="2" maxlength="500" placeholder="例如：在 Excel 16 打开导出的文件，6 个中文列名都正常">${esc(s.record)}</textarea></label>
        <div class="tm-row">${s.file ? `<span class="tm-file-chip">${esc(s.file.name)}<button type="button" class="b link" data-team="sunfile:${i}" aria-label="去掉截图">✕</button></span>` : ""}<label class="b link tm-upl">${s.file ? "换一张" : "上传检查截图"}<input type="file" data-up="evidence:${i}" hidden ${busy ? "disabled" : ""}></label></div>
        ${problem ? `<small class="tm-badt" role="alert">${esc(problem)}</small>` : ""}</div>`;
    }).join("") + `<div class="tm-tip">${icon("info")}本次不调用 AI，证据将标为手动提交。补验只记入证据，不代表批准上线。</div>` +
      (supp.tried && open ? `<div class="tm-tip warn" role="alert">有 ${open} 项还没填完整，见上面标红的提示；填好的内容都保留着，没有提交。</div>` : "") +
      `<div class="tm-row">${btn("scancel", "稍后处理")}${btn("ssubmit", "提交补验结果", "pri", !items.some(c => suppTouched(supp.items[c.item])))}</div>`);
  }
  const ResultName = r => ({ measured: "实测通过", simulated: "模拟通过", failed: "失败", unverified: "未验证", running: "执行中", pending: "待执行", unknown: "无法识别" })[r] || r;
  function bannerOf(w, todo) {
    const e = w.evidence, r = w.run || {}, a = w.step.member;
    if (w.state === "running") {
      const done = e?.checks?.filter(c => c.result === "measured" || c.result === "failed").length || 0;
      const head = r.step ? "正在" + r.step.replace(/^正在/, "") : "「" + a.name + "」正在做这一步";
      return `<section class="tm-banner ac">${icon("pulse")}<div><h2>${esc(head)}</h2><p>${e?.table ? `已完成 ${done} 项，共 ${e.total} 项。` : ""}做完后 AgentRelay 自动读取报告。</p>
        <div class="tm-row">${r.pause_after ? `<span class="pill">已要求本轮后暂停</span>` : btn("wact:pause", "本轮后暂停")}${btn("wact:stop", "立即停止", "k-danger")}<small>最后活动　${esc(dayText(r.last || r.started || r.created))}</small></div>
        ${near()}</div></section>`;
    }
    if (w.state === "pending") {
      // The evidence and the report's conclusion are two things: handing in
      // the missing checks never replaces 退回 or 需要产品决策. Green and
      // 处理完了 only when the table has checks, all of them passed and
      // listed, none is missing and the report passed; a failure comes
      // first (red), listed or not.
      const gaps = gapsOf(w), fails = failsOf(w), nf = failCount(w), open = suppItems(w).length;
      const { head: headText, tone, good, byHand, empty } = resultOf(w);
      if (changedOf(w)) {
        // The file is not the accepted one: say so, keep the accepted
        // conclusion, offer only to look at the file and to end the task.
        const said = (w.reason || "").replace(/（.*$/, "");
        const text = summaryOf(e).replace(/^报告文件在收下后被(改过|删掉或读不到了)，/, "") + (said ? "　收下报告时记录的" + said + "。" : "");
        return `<section class="tm-banner ${tone}">${icon("warn")}<div><h2>${esc(headText)}</h2><p>${esc(text)}</p>
          <div class="tm-row">${e.missing ? "" : btn("report", showReport ? "收起报告" : "查看现在的文件", "pri")}${btn("wact:close", "结束任务", "link")}</div>
          ${near()}</div></section>`;
      }
      let text = nf ? summaryOf(e).replace(/^\d+ 项失败，需处理。/, "") + (fails.length ? "　失败：" + fails.map(c => c.item).join("、") + "。" : "") : summaryOf(e);
      if (e && !e.table) text = "AgentRelay 不猜哪些通过了，报告原文在下面「检查项与证据」里。";
      else if (empty) text = "这份报告的「检查项与证据」是空的，AgentRelay 没有可核对的证据，不能算验收通过。请看报告原文；需要的话结束这件任务，让验收成员补上检查项后重新送验。";
      else if (!nf && !gaps.length && !good) text = (e?.note ? "原因：" + e.note + "。" : "") + (byHand ? "缺的检查已经补验（手动提交），原来的结论不变。" : "") + summaryOf(e);
      if (e?.verdict && !/^验收结论/.test(headText)) text += "　验收结论：" + e.verdict + "。";
      if (e?.note && (nf || good && byHand)) text += "　报告原来的说明：" + e.note;
      const actions = good ? btn("wact:close", "处理完了，结束任务", "pri") + btn("report", showReport ? "收起报告" : "查看报告") :
        nf ? (fails.length ? btn("evfail", "查看失败证据", "pri") : "") + (open ? btn("supp", "安排补验", "", !!supp) : "") + btn("report", showReport ? "收起报告" : "查看报告") + btn("wact:close", "已知失败，结束任务", "link") :
        open ? btn("supp", "安排补验", "pri", !!supp) + btn("report", showReport ? "收起报告" : "查看报告") + `<small>只补验缺失项，确认后才开始。</small>` + btn("wact:close", "不补了，结束任务", "link") :
        gaps.length ? btn("report", showReport ? "收起报告" : "查看报告", "pri") + btn("wact:close", "不补了，结束任务", "link") :
        btn("report", showReport ? "收起报告" : "查看报告", "pri") + btn("wact:close", "结束任务", "link");
      return `<section class="tm-banner ${tone}">${icon(tone === "ok" ? "check" : "warn")}<div><h2>${esc(headText)}</h2><p>${esc(text)}</p>
        <div class="tm-row">${actions}</div>
        ${near()}</div></section>`;
    }
    return box("需要我做什么", near() + todo, statePill(w));
  }
  // resultOf is how a pending task's accepted report reads now, the same
  // in the detail's headline and the list's 下一步: a report file changed
  // or gone after it was accepted first, then a failure, then
  // a gap, no evidence (no table, an empty one, rows not listed), and only
  // then the report's conclusion. The colour is the server's (the phone
  // card's rule): green only for a clean pass.
  function resultOf(w) {
    const e = w.evidence, gaps = gapsOf(w), nf = failCount(w), empty = emptyOf(w), omitted = omittedOf(w);
    if (changedOf(w)) {
      // The report file changed or is gone: that comes before anything the
      // file says now; never green.
      const level = e.level === 2 ? 2 : 1;
      return { head: e.missing ? "报告文件在收下后被删掉或读不到了，需要核对" : "报告文件在收下后被改过，需要核对", tone: ["ok", "wa", "bad"][level], good: false, byHand: false, empty: false };
    }
    const verdict = e?.verdict || (w.reason || "").replace(/^验收结论：/, "").replace(/（.*$/, "") || "见报告";
    const settled = accepted(w) && e.total > 0 && !nf && !gaps.length && !omitted;
    const byHand = settled && e.manual > 0;
    const good = settled && verdict === "通过" && (e.level ?? 0) === 0;
    const level = e && !e.live && e.level !== undefined ? e.level : nf || verdict === "退回" ? 2 : good ? 0 : 1;
    const tone = ["ok", "wa", "bad"][level] || "wa";
    const head = nf ? nf + " 项失败，需处理" : gaps.length ? e?.note || "还有 " + gaps.length + " 项需要补验" :
      empty ? "报告里没有检查项，需要补充有效证据" : e && !e.table ? "报告里没有逐项证据，请看报告原文" :
      omitted ? "证据不完整：还有 " + omitted + " 项没有逐项列出" : good ? (byHand ? "缺的检查已经补验（手动提交）" : e?.note || "验收结论：通过") :
      verdict === "需要产品决策" ? "验收结论：需要产品决策，等你决定" : "验收结论：" + verdict;
    return { head, tone, good, byHand, empty };
  }
  // summaryOf is the evidence's summary as AgentRelay writes it (the
  // phone's card uses the same words).
  function summaryOf(e) {
    if (!e) return "";
    if (!e.table && !e.changed) return "报告里没有逐项证据，请看报告原文。";
    return e.summary || "";
  }
  // ---- P2.3.2：交给 AI 团队（一句需求 → 设计稿 → 批准 → 研发接手）
  // need is the 交给 AI 团队 form; review the revise panel of a design
  // version, viewing the version shown (0: the latest), answers the
  // choices of a question, history the version record shown.
  let need = null, review = null, viewing = 0, answers = null, history = false;
  const isNeed = w => w?.source_kind === "need";
  const productsOf = m => (m?.members || []).filter(a => a.role === "product");
  const devOf = m => (m?.members || []).find(a => a.role === "dev");
  const fileURL = (w, f) => "/api/console/teams/file?team=" + team.id + "&task=" + w.id + "&path=" + encodeURIComponent(f);
  const needTone = w => ({ "等你审核": "wa", "等你体验": "wa", "等你看结论": "wa", "等你选下一步": "wa", "调研中": "ac", "等调研开始": "ac", "待你发送": "wa", "设计中": "ac", "研发中": "ac", "等产品开始": "ac", "等研发开始": "ac", "等你审核设计": "wa", "等测试开始": "ac", "测试中": "ac", "测试有结论": "wa", "等修复开始": "ac", "修复中": "ac", "等复验开始": "ac", "复验中": "ac", "复验有结论": "wa", "暂缓上线": "bad", "需要补验": "wa", "等你决定": "wa", "需要决定": "wa", "评估完成": "ok", "复验通过": "ok", "已结束": "ok", "待你授权": "wa", "待你确认回滚": "wa", "发布中": "ac", "已暂停": "wa", "待核对": "wa", "待你重新确认": "wa", "人工接管": "wa", "转人工接管": "wa", "发布失败": "bad", "验证失败": "bad", "已上线": "ok", "已回滚": "ok", "计划已失效": "wa" })[w.label] ?? (states[w.state] || ["", ""])[1];
  const needPill = w => pill(w.state === "pending" && curDesign(w)?.kind === "question" ? "等你回复" : w.label || states[w.state][0], needTone(w));
  const curDesign = w => (w.designs || []).at(-1);
  const stepOf = w => w.step.kind === "develop" ? "dev" : ["acceptance", "fix", "recheck"].includes(w.step.kind) ? "test" : "design";
  function startNeed() {
    const m = mod || team.modules[0];
    need = { module: m.id, member: productsOf(m)[0]?.id || 0, goal: "", files: [], request: rid(), pickMember: false };
  }
  function needNew() {
    const n = need, m = team.modules.find(x => x.id === n.module) || team.modules[0];
    const a = productsOf(m).find(x => x.id === n.member);
    const hand = !!team.ide_visible;
    const projects = [...new Set(teams.map(t => t.project))];
    const files = n.files.map((f, i) => `<span class="tm-file-chip">${esc(f.name)}<button type="button" class="b link" data-team="nunfile:${i}" aria-label="去掉 ${esc(f.name)}">✕</button></span>`).join("");
    const left = `<section><div class="tm-grid"><label>项目<select data-tf="nproject" ${busy ? "disabled" : ""}>${projects.map(p => `<option value="${esc(p)}" ${p === team.project ? "selected" : ""}>${esc(projectName(p))}</option>`).join("")}</select></label>
        <label>AI 团队<select data-tf="nteam" ${busy ? "disabled" : ""}>${teams.filter(t => t.project === team.project).map(t => `<option value="${t.id}" ${t.id === team.id ? "selected" : ""}>${esc(t.name)}</option>`).join("")}</select></label></div>
      ${team.modules.length > 1 ? select("nmodule", "模块", n.module, team.modules.map(x => [x.id, x.name])) : ""}
      <div class="tm-goal"><h2>想让团队完成什么？</h2><div class="tm-area"><textarea data-nf="goal" rows="5" maxlength="2000" placeholder="例如：在家庭账本里加一个邀请家人的入口，让家人也能一起记账。先给我看设计稿。">${esc(n.goal)}</textarea>
        <div class="tm-row tm-attach">${files}<label class="b link tm-upl">📎 添加图片或文件<input type="file" data-up="needfile" multiple hidden ${busy ? "disabled" : ""}></label></div></div></div>
      <div class="tm-checkline">${icon("check")}<b>先和我确认设计，批准后再研发</b></div></section>
      <section><div class="tm-line"><div><h2>已经有成品了？</h2><small>可以直接交给独立验收，跳过设计和研发。</small></div>${btn("verifyNew", "验证已有成果")}</div></section>`;
    const who = a ? `<div class="tm-person">${badge(a)}<div><b>${esc(a.name)}</b><small>${esc(toolOf(a) + " · " + memberModel(a))}${ready(a.tool, team.project, a.model) ? "" : " · 待连接"}</small></div></div>` :
      `<div class="tm-tip warn">这个模块还没有产品成员。 ${btn("members", "去成员与会话", "link")}</div>`;
    const pickList = n.pickMember && productsOf(m).length > 1 ? select("nmember", "换一位产品成员", n.member, productsOf(m).map(x => [x.id, x.name + " · " + toolOf(x)])) : "";
    const steps3 = `<ol class="tm-next">${["产品成员准备方案", "你审核静态设计稿", "研发成员按批准稿实现"].map((t, i) => `<li class="${i === 0 ? "on" : ""}"><i>${i + 1}</i>${t}</li>`).join("")}</ol>`;
    const right = `<aside><section><div class="tm-line"><h2>谁先接手</h2>${productsOf(m).length > 1 ? btn("npick", n.pickMember ? "收起" : "更换", "link") : btn("members", "更换", "link")}</div>${who}${pickList}<hr><b>接下来</b>${steps3}</section>
      <section><h2>当前设置</h2>${pair("工作范围", "只讨论需求、输出设计稿")}${pair("进度通知", hand ? "Kiro IDE（手动交接）" : "手机与控制台")}${pair("等待回复", "不调用模型")}
      ${a && !ready(a.tool, team.project, a.model) && !hand ? tip(toolOf(a) + " 还没有连接到这个项目。可以先交给产品成员，连上后自动开始；也可以去「连接」处理。", "warn") : ""}</section></aside>`;
    const ok = !!a && !!n.goal.trim() && !!team.handoff && !team.handoff_problem;
    return `<header><div><small>AI 团队　/　${esc(team.name)}　/　协作任务</small><h1>交给 AI 团队</h1></div></header>` + handoffWarn() + near() +
      `<div class="tm-split"><div>${left}</div>${right}</div>` +
      foot(hand ? "只生成交给产品成员的交接指令，由你在 IDE 里发送；不会改动项目代码。" : "发送后只启动产品成员，不会改动项目代码。",
        btn("workBack", "取消") + btn("ndraft", "存为草稿", "", !ok) + btn("nsend", hand ? "生成交接指令" : "交给产品成员", "pri", !ok));
  }
  // The design screens of a version, as on the page.
  function screensOf(w, d) {
    if (!d.screens?.length) return `<div class="tm-screens tm-empty"><small>${d.kind === "question" ? "产品成员先问了问题，还没有设计稿。" : "这一版只有文字方案，没有设计稿。"}</small></div>`;
    return `<div class="tm-screens">${d.screens.map(s => `<figure>${s.file && !s.problem ? `<a data-zoom href="${esc(fileURL(w, s.file))}" target="_blank" rel="noopener"><img src="${esc(fileURL(w, s.file))}" alt="${esc(s.n + " " + s.name)}" loading="lazy"></a>` :
      `<div class="tm-missing">${!s.file ? "这张设计稿没有图片文件（产品成员没有交出这张图）" : s.problem === "replaced" ? "这张图在交付后被替换了" : "这张图没有交付记录，无法核对"}</div>`}<figcaption><b>${esc(s.n)}</b>　${esc(s.name)}</figcaption></figure>`).join("")}</div>`;
  }
  // The screens a design version lists with no image file, and those whose file is not what was delivered.
  const noFile = bad => { const l = bad.filter(s => !s.file); return l.length ? l : null; };
  const changedFile = bad => { const l = bad.filter(s => s.file); return l.length ? l : null; };
  function designBox(w, d, old) {
    const meta = `<span class="pill ac">第 ${d.version} 版</span><small>${esc(d.member)}　·　${esc(dayText(d.at))}</small>`;
    const first = d.screens?.find(s => s.file && !s.problem);
    const bad = (d.screens || []).filter(s => !s.file || s.problem);
    return `<section class="tm-design"><div class="tm-line"><div class="tm-row"><h2>设计稿</h2>${meta}</div>${first ? `<a class="b link" data-zoom href="${esc(fileURL(w, first.file))}" target="_blank" rel="noopener">⤢ 查看原图</a>` : ""}</div>
      ${d.changed ? tip("设计报告在交付后改过或不见了，下面是现在文件里的内容，不能按它批准。", "warn") : ""}${noFile(bad) && !d.decision ? tip("设计稿「" + noFile(bad).map(s => s.name).join("」「") + "」没有图片文件：产品成员只在报告里写了名字，没有把图交出来，不能按这一版批准。请提出修改，让产品成员把图画好、存好后重新交一版。", "warn") : ""}${changedFile(bad) && !d.decision ? tip("设计稿「" + changedFile(bad).map(s => s.name).join("」「") + "」和交付时不一致（被替换或没有交付记录），不能按这一版批准。请提出修改，让产品成员重新交一版。", "warn") : ""}${old ? tip("这是第 " + d.version + " 版，已经有第 " + curDesign(w).version + " 版。旧版不能再批准。", "warn") : ""}${screensOf(w, d)}</section>`;
  }
  // A plan version (方案这一关): what to do, what not, the flow.
  function planBox(w, d, old) {
    const meta = `<span class="pill ac">第 ${d.version} 版</span><small>${esc(d.member)}　·　${esc(dayText(d.at))}</small>`;
    const sec = (t, items, empty) => `<h3>${t}</h3>${items?.length ? `<ul class="tm-points">${items.map(x => `<li>${esc(x)}</li>`).join("")}</ul>` : `<small>${empty}</small>`}`;
    return `<section class="tm-design tm-plan"><div class="tm-line"><div class="tm-row"><h2>产品方案</h2>${meta}</div>${d.path ? `<small title="${esc(d.path)}">方案报告 ${esc(d.path.split("/").pop())}</small>` : ""}</div>
      ${d.changed ? tip("方案报告在交付后改过或不见了，下面是现在文件里的内容，不能按它批准。", "warn") : ""}${old ? tip("这是第 " + d.version + " 版，已经有第 " + curDesign(w).version + " 版。旧版不能再批准。", "warn") : ""}
      ${sec("做什么", d.points, "没写方案要点。")}${sec("不做什么", d.excludes, "没写这次不做什么。")}${sec("交互流程", d.flow, "没写交互流程。")}</section>`;
  }
  const versionBox = (w, d, old) => d.kind === "plan" ? planBox(w, d, old) : designBox(w, d, old);
  const listBox = (title, items, action = "", check = false) => items?.length ? box(title, `<ul class="tm-points ${check ? "check" : ""}">${items.map(t => `<li>${esc(t)}</li>`).join("")}</ul>`, action) : "";
  const decisionText = dec => !dec ? "" : ({ approve: "已批准", revise: "已提出修改", answer: "已回答" })[dec.kind] + "　·　" + ({ console: "控制台", phone: "手机", lark: "飞书", dingtalk: "钉钉", auto: "设计稿关口关着，自动" })[dec.channel] + "　" + dayText(dec.at);
  function historyBox(w) {
    const rows = [...(w.designs || [])].reverse().map(d => `<div class="tm-line tm-pair"><span>第 ${d.version} 版 · ${d.kind === "question" ? "问题" : d.kind === "plan" ? "方案" : "设计稿 " + (d.screens?.length || 0) + " 张"}<small>${esc(d.member)} · ${esc(dayText(d.at))}${d.decision?.text ? " · " + esc(d.decision.text) : ""}</small></span>
      <b>${esc(decisionText(d.decision) || (d.version === curDesign(w).version ? "当前版本" : "—"))}</b>${d.version !== curDesign(w).version && (d.kind === "design" || d.kind === "plan") ? btn("nview:" + d.version, "看第 " + d.version + " 版", "link") : ""}</div>`).join("");
    return box("版本记录", rows || "<small>还没有交付的版本。</small>", btn("nhistory", "收起", "link"));
  }
  function needHandover(w, primary) {
    const who = stepOf(w) === "dev" ? "研发成员" : "产品成员";
    return `<label>交接指令 · 发给「${esc(w.step.member.name)}」<textarea id="tm-instruction" rows="8" readonly>${esc(w.instruction || "")}</textarea></label>
      <small>复制不等于已派发。请在 IDE 里打开${who}的会话，粘贴后由你发出，收到回复后再点「我已在 IDE 开始」。手动执行时，用量和停止由 IDE 管理。</small>`;
  }
  const approvedOf = w => (w.designs || []).find(d => d.decision?.kind === "approve");
  function materialBox(w) {
    const d = approvedOf(w);
    if (!d) return "";
    return box("已批准的材料", `<div class="tm-mats"><div>${icon("doc")}第 ${d.version} 版静态设计稿 · ${d.screens?.length || 0} 张</div><div>${icon("check")}验收要求 · ${d.checks?.length || 0} 项</div><div>${icon("lock")}研发范围与权限：只按第 ${d.version} 版开发，在独立副本里改，不推送、不合并、不发布</div></div>` +
      listBox("研发验收要点", d.checks, "", true).replace(/^<section>/, "<div>").replace(/<\/section>$/, "</div>"));
  }
  function memberBox(w, title) {
    const a = w.step.member, hand = manual(w), dev = stepOf(w) === "dev", test = stepOf(w) === "test";
    return box(title, person(a, toolOf(a) + " · " + memberModel(a)) + "<hr>" + pair("工作方式", hand ? "手动交接" : "自动执行") +
      pair("执行位置", hand ? toolOf(a) + (a.tool === "kiro" ? " IDE" : "") : dev ? "本地隔离副本" : test ? "测试副本（体验过的那一版）" : "交接目录里的设计文件夹") +
      (dev && w.snapshot ? `<small title="${esc(w.snapshot)}">独立副本：${esc(tilde(w.snapshot))}</small>` : "") +
      pair("开始时间", startText(w, hand)) + (w.run && !hand ? pair("需求累计用量", w.run.state === "sent" ? "结束后统计" : credits(w.run) + (w.run.tool === "kiro" ? " credits" : " · 统计不到")) : ""));
  }
  function timelineBox(w, title) {
    const events = [...(w.events || [])].reverse();
    const shown = allLog ? events : events.slice(0, 5);
    return `<section><div class="tm-line"><h2>${title}</h2><div class="tm-row">${btn("wrefresh", "刷新进度", "link")}${events.length > 5 ? btn("alllog", allLog ? "收起" : "查看全部", "link") : ""}</div></div>
      <ol class="tm-log tm-dots">${shown.map((e, i) => `<li class="${i === 0 ? "now" : ""}"><time>${esc(clock(e.at))}</time><b>${esc(e.text)}</b></li>`).join("")}</ol></section>`;
  }
  // 任务图 (team-v10 10b ②③): the need's steps, who does each and how far it
  // got (w.graph, from the server); a step opens its detail beside.
  let ntab = { task: 0, tab: "stage", node: "" };
  const NODE = { done: "做完", run: "在做", wait: "等你", todo: "待开始", bad: "出问题", skip: "跳过" };
  function needTabs(w) {
    if (!w.graph) return "";
    if (ntab.task !== w.id) ntab = { task: w.id, tab: "stage", node: "" };
    return `<div class="wb-tabs gr-tabs" role="tablist">${[["stage", w.delivered === "read" ? "结果" : "阶段"], ["graph", "任务图"], ["time", "时间线"]].map(([k, t]) => `<button type="button" role="tab" aria-selected="${ntab.tab === k}" class="wb-tab ${ntab.tab === k ? "on" : ""}" data-team="ntab:${k}">${t}</button>`).join("")}</div>`;
  }
  function graphNodeHTML(n, sel) {
    return `<button type="button" class="gr-nd ${n.state} ${sel ? "sel" : ""} ${n.side ? "side" : ""}" data-team="gnode:${n.key}" aria-pressed="${sel}"><span class="gr-st"><i></i>${NODE[n.state] || ""}${n.gate ? `<em>你看</em>` : ""}<small>${esc(n.who || "")}</small></span><b>${esc(n.name)}</b><span class="gr-ln">${esc(n.line || "")}</span></button>`;
  }
  function graphPage(w) {
    const g = w.graph, at = ntab.node || g.current;
    const main = g.nodes.filter(n => !n.side), fix = g.nodes.find(n => n.side);
    const done = i => ["done", "skip"].includes(main[i]?.state);
    const col = main.map((n, i) => {
      const row = n.key === "test" && fix ? `<div class="gr-row">${graphNodeHTML(n, at === n.key)}<div class="gr-loop"><small>${esc(g.loop[0])}</small><i class="gr-ar r"></i><i class="gr-ar l"></i><small>${esc(g.loop[1])}</small></div>${graphNodeHTML(fix, at === fix.key)}</div>` : graphNodeHTML(n, at === n.key);
      return row + (i < main.length - 1 ? `<i class="gr-vl ${done(i) ? "d" : ""}"></i>` : "");
    }).join("");
    const legend = Object.entries(NODE).map(([k, t]) => `<span><i class="gr-dot ${k}"></i>${t}</span>`).join("") + `<span><em class="gr-gate">你看</em>关口</span>`;
    const left = `<section><div class="tm-line"><h2>每一步谁做、做到哪</h2><small class="tm-muted">点一步看详情${fix ? "；回头修的那一圈画在旁边" : ""}</small></div><div class="gr-col">${col}</div><div class="gr-lg">${legend}</div></section>`;
    const n = g.nodes.find(x => x.key === at) || g.nodes[0], last = (n.steps || []).at(-1);
    const pills = { done: "ok", run: "blue", wait: "wa", bad: "bad" };
    const kv = (k, v) => v ? `<div class="gr-kv"><span>${k}</span><b>${v}</b></div>` : "";
    const credits = (n.steps || []).reduce((a, x) => a + (x.credits || 0), 0);
    const tool = allMembers().find(a => a.id === last?.member_id)?.tool;
    const detail = `<section><div class="tm-line"><h2>${esc(n.name)}${last && n.steps.length > 1 ? " · 第 " + n.steps.length + (["test", "fix"].includes(n.key) ? " 轮" : " 版") : ""}</h2><span class="pill ${pills[n.state] || ""}">${NODE[n.state] || ""}</span></div>` +
      kv(n.state === "run" ? "谁在做" : "谁做", esc(n.who || "")) + (last ? kv("开始", esc(clock(last.started)) + (n.state === "run" ? " · 已做 " + esc(ago(last.started) === "刚刚" ? "不到 1 分钟" : ago(last.started).replace(/前$/, "")) : "")) +
      (last.ended && n.state !== "run" ? kv("做完", esc(clock(last.ended))) : "") + kv("第几次", last.attempts > 1 ? "第 " + last.attempts + " 次" : "") +
      kv("用量", credits ? "这一步 " + (Math.round(credits * 100) / 100) + " " + unit(tool || "kiro") : "") + kv("现在在做", n.state === "run" ? esc(last.doing || "") : "") : kv("说明", esc(n.line || ""))) +
      (last?.member_id ? `<div class="tm-row gr-acts">${btn("watch:" + last.member_id, "看会话")}${n.state === "run" ? btn("watch:" + last.member_id, "插一句") : ""}</div>` : "") + `</section>`;
    const hist = (n.steps || []).length ? box(["test", "fix"].includes(n.key) ? "这一步的几轮" : "这一步的几版", `<ul class="gr-att">${n.steps.map((x, i) => `<li><span>第 ${["test", "fix"].includes(n.key) ? i + 1 : x.round} ${["test", "fix"].includes(n.key) ? "轮" : "版"}</span><div><b class="${x.state}">${esc(x.result)}</b><small>${esc(x.member)}${x.tool ? " · " + esc(x.tool) : ""}${x.ended ? " · " + esc(clock(x.ended)) : ""}</small></div></li>`).join("")}</ul>`) : "";
    return `<div class="tm-split"><div>${left}</div><aside>${detail}${hist}</aside></div>`;
  }
  function needDetail() {
    const w = work, d = curDesign(w), hand = manual(w), dev = stepOf(w) === "dev";
    const live = !["cancelled", "closed"].includes(w.state);
    const old = viewing && d && viewing !== d.version ? (w.designs || []).find(x => x.version === viewing) : null;
    if (talkable(w) && !tk.full && !pv?.view && !viewing) return talkDetail(w, live);
    if (talkable(w) && tk.full && !pv?.view) tk.back = true;
    const actions = (d && (w.designs || []).length > 1 ? btn("nhistory", history ? "收起版本记录" : "查看版本记录") : "") + (live ? btn("wact:cancel", "取消需求", "k-danger") : "") + btn("workBack", "返回任务列表");
    const headHTML = (tk.back && talkable(w) ? `<div class="tm-row tk-back">${btn("tkfull:0", "‹ 回到对话", "link")}</div>` : "") + `<header><div><small>AI 团队　/　${esc(team.name)}　/　协作任务　/　${esc(w.code)}</small><div class="tm-row"><h1>${esc(w.title)}</h1>${needPill(w)}</div></div><div class="tm-row">${actions}</div></header>` + handoffWarn() + retroBox(w) + needTabs(w);
    if (w.graph && ntab.tab === "graph") return headHTML + graphPage(w);
    if (w.graph && ntab.tab === "time") return headHTML + timelineBox(w, "时间线");
    const steps3 = (at) => `<ol class="tm-next">${["产品成员准备方案", "你审核静态设计稿", "研发成员按批准稿实现"].map((t, i) => `<li class="${i === at ? "on" : i < at ? "done" : ""}"><i>${i < at ? "✓" : i + 1}</i>${t}</li>`).join("")}</ol>`;
    const settings = box("当前设置", pair("工作范围", dev ? "按批准的设计开发" : "只讨论需求、输出设计稿") + pair("进度通知", hand ? toolOf(w.step.member) + " IDE（手动交接）" : "手机与控制台") + pair("等待回复", "不调用模型"));
    const ownerBox = (title, at) => `<section><h2>${title}</h2>${person(w.step.member, toolOf(w.step.member) + " · " + memberModel(w.step.member))}<hr><b>接下来</b>${steps3(at)}</section>`;
    const histHTML = history ? historyBox(w) : "";
    if (["acceptance", "fix", "recheck"].includes(w.step.kind) || w.need_flow === "solo" && w.assessment) { const t = (!rl?.eval && releaseDetail(w, headHTML)) || loopDetail(w, headHTML) || testDetail(w, headHTML); if (t) return t; }
    if (dev && (w.products || []).length && (w.state === "pending" || pv?.view)) return productDetail(w, headHTML);
    // An old version: read only.
    if (old) {
      return headHTML + near() + `<div class="tm-split"><div>${versionBox(w, old, true)}</div><aside>${old.kind === "plan" ? "" : listBox("方案要点", old.points)}${listBox("研发验收要点", old.checks, "", true)}
        <section><div class="tm-line"><b>${esc(decisionText(old.decision) || "未处理")}</b>${btn("nview:0", "看第 " + d.version + " 版", "link")}</div>${old.decision?.text ? `<small>你的意见：${esc(old.decision.text)}</small>` : ""}</section></aside></div>` + histHTML;
    }
    // The product member's questions.
    if (w.state === "pending" && !dev && d?.kind === "question") {
      answers = answers || Object.fromEntries(d.questions.map(q => [q.q, (q.options.find(o => o.recommended) || q.options[0]).label]));
      const qs = d.questions.map((q, qi) => `<h2>${esc(q.q)}</h2><div class="tm-radios" role="radiogroup">${q.options.map((o, oi) => `<button type="button" class="tm-radio2 ${answers[q.q] === o.label ? "on" : ""}" role="radio" aria-checked="${answers[q.q] === o.label}" data-team="nans:${qi}:${oi}" ${busy ? "disabled" : ""}><i></i><span><b>${esc(o.label)}${o.recommended ? `<em class="tm-rec">推荐</em>` : ""}</b><small>${esc(o.desc)}</small></span></button>`).join("")}</div>`).join("");
      const talk = `<section><div class="tm-line"><h2>需求讨论</h2><small>${esc(dayText(d.at))}</small></div><hr><small>你的需求</small><p class="tm-goaltext">${esc(w.goal)}</p>
        <div class="tm-person">${badge(w.step.member)}<div><b>${esc(w.step.member.name)}</b><small>准备设计前，需要确认${d.questions.length > 1 ? " " + d.questions.length + " 件事" : "一件事"}。</small></div></div>${qs}
        <input data-nf="extra" value="${esc(need?.extra || "")}" maxlength="1000" placeholder="补充其他要求（可选）"></section>`;
      return headHTML + `<div class="tm-split"><div>${talk}</div><aside>${ownerBox("当前负责人", 0)}${settings}</aside></div>` + near() + histHTML +
        foot("你的选择会写入验收要求。", btn("nanswer", "确认并继续设计", "pri"));
    }
    // A plan version waiting for the owner (方案要我看).
    if (w.state === "pending" && !dev && d?.kind === "plan") {
      const prev = (w.designs || []).find(x => x.version === d.version - 1);
      const changes = d.version > 1 && d.changes ? box("这次改了什么", `<p>${esc(d.changes)}</p>`, prev ? btn("nview:" + prev.version, "看第 " + prev.version + " 版", "link") : "") : "";
      if (review) {
        const panel = `<section><h2>提出修改</h2><label class="tm-area"><textarea data-nf="rtext" rows="5" maxlength="1000" placeholder="例如：这次先不做批量导出，只做单条分享。">${esc(review.text)}</textarea></label><small>意见发回产品成员，下一版方案仍由你审核。</small></section>`;
        return headHTML + `<div class="tm-split"><div>${planBox(w, d)}</div><aside>${listBox("研发验收要点", d.checks, "", true)}${panel}</aside></div>` + near() + histHTML +
          foot(`方案第 ${d.version} 版未批准，还不会画设计稿。`, btn("nrcancel", "取消") + btn("nrsend", "发送修改意见", "pri", !review.text.trim()));
      }
      const next = box("批准后交给", person(w.step.member, toolOf(w.step.member) + " · " + memberModel(w.step.member)) + `<small>按这个方案画静态设计稿。${team.gates?.design === false ? "设计稿关口关着：设计稿交上来后自动批准，交给研发。" : "设计稿仍由你审核，批准后才开发。"}</small>`);
      return headHTML + `<div class="tm-split"><div>${planBox(w, d)}</div><aside>${changes}${listBox("研发验收要点", d.checks, "", true)}${next}</aside></div>` + near() + histHTML +
        foot("批准后产品成员画设计稿，研发不会开始。", btn("nrevise", "提出修改") + btn("napprove", "批准方案", "pri", d.changed));
    }
    // A design version waiting for the owner.
    if (w.state === "pending" && !dev && d) {
      const prev = (w.designs || []).find(x => x.version === d.version - 1);
      const answered = prev?.decision?.kind === "revise" || prev?.decision?.kind === "answer" ? `<div class="tm-ok">${icon("check")}已回应你的第 ${prev.version} 版${prev.decision.kind === "answer" ? "回答" : "反馈"}</div>` : "";
      const changes = d.version > 1 && (d.changes || prev?.kind === "design") ? box("这次改了什么", `<p>${esc(d.changes || "产品成员没有写这一版改了什么。")}</p>${answered}`,
        prev?.kind === "design" ? btn("nview:" + prev.version, "看第 " + prev.version + " 版", "link") : "") :
        d.points?.length ? box("方案要点", `<ul class="tm-points">${d.points.map(t => `<li>${esc(t)}</li>`).join("")}</ul>${answered}`) : "";
      if (review) {
        const where = select("rscreen", "反馈位置", review.screen, [["", "整体"], ...(d.screens || []).map(s => [s.n, s.n + "　" + s.name])]);
        const panel = `<section><h2>提出修改</h2>${where}<label class="tm-area"><textarea data-nf="rtext" rows="5" maxlength="1000" placeholder="例如：请把权限说明放到生成链接按钮上方。">${esc(review.text)}</textarea></label><small>反馈发回产品成员，下一版仍由你审核。</small></section>`;
        return headHTML + `<div class="tm-split"><div>${designBox(w, d)}</div><aside>${listBox("方案要点", d.points)}${panel}</aside></div>` + near() + histHTML +
          foot(`第 ${d.version} 版未批准，研发尚未开始。`, btn("nrcancel", "取消") + btn("nrsend", "发送修改意见", "pri", !review.text.trim()));
      }
      const devA = w.next, devReady = devA && (hand || ready(devA.tool, team.project, devA.model));
      const handTo = devA ? box(hand ? "批准后手动交给" : "批准后自动交给", person(devA, toolOf(devA) + " · " + memberModel(devA)) +
        `<small>${hand ? "只生成交接指令。请到 " + toolOf(devA) + " IDE 中发送，系统不会启动后台会话。" : "使用隔离副本。手机和控制台可见进度，" + toolOf(devA) + " IDE 不实时同步。"}</small>` +
        (!devReady ? tip(toolOf(devA) + " 还没有连接到这个项目。批准后研发会停在「等研发开始」，连上后点「再试一次」。", "warn") : ""), hand ? `<span class="tm-link">仅限 IDE</span>` : btn("edit", "调整方式", "link")) :
        `<section><h2>批准后交给谁</h2><div class="tm-tip warn">这个模块还没有研发成员，批准前请先添加。 ${btn("members", "去成员与会话", "link")}</div></section>`;
      return headHTML + `<div class="tm-split"><div>${designBox(w, d)}</div><aside>${changes}${listBox("研发验收要点", d.checks, "", true)}${handTo}</aside></div>` + near() + histHTML +
        foot(`只批准按第 ${d.version} 版研发，不包含推送、合并或发布。`, btn("nrevise", "提出修改") + btn("napprove", hand ? "批准并生成指令" : "批准设计并开发", "pri", !devA || d.changed || (d.screens || []).some(s => !s.file || s.problem)));
    }
    // A step handed over by hand: waiting for the owner to send it.
    if (w.state === "ready" && hand) {
      const appr = approvedOf(w);
      const headText = dev ? `第 ${appr?.version || ""} 版已批准，等待你在 IDE 发送` : w.step.round > 1 ? `第 ${w.step.round} 版的交接指令已生成，等待你在 IDE 发送` : "需求已交给产品成员，等待你在 IDE 发送";
      const steps = `<ol class="tm-howto"><li><i>1</i><div><b>找到${dev ? "研发" : "产品"}成员的专属会话</b><small>在 ${esc(toolOf(w.step.member))} 中打开${esc(projectName(team.project))}，选择「${esc(projectName(team.project))} · ${esc(w.step.member.name)}」。</small></div></li>
        <li><i>2</i><div><b>粘贴并发送交接指令</b><small>${dev ? "只包含已批准的设计、验收要求与工作范围。" : "只包含你的需求和附件。"}</small></div></li>
        <li><i>3</i><div><b>收到${dev ? "研发" : "产品"}回复后再标记开始</b><small>确认消息已经送达，避免重复派发。</small></div></li></ol>`;
      const pre = need?.preview ? needHandover(w, false) : "";
      return headHTML + `<section class="tm-banner ac tm-wide">${icon("doc")}<div><h2>${esc(headText)}</h2><p>你选择了仅在 IDE 中工作。系统已准备好交接指令，未启动${dev ? "研发" : "产品"}会话。</p>${near()}</div><div class="tm-row">${btn("wcopy", "复制交接指令", "pri")}</div></section>` +
        `<div class="tm-split"><div><section><h2>如何在 IDE 开始</h2><hr>${steps}${pre}<div class="tm-line">${btn("npreview", need?.preview ? "收起指令" : "预览指令")}${btn("wact:start", "我已在 IDE 开始", "pri")}</div></section></div>
        <aside>${memberBox(w, dev ? "研发成员" : "产品成员")}${dev ? materialBox(w) : ""}</aside></div>` + histHTML +
        `<div class="tm-tip">${icon("info")}复制指令不会启动${dev ? "研发" : "设计"}。手动执行时，用量和停止操作由 IDE 管理。</div>`;
    }
    // Working (or about to start) in the background.
    if (["ready", "running"].includes(w.state)) {
      const appr = approvedOf(w), r = w.run || {};
      // 小改动、修问题、一个人干、调研整理 have no design (version 0).
      const rs = w.need_flow === "research", who = rs ? "调研" : "研发", ver = appr?.version ? `第 ${appr.version} 版` : "这件活";
      const headText = w.state === "ready" ? (w.reason ? (dev ? who + "还没有开始" : "产品成员还没有开始") : dev ? `${ver}已交给${who}，正在准备开始` : "已交给产品成员，正在准备开始") :
        dev ? `${ver}已交给${who}，${rs ? "正在调研" : "正在实现"}` : `产品成员正在准备第 ${w.step.round} 版方案`;
      const sub = w.state === "ready" && w.reason ? w.reason : rs ? "调研成员只读，交一份报告，完成后会通知你看结论。" : dev ? (appr?.version ? `研发成员已接收设计稿和 ${appr?.checks?.length || 0} 条验收要求，完成后会通知你体验。` : "研发成员按你的话直接改，完成后会通知你。") : "产品成员整理方案和设计稿，完成后会通知你审核。等你回复期间不调用模型。";
      const ctl = w.state === "running" ? `<div class="tm-row">${r.pause_after ? `<span class="pill">已要求本轮后暂停</span>` : btn("wact:pause", "本轮后暂停")}${btn("wact:stop", "立即停止", "k-danger")}</div>` :
        w.reason ? `<div class="tm-row">${btn("wact:dispatch", "再试一次", "pri")}${/成员配置|会话/.test(w.reason) ? btn("section:members", "去成员与会话", "link") : ""}${/连接/.test(w.reason) ? `<button class="b link" data-a="ktab:conn">去连接</button>` : ""}</div>` : "";
      return headHTML + `<section class="tm-banner ${w.state === "running" ? "ok" : w.reason ? "wa" : "ac"} tm-wide">${icon(w.state === "running" ? "check" : w.reason ? "warn" : "pulse")}<div><h2>${esc(headText)}</h2><p>${esc(sub)}</p>${near()}</div>${ctl}</section>` +
        `<div class="tm-split"><div>${timelineBox(w, dev ? "研发动态" : "设计动态")}</div><aside>${memberBox(w, dev ? "研发成员" : "产品成员")}${dev ? materialBox(w) : ""}</aside></div>` + histHTML +
        `<div class="tm-tip">${icon("info")}执行期间请在手机或控制台看进度。若要接管，请先停止，确认会话已释放后再回到 IDE。</div>`;
    }
    // The developer delivered: wait for the owner to try it (P2.3.3 after).
    if (w.state === "pending" && dev) {
      const del = w.delivery, e = w.evidence, appr = approvedOf(w);
      const changed = del ? (del.changed.length ? `<ul class="tm-points">${del.changed.map(c => `<li><code>${esc(c)}</code></li>`).join("")}${del.more ? `<li>还有 ${del.more} 个文件</li>` : ""}</ul>` : "<small>独立副本里没有改动。</small>") : "";
      const unfinished = /未完成/.test(w.reason || "");
      return headHTML + `<section class="tm-banner ${unfinished ? "wa" : "ok"} tm-wide">${icon(unfinished ? "warn" : "check")}<div><h2>${unfinished ? "研发没有做完" : `第 ${appr?.version} 版的研发已交付，等你体验`}</h2><p>${esc(w.reason || "")}${e?.summary ? "　自测：" + esc(e.summary) : ""}</p><div class="tm-row">${unfinished ? btn("wact:continue", `让研发继续做（第 ${w.step.round + 1} 轮）`, "pri") : ""}${btn("report", showReport ? "收起交付说明" : "查看交付说明", unfinished ? "" : "pri")}${btn("wact:close", "结束需求", "link")}</div>${near()}</div></section>` +
        `<div class="tm-split"><div>${box("改动的文件", (del ? `<small title="${esc(del.copy)}">独立副本：${esc(tilde(del.copy))}（从 ${esc(shortV(del.base))} 导出；项目工作区没有被改动）</small>` : "") + changed)}${evidenceBox(w)}${showReport && e?.text ? box("交付说明", `<pre class="tm-pre">${esc(e.text)}</pre>`) : ""}</div>
        <aside>${memberBox(w, w.need_flow === "research" ? "调研成员" : "研发成员")}${materialBox(w)}${timelineBox(w, "协作记录")}</aside></div>` + histHTML +
        `<div class="tm-tip">${icon("info")}不会自动送测，也没有推送、合并或发布。体验和交给测试在下一阶段提供。</div>`;
    }
    // Draft, check, waiting for a report, unclear, paused, cancelled, closed.
    let todo = "";
    if (w.state === "draft") todo = `<p>草稿还没有交给产品成员。</p>${btn("wact:confirm", hand ? "确认并生成交接指令" : "确认并交给产品成员", "pri")}`;
    if (w.state === "review") todo = tip(w.reason || unfinished, "warn") + btn("wact:recheck", "重新核对", "pri");
    if (w.state === "waiting" || w.state === "unclear") todo = (w.reason ? tip(w.reason, "warn") : "") + (hand && w.instruction ? needHandover(w, false) + `<div class="tm-row">${btn("wcopy", "复制交接指令")}</div><hr>` : "") +
      `<b>回填${dev ? "交付说明" : "设计报告"}</b><small>应写到：${esc(w.report || "")}</small>
      <div class="tm-row">${btn("wreport:file", "从任务目录读取", "pri")}${btn("wact:retry", "换一次尝试", "link")}</div>
      <label>或粘贴内容<textarea data-wr="1" rows="6" maxlength="524288" placeholder="开头保留任务、步骤、尝试、${dev ? "研发人" : "设计人"}、设计版本和结论">${esc(reportText)}</textarea></label>
      ${btn("wreport:paste", "核对并回填", "", !reportText.trim())}`;
    if (w.state === "paused") todo = tip(w.reason || "已暂停。", "warn") + `<div class="tm-row">${btn("wact:resume", "恢复", "pri")}</div><small>恢复前会重新核对成员、模型和交接目录。</small>`;
    if (w.state === "cancelled") todo = `<p>需求已取消。之后送回的结果只记入历史，原文件都保留。</p>`;
    if (w.state === "closed") todo = `<p>需求已结束。成果和全部记录都保留。</p>`;
    return headHTML + `<div class="tm-split"><div>${box("需要我做什么", near() + todo, needPill(w))}${d ? designBox(w, d) : `<section><h2>你的需求</h2><p class="tm-goaltext">${esc(w.goal)}</p></section>`}</div>
      <aside>${memberBox(w, dev ? "研发成员" : "产品成员")}${timelineBox(w, "协作记录")}</aside></div>` + histHTML;
  }
  // 成品预览与体验送测 (P2.3.3): the product page of a need's develop step
  // (成品第 n 版), the marks on its pictures (an overlay whose coordinates
  // are fractions of the picture, so they stay put at any zoom or width),
  // the comparison with the version before, and the test step after the
  // owner passes the experience. Nothing here calls a model.
  const dg = v => (v || "").replace(/^sha256:/, "").slice(0, 7);
  let pv = null; // { sel, tool, pending: [], text, send, view, overall }
  const pvOf = () => pv || (pv = { sel: -1, tool: "box", pending: [], text: "", send: false, view: 0, overall: "" });
  const latestProduct = w => (w.products || []).at(-1);
  const srcPill = s => `<span class="pill ${s === "真实运行" ? "ok" : s === "模拟" ? "wa" : s === "设计示意" ? "ac" : ""}">${esc(s || "未标明来源")}</span>`;
  const mediaWhy = m => ({ missing: "文件不见了", format: "浏览器放不了这个格式，请用 MP4 或 WebM", large: "超过 100 MB", replaced: "交付后被替换了", unrecorded: "没有交付记录，无法核对" })[m.problem] || "";
  const pics = p => (p.media || []).filter(m => m.kind === "image" && !m.problem);
  function shapeSVG(s, cls = "") {
    if (s.kind === "arrow") return `<line class="${cls}" x1="${s.x1}" y1="${s.y1}" x2="${s.x2}" y2="${s.y2}" vector-effect="non-scaling-stroke"/>`;
    return `<rect class="${cls}" x="${Math.min(s.x1, s.x2)}" y="${Math.min(s.y1, s.y2)}" width="${Math.abs(s.x2 - s.x1)}" height="${Math.abs(s.y2 - s.y1)}" vector-effect="non-scaling-stroke"/>`;
  }
  // The picture with its marks: saved ones numbered (HTML pins placed in %),
  // the ones being drawn, and an editable layer when edit is set.
  function markedPic(w, m, marks, pending, edit) {
    const pins = marks.map((k, i) => (k.shapes || []).map(s => shapeSVG(s, k.sent ? "sent" : "")).join("")).join("");
    const nums = marks.map((k, i) => { const s = (k.shapes || [])[0]; return s ? `<b class="tm-pin" data-x="${s.kind === "arrow" ? s.x2 : Math.min(s.x1, s.x2)}" data-y="${s.kind === "arrow" ? s.y2 : Math.min(s.y1, s.y2)}">${i + 1}</b>` : ""; }).join("");
    return `<div class="tm-mark ${edit ? "edit" : ""}" ${edit ? `data-mark="${esc(m.file)}"` : ""}><img src="${esc(fileURL(w, m.file))}" alt="${esc(m.n + " " + m.name)}" draggable="false">
      <svg viewBox="0 0 1 1" preserveAspectRatio="none" aria-hidden="true">${pins}${(pending || []).map(s => shapeSVG(s, "new")).join("")}<g class="tm-live"></g></svg>${nums}</div>`;
  }
  function mediaBox(w, p, edit) {
    const st = pvOf(), list = pics(p);
    if (st.sel < 0 || st.sel >= list.length) st.sel = Math.min(1, list.length - 1);
    const cur = list[st.sel];
    const thumbs = (p.media || []).map(m => {
      if (m.problem) return `<figure class="tm-thumb bad"><div class="tm-missing">${esc((m.kind === "video" ? "录屏" : "截图") + "：" + mediaWhy(m))}</div><figcaption>${esc(m.n + " " + m.name)}</figcaption></figure>`;
      if (m.kind === "video") return `<figure class="tm-thumb"><video src="${esc(fileURL(w, m.file))}" controls preload="metadata"></video><figcaption>${esc(m.n + " " + m.name)} ${srcPill(m.source)}</figcaption></figure>`;
      const i = list.indexOf(m);
      return `<figure class="tm-thumb ${i === st.sel ? "on" : ""}"><button type="button" class="tm-pick" data-team="pvsel:${i}" aria-label="看 ${esc(m.name)}"><img src="${esc(fileURL(w, m.file))}" alt="" loading="lazy"></button><figcaption>${esc(m.n + " " + m.name)} ${srcPill(m.source)}</figcaption></figure>`;
    }).join("");
    if (!(p.media || []).length) return box("截图与录屏", `<small>研发没有交截图或录屏。${p.samples ? "这一版是后端改动，看下面的请求与响应样例。" : "请看交付说明里的「怎么体验」。"}</small>`);
    const marks = cur ? (p.marks || []).filter(k => k.path === cur.file) : [];
    const tools = edit && cur ? `<div class="tm-row tm-tools" role="toolbar" aria-label="标注工具">${btn("pvtool:box", "▭ 框选", st.tool === "box" ? "pri" : "")}${btn("pvtool:arrow", "↗ 箭头", st.tool === "arrow" ? "pri" : "")}${btn("pvundo", "撤销", "", !st.pending.length)}${btn("pvclear", "清除", "", !st.pending.length && !marks.some(k => !k.sent))}<small>在图上拖动画框或箭头，标在哪，研发就看到哪。</small></div>` : "";
    return `<section class="tm-design"><div class="tm-line"><h2>截图与录屏</h2>${cur ? `<a class="b link" data-zoom href="${esc(fileURL(w, cur.file))}" target="_blank" rel="noopener">⤢ 查看原图</a>` : ""}</div>
      ${p.no_video ? `<div class="tm-tip warn" role="status">${esc(p.no_video)}</div>` : ""}${tools}
      ${cur ? `<div class="tm-stage">${markedPic(w, cur, marks, edit ? st.pending : [], edit)}<small>${esc(cur.n + " " + cur.name)} · ${esc(cur.source || "未标明来源")} · SHA-256 ${esc(dg(cur.sha256))}</small></div>` : ""}
      <div class="tm-thumbs">${thumbs}</div></section>`;
  }
  function tryBox(p) {
    if (!p.try) return p.samples ? box("请求与响应样例", `<small>纯后端改动：研发写下的可复核请求、响应和验证结果。</small><pre class="tm-pre">${esc(p.samples)}</pre>`) : "";
    const t = p.try;
    const rows = t.items.map(i => `<div class="tm-line tm-pair"><span>${i.ok ? icon("check") : icon("warn")}${esc(i.name)}<small>${esc(i.value || "—")}</small></span><b class="${i.ok ? "" : "tm-warnt"}">${esc(i.ok ? "已核对" : i.problem)}</b></div>`).join("");
    const short = t.items.filter(i => i.name !== "打开方式").map(i => esc(i.name) + " " + esc(i.value)).join(" · ");
    return box("在本机体验", (t.ready ? `<a class="b pri" href="${esc(t.open)}" target="_blank" rel="noopener noreferrer">打开测试实例</a><small>已核对：${short}</small><small>只打开这台 Mac 上已经在跑的测试实例（${esc(t.open)}）。AgentRelay 不安装、不切换账号、不连生产、不开放公网。</small>` : rows +
      `<button type="button" class="b" disabled>不能直接打开</button><small>缺：${esc(t.missing.join("、"))}。先看上面的截图${(p.media || []).some(m => m.kind === "video" && !m.problem) ? "或录屏" : ""}。AgentRelay 不会为了试用去安装、切换账号或连生产。</small>`), srcPill("真实运行").replace("真实运行", "受控试用"));
  }
  function selfBox(p) {
    const li = (c, warn) => `<li class="${warn ? "tm-warnt" : ""}">${esc(c.item)}<small>${esc(({ measured: "实测通过", failed: "失败", simulated: "模拟通过", unverified: "未验证", unknown: "无法识别", running: "执行中", pending: "待执行" })[c.result])}${c.record ? " · " + esc(c.record) : ""}</small></li>`;
    return box("研发自测", `<b>已实测 ${p.tested.length} 项</b><ul class="tm-points check">${p.tested.map(c => li(c, c.result === "failed")).join("") || "<li>没有</li>"}</ul>
      <b>尚未实测 ${p.untested.length} 项</b><ul class="tm-points">${p.untested.map(c => li(c, true)).join("") || "<li>没有</li>"}</ul><small>${work?.need_flow === "solo" ? "没有单独验收：尚未实测的项会在评估里列出来，不会被记成通过。" : "尚未实测的项会原样交给质量成员，不会被记成通过。"}</small>`);
  }
  function productHead(w, p, old, quiet) {
    const latest = latestProduct(w);
    return `<section class="tm-banner ${p.verdict === "已完成" && !p.changed ? "ok" : "wa"} tm-wide">${icon(p.verdict === "已完成" ? "check" : "warn")}<div><h2>${p.verdict === "超出设计" ? `成品第 ${p.n} 版超出了已批准的设计，等你决定` : p.verdict === "已完成" ? (old ? `成品第 ${p.n} 版（旧版）` : `成品第 ${p.n} 版已交付，等你体验`) : `成品第 ${p.n} 版没有做完`}</h2>
      <p>${p.design ? "按设计第 " + p.design + " 版" : "按「" + (FLOWS[work?.need_flow]?.name || "小改动") + "」，没有设计稿"}　·　交付人 ${esc(p.member)}　·　${esc(dayText(p.at))}${p.digest ? "　·　版本摘要 " + esc(dg(p.digest)) : ""}</p>
      ${p.changed ? `<div class="tm-tip warn" role="alert">研发副本在交付后改过（现在 ${esc(dg(p.now || ""))}），和你体验的不是同一版，不能按它送测。请反馈修改，让研发重新交一版。</div>` : ""}
      ${old ? `<div class="tm-tip warn">这是第 ${p.n} 版，已经有第 ${latest.n} 版。旧版的「通过体验，交给测试」已失效。 ${btn("pvview:0", "看第 " + latest.n + " 版", "link")}</div>` : ""}
      ${p.verdict === "超出设计" && p.note ? `<small>研发的说明：${esc(p.note)}</small>` : ""}${quiet ? "" : near()}</div><div class="tm-row">${btn("report", showReport ? "收起交付说明" : "查看交付说明")}${(w.products || []).length > 1 ? btn("pvhist", "版本记录", "link") : ""}</div></section>`;
  }
  function productHistory(w) {
    const rows = [...(w.products || [])].reverse().map(p => `<div class="tm-line tm-pair"><span>成品第 ${p.n} 版<small>${esc(p.member)} · ${esc(dayText(p.at))}${p.digest ? " · " + esc(dg(p.digest)) : ""} · ${(p.marks || []).filter(k => k.sent).length} 条反馈</small></span>
      <b>${esc(p.decision ? ({ revise: "已反馈修改", approve: "已通过体验", redesign: "已交回产品" })[p.decision.kind] + " · " + ({ console: "控制台", phone: "手机", lark: "飞书", dingtalk: "钉钉" })[p.decision.channel] + " " + dayText(p.decision.at) : p === latestProduct(w) ? "当前版本" : "—")}</b>${p !== latestProduct(w) ? btn("pvview:" + p.n, "看第 " + p.n + " 版", "link") : ""}</div>`).join("");
    return box("成品版本记录", rows);
  }
  // The version before with the owner's marks next to this one's same picture.
  function compareBox(w, prev, p) {
    const sent = (prev.marks || []).filter(k => k.sent);
    const files = [...new Set(sent.map(k => k.path))];
    const pairs = files.map(f => {
      const a = (prev.media || []).find(m => m.file === f), name = f.split("/").at(-1);
      const b = pics(p).find(m => m.file.split("/").at(-1) === name) || pics(p).find(m => m.n === a?.n);
      return `<div class="tm-compare"><figure>${a ? markedPic(w, a, sent.filter(k => k.path === f), [], false) : `<div class="tm-missing">找不到原图</div>`}<figcaption>第 ${prev.n} 版 · 你的标注</figcaption></figure>
        <figure>${b ? markedPic(w, b, [], [], false) : `<div class="tm-missing">这一版没有同一画面的截图</div>`}<figcaption>第 ${p.n} 版 · 同一画面</figcaption></figure></div>`;
    }).join("");
    return box(`修改前后对照：第 ${prev.n} 版 → 第 ${p.n} 版`, pairs || `<small>上一版的反馈没有在图上标注。</small>`);
  }
  function feedbackList(p, title, sentOnly) {
    const list = (p.marks || []).filter(k => !sentOnly || k.sent);
    if (!list.length) return "";
    return box(title, `<ol class="tm-points">${list.map((k, i) => `<li>${esc(k.text || "（只有标注）")}<small>${esc(k.path.split("/").at(-1))} · ${(k.shapes || []).map(s => (s.kind === "box" ? "框选" : "箭头") + " (" + s.x1.toFixed(2) + "," + s.y1.toFixed(2) + ")→(" + s.x2.toFixed(2) + "," + s.y2.toFixed(2) + ")").join("；")} · ${k.sent ? "已发给研发" : "未发送"}</small>${!k.sent && !sentOnly ? btn("pvdel:" + k.id, "删掉", "link") : ""}</li>`).join("")}</ol>`);
  }
  // ---- 任务详情页做成一段对话 (v28 18a): what you asked, the conclusion
  // of what was handed in, the choices of this step, then whatever you and
  // the butler said about it; at the bottom you add a sentence. The rest
  // (the table, the report, the screenshots, the graph, the timeline) is
  // folded or one click away (看改了什么 · 看稿 · 更多).
  let tk = { task: 0, full: false, back: false, open: {}, text: "", req: "" };
  const tkOf = w => { if (tk.task !== w.id) tk = { task: w.id, full: false, back: false, open: {}, text: "", req: rid() }; return tk; };
  const talkable = w => { if (!w || !isNeed(w) || !w.step) return false;
    if (w.delivered === "read" && (w.products || []).length) return w.state === "pending" || w.state === "closed";
    if (w.state !== "pending") return false;
    if (w.delivered === "code") return (w.products || []).length > 0 && !w.assessment;
    if (w.delivered === "design") { const d = curDesign(w); return !!d && d.kind !== "question" && !d.decision; }
    return false; };
  const tkTalk = () => bl?.team === team?.id && bl.v?.talk && bl.taskFor === work?.id ? bl.v.talk : { notes: [], recs: [] };
  const tkMe = (text, at) => `<div class="tk-me">${esc(text)}<small>你${at ? " · " + esc(clock(at)) : ""}</small></div>`;
  const tkMsg = (av0, who, meta, body, extra = "") => `<div class="tk-ms">${av0}<div><div class="tk-who"><b>${esc(who)}</b>${meta ? " · " + esc(meta) : ""}</div><div class="tk-bd">${body}</div>${extra}</div></div>`;
  const tkChip = (id, label, sub, cls = "", on = true) => `<button type="button" class="tk-ch ${cls}" ${on ? `data-team="${esc(id)}"` : "disabled"} ${busy && on ? "disabled" : ""}>${esc(label)}${sub ? ` <small>${esc(sub)}</small>` : ""}</button>`;
  const tkFold = (k, label, html) => ({ head: `<button type="button" class="tk-fl" data-team="tkopen:${k}" aria-expanded="${!!tk.open[k]}">${svg("chev")} ${esc(tk.open[k] ? "收起" : label)}</button>`, body: tk.open[k] ? `<div class="tk-fb">${html}</div>` : "" });
  // The delivery: who handed it in, its conclusion, its folds and choices.
  function tkDelivery(w, live) {
    const k = w.delivered, mem = w.step.member || {}, a = av({ role: mem.role || "dev" });
    if (k === "design") {
      const d = curDesign(w), n = (d.screens || []).length;
      const say = d.changes ? `<p><b>${d.version > 1 ? "这一版改了" : "出好了"}</b>：${esc(d.changes)}</p>` : `<p><b>${d.kind === "plan" ? "方案写好了" : "设计稿画好了"}</b>：${esc((d.points || []).slice(0, 2).join("；"))}</p>`;
      const meta = (d.kind === "plan" ? "方案第 " : "设计稿第 ") + d.version + " 版" + (n ? " · " + n + " 屏" : "");
      const chips = [tkChip("napprove", d.kind === "plan" ? "批准方案" : "批准", d.kind === "plan" ? "产品接着画稿" : "交给研发做", "p"), tkChip("tkfull:1", d.kind === "plan" ? "看方案" : "看稿", "")];
      if ((w.designs || []).length > 1) chips.push(tkChip("tkhist", "和上一版比", ""));
      return tkMsg(a, mem.name || "产品", meta, say + (d.note ? `<p class="tk-sub">${esc(d.note)}</p>` : "")) + `<div class="tk-chs">${live ? chips.join("") : ""}</div>`;
    }
    const p = latestProduct(w);
    if (k === "code") {
      const sum = (p.summary || []).filter(t => t), done = p.verdict === "已完成", failed = (p.tested || []).some(c => c.result === "failed");
      const files = (w.delivery?.changed || []).length + (w.delivery?.more || 0);
      const head0 = !done ? (p.verdict === "超出设计" ? "要改的超出了批准的设计" : "这一版没做完") : sum[0] || "做好了";
      const rest = done ? sum.slice(1, 3).join("；") : p.note || "";
      const test = `自测 ${(p.tested || []).filter(c => c.result === "measured").length} 条实测通过` + ((p.untested || []).length ? `，${p.untested.length} 条没实测` : "") + (failed ? "，有失败的" : "");
      const say = `<p><b>${esc(head0)}</b>${rest ? "：" + esc(rest) : ""}</p><p class="tk-sub">${esc(test)}${(p.cover || []).some(c => c.missing) ? "；验收要点有没对上的" : ""}。</p>`;
      const one = w.need_flow === "solo", hand = manual(w) || !!team.ide_visible;
      const chips = [];
      if (done && p.try?.ready) chips.push(`<a class="tk-ch p" href="${esc(p.try.open)}" target="_blank" rel="noopener noreferrer">去体验 <small>打开测试实例</small></a>`);
      if (done) chips.push(tkChip("pvpass", one ? "同意合进 main" : hand ? "通过，生成测试指令" : "通过，交给测试", one ? "没有单独验收" : "测的就是这一版", p.try?.ready ? "" : "p", !failed && !p.changed && !!p.digest));
      chips.push(tkChip("tkfull:1", done ? "看改了什么" : "看详情", done ? "截图、文件、自测" : "继续做或交回产品"));
      return tkMsg(a, p.member || mem.name || "研发", `成品第 ${p.n} 版${files ? " · 改了 " + files + " 个文件" : ""}`, say) + `<div class="tk-chs">${live ? chips.join("") : ""}</div>`;
    }
    // read: a research report, or a version that changed no file.
    const research = w.need_flow === "research";
    const doneL = (p.tested || []).filter(c => c.result === "measured" && !readBroken(c.item)).map(c => readClean(c.item));
    const notL = (p.untested || []).filter(c => !readBroken(c.item)).map(c => readClean(c.item));
    const lead = p.note || (p.summary || []).find(t => !/^没有改|^交付物/.test(t)) || "";
    const say = research ? `<p><b>结论</b>：${esc((p.summary || []).slice(0, 2).join("；") || lead || "见报告")}</p>` :
      `<p><b>${esc(doneL.join("、") || "交上来了")}${doneL.length ? "：做好了" : ""}</b>${lead ? "。" + esc(lead) : ""}</p>` + (notL.length ? `<p><b>${esc(notL.join("、"))}</b>：还没做，你先选一种做法。</p>` : "");
    const body = readBody(w.evidence?.text || ""), how = [...(p.how || []), ...[...(p.tested || []), ...(p.untested || [])].map(c => c.record).filter(Boolean)];
    const rows = (body.match(/^\s*\|/gm) || []).length;
    const f1 = tkFold("body", rows > 2 ? `看交出来的表（${Math.max(1, rows - 2)} 行）` : "看交出来的全文", `<div class="bt-md">${blMdFull(body || "（读不到正文，打开报告文件看。）")}</div>`);
    const f2 = how.length ? tkFold("how", "怎么得出的", `<ul class="tm-points">${how.map(t => `<li>${esc(t)}</li>`).join("")}</ul>`) : { head: "", body: "" };
    const meta = "只读，没改任何文件" + (w.took?.ended && w.took?.started ? " · " + Math.max(1, Math.round((w.took.ended - w.took.started) / 6e4)) + " 分钟" : "") + (w.took?.credits && blCost(w.took.credits).includes("%") ? " · " + blCost(w.took.credits) + " 额度" : "");
    const extra = `<div class="tk-fls">${f1.head}${f2.head}</div>${f1.body}${f2.body}`;
    // The choices: the ask's (one per way, then 就这样); chosen ones stay, greyed.
    const ask = w.asked, opts = ask?.options || [], ch = ask ? ask.choice : -1, open = live && ask?.state === "open";
    const subs = (p.choices || []).map(c => [c.desc && c.title.length <= 3 ? c.desc.split(/[，,]/)[0] : "", c.tag].filter(Boolean).join(" · "));
    let chips = opts.map((o, i) => { const last = i === opts.length - 1, sub = last ? (research ? "存进 docs/调研/" : "什么都不动") : subs[i] || "";
      return tkChip("rdpick:" + ask.id + ":" + i, last && research ? "收下报告" : o, sub, ch === i ? "done" : !open ? "off" : i === 0 ? "p" : "", open); });
    if (live && w.state === "pending" && !(p.choices || []).length) chips.push(tkChip("tkways", "让管家出几种做法", "读一遍报告，约 0.3% 额度", opts.length ? "" : "p"));
    if (live && w.state === "pending" && !opts.length) chips.push(research ? tkChip("pvpass", "收下报告", "存进 docs/调研/") : tkChip("wact:close", "就这样", "这件活结束"));
    const sys = w.state === "closed" ? `<div class="tk-sys">${ch >= 0 && opts[ch] ? `你选了「${esc(opts[ch])}」· ` : ""}${esc(w.code)} 这一步结束了，记录都留着</div>` : "";
    return tkMsg(a, p.member || mem.name, meta, say, extra) + `<div class="tk-chs">${chips.join("")}</div>` + sys;
  }
  // What was said about the task with the butler, oldest first.
  function tkThread() {
    const t = tkTalk(), cur = blCur(), items = [...t.notes.map(n => ({ at: n.at, n })), ...t.recs.map(r => ({ at: r.at, r }))].sort((x, y) => x.at - y.at);
    return items.map(({ n, r }) => {
      if (n) return tkMe(n.text, n.at) + (n.state === "thinking" ? blMsg(`<div class="bt-think" role="status"><span class="bt-dots" aria-hidden="true"><i></i><i></i><i></i></span>管家在想…</div>`) : blMsg(`<div class="bt-ans bt-md">${blMdFull(n.answer)}</div>`));
      const said = (r.goal || "").match(/^接着 T-\d+（[^）]*）：(.+)$/), me = said ? tkMe(said[1], r.at) : "";
      if (cur && cur.id === r.id) return me + (r.state === "thinking" ? blThinking(r) : blRecCard(r));
      if (r.plan?.flow === "answer") return me + blAnswer(r, false);
      const st = { accepted: "你照办了", manual: "你自己配的", dropped: "先不办了" }[r.state] || "";
      return me + blMsg(`<p>推荐按「${esc(FLOWS[r.chosen || r.plan?.flow]?.name || "")}」做${st ? " · " + st : ""}${r.task ? " " + btn("workOpen:" + r.task, "打开 T-" + r.task, "link") : ""}</p>`);
    }).join("");
  }
  function talkDetail(w, live) {
    tkOf(w);
    ensureButler();
    if (bl && bl.taskFor !== w.id) { bl.taskFor = w.id; loadButler(); }
    const more = `<details class="bt-more"><summary class="b">更多 ▾</summary><div class="bt-menu">${btn("tkgo:graph", "任务图", "link")}${btn("tkgo:time", "时间线", "link")}${btn("tkfull:1", w.delivered === "design" ? "看稿" : w.delivered === "code" ? "看改了什么" : "看交上来的原文", "link")}${btn("workBack", "返回任务列表", "link")}${live ? btn("wact:cancel", "取消这件活", "link k-danger") : ""}</div></details>`;
    const headHTML = `<header class="tk-h"><div><small>AI 团队　/　${esc(team.name)}　/　任务　/　${esc(w.code)}</small><div class="tm-row"><h1>${esc(w.title)}</h1>${needPill(w)}</div></div><div class="tm-row">${more}</div></header>` + handoffWarn();
    if (w.graph && ["graph", "time"].includes(ntab.tab) && ntab.task === w.id) return headHTML + `<div class="tm-row tk-back">${btn("tkgo:talk", "‹ 回到对话", "link")}</div>` + (ntab.tab === "graph" ? graphPage(w) : timelineBox(w, "时间线"));
    const t = tkTalk(), busyTalk = t.notes.some(n => n.state === "thinking") || t.recs.some(r => r.state === "thinking");
    const hint = w.delivered === "code" && w.state === "pending" ? "要改就直接说，交回研发出下一版；问问题（带「？」）管家来答。" : w.delivered === "design" ? "要改就直接说，交回产品出下一版；问问题（带「？」）管家来答。" : "发给管家：它接着这件活回你，要改做法就给你新的选项。";
    const comp = `<div class="tk-cmp"><div class="bt-in"><textarea data-tf="ttext" rows="2" maxlength="2000" placeholder="补充一句，或者问问它……" aria-label="补充一句" ${busyTalk || busy ? "disabled" : ""}>${esc(tk.text)}</textarea>
      <button type="button" class="b pri bt-send" data-team="tsay" aria-label="发出去" ${busyTalk || busy ? "disabled" : ""}>${busy === "tsay" ? "…" : svg("send")}</button></div><small>${esc(hint)}</small></div>`;
    return headHTML + `<div class="tk">${near()}<div class="tk-th">${tkMe(w.goal || w.title, w.created)}${tkDelivery(w, live)}${tkThread()}</div>${comp}</div>`;
  }
  async function tkSay() {
    const w = work, text = (tk.text || "").trim();
    if (!text) { error = "先写一句。"; return draw(); }
    await perform("tsay", async () => {
      const a = await request(api + "/butler", { op: "tsay", team: team.id, about: w.id, goal: text, request: tk.req });
      tk.text = ""; tk.req = rid();
      if (a.kind === "fb") { note = a.text; await loadWork(w.id); return; }
      await loadButler();
    });
  }
  // 只读的回答或梳理 (v27 17a-detail): what was handed in comes first. On
  // top what you decide (the ways to go on, the butler's ask), then the
  // answer itself (its table copyable), beside it what was done and not,
  // who did it, and how (folded). No 体验, nothing merged; empty blocks
  // (截图与录屏) are not drawn.
  const READ_DROP = /自测检查项|验收要点|怎么体验|如何体验|请求与响应|截图|录屏|试用|怎么得出|要你定|需要你决定/;
  function readBody(text) {
    const lines = String(text || "").replace(/\r\n?/g, "\n").split("\n"), out = [];
    let skip = true, fence = false;
    for (const l of lines) {
      if (/^\s*```/.test(l)) fence = !fence;
      const h = !fence && l.match(/^##\s+(.*)$/);
      if (h) { skip = READ_DROP.test(h[1]); if (!skip && !/改动摘要|^结论$|^正文$/.test(h[1].trim())) out.push("### " + h[1]); continue; }
      if (skip) continue;
      if (/^\s*[-*]\s*没有改(独立副本|任何文件)|^\s*[-*]\s*交付物是/.test(l)) continue;
      out.push(l);
    }
    return out.join("\n").trim();
  }
  const readClean = t => String(t || "").replace(/^(做到用户说的|回答用户问的)：/, "");
  const readBroken = t => /改坏|只读/.test(t);
  function productDetail(w, headHTML) {
    const st = pvOf(), latest = latestProduct(w);
    const p = st.view && st.view !== latest.n ? w.products.find(x => x.n === st.view) : latest;
    const old = p !== latest, live = !old && w.state === "pending";
    const prev = w.products.find(x => x.n === p.n - 1);
    const report = showReport && w.evidence?.text && !old ? box("交付说明", `<pre class="tm-pre">${esc(w.evidence.text)}</pre>`) : "";
    const summary = box(p.n > 1 ? "本版改动" : "改动摘要", `<ul class="tm-points">${(p.summary || []).map(t => `<li>${esc(t)}</li>`).join("") || "<li>研发没有写改动摘要。</li>"}</ul>${p.howto ? `<small>怎么体验：${esc(p.howto)}</small>` : ""}` +
      (prev?.decision?.kind === "revise" ? `<div class="tm-ok">${icon("check")}${(prev.marks || []).some(k => k.sent) ? `回应你对第 ${prev.n} 版的 ${(prev.marks || []).filter(k => k.sent).length} 条反馈` : "回应你的修改意见"}</div>` : ""), prev?.decision?.kind === "revise" ? btn("pvorig", st.orig ? "收起原反馈" : "查看原反馈", "link") : "");
    const orig = st.orig && prev ? feedbackList(prev, `第 ${prev.n} 版的原反馈`, true) : "";
    const cmp = prev?.decision?.kind === "revise" ? compareBox(w, prev, p) : "";
    const hist = st.hist ? productHistory(w) : "";
    if (old) {
      return headHTML + productHead(w, p, true) + `<div class="tm-split"><div>${mediaBox(w, p, false)}${cmp}</div><aside>${summary}${feedbackList(p, "这一版的反馈", false)}${selfBox(p)}
        <section><button type="button" class="b" disabled>通过体验，交给测试（第 ${p.n} 版，已失效）</button><small>已经有第 ${latest.n} 版，旧版不能送测。</small>${btn("pvview:0", "去第 " + latest.n + " 版", "link")}</section></aside></div>` + hist;
    }
    if (p.verdict === "超出设计") {
      return headHTML + productHead(w, p, false, true) + `<div class="tm-split"><div>${summary}${report}</div><aside>${selfBox(p)}<section><h2>交回产品改设计</h2><label class="tm-area"><textarea data-nf="pvoverall" rows="4" maxlength="1000" placeholder="补充说明（可选），例如：短信渠道先不做。">${esc(st.overall)}</textarea></label><small>上面写的话两个按钮都会带上。交回产品：研发不会继续，产品成员按你的意见出下一版设计，仍由你审核。让研发重做：研发在已批准的设计上缩小改动，出下一版。</small></section></aside></div>` + hist +
        near() + foot("这一版不当成新版，不能送测。", btn("pvrevise", "让研发按已批准的设计重做") + btn("pvredesign", "交回产品改设计", "pri"));
    }
    const drafts = (p.marks || []).filter(k => !k.sent);
    const qa = w.tester, devA = w.next, hand = manual(w) || !!team.ide_visible;
    const markPanel = live ? `<section><h2>反馈修改</h2><small>在左边的截图上框选或画箭头，再写一句要改什么，点「添加这条反馈」。可以加多条、换别的截图。</small>
      <label class="tm-area"><textarea data-nf="pvtext" rows="3" maxlength="500" placeholder="例如：权限说明要放在按钮上方。">${esc(st.text)}</textarea></label>
      <div class="tm-row">${btn("pvadd", "添加这条反馈", "", !st.pending.length && !st.text.trim())}</div></section>` + feedbackList(p, "这一版的反馈（" + drafts.length + " 条未发送）", false) : "";
    const send = st.send ? `<section class="tm-sendbox" role="dialog" aria-label="发送前预览"><h2>发送前预览</h2>${pair("接收人", devA ? devA.name + "（研发成员 · " + toolOf(devA) + "）" : "这个模块没有研发成员")}
      ${pair("要带的材料", drafts.length + " 条标注（原图与 SHA-256、按原图比例的坐标、文字）" + (st.overall.trim() ? " + 一段整体意见" : ""))}${pair("不带", "需求讨论、产品成员的私聊、其他会话记录")}${pair("下一步", "研发在原需求下出第 " + (p.n + 1) + " 版，第 " + p.n + " 版和反馈都保留")}
      <label class="tm-area"><textarea data-nf="pvoverall" rows="3" maxlength="1000" placeholder="整体意见（可选）">${esc(st.overall)}</textarea></label><div class="tm-row">${btn("pvsendcancel", "返回")}${btn("pvsend", "发送给研发", "pri", !devA || (!drafts.length && !st.overall.trim()))}</div></section>` : "";
    const one = w.need_flow === "solo", failed = (p.tested || []).some(c => c.result === "failed");
    const passBox = live && one ? box("没有单独验收", `<small>按「一个人干」走：这一版只有研发自测。你通过就是同意把第 ${p.n} 版合进 main${team.gates?.release !== false ? "，之后还要你批准合并计划" : "，团队的发布开关关着，会自动合进 main"}。不打包、不部署。</small>` +
      (failed ? tip("研发自测里有失败的检查项，这一版不能通过。请反馈修改，让研发修好再交。", "warn") : "")) : live ? box(hand ? "通过后手动交给" : "通过后自动交给", qa ? person(qa, toolOf(qa) + " · " + memberModel(qa)) + `<small>${hand ? "只生成测试交接指令，由你在 IDE 里发送，不启动任何 AI。" : "质量成员在自己的独立会话里测试，不用研发的会话。"}测试的是你体验的这一版（摘要 ${esc(dg(p.digest))}），不是项目当前的代码。</small>` :
      tip("这个模块还没有质量成员，通过体验前请先添加。", "warn") + btn("members", "去成员与会话", "link")) : "";
    const state = !live ? tip("这一版现在是「" + w.label + "」。", "") : "";
    // 研发说没做完的一版没有版本摘要，不能送测：说明原因，给出继续做的按钮。
    const unfinished = live && p.verdict === "未完成" ? box("这一版不能送测", tip("研发说这一版没做完，没有版本摘要，所以「通过体验」点不了。可以让研发接着做下一轮；想先交代要改什么，就在上面写好再点「发送反馈」。", "warn") +
      `<div class="tm-row">${btn("wact:continue", `让研发继续做（第 ${p.n + 1} 轮）`, "pri")}</div><small>从已批准的设计重新做，会耗用研发成员的额度。这一版的副本和交付说明都保留。</small>`) : "";
    // 验收要点逐条对照 (T-10): first, the points not covered on top.
    const cv = p.cover || [], miss = cv.filter(c => c.missing);
    const coverBox = cv.length ? box(miss.length ? `验收要点 · 未覆盖 ${miss.length} 条` : `验收要点 · ${cv.length} 条都对上了`, `<ul class="tm-points">${[...miss, ...cv.filter(c => !c.missing)].map(c => `<li class="${c.missing ? "tm-miss" : ""}"><b>${esc(c.point)}</b><small>${c.missing ? "未覆盖" + (c.proof && c.proof !== "未覆盖" ? " · " + esc(c.proof.replace(/^未覆盖/, "").replace(/^[（(]|[）)]$/g, "")) : "") : esc(c.proof)}</small></li>`).join("")}</ul>`) : "";
    return headHTML + productHead(w, p) + `<div class="tm-split"><div>${mediaBox(w, p, live)}${cmp}${report}</div><aside>${coverBox}${summary}${live ? tryBox(p) : ""}${orig}${selfBox(p)}${markPanel}${send}${unfinished}${passBox}${state}</aside></div>` + hist +
      (live ? foot(one ? `只同意第 ${p.n} 版合进 main，不含部署授权。没有单独验收。` : `仅送测第 ${p.n} 版，不含发布授权。体验通过不等于质量通过。`, btn("pvopen", "发送反馈（" + (drafts.length + (st.pending.length || st.text.trim() ? 1 : 0)) + " 条）", "", !drafts.length && !st.pending.length && !st.text.trim() && !st.overall.trim() && !st.send) +
        (one ? btn("pvpass", "看过了，同意合进 main · 第 " + p.n + " 版", "pri", failed || p.changed || !p.digest) : btn("pvpass", (hand ? "通过并生成测试指令" : "通过体验，交给测试") + " · 第 " + p.n + " 版", "pri", !qa || p.changed || !p.digest)) + btn("wact:close", "结束需求", "link")) : "");
  }
  // The test step: who tests which version, that it carries no release
  // authorisation, pause and stop, and the record of the pass.
  function testDetail(w, headHTML) {
    const p = (w.products || []).find(x => x.decision?.kind === "approve") || latestProduct(w), r = w.run || {}, hand = manual(w);
    const rec = p?.decision ? `通过体验：成品第 ${p.n} 版 · ${({ console: "控制台", phone: "手机", lark: "飞书", dingtalk: "钉钉" })[p.decision.channel]} · ${dayText(p.decision.at)}` : "";
    const scope = box("送测范围", pair("版本", p ? `成品第 ${p.n} 版（摘要 ${dg(p.digest)}）` : "") + pair("测试副本", w.snapshot ? tilde(w.snapshot) : "准备中") + pair("体验记录", rec) +
      `<div class="tm-tip warn">${icon("lock")}本次不含上线授权：体验通过不等于质量通过，测试结论也不授权合并、发布或放宽权限。</div>`);
    const order = box("质量成员的顺序", `<ol class="tm-next"><li class="done"><i>1</i>先读验收依据，写检查清单</li><li><i>2</i>再读研发自测（尚未实测 ${p?.untested?.length || 0} 项保持原状）</li><li><i>3</i>在测试副本里逐项实测</li></ol>`);
    let banner;
    if (w.state === "ready" && hand) banner = `<section class="tm-banner ac tm-wide">${icon("doc")}<div><h2>测试交接指令已生成，待你发送</h2><p>没有启动任何 AI。复制后在 IDE 里打开质量成员的会话发送，复制不算派发。</p>${near()}</div><div class="tm-row">${btn("wcopy", "复制交接指令", "pri")}${btn("wact:start", "我已在 IDE 开始")}</div></section>`;
    else if (w.state === "ready" || w.state === "running") banner = `<section class="tm-banner ${w.state === "running" ? "ok" : w.reason ? "wa" : "ac"} tm-wide">${icon(w.state === "running" ? "check" : "pulse")}<div><h2>${w.state === "running" ? "测试已开始" : w.reason ? "测试还没有开始" : "已交给测试，正在准备开始"}</h2><p>${esc(w.reason || "「" + w.step.member.name + "」在独立会话里测试成品第 " + (p?.n || "") + " 版。本次不含上线授权。")}</p>${near()}</div>
      <div class="tm-row">${w.state === "running" ? (r.pause_after ? `<span class="pill">已要求本轮后暂停</span>` : btn("wact:pause", "本轮后暂停")) + btn("wact:stop", "立即停止", "k-danger") : w.reason ? btn("wact:dispatch", "再试一次", "pri") : btn("wact:pause", "本轮后暂停")}</div></section>`;
    else if (w.state === "unclear") banner = `<section class="tm-banner wa tm-wide">${icon("warn")}<div><h2>测试发出后结果未知</h2><p>${esc(w.reason || "")}未确认前不会重新派发。</p>${near()}</div><div class="tm-row">${btn("alllog", "查看记录", "pri")}${btn("wreport:file", "从任务目录读取报告")}</div></section>`;
    else if (w.state === "pending") banner = `<section class="tm-banner ${w.evidence?.failed ? "wa" : "ok"} tm-wide">${icon("check")}<div><h2>质量成员交了测试报告</h2><p>${esc(w.reason || "")}</p>${near()}</div><div class="tm-row">${btn("wact:close", "结束需求", "link")}</div></section>`;
    if (!banner) return null;
    return headHTML + banner + `<div class="tm-split"><div>${w.state === "pending" ? evidenceBox(w) : timelineBox(w, "测试动态")}${w.state === "ready" && hand && w.instruction ? box("交接指令", needHandover(w, false)) : ""}</div><aside>${scope}${order}${memberBox(w, "质量成员")}</aside></div>` +
      `<div class="tm-tip">${icon("info")}P2.3.4 的自动修复和上线评估不在这一步。</div>`;
  }
  // 全局测试、隔离修复、复验与上线评估 (P2.3.4): one page for a need's test
  // loop, from its assessment. The top says the conclusion, why and what
  // next; the left the checks, the problems, the rounds; the right the
  // scope, what changed since the experience and the record. There is no
  // release, merge or pre-authorisation button anywhere here.
  let lp = null; // { opt: chosen option label, text, mode: "iso" | "own" }
  const lpOf = () => lp || (lp = { opt: "", text: "", mode: "iso" });
  const checkPill = c => c.waiting ? pill("需要补验", "wa") : c.manual && c.result === "measured" ? pill("手动提交", "wa") :
    pill(({ measured: c.self ? (work?.need_flow === "solo" ? "研发自测通过" : "修复者自测通过") : "实测通过", simulated: "仅模拟", failed: "失败", unverified: "未测", unknown: "无法识别" })[c.result] || "未测", ({ measured: "ok", failed: "bad" })[c.result] || "wa");
  const loopWords = { [""]: "测试", acceptance: "测试", fix: "修复", recheck: "复验" };
  function loopBanner(w, a) {
    const r = w.run || {}, hand = manual(w), what = loopWords[w.step.kind];
    if (w.state === "ready" && hand) return `<section class="tm-banner ac tm-wide">${icon("doc")}<div><h2>${what}交接指令已生成，待你发送</h2><p>你选择了只在 IDE 里工作：没有启动任何 AI，也没有退回后台 CLI。复制后在 IDE 里打开一个新的会话发送，复制不算派发。</p>${near()}</div><div class="tm-row">${btn("wcopy", "复制交接指令", "pri")}${btn("wact:start", "我已在 IDE 开始")}</div></section>`;
    if (["ready", "running", "waiting", "review"].includes(w.state)) {
      const ctl = w.state === "running" ? (r.pause_after ? `<span class="pill">已要求本轮后暂停</span>` : btn("wact:pause", "本轮后暂停")) + btn("wact:stop", "立即停止", "k-danger") :
        w.reason && w.state === "ready" ? btn("wact:dispatch", "再试一次", "pri") : "";
      return `<section class="tm-banner ac tm-wide">${icon("pulse")}<div><h2>${esc(a.head || "正在" + what)}</h2><p>${esc(w.state === "ready" && w.reason ? w.reason : a.reason || "")}${a.total ? `　${a.total} 项检查，${a.measured} 项实测通过。` : ""}</p>${near()}</div><div class="tm-row">${ctl}</div></section>`;
    }
    const tone = { release: "ok", hold: "bad", decide: "wa" }[a.verdict] || "wa";
    let acts = "";
    if (a.verdict === "hold" && w.need_flow === "solo") acts = btn("lpev", "查看证据") + btn("wact:cancel", "取消这件事", "pri");
    else if (a.verdict === "hold") acts = (a.stop?.held ? btn("lprecheck", "重新核对") : "") + btn("lpev", "查看证据") + btn("lpdev", "交给研发处理", "pri");
    else if (a.verdict === "decide" && a.label !== "等你决定") acts = btn("lpev", "查看证据") + (a.issues.some(x => x.kind === "missing" && x.step === a.step) ? btn("lpsupp", "安排补验", "pri") : btn("lpdev", "交给研发处理"));
    else if (a.verdict === "release") acts = btn("report", showReport ? "收起完整报告" : "查看完整报告");
    else if (a.label === "等你决定") acts = btn("report", showReport ? "收起报告" : "查看报告");
    return `<section class="tm-banner ${tone} tm-wide">${icon(a.verdict === "release" ? "check" : "warn")}<div><h2>${esc(a.head)}</h2><p>${esc(a.reason)}</p>${a.next ? `<small>下一步：${esc(a.next)}${a.owner ? "　负责人：" + esc(a.owner) : ""}</small>` : ""}${near()}</div><div class="tm-row">${acts}</div></section>`;
  }
  function checksBox(a) {
    if (!a.checks.length) return box("全局测试进度", "<small>质量成员写进报告的检查项会显示在这里。</small>");
    const bar = a.checks.map(c => `<i class="${c.waiting ? "wa" : c.result === "measured" && !c.manual ? "ok" : c.result === "failed" ? "bad" : "wa"}"></i>`).join("");
    const rows = a.checks.map(c => `<tr><td>${esc(c.item)}</td><td>${checkPill(c)}</td><td><small>${esc(c.version)}${c.carried ? " · 沿用，理由：" + esc(c.carried) : c.note ? " · " + esc(c.note) : ""}${c.record && !c.carried ? " · " + esc(c.record) : ""}</small></td></tr>`).join("");
    return `<section class="tm-flush tm-ev" id="tm-lpev"><div class="tm-line tm-pad"><h2>${esc(a.target_name || "")} 检查结果</h2><span class="tm-count">实测通过 <b>${a.measured} / ${a.total}</b>${a.target ? "　· 版本 " + esc(dg(a.target)) : ""}</span></div>
      <div class="tm-pad"><div class="tm-bar">${bar}</div></div><table><thead><tr><th>检查范围</th><th>结论</th><th>来源</th></tr></thead><tbody>${rows}</tbody></table>
      <div class="tm-pad"><small>模拟结果、手动提交的证据和接受风险都不算实测通过。</small></div></section>`;
  }
  function issuesBox(a) {
    const ps = a.problems || [];
    if (!ps.length) return "";
    // Each problem once, with where it stands now (已修复 · 第 n 轮, 待修复…).
    return box("发现的问题", `<ul class="tm-points">${ps.map(p => `<li><b>${esc(p.code)}</b> ${esc(p.title)} ${pill(p.status, p.tone)}<small>类型：${esc(({ fix: "可修复", decide: "需要决定", missing: "缺条件", dev: "交研发" })[p.kind] || p.kind)} · 影响：${esc((p.checks || []).join("、") || "—")}${p.repro ? " · 复现：" + esc(p.repro) : ""}${p.times > 1 ? " · " + p.times + " 份报告里出现过" : ""}</small></li>`).join("")}</ul>`);
  }
  function roundsBox(a) {
    if (!a.rounds.length) return "";
    const rows = a.rounds.map(r => {
      const self = (r.self_test || []).map(c => `${esc(c.item)} ${checkPill({ ...c, self: true })}`).join("　") || "—";
      const re = r.recheck ? (r.result || []).map(c => `${esc(c.item)} ${checkPill(c)}`).join("　") || "—" : "还没复验";
      return `<div class="tm-round"><div class="tm-line"><b>第 ${r.n} 轮 · ${esc(r.member)}</b>${pill(r.verdict || "进行中", r.verdict === "已修复" ? "ok" : r.verdict ? "bad" : "ac")}</div>
        <small>${esc((r.summary || []).join("；") || "修复说明还没交")}${r.important ? " · 重要变更（" + esc(r.important) + "）" : ""}</small>
        <div class="tm-pair2"><span>修复者自测</span><div>${self}</div></div><div class="tm-pair2"><span>${r.self ? "复验（修复者自测）" : "独立复验" + (r.reviewer ? " · " + esc(r.reviewer) : "")}</span><div>${re}</div></div>
        ${r.copy ? `<small title="${esc(r.copy)}">修复副本：${esc(r.copy.split("/").slice(-2).join("/"))}（保留在任务目录里）</small>` : ""}</div>`;
    }).join("");
    return box(a.rounds.length > 1 ? a.rounds.length + " 轮修复记录" : "修复前后对照", rows + `<small>修复者自测和独立复验分开列；原测试报告和证据保持不变。</small>`);
  }
  function decideBox(a) {
    const is = a.issues.find(x => x.kind === "decide" && !x.choice && !x.stale);
    if (!is) return "";
    const st = lpOf();
    if (!st.opt) st.opt = (is.options.find(o => o.recommended) || is.options[0] || {}).label || "";
    const opts = is.options.map((o, i) => `<button type="button" class="tm-radio2 ${st.opt === o.label ? "on" : ""}" role="radio" aria-checked="${st.opt === o.label}" data-team="lpopt:${i}" ${busy ? "disabled" : ""}><i></i><span><b>${esc(o.label)}${o.recommended ? `<em class="tm-rec">推荐</em>` : ""}</b><small>${esc(o.desc)}</small></span></button>`).join("");
    return `<section><h2>${esc(is.title)}</h2><small>你的决定只写进验收要求，不改系统权限；涉及权限的修改交给研发，完成后另行复核。</small><div class="tm-radios" role="radiogroup">${opts}</div>
      <label class="tm-area"><textarea data-nf="lptext" rows="2" maxlength="500" placeholder="补充规则或例外情况（可选）">${esc(st.text)}</textarea></label>
      <div class="tm-line"><small>确认选择不会直接发布。</small><div class="tm-row">${btn("workBack", "稍后处理")}${btn("lpchoose:" + is.id, "确认并交给研发", "pri", !st.opt)}</div></div></section>`;
  }
  function suppPanel(w, a) {
    const st = lpOf(), miss = a.issues.filter(x => x.kind === "missing" && x.step === a.step);
    if (a.verdict !== "decide" || a.label === "等你决定" || !miss.length) return "";
    const items = [...new Set(miss.flatMap(x => x.checks))];
    const radio = (key, title, desc, rec) => `<button type="button" class="tm-radio2 ${st.mode === key ? "on" : ""}" role="radio" aria-checked="${st.mode === key}" data-team="lpmode:${key}"><i></i><span><b>${title}${rec ? `<em class="tm-rec">推荐</em>` : ""}</b><small>${desc}</small></span></button>`;
    return `<section><h2>只补验「${esc(items.join("」「"))}」</h2><small>使用 ${esc(a.target_name)}（${esc(dg(a.target))}），保留另外 ${a.measured} 项实测结果。版本变化时重新核对。</small>
      <div class="tm-radios" role="radiogroup">${radio("iso", "在隔离环境中补验", "准备临时账号和合成数据，只补这几项，不连生产。", true)}${radio("own", "我来提交实测证据", "写明操作步骤并附上证据。标为手动来源，不自动判为通过。")}</div>
      <div class="tm-line"><small>${a.metered ? "补验会使用质量成员的额度。" : "这个工具的用量无法计量，不承诺硬预算。"}</small><div class="tm-row">${btn("workBack", "稍后处理")}${st.mode === "iso" ? btn("lpsupp", "开始单项补验", "pri") : btn("supp", "填写实测证据", "pri", !!supp)}</div></div></section>`;
  }
  function scopeBox(a) {
    return box("评估范围", pair("目标版本", (a.target_name || "") + " · " + dg(a.target)) + pair("体验版本", a.experienced_name + " · " + dg(a.experienced)) + pair("环境", "本地隔离副本") +
      pair("未覆盖", (a.uncovered || []).join("、")) + (a.step_kind === "develop" ? "" : pair("修复轮次", `已用 ${a.rounds.length} 轮 / 上限 ${a.max_rounds} 轮`)) +
      (a.stop ? pair(a.stop.held ? "挂起原因" : "暂停原因", a.stop.text) : "") +
      `<div class="tm-tip">${icon("lock")}仅供评估，不会自动合并或发布；发布需要你另行授权。</div>`);
  }
  function diffBox(a) {
    return box("体验后改了什么", a.diff.length ? `<ul class="tm-points">${a.diff.map(d => `<li><code>${esc(d)}</code></li>`).join("")}</ul><small>和你体验的${esc(a.experienced_name)}相比。</small>` : `<small>评估的就是你体验的${esc(a.experienced_name)}，没有改动。</small>`);
  }
  // 发布授权、执行、上线验证与回滚 (P3): the need's latest release plan, from
  // the latest 建议上线 assessment. AgentRelay only orchestrates and records;
  // the team's release program merges, deploys, verifies and rolls back.
  // Every screen says the conclusion, why and what next; nothing here
  // calls a model.
  let rl = null; // { env, branch, list, commit, diff, text, note }
  const rlOf = () => rl || (rl = { env: "", branch: "", list: null, commit: "", diff: null, text: "", note: "", moved: null, changes: null });
  const bw = b => !b ? "（没有）" : (b.version || b.id) + (b.commit ? " · " + String(b.commit).slice(0, 7) : "");
  const actWords = { merge: "合并", deploy: "部署", verify: "上线验证", rollback: "回滚应用", plan: "核对计划", status: "查询结果" };
  const stepState = s => ({ done: ["完成", "ok"], failed: ["失败", "bad"], unclear: ["结果不明", "wa"], sending: ["进行中", "ac"], not_run: ["没有执行", "wa"] })[s.state] || [s.state, ""];
  const relTone = st => ({ live: "ok", rolled_back: "ok", plan: "wa", verify_failed: "bad", failed: "bad", void: "wa", unclear: "wa", reconfirm: "wa", paused: "wa", manual: "wa", blocked: "wa", running: "ac", approved: "ac", cancelled: "" })[st] || "";
  // changesBox is 查看新增改动: the commits and files the main branch
  // gained after the assessed base (local git, read-only).
  function changesBox(st) {
    const c = st.changes;
    if (!c) return "";
    const body = c.problem ? tip(c.problem, "warn") :
      `<b>提交（${c.commits.length}）</b><ul class="tm-points">${c.commits.map(x => `<li><code>${esc(x)}</code></li>`).join("") || "<li><small>没有新提交。</small></li>"}</ul>
       <b>文件（${c.files.length}）</b><ul class="tm-points">${c.files.map(x => `<li><code>${esc(x)}</code></li>`).join("") || "<li><small>没有改动的文件。</small></li>"}</ul>`;
    return box("主分支新增的改动 · " + esc(c.from.slice(0, 7)) + " → " + esc(c.to.slice(0, 7)), body + `<small>这些改动没有和评估的版本一起验收过。交给团队重新核验后，再重新生成计划。</small>`);
  }
  function releasePrep(w) {
    const st = rlOf(), a = w.assessment;
    if (w.release_problem) return `<section><h2>准备发布</h2>${tip(w.release_problem, "warn")}${/没有配置/.test(w.release_problem) ? btn("rlcfg", "去配置发布执行程序", "link") : ""}</section>`;
    const envs = w.release_envs || [];
    if (!st.env && envs.length) st.env = (envs.find(e => e.production) || envs[0]).name;
    const list = st.list;
    const rows = list?.commits?.length ? `<div class="tm-radios" role="radiogroup">${list.commits.slice(0, 12).map((c, i) => `<button type="button" class="tm-radio2 ${st.commit === c.commit ? "on" : ""}" role="radio" aria-checked="${st.commit === c.commit}" data-team="rlpick:${i}"><i></i><span><b>${esc(c.short)} ${esc(c.subject)}</b><small>${esc(dayText(c.at))}</small></span></button>`).join("")}</div>` :
      list?.problem ? tip(list.problem, "warn") : `<small>从本地分支选一个提交：它相对研发副本基线的改动必须和评估的${esc(a.target_name)}一致，才会生成发布计划。</small>`;
    const diff = st.diff ? `<div class="tm-tip warn" role="alert">${esc(st.text)}<ul class="tm-points">${st.diff.map(d => `<li><code>${esc(d)}</code></li>`).join("")}</ul></div>` : st.text ? tip(st.text, "warn") : "";
    if (st.moved) return `<section><h2>准备发布</h2>${diff}<div class="tm-row">${btn("rlchanges", st.changes ? "收起新增改动" : "查看新增改动")}${btn("rlrecheck", "交给团队重新核验", "pri")}</div><small>主分支离开了评估版本的基线，不能直接生成计划：新增的改动要先由研发整合、质量成员核验。</small></section>` + changesBox(st);
    return `<section><h2>准备发布</h2><small>只有最新一次「建议上线」能准备发布。发布计划由团队配置的发布执行程序核对，AgentRelay 自己不合并、不部署。</small>
      ${select("rlenv", "环境", st.env, envs.map(e => [e.name, e.name + (e.production && !/生产/.test(e.name) ? " · 生产" : "")]))}
      <div class="tm-line"><b>已验收的提交</b>${btn("rllist", list ? "刷新提交列表" : "选择提交")}</div>${rows}${diff}
      <div class="tm-line"><small>生成计划只调用发布执行程序的只读 plan 动作。</small>${btn("rlplan", "生成发布计划", "pri", !st.commit || !st.env)}</div></section>`;
  }
  function relPlanBox(r) {
    const p = r.plan;
    return box((r.kind === "rollback" ? "回滚计划 · " : "发布计划 · ") + esc(r.code), pair("项目", p.project) + pair("环境", p.env + (p.production && !/生产/.test(p.env) ? " · 生产" : "") + " · " + p.impact) +
      (r.kind === "rollback" ? pair("当前版本", bw(p.live)) + pair("恢复目标", bw(p.previous)) + pair("数据兼容性", p.compatible ? "已核对 · 无需迁移" : "证明不了") :
        pair("已验收提交", String(p.commit).slice(0, 7)) + pair("主分支 HEAD", String(p.main_head).slice(0, 7)) + (p.offered?.length ? pair("tag", p.tag || "不打 tag") : "") + pair("原线上版本", bw(p.live)) + pair("目标构建包", (p.build?.id || "") + " · " + bw(p.build) + (p.build?.digest ? " · " + String(p.build.digest).replace(/^sha256:/, "").slice(0, 7) : ""))) +
      pair("有效期", new Date(r.expires).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) + " 前") + pair("计划摘要", String(r.digest).slice(0, 7)));
  }
  function relSteps(r) {
    const rows = r.steps.filter(s => s.action !== "plan").map(s => { const [w, t] = stepState(s); return `<li class="${s.state === "done" ? "" : "now"}"><time>${esc(clock(s.started))}</time><b>${esc(actWords[s.action] || s.action)} ${pill(w, t)}</b><small>请求编号 ${esc(s.request)}${s.receipt?.message ? " · 回执：" + esc(s.receipt.message) : ""}${s.receipt?.live ? " · 线上 " + esc(bw(s.receipt.live)) : ""}${s.receipt?.main_head ? " · 主分支 " + esc(String(s.receipt.main_head).slice(0, 7)) : ""}</small>${s.log ? `<small>程序日志（已脱敏）：${esc(s.log)}</small>` : ""}</li>`; }).join("");
    const approved = r.approved_at ? `<li><time>${esc(clock(r.approved_at))}</time><b>${r.approved_channel === "auto" ? "自动批准" : "你已批准本次计划"} ${pill("完成", "ok")}</b><small>${r.approved_channel === "auto" ? "发布前要我看关着，AgentRelay 自动批准：只合进 main、打 tag，不打包、不部署。" : esc(({ console: "控制台", phone: "手机", lark: "飞书", dingtalk: "钉钉" })[r.approved_channel] || "") + "批准；只授权计划里的动作，只用一次。"}</small></li>` : "";
    return `<section><h2>执行记录</h2><ol class="tm-log tm-dots">${approved}${rows || "<li><small>还没有执行任何动作。</small></li>"}</ol>
      <div class="tm-tip">${icon("info")}已经生效的变化：${esc(r.done.join("、") || "无")}。</div></section>`;
  }
  function relTiers(r) {
    const t = ["平台已接收", "版本已生效", "验证已通过"].map((n, i) => pill(n + (r.tiers[i] ? " ✓" : " ·"), r.tiers[i] ? "ok" : "")).join(" ");
    const rows = (r.checks || []).map(c => `<tr><td>${esc(c.name)}</td><td>${esc(c.actual)}</td><td>${pill(c.pass ? "通过" : "失败", c.pass ? "ok" : "bad")}</td></tr>`).join("");
    return `<section class="tm-flush tm-ev"><div class="tm-line tm-pad"><h2>${r.kind === "rollback" ? "恢复检查" : "生产环境检查"}</h2><span class="tm-count">${esc(r.window || "")}</span></div><div class="tm-pad">${t}</div>
      ${rows ? `<table><thead><tr><th>检查项</th><th>实际结果</th><th>状态</th></tr></thead><tbody>${rows}</tbody></table>` : `<div class="tm-pad"><small>还没有验证结果。条件缺失或验证没完成时，不会宣告成功。</small></div>`}</section>`;
  }
  function releaseDetail(w, headHTML) {
    const rel = (w.releases || [])[0];
    if (!rel) return null;
    const r = rel.rollback && !["void", "cancelled"].includes(rel.rollback.state) ? rel.rollback : rel;
    const label = r.kind === "rollback" && r.state === "plan" ? "待你确认回滚" : r.label, p = r.plan, base = rel;
    const head = headHTML.replace(/<span class="pill[^"]*">[^<]*<\/span>/, pill(label, relTone(r.state)));
    let banner = "", left = "", right = relPlanBox(r);
    const until = new Date(r.expires).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    switch (r.state) {
      case "plan":
        if (r.kind === "rollback") {
          banner = relBanner("wa", "warn", `是否将${esc(p.env)}应用恢复到 ${esc(bw(p.previous))}？`, esc(base.reason || "") + " 回滚只恢复应用版本，要你单独确认；原发布授权不能用来回滚。", btn("rlview", "查看故障记录"));
          left = box("这次回滚会改变什么", `<ul class="tm-points"><li><b>恢复上一个应用版本</b><small>重新部署已核对的 ${esc(bw(p.previous))}。</small></li><li><b>保留现有数据和代码</b><small>不恢复数据库，不撤销主分支合并，不自动重新上线。</small></li><li><b>切换后验证</b><small>${esc(p.verify)}。验证失败时通知你接管。</small></li><li><b>执行前再次检查</b><small>线上版本、旧包或数据兼容条件有变化时停止，重新核对方案。</small></li></ul>`) +
            foot(`仅允许本次应用回滚和验证 · ${until} 前确认，过期后重新核对`, btn("rlmanual", "人工接管") + btn("rlok", "确认回滚到 " + bw(p.previous), "k-danger"));
          right += box("仍需跟进的风险", `<p>回滚无法补回未保存的账目。需要另外核对失败请求，以及已发链接的后续处理。</p><small>${icon("lock")}本次不会修改用户数据或重新发布。</small>`);
        } else {
          banner = relBanner("wa", "warn", `是否将${esc(w.assessment?.target_name || "这一版")}发布到${esc(p.env)}？`, `${esc(w.assessment?.head || "")}。发布后：${esc(p.impact)}。`, btn("rleval", "查看上线评估"));
          if (p.offered?.length) {
            const on = new Set(p.items || []), only = !on.size;
            const items = p.offered.map(it => `<button type="button" class="tm-check ${on.has(it.id) ? "on" : ""}" role="checkbox" aria-checked="${on.has(it.id)}" data-team="rlitem:${esc(it.id)}" ${busy ? "disabled" : ""}><i>${on.has(it.id) ? "✓" : ""}</i><span><b>${esc(it.name)}</b><small>${it.kind === "package" ? "打包" : "部署"}</small></span></button>`).join("");
            left = box("点「发布」会做什么", `<ul class="tm-points">${p.merged ? `<li><b>已经合进 main</b><small>${esc(String(p.commit).slice(0, 7))} 在之前的发布里合进了主分支，这次不再合并、不再打 tag。主分支有新提交时停止。</small></li>` : `<li><b>合进 main${p.tag ? "、打 tag " + esc(p.tag) : ""}</b><small>仅将 ${esc(String(p.commit).slice(0, 7))} 合并到主分支（现在是 ${esc(String(p.main_head).slice(0, 7))}）。主分支有新提交时停止。${p.tag ? "" : "发布执行程序没给 tag，这次不打。"}</small></li>`}</ul>
              <h3>这次还要</h3><div class="tm-checks">${items}</div><small>${only && p.merged ? "至少勾一项：这一版已经合进 main，不勾就没有可做的。" : only ? "都不勾：只合进 main" + (p.tag ? "、打 tag" : "") + "，线上版本不变，也不做上线验证。" : "勾了的交给发布执行程序打包、部署，再做上线验证：" + esc(p.verify || "按发布执行程序的检查项") + "。任一项失败就暂停。"}改勾选后计划摘要会变，之前手机卡片上的批准按钮不再生效。</small>
              <ul class="tm-points"><li><b>回滚前再问我</b><small>${esc(p.recover || "回滚是另一份计划，要你单独确认。")}</small></li></ul>`) +
              foot(`仅本次有效 · ${until} 前确认。版本或环境变化后自动失效`, btn("rlcancel", "暂不发布") + btn("rlok", only ? "批准合进 main" : "批准发布", "pri", only && p.merged));
          } else
          left = box("本次允许执行的操作", `<ul class="tm-points"><li><b>合并已验收的版本</b><small>仅将 ${esc(String(p.commit).slice(0, 7))} 合并到主分支（现在是 ${esc(String(p.main_head).slice(0, 7))}）。主分支有新提交时停止。</small></li>
            <li><b>部署到${esc(p.env)}</b><small>使用已核对的构建包 ${esc(bw(p.build))}，替换 ${esc(bw(p.live))}。</small></li><li><b>上线后验证</b><small>${esc(p.verify || "按发布执行程序的检查项")}。任一项失败就暂停。</small></li>
            <li><b>回滚前再问我</b><small>${esc(p.recover || "回滚是另一份计划，要你单独确认。")}</small></li></ul>`) +
            foot(`仅本次有效 · ${until} 前确认。版本或环境变化后自动失效`, btn("rlcancel", "暂不发布") + btn("rlok", "批准合并并发布到" + (p.production ? "生产" : p.env), "pri"));
          right += box("本次没有授权什么", `<ul class="tm-points">${["不删除账目，不修改已有成员权限", "不自动回滚，也不允许 AI 追加其他操作", "这份授权只用一次，不授权以后的发布"].map(t => `<li>${esc(t)}</li>`).join("")}</ul><small>${icon("lock")}仅你本人可批准，聊天回复不生效。设计批准、体验通过、测试通过都不是发布授权。</small>`);
        }
        break;
      case "void":
        if (r.void_kind === "expired") {
          banner = relBanner("wa", "warn", `原${r.kind === "rollback" ? "回滚方案" : "发布计划"}已过期`, "尚未合并或部署。" + esc(r.reason) + "只因过期失效：重新生成时会再核对主分支、线上版本和构建包，再由你批准。", btn("rlnew", "重新生成计划", "pri"));
          left = box("重新生成前需要知道", `<ul class="tm-points"><li><b>原计划 · ${esc(clock(r.created))}</b><small>${esc(w.assessment?.target_name || "")}，基于主分支 ${esc(String(p.main_head).slice(0, 7))}。</small></li><li><b>只是过期</b><small>没有执行任何操作。重新生成时会再核对主分支、线上版本和构建包。</small></li><li><b>重新授权</b><small>新计划有新的编号和摘要，旧手机卡片的按钮不再生效。</small></li></ul>`);
          right = box("已失效的计划 · " + esc(r.code), pair("环境", p.env) + pair("原线上版本", bw(p.live)) + pair("原目标版本", bw(p.build)) + pair("已执行操作", "无"));
          break;
        }
        banner = relBanner("wa", "warn", `${esc(r.diff[0] || "计划条件变了")}，原${r.kind === "rollback" ? "回滚方案" : "发布计划"}已失效`, "尚未合并或部署。" + esc(r.reason), r.moved_to ? btn("rlchanges", rlOf().changes ? "收起新增改动" : "查看新增改动") : "");
        left = box("重新发布前需要做什么", `<ul class="tm-points"><li><b>原计划 · ${esc(clock(r.created))}</b><small>${esc(w.assessment?.target_name || "")}，基于主分支 ${esc(String(p.main_head).slice(0, 7))}。</small></li>${r.diff.map(d => `<li><b>变化</b><small>${esc(d)}</small></li>`).join("")}
          <li><b>由研发整合变更，交质量成员核验</b><small>新增改动没有经过本次验收，可沿用的检查要写明理由。</small></li><li><b>核验完成后重新授权</b><small>新版本必须重新生成计划，旧手机卡片同步失效。</small></li></ul>`) +
          foot("将创建一次核验任务，不会发布。", btn("rlrecheck", "交给团队重新核验", "pri")) + changesBox(rlOf());
        right = box("已失效的计划 · " + esc(r.code), pair("环境", p.env) + pair("原线上版本", bw(p.live)) + pair("原目标版本", bw(p.build)) + pair("已执行操作", "无")) + box("为什么停下", `<p>测试结论只针对当时的版本。版本或环境变了，旧计划不能再用。</p><small>${icon("lock")}重复点击旧按钮不会启动新任务。</small>`);
        break;
      case "approved": case "running":
        banner = relBanner("ac", "pulse", r.tiers[1] ? "新版本已部署，正在验证线上表现" : "已批准，正在按顺序发布", esc(r.done.join("、")) + "。异常时会立即通知你。", r.pause_after ? `<span class="pill">已要求暂停后续操作</span>` : btn("rlpause", "暂停后续操作"));
        left = relSteps(r) + `<div class="tm-tip">${icon("info")}暂停只会阻止后续步骤，已上线版本仍提供服务。</div>`;
        right += box("无需守着电脑", `<p>检查由已配置的发布执行程序完成。你可以关闭此页面，结果将发到你的私聊。</p><small>${icon("info")}等待和状态查询不调用 AI。</small>`);
        break;
      case "unclear":
        banner = relBanner("wa", "warn", "回执中断，先确认线上版本", esc(r.reason), btn("rlstatus", "只查询执行结果", "pri"));
        left = relSteps(r) + `<div class="tm-tip warn">${icon("warn")}仍查不到时，请到发布平台核实并交由人工接管。 ${btn("rlmanual", "人工接管", "link")}</div>`;
        right += box("核对后会怎样", `<p>若已执行，继续原定步骤。若确定未执行，结束本次尝试，重新确认后再执行。</p><small>${icon("lock")}核对期间不会重复部署或自动回滚。</small>`);
        break;
      case "reconfirm":
        banner = relBanner("wa", "warn", "确认没有执行，等你重新确认", esc(r.reason), btn("rlmanual", "人工接管") + btn("rlreconfirm", "重新确认后执行", "pri"));
        left = relSteps(r);
        break;
      case "paused":
        banner = relBanner("wa", "warn", "已暂停后续操作", esc(r.reason), btn("rlmanual", "人工接管", "pri"));
        left = relSteps(r);
        break;
      case "live":
        if (p.auto || (!p.merged && p.offered?.length && !(p.items || []).length)) {
          banner = relBanner("ok", "check", `已合进 main${p.tag ? "、打了 tag " + esc(p.tag) : ""}`, p.auto ? "「发布前要我看」关着，AgentRelay 自动合进 main，没有打包或部署，线上版本没变。" : "这次你没有勾选打包或部署，线上版本没变，也没有做上线验证。", btn("report", showReport ? "收起发布报告" : "查看发布报告") + btn("rlnew", "打包和部署", "pri"));
          left = relSteps(r);
          right += box("本次交付", `<p>${esc(w.assessment?.head || "")}。证据已归档。</p><small>${icon("lock")}本次授权已用完。要打包或部署，再生成一份计划。</small>`);
          break;
        }
        banner = relBanner("ok", "check", `已上线，${r.checks.length} 项上线验证全部通过`, `${esc(p.impact)}可使用新版本。${esc(r.window || "")} 观察期间各项表现正常。`, btn("report", showReport ? "收起发布报告" : "查看发布报告"));
        left = relTiers(r) + `<div class="tm-tip">${icon("check")}本次交付已完成。检查仅覆盖上述范围和时段。</div>`;
        right += box("本次交付", `<p>${esc(w.assessment?.head || "")}。证据已归档。</p><small>${icon("lock")}本次授权已用完，不可再次发布。</small>`);
        break;
      case "verify_failed":
        banner = relBanner("bad", "warn", "上线验证没有通过，建议回滚", esc(r.reason), btn("rlrollback", "查看回滚方案", "pri"));
        left = relTiers(r) + `<div class="tm-tip warn">${icon("warn")}已通知你。已经生效的变化：${esc(r.done.join("、"))}。 ${btn("rlmanual", "人工接管", "link")}</div>`;
        right += box("可以恢复到哪里", `<p>${esc(p.recover || "可恢复上一个应用版本")}。主分支也会保留本次合并。</p><small>${icon("lock")}回滚需要你单独确认。</small>`);
        break;
      case "failed":
        banner = relBanner("bad", "warn", "发布没有完成", esc(r.reason), (r.tiers[0] ? btn("rlrollback", "查看回滚方案") : "") + btn("rlmanual", "人工接管", "pri"));
        left = relSteps(r);
        break;
      case "rolled_back":
        banner = relBanner("ok", "check", `已恢复 ${esc(bw(p.previous))}，恢复检查通过`, "新功能已撤下，故障原因和失败请求仍需排查。数据库和主分支合并都没有恢复或撤销。", btn("report", showReport ? "收起恢复报告" : "查看恢复报告"));
        left = relTiers(r) + foot("沿用原需求，附上脱敏记录和失败证据。", btn("rlrecheck", "交给研发排查", "pri"));
        right = box("回滚记录 · " + esc(r.code), pair("恢复授权", clock(r.approved_at) + " · 你本人") + pair("恢复版本", bw(p.previous)) + pair("主分支", "仍为 " + String(p.main_head).slice(0, 7))) +
          box("下次上线之前", `<p>定位异常原因，核实数据影响，再对修复版本进行验收。合并记录仍在，请勿直接重新部署。</p><small>${icon("lock")}重新上线需要新的发布授权。</small>`);
        break;
      case "blocked": case "manual":
        banner = relBanner("wa", "warn", r.state === "manual" ? "已转人工接管" : "不能自动回滚，转人工接管", esc(r.reason), r.state === "blocked" ? btn("rlmanual", "人工接管", "pri") : "");
        left = relSteps(r) + (r.state === "manual" ? box("你记录的结果（人工来源）", `<p>${esc(r.manual_note || "还没有记录。")}</p><label class="tm-area"><textarea data-nf="rlnote" rows="3" maxlength="1000" placeholder="例如：已在发布平台确认部署成功">${esc(rlOf().note)}</textarea></label>${btn("rlnote", "保存记录")}`) : "");
        break;
      case "cancelled":
        return null;
    }
    const report = showReport ? box("完整记录", `<pre class="tm-pre">${esc(JSON.stringify(r.steps.map(s => ({ 动作: s.action, 请求编号: s.request, 状态: s.state, 回执: s.receipt })), null, 2))}</pre>`) : "";
    return head + banner + `<div class="tm-split"><div>${left}${report}</div><aside>${right}${timelineBox(w, "协作记录")}</aside></div>` +
      `<div class="tm-tip">${icon("info")}发布由团队配置的发布执行程序完成；等待、查询和通知都不调用模型。</div>`;
  }
  function relBanner(tone, ic, h, p, acts) {
    return `<section class="tm-banner ${tone} tm-wide">${icon(ic)}<div><h2>${h}</h2><p>${p}</p>${near()}</div><div class="tm-row">${acts}</div></section>`;
  }
  async function relPost(op, body, key) {
    await perform(key, async () => {
      let r;
      try { r = await wpost({ op, [op]: { request: rid(), ...body } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      note = r.text || "";
      if (r.moved) { rlOf().moved = r.moved; rlOf().text = r.text; rlOf().diff = null; rlOf().changes = null; }
      else if (r.diff) { rlOf().diff = r.diff; rlOf().text = r.text; } else if (op === "release_plan" && !r.release) { rlOf().text = r.text; rlOf().diff = null; }
      else if (op === "release_plan") rl = null;
    });
  }
  function relKey(key, val) {
    const st = rlOf(), rel = (work?.releases || [])[0];
    const r = rel && rel.rollback && !["void", "cancelled"].includes(rel.rollback.state) ? rel.rollback : rel;
    switch (key) {
      case "rllist": return perform("rllist", async () => { st.list = await wpost({ op: "commits", branch: st.branch }); });
      case "rlpick": st.commit = st.list.commits[Number(val)].commit; st.diff = null; st.text = ""; return true;
      case "rlplan": return relPost("release_plan", { task: work.id, commit: st.commit, env: st.env }, key);
      case "rlnew": rl = null; work.releases = []; return true;
      case "rlchanges": {
        if (st.changes) { st.changes = null; return true; }
        const m = st.moved || (r?.moved_to ? { from: r.plan.main_head, to: r.moved_to } : null);
        if (!m) return true;
        return perform(key, async () => { st.changes = await wpost({ op: "release_changes", release_changes: m }); });
      }
      case "rlok": {
        const p = r.plan;
        if (!confirm(r.kind === "rollback" ? `确认把${p.env}恢复到 ${bw(p.previous)}？\n只恢复应用版本：不恢复数据库、不撤销合并、不自动重新上线。只用这一次。` :
          p.offered?.length ? `批准 ${r.code}？\n只授权：合进 main ${String(p.commit).slice(0, 7)}${p.tag ? "、打 tag " + p.tag : ""}${(p.items || []).length ? "；" + p.offered.filter(it => p.items.includes(it.id)).map(it => it.name).join("、") + "；上线后验证" : "；不打包、不部署"}。只用这一次；回滚要另行确认。` :
          `批准 ${r.code}？\n只授权：合并 ${String(p.commit).slice(0, 7)}、部署 ${bw(p.build)} 到${p.env}、上线后验证。只用这一次；回滚要另行确认。`)) return true;
        return relPost("release_ok", { release: r.id, digest: r.digest }, key);
      }
      case "rlcancel": return relPost("release_act", { release: r.id, kind: "cancel" }, key);
      case "rlitem": {
        const on = new Set(r.plan.items || []);
        on.has(val) ? on.delete(val) : on.add(val);
        return relPost("release_items", { release: r.id, items: [...on] }, key);
      }
      case "rlpause": return relPost("release_act", { release: r.id, kind: "pause" }, key);
      case "rlstatus": return relPost("release_act", { release: r.id, kind: "status" }, key);
      case "rlreconfirm": if (!confirm("发布执行程序确认上一个请求没有执行。用新的请求编号再执行一次？执行前照样重新核对现状。")) return true; return relPost("release_act", { release: r.id, kind: "reconfirm" }, key);
      case "rlmanual": if (!confirm("人工接管后，AgentRelay 不再为这次发布发出任何动作，结果由你记录。确认接管？")) return true; return relPost("release_act", { release: r.id, kind: "manual" }, key);
      case "rlnote": return relPost("release_act", { release: r.id, kind: "manual", note: st.note }, key);
      case "rlrollback": return relPost("release_act", { release: rel.id, kind: "rollback" }, key);
      case "rlrecheck":
        if (!confirm("交给团队重新核验？研发在原需求下整合变更出新版，再由质量成员核验；不会发布。")) return true;
        return perform(key, async () => { let x; try { x = await wpost({ op: "loop", loop: { task: work.id, step: work.assessment.step, kind: "handoff", request: rid() } }); } finally { await loadWork(work.id).catch(() => {}); } note = x.text; rl = null; });
      case "rleval": case "rlview": rl = { ...st, eval: !st.eval }; return true;
      case "rlcfg": return handle("edit");
    }
    return false;
  }
  function loopDetail(w, headHTML) {
    const a = w.assessment;
    if (!a) return null;
    const live = ["pending", "unclear"].includes(w.state);
    const report = showReport && w.evidence?.text ? box("完整报告", `<pre class="tm-pre">${esc(w.evidence.text)}</pre>`) : "";
    const prep = a.verdict === "release" && !(w.releases || []).some(r => !["void", "cancelled"].includes(r.state)) ? releasePrep(w) : "";
    const left = prep + (live ? decideBox(a) + suppPanel(w, a) + (supp ? suppBox(w) : "") : "") + checksBox(a) + issuesBox(a) + roundsBox(a) + report +
      (w.state === "ready" && manual(w) && w.instruction ? box("交接指令", needHandover(w, false)) : "");
    const right = (live ? scopeBox(a) + (a.step_kind === "develop" ? "" : diffBox(a)) : memberBox(w, loopWords[w.step.kind] === "测试" ? "质量成员" : "本轮信息")) + timelineBox(w, "协作记录");
    return headHTML + loopBanner(w, a) + `<div class="tm-split"><div>${left}</div><aside>${right}</aside></div>` +
      `<div class="tm-tip">${icon("info")}等待、刷新和浏览都不调用模型。${a.verdict === "release" ? "发布由团队配置的发布执行程序执行，每次都要你批准计划；AgentRelay 自己不合并、不部署。" : "只有「建议上线」的评估才能准备发布。"}</div>`;
  }
  async function loopPost(op, body, key) {
    await perform(key, async () => {
      let r;
      try { r = await wpost({ op, [op]: { task: work.id, request: rid(), ...body } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      lp = null;
      note = r.text;
    });
  }
  function loopKey(key, val) {
    const a = work?.assessment;
    if (!a) return false;
    switch (key) {
      case "lpopt": { const is = a.issues.find(x => x.kind === "decide" && !x.choice && !x.stale); lpOf().opt = is.options[Number(val)].label; return true; }
      case "lpmode": lpOf().mode = val; return true;
      case "lpev": document.getElementById("tm-lpev")?.scrollIntoView({ block: "start" }); return true;
      case "lpchoose": {
        const st = lpOf();
        if (!confirm(`确认选「${st.opt}」？这个选择只写进验收要求，不改系统权限；确认后交研发出新版，之后由独立成员复核。`)) return true;
        return loopPost("choose", { issue: Number(val), option: st.opt, text: st.text }, key);
      }
      case "lpdev":
        if (!confirm("把测试结果交给研发处理？研发在原需求下出新版，带上每一轮的证据和副本；这不是上线授权。")) return true;
        return loopPost("loop", { step: a.step, kind: "handoff" }, key);
      case "lpsupp":
        if (!confirm("在隔离环境里补验缺条件的检查项？只用合成数据和临时测试账号，不连生产，会使用质量成员的额度。")) return true;
        return loopPost("loop", { step: a.step, kind: "supplement" }, key);
      case "lprecheck": return loopPost("loop", { step: a.step, kind: "recheck" }, key);
    }
    return false;
  }
  async function productDecide(kind, extra) {
    const p = latestProduct(work);
    await perform("pv" + kind, async () => {
      let r;
      try { r = await wpost({ op: "product", product: { task: work.id, step: p.step, kind, request: rid(), ...extra } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      pv = null;
      note = r.done ? r.text : r.text;
    });
  }
  async function saveMark(m, saved) {
    await perform("pvadd", async () => {
      try { await wpost({ op: "mark", mark: { task: work.id, step: latestProduct(work).step, request: rid(), ...m } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      if (saved) saved(); // inside perform: the redraw after it shows the cleared draft
    });
  }
  // toOverall moves the sentence not yet added into the overall feedback
  // (a version without a picture to mark).
  function toOverall(st) {
    const t = st.text.trim();
    if (t) st.overall = st.overall.trim() ? st.overall.trim() + "\n" + t : t;
    st.text = ""; st.pending = [];
  }
  function productKey(key, val) {
    const st = pvOf();
    switch (key) {
      case "pvsel": st.sel = Number(val); st.pending = []; return true;
      case "pvtool": st.tool = val; return true;
      case "pvundo": st.pending.pop(); return true;
      case "pvclear": {
        const had = st.pending.length; st.pending = [];
        if (!had && confirm("清除这张图上还没发送的全部标注？已发送的反馈不受影响。")) { const cur = pics(latestProduct(work))[st.sel]; const ids = (latestProduct(work).marks || []).filter(k => !k.sent && k.path === cur?.file).map(k => k.id); return perform("pvclear", async () => { for (const id of ids) await wpost({ op: "mark", mark: { task: work.id, step: latestProduct(work).step, request: rid(), remove: true, id } }); await loadWork(work.id); }); }
        return true;
      }
      case "pvadd": { const cur = pics(latestProduct(work))[st.sel]; const shapes = st.pending;
        if (!cur) { toOverall(st); note = "这一版没有能标注的截图，这句话放进了发送前预览的「整体意见」。"; return true; } return saveMark({ path: cur?.file || "", shapes, text: st.text }, () => { st.pending = []; st.text = ""; note = "已添加一条反馈，还没发送。等你发送前不调用模型。"; }); }
      case "pvdel": return perform("pvdel", async () => { await wpost({ op: "mark", mark: { task: work.id, step: latestProduct(work).step, request: rid(), remove: true, id: Number(val) } }); await loadWork(work.id); });
      case "pvopen": {
        // A drawing or sentence not yet added is feedback too: keep it.
        // Without a picture to mark it goes into the overall feedback.
        const cur = pics(latestProduct(work))[st.sel];
        if (!st.pending.length && !st.text.trim() || !cur) { toOverall(st); st.send = true; return true; }
        return saveMark({ path: cur?.file || "", shapes: st.pending, text: st.text }, () => { st.pending = []; st.text = ""; st.send = true; });
      }
      case "pvsendcancel": st.send = false; return true;
      case "pvsend": return productDecide("revise", { text: st.overall });
      case "pvrevise": {
        const p = latestProduct(work);
        if (p.verdict !== "超出设计") { st.send = true; return true; }
        // 超出设计: no marks to send, the words go to the developer as they are.
        if (!confirm(`让研发按已批准的设计重做第 ${p.n + 1} 版？研发会缩小改动、不超出设计，会用到研发成员的额度；第 ${p.n} 版的副本和说明都保留。`)) return true;
        const more = st.overall.trim().slice(0, 900);
        return productDecide("revise", { text: "按已批准的设计重做，改动不要超出设计。" + (more ? "\n" + more : "") });
      }
      case "pvredesign": if (!confirm("把这一版交回产品成员改设计？研发不会继续，下一版设计仍由你审核。")) return true; return productDecide("redesign", { text: st.overall });
      case "pvpass": {
        const p = latestProduct(work), hand = manual(work) || !!team.ide_visible;
        if (work.need_flow === "research") {
          if (!confirm(`收下调研报告第 ${p.n} 版？\n这件活就结束了，报告存进项目的 docs/调研/（不提交，不盖掉已有的文件）。`)) return true;
          return productDecide("approve", {});
        }
        if (work.need_flow === "solo") {
          if (!confirm(`看过了成品第 ${p.n} 版，同意按「一个人干」合进 main？\n锁定这一版（摘要 ${dg(p.digest)}）。没有单独验收，研发自测就是证据。` + (team.gates?.release !== false ? "\n之后会生成合并计划，你批准后才合进 main。" : "\n团队的发布开关关着：找到一致的提交就自动合进 main，不打包、不部署。"))) return true;
          return productDecide("approve", {});
        }
        if (!confirm(`通过成品第 ${p.n} 版的体验，交给「${work.tester?.name}」测试？\n锁定这一版（摘要 ${dg(p.digest)}）作为送测内容。体验通过不等于质量通过，不含合并、发布或上线授权。` + ((latestProduct(work).marks || []).some(k => !k.sent) || st.pending.length || st.text.trim() ? "\n\n注意：还有没发送的反馈，通过后不会发给研发。" : "") + (hand ? "\n只生成测试交接指令，由你在 IDE 里发送。" : "\n质量成员会在独立会话里自动开始，可能使用额度。"))) return true;
        return productDecide("approve", {});
      }
      case "pvview": st.view = Number(val); return true;
      case "pvhist": st.hist = !st.hist; return true;
      case "pvorig": st.orig = !st.orig; return true;
    }
    return false;
  }
  // The pins sit where their mark is, in % of the picture (set through the
  // CSSOM: the console's CSP allows no inline style attributes).
  new MutationObserver(() => document.querySelectorAll(".tm-pin[data-x]").forEach(b => { b.style.left = b.dataset.x * 100 + "%"; b.style.top = b.dataset.y * 100 + "%"; b.removeAttribute("data-x"); })).observe(document.documentElement, { childList: true, subtree: true });
  // A recording the browser cannot decode: say why, point at the pictures.
  document.addEventListener("error", e => {
    const v = e.target;
    if (v?.tagName !== "VIDEO" || !v.closest(".tm-thumb")) return;
    const d = document.createElement("div");
    d.className = "tm-missing"; d.setAttribute("role", "status");
    d.textContent = "录屏放不了：文件损坏或编码浏览器不支持。先看截图。";
    v.replaceWith(d);
  }, true);
  // Drawing on the picture: fractions of its own box.
  let drag = null;
  const frac = (el, e) => { const r = el.getBoundingClientRect(); return [Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)), Math.min(1, Math.max(0, (e.clientY - r.top) / r.height))]; };
  document.addEventListener("pointerdown", e => {
    const el = e.target.closest?.(".tm-mark.edit");
    if (!el || busy) return;
    e.preventDefault();
    const [x, y] = frac(el, e);
    drag = { el, x, y, kind: pvOf().tool };
    el.setPointerCapture?.(e.pointerId);
  });
  document.addEventListener("pointermove", e => {
    if (!drag) return;
    const [x, y] = frac(drag.el, e);
    drag.el.querySelector(".tm-live").innerHTML = shapeSVG({ kind: drag.kind, x1: drag.x, y1: drag.y, x2: x, y2: y }, "new");
  });
  document.addEventListener("pointerup", e => {
    if (!drag) return;
    const [x, y] = frac(drag.el, e), d = drag; drag = null;
    if (Math.abs(x - d.x) < 0.005 && Math.abs(y - d.y) < 0.005) { d.el.querySelector(".tm-live").innerHTML = ""; return; }
    const st = pvOf();
    if (st.pending.length >= 20) { error = "一张图最多 20 个标注。"; draw(); return; }
    st.pending.push({ kind: d.kind, x1: d.x, y1: d.y, x2: x, y2: y });
    draw();
  });
  async function needDecide(kind, extra) {
    const d = curDesign(work);
    await perform("n" + kind, async () => {
      let r;
      try { r = await wpost({ op: "decide", decide: { task: work.id, step: d.step, kind, request: rid(), ...extra } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      review = null; answers = null; viewing = 0;
      note = r.done ? (kind === "approve" && d.kind === "plan" ? "已批准方案，产品成员会按它画设计稿。" : kind === "approve" ? (manual(work) ? "已批准，交接指令已生成。复制后在 IDE 里由你发出，复制不算已派发。" : "已批准，研发成员会在独立副本里开始。只授权开发，不推送、不合并、不发布。") :
        kind === "revise" ? "修改意见已发给产品成员，下一版仍由你审核。" : "已把你的选择发给产品成员，他会接着出设计稿。") : r.text;
    });
  }
  // ---- 进入成员会话: what the member works on, how far its last
  // dispatch got and its session's latest turns. Watching sends nothing.
  async function loadWatch() {
    try { watch.v = await request(api + "/session?member=" + watch.id); watch.error = ""; }
    catch (e) { watch.error = e.message; }
  }
  const ago = ms => { if (!ms) return ""; const m = Math.max(0, Math.round((Date.now() - ms) / 60000)); return m < 1 ? "刚刚" : m < 60 ? m + " 分钟前" : m < 1440 ? Math.floor(m / 60) + " 小时前" : Math.floor(m / 1440) + " 天前"; };
  const RUNSTATE = { recorded: "正在准备开始", sent: "正在做", ended: "做完了这一步", not_sent: "没有发出去", unclear: "结果不明，到 IDE 里看看", stopped: "停下了" };
  function watchPage() {
    const v = watch.v;
    if (!v) return head("成员", "正在读取…", btn("watchBack", "返回成员列表")) + (watch.error ? tip(watch.error, "warn") : "");
    const m = v.member, r = v.run;
    const turns = v.turns.map(t => t.role === "owner"
      ? `<div class="tm-wt"><small>交给它的话</small><div class="tm-wtme">${esc(t.text)}</div></div>`
      : `<div class="tm-wt"><div class="tm-wtai">${esc(t.text)}</div>${t.detail ? `<details><summary>证据</summary><pre>${esc(t.detail)}</pre></details>` : ""}</div>`).join("");
    const asides = (v.asides || []).map(a => `<div class="tm-wt"><small>你 · ${esc(ago(a.at))}插了一句 · ${a.run ? "已带给它（" + esc(a.task) + "）" : v.running ? "等它做完这一步读到" : "等它下次开工时读到"}</small><div class="tm-wtme ${a.run ? "" : "wait"}">${esc(a.text)}</div></div>`).join("");
    const body = (turns || (asides ? "" : `<p class="tm-muted">${esc(v.unread || (v.session ? "这个会话还没有内容。" : "它还没有开始过，派活后这里会出现它的会话。"))}</p>`)) + asides;
    const state = r ? `<span class="pill ${v.running ? "blue" : r.state === "ended" ? "ok" : "wa"}">${esc(RUNSTATE[r.state] || r.state)}</span>` : "";
    const hand = r ? box("它手上的活", `<div><b>${esc(r.code)}</b>　${esc(r.title)}</div>` +
      `<small>${r.started ? "开始于 " + ago(r.started) : "还没开始"}${r.credits ? " · 用了 " + (Math.round(r.credits * 100) / 100) + " " + unit(m.tool) : ""}</small>`,
      btn("workOpen:" + r.task_id, "打开任务", "link")) : box("它手上的活", `<p class="tm-muted">还没有派给它的活。</p>`);
    const o = v.other, other = o ? box(o.kind === "check" ? "最近一次检查" : "最近一次复盘", `<div>${esc(o.title)}</div><small>${o.running ? "正在做 · " : ""}开始于 ${esc(ago(o.started))} · 左边是这次的会话</small>`) : "";
    const last = box("上一轮做到哪了", r && r.step ? `<p>${esc(r.step)}</p><small>${esc(ago(r.last || r.ended))}</small>` : `<p class="tm-muted">还没有记下步骤。</p>`) +
      `<small class="tm-muted">换成员、换会话、重启后都从这里接着做。</small>`;
    const tag = `<span class="tm-wtag">${esc(toolOf(m) || m.tool)}${v.bound ? " · 收编" : ""}</span>`;
    return head(m.team + "　/　" + m.module + "　/　成员", m.name + " 的会话", btn("watchRefresh", "↻ 刷新") + btn("watchBack", "返回成员列表")) +
      `<div class="tm-row">${tag}${state}</div>` +
      tip("你在旁观。插一句话不会打断它当前这一步：它做完这一步就会读到，读完团队才往下走；它没在做时，下次开工读到。" + (v.running ? "它正在做，每 4 秒刷新一次。" : "")) +
      (note ? `<div role="status" class="good">${esc(note)}</div>` : "") +
      (watch.error ? tip(watch.error, "warn") : "") +
      `<div class="tm-watch"><div class="tm-wmain"><section class="tm-wthread">${body}</section>
        <div class="tm-wcomp"><textarea id="tm-aside" rows="2" maxlength="2000" placeholder="插一句话给 ${esc(m.name)}…" aria-label="插一句话给 ${esc(m.name)}">${esc(watch.text || "")}</textarea>${btn("aside", "发给它", "pri", !!busy)}</div></div>
        <div class="tm-wside">${other}${hand}${last}</div></div>`;
  }

  // 管家和任务页的输入框随内容长高（最多 200px）。页面重画会把它打回一行，所以每次重画后重算。
  const fitBox = ta => { ta.style.height = "auto"; ta.style.height = Math.min(ta.scrollHeight + ta.offsetHeight - ta.clientHeight, 200) + "px"; };
  const fitBoxes = () => document.querySelectorAll('.tm [data-tf="btext"],.tm [data-tf="ttext"]').forEach(fitBox);
  window.addEventListener("resize", fitBoxes);
  function page(v) {
    view=v;
    setTimeout(fitBoxes, 0);
    if (mode === "need" && need && teams) return `<div class="tm">${needNew()}</div>`;
    if ((mode === "workView" && work) || mode === "workNew") return `<div class="tm">${!teams ? "" : mode === "workNew" ? newWork() : isNeed(work) ? needDetail() : workDetail()}${job && team && !job.quiet ? jobDialog() : ""}${blSee && team ? blSeeDialog() : ""}</div>`;
    if (mode === "verify" && verify && teams) return `<div class="tm">${verify.step === 1 ? verifyPick() : verifyConfirm()}</div>`;
    if (mode === "watch" && watch) return `<div class="tm">${watchPage()}</div>`;
    // A dialog shows its own error.
    const feedback = error && !(nt || (job && team && !job.quiet) || (fire && team) || (blSet && team)) ? `<div role="alert" class="tm-tip warn">${esc(error)} ${conflict || !teams ? btn("reload","重新加载团队","link") : ""}</div>` :
      note ? `<div role="status" class="good">${esc(note)}</div>` : "";
    const html = !teams ? (busy ? "正在读取团队…" : "") : mode==="member" ? memberForm() :
      mode==="edit" ? teamForm() : mode==="workNew" ? newWork() : mode==="workView" ? (work ? (isNeed(work) ? needDetail() : workDetail()) : busy ? "正在读取协作任务…" : head(team.name + "　/　协作任务", "协作任务", btn("workBack", "返回协作任务"))) : mode ? moduleForm() : overview();
    return `<div class="tm">${feedback}${html}${nt ? newTeamDialog() : ""}${job && team && !job.quiet ? jobDialog() : ""}${fire && team ? fireDialog() : ""}${blSee && team ? blSeeDialog() : ""}${blSet && team ? blSetDialog() : ""}</div>`;
  }

  function next() {
    if (member) {
      if (!step && (!member.name.trim() || !member.prompt.trim() || !member.deliverable.trim())) return "请填写成员名称、交付物和角色提示词。";
      if (step===1 && source==="existing" && !sessions.some(s=>s.id===member.session && !s.block && (!s.owner||s.owner===member.id))) return "请选择空闲会话，或创建专属会话。";
      if (step===2 && strategy==="fixed" && !member.model.trim()) return "请选择或填写模型。";
      if (step===2 && member.model && member.tool==="kiro" && !models().some(m=>m.id===member.model)) return "模型不可用，请刷新后重选。";
    }
    step++;
    if (member && step===1 && source==="existing") readSessions();
    if (member && step===2 && member.tool!=="kiro") loadModels(member.tool);
    return "";
  }
  function submit() {
    if (mode==="member") {
      if (![member.per_task,member.daily].every(n=>/^\d*$/.test(n))) { error="预算请填非负整数，或留空。"; return draw(); }
      const a={...member,per_task:Number(member.per_task),daily:Number(member.daily),model:member.model.trim()};
      return save("submit",{action:"save",member:a},"已保存成员「"+a.name+"」的配置。");
    }
    if (mode==="edit") {
      let long;
      try { long=longOut(draft.long); } catch (e) { error=e.message; return draw(); }
      return save("submit",{action:"edit",name:draft.name,handoff:draft.handoff,ide_visible:!!draft.visible,gates:draft.gates,long},"已保存配置。");
    }
    const {preset,sub,...values}=draft;
    const action=mode==="copyModule"?"addModule":mode;
    return save("submit",{action,...values},"已保存配置。");
  }
  function handle(id) {
    if (busy) return;
    const [key,val,extra]=id.split(":");
    error=note="";
    if (key!=="verifyNew" && key!=="members") created=false;
    const v=verify;
    switch(key){
      case "verifyNew": reset(); created=false; mode="verify"; supp=null; startVerify(); return perform("reload", async () => { await loadWorks(); await loadCommits(); });
      case "members": reset(); section="members"; break;
      case "wbjob": startJob(false); break;
      case "blask": return blAsk();
      // 都不对，我补一句: opens the box under the options that wait.
      case "blsay": { const r = blCur(); if (!bl || r?.state !== "ready") break; bl.say = r.id; setTimeout(() => document.querySelector('.tm [data-tf="btext"]')?.focus(), 0); break; }
      case "blforget": return perform("blforget:" + val, async () => { await request(api + "/butler", { op: "forget", rec: Number(val), forget: extra === "1" }); await loadButler(); });
      case "blforgetprefs": return perform("blforgetprefs", async () => { await request(api + "/butler", { op: "forgetprefs", team: team.id }); await load(team.id, mod?.id); await loadButler(); });
      case "blchip": { const c = blChips(digestOf())[Number(val)]; if (c) return blAsk("q", c); break; }
      case "blwork": { const n = (bl?.v?.notes || []).find(x => x.id === Number(val)); if (n) return blAsk("work", n.text); break; }
      case "blpick": return perform("blpick:" + val + ":" + extra, async () => { const r = await request(api + "/butler", { op: "choose", team: team.id, note: Number(val), choice: Number(extra), request: rid() }); note = r.text; await loadButler(); refreshDigest(); });
      case "blok": return blAccept();
      case "blmanual": return blManual();
      case "bldrop": { const r = blCur(); if (!r) break; return perform("bldrop", async () => { await blDecide(r, "dropped"); bl.flow = ""; bl.change = false; await loadButler(); note = "先不办了。想做的时候再跟管家说。"; }); }
      case "blchange": if (bl) bl.change = !bl.change; break;
      case "blflow": {
        if (!bl) break;
        // 管家直接答 from 换一种: asked again, to be answered by itself.
        const r = blCur();
        if (val === "answer" && r && r.plan?.flow !== "answer") return perform("blflow", async () => { await blDecide(r, "dropped", "answer"); await loadButler(); }).then(() => error ? null : blAsk("work", "只读，你直接答我，不派成员：" + r.goal));
        if (val === "research" && r?.plan?.flow === "answer") { bl.flow = "research"; bl.change = false; break; }
        bl.flow = val === (r?.plan?.flow) ? "" : val; bl.change = false; bl.mmOpen = ""; break;
      }
      case "blmm": if (bl) { bl.mmOpen = bl.mmOpen === val ? "" : val; const r = blCur(), m = r?.plan && blMembers(r.plan, bl.flow || r.plan.flow).find(x => x.role === val); if (m && m.tool !== "kiro") loadModels(m.tool); } break;
      case "blopt": return blOption(Number(val), Number(extra));
      // 只读交付的下一步 (17a ⑥): a way taken ends the task, the butler recommends who does it.
      case "rdpick": return perform("rdpick:" + val + ":" + extra, async () => {
        const r = await request(api + "/butler", { op: "choose", team: team.id, note: Number(val), choice: Number(extra), request: rid() });
        note = r.text; await loadWork(work.id); await loadButler(); refreshDigest(); });
      case "tsay": return tkSay();
      case "tkopen": tk.open[val] = !tk.open[val]; break;
      case "tkfull": tk.full = val === "1"; tk.back = tk.full; showReport = tk.full && work?.delivered === "read"; break;
      case "tkhist": tk.full = true; tk.back = true; history = true; break;
      case "tkgo": ntab = { task: work.id, tab: val === "talk" ? "stage" : val, node: "" }; break;
      case "tkways": { const w = work, p = latestProduct(w);
        return blAsk("work", `只读，你直接答我，不派成员：读 ${w.code} 交上来的报告（${p.path}），给我 2～3 种接着做的做法，每种写清后果（好不好撤回、要先处理什么），最后一种是先不做。`, w.id); }
      case "nask": { const w = work; reset(); work = null; section = "bench"; ensureButler(); if (bl && w) bl.text = `关于 ${w.code}（${w.title}）：`; loadStats(); refreshDigest(); break; }
      case "blsee": blSee = true; break;
      case "blseeclose": blSee = false; break;
      case "blset": { const v = bl?.v; blSet = { tool: v && !v.auto ? v.tool : "", model: v && !v.auto ? v.model : "" }; if (blSet.tool && blSet.tool !== "kiro") loadModels(blSet.tool); break; }
      case "blauto": if (blSet) { if (val === "1") { blSet.tool = ""; blSet.model = ""; } else { blSet.tool = bl?.v?.tool || (bl?.v?.tools || [])[0] || "kiro"; blSet.model = bl?.v?.model || ""; if (blSet.tool !== "kiro") loadModels(blSet.tool); } } break;
      case "blsetclose": blSet = null; break;
      case "blsetgo": return blSave();
      case "bview": board.view = val; break;
      case "fgate": { const g = { plan: team.gates?.plan !== false, design: team.gates?.design !== false, release: team.gates?.release !== false }; g[val] = !g[val];
        const what = { plan: "方案", design: "设计稿", release: "发布前" }[val];
        return save("fgate:" + val, { action: "edit", name: team.name, handoff: team.handoff, ide_visible: !!team.ide_visible, gates: g }, g[val] ? what + "要你看了才往下。" : what + "做完自动往下，记在交接记录里。").then(() => { section = "flow"; draw(); }); }
      case "ruleedit": { const m = rulesOf?.list.find(x => x.id === Number(val)); rulesOf.edit = m ? m.id : 0; rulesOf.text = m ? m.text : ""; break; }
      case "rulesave": { const m = rulesOf.list.find(x => x.id === Number(val)); return ruleChange(key, { action: "edit", id: m.id, kind: m.kind, text: rulesOf.text }, "改好了。"); }
      case "rulegone": return ruleChange(key, { action: "forget", id: Number(val) }, "忘掉了，以后派活不再带。");
      case "ruleok": return ruleChange(key, { action: "accept", id: Number(val) }, "同意了，以后派活都带上。");
      case "ruleno": return ruleChange(key, { action: "reject", id: Number(val) }, "不要这一条。");
      case "ruleadd": if (!rulesOf?.add.trim()) { error = "请写一句话。"; break; } return ruleChange(key, { action: "add", kind: "rule", text: rulesOf.add, source: "你在团队规矩页写的" }, "加上了，以后派活都带上。");
      case "wbmem": { const m = team.modules.find(x => x.members.some(y => y.id === Number(val))) || mod; pick(team.id, m.id); const a = m.members.find(y => y.id === Number(val)); startMember(a ? { ...a } : baseMember("dev", "研发", roles.dev[1])); break; }
      case "fire": fire = { id: Number(val), tool: "" }; break;
      case "firetool": if (fire) fire.tool = val || ""; break;
      case "fireclose": fire = null; break;
      case "firego": return doFire();
      case "wbgo": { const r = startJob(true); if (r && r.then) return r.then(draw); break; }
      case "jobclose": job = null; break;
      case "jobchange": job.change = true; break;
      case "jobflow": job.flow = val; job.chosen = true; job.change = false;
        if (job.step === "hire") { if (!missing().length) { job.step = "ask"; break; } return planHire(); }
        break;
      case "jobtick": { const a = job?.hire?.[Number(val)]; if (a && !a.locked) a.on = !a.on; break; }
      case "jobhire": return hireAndSend();
      case "ntpick": return pickNewPath();
      case "ntclose": nt = null; break;
      case "nttyped": { const p = nt.typing.trim().replace(/\/+$/, ""); if (!p.startsWith("/")) { error = "要写完整路径，以 / 开头。"; break; } setNewPath(p); break; }
      case "ntsave": if (!nt.name.trim()) { error = "请起个名字。"; break; } return saveNewTeam();
      case "visible": draft.visible=!draft.visible; break;
      case "lkadd": draft.long.krs.push({id:0,name:"",op:"<",target:"",unit:""}); break;
      case "lkdel": draft.long.krs.splice(Number(val),1); break;
      case "ldaily": draft.long.daily=draft.long.daily<0?540:-1; break;
      case "lquiet": draft.long.quiet=!draft.long.quiet; break;
      case "lweek": draft.long.week_day=draft.long.week_day<0?1:-1; break;
      case "lnight": draft.long.night=!draft.long.night; break;
      case "chk": return perform("chk:" + val + ":" + extra, async () => {
        const r = await request(api + "/check", { check: Number(val), option: "chk-" + extra, key: rid().replace(/[^A-Za-z0-9_-]/g, "").slice(0, 40) });
        teams = null; await load(team.id, mod?.id); note = r.text;
      });
      case "rprop": return perform("rprop:" + val + ":" + extra, async () => {
        await request("/api/console/memory", { action: extra, id: Number(val) });
        await loadWork(work.id); note = extra === "accept" ? "采纳了，下一次派活起就带上。" : "不要了。";
      });
      case "lpause": return save("lpause",{action:"long",long:{...longOut(longDraft(team.long)),paused:!team.long.paused}},team.long.paused?"已继续，按时检查。":"已暂停，到点也不叫醒它。");
      case "gplan": draft.gates.plan=!draft.gates.plan; break;
      case "gdesign": draft.gates.design=!draft.gates.design; break;
      case "grelease": draft.gates.release=!draft.gates.release; break;
      case "vtab": v.tab=val; if(val==="done") return perform("reload", loadWorks); break;
      case "vrefresh": return perform("vrefresh", loadCommits);
      case "vsel": v.sel=v.list.commits[Number(val)]; break;
      case "vshow": {
        const c=v.list.commits[Number(val)];
        if (v.shows[c.commit]) { delete v.shows[c.commit]; break; }
        return perform(id, async () => { v.shows[c.commit]=(await wpost({op:"show",commit:c.commit})).text; });
      }
      case "vdirty": v.dirtyOpen=!v.dirtyOpen; break;
      case "vunfile": v.files.splice(Number(val),1); break;
      case "vagain": {
        const w=(works||[]).find(x=>x.id===Number(val));
        if (!w) break;
        return perform(id, async () => {
          v.tab="local"; v.branch=w.branch||"";
          try { await loadCommits(); } catch (e) { v.branch=""; await loadCommits(); }
          v.sel=v.list.commits.find(c=>c.commit===w.version) || {commit:w.version,short:w.version.slice(0,7),subject:w.title,at:w.commit_at};
          v.goal="";
          note="已选中 "+w.code+" 验的版本 "+w.version.slice(0,7)+"。写一个新的验收目标；和原来的目标一样时会打开原任务，不会重复派发。";
        });
      }
      case "vnext":
        if (!v.sel || !v.goal.trim()) { error="请选一个提交，再写一句想验收什么。"; break; }
        return perform(id, async () => { v.info=await wpost({op:"info",module:mod.id}); if(!v.info.members.some(m=>m.id===v.member)) v.member=v.info.members[0]?.id||0; v.step=2; });
      case "vback": v.step=1; break;
      case "vmode": v.manual=val==="manual"; break;
      case "vdraft": case "vstart": {
        const st=v.info.states.find(x=>x.id===v.member)||{};
        const manualNow=v.manual || v.info.visible || !!st.auto_problem;
        return perform(key, async () => {
          const r=await wpost({op:"pick",module:mod.id,pick:{member:v.member,commit:v.sel.commit,branch:v.branch||"",goal:v.goal,manual:manualNow,draft:key==="vdraft",request:v.request,materials:v.files.map(f=>({path:f.path,sha256:f.sha256,size:f.size}))}});
          reset(); verify=null; mode="workView"; supp=null; showReport=false; allLog=false;
          await loadWork(r.id);
          note=r.existing ? "这个版本和验收目标已经送验过，已打开原任务，不会重复派发。" : key==="vdraft" ? "已存为草稿，没有调用 AI。" :
            work.mode==="manual" ? "已生成 IDE 交接指令。复制后在 IDE 里由你发出，复制不算已派发。" : ["ready","running"].includes(work.state) ? "已开始独立验收：AgentRelay 核对工具、会话和额度后在验收成员的会话里开始。" : "任务已创建，核对还没有通过，见下方原因。";
        });
      }
      case "supp": supp={items:{}}; break;
      case "rllist": case "rlpick": case "rlplan": case "rlnew": case "rlok": case "rlcancel": case "rlpause": case "rlstatus": case "rlreconfirm": case "rlmanual": case "rlnote": case "rlrollback": case "rlrecheck": case "rleval": case "rlview": case "rlcfg": case "rlchanges": case "rlitem": { const r = relKey(key, val); if (r && r.then) return r; break; }
      case "lpopt": case "lpmode": case "lpev": case "lpchoose": case "lpdev": case "lpsupp": case "lprecheck": { const r = loopKey(key, val); if (r && r.then) return r; break; }
      case "scancel": supp=null; break;
      case "sres": {
        const c=suppItems(work)[Number(val)];
        if (c) suppOf(c.item).result=extra;
        break;
      }
      case "sunfile": {
        const c=suppItems(work)[Number(val)];
        if (c && supp.items[c.item]) supp.items[c.item].file=null;
        break;
      }
      case "ssubmit": {
        // Only the checks the owner touched, each with a result and a
        // record; one that is not complete keeps everything and says so
        // on its row (nothing is taken as passed, nothing dropped).
        const items=suppItems(work).filter(c=>suppTouched(supp.items[c.item]));
        supp.tried=true;
        if (!items.length) { error="请至少为一项选结果，并写明怎么核对的、看到了什么。"; break; }
        if (items.some(c=>suppProblem(supp.items[c.item]))) break;
        const checks=items.map(c=>{ const x=supp.items[c.item]; return {item:c.item,result:x.result,record:x.record,file:x.file?.path||"",sha256:x.file?.sha256||""}; });
        return workAct(id,"evidence",{checks}).then(()=>{ if(!error){ supp=null; note="补验结果已记入证据，标为手动提交。"; draw(); } });
      }
      case "report": showReport=!showReport; break;
      case "evfail": {
        const row=document.querySelector(".tm-ev tr.tm-fail");
        if (row) { row.scrollIntoView({block:"center"}); row.focus({preventScroll:true}); }
        return;
      }
      case "alllog": allLog=!allLog; break;
      case "ntab": ntab = { ...ntab, tab: val, node: "" }; break;
      case "gnode": ntab = { ...ntab, node: val }; break;
      case "reload": reset(); works = null; return open(true);
      case "section":
        section = val; reset();
        if (val === "work") return perform("reload", loadWorks);
        if (val === "bench") { loadStats(); refreshDigest(); }
        if (val === "rules") loadRules();
        if (val === "members") { mstats = null; loadMstats(); refreshDigest(); }
        break;
      case "workNew": reset(); mode = "workNew"; startIntake(); break;
      case "workBack": reset(); work = null; section = "work"; return perform("reload", loadWorks);
      case "watch": reset(); mode = "watch"; watch = { id: Number(val), v: null, error: "", text: "", key: rid() }; loadWatch().then(draw); break;
      case "aside": {
        const text = (watch.text || "").trim();
        if (!text) { watch.error = "先写一句要对它说的话。"; break; }
        return perform("aside", async () => {
          try { watch.v = await request(api + "/session", { member: watch.id, text, key: watch.key }); watch.text = ""; watch.key = rid(); watch.error = ""; note = watch.v && watch.v.running ? "记下了。它做完手上这一步就会读到，读完团队才往下走。" : "记下了。它下次开工时会读到这句话。";
            const box = document.getElementById("tm-aside"); if (box) box.value = ""; }
          catch (e) { watch.error = e.message; }
        });
      }
      case "watchBack": reset(); watch = null; section = "members"; break;
      case "watchRefresh": return perform("watchRefresh", loadWatch);
      case "workOpen": reset(); mode = "workView"; reportText = ""; work = null; fallbackOpen = false; supp = null; showReport = false; allLog = false; verify = null;
        review = null; viewing = 0; answers = null; history = false; need = null; pv = null; lp = null; return perform("reload", () => loadWork(Number(val)));
      case "needNew": reset(); created = false; mode = "need"; verify = null; startNeed(); break;
      case "npick": need.pickMember = !need.pickMember; break;
      case "nunfile": need.files.splice(Number(val), 1); break;
      case "ndraft": case "nsend": {
        if (!need.goal.trim()) { error = "请写一句想让团队完成什么。"; break; }
        const n = need;
        return perform(key, async () => {
          const r = await wpost({ op: "need", module: n.module, need: { member: n.member, goal: n.goal, draft: key === "ndraft", request: n.request, materials: n.files.map(f => ({ path: f.path, sha256: f.sha256, size: f.size })) } });
          reset(); need = null; mode = "workView"; review = null; viewing = 0; answers = null; history = false; showReport = false; allLog = false;
          await loadWork(r.id);
          note = r.existing ? "同样的需求已经交给团队了，已打开原来的需求，不会重复派发。" : key === "ndraft" ? "已存为草稿，没有调用 AI。" :
            manual(work) ? "已生成交给产品成员的交接指令。复制后在 IDE 里由你发出，复制不算已派发。" : "已交给产品成员。只启动产品成员，不会改动项目代码。";
        });
      }
      case "nhistory": history = !history; break;
      default: if (key.startsWith("pv")) { const r = productKey(key, val); if (r && r.then) return r; if (r) break; }
      case "nview": viewing = Number(val); review = null; break;
      case "nrevise": review = { screen: "", text: "" }; break;
      case "nrcancel": review = null; break;
      case "nrsend": if (!review.text.trim()) { error = "请写清楚要改什么。"; break; } return needDecide("revise", { text: review.text, screen: review.screen });
      case "napprove": {
        const d = curDesign(work);
        if (d.kind === "plan") {
          if (!confirm("批准方案第 " + d.version + " 版？产品成员会按这个方案画设计稿，研发不会开始。")) break;
          return needDecide("approve", {});
        }
        if (!confirm("批准设计第 " + d.version + " 版并交给研发？只授权按这一版开发，不包含推送、合并或发布。" + (manual(work) || team.ide_visible ? "批准后只生成交接指令，由你在 IDE 里发送。" : "批准后研发成员会在独立副本里自动开始，可能使用额度。"))) break;
        return needDecide("approve", {});
      }
      case "nans": { const d = curDesign(work), q = d.questions[Number(val)]; answers[q.q] = q.options[Number(extra)].label; break; }
      case "nanswer": return needDecide("answer", { answers, text: need?.extra || "" });
      case "npreview": need = need || {}; need.preview = !need.preview; break;
      case "wrefresh": return perform("wrefresh", () => loadWork(work.id));
      case "noop": break;
      case "wpreview":
        return perform("wpreview", async () => {
          intake.preview = null; intake.fields = null; intake.dupe = null;
          const pv = await wpost({ op: "preview", module: Number(intake.module), file: intake.file });
          intake.preview = pv; intake.fields = previewFields(pv); intake.file = pv.file;
        });
      case "wdraft": case "wcreate": {
        const problem = intakeProblem();
        if (problem) { error = problem; break; }
        const f = intake.fields;
        return perform(key, async () => {
          const r = await wpost({ op: "create", module: Number(intake.module), intake: { member: Number(f.member), file: intake.preview.file, sha256: intake.preview.sha256,
            title: f.title, source: f.source, version: f.version.trim(), basis: f.basis, round: Number(f.round),
            deliverables: f.deliverables.split("\n"), draft: key === "wdraft", request: intake.request } });
          reset(); intake = null; mode = "workView";
          await loadWork(r.id);
          note = r.existing ? "这个版本已经送验过，已打开原任务。" : key === "wdraft" ? "已存为草稿。" : work.state === "ready" && manual(work) ? "已创建验收任务，生成了任务包和交接指令。复制后在 IDE 里由你发出，复制不算已派发。" : ["ready", "running"].includes(work.state) ? "已创建验收任务并生成任务包，正在自动开始。" : "任务已创建，核对还没有通过，见下方原因。";
        });
      }
      case "wact": {
        if (val === "cancel" && !confirm("确认取消协作任务 " + work.code + "「" + work.title + "」？取消后不能恢复，之后送回的报告只记入历史；交接目录里的文件保留。")) break;
        if (val === "retry" && !confirm("换一次尝试？原尝试的任务包和交接指令作废，它之后送回的报告不再计入；" + (team.ide_visible || work.mode === "manual" ? "会生成新的任务包和交接指令，由你在 IDE 里开始。" : "AgentRelay 会用新的任务包自动开始。"))) break;
        if (val === "continue" && !confirm(`让研发继续做第 ${work.step.round + 1} 轮？研发会从已批准的设计重新做，在新副本里实现，会耗用研发成员的额度。第 ${work.step.round} 轮没做完的副本和交付说明都保留。` + (team.ide_visible || work.mode === "manual" ? "会生成新的交接指令，由你在 IDE 里开始。" : "AgentRelay 会自动开始。"))) break;
        if (val === "stop" && !confirm("立即停止 " + work.code + " 的这次执行？已做的改动留在原处，任务转为已暂停；之后可以在 IDE 里接着做，或点「恢复」再派发一次。")) break;
        return workAct(id, val);
      }
      case "wreport": return workAct(id, "report", val === "file" ? { from_file: true } : { text: reportText });
      case "wcopy": {
        const text = work.instruction;
        let refused = false;
        // The page is drawn again when perform ends, so the instruction is
        // selected after that, or the selection would be lost.
        return perform("wcopy", async () => {
          try { await navigator.clipboard.writeText(text); }
          catch (e) {
            refused = true;
            throw new Error("浏览器没有允许复制。指令已选中，请按 ⌘C 复制。");
          }
          await wpost({ op: "act", action: { task: work.id, revision: work.revision, kind: "copy", request: rid() } });
          await loadWork(work.id);
          note = "已复制交接指令。复制不算派发：请在 IDE 里打开验收成员的会话，粘贴后由你发出。";
        }).then(() => {
          const box = refused && document.getElementById("tm-instruction");
          if (box) { box.focus(); box.select(); }
        });
      }
      case "cancel": reset(); break;
      case "create": reset(); openNewTeam(); break;
      case "edit": mode=key; draft={name:team.name,handoff:team.handoff,visible:!!team.ide_visible,gates:{plan:team.gates?.plan!==false,design:team.gates?.design!==false,release:team.gates?.release!==false},long:longDraft(team.long)}; rc=null; return perform("rcload", loadRc);
      case "rcadd": rc.envs.push({ name: "", production: false }); break;
      case "rcdel": rc.envs.splice(Number(val), 1); break;
      case "rcprod": rc.envs[Number(val)].production = !rc.envs[Number(val)].production; break;
      case "rcsave": return perform("rcsave", async () => {
        const r = await wpost({ op: "release_config", release_config: { program: rc.program.trim(), envs: rc.envs.map(e => ({ name: e.name.trim(), production: !!e.production })) } });
        rc.saved = r.config; note = "已保存发布执行程序，SHA-256 " + r.config.sha256.slice(0, 12) + "…。";
      });
      case "renameModule": case "addModule": case "copyModule":
        mode=key;draft={module_name:key==="renameModule"?mod.name:""};
        if(key==="copyModule") draft.members=mod.members.map(m=>({...m,id:0,session:""}));
        break;
      case "member": case "copy": {
        const a=mod.members.find(m=>m.id===Number(val));
        startMember(!a ? baseMember("custom") : key==="copy" ? {...a,id:0,session:"",name:a.name+" 副本"} : {...a});
        break;
      }
      case "tool":
        if (member.tool!==val) {
          Object.assign(member,{tool:val,model:"",effort:"",session:"",daily:0,per_task:0});
          strategy="default"; typed=false; source="private"; sessions=[];query="";
        }
        break;
      case "cm":
        if (member.tool!=="custom" || member.model!==val) {
          if (member.tool!=="custom") Object.assign(member,{daily:0,per_task:0});
          Object.assign(member,{tool:"custom",model:val,effort:"",session:""});
          strategy="default"; source="private"; sessions=[];query="";
        }
        break;
      case "strategy":
        strategy=val;
        if(val==="default") { member.model="";typed=false;if(member.tool==="kiro") member.effort="";else keepEffort(member); }
        break;
      case "source":
        if(source!==val) {member.session="";source=val;query="";}
        if(val==="existing") return readSessions();
        break;
      case "sessions":return readSessions();
      case "models": loadModels(member.tool,true); break;
      case "bind": member.session=sessions[Number(val)].id;break;
      case "back":step--;break;
      case "next":error=next();break;
      case "submit":return submit();
      case "remove":case "delete":case "deleteModule":{
        const target=key==="remove" ? "成员「"+mod.members.find(a=>a.id===member.id).name+"」" : key==="delete" ? "团队「"+team.name+"」及所有模块和成员" : "模块「"+mod.name+"」及其中的成员";
        if(confirm("确认移除"+target+"的配置？会解除相关绑定，保留会话记录和本地文件。此操作无法撤销。"))
          return save(id,{action:key,member:member?{id:member.id}:undefined},"已移除"+target+"的配置。");
        break;
      }
    }
    draw();
  }
  // 看原图：在页面里盖一层，不另开窗口；关闭按钮、Esc、点空白处都能关。
  function closeZoom(){
    document.querySelector(".tm-zoom")?.remove();
    document.removeEventListener("keydown",zoomKey);
  }
  function zoomKey(e){ if(e.key==="Escape") closeZoom(); }
  document.addEventListener("click",e=>{
    const z=e.target.closest(".tm a[data-zoom]");
    if(z){
      e.preventDefault();
      closeZoom();
      const o=document.createElement("div");
      o.className="tm-zoom";
      o.setAttribute("role","dialog");
      o.setAttribute("aria-label","原图");
      o.innerHTML='<button type="button" class="b pri tm-zoom-x">关闭</button><img alt="原图">';
      o.querySelector("img").src=z.getAttribute("href");
      o.addEventListener("click",ev=>{ if(ev.target.tagName!=="IMG") closeZoom(); });
      document.body.append(o);
      o.querySelector("button").focus();
      document.addEventListener("keydown",zoomKey);
      return;
    }
    const b=e.target.closest(".tm [data-team]");
    if(b && !b.disabled) handle(b.dataset.team);
  });
  // The manual fallback stays open across the view's refreshes.
  document.addEventListener("toggle",e=>{
    const c=e.target.classList;
    if(c?.contains("tm-fallback")) fallbackOpen=e.target.open;
    else if(c?.contains("tm-more")) moreOpen=e.target.open;
    else if(c?.contains("tm-adv")&&draft) draft.adv=e.target.open;
  },true);
  document.addEventListener("input",e=>{
    const el=e.target;
    if(el.closest?.(".tm")&&el.dataset.lf&&draft?.long&&el.tagName==="INPUT"&&el.type!=="time"){
      const k=el.dataset.lf, l=draft.long, m=/^k(name|target|unit)-(\d+)$/.exec(k);
      if(m&&l.krs[Number(m[2])]){ l.krs[Number(m[2])][m[1]]=el.value; return; }
      if(k==="goal"){ const was=!!l.goal.trim(); l.goal=el.value; if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-lf="goal"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } }
      return;
    }
    if(el.id==="tm-aside"&&watch){ watch.text=el.value; return; }
    if(el.closest(".tm")&&el.dataset.wf&&intake){
      if(el.dataset.wf==="file") intake.file=el.value; else if(intake.fields) intake.fields[el.dataset.wf]=el.value;
      return;
    }
    if(el.closest(".tm")&&el.dataset.vf&&verify){
      const was=!!String(verify[el.dataset.vf]||"").trim(); verify[el.dataset.vf]=el.value;
      if(was!==!!el.value.trim()) { const pos=el.selectionStart; draw(); const again=document.querySelector(`.tm [data-vf="${el.dataset.vf}"]`); if(again){ again.focus(); again.setSelectionRange(pos,pos); } }
      return;
    }
    if(el.closest(".tm")&&el.dataset.sf!==undefined&&supp&&work){
      const c=suppItems(work)[Number(el.dataset.sf)];
      if(c){ const s=suppOf(c.item); const was=!!s.record.trim(); s.record=el.value;
        if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector(`.tm [data-sf="${el.dataset.sf}"]`); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } }
      return;
    }
    if(el.closest(".tm")&&el.dataset.nf){
      const k=el.dataset.nf;
      if(k==="rtext"&&review){ const was=!!review.text.trim(); review.text=el.value; if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-nf="rtext"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } return; }
      if(k==="extra"){ need=need||{}; need.extra=el.value; return; }
      if(k==="lptext"){ lpOf().text=el.value; return; }
      if(k==="pvtext"){ const st=pvOf(); const was=!!st.text.trim(); st.text=el.value; if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-nf="pvtext"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } return; }
      if(k==="pvoverall"){ const st=pvOf(); const was=!!st.overall.trim(); st.overall=el.value; if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-nf="pvoverall"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } return; }
      if(k==="goal"&&need){ const was=!!need.goal.trim(); need.goal=el.value; if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-nf="goal"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } return; }
    }
    if(el.closest(".tm")&&el.dataset.rf&&rc){
      const k=el.dataset.rf;
      if(k==="program"){ const was=!!rc.program.trim(); rc.program=el.value; if(was!==!!el.value.trim()){ const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-rf="program"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } } return; }
      const m=/^env-(\d+)$/.exec(k); if(m&&rc.envs[Number(m[1])]) rc.envs[Number(m[1])].name=el.value;
      return;
    }
    if(el.closest(".tm")&&el.dataset.wr){
      const was=!!reportText.trim(); reportText=el.value;
      if(was!==!!reportText.trim()) draw();
      return;
    }
    const key=el.dataset.tf;
    if(!key||el.tagName==="SELECT") return;
    if(key==="btext"){ if(bl) bl.text=el.value; fitBox(el); return; }
    if(key==="ttext"){ tk.text=el.value; fitBox(el); return; }
    if(key==="blmodel"&&blSet){ blSet.model=el.value; return; }
    if(key==="wbgoal"){ goal=el.value; if(job&&!job.chosen&&!job.change&&!job.butler){ const r=guessFlow(goal), g=prefer(r); job.raw=r; if(g!==job.flow){ job.flow=job.guess=g; const c=document.getElementById("wb-flowcard"); if(c) c.innerHTML=flowCard(job); } } return; }
    if(rulesOf&&key==="ruletext"){ rulesOf.text=el.value; return; }
    if(rulesOf&&key==="ruleadd"){ rulesOf.add=el.value; return; }
    if(key==="bq"){ board.q=el.value; const pos=el.selectionStart; draw(); const again=document.querySelector('.tm [data-tf="bq"]'); if(again){ again.focus(); again.setSelectionRange(pos,pos); } return; }
    if(nt&&key==="ntname"){ nt.name=el.value; nt.nameTouched=true; return; }
    if(nt&&key==="ntpath"){ nt.typing=el.value; return; }
    if(key==="query"){query=el.value;document.getElementById("tm-sessions").innerHTML=sessionList();return;}
    (member||draft)[key]=el.value;
  });
  document.addEventListener("change",e=>{
    const el=e.target,k=el.dataset.tf,v=el.value;
    if(el.closest?.(".tm")&&el.dataset.lf&&draft?.long&&(el.tagName==="SELECT"||el.type==="time")){
      const f=el.dataset.lf, l=draft.long, m=/^kop-(\d+)$/.exec(f);
      if(m&&l.krs[Number(m[1])]) l.krs[Number(m[1])].op=v;
      else if(f==="week_day") l.week_day=Number(v);
      else if(f==="daily"||f==="week_at"){ const n=minutes(v); if(n!==null) l[f]=n; }
      return;
    }
    if(el.closest?.(".tm")&&el.dataset.up&&!busy){
      const [what,i]=el.dataset.up.split(":");
      error=note="";
      return perform("upload", async () => {
        if (what==="material") { const out=await uploadFiles(el,0); verify.files.push(...out.map(f=>({...f}))); return; }
        if (what==="needfile") { const out=await uploadFiles(el,0,need.request); need.files.push(...out.map(f=>({...f}))); return; }
        const c=suppItems(work)[Number(i)];
        const out=await uploadFiles(el,work.id);
        if(c&&out[0]) suppOf(c.item).file=out[0];
      });
    }
    if(!k||el.tagName!=="SELECT"||busy) return;
    error=note="";
    if(k==="bwho"){ board.who=Number(v); draw(); return; }
    if(k==="bltool"&&blSet){ blSet.tool=v; blSet.model=""; if(v!=="kiro") loadModels(v); draw(); return; }
    if(k==="blmodel"&&blSet){ blSet.model=v; draw(); return; }
    if(/^jobtool-\d+$/.test(k)&&job?.hire){ const a=job.hire[Number(k.slice(8))]; a.tool=v; a.model=""; a.effort=""; if(v!=="kiro") loadModels(v); draw(); return; }
    if(/^jobmodel-\d+$/.test(k)&&job?.hire){ const a=job.hire[Number(k.slice(9))]; a.model=v; a.effort=""; draw(); return; }
    if(/^blmm-(model|effort)-[a-z]+$/.test(k)&&bl){ const [,what,role]=k.split("-"), r=blCur(), m=r?.plan&&blMembers(r.plan,bl.flow||r.plan.flow).find(x=>x.role===role); if(!m) return;
      const cur={...blPick(m)}; cur[what]=v; if(what==="model"){ if(m.tool==="kiro"&&!v) cur.effort=""; else if(m.tool!=="kiro"&&cur.effort&&!blEfforts(m.tool,v).includes(cur.effort)) cur.effort=""; } bl.mm[role]=cur; draw(); return; }
    if(k==="nproject"){ const t=teams.find(x=>x.project===v); if(t){ pick(t.id); startNeed(); } draw(); return; }
    if(k==="nteam"){ pick(Number(v)); startNeed(); draw(); return; }
    if(k==="nmodule"){ pick(team.id,Number(v)); startNeed(); draw(); return; }
    if(k==="nmember"){ need.member=Number(v); draw(); return; }
    if(k==="rscreen"&&review){ review.screen=v; draw(); return; }
    if(k==="vbranch"){ verify.branch=v; verify.sel=null; verify.shows={}; return perform("vrefresh", loadCommits); }
    if(k==="vmember"){ verify.member=Number(v); draw(); return; }
    if(k==="rlenv"){ rlOf().env=v; draw(); return; }
    if(k==="wmodule"){ intake.module=Number(v); intake.preview=null; intake.fields=null; draw(); return; }
    if(k==="wmember"){ intake.fields.member=Number(v); draw(); return; }
    if(k==="team") { pick(Number(v)); works=null; if(section==="work") return perform("reload", loadWorks); }
    else if(k==="module") pick(team.id,Number(v));
    else if(k==="role"){
      const old=roles[member.role],fresh=baseMember(v);
      for(const [i,key] of ["name","deliverable","prompt"].entries()) if(!member[key]||member[key]===old[i]) member[key]=fresh[key];
      if (member.role!==v && member.session) {
        member.session="";source="private";sessions=[];
        note="角色已变化，已切换到新的专属会话。保存后才会解除原绑定。";
      }
      member.role=v;
    } else if(k==="model_pick"){
      typed=v==="other:"; member.model=typed?"":v; keepEffort(member);
    } else {
      (member||draft)[k]=v;
      if(k==="model") { if(member.tool==="kiro") member.effort="";else keepEffort(member); }
    }
    draw();
  });
  // While a task is starting or running, the open view follows it (the
  // local console API only; no model is asked).
  const moving = w => w.state === "running" || w.state === "review" && isNeed(w) || (w.state === "ready" && !w.reason && !manual(w));
  setInterval(() => {
    if (busy || window.ARK?.K?.tab !== "teams" || document.hidden) return;
    if (mode === "watch" && watch && watch.v && watch.v.running) loadWatch().then(() => {
      // The box keeps what is being typed and where the cursor is.
      const a = document.activeElement, focused = a && a.id === "tm-aside", s0 = focused ? a.selectionStart : 0, s1 = focused ? a.selectionEnd : 0;
      draw();
      const b = focused && document.getElementById("tm-aside");
      if (b) { b.focus(); b.setSelectionRange(s0, s1); }
    }, () => {});
    else if (mode === "workView" && work && moving(work)) { const was = work.state + work.step.id; loadWork(work.id).then(() => { if (work.state + work.step.id !== was) note = ""; draw(); }, () => {}); }
    else if (!mode && section === "work" && works && works.some(moving)) loadWorks().then(draw, () => {});
  }, 4000);
  // 管家在想: the recommendation is read again every 2 seconds until it is
  // ready (the seconds go on meanwhile).
  setInterval(() => {
    if (!busy && window.ARK?.K?.tab === "teams" && !document.hidden && mode === "workView" && work && bl?.taskFor === work.id && !job && !blSee) {
      const t = tkTalk();
      if (t.notes.some(n => n.state === "thinking") || t.recs.some(r => r.state === "thinking")) { const a = document.activeElement; if (!(a && a.dataset?.tf === "ttext")) loadButler(); }
      return;
    }
    if (busy || window.ARK?.K?.tab !== "teams" || document.hidden || mode || section !== "bench" || job || blSee) return;
    if (blCur()?.state === "thinking" || (bl?.v?.notes || []).some(n => n.kind === "qa" && n.state === "thinking")) {
      const a = document.activeElement, typing = a && a.dataset?.tf === "btext";
      if (!typing) loadButler();
    }
  }, 2000);
  // Enter sends to the butler; Shift+Enter is a new line.
  document.addEventListener("keydown", e => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229 && e.target?.dataset?.tf === "ttext" && e.target.closest(".tm")) { e.preventDefault(); tk.text = e.target.value; handle("tsay"); return; }
    if (e.key !== "Enter" || e.shiftKey || e.isComposing || e.keyCode === 229 || e.target?.dataset?.tf !== "btext" || !e.target.closest(".tm")) return;
    e.preventDefault();
    if (bl) bl.text = e.target.value;
    handle("blask");
  });
  // ---- 团队页的概览 (v7 09-team): the project's teams, the goals with their
  // stages, the members and what each is on, the handoff record and the
  // conversations of the project.
  const ROLE_AV = { product: ["产", "pm"], dev: ["研", "be"], qa: ["验", "qa"], research: ["调", "fe"], ops: ["运", "fe"], custom: ["成", "fe"] };
  const TOOL_CHIP = { kiro: "kiro-cli", codex: "Codex", claude: "Claude Code" };
  const hm = ms => { const d = new Date(ms); return String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0"); };
  const md = ms => { const d = new Date(ms); return `${d.getMonth() + 1} 月 ${d.getDate()} 日`; };
  const svg = n => `<svg class="i s" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  // 长期团队 on the team's page (09b-team-long): the goal and its key
  // results, the reports, the regular checks.
  const longWhen = ms => { if (!ms) return ""; const d = new Date(ms), t = new Date(); const day = Math.round((new Date(d.getFullYear(), d.getMonth(), d.getDate()) - new Date(t.getFullYear(), t.getMonth(), t.getDate())) / 864e5);
    return (day === 0 ? "今天" : day === 1 ? "明天" : day === -1 ? "昨天" : (d.getMonth() + 1) + "-" + d.getDate() + " " + WEEK[d.getDay()]) + " " + hm(ms); };
  function longCards(l) {
    const kr = k => { const read = k.value !== null && k.value !== undefined;
      return `<div class="ar-kr"><div class="ar-row"><b>${esc(k.name)}</b><span class="ar-note">目标 ${esc(opText(k.op))} ${esc(num(k.target))}${esc(k.unit)}</span></div>
        <div class="ar-krv ${!read ? "" : k.value !== null && overOf(k) ? "bad" : "ok"}">${read ? esc(num(k.value)) + `<small>${esc(k.unit)}</small>` : "—"}</div>
        <div class="ar-note">${esc(read ? (k.note || "读于 " + longWhen(k.read_at)) : "还没读数")}</div></div>`; };
    const goal = `<div class="card ar-box ar-long"><div class="ar-boxh">${svg("spark")}<h2>长期目标</h2><span class="ar-note">不会「做完」，一直盯着；读数由它每次检查时记下</span></div>
      <div class="ar-lgoal">${esc(l.goal)}</div>
      ${l.krs.length ? `<div class="ar-krs">${l.krs.map(kr).join("")}</div>` : `<div class="ar-note">还没有关键结果。${btn("edit", "去团队设置加", "link")}</div>`}</div>`;
    const rep = r => { const [tag, tone] = r.state !== "done" ? ["没查成", "gray"] : r.over ? ["越线 " + r.over + " 项", "warn"] : r.kind === "weekly" ? ["小结", "blue"] : ["正常", "ok"];
      const body = r.state !== "done" ? r.error : [r.summary, r.advice && r.advice !== r.summary ? "建议：" + r.advice : ""].filter(Boolean).join("　");
      const asks = r.state === "done" && !r.decision && (r.over || (r.kind === "weekly" && r.advice));
      const done = r.decision === "dev" ? `<div class="ar-note ar-gap8">已交给研发 · ${esc("T-" + r.need_task)} <button type="button" class="b link" data-a="kwork:${r.need_team}:${r.need_task}">打开</button></div>` : r.decision === "skip" ? `<div class="ar-note ar-gap8">你选了先不管</div>` : "";
      const acts = asks ? `<div class="tm-row ar-gap8 ar-left">${btn("chk:" + r.id + ":dev", r.over ? "交给研发" : "交给研发排", r.over ? "pri" : "")}${btn("chk:" + r.id + ":skip", r.over ? "先不管" : "知道了")}</div>` : "";
      return `<div class="ar-rp"><span class="ar-note">${esc(longWhen(r.at))}</span><div><div class="ar-row"><b>${r.kind === "weekly" ? "每周小结" : "每日检查"}</b><span class="pill ${tone}">${esc(tag)}</span></div><div class="ar-evt">${esc(body || "（没有写结论）")}</div>${done}${acts}</div></div>`; };
    const rs = l.reports || [];
    const reports = `<div class="card ar-box"><div class="ar-boxh">${svg("doc")}<h2>最近的汇报</h2></div>${rs.length ? rs.map(rep).join("") : `<div class="ar-note">还没有汇报。${l.next ? "第一次检查：" + esc(longWhen(l.next)) + "。" : ""}</div>`}</div>`;
    const row = (k, v) => `<div class="ar-kv"><span>${k}</span><b>${esc(v)}</b></div>`;
    const sched = `<div class="card ar-box"><div class="ar-boxh">${svg("bolt")}<h2>定期检查</h2>${l.paused ? `<span class="pill warn">已暂停</span>` : ""}</div>
      ${row("每天", l.daily < 0 ? "不做每日检查" : hhmm(l.daily) + (l.quiet ? " 检查，越线才发" : " 检查，正常也发一条"))}
      ${row("每周", l.week_day < 0 ? "不发小结" : WEEK[l.week_day] + " " + hhmm(l.week_at) + " 发小结")}
      ${row("越线时", l.night ? "马上告诉你，夜里也发" : "马上告诉你，夜里留到早上")}
      ${row("下一次", l.paused ? "暂停中" : l.next ? longWhen(l.next) : "没有设检查时间")}
      <div class="ar-note ar-gap8">时间到了由 AgentRelay 在本地叫醒成员，不到点不花 token。</div>
      <div class="tm-row ar-gap8">${btn("lpause", l.paused ? "继续" : "暂停")}${btn("edit", "改时间")}</div></div>`;
    return { left: goal + reports, right: sched };
  }
  const overOf = k => ({ "<": !(k.value < k.target), "<=": !(k.value <= k.target), ">": !(k.value > k.target), ">=": !(k.value >= k.target) })[k.op];
  // ---- 团队工作台 (v24 14b): a team's first page, a row of tabs over it
  // (工作台 · 任务 · 成员 · 流程 · 规矩 · 设置). The four numbers come from
  // the records (?stats=), the rest from the console's digest. A new team
  // has no members: they are hired with its first task (交活 → 招人).
  let stats = null, rulesOf = null, nt = null, job = null, goal = "";
  // 第二批: the board's view and filters (任务), the members' numbers over
  // 30 days (成员, /api/console/members) and the member being let go (请走).
  let board = { view: "board", who: 0, q: "" }, mstats = null, fire = null;
  const WB_TABS = [["bench", "工作台", "home"], ["work", "任务", "doc"], ["members", "成员", "users"], ["flow", "流程", "swap"], ["rules", "规矩", "book"], ["set", "设置", "set"]];
  const NEEDED = ["product", "dev", "qa"]; // the need flow's roles, in order
  // 多种流程 (v25 15a): the flows a task may take, the roles each needs and
  // how its steps read. guessFlow picks one from the words, on this Mac.
  // 管家直接答 and 调研整理 (v27 17a) are read-only: the butler answers by
  // itself (no task), or a research member delivers a report.
  const FLOWS = {
    answer: { name: "管家直接答", why: "只读，我自己看一下就能答，不派成员", roles: [], fresh: true },
    research: { name: "调研整理", why: "只读，交一份文档或表格给你看；不合进 main", roles: ["research"], fresh: true },
    feature: { name: "新功能", why: "要出方案和设计稿、改好几处", roles: ["product", "dev", "qa"] },
    small: { name: "小改动", why: "改一处、不用出设计稿", roles: ["dev", "qa"] },
    fix: { name: "修问题", why: "你报了一个问题：先复现再修，补测试", roles: ["dev", "qa"] },
    solo: { name: "一个人干", why: "一位研发从头做到尾，自测完给你看，没有单独验收", roles: ["dev"] },
  };
  const JOB_FLOWS = () => Object.entries(FLOWS).filter(([k]) => k !== "answer");
  const guessFlow = g => { const t = (g || "").trim();
    if (/修|闪退|崩溃|报错|出错|不对|不能用|打不开|失败|bug|BUG|Bug|错误/.test(t)) return "fix";
    if (/加一个|新做|新增|新建|做一个|页面|功能|模块/.test(t) || t.length > 40) return "feature";
    return "small"; };
  // 你换过的会记住: the team's last two changes of a pick to the same flow
  // (flow_prefs, from the server) come first. 一个人干 is never picked.
  const prefer = raw => team?.flow_prefs?.[raw] || raw;
  const recTag = (j, k) => k !== j.guess ? "" : `<span class="wb-rec">${j.butler ? "管家推荐的" : j.raw && j.raw !== j.guess ? "你上两次都换成了这种" : "按这件事挑的"}</span>`;
  const flowSteps = f => { const g = team.gates || {}, who = r => { const a = allMembers().find(x => x.role === r); return a ? av(a) : ""; };
    const step = (t, r, mine) => `<span class="${mine ? "me" : ""}">${r ? who(r) : ""}${t}</span>`;
    const rel = step("合进 main" + (g.release !== false ? " · 你看" : ""), "", g.release !== false);
    if (f === "answer") return "";
    const list = f === "feature" ? [step("产品出方案和设计稿" + (g.design !== false ? " · 你看" : ""), "product", g.design !== false), step("研发做", "dev"), step("验收测", "qa"), rel]
      : f === "research" ? [step("调研出报告", "research"), step("你看结论", "", true)]
      : f === "solo" ? [step("研发做完自测", "dev"), step("你看结果 · 合进 main", "", true)]
      : f === "fix" ? [step("研发复现和修", "dev"), step("验收复验", "qa"), rel] : [step("研发做", "dev"), step("验收测", "qa"), rel];
    return `<div class="wb-steps">${list.join("<em>›</em>")}</div>`; };
  function flowCard(j) {
    if (j.change) return `<div class="wb-opts" role="radiogroup" aria-label="怎么做">${JOB_FLOWS().map(([k, f]) => `<button type="button" role="radio" aria-checked="${j.flow === k}" class="wb-op ${j.flow === k ? "on" : ""}" data-team="jobflow:${k}" ${busy ? "disabled" : ""}><span class="wb-rd"></span><span><b>${f.name}</b>${recTag(j, k)}<small>${f.why}</small>${flowSteps(k)}</span></button>`).join("")}</div>`;
    const f = FLOWS[j.flow];
    return `<div class="wb-pick2"><div class="wb-pt"><b>${f.name}</b>${j.flow === j.guess && !j.chosen ? recTag(j, j.flow) : ""}${btn("jobchange", "换一种 ▾", "link wb-push")}</div><small>${f.why}</small>${flowSteps(j.flow)}</div>`;
  }
  const ROLE_DO = { product: "出方案和设计稿", dev: "照设计稿做，自测", qa: "跑测试，对照设计稿验收", research: "读资料，写结论和对比" };
  const digestOf = () => (window.ARK.K.teams || []).find(x => x.id === team?.id) || { works: [], events: [], chats: [], handoffs: 0 };
  const allMembers = () => (team?.modules || []).flatMap(m => m.members);
  const liveWork = w => !["closed", "cancelled"].includes(w.state);
  const refreshDigest = () => { window.ARK.K.teamsAt = 0; return window.ARK.load(draw); };
  async function loadStats() {
    const id = team?.id;
    if (!id) return;
    try { const v = await request(api + "?stats=" + id); if (team?.id === id) { stats = v; stats.team = id; } } catch (e) { stats = null; }
    draw();
  }
  function benchHead(tab) {
    const path = tilde(team.project), d = digestOf();
    const wait = d.works.filter(w => digestRow(w).owner).length, live = d.works.filter(liveWork).length;
    const ms = allMembers().length, n = { work: live, members: ms };
    const tabs = WB_TABS.map(([k, t, i]) => `<button type="button" role="tab" aria-selected="${tab === k}" class="wb-tab ${tab === k ? "on" : ""}" data-team="${k === "set" ? "edit" : "section:" + k}" ${busy ? "disabled" : ""}>${svg(i)}${t}${n[k] ? `<span class="wb-c ${k === "work" && wait ? "o" : ""}">${n[k]}</span>` : ""}</button>`).join("");
    return `<div class="wb-head"><span class="wb-logo" aria-hidden="true">${esc((projectName(team.project) || team.name).slice(0, 1).toUpperCase())}</span><div><h1>${esc(team.name)}</h1>
      <div class="wb-meta"><span title="${esc(team.project)}">${esc(path)}</span>${ms ? `<span>成员 ${ms} 位</span>` : ""}${live ? `<span>${live} 件在做</span>` : ""}${team.created_at ? `<span>${since(team.created_at)}</span>` : ""}</div></div>
      </div><div class="wb-tabs" role="tablist">${tabs}</div>`;
  }
  const since = ms => { const d = Math.floor((new Date().setHours(0, 0, 0, 0) - new Date(ms).setHours(0, 0, 0, 0)) / 864e5); return d < 1 ? "今天建好" : "来了 " + d + " 天"; };
  // spark is a small line of values (no inline style: an SVG path).
  function spark(vals, tone = "") {
    if (!vals || vals.length < 2) return `<svg class="wb-sp" viewBox="0 0 220 30" aria-hidden="true"><line x1="0" y1="27" x2="220" y2="27" class="wb-dash"/></svg>`;
    const mx = Math.max(...vals) || 1, st = 220 / (vals.length - 1);
    const d = vals.map((v, i) => `${i ? "L" : "M"}${(i * st).toFixed(1)},${(27 - v / mx * 24).toFixed(1)}`).join(" ");
    return `<svg class="wb-sp ${tone}" viewBox="0 0 220 30" preserveAspectRatio="none" aria-hidden="true"><path d="${d}"/></svg>`;
  }
  const hours = ms => ms >= 36e5 ? (Math.round(ms / 36e5 * 10) / 10) + "" : Math.max(1, Math.round(ms / 6e4)) + "";
  const hourUnit = ms => ms >= 36e5 ? "小时 / 件" : "分钟 / 件";
  function kpis() {
    const s = stats && stats.team === team.id ? stats : null;
    const k = (label, val, unit, sub, cls, sp) => `<div class="card wb-kpi"><div class="wb-kl">${label}</div><div class="wb-kv"><b>${val}</b><small>${unit}</small></div><div class="wb-kd ${cls}">${sub}</div>${sp}</div>`;
    if (!s) return `<div class="wb-kpis">${["这两周做完", "一次通过", "平均用时", "花掉的额度"].map(l => k(l, "…", "", "正在读", "flat", spark(null))).join("")}</div>`;
    const days = s.days.map(x => x.done), q = window.ARK.K.data?.quota;
    const diff = s.done - s.done_prev;
    const pass = s.done ? Math.round((s.done - s.reworked) / s.done * 100) : null;
    const faster = s.avg && s.avg_prev ? s.avg_prev - s.avg : 0;
    const pct = q && q.known && q.limit > 0 ? Math.round(s.month / q.limit * 1000) / 10 : null;
    return `<div class="wb-kpis">` +
      k("这两周做完", s.done, "件", s.done || s.done_prev ? (diff > 0 ? `比上两周多 ${diff} 件` : diff < 0 ? `比上两周少 ${-diff} 件` : "和上两周一样") : "还没有", diff < 0 ? "bad" : s.done ? "" : "flat", spark(s.done ? days : null)) +
      k("一次通过", pass === null ? "—" : pass, pass === null ? "" : "%", pass === null ? "做完第一件后算" : s.reworked ? `返工 ${s.reworked} 件` : "都没返工", pass === null ? "flat" : "", spark(s.done ? s.days.map(x => x.rework) : null, "bad")) +
      k("平均用时", s.avg ? hours(s.avg) : "—", s.avg ? hourUnit(s.avg) : "", !s.avg ? "做完第一件后算" : faster > 6e4 ? `比上两周快 ${hours(faster)} ${faster >= 36e5 ? "小时" : "分钟"}` : faster < -6e4 ? `比上两周慢 ${hours(-faster)} ${-faster >= 36e5 ? "小时" : "分钟"}` : "AI 干活的时间", faster < -6e4 ? "bad" : s.avg ? "" : "flat", spark(null)) +
      k("花掉的额度", pct !== null ? pct : Math.round(s.month * 10) / 10, pct !== null ? "% · 本月" : "额度 · 本月", s.done && s.month ? `每件约 ${pct !== null ? Math.round(pct / Math.max(1, s.done) * 10) / 10 + "%" : Math.round(s.month / s.done * 10) / 10}` : s.month ? "这个月派活、检查和复盘" : "建团队不花额度", "flat", spark(null)) + `</div>`;
  }
  // chart is 这两周: done and rework per day, as SVG bars.
  function chart() {
    const s = stats && stats.team === team.id ? stats : null;
    if (!s) return "";
    const mx = Math.max(1, ...s.days.map(x => x.done + x.rework)), w = 640 / s.days.length, h = 96;
    const bars = s.days.map((x, i) => {
      const dh = x.done / mx * h, rh = x.rework / mx * h, X = (i * w + 4).toFixed(1), W = (w - 8).toFixed(1);
      return (x.done ? `<rect class="wb-bd" x="${X}" y="${(h - dh).toFixed(1)}" width="${W}" height="${dh.toFixed(1)}" rx="3"/>` : `<rect class="wb-b0" x="${X}" y="${h - 3}" width="${W}" height="3" rx="1.5"/>`) +
        (x.rework ? `<rect class="wb-br" x="${X}" y="${(h - dh - rh - 2).toFixed(1)}" width="${W}" height="${rh.toFixed(1)}" rx="2"/>` : "");
    }).join("");
    const labels = s.days.map((x, i) => `<span>${i === s.days.length - 1 ? "今天" : new Date(x.at).getDate()}</span>`).join("");
    return `<div class="card wb-sec"><div class="wb-h2"><h2>这两周</h2><span class="wb-lg"><i></i>做完<i class="r"></i>返工</span></div>
      <svg class="wb-chart" viewBox="0 0 640 ${h}" preserveAspectRatio="none" role="img" aria-label="这两周每天做完和返工的件数">${bars}</svg><div class="wb-xl">${labels}</div></div>`;
  }
  const av = a => { const [t, cls] = ROLE_AV[a.role] || ROLE_AV.custom; return `<span class="av ${cls} wb-av">${t}</span>`; };
  function memberSide(d) {
    const ms = allMembers();
    const rows = ms.map(a => {
      const mine = d.works.filter(w => w.step?.member?.id === a.id && liveWork(w));
      const wait = mine.find(w => digestRow(w).owner), run = mine.find(w => ["running", "ready", "waiting"].includes(w.state));
      const [cls, st, desc] = wait ? ["wt", "等你", (wait.code ? wait.code + " " : "") + wait.title] : run ? ["run", "在做", (run.code ? run.code + " " : "") + run.title] :
        mine[0] ? ["idle", "排着", (mine[0].code ? mine[0].code + " " : "") + mine[0].title] : ["idle", "空闲", a.deliverable || ""];
      return `<div class="wb-mr">${av(a)}<div><b>${esc(a.name)}</b> <small class="wb-tool">${esc(TOOL_CHIP[a.tool] || a.tool)}</small><small>${esc(desc)}</small></div><span class="wb-st ${cls}">${st}</span></div>`;
    }).join("");
    const live = d.works.filter(liveWork).length, bv = bl?.team === team.id ? bl.v : null;
    const butler = `<div class="wb-mr">${blAv()}<div><b>管家</b> <small class="wb-tool">${esc(bv ? (tools[bv.tool] || "") : "")}</small><small>常驻${live ? " · 盯着 " + live + " 件活" : ""}</small></div><span class="wb-st run">在岗</span></div>`;
    return `<div class="card wb-sec"><div class="wb-h2"><h2>成员<span class="wb-n">${ms.length || ""}</span></h2>${btn("section:members", "管理 ›", "link")}</div>${butler}${rows || `<p class="wb-em">还没有成员。跟管家说第一件事，它按这件事推荐招谁；招来的人留在团队里接后面的活。</p>`}</div>`;
  }
  function recentSide(d) {
    const ev = d.events.slice(0, 6).map(e => `<div class="wb-ev"><span class="wb-tm">${esc(hm(e.at))}</span><div>${esc(e.code ? e.code + " " : "")}${esc(e.title)}<small>${esc(e.text)}</small></div></div>`).join("");
    return `<div class="card wb-sec"><div class="wb-h2"><h2>最近</h2></div>${ev || `<p class="wb-em">团队建好了，还没有交接。</p>`}</div>`;
  }
  const wrow = (w, act) => { const r = digestRow(w); const cur = r.stages.findIndex(x => x.now);
    const bar = `<span class="wb-stg" aria-hidden="true">${r.stages.map((x, i) => `<i class="${x.done ? "d" : i === cur ? "n" : ""}"></i>`).join("")}</span>`;
    const who = w.step?.member ? av(allMembers().find(a => a.id === w.step.member.id) || { role: "custom" }) : "";
    return `<div class="wb-wr"><span class="wb-code">${esc(w.code || "")}</span><div class="wb-tt"><b>${esc(w.title)}</b><small>${esc(r.next || r.label)}</small></div>${act ? btn("workOpen:" + w.id, "去看") : bar + who + btn("workOpen:" + w.id, "打开", "link")}</div>`; };
  // ---- 团队管家 (v26 16a): the team's resident butler replaces 从这里开始
  // and ＋交活. The owner says what to do; the butler (the best model on
  // this Mac, one read-only turn) recommends the flow and the members:
  // 就这么办 hires the missing ones and sends it, 我来配 opens the 交活
  // dialog. Its greeting is put together here from the digest (no model).
  let bl = null, blSee = false, blSet = null;
  const BL_NAME = { product: "产品", dev: "研发", qa: "验收", research: "调研" };
  // mm: the models the owner changed on the card, by role; mmOpen the
  // member whose model picker is open.
  function ensureButler() { if (team && (!bl || bl.team !== team.id)) { bl = { team: team.id, v: null, error: "", text: "", say: 0, req: rid(), flow: "", change: false, mm: {}, mmOpen: "" }; loadButler(); } }
  async function loadButler() {
    const id = team?.id;
    if (!id) return;
    const task = mode === "workView" && work && bl?.taskFor === work.id ? work.id : 0;
    try { const v = await request(api + "/butler?team=" + id + (task ? "&task=" + task : "")); if (bl?.team === id) { bl.v = v; bl.error = ""; bl.skew = Date.now() - (v.now || Date.now()); } }
    catch (e) { if (bl?.team === id) bl.error = e.message; }
    draw();
  }
  const blCur = () => { const r = bl?.team === team?.id ? bl.v?.recs?.[0] : null; return r && (r.state === "thinking" || r.state === "ready") ? r : null; };
  const blTag = () => { const v = bl?.v; return v ? `<span class="bt-tag">${esc(v.short)}${v.auto ? " · 最好的" : ""}</span>` : ""; };
  const blAv = (cls = "") => `<span class="av bt wb-av ${cls}" aria-hidden="true">管</span>`;
  const blMsg = html => `<div class="bt-msg">${blAv("s")}<div class="bt-body">${html}</div></div>`;
  // The members a plan uses for flow: the plan's own for its roles, the
  // others resident when the team has one, else to hire.
  function blMembers(p, flow) {
    const roleList = FLOWS[flow]?.roles || ["dev", "qa"];
    const ms = allMembers(), dflt = ms[0]?.tool || Object.keys(tools).find(t => ready(t, team.project)) || "kiro";
    return roleList.map(role => {
      const mine = ms.find(a => a.role === role), given = (p.members || []).find(m => m.role === role);
      const pick = { model: given?.model || "", effort: given?.effort || "", model_why: given?.model_why || "" };
      if (mine) return { role, tool: mine.tool, why: given?.why || ROLE_DO[role], member: mine.id, name: mine.name, hire: false, ...(given?.member === mine.id || given?.tool === mine.tool ? pick : {}) };
      return { role, tool: given?.tool || dflt, why: given?.why || ROLE_DO[role], hire: true, ...pick };
    });
  }
  // The model a member of the card runs this task with: the owner's change,
  // else the butler's pick, else (a resident) its own.
  const EFFORT_NAME = { minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高" };
  const modelShort = id => { if (!id) return "默认"; const l = id.toLowerCase(), k = ["opus", "sonnet", "haiku"].find(x => l.includes(x));
    if (!k) return id; const v = []; for (const x of id.match(/\d+/g) || []) { if (x.length >= 4) break; v.push(x); } return k[0].toUpperCase() + k.slice(1) + (v.length ? " " + v.join(".") : ""); };
  function blPick(m) {
    const o = bl.mm[m.role]; if (o) return o;
    const own = m.member ? allMembers().find(a => a.id === m.member) : null;
    return m.model || m.effort ? { model: m.model || (m.effort ? own?.model || "" : ""), effort: m.effort } : { model: own?.model || "", effort: own?.effort || "" };
  }
  const blEfforts = (tool, model) => tool === "kiro" ? (model ? (view.configured.kiro?.efforts || ["low", "medium", "high", "xhigh", "max"]) : []) : effortsOf({ tool, model }).map(e => e.id);
  function blModelChip(m) {
    const k = blPick(m), open = bl.mmOpen === m.role;
    const label = modelShort(k.model) + " · " + (EFFORT_NAME[k.effort] || "默认");
    const why = bl.mm[m.role] ? "你改的" : m.model_why || (m.model || m.effort ? "" : m.hire ? "用工具默认的" : "用成员自己的设置");
    const chip = `<div class="bt-mdl"><button type="button" class="bt-chip mdl" data-team="blmm:${m.role}" aria-expanded="${open}" aria-label="${esc((m.name || BL_NAME[m.role]) + "这件活用的模型：" + label)}" ${busy ? "disabled" : ""}>${esc(label)} ▾</button>${why ? `<small>${esc(why)}</small>` : ""}</div>`;
    if (!open) return { chip, picker: "" };
    const list = listOf(m.tool).filter(x => x.id), es = blEfforts(m.tool, k.model);
    const own = m.member ? allMembers().find(a => a.id === m.member) : null;
    const picker = `<div class="bt-mm">${select("blmm-model-" + m.role, "模型", k.model, [["", own ? "成员自己的（" + (modelName(own) || "工具默认") + "）" : "工具默认模型"], ...list.map(x => [x.id, x.name && x.name !== x.id ? x.name : x.id]), ...(k.model && !list.some(x => x.id === k.model) ? [[k.model, k.model]] : [])])}
      ${es.length ? select("blmm-effort-" + m.role, "思考强度", k.effort, [["", "默认"], ...es.map(e => [e, (EFFORT_NAME[e] || e) + "（" + e + "）"])]) : `<small>${m.tool === "kiro" ? "Kiro 要先选模型才能调强度。" : "这个模型不能调强度。"}</small>`}
      <small>只对这件活生效，不改成员本身的设置。</small></div>`;
    return { chip, picker };
  }
  const blTime = m => !m ? "" : m < 60 ? `约 ${m} 分钟` : m < 1440 ? `约 ${Math.max(1, Math.round(m / 30) / 2)} 小时` : `约 ${Math.round(m / 720) / 2} 天`;
  const blCost = c => { if (!c) return ""; const q = window.ARK.K.data?.quota; return q && q.known && q.limit > 0 ? `约 ${Math.max(0.1, Math.round(c / q.limit * 1000) / 10)}%` : `约 ${Math.round(c * 10) / 10}`; };
  function blGreeting(d) {
    const ms = allMembers(), wait = d.works.filter(w => digestRow(w).owner), doing = d.works.filter(w => liveWork(w) && !digestRow(w).owner);
    if (!ms.length && !d.works.length) return blMsg(`<p>我是这个团队的管家。跟我说要做什么，我按这件事推荐走哪种流程、用哪几位成员；你不满意可以自己配。</p>`);
    const h = new Date().getHours(), hi = h >= 5 && h < 11 ? "早。" : h >= 18 && h < 23 ? "晚上好。" : "";
    const done = d.works.filter(w => w.state === "closed").length, codes = doing.slice(0, 3).map(w => w.code || w.title).join("、");
    const parts = [done && `今天团队做完 ${done} 件`, doing.length && `${esc(codes)}${doing.length > 3 ? " 等 " + doing.length + " 件" : ""} 还在做`].filter(Boolean);
    const first = parts.length ? hi + parts.join("，") + "。" : `${hi}现在团队手上没活，跟我说要做什么。`;
    const asks = wait.slice(0, 3).map(w => { const r = digestRow(w); return `<div class="bt-ask"><span>${esc(w.code ? w.code + " " : "")}<b>${esc(w.title)}</b>${r.next ? "：" + esc(r.next) : ""}</span>${btn("workOpen:" + w.id, "去看", "pri")}</div>`; }).join("");
    // 管家替你办的 (16a-bench): what it did by the rules in the last 18 hours.
    const notes = bl?.v?.notes || [], did = notes.filter(n => n.kind === "done").slice(-5);
    const didBox = did.length ? `<div class="bt-did">${did.map(n => `<div>${svg("check")}<span>${esc(n.text)}<small> · ${esc(hm(n.at))}${n.night ? " · 没打扰你" : ""}</small></span></div>`).join("")}</div>` : "";
    return blMsg(`<p>${first}</p>${didBox}`) + (wait.length ? blMsg(`<p>有 ${wait.length} 件要你定${wait.length > 3 ? "，先看这 3 件" : ""}：</p>${asks}`) : "") + blAsks(notes);
  }
  // 先问你 (16a-coord): what the butler is not sure of, with its options.
  function blAsks(notes) {
    const open = notes.filter(n => n.kind === "ask" && n.state === "open");
    if (!open.length) return "";
    return blMsg(`<p>${open.length > 1 ? `有 ${open.length} 件我拿不准，要你定：` : "有一件我拿不准，要你定："}</p>${open.map(n => `<div class="bt-q"><p>${esc(n.text)}</p><div class="tm-row bt-acts">${(n.options || []).map((o, i) => btn("blpick:" + n.id + ":" + i, o, i ? "" : "pri")).join("")}</div></div>`).join("")}`);
  }
  const blMd = t => esc(t).replace(/\*\*(.+?)\*\*/g, "<b>$1</b>").replace(/\n/g, "<br>");
  // 问管家: today's questions and answers, oldest first.
  function blQA(notes) {
    return notes.filter(n => n.kind === "qa").slice(-4).map(n => `<div class="bt-me">${esc(n.text)}</div>` + (n.state === "thinking" ?
      blMsg(`<div class="bt-think" role="status"><span class="bt-dots" aria-hidden="true"><i></i><i></i><i></i></span>管家在想…<small>${Math.max(0, Math.round((Date.now() - (bl.skew || 0) - n.at) / 1000))} 秒</small></div>`) :
      blMsg(`<div class="bt-ans bt-md">${blMdFull(n.answer)}</div>${/没有调用 AI）$/.test(n.answer || "") ? "" : `<div class="tm-row bt-acts">${btn("blwork:" + n.id, "这是要做的事？让管家推荐", "link")}</div>`}`))).join("");
  }
  // The quick asks (16a-bench): 现在怎么样, where the first task under way is, the week's credits.
  const blChips = d => { const run = d.works.find(w => w.state === "running") || d.works.find(liveWork);
    return ["现在怎么样", run ? (run.code || "") + " 卡在哪" : "", "这周花了多少"].filter(x => x && !/^ /.test(x)); };
  function blThinking(r) {
    const s = Math.max(0, Math.round((Date.now() - (bl.skew || 0) - r.at) / 1000));
    return blMsg(`<div class="bt-think" role="status"><span class="bt-dots" aria-hidden="true"><i></i><i></i><i></i></span>管家在想：在读项目里和这件事有关的地方，看团队里谁合适…<small>${s} 秒</small></div>
      <div class="tm-row bt-acts">${btn("blmanual", "我来配")}<small>等不及可以先自己配</small></div>`);
  }
  function blRecCard(r) {
    const p = r.plan;
    if (p.flow === "answer" && !bl.flow) return blAnswer(r, true);
    const flow = bl.flow || p.flow, f = FLOWS[flow], ms = blMembers(p, flow), hires = ms.filter(m => m.hire);
    const opts = bl.change ? `<div class="wb-opts bt-opts" role="radiogroup" aria-label="换一种流程">${Object.entries(FLOWS).map(([k, x]) => `<button type="button" role="radio" aria-checked="${flow === k}" class="wb-op ${flow === k ? "on" : ""}" data-team="blflow:${k}" ${busy ? "disabled" : ""}><span class="wb-rd"></span><span><b>${x.name}</b>${k === p.flow ? `<span class="wb-rec">管家推荐的</span>` : x.fresh ? `<span class="wb-rec new">新</span>` : ""}<small>${x.why}</small></span></button>`).join("")}</div>` : "";
    const rows = ms.map(m => { const { chip, picker } = blModelChip(m);
      return `<div class="bt-mem">${av({ role: m.role })}<div><b>${esc(m.name || BL_NAME[m.role])}</b><small>${esc(m.hire ? "新招 · " + m.why : m.why)}</small></div><span class="bt-chip">${esc(tools[m.tool] || m.tool)}</span>${chip}<span class="bt-chip ${m.hire ? "hire" : "stay"}">${m.hire ? "招一位" : "常驻"}</span></div>${picker}`; }).join("");
    const t = flow === p.flow ? blTime(p.minutes) : "", c = flow === p.flow ? blCost(p.credits) : "";
    const meta = [t && `预计 <b>${t}</b>`, c && `额度 <b>${c}</b>`, flow === p.flow && p.saving ? `比都用 Opus 省 <b>约 ${p.saving}%</b>` : "", hires.length ? `要招 <b>${hires.map(m => BL_NAME[m.role]).join("、")}</b>` : `团队里的人都在，<b>不用招</b>`].filter(Boolean).join("<span></span>");
    const go = hires.length ? `招${hires.map(m => BL_NAME[m.role]).join("、")}，开始` : "就这么办";
    const why = flow === p.flow ? p.why : f.why;
    return blMsg(`<p>${esc(flow === p.flow ? p.say : `换成「${f.name}」：${f.why}。`)}</p>
      <div class="bt-card">${r.fallback ? `<small class="wb-one w">管家没想出来，按字挑的${r.error ? "（" + esc(r.error) + "）" : ""}。</small>` : ""}<small class="bt-k">按这件事推荐的</small>
        <div class="bt-flow"><b>${f.name}</b>${btn("blchange", bl.change ? "收起 ▴" : "换一种 ▾", "")}</div>${opts}<p class="bt-why">${esc(why)}</p>${flowSteps(flow)}
        <div class="bt-mems">${rows}</div><div class="bt-meta">${meta}</div>
        <div class="tm-row bt-acts">${btn("blok", go, "pri")}${btn("blmanual", "我来配")}${btn("blsay", "都不对，我补一句")}${btn("bldrop", "先不办", "link")}<small class="wb-push">管家自己想用 ${esc(bl.v?.short || "最好的模型")}；干活的模型按活挑</small></div></div>`);
  }
  // 管家直接答 (17a-answer): what it read and answered by itself, with
  // the table copyable, then the ways to do the part it did not do. live:
  // the answer still waits (its options can be chosen).
  const blMdFull = t => window.ARChat?.md ? window.ARChat.md(t) : `<p>${blMd(t)}</p>`;
  function blAnswer(r, live) {
    const p = r.plan, cost = blCost(r.credits);
    const foot = `<div class="bt-af"><small>管家自己读的 · 只读，没改任何文件${cost ? " · 花了" + esc(cost) + " 额度" : ""}</small>${btn("blsee", "看会话", "link")}</div>`;
    const first = blMsg(`<p>${blMd(p.say)}</p><div class="bt-ans bt-md">${blMdFull(p.answer || "")}</div>${foot}`);
    const os = p.options || [];
    if (!live) return first + (os.length ? blMsg(`<small class="wb-em">${r.state === "accepted" ? "你选过做法了" : "这次没有往下做"}。</small>`) : "");
    if (!os.length) return first + blMsg(`<div class="tm-row bt-acts">${btn("blopt:" + r.id + ":-1", "知道了", "pri")}${btn("blsay", "我补一句")}${btn("blflow:research", "要一份完整报告", "link")}</div>`);
    const card = (o, i) => `<div class="bt-opt"><b>${esc(o.title)}</b>${o.tag ? `<span class="bt-tg ${o.tone}">${esc(o.tag)}</span>` : ""}<small>${esc(o.desc || "")}</small>
      <div>${btn("blopt:" + r.id + ":" + i, o.button || (o.goal ? "按这个做" : "就这样"), i === 0 && o.goal ? "pri" : "")}</div></div>`;
    return first + blMsg(`<p>${esc(p.ask || "剩下的怎么做？选一个，我再推荐谁来做。")}</p><div class="bt-opts3">${os.map(card).join("")}<div class="bt-opt"><b>都不对</b><small>你自己说怎么做，管家按你说的再推荐。</small><div>${btn("blsay", "我补一句")}</div></div></div>`);
  }
  // blOption is a way chosen on an answer: the answer is done with; a way
  // with a sentence is recommended for next (i -1: 知道了).
  async function blOption(id, i) {
    const r = blCur();
    if (!r || r.id !== id) return;
    const o = (r.plan.options || [])[i];
    const about = mode === "workView" && work && r.from === work.id ? work.id : 0;
    await perform("blopt:" + id + ":" + i, async () => {
      await blDecide(r, "accepted", "answer");
      // In the task's conversation: a way taken on a read-only answer still waiting ends it.
      if (about && work.delivered === "read" && work.state === "pending") { await wpost({ op: "act", action: { task: work.id, revision: work.revision, kind: "close", request: rid() } }); await loadWork(work.id); }
      await loadButler(); });
    if (error) return;
    if (o?.goal) return blAsk("work", about ? `接着 ${work.code}（${(work.goal || "").slice(0, 60)}）：${o.goal}` : o.goal, about);
    note = "好，就这样。";
    draw();
  }
  // blPast is the answer before the current one (or, with none current,
  // the latest), shown above so its table stays in sight.
  function blPast() {
    const recs = bl?.v?.recs || [], cur = blCur(), i = cur ? recs.findIndex(x => x.id === cur.id) + 1 : 0, r = recs[i];
    return r && r.plan?.flow === "answer" && ["accepted", "dropped"].includes(r.state) && Date.now() - r.at < 18 * 36e5 ? `<div class="bt-me">${esc(r.goal)}</div>` + blAnswer(r, false) : "";
  }
  function butlerBox(full) {
    ensureButler();
    const d = digestOf(), r = blCur();
    const body = bl?.error && !bl.v ? `<p class="wb-em">${esc(bl.error)}</p>` : !bl?.v ? `<p class="wb-em">正在读…</p>` :
      r ? blPast() + `<div class="bt-me">${esc(r.goal)}</div>` + (r.state === "thinking" ? blThinking(r) : blRecCard(r)) : blGreeting(d) + blPast() + blQA(bl.v.notes || []);
    const qThinking = (bl?.v?.notes || []).some(n => n.kind === "qa" && n.state === "thinking");
    const chips = !r && bl?.v && !qThinking ? `<div class="tm-row bt-chips">${blChips(d).map((c, i) => `<button type="button" class="bt-chip q" data-team="blchip:${i}" ${busy ? "disabled" : ""}>${esc(c)}</button>`).join("")}</div>` : "";
    // 都不对，我补一句: the box is open for the one that waits.
    const say = r?.state === "ready" && bl?.say === r.id;
    const off = (!!r && !say) || busy || qThinking;
    return `<div class="card bt ${full ? "full" : ""}"><div class="bt-head">${blAv()}<div><b>管家</b><small>团队常驻 · 推荐成员和流程、帮你盯着卡住的活</small></div><span class="wb-push"></span>${blTag()}${btn("blsee", "看会话", "link")}</div>
      <div class="bt-log">${body}${chips}</div>
      <div class="bt-in"><textarea data-tf="btext" rows="1" maxlength="2000" placeholder="${say ? (r.plan?.flow === "answer" ? "写你想怎么做。发出后上面的选项就不用选了" : "补一句。管家连上面这件的原话一起重新推荐，这条作废") : r ? "先处理上面这件，或点「我补一句」" : "跟管家说要做什么，或者问问现在怎么样…"}" aria-label="跟管家说要做什么" ${off ? "disabled" : ""}>${esc(bl?.text || "")}</textarea>
        <button type="button" class="b pri bt-send" data-team="blask" aria-label="发给管家" ${off ? "disabled" : ""}>${busy === "blask" ? "…" : svg("send")}</button></div></div>`;
  }
  // blAsk is a sentence to the butler: the server answers a question and
  // recommends for anything else (op q or work forces one way).
  async function blAsk(op = "say", said, about = 0) {
    const text = (said ?? bl?.text ?? "").trim();
    if (!text) { error = "先写一句要团队做什么，或者要问的。"; return draw(); }
    // 补一句 on the one that waits: an answer is taken as it is, a recommendation is dropped and asked again with the sentence.
    const cur = said === undefined && bl?.say ? blCur() : null, rest = cur && cur.id === bl.say && cur.state === "ready" ? cur : null;
    if (rest) about = mode === "workView" && work && rest.from === work.id ? work.id : 0;
    await perform("blask", async () => {
      let goal = text;
      if (rest) {
        if (rest.plan?.flow === "answer") await blDecide(rest, "accepted", "answer");
        else { await blDecide(rest, "dropped"); goal = Array.from(rest.goal).slice(0, 200).join("") + "（补充：" + text + "）"; }
        bl.say = 0;
      }
      const a = await request(api + "/butler", { op, team: team.id, goal, request: bl.req, about });
      if (said === undefined) bl.text = "";
      if (about) { bl.req = rid(); await loadButler(); return; }
      bl.req = rid(); bl.flow = ""; bl.change = false; bl.mm = {}; bl.mmOpen = "";
      if (a.kind === "rec") bl.v = { ...bl.v, recs: [a.rec, ...(bl.v?.recs || []).filter(x => x.id !== a.rec.id)] };
      else bl.v = { ...bl.v, notes: [...(bl.v?.notes || []).filter(x => x.id !== a.note.id), a.note] };
    });
  }
  const blDecide = (r, state, flow = "", task = 0) => request(api + "/butler", { op: "decide", rec: r.id, state, flow, task });
  async function blAccept() {
    const r = blCur();
    if (!r?.plan) return;
    const flow = bl.flow || r.plan.flow, ms = blMembers(r.plan, flow), hires = ms.filter(m => m.hire);
    // The models picked for this task: a hire is hired with its; a resident
    // runs this task with it, its own configuration unchanged.
    const models = {};
    for (const m of ms) { const k = blPick(m), own = m.member ? allMembers().find(a => a.id === m.member) : null;
      if (!m.hire && (k.model || "") === (own?.model || "") && (k.effort || "") === (own?.effort || "")) continue;
      if (k.model || k.effort) models[m.role] = { model: k.model || "", effort: m.tool === "kiro" && !k.model ? "" : k.effort || "" }; }
    job = { goal: r.goal, step: "ask", hire: null, request: rid(), flow, guess: flow, raw: "", chosen: true, change: false, rec: r.id, quiet: true, models };
    if (hires.length) job.hire = hires.map(m => { const a = baseMember(m.role, BL_NAME[m.role], roles[m.role][1]), k = blPick(m); a.tool = m.tool; a.model = k.model || ""; a.effort = m.tool === "kiro" && !k.model ? "" : k.effort || ""; return { ...a, on: true }; });
    await (hires.length ? hireAndSend() : sendJob());
    if (job?.quiet) { job = null; draw(); }
  }
  async function blManual() {
    const r = blCur();
    if (!r) return;
    await perform("blmanual", async () => { await blDecide(r, "manual"); });
    if (error) return;
    let flow = r.plan ? bl.flow || r.plan.flow : prefer(guessFlow(r.goal));
    if (flow === "answer") flow = "research";
    goal = r.goal;
    job = { goal: r.goal, step: "ask", hire: null, request: rid(), flow, guess: flow, raw: flow === "solo" ? "" : flow, chosen: false, change: false, rec: r.id, butler: !!r.plan };
    loadButler();
  }
  // 看会话: what the butler answered for the last recommendations.
  function blSeeDialog() {
    const recs = (bl?.v?.recs || []).filter(r => r.state !== "thinking");
    const st = { ready: "等你定", accepted: "照办了", manual: "你自己配的", dropped: "先不办" };
    const kept = r => r.state === "accepted" || r.state === "manual";
    const items = recs.map(r => `<div class="bt-see"><div class="tm-row"><b>${esc(r.goal)}</b><span class="wb-push wb-em">${esc(hm(r.at))} · ${st[r.state] || ""}${r.forgotten ? " · 不再参考" : ""}</span></div>
      ${kept(r) ? `<div class="tm-row">${btn("blforget:" + r.id + ":" + (r.forgotten ? "0" : "1"), r.forgotten ? "恢复参考" : "别再参考这条", "link")}<small>${r.forgotten ? "管家下次推荐不再看这一条，记录还留在这里。" : "输错了的话，点它，管家下次推荐就不会把这句当成你做过的事。"}</small></div>` : ""}
      ${r.reply ? `<pre>${esc(r.reply)}</pre>` : `<p class="wb-em">${esc(r.error || "没有回答")}${r.fallback ? "，按字挑的" : ""}</p>`}</div>`).join("");
    const pf = Object.entries(team?.flow_prefs || {});
    const prefs = pf.length ? `<div class="tm-tip">管家记住了你换过的流程：${esc(pf.map(([a, b]) => "按字像「" + (FLOWS[a]?.name || a) + "」的活，你都换成了「" + (FLOWS[b]?.name || b) + "」").join("；"))}。<div class="tm-row">${btn("blforgetprefs", "忘掉这些")}<small>只清掉记住的偏好，已经交出去的活不动。</small></div></div>` : "";
    return `<div class="k-modal-bg"><div class="k-modal wb-dlg bt-dlg" role="dialog" aria-label="管家的会话"><div class="wb-dh"><h4>管家的会话</h4>${btn("blseeclose", "✕", "link")}</div>
      ${error ? `<div class="tm-tip warn" role="alert">${esc(error)}</div>` : ""}<p class="wb-note">每次推荐是一轮只读的对话：管家读项目、看成员和最近的活，不改任何文件。下面是它最近几次的回答。</p>${prefs}${items || `<p class="wb-em">还没有推荐过。</p>`}</div></div>`;
  }
  // 成员页的管家 (16a-member): its model, its week and what it may do.
  function butlerCard() {
    ensureButler();
    const v = bl?.v, w = v?.week;
    const since = team.created_at ? "来了 " + Math.max(0, Math.floor((Date.now() - team.created_at) / 864e5)) + " 天" : "";
    const model = v ? `<b>${esc(v.label)}</b><small>${v.auto ? "默认用这台 Mac 上最好的" : "你指定的"}（${esc(tools[v.tool] || "还没有连好的工具")}）；推荐和拿不准的事才用模型，例行的事照规矩办，不花额度</small>` : `<small>正在读…</small>`;
    const wk = w ? `<b>推荐 ${w.recs} 次</b><small>${w.credits ? "花了 " + esc(blCost(w.credits).replace("约 ", "")) + " 额度" : "还没花额度"}</small>` : "";
    const acc = w ? w.decided ? `<b>${w.decided} 次里你接受了 ${w.accepted} 次</b><small>你改过的会记住，下次先这么推荐；记错了，在「看会话」里清掉</small>` : `<b>还没有</b><small>跟管家说一件事，它推荐过才算</small>` : "";
    const ok = ["会话被占着：等空出来重派", "报告格式不对：让成员改了重交", "结果不明：换一次尝试", "派活卡住超过平时两倍：去看一眼，告诉你"];
    const ask = ["取消一件活、换流程", "招人、请走成员", "两件活抢同一位成员时排先后", "同一个问题重试两次还没好"];
    const no = ["写代码、替成员干活", "批设计稿、合进 main（关口还是你点）", "改红线和权限"];
    const li = (l, ic, cls) => l.map(x => `<li class="${cls}">${svg(ic)}<span>${esc(x)}</span></li>`).join("");
    return `<div class="bt-row"><div class="card bt-mc"><div class="wb-mch">${blAv("l")}<div><b>管家</b><small>团队常驻${since ? " · " + since : ""} · 不算进成员数</small></div><span class="wb-push"></span>${btn("blset", "调整")}${btn("blsee", "看会话")}</div>
        <div class="bt-kv"><span>模型</span><div>${model}</div></div><div class="bt-kv"><span>这周</span><div>${wk}</div></div><div class="bt-kv"><span>推荐准不准</span><div>${acc}</div></div></div>
      <div class="card bt-can"><h2>它能做什么</h2><small>自己办，办完告诉你</small><ul>${li(ok, "check", "ok")}</ul><small>先问你</small><ul>${li(ask, "hand", "ask")}</ul><small>不做</small><ul>${li(no, "x", "no")}</ul></div></div>`;
  }
  // 调整: the butler's tool and model (默认用最好的).
  function blSetDialog() {
    const s = blSet, v = bl?.v, conn = v?.tools || [];
    const list = s.tool ? listOf(s.tool) : [];
    const modelField = !s.tool ? "" : list.length ? select("blmodel", "模型", s.model, [["", "工具默认模型"], ...list.filter(m => m.id).map(m => [m.id, m.name === m.id ? m.id : m.name + "（" + m.id + "）"])])
      : `<label>模型 ID<input data-tf="blmodel" value="${esc(s.model)}" maxlength="128" placeholder="${s.tool === "claude" ? "例如 opus" : s.tool === "kiro" ? "例如 claude-opus-5.5" : "留空用默认"}" autocomplete="off"></label>`;
    return `<div class="k-modal-bg"><div class="k-modal wb-dlg" role="dialog" aria-label="调整管家"><div class="wb-dh"><h4>管家用哪个模型</h4>${btn("blsetclose", "✕", "link")}</div>
      ${error ? `<div role="alert" class="tm-tip warn">${esc(error)}</div>` : ""}
      ${choice("blauto:1", "用这台 Mac 上最好的（推荐）", !s.tool, v?.auto ? "现在是 " + v.label + "。连上更好的工具后自动换。" : "Claude Code 的 Opus 优先，其次 Kiro 里最新的 Opus，再次 Codex。")}
      ${choice("blauto:0", "指定一个", !!s.tool, "只对这个团队的管家生效。")}
      ${s.tool ? select("bltool", "工具", s.tool, conn.map(t => [t, tools[t]])) + modelField : ""}
      <small class="wb-one">推荐、拿不准的协调、回答问题才用模型；好模型要想十几到几十秒，等不及可以先「我来配」。</small>
      <div class="wb-df">${btn("blsetclose", "取消")}${btn("blsetgo", "保存", "pri")}</div></div></div>`;
  }
  async function blSave() {
    const s = blSet;
    await perform("blsetgo", async () => {
      const v = await request(api + "/butler", { op: "set", team: team.id, tool: s.tool, model: (s.model || "").trim(), effort: "" });
      bl.v = v; blSet = null; note = v.auto ? "管家用这台 Mac 上最好的：" + v.label + "。" : "管家改用 " + v.label + "。";
    });
  }
  // wside is a task in the narrow column: code, title, what is next, the stages.
  const wside = w => { const r = digestRow(w), cur = r.stages.findIndex(x => x.now);
    const bar = `<span class="wb-stg" aria-hidden="true">${r.stages.map((x, i) => `<i class="${x.done ? "d" : i === cur ? "n" : ""}"></i>`).join("")}</span>`;
    return `<button type="button" class="bt-ws" data-team="workOpen:${w.id}" ${busy ? "disabled" : ""}><span class="wb-code">${esc(w.code || "")}</span><span class="wb-tt"><b>${esc(w.title)}</b><small>${esc(r.next || r.label)}</small>${bar}</span></button>`; };
  function bench() {
    const d = digestOf();
    const doing = d.works.filter(liveWork);
    // 长期团队 (09b): the goal, its reports and the regular checks stay on top.
    const lc = team.long ? longCards(team.long) : { left: "", right: "" };
    ensureButler();
    // A recommendation under way takes the whole width (16a-rec).
    if (blCur()) return benchHead("bench") + butlerBox(true);
    const doingBox = `<div class="card wb-sec"><div class="wb-h2"><h2>在做<span class="wb-n">${doing.length || ""}</span></h2>${btn("section:work", "全部任务 ›", "link")}</div>${doing.slice(0, 6).map(wside).join("") || `<p class="wb-em">现在没有在做的。跟管家说一句。</p>`}</div>`;
    return benchHead("bench") + kpis() + `<div class="wb-cols"><div>${lc.left}${butlerBox(false)}</div><div>${lc.right}${memberSide(d)}${doingBox}</div></div>`;
  }
  // flowPage is how a task goes through this team now: the need flow, with
  // who does each step and where it waits for the owner (团队设置的开关).
  // flowPage is how a task goes through this team: each step, who does it
  // and whether it waits for the owner; the switches are the team's gates
  // (团队设置 · 什么时候找你), saved at once.
  function flowPage() {
    const g = team.gates || {}, ms = allMembers(), who = r => ms.find(a => a.role === r);
    const sw = (key, on, label) => `<button type="button" class="tm-sw ${on ? "on" : ""}" role="switch" aria-checked="${on}" aria-label="${esc(label)}" data-team="fgate:${key}" ${busy ? "disabled" : ""}><i></i></button>`;
    const node = (n, title, role, desc, gate) => { const a = who(role);
      const how = gate ? `<div class="wb-fg">${sw(gate[0], gate[1], gate[2])}<span class="wb-gt ${gate[1] ? "" : "auto"}">${gate[1] ? "你看了才往下" : "做完自动往下"}</span></div>` : `<span class="wb-gt auto">做完自动往下</span>`;
      return `<div class="wb-fn"><div class="wb-fh"><span class="wb-k2">${n}</span><b>${title}</b></div><small>${desc}</small><div class="wb-fw">${a ? av(a) + esc(a.name) : `<span class="wb-em">交活时招</span>`}</div>${how}</div>`; };
    const arrow = `<span class="wb-ar" aria-hidden="true">›</span>`;
    const rel = node(0, "合进 main", "dev", "合进 main、打 tag", ["release", g.release !== false, "发布前要我看"]);
    const num = (h, k) => h.replace('<span class="wb-k2">0</span>', `<span class="wb-k2">${k}</span>`);
    const flows = [
      ["新功能", FLOWS.feature.why, [node(1, "方案", "product", "做什么、不做什么、交互流程", ["plan", g.plan !== false, "方案要我看"]), node(2, "设计稿", "product", "照方案画静态稿", ["design", g.design !== false, "设计稿要我看"]),
        node(3, "开发", "dev", "在独立副本里照设计稿做，自测", null), node(4, "测试和修复", "qa", "跑测试；小问题自己修，最多两轮", null), num(rel, 5)], "feature"],
      ["小改动", FLOWS.small.why, [node(1, "开发", "dev", "在独立副本里直接改，自测", null), node(2, "测试和修复", "qa", "按你的话测；小问题自己修", null), num(rel, 3)], "small"],
      ["修问题", FLOWS.fix.why, [node(1, "复现和修", "dev", "先复现，再修，补回归测试", null), node(2, "复验", "qa", "确认修好、没带坏别处", null), num(rel, 3)], "fix"],
      ["调研整理", FLOWS.research.why, [node(1, "调研出报告", "research", "只读：读代码、文档和资料，先写结论再写依据", null),
        `<div class="wb-fn"><div class="wb-fh"><span class="wb-k2">2</span><b>你看结论</b></div><small>收下就结束，报告存进 docs/调研/</small><div class="wb-fw"><span class="wb-em">你</span></div><span class="wb-gt">你看了才往下</span></div>`], "research"],
      ["一个人干", FLOWS.solo.why, [node(1, "做完自测", "dev", "一位研发从头做到尾，自测要做全", null),
        `<div class="wb-fn"><div class="wb-fh"><span class="wb-k2">2</span><b>你看结果</b></div><small>没有单独验收，你同意了才往下</small><div class="wb-fw"><span class="wb-em">你</span></div><span class="wb-gt">你看了才往下</span></div>`, num(rel, 3)], "solo"]];
    const used = k => digestOf().works.filter(w => isNeed(w) && (w.need_flow || "feature") === k).length;
    const lack = roles2 => roles2.filter(r => !who(r)).map(r => roles[r][0]);
    return benchHead("flow") + `<p class="wb-note">交活时按你说的话挑一种，挑完给你看一眼，可以换。开关管哪一步停下来等你，改了只对之后交上来的生效；「合进 main」的开关改代码的四种流程共用；调研整理只读，不合进 main。一个人干和调研整理只能在交活时手动换，或由管家推荐，不会按字挑。红线和合进 main 的授权不受开关影响。</p>` +
      flows.map(([name, why, ns, k]) => { const m = lack(FLOWS[k].roles);
        return `<div class="card wb-sec"><div class="wb-h2"><h2>${name}</h2><span class="wb-em">${why}</span><span class="wb-em wb-push">${m.length ? "还缺 " + esc(m.join("、")) + "，交活时招 · " : ""}用过 ${used(k)} 次</span></div><div class="wb-fl">${ns.join(arrow)}</div></div>`; }).join("");
  }
  async function loadRules() {
    const id = team?.id;
    try { const v = await request("/api/console/memory"); if (team?.id === id) rulesOf = { team: id, list: (v.memories || []).filter(m => m.team === id && m.state !== "forgotten"), edit: rulesOf?.team === id ? rulesOf.edit : 0, text: rulesOf?.team === id ? rulesOf.text : "", add: rulesOf?.team === id ? rulesOf.add : "" }; }
    catch (e) { rulesOf = { team: id, error: e.message, list: [], edit: 0, text: "", add: "" }; }
    draw();
  }
  // rulesPage is the team's own rules (14b-rules): add, edit, forget, and
  // accept or turn down a proposal; everything goes with every dispatch.
  const RULE_KIND = { rule: "规矩", pref: "偏好", pit: "踩过的坑", fact: "项目知识" };
  async function ruleChange(id, c, done) {
    await perform(id, async () => {
      await request("/api/console/memory", { team: team.id, ...c });
      note = done;
      if (rulesOf) { rulesOf.edit = 0; rulesOf.text = ""; if (c.action === "add") rulesOf.add = ""; }
      await loadRules();
    });
  }
  function rulesPage() {
    const r = rulesOf && rulesOf.team === team.id ? rulesOf : null;
    // Read from the project when the team was made: a fact, or a rule with
    // a file as its source; confirmed otherwise is a proposal agreed to.
    const fromProject = m => m.kind === "fact" || /^建团队|\.(md|mdc|txt)$|^\.|\//.test(m.source || "");
    const src = m => m.state === "proposed" ? ["新提议", "new"] : m.origin === "owner" ? ["你说的", "you"] : fromProject(m) ? [m.kind === "fact" ? "项目情况" : "项目里", ""] : ["你同意的", "you"];
    const row = m => { const [t, c] = src(m);
      if (r.edit === m.id) return `<div class="wb-rl"><div><input data-tf="ruletext" value="${esc(r.text)}" maxlength="300" aria-label="改这一条" autocomplete="off"></div><div class="tm-row">${btn("rulesave:" + m.id, "保存", "pri")}${btn("ruleedit:0", "取消")}</div></div>`;
      const acts = m.state === "proposed" ? btn("ruleok:" + m.id, "同意", "pri") + btn("ruleno:" + m.id, "不要") : btn("ruleedit:" + m.id, "改", "link") + btn("rulegone:" + m.id, "忘掉", "link");
      return `<div class="wb-rl"><div>${esc(m.text)}<small>${esc([RULE_KIND[m.kind], m.source, m.state === "proposed" && m.why ? "为什么：" + m.why : ""].filter(Boolean).join(" · "))}</small></div><span class="wb-src ${c}">${t}</span><div class="tm-row wb-racts">${acts}</div></div>`; };
    const list = !r ? `<p class="wb-em">正在读…</p>` : r.error ? tip(r.error, "warn") : [...r.list.filter(m => m.state === "proposed"), ...r.list.filter(m => m.state !== "proposed")].map(row).join("") || `<p class="wb-em">还没有规矩。建好后成员照样会读项目里的 AGENTS.md 和 steering。</p>`;
    const add = `<div class="wb-ask wb-addrule"><input data-tf="ruleadd" value="${esc(r?.add || "")}" maxlength="300" placeholder="加一条，例如「改了金额相关的代码要补回归测试」" aria-label="加一条规矩" autocomplete="off">${btn("ruleadd", "加上", "pri", !r || !!r.error)}</div>`;
    const props = r ? r.list.filter(m => m.state === "proposed").length : 0;
    return benchHead("rules") + `<p class="wb-note">每次派活都带给这个团队的成员。所有团队都要守的规矩在「技能与记忆」里。 <button class="b link" data-a="ktab:mem">去技能与记忆</button></p>
      <div class="card wb-sec"><div class="wb-h2"><h2>规矩<span class="wb-n">${r ? r.list.length : ""}</span></h2>${props ? `<span class="wb-src new wb-push">${props} 条新提议等你</span>` : ""}</div>${add}${list}</div>`;
  }

  // ---- 任务 (v24 14b-tasks): a board of the team's tasks in four lanes,
  // or the full list; filter by member or words. Cancelled ones are only
  // in the list.
  const LANES = [["queue", "排队", "q"], ["doing", "在做", "d"], ["wait", "等你", "w"], ["done", "做完", "ok"]];
  const laneOf = w => w.state === "cancelled" ? "" : w.state === "closed" ? "done" : digestRow(w).owner ? "wait" : ["draft", "paused"].includes(w.state) ? "queue" : "doing";
  function taskBoard() {
    const tools2 = `<div class="tm-row wb-tools"><span class="wb-seg" role="tablist">${[["board", "看板"], ["list", "列表"]].map(([k, t]) => `<button type="button" role="tab" aria-selected="${board.view === k}" class="${board.view === k ? "on" : ""}" data-team="bview:${k}">${t}</button>`).join("")}</span>
      <input class="wb-q" data-tf="bq" value="${esc(board.q)}" maxlength="40" placeholder="找任务" aria-label="找任务" autocomplete="off">
      <select data-tf="bwho" aria-label="按成员看" ${busy ? "disabled" : ""}><option value="0">全部成员</option>${allMembers().map(a => `<option value="${a.id}" ${a.id === board.who ? "selected" : ""}>${esc(a.name)}</option>`).join("")}</select>
      <span class="wb-push">${btn("verifyNew", "验证已有成果", "link")}${btn("workNew", "导入送验单", "link")}${btn("needNew", "交活（带附件）", "link")}</span></div>`;
    if (!works) return benchHead("work") + tools2 + `<p class="wb-em">${busy ? "正在读取任务…" : ""}</p>`;
    if (board.view === "list") return benchHead("work") + tools2 + workList();
    const q = board.q.trim().toLowerCase();
    const shown = works.filter(w => (!board.who || w.step?.member?.id === board.who) && (!q || (w.code + " " + w.title).toLowerCase().includes(q)));
    const card = w => { const r = digestRow(w), cur = r.stages.findIndex(x => x.now), a = allMembers().find(x => x.id === w.step?.member?.id);
      return `<button type="button" class="wb-tc" data-team="workOpen:${w.id}" ${busy ? "disabled" : ""}><span class="wb-tct"><span>${esc(w.code || "")}</span><span class="wb-tag">${esc(isNeed(w) ? "需求" : "验收")}</span></span><b>${esc(w.title)}</b>
        <span class="wb-tcb">${a ? av(a) : ""}<span class="wb-tcn">${esc(r.next || r.label)}</span>${w.state === "closed" ? "" : `<span class="wb-stg" aria-hidden="true">${r.stages.map((x, i) => `<i class="${x.done ? "d" : i === cur ? "n" : ""}"></i>`).join("")}</span>`}</span></button>`; };
    const lanes = LANES.map(([k, t, c]) => { const list = shown.filter(w => laneOf(w) === k), more = k === "done" && list.length > 8;
      return `<div class="wb-lane"><h3><i class="${c}"></i>${t}<span class="wb-n">${list.length}</span></h3>${(more ? list.slice(0, 8) : list).map(card).join("") || `<p class="wb-em wb-none">没有</p>`}${more ? btn("bview:list", "还有 " + (list.length - 8) + " 件 ›", "link") : ""}</div>`; }).join("");
    const gone = shown.filter(w => w.state === "cancelled").length;
    return benchHead("work") + tools2 + `<div class="wb-board">${lanes}</div>` + (gone ? `<p class="wb-em">另有 ${gone} 件取消了，在${btn("bview:list", "列表", "link")}里。</p>` : "");
  }

  // ---- 成员 (v24 14b-members): a card for each member: what it is on, its
  // numbers over 30 days, 调整 / 看会话 / 请走; the last card hires one.
  async function loadMstats() {
    const id = team?.id;
    try { const v = await request("/api/console/members?team=" + id + "&days=30"); if (team?.id === id) mstats = { team: id, by: Object.fromEntries((v.members || []).map(m => [m.id, m])) }; }
    catch (e) { mstats = { team: id, by: {}, error: e.message }; }
    draw();
  }
  function memberCards() {
    const d = digestOf(), ms = allMembers(), st = mstats && mstats.team === team.id ? mstats : null;
    const cards = ms.map(a => {
      const mine = d.works.filter(w => w.step?.member?.id === a.id && liveWork(w));
      const wait = mine.find(w => digestRow(w).owner), run = mine.find(w => ["running", "ready", "waiting"].includes(w.state)), queued = mine[0];
      const [cls, sw, now] = wait ? ["wt", "等你", (wait.code ? wait.code + " " : "") + wait.title] : run ? ["run", "在做", (run.code ? run.code + " " : "") + run.title] :
        queued ? ["idle", "排着", (queued.code ? queued.code + " " : "") + queued.title] : ["idle", "空闲", "手上没活"];
      const m = st?.by[a.id], kind = { design: "设计稿平均改", develop: "做完平均修", fix: "修复平均" }[m?.kind] || "返工";
      const nums = !st ? `<p class="wb-em">正在读…</p>` : !m || !m.steps ? `<p class="wb-em">这 30 天还没干过活。</p>` :
        `<div class="wb-ms"><div><b>${m.steps}</b><small>做了几步</small></div><div class="${m.rework > 1 ? "bad" : ""}"><b>${m.rework == null ? "—" : m.rework}</b><small>${kind}${m.rework == null ? "" : " 轮"}</small></div><div class="${m.failures ? "bad" : ""}"><b>${m.failures}</b><small>出问题</small></div></div>
         <small>每步约 ${m.minutes} 分钟${m.credits != null ? " · " + m.credits + " 额度" : ""}</small>`;
      const warn = m?.worse ? `<small class="wb-one w">换个工具可能更好，提议在${`<button class="b link" data-a="ktab:mem">技能与记忆 · 成员表现</button>`}里等你。</small>` : "";
      // A member on a custom model: the tool is the model's name; the model
      // ID, effort and today's tokens in small print; one that does not
      // connect says so by name (第 6 版 03).
      const cm = a.tool === "custom" ? cmodel(a.model) : null, chip = toolOf(a) || a.tool;
      const tok = n => n >= 1e6 ? (Math.round(n / 1e5) / 10) + "M" : n >= 1e3 ? (Math.round(n / 100) / 10) + "k" : String(n);
      const small = a.tool !== "custom" ? memberModel(a) : [cm?.model, cm && customEffort(a), "今天用了 " + tok(a.today || 0) + " token"].filter(Boolean).join(" · ");
      const cwarn = a.tool !== "custom" ? "" : !cm ? `<small class="wb-one w tm-cbadl">这位成员选的 AI 助手已经删掉了。<button type="button" class="b link" data-team="wbmem:${a.id}">去处理</button></small>`
        : !cm.ready ? `<small class="wb-one w tm-cbadl">待连接：「${esc(cm.name)}」${esc(cm.state)}。<button type="button" class="b link" data-a="kcm:${cm.complete ? "close" : "edit:" + esc(cm.id)}">去处理</button></small>` : "";
      return `<div class="card wb-mc"><div class="wb-mch">${av(a)}<div><b>${esc(a.name)}</b><small><span class="tm-chipname" title="${esc(chip)}">${esc(chip)}</span> · ${esc(roles[a.role]?.[0] || "")}</small><small>${esc(small)}</small></div></div>
        <div class="wb-now"><span class="wb-st ${cls}">${sw}</span>${esc(now)}</div>${nums}${cwarn}${warn}
        <div class="tm-row wb-mft">${btn("wbmem:" + a.id, "调整")}${btn("watch:" + a.id, "看会话")}${btn("fire:" + a.id, "请走", "link wb-push")}</div></div>`;
    }).join("");
    const hire = `<button type="button" class="wb-mc wb-hire" data-team="wbmem:0" ${busy ? "disabled" : ""}><span class="wb-pl">＋</span><b>招人</b><small>平时不用手动招：跟管家说要做什么，缺谁它会推荐。想先备着一位，在这里招。</small></button>`;
    return benchHead("members") + butlerCard() + `<div class="tm-row wb-tools"><span class="wb-note">招进来就常驻，接着干后面的活；干得好留下，不满意请走，它做过的记录都留着。数字是这 30 天的。</span><span class="wb-push">${btn("section:modules", "模块和会话", "link")}</span></div>
      <div class="wb-mg">${cards}${hire}</div>`;
  }
  // fireDialog is 请走 (14b-fire): the member goes, its records stay; one
  // more of the same role may be hired at once with another tool.
  function fireDialog() {
    const a = allMembers().find(x => x.id === fire.id);
    if (!a) return "";
    const others = Object.keys(tools).filter(t => t !== a.tool);
    const opts = [["", "先不招"], ...others.map(t => [t, "换 " + tools[t] + " 招一位"])];
    return `<div class="k-modal-bg"><div class="k-modal wb-dlg" role="dialog" aria-label="请走${esc(a.name)}"><div class="wb-dh"><h4>请走「${esc(a.name)}」？</h4>${btn("fireclose", "✕", "link")}</div>
      ${error ? `<div role="alert" class="tm-tip warn">${esc(error)}</div>` : ""}<p class="wb-note">它做过的任务和记录都留着。手上还有没做完的活时请不走，要先在任务里暂停或取消。</p>
      <label class="wb-lbl">要不要马上再招一位${esc(roles[a.role]?.[0] || "")}？</label><div class="tm-row wb-chips">${opts.map(([v, t]) => `<button type="button" class="wb-chip ${fire.tool === v ? "on" : ""}" aria-pressed="${fire.tool === v}" data-team="firetool:${v}" ${busy ? "disabled" : ""}>${t}</button>`).join("")}</div>
      ${fire.tool && !ready(fire.tool, team.project) ? `<small class="wb-one w">${esc(tools[fire.tool])} 还没连到这个项目，可以先招，派活前去「连接」里连好。</small>` : ""}
      <div class="wb-df">${btn("fireclose", "取消")}${btn("firego", fire.tool ? "请走并再招一位" : "请走", "pri")}</div></div></div>`;
  }
  async function doFire() {
    const a = allMembers().find(x => x.id === fire.id), m = team.modules.find(x => x.members.some(y => y.id === fire.id)), tool = fire.tool;
    if (!a || !m) { fire = null; return draw(); }
    await perform("firego", async () => {
      await request(api, { action: "remove", team: team.id, module: m.id, revision: team.revision, member: { id: a.id } });
      await load(team.id, m.id);
      if (tool) {
        const fresh = { ...baseMember(a.role, a.name, a.deliverable), prompt: a.prompt, tool };
        await request(api, { action: "hire", team: team.id, module: m.id, revision: team.revision, members: [fresh] });
        await load(team.id, m.id);
      }
      fire = null;
      note = tool ? `已请走「${a.name}」，换 ${tools[tool]} 招了一位新的「${a.name}」，第一次派活时建会话。` : `已请走「${a.name}」。它做过的记录都留着；下次要这个角色时交活会问你招。`;
      refreshDigest(); loadMstats();
    });
  }

  // ---- 新建团队 (v20 13n): a dialog with the project folder (the macOS
  // panel, or a typed path without a window) and the name. The project's
  // rules come along; no members (they are hired with the first task).
  function openNewTeam(project) {
    nt = { path: "", name: "", nameTouched: false, read: null, typed: false, typing: "" };
    if (project) setNewPath(project);
  }
  function setNewPath(p) {
    nt.path = p; nt.read = { state: "reading" };
    if (!nt.nameTouched) nt.name = (projectName(p) || "新") + " 研发组";
    const d = nt;
    request(api + "/read?project=" + encodeURIComponent(p)).then(v => { if (nt === d && d.path === p) d.read = { state: "done", v }; }, e => { if (nt === d && d.path === p) d.read = { state: "error", error: e.message }; }).then(draw);
  }
  async function pickNewPath() {
    await perform("ntpick", async () => {
      const r = await request(api + "/pick", {});
      if (r.typed) { nt.typed = true; return; }
      if (r.path) setNewPath(r.path);
    });
  }
  function newTeamDialog() {
    const d = nt, rv = d.read?.state === "done" ? d.read.v : null;
    const field = d.path ? `<div class="wb-fld">${svg("folder")}<span title="${esc(d.path)}">${esc(tilde(d.path))}</span>${btn("ntpick", "换一个", "link")}</div>`
      : d.typed ? `<input data-tf="ntpath" value="${esc(d.typing)}" maxlength="2048" placeholder="项目文件夹的完整路径，例如 ${esc((folders()[0] || "/Users/you/workspace") + "/demo-app")}" autocomplete="off" aria-label="项目文件夹">`
      : `<button type="button" class="wb-fld wb-pick" data-team="ntpick" ${busy ? "disabled" : ""}>${svg("folder")}<span>${busy === "ntpick" ? "在窗口里选…" : "选择文件夹…"}</span></button>`;
    const line = d.read?.state === "error" ? `<small class="wb-one w">${esc(d.read.error)}</small>` :
      rv && rv.teams.length ? `<small class="wb-one w">这个项目已经有「${esc(rv.teams.join("」「"))}」，再建一个也行。</small>` :
      d.path && !folders().includes(d.path) ? `<small class="wb-one">这个文件夹还没添加过，建团队时一并添加（和「连接」里添加一样检查）。</small>` : "";
    const ok = d.path && d.name.trim() && d.read?.state !== "reading";
    return `<div class="k-modal-bg"><div class="k-modal wb-dlg" role="dialog" aria-label="新建团队"><div class="wb-dh"><h4>新建团队</h4>${btn("ntclose", "✕", "link")}</div>
      ${error ? `<div role="alert" class="tm-tip warn">${esc(error)}</div>` : ""}
      <label class="wb-lbl">项目文件夹</label>${field}${d.typed && !d.path ? `<div class="tm-row wb-mt">${btn("nttyped", "用这个文件夹")}</div>` : ""}${line}
      <label class="wb-lbl">名称<input data-tf="ntname" value="${esc(d.name)}" maxlength="64" placeholder="选好文件夹后自动起" autocomplete="off"></label>
      <div class="wb-df">${btn("ntclose", "取消")}${btn("ntsave", "建好", "pri", !ok)}</div></div></div>`;
  }
  async function saveNewTeam() {
    const d = nt, rv = d.read?.state === "done" ? d.read.v : null;
    const payload = { action: "create", name: d.name.trim(), module_name: "通用", project: d.path, add_project: !folders().includes(d.path), auto_handoff: true, members: [] };
    if (rv) payload.rules = [...[["是什么", rv.what], ["技术", rv.stack.join(" · ")], ["目录", rv.dirs.join(" · ")], ["常用命令", rv.cmds.join("、")]].filter(x => x[1]).map(([k, x]) => ({ kind: "fact", text: k + "：" + x, source: "" })),
      ...rv.rules.filter(x => x.on).map(x => ({ kind: "rule", text: x.text, source: x.source }))];
    await perform("ntsave", async () => {
      const r = await request(api, payload);
      nt = null; reset(); section = "bench"; stats = null; rulesOf = null;
      await load(r.id);
      host.refresh(); await refreshDigest(); loadStats();
    });
  }

  // ---- 交活 (v22 13p): one sentence for the team. The need flow needs a
  // product, a dev and a QA member; the ones missing are hired first, as
  // proposed from the project (产品、研发必须有，验收可以先不招).
  function startJob(go) {
    if (!go) { const g = prefer("small"); job = { goal: "", step: "ask", hire: null, request: rid(), flow: g, guess: g, raw: "small", chosen: false, change: false }; goal = ""; return; }
    if (!goal.trim()) { error = "请写一句要团队做什么。"; return; }
    // From the workbench's own box: show the flow first.
    if (!job) { const r = guessFlow(goal), g = prefer(r); job = { goal: goal.trim(), step: "ask", hire: null, request: rid(), flow: g, guess: g, raw: r, chosen: false, change: false }; return; }
    job.raw = guessFlow(goal);
    if (!job.chosen) job.flow = job.guess = prefer(job.raw);
    job = { ...job, goal: goal.trim(), hire: null, change: false };
    return planHire();
  }
  function missing() { const have = new Set((mod?.members || []).map(a => a.role)); return FLOWS[job?.flow || "feature"].roles.filter(r => !have.has(r)); }
  async function planHire() {
    const need = missing();
    if (!need.length) return sendJob();
    job.step = "hire"; job.hire = null; draw();
    let proposed = [];
    try { proposed = (await request(api + "/read?project=" + encodeURIComponent(team.project))).members || []; } catch (e) { /* fall back to the roles' defaults */ }
    job.hire = need.map(role => {
      const p = proposed.find(m => m.role === role);
      const a = baseMember(role, p?.name || roles[role][0].slice(0, 2), p?.deliverable || roles[role][1]);
      a.tool = p?.tool || Object.keys(tools).find(t => ready(t, team.project)) || "kiro";
      return { ...a, on: true, locked: role !== "qa", why: role === "research" ? "只读，读资料、写结论和对比" : job.flow !== "feature" && role !== "product" ? { dev: job.flow === "fix" ? "复现、修、补回归测试" : job.flow === "solo" ? "从头做到尾，自测要做全" : "直接改，自测", qa: job.flow === "fix" ? "复验：确认修好、没带坏别处" : "按你的话测，小问题自己修" }[role] : p?.why || ROLE_DO[role] };
    });
    draw();
  }
  function jobDialog() {
    const j = job;
    if (j.step === "ask") return `<div class="k-modal-bg"><div class="k-modal wb-dlg" role="dialog" aria-label="交活"><div class="wb-dh"><h4>交活</h4>${btn("jobclose", "✕", "link")}</div>
      ${error ? `<div role="alert" class="tm-tip warn">${esc(error)}</div>` : ""}<label class="wb-lbl">要团队做什么</label><textarea data-tf="wbgoal" rows="3" maxlength="2000" placeholder="例如「首页加一个收益日历」" aria-label="要团队做什么">${esc(goal)}</textarea>
      <label class="wb-lbl">怎么做</label><div id="wb-flowcard">${flowCard(j)}</div>
      <div class="wb-df">${btn("jobclose", "取消")}${btn("wbgo", "交给团队", "pri")}</div></div></div>`;
    const hires = j.hire || [], on = hires.filter(a => a.on);
    const rows = !j.hire ? `<p class="wb-em">正在按项目配人…</p>` : hires.map((a, i) => `<div class="wb-who">${a.locked ? `<span class="tm-tick on wb-lock" title="现在的流程离不开${esc(a.name)}">✓</span>` : `<button type="button" class="tm-tick ${a.on ? "on" : ""}" role="checkbox" aria-checked="${a.on}" aria-label="要不要${esc(a.name)}" data-team="jobtick:${i}" ${busy ? "disabled" : ""}>${a.on ? "✓" : ""}</button>`}${av(a)}<div><b>${esc(a.name)}</b><small>${esc(a.why)}</small></div>
      <select data-tf="jobtool-${i}" aria-label="${esc(a.name)}用的 AI 工具" ${busy ? "disabled" : ""}>${Object.entries(tools).map(([v, t]) => `<option value="${v}" ${v === a.tool ? "selected" : ""}>${t}</option>`).join("")}</select>
      <select data-tf="jobmodel-${i}" aria-label="${esc(a.name)}用的模型" ${busy ? "disabled" : ""}><option value="">默认模型</option>${listOf(a.tool).filter(x => x.id).map(x => `<option value="${esc(x.id)}" ${x.id === a.model ? "selected" : ""}>${esc(x.name && x.name !== x.id ? x.name : x.id)}</option>`).join("")}</select></div>`).join("");
    const have = allMembers();
    const waiting = on.filter(a => !ready(a.tool, team.project));
    return `<div class="k-modal-bg"><div class="k-modal wb-dlg" role="dialog" aria-label="先招人"><div class="wb-dh"><h4>先招人</h4>${btn("jobclose", "✕", "link")}</div>
      ${error ? `<div role="alert" class="tm-tip warn">${esc(error)}</div>` : ""}<div class="wb-job">${esc(j.goal)}</div>
      <div id="wb-flowcard" class="wb-mt">${flowCard(j)}</div>
      <label class="wb-lbl">这种流程还缺 ${on.length} 位</label>${rows}
      ${waiting.length ? `<small class="wb-one w">${esc(waiting.map(a => toolOf(a)).filter((x, i, l) => l.indexOf(x) === i).join("、"))} 还没连到这个项目，可以先招，派活前去「连接」里连好。</small>` : ""}
      <small class="wb-one">招来的人留在团队里，接着干后面的活；不满意可以在「成员」里请走。${j.flow !== "solo" && (mod?.members || []).some(a => a.role === "dev") ? "换成「一个人干」就不用招。" : ""}</small>
      <div class="wb-df">${btn("jobclose", "取消")}${btn("jobhire", `招这 ${on.length} 位，开始`, "pri", !j.hire || !on.length)}</div></div></div>`;
  }
  async function hireAndSend() {
    const j = job, list = j.hire.filter(a => a.on).map(({ on, locked, why, ...a }) => a);
    await perform("jobhire", async () => {
      await request(api, { action: "hire", team: team.id, module: mod.id, revision: team.revision, members: list });
      const mid = mod.id;
      await load(team.id, mid);
      // Hired: trying again only sends it, never hires twice.
      j.step = "ask"; j.hire = null;
    });
    if (!error) return sendJob();
  }
  async function sendJob() {
    const j = job, lead = j.flow === "feature" ? "product" : j.flow === "research" ? "research" : "dev", pm = (mod?.members || []).find(a => a.role === lead);
    if (!pm) { error = `这个模块还没有${BL_NAME[lead]}成员，没法开工。`; return draw(); }
    await perform("wbgo", async () => {
      const r = await wpost({ op: "need", module: mod.id, need: { member: pm.id, goal: j.goal, flow: j.flow, guess: j.raw || "", draft: false, request: j.request, materials: [], models: j.models || {} } });
      // 团队管家: the recommendation this came from knows what was sent.
      if (j.rec) { try { await request(api + "/butler", { op: "decide", rec: j.rec, state: j.quiet ? "accepted" : "manual", flow: j.flow, task: r.id }); } catch (e) { /* the task is sent; the count may miss it */ } bl = null; }
      job = null; goal = ""; reset(); mode = "workView"; work = null; review = null; viewing = 0; answers = null; history = false; showReport = false; allLog = false; need = null; pv = null; lp = null;
      await loadWork(r.id);
      note = r.existing ? "同样的事已经交给团队了，已打开原来的那件。" : manual(work) ? "已生成交给产品成员的交接指令。复制后在 IDE 里由你发出。" : j.flow === "feature" ? "已交给产品成员，先出方案和设计稿。" : j.flow === "solo" ? "按「一个人干」交给研发成员，做完给你看结果，你同意了才合进 main。" : j.flow === "research" ? "按「调研整理」交给调研成员：只读，交一份报告给你看结论，不合进 main。" : `按「${FLOWS[j.flow].name}」交给研发成员，做完自动交给验收。`;
      refreshDigest();
    });
  }

  // ---- 总览 and 等你拍板 (console.js): a task in one line, in this page's words.
  // stages are the overview's dots: done, now, and the owner's gates.
  const NEED_STAGES = [["方案", "plan"], ["设计稿", "design"], ["开发"], ["体验", 1], ["测试"], ["修复"], ["评估"], ["发布", "release"]];
  const assessLabels = ["评估完成", "暂缓上线", "复验通过", "需要补验", "需要决定"];
  function stageAt(w) {
    if (!isNeed(w)) return w.state === "closed" ? 3 : w.state === "pending" ? 2 : ["draft", "review"].includes(w.state) ? 0 : 1;
    if (w.state === "closed" && !relLabels.includes(w.label)) return NEED_STAGES.length;
    if (relLabels.includes(w.label)) return w.label === "已上线" || w.label === "已回滚" ? NEED_STAGES.length : 7;
    if (assessLabels.includes(w.label)) return 6;
    const k = w.step?.kind;
    if (k === "design") return String(w.step.input_version || "").startsWith("plan-v") ? 0 : 1;
    if (k === "develop") return ["等你体验", "等你选下一步", "等你看结论"].includes(w.label) ? 3 : 2;
    if (k === "acceptance") return 4;
    if (k === "fix" || k === "recheck") return 5;
    return 0;
  }
  function digestRow(w) {
    const need = isNeed(w);
    const label = need ? (w.label || states[w.state]?.[0] || "") : (w.state === "ready" && manual(w) ? "待在 IDE 开始" : states[w.state]?.[0] || "");
    const tone = need ? needTone(w) : (states[w.state]?.[1] || "");
    const next = need ? needNext(w) : listStep(w);
    // 小改动、修问题 (v25): no plan, design or experience.
    const dir = need && ["small", "fix"].includes(w.need_flow), one = need && w.need_flow === "solo", look = need && w.need_flow === "research";
    const full = stageAt(w), at = look ? (w.state === "closed" ? 2 : w.label === "等你看结论" ? 1 : 0) : one ? [0, 0, 0, 1, 2, 2, 2, 3, 4][full] : dir ? [0, 0, 0, 0, 1, 2, 3, 4, 5][full] : full;
    const list = !need ? [["送验"], ["验收"], ["你看结论", 1]] : look ? [["调研"], ["你看结论", 1]] : one ? [["开发"], ["你看", 1], ["评估"], ["发布", "release"]] : dir ? NEED_STAGES.filter((x, i) => ![0, 1, 3].includes(i)) : NEED_STAGES;
    // 方案、设计稿: a 你看 gate when the team's switch is on (关口开关).
    const g = (teams || []).find(t => t.id === w.team)?.gates || {};
    const stages = list.map(([t, gate], i) => ({ t, gate: typeof gate === "string" ? g[gate] !== false : !!gate, done: i < at, now: i === at }));
    return { label, tone, next: next || "", owner: tone === "wa", stages };
  }
  // show opens a team (and one of its tasks) from the overview.
  function show(tid, wid) {
    if (busy) return;
    reset(); work = null;
    section = wid ? "work" : "bench";
    perform("reload", async () => {
      await load(tid);
      if (section === "bench") loadStats();
      if (section === "work" && !wid) await loadWorks();
      if (wid) { mode = "workView"; reportText = ""; fallbackOpen = false; supp = null; showReport = false; allLog = false; verify = null; review = null; viewing = 0; answers = null; history = false; need = null; pv = null; lp = null; await loadWork(wid); }
    });
  }
  // create is 新建团队 from the sidebar.
  // create is 新建团队 from the sidebar, or for a project (对话's proposal).
  function create(v, project) {
    view = v;
    const go = () => { reset(); openNewTeam(project); draw(); };
    if (teams) return go();
    perform("reload", () => load()).then(go);
  }
  window.ARTeams={init: h=>{host=h;},open,page,digestRow,show,create,current:()=>team?.id||0,busy:()=>!!(mode||busy)};
})();
