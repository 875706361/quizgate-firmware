/* 孩子端音效 + 读题（题干 + 选项）
 *
 * 音效全部用 WebAudio 现场合成（不加载任何音频文件），离线可用、零体积。
 *
 * 读题有两条路，优先第一条：
 *   1. 内置读音 /audio/<hash>.ogg —— 服务器上预生成的中文语音，随固件装进路由器。
 *      国产平板 / 系统「登录网络」弹窗的 WebView 经常连语音引擎都没有，
 *      这时候设备自带的 speechSynthesis 一声不出，只有内置读音靠得住。
 *      整句有就直接放整句；没有就把句子按数字切段（"篮子里有 7 个" →
 *      ["篮子里有", "7", "个"]），用片段拼起来放，拼不出来才换下一条。
 *   2. speechSynthesis 兜底 —— 内置读音缺失（新题库还没生成语音）时用设备嗓音。
 *      设备没引擎就通过 onNoVoice 回调如实告诉家长，别再摆「点一下」误导人。
 *
 * 手机浏览器普遍禁止「无手势自动出声」，这时播放会被拦，
 * 于是通过 onNeedTap 让页面显示「点一下就开始读题」，孩子一碰屏幕立刻补念。
 */
(function () {
  var ctx = null;
  var soundOn = true;
  var speakOn = true;
  var gestured = false;   // 真实用户手势发生过没有
  var voiced = false;     // 语音引擎是否已在手势里激活过
  var queue = [];         // 待念的句子（题干 → 选项）
  var pendingParts = [];  // 被浏览器拦下、等手势后从头补念的整题（题干 → 选项）
  var pendingFb = [];     // 同一道题退回设备嗓音时念的整句（含「请选择：a、b、c」）
  var voice = null;
  var played = 0;         // 真正响过的音符数（排查「到底有没有声」用）
  var said = 0;           // 真正念过的句子数
  var clips = 0;          // 真正放过的内置读音片段数
  var waitStart = 0;      // 开始等语音包的时刻
  var queueTimer = null;  // 等语音包/补念的定时器（只允许一条，避免重复念）
  var spokenText = "";    // 刚念过的句子
  var spokenAt = 0;
  var detectTimer = null; // 自动播放探测定时器
  var noVoiceNotified = false; // 已经提示过「这台设备没有语音引擎」

  // ---- 内置读音 ----
  var idx = null;         // 文本 → 文件名
  var idxLoading = null;
  var decoded = {};       // 文件名 → Promise<AudioBuffer>
  var sources = [];       // 正在播的节点（换题时要能停掉）
  var lastClip = "";
  var genSeq = 0;         // 播放序号：换题/停播时 +1，让过期的解码回调自己退出

  var api = {};

  function AC() {
    if (ctx) return ctx;
    var C = window.AudioContext || window.webkitAudioContext;
    if (!C) return null;
    try { ctx = new C(); } catch (e) { return null; }
    // 浏览器可能在手势之后才把上下文放开（resume 是异步的）。
    // 一旦真的 running，就把刚才没播成的那道题补上，别让孩子白等。
    try {
      ctx.onstatechange = function () {
        if (ctx.state === "running" && pendingParts.length) {
          var parts = pendingParts.slice();
          var fb = pendingFb.slice();
          pendingParts = [];
          pendingFb = [];
          playParts(parts, function () {}, fb);
        }
      };
    } catch (e) {}
    return ctx;
  }

  // ---- 文本归一化：必须和 tools/gen_audio.py 的 norm()/frags() 完全一致 ----
  var SYM = {
    "○": "圆形", "●": "圆形", "◯": "圆形", "⚪": "圆形",
    "△": "三角形", "▲": "三角形", "🔺": "三角形", "🔻": "三角形",
    "■": "正方形", "□": "正方形", "◻": "正方形",
    "★": "星星", "☆": "星星",
    "×": "乘", "÷": "除以", "+": "加", "=": "等于",
    "🍎": "苹果", "🍌": "香蕉", "🍇": "葡萄", "🐟": "鱼", "🐱": "小猫", "🐶": "小狗",
    "☀️": "太阳", "☀": "太阳", "⭐": "星星", "🌙": "月亮",
    "🔴": "红色", "🔵": "蓝色", "🟢": "绿色",
  };
  var EMOJI = /[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}\u{1F1E6}-\u{1F1FF}\u{2B00}-\u{2BFF}\u{FE0F}\u{2190}-\u{21FF}\u{200D}]/gu;

  function normText(t) {
    t = String(t == null ? "" : t);
    for (var k in SYM) { if (t.indexOf(k) >= 0) t = t.split(k).join(SYM[k]); }
    t = t.replace(EMOJI, "");
    return t.replace(/\s+/g, " ").trim();
  }

  function fragText(t) {
    var s = normText(t), out = [], buf = "", i, ch, num;
    for (i = 0; i < s.length; i++) {
      ch = s.charAt(i);
      if (ch >= "0" && ch <= "9") {
        if (buf.trim()) out.push(buf.trim());
        buf = "";
        num = "";
        while (i < s.length && s.charAt(i) >= "0" && s.charAt(i) <= "9") { num += s.charAt(i); i++; }
        i--;
        out.push(num);
      } else {
        buf += ch;
      }
    }
    if (buf.trim()) out.push(buf.trim());
    // 只有标点/符号的片段念不出来，也别让它把整句拼读拖进兜底
    return out.filter(function (s) { return /[\u4e00-\u9fffA-Za-z0-9]/.test(s); });
  }

  // 读音表只拉一次；拉不到就当没有内置读音，走设备嗓音
  function loadIndex() {
    if (idx) return Promise.resolve(idx);
    if (idxLoading) return idxLoading;
    if (!window.fetch) { idx = {}; return Promise.resolve(idx); }
    idxLoading = fetch("/audio/index.json", { cache: "force-cache" })
      .then(function (r) { return r.ok ? r.json() : {}; })
      .then(function (j) { idx = j && typeof j === "object" ? j : {}; return idx; })
      .catch(function () { idx = {}; return idx; });
    return idxLoading;
  }

  function clipURL(text) {
    if (!idx) return null;
    var f = idx[text];
    return f ? "/audio/" + f : null;
  }

  // 整句 → 片段 → 都凑不齐就返回 null
  function planFor(text) {
    var t = normText(text);
    if (!t) return null;
    var whole = clipURL(t);
    if (whole) return [whole];
    var fs = fragText(t);
    if (!fs.length) return null;
    var out = [];
    for (var i = 0; i < fs.length; i++) {
      var u = clipURL(fs[i]);
      if (!u) return null;
      out.push(u);
    }
    return out;
  }

  function decodeClip(url) {
    if (decoded[url]) return decoded[url];
    var c = AC();
    if (!c) return Promise.resolve(null);
    decoded[url] = fetch(url)
      .then(function (r) { if (!r.ok) throw new Error("404"); return r.arrayBuffer(); })
      .then(function (b) { return c.decodeAudioData(b); })
      .catch(function () { return null; });
    return decoded[url];
  }

  function stopAudio() {
    for (var i = 0; i < sources.length; i++) {
      try { sources[i].stop(); } catch (e) {}
    }
    sources = [];
  }

  // parts: 一组句子（题干、选项）。全部能凑出读音才放，凑不齐返回 false 交给设备嗓音。
  function playParts(parts, done, fb) {
    if (!parts || !parts.length) return false;
    var my = genSeq;
    var plans = [], i;
    for (i = 0; i < parts.length; i++) {
      var p = planFor(parts[i]);
      if (!p) {
        if (fb && fb.length) { queue = fb.slice(); playNext(); return true; }
        return false;
      }
      plans.push(p);
    }
    var c = AC();
    if (!c) return false;
    // 上下文被浏览器挂起（还没手势 / 手势不被认）时，resume() 是异步的，
    // 得等它真的切到 running 再排播放，否则排进去的节点一声不出。
    var fire = function () {
      if (c.state !== "running") {
        pendingParts = parts.slice();
        if (api.onNeedTap) { try { api.onNeedTap(); } catch (e) {} }
        return;
      }
      Promise.all(plans.map(function (urls) {
        return Promise.all(urls.map(decodeClip));
      })).then(function (groups) {
        if (!speakOn || my !== genSeq) return; // 换题了/停播了，别播
        if (c.state !== "running") return;     // 中途又被挂了，等下一次手势
        var t = c.currentTime + 0.04, started = 0;
        groups.forEach(function (bufs, gi) {
          bufs.forEach(function (b, bi) {
            if (!b) return;
            var s = c.createBufferSource();
            s.buffer = b;
            s.connect(c.destination);
            s.start(t);
            sources.push(s);
            started++;
            t += b.duration + (bi === bufs.length - 1 ? 0 : 0.07);
          });
          if (gi < groups.length - 1) t += gi === 0 ? 0.32 : 0.14; // 题干与「请选择」之间留一口气
        });
        if (!started) return;
        clips++;
        lastClip = parts.join(" ");
        spokenText = parts.join("");
        spokenAt = Date.now();
        said++;
        played++;
        if (api.onUnlock) { try { api.onUnlock(); } catch (e) {} }
        var wait = (t - c.currentTime) * 1000;
        queueTimer = setTimeout(function () {
          queueTimer = null;
          stopAudio();
          done && done();
          playNext();
        }, Math.max(60, wait + 40));
      });
    };
    if (c.state === "running") { fire(); return true; }
    var fired = false;
    var once = function () { if (fired) return; fired = true; fire(); };
    try {
      var p = c.resume();
      if (p && p.then) { p.then(once, once); } else { setTimeout(once, 120); }
    } catch (e) { once(); }
    // resume 卡住不 resolve 时也别把孩子晾着：300ms 后再看一次状态
    setTimeout(once, 300);
    return true;
  }

  // 只在真实的用户手势里调用：恢复音频上下文 + 激活语音引擎
  function unlock() {
    gestured = true;
    var c = AC();
    if (c && c.state === "suspended") { try { c.resume(); } catch (e) {} }
    if (window.speechSynthesis && !voiced) {
      voiced = true;
      // Android/iOS 上必须先在手势里 speak 一次（静音的空句），
      // 否则后面的正式读题一律不出声
      try {
        var u = new SpeechSynthesisUtterance("。");
        u.volume = 0;
        u.lang = "zh-CN";
        window.speechSynthesis.speak(u);
      } catch (e) {}
    }
    // 手势一到：取消「被拦下」探测，把整题（题干 + 选项）从头补念一遍
    if (detectTimer) { clearTimeout(detectTimer); detectTimer = null; }
    if (pendingParts.length) {
      var parts = pendingParts.slice();
      var fb = pendingFb.slice();
      pendingParts = [];
      pendingFb = [];
      if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
      waitStart = 0;
      if (!playParts(parts, function () {}, fb)) {
        queue = fb.length ? fb : parts.slice();
        playNext();
      }
    }
  }

  function beep(freq, at, dur, type, vol, to) {
    if (!soundOn) return;
    var c = AC();
    if (!c) return;
    if (c.state === "suspended") { try { c.resume(); } catch (e) {} }
    played++;
    var t0 = c.currentTime + at;
    var o = c.createOscillator();
    var g = c.createGain();
    o.type = type || "sine";
    o.frequency.setValueAtTime(freq, t0);
    if (to) o.frequency.exponentialRampToValueAtTime(to, t0 + dur);
    g.gain.setValueAtTime(0.0001, t0);
    g.gain.exponentialRampToValueAtTime(vol || 0.1, t0 + 0.012);
    g.gain.exponentialRampToValueAtTime(0.0001, t0 + dur);
    o.connect(g);
    g.connect(c.destination);
    o.start(t0);
    o.stop(t0 + dur + 0.03);
  }

  function voiceCount() {
    try { return (window.speechSynthesis.getVoices() || []).length; } catch (e) { return 0; }
  }

  function zhVoice() {
    if (!window.speechSynthesis) return null;
    var vs = [];
    try { vs = window.speechSynthesis.getVoices() || []; } catch (e) { return null; }
    for (var i = 0; i < vs.length; i++) {
      if (/^zh/i.test(vs[i].lang || "")) {
        if (/xiaoxiao|ting|mei|female|女/i.test(vs[i].name || "")) return vs[i];
        if (!voice) voice = vs[i];
      }
    }
    return voice;
  }

  // 设备嗓音。语音包还没加载好（刚开页面常见）时按 400ms 退避重试，
  // 最多等 1.2 秒，之后用系统默认嗓音硬念。
  function speakText(text, done) {
    if (!speakOn || !text) { done && done(); return; }
    var sp = window.speechSynthesis;
    if (!sp || !window.SpeechSynthesisUtterance) return;
    var v = zhVoice();
    if (!v) {
      if (!waitStart) waitStart = Date.now();
      if (Date.now() - waitStart < 1200) {
        if (queueTimer) clearTimeout(queueTimer);
        queueTimer = setTimeout(function () { speakText(text, done); }, 400);
        return;
      }
      // 等了 1.2 秒仍然一个声音都没有 = 这台设备没装语音合成引擎
      // （国产平板常见：设置里没有「文字转语音」服务）。这时候再 speak 也是
      // 静默空转，说「点一下屏幕」只会误导人，直接如实告诉家长。
      if (voiceCount() === 0) {
        if (!noVoiceNotified) {
          noVoiceNotified = true;
          if (api.onNoVoice) { try { api.onNoVoice(); } catch (e) {} }
        }
        pendingParts = [];
        done && done();
        return;
      }
    } else {
      waitStart = 0;
    }
    var ok = false;
    try {
      if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
      var u = new SpeechSynthesisUtterance(String(text));
      u.lang = "zh-CN";
      u.rate = 0.92;
      u.pitch = 1.05;
      u.volume = 1;
      if (v) u.voice = v;
      u.onend = function () { done && done(); };
      u.onerror = function () { done && done(); };
      sp.speak(u);
      if (api.onUnlock) { try { api.onUnlock(); } catch (e) {} }
      said++;
      spokenText = String(text);
      spokenAt = Date.now();
      ok = true;
    } catch (e) { done && done(); return; }
    // 自动播放探测：还没有手势时，0.8 秒后看引擎是不是真的在说话；
    // 没在说 = 被浏览器拦了，通知页面提示孩子点一下。手势一来立刻取消探测。
    if (ok && !gestured && !detectTimer) {
      detectTimer = setTimeout(function () {
        detectTimer = null;
        if (gestured) return;
        var s = window.speechSynthesis;
        if (s && (s.speaking || s.pending)) {
          // 真的念出来了：不用再等手势，别在孩子点选项时又插播一遍
          pendingParts = [];
          return;
        }
        queue.length = 0;
        if (api.onNeedTap) { try { api.onNeedTap(); } catch (e) {} }
      }, 800);
    }
  }

  function playNext() {
    if (!speakOn || !queue.length) return;
    var text = queue.shift();
    if (playParts([text], function () {})) return;
    speakText(text, function () { playNext(); });
  }

  // 念一整道题：题干 →「请选择：」→ 每个选项（分段放，段间留气口）
  function ask(prompt, options) {
    if (!speakOn) return;
    var parts = [], tts = [];
    var p = prompt && String(prompt).trim() ? String(prompt).trim() : "";
    var opts = (options || []).map(function (o) { return String(o).trim(); })
      .filter(function (o) { return o !== ""; });
    if (p) { parts.push(p); tts.push(p); }
    if (opts.length) {
      parts.push("请选择：");
      for (var i = 0; i < opts.length; i++) parts.push(opts[i]);
      tts.push("请选择：" + opts.join("、"));
    }
    if (!parts.length) return;
    queue = [];
    pendingParts = parts.slice();
    pendingFb = tts.slice();
    waitStart = 0;
    if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
    stopAudio();
    genSeq++;
    var my = genSeq, started = false, fallback = null;
    var go = function () {
      if (started || my !== genSeq) return;
      started = true;
      if (!playParts(parts, function () {}, tts)) {
        queue = tts.slice();   // 内置读音凑不齐：退回设备嗓音
        playNext();
      }
    };
    if (idx) { go(); return; }
    // 表 1.5 秒还没回来（离线首屏极慢）就先用设备嗓音顶着，别干等
    fallback = setTimeout(function () { fallback = null; go(); }, 1500);
    loadIndex().then(function () {
      if (fallback) { clearTimeout(fallback); fallback = null; }
      go();
    });
  }

  function say(text, force) {
    if (!speakOn || !text) return;
    text = String(text);
    if (!gestured) { pendingParts = [text]; return; }  // 还没有手势：先存着，碰屏幕立刻补念
    if (!force && text === spokenText && Date.now() - spokenAt < 1500) return;
    genSeq++;
    queue = [text];
    playNext();
  }

  function stopSpeak() {
    genSeq++;
    queue.length = 0;
    pendingParts = [];
    pendingFb = [];
    if (detectTimer) { clearTimeout(detectTimer); detectTimer = null; }
    if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
    stopAudio();
    try { if (window.speechSynthesis) window.speechSynthesis.cancel(); } catch (e) {}
  }

  api.init = function (cfg) {
    cfg = cfg || {};
    soundOn = cfg.sound !== false;
    speakOn = cfg.speak !== false;
    loadIndex();
    ["pointerdown", "touchstart", "keydown", "click"].forEach(function (ev) {
      document.addEventListener(ev, unlock, { passive: true });
    });
    // 家长端点「试听」时这次调用本身就发生在点击里，可以直接激活
    try {
      if (navigator.userActivation && navigator.userActivation.isActive) unlock();
    } catch (e) {}
    if (window.speechSynthesis && window.speechSynthesis.getVoices) {
      try { window.speechSynthesis.getVoices(); } catch (e) {}
      window.speechSynthesis.onvoiceschanged = function () {
        voice = null;
        zhVoice();
        if (voiceCount() > 0) noVoiceNotified = false;
      };
    }
  };
  api.set = function (cfg) {
    cfg = cfg || {};
    if ("sound" in cfg) soundOn = cfg.sound !== false;
    if ("speak" in cfg) { speakOn = cfg.speak !== false; if (!speakOn) stopSpeak(); }
  };
  api.tap = function () { beep(880, 0.005, 0.05, "triangle", 0.06); };
  api.right = function () { beep(784, 0.005, 0.09, "sine", 0.14); beep(1175, 0.1, 0.14, "sine", 0.13); };
  api.wrong = function () { beep(196, 0.005, 0.12, "square", 0.07, 150); beep(165, 0.15, 0.16, "square", 0.06, 118); };
  api.done = function () {
    var ns = [523, 659, 784, 1047];
    for (var i = 0; i < ns.length; i++) beep(ns[i], 0.02 + i * 0.1, 0.13, "sine", 0.13);
  };
  api.ask = ask;
  api.say = say;
  api.stop = stopSpeak;
  api.unlock = unlock;
  // 孩子点 🔊 / 家长试听：本身是手势，强制重念（题干 + 选项）
  api.again = function (prompt, options) {
    unlock();
    ask(prompt, options);
  };
  // 给排查用：控制台敲 QGSound.state() 能看到开关、有没有手势、念了几句、读音表几条
  api.state = function () {
    return {
      sound: soundOn, speak: speakOn, played: played, said: said, clips: clips,
      ctx: ctx ? ctx.state : "none", gestured: gestured,
      queue: queue.slice(0, 3),
      pending: pendingParts.slice(0, 2),
      voices: (window.speechSynthesis ? (window.speechSynthesis.getVoices() || []).length : -1),
      zh: (window.speechSynthesis ? (window.speechSynthesis.getVoices() || []).filter(function (v) { return /^zh/i.test(v.lang || ""); }).length : -1),
      audioIdx: idx ? Object.keys(idx).length : -1,
      lastClip: lastClip,
      noVoice: noVoiceNotified,
      speaking: !!(window.speechSynthesis && window.speechSynthesis.speaking)
    };
  };
  // 页面里赋值：被浏览器拦下时提示「点一下」/ 手势后要重画界面时用
  api.onNeedTap = null;
  api.onUnlock = null;
  api.isGestured = function () { return gestured; };
  window.QGSound = api;
})();
