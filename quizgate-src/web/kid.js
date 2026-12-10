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
// 答题防刷：服务端按题记账（marks），客户端只做展示与节奏
let marks = {};       // 题 ID → 1 首轮对 / 2 首轮错待重做 / 3 重做对 / 4 两次都错
let round = 1;        // 1 = 首轮，2 = 错题重做轮
let queue = [];       // 本轮要做的题（重做轮只剩错题，选项打乱）
let shownAt = 0;      // 本题出现的时间，用来算「秒选」
let gateOpen = false; // 读题门：出题后 1.5 秒内不给点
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
  // 设备连语音引擎都没有：别再摆「点一下」，直接说清楚怎么装
  S.onNoVoice = () => {
    const el = $("#no-voice");
    if (el) el.hidden = false;
    hideTapHint();
  };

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

function shuffle(list) {
  const a = list.slice();
  for (let i = a.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [a[i], a[j]] = [a[j], a[i]];
  }
  return a;
}

// 从服务端的 marks 还原进度：刷新页面、关掉重开都从没答的题继续，
// 已经答过的题不会重新给机会。
function renderQuiz() {
  marks = quiz.marks || {};
  answers = {};
  wrongTries = 0;
  const all = quiz.questions || [];
  const pending = all.filter(q => !marks[q.id]);
  if (pending.length) {
    round = 1;
    queue = pending;
  } else {
    const redo = all.filter(q => marks[q.id] === 2);
    round = redo.length ? 2 : 0;
    queue = redo.map(q => Object.assign({}, q, { options: shuffle(q.options || []) }));
  }
  idx = 0;
  if (!queue.length) return submit();
  if (round === 2) toast("刚才错的题，再认真看一遍 🔍");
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

const GATE_MS = 1500;   // 出题后多久才允许点选项（读完题的下限）
let gateTimer = 0;

function drawQuestion() {
  const q = queue[idx];
  const total = (quiz.questions || []).length;
  const dots = (quiz.questions || []).map((qq, i) =>
    `<i class="${marks[qq.id] ? "done" : qq.id === q.id ? "now" : ""}"></i>`).join("");

  card.innerHTML = `
    <div class="top">
      <div class="mascot">🦉</div>
      <div>
        <small>小管家 · 学习时间</small>
        <strong>${esc(quiz.device || "这台设备")}</strong>
      </div>
      <span class="badge-time">时间到啦</span>
    </div>
    <h1>${idx === 0 ? (round === 2 ? "把刚才错的题再看一遍" : "先做几道小题目吧") : "真棒，继续下一题"}</h1>
    <p class="sub">答对全部 <b>${total}</b> 道题，就能再玩 <b>${quiz.minutes}</b> 分钟。</p>
    <div class="dots">${dots}</div>
    <div class="qtag">${round === 2 ? "错题重做 · " : ""}第 ${idx + 1} / ${queue.length} 题 · ${esc(q.label || "")}</div>
    ${visBlock(q)}
    <p class="prompt">${esc(q.prompt)}</p>
    <div class="no-voice" id="no-voice" hidden>🔇 这台设备没有中文语音引擎，题目念不出来。请到 <b>设置 → 无障碍 → 文字转语音</b> 选一个引擎（如「Google 语音服务」「小米语音引擎」），装好后刷新本页。</div>
    ${quiz.speak === false ? "" : `<button class="say-btn" id="say-btn" type="button">🔊 读题目和选项</button>`}
    <div class="tap-hint" id="tap-hint" hidden>👆 点一下屏幕，我来读题</div>
    <div class="read-gate" id="read-gate">👂 先听我读完题目，想一想再点</div>
    <div class="opts cols-${q.options.length === 4 ? 2 : q.options.length === 3 ? 3 : 2}" id="opts">
      ${q.options.map(o => `<button class="opt" data-v="${esc(o)}" disabled>${esc(o)}</button>`).join("")}
    </div>
    <div class="hint" id="hint">💡 ${esc(q.hint || "再想一想，你可以的")}</div>
    <p class="foot">答完自动恢复上网，不用叫爸爸妈妈 🙌</p>`;

  const optBtns = Array.from(document.querySelectorAll("#opts .opt"));
  optBtns.forEach(btn => btn.addEventListener("click", () => pick(btn, q)));
  // 读题门：题目刚出来先不让点，逼孩子（和语音）把题看一遍。
  // 乱点的收益从「必中」变成「必然点空」，比事后罚更管用。
  const gateEl = $("#read-gate");
  const openGate = () => {
    gateOpen = true;
    optBtns.forEach(b => { b.disabled = false; });
    if (gateEl) gateEl.classList.add("off");
  };
  gateOpen = false;
  shownAt = Date.now();
  clearTimeout(gateTimer);
  gateTimer = setTimeout(openGate, GATE_MS);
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
  if (!gateOpen) { toast("先听我读完题目，想一想再点 👂"); return; }
  locked = true;
  S.tap();
  const ms = shownAt ? Date.now() - shownAt : 0;
  const val = btn.dataset.v;
  // 答案保存在路由器上，这里只问一句「对不对」；round 让路由器知道
  // 这是首轮还是错题重做，同一题在同一轮里只认第一次。
  fetch("/api/quiz/check", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac: params.get("mac") || quiz.mac || "", id: q.id, choice: val, round, ms }),
  }).then(r => r.json()).then(res => {
    // 题目在路由器上已经换了一批（家长重新出题/题库更新），这一页作废，
    // 不能当成孩子答错——直接重新拉题，别冤枉人。
    if (!res.ok && res.error) {
      locked = false;
      toast("题目换新了，正在重新加载…");
      setTimeout(boot, 900);
      return;
    }
    if (res.ok) {
      S.right();
      btn.classList.add("right");
      answers[q.id] = val;
      marks[q.id] = round === 2 ? 3 : 1;
      advance(420);
      return;
    }
    if (res.dup) {
      // 这一题这轮已经答过（多退少补都算过），不给第二次机会
      toast("这题已经答过啦，看下一题");
      advance(500);
      return;
    }
    if (res.final && res.missed) {
      // 重做也错：把正确答案和提示摆在孩子面前，看完再走
      marks[q.id] = 4;
      teach(q, res.answer, res.hint);
      return;
    }
    if (res.final) {
      // 首轮答错：记下来，这题本轮不能再点，先做后面的（之后会重做）
      marks[q.id] = 2;
      S.wrong();
      btn.classList.add("wrong");
      $("#hint").classList.add("on");
      markSkipped(btn);
      advance(1100);
      return;
    }
    fail(btn);
  }).catch(() => { locked = false; fail(btn); });
}

