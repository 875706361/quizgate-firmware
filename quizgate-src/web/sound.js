/* 孩子端音效 + 读题（题干 + 选项）
 *
 * 音效全部用 WebAudio 现场合成（不加载任何音频文件），离线可用、零体积。
 * 读题用设备自带的中文语音（speechSynthesis），没装语音包就静默跳过。
 * 家长端设置里可以分别关掉「提示音」和「读题」。
 *
 * 打开答题页就直接念（题干 → 请选择：4、5、6），不等孩子点屏幕。
 * 但手机浏览器普遍禁止「无手势自动出声」，这时 speak() 不报错也不出声，
 * 所以念完第一句后回查 speechSynthesis.speaking：还是 false 就通过
 * onNeedTap 回调让页面显示「点一下就开始读题」，孩子一碰屏幕立刻补念。
 */
(function () {
  var ctx = null;
  var soundOn = true;
  var speakOn = true;
  var gestured = false;   // 真实用户手势发生过没有
  var voiced = false;     // 语音引擎是否已在手势里激活过
  var queue = [];         // 待念的句子（题干 → 选项）
  var pendingParts = [];  // 被浏览器拦下、等手势后从头补念的整题（题干 → 选项）
  var voice = null;
  var played = 0;         // 真正响过的音符数（排查「到底有没有声」用）
  var said = 0;           // 真正念过的句子数
  var waitStart = 0;      // 开始等语音包的时刻
  var queueTimer = null;  // 等语音包/补念的定时器（只允许一条，避免重复念）
  var spokenText = "";    // 刚念过的句子
  var spokenAt = 0;
  var detectTimer = null;  // 自动播放探测定时器
  var noVoiceNotified = false; // 已经提示过「这台设备没有语音引擎」

  var api = {};

  function AC() {
    if (ctx) return ctx;
    var C = window.AudioContext || window.webkitAudioContext;
    if (!C) return null;
    try { ctx = new C(); } catch (e) { return null; }
    return ctx;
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
      queue = pendingParts.slice();
      pendingParts = [];
      if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
      waitStart = 0;
      playNext();
    }
    if (api.onUnlock) { try { api.onUnlock(); } catch (e) {} }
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

  // 真正发声。语音包还没加载好（刚开页面常见）时按 400ms 退避重试，
  // 最多等 2.5 秒，之后用系统默认嗓音硬念，不然后面就永远没声了。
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
      said++;
      spokenText = String(text);
      spokenAt = Date.now();
      ok = true;
    } catch (e) { done && done(); return; }
    // 自动播放探测：还没有手势时，1.2 秒后看引擎是不是真的在说话；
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
    speakText(text, function () { playNext(); });
  }

  // 念一整道题：题干 →「请选择：4、5、6」
  function ask(prompt, options) {
    if (!speakOn) return;
    if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) return;
    var parts = [];
    if (prompt && String(prompt).trim()) parts.push(String(prompt).trim());
    var opts = (options || []).map(function (o) { return String(o).trim(); })
      .filter(function (o) { return o !== ""; });
    if (opts.length) parts.push("请选择：" + opts.join("、"));
    if (!parts.length) return;
    queue = parts.slice();
    pendingParts = parts.slice();
    waitStart = 0;
    if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
    playNext();
  }

  function say(text, force) {
    if (!speakOn || !text) return;
    if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) return;
    text = String(text);
    if (!gestured) { pendingParts = [text]; return; }  // 还没有手势：先存着，碰屏幕立刻补念
    if (!force && text === spokenText && Date.now() - spokenAt < 1500) return;
    queue = [text];
    playNext();
  }

  function stopSpeak() {
    queue.length = 0;
    pendingParts = [];
    if (detectTimer) { clearTimeout(detectTimer); detectTimer = null; }
    try { if (window.speechSynthesis) window.speechSynthesis.cancel(); } catch (e) {}
  }

  api.init = function (cfg) {
    cfg = cfg || {};
    soundOn = cfg.sound !== false;
    speakOn = cfg.speak !== false;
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
  // 给排查用：控制台敲 QGSound.state() 能看到开关、有没有手势、念了几句
  api.state = function () {
    return {
      sound: soundOn, speak: speakOn, played: played, said: said,
      ctx: ctx ? ctx.state : "none", gestured: gestured,
      queue: queue.slice(0, 3),
      pending: pendingParts.slice(0, 2),
      voices: (window.speechSynthesis ? (window.speechSynthesis.getVoices() || []).length : -1),
      zh: (window.speechSynthesis ? (window.speechSynthesis.getVoices() || []).filter(function (v) { return /^zh/i.test(v.lang || ""); }).length : -1),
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
