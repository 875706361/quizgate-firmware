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
        // 个数多时按 3~4 列排版成方阵，别出现 7+2 这种歪歪扭扭的两行
        const grpN = (inner, n) => {
          const cols = n <= 5 ? n : n <= 9 ? 3 : 4;
          return `<span class="scn-grp${n > 5 ? " grid" : ""}" style="--cols:${cols}">${inner}</span>`;
        };
        const grp = inner => grpN(inner, a + b);
        // 个数多的时候横排会挤成两行、符号位置乱掉，改成竖式：
        //    [9 个]     [15 个]
        //      +          −6
        //    [9 个]       =
        //      =          ?
        const many = a + b > 10;
        if (o === "-" || o === "−") {
          const kept = grpN(items(g, a - b, 0) + items(g, b, (a - b) * 70, " gone"), a);
          body = many
            ? `<div class="scn-rows"><div class="scn-line">${kept}</div>` +
              `<div class="scn-line down">${op("−")}${op(String(b))}${op("=")}${q()}</div></div>`
            : `<div class="scn-line">${kept}${op("−")}${op(String(b))}${op("=")}${q()}</div>`;
        } else if (o === "×" || o === "x") {
          dense = a * b > 24;
          let boxes = "";
          for (let i = 0; i < b; i++) {
            boxes += `<span class="scn-box" style="--d:${i * 160}ms">${items(g, a, 0)}</span>`;
          }
          body = `<div class="scn-grid">${boxes}</div><div class="scn-line down">${op("×")}${op(String(b))}${op("=")}${q()}</div>`;
        } else {
          const g2 = (s.glyph2 || g).slice(0, 4);
          const l = grpN(items(g, a, 0), a), r = grpN(items(g2, b, a * 70), b);
          body = many
            ? `<div class="scn-rows"><div class="scn-line">${l}${op("+")}${r}</div>` +
              `<div class="scn-line down">${op("=")}${q()}</div></div>`
            : `<div class="scn-line">${l}${op("+")}${r}${op("=")}${q()}</div>`;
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
        if (per * groups > 24) {
          // 元素太多会把卡片顶到屏幕外：只画一个代表 + 文字说明，算式照旧
          body = `<div class="scn-hero"><span class="scn-big">${esc(g)}</span></div>` +
            `<div class="scn-cap">${esc(s.caption || ("每份 " + per + " 个，共 " + groups + " 份"))}</div>` +
            `<div class="scn-line down">${op("×")}${op(String(groups))}${op("=")}${q()}</div>`;
          break;
        }
        let boxes = "";
        for (let i = 0; i < groups; i++) {
          boxes += `<span class="scn-box" style="--d:${i * 170}ms">${items(g, per, 0)}</span>`;
        }
        body = `<div class="scn-grid">${boxes}</div><div class="scn-line down">${op("×")}${op(String(groups))}${op("=")}${q()}</div>`;
        break;
      }
      case "split": {
        const total = clamp(s.a, 2, 24), parts = clamp(s.b, 2, 8);
        dense = total > 12;
        let boxes = "";
        for (let i = 0; i < parts; i++) {
          boxes += `<span class="scn-box empty" style="--d:${i * 170}ms">${q()}</span>`;
        }
        // 数目大时不再把 36 个果子全画出来（会把选项挤出屏幕），只写总数 + 分几份
        const head = total > 12
          ? `<div class="scn-line"><span class="scn-num">${total} 个 ${esc(g)}</span></div>`
          : `<div class="scn-line">${items(g, total, 0)}</div>`;
        body = head +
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
        // 左右两组一定要分开摆，并各自带「左 / 右」标签：
        // 以前两组上下叠着放，孩子根本看不出哪组是左边
        const l = clamp(s.a, 1, 12), r = clamp(s.b, 1, 12);
        dense = l + r > 10;
        const g2 = (s.glyph2 || "🐟").slice(0, 4);
        body = `<div class="scn-cmp">` +
          `<div class="scn-side"><i class="scn-side-lbl">左边</i><div class="scn-line">${items(g, l, 0)}</div></div>` +
          `<div class="scn-side"><i class="scn-side-lbl">右边</i><div class="scn-line">${items(g2, r, 200)}</div></div>` +
          `</div>`;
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
