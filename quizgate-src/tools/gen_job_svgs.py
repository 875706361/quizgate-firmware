#!/usr/bin/env python3
# 生成 28 个职业的扁平人物插画 SVG（离线可用、统一风格）
import os, json

OUT = "/root/quizgate/web/img"
BG = "#eef3ff"

def person(skin="#f6d3b3", hair="#2f2a28", style="short", coat="#4b7bec",
           shirt="#ffffff", hat="", prop="", bg=BG, extra=""):
    hx, hy, hr = 100, 78, 30
    s = []
    s.append(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 220" width="200" height="220">')
    s.append(f'<circle cx="100" cy="112" r="86" fill="{bg}"/>')
    # body
    s.append(f'<path d="M100 200 q-42 0 -42 -34 v-24 q0 -14 14 -18 l28 -8 28 8 q14 4 14 18 v24 q0 34 -42 34 z" fill="{coat}" stroke="#000" stroke-opacity=".13" stroke-width="2"/>')
    # collar
    s.append(f'<path d="M88 108 l12 18 12 -18 -12 -6 z" fill="{shirt}"/>')
    # neck
    s.append(f'<rect x="93" y="88" width="14" height="18" rx="6" fill="{skin}"/>')
    # head
    s.append(f'<circle cx="{hx}" cy="{hy}" r="{hr}" fill="{skin}"/>')
    # hair
    if style == "short":
        s.append(f'<path d="M{hx-hr} {hy} a{hr} {hr} 0 0 1 {2*hr} 0 v-6 a{hr+2} {hr+2} 0 0 0 {-2*hr} 0 z" fill="{hair}"/>')
    elif style == "bun":
        s.append(f'<path d="M{hx-hr} {hy} a{hr} {hr} 0 0 1 {2*hr} 0 v-8 a{hr+3} {hr+3} 0 0 0 {-2*hr} 0 z" fill="{hair}"/>')
        s.append(f'<circle cx="{hx}" cy="{hy-38}" r="11" fill="{hair}"/>')
    elif style == "long":
        s.append(f'<path d="M{hx-36} {hy+2} q0 -40 36 -40 q36 0 36 40 l-6 46 q-30 8 -60 0 z" fill="{hair}"/>')
        s.append(f'<circle cx="{hx}" cy="{hy}" r="{hr}" fill="{skin}"/>')
        s.append(f'<path d="M{hx-hr} {hy-4} a{hr} {hr} 0 0 1 {2*hr} 0 v-4 a{hr+2} {hr+2} 0 0 0 {-2*hr} 0 z" fill="{hair}"/>')
    elif style == "bald":
        pass
    # face
    s.append(f'<circle cx="{hx-10}" cy="{hy+2}" r="3.2" fill="#2f2a28"/>')
    s.append(f'<circle cx="{hx+10}" cy="{hy+2}" r="3.2" fill="#2f2a28"/>')
    s.append(f'<path d="M{hx-9} {hy+14} q9 7 18 0" fill="none" stroke="#2f2a28" stroke-width="2.6" stroke-linecap="round"/>')
    s.append(f'<circle cx="{hx-18}" cy="{hy+12}" r="4.5" fill="#f8a5a5" opacity=".55"/>')
    s.append(f'<circle cx="{hx+18}" cy="{hy+12}" r="4.5" fill="#f8a5a5" opacity=".55"/>')
    # arms
    s.append(f'<rect x="42" y="112" width="17" height="66" rx="8.5" fill="{coat}" stroke="#000" stroke-opacity=".13" stroke-width="2" transform="rotate(7 50 145)"/>')
    s.append(f'<rect x="141" y="112" width="17" height="66" rx="8.5" fill="{coat}" stroke="#000" stroke-opacity=".13" stroke-width="2" transform="rotate(-7 150 145)"/>')
    s.append(f'<circle cx="52" cy="180" r="8.5" fill="{skin}"/>')
    s.append(f'<circle cx="148" cy="180" r="8.5" fill="{skin}"/>')
    s.append(hat)
    s.append(prop)
    s.append(extra)
    s.append("</svg>")
    return "".join(s)

def hat_helmet(c="#c0392b"):
    return (f'<path d="M64 58 q0 -38 36 -38 q36 0 36 38 z" fill="{c}"/>'
            f'<rect x="56" y="56" width="88" height="9" rx="4.5" fill="{c}"/>'
            f'<rect x="94" y="20" width="12" height="10" rx="4" fill="#f7d774"/>')

def hat_nurse():
    return ('<path d="M74 44 q26 -22 52 0 q-26 -6 -52 0 z" fill="#ffffff"/>'
            '<rect x="96" y="26" width="8" height="18" rx="2" fill="#e74c3c"/>'
            '<rect x="91" y="31" width="18" height="8" rx="2" fill="#e74c3c"/>')

def hat_police():
    return ('<path d="M70 50 q30 -30 60 0 z" fill="#2c3e6b"/>'
            '<rect x="60" y="46" width="80" height="10" rx="5" fill="#1f2a4a"/>'
            '<circle cx="100" cy="38" r="6" fill="#f7d774"/>')

def hat_chef():
    return ('<circle cx="80" cy="34" r="17" fill="#ffffff"/><circle cx="100" cy="27" r="19" fill="#ffffff"/>'
            '<circle cx="120" cy="34" r="17" fill="#ffffff"/>'
            '<rect x="72" y="44" width="56" height="14" rx="5" fill="#f4f6f8"/>')

def hat_hard():
    return ('<path d="M68 56 q0 -34 32 -34 q32 0 32 34 z" fill="#f6c445"/>'
            '<rect x="58" y="52" width="84" height="9" rx="4.5" fill="#e0a800"/>')

def hat_cap(c="#2f3640"):
    return (f'<path d="M70 52 q30 -26 60 0 z" fill="{c}"/>'
            f'<path d="M60 52 q40 6 80 0 q-6 12 -40 12 q-34 0 -40 -12 z" fill="{c}" opacity=".9"/>')

def prop_stetho():
    return ('<path d="M88 106 q0 26 12 26 q12 0 12 -26" fill="none" stroke="#34495e" stroke-width="4"/>'
            '<circle cx="112" cy="134" r="7" fill="#95a5a6"/><circle cx="112" cy="134" r="3" fill="#34495e"/>')

def prop_wrench():
    return ('<g transform="rotate(-18 152 168)"><rect x="148" y="132" width="9" height="44" rx="4" fill="#8d99ae"/>'
            '<path d="M146 132 a8 8 0 1 1 15 0 l-4 6 -7 0 z" fill="#8d99ae"/></g>')

def prop_ladle():
    return '<rect x="150" y="140" width="6" height="34" rx="3" fill="#7f8c8d"/><circle cx="153" cy="138" r="10" fill="#bdc3c7"/>'

def prop_pointer():
    return '<rect x="150" y="130" width="5" height="46" rx="2.5" fill="#c9a063" transform="rotate(12 152 153)"/>'

def prop_hose():
    return '<path d="M150 150 q18 -6 22 12 q4 18 -12 24" fill="none" stroke="#e67e22" stroke-width="7" stroke-linecap="round"/>'

def prop_book():
    return ('<g transform="translate(132 148)"><rect x="0" y="0" width="34" height="26" rx="3" fill="#e74c3c"/>'
            '<rect x="3" y="3" width="28" height="20" rx="2" fill="#fff5e6"/></g>')

def prop_broom():
    return ('<rect x="152" y="120" width="5" height="52" rx="2.5" fill="#a47551"/>'
            '<path d="M146 168 q10 -4 18 0 l-4 22 q-6 4 -10 0 z" fill="#f1c40f"/>')

def prop_scissors():
    return ('<g transform="translate(146 152)"><path d="M0 0 l18 16" stroke="#95a5a6" stroke-width="4" stroke-linecap="round"/>'
            '<path d="M18 0 l-18 16" stroke="#bdc3c7" stroke-width="4" stroke-linecap="round"/>'
            '<circle cx="0" cy="0" r="4" fill="none" stroke="#7f8c8d" stroke-width="3"/>'
            '<circle cx="18" cy="0" r="4" fill="none" stroke="#7f8c8d" stroke-width="3"/></g>')

def prop_fish():
    return ('<g transform="translate(136 158)"><ellipse cx="14" cy="8" rx="16" ry="9" fill="#5dade2"/>'
            '<path d="M0 8 l-10 -8 v16 z" fill="#3498db"/><circle cx="22" cy="5" r="2" fill="#2c3e50"/></g>')

def prop_box():
    return ('<g transform="translate(134 150)"><rect x="0" y="0" width="34" height="30" rx="3" fill="#d2a679"/>'
            '<rect x="0" y="12" width="34" height="5" fill="#c39a70"/></g>')

def prop_wheel():
    return ('<g transform="translate(152 158)"><circle r="16" fill="none" stroke="#34495e" stroke-width="6"/>'
            '<circle r="5" fill="#34495e"/></g>')

def prop_shield():
    return ('<path d="M148 140 h20 v18 q0 14 -10 18 q-10 -4 -10 -18 z" fill="#3b6ea5"/>'
            '<path d="M153 152 l4 5 7 -9" stroke="#ffffff" stroke-width="3" fill="none" stroke-linecap="round"/>')

def prop_tray():
    return ('<g transform="translate(128 156)"><rect x="0" y="6" width="44" height="6" rx="3" fill="#bdc3c7"/>'
            '<circle cx="10" cy="2" r="7" fill="#ecf0f1" stroke="#bdc3c7" stroke-width="2"/>'
            '<rect x="22" y="-8" width="6" height="16" rx="3" fill="#bdc3c7"/></g>')

def prop_flask():
    return ('<g transform="translate(148 140)"><path d="M6 0 h10 v14 l10 22 a6 6 0 0 1 -6 8 h-18 a6 6 0 0 1 -6 -8 l10 -22 z" fill="#aed6f1" stroke="#5dade2" stroke-width="2"/>'
            '<rect x="4" y="-4" width="14" height="5" rx="2" fill="#5dade2"/></g>')

def prop_mic():
    return ('<g transform="translate(152 138)"><rect x="-6" y="0" width="12" height="22" rx="6" fill="#34495e"/>'
            '<path d="M-10 20 q10 10 20 0" fill="none" stroke="#34495e" stroke-width="3"/>'
            '<rect x="-2" y="28" width="4" height="14" rx="2" fill="#34495e"/></g>')

def prop_ball():
    return ('<g transform="translate(150 156)"><circle r="15" fill="#f39c12"/><path d="M-15 0 h30" stroke="#fff" stroke-width="3"/>'
            '<path d="M0 -15 v30" stroke="#fff" stroke-width="3"/></g>')

def prop_laptop():
    return ('<g transform="translate(128 160)"><rect x="0" y="0" width="38" height="24" rx="2" fill="#34495e"/>'
            '<rect x="3" y="3" width="32" height="18" rx="1" fill="#5dade2"/>'
            '<rect x="-4" y="24" width="46" height="5" rx="2.5" fill="#95a5a6"/></g>')

def prop_mirror():
    return ('<g transform="translate(150 142)"><rect x="0" y="0" width="5" height="34" rx="2.5" fill="#95a5a6"/>'
            '<circle cx="2.5" cy="40" r="8" fill="#dfe6e9" stroke="#95a5a6" stroke-width="2.5"/></g>')

def prop_syringe():
    return ('<g transform="translate(146 146) rotate(20)"><rect x="0" y="0" width="30" height="10" rx="3" fill="#dfe6e9" stroke="#95a5a6" stroke-width="2"/>'
            '<rect x="30" y="3" width="14" height="4" rx="2" fill="#95a5a6"/>'
            '<rect x="-8" y="2" width="9" height="6" rx="2" fill="#95a5a6"/></g>')

def prop_spool():
    return ('<g transform="translate(150 150)"><rect x="0" y="0" width="16" height="26" rx="4" fill="#e17055"/>'
            '<rect x="-4" y="-3" width="24" height="5" rx="2.5" fill="#b2bec3"/>'
            '<rect x="-4" y="24" width="24" height="5" rx="2.5" fill="#b2bec3"/></g>')

def prop_net():
    return ('<g transform="translate(146 148)"><path d="M0 0 l24 44" stroke="#a47551" stroke-width="5" stroke-linecap="round"/>'
            '<path d="M14 34 a16 16 0 0 0 24 -8 l-8 -6" fill="none" stroke="#bdc3c7" stroke-width="3"/></g>')

def prop_paw():
    return ('<g transform="translate(146 156)"><circle r="12" fill="#e8b48a"/><circle cx="-12" cy="-9" r="4.5" fill="#e8b48a"/>'
            '<circle cx="-3" cy="-14" r="4.5" fill="#e8b48a"/><circle cx="6" cy="-14" r="4.5" fill="#e8b48a"/>'
            '<circle cx="14" cy="-8" r="4.5" fill="#e8b48a"/></g>')

def prop_badge():
    return ('<rect x="132" y="150" width="26" height="34" rx="4" fill="#f7d774"/>'
            '<rect x="137" y="156" width="16" height="3" rx="1.5" fill="#b7950b"/>'
            '<rect x="137" y="163" width="16" height="3" rx="1.5" fill="#b7950b"/>'
            '<circle cx="145" cy="174" r="5" fill="#b7950b" opacity=".6"/>')

def prop_seed():
    return ('<g transform="translate(132 152)"><path d="M0 30 q6 -22 20 -30 q4 20 -6 32 z" fill="#27ae60"/>'
            '<path d="M2 30 q-8 -14 -18 -16 q2 16 10 22 z" fill="#2ecc71"/></g>')

JOBS = {
 "doctor":      dict(coat="#ffffff", shirt="#d6eaf8", hair="#2f2a28", prop=prop_stetho(), bg="#eaf4ff",
                     extra='<path d="M100 132 v10 M95 137 h10" stroke="#e74c3c" stroke-width="3"/>'),
 "nurse":       dict(coat="#f7fbfd", shirt="#aed6f1", hair="#4a3728", style="bun", hat=hat_nurse(), prop=prop_syringe(), bg="#eaf7f6"),
 "police":      dict(coat="#2c3e6b", shirt="#34495e", hat=hat_police(), prop=prop_badge(), bg="#eef1f8",
                     extra='<rect x="76" y="122" width="48" height="6" rx="3" fill="#f7d774" opacity=".8"/>'),
 "firefighter": dict(coat="#c0392b", shirt="#f4d03f", hat=hat_helmet(), prop=prop_hose(), bg="#fdeeea",
                     extra='<rect x="76" y="128" width="48" height="7" rx="3.5" fill="#f4d03f"/>'),
 "chef":        dict(coat="#fdfdfd", shirt="#e8f6ff", hat=hat_chef(), prop=prop_ladle(), bg="#fff6e8"),
 "teacher":     dict(coat="#7d5ba6", shirt="#ffffff", hair="#3b2b23", style="long", prop=prop_pointer(), bg="#f3eefc"),
 "farmer":      dict(coat="#4e8c4a", shirt="#e8d9b5", hair="#6b4a2f", hat=hat_cap("#c8a24a"), prop=prop_seed(), bg="#f0f9ec"),
 "driver":      dict(coat="#2f6f8f", shirt="#dfeff7", hair="#241f1d", hat=hat_cap("#1f4e63"), prop=prop_wheel(), bg="#eaf4fa"),
 "postman":     dict(coat="#1f6f4a", shirt="#eaf7f0", hair="#2f2a28", hat=hat_cap("#1f6f4a"), prop=prop_box(), bg="#ecf9f2"),
 "barber":      dict(coat="#2b2b2b", shirt="#ffffff", hair="#1e1b19", prop=prop_scissors(), bg="#f4f4f4"),
 "worker":      dict(coat="#e67e22", shirt="#f9e79f", hat=hat_hard(), prop=prop_wrench(), bg="#fff4e8"),
 "astronaut":   dict(coat="#e8eef8", shirt="#cfe0f5", hat="", prop="", bg="#eef2ff",
                     extra='<path d="M70 40 a30 30 0 0 1 60 0 z" fill="#dfe8f8"/>'
                           '<circle cx="100" cy="78" r="26" fill="#a9c8ea" opacity=".5"/>'),
 "mechanic":    dict(coat="#3d5a80", shirt="#98c1d9", hair="#3a2a20", hat=hat_cap("#2b3f57"), prop=prop_wrench(), bg="#eef4f9"),
 "courier":     dict(coat="#f1c40f", shirt="#3d5a80", hair="#2f2a28", hat=hat_cap("#e0a800"), prop=prop_box(), bg="#fffbea"),
 "delivery":    dict(coat="#f39c12", shirt="#fdebd0", hair="#2f2a28", hat=hat_cap("#e67e22"), prop=prop_box(), bg="#fff6ea"),
 "security":    dict(coat="#2d3e50", shirt="#dfe6e9", hair="#2f2a28", hat=hat_cap("#22313f"), prop=prop_shield(), bg="#eef1f5"),
 "waiter":      dict(coat="#ffffff", shirt="#2b2b2b", hair="#3b2b23", prop=prop_tray(), bg="#f7f7f7",
                     extra='<path d="M86 118 v26" stroke="#2b2b2b" stroke-width="4"/>'),
 "scientist":   dict(coat="#ffffff", shirt="#aed6f1", hair="#6b6b6b", style="bun", prop=prop_flask(), bg="#edf6fd"),
 "singer":      dict(coat="#c0392b", shirt="#2b2b2b", hair="#2f2a28", style="long", prop=prop_mic(), bg="#fdeef0"),
 "athlete":     dict(coat="#27ae60", shirt="#ffffff", hair="#2f2a28", prop=prop_ball(), bg="#eefaf1",
                     extra='<rect x="58" y="120" width="84" height="5" rx="2.5" fill="#ffffff" opacity=".85"/>'),
 "programmer":  dict(coat="#3f4d67", shirt="#2d3e50", hair="#2f2a28", prop=prop_laptop(), bg="#eef1f8"),
 "dentist":     dict(coat="#ffffff", shirt="#7fd1c1", hair="#3b2b23", prop=prop_mirror(), bg="#eefaf8"),
 "electrician": dict(coat="#2c3e50", shirt="#f6c445", hair="#2f2a28", hat=hat_cap("#1f2a37"), prop=prop_wrench(), bg="#f4f7fa",
                     extra='<path d="M132 196 l8 -12 6 8" stroke="#f6c445" stroke-width="4" fill="none"/>'),
 "tailor":      dict(coat="#8e6fbd", shirt="#ffffff", hair="#4a3728", prop=prop_spool(), bg="#f5f0fc"),
 "fisherman":   dict(coat="#2874a6", shirt="#dfeff7", hair="#2f2a28", hat=hat_cap("#1b5e7e"), prop=prop_net(), bg="#eaf4fb"),
 "vet":         dict(coat="#ffffff", shirt="#7fb069", hair="#3b2b23", prop=prop_paw(), bg="#f0f9ec"),
 "librarian":   dict(coat="#5b7db1", shirt="#f5f0e1", hair="#4a3728", style="bun", prop=prop_book(), bg="#eef3fb"),
 "cleaner":     dict(coat="#20a39e", shirt="#eafaf9", hair="#2f2a28", hat=hat_cap("#17827e"), prop=prop_broom(), bg="#eafaf8"),
}

os.makedirs(OUT, exist_ok=True)
for name, cfg in JOBS.items():
    cfg = dict(cfg)
    prop = cfg.pop("prop", "")
    hat = cfg.pop("hat", "")
    svg = person(hat=hat, prop=prop, **cfg)
    open(os.path.join(OUT, f"job_{name}.svg"), "w").write(svg)
print(len(JOBS), "svg written")