function advance(delay) {
  setTimeout(() => {
    locked = false;
    idx++;
    if (idx >= queue.length) submit();
    else drawQuestion();
  }, delay);
}

// markSkipped：被记错的选项标一下，并提示这题先放下
function markSkipped(btn) {
  btn.classList.add("miss");
  const tip = document.createElement("div");
  tip.className = "skip-tip";
  tip.textContent = "这题记下了，先做下一题";
  const opts = $("#opts");
  if (opts && opts.parentNode) opts.parentNode.insertBefore(tip, opts.nextSibling);
  setTimeout(() => tip.remove(), 1100);
}

// teach：重做仍错时的讲解卡，3.4 秒后自动往下走
function teach(q, answer, hint) {
  S.wrong();
  const box = document.createElement("div");
  box.className = "teach";
  box.innerHTML = `<div class="teach-t">这道我们一起看 👀</div>
    <div class="teach-a">正确答案是 <b>${esc(answer || "")}</b></div>
    ${hint ? `<div class="teach-h">💡 ${esc(hint)}</div>` : ""}`;
  document.body.appendChild(box);
  setTimeout(() => { box.classList.add("off"); }, 2900);
  setTimeout(() => { box.remove(); advance(200); }, 3400);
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
    if (res.ok) { showDone(res.minutes || quiz.minutes, res.missed || []); return; }
    // 路由器让我们继续：要么还有题没答，要么该进「错题重做」轮。
    // 不猜，直接按服务端记的账重新拉一遍。
    if (res.need) {
      toast(res.need === "redo" ? "错的题再来一次 💪" : "还有题没做哦");
      locked = false;
      setTimeout(boot, 800);
      return;
    }
    renderError("有几道题还不对，回去再看一看吧");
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

function showDone(minutes, missed) {
  missed = missed || [];
  curPrompt = "";
  curOptions = [];
  hideTapHint();
  S.done();
  { const t = $("#toast"); if (t) t.className = ""; }
  card.innerHTML = `<div class="done">
    <div class="big">🎉</div>
    <h1>${missed.length ? "做完啦，还有几道要复习" : "全部答对，太厉害了！"}</h1>
    <p class="sub">${esc(quiz.device || "这台设备")}的上网时间已恢复${missed.length ? `，有 ${missed.length} 道题要和爸爸妈妈再看一遍` : ""}。</p>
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
