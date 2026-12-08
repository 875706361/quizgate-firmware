/* 孩子端音效 + 读题
 * 音效全部用 WebAudio 现场合成（不加载任何音频文件），离线可用、零体积；
 * 读题用设备自带的中文语音（speechSynthesis），没装语音包就静默跳过。
 * 家长端设置里可以分别关掉「提示音」和「读题」。
 */
(function () {
  var ctx = null;
  var soundOn = true;
  var speakOn = true;
  var unlocked = false;
  var pending = "";
  var voice = null;
  var played = 0;   // 真正响过的音符数（排查「到底有没有声」用）
  var said = 0;     // 真正念过的句子数

  function AC() {
    if (ctx) return ctx;
    var C = window.AudioContext || window.webkitAudioContext;
    if (!C) return null;
    try { ctx = new C(); } catch (e) { return null; }
    return ctx;
  }

  // 浏览器要求先有一次触摸/点击，才允许出声
  function unlock() {
    var c = AC();
    if (c && c.state === "suspended") { try { c.resume(); } catch (e) {} }
    if (!unlocked) {
      unlocked = true;
      if (pending) { var t = pending; pending = ""; say(t); }
    }
  }

  function beep(freq, at, dur, type, vol, to) {
    if (!soundOn) return;
    var c = AC();
    if (!c) return;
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

  function pickVoice() {
    if (!window.speechSynthesis) return null;
    var vs = window.speechSynthesis.getVoices() || [];
    for (var i = 0; i < vs.length; i++) {
      if (/^zh/i.test(vs[i].lang || "")) {
        if (/xiaoxiao|ting|mei|female|女/i.test(vs[i].name || "")) return vs[i];
        if (!voice) voice = vs[i];
      }
    }
    return voice;
  }

  function say(text) {
    if (!speakOn || !text) return;
    if (!window.speechSynthesis || !window.SpeechSynthesisUtterance) return;
    if (!unlocked) { pending = text; return; }
    try {
      window.speechSynthesis.cancel();
      var u = new SpeechSynthesisUtterance(String(text));
      u.lang = "zh-CN";
      u.rate = 0.92;
      u.pitch = 1.05;
      u.volume = 1;
      var v = pickVoice();
      if (v) u.voice = v;
      window.speechSynthesis.speak(u);
      said++;
    } catch (e) {}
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
      unlock();
      document.addEventListener("pointerdown", unlock, { passive: true });
      document.addEventListener("touchstart", unlock, { passive: true });
      if (window.speechSynthesis && window.speechSynthesis.getVoices) {
        try { window.speechSynthesis.getVoices(); } catch (e) {}
        window.speechSynthesis.onvoiceschanged = function () { voice = null; pickVoice(); };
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
    // 给排查用：家长端控制台敲 QGSound.state() 能看到当前开关和响了几次
    state: function () {
      return { sound: soundOn, speak: speakOn, played: played, said: said, ctx: ctx ? ctx.state : "none" };
    }
  };
})();
