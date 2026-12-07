package main

// 配图管理：/img/<name> 先看 /etc/quizgate/img 里有没有家长上传的同名文件，
// 没有再回落到二进制里 go:embed 的图。这样换图不用重刷固件。

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	imgMaxUpload = 12 << 20 // 手机拍的原图也就几 MB，给足余量
	imgWidth     = 320
	imgHeight    = 240
	imgQuality   = 85
)

var imgNameRe = regexp.MustCompile(`^[A-Za-z0-9_\-]+\.(jpg|jpeg|png)$`)

func (a *App) imgDir() string { return filepath.Join(a.dataDir, "img") }

// fsSubWeb 暴露内嵌 web 目录（每次调用都新建，成本可忽略）。
func fsSubWeb() (fs.FS, error) { return fs.Sub(webFiles, "web") }

func imgMime(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".png") {
		return "image/png"
	}
	return "image/jpeg"
}

// handleImg 静态图：磁盘覆盖优先，其次内嵌。
func (a *App) handleImg(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.URL.Path)
	if !imgNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(a.imgDir(), name)
	if b, err := os.ReadFile(p); err == nil {
		w.Header().Set("Content-Type", imgMime(name))
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", fmt.Sprintf(`"d%d"`, len(b)))
		_, _ = w.Write(b)
		return
	}
	sub, err := fsSubWeb()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/img/" + name
	http.FileServer(http.FS(sub)).ServeHTTP(w, r2)
}

// handleImgList 家长端配图管理：把内置题和在线题库里出现过的 /img/ 图都列出来。
func (a *App) handleImgList(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	var qs []Question
	for _, lv := range []string{"k", "p"} {
		qs = append(qs, a.onlineBankPool(lv)...)
	}
	a.mu.Unlock()
	types := make([]string, 0, len(typeMeta))
	for t := range typeMeta {
		types = append(types, t)
	}
	qs = append(qs, genBank("k", types, 400)...)
	qs = append(qs, genBank("p", types, 400)...)
	seen := map[string]bool{}
	out := []string{}
	// 先把内嵌目录里的图全列上（题库里暂时没抽到也要能换）
	if sub, err := fsSubWeb(); err == nil {
		if ents, err := fs.ReadDir(sub, "img"); err == nil {
			for _, e := range ents {
				if e.IsDir() {
					continue
				}
				if imgNameRe.MatchString(e.Name()) {
					seen["/img/"+e.Name()] = true
					out = append(out, "/img/"+e.Name())
				}
			}
		}
	}
	for _, q := range qs {
		v := strings.TrimSpace(q.Visual)
		if strings.HasPrefix(v, "/img/") && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	writeJSON(w, 200, map[string]interface{}{"images": out})
}

// handleImgUpload 家长端上传配图：POST /api/img?name=job_doctor.jpg，字段 file。
// action=reset 时删掉磁盘覆盖，回到内嵌图。
func (a *App) handleImgUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "只支持 POST"})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if !imgNameRe.MatchString(name) {
		writeJSON(w, 400, map[string]string{"error": "文件名只能是字母数字下划线，后缀 jpg/png"})
		return
	}
	if r.URL.Query().Get("action") == "reset" {
		err := os.Remove(filepath.Join(a.imgDir(), name))
		if err != nil && !os.IsNotExist(err) {
			writeJSON(w, 500, map[string]string{"error": "删除失败：" + err.Error()})
			return
		}
		a.logf("info", "配图 %s 恢复为内置", name)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "reset": true})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, imgMaxUpload)
	if err := r.ParseMultipartForm(imgMaxUpload); err != nil {
		writeJSON(w, 413, map[string]string{"error": "图片太大（上限 12MB）"})
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "没收到文件"})
		return
	}
	defer f.Close()

	src, _, err := image.Decode(io.LimitReader(f, imgMaxUpload))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "这个文件不是 JPG/PNG 图片"})
		return
	}
	out := fitJobImage(src, imgWidth, imgHeight)

	if err := os.MkdirAll(a.imgDir(), 0o755); err != nil {
		writeJSON(w, 500, map[string]string{"error": "建目录失败：" + err.Error()})
		return
	}
	dst := filepath.Join(a.imgDir(), name)
	tmp := dst + ".tmp"
	fh, err := os.Create(tmp)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "写入失败：" + err.Error()})
		return
	}
	if err := jpeg.Encode(fh, out, &jpeg.Options{Quality: imgQuality}); err != nil {
		fh.Close()
		os.Remove(tmp)
		writeJSON(w, 500, map[string]string{"error": "编码失败：" + err.Error()})
		return
	}
	fh.Close()
	if err := os.Rename(tmp, dst); err != nil {
		writeJSON(w, 500, map[string]string{"error": "保存失败：" + err.Error()})
		return
	}
	st, _ := os.Stat(dst)
	size := int64(0)
	if st != nil {
		size = st.Size()
	}
	a.logf("info", "配图 %s 已更新（%d KB）", name, size/1024)
	writeJSON(w, 200, map[string]interface{}{"ok": true, "name": name, "bytes": size})
}

// fitJobImage 按 4:3 居中裁切再缩到目标尺寸，用块平均做缩放（不开第三方依赖）。
func fitJobImage(src image.Image, tw, th int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	cropW, cropH := w, h
	if int64(w)*int64(th) > int64(h)*int64(tw) {
		cropW = h * tw / th
	} else {
		cropH = w * th / tw
	}
	if cropW < 1 {
		cropW = 1
	}
	if cropH < 1 {
		cropH = 1
	}
	x0 := b.Min.X + (w-cropW)/2
	y0 := b.Min.Y + (h-cropH)/2

	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy0 := y0 + y*cropH/th
		sy1 := y0 + (y+1)*cropH/th
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < tw; x++ {
			sx0 := x0 + x*cropW/tw
			sx1 := x0 + (x+1)*cropW/tw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, bl, al, n uint64
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					cr, cg, cb, ca := src.At(sx, sy).RGBA()
					r += uint64(cr)
					g += uint64(cg)
					bl += uint64(cb)
					al += uint64(ca)
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			dst.Set(x, y, color.RGBA64{R: uint16(r / n), G: uint16(g / n), B: uint16(bl / n), A: uint16(al / n)})
		}
	}
	return dst
}
