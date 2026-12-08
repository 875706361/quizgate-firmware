/* 题目小动画：纯 HTML + CSS，向量/emoji 绘制，不依赖图片和网络。
   题库里 scene 字段描述怎么画，孩子端离线也能动起来。
   kind: sum | count | groups | split | shapes | pattern | compare | icon */
(function () {
  const esc = (s = "") => String(s).replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const clamp = (n, lo, hi) => Math.max(lo, Math.min(hi, isFinite(n) ? Math.round(n) : lo));

  function items(glyph, n, from, extra) {
    let h = "";
    for (let i = 0; i < n; i++) {
      h += `<span class="scn-it${extra || ""}" style="--d:${from + i * 70}ms">${esc(glyph)}</span>`;
    }
    return h;
  }
  function op(txt) { return `<span class="scn-op">${esc(txt)}</span>`; }
  function q() { return `<span class="scn-q">?</span>`; }

  function render(s, opt) {
    if (!s || !s.kind) return "";
    const small = opt && opt.small ? " sm" : "";
    const g = (s.glyph || "🍎").slice(0, 4);
    let body = "";
    let dense = false;

    switch (s.kind) {
      case "sum": {
        const a = clamp(s.a, 1, 20), b = clamp(s.b, 1, 20), o = s.op || "+";
        dense = a + b > 14;
        if (o === "-" || o === "−") {
          // 前 a-b 个留着，后面 b 个一个个「拿走」
          body = `<div class="scn-line">${items(g, a - b, 0)}` +
            items(g, b, (a - b) * 70, " gone") +
            `${op("−")}${op(String(b))}${op("=")}${q()}</div>`;
        } else if (o === "×" || o === "x") {
          dense = a * b > 24;
          let boxes = "";
          for (let i = 0; i < b; i++) {
            boxes += `<span class="scn-box" style="--d:${i * 160}ms">${items(g, a, 0)}</span>`;
          }
          body = `<div class="scn-grid">${boxes}</div><div class="scn-line down">${op("×")}${op(String(b))}${op("=")}${q()}</div>`;
        } else {
          const g2 = (s.glyph2 || g).slice(0, 4);
          body = `<div class="scn-line">${items(g, a, 0)}${op("+")}${items(g2, b, a * 70)}${op("=")}${q()}</div>`;
        }
        break;
      }
      case "count": {
        const n = clamp(s.a, 1, 20);
        dense = n > 12;
        let h = "";
        for (let i = 0; i < n; i++) {
          h += `<span class="scn-cell" style="--d:${i * 90}ms"><b>${esc(g)}</b><i>${i + 1}</i></span>`;
        }
        body = `<div class="scn-cells">${h}</div>`;
        break;
      }
      case "groups": {
        const per = clamp(s.per || s.a, 1, 12), groups = clamp(s.groups || s.b, 1, 8);
        dense = per * groups > 24;
        let boxes = "";
        for (let i = 0; i < groups; i++) {
          boxes += `<span class="scn-box" style="--d:${i * 170}ms">${items(g, per, 0)}</span>`;
        }
        body = `<div class="scn-grid">${boxes}</div><div class="scn-line down">${op("×")}${op(String(groups))}${op("=")}${q()}</div>`;
        break;
      }
      case "split": {
        const total = clamp(s.a, 2, 24), parts = clamp(s.b, 2, 8);
        dense = total > 14;
        let boxes = "";
        for (let i = 0; i < parts; i++) {
          boxes += `<span class="scn-box empty" style="--d:${i * 170}ms">${q()}</span>`;
        }
        body = `<div class="scn-line">${items(g, total, 0)}</div>` +
          `<div class="scn-line down">${op("÷")}${op(String(parts))}${op("=")}${q()}</div>` +
          `<div class="scn-grid">${boxes}</div>`;
        break;
      }
      case "shapes": {
        const list = (s.glyphs || ["○", "△", "□"]).slice(0, 6);
        let h = "";
        list.forEach((x, i) => { h += `<span class="scn-shape" style="--d:${i * 320}ms">${esc(x)}</span>`; });
        body = `<div class="scn-shapes">${h}</div>`;
        break;
      }
      case "pattern": {
        const list = (s.glyphs || ["🔴", "🔵"]).slice(0, 10);
        let h = "";
        list.forEach((x, i) => { h += `<span class="scn-tile" style="--d:${i * 90}ms">${esc(x)}</span>`; });
        h += `<span class="scn-tile ask">?</span>`;
        body = `<div class="scn-pattern">${h}</div>`;
        break;
      }
      case "compare": {
        const l = clamp(s.a, 1, 12), r = clamp(s.b, 1, 12);
        dense = l + r > 14;
        const g2 = (s.glyph2 || "🐟").slice(0, 4);
        body = `<div class="scn-cmp"><div class="scn-line">${items(g, l, 0)}</div>` +
          `<div class="scn-line">${items(g2, r, 200)}</div></div>`;
        break;
      }
      case "icon":
      default: {
        const glyphs = (s.glyphs && s.glyphs.length) ? s.glyphs.slice(0, 3) : [g];
        body = `<div class="scn-hero">` +
          glyphs.map((x, i) => `<span class="scn-big" style="--d:${i * 260}ms">${esc(x)}</span>`).join("") +
          `</div>` + (s.caption ? `<div class="scn-cap">${esc(s.caption)}</div>` : "");
        break;
      }
    }
    return `<div class="scn scn-${esc(s.kind)}${small}${dense ? " dense" : ""}">${body}</div>`;
  }

  window.QGScene = { render: render };
})();
