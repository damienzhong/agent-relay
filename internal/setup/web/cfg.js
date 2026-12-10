"use strict";
// The 「已配置」 view: lines, workspaces, intake switch, Kiro's model and
// effort, notification chat and the optional features.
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
    let h = `<div class="card"><div class="ct"><span>${esc(l.channel_name)} → ${esc(l.executor_name)}</span>${l.state !== "active" ? pill("已暂停：" + (l.reason_text || l.reason), "bad") : l.reconfigure_text ? pill("连不上" + (l.channel === "lark" ? " " : "") + l.channel_name, "bad") : l.no_workspace ? pill("还没有工作区，不接单", "bad") : c.intake === "open" ? pill("正在接单", "ok") : pill("线路正常，接单已暂停")}</div>`;
    const reconf = { action: "line", args: { op: "reconfigure", id: String(l.id) } };
    if (l.reconfigure_text) h += `<div class="fix"><b>要重新配置应用</b>${esc(l.reconfigure_text)}</div><div class="row">${btn("重新配置应用", reconf, "pri")}</div>`;
    if (l.reconfigure_result) h += itemsHTML(l.reconfigure_result);
    if (l.no_workspace) h += `<div class="small muted">在下面给 ${esc(l.executor_name)} 添加一个工作区，这条线路就开始接单。</div>`;
    if (l.state === "paused") {
      if (l.repair === "auto") h += `<div class="small muted">缺的程序回来后，这条线路会自动恢复。程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。</div>`;
      else if (l.repair === "login") h += `<div class="row">${btn(l.repairing ? "正在检查…" : "我已重新登录，检查一下", { action: "line", args: { op: "repair", id: String(l.id) } }, "pri")}${btn("去重新登录", { action: "flow", value: "setup_executor", args: { executor: l.executor } })}</div>`;
      else h += `<div class="row">${btn(l.repairing ? "正在试跑…" : "重新试跑一次", { action: "line", args: { op: "repair", id: String(l.id) } }, "pri")}</div>`;
      h += itemsHTML(l.repair_result);
    }
    if (l.switch) {
      h += `<div class="pend">${l.switch.running ? `<span class="spin"></span>&nbsp; 正在试跑 ${esc(l.switch.name)}，通过后换过去。换好之前，新消息仍由 ${esc(l.executor_name)} 处理。` : `换成 ${esc(l.switch.name)} 没有成功，仍由 ${esc(l.executor_name)} 处理。`}</div>${itemsHTML(l.switch.result)}`;
      if (!l.switch.running) h += `<div class="row">${btn("再试一次", { action: "line", args: { op: "switch", id: String(l.binding), executor: l.switch.executor } })}${btn("不换了", { action: "line", args: { op: "cancel_switch", id: String(l.binding) } }, "link")}</div>`;
    } else {
      const others = (c.executors || []).filter((e) => e.executor !== l.executor);
      h += `<div class="row">${others.map((e) => e.ready ? btn("换成 " + e.name, { action: "line", args: { op: "switch", id: String(l.binding), executor: e.executor } }) : btn("先安装并登录 " + e.name, { action: "flow", value: "setup_executor", args: { executor: e.executor } }, "link")).join("")}<span class="small muted">换 AI 助手不用重新绑定，也不用重新验通。</span></div>`;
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
    const st = { trusted: pill("已放行", "ok"), new: pill("没放行", "bad"), changed: pill("放行后改过", "bad"), blocked: pill("不能放行", "bad") };
    let h = `<div class="card"><div class="ct"><span>Kiro 钩子和 MCP 配置</span>${blocking ? pill("有没放行的文件，Kiro 不在这里开工", "bad") : pill("都已放行", "ok")}</div>`;
    h += `<div class="small muted">手机派的任务里，Kiro 会加载 <code>.kiro/hooks</code> 和 <code>.kiro/settings</code> 里的文件，并在沙箱外、用你的全部权限运行它们。只放行你看过、信任的文件；文件一改就要重新放行。</div>`;
    h += files.map((f) => {
      let d = `<div class="ws"><div class="grow"><span class="small mono">${esc(f.rel)}</span> ${st[f.state] || ""}`;
      if (f.problem) d += `<div class="small">${esc(f.problem)}</div>`;
      else if ((f.commands || []).length) d += `<div class="small">会运行：</div><ul class="small">${f.commands.map((c) => `<li><code>${esc(c)}</code></li>`).join("")}</ul>`;
      else d += `<div class="small muted">看不出它会运行什么，先在电脑上打开这个文件看一下。</div>`;
      if ((f.refs || []).length) d += `<div class="small"><b>注意：</b>它用到了这个文件夹里的 ${f.refs.map((r) => `<code>${esc(r)}</code>`).join("、")}。AI 能改这些文件，借这个钩子在沙箱外执行命令，确认真的需要再放行。</div>`;
      d += `</div>`;
      if (f.state === "new" || f.state === "changed") d += btn("放行", { action: "workspace", args: { op: "trust_config", id: String(w.id), path: f.path, sha256: f.sha256 } }, "");
      else if (f.state === "trusted") d += btn("取消放行", { action: "workspace", args: { op: "untrust_config", id: String(w.id), path: f.path } }, "link");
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
    h += `<div class="small muted">${kiro ? "一个工作区可以有几个文件夹，和 Kiro IDE 里一个窗口打开几个文件夹一样：AI 在第一个文件夹里开工，其他文件夹也能直接改。" : "Codex 的一个工作区就是一个文件夹。"}${list.length ? "" : `还没有工作区，用 ${esc(name)} 的线路不接单。`}</div>`;
    h += list.map((w) => {
      const many = kiro && w.folders.length > 1;
      return `<div class="card"><div class="ws"><div class="grow"><b>${esc(w.name)}</b></div><input id="rn-${w.id}" value="${esc(w.name)}" maxlength="64">${btn("改名", { action: "workspace", args: { op: "rename", id: String(w.id) } }, "", "name=#rn-" + w.id)}
${btn("移除", { action: "workspace", args: { op: "remove", id: String(w.id) } }, "link")}</div>${w.folders.map((f) => folderRow(w, f, many)).join("")}${kiro ? configFiles(w) : ""}${kiro ? `<div class="row">${c.no_window ? `<input id="wsf-${w.id}" placeholder="文件夹的完整路径" size="32">${btn("添加文件夹", { action: "workspace", args: { op: "path", executor: ex, id: String(w.id) } }, "link", "path=#wsf-" + w.id)}` : btn("添加文件夹…", { action: "workspace", args: { op: "pick", executor: ex, id: String(w.id) } }, "link")}</div>` : ""}${pending(c, ex, w.id)}</div>`;
    }).join("");
    h += pending(c, ex, 0);
    return h + `<div class="small muted">移除只是不再接这个工作区的任务，文件夹里的文件不动；它的任务不能再接着做。</div></div>`;
  }
  function configured(v) {
    const c = v.configured;
    let h = `<div class="wz-h"><div class="logo"><i>AR</i>AgentRelay</div><div class="stages"><div class="stg on"><span class="n">✓</span>已配置</div></div><div class="save">✓ 设置已自动保存</div></div><div class="cfgv">`;
    if (v.error) h += `<div class="err">${esc(v.error)}</div>`;
    h += `<h4>线路</h4>` + (c.lines || []).map((l) => line(l, c)).join("");
    for (const m of c.missing || []) {
      h += `<div class="card"><div class="ct"><span>${esc(m.name)} 还没在${esc(m.label)}上试跑过</span>${btn(m.running ? "正在试跑…" : "试跑一次", { action: "line", args: { op: "verify", id: String(m.profile) } }, "pri")}</div><div class="small muted">试跑通过之前，${esc(m.label)}上的任务不会接。</div>${itemsHTML(m.result)}</div>`;
    }
    h += `<div class="card"><div class="ct"><span>接单</span><label class="switch"><input type="checkbox" data-c="req" data-req="${req({ action: "settings" })}" data-arg="intake" data-on="open" data-off="paused" ${c.intake === "open" ? "checked" : ""}> ${c.intake === "open" ? "正在接单" : "已暂停接单"}</label></div><div class="small muted">关掉后，新任务和接着做只回一句「已暂停接单，发 /resume 恢复」；停止、确认、放回照常。两个聊天工具同时生效。</div></div>`;
    h += `<h4>工作区</h4>` + workspaces(c, "kiro", "Kiro") + workspaces(c, "codex", "Codex");
    if (c.kiro) {
      const k = c.kiro;
      h += `<div class="card"><div class="ct"><span>Kiro 的模型和 effort</span>${btn("刷新模型列表", { action: "settings", args: { refresh_models: String(k.profile) } }, "link")}</div><div class="fld-row"><div class="fld"><label>模型</label><select id="k-model"><option value="">默认（推荐）</option>${(k.models || []).map((m) => `<option value="${esc(m.id)}" ${m.id === k.model ? "selected" : ""}>${esc(m.name)}</option>`).join("")}${k.model && !(k.models || []).some((m) => m.id === k.model) ? `<option value="${esc(k.model)}" selected>${esc(k.model)}</option>` : ""}</select></div><div class="fld"><label>effort</label><select id="k-effort"><option value="">默认</option>${(k.efforts || []).map((e) => `<option ${e === k.effort ? "selected" : ""}>${esc(e)}</option>`).join("")}</select></div>${btn("保存", { action: "settings", args: { profile: String(k.profile) } }, "pri", "model=#k-model,effort=#k-effort")}</div></div>`;
    }
    h += `<div class="card"><div class="ct"><span>通知发到哪个私聊</span></div><div class="fld"><select data-c="req" data-req="${req({ action: "settings" })}" data-arg="notify_chat">${(c.lines || []).map((l) => `<option value="${l.binding}" ${l.binding === c.notify_chat ? "selected" : ""}>${esc(l.channel_name)}（${esc(l.executor_name)}）</option>`).join("")}</select><small>IDE 完成推送、恢复在线、依赖缺失和每日状态都发到这里。</small></div></div>`;
    const feat = (key, label, desc) => `<label class="switch"><input type="checkbox" data-c="req" data-req="${req({ action: "settings" })}" data-arg="${key}" data-on="1" data-off="0" ${c.features[key] ? "checked" : ""}> <span><b>${esc(label)}</b><br><span class="small muted">${esc(desc)}</span></span></label>`;
    const ideDesc = "电脑上 Kiro IDE 里的会话做完一轮时，推送到手机（只支持 Kiro IDE）。";
    const hooks = c.hooks || [];
    const hookList = (fs) => `<ul class="small">${fs.map((f) => `<li>${esc(f.workspace)}：<code>${esc(f.file)}</code>${f.exclude ? `；<code>${esc(f.exclude)}</code> 里加一行，不进提交` : ""}${f.state === "conflict" ? "（已经有同名的文件，不会动它，这个文件夹收不到推送）" : f.state === "ours" ? "（已写入）" : ""}</li>`).join("")}</ul>`;
    const confirm = { action: "settings", args: { ide_push: "1", confirm_hooks: "1" } };
    let ide;
    if (c.features.ide_push || !hooks.length) {
      const pending = hooks.filter((f) => f.state === "new");
      ide = feat("ide_push", "IDE 完成推送", ideDesc) + (c.features.ide_push && pending.length ? `<div class="small">这些文件夹还没有钩子文件，确认后写入：</div>${hookList(pending)}${btn("确认写入", confirm, "")}` : "");
    } else {
      ide = `<div><b>IDE 完成推送</b><br><span class="small muted">${esc(ideDesc)}</span><div class="small">开启时会写这些文件：</div>${hookList(hooks)}${btn("确认写入并开启", confirm, "pri")}</div>`;
    }
    h += `<div class="card"><div class="ct"><span>可选功能</span>${pill("默认开的：IDE 推送、每日状态")}</div>${ide}${feat("daily_status", "每日状态", "每天 9 点后发一次：过去 24 小时的任务数、Kiro 的 credits、各线路的状态。")}${feat("lark_menu", "Lark 机器人菜单", "在 Lark 私聊里显示「列表」「状态」「新任务」菜单，需要你在开放平台配置。")}</div>`;
    h += `<div class="card"><div class="ct"><span>继续配置</span></div><div class="row">${(c.add_channels || []).map((ch) => btn("添加" + ch.name, { action: "flow", value: "add_channel", args: { channel: ch.id } })).join("")}${btn("重新检测 AI 助手", { action: "line", args: { op: "detect" } }, "link")}</div></div>`;
    return h + `</div><div class="wz-f"><span class="help">遇到问题？<a href="#" data-a="diag">复制诊断信息</a>，发给帮你安装的人。</span><span class="sp"></span></div>`;
  }

  window.ARC = { configured };
})();
