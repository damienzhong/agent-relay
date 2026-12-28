"use strict";
// 「自定义模型」 in the console (design 第 6 版): the configuration section,
// its add and edit dialogs, and each model as an AI helper of its own in
// the lines and 「其他 AI 助手」. Everywhere outside the configuration a model
// is called by the name the owner gave it. Every change goes through
// /api/action {"action":"models"}, so the button that sent it shows
// 进行中, ✓ or the error next to it as every other action does.
(function () {
  const W = window.ARW;
  const { esc, req, pill } = W;
  const S = { open: "" }; // "" | add | edit:<id> | rename:<id> | tiers; set by kcm:… clicks
  const mreq = (args) => req({ action: "models", args });
  const mbtn = (label, args, cls, inputs, off) => `<button class="b ${cls || ""}" data-a="req" data-req="${mreq(args)}"${inputs ? ` data-in="${esc(inputs)}"` : ""}${off ? " disabled" : ""}>${esc(label)}</button>`;
  const go = (what, label, cls) => `<button class="b ${cls || "link"}" data-a="kcm:${esc(what)}">${esc(label)}</button>`;
  const cv = (c) => c.custom || { models: [] };
  const nameOf = (c, id) => ((cv(c).models || []).find((m) => m.id === id) || {}).name || (id === "auto" ? "按任务自动选" : "已删除的 AI 助手");
  const capText = (k) => [k.tools && "工具调用", k.images && "图片输入", k.thinking && "思考模式", k.context && Math.round(k.context / 1000) + "k 上下文"].filter(Boolean).join(" · ");
  const passed = (r) => !!r && (r.items || []).length > 0 && r.items.every((i) => i.status === "pass");
  const longName = (s) => `<span class="cm-name" title="${esc(s)}">${esc(s)}</span>`;
  const statePill = (m) => !m.complete ? pill("没配完整", "bad") : m.warn ? pill(m.state, "bad") : pill(m.state.startsWith("余额") ? "能用" : m.state, "ok");

  // switchButtons are a line's 「换成 名字」 for the custom models: each is
  // tried first; one not configured fully opens its configuration.
  function switchButtons(l) {
    return (l.customs || []).filter((x) => x.executor !== "custom:" + l.model_ref).map((x) => {
      const id = x.executor.slice("custom:".length);
      if (x.complete) return window.ARC.btn("换成 " + x.name, { action: "line", args: { op: "switch", id: String(l.binding), executor: x.executor } });
      return go(id === "auto" ? "tiers" : "edit:" + id, x.name + "（没配完整，去配置）");
    }).join("");
  }

  // otherRows are the custom models in 「其他 AI 助手」, one row per name.
  function otherRows(c) {
    const v = cv(c);
    if (!v.models) return "";
    const rows = v.models.map((m) => {
      let act = go("edit:" + m.id, "编辑");
      let note = "";
      if (!m.complete) { act = go("edit:" + m.id, "去配置", "pri"); note = "没填接口地址或 API key，配好后才能用。"; }
      else if (m.warn) { act = mbtn(v.rechecking ? "正在查…" : "再查一次", { op: "recheck" }, "", "", v.rechecking); note = m.state + "。" + (m.state.includes("本机") ? "打开 Ollama（或你用的服务）后点「再查一次」。" : m.state.includes("key") ? "在「编辑」里换 API key。" : m.state.includes("余额") ? "充值后点「再查一次」。" : "检查网络和代理后点「再查一次」。"); }
      return `<div class="ws"><div class="grow"><div class="cm-row"><span class="cm-ic">${esc((m.name || "?").slice(0, 1).toUpperCase())}</span>${longName(m.name)} <span class="small muted">${esc(m.model)}</span> ${statePill(m)}</div>${note ? `<div class="small cm-bad">${esc(note)}</div>` : ""}</div>${act}</div>`;
    }).join("");
    return rows + `<div class="row">${go("add", "＋ 添加自定义模型")}<span class="small muted">只支持 OpenAI 兼容协议 API 的模型，加好后按你起的名字出现在这里。</span></div>`;
  }

  // card is the configuration section 「自定义模型」: the list, the tiers of
  // 按任务自动选, 经济模式 and the dialogs.
  function card(c) {
    const v = c.custom;
    if (!v) return "";
    const list = (v.models || []).map((m) => {
      const rn = S.open === "rename:" + m.id ? `<div class="row"><input id="cm-rn-${esc(m.id)}" value="${esc(m.name)}" maxlength="24" aria-label="新名字">${mbtn("保存名字", { op: "rename", id: m.id }, "pri", "name=#cm-rn-" + m.id)}${go("close", "取消")}<span class="small muted">24 个字以内，不能和别的 AI 助手重名。</span></div>` : "";
      const used = (m.used_by || []).length ? m.used_by.join("、") : "没有线路和成员在用";
      const users = m.used_by || [], hasLine = users.some((u) => u.startsWith("线路"));
      const del = !users.length
        ? `删除「${m.name}」？\n没有线路和成员在用它。${m.then ? "\n删了以后，它在默认模型和三档里的位置改用「" + m.then + "」。" : ""}\n对话记录和文件不动。`
        : m.then
          ? `删除「${m.name}」？\n在用的：${users.join("、")}。\n删了以后，${users.join("、")} 和还没做完的任务改用「${m.then}」${hasLine ? "，线路先用它试跑一次" : ""}${users.some((u) => u.startsWith("成员")) ? "；成员单独设的思考强度改回沿用「" + m.then + "」的设置" : ""}。\n对话记录和文件不动。`
          : `删除「${m.name}」？\n在用的：${users.join("、")}。\n删了以后没有别的模型可用，这些线路和成员要重新选 AI 助手。\n对话记录和文件不动。`;
      return `<div class="ws"><div class="grow"><div class="cm-row">${longName(m.name)} ${statePill(m)}</div><div class="small muted">${esc(m.provider_name)} · ${esc(m.model)}${capText(m.caps || {}) ? " · " + esc(capText(m.caps)) : ""}${m.effort ? " · 强度 " + esc(m.effort) : ""} · ${esc(used)}</div>${rn}</div>${go("rename:" + m.id, "改名字")}${go("edit:" + m.id, "编辑")}<button class="b link k-danger" data-a="kcmdel" data-id="${esc(m.id)}" data-confirm="${esc(del)}">删除</button></div>`;
    }).join("");
    let h = `<div class="card" id="cm-card"><div class="ct"><span>自定义模型</span>${go("add", "添加自定义模型", "pri")}</div>`;
    h += `<div class="small muted">只要 OpenAI 兼容协议的 API：填接口地址、API key 和模型 ID。DeepSeek、本机的 Ollama 都这样加，不用安装别的。每个模型按你起的名字成为一个 AI 助手；API key 只存在这台 Mac 的钥匙串里。</div>`;
    h += list || `<div class="small muted">还没有加模型。</div>`;
    if ((v.models || []).length) {
      const opts = (sel, none) => `${none ? `<option value="">${esc(none)}</option>` : ""}${v.models.map((m) => `<option value="${esc(m.id)}" ${m.id === sel ? "selected" : ""}>${esc(m.name)}</option>`).join("")}`;
      h += `<div class="cm-tiers" id="cm-tiers"><b>按任务自动选的三档和辅助任务模型</b><div class="fld-row">
        <div class="fld"><label>默认模型</label><select id="cm-def">${opts(v.default)}</select></div>
        <div class="fld"><label>辅助任务模型</label><select id="cm-helper">${opts(v.helper, "和默认模型一样")}</select></div>
        <div class="fld"><label>快速</label><select id="cm-fast">${opts(v.fast)}</select></div>
        <div class="fld"><label>均衡</label><select id="cm-bal">${opts(v.balanced)}</select></div>
        <div class="fld"><label>极致</label><select id="cm-max">${opts(v.max)}</select></div>
        ${mbtn("保存三档", { op: "tiers" }, "", "default=#cm-def,helper=#cm-helper,fast=#cm-fast,balanced=#cm-bal,max=#cm-max")}</div>
        <div class="small muted">每一轮开始前由辅助任务模型判断用哪一档，同一个任务只升不降，判断不出来用极致档。/haiku、/sonnet、/opus 分别指快速、均衡、极致。正在跑的任务从下一轮开始用新设置。</div></div>`;
      h += `<label class="switch"><input type="checkbox" data-c="req" data-req="${mreq({ op: "economy" })}" data-arg="economy" data-on="1" data-off="0" ${v.economy ? "checked" : ""}> <span><b>经济模式</b><br><span class="small muted">两轮以前的长工具结果只发开头一段，模型需要时再读；关掉就把完整内容都发过去。对话记录里始终存完整内容。</span></span></label>`;
      h += `<div class="row">${mbtn(v.rechecking ? "正在查…" : "再查一次", { op: "recheck" }, "", "", v.rechecking)}<span class="small muted">每分钟自动查一次各模型能不能用，DeepSeek 余额每 10 分钟读一次。${v.balance ? esc(v.balance) + "。" : ""}</span></div>`;
    }
    h += `</div>`;
    if (S.open === "add") h += addDialog(v);
    if (S.open.startsWith("edit:")) h += editDialog(v, S.open.slice(5));
    return h;
  }

  // result is the add check next to its button: what failed and what to
  // do, the raw error folded under 详细说明.
  function result(r) {
    const ic = { pass: "✓", fail: "✗", todo: "○" }, cl = { pass: "ok", fail: "bad", todo: "wait" };
    const f = (r.items || []).find((i) => i.status === "fail");
    let h = `<div class="chk">${(r.items || []).map((it) => `<div class="ci ${cl[it.status] || "wait"}"><span class="ic">${ic[it.status] || "○"}</span><div>${esc(it.label)}</div></div>`).join("")}${r.note ? `<div class="small muted">${esc(r.note)}</div>` : ""}</div>`;
    if (f) h += `<div class="fix"><b>${esc((f.fix && f.fix.title) || f.label)}</b>${esc((f.fix && f.fix.text) || "")}${f.detail ? `<details class="small"><summary>详细说明</summary>${esc(f.detail)}</details>` : ""}</div>`;
    return h;
  }

  // addDialog is 「添加自定义模型」: one form for every model, over an
  // OpenAI compatible API (DeepSeek and Ollama included), and 「检查并添加」
  // (in the background, 检查中… until it is done).
  function addDialog(v) {
    const at = (v.added && v.added.at) || 0; // a new result: a new key field, so a failed key is not kept
    let f = "";
    f += `<div class="fld"><label>API key</label><input id="cm-key-${at}" type="password" autocomplete="off" placeholder="sk-…"><small>粘贴时前后的空格和开头的 Bearer 会自动去掉；只存在这台 Mac 的钥匙串里。本机的服务（例如 Ollama）可以不填。DeepSeek 的 key 在 <a href="${esc(v.key_page)}" target="_blank" rel="noopener">DeepSeek 开放平台</a> 拿。</small></div>`;
    f += `<div class="fld"><label>接口地址</label><input id="cm-url" placeholder="https://api.example.com/v1"><small>OpenAI 兼容协议的地址。DeepSeek 填 https://api.deepseek.com，本机的 Ollama 填 http://localhost:11434/v1。没写 https:// 会自动补上；末尾的 /chat/completions 会自动补。</small></div>`;
    f += `<div class="fld"><label for="cm-model">模型 ID</label><input id="cm-model" placeholder="例如 deepseek-flash、qwen-max"><small>接口里的 model 值，不是版本号，供应商会对到它当前的版本。</small></div>`;
    f += `<label class="k-chk"><input type="checkbox" id="cm-img"><span><b>也检查图片输入</b><br><span class="small muted">多发一次带小图的请求。DeepSeek 的模型不用勾，已经知道哪个能看图片。</span></span></label>`;
    f += `<div class="fld"><label>名字</label><input id="cm-name" maxlength="24" placeholder="例如 DeepSeek 主力"><small>你自己起的，只用来显示：线路、团队和手机上都按这个名字写。留空自动起名，以后随时能改。</small></div>`;
    const ins = `key=#cm-key-${at},url=#cm-url,models=#cm-model,name=#cm-name`;
    const btn = `<button class="b pri" data-a="kcmadd" data-in="${esc(ins)}"${v.adding ? " disabled" : ""}>${v.adding ? "检查中…" : "检查并添加"}</button>`;
    const res = v.added ? result(v.added) : "";
    const left = (v.offers || []).filter((o) => !(v.models || []).some((m) => m.model === o));
    const more = v.added && passed(v.added) && left.length ? `<div class="small muted">这个接口还有这些模型，可以一起加：</div><div class="row">${left.slice(0, 8).map((o) => `<button class="b" data-a="kcmadd" data-in="url=#cm-url" data-offer="${esc(o)}">加上 ${esc(o)}</button>`).join("")}</div>` : "";
    return `<div class="k-modal-bg"><div class="k-modal k-modal-wide" role="dialog" aria-label="添加自定义模型"><h4>添加自定义模型</h4><div class="cm-form">${f}${res}${more}<div class="row st-end"><button class="b" data-a="kcm:close">${v.added && passed(v.added) ? "完成" : "取消"}</button>${btn}</div></div></div></div>`;
  }

  function editDialog(v, id) {
    const m = (v.models || []).find((x) => x.id === id);
    if (!m) return "";
    const effs = (m.caps && m.caps.efforts) || [];
    let f = "";
    f += `<div class="fld"><label>API key</label><input id="cm-ekey" type="password" autocomplete="off" placeholder="${m.complete ? "不换就留空" : "还没填"}"></div>`;
    f += `<div class="fld"><label>接口地址</label><input id="cm-eurl" value="${esc(m.base_url)}"></div>`;
    if (effs.length) f += `<div class="fld"><label>思考强度</label><select id="cm-eeff"><option value="default">模型默认</option>${effs.map((e) => `<option ${e === m.effort ? "selected" : ""}>${esc(e)}</option>`).join("")}</select></div>`;
    f += `<div class="fld-row"><div class="fld"><label>上下文长度（tokens）</label><input id="cm-ectx" inputmode="numeric" value="${esc(String((m.caps && m.caps.context) || ""))}" placeholder="例如 128000"><small>填了才显示上下文占比、到 60% 换新会话。</small></div><div class="fld"><label>最大输出长度</label><input id="cm-eout" inputmode="numeric" value="${esc(String(m.max_output || ""))}" placeholder="模型默认"></div></div>`;
    const ins = ["key=#cm-ekey", "url=#cm-eurl", effs.length && "effort=#cm-eeff", "context=#cm-ectx", "max_output=#cm-eout"].filter(Boolean).join(",");
    return `<div class="k-modal-bg"><div class="k-modal k-modal-wide" role="dialog" aria-label="编辑「${esc(m.name)}」"><h4>编辑「${esc(m.name)}」</h4><p>${esc(m.provider_name)} · ${esc(m.model)} · ${statePill(m)}</p><div class="cm-form">${f}<div class="row st-end"><button class="b" data-a="kcm:close">取消</button><button class="b pri" data-a="kcmedit" data-id="${esc(m.id)}" data-in="${esc(ins)}">保存</button></div></div></div></div>`;
  }

  // click handles kcm:… (open and close the dialogs) and the
  // two buttons that read their fields (kcmadd, kcmedit).
  function click(k, val, el, act, render) {
    if (k === "kcm") {
      if (val === "close") S.open = "";
      else S.open = val;
      window.ARK.K.tab = "conn";
      render();
      if (val === "tiers") setTimeout(() => { const t = document.getElementById("cm-tiers"); if (t) t.scrollIntoView({ block: "center" }); }, 0);
      return true;
    }
    if (k === "kcmdel") {
      if (confirm(el.dataset.confirm)) act({ action: "models", args: { op: "delete", id: el.dataset.id } });
      return true;
    }
    if (k === "kcmadd" || k === "kcmedit") {
      const args = { op: k === "kcmadd" ? "add" : "edit" };
      for (const pair of (el.dataset.in || "").split(",").filter(Boolean)) {
        const [name, sel] = pair.split("=");
        const input = document.querySelector(sel);
        if (input) args[name] = input.value;
      }
      if (k === "kcmadd") {
        if (el.dataset.offer) { args.models = el.dataset.offer; args.name = ""; }
        const img = document.getElementById("cm-img");
        if (img && img.checked) args.images = "1";
      } else {
        args.id = el.dataset.id;
        if (!args.key) delete args.key;
      }
      act({ action: "models", args }).then((ok) => { if (ok && k === "kcmedit") { S.open = ""; render(); } });
      return true;
    }
    return false;
  }

  window.ARCM = { S, card, otherRows, switchButtons, nameOf, longName, click, passed };
})();
