package main

// 内置读音：/audio/<name> 先看 /etc/quizgate/audio 里有没有家长/运维放的同名文件，
// 没有再回落到二进制里 go:embed 的 web/audio。
//
// 为什么要内置：设备自带的语音合成（speechSynthesis）在国产平板、
// 系统「登录网络」弹窗的 WebView 里经常一个声音都没有，
// 题目读音只能放在路由器上，孩子端断网也能放。

import (
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var audioNameRe = regexp.MustCompile(`^[A-Za-z0-9_\-]+\.(ogg|mp3|json)$`)

func (a *App) audioDir() string { return filepath.Join(a.dataDir, "audio") }

func audioMime(name string) string {
	switch {
	case strings.HasSuffix(name, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(name, ".mp3"):
		return "audio/mpeg"
	default:
		return "audio/ogg"
	}
}

// handleAudio 静态读音：磁盘覆盖优先，其次内嵌。
func (a *App) handleAudio(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.URL.Path)
	if !audioNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	if b, err := os.ReadFile(filepath.Join(a.audioDir(), name)); err == nil {
		w.Header().Set("Content-Type", audioMime(name))
		w.Header().Set("ETag", fmt.Sprintf(`"a%d"`, len(b)))
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		_, _ = w.Write(b)
		return
	}
	sub, err := fsSubWeb()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/audio/" + name
	http.FileServer(http.FS(sub)).ServeHTTP(w, r2)
}
