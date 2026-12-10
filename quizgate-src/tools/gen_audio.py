#!/usr/bin/env python3
"""生成孩子端读音文件（构建期工具，不参与运行时）

为什么要它：设备自带语音合成（speechSynthesis）在国产平板 /
系统「登录网络」弹窗的 WebView 里经常一个声音都没有，页面代码再对也念不出声。
所以把题目读音在服务器上预先生成成 Opus 文件、随二进制装到路由器上，
孩子端只负责播放，断网也能响。

用法：
    python3 tools/gen_audio.py bank.json [samples.json] [--force]

  bank.json     在线题库（tools/ 之外的那份 canon 版本）
  samples.json  可选，本地生成题的 prompt/options 文本样本，用于覆盖算术题
                的句子片段（数组或 {"texts": [...]}）

产物：
    web/audio/<hash>.ogg    每个文本一段
    web/audio/index.json    文本 → 文件名 的映射表（孩子端按整句/片段查表）

依赖：edge-tts（pip）、ffmpeg（libopus）
"""
import asyncio
import hashlib
import json
import os
import re
import subprocess
import sys

VOICE = "zh-CN-XiaoxiaoNeural"
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT = os.path.join(ROOT, "web", "audio")

# 符号 → 念法（图形题选项是 ▲●■★，直接念成名字）
SYM = {
    "○": "圆形", "●": "圆形", "◯": "圆形", "⚪": "圆形",
    "△": "三角形", "▲": "三角形", "🔺": "三角形", "🔻": "三角形",
    "■": "正方形", "□": "正方形", "◻": "正方形",
    "★": "星星", "☆": "星星",
    "×": "乘", "÷": "除以", "+": "加", "=": "等于",
    # 常见图形/物品 emoji → 念法（选项就是这些图标时也得念得出来）
    "🍎": "苹果", "🍌": "香蕉", "🍇": "葡萄", "🐟": "鱼", "🐱": "小猫", "🐶": "小狗",
    "☀️": "太阳", "☀": "太阳", "⭐": "星星", "🌙": "月亮",
    "🔴": "红色", "🔵": "蓝色", "🟢": "绿色",
}
EMOJI = re.compile(
    "[\U0001F000-\U0001FAFF\U00002600-\U000027BF\U0001F1E6-\U0001F1FF"
    "\U00002B00-\U00002BFF\U0000FE0F\U00002190-\U000021FF\U0000200D]"
)


def norm(t):
    t = str(t or "")
    for k, v in SYM.items():
        t = t.replace(k, v)
    t = EMOJI.sub("", t)
    return re.sub(r"\s+", " ", t).strip()


def frags(t):
    """和 web/sound.js 里的 fragText() 必须完全一致：按数字切段。"""
    return [p.strip() for p in re.split(r"(\d+)", norm(t)) if p.strip()]


def key(t):
    return hashlib.sha1(t.encode("utf-8")).hexdigest()[:12]


def collect(bank_path, samples_path):
    texts = set()
    with open(bank_path, encoding="utf-8") as f:
        bank = json.load(f)
    for q in bank.get("questions", []):
        texts.add(q.get("prompt", ""))
        texts.update(q.get("options") or [])
    if samples_path and os.path.exists(samples_path):
        with open(samples_path, encoding="utf-8") as f:
            s = json.load(f)
        for t in s.get("texts", s if isinstance(s, list) else []):
            texts.add(t)
    # 只有标点/空白的文本不用念
    texts = {t for t in (norm(x) for x in texts)
             if t and re.search(r"[\u4e00-\u9fffA-Za-z0-9]", t)}
    # 孩子端运行时拼出来的固定前缀（web/sound.js 里的 ask()）
    texts.update(["请选择："])
    # 数字单独成段念：0–200 全覆盖
    texts.update(str(i) for i in range(0, 201))
    out = set(texts)
    for t in texts:
        out.update(f for f in frags(t)
                   if re.search(r"[\u4e00-\u9fffA-Za-z0-9]", f))
    return sorted(out)


async def synth(text, path):
    import edge_tts
    c = edge_tts.Communicate(text, VOICE, rate="-8%", pitch="+3Hz")
    await c.save(path + ".mp3")


async def one(text, sem, force):
    ogg = os.path.join(OUT, key(text) + ".ogg")
    if os.path.exists(ogg) and not force:
        return text, key(text), False
    async with sem:
        tmp = os.path.join("/tmp", "qgtts-" + key(text))
        try:
            for attempt in range(3):
                try:
                    await synth(text, tmp)
                    break
                except Exception as e:
                    if attempt == 2:
                        print(f"  跳过（合成失败）：{text!r} {e}")
                        return text, None, False
                    await asyncio.sleep(1.5 * (attempt + 1))
            # 语音服务会在头尾留近 1 秒静音，不裁掉的话数字选项之间会停顿得像卡住
            subprocess.run(
                ["ffmpeg", "-y", "-loglevel", "error", "-i", tmp + ".mp3",
                 "-af", "silenceremove=start_periods=1:start_duration=0:start_threshold=-45dB:"
                        "stop_periods=-1:stop_duration=0.08:stop_threshold=-45dB",
                 "-c:a", "libopus", "-b:a", "16k", "-ar", "24000", "-ac", "1", ogg],
                check=True,
            )
        except subprocess.CalledProcessError as e:
            print(f"  跳过（转码失败）：{text!r} {e}")
            return text, None, False
        finally:
            for p in (tmp, tmp + ".mp3"):
                if os.path.exists(p):
                    os.remove(p)
    return text, key(text), True


async def main():
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    force = "--force" in sys.argv
    if not args:
        print(__doc__)
        return 1
    bank = args[0]
    samples = args[1] if len(args) > 1 else None
    os.makedirs(OUT, exist_ok=True)
    texts = collect(bank, samples)
    print(f"待生成文本 {len(texts)} 条（已有文件会跳过）")
    sem = asyncio.Semaphore(3)
    made = 0
    index = {}
    tasks = [one(t, sem, force) for t in texts]
    for i, coro in enumerate(asyncio.as_completed(tasks), 1):
        text, k, new = await coro
        if not k:
            continue
        index[text] = k + ".ogg"
        made += 1 if new else 0
        if i % 50 == 0:
            print(f"  {i}/{len(texts)}  新生成 {made}")
    with open(os.path.join(OUT, "index.json"), "w", encoding="utf-8") as f:
        json.dump(index, f, ensure_ascii=False, separators=(",", ":"))
    total = sum(os.path.getsize(os.path.join(OUT, v)) for v in set(index.values()))
    print(f"完成：{len(index)} 条文本，{len(set(index.values()))} 个文件，"
          f"新生成 {made}，共 {total/1024/1024:.2f} MB")
    return 0


if __name__ == "__main__":
    sys.exit(asyncio.run(main()))
