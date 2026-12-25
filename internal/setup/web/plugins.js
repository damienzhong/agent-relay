"use strict";
// 插件 on 技能: the plugins there are, with a switch per AI helper, and
// 添加, which looks at a GitHub address or a marketplace the owner has and
// takes a plugin from it. skills.js draws the page and hands over the
// clicks, data-a="kq…".
(function () {
  const { esc } = window.ARW;
  const api = "/api/console/plugins";
  const FOLD = 4; // this many plugins of Codex's own are folded into a row
  const TOOLS = { claude: "Claude Code", codex: "Codex" };
  let io, D = null, error = "", note = "", busy = "", timer = 0;
  let adding = false, source = "", need = "", open = "", fold = false;
  let acts = [];
  const job = () => (D && D.job) || {};
  const waiting = () => !!busy || !!job().busy;
  const dis = () => waiting() ? "disabled" : "";

  // take keeps an answer and asks again while work goes on in the
  // background.
  function take(d) {
    const was = job();
    D = d;
    clearTimeout(timer);
    if (job().busy) timer = setTimeout(load, 1000);
    else if (was.busy && !job().error && job().action === "add") need = "";
  }
  async function load() {
    try { take(await io.request(null, api)); error = ""; } catch (e) { error = e.message; if (job().busy) timer = setTimeout(load, 3000); }
    io.render();
  }
  async function post(key, payload, done) {
    if (waiting()) return;
    busy = key; error = note = ""; io.render();
    try { take(await io.request(payload, api)); note = done || ""; } catch (e) { error = e.message; }
    finally { busy = ""; io.render(); }
  }
  const look = (s) => { source = s.trim(); need = ""; post("look", { action: "look", source }); };

  const count = (p) => [[p.skills, "个 skill"], [p.agents, "个子助手"], [p.commands, "个命令"]].map(([n, t]) => [Array.isArray(n) ? n.length : n, t]).filter(([n]) => n).map(([n, t]) => n + " " + t).join("、");
  const from = (p) => p.from ? "在 " + TOOLS[p.from] + " 里装的" : p.source;

  function sw(list, t, label, key) {
    const n = list.filter((p) => p.on[t.id]).length, part = n > 0 && n < list.length, on = n < list.length;
    acts.push({ key: key + t.id, tool: t, names: list.map((p) => p.name), on, label });
    return `<div class="sk-c">${busy === key + t.id ? `<span class="spin sk-n"></span>` : part ? `<span class="ar-note sk-n">${n}/${list.length}</span>` : ""}<button type="button" class="tm-sw ${n ? "on" : ""} ${part ? "part" : ""}" role="switch" aria-checked="${part ? "mixed" : n > 0}" aria-label="${esc(`${label} 给 ${t.name} 用`)}" data-a="kqsw:${acts.length - 1}" ${dis()}><i></i></button></div>`;
  }
  const items = (title, list) => list.length ? `<div class="pl-items"><b>${title}</b>${list.map((k) => `<span class="pl-item" title="${esc(k.note)}">${esc(k.name)}</span>`).join("")}</div>` : "";
  function detail(p) {
    const named = p.skills.filter((k) => k.manual), free = p.skills.filter((k) => !k.manual), j = job();
    const mine = !p.from, going = (a) => j.busy && j.action === a && j.of === p.name;
    return `<div class="sk-d"><p>${esc(p.note || "这个插件没有写说明。")}</p>
      ${items("AI 自己会用的 skill", free)}${items("点名才用的 skill", named)}${items("子助手", p.agents)}${items("命令", p.commands)}
      ${named.length ? `<div class="ar-note">点名：在消息里写 <code>/${esc(named[0].name)}</code>，或者直接说用哪个。</div>` : ""}
      ${p.left.length ? `<div class="ar-note">它还带了 ${esc(p.left.join("、"))}，AgentRelay 不加载，靠它们的功能用不了。</div>` : ""}
      <div class="sk-pick"><span class="ar-note">${esc(p.path)}</span>${mine ? `<button type="button" class="b sm" data-a="kqupdate:${esc(p.name)}" ${dis()}>${going("update") ? "更新中…" : "更新"}</button><button type="button" class="b link" data-a="kqremove:${esc(p.name)}" ${dis()}>${going("remove") ? "移除中…" : "移除"}</button>` : `<span class="ar-note">更新和卸载在 ${esc(TOOLS[p.from])} 里做。</span>`}</div></div>`;
  }
  function row(p, tools, sub) {
    const on = open === p.name;
    return `<div class="sk-r ${sub ? "sub" : ""}"><button type="button" class="sk-t" data-a="kqopen:${esc(p.name)}" aria-expanded="${on}"><b>${esc(p.name)}</b><span class="ar-cftag g">${esc(count(p))}</span><span class="ar-note">${esc(sub ? p.note : from(p) + (p.note ? " · " + p.note : ""))}</span></button>${tools.map((t) => sw([p], t, p.name, p.name + "|")).join("")}</div>${on ? detail(p) : ""}`;
  }
  // card is the plugins that match the page's search and filters.
  function card(tools, words, only) {
    acts = [];
    if (!D) return "";
    const list = D.plugins.filter((p) => (!only || tools.some((t) => p.on[t.id])) && (!words || [p.name, p.note, ...[...p.skills, ...p.agents, ...p.commands].map((k) => k.name)].join(" ").toLowerCase().includes(words)));
    if (!list.length) return "";
    const codex = list.filter((p) => p.from === "codex"), folded = codex.length >= FOLD && !words;
    let h = list.filter((p) => !folded || p.from !== "codex").map((p) => row(p, tools)).join("");
    if (folded) {
      h += `<div class="sk-r"><button type="button" class="sk-t" data-a="kqfold" aria-expanded="${fold}"><b>在 Codex 里装的</b><span class="ar-cftag g">${codex.length} 个</span><span class="ar-note">${esc(codex.slice(0, 5).map((p) => p.name).join("、"))} 等，点开${fold ? "收起" : "逐个选"}</span></button>${tools.map((t) => sw(codex, t, "在 Codex 里装的 " + codex.length + " 个插件", "codex|*")).join("")}</div>${fold ? codex.map((p) => row(p, tools, true)).join("") : ""}`;
    }
    return `<div class="card ar-box"><div class="sk-r sk-h"><div class="sk-t"><h2>插件</h2><span class="ar-note">${list.length} 个 · 整包开关，里面的 skill 和子助手一起用</span></div>${tools.map((t) => `<div class="sk-c sk-hc">${esc(t.name)}</div>`).join("")}</div>${h}</div>`;
  }

  function offers() {
    const f = D.found, w = need.trim().toLowerCase();
    const list = f.items.filter((x) => !w || (x.name + " " + x.note).toLowerCase().includes(w));
    const shown = list.slice(0, 60), j = job();
    return `${shown.map((x) => {
      const have = D.plugins.find((p) => p.name === x.name), going = j.busy && j.action === "add" && j.of === x.name;
      const failed = !j.busy && j.error && j.action === "add" && j.of === x.name;
      const act = x.bad ? "" : have && !have.from ? `<span class="ar-note">已添加</span>` : `<button type="button" class="b sm" data-a="kqadd:${esc(x.name)}" ${dis()}>${going ? "添加中…" : "添加"}</button>`;
      const what = x.bad || (x.elsewhere ? "在它自己的仓库里，添加时下载" : count(x)) + (x.left && x.left.length ? "；" + x.left.join("、") + " 不加载" : "") + (have && have.from ? "；" + TOOLS[have.from] + " 里已经装了，下面可以直接打开" : "");
      return `<div class="pl-o"><div><b>${esc(x.name)}</b> <span class="ar-note">${esc(what)}</span>${x.note ? `<div class="pl-n">${esc(x.note)}</div>` : ""}${failed ? `<div class="sk-err" role="alert">${esc(j.error)}</div>` : ""}</div>${act}</div>`;
    }).join("") || `<div class="ar-note">没有叫这个的。</div>`}${list.length > shown.length ? `<div class="ar-note">还有 ${list.length - shown.length} 个，搜名字找。</div>` : ""}`;
  }
  // panel is 添加, open below the bar.
  function panel() {
    const j = job();
    let tip = "";
    if (note) tip = `<span class="sk-ok" role="status">${esc(note)}</span>`;
    else if (error) tip = `<span class="sk-err" role="alert">${esc(error)}</span>`;
    else if (!j.busy && j.error && (j.action !== "add" || !D.found)) tip = `<span class="sk-err" role="alert">${esc(j.error)}</span>`;
    else if (!j.busy && j.note) tip = `<span class="sk-ok" role="status">${esc(j.note)}</span>`;
    if (!adding || !D) return tip ? `<div class="pl-tip">${tip}</div>` : "";
    const looking = j.busy && j.action === "look";
    return `<div class="card ar-box pl-add"><div class="tm-row"><h2>添加 skill 或插件</h2><button type="button" class="b link" data-a="kqclose">收起</button></div>
      <form class="sk-bar" data-kp="look"><input id="kp-src" type="text" placeholder="GitHub 上的 作者/仓库，或者完整地址" value="${esc(source)}" aria-label="GitHub 地址" autocomplete="off" spellcheck="false"><button type="submit" class="b sm pri" ${dis()}>${looking ? "读取中…" : "查看"}</button></form>
      ${D.markets.length ? `<div class="sk-pick"><span class="ar-note">你在 Claude Code 里加过的市场：</span>${D.markets.map((m) => `<button type="button" class="b sm" data-a="kqmarket:${esc(m.source)}" title="${esc(m.source)}" ${dis()}>${esc(m.name)}</button>`).join("")}</div>` : ""}
      ${looking ? `<div class="ar-note" role="status"><span class="spin"></span> 正在读取 ${esc(j.of)}，第一次要下载，可能要几十秒…</div>` : tip ? `<div class="pl-tip">${tip}</div>` : ""}
      ${D.found ? `<div class="pl-found"><div class="sk-bar"><b>${esc(D.found.source)}</b><span class="ar-note">${D.found.items.length} 个</span>${D.found.items.length > 8 ? `<input id="kp-q" type="search" placeholder="搜名字或说明" value="${esc(need)}" aria-label="搜这个市场">` : ""}</div><div id="kp-list">${offers()}</div></div>` : `<div class="ar-note">放在 ~/AgentRelay/plugins，只给 AgentRelay 用，不动你终端里的配置。添加后就开给已连接的 AI 助手，等于允许它们用里面的 skill、派子任务；要做的动作照样按「权限」判断。</div>`}</div>`;
  }
  const button = () => `<button type="button" class="b sm pri" data-a="kqopenadd" aria-expanded="${adding}">＋ 添加</button>`;

  function click(k, val) {
    if (!k.startsWith("kq")) return false;
    note = error = "";
    switch (k) {
      case "kqopenadd": adding = !adding; io.render(); if (adding) setTimeout(() => document.getElementById("kp-src")?.focus(), 0); break;
      case "kqclose": adding = false; source = need = ""; if (!waiting()) post("close", { action: "close" }); else io.render(); break;
      case "kqmarket": look(val); break;
      case "kqadd": post("add", { action: "add", source: D.found.source, names: [val] }); break;
      case "kqupdate": post("update", { action: "update", names: [val] }); break;
      case "kqremove": if (confirm(`移除 ${val}？会删掉 ~/AgentRelay/plugins/${val} 这个文件夹，团队和对话从下一次任务起用不了它。以后可以再添加。`)) post("remove", { action: "remove", names: [val] }); break;
      case "kqopen": open = open === val ? "" : val; io.render(); break;
      case "kqfold": fold = !fold; io.render(); break;
      case "kqsw": {
        const a = acts[Number(val)];
        if (a) post(a.key, { action: "set", names: a.names, tool: a.tool.id, on: a.on }, `${a.on ? "已开给" : "已关掉"} ${a.tool.name}：${a.names.length > 1 ? a.names.length + " 个插件" : a.names[0]}`);
        break;
      }
    }
    return true;
  }
  document.addEventListener("submit", (e) => {
    if (e.target.dataset.kp !== "look") return;
    e.preventDefault();
    note = error = "";
    look(document.getElementById("kp-src").value);
  });
  const typed = (e) => {
    if (e.target.id === "kp-src") source = e.target.value;
    if (e.target.id !== "kp-q" || e.isComposing) return;
    need = e.target.value;
    document.getElementById("kp-list").innerHTML = offers();
  };
  document.addEventListener("input", typed);
  document.addEventListener("compositionend", (e) => { if (e.target.id === "kp-q") typed({ target: e.target }); });
  window.ARPlugins = { init: (x) => { io = x; }, click, card, panel, button, on: (t) => D ? D.plugins.filter((p) => p.on[t]).length : 0, load: () => { error = note = ""; load(); } };
})();
