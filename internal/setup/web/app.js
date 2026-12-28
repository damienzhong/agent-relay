"use strict";
// The setup page: trades the one-time ticket in the URL fragment for a
// session, clears the fragment, and renders whatever /api/state returns.
(function () {
  const W = window.ARW, K = window.ARK, Z = window.ARZ;
  const { esc, rich } = W;
  const $ = (s) => document.querySelector(s);
  const st = { csrf: "", view: null, cur: "", error: "", timer: 0, demo: 0, hl: 0, local: {}, busy: null, flash: null, inflight: 0, ok: true };

  async function start() {
    const ticket = location.hash.slice(1);
    if (ticket) {
      history.replaceState(null, "", "/setup"); // the ticket leaves the address bar and history at once
      try {
        const r = await fetch("/api/session", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ticket }) });
        if (r.ok) st.csrf = (await r.json()).csrf;
      } catch (e) { /* the state request below reports it */ }
    }
    refresh(true);
  }

  async function refresh(jump) {
    let r;
    try { r = await fetch("/api/state", { credentials: "same-origin" }); } catch (e) { return offline(); }
    if (r.status === 401) return expired();
    if (!r.ok) return offline();
    apply(await r.json(), jump, false);
  }

  // send posts an action and says whether it went through. While it runs
  // the control that started it shows it is working (st.busy); when the
  // last request of a click is back it shows how it went (settle).
  async function send(url, body) {
    st.inflight++;
    let ok = false;
    try {
      let r;
      try {
        r = await fetch(url, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": st.csrf }, body: JSON.stringify(body) });
      } catch (e) { offline(); return false; }
      if (r.status === 401) { expired(); return false; }
      if (!r.ok) { st.error = "没有成功，刷新页面再试一次。"; render(); return false; }
      apply(await r.json(), false, true);
      ok = !st.error;
      return ok;
    } finally {
      st.inflight--;
      st.ok = ok;
      // A click may send several requests one after another (「都允许」):
      // settle only when none follows.
      if (!st.inflight) setTimeout(() => { if (!st.inflight) settle(st.ok); }, 0);
    }
  }

  // ctl names the control a click or change came from, so it is found
  // again after the page is drawn anew.
  const ctlKey = (el) => el.dataset.a ? `a|${el.dataset.a}|${el.dataset.req || ""}` : el.dataset.c ? `c|${el.dataset.c}|${el.dataset.key || el.id || ""}` : el.id ? `i|${el.id}` : "";
  const ctls = () => document.querySelectorAll("[data-a],[data-c],input[id],select[id]");
  // ctl is the key plus which of the controls with that key it is (two
  // 「更换」 buttons share one).
  function ctl(el) {
    const k = ctlKey(el);
    if (!k) return "";
    let n = 0;
    for (const x of ctls()) { if (x === el) break; if (ctlKey(x) === k) n++; }
    return `${k}#${n}`;
  }
  function busyOn(el) {
    el.dataset.wasDisabled = el.disabled ? "1" : "";
    el.classList.add("is-busy");
    el.setAttribute("aria-busy", "true");
    if ("disabled" in el) el.disabled = true;
  }
  function busyOff() {
    for (const el of document.querySelectorAll("[aria-busy]")) {
      el.classList.remove("is-busy");
      el.removeAttribute("aria-busy");
      if ("disabled" in el) el.disabled = el.dataset.wasDisabled === "1";
    }
  }
  function settle(ok) {
    if (!st.busy) return;
    const key = st.busy;
    st.busy = null;
    st.flash = { key, ok, text: ok ? "" : st.error };
    clearTimeout(st.flashTimer);
    // ✓ for a moment; an error stays beside the control until the next action.
    if (ok) st.flashTimer = setTimeout(() => { if (st.flash && st.flash.key === key) { st.flash = null; render(); } }, 1500);
    render();
  }
  // nearby: the page already shows this error close to the control.
  function nearby(el, text) {
    const y = el.getBoundingClientRect().top;
    return [...document.querySelectorAll(".err")].some((e) => e.textContent.trim() === text.trim() && Math.abs(e.getBoundingClientRect().top - y) < 240);
  }
  // marks puts st.busy and st.flash on the page just drawn.
  function marks() {
    if (!st.busy && !st.flash) return;
    const seen = {};
    for (const el of ctls()) {
      const b = ctlKey(el);
      if (!b) continue;
      const k = `${b}#${seen[b] = (seen[b] ?? -1) + 1}`;
      if (k === st.busy) busyOn(el);
      else if (st.flash && k === st.flash.key) {
        if (st.flash.ok) { if (el.tagName === "BUTTON" || el.classList.contains("b")) el.classList.add("is-done"); }
        else if (st.flash.text && !el.nextElementSibling?.classList.contains("near-err") && !nearby(el, st.flash.text)) el.insertAdjacentHTML("afterend", `<span class="near-err" role="alert">${esc(st.flash.text)}</span>`);
      }
    }
  }
  const act = (body) => send("/api/action", body);
  window.ARTeams.init({ render, expired, refresh: () => refresh(false) });
  window.ARChat.init({ render, expired, csrf: () => st.csrf });
  window.ARMem.init({ render, expired, csrf: () => st.csrf });
  window.AREvo.init({ render, expired, csrf: () => st.csrf });
  window.ARPal.init({ act, render, ready: () => !!(st.view && st.view.mode === "configured") });
  Z.init({ st, act, send, render: () => render(), reload: () => refresh(false) });

  // apply shows a state. An action's answer sets the error; a poll keeps
  // the error on screen until the owner does something else.
  function apply(v, jump, fromAction) {
    const entering = v.mode === "configured" && (!st.view || st.view.mode !== "configured");
    st.view = v;
    window.ARTheme.apply(v.appearance);
    if (v.csrf) st.csrf = v.csrf;
    if (fromAction || v.error) st.error = v.error || "";
    if (v.mode === "wizard" && (jump || !find(st.cur))) st.cur = v.resume;
    render();
    clearTimeout(st.timer);
    if (v.busy) st.timer = setTimeout(() => refresh(false), 1000);
    else if (v.waiting) st.timer = setTimeout(() => refresh(false), Z.fast(v) ? 2000 : 5000);
    else if (v.mode === "configured" && K.live()) st.timer = setTimeout(() => refresh(false), 5000);
    if (v.mode === "configured" && (entering || K.live())) K.load(render);
  }

  const all = () => (st.view.stages || []).flatMap((g) => g.steps);
  const find = (key) => st.view && all().find((s) => s.key === key);
  const titleOf = (key) => { const s = find(key); return s ? s.t : key; };

  // In AgentRelay's own window the app gets a new ticket itself (reopen).
  const inApp = () => document.documentElement.classList.contains("ar-app");
  const reopenBtn = () => inApp() ? `<button class="b pri" data-a="reopen">重新打开</button>` : "";
  function offline() { document.body.classList.remove("ar-on"); $("#app").innerHTML = `<div class="expired"><h4>连不上 AgentRelay</h4><p>AgentRelay 的后台好像没在运行。${inApp() ? "等后台起来后点「重新打开」。" : "重新打开引导页，会打开新的页面。"}进度都保存着。</p>${reopenBtn()}</div>`; }
  function expired() { clearTimeout(st.timer); document.body.classList.remove("ar-on"); $("#app").innerHTML = inApp() ? `<div class="expired"><h4>这个页面已经过期</h4><p>为了安全，页面的登录只在这一个窗口里有效，后台重启后要重新打开。进度都保存着。</p>${reopenBtn()}</div>` : `<div class="expired"><h4>这个页面已经过期</h4><p>为了安全，引导页的地址只能打开一次。请重新打开引导页：在 AgentRelay 里双击打开，或者在终端运行 <code>setup</code> 命令（脚本安装的，见「先看我」），会打开新的页面。进度都保存着。</p></div>`; }

  // fill replaces the page and keeps what the owner was typing: the page
  // renders again on every poll (the AI helper's safety check, the scan),
  // and an App ID pasted before switching tabs to copy the secret was gone
  // when they came back. Fields are matched by id or by step and field name.
  function fill(app, html) {
    const keyOf = (el) => el.id ? "#" + el.id : el.dataset.zf || el.dataset.field ? `${(el.closest("[data-zscope]") || { dataset: {} }).dataset.zscope || ""}|${el.dataset.zf || el.dataset.field}` : "";
    const typed = {};
    let focus = "", sel = null;
    app.querySelectorAll("input,textarea").forEach((el) => {
      const k = keyOf(el);
      if (!k || el.type === "checkbox" || el.type === "radio") return;
      if (el.value !== "") typed[k] = el.value;
      if (el === document.activeElement) { focus = k; sel = [el.selectionStart, el.selectionEnd]; }
    });
    app.innerHTML = html;
    app.querySelectorAll("input,textarea").forEach((el) => {
      const k = keyOf(el);
      if (!k) return;
      if (k in typed) el.value = typed[k];
      if (k === focus) { el.focus(); try { el.setSelectionRange(sel[0], sel[1]); } catch (e) { /* not a text field */ } }
    });
  }

  function render() {
    const v = st.view;
    if (!v) return;
    clearInterval(st.demo);
    const app = $("#app");
    app.className = Z.isNew(v) ? "" : "page";
    document.body.classList.toggle("ar-on", v.mode === "configured");
    if (v.mode === "configured") {
      // Drawn again on every poll: keep what is typed (fill) and where each
      // list was scrolled to.
      const same = st.drawnTab === K.K.tab;
      const html = K.page(v, st.error);
      if (same && K.K.tab === "chat" && app.querySelector(".ar-chat") && window.ARChat.patch(app, html)) {
        // patched around the message box, which stays as it is
      } else {
        const scrolls = same ? [...document.querySelectorAll("[id].ar-keep,#ar-main")].map((el) => [el.id, el.scrollTop]) : [];
        fill(app, html);
        for (const [id, top] of scrolls) { const el = document.getElementById(id); if (el) el.scrollTop = top; }
      }
      st.drawnTab = K.K.tab;
      if (K.K.tab === "chat") window.ARChat.after();
      return marks();
    }
    if (Z.isNew(v)) { fill(app, Z.page(v)); return marks(); }
    const s = find(st.cur) || all()[0];
    st.cur = s.key;
    const stage = v.stages.find((g) => g.id === s.stage);
    const steps = stage.steps, i = steps.indexOf(s), resumeAt = all().findIndex((x) => x.key === v.resume);
    const numbered = v.stages.filter((g) => g.id !== "welcome");
    const head = numbered.map((g, j) => { const on = g.id === s.stage, dn = g.done && !on; return `<div class="stg ${on ? "on" : dn ? "done" : ""}"><span class="n">${dn ? "✓" : j + 1}</span>${esc(g.name)}</div>`; }).join("");
    const rail = `<div class="rt">${esc(stage.name)}</div>` + steps.map((x) => {
      const k = x.key === s.key ? "on" : x.skipped ? "skip" : x.done ? "done" : "";
      const go = all().findIndex((y) => y.key === x.key) <= resumeAt;
      return `<div class="ri ${k}" ${go ? `data-a="go:${esc(x.key)}"` : ""}><span class="s">${k === "done" ? "✓" : ""}</span><div>${esc(x.t)}${x.rs ? `<small>${esc(x.rs)}</small>` : ""}${x.skipped ? "<small>已自动跳过</small>" : ""}</div></div>`;
    }).join("") + (stage.more ? `<div class="ri more"><span class="s"></span><div>选好后显示后面的步骤</div></div>` : "");
    const how = s.how && s.how.length ? `<div class="how"><div class="ht"><span>怎么做</span><span class="small muted">跟着右边的演示做</span></div><ol>${s.how.map((h, j) => `<li class="${j === st.hl ? "cur" : ""}"><div>${rich(h)}</div></li>`).join("")}</ol></div>` : "";
    const crumb = `${s.stage !== "welcome" ? `第 ${numbered.findIndex((g) => g.id === s.stage) + 1} 阶段 · ` : ""}${esc(stage.name)} · 第 ${i + 1} 步，共 ${steps.length}${stage.more ? "+" : ""} 步`;
    const left = `<div class="crumb">${crumb}</div><h4>${esc(s.h)}</h4>${s.why ? `<p class="why">${rich(s.why)}</p>` : ""}${st.error ? `<div class="err">${esc(st.error)}</div>` : ""}${how}${W.widget(s, v, st)}<div class="act">${actHTML(s, v)}</div>${s.adv ? `<details class="adv"><summary>详细信息（给技术人员看）</summary><div>${rich(s.adv)}</div></details>` : ""}`;
    const demo = `<div class="demo"><div class="demo-h"><span class="gif">演示</span><span>操作演示</span><span class="sp"></span></div><div class="cap"><span class="k" id="dk">1</span><span id="dcap">${s.how && s.how.length ? rich(s.how[0]) : esc(s.why)}</span></div><div class="note">正式版在这里放真实页面录制的动图。</div></div>`;
    const isFirst = all()[0].key === s.key, last = s.key === "t-done";
    const canNext = s.can_next && !(s.key === "ws-rule" && !s.done && !st.local.ack);
    const back = v.flow && (v.flow.executor_only || v.flow.reconfigure) ? `<button class="b" data-a="req" data-req="${W.req({ action: "flow", value: "back" })}">${v.flow.reconfigure ? "不改了，" : ""}回到「已配置」</button>` : "";
    const foot = `${isFirst ? "" : `<button class="b" data-a="prev">← 上一步</button>`}${back}<span class="help">遇到问题？<a href="#" data-a="diag">复制诊断信息</a>，发给帮你安装的人。</span><span class="sp"></span>${last ? "" : `<button class="b ${canNext ? "pri" : ""}" data-a="next" ${canNext ? "" : "disabled"}>${esc(s.next || (s.stage === "welcome" && i === 0 ? "开始" : "继续"))} →</button>`}`;
    fill(app, `<div class="wz"><div class="wz-h"><div class="logo"><i>AR</i>AgentRelay</div><div class="stages">${head}</div><div class="save">✓ 进度已自动保存</div></div><div class="wz-b"><div class="rail">${rail}</div><div class="stepv"><div class="split"><div class="col">${left}</div>${demo}</div></div></div><div class="wz-f">${foot}</div></div>`);
    marks();
    if (s.how && s.how.length > 1) {
      st.hl = 0;
      st.demo = setInterval(() => {
        st.hl = (st.hl + 1) % s.how.length;
        document.querySelectorAll(".how li").forEach((li, j) => li.classList.toggle("cur", j === st.hl));
        const k = $("#dk"), c = $("#dcap");
        if (k && c) { k.textContent = String(st.hl + 1); c.innerHTML = rich(s.how[st.hl]); }
      }, 2300);
    }
  }

  const icons = { pass: ["ok", "✓"], fail: ["bad", "✗"], waiting: ["wa", "…"], recorded: ["ok", "✓"], todo: ["wait", "○"] };
  function itemHTML(it) {
    const [k, ic] = icons[it.status] || icons.todo;
    const sub = it.status === "recorded" ? "已记录你的确认，验通时再查" : it.detail;
    return `<div class="ci ${k}"><span class="ic">${ic}</span><div>${esc(it.label)}${sub ? `<small>${esc(sub)}</small>` : ""}</div></div>`;
  }

  function altHTML(s) {
    return (s.alt || []).map((a) => a.kind === "ext"
      ? `<a class="b ext" href="${esc(a.url)}" target="_blank" rel="noopener noreferrer" data-a="opened">${esc(a.label)}</a>`
      : `<button class="b ${a.kind === "pri" ? "pri lg" : a.kind === "link" ? "link" : ""}" data-a="act:${esc(a.id)}" ${s.running ? "disabled" : ""}>${esc(a.label)}</button>`).join("");
  }

  function pendingHTML(s, v) {
    let h = `<div class="pend"><b>${esc(s.pend || "正在等待")}</b><div class="small">可以先关掉这个页面，后台每 30 秒查一次。</div></div>`;
    const n = v.notify || {};
    if (n.granted) h += `<div class="good">✓ 已允许通知。有结果时会提醒你，点通知回到这一步。</div>`;
    else if (n.asked) h += `<div class="fix"><b>你没有允许通知</b>状态变了不会提醒你。有结果后，请自己再打开 AgentRelay；或者在「系统设置 → 通知 → AgentRelay」里打开「允许通知」。</div>`;
    else h += W.SYS("想在有结果时收到提醒，点下面的「提醒我」，再在弹出的窗口里点<b>「允许」</b>。", W.MAC("🔔", "“AgentRelay”想给你发送通知", "通知可能包括提醒、声音和图标标记。", ["不允许", "允许"], "允许")) + `<div class="btnrow"><button class="b pri" data-a="notify">提醒我</button></div>`;
    return h + `<div class="btnrow"><button class="b" data-a="check">现在再查一次</button></div>`;
  }

  // Steps that wait for the owner's own phone: the page finds the message
  // by itself, so no 「提醒我」 and no 「可以先关掉这个页面」.
  const phone = (s) => s.widget === "bind" || s.key === "t-first";
  const waitHTML = (s) => `<div class="pend"><span class="spin"></span>&nbsp; ${esc(s.wait || "正在等待")}<div class="small">页面会自动发现，不用点任何按钮。</div></div>`;
  function actHTML(s, v) {
    if (s.skipped) return `<div class="good">✓ ${esc(s.skipped)}</div>`;
    if (s.done && !s.result && s.ok && !s.ext) return `<div class="good">✓ ${esc(s.ok)}</div>`;
    let h = s.block ? `<div class="pend">${esc(s.block)}</div>` : "";
    const r = s.result;
    if (s.ext) {
      h += `<div class="btnrow"><a class="b ext ${s.opened || r ? "" : "pri lg pulse"}" href="${esc(s.ext.url)}" target="_blank" rel="noopener noreferrer" data-a="opened">${esc(s.ext.label)}</a><span class="small muted">在新标签页打开 <code>${esc(W.host(s.ext.url))}</code></span></div>`;
      if (s.opened && !r) h += `<div class="opened">已在新标签页打开。按左边的说明做完后，回到这个页面，点下面的按钮。</div>`;
    }
    if (s.form && s.form.length) h += W.form(s);
    if (s.wait && !r && !s.running) h += waitHTML(s);
    const fail = r && (r.items || []).find((it) => it.status === "fail");
    const fixBtn = fail && fail.fix && (fail.fix.action || fail.fix.jump);
    if ((s.check || (s.alt || []).length) && !s.block && (!r || (fail && !fixBtn))) {
      const pri = !(s.alt || []).some((a) => a.kind === "pri") && (!s.ext || s.opened) && !s.wait;
      h += `<div class="btnrow">${altHTML(s)}${s.check ? `<button class="b ${pri ? "pri lg" : ""}" data-a="check" ${s.running ? "disabled" : ""}>${r ? "重新检查" : esc(s.check)}</button>` : ""}</div>`;
    }
    if (s.running && !r) h += `<div class="chk"><div class="ct"><span>正在检查</span><span class="spin"></span></div></div>`;
    if (!r) return h;
    h += `<div class="chk"><div class="ct"><span>检查结果</span>${s.running ? '<span class="spin"></span>' : ""}</div>${(r.items || []).map(itemHTML).join("")}${r.note ? `<div class="small muted">${esc(r.note)}</div>` : ""}</div>`;
    const passed = (r.items || []).length && r.items.every((it) => it.status === "pass" || it.status === "recorded");
    if (fail && fail.fix) {
      const f = fail.fix;
      h += `<div class="fix"><b>${esc(f.title)}</b>${esc(f.text)}</div>`;
      if (fixBtn) h += `<div class="btnrow">${f.action ? `<button class="b pri" data-a="act:${esc(f.action)}">${esc(f.button || "处理")}</button>` : ""}${f.jump ? `<button class="b pri" data-a="go:${esc(f.jump)}">回到「${esc(titleOf(f.jump))}」</button>` : ""}<button class="b" data-a="check">重新检查</button></div>`;
    } else if ((r.items || []).some((it) => it.status === "waiting")) h += phone(s) ? waitHTML(s) : pendingHTML(s, v);
    else if (passed && s.ok) h += `<div class="good">✓ ${esc(s.ok)}</div>`;
    return h;
  }

  function argsFor(s, value) {
    const val = (sel) => { const el = $(sel); return el ? el.value : ""; };
    if (s && s.key === "ws-pick" && value === "add") return { name: val("#f-name"), branch: val("#f-branch") };
    if (s && s.key === "ws-pick" && value === "pickpath") return { path: val("#f-path") };
    return undefined;
  }

  async function next() {
    const s = find(st.cur);
    if (s.key === "welcome") await act({ action: "ack", step: "welcome" });
    if (s.key === "ws-rule" && !s.done) await act({ action: "ack", step: "ws-rule" });
    if (s.key === "ai-model") { const m = $("#m-model"), e = $("#m-effort"); await act({ action: "ack", step: "ai-model", args: { model: m ? m.value : "", effort: e ? e.value : "" } }); }
    if (st.error) return;
    const list = all(), i = list.findIndex((x) => x.key === s.key);
    if (i >= 0 && i + 1 < list.length) st.cur = list[i + 1].key;
    render();
  }

  function prev() {
    const list = all(), i = list.findIndex((x) => x.key === st.cur);
    if (i > 0) { st.cur = list[i - 1].key; render(); }
  }

  function diag() {
    const v = st.view || {};
    const lines = [`AgentRelay 诊断 · ${new Date().toISOString()}`, `mode=${v.mode} flow=${JSON.stringify(v.flow || {})}`];
    for (const s of v.stages ? all() : []) {
      const r = s.result;
      lines.push(`${s.key}: ${s.skipped ? "skipped" : s.done ? "done" : "open"}${r ? " [" + (r.items || []).map((i) => `${i.id}=${i.status}${i.code ? "(" + i.code + ")" : ""}${i.detail && i.status === "fail" ? " {" + i.detail + "}" : ""}`).join(" ") + "]" : ""}`);
    }
    for (const l of (v.configured && v.configured.lines) || []) lines.push(`line ${l.channel}/${l.executor}: ${l.state}${l.reason ? "(" + l.reason + ")" : ""}`);
    return lines.join("\n");
  }

  // copy says whether it worked, then puts the control back as it was.
  function copy(text, el) {
    const say = (t) => { const o = el.innerHTML; el.textContent = t; setTimeout(() => { el.innerHTML = o; }, t === "已复制" ? 1200 : 3000); };
    if (!navigator.clipboard) return say("复制不了，请手动选中");
    navigator.clipboard.writeText(text).then(() => say("已复制"), () => say("复制不了，请手动选中"));
  }

  function reqBody(el) {
    const body = JSON.parse(el.dataset.req);
    for (const pair of (el.dataset.in || "").split(",").filter(Boolean)) {
      const [name, sel] = pair.split("=");
      const input = $(sel);
      body.args = Object.assign({}, body.args, { [name]: input ? input.value : "" });
    }
    return body;
  }

  document.addEventListener("click", (e) => {
    const el = e.target.closest("[data-a]");
    if (!el || el.tagName === "INPUT") return;
    const [k, ...rest] = el.dataset.a.split(":");
    const v = rest.join(":");
    const s = st.view && st.view.mode === "wizard" ? find(st.cur) : null;
    if (k !== "opened") e.preventDefault();
    if (el.disabled || el.getAttribute("aria-busy") === "true") return;
    begin(el);
    if (st.view && st.view.mode === "configured" && window.ARCM.click(k, v, el, act, render)) return;
    if (st.view && st.view.mode === "configured" && K.click(k, v, act, render)) {
      if (k === "ktab") refresh(false); // the overview and tasks refresh themselves
      return;
    }
    switch (k) {
      case "reopen": try { window.webkit.messageHandlers.agentrelay.postMessage({ op: "reopen" }); } catch (e) { /* a browser */ } return;
      case "z": return Z.click(v, el);
      case "next": return next();
      case "prev": return prev();
      case "go": if (find(v)) { st.cur = v; render(); } return;
      case "check": return act({ action: "check", step: s.key });
      case "opened": return act({ action: "opened", step: s.key }); // the link itself opens the new tab
      case "act": return act({ action: "act", step: s.key, value: v, args: argsFor(s, v) });
      case "choose": return act({ action: "choose", step: s.key, value: v });
      case "notify": return act({ action: "notify" });
      case "copy": return copy(el.dataset.text, el);
      case "diag": return copy(diag(), el);
      case "req": return act(reqBody(el));
      case "save": {
        const values = {};
        document.querySelectorAll("[data-field]").forEach((i) => { values[i.dataset.field] = i.value; });
        return send("/api/credentials", { step: s.key, values });
      }
      case "cfgadd": return act({ action: "workspace", args: { op: "add", name: ($("#c-name") || {}).value || "", branch: ($("#c-branch") || {}).value || "" } });
      case "cfgpick": { const f = (st.view && st.view.configured && st.view.configured.folder) || {}; return act({ action: "workspace", args: { op: "pick", executor: f.executor || "", id: String(f.into || 0) } }); }
      case "cfgcancel": return act({ action: "workspace", args: { op: "cancel" } });
    }
  });

  document.addEventListener("change", (e) => {
    const el = e.target;
    const a = el.dataset.a || "";
    const s = st.view && st.view.mode === "wizard" ? find(st.cur) : null;
    if (a === "local:ack") { st.local.ack = el.checked; return render(); }
    begin(el);
    if (st.view && st.view.mode === "configured" && K.change(el, act, render)) return;
    if (el.dataset.c === "req") {
      const body = JSON.parse(el.dataset.req);
      const value = el.type === "checkbox" ? (el.checked ? el.dataset.on : el.dataset.off) : el.value;
      body.args = Object.assign({}, body.args, { [el.dataset.arg]: value });
      return act(body);
    }
  });

  // begin starts an action from a control: the last one's message goes,
  // and the control shows it is working if the action sends a request.
  function begin(el) {
    st.error = "";
    st.flash = null;
    if (K.toast !== undefined) K.toast = "";
    const key = ctl(el);
    if (!key) return;
    st.busy = key;
    // Marked at once: the page is drawn again only when the answer is in.
    busyOn(el);
    // No request went out (a tab, a copy, a dialog said no): undo the
    // mark, also on the page drawn meanwhile.
    setTimeout(() => {
      if (st.inflight || st.busy !== key) return;
      st.busy = null;
      busyOff();
    }, 0);
  }

  // A new ticket opened in this tab only changes the fragment: trade it too.
  window.addEventListener("hashchange", () => { if (location.hash.length > 1) start(); });
  start();
})();
