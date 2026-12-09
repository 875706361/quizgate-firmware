#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""给在线题库补上 scene（题目小动画）字段。

孩子端只认 scene 描述，用纯 CSS 画出来，不需要图片、离线也能动。
规则：职业题继续用照片（visual 是 /img/...），其余题一律补 scene。

用法：
    python3 tools/add_bank_scenes.py bank.json bank_new.json [版本号]
"""
import json
import re
import sys

# 题干关键词 -> 动画主角 emoji（先匹配先得，长的放前面）
GLYPHS = [
    # 顺序 = 优先级，别把「出门」判成「门」这种低级错
    ("小红帽", "👧"), ("小鸟", "🐦"), ("鱼", "🐟"), ("橘子", "🍊"), ("苹果", "🍎"), ("糖", "🍬"),
    ("鸡蛋", "🥚"), ("杯子", "🥛"), ("包子", "🥟"), ("文具盒", "✏️"),
    ("同学", "🧒"), ("小朋友", "🧒"), ("男生", "🧒"), ("女生", "👧"), ("页", "📄"),
    ("盘", "🍽️"), ("书本", "📕"), ("书", "📚"), ("书架", "📚"), ("绘本", "📚"),
    ("雨伞", "☂️"), ("下雨", "☂️"), ("雨衣", "🧥"), ("冬天", "🧥"),
    ("过马路", "🚸"), ("走马路", "🚸"), ("斑马线", "🚸"),
    ("门", "🚪"),
    # 生活题
    ("红灯", "🚦"), ("斑马线", "🚸"), ("饭前", "🧼"), ("洗手", "🧼"), ("牙刷", "🪥"),
    ("刷牙", "🪥"), ("雨伞", "☂️"), ("下雨", "☂️"), ("打雷", "⛈️"), ("水果", "🍎"),
    ("插座", "🔌"), ("触电", "🔌"), ("陌生", "🙅"), ("敲门", "🚪"), ("睡觉", "🛏️"),
    ("着火", "🔥"), ("消防", "🧯"), ("指甲", "✂️"), ("冬天", "🧥"), ("垃圾", "🗑️"),
    ("汤", "🧻"), ("喷嚏", "🤧"), ("走散", "🏬"), ("水壶", "🫖"), ("开水", "🫖"),
    ("绘本", "📚"), ("书架", "📚"),
]

DEFAULT_GLYPH = "🍎"

# 形状题用文字选项时，按正确答案选实物图标
WORD_GLYPH = {
    "盘子": "🍽️", "书本": "📕", "门": "🚪", "皮球": "⚽", "钟表": "🕐",
    "西瓜": "🍉", "轮子": "🛞", "窗户": "🪟", "桌子": "🪑", "鸡蛋": "🥚",
}


def glyph_for(prompt):
    for k, g in GLYPHS:
        if k in prompt:
            return g
    return DEFAULT_GLYPH


def nums(text):
    return [int(x) for x in re.findall(r"\d+", text)]


def vis_count(visual):
    """'🍎🍎🍎' -> (3, '🍎')；用于题干里没有数字、但 visual 里画了数量的题。"""
    v = (visual or "").strip()
    if not v:
        return 0, ""
    first = v[0]
    return v.count(first), first


def scene_for(q):
    """返回 scene 字典；解析不出数字的题退化成 icon（也一定有动画）。"""
    typ = q.get("type", "")
    prompt = q.get("prompt", "")
    g = glyph_for(prompt)
    n = nums(prompt)

    if typ == "life":
        return {"kind": "icon", "glyph": g}

    if typ == "shape":
        # 选项是「盘子/书本/门」这类词时，画抽象图形会把孩子带偏（图形和词对不上），
        # 直接给出正确答案对应的实物图标当插图，等于「看图选词」
        opts = q.get("options") or []
        if opts and all(not any(ch in o for ch in "○△□★●■▲") for o in opts):
            sg = WORD_GLYPH.get(q.get("answer", ""), "🧩")
            return {"kind": "icon", "glyph": sg, "caption": "看看哪个是圆的"}
        return {"kind": "shapes", "glyphs": ["○", "△", "□", "★"]}

    if typ == "pattern":
        toks = [t for t in (q.get("visual") or "").split() if t and t != "?"]
        if len(toks) >= 2:
            return {"kind": "pattern", "glyphs": toks[:8]}
        opts = q.get("options") or []
        if len(opts) >= 2:
            return {"kind": "pattern", "glyphs": [opts[0], opts[1], opts[0], opts[1]]}
        return {"kind": "icon", "glyph": g}

    if typ == "seq":
        vd = nums(q.get("visual") or "") or n
        if len(vd) >= 2:
            return {"kind": "pattern", "glyphs": [str(x) for x in vd[:4]]}
        return {"kind": "icon", "glyph": "🔢"}

    if typ == "cmp2":
        vd = nums(q.get("visual") or "") or n
        if len(vd) >= 2:
            return {"kind": "icon", "glyphs": [str(vd[0]), str(vd[1])], "caption": "比一比哪个数%s" % ("小" if "小" in prompt else "大")}
        return {"kind": "icon", "glyph": "🔢"}

    if typ in ("add", "add20"):
        if len(n) >= 2:
            return {"kind": "sum", "op": "+", "a": n[0], "b": n[1], "glyph": g}
        return {"kind": "icon", "glyph": "➕"}

    if typ == "sub":
        if len(n) >= 2:
            return {"kind": "sum", "op": "-", "a": n[0], "b": n[1], "glyph": g}
        return {"kind": "icon", "glyph": "➖"}

    if typ == "mul":
        if len(n) >= 2:
            per, groups = n[0], n[1]
            # 元素太多会把卡片撑爆，退化成「主角 + 一句说明」，仍然有动画
            if per * groups > 24:
                return {"kind": "icon", "glyph": g, "caption": f"每份 {per} 个，一共 {groups} 份"}
            return {"kind": "groups", "per": per, "groups": groups, "glyph": g}
        return {"kind": "icon", "glyph": "✖️"}

    if typ in ("div", "word"):
        if len(n) >= 2:
            a, b = n[0], n[1]
            if typ == "div" or "平均分" in prompt or "分成" in prompt or "每天" in prompt:
                return {"kind": "split", "a": a, "b": b, "glyph": g}
            if "剩" in prompt or "吃掉" in prompt or "用掉" in prompt:
                return {"kind": "sum", "op": "-", "a": a, "b": b, "glyph": g}
            if "买" in prompt and "个" in prompt:
                return {"kind": "groups", "per": a, "groups": b, "glyph": g}
            return {"kind": "sum", "op": "+", "a": a, "b": b, "glyph": g}
        return {"kind": "icon", "glyph": "📖"}

    if typ == "count":
        c, cg = vis_count(q.get("visual"))
        if c:
            return {"kind": "count", "a": c, "glyph": cg}
        if n:
            return {"kind": "count", "a": n[-1], "glyph": g}
        return {"kind": "icon", "glyph": g}

    if typ == "compare":
        vd = nums(q.get("visual") or "")
        if len(vd) >= 2:
            cap = "比一比哪个多"
            if "小" in prompt:
                cap = "比一比哪个数小"
            return {"kind": "icon", "glyphs": [str(vd[0]), str(vd[1])], "caption": cap}
        parts = [x for x in re.split(r"\s{2,}", (q.get("visual") or "").strip()) if x]
        if len(parts) >= 2:
            lc, lg = parts[0].count(parts[0][0]), parts[0][0]
            rc, rg = parts[1].count(parts[1][0]), parts[1][0]
            if lc and rc:
                return {"kind": "compare", "a": lc, "b": rc, "glyph": lg, "glyph2": rg}
        if len(n) >= 2:
            return {"kind": "compare", "a": n[0], "b": n[1], "glyph": g, "glyph2": "🐟"}
        return None

    return None


def main():
    src = sys.argv[1] if len(sys.argv) > 1 else "bank.json"
    dst = sys.argv[2] if len(sys.argv) > 2 else "bank_new.json"
    ver = sys.argv[3] if len(sys.argv) > 3 else None

    bank = json.load(open(src, encoding="utf-8"))
    qs = bank.get("questions", [])
    added, kept_photo, skipped = 0, 0, 0
    for q in qs:
        vis = (q.get("visual") or "").strip()
        if vis.startswith("/img/") or vis.startswith("http"):
            kept_photo += 1
            continue
        sc = scene_for(q)
        if not sc:
            skipped += 1
            continue
        q["scene"] = sc
        added += 1
    if ver:
        bank["version"] = ver
    json.dump(bank, open(dst, "w", encoding="utf-8"), ensure_ascii=False, indent=1)
    print(f"共 {len(qs)} 题：补动画 {added}，保留照片 {kept_photo}，跳过 {skipped}，版本 {bank.get('version')}")


if __name__ == "__main__":
    main()
