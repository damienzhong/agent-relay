"use strict";
// 对话 (v7 06-chat): the conversations, grouped by project, and the open
// one. A message typed here goes the way a phone message goes (the same
// scheduling, the task card in the chat), so the phone shows the same
// conversation. Answers show their conclusion; 证据 opens the rest. No
// inline styles or handlers: the page's CSP allows neither.
(function () {
  const { esc } = window.ARW;
  const API = "/api/console/chats";
  // open: { kind: "new" } | { kind: "task", id } | { kind: "ide", id }.
  const CH = { list: null, open: null, view: null, filter: "all", q: "", files: [], sending: false, error: "", note: "",
    ev: {}, stp: {}, opts: [], more: {}, loading: false, timer: 0, stick: true, ws: 0, last: "",
    // pan: the round whose 安排 panel is open (0: none); seen: proposals
    // opened once by themselves; goal and pick: what the panel holds.
    pan: 0, seen: {}, goal: {}, pick: {}, planBusy: "" };
  let host = null;
  const ic = (n, cls) => `<svg class="i ${cls || ""}" aria-hidden="true"><use href="#i-${n}"/></svg>`;
  const pad = (n) => String(n).padStart(2, "0");
  const sameDay = (a, b) => a.toDateString() === b.toDateString();
  function when(ms, withTime) {
    if (!ms) return "";
    const d = new Date(ms), now = new Date();
    const hm = pad(d.getHours()) + ":" + pad(d.getMinutes());
    if (Date.now() - ms < 120000 && !withTime) return "刚刚";
    if (sameDay(d, now)) return "今天 " + hm;
    const y = new Date(now); y.setDate(now.getDate() - 1);
    if (sameDay(d, y)) return withTime ? "昨天 " + hm : "昨天";
    return `${d.getMonth() + 1} 月 ${d.getDate()} 日` + (withTime ? " " + hm : "");
  }
  const mins = (ms) => { const m = Math.max(0, Math.round((Date.now() - ms) / 60000)); return m < 1 ? "不到 1 分钟" : m >= 60 ? `${Math.floor(m / 60)} 小时 ${m % 60} 分钟` : `${m} 分钟`; };
  // tag is a conversation's tag (the same words as 总览).
  function tag(c) {
    if (c.handed) return ["交给团队", ""];
    if (c.state === "waiting_approval" || c.state === "needs_owner") return ["等你", "wa"];
    if (c.state === "done") return ["做完了", "ok"];
    if (c.state === "not_done") return c.reason === "cancelled" ? ["已中止", ""] : ["出错了", "bad"];
    if (c.state === "queued" || c.state === "running") return ["在聊", "blue"];
    return ["做完了", "ok"];
  }
  const REASON = { cancelled: "你让它停下了，已经做的改动留在文件夹里。", timed_out: "做得太久，超时停下了。", interrupted: "后台重启打断了这一轮。",
    invalid_config: "AI 助手的配置有问题，去「设置 → 连接」看看。", failed: "AI 助手出错了，没做完。" };

  // ---- data
  async function get(url) {
    const r = await fetch(url, { credentials: "same-origin" });
    if (r.status === 401) { host.expired(); throw new Error("expired"); }
    if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || "读不出来，刷新一下再试。");
    return r.json();
  }
  async function load() {
    if (CH.loading) return;
    CH.loading = true;
    try {
      CH.list = await get(API);
      // 对话 opens on the latest conversation, else on a new one.
      if (!CH.open) CH.open = CH.list.chats.length ? { kind: "task", id: CH.list.chats[0].task_id } : { kind: "new" };
      if (CH.open.kind === "task") CH.view = await get(API + "?task=" + CH.open.id);
      else if (CH.open.kind === "ide") CH.view = await get(API + "?session=" + encodeURIComponent(CH.open.id));
      else CH.view = null;
      autoPanel();
      CH.error = CH.error === "读不出来，刷新一下再试。" ? "" : CH.error;
    } catch (e) { if (e.message !== "expired") CH.error = e.message; }
    CH.loading = false;
    if (window.ARK.K.tab === "chat") host.render();
    schedule();
  }
  // autoPanel opens the 安排 panel of the conversation's last answer when
  // it is a proposal still open, once.
  function autoPanel() {
    const ms = (CH.open && CH.open.kind === "task" && CH.view && CH.view.messages) || [];
    const last = ms[ms.length - 1];
    if (last && last.plan && last.plan.state === "proposed" && last.plan.choices.length && !CH.seen[last.plan.round_id]) {
      CH.seen[last.plan.round_id] = true;
      CH.pan = last.plan.round_id;
    }
  }
  const planOf = (round) => ((CH.view && CH.view.messages) || []).map((m) => m.plan).find((p) => p && p.round_id === round);
  const choiceOf = (p) => {
    const k = CH.pick[p.round_id] || `${p.team_id}:${p.module_id}`;
    return p.choices.find((c) => `${c.team_id}:${c.module_id}` === k) || p.choices[0];
  };
  const choiceName = (c) => !c ? "" : c.module && c.module !== c.team ? `${c.team} · ${c.module}` : c.team;
  function schedule() {
    clearTimeout(CH.timer);
    if (window.ARK.K.tab !== "chat") return;
    const live = CH.view && CH.view.live;
    CH.timer = setTimeout(() => { if (!document.hidden) load(); else schedule(); }, live ? 2000 : 6000);
  }
  function open(o) {
    CH.open = o; CH.view = null; CH.error = ""; CH.note = ""; CH.good = ""; CH.stick = true; CH.pan = 0;
    if (o.kind !== "task" || !CH.list) CH.files = CH.files;
    load();
  }

  // ---- the list
  function groups() {
    const L = CH.list || { chats: [], sessions: [] }, q = CH.q.trim().toLowerCase();
    const items = [];
    for (const c of L.chats) {
      const [t, k] = tag(c);
      if (CH.filter === "wait" && t !== "等你") continue;
      if (CH.filter === "live" && t !== "在聊") continue;
      if (CH.filter === "done" && t !== "做完了") continue;
      if (q && !(c.title + " " + c.workspace).toLowerCase().includes(q)) continue;
      const sub = t === "等你" && c.wait ? "等你 · " + c.wait : when(c.last);
      items.push({ ws: c.workspace_id, name: c.workspace, at: c.last, html: row(`ctask:${c.task_id}`, c.title || "（没有标题）", sub, t, k, isOpen("task", c.task_id), t === "等你" && c.wait) });
    }
    if (CH.filter === "all") for (const x of L.sessions) {
      if (q && !(x.title + " " + x.workspace).toLowerCase().includes(q)) continue;
      items.push({ ws: x.workspace_id, name: x.workspace, at: x.updated, html: row(`cide:${x.id}`, x.title, when(x.updated) + (x.ide_open ? " · IDE 开着" : ""), "Kiro IDE", "ide", isOpen("ide", x.id)) });
    }
    const by = new Map();
    for (const it of items) {
      if (!by.has(it.ws)) by.set(it.ws, { name: it.name, at: it.at, items: [] });
      const g = by.get(it.ws); g.items.push(it); g.at = Math.max(g.at, it.at);
    }
    for (const g of by.values()) g.items.sort((a, b) => b.at - a.at);
    return [...by.entries()].sort((a, b) => b[1].at - a[1].at);
  }
  const isOpen = (kind, id) => !!CH.open && CH.open.kind === kind && CH.open.id === id;
  function row(a, title, sub, t, k, on, waits) {
    return `<button class="ar-cv ${on ? "on" : ""}" data-a="${esc(a)}"><div><div class="ar-ct">${esc(title)}</div><div class="ar-note ${waits ? "ar-waits" : ""}">${esc(sub)}</div></div><span class="ar-ctag ${k}">${esc(t)}</span></button>`;
  }
  // colors are the projects' dots, the same as on 总览 when a team has the folder.
  function dot(wsID, i) {
    const L = CH.list || {};
    const p = (L.places || []).find((x) => x.id === wsID);
    const k = (window.ARK.projectColor && p) ? window.ARK.projectColor(p.path) : -1;
    return `<span class="dot c${k >= 0 ? k : i % 5}"></span>`;
  }
  function list() {
    const L = CH.list;
    const waiting = L ? L.chats.filter((c) => tag(c)[0] === "等你").length : 0;
    const f = (k, t) => `<button class="${CH.filter === k ? "on" : ""}" data-a="cflt:${k}">${t}</button>`;
    let body = "";
    if (!L) body = `<div class="ar-note ar-pad">正在读取…</div>`;
    else {
      const gs = groups();
      if (!gs.length) body = `<div class="ar-note ar-pad">${CH.q || CH.filter !== "all" ? "没有找到。" : "还没有对话。点「新对话」，说一句要做什么。"}</div>`;
      gs.forEach(([ws, g], i) => {
        const max = CH.more[ws] ? g.items.length : 8;
        body += `<div class="ar-cg"><div class="ar-cgh">${dot(ws, i)}${esc(g.name)}</div>${g.items.slice(0, max).map((x) => x.html).join("")}${g.items.length > max ? `<button class="ar-more ar-cgmore" data-a="cmore:${ws}">还有 ${g.items.length - max} 个 ›</button>` : ""}</div>`;
      });
    }
    return `<div class="ar-cl"><div class="ar-clh"><h2>对话</h2><button class="b sm pri" data-a="cnew">${ic("plus", "s")} 新对话</button></div>
      <label class="ar-srch">${ic("eye", "s")}<input id="c-q" placeholder="找以前的对话" value="${esc(CH.q)}" autocomplete="off"></label>
      <div class="ar-flt">${f("all", "全部")}${f("wait", "等你" + (waiting ? " " + waiting : ""))}${f("live", "在聊")}${f("done", "做完了")}</div>
      <div class="ar-cgs ar-keep" id="c-list">${body}</div>
      <div class="ar-note ar-clfoot">新活、小活、问问题，都从这里开始。小活在对话里直接做完。</div></div>`;
  }

  // ---- the thread
  // md renders an answer's Markdown the way Lark draws it: fenced code,
  // headings, paragraphs (a single newline is a line break), and lists
  // that nest by indentation, keep their numbers (3. stays 3, also after a
  // blank line or a sub-list) and carry indented lines under their item.
  // Inline: code, bold, italics, strike-through; links (Markdown or bare) open in the browser.
  function md(text) {
    // A Markdown link or a bare http(s) address becomes a link that opens in
    // the browser. A bare address ends before a space, a Chinese character, a
    // quote or an escaped < > and drops trailing punctuation.
    const LINK = /\[([^\]]+)\]\((https?:[^)\s]+)\)|https?:\/\/(?:(?!&lt;|&gt;|&quot;|&#39;)[^\s<>"'\u3000-\u9fff\uff00-\uffef])+/g;
    const link = (m, label, url) => {
      let href = url || m, tail = "";
      if (!url) { const t = href.match(/(?:[.,;:!?)\]]|&amp;)+$/); if (t) { tail = t[0]; href = href.slice(0, -tail.length); } if (!/^https?:\/\/[^/?#]+/.test(href)) return m; }
      return `<a href="${href}" target="_blank" rel="noopener noreferrer">${label || href}</a>${tail}`;
    };
    const inline = (s) => esc(s).replace(/`([^`]+)`/g, "<code>$1</code>").replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>")
      .replace(/(^|[^*])\*([^*\s][^*]*)\*/g, "$1<i>$2</i>").replace(/~~([^~]+)~~/g, "<s>$1</s>")
      .split(/(<code>.*?<\/code>)/).map((seg, i) => (i % 2 ? seg : seg.replace(LINK, link))).join("");
    const indent = (l) => l.replace(/\t/g, "    ").match(/^ */)[0].length;
    const TSEP = /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$/;
    const cells = (l) => { const t = l.trim().replace(/^\|/, "").replace(/\|$/, ""); return t.split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|")); };
    const table = (rows) => {
      const [head, ...body] = rows.map(cells), n = head.length;
      const fit = (r) => { const x = r.slice(0, n); while (x.length < n) x.push(""); return x; };
      const mdText = [head, head.map(() => "---"), ...body.map(fit)].map((r) => "| " + r.map((c) => c.replace(/\|/g, "\\|")).join(" | ") + " |").join("\n");
      const plain = (c) => c.replace(/\*\*([^*]+)\*\*/g, "$1").replace(/`([^`]+)`/g, "$1");
      const csvCell = (c) => { const t = plain(c); return /[",\n]/.test(t) ? '"' + t.replace(/"/g, '""') + '"' : t; };
      const csvText = [head, ...body.map(fit)].map((r) => r.map(csvCell).join(",")).join("\n");
      return `<div class="ar-tbl"><div class="ar-tblw"><table><thead><tr>${head.map((c) => `<th>${inline(c)}</th>`).join("")}</tr></thead><tbody>${body.map((r) => `<tr>${fit(r).map((c) => `<td>${inline(c)}</td>`).join("")}</tr>`).join("")}</tbody></table></div>
        <div class="ar-tblb"><button type="button" class="b sm" data-a="copy" data-text="${esc(mdText)}">复制 Markdown</button><button type="button" class="b sm" data-a="copy" data-text="${esc(csvText)}">复制 CSV</button></div></div>`;
    };
    const ITEM = /^(\s*)([-*•+]|(\d+)[.)、])\s+(.*)$/;
    const lines = String(text || "").replace(/\r\n?/g, "\n").split("\n");
    let out = "", para = [];
    const stack = []; // open lists: {ind, ordered, html}
    const flushPara = () => { if (para.length) { out += `<p>${para.map(inline).join("<br>")}</p>`; para = []; } };
    const closeTo = (ind) => { // close the lists nested deeper than ind
      while (stack.length && stack[stack.length - 1].ind > ind) {
        const l = stack.pop(), html = `${l.html}</li></${l.ordered ? "ol" : "ul"}>`;
        if (stack.length) stack[stack.length - 1].html += html; else out += html;
      }
    };
    const closeAll = () => closeTo(-1);
    let blank = false;
    for (let k = 0; k < lines.length; k++) {
      const line = lines[k];
      if (/^\s*```/.test(line)) { // a fenced block, inside the current item when indented
        const body = [], cut = indent(line);
        for (k++; k < lines.length && !/^\s*```/.test(lines[k]); k++) body.push(lines[k].replace(new RegExp(`^ {0,${cut}}`), ""));
        const code = `<pre class="ar-code"><code>${esc(body.join("\n"))}</code></pre>`;
        flushPara();
        if (stack.length && indent(line) > stack[0].ind) stack[stack.length - 1].html += code; else { closeAll(); out += code; }
        blank = false;
        continue;
      }
      if (!line.trim()) { blank = true; flushPara(); continue; }
      // A pipe table (| a | b | over | --- | --- |): drawn as a table with
      // 复制 Markdown and 复制 CSV (借鉴清单 40).
      if (/^\s*\|.*\|\s*$/.test(line) && k + 1 < lines.length && TSEP.test(lines[k + 1])) {
        const rows = [line];
        for (k += 2; k < lines.length && /^\s*\|.*\|\s*$/.test(lines[k]); k++) rows.push(lines[k]);
        k--;
        flushPara(); closeAll();
        out += table(rows);
        blank = false;
        continue;
      }
      const m = line.match(ITEM);
      if (m) {
        flushPara();
        const ind = indent(m[1]), ordered = !!m[3];
        closeTo(ind);
        let top = stack[stack.length - 1];
        if (top && top.ind === ind && top.ordered !== ordered) { closeTo(ind - 1); top = stack[stack.length - 1]; }
        if (!top || top.ind < ind) {
          stack.push({ ind, ordered, html: `<${ordered ? `ol start="${Number(m[3])}"` : "ul"}><li>` });
        } else {
          top.html += "</li><li>";
        }
        stack[stack.length - 1].html += inline(m[4]);
        blank = false;
        continue;
      }
      if (stack.length && (indent(line) > stack[0].ind || !blank)) { // goes on in the item
        // An indented line belongs to the item whose list sits left of it
        // (a deeper sub-list ends); one not indented to the deepest item.
        if (indent(line) > stack[0].ind) closeTo(indent(line) - 1);
        stack[stack.length - 1].html += blank ? `<p class="ar-lip">${inline(line.trim())}</p>` : "<br>" + inline(line.trim());
        blank = false;
        continue;
      }
      closeAll();
      if (/^#{1,6}\s/.test(line)) { flushPara(); out += `<p class="ar-h">${inline(line.replace(/^#{1,6}\s+/, ""))}</p>`; }
      else if (/^\s*(---+|\*\*\*+)\s*$/.test(line)) { flushPara(); out += "<hr>"; }
      else para.push(line.trim());
      blank = false;
    }
    flushPara();
    closeAll();
    return out;
  }
  // evidence is what 证据 holds: the AI's own 「## 证据」 part, then what
  // AgentRelay saw (tests, files, branch, pushes and PRs).
  function evidence(m) {
    const e = m.evidence || {}, items = [];
    if (m.detail) items.push("复现步骤和细节");
    // A test whose exit code belongs to another command (go test | tail) is
    // 结果不明, not a failure.
    if (e.test) items.push(e.test.exit_code === 0 ? "测试通过" : e.test.exit_code < 0 ? "测试结果不明" : "测试没过");
    for (const p of e.proxies || []) if (p.kind === "pr" && p.state === "succeeded") items.push("PR");
    if (e.branch && !items.includes("PR")) items.push("分支 " + e.branch);
    return { items, failed: !!(e.test && e.test.exit_code > 0) };
  }
  function evidenceBody(m) {
    const e = m.evidence || {};
    let h = m.detail ? `<div class="ar-evd">${md(m.detail)}</div>` : "";
    const li = [];
    if (e.test) li.push(`<li><b>测试</b><code>${esc(e.test.command)}</code> ${e.test.exit_code === 0 ? "通过" : e.test.exit_code < 0 ? "结果不明" : "没通过（退出码 " + e.test.exit_code + "）"}</li>`);
    if (e.files_total) li.push(`<li><b>改了 ${e.files_total} 个文件</b>${(e.files || []).map((f) => `<code>${esc(f.Path || f.path)}</code>${(f.Change || f.change) === "added" ? "（新增）" : (f.Change || f.change) === "deleted" ? "（删除）" : ""}`).join(" ")}${e.files_total > (e.files || []).length ? " …" : ""}</li>`);
    if (e.branch) li.push(`<li><b>分支</b><code>${esc(e.branch)}</code></li>`);
    for (const p of e.proxies || []) {
      const what = p.kind === "pr" ? "开 PR" : "推送";
      const res = p.state === "succeeded" ? (/^https?:\/\//.test(p.result || "") ? `<a href="${esc(p.result)}" target="_blank" rel="noreferrer">${esc(p.result)}</a>` : "做好了") : p.state === "failed" ? "没成功" : "结果不明";
      li.push(`<li><b>${what}</b><code>${esc(p.branch)}</code> ${res}</li>`);
    }
    if (e.not_sent && e.not_sent.length) li.push(`<li><b>没发出的文件</b>${e.not_sent.map(esc).join("、")}</li>`);
    if (li.length) h += `<ul class="ar-evl">${li.join("")}</ul>`;
    return h || `<div class="ar-note">这一轮没有留下证据。</div>`;
  }
  // planBubble is a proposal (v7 06-chat): why it is big, and the choice.
  function planBubble(m) {
    const p = m.plan, c = choiceOf(p), busy = CH.planBusy;
    const head = `<div class="ar-sugh">${ic("users", "s")} <b>这个比较大了</b>：${esc(p.reason.replace(/[。.]$/, ""))}。</div>`;
    if (p.state === "handed") {
      return `<div class="ar-sug done">${head}<div>已交给「${esc(choiceName(p.choices.find((x) => x.team_id === p.team_id)) || "研发团队")}」，按流程做，前面聊的内容一起带过去了。</div>
        <div class="ar-row ar-gap10"><button class="b sm" data-a="kwork:${p.team_id}:${p.work_id}">${ic("users", "s")} 打开 ${esc(p.work)}</button></div></div>`;
    }
    if (p.state === "kept") return `<div class="ar-sug done">${head}<div class="ar-note">你选了就在这里接着聊。</div></div>`;
    if (!p.choices.length) {
      return `<div class="ar-sug">${head}<div>这个项目还没有能接这件事的 AI 团队（要有产品和研发成员）。建议先给它建一个，再交给团队按流程做。</div>
        <div class="ar-row ar-gap12"><button class="b sm blue" data-a="knewteam:${esc(p.project)}">${ic("plus", "s")} 给这个项目建团队</button><button class="b sm" data-a="cpkeep:${p.round_id}" ${busy ? "disabled" : ""}>就在这里接着聊</button></div></div>`;
    }
    return `<div class="ar-sug">${head}<div>建议交给「${esc(choiceName(c))}」按流程做，我们刚才聊的内容会一起带过去。${CH.pan === p.round_id ? `<span class="ar-note"> → 右边是安排</span>` : ""}</div>
      <div class="ar-row ar-gap12"><button class="b sm blue" data-a="cplan:${p.round_id}">交给研发团队</button><button class="b sm" data-a="cpkeep:${p.round_id}" ${busy ? "disabled" : ""}>${busy === "keep" ? `<span class="spin"></span>` : ""}就在这里接着聊</button></div></div>`;
  }
  // STAGES are a need's stages in the team's flow (the gates are yours).
  const STAGES = [["方案和设计稿", 1], ["开发"], ["你体验", 1], ["测试"], ["修复"], ["上线评估"], ["发布", 1]];
  const ROLE = { product: ["产", "pm", "出方案和设计稿"], dev: ["研", "be", "按批准的设计实现"], qa: ["验", "qa", "独立验收，不改代码"], ops: ["运", "fe", "巡检日志，给出改进建议"], custom: ["成", "fe", ""] };
  const TOOL = { kiro: "kiro-cli", codex: "Codex", claude: "Claude Code" };
  // panel is 「AgentRelay 的安排」 (v7 07-chat-plan).
  function panel() {
    const p = CH.pan && planOf(CH.pan);
    if (!p || p.state !== "proposed" || !p.choices.length) return "";
    const c = choiceOf(p), busy = CH.planBusy;
    const goal = CH.goal[p.round_id] ?? p.goal;
    const pick = p.choices.length > 1 ? `<label class="ar-lab">交给哪个团队</label><select id="c-pick" aria-label="交给哪个团队">${p.choices.map((x) => `<option value="${x.team_id}:${x.module_id}" ${x === c ? "selected" : ""}>${esc(choiceName(x))}</option>`).join("")}</select>` : "";
    const stages = STAGES.map(([t, g], i) => `${i ? `<span class="ar-arr">›</span>` : ""}<span class="ar-stg ${g ? "g" : ""}">${t}${g ? " · 你看" : ""}</span>`).join("");
    const members = c.members.map((a) => { const r = ROLE[a.role] || ROLE.custom; return `<div class="ar-pr"><span class="av ${r[1]}">${r[0]}</span><div><div class="ar-row"><b>${esc(a.name)}</b><span class="ar-tool ${esc(a.tool)}">${esc(TOOL[a.tool] || a.tool)}</span>${a.model ? `<span class="ar-note">${esc(a.model)}</span>` : ""}</div><div class="ar-note">${esc(r[2])}</div></div></div>`; }).join("");
    const k = `${p.round_id}|${busy}|${c.team_id}:${c.module_id}`;
    return `<aside class="ar-pan" data-k="${esc(k)}" aria-label="AgentRelay 的安排"><div class="ar-row"><h2>AgentRelay 的安排</h2><button class="ar-x" data-a="cpclose" aria-label="关掉安排">${ic("x")}</button></div>
      <div class="ar-note ar-gap6">确认后，这件事会变成「${esc(choiceName(c))}」的一个目标。这个对话里会留一条「已交给研发团队」。</div>
      ${pick}<label class="ar-lab" for="c-goal">要做的事</label><textarea id="c-goal" rows="3">${esc(goal)}</textarea>
      <div class="ar-note">带上：${esc(p.carry ? p.carry + "；" : "")}前面聊的全部内容（对话记录）</div>
      <div class="ar-lab">这次配的阶段<span class="ar-note">按团队流程</span></div><div class="ar-stgs">${stages}</div>
      <div class="ar-lab">这次配的成员<button class="ar-more" data-a="kteam:${c.team_id}">去团队设置换 ›</button></div>${members}
      ${c.problem ? `<div class="ar-cerr ar-gap10">${esc(c.problem)}<button class="b sm ar-gap6" data-a="kteam:${c.team_id}">去团队设置</button></div>` : ""}
      <div class="ar-note ar-gap10">方案、设计稿和复盘存到团队的交接目录；产品成员出稿后，手机上会收到审稿卡片。</div>
      <div class="ar-row ar-gap12"><button class="b pri" data-a="cphand:${p.round_id}" ${busy || c.problem ? "disabled" : ""}>${busy === "hand" ? `<span class="spin"></span>` : ""}确认开工</button><button class="b" data-a="cpkeep:${p.round_id}" ${busy ? "disabled" : ""}>就在对话里做</button></div></aside>`;
  }
  // OPTS is the 【选项】 line of an answer (executor.OptionsMarker): the
  // ways the owner may pick, shown as buttons that send the pick.
  const OPTS = /^[ \t]*【选项】[ \t]*(\S.*?)[ \t]*$/m;
  function options(text) {
    const m = String(text || "").match(OPTS);
    if (!m) return { text, opts: [] };
    const opts = m[1].split(/[｜|]/).map((x) => x.trim()).filter(Boolean).slice(0, 4).map((x) => [...x].slice(0, 20).join(""));
    return { text: text.replace(OPTS, "").replace(/\n{3,}/g, "\n\n").trim(), opts };
  }
  const secs = (ms) => { const s = Math.max(1, Math.round(ms / 1000)); return s < 60 ? `${s} 秒` : s < 3600 ? `${Math.floor(s / 60)} 分 ${s % 60} 秒` : `${Math.floor(s / 3600)} 小时 ${Math.floor(s % 3600 / 60)} 分`; };
  // stepsLine is 「已完成 N 个步骤」 above an answer; it opens the last few.
  function stepsLine(m, i) {
    const e = m.evidence || {}, n = e.steps || 0;
    if (!n) return "";
    const list = e.step_list || [], open = !!CH.stp[i];
    const body = open && list.length ? `<ul class="ar-stpl">${list.map((t) => `<li>${esc(t)}</li>`).join("")}</ul>${n > list.length ? `<div class="ar-note">只留下了最后 ${list.length} 步</div>` : ""}` : "";
    return `<button class="ar-stp ${open ? "on" : ""}" data-a="cstp:${i}" aria-expanded="${open}" ${list.length ? "" : "disabled"}>${ic("chev", "s")} 已完成 ${n} 个步骤</button>${body}`;
  }
  // foot is the line under an answer: the model, credits, time, files and 证据.
  function foot(m, i) {
    const e = m.evidence || {}, L = CH.list || {}, bits = [];
    if (e.model) bits.push(`<span title="${esc(e.effort ? "思考强度 " + e.effort : "")}">${L.auto_model !== false ? "自动选了 " : ""}${esc(e.model)}</span>`);
    if (e.credits) bits.push(`<span>${Math.round(e.credits * 100) / 100} 额度</span>`);
    if (e.elapsed_ms) bits.push(`<span>${secs(e.elapsed_ms)}</span>`);
    if (e.files_total) bits.push(`<button class="ar-ffiles" data-a="cev:${i}">改了 ${e.files_total} 个文件 ${ic("chev", "s")}</button>`);
    const ev = evidence(m), open = !!CH.ev[i];
    const evb = ev.items.length || m.detail || e.files_total ? `<button class="ar-evb ${ev.failed ? "bad" : ""} ${open ? "on" : ""}" data-a="cev:${i}" aria-expanded="${open}">${ic(ev.failed ? "alert" : "check", "s")} 证据 ${open ? "▴" : "▾"}${ev.items.length ? `<span class="ar-note">${esc(ev.items.join(" · "))}</span>` : ""}</button>` : "";
    if (!bits.length && !evb) return "";
    return `<div class="ar-ft">${bits.join(`<span class="ar-fsep">·</span>`)}${evb}</div>`;
  }
  function aiBubble(m, i, last) {
    if (m.plan) return planBubble(m);
    const notDone = m.state && m.state !== "done";
    let head = "";
    if (m.state === "needs_owner") head = `<span class="pill wa">要你回到电脑前</span> `;
    else if (m.state === "not_done") head = `<span class="pill ${m.reason === "cancelled" ? "" : "bad"}">${m.reason === "cancelled" ? "已中止" : "没做完"}</span> `;
    const o = options(m.text);
    let text = o.text ? md(o.text) : notDone ? `<p>${esc(REASON[m.reason] || (m.state === "needs_owner" ? "要你回到电脑前处理一下，处理好后接着做。" : "这一轮没做完。"))}</p>` : `<p class="ar-note">（没有回复）</p>`;
    const open = !!CH.ev[i];
    let opts = "";
    if (o.opts.length) {
      const can = last && CH.list && CH.list.can_send && !CH.sending;
      opts = `<div class="ar-opts">${o.opts.map((t) => { CH.opts.push(t); return `<button class="ar-opt" data-a="copt:${CH.opts.length - 1}" ${can ? "" : "disabled"}>${esc(t)}</button>`; }).join("")}${can ? `<span class="ar-note">点了直接发出</span>` : ""}</div>`;
    }
    return `<div class="ar-aiw">${stepsLine(m, i)}<div class="m-ai">${head}${text}${open ? `<div class="ar-evbox">${evidenceBody(m)}</div>` : ""}</div>${foot(m, i)}${opts}</div>`;
  }
  function liveBubble(lv, chat) {
    if (lv.approval_id) return `<div class="ar-waitl">${ic("hand", "s")} 等你决定 · 在下面的卡片上点<span class="ar-note">手机 Lark 上也收到了同一张卡片，在哪边点都行</span></div>`;
    if (lv.state === "queued") return `<div class="m-ai ar-live"><span class="ar-note">排着队，前面那一轮做完就开始</span></div>`;
    // 最近步骤, as the phone card shows them (the scheduler's last steps).
    const steps = (lv.steps || []).length ? `<div class="ar-steps"><b>最近步骤（共 ${Math.max(lv.step_count || 0, lv.steps.length)} 步）</b><ul>${lv.steps.map((t, i) => `<li class="${i === lv.steps.length - 1 && !lv.stopping ? "now" : ""}">${esc(t)}</li>`).join("")}</ul></div>` : "";
    return `<div class="m-ai ar-live ${steps ? "ar-live-steps" : ""}"><div class="ar-live-head"><span class="spin"></span><span>${lv.stopping ? "正在停下…" : "正在做 · 已经 " + mins(lv.started)}</span>${lv.stopping ? "" : `<button class="b sm k-danger" data-a="kstop:${chat.task_id}">中止</button>`}</div>${steps}</div>`;
  }
  function thread() {
    const L = CH.list || {}, v = CH.view;
    const auto = "";
    if (CH.open.kind === "new") {
      return `<div class="ar-chd"><div><b>新对话</b><div class="ar-note">说一句要做什么；选好项目，AI 在那个文件夹里做</div></div>${auto}</div>
        <div class="ar-thread ar-keep" id="c-thread"><div class="ar-hello">${ic("msg", "l")}<b>想让 AI 做什么？</b><span class="ar-note">查问题、改代码、整理文件都行。做完它把结论发回来，细节在「证据」里。<br>手机上也会收到这条对话的卡片，长按卡片回复就能接着聊。</span>${suggestBox()}</div></div>`;
    }
    if (!v) return `<div class="ar-chd"><div><b>正在读取…</b></div>${auto}</div><div class="ar-thread" id="c-thread"></div>`;
    if (CH.open.kind === "ide") {
      const s = v.session, turns = v.turns || [];
      return `<div class="ar-chd"><div><b>${esc(s.title)}</b><div class="ar-note">Kiro IDE 里的会话 · ${esc(when(s.updated, true))} 更新</div></div>${auto}</div>
        <div class="ar-thread ar-keep" id="c-thread"><div class="ar-daysep">只读 · 在下面说一句，就在这里接着聊（AgentRelay 会从 IDE 接过这个会话）</div>${turns.map((m, i) => m.role === "owner" ? `<div class="m-me">${esc(m.text)}</div>` : aiBubble(m, "s" + i)).join("") || `<div class="ar-note">这个会话还没有内容。</div>`}</div>`;
    }
    const c = v.chat, ms = v.messages || [];
    let h = "", prev = null, earlier = false;
    CH.opts = [];
    const lastAI = !v.live && !c.handed ? ms.length - 1 : -1;
    ms.forEach((m, i) => {
      const d = new Date(m.at);
      if (!prev || !sameDay(prev, d) || m.at - prev.getTime() > 3 * 3600 * 1000) h += `<div class="ar-daysep">${esc(when(m.at, true))}</div>`;
      prev = d;
      if (m.earlier && !earlier) { earlier = true; h += `<div class="ar-daysep">以前的对话只留下了开头和结论的第一页</div>`; }
      h += m.role === "owner" ? `<div class="m-me" title="${m.source === "phone" ? "在手机上说的" : m.source === "console" ? "在电脑上说的" : ""}">${esc(m.text)}</div>` : aiBubble(m, i, i === lastAI);
    });
    if (v.live) h += liveBubble(v.live, c);
    return `<div class="ar-chd"><div><b>${esc(c.title || "（没有标题）")}</b><div class="ar-note">${esc(c.workspace)} · ${esc(when(c.started, true))} 开始${c.imported ? " · 从 Kiro IDE 接过来的" : ""}</div></div>${auto}</div>
      <div class="ar-thread ar-keep" id="c-thread">${h}</div>`;
  }
  // suggestions (借鉴清单 42): a few things to start with, from the recent
  // conversations and the project picked; a tap puts the words in the box
  // (nothing is sent until the owner sends it). A conversation waiting for
  // the owner opens instead.
  function suggestions() {
    const L = CH.list || { chats: [], places: [] }, out = [];
    const ws = CH.ws || L.current || ((L.places || [])[0] || {}).id || 0;
    const place = (L.places || []).find((p) => p.id === ws);
    const recent = [...(L.chats || [])].sort((a, b) => b.last - a.last);
    const wait = recent.find((c) => tag(c)[0] === "等你");
    if (wait) out.push({ icon: "hand", title: "接着「" + (wait.title || "没有标题的对话") + "」", note: "它在等你" + (wait.wait ? "：" + wait.wait : ""), open: wait.task_id });
    const done = recent.find((c) => tag(c)[0] === "做完了" && c.title);
    if (done) out.push({ icon: "doc", title: "总结「" + done.title + "」的结果", note: "改了什么、还剩什么，列成几条", text: "总结一下「" + done.title + "」那次做的结果：改了什么、怎么验证的、还剩什么没做，列成几条。" });
    if (place) {
      out.push({ icon: "git", title: "看看 " + place.name + " 有哪些没提交的改动", note: "只看不改", text: "看看 " + place.name + " 现在有哪些没提交的改动，按文件说明各改了什么，先不要提交。" });
      out.push({ icon: "check", title: "跑一遍 " + place.name + " 的测试", note: "把没过的列出来，说说原因", text: "在 " + place.name + " 里跑一遍测试，把没过的列出来，说明原因和建议怎么修，先不要改代码。" });
    }
    return out.slice(0, 4);
  }
  function suggestBox() {
    const xs = suggestions();
    if (!xs.length) return "";
    CH.sugs = xs;
    return `<div class="ar-sugs">${xs.map((x, i) => `<button type="button" class="ar-sug" data-a="${x.open ? "ctask:" + x.open : "csug:" + i}">${ic(x.icon, "s")}<span><b>${esc(x.title)}</b><small>${esc(x.note)}</small></span></button>`).join("")}</div>`;
  }
  // askCard is the action the round waits on, above the message box: what
  // it wants to do, the request word for word, 允许这一次 or 拒绝.
  function askCard() {
    const lv = CH.open && CH.open.kind === "task" && CH.view && CH.view.live;
    if (!lv || !lv.approval_id) return "";
    return `<div class="ar-rl" role="alert"><div class="ar-row"><span class="ar-rlh">${ic("shield", "s")} 要你点头：${esc(lv.rule_title || "一件要你决定的事")}</span>
      <span class="ar-rlb"><button class="b sm" data-a="kappr:${lv.approval_id}:declined">拒绝</button><button class="b sm ar-allow" data-a="kappr:${lv.approval_id}:approved">允许这一次</button></span></div>
      <div class="ar-note ar-gap6">它还没有运行${lv.proxied ? "，允许后由 AgentRelay 代为执行" : ""}。在这里点和在手机上点一样，只认第一次。</div>
      ${lv.summary ? `<pre class="ar-req">${esc(lv.summary)}</pre>` : ""}</div>`;
  }
  // sbar is the line under the message box: the project, the branch and the
  // context the conversation's session has used, and the automatic model.
  const TOOLS = { kiro: "Kiro", codex: "Codex", claude: "Claude Code" };
  // tool is the AI helper the open conversation uses (借鉴 Kiro Crew ⑥).
  function tool() {
    const L = CH.list || {}, v = CH.view;
    if (CH.open.kind === "task" && v) return v.chat.executor;
    if (CH.open.kind === "ide") return "kiro";
    const ws = CH.ws || L.current || ((L.places || [])[0] || {}).id || 0;
    return ((L.places || []).find((p) => p.id === ws) || {}).executor || "";
  }
  // level is the permission level in the message box (⑤): the global one
  // only; a click goes to 设置 → 权限.
  function level() {
    const g = (window.ARK.K.data && window.ARK.K.data.global) || {};
    const [t, cls, why] = g.full_access ? ["完全权限", "full", "什么都直接做；红线照样问你"] : g.strict ? ["严格", "strict", "改文件、跑命令都先问你"] : ["和 IDE 一样", "", "平时不问，红线才问你"];
    return `<button type="button" class="ar-perm ${cls}" data-a="ktab:perm" title="${esc(why)}。点了去「设置 · 权限」改，对所有对话都生效">${ic("shield", "s")} ${t}</button>`;
  }
  function sbar() {
    const L = CH.list || {}, v = CH.view, bits = [];
    const tl = TOOLS[tool()];
    if (tl) bits.push(`<span title="这个对话用的 AI 助手">${ic("bolt", "s")} ${esc(tl)}</span>`);
    if (CH.open.kind === "task" && v) {
      bits.push(`<span>${ic("folder", "s")} ${esc(v.chat.workspace)}</span>`);
      const evs = (v.messages || []).filter((m) => m.role === "ai" && m.evidence).map((m) => m.evidence);
      const branch = evs.map((e) => e.branch).filter(Boolean).pop();
      const ctx = evs.map((e) => e.ctx_pct).filter((x) => typeof x === "number").pop();
      if (branch) bits.push(`<span>${ic("git", "s")} <b class="ar-mono">${esc(branch)}</b></span>`);
      if (typeof ctx === "number") {
        const pct = Math.max(0, Math.min(100, Math.round(ctx)));
        bits.push(`<span title="这个对话的会话用掉的上下文；到 60% 会自动写好交接、换新会话接着做">上下文 <i class="ar-ctx"><i class="w${Math.round(pct / 10)}"></i></i> <b class="ar-mono">${pct}%</b></span>`);
      }
    }
    if (L.auto_model !== false) bits.push(`<span>${ic("spark", "s")} 模型和思考强度自动选</span>`);
    return `<div class="ar-sbar">${bits.join("")}</div>`;
  }
  function composer() {
    const L = CH.list || { places: [] }, v = CH.view;
    let place;
    if (CH.open.kind === "task" && v) place = ""; // the project is in the line under the box
    else if (CH.open.kind === "ide") place = `<span class="chip">${ic("folder", "s")} ${esc((L.sessions.find((s) => s.id === CH.open.id) || {}).workspace || "")}</span>`;
    else {
      const ws = CH.ws || L.current || (L.places[0] || {}).id || 0;
      CH.ws = ws;
      place = `<label class="chip ar-pick">${ic("folder", "s")}<select id="c-ws" aria-label="在哪个项目里做">${L.places.map((p) => `<option value="${p.id}" ${p.id === ws ? "selected" : ""}>${esc(p.name)}</option>`).join("")}</select></label>`;
    }
    const files = CH.files.map((f, i) => `<span class="ar-file">${ic(f.kind === "image" ? "eye" : "doc", "s")}${esc(f.name)}<button data-a="cunfile:${i}" aria-label="去掉 ${esc(f.name)}">${ic("x", "s")}</button></span>`).join("");
    const ph = CH.open.kind === "new" ? "说一句要做什么…" : "接着说，或者开一件新活…";
    const can = CH.list && CH.list.can_send;
    return `<div class="ar-cmsg">${askCard()}${CH.error ? `<div class="ar-cerr" role="alert">${esc(CH.error)}</div>` : CH.note ? `<div class="ar-cnote" role="status">${esc(CH.note)}</div>` : CH.good ? `<div class="ar-cgood" role="status">${esc(CH.good)}</div>` : ""}</div>
      <div class="card ar-comp"><div class="ar-files">${files}</div><div class="ar-row"><textarea id="c-text" rows="1" placeholder="${ph}" aria-label="消息"></textarea>
      ${level()}<button class="chip" data-a="cfile" title="选文件或截图；也可以直接把截图粘贴进来，链接写在话里">${ic("clip", "s")}<span class="ar-cliptext"> 文件 / 截图 / 链接</span></button><span class="ar-place">${place}</span>
      <button class="b pri sm ar-send" data-a="csend" ${CH.sending || !can ? "disabled" : ""} aria-label="发送" title="${can ? "发送（回车）" : "后台还没准备好"}">${CH.sending ? `<span class="spin"></span>` : ic("send", "s")}</button></div>
      <input type="file" id="c-file" class="hidden" multiple></div>${sbar()}`;
  }
  function page() {
    if (!CH.list && !CH.loading) load();
    if (!CH.open) return `<div class="ar-chat">${list()}<div class="ar-cr"><div class="ar-chd"><div><b>正在读取…</b></div></div><div class="ar-thread" id="c-thread"></div></div></div>`;
    return `<div class="ar-chat">${list()}<div class="ar-cr">${thread()}${composer()}</div>${panel()}</div>`;
  }
  // patch draws the page again around the message box, which stays as it
  // is: the page is drawn every few seconds, and replacing the box would
  // drop what is being typed (and an input method's composition).
  // It returns false when the page has no message box yet (the first
  // drawing was 「正在读取」): the caller then draws the whole page.
  function patch(app, html) {
    const tmp = document.createElement("div");
    tmp.innerHTML = html;
    if (!app.querySelector("#c-text") || !tmp.querySelector("#c-text")) return false;
    const swap = (sel) => { const a = app.querySelector(sel), b = tmp.querySelector(sel); if (a && b) a.replaceWith(b); };
    const listTop = (app.querySelector("#c-list") || {}).scrollTop || 0;
    [".ar-top", ".ar-side", ".ar-cl", ".ar-chd", ".ar-cmsg", ".ar-files", ".ar-place", ".ar-perm", ".ar-send", ".ar-sbar"].forEach(swap);
    const l = app.querySelector("#c-list");
    if (l) l.scrollTop = listTop;
    const t = app.querySelector("#c-thread"), nt = tmp.querySelector("#c-thread");
    if (t && nt) { const top = t.scrollTop; t.innerHTML = nt.innerHTML; t.scrollTop = top; }
    const ta = app.querySelector("#c-text"), nta = tmp.querySelector("#c-text");
    if (ta && nta) ta.placeholder = nta.placeholder;
    const pa = app.querySelector(".ar-pan"), npa = tmp.querySelector(".ar-pan");
    if (pa && !npa) pa.remove();
    else if (!pa && npa) app.querySelector(".ar-chat").appendChild(npa);
    else if (pa && npa && pa.dataset.k !== npa.dataset.k) pa.replaceWith(npa);
    const m = app.querySelector(".k-modal-bg"), nm = tmp.querySelector(".k-modal-bg");
    if (m && !nm) m.remove(); else if (!m && nm) app.appendChild(nm); else if (m && nm) m.replaceWith(nm);
    return true;
  }
  // after keeps the thread at its end while the owner is there, and sizes
  // the message box.
  function after() {
    const t = document.getElementById("c-thread");
    if (t && CH.open) {
      const key = CH.open.kind + ":" + (CH.open.id || "") + ":" + t.childElementCount;
      if (CH.stick) t.scrollTop = t.scrollHeight;
      CH.last = key;
    }
    size();
  }
  function size() {
    const ta = document.getElementById("c-text");
    if (!ta) return;
    ta.style.height = "auto";
    ta.style.height = Math.min(ta.scrollHeight, 200) + "px";
  }

  // ---- sending
  const b64 = (file) => new Promise((res, rej) => { const r = new FileReader(); r.onload = () => res(String(r.result).split(",")[1] || ""); r.onerror = () => rej(r.error); r.readAsDataURL(file); });
  async function addFiles(list) {
    for (const f of list) {
      if (CH.files.length >= 9) { CH.error = "一次最多发 9 个文件。"; break; }
      if (f.size > 30 << 20) { CH.error = `「${f.name}」太大了，超过 30 MB。`; continue; }
      try { CH.files.push({ name: f.name || "截图.png", kind: /^image\//.test(f.type) ? "image" : "file", data: await b64(f) }); }
      catch (e) { CH.error = `「${f.name}」没读出来，重新选一次。`; }
    }
    host.render();
  }
  async function send(picked) {
    const ta = document.getElementById("c-text");
    const text = picked !== undefined ? picked : (ta ? ta.value : "").trim();
    if (CH.sending) return;
    if (!text && !CH.files.length) { CH.error = "先写一句要做什么。"; host.render(); return; }
    CH.sending = true; CH.error = ""; CH.note = ""; CH.good = "";
    host.render();
    const body = { key: (crypto.randomUUID ? crypto.randomUUID() : String(Date.now()) + Math.random()).slice(0, 64), text, files: picked !== undefined ? [] : CH.files };
    if (CH.open.kind === "task") body.task_id = CH.open.id;
    else if (CH.open.kind === "ide") body.session = CH.open.id;
    else body.workspace_id = Number((document.getElementById("c-ws") || {}).value || CH.ws || 0);
    let ok = false;
    try {
      const r = await fetch(API, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": host.csrf() }, body: JSON.stringify(body) });
      if (r.status === 401) return host.expired();
      const v = await r.json().catch(() => ({}));
      if (!r.ok) CH.error = v.error || "没有发出去，再试一次。";
      else {
        ok = true;
        if (picked === undefined) CH.files = [];
        if (v.refused && v.refused.length) CH.note = "这几个文件没收下：" + v.refused.join("、");
        const t = document.getElementById("c-text");
        if (t && picked === undefined) t.value = "";
        CH.open = { kind: "task", id: v.task_id }; CH.stick = true;
      }
    } catch (e) { CH.error = "连不上 AgentRelay 后台，确认它在运行后再发。"; }
    CH.sending = false;
    if (ok) { await load(); const t = document.getElementById("c-text"); if (t) { if (picked === undefined) t.value = ""; t.focus(); } }
    else { host.render(); }
  }

  // planAct is 确认开工 (hand) or 就在这里接着聊 (keep) on a proposal.
  async function planAct(op, round) {
    const p = planOf(round);
    if (!p || CH.planBusy) return;
    const c = choiceOf(p);
    CH.planBusy = op; CH.error = ""; CH.note = ""; CH.good = "";
    host.render();
    const body = { key: (crypto.randomUUID ? crypto.randomUUID() : String(Date.now()) + "x" + Math.random()).replace(/[^A-Za-z0-9]/g, "").slice(0, 32), task_id: CH.open.id, round_id: round, op };
    if (op === "hand") Object.assign(body, { goal: (CH.goal[round] ?? p.goal).trim(), team_id: c.team_id, module_id: c.module_id });
    try {
      const r = await fetch(API + "/plan", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json", "X-AgentRelay-CSRF": host.csrf() }, body: JSON.stringify(body) });
      if (r.status === 401) return host.expired();
      const v = await r.json().catch(() => ({}));
      if (!r.ok) CH.error = v.error || "没有成功，再试一次。";
      else {
        CH.pan = 0;
        CH.good = op === "hand" ? `已交给「${choiceName(c)}」，是 ${v.work}。产品成员出完方案和设计稿会通知你。` : "";
        CH.stick = true;
      }
    } catch (e) { CH.error = "连不上 AgentRelay 后台，确认它在运行后再试。"; }
    CH.planBusy = "";
    await load();
  }

  // ---- events (the console's click handler passes ours here)
  function click(k, val) {
    switch (k) {
      case "cnew": CH.files = []; open({ kind: "new" }); return true;
      case "ctask": open({ kind: "task", id: Number(val) }); return true;
      case "cide": open({ kind: "ide", id: val }); return true;
      case "cflt": CH.filter = val; host.render(); return true;
      case "cmore": CH.more[val] = true; host.render(); return true;
      case "cev": CH.ev[val] = !CH.ev[val]; CH.stick = false; host.render(); return true;
      case "cfile": { const f = document.getElementById("c-file"); if (f) f.click(); return true; }
      case "cunfile": CH.files.splice(Number(val), 1); host.render(); return true;
      case "csend": send(); return true;
      case "csug": { const x = (CH.sugs || [])[Number(val)], t = document.getElementById("c-text"); if (x && t) { t.value = x.text; t.focus(); size(); } return true; }
      case "copt": { const t = CH.opts[Number(val)]; if (t) send(t); return true; }
      case "cstp": CH.stp[val] = !CH.stp[val]; CH.stick = false; host.render(); return true;
      case "cplan": CH.pan = Number(val); host.render(); return true;
      case "cpclose": CH.pan = 0; host.render(); return true;
      case "cphand": planAct("hand", Number(val)); return true;
      case "cpkeep": planAct("keep", Number(val)); return true;
    }
    return false;
  }
  document.addEventListener("input", (e) => {
    if (e.target.id === "c-q") { CH.q = e.target.value; const l = document.getElementById("c-list"); if (l) { const tmp = document.createElement("div"); tmp.innerHTML = list(); l.innerHTML = tmp.querySelector("#c-list").innerHTML; } }
    if (e.target.id === "c-text") size();
    if (e.target.id === "c-goal" && CH.pan) CH.goal[CH.pan] = e.target.value;
  });
  document.addEventListener("change", (e) => {
    if (e.target.id === "c-file") { addFiles([...e.target.files]); e.target.value = ""; }
    if (e.target.id === "c-ws") CH.ws = Number(e.target.value);
    if (e.target.id === "c-pick" && CH.pan) { CH.pick[CH.pan] = e.target.value; host.render(); }
  });
  document.addEventListener("keydown", (e) => {
    if (e.target.id === "c-text" && e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); send(); }
  });
  document.addEventListener("paste", (e) => {
    if (e.target.id !== "c-text" || !e.clipboardData) return;
    const imgs = [...e.clipboardData.files].filter((f) => /^image\//.test(f.type));
    if (imgs.length) { e.preventDefault(); addFiles(imgs.map((f, i) => new File([f], f.name && f.name !== "image.png" ? f.name : `截图-${new Date().toTimeString().slice(0, 8).replace(/:/g, "")}${i ? "-" + i : ""}.png`, { type: f.type }))); }
  });
  document.addEventListener("scroll", (e) => {
    if (e.target.id !== "c-thread") return;
    const t = e.target;
    CH.stick = t.scrollHeight - t.scrollTop - t.clientHeight < 40;
  }, true);

  // place is the project a new conversation starts in (the picker's).
  function placeName() {
    const L = CH.list;
    if (!L) return "";
    const ws = CH.ws || L.current || (L.places[0] || {}).id || 0;
    return ((L.places || []).find((p) => p.id === ws) || {}).name || "";
  }
  // startNew sends text as a new conversation in the picked project (命令框
  // 的「新对话」).
  async function startNew(text) {
    const K = window.ARK.K;
    K.tab = "chat"; K.toast = "";
    if (!CH.list) await load();
    CH.files = [];
    open({ kind: "new" });
    host.render();
    if (text) send(text);
  }
  // attach adds a file (a screenshot) to the message box.
  function attach(f) {
    if (CH.files.length >= 9) { CH.error = "一次最多发 9 个文件。"; return; }
    CH.files.push(f);
    CH.note = "截图已附上，再说一句就能发。";
    setTimeout(() => { const ta = document.getElementById("c-text"); if (ta) ta.focus(); }, 0);
  }
  window.ARChat = { init: (h) => { host = h; }, md, page, patch, click, after, load, open: (o) => { open(o); }, state: CH, place: placeName, startNew, attach, csrf: () => host.csrf() };
})();
