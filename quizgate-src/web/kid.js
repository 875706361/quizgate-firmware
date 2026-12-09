/* 孩子端答题页 */
const $ = s => document.querySelector(s);
const isImg = v => /^\/img\//.test(v) || /^data:image\//.test(v) || /^https?:\/\//.test(v);
const esc = (s = "") => String(s).replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

const params = new URLSearchParams(location.search);
const PREVIEW = params.get("preview") === "1";
const USE_DRAFT = params.get("draft") === "1";
const card = $("#card");

let quiz = null;
let idx = 0;
let answers = {};
let wrongTries = 0;
let locked = false;
// 发呆重念：孩子一直在动就不念，停手超过 speakEvery 秒就把题干再念一遍
let speakEvery = 0;
let lastAct = Date.now();
let ticking = false;
let curPrompt = "";
let curOptions = [];

// 音效/读题的壳：老固件没有 sound.js 也不会报错
const S = window.QGSound || { init(){}, set(){}, tap(){}, right(){}, wrong(){}, done(){}, say(){}, stop(){} };

function fmtMin(sec) {
  const m = Math.round(sec / 60);
  return m >= 60 ? `${Math.floor(m / 60)} 小时${m % 60 ? " " + (m % 60) + " 分" : ""}` : `${m} 分钟`;
}

function boot() {
  if (PREVIEW) $("#preview-tag").hidden = false;
  // 浏览器拦下自动读题时提示孩子点一下；一点屏幕就补念并收起提示
  S.onNeedTap = showTapHint;
  S.onUnlock = hideTapHint;

  if (USE_DRAFT && PREVIEW) {
    try {
      const d = JSON.parse(sessionStorage.getItem("qg-draft") || "null");
      if (d && d.questions && d.questions.length) {
        quiz = { state: "locked", device: d.device, minutes: d.minutes, questions: d.questions, preview: true, sound: d.sound, speak: d.speak, speakEvery: d.speakEvery };
        speakEvery = Number(d.speakEvery) || 0;
        S.init(quiz);
        return renderQuiz();
      }
    } catch (e) {}
  }

  fetch("/api/quiz" + location.search)
    .then(r => r.json())
    .then(data => {
      quiz = data;
      speakEvery = Number(data.speakEvery) || 0;
      S.init(data);
      if (data.state === "locked") renderQuiz();
      else if (data.state === "ok") renderOk(data);
      else renderError(data.error || "没有找到你的设备");
    })
    .catch(() => renderError("网络好像还没通，刷新一下试试"));
}

function renderError(msg) {
  card.innerHTML = `<div class="state-ok">
    <div class="big">🌧️</div>
    <h1>页面没打开</h1>
    <p>${esc(msg)}</p>
  </div>`;
}

function renderOk(d) {
  const remain = d.remain || 0;
  card.innerHTML = `<div class="state-ok">
    <div class="big">🌈</div>
    <h1>现在还可以放心玩</h1>
    <p>${esc(d.device || "")} 的时间还没用完，不用做题。</p>
    ${remain > 0 ? `<div class="remain">还能玩 <b>${Math.ceil(remain / 60)}</b> 分钟</div>` : ""}
  </div>`;
}

function renderQuiz() {
  idx = 0; answers = {}; wrongTries = 0;
  drawQuestion();
}

// visBlock 一题一块图形区：真图优先，其次是小动画，最后才是文字图形
function visBlock(q) {
  const big = q.type === "job" ? " big" : "";
  if (q.visual && isImg(q.visual)) {
    return `<div class="visual${big}"><img class="vimg" src="${esc(q.visual)}" alt="" onerror="this.parentNode.style.display='none'"></div>`;
  }
  if (q.scene && window.QGScene) {
    const h = window.QGScene.render(q.scene);
    // 动画只是插图，题干右边真正的数字/文字不能被它顶掉：
    // icon 类动画（一张大图）看不懂数量时，把原文再显示一行
    if (h) {
      const plain = typeof q.visual === "string" && q.visual.trim() && !isImg(q.visual) ? q.visual.trim() : "";
      const numeric = q.scene.glyphs && q.scene.glyphs.length;
      if (plain && q.scene.kind === "icon" && !numeric) {
        return h + `<div class="visual-note">${esc(plain)}</div>`;
      }
      return h;
    }
  }
  if (q.visual) return `<div class="visual${big}">${esc(q.visual)}</div>`;
  return "";
}

