/* QuizGate 家长端 */
const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const esc = (s = "") => String(s).replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

const state = {
  devices: [], config: {}, logs: [],
  view: "overview",
  drawerMac: null,
  minutes: 30,
  level: "k",
  mode: "random",
  count: 5,
  typesByLevel: { k: new Set(), p: new Set() },
  prefsLoaded: false,
  selected: [],
  pool: [],
  busy: false,
};

const LEVELS = {
  k: {
    name: "幼儿园", icon: "🧸", desc: "数一数、10 以内加减、比多少、认图形、找规律",
    types: { count: ["数一数", "🔢"], add: ["10以内加法", "➕"], sub: ["10以内减法", "➖"], compare: ["比多少", "⚖️"], shape: ["认图形", "🔺"], pattern: ["找规律", "🔁"], job: ["职业分辨", "👩‍⚕️"], life: ["生活辨别", "🏠"] },
  },
  p: {
    name: "小学", icon: "🎒", desc: "20 以内加减、乘法口诀、表内除法、比大小、应用题、数列规律、职业分辨、生活辨别",
    types: { add20: ["20以内加减", "➕"], mul: ["乘法口诀", "✖️"], div: ["表内除法", "➗"], cmp2: ["比大小", "⚖️"], word: ["应用题", "📖"], seq: ["数列规律", "🔢"], job: ["职业分辨", "👩‍⚕️"], life: ["生活辨别", "🏠"] },
  },
};
const typeLabel = t => (LEVELS.k.types[t] || LEVELS.p.types[t] || [t])[0];
const typeEmoji = t => (LEVELS.k.types[t] || LEVELS.p.types[t] || ["", "🧩"])[1];
const levelName = l => (LEVELS[l] || LEVELS.k).name;

async function api(path, opts = {}) {
  const res = await fetch(path, { headers: { "Content-Type": "application/json" }, ...opts });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || "请求失败");
  return data;
}

function toast(msg, ms = 2600) {
  const el = $("#toast");
  el.textContent = msg;
  el.classList.add("on");
  clearTimeout(toast._t);
  toast._t = setTimeout(() => el.classList.remove("on"), ms);
}

function fmtClock(sec) {
  sec = Math.max(0, Math.floor(sec));
  const m = Math.floor(sec / 60), s = sec % 60;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}
