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
  const draw = () => { if (window.ARK.K.tab === "teams" && document.getElementById("app")?.querySelector(".k-wrap")) host.render(); };
  const folders = () => [...new Set((view.configured.workspaces || []).flatMap(w => w.folders.map(f => f.path)))];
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
      a.tool = Object.keys(tools).find(tool => ready(tool,draft.project)) || "kiro";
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
    return head("我的团队", team.name, menu + btn("edit","团队设置") + btn("create:code","新建团队")) +
      `<div class="tm-tabs"><b>成员与会话</b><span>项目目录　<span title="${esc(team.project)}">${esc(team.project.split("/").at(-1))}</span></span>${btn("reload","刷新","link")}</div>
      <div class="tm-line">${toolbar}</div>${table}` +
      box("本模块的权限", `<div class="tm-grid">${members.map(a => person(a,"仅可写入" + roles[a.role][3])).join("") || "成员的写入范围由角色决定。"}</div>`) +
      tip("当前仅保存团队配置，不派发任务。专属会话将在首次派发时创建，已有会话不会被唤醒。") +
      (members.some(a => !ready(a.tool,team.project)) ? `<div>部分工具还没有连接到该项目。 <button class="b link" data-a="ktab:conn">管理连接</button></div>` : "");
  }

  function teamForm() {
    const create = mode === "create";
    const info = box("团队信息", `<div class="tm-grid">${input("name","团队名称",draft.name)}${create ? input("module_name","首个模块",draft.module_name) : ""}</div>
      ${create ? select("project","项目目录",draft.project,folders().map(p=>[p,p])) : pair("项目目录",team.project)}
      ${input("handoff","交接目录 · 可选",draft.handoff,2048,"已有文件夹的完整路径")}
      <small>只记录目录位置，不读取历史任务，也不授予成员目录权限。</small>`);
    if (!create) return head(team.name,"团队设置","") + info + foot("删除仅移除团队配置，保留原会话和文件。",btn("delete","删除团队","k-danger")+btn("cancel","取消")+btn("submit","保存设置","pri"));
    const preset = box("选择团队模板",Object.entries(presets).map(([key,p]) => choice("template:"+key,p[0],key === draft.preset,p[1])).join(""));
    const preview = box("成员与会话", draft.members.map((a,i)=>`<div class="tm-line">${person(a,a.deliverable)}${select("preset-"+i,"AI 工具",a.tool,Object.entries(tools))}</div>`).join("") || "创建后可自由添加成员。");
    return head("我的团队　/　创建团队","新建 AI 团队","") + steps(["基本信息","成员与会话","确认创建"]) +
      (step === 0 ? `<div class="tm-split"><div>${info}${!folders().length ? '<button class="b" data-a="ktab:conn">去连接中添加项目目录</button>' : ""}</div>${preset}</div>` :
      step === 1 ? `<div class="tm-split">${preview}${tip("每位成员使用各自的专属会话。创建后可逐个指定模型、绑定已有会话或调整职责。")}</div>` :
      box("核对团队配置",pair("团队名称",draft.name)+pair("项目目录",draft.project)+pair("首个模块",draft.module_name)+pair("交接目录",draft.handoff||"未设置")+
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
        `…${s.id.slice(-6)} · ${s.model || "默认模型"} · ${new Date(s.updated).toLocaleString()} · ${lock || "空闲"}`,!!lock);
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
        `<div class="tm-line">${input("query","搜索会话名称或 ID",query,128)}${btn("sessions","刷新列表","link")}</div><div id="tm-sessions">${sessionList()}</div>`));
    return [tool, box("绑定预览",person(a,mod.name)+pair("项目目录",team.project)+
      pair("所选会话",source==="private"?"专属会话":selected?.title||a.session||"待选择")+
      (selected ? pair("会话当前模型",selected.model||"未知")+pair("思考强度",selected.effort||"默认") : ""))+
      tip("不抢占 IDE 会话。保存前会再次检查，状态无法确认时请稍后刷新。")];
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
        tip("禁止访问生产凭据、直接推送和合并。当前仅保存权限配置，不启动执行器。")+
        (changed ? tip("保存后解除原会话的绑定，保留历史和文件。新会话不继承授权。","warn"):""));
      right=box("成员预算 · "+unit(a.tool),`<div class="tm-grid">${input("per_task","单任务上限",a.per_task||"",10,"未设置") + input("daily","每日上限",a.daily||"",10,"未设置")}</div><small>填整数，留空表示未设置。更换工具会清空预算。</small>`)+
        box("保存前确认",person(a,tools[a.tool])+pair("模型",model(a))+pair("会话",a.session ? "…"+a.session.slice(-6) : "专属会话"));
    }
    return head(team.name+"　/　"+mod.name+"　/　成员与会话",a.id ? "配置成员 · "+(mod.members.find(v=>v.id===a.id)?.name||"") : "添加成员",btn("cancel","返回成员列表"))+
      steps(titles)+`<div class="tm-split"><div>${left}</div><aside>${right}</aside></div>`+
      foot("保存配置不会向 AI 发送消息。",(a.id&&!step ? btn("remove","移除成员","k-danger"):"")+btn(step?"back":"cancel",step?"上一步":"取消")+
        (step===3 ? btn("submit",a.id?"保存设置":"添加成员","pri") : btn("next","下一步 · "+titles[step+1],"pri")));
  }
  function page(v) {
    view=v;
    const feedback = error ? `<div role="alert" class="tm-tip warn">${esc(error)} ${conflict || !teams ? btn("reload","重新加载团队","link") : ""}</div>` :
      note ? `<div role="status" class="good">${esc(note)}</div>` : "";
    const html = !teams ? (busy ? "正在读取团队…" : "") : mode==="member" ? memberForm() :
      mode==="create"||mode==="edit" ? teamForm() : mode ? moduleForm() : overview();
    return `<div class="tm">${feedback}${html}</div>`;
  }

  function next() {
    if (mode==="create" && !step && (!draft.name.trim() || !draft.module_name.trim() || !draft.project)) return "请填写团队名称、首个模块，并选择项目目录。";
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
    const {preset,...values}=draft;
    const action=mode==="copyModule"?"addModule":mode;
    return save("submit",{action,...values},mode==="create"?"团队已创建。":"已保存配置。");
  }
  function handle(id) {
    if (busy) return;
    const [key,val]=id.split(":");
    error=note="";
    switch(key){
      case "reload": reset(); return open(true);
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
  document.addEventListener("input",e=>{
    const el=e.target,key=el.dataset.tf;
    if(!key||el.tagName==="SELECT") return;
    if(key==="query"){query=el.value;document.getElementById("tm-sessions").innerHTML=sessionList();return;}
    (member||draft)[key]=el.value;
  });
  document.addEventListener("change",e=>{
    const el=e.target,k=el.dataset.tf,v=el.value;
    if(!k||el.tagName!=="SELECT"||busy) return;
    error=note="";
    if(k==="team") pick(Number(v));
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
    }
    draw();
  });
  window.ARTeams={init: h=>{host=h;},open,page};
})();
