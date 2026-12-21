"use strict";
// Owner-only console. Drafts stay in this window, never localStorage.
// Listing and binding a session must not start a turn or import its history.
(function () {
  const { esc, pill } = window.ARW;
  const tools = { kiro: "Kiro", codex: "Codex", claude: "Claude Code" };
  const roles = {
    product: ["产品与设计", "任务书和设计稿", "提出产品建议，整理需求与设计依据，交给我审批。", "产品与设计材料", "✎"],
    dev: ["研发实现", "实现和自测报告", "依据已批准的任务书实现功能，提交变更和自测结果。", "独立研发副本和自测结果", "‹/›"],
    qa: ["独立验收", "验收报告与复现证据", "独立核对验收标准，记录问题和复现步骤。禁止修改业务代码。", "验收报告和复现证据", "✓"],
    custom: ["自定义角色", "", "", "成员专属交付目录", "◇"],
  };
  const presets = {
    code: ["软件研发", "产品、研发、独立验收", [["product"], ["dev"], ["qa"]]],
    design: ["设计评审", "设计、审核", [["product", "设计", "设计稿"], ["qa", "设计审核", "评审意见"]]],
    content: ["内容制作", "策划、作者、编辑", [["product", "策划", "选题大纲"], ["custom", "作者", "文章初稿"], ["qa", "编辑", "审校意见"]]],
    empty: ["空白团队", "自行添加角色和成员", []],
  };
  const api = "/api/console/teams";
  let host, view, teams, team, mod, draft, member, mode = "", step = 0, source, strategy;
  let error = "", note = "", busy = "", sessions = [], query = "", sessionError = "", conflict = false;
  // 协作任务: section picks the team page's tab; works is the list, work the
  // open task, intake the 新建协作任务 form. Nothing here starts an AI.
  let section = "members", works = null, work = null, intake = null, reportText = "", fallbackOpen = false;
  const draw = () => { if (window.ARK.K.tab === "teams" && document.getElementById("app")?.querySelector(".k-wrap")) host.render(); };
  const folders = () => [...new Set((view.configured.workspaces || []).flatMap(w => w.folders.map(f => f.path)))];
  // The project of a new team: an added folder, or a folder inside one
  // (SUB, typed) that the team's creation adds as a project.
  const SUB = "__sub";
  const projectOf = d => d.project === SUB ? (d.sub || "").trim().replace(/\/+$/, "") : d.project;
  const addsProject = d => d.project === SUB && !folders().includes(projectOf(d));
  const insideAdded = p => folders().some(f => p.startsWith(f + "/"));
  // A tool is usable for the project when one of its workspaces holds the
  // project and either a line runs it (and is not paused), or, with no line
  // of its own, it passed the real run and is logged in (「/codex 内容」 works
  // without an IM line). This only says the tool is set up: P1 dispatches
  // nothing.
  const ready = (tool, project) => {
    const c = view.configured;
    if (!(c.workspaces || []).some(w => w.executor === tool && (w.folders || []).some(f => f.path === project))) return false;
    const lines = (c.lines || []).filter(l => l.executor === tool);
    if (lines.length) return lines.some(l => l.state === "active");
    return (c.executors || []).some(e => e.executor === tool && e.verified && e.ready);
  };
  const models = () => view.configured.kiro?.models || [];
  const model = a => models().find(m => m.id === a.model)?.name || a.model || (a.session ? "沿用会话模型" : "工具默认模型");
  const unit = tool => tool === "kiro" ? "credits" : "tokens";
  const btn = (id, text, cls = "", off = false) => `<button type="button" class="b ${cls}" data-team="${esc(id)}" ${busy || off ? "disabled" : ""}>${esc(busy === id ? "处理中…" : text)}</button>`;
  const input = (key, label, value, max = 64, hint = "") => `<label>${label}<input data-tf="${key}" value="${esc(value)}" maxlength="${max}" placeholder="${esc(hint)}" autocomplete="off"></label>`;
  const select = (key, label, value, options) => `<label>${label}<select data-tf="${key}" ${busy ? "disabled" : ""}>${options.map(([v, t]) => `<option value="${esc(v)}" ${v == value ? "selected" : ""}>${esc(t)}</option>`).join("")}</select></label>`;
  const box = (title, body, action = "") => `<section><div class="tm-line"><h2>${title}</h2>${action}</div>${body}</section>`;
  const tip = (text, warn = "") => `<div class="tm-tip ${warn}">${esc(text)}</div>`;
  const pair = (key, value) => `<div class="tm-line tm-pair"><span>${esc(key)}</span><b>${esc(value)}</b></div>`;
  const badge = a => `<span class="tm-badge ${a.role}">${roles[a.role][4]}</span>`;
  const person = (a, subtitle) => `<div class="tm-person">${badge(a)}<div><b>${esc(a.name || roles[a.role][0])}</b><small>${esc(subtitle)}</small></div></div>`;
  const head = (crumb, title, actions) => `<header><div><small>AI 团队　›　${esc(crumb)}</small><h1>${esc(title)}</h1></div><div class="tm-row">${actions}</div></header>`;
  const foot = (text, actions) => `<footer><small>${esc(text)}</small><div class="tm-row">${actions}</div></footer>`;
  const steps = labels => `<div class="tm-steps">${labels.map((label,i) => `<div class="${i === step ? "current" : i < step ? "done" : ""}"><i>${i < step ? "✓" : i + 1}</i>${label}</div>`).join("")}</div>`;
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
    perform("reload", () => Promise.all([load(team?.id, mod?.id), refreshState && host.refresh()]));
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
  function template(key) {
    draft.preset = key;
    draft.members = presets[key][2].map(args => {
      const a = baseMember(...args);
      a.tool = Object.keys(tools).find(tool => ready(tool,projectOf(draft))) || "kiro";
      return a;
    });
  }
  function startMember(a) {
    reset(); mode = "member"; member = a;
    source = a.session ? "existing" : "private";
    strategy = a.model ? "fixed" : "default";
  }

  function overview() {
    if (!team) return head("我的团队", "AI 团队", "") + box("创建你的第一个团队",
      `<p>为每个项目划分模块，再为成员选择职责、AI 工具、模型和独立会话。</p>
      <div class="tm-grid">${Object.entries(presets).map(([key,p]) => choice("create:"+key,p[0],false,p[1])).join("")}</div>
      ${foot("创建和配置团队不会唤醒会话。",btn("create:code","新建 AI 团队","pri"))}`);
    const menu = select("team", "我的团队", team.id, teams.map(t => [t.id,t.name]));
    const members = mod.members;
    const rows = members.map(a => `<tr>
      <td>${person(a,a.deliverable)}</td><td>${tools[a.tool]}</td>
      <td>${esc(model(a))}<small>${esc(a.effort || (a.model ? "固定模型" : "跟随工具或会话"))}</small></td>
      <td>${a.session ? `<span title="${esc(a.session)}">已绑定 · …${esc(a.session.slice(-6))}</span>` : "专属会话"}</td>
      <td>${ready(a.tool,team.project) ? pill("已配置","ok") : pill("待连接","wa")}</td>
      <td>${btn("member:"+a.id,"配置","link")} ${btn("copy:"+a.id,"复制","link")}</td></tr>`).join("");
    const toolbar = `<div class="tm-row">${select("module","当前模块",mod.id,team.modules.map(m => [m.id,m.name]))}<span>${members.length} 位成员</span></div>
      <div class="tm-row">${btn("renameModule","模块设置","link")}${btn("addModule","添加模块")}${btn("copyModule","复制模块配置")}${btn("member:0","添加成员","pri")}</div>`;
    const table = `<div class="tm-table"><table><thead><tr>${["成员与职责","AI 工具","模型","独立会话","状态","操作"].map(s => `<th>${s}</th>`).join("")}</tr></thead><tbody>${rows}</tbody></table>
      ${members.length ? "" : `<p>这个模块还没有成员。${btn("member:0","添加第一位成员","link")}</p>`}</div>`;
    const tabs = `<div class="tm-tabs" role="tablist">${[["members","成员与会话"],["work","协作任务"]].map(([k,t]) =>
      `<button type="button" role="tab" aria-selected="${section===k}" class="tm-tab ${section===k?"on":""}" data-team="section:${k}" ${busy?"disabled":""}>${t}</button>`).join("")}
      <span>项目目录　<span title="${esc(team.project)}">${esc(team.project.split("/").at(-1))}</span></span>${btn("reload","刷新","link")}</div>`;
    if (section === "work") return head("我的团队", team.name, menu + btn("edit","团队设置") + btn("workNew","新建协作任务","pri")) + tabs + workList();
    return head("我的团队", team.name, menu + btn("edit","团队设置") + btn("create:code","新建团队")) + tabs +
      `<div class="tm-line">${toolbar}</div>${table}` +
      box("本模块的权限", `<div class="tm-grid">${members.map(a => person(a,"仅可写入" + roles[a.role][3])).join("") || "成员的写入范围由角色决定。"}</div>`) +
      tip("保存成员配置不会向 AI 发消息。协作任务确认后，AgentRelay 按这里的工具、模型和预算，在成员的会话里自动开始。") +
      (members.some(a => !ready(a.tool,team.project)) ? `<div>部分工具还没有连接到该项目。 <button class="b link" data-a="ktab:conn">管理连接</button></div>` : "");
  }

  function teamForm() {
    const create = mode === "create";
    const info = box("团队信息", `<div class="tm-grid">${input("name","团队名称",draft.name)}${create ? input("module_name","首个模块",draft.module_name) : ""}</div>
      ${create ? select("project","项目目录",draft.project,[...folders().map(p=>[p,p]),[SUB,"已添加文件夹里的子文件夹…"]]) : pair("项目目录",team.project)}
      ${create && draft.project===SUB ? input("sub","子文件夹 · 完整路径",draft.sub||"",2048,"例如 "+(folders()[0]||"/Users/you/workspace")+"/demo-app")+
        "<small>填已添加文件夹里面的一个子文件夹。它还没添加时，创建团队时会把它添加为项目（和「连接」里添加文件夹一样检查），不用先去「连接」。</small>" : ""}
      ${input("handoff","交接目录 · 可选",draft.handoff,2048,"已有文件夹的完整路径")}
      <small>只记录目录位置，不读取历史任务，也不授予成员目录权限。</small>`);
    if (!create) return head(team.name,"团队设置","") + info + foot("删除仅移除团队配置，保留原会话和文件。",btn("delete","删除团队","k-danger")+btn("cancel","取消")+btn("submit","保存设置","pri"));
    const preset = box("选择团队模板",Object.entries(presets).map(([key,p]) => choice("template:"+key,p[0],key === draft.preset,p[1])).join(""));
    const preview = box("成员与会话", draft.members.map((a,i)=>`<div class="tm-line">${person(a,a.deliverable)}${select("preset-"+i,"AI 工具",a.tool,Object.entries(tools))}</div>`).join("") || "创建后可自由添加成员。");
    return head("我的团队　/　创建团队","新建 AI 团队","") + steps(["基本信息","成员与会话","确认创建"]) +
      (step === 0 ? `<div class="tm-split"><div>${info}${!folders().length ? '<button class="b" data-a="ktab:conn">去连接中添加项目目录</button>' : ""}</div>${preset}</div>` :
      step === 1 ? `<div class="tm-split">${preview}${tip("每位成员使用各自的专属会话。创建后可逐个指定模型、绑定已有会话或调整职责。")}</div>` :
      box("核对团队配置",pair("团队名称",draft.name)+pair("项目目录",projectOf(draft))+
        (addsProject(draft) ? tip("会把它添加为项目："+projectOf(draft)+"。确认创建时一并添加，给已添加它上级文件夹的 AI 工具用。","warn") : "")+
        pair("首个模块",draft.module_name)+pair("交接目录",draft.handoff||"未设置")+
        draft.members.map(a=>pair(a.name,tools[a.tool]+" · 专属会话 · 默认模型")).join(""))) +
      foot("只保存配置，暂不启用自动协作。",btn("cancel","取消")+(step ? btn("back","上一步") : "")+btn(step===2?"submit":"next",["下一步 · 配置成员","下一步 · 确认创建","创建团队"][step],"pri"));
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
    const tool = box("选择 AI 工具",chips(Object.entries(tools).map(([k,name])=>choice("tool:"+k,name,a.tool===k)).join(""))+
      (ready(a.tool,team.project) ? pill("已配置","ok") : tip("可先保存偏好。派发前需要在「连接」里配置此工具和项目。","warn")) +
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
    const kiro = a.tool==="kiro";
    const picks = models().map(m=>[m.id,m.name||m.id]);
    const fixed = strategy==="fixed";
    let html = choice("strategy:default",a.session ? "沿用会话模型" : "使用工具默认模型",!fixed,"跟随所选工具或会话的设置。");
    if (a.tool!=="codex") html += choice("strategy:fixed","指定固定模型",fixed,"仅对这位成员生效。");
    if (fixed && kiro) {
      if (a.model && !picks.some(([id])=>id===a.model)) picks.unshift([a.model,a.model+" · 待核对"]);
      html += select("model","Kiro 当前账号可用模型",a.model,[["","请选择模型"],...picks]) +
        select("effort","思考强度",a.effort,[["","工具默认"],...(view.configured.kiro?.efforts||[]).map(v=>[v,v])]) +
        tip("强度选项来自 Kiro CLI，具体支持情况需由所选模型确认。");
      if (!models().length) html += tip("未获取到可用模型，请检查 Kiro 连接后刷新。","warn");
    } else if (fixed) html += input("model","Claude Code 模型 ID",a.model,128,"填写当前账号可用的模型 ID") + tip("仅检查 ID 格式，尚未验证账号可用性。");
    if (a.tool==="codex") html += tip("Codex 目前沿用工具的默认模型和思考强度。");
    const refresh = kiro && view.configured.kiro ? `<button class="b link" data-a="req" data-req="${window.ARW.req({action:"settings",args:{refresh_models:String(view.configured.kiro.profile)}})}">刷新可用模型</button>` : "";
    return [box("如何选择模型？",html,refresh),box("本次配置",person(a,tools[a.tool])+pair("执行模型",fixed ? a.model||"待选择" : model(a))+pair("思考强度",a.effort||"默认"))+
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
      right = box(esc(mod.name)+" · "+mod.members.length+" 位成员",mod.members.map(m=>person(m,tools[m.tool])).join("") || "这是模块的第一位成员。") + tip("仅在当前模块生效。复制成员时保留职责和偏好，使用新会话。");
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
        box("保存前确认",person(a,tools[a.tool])+pair("模型",model(a))+pair("会话",a.session ? "…"+a.session.slice(-6) : "专属会话"));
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
  const statePill = w => pill(states[w.state][0], states[w.state][1]);
  // A task left in 待核对 with no reason: the check did not finish (for
  // example AgentRelay stopped in between).
  const unfinished = "核对没有完成，可能是 AgentRelay 中途停过。请点「重新核对」，已发布的文件会核对后沿用。";
  // manual: a task of the hand-carried version (P2.1), never started by AgentRelay.
  const manual = w => w.step.attempt?.mode === "manual";
  const nextStep = w => ({ draft: "确认草稿后生成验收任务包", review: w.reason || unfinished,
    ready: manual(w) ? "复制交接指令，在 IDE 里由验收成员开始" : w.reason || "成员的工具和会话可用时，AgentRelay 自动开始",
    running: "「" + w.step.member.name + "」正在做，做完自动收报告", unclear: w.reason || "执行结果不明，请到 IDE 里看看再决定",
    waiting: w.reason || "验收成员写好报告后，回填并核对", pending: w.reason || "核对验收报告，决定下一步", paused: w.reason || "恢复前会重新核对",
    cancelled: "已取消，迟到的结果只记入历史", closed: "已结束" })[w.state];
  // listStep is the next step for the list: the first sentence (the whole
  // text is the cell's title and in the detail).
  const listStep = w => w.state === "unclear" ? "执行结果不明，请到 IDE 里看看再决定" : (nextStep(w) || "").replace(/^(.{12,}?[。；]).+$/, "$1");
  const clock = ms => ms ? new Date(ms).toLocaleString([], { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "—";
  const credits = r => r.used ? String(Math.round(r.used * 100) / 100) : r.state === "sent" ? "结束后统计" : "0";
  const shortV = v => (v || "").replace(/^sha256:/, "摘要 ").slice(0, 14);
  const when = ms => new Date(ms).toLocaleString();
  const rid = () => (crypto.randomUUID ? crypto.randomUUID() : Date.now().toString(36) + Math.random().toString(36).slice(2, 12));
  const finput = (key, label, value, max = 200, hint = "") => `<label>${label}<input data-wf="${key}" value="${esc(value ?? "")}" maxlength="${max}" placeholder="${esc(hint)}" autocomplete="off"></label>`;
  const memberLine = a => tools[a.tool] + " · " + (a.model || "默认模型") + (a.effort ? " · " + a.effort : "") + " · " + (a.session ? "会话 …" + a.session.slice(-6) : "专属会话");
  // permBox is the reviewer's permissions: the package states them, and an
  // AgentRelay dispatch enforces what it can (the team's own rules).
  const permBox = (report, hand) => box("权限", pair("验收依据、送验单快照", "只读") + pair("验收报告", "只写这一份") +
    (report ? `<small>${esc(report)}</small>` : "") + pair("业务代码", "禁止修改") + pair("推送、合并、部署、上传、提权", "禁止") + pair("模型与预算", "按成员配置，不自动换") +
    `<small>${hand ? "手动交接：写在任务包里，由验收成员在 IDE 里遵守，AgentRelay 不能控制用量。" :
      "按团队配置执行，不跟随「完全权限」。AgentRelay 拦下报告以外的写文件和上面禁止的操作；测试等命令可以运行，命令里的改动拦不住，靠任务包约束。"}</small>`);
  const handoffWarn = () => !team.handoff ? `<div class="tm-tip warn" role="alert">还没有设置交接目录。协作任务要在项目之外的专用交接目录里读送验单、写任务包。 ${btn("edit","去团队设置","link")}</div>` :
    team.handoff_problem ? `<div class="tm-tip warn" role="alert">交接目录「${esc(team.handoff)}」不再符合要求：${esc(team.handoff_problem)}已暂停读写，原有文件不会搬动。 ${btn("edit","去团队设置","link")}</div>` : "";

  async function loadWorks() { works = await request(workAPI + "?team=" + team.id); }
  async function loadWork(id) { work = await request(workAPI + "?team=" + team.id + "&task=" + id); }
  const wpost = body => request(workAPI, { team: team.id, ...body });

  function workList() {
    if (!works) return `<p>${busy ? "正在读取协作任务…" : ""}</p>`;
    const rows = works.map(w => `<tr><td><b>${esc(w.code)}</b> ${esc(w.title)}<small>${esc(w.source)} · 第 ${w.round} 轮 · ${esc(shortV(w.version))}</small></td>
      <td>${esc(w.module_name || "已删除的模块")}</td><td>${statePill(w)}</td><td>${esc(w.step.member.name)}<small>${esc(tools[w.step.member.tool] || "")}</small></td>
      <td title="${esc(nextStep(w))}">${esc(listStep(w))}</td><td>${btn("workOpen:" + w.id, "查看", "link")}</td></tr>`).join("");
    return handoffWarn() + `<div class="tm-table"><table><thead><tr>${["任务", "模块", "当前状态", "负责人", "下一步", "操作"].map(t => `<th>${t}</th>`).join("")}</tr></thead><tbody>${rows}</tbody></table>
      ${works.length ? "" : `<p>还没有协作任务。${btn("workNew", "新建协作任务", "link")}</p>`}</div>` +
      tip("确认任务后，AgentRelay 在验收成员的会话里自动开始，做完自动收报告。只有一条可执行的新工作才调用模型；空闲、等待、暂停和额度用完时不调用。开不了时可以复制交接指令手动交接。");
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
        ${pv.members.length ? select("wmember", "独立验收成员", f.member, pv.members.map(a => [a.id, a.name + " · " + tools[a.tool]])) :
          `<div class="tm-tip warn">这个模块还没有独立验收成员。 ${btn("section:members", "去成员与会话", "link")}</div>`}`);
    }
    const dupe = pv?.duplicate || intake.dupe;
    const checks = pv ? box("派发前核对", pv.checks.map(c => `<div class="tm-line tm-pair"><span>${c.ok ? "✓" : "!"} ${esc(c.label)}</span><b>${esc(c.text)}</b></div>`).join("") +
      pair("送验版本", f.version.trim() ? shortV(f.version.trim()) + (pv.local ? " · 本地已找到，远端待核对" : " · 版本待核对") : "送验单内容摘要") +
      (dupe ? `<div class="tm-tip warn">这个版本已经送验过：${esc(dupe.code)}（${esc(states[dupe.state][0])}）。 ${btn("workOpen:" + dupe.id, "打开原任务", "link")}</div>` : "")) : "";
    const member = pv && pv.members.find(a => a.id === Number(f.member));
    const next = box("接下来", (member ? person(member, "独立验收 · " + memberLine(member)) : "<small>选定验收成员后显示。</small>") +
      tip("确认后只创建这一件任务，在交接目录里生成验收任务包，并在验收成员的会话里自动开始（工具已连上、会话空闲时）。Kiro 的会话由 AgentRelay 从 IDE 接过来做，做完后在 IDE 里关掉标签再打开就能看到。") +
      `<small>验收成员先读验收依据、写检查清单，再看研发自测材料。做完后 AgentRelay 读取报告，核对任务、尝试、验收人和版本后转为待处理。</small>`);
    return head(team.name + "　/　协作任务", "新建协作任务", btn("workBack", "返回协作任务")) + handoffWarn() +
      `<div class="tm-split"><div>${box("任务来源", mods + pair("工作流程", "独立验收 · 自动开始") + start + file)}${fields}</div><aside>${checks}${next}${permBox("")}</aside></div>` +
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
    return box("执行情况", pair("谁在做", a.name + "（" + tools[r.tool] + " · " + (a.model || "默认模型") + "）") +
      `<div class="tm-line tm-pair"><span>在哪个会话</span><b title="${esc(r.session)}">${esc(r.session ? "…" + r.session.slice(-12) : "新的专属会话")}</b></div>` +
      (r.tool === "kiro" && r.folder ? pair("到哪里找", "在 Kiro IDE 里打开文件夹 " + r.folder + " 的窗口，在会话列表里找「…" + r.session.slice(-6) + "」") : "") +
      pair("开始时间", clock(r.started || r.created)) + pair("最后活动", clock(r.last || r.ended)) + (r.step ? pair("最近一步", r.step) : "") +
      pair("已用额度", credits(r) + (r.tool === "kiro" ? "" : " · " + tools[r.tool] + " 的用量统计不到")) + pair("这次派发", st + (r.auto ? " · 自动重试" : "")), pill(st, r.state === "sent" ? "ac" : r.state === "ended" ? "ok" : "wa"));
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
    if (w.state === "draft") todo = `<p>草稿还没有生成任务包。</p>` + btn("wact:confirm", "确认并生成任务包", "pri");
    if (w.state === "review") todo = tip(w.reason || unfinished, "warn") + btn("wact:recheck", "重新核对", "pri");
    if (w.state === "ready" && hand) todo = handover(w, true) + `<small>这个任务创建于手动交接的版本。要让 AgentRelay 自动开始，点「换一次尝试」。</small>` + btn("wact:retry", "换一次尝试", "link");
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
      `<div class="tm-row">${btn("wact:resume", "恢复", "pri")}</div><small>恢复前会重新核对验收成员、模型和交接目录${w.paused_from === "ready" ? "，再自动开始一次" : ""}。</small>`;
    if (w.state === "cancelled") todo = `<p>任务已取消。之后送回的报告只记入历史。</p>` + (att ? btn("wreport:file", "把迟到的报告记入历史", "link") : "");
    if (w.state === "closed") todo = `<p>任务已结束。</p>`;
    const timeline = `<ol class="tm-log">${(w.events || []).map(e => `<li><time>${esc(when(e.at))}</time><span>${esc(e.text)}</span></li>`).join("")}</ol>`;
    const files = (w.artifacts || []).map(f => `<div class="tm-line tm-pair"><span>${esc({ source: "送验单快照", package: "验收任务包", report: "验收报告" }[f.kind])}${f.late ? " · 迟到" : ""}<small>${esc(f.path)}</small></span><b title="${esc(f.sha256)}">${esc(f.sha256.slice(0, 8))} · ${esc({ imported: "导入", generated: "生成", manual: "手动回填", executed: "AgentRelay 执行" }[f.origin])}</b></div>`).join("");
    const live = !["cancelled", "closed"].includes(w.state);
    const actions = (["review", "ready", "waiting"].includes(w.state) ? btn("wact:pause", "暂停") : "") + (live ? btn("wact:cancel", "取消任务", "k-danger") : "") + btn("wrefresh", "刷新") + btn("workBack", "返回协作任务");
    return head(team.name + "　/　协作任务　/　" + w.code, w.code + " · " + w.title, actions) + handoffWarn() + stepper +
      `<div class="tm-split"><div>${box("需要我做什么", near() + todo, statePill(w))}${runBox(w)}${box("协作记录", timeline)}</div><aside>` +
      box("谁负责", person(a, "独立验收 · " + memberLine(a)) + pair("模块", w.module_name || "已删除的模块") + pair("工作项", w.source) +
        (w.replaces ? `<div class="tm-line tm-pair"><span>重新送验</span><b>取代已取消的 ${btn("workOpen:" + w.replaces, "T-" + w.replaces, "link")}</b></div>` : "") +
        `<div class="tm-line tm-pair"><span>输入版本</span><b title="${esc(w.version)}">${esc(shortV(w.version))} · ${esc(w.version_kind === "digest" ? "内容摘要" : w.version_check === "local" ? "本地已找到，远端待核对" : "版本待核对")}</b></div>` +
        pair("验收依据", w.basis) + pair("轮次", "第 " + w.round + " 轮") + pair("尝试", att ? "A-" + att.id + "（第 " + att.n + " 次 · " + (hand ? "手动" : "自动开始") + "）" : "未生成") + pair("当前状态", states[w.state][0]) + pair("下一步", nextStep(w))) +
      permBox(w.report, hand) + box("交付物", (w.deliverables || []).map(d => `<div>· ${esc(d)}</div>`).join("")) + box("文件", files || "<small>还没有文件。</small>") + `</aside></div>`;
  }

  async function workAct(id, kind, extra = {}) {
    await perform(id, async () => {
      try { await wpost({ op: "act", action: { task: work.id, revision: work.revision, kind, request: rid(), ...extra } }); }
      finally { await loadWork(work.id).catch(() => {}); }
      if (kind === "report") reportText = "";
      note = { start: "已记为在 IDE 里开始（手动）。", report: "报告已核对并回填。", pause: work.state === "running" ? "这一轮做完后暂停。" : "任务已暂停。",
        resume: "任务已恢复。", cancel: "任务已取消。", close: "任务已结束。", stop: "正在停止这次执行…", dispatch: "已让 AgentRelay 再试一次。",
        retry: "已换一次尝试，AgentRelay 会用新的任务包自动开始。", confirm: "已确认草稿，正在生成任务包并自动开始。", recheck: "已重新核对。" }[kind] || "";
      if (work.state === "paused" && kind !== "pause" && kind !== "stop") note = "";
    });
  }

  // near is the feedback shown next to the controls of a work view.
  const near = () => error ? `<div role="alert" class="tm-tip warn">${esc(error)}${conflict ? " " + btn(mode === "workView" ? "wrefresh" : "reload", "重新加载", "link") : ""}</div>` :
    note ? `<div role="status" class="good">${esc(note)}</div>` : "";
  function page(v) {
    view=v;
    if ((mode === "workView" && work) || mode === "workNew") return `<div class="tm">${!teams ? "" : mode === "workNew" ? newWork() : workDetail()}</div>`;
    const feedback = error ? `<div role="alert" class="tm-tip warn">${esc(error)} ${conflict || !teams ? btn("reload","重新加载团队","link") : ""}</div>` :
      note ? `<div role="status" class="good">${esc(note)}</div>` : "";
    const html = !teams ? (busy ? "正在读取团队…" : "") : mode==="member" ? memberForm() :
      mode==="create"||mode==="edit" ? teamForm() : mode==="workNew" ? newWork() : mode==="workView" ? (work ? workDetail() : busy ? "正在读取协作任务…" : head(team.name + "　/　协作任务", "协作任务", btn("workBack", "返回协作任务"))) : mode ? moduleForm() : overview();
    return `<div class="tm">${feedback}${html}</div>`;
  }

  function next() {
    if (mode==="create" && !step && (!draft.name.trim() || !draft.module_name.trim() || !projectOf(draft))) return "请填写团队名称、首个模块，并选择项目目录。";
    if (mode==="create" && !step && draft.project===SUB && !folders().includes(projectOf(draft)) && !insideAdded(projectOf(draft)))
      return "子文件夹要在已添加的文件夹里面，填完整路径（例如 "+(folders()[0]||"/Users/you/workspace")+"/demo-app）。别的位置请先在「连接」里添加。";
    if (member) {
      if (!step && (!member.name.trim() || !member.prompt.trim() || !member.deliverable.trim())) return "请填写成员名称、交付物和角色提示词。";
      if (step===1 && source==="existing" && !sessions.some(s=>s.id===member.session && !s.block && (!s.owner||s.owner===member.id))) return "请选择空闲会话，或创建专属会话。";
      if (step===2 && strategy==="fixed" && !member.model.trim()) return "请选择或填写模型。";
      if (step===2 && member.model && member.tool==="kiro" && !models().some(m=>m.id===member.model)) return "模型不可用，请刷新后重选。";
    }
    step++;
    if (member && step===1 && source==="existing") readSessions();
    return "";
  }
  function submit() {
    if (mode==="member") {
      if (![member.per_task,member.daily].every(n=>/^\d*$/.test(n))) { error="预算请填非负整数，或留空。"; return draw(); }
      const a={...member,per_task:Number(member.per_task),daily:Number(member.daily),model:member.model.trim()};
      return save("submit",{action:"save",member:a},"已保存成员「"+a.name+"」的配置。");
    }
    const {preset,sub,...values}=draft;
    if (mode==="create") { values.project=projectOf(draft); values.add_project=addsProject(draft); }
    const action=mode==="copyModule"?"addModule":mode;
    return save("submit",{action,...values},mode==="create"?"团队已创建。":"已保存配置。");
  }
  function handle(id) {
    if (busy) return;
    const [key,val]=id.split(":");
    error=note="";
    switch(key){
      case "reload": reset(); works = null; return open(true);
      case "section":
        section = val; reset();
        if (val === "work") return perform("reload", loadWorks);
        break;
      case "workNew": reset(); mode = "workNew"; startIntake(); break;
      case "workBack": reset(); work = null; section = "work"; return perform("reload", loadWorks);
      case "workOpen": reset(); mode = "workView"; reportText = ""; work = null; fallbackOpen = false; return perform("reload", () => loadWork(Number(val)));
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
          note = r.existing ? "这个版本已经送验过，已打开原任务。" : key === "wdraft" ? "已存为草稿。" : ["ready", "running"].includes(work.state) ? "已创建验收任务并生成任务包，正在自动开始。" : "任务已创建，核对还没有通过，见下方原因。";
        });
      }
      case "wact": {
        if (val === "cancel" && !confirm("确认取消协作任务 " + work.code + "「" + work.title + "」？取消后不能恢复，之后送回的报告只记入历史；交接目录里的文件保留。")) break;
        if (val === "retry" && !confirm("换一次尝试？原尝试的任务包和交接指令作废，它之后送回的报告不再计入；AgentRelay 会用新的任务包自动开始。")) break;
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
      case "create":
        reset();mode="create";draft={name:"",module_name:"",project:folders()[0]||"",handoff:""};template(val);break;
      case "edit": mode=key; draft={name:team.name,handoff:team.handoff};break;
      case "template": template(val);break;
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
          strategy="default"; source="private"; sessions=[];query="";
        }
        break;
      case "strategy":
        strategy=val;
        if(val==="default") { member.model="";member.effort=""; }
        break;
      case "source":
        if(source!==val) {member.session="";source=val;query="";}
        if(val==="existing") return readSessions();
        break;
      case "sessions":return readSessions();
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
  document.addEventListener("click",e=>{
    const b=e.target.closest(".tm [data-team]");
    if(b && !b.disabled) handle(b.dataset.team);
  });
  // The manual fallback stays open across the view's refreshes.
  document.addEventListener("toggle",e=>{ if(e.target.classList?.contains("tm-fallback")) fallbackOpen=e.target.open; },true);
  document.addEventListener("input",e=>{
    const el=e.target;
    if(el.closest(".tm")&&el.dataset.wf&&intake){
      if(el.dataset.wf==="file") intake.file=el.value; else if(intake.fields) intake.fields[el.dataset.wf]=el.value;
      return;
    }
    if(el.closest(".tm")&&el.dataset.wr){
      const was=!!reportText.trim(); reportText=el.value;
      if(was!==!!reportText.trim()) draw();
      return;
    }
    const key=el.dataset.tf;
    if(!key||el.tagName==="SELECT") return;
    if(key==="query"){query=el.value;document.getElementById("tm-sessions").innerHTML=sessionList();return;}
    (member||draft)[key]=el.value;
  });
  document.addEventListener("change",e=>{
    const el=e.target,k=el.dataset.tf,v=el.value;
    if(!k||el.tagName!=="SELECT"||busy) return;
    error=note="";
    if(k==="wmodule"){ intake.module=Number(v); intake.preview=null; intake.fields=null; draw(); return; }
    if(k==="wmember"){ intake.fields.member=Number(v); draw(); return; }
    if(k==="team") { pick(Number(v)); works=null; if(section==="work") return perform("reload", loadWorks); }
    else if(k==="module") pick(team.id,Number(v));
    else if(k.startsWith("preset-")) draft.members[Number(k.slice(7))].tool=v;
    else if(k==="role"){
      const old=roles[member.role],fresh=baseMember(v);
      for(const [i,key] of ["name","deliverable","prompt"].entries()) if(!member[key]||member[key]===old[i]) member[key]=fresh[key];
      if (member.role!==v && member.session) {
        member.session="";source="private";sessions=[];
        note="角色已变化，已切换到新的专属会话。保存后才会解除原绑定。";
      }
      member.role=v;
    } else {
      (member||draft)[k]=v;
      if(k==="model") member.effort="";
      if(k==="project") template(draft.preset);
      if(k==="project" && v===SUB && !draft.sub) draft.sub=(folders()[0]||"")+"/";
    }
    draw();
  });
  // While a task is starting or running, the open view follows it (the
  // local console API only; no model is asked).
  const moving = w => w.state === "running" || (w.state === "ready" && !w.reason && !manual(w));
  setInterval(() => {
    if (busy || window.ARK?.K?.tab !== "teams" || document.hidden) return;
    if (mode === "workView" && work && moving(work)) loadWork(work.id).then(draw, () => {});
    else if (!mode && section === "work" && works && works.some(moving)) loadWorks().then(draw, () => {});
  }, 4000);
  window.ARTeams={init: h=>{host=h;},open,page};
})();