function fmtMin(sec) {
  const m = Math.round(sec / 60);
  if (m >= 60) return `${Math.floor(m / 60)} 小时 ${m % 60 ? (m % 60) + " 分" : ""}`.trim();
  return `${m} 分钟`;
}
function timeAgo(iso) {
  const d = new Date(iso), diff = (Date.now() - d.getTime()) / 1000;
  if (diff < 60) return "刚刚";
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`;
  return d.toLocaleDateString("zh-CN");
}
function avatarFor(host = "") {
  if (/ipad|平板|pad/i.test(host)) return "📱";
  if (/学习机|读书|小度|家教/i.test(host)) return "📚";
  if (/tv|电视|盒子/i.test(host)) return "📺";
  if (/mac|book|电脑|pc/i.test(host)) return "💻";
  if (/watch|手表/i.test(host)) return "⌚";
  return "📱";
}

/* ---------------- 视图切换 ---------------- */
const VIEW_META = {
  overview: ["总览", "刷手机可以，但每过一段时间要做几道小题目"],
  bank: ["题库", "幼儿园 / 小学两种难度，选过就会记住"],
  mistakes: ["错题", "孩子点错过的题：选了什么、正确答案是什么"],
  logs: ["记录", "每一次断网、答题、解锁都会留痕"],
  runtime: ["运行日志", "nft 下发、设备发现、锁定与答题的技术流水"],
  settings: ["设置", "全局开关、识别接口和每日重置"],
};

function switchView(v) {
  state.view = v;
  $$(".nav-item").forEach(n => n.classList.toggle("active", n.dataset.view === v));
  $$(".view").forEach(s => s.hidden = s.id !== "view-" + v);
  const [t, s] = VIEW_META[v] || VIEW_META.overview;
  $("#page-title").textContent = t;
  $("#page-sub").textContent = s;
  if (v === "bank" && !state.pool.length) loadBank();
  if (v === "settings") { fillSettings(); renderEnv(); }
  if (v === "mistakes") loadMistakes();
  if (v === "runtime") { loadRuntime(); startRtTimer(); } else stopRtTimer();
}

/* ---------------- 数据 ---------------- */
async function refresh() {
  try {
    const data = await api("/api/state");
    state.devices = data.devices || [];
    state.config = data.config || {};
    state.logs = data.logs || [];
    if (!state.prefsLoaded) { state.prefsLoaded = true; loadPrefs(); }
    state.nftOk = !!data.nftAvailable;
    state.offload = data.offload || "";
    state.lanAddrs = data.lanAddrs || [];
    state.bank = data.bank || {};
    renderBankOnline();
    renderStats();
    renderDevices();
    renderLogs();
    renderEnv();
    renderDiag();
    $("#global-switch").checked = !!state.config.enabled;
    $("#router-ver").textContent = "QuizGate v" + (data.version || "1.0.0");
    $("#today-pill").innerHTML = state.config.enabled
      ? '<span class="pulse"></span> 管控运行中'
      : '<span class="pulse" style="background:#98a2b3;box-shadow:none"></span> 管控已关闭';
  } catch (e) {
    toast("读取状态失败：" + e.message);
  }
}

function renderEnv() {
  const ok = state.nftOk !== false;
  const warn = $("#nft-warn");
  if (warn) warn.classList.toggle("hidden", ok);
  const pill = $("#env-nft");
  if (pill) {
    pill.textContent = ok ? "✔ 正常" : "✘ 缺失";
    pill.classList.toggle("bad", !ok);
  }
}

function renderDiag() {
  const off = $("#diag-offload"), lan = $("#diag-lan"), nft = $("#diag-nft");
  if (!off) return;
  const o = state.offload || "";
  const okOff = o === "demo" || o === "0/0";
  off.textContent = okOff ? "已关闭（计数/断网可生效）" : (o ? "仍开启 " + o : "未知");
  off.className = okOff ? "" : "bad";
  lan.textContent = state.lanAddrs.length ? state.lanAddrs.slice(0, 2).join(" / ") : "未读到地址";
  lan.className = state.lanAddrs.length ? "" : "warn";
  nft.textContent = state.nftOk ? "已下发" : "缺失";
  nft.className = state.nftOk ? "" : "bad";
}

async function repairNft() {
  toast("正在安装依赖，请稍候…", 4000);
  try {
    const r = await api("/api/repair", { method: "POST", body: "{}" });
    toast(r.ok ? "依赖已就绪，规则已重新下发" : "安装失败，请检查路由器能否联网", 4200);
    await refresh();
  } catch (e) { toast(e.message); }
}

// 只显示此刻连着 Wi-Fi 的设备；离线的直接不出现（后端探测不到无线时退回按在线判断）
function visibleDevices() {
  return state.devices.filter(d => d.connected !== false && (d.wifi || !state.wifiKnown));
}

function renderStats() {
  const shown = visibleDevices();
  const managed = state.devices.filter(d => d.managed);
  const active = shown.filter(d => d.status === "running" && d.online);
  const locked = shown.filter(d => d.blocked);
  const passed = state.devices.reduce((a, d) => a + (d.correct || 0), 0);
  $("#stat-managed").textContent = managed.length;
  $("#stat-active").textContent = active.length;
  $("#stat-locked").textContent = locked.length;
  $("#stat-passed").textContent = passed;
  $("#stat-wrong").textContent = state.devices.reduce((a, d) => a + (d.wrongTotal || 0), 0);
}

function ringSVG(pct, locked) {
  const r = 44, c = 2 * Math.PI * r;
  const off = c * (1 - Math.min(1, Math.max(0, pct)));
  return `<div class="ring">
    <svg width="100" height="100" viewBox="0 0 100 100">
      <defs><linearGradient id="ringGrad" x1="0" y1="0" x2="1" y2="1">
        <stop offset="0" stop-color="${locked ? "#fb7185" : "#6d5ef0"}"/>
        <stop offset="1" stop-color="${locked ? "#f43f5e" : "#9b8cff"}"/>
      </linearGradient></defs>
      <circle class="track" cx="50" cy="50" r="${r}" fill="none" stroke-width="9"/>
      <circle class="bar" cx="50" cy="50" r="${r}" fill="none" stroke-width="9"
        stroke-dasharray="${c.toFixed(1)}" stroke-dashoffset="${off.toFixed(1)}"/>
    </svg>
  </div>`;
}

function renderDevices() {
  const grid = $("#device-grid");
  const shown = visibleDevices();
  if (!state.devices.length) {
    grid.innerHTML = `<div class="tip-card"><div class="tip-emoji">🔌</div><div><strong>还没有发现设备</strong><p>请确认路由器 DHCP 租约可读，或稍等十几秒，连上 Wi-Fi 的手机/平板会自动出现在这里。</p></div></div>`;
    return;
  }
  if (!shown.length) {
    const managedHidden = state.devices.filter(d => d.managed).length;
    grid.innerHTML = `<div class="tip-card"><div class="tip-emoji">📴</div><div><strong>现在没有设备连着 Wi-Fi</strong><p>手机/平板连上 Wi-Fi 后会自动出现在这里${managedHidden ? `；已设置规则的 ${managedHidden} 台设备离线时也保持隐藏，回来照旧计时` : ""}。</p></div></div>`;
    return;
  }
  const hidden = state.devices.length - shown.length;
  // 管控中的设备置顶，其次等待答题，其余按已用时长排
  const list = [...shown].sort((a, b) =>
    (b.managed ? 1 : 0) - (a.managed ? 1 : 0) ||
    (b.blocked ? 1 : 0) - (a.blocked ? 1 : 0) ||
    b.usedSec - a.usedSec);
  grid.innerHTML = list.map(d => {
    const managed = !!d.managed;
    const pct = d.budgetSec ? d.usedSec / d.budgetSec : 0;
    const locked = d.blocked;
    const remainMin = Math.ceil(d.remainingSec / 60);
    const ring = managed
      ? `${ringSVG(pct, locked)}
         <div class="ring-label">
           <strong>${locked ? "答题" : remainMin}</strong>
           <span>${locked ? "后解锁" : "分钟后锁屏"}</span>
         </div>`
      : `<div class="ring free-tile">🔓</div>`;
    return `<article class="device ${locked ? "locked" : ""} ${d.online ? "" : "off"}">
      <div class="device-top">
        <div class="avatar">${avatarFor(d.host)}</div>
        <div>
          <div class="device-name">${esc(d.host || "未知设备")}</div>
          <div class="device-ip">${esc(d.ip)} · ${esc(d.mac)}</div>
          ${(d.randomMac || (d.oldMacs && d.oldMacs.length) || d.probation) ? `<div class="device-tags">
            ${d.probation ? '<span class="tag tag-probation">试用中</span>' : ""}
            ${d.randomMac ? '<span class="tag tag-random">随机 MAC</span>' : ""}
            ${(d.oldMacs && d.oldMacs.length) ? `<span class="tag tag-merged" title="${esc(d.oldMacs.join("\n"))}">已合并 ${d.oldMacs.length} 个旧 MAC</span>` : ""}
          </div>` : ""}
        </div>
        <span class="chip-status ${d.status}">${esc(d.statusText)}</span>
      </div>
      <div class="device-body">
        <div class="ring-wrap">${ring}</div>
        <div class="device-facts">
          ${managed ? `
            <div class="fact"><span class="k">已用</span><span>${d.minutes > 0 ? `${fmtMin(d.usedSec)} / ${d.minutes} 分钟` : `${fmtMin(d.usedSec)} 分钟 · 试用额度已用完`}</span></div>
            <div class="fact"><span class="k">规则</span><span>${levelName(d.level)} · ${d.minutes > 0 ? `每 ${d.minutes} 分钟` : "连上即答题"}${d.mode === "random" ? `随机 ${d.randCount} 题` : `答 ${d.questions} 题`}</span></div>
            <div class="fact"><span class="k">通过</span><span>${d.passed} 次 · 答对 ${d.correct || 0} · 答错 ${d.wrongTotal || 0} 题</span></div>
            ${d.quizDone || d.lastQuiz ? `<div class="fact"><span class="k">${d.quizDone ? "本轮" : "上一轮"}</span><span>${d.quizDone
              ? `一次对 ${d.quizFirst || 0} · 重做补对 ${d.quizRedo || 0}${d.quizMissed ? ` · 没做对 ${d.quizMissed}` : ""}`
              : `一次对 ${d.lastQuiz.first || 0} · 重做补对 ${d.lastQuiz.redo || 0}${d.lastQuiz.missed ? ` · 没做对 ${d.lastQuiz.missed}` : ""}`}${d.quizRush ? ` · <b class="rush">秒选 ${d.quizRush} 次</b>` : ""}</span></div>` : ""}
          ` : `
            <div class="fact"><span class="k">状态</span><b>自由上网</b></div>
            <div class="fact muted">还没有设置时间规则，点下面的按钮开始管控。</div>
          `}
        </div>
      </div>
      ${managed ? `<div class="bar-track"><div class="bar-fill" style="width:${Math.min(100, pct * 100).toFixed(1)}%"></div></div>` : ""}
      <div class="device-actions">
        <button class="btn ${locked ? "ghost" : "primary"}" data-act="push" data-mac="${d.mac}">${managed ? "修改规则" : "设置题目并推送"}</button>
        ${managed ? `<button class="btn ghost" data-act="unlock" data-mac="${d.mac}">临时解锁</button>` : ""}
        ${managed && !locked ? `<button class="btn ghost" data-act="lock" data-mac="${d.mac}">立即断网</button>` : ""}
        ${managed ? `<button class="btn danger" data-act="reset" data-mac="${d.mac}">取消管控</button>` : ""}
      </div>
    </article>`;
  }).join("") + (hidden > 0
    ? `<div class="devices-hidden">另外 ${hidden} 台设备没有连着 Wi-Fi，已隐藏 · 连上后自动出现</div>`
    : "");

  $$("[data-act]", grid).forEach(btn => btn.addEventListener("click", async () => {
    const mac = btn.dataset.mac, act = btn.dataset.act;
    if (act === "push") return openDrawer(mac);
    if (act === "unlock") {
      const d = state.devices.find(x => x.mac === mac);
      if (!confirm(`临时放行「${d.host}」15 分钟？期间不计时，到期自动恢复管控。`)) return;
      await act_(mac, "unlock", { minutes: 15 });
      toast("已临时放行 15 分钟");
    }
    if (act === "lock") {
      const d = state.devices.find(x => x.mac === mac);
      if (!confirm(`立即断开「${d.host}」的网络？孩子需要答对题目才能恢复。`)) return;
      await act_(mac, "lock", {});
      toast("已断网，等待孩子答题");
    }
    if (act === "reset") {
      const d = state.devices.find(x => x.mac === mac);
      if (!confirm(`取消对「${d.host}」的管控？之后不再限制时间。`)) return;
      await act_(mac, "reset", {});
      toast("已取消这台设备的管控");
    }
  }));
}

async function act_(mac, action, body) {
  try {
    await api(`/api/device/${encodeURIComponent(mac)}/${action}`, { method: "POST", body: JSON.stringify(body || {}) });
    await refresh();
  } catch (e) { toast(e.message); }
}

/* ---------------- 日志 ---------------- */
// 家长端是 http://192.168.10.1:8080，不是安全上下文，navigator.clipboard 用不了，
// 必须走 execCommand 的兜底（且要在点击手势里同步执行，否则浏览器不给权限）。
function legacyCopy(text, container) {
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  ta.style.cssText = "position:fixed;top:0;left:0;width:1px;height:1px;padding:0;border:0;opacity:0;";
  document.body.appendChild(ta);
  ta.focus();
  ta.select();
  ta.setSelectionRange(0, text.length); // iOS 要显式给范围
  let ok = false;
  try { ok = document.execCommand("copy"); } catch (e) { ok = false; }
  document.body.removeChild(ta);
  if (!ok && container) {
    // 复制被浏览器拒绝：把日志整段选中，用户长按系统菜单还能复制
    const sel = window.getSelection();
    if (sel) {
      const range = document.createRange();
      range.selectNodeContents(container);
      sel.removeAllRanges();
      sel.addRange(range);
    }
  }
  return ok;
}

function copyText(text, container) {
  if (navigator.clipboard && window.isSecureContext) {
    return navigator.clipboard.writeText(text).then(() => true, () => legacyCopy(text, container));
  }
  return Promise.resolve(legacyCopy(text, container));
}

async function copyLogs(btn, text, container) {
  if (!text) { toast("还没有日志可复制"); return; }
  const ok = await copyText(text, container);
  if (!ok) { toast("浏览器不让自动复制，已选中日志，长按可复制"); return; }
  const label = btn.textContent;
  btn.textContent = "已复制";
  btn.disabled = true;
  setTimeout(() => { btn.textContent = label; btn.disabled = false; }, 1200);
}

function recordLogText() {
  return state.logs.map(l => {
    const d = new Date(l.at);
    const t = `${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")} ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}:${String(d.getSeconds()).padStart(2, "0")}`;
    return `${t} ${l.text}`;
  }).join("\n");
}

