/* 孩子端音效 + 读题
 * 音效全部用 WebAudio 现场合成（不加载任何音频文件），离线可用、零体积；
 * 读题用设备自带的中文语音（speechSynthesis），没装语音包就静默跳过。
 * 家长端设置里可以分别关掉「提示音」和「读题」。
 *
 * 手机浏览器的规矩：页面被系统「登录网络」窗口自动打开时没有用户手势，
 * 这时 AudioContext 是 suspended、speechSynthesis.speak() 会被静默吞掉
 * （既不报错也不出声）。所以这里必须等孩子第一次碰屏幕再出声，
 * 并把要念的那句先存起来，一次手势后补念。
 */
(function () {
  var ctx = null;
  var soundOn = true;
  var speakOn = true;
  var gestured = false;   // 真正的用户手势（触摸/点击）发生过没有
  var voiced = false;     // 语音引擎是否已被手势激活
  var pending = "";       // 手势前就该念、但被浏览器拦下的句子
  var voice = null;
  var played = 0;         // 真正响过的音符数（排查「到底有没有声」用）
  var said = 0;           // 真正念过的句子数
  var waitStart = 0;      // 开始等语音包的时刻
  var queueTimer = null;  // 等语音包的重试定时器（只允许一条，避免同一句念好几遍）
  var spokenText = "";    // 刚念过的句子
  var spokenAt = 0;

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
    if (pending) {
      var t = pending;
      pending = "";
      speakNow(t);
    }
  }

  function beep(freq, at, dur, type, vol, to) {
    if (!soundOn) return;
    var c = AC();
    if (!c) return;
    if (c.state === "suspended" && gestured) { try { c.resume(); } catch (e) {} }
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

  // 真正发声。语音包还没加载好（刚开页面常见）时按 400ms 退避重试几次，
  // 不然后面就永远没声了。
  function speakNow(text, force) {
    if (!speakOn || !text) return;
    if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) return;
    if (queueTimer) { clearTimeout(queueTimer); queueTimer = null; }
    // 同一句刚念过就别再来一遍（手势解锁和 1 秒心跳可能同时触发）
    if (!force && text === spokenText && Date.now() - spokenAt < 1500) return;
    var sp = window.speechSynthesis;
    var v = zhVoice();
    if (!v) {
      // 语音包刚打开页面时常常还没加载完，等最多 2.5 秒再硬念（用系统默认嗓音）
      if (!waitStart) waitStart = Date.now();
      if (Date.now() - waitStart < 2500) {
        queueTimer = setTimeout(function () { speakNow(text, force); }, 500);
        return;
      }
    } else {
      waitStart = 0;
    }
    try {
      sp.cancel();
      var u = new SpeechSynthesisUtterance(String(text));
      u.lang = "zh-CN";
      u.rate = 0.92;
      u.pitch = 1.05;
      u.volume = 1;
      if (v) u.voice = v;
      sp.speak(u);
      spokenText = text;
      spokenAt = Date.now();
      said++;
    } catch (e) {}
  }

  function say(text, force) {
    if (!speakOn || !text) return;
    if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) return;
    text = String(text);
    if (!gestured) { pending = text; return; }   // 还没有手势：先存着，第一次碰屏幕立刻补念
    speakNow(text, force);
  }

  function stopSpeak() {
    pending = "";
    try { if (window.speechSynthesis) window.speechSynthesis.cancel(); } catch (e) {}
  }

  window.QGSound = {
    init: function (cfg) {
      cfg = cfg || {};
      soundOn = cfg.sound !== false;
      speakOn = cfg.speak !== false;
      ["pointerdown", "touchstart", "keydown", "click"].forEach(function (ev) {
        document.addEventListener(ev, unlock, { passive: true });
      });
      // 在家长端点「试听」时，这次调用本身就发生在点击里，
      // 属于用户手势，可以直接激活（孩子端页面自动打开时没有手势，只能等孩子碰屏幕）
      try {
        if (navigator.userActivation && navigator.userActivation.isActive) unlock();
      } catch (e) {}
      if (window.speechSynthesis && window.speechSynthesis.getVoices) {
        try { window.speechSynthesis.getVoices(); } catch (e) {}
        window.speechSynthesis.onvoiceschanged = function () { voice = null; zhVoice(); };
      }
    },
    set: function (cfg) {
      cfg = cfg || {};
      if ("sound" in cfg) soundOn = cfg.sound !== false;
      if ("speak" in cfg) { speakOn = cfg.speak !== false; if (!speakOn) stopSpeak(); }
    },
    tap: function () { beep(880, 0.005, 0.05, "triangle", 0.06); },
    right: function () { beep(784, 0.005, 0.09, "sine", 0.14); beep(1175, 0.1, 0.14, "sine", 0.13); },
    wrong: function () { beep(196, 0.005, 0.12, "square", 0.07, 150); beep(165, 0.15, 0.16, "square", 0.06, 118); },
    done: function () {
      var ns = [523, 659, 784, 1047];
      for (var i = 0; i < ns.length; i++) beep(ns[i], 0.02 + i * 0.1, 0.13, "sine", 0.13);
    },
    say: say,
    stop: stopSpeak,
    // 家长端「试听」按钮：这次点击本身就是手势，直接激活
    unlock: unlock,
    // 手动「再念一遍」（孩子点 🔊 按钮时用，本身是手势）
    again: function (text) { unlock(); say(text, true); },
    // 给排查用：控制台敲 QGSound.state() 能看到开关、有没有手势、念了几句
    state: function () {
      return {
        sound: soundOn, speak: speakOn, played: played, said: said,
        ctx: ctx ? ctx.state : "none", gestured: gestured,
        pending: pending ? pending.slice(0, 12) : "",
        voices: (window.speechSynthesis ? (window.speechSynthesis.getVoices() || []).length : -1),
        speaking: !!(window.speechSynthesis && window.speechSynthesis.speaking)
      };
    }
  };
})();
