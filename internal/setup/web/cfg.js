"use strict";
// Parts of the console (控制台) that manage lines, workspaces, Kiro's model
// and effort, the notification chat and the optional features.
(function () {
  const W = window.ARW;
  const { esc, req, pill, kindText, bytes } = W;
  const btn = (label, body, cls, inputs) => `<button class="b ${cls || ""}" data-a="req" data-req="${req(body)}"${inputs ? ` data-in="${esc(inputs)}"` : ""}>${esc(label)}</button>`;

  function itemsHTML(r) {
    if (!r) return "";
    const ic = { pass: "✓", fail: "✗", waiting: "…", recorded: "✓", todo: "○" };
    const cl = { pass: "ok", fail: "bad", waiting: "wa", recorded: "ok", todo: "wait" };
    let h = `<div class="chk">${(r.items || []).map((it) => `<div class="ci ${cl[it.status]}"><span class="ic">${ic[it.status]}</span><div>${esc(it.label)}${it.detail ? `<small>${esc(it.detail)}</small>` : ""}</div></div>`).join("")}${r.note ? `<div class="small muted">${esc(r.note)}</div>` : ""}</div>`;
    const f = (r.items || []).find((i) => i.status === "fail");
    if (f && f.fix) h += `<div class="fix"><b>${esc(f.fix.title)}</b>${esc(f.fix.text)}</div>`;
    return h;
  }

  function line(l, c) {
    const title = l.channel_name + " → " + l.executor_name;
    let h = `<div class="card"><div class="ct"><span class="cm-name" title="${esc(title)}">${esc(title)}</span>${l.state !== "active" ? pill("已暂停：" + (l.reason_text || l.reason), "bad") : l.reconfigure_text ? pill("连不上" + (l.channel === "lark" ? " " : "") + l.channel_name, "bad") : l.no_workspace ? pill("还没有文件夹，不接活", "bad") : c.intake === "open" ? pill("正常", "ok") : pill("正常，已暂停接活")}</div>`;
    if (l.auto_tiers) h += `<div class="small muted">${esc(l.auto_tiers)} <button class="b link" data-a="kcm:tiers">改三档</button></div>`;
    const reconf = { action: "line", args: { op: "reconfigure", id: String(l.id) } };
    if (l.reconfigure_text) h += `<div class="fix"><b>要重新配置应用</b>${esc(l.reconfigure_text)}</div><div class="row">${btn("重新配置应用", reconf, "pri")}</div>`;
    if (l.reconfigure_result) h += itemsHTML(l.reconfigure_result);
    if (l.no_workspace) h += `<div class="small muted">在「文件夹」里给 ${esc(l.executor_name)} 添加一个文件夹，就开始接活。</div>`;
    if (l.state === "paused") {
      if (l.repair === "auto") h += `<div class="small muted">缺的程序回来后会自动恢复接活。程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。</div>`;
      else if (l.repair === "login") h += `<div class="row">${btn(l.repairing ? "正在检查…" : "我已重新登录，检查一下", { action: "line", args: { op: "repair", id: String(l.id) } }, "pri")}${btn("去重新登录", { action: "flow", value: "setup_executor", args: { executor: l.executor } })}</div>`;
      else h += `<div class="row">${btn(l.repairing ? "正在试跑…" : "重新试跑一次", { action: "line", args: { op: "repair", id: String(l.id) } }, "pri")}</div>`;
      h += itemsHTML(l.repair_result);
    }
    if (l.switch) {
      // The button stays where it was, greyed while the trial runs, and says
      // why next to it (第 6 版 01).
      h += l.switch.running ? `<div class="row"><button class="b" disabled>换成 ${esc(l.switch.name)}</button><span class="small cm-wait"><span class="spin"></span> 在试跑… 换好之前新消息仍按原来的处理</span></div>` : `<div class="pend">换成 ${esc(l.switch.name)} 没有成功，仍由 ${esc(l.executor_name)} 处理。</div>`;
      h += itemsHTML(l.switch.result);
      if (!l.switch.running) h += `<div class="row">${btn("再试一次", { action: "line", args: { op: "switch", id: String(l.binding), executor: l.switch.executor } })}${btn("不换了", { action: "line", args: { op: "cancel_switch", id: String(l.binding) } }, "link")}</div>`;
    } else {
      const others = (c.executors || []).filter((e) => e.executor !== l.executor);
      h += `<div class="row">${others.map((e) => e.ready ? btn("换成 " + e.name, { action: "line", args: { op: "switch", id: String(l.binding), executor: e.executor } }) : btn("先安装并登录 " + e.name, { action: "flow", value: "setup_executor", args: { executor: e.executor } }, "link")).join("")}${window.ARCM.switchButtons(l)}</div><div class="small muted">换 AI 助手不用重新连接聊天工具；先用新助手试跑一次，通过才换。</div>`;
    }
    if (l.can_reconfigure && !l.reconfigure_text) h += `<div class="row">${btn("重新配置应用", reconf, "link")}<span class="small muted">密钥换过，或者想换一个${esc(l.channel_name)}应用时用。</span></div>`;
    return h + `</div>`;
  }

  function folderRow(w, f, many) {
    return `<div class="ws"><span class="fic"></span><div class="grow"><span class="small mono">${esc(f.path)}</span> ${pill(kindText(f.kind))}${f.default_branch && f.kind === "git" ? " " + pill("默认分支 " + f.default_branch) : ""}${f.icloud ? `<div class="small muted">在 iCloud 云盘里：只在云端的文件 AI 可能看不到</div>` : ""}</div>${many ? btn("移除这个文件夹", { action: "workspace", args: { op: "remove_folder", id: String(w.id), folder: String(f.id) } }, "link") : ""}</div>`;
  }
  // The first folder's Kiro hook and MCP configuration files: kiro-cli loads
  // them in phone tasks and runs them outside the sandbox, so Kiro starts
  // there only when every file is let run with the content it has now.
  function configFiles(w) {
    const files = (w.folders[0] || {}).config || [];
    if (!files.length) return "";
    const blocking = files.some((f) => f.state !== "trusted");
    const st = { trusted: pill("已允许", "ok"), new: pill("还没允许", "bad"), changed: pill("允许后改过", "bad"), blocked: pill("不能允许", "bad") };
    let h = `<div class="card"><div class="ct"><span>自动运行的命令</span>${blocking ? pill("还有没允许的，Kiro 不在这里干活", "bad") : pill("都已允许", "ok")}</div>`;
    h += `<div class="small muted">这个文件夹里给 Kiro 配了自动运行的命令（放在 <code>.kiro/hooks</code> 和 <code>.kiro/settings</code> 里）。AI 干活时它们会自己运行，不受 AgentRelay 的安全限制，能做你本人能做的任何事。只允许你看过、确认没问题的；它们一改就要重新允许。下面的说明是配置的人写在文件里的。</div>`;
    h += files.map((f) => {
      let d = `<div class="ws"><div class="grow"><div class="cfgi">${W.configItem(f)}</div>${st[f.state] || ""}`;
      if ((f.refs || []).length) d += `<div class="small"><b>注意：</b>它会用到这个文件夹里的 ${f.refs.map((r) => `<code>${esc(r)}</code>`).join("、")}。AI 能改这些文件，等于能借它运行任何命令，确认真的需要再允许。</div>`;
      d += `</div>`;
      if (f.state === "new" || f.state === "changed") d += btn("允许", { action: "workspace", args: { op: "trust_config", id: String(w.id), path: f.path, sha256: f.sha256 } }, "");
      else if (f.state === "trusted") d += btn("不再允许", { action: "workspace", args: { op: "untrust_config", id: String(w.id), path: f.path } }, "link");
      return d + `</div>`;
    }).join("");
    return h + `</div>`;
  }
  function pending(c, ex, into) {
    const f = c.folder;
    if (!f || f.executor !== ex || (f.into || 0) !== into) return "";
    let h = W.folderCard(f, "cfg");
    const failed = ((f.result || {}).items || []).some((i) => i.status === "fail");
    if (failed) h += itemsHTML(f.result);
    if (failed || f.duplicate) h += `<div class="row"><button class="b" data-a="cfgpick">换一个</button><button class="b link" data-a="cfgcancel">取消</button></div>`;
    return h;
  }
  function workspaces(c, ex, name) {
    const list = (c.workspaces || []).filter((w) => w.executor === ex);
    const kiro = ex === "kiro";
    let h = `<div class="card"><div class="ct"><span>${esc(name)} 的工作区</span>${c.no_window ? `<input id="wsp-${ex}" placeholder="文件夹的完整路径，例如 /Users/你/项目" size="32">${btn("添加工作区", { action: "workspace", args: { op: "path", executor: ex } }, "", "path=#wsp-" + ex)}` : btn(c.picking ? "正在打开…" : "添加工作区…", { action: "workspace", args: { op: "pick", executor: ex } })}</div>`;
    h += `<div class="small muted">${kiro ? "一个工作区可以有几个文件夹，和 Kiro IDE 里一个窗口打开几个文件夹一样：AI 在第一个文件夹里开工，其他文件夹也能直接改。" : `${esc(name)} 的一个工作区就是一个文件夹。`}${list.length ? "" : `还没有文件夹，用 ${esc(name)} 的聊天工具不接活。`}</div>`;
    h += list.map((w) => {
      const many = kiro && w.folders.length > 1;
      return `<div class="card"><div class="ws"><div class="grow"><b>${esc(w.name)}</b></div><input id="rn-${w.id}" value="${esc(w.name)}" maxlength="64">${btn("改名", { action: "workspace", args: { op: "rename", id: String(w.id) } }, "", "name=#rn-" + w.id)}
${btn("移除", { action: "workspace", args: { op: "remove", id: String(w.id) } }, "link")}</div>${w.folders.map((f) => folderRow(w, f, many)).join("")}${kiro ? configFiles(w) : ""}${kiro ? `<div class="row">${c.no_window ? `<input id="wsf-${w.id}" placeholder="文件夹的完整路径" size="32">${btn("添加文件夹", { action: "workspace", args: { op: "path", executor: ex, id: String(w.id) } }, "link", "path=#wsf-" + w.id)}` : btn("添加文件夹…", { action: "workspace", args: { op: "pick", executor: ex, id: String(w.id) } }, "link")}</div>` : ""}${pending(c, ex, w.id)}</div>`;
    }).join("");
    h += pending(c, ex, 0);
    return h + `<div class="small muted">移除只是不再接这个工作区的任务，文件夹里的文件不动；它的任务不能再接着做。</div></div>`;
  }
  // The parts the console's 「连接」 and 「通知」 tabs are made of; they keep
  // the actions of the old 「已配置」 view.
  // othersCard is 「其他 AI 助手」: the helpers no line runs, each usable in a
  // chat with its prefix (/codex 内容) once installed, logged in, tried once
  // and given a folder.
  function othersCard(c) {
    const others = (c.executors || []).filter((e) => !e.in_line);
    const mine = window.ARCM.otherRows(c);
    if (!others.length && !mine) return "";
    const def = ((c.lines || [])[0] || {}).executor_name || "线路上的助手";
    const rows = others.map((e) => {
      const word = "/" + e.executor;
      const folders = (c.workspaces || []).filter((w) => w.executor === e.executor).length;
      let st, act = "", note = "";
      if (e.verifying) {
        st = pill("正在试跑…", "wa");
        note = "要一两分钟，会真的跑一个小任务。";
      } else if (!e.found) {
        st = pill("没装");
        act = btn("安装并登录", { action: "flow", value: "setup_executor", args: { executor: e.executor } }, "link");
      } else if (!e.logged_in) {
        st = pill("没登录", "bad");
        act = btn("去登录", { action: "flow", value: "setup_executor", args: { executor: e.executor } }, "link");
      } else if (!e.verified) {
        st = pill("还没试跑", "wa");
        act = btn("试跑一次", { action: "line", args: { op: "verify_executor", executor: e.executor } }, "pri");
        note = "试跑通过后才能在聊天里叫它。";
      } else if (!folders) {
        st = pill("还没有文件夹", "wa");
        note = `在下面「${esc(e.name)} 的工作区」里加上你要它干活的文件夹（和 ${esc(def)} 用同一个就行）。`;
      } else {
        st = pill("能用", "ok");
        note = `在聊天里发「${word} 要做的事」就用它开一个新任务，之后接着说的话还是它做。`;
      }
      if (e.verified && !e.verifying) act += btn("再试跑一次", { action: "line", args: { op: "verify_executor", executor: e.executor } }, "link");
      const fail = e.verify_result && (e.verify_result.items || []).some((i) => i.status === "fail") ? itemsHTML(e.verify_result) : "";
      return `<div class="ws"><div class="grow"><b>${esc(e.name)}</b> ${st}${note ? `<div class="small muted">${note}</div>` : ""}${fail}</div>${act}</div>`;
    }).join("");
    return `<div class="card"><div class="ct"><span>其他 AI 助手</span></div><div class="small muted">聊天里不写前缀时由 ${esc(def)} 做；消息开头写 /codex、/claude、/kiro，就换成对应的助手开一个新任务，几个助手可以同时干活。团队成员也从这里选。</div>${rows}${mine}</div>`;
  }
  function missingCards(c) {
    return (c.missing || []).map((m) => `<div class="card"><div class="ct"><span>${esc(m.name)} 还没在${esc(m.label)}上试跑过</span>${btn(m.running ? "正在试跑…" : "试跑一次", { action: "line", args: { op: "verify", id: String(m.profile) } }, "pri")}</div><div class="small muted">试跑通过之前，${esc(m.label)}上的任务不会接。</div>${itemsHTML(m.result)}</div>`).join("");
  }
  function modelCard(c) {
    if (!c.kiro) return "";
    const k = c.kiro;
    return `<div class="card"><div class="ct"><span>Kiro 的模型和思考深度</span>${btn("刷新模型列表", { action: "settings", args: { refresh_models: String(k.profile) } }, "link")}</div><div class="fld-row"><div class="fld"><label>模型</label><select id="k-model"><option value="">默认（推荐）</option>${(k.models || []).map((m) => `<option value="${esc(m.id)}" ${m.id === k.model ? "selected" : ""}>${esc(m.name)}</option>`).join("")}${k.model && !(k.models || []).some((m) => m.id === k.model) ? `<option value="${esc(k.model)}" selected>${esc(k.model)}</option>` : ""}</select></div><div class="fld"><label>思考深度</label><select id="k-effort"><option value="">默认</option>${(k.efforts || []).map((e) => `<option ${e === k.effort ? "selected" : ""}>${esc(e)}</option>`).join("")}</select></div>${btn("保存", { action: "settings", args: { profile: String(k.profile) } }, "pri", "model=#k-model,effort=#k-effort")}</div><div class="small muted">关掉「按任务自动选」时用这里的固定设置。不确定就用默认的。</div></div>`;
  }
  function notifyChatCard(c) {
    return `<div class="card"><div class="ct"><span>通知发到哪个私聊</span><button class="b" data-a="ctest">发一条测试消息</button></div><div class="fld"><select data-c="req" data-req="${req({ action: "settings" })}" data-arg="notify_chat">${(c.lines || []).map((l) => `<option value="${l.binding}" ${l.binding === c.notify_chat ? "selected" : ""}>${esc(l.channel_name)}（${esc(l.executor_name)}）</option>`).join("")}</select><small>电脑上 Kiro IDE 做完时的推送、已上线、程序不见了、每日小结和设置改动的提醒，都发到这里。</small></div></div>`;
  }
  function featuresCard(c) {
    const feat = (key, label, desc) => `<label class="switch"><input type="checkbox" data-c="req" data-req="${req({ action: "settings" })}" data-arg="${key}" data-on="1" data-off="0" ${c.features[key] ? "checked" : ""}> <span><b>${esc(label)}</b><br><span class="small muted">${esc(desc)}</span></span></label>`;
    const ideDesc = "你离开电脑时，电脑上 Kiro IDE 里的会话做完一轮就推到手机，可以长按卡片在这个会话里继续。只支持 Kiro IDE。";
    const hooks = c.hooks || [];
    const hookList = (fs) => `<ul class="small">${fs.map((f) => `<li>${esc(f.workspace)}：<code>${esc(f.file)}</code>${f.exclude ? `；<code>${esc(f.exclude)}</code> 里加一行，不进提交` : ""}${f.state === "conflict" ? "（已经有同名的文件，不会动它，所以收不到推送；把它改名或删掉后刷新这一页）" : f.state === "ours" ? "（已写入）" : ""}</li>`).join("")}</ul>`;
    const confirm = { action: "settings", args: { ide_push: "1", confirm_hooks: "1" } };
    let ide;
    if (c.features.ide_push || !hooks.length) {
      // On, but the file is not written: the push does not come yet.
      const pending = hooks.filter((f) => f.state !== "ours"), canWrite = pending.some((f) => f.state === "new");
      ide = feat("ide_push", "电脑上 Kiro IDE 做完时推到手机", ideDesc) + (c.features.ide_push && pending.length ? `<div class="small"><b>还没生效</b>：推送要用的文件还没写${canWrite ? "，确认后写入" : ""}：</div>${hookList(pending)}${canWrite ? btn("确认写入", confirm, "") : ""}` : "") + pushTarget(c.push_target);
    } else {
      ide = `<div><b>电脑上 Kiro IDE 做完时推到手机</b><br><span class="small muted">${esc(ideDesc)}</span><div class="small">开启时会写这些文件：</div>${hookList(hooks)}${btn("确认写入并开启", confirm, "pri")}</div>`;
    }
    return `<div class="card">${ide}${feat("daily_status", "每日小结", "默认关：同样的内容随时发 /status 或点 Lark 菜单的「状态」就能看。打开后每天到了下面设的时间后发一次：过去 24 小时做了几个任务、用了多少 credits、Kiro 额度还剩多少、各项是否正常。")}${feat("lark_menu", "Lark 机器人菜单", "在 Lark 私聊底部显示「列表」「状态」「新任务」，还可以加「总览」「等你拍板」「额度」（本机直接查，不调用 AI）。需要你在 Lark 开发者后台配一次，事件名见详细说明。")}<div class="switch"><span><b>出问题时提醒</b><br><span class="small muted">登录过期、程序不见了、连不上时都会提醒你。这一项一直开着。电脑睡眠醒来不单独提醒，下次发任务时卡片上写一句离线了多久。</span></span></div></div>`;
  }
  // pushTarget is 「推到哪里」 of the IDE push: the private chat, a Lark
  // group AgentRelay's bot is in, or both (like the old bridge).
  function pushTarget(t) {
    if (!t) return "";
    if (t.problem === "not_lark") return `<div class="small muted">推到群只支持 Lark：通知私聊是 Lark 时才能选群。</div>`;
    const to = t.to || "dm";
    const toSel = `<select data-c="kset" data-key="ide_push_to">${[["dm", "推到私聊"], ["group", "推到群"], ["both", "私聊和群都推"]].map(([v, n]) => `<option value="${v}" ${v === to ? "selected" : ""}>${n}</option>`).join("")}</select>`;
    let group = "";
    if (to !== "dm") {
      if (t.problem === "no_scope") {
        group = `<div class="small">要列出机器人所在的群，Lark 应用还差一项权限 <code>${esc(t.scope)}</code>（获取群组信息）：在 Lark 开发者后台给这个应用开通，再发布一个新版本，然后刷新这一页。</div>`;
      } else if (t.problem === "failed") {
        group = `<div class="small">现在读不到机器人所在的群，过一会儿刷新这一页再试。</div>`;
      } else {
        const gs = t.groups || [];
        const opts = `<option value="" ${t.group ? "" : "selected"}>选一个群</option>` + gs.map((g) => `<option value="${esc(g.chat_id)}" ${g.chat_id === t.group ? "selected" : ""}>${esc(g.name || g.chat_id)}</option>`).join("") +
          (t.group && !gs.some((g) => g.chat_id === t.group) ? `<option value="${esc(t.group)}" selected>${esc(t.group_name || t.group)}（机器人已不在群里）</option>` : "");
        group = `<div class="k-sw-row"><div class="grow"><b>推到哪个群</b><span>${gs.length ? "列的是 AgentRelay 的机器人已经在里面的群。" : "机器人还不在任何群里：先在 Lark 里把 AgentRelay 的机器人拉进群，再刷新这一页。"}群里的卡片只能看；想接着做，在私聊里点那张卡片的「在这个会话里继续」${to === "group" ? "（只推到群时，私聊里没有这张卡片，可以发 /list 再 /use）" : ""}。没选群时照常推到私聊。</span></div><select data-c="kset" data-key="ide_push_group">${opts}</select></div>`;
      }
    }
    return `<div class="k-sw-row"><div class="grow"><b>推到哪里</b><span>和以前的桥接一样，可以推到私聊、群，或者两边都推。</span></div>${toSel}</div>${group}`;
  }
  function moreCard(c) {
    return `<div class="card"><div class="ct"><span>继续配置</span></div><div class="row">${(c.add_channels || []).map((ch) => btn("再连一个" + ch.name, { action: "flow", value: "add_channel", args: { channel: ch.id } })).join("")}${btn("重新检测这台 Mac 上的 AI 助手", { action: "line", args: { op: "detect" } }, "link")}</div></div>`;
  }

  window.ARC = { btn, itemsHTML, line, workspaces, othersCard, missingCards, modelCard, notifyChatCard, featuresCard, moreCard };
})();