function runtimeLogText() {
  return [...state.rtLogs].reverse().map(l => {
    const hh = new Date(l.time).toTimeString().slice(0, 8);
    return `${hh} ${RT_LEVEL[l.level] || l.level} ${l.msg}`;
  }).join("\n");
}

function renderLogs() {
  const list = $("#log-list");
  if (!state.logs.length) {
    list.innerHTML = `<div class="log"><span class="time">—</span><span class="mark"></span><span class="txt">还没有记录</span></div>`;
    return;
  }
  list.innerHTML = state.logs.map(l => {
    const d = new Date(l.at);
    const t = `${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")} ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}:${String(d.getSeconds()).padStart(2, "0")}`;
    return `<div class="log ${esc(l.kind)}"><span class="time">${t}</span><span class="mark"></span><span class="txt">${esc(l.text)}</span></div>`;
  }).join("");
}

/* ---------------- 错题 ---------------- */
const fmtStamp = iso => {
  const d = new Date(iso);
  return `${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")} ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
};

// 错题预览：照片直接显示；纯文字图形按文本；只有动画的题用一行算式概括
// （动画在这么窄的右侧栏里会被挤成一团，不如给出题面本身）
function sceneEq(s) {
  if (!s) return "";
  const g = (s.glyph || "●");
  const n = v => (v === undefined || v === null ? "?" : v);
  switch (s.kind) {
    case "sum": return `${n(s.a)} ${s.op || "+"} ${n(s.b)} = ?`;
    case "count": return `${n(s.a)} 个 ${g}`;
    case "groups": return `${n(s.groups)} 组 × 每组 ${n(s.per)} 个`;
    case "split": return `${n(s.a)} 个 ÷ ${n(s.groups)} 份`;
    case "compare": return `左 ${n(s.a)} / 右 ${n(s.b)}`;
    case "pattern": return `${(s.glyphs || []).join("")} ?`;
    case "shapes": return (s.glyphs || []).join(" ");
    case "icon": return s.caption || g;
    default: return s.caption || "";
  }
}

function mistakeVis(m) {
  if (m.visual && isImgVis(m.visual)) return `<img class="vis-img" src="${esc(m.visual)}" alt="" loading="lazy" onerror="this.style.display='none'">`;
  if (m.visual) return `<div class="vis">${esc(m.visual)}</div>`;
  const eq = sceneEq(m.scene);
  if (eq) return `<div class="mk-eq">${esc(eq)}</div>`;
  return "";
}

function renderMistakes(data) {
  const list = $("#mistake-list");
  const items = (data && data.items) || [];
  $("#mistake-total").textContent = `共 ${(data && data.total) || 0} 条`;
  if (!items.length) {
    list.innerHTML = `<div class="tip-card"><div class="tip-emoji">🎯</div><div><strong>还没有错题</strong><p>孩子答题时点错了才会记在这里。每道错题都会保留题目、他选的答案和正确答案。</p></div></div>`;
    return;
  }
  list.innerHTML = items.map(m => `
    <div class="mistake-card">
      <div class="mk-main">
        <div class="mk-head">
          <span class="tag">${typeEmoji(m.type)} ${esc(typeLabel(m.type))}</span>
          <span class="muted small">${esc(m.device || "")} · ${fmtStamp(m.at)}</span>
        </div>
        <p class="mk-q">${esc(m.prompt || "")}</p>
        <div class="mk-ans">
          <span class="mk-bad">孩子选了 ${esc(m.choice || "—")}</span>
          <span class="mk-good">正确 ${esc(m.answer || "—")}</span>
        </div>
      </div>
      <div class="mk-vis">${mistakeVis(m)}</div>
    </div>`).join("");
}

async function loadMistakes() {
  try {
    renderMistakes(await api("/api/mistakes"));
  } catch (e) {
    $("#mistake-list").innerHTML = `<div class="log"><span class="time">—</span><span class="mark"></span><span class="txt">读取错题失败：${esc(e.message)}</span></div>`;
  }
}

/* ---------------- 题库 ---------------- */
function loadPrefs() {
  const cfg = state.config || {};
  state.level = cfg.level === "p" ? "p" : "k";
  state.typesByLevel = {};
  for (const l of Object.keys(LEVELS)) {
    const all = Object.keys(LEVELS[l].types);
    const saved = (cfg.types || {})[l];
    const keep = Array.isArray(saved) && saved.length ? saved.filter(t => all.includes(t)) : all;
    state.typesByLevel[l] = new Set(keep.length ? keep : all);
  }
}

let prefTimer;
function savePrefs() {
  clearTimeout(prefTimer);
  prefTimer = setTimeout(async () => {
    try {
      const types = {};
      for (const l of Object.keys(LEVELS)) types[l] = [...state.typesByLevel[l]];
      await api("/api/config", { method: "POST", body: JSON.stringify({ ...state.config, level: state.level, types }) });
      state.config.level = state.level;
      state.config.types = types;
    } catch (e) { /* 记忆失败不影响使用 */ }
  }, 400);
}

function curTypes() { return state.typesByLevel[state.level]; }

function levelTabsHTML(target) {
  return Object.keys(LEVELS).map(l =>
    `<button class="level-tab ${state.level === l ? "on" : ""}" data-level="${l}">${LEVELS[l].icon} ${LEVELS[l].name}</button>`
  ).join("");
}

async function loadBank() {
  const types = [...curTypes()].join(",");
  const data = await api(`/api/bank?level=${state.level}&types=${types}&count=9`);
  state.pool = data.questions || [];
  renderBank();
  renderPickGrid();
}

function renderBank() {
  $("#bank-levels").innerHTML = levelTabsHTML() + `<span class="level-desc">${esc(LEVELS[state.level].desc)}</span>`;
  $$("#bank-levels .level-tab").forEach(b => b.addEventListener("click", () => switchLevel(b.dataset.level, false)));

  $("#bank-filters").innerHTML = Object.keys(LEVELS[state.level].types).map(t =>
    `<button class="type-chip ${curTypes().has(t) ? "on" : ""}" data-type="${t}">${typeEmoji(t)} ${typeLabel(t)}</button>`
  ).join("");
  $$("#bank-filters .type-chip").forEach(b => b.addEventListener("click", () => toggleType(b.dataset.type)));

  $("#bank-grid").innerHTML = state.pool.map(q => `
    <div class="bank-card">
      <span class="tag">${typeEmoji(q.type)} ${esc(typeLabel(q.type))}</span>
      ${qVisHTML(q)}
      <div class="q">${esc(q.prompt)}</div>
      <div class="opts">${q.options.map(o => `<span class="opt ${o === q.answer ? "right" : ""}">${esc(o)}</span>`).join("")}</div>
    </div>`).join("");
  renderImgAdmin();
}

function isImgVis(v) {
  return !!v && (v.startsWith("/img/") || v.startsWith("data:image/") || /^https?:\/\//.test(v));
}

function visHTML(v) {
  if (!v) return "";
  if (isImgVis(v)) return `<img class="vis-img" src="${esc(v)}" alt="" loading="lazy" onerror="this.style.display='none'">`;
  return `<div class="vis">${esc(v)}</div>`;
}

// 题目卡片上的图形区：真图 > 小动画 > 文字
function qVisHTML(q) {
  if (q && q.visual && isImgVis(q.visual)) return visHTML(q.visual);
  if (q && q.scene && window.QGScene) {
    const h = window.QGScene.render(q.scene, { small: true });
    if (h) return h;
  }
  return visHTML(q && q.visual);
}

let imgAdminList = null;

async function renderImgAdmin() {
  const box = $("#img-admin");
  if (!box) return;
  if (!imgAdminList) {
    try {
      const r = await api("/api/img/list");
      imgAdminList = r.images || [];
    } catch (e) { imgAdminList = []; }
  }
  const imgs = imgAdminList;
  if (!box.isConnected) return;
  if (!imgs.length) { box.innerHTML = `<span class="muted small">当前题库没有配图题</span>`; return; }
  box.innerHTML = imgs.map(src => `
    <label class="img-cell" title="点击换图">
      <img src="${esc(src)}" alt="" loading="lazy">
      <span>${esc(src.split("/").pop())}</span>
      <input type="file" accept="image/*" data-src="${esc(src)}" hidden>
    </label>`).join("");
  $$("#img-admin input[type=file]").forEach(inp => {
    inp.addEventListener("change", async () => {
      const f = inp.files[0];
      if (!f) return;
      const name = inp.dataset.src.split("/").pop();
      const cell = inp.closest(".img-cell");
      cell.classList.add("busy");
      try {
        const fd = new FormData();
        fd.append("file", f);
        const r = await fetch(`/api/img?name=${encodeURIComponent(name)}`, { method: "POST", body: fd });
        const data = await r.json().catch(() => ({}));
        if (!r.ok) throw new Error(data.error || "上传失败");
        cell.querySelector("img").src = `/img/${encodeURIComponent(name)}?v=${Date.now()}`;
        toast(`已换图：${name}（${Math.round((data.bytes || 0) / 1024)} KB）`);
      } catch (e) { toast(e.message); }
      cell.classList.remove("busy");
      inp.value = "";
    });
  });
}

function toggleType(t) {
  const set = curTypes();
  if (set.has(t)) { if (set.size > 1) set.delete(t); }
  else set.add(t);
  savePrefs();
  renderBank();
  renderTypeRow();
  loadBank();
}

function switchLevel(l, fromDrawer) {
  if (state.level === l) return;
  state.level = l;
  savePrefs();
  if (fromDrawer) {
    state.selected = [];
    toast(`已切换到${LEVELS[l].name}题目，之前选的题已清空`);
    renderSummary();
    updateMinuteNote();
  }
  renderTypeRow();
  loadBank();
}

/* ---------------- 抽屉 ---------------- */
function openDrawer(mac) {
  const d = state.devices.find(x => x.mac === mac);
  if (!d) return;
  state.drawerMac = mac;
  state.minutes = d.minutes || state.config.defaultMinutes || 30;
  state.level = d.level === "p" ? "p" : (state.config.level === "p" ? "p" : "k");
  state.mode = d.mode === "manual" ? "manual" : "random";
  state.count = d.randCount || 5;
  state.selected = [];
  $("#drawer-device").textContent = d.host || d.ip;

  $$("#minute-chips .chip").forEach(c => c.classList.toggle("active", Number(c.dataset.min) === state.minutes));
  $("#min-val").textContent = state.minutes;
  $("#min-range").value = state.minutes;
  $("#custom-min-wrap").classList.toggle("hidden", !$$("#minute-chips .chip").some(c => c.classList.contains("active") && c.dataset.min === "custom"));
  updateMinuteNote();

  renderModeRow();
  renderTypeRow();
  loadBank();
  renderSummary();
  $("#backdrop").classList.add("on");
  $("#drawer").classList.add("on");
  $("#drawer").setAttribute("aria-hidden", "false");
}

function closeDrawer() {
  $("#backdrop").classList.remove("on");
  $("#drawer").classList.remove("on");
  $("#drawer").setAttribute("aria-hidden", "true");
  state.drawerMac = null;
}

function updateMinuteNote() {
  const n = state.mode === "random" ? state.count : state.selected.length;
  const what = state.mode === "random" ? `随机 ${n} 道${LEVELS[state.level].name}题` : `${n} 道${LEVELS[state.level].name}题`;
  $("#minute-note").textContent = n
    ? `孩子每使用 ${state.minutes} 分钟，就被断网并要求答对 ${what}；答完自动恢复，重新计时。`
    : `孩子每使用 ${state.minutes} 分钟，就会被断网；下面挑的题目会出现在他手机上。`;
}

function renderModeRow() {
  $$("#mode-row .mode-btn").forEach(b => b.classList.toggle("active", b.dataset.mode === state.mode));
  $("#count-row").classList.toggle("hidden", state.mode !== "random");
  $$("#count-row .count-chip").forEach(b => b.classList.toggle("active", Number(b.dataset.count) === state.count));
  $("#pick-tip").textContent = state.mode === "random"
    ? `每次锁定时从${LEVELS[state.level].name}题库里重新随机抽 ${state.count} 道，孩子每次做的都不一样`
    : "勾选要推送到这台设备的题目，孩子看到的就是这几道";
}

function renderTypeRow() {
  $("#pick-levels").innerHTML = levelTabsHTML();
  $$("#pick-levels .level-tab").forEach(b => b.addEventListener("click", () => switchLevel(b.dataset.level, true)));

  $("#type-row").innerHTML = Object.keys(LEVELS[state.level].types).map(t =>
    `<button class="type-chip ${curTypes().has(t) ? "on" : ""}" data-type="${t}">${typeLabel(t)}</button>`
  ).join("");
  $$("#type-row .type-chip").forEach(b => b.addEventListener("click", () => toggleType(b.dataset.type)));
}

function questionCard(q, checked, sample) {
  return `<div class="pick ${checked ? "on" : ""} ${sample ? "sample" : ""}" data-id="${q.id}">
    <span class="check">${sample ? "🎲" : (checked ? "✓" : "")}</span>
    <span class="tag">${esc(typeLabel(q.type))}</span>
    ${q.visual ? `<span class="vis">${esc(q.visual)}</span>` : ""}
    <span class="q">${esc(q.prompt)}</span>
  </div>`;
}

function renderPickGrid() {
  if (state.mode === "random") {
    const show = state.pool.slice(0, 6);
    $("#pick-grid").innerHTML = show.map(q => questionCard(q, false, true)).join("");
    $("#bank-count").textContent = `随机 ${state.count} 题 · ${LEVELS[state.level].name}`;
    return;
  }
  const selectedIds = new Set(state.selected.map(q => q.id));
  const pool = state.pool.filter(q => !selectedIds.has(q.id));
  const show = [...state.selected, ...pool].slice(0, 6);
  $("#pick-grid").innerHTML = show.map(q => questionCard(q, selectedIds.has(q.id), false)).join("");
  $("#bank-count").textContent = `已选 ${state.selected.length} 题 · ${LEVELS[state.level].name}`;
  $$("#pick-grid .pick").forEach(card => card.addEventListener("click", () => {
    const q = show.find(x => x.id === card.dataset.id);
    if (!q) return;
    const i = state.selected.findIndex(x => x.id === q.id);
    if (i >= 0) state.selected.splice(i, 1);
    else if (state.selected.length >= 6) return toast("最多选 6 道题，够孩子做两分钟啦");
    else state.selected.push(q);
    renderPickGrid();
    renderSummary();
    updateMinuteNote();
  }));
}

function quizCount() {
  return state.mode === "random" ? state.count : state.selected.length;
}

function renderSummary() {
  const d = state.devices.find(x => x.mac === state.drawerMac);
  const modeText = state.mode === "random"
    ? `随机 ${state.count} 道（每次锁定重新抽）`
    : `手动挑选 ${state.selected.length} 道`;
  $("#summary").innerHTML = `
    <div class="row"><span>设备</span><b>${esc(d ? d.host : "")}</b></div>
    <div class="row"><span>每次可用时长</span><b>${state.minutes} 分钟</b></div>
    <div class="row"><span>题目难度</span><b>${LEVELS[state.level].icon} ${LEVELS[state.level].name}</b></div>
    <div class="row"><span>出题方式</span><b>${modeText}</b></div>
    <div class="row"><span>作答方式</span><b>设备自动弹出答题页</b></div>`;
  const n = quizCount();
  $("#push-btn").textContent = n
    ? `推送到设备 · ${state.minutes} 分钟 / ${n} 题`
    : "请先选择题目";
  $("#push-btn").disabled = n === 0 || state.busy;
}

async function doPush() {
  if (quizCount() === 0) return toast(state.mode === "random" ? "请选择每次随机几道题" : "先挑几道题目吧");
  state.busy = true; renderSummary();
  try {
    const payload = state.mode === "random"
      ? { mac: state.drawerMac, minutes: state.minutes, level: state.level, random: true, count: state.count }
      : { mac: state.drawerMac, minutes: state.minutes, level: state.level, random: false, questions: state.selected };
    const res = await api("/api/push", { method: "POST", body: JSON.stringify(payload) });
    const host = res.device?.host || "设备";
    savePrefs();
    toast(`已推送到 ${host}：每 ${state.minutes} 分钟${state.mode === "random" ? `随机 ${state.count} 题` : `答 ${state.selected.length} 题`}（${LEVELS[state.level].name}）`, 3600);
    closeDrawer();
    await refresh();
    switchView("overview");
  } catch (e) {
    toast(e.message);
  } finally {
    state.busy = false; renderSummary();
  }
}

/* ---------------- 手机预览 ---------------- */
function previewKid() {
  const draft = { minutes: state.minutes, questions: state.selected, device: ($("#drawer-device").textContent || "设备"),
    sound: state.config.sound, speak: state.config.speak, speakEvery: state.config.speakEvery };
  sessionStorage.setItem("qg-draft", JSON.stringify(draft));
  $("#phone-frame").src = "/portal?preview=1&draft=1";
  $("#phone-modal").classList.add("on");
}

/* ---------------- 设置 ---------------- */
function fillSettings() {
  $("#set-enabled").checked = !!state.config.enabled;
  $("#set-lan").value = state.config.lan || "br-lan";
  $("#set-minutes").value = state.config.defaultMinutes || 30;
  $("#set-reset").checked = !!state.config.resetMidnight;
  $("#set-automanage").checked = state.config.autoManage !== false;
  $("#set-sound").checked = state.config.sound !== false;
  $("#set-speak").checked = state.config.speak !== false;
  $("#set-speak-every").value = state.config.speakEvery === undefined ? 5 : state.config.speakEvery;
  $("#set-strict").checked = state.config.quizStrict !== false;
  $("#set-grace").value = state.config.newDeviceGraceMin === undefined ? 5 : state.config.newDeviceGraceMin;
}

async function saveSettings() {
  const body = {
    enabled: $("#set-enabled").checked,
    lan: $("#set-lan").value.trim() || "br-lan",
    defaultMinutes: Number($("#set-minutes").value) || 30,
    resetMidnight: $("#set-reset").checked,
    sound: $("#set-sound").checked,
    speak: $("#set-speak").checked,
    speakEvery: Math.max(0, Math.min(300, Number($("#set-speak-every").value) || 0)),
    quizStrict: $("#set-strict").checked,
    autoManage: $("#set-automanage").checked,
    newDeviceGraceMin: Math.max(0, Math.min(120, Number($("#set-grace").value) || 0)),
    portalPort: state.config.portalPort || 8080,
    bankUrl: $("#bank-url") ? $("#bank-url").value.trim() : (state.config.bankUrl || ""),
  };
  try {
    await api("/api/config", { method: "POST", body: JSON.stringify(body) });
    $("#save-hint").textContent = "已保存 " + new Date().toLocaleTimeString("zh-CN");
    toast("设置已保存");
    await refresh();
  } catch (e) { toast(e.message); }
}

// 声音自检：家长在设置里点一下，就知道这台设备到底有没有语音引擎。
// 国产平板常见「装了浏览器但没有 TTS 引擎」，孩子端只会静默，家长以为是功能坏了。
function voiceSelfCheck() {
  const out = $("#voice-check-out");
  if (!out) return;
  if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) {
    out.textContent = "✘ 这个浏览器不支持语音合成，孩子端也念不出来。";
    return;
  }
  const audioN = window.QGSound && QGSound.state ? (QGSound.state().audioIdx | 0) : -1;
  const tail = audioN > 0 ? `；路由器内置读音 ${audioN} 条（孩子端主要靠它出声）` : "；路由器内置读音表没取到（页面没连上路由器？）";
  const vs = speechSynthesis.getVoices() || [];
  const zh = vs.filter(v => /^zh/i.test(v.lang || ""));
  const head = `语音引擎 ${vs.length} 个，其中中文 ${zh.length} 个`;
  if (audioN > 0) {
    // 有内置读音：孩子端一定有声音，设备语音只是兜底
    out.textContent = `✔ 内置读音可用${tail}；${head}${zh.length ? "（兜底用）" : "（缺中文声音，只影响内置读音缺失的句子）"}`;
    return;
  }
  if (!vs.length) {
    out.textContent = `✘ ${head}：这台设备没装语音引擎，内置读音也没取到${tail}。先确认孩子端页面是连着路由器打开的（别用 4G），再刷新；仍不行就到「设置 → 无障碍 → 文字转语音」装一个引擎。`;
    return;
  }
  if (!zh.length) {
    out.textContent = `✘ ${head}：没有中文声音，念中文会没声。到「设置 → 无障碍 → 文字转语音」安装中文语音数据。`;
    return;
  }
  out.textContent = `✔ ${head}，正在试念…`;
  try {
    const u = new SpeechSynthesisUtterance("小朋友你好，现在开始做题目啦");
    u.lang = "zh-CN";
    u.voice = zh[0];
    u.volume = 1;
    u.onerror = e => { out.textContent = `✘ 试念失败：${e.error || "引擎报错"}`; };
    speechSynthesis.speak(u);
    setTimeout(() => {
      if (speechSynthesis.speaking) out.textContent = `✔ ${head}，引擎正在念——听不到就是设备音量/媒体输出被静音了。`;
    }, 1200);
  } catch (e) {
    out.textContent = `✘ 试念失败：${e.message}`;
  }
}

/* ---------------- 运行日志 ---------------- */
const RT_LEVEL = { info: "信息", warn: "警告", error: "错误" };
state.rtLevel = "all";
state.rtLogs = [];
state.rtTimer = null;

function fmtUptime(sec) {
  sec = Number(sec) || 0;
  const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
  if (d) return `${d} 天 ${h} 小时`;
  if (h) return `${h} 小时 ${m} 分`;
  return `${m} 分钟`;
}

async function loadRuntime() {
  try {
    const q = state.rtLevel === "all" ? "" : "&level=" + state.rtLevel;
    const data = await api("/api/runtime-log?limit=300" + q);
    state.rtLogs = data.logs || [];
    renderRuntime(data);
  } catch (e) {
    toast("运行日志加载失败");
  }
}

function renderRuntime(meta) {
  const list = $("#rt-list");
  if (!state.rtLogs.length) {
    list.innerHTML = '<div class="rt-empty">暂无日志</div>';
  } else {
    list.innerHTML = [...state.rtLogs].reverse().map(l => {
      const t = new Date(l.time);
      const hh = t.toTimeString().slice(0, 8);
      return `<div class="rt-row lv-${esc(l.level)}">
        <span class="rt-time">${hh}</span>
        <span class="rt-lev">${RT_LEVEL[l.level] || esc(l.level)}</span>
        <span class="rt-msg">${esc(l.msg)}</span>
      </div>`;
    }).join("");
  }
  if (meta) $("#rt-meta").textContent = `v${meta.version} · 已运行 ${fmtUptime(meta.uptime)} · ${state.rtLogs.length} 条`;
}

function startRtTimer() {
  stopRtTimer();
  if (!$("#rt-auto") || !$("#rt-auto").checked) return;
  state.rtTimer = setInterval(() => { if (state.view === "runtime") loadRuntime(); }, 4000);
}
function stopRtTimer() {
  if (state.rtTimer) { clearInterval(state.rtTimer); state.rtTimer = null; }
}

/* ---------------- 事件绑定 ---------------- */
function bind() {
  $$(".nav-item").forEach(n => n.addEventListener("click", e => { e.preventDefault(); switchView(n.dataset.view); }));
  $("#mistake-clear").addEventListener("click", async () => {
    if (!confirm("清空全部错题记录？（不影响已通过的答题）")) return;
    try { await api("/api/mistakes", { method: "POST", body: "{}" }); loadMistakes(); refresh(); toast("错题已清空"); }
    catch (e) { toast("清空失败：" + e.message); }
  });
  $("#drawer-close").addEventListener("click", closeDrawer);
  $("#drawer-cancel").addEventListener("click", closeDrawer);
  $("#backdrop").addEventListener("click", closeDrawer);
  $("#push-btn").addEventListener("click", doPush);
  $("#preview-kid").addEventListener("click", previewKid);
  $("#phone-close").addEventListener("click", () => { $("#phone-modal").classList.remove("on"); $("#phone-frame").src = "about:blank"; });
  $("#phone-modal").addEventListener("click", e => { if (e.target.id === "phone-modal") { $("#phone-modal").classList.remove("on"); $("#phone-frame").src = "about:blank"; } });

  $$("#minute-chips .chip").forEach(c => c.addEventListener("click", () => {
    $$("#minute-chips .chip").forEach(x => x.classList.remove("active"));
    c.classList.add("active");
    if (c.dataset.min === "custom") {
      $("#custom-min-wrap").classList.remove("hidden");
      state.minutes = Number($("#min-range").value);
    } else {
      $("#custom-min-wrap").classList.add("hidden");
      state.minutes = Number(c.dataset.min);
    }
    $("#min-val").textContent = state.minutes;
    updateMinuteNote(); renderSummary();
  }));
  $("#min-range").addEventListener("input", e => {
    state.minutes = Number(e.target.value);
    $("#min-val").textContent = state.minutes;
    updateMinuteNote(); renderSummary();
  });
  $$("#mode-row .mode-btn").forEach(b => b.addEventListener("click", () => {
    state.mode = b.dataset.mode;
    renderModeRow(); renderPickGrid(); renderSummary(); updateMinuteNote();
  }));
  $$("#count-row .count-chip").forEach(b => b.addEventListener("click", () => {
    state.count = Number(b.dataset.count);
    renderModeRow(); renderPickGrid(); renderSummary(); updateMinuteNote();
  }));
  $$("#rt-levels button").forEach(b => b.addEventListener("click", () => {
    state.rtLevel = b.dataset.level;
    $$("#rt-levels button").forEach(x => x.classList.toggle("on", x === b));
    loadRuntime();
  }));
  $("#rt-refresh").addEventListener("click", loadRuntime);
  $("#rt-copy").addEventListener("click", () => copyLogs($("#rt-copy"), runtimeLogText(), $("#rt-list")));
  const logCopy = $("#log-copy");
  if (logCopy) logCopy.addEventListener("click", () => copyLogs(logCopy, recordLogText(), $("#log-list")));
  $("#rt-auto").addEventListener("change", startRtTimer);
  $("#rt-download").addEventListener("click", () => {
    const txt = state.rtLogs.map(l => `${l.time} [${l.level}] ${l.msg}`).join("\n");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([txt], { type: "text/plain;charset=utf-8" }));
    a.download = "quizgate-runtime.log";
    a.click();
    URL.revokeObjectURL(a.href);
  });
  $("#reroll").addEventListener("click", async () => { await loadBank(); toast("换了一批新题目"); });
  $("#bank-regen").addEventListener("click", async () => { await loadBank(); });
  $("#bank-update").addEventListener("click", async () => {
    const url = $("#bank-url").value.trim();
    if (!url) { toast("先填题库地址"); return; }
    const btn = $("#bank-update");
    btn.disabled = true; btn.textContent = "更新中…";
    try {
      const r = await api("/api/bank/online", { method: "POST", body: JSON.stringify({ action: "update", url }) });
      state.bank = r.bank || {}; state.config.bankUrl = url;
      renderBankOnline();
      await loadBank();
      toast(`在线题库已更新：${(r.bank && r.bank.count) || 0} 道题`);
    } catch (e) { toast(e.message); }
    btn.disabled = false; btn.textContent = "立即更新";
  });
  $("#bank-clear").addEventListener("click", async () => {
    try {
      await api("/api/bank/online", { method: "POST", body: JSON.stringify({ action: "clear" }) });
      state.bank = {}; state.config.bankUrl = ""; $("#bank-url").value = "";
      renderBankOnline();
      await loadBank();
      toast("已停用在线题库，改用内置题库");
    } catch (e) { toast(e.message); }
  });
  $("#save-settings").addEventListener("click", saveSettings);
  // 试听：家长本机就能听到孩子答题时的声音（关掉开关后试听也静音，所见即所得）
  if (window.QGSound) {
    QGSound.init({ sound: true, speak: false });
    $("#try-sound").addEventListener("click", () => {
      const on = $("#set-sound").checked;
      QGSound.set({ sound: on });
      if (QGSound.unlock) QGSound.unlock();
      if (!on) { toast("提示音已关，孩子端也不会响"); return; }
      QGSound.right();
      setTimeout(() => QGSound.done(), 380);
    });
    $("#check-voice").addEventListener("click", voiceSelfCheck);
    $("#try-speak").addEventListener("click", () => {
      const on = $("#set-speak").checked;
      QGSound.set({ sound: false, speak: on });
      if (!on) { toast("语音读题已关"); return; }
      // 直接念一道真实题目，家长听到的就是孩子听到的
      fetch("/api/bank?level=k&count=1").then(r => r.json()).then(d => {
        const q = (d.questions || [])[0];
        if (q) QGSound.again(q.prompt, q.options || []);
        else QGSound.again("数一数，图里有几个？", ["5", "6", "7"]);
      }).catch(() => QGSound.again("数一数，图里有几个？", ["5", "6", "7"]));
      setTimeout(() => QGSound.set({ sound: true }), 100);
    });
  }
  $("#repair-nft").addEventListener("click", repairNft);
  $("#warn-repair").addEventListener("click", repairNft);
  $("#diag-fix").addEventListener("click", repairNft);
  $("#global-switch").addEventListener("change", async e => {
    const cfg = { ...state.config, enabled: e.target.checked };
    try {
      await api("/api/config", { method: "POST", body: JSON.stringify(cfg) });
      toast(e.target.checked ? "管控已开启" : "管控已关闭，所有设备恢复上网");
      await refresh();
    } catch (err) { toast(err.message); e.target.checked = !e.target.checked; }
  });
  document.addEventListener("keydown", e => { if (e.key === "Escape") { closeDrawer(); $("#phone-modal").classList.remove("on"); } });
}

bind();
switchView("overview");
refresh();
setInterval(() => { if (!document.hidden) refresh(); }, 5000);

/* 在线题库状态 */
function renderBankOnline() {
  const el = $("#bank-online-state");
  if (!el) return;
  const b = state.bank || {};
  let txt = "未启用（用内置题库）";
  if (b.busy) txt = "正在更新…";
  else if (b.count) txt = `已加载 ${b.count} 道题 · ${b.version || ""} · ${b.updatedAt ? new Date(b.updatedAt).toLocaleString("zh-CN") : ""}`;
  else if (b.url) txt = "地址已填，还没拉到题";
  el.textContent = txt;
  const inp = $("#bank-url");
  if (inp && document.activeElement !== inp) inp.value = b.url || "";
}
