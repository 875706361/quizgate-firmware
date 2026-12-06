#!/usr/bin/env python3
"""重新生成职业题人物配图（web/img/job_<key>.jpg）。

图片来源是 Wikimedia Commons，清单见 tools/job_photos.json（含作者与许可证，
同时导出到 web/img/CREDITS.txt）。改图流程：
  1. 改 tools/job_photos.json 里的 source_url（选 CC0/PD/CC-BY 照片，单人、制服道具清楚）
  2. python3 tools/fetch_job_photos.py
  3. 生成的图按 320x240（4:3）居中裁剪，160KB 以内，直接 go:embed 进二进制

为什么必须内嵌：孩子设备被断网时只能访问路由器，外链图片加载不出来。
"""
import json, os, re, sys, urllib.request
from PIL import Image, ImageOps

UA = {"User-Agent": "QuizGateBot/1.0 (offline kids quiz)"}
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
IMG = os.path.join(ROOT, "web", "img")
SIZE = (320, 240)


def thumb_url(page):
    """Commons 文件页 -> 800px 缩略图地址。"""
    name = page.split("/wiki/")[-1]
    import urllib.parse
    api = ("https://commons.wikimedia.org/w/api.php?action=query&format=json&prop=imageinfo"
           "&iiprop=url&iiurlwidth=800&titles=" + urllib.parse.quote("File:" + urllib.parse.unquote(name)))
    d = json.loads(urllib.request.urlopen(urllib.request.Request(api, headers=UA), timeout=30).read())
    page_data = list(d["query"]["pages"].values())[0]
    return page_data["imageinfo"][0]["thumburl"]


def main():
    manifest = json.load(open(os.path.join(ROOT, "tools", "job_photos.json")))
    credits = ["职业配图来源（图片均取自 Wikimedia Commons，按各自许可证使用）", "",
               "文件 | 原图标题 | 作者 | 许可 | 来源页面"]
    for key, item in sorted(manifest.items()):
        url = thumb_url(item["page"])
        raw = urllib.request.urlopen(urllib.request.Request(url, headers=UA), timeout=60).read()
        tmp = os.path.join(IMG, f".{key}.tmp")
        open(tmp, "wb").write(raw)
        im = ImageOps.fit(Image.open(tmp).convert("RGB"), SIZE, method=Image.LANCZOS,
                          centering=(0.5, 0.42))
        out = os.path.join(IMG, item["file"])
        im.save(out, quality=84, optimize=True, progressive=True)
        os.remove(tmp)
        credits.append(f'{item["file"]} | {item["title"]} | {item.get("author") or "未署名"} | '
                       f'{item["license"]} | {item["page"]}')
        print(f'{item["file"]} {os.path.getsize(out)//1024}K')
    open(os.path.join(IMG, "CREDITS.txt"), "w").write("\n".join(credits) + "\n")


if __name__ == "__main__":
    sys.exit(main())