function drawQuestion() {
  const q = quiz.questions[idx];
  const total = quiz.questions.length;
  const dots = quiz.questions.map((_, i) =>
    `<i class="${i < idx ? "done" : i === idx ? "now" : ""}"></i>`).join("");

  card.innerHTML = `
    <div class="top">
      <div class="mascot">🦉</div>
      <div>
        <small>小管家 · 学习时间</small>
        <strong>${esc(quiz.device || "这台设备")}</strong>
      </div>
      <span class="badge-time">时间到啦</span>
    </div>
    <h1>${idx === 0 ? "先做几道小题目吧" : "真棒，继续下一题"}</h1>
    <p class="sub">答对全部 <b>${total}</b> 道题，就能再玩 <b>${quiz.minutes}</b> 分钟。</p>
    <div class="dots">${dots}</div>
    <div class="qtag">第 ${idx + 1} / ${total} 题 · ${esc(q.label || "")}</div>
    ${visBlock(q)}
    <p class="prompt">${esc(q.prompt)}</p>
    ${quiz.speak === false ? "" : `<button class="say-btn" id="say-btn" type="button">🔊 读题目和选项</button>`}
    <div class="tap-hint" id="tap-hint" hidden>👆 点一下屏幕，我来读题</div>
    <div class="opts cols-${q.options.length === 4 ? 2 : q.options.length === 3 ? 3 : 2}" id="opts">
      ${q.options.map(o => `<button class="opt" data-v="${esc(o)}">${esc(o)}</button>`).join("")}
    </div>
    <div class="hint" id="hint">💡 ${esc(q.hint || "再想一想，你可以的")}</div>
    <p class="foot">答完自动恢复上网，不用叫爸爸妈妈 🙌</p>`;

  document.querySelectorAll("#opts .opt").forEach(btn => {
    btn.addEventListener("click", () => pick(btn, q));
  });
  const sayBtn = $("#say-btn");
  if (sayBtn) sayBtn.addEventListener("click", () => S.again(q.prompt, q.options));
  curPrompt = q.prompt;
  curOptions = q.options || [];
  lastAct = Date.now();
  // 一进页面就念：题干 + 选项。浏览器若拦下自动播放，onNeedTap 会提示点一下
  S.ask(curPrompt, curOptions);
  hideTapHint();
  startIdleSpeak();
}

function startIdleSpeak() {
  if (ticking) return;
  ticking = true;
  const tick = () => {
    if (!ticking) return;
    setTimeout(tick, 1000);
    if (!speakEvery || !curPrompt) return;
    if (!quiz || quiz.state !== "locked") { ticking = false; return; }
    if (document.hidden) return;                      // 切到别的 App 就不念了
    if (Date.now() - lastAct < speakEvery * 1000) return;
    const sp = window.speechSynthesis;
    if (sp && sp.speaking) return;                     // 正在念就不打断，下一拍再看
    lastAct = Date.now();
    S.ask(curPrompt, curOptions);
  };
  setTimeout(tick, 1000);
}

["pointerdown", "touchstart", "keydown", "click"].forEach(ev =>
  document.addEventListener(ev, () => { lastAct = Date.now(); }, { passive: true }));

function pick(btn, q) {
  if (locked) return;
  locked = true;
  S.tap();
  const val = btn.dataset.v;
  // 答案保存在路由器上，这里只问一句「对不对」
  fetch("/api/quiz/check", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac: params.get("mac") || quiz.mac || "", id: q.id, choice: val }),
  }).then(r => r.json()).then(res => {
    // 题目在路由器上已经换了一批（家长重新出题/题库更新），这一页作废，
    // 不能当成孩子答错——直接重新拉题，别冤枉人。
    if (!res.ok && res.error) {
      locked = false;
      S.tap();
      toast("题目换新了，正在重新加载…");
      setTimeout(boot, 900);
      return;
    }
    if (res.ok) {
      S.right();
      btn.classList.add("right");
      answers[q.id] = val;
      setTimeout(() => {
        locked = false;
        idx++;
        if (idx >= quiz.questions.length) submit();
        else drawQuestion();
      }, 420);
    } else {
      fail(btn);
    }
  }).catch(() => { locked = false; fail(btn); });
}

function toast(msg) {
  let el = document.getElementById("toast");
  if (!el) {
    el = document.createElement("div");
    el.id = "toast";
    document.body.appendChild(el);
  }
  el.textContent = msg;
  el.className = "on";
  setTimeout(() => { el.className = ""; }, 2600);
}

function fail(btn) {
  locked = false;
  wrongTries++;
  S.wrong();
  btn.classList.add("wrong");
  setTimeout(() => btn.classList.remove("wrong"), 380);
  if (wrongTries >= 1) $("#hint").classList.add("on");
}

function submit() {
  card.innerHTML = `<div class="loading"><div class="spinner"></div><p>小管家在检查答案…</p></div>`;
  if (quiz.preview) return setTimeout(() => showDone(quiz.minutes), 500);

  fetch("/api/quiz/submit", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac: params.get("mac") || quiz.mac || "", answers }),
  }).then(r => r.json()).then(res => {
    if (res.ok) showDone(res.minutes || quiz.minutes);
    else renderError("有几道题还不对，回去再看一看吧");
  }).catch(() => renderError("网络断开了，稍后再试"));
}

function showTapHint() {
  let el = document.getElementById("tap-hint");
  if (!el) return;
  el.hidden = false;
}
function hideTapHint() {
  const el = document.getElementById("tap-hint");
  if (el) el.hidden = true;
}

function showDone(minutes) {
  curPrompt = "";
  curOptions = [];
  hideTapHint();
  S.done();
  card.innerHTML = `<div class="done">
    <div class="big">🎉</div>
    <h1>全部答对，太厉害了！</h1>
    <p class="sub">${esc(quiz.device || "这台设备")}的上网时间已恢复。</p>
    <div class="timer-pill">可以继续玩 <b>${minutes}</b> 分钟</div>
    <button class="btn-play" id="play">开始玩 ▶</button>
    <p class="foot">到时间还会再来找你做小题目的 🙂</p>
  </div>`;
  // 答题页通常由系统的「登录网络」窗口打开，关闭后会回到孩子原来用的 App
  setTimeout(() => { try { window.close(); } catch (e) {} }, 1600);
  $("#play").addEventListener("click", () => {
    if (PREVIEW) { window.location.href = "/portal?preview=1&draft=1"; return; }
    try { window.close(); } catch (e) {}
    setTimeout(() => { window.location.href = "http://connect.rom.miui.com/generate_204"; }, 150);
  });
}

boot();
