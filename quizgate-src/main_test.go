package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	a := &App{
		dataDir: t.TempDir(), demo: true, dryRun: true,
		state: State{Devices: map[string]*Device{}},
		cfg:   Config{Enabled: true, LAN: "br-lan", DefaultMinutes: 30, PortalPort: 8080},
	}
	a.state.Devices["AA:BB:CC:DD:EE:01"] = &Device{
		MAC: "AA:BB:CC:DD:EE:01", IP: "192.168.1.50", Host: "测试平板", LastSeen: time.Now(), Round: 1,
	}
	return a
}

func doJSON(t *testing.T, srv *httptest.Server, method, path, body string, remote string) (*http.Response, map[string]interface{}) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if remote != "" {
		req.RemoteAddr = remote
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	var out map[string]interface{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func TestQuestionBank(t *testing.T) {
	for _, level := range []string{"k", "p"} {
		for _, typ := range levelTypes[level] {
			for i := 0; i < 80; i++ {
				q := genQuestionAt(level, typ)
				if q.Prompt == "" || q.Answer == "" || q.Hint == "" || len(q.Options) < 2 {
					t.Fatalf("%s 生成的题目不完整: %+v", typ, q)
				}
				if !contains(q.Options, q.Answer) {
					t.Fatalf("%s 答案 %q 不在选项 %v 中", typ, q.Answer, q.Options)
				}
				if q.Level != level {
					t.Fatalf("%s 难度应为 %s，实际 %s", typ, level, q.Level)
				}
				if q.Label != typeMeta[typ].Label {
					t.Fatalf("%s 标签错误: %q", typ, q.Label)
				}
				seen := map[string]bool{}
				for _, o := range q.Options {
					if seen[o] {
						t.Fatalf("%s 选项重复: %v", typ, q.Options)
					}
					seen[o] = true
				}
			}
		}
	}

	// 小学题不能超出教学范围
	for i := 0; i < 60; i++ {
		q := genQuestion("mul")
		n, _ := strconv.Atoi(q.Answer)
		if n < 4 || n > 81 {
			t.Fatalf("乘法口诀超出 1~9：%s", q.Answer)
		}
		q = genQuestion("div")
		if n, err := strconv.Atoi(q.Answer); err != nil || n < 1 || n > 9 {
			t.Fatalf("表内除法商应在 1~9：%v", q)
		}
	}

	// 难度隔离：幼儿园题库不会混进小学题，反之亦然
	for _, q := range genBank("k", nil, 30) {
		if q.Level != "k" {
			t.Fatalf("幼儿园题库混入 %s 题", q.Level)
		}
	}
	for _, q := range genBank("p", nil, 30) {
		if q.Level != "p" {
			t.Fatalf("小学题库混入 %s 题", q.Level)
		}
	}
	// 传错题型时回落到该难度默认题型，而不是报错
	for _, q := range genBank("k", []string{"mul", "div"}, 5) {
		if q.Level != "k" {
			t.Fatalf("难度回落失败: %+v", q)
		}
	}

	bank := genBank("k", nil, 12)
	if len(bank) != 12 {
		t.Fatalf("题库数量错误: %d", len(bank))
	}
	ids := map[string]bool{}
	for _, q := range bank {
		if ids[q.ID] {
			t.Fatalf("题目 ID 重复: %s", q.ID)
		}
		ids[q.ID] = true
	}
	if len(genBank("k", []string{"bogus"}, 3)) != 3 {
		t.Fatal("未知题型应回落到默认")
	}
}

func TestPushValidation(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	qs := genBank("k", []string{"count"}, 2)
	good := map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": qs}

	b, _ := json.Marshal(good)
	res, _ := doJSON(t, srv, "POST", "/api/push", string(b), "")
	if res.StatusCode != 200 {
		t.Fatalf("正常推送失败: %d", res.StatusCode)
	}

	cases := []map[string]interface{}{
		{"mac": "AA:BB:CC:DD:EE:01", "minutes": 0, "questions": qs},
		{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": []Question{}},
		{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": []map[string]interface{}{{"prompt": "x", "options": []string{"1"}, "answer": "1"}}},
		{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": []map[string]interface{}{{"prompt": "x", "options": []string{"1", "2"}, "answer": "3"}}},
		{"mac": "不存在", "minutes": 30, "questions": qs},
	}
	for i, c := range cases {
		b, _ := json.Marshal(c)
		res, _ := doJSON(t, srv, "POST", "/api/push", string(b), "")
		if res.StatusCode == 200 {
			t.Fatalf("第 %d 个非法请求被接受了", i+1)
		}
	}
}

func TestLockAnswerUnlockFlow(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()

	qs := genBank("k", []string{"count", "add", "shape"}, 3)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": qs})
	if res, _ := doJSON(t, srv, "POST", "/api/push", string(b), ""); res.StatusCode != 200 {
		t.Fatalf("推送失败: %d", res.StatusCode)
	}

	// 家长手动断网
	if res, _ := doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/lock", "{}", ""); res.StatusCode != 200 {
		t.Fatalf("锁定失败: %d", res.StatusCode)
	}

	// 孩子端拿到题目，但不能拿到答案
	res, quiz := doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "192.168.1.50:5555")
	if res.StatusCode != 200 || quiz["state"] != "locked" {
		t.Fatalf("答题页状态错误: %v", quiz)
	}
	list := quiz["questions"].([]interface{})
	if len(list) != 3 {
		t.Fatalf("题目数量错误: %d", len(list))
	}
	for _, it := range list {
		m := it.(map[string]interface{})
		for _, opt := range m["options"].([]interface{}) {
			_ = opt
		}
		if _, leaked := m["answer"]; leaked {
			t.Fatal("答案泄露给客户端了")
		}
	}

	// 单题判定接口
	first := qs[0]
	cb, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "id": first.ID, "choice": first.Answer})
	_, chk := doJSON(t, srv, "POST", "/api/quiz/check", string(cb), "")
	if chk["ok"] != true {
		t.Fatalf("正确答案应判对: %v", chk)
	}
	wrongChoice := first.Options[0]
	if wrongChoice == first.Answer {
		wrongChoice = first.Options[1]
	}
	cb, _ = json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "id": first.ID, "choice": wrongChoice})
	_, chk = doJSON(t, srv, "POST", "/api/quiz/check", string(cb), "")
	if chk["ok"] != false {
		t.Fatalf("错误答案应判错: %v", chk)
	}

	// 先答错
	answers := map[string]string{}
	for _, q := range qs {
		wrong := q.Options[0]
		if wrong == q.Answer {
			wrong = q.Options[1]
		}
		answers[q.ID] = wrong
	}
	bb, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "answers": answers})
	_, out := doJSON(t, srv, "POST", "/api/quiz/submit", string(bb), "")
	if out["ok"] != false {
		t.Fatalf("错误答案不应解锁: %v", out)
	}
	if !a.state.Devices["AA:BB:CC:DD:EE:01"].Blocked {
		t.Fatal("答错后设备应保持锁定")
	}

	// 全部答对
	for _, q := range qs {
		answers[q.ID] = q.Answer
	}
	bb, _ = json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "answers": answers})
	_, out = doJSON(t, srv, "POST", "/api/quiz/submit", string(bb), "")
	if out["ok"] != true {
		t.Fatalf("正确答案应解锁: %v", out)
	}
	d := a.state.Devices["AA:BB:CC:DD:EE:01"]
	if d.Blocked || d.QuizPending || d.UsedSec != 0 || d.Round != 2 || d.Passed != 1 {
		t.Fatalf("解锁后状态不对: %+v", d)
	}
	// 答题接口不应该再给出题目
	_, quiz2 := doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "192.168.1.50:5555")
	if quiz2["state"] != "ok" {
		t.Fatalf("解锁后应返回 ok: %v", quiz2)
	}
}

func TestBudgetTurnsIntoLock(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	qs := genBank("k", []string{"count"}, 2)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 1, "questions": qs})
	doJSON(t, srv, "POST", "/api/push", string(b), "")

	a.mu.Lock()
	a.state.Devices["AA:BB:CC:DD:EE:01"].UsedSec = 55
	a.mu.Unlock()
	for i := 0; i < 3; i++ {
		a.tick()
	}
	d := a.state.Devices["AA:BB:CC:DD:EE:01"]
	if !d.Blocked || !d.QuizPending {
		t.Fatalf("时间用满后应自动断网: %+v", d)
	}
	if d.UsedSec != 60 {
		t.Fatalf("计时应封顶在 60 秒，实际 %d", d.UsedSec)
	}
	found := false
	for _, l := range a.state.Logs {
		if l.Kind == "lock" && strings.Contains(l.Text, "测试平板") {
			found = true
		}
	}
	if !found {
		t.Fatal("缺少断网日志")
	}
}

func TestCaptivePortalProbe(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	d := a.state.Devices["AA:BB:CC:DD:EE:01"]
	// httptest 的连接来自 127.0.0.1，用它模拟被锁手机的源地址
	d.IP = "127.0.0.1"

	// 未锁定 → 204
	res, _ := doJSON(t, srv, "GET", "/generate_204", "", "")
	if res.StatusCode != 204 {
		t.Fatalf("正常设备探测应 204，实际 %d", res.StatusCode)
	}

	// 锁定 → 302 跳到答题页
	a.mu.Lock()
	d.Policy = &Policy{Minutes: 30, Questions: genBank("k", []string{"count"}, 1)}
	d.Blocked = true
	d.QuizPending = true
	a.mu.Unlock()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res2, err := client.Get(srv.URL + "/generate_204")
	if err != nil {
		t.Fatal(err)
	}
	if res2.StatusCode != 302 || res2.Header.Get("Location") != "/portal" {
		t.Fatalf("被锁设备应跳转答题页，实际 %d %s", res2.StatusCode, res2.Header.Get("Location"))
	}

	// 不带 mac 参数，也要能凭来源 IP 认出设备
	resQ, quiz := doJSON(t, srv, "GET", "/api/quiz", "", "")
	if resQ.StatusCode != 200 || quiz["state"] != "locked" {
		t.Fatalf("按来源 IP 识别设备失败: %v", quiz)
	}

	// 家长临时解锁
	doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/unlock", `{"minutes":10}`, "")
	res3, _ := client.Get(srv.URL + "/generate_204")
	if res3.StatusCode != 204 {
		t.Fatalf("临时解锁后应恢复 204，实际 %d", res3.StatusCode)
	}
	if d.UnlockUntil.Before(time.Now()) {
		t.Fatal("临时解锁时间未生效")
	}
}

func TestTempUnlockStillCountsTime(t *testing.T) {
	// 临时放行不能变成「不计时」：放行期间照常累计用量，到点后按真实用量继续判断
	a := newTestApp(t)
	d := &Device{MAC: "AA:BB:CC:DD:EE:01", Host: "测试平板", IP: "192.168.1.9",
		LastSeen: time.Now(),
		Policy:   &Policy{Minutes: 30, Level: "k", Random: true, RandCount: 3}}
	a.state.Devices[d.MAC] = d
	d.Blocked = true
	a.demo, a.static = true, false // demo 下每个 tick 都算在用

	// 家长临时放行 10 分钟
	a.tick()
	d.UnlockUntil = time.Now().Add(10 * time.Minute)
	before := d.UsedSec
	a.tick()
	a.tick()
	if d.UsedSec <= before {
		t.Fatalf("临时放行期间应在计时: %d -> %d", before, d.UsedSec)
	}
	if d.Blocked {
		t.Fatal("临时放行期间不该断网")
	}
	if got := a.view(d); got.Status != "unlock" {
		t.Fatalf("面板应显示临时放行状态, 实际 %q / %q", got.Status, got.StatusText)
	}

	// 放行到点：应清掉放行标记并恢复正常判断
	d.UnlockUntil = time.Now().Add(-time.Second)
	used := d.UsedSec
	a.tick()
	if !d.UnlockUntil.IsZero() {
		t.Fatal("放行到期后应清空 UnlockUntil")
	}
	if d.UsedSec <= used {
		t.Fatalf("放行到期后应继续计时: %d -> %d", used, d.UsedSec)
	}
}

func TestConfigSwitch(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	qs := genBank("k", []string{"count"}, 1)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 20, "questions": qs})
	doJSON(t, srv, "POST", "/api/push", string(b), "")
	doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/lock", "{}", "")

	// 关闭总开关应释放所有设备
	cfg := Config{Enabled: false, LAN: "br-lan", DefaultMinutes: 30, PortalPort: 8080}
	cb, _ := json.Marshal(cfg)
	if res, _ := doJSON(t, srv, "POST", "/api/config", string(cb), ""); res.StatusCode != 200 {
		t.Fatalf("保存设置失败: %d", res.StatusCode)
	}
	if a.state.Devices["AA:BB:CC:DD:EE:01"].Blocked {
		t.Fatal("关闭管控后设备应被释放")
	}
	// 非法默认时长
	cb, _ = json.Marshal(Config{Enabled: true, LAN: "br-lan", DefaultMinutes: 0})
	if res, _ := doJSON(t, srv, "POST", "/api/config", string(cb), ""); res.StatusCode == 200 {
		t.Fatal("非法默认时长应被拒绝")
	}
}

func TestStateShapeAndStatic(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	_, st := doJSON(t, srv, "GET", "/api/state", "", "")
	if st["devices"] == nil || st["config"] == nil {
		t.Fatalf("状态结构不完整: %v", st)
	}
	for _, p := range []string{"/", "/style.css", "/app.js", "/kid.js", "/portal"} {
		res, err := srv.Client().Get(srv.URL + p)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("静态资源 %s 不可用: %v %d", p, err, res.StatusCode)
		}
		res.Body.Close()
	}
	// 未知设备不应 500
	res, _ := doJSON(t, srv, "GET", "/api/quiz?mac=FF:FF:FF:FF:FF:FF", "", "10.0.0.9:1111")
	if res.StatusCode != 404 {
		t.Fatalf("未知设备应 404，实际 %d", res.StatusCode)
	}
}

func TestLevelsAndPrefs(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()

	// 小学题库只返回小学题
	_, out := doJSON(t, srv, "GET", "/api/bank?level=p&count=9", "", "")
	list := out["questions"].([]interface{})
	if len(list) != 9 {
		t.Fatalf("题目数量错误: %d", len(list))
	}
	for _, it := range list {
		q := it.(map[string]interface{})
		if q["level"] != "p" {
			t.Fatalf("小学题库返回了 %v 题", q["level"])
		}
	}

	// 推送小学题目，策略里要记住难度
	primary := genBank("p", []string{"mul", "word", "seq"}, 3)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 20, "questions": primary})
	if res, _ := doJSON(t, srv, "POST", "/api/push", string(b), ""); res.StatusCode != 200 {
		t.Fatalf("小学题目推送失败: %d", res.StatusCode)
	}
	if a.state.Devices["AA:BB:CC:DD:EE:01"].Policy.Level != "p" {
		t.Fatal("策略没有记住小学难度")
	}
	_, st := doJSON(t, srv, "GET", "/api/state", "", "")
	dv := st["devices"].([]interface{})[0].(map[string]interface{})
	if dv["level"] != "p" {
		t.Fatalf("设备列表难度字段错误: %v", dv["level"])
	}

	// 家长选择的难度和题型会被记住（存在 config 里）
	cfg := Config{Enabled: true, LAN: "br-lan", DefaultMinutes: 30, Level: "p",
		Types: map[string][]string{"k": {"count", "shape"}, "p": {"mul"}}}
	cb, _ := json.Marshal(cfg)
	if res, _ := doJSON(t, srv, "POST", "/api/config", string(cb), ""); res.StatusCode != 200 {
		t.Fatalf("保存难度偏好失败: %d", res.StatusCode)
	}
	_, st = doJSON(t, srv, "GET", "/api/state", "", "")
	c := st["config"].(map[string]interface{})
	if c["level"] != "p" {
		t.Fatalf("难度偏好没保存: %v", c["level"])
	}
	types := c["types"].(map[string]interface{})["p"].([]interface{})
	if len(types) != 1 || types[0] != "mul" {
		t.Fatalf("题型偏好没保存: %v", types)
	}
}

func TestRepairEndpoint(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	res, out := doJSON(t, srv, "POST", "/api/repair", "{}", "")
	if res.StatusCode != 200 || out["ok"] != true {
		t.Fatalf("演示环境依赖自检应通过: %v", out)
	}
	_, st := doJSON(t, srv, "GET", "/api/state", "", "")
	if st["nftAvailable"] != true {
		t.Fatalf("状态里应带依赖标记: %v", st["nftAvailable"])
	}
}

func TestRandomQuizMode(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	mac := "AA:BB:CC:DD:EE:01"

	body, _ := json.Marshal(map[string]interface{}{
		"mac": mac, "minutes": 20, "level": "p", "random": true, "count": 5,
	})
	if res, _ := doJSON(t, srv, "POST", "/api/push", string(body), ""); res.StatusCode != 200 {
		t.Fatalf("随机规则推送失败: %d", res.StatusCode)
	}
	if a.state.Devices[mac].Policy.Random != true || a.state.Devices[mac].Policy.RandCount != 5 {
		t.Fatalf("随机策略没保存: %+v", a.state.Devices[mac].Policy)
	}

	// 手动锁定 → 生成 5 道小学题
	if res, _ := doJSON(t, srv, "POST", "/api/device/"+mac+"/lock", "{}", ""); res.StatusCode != 200 {
		t.Fatalf("锁定失败: %d", res.StatusCode)
	}
	a.mu.Lock()
	first := append([]Question(nil), a.state.Devices[mac].Quiz...)
	a.mu.Unlock()
	if len(first) != 5 {
		t.Fatalf("随机题目数量应为 5，实际 %d", len(first))
	}
	for _, q := range first {
		if q.Level != "p" {
			t.Fatalf("随机抽到非小学题: %+v", q)
		}
	}

	// 全部答对解锁
	answers := map[string]string{}
	for _, q := range first {
		answers[q.ID] = q.Answer
	}
	ab, _ := json.Marshal(map[string]interface{}{"mac": mac, "answers": answers})
	_, out := doJSON(t, srv, "POST", "/api/quiz/submit", string(ab), "")
	if out["ok"] != true {
		t.Fatalf("随机题全部答对应解锁: %v", out)
	}
	if a.state.Devices[mac].Quiz != nil {
		t.Fatal("解锁后应清空本轮题目")
	}

	// 再锁一次 → 题目重新随机，ID 不应完全相同
	doJSON(t, srv, "POST", "/api/device/"+mac+"/lock", "{}", "")
	a.mu.Lock()
	second := append([]Question(nil), a.state.Devices[mac].Quiz...)
	a.mu.Unlock()
	if len(second) != 5 {
		t.Fatalf("第二次随机题目数量错误: %d", len(second))
	}
	same := 0
	for i := range first {
		if i < len(second) && first[i].ID == second[i].ID {
			same++
		}
	}
	if same == 5 {
		t.Fatal("第二次锁定的题目没有重新随机")
	}
}

func TestRandomCountValidation(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	body, _ := json.Marshal(map[string]interface{}{
		"mac": "AA:BB:CC:DD:EE:01", "minutes": 20, "level": "k", "random": true, "count": 99,
	})
	if res, _ := doJSON(t, srv, "POST", "/api/push", string(body), ""); res.StatusCode == 200 {
		t.Fatal("随机数量 99 应被拒绝")
	}
}

func TestDuplicateDeviceMerge(t *testing.T) {
	a := newTestApp(t)
	now := time.Now()
	old := &Device{
		MAC: "AA:BB:CC:DD:EE:11", IP: "192.168.1.60", Host: "小明的手机",
		LastSeen: now.Add(-10 * time.Minute), UsedSec: 300, Blocked: true, QuizPending: true,
		Policy: &Policy{Minutes: 30, Level: "k", Random: true, RandCount: 5},
	}
	newer := &Device{MAC: "AA:BB:CC:DD:EE:22", IP: "192.168.1.61", Host: "小明的手机", LastSeen: now}
	a.state.Devices[old.MAC] = old
	a.state.Devices[newer.MAC] = newer

	a.mergeByHost()

	if !old.Ignored {
		t.Fatal("旧 MAC 应被标记隐藏")
	}
	if newer.Policy == nil || !newer.Policy.Random || newer.UsedSec != 300 || !newer.Blocked {
		t.Fatalf("规则没有迁移到新 MAC: %+v", newer)
	}
	// 总览里只剩一台
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	_, st := doJSON(t, srv, "GET", "/api/state", "", "")
	n := 0
	for _, it := range st["devices"].([]interface{}) {
		if it.(map[string]interface{})["host"] == "小明的手机" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("重复设备应合并为 1 台，实际 %d", n)
	}
}

// 回归：同一台设备换 MAC 后，mergeByHost 每轮都跑。旧实现每轮把
// keep.LastBytes 对齐到当前计数，等于把这一轮的增量吃掉，tick 里
// delta 永远是 0 —— 表现就是「用了半小时，已用时长只涨几分钟」。
func TestMergeKeepsCounterBaseline(t *testing.T) {
	a := newTestApp(t)
	a.demo = false
	keep := &Device{
		MAC: "AA:BB:CC:DD:EE:22", IP: "192.168.1.61", Host: "小明的手机",
		LastSeen: time.Now(), LastBytes: 1000, UsedSec: 300,
		Policy: &Policy{Minutes: 30, Level: "k", Random: true, RandCount: 5},
	}
	old := &Device{
		MAC: "AA:BB:CC:DD:EE:11", IP: "192.168.1.60", Host: "小明的手机",
		LastSeen: time.Now().Add(-5 * time.Minute), Ignored: true, MergedInto: keep.MAC,
	}
	a.state.Devices[keep.MAC] = keep
	a.state.Devices[old.MAC] = old

	a.mergeByHostCounters(map[string]uint64{keep.MAC: 5000})

	if keep.LastBytes != 1000 {
		t.Fatalf("合并不该改写计数基线，LastBytes=%d", keep.LastBytes)
	}
	if !a.addUsageTick(keep, 5000) {
		t.Fatal("4KB 增量应算作在用")
	}
	if keep.LastBytes != 5000 {
		t.Fatalf("tick 后基线应推进到 5000，实际 %d", keep.LastBytes)
	}
	if keep.UsedSec != 300 || keep.Policy == nil {
		t.Fatalf("合并不该动计时/规则: %+v", keep)
	}
}

// 回归：旧 MAC 一直留在邻居表/租约里，合并必须幂等，不能再刷日志、再调 nft。
func TestMergedEntryMergeIsIdempotent(t *testing.T) {
	a := newTestApp(t)
	keep := &Device{
		MAC: "AA:BB:CC:DD:EE:22", IP: "192.168.1.61", Host: "小明的手机",
		LastSeen: time.Now(), UsedSec: 120,
		Policy: &Policy{Minutes: 20, Level: "k", Random: true, RandCount: 5},
	}
	old := &Device{
		MAC: "AA:BB:CC:DD:EE:11", IP: "192.168.1.60", Host: "小明的手机",
		LastSeen: time.Now().Add(-5 * time.Minute), Ignored: true, MergedInto: keep.MAC,
	}
	a.state.Devices[keep.MAC] = keep
	a.state.Devices[old.MAC] = old

	a.mergeByHostCounters(map[string]uint64{})
	before := len(a.state.Logs)
	for i := 0; i < 3; i++ {
		a.mergeByHostCounters(map[string]uint64{})
	}
	if len(a.state.Logs) != before {
		t.Fatalf("重复合并不该产生日志，多了 %d 条", len(a.state.Logs)-before)
	}
	if old.MergedInto != keep.MAC || !old.Ignored || keep.UsedSec != 120 {
		t.Fatalf("重复合并改坏了状态: old=%+v keep=%+v", old, keep)
	}
}

func TestRuntimeLogAPI(t *testing.T) {
	a := newTestApp(t)
	a.logf("info", "测试日志 %d", 42)
	a.logf("error", "出错了")
	srv := httptest.NewServer(a.routes())
	defer srv.Close()

	_, out := doJSON(t, srv, "GET", "/api/runtime-log?limit=10", "", "")
	logs, _ := out["logs"].([]interface{})
	if len(logs) < 2 {
		t.Fatalf("运行日志条数不足: %v", out)
	}
	first := logs[0].(map[string]interface{})
	if first["msg"] != "测试日志 42" {
		t.Fatalf("日志内容不对: %v", first)
	}
	_, filtered := doJSON(t, srv, "GET", "/api/runtime-log?level=error", "", "")
	if n := len(filtered["logs"].([]interface{})); n != 1 {
		t.Fatalf("按级别筛选错误: %d", n)
	}
}

// 试用额度按「同一台设备（主机名）」归属：同一台机器换随机 MAC 不能重领，
// 别的新设备（不同主机名）不该被牵连。
func TestGracePoolPerHost(t *testing.T) {
	a := newTestApp(t)
	a.demo = false
	a.cfg.Enabled = true
	a.cfg.AutoManage = true
	a.cfg.NewDeviceGraceMin = 5
	a.state.GraceDay = time.Now().Format("2006-01-02")

	dad := &Device{MAC: "AA:BB:CC:00:00:01", IP: "192.168.1.10", Host: "dad-phone", LastSeen: time.Now()}
	kid := &Device{MAC: "AA:BB:CC:00:00:02", IP: "192.168.1.11", Host: "kid-phone", LastSeen: time.Now()}
	kidRot := &Device{MAC: "AA:BB:CC:00:00:03", IP: "192.168.1.11", Host: "kid-phone", LastSeen: time.Now()}

	a.adoptDevice(dad)
	if dad.Policy == nil || dad.Policy.Minutes != 5 {
		t.Fatalf("新设备应拿到 5 分钟试用: %+v", dad.Policy)
	}
	a.adoptDevice(kid)
	if kid.Policy == nil || kid.Policy.Minutes != 5 {
		t.Fatalf("另一台新设备不该被牵连: %+v", kid.Policy)
	}

	// 孩子的手机把当天额度用完
	a.state.GraceSpent[graceBucket(kid)] = 300

	// 换随机 MAC：不该再拿到额度
	a.adoptDevice(kidRot)
	if kidRot.Policy == nil || kidRot.Policy.Minutes != 0 {
		t.Fatalf("同一台设备换 MAC 不该重领试用: %+v", kidRot.Policy)
	}
	if !kidRot.Probation || !kidRot.AutoAdopted {
		t.Fatal("应标记为试用期+自动纳管，便于后续继承")
	}

	// 爸爸换新手机：主机名不同，应照常拿到试用
	dad2 := &Device{MAC: "AA:BB:CC:00:00:04", IP: "192.168.1.12", Host: "dad-tablet", LastSeen: time.Now()}
	a.adoptDevice(dad2)
	if dad2.Policy == nil || dad2.Policy.Minutes != 5 {
		t.Fatalf("不同主机名的新设备应有独立试用额度: %+v", dad2.Policy)
	}
}

// autoManage 关闭时，新连上来的设备不管控；但同一 IP 上换个随机 MAC
// 接着用，要继承断网状态（否则换 MAC 就是免死金牌）。
func TestInheritRotatedWhenAutoManageOff(t *testing.T) {
	a := newTestApp(t)
	a.demo = false
	a.cfg.Enabled = true
	a.cfg.AutoManage = false
	now := time.Now()
	a.state.Devices = map[string]*Device{
		"AA:BB:CC:00:11:22": {MAC: "AA:BB:CC:00:11:22", IP: "192.168.1.20", Host: "*",
			Policy: &Policy{Minutes: 30, Level: "k"}, UsedSec: 1800, Blocked: true,
			QuizPending: true, LastSeen: now},
		"12:34:56:78:9A:BC": {MAC: "12:34:56:78:9A:BC", IP: "192.168.1.20", Host: "*",
			LastSeen: now},
	}
	a.inheritRotated()
	nw := a.state.Devices["12:34:56:78:9A:BC"]
	if nw == nil {
		t.Fatal("新 MAC 条目丢了")
	}
	if !nw.Blocked || !nw.QuizPending {
		t.Fatalf("同 IP 换 MAC 应继承断网: blocked=%v quiz=%v", nw.Blocked, nw.QuizPending)
	}
	if nw.UsedSec != 1800 {
		t.Fatalf("应继承已用时长: %d", nw.UsedSec)
	}
	if !contains(nw.OldMACs, "AA:BB:CC:00:11:22") {
		t.Fatalf("旧 MAC 应记入 oldMacs: %v", nw.OldMACs)
	}
}

// 题库清洗：答案不在选项里、选项太少、重复的题都要丢掉
func TestNormalizeBank(t *testing.T) {
	in := []Question{
		{Type: "count", Level: "k", Prompt: "好题", Options: []string{"1", "2"}, Answer: "2"},
		{Type: "count", Level: "k", Prompt: "坏题", Options: []string{"1", "2"}, Answer: "9"},
		{Type: "count", Level: "k", Prompt: "只有一个选项", Options: []string{"1"}, Answer: "1"},
		{Type: "count", Level: "k", Prompt: "好题", Options: []string{"1", "2"}, Answer: "2"},
		{Type: "nope", Level: "k", Prompt: "未知题型", Options: []string{"1", "2"}, Answer: "1"},
	}
	out := normalizeBank(in)
	if len(out) != 1 || out[0].Prompt != "好题" {
		t.Fatalf("清洗结果不对: %+v", out)
	}
	if out[0].Label == "" || out[0].Level != "k" {
		t.Fatalf("标签/难度没补上: %+v", out[0])
	}
}

// 无线接口枚举：只认带 phy80211 的 AP 口，mesh/有线口排除
func TestWifiIfacesFakeRoot(t *testing.T) {
	root := t.TempDir()
	mk := func(name string, phy bool, typ string) {
		if phy {
			os.MkdirAll(filepath.Join(root, name, "phy80211"), 0o755)
		} else {
			os.MkdirAll(filepath.Join(root, name), 0o755)
		}
		os.WriteFile(filepath.Join(root, name, "type"), []byte(typ+"\n"), 0o644)
	}
	mk("phy0-ap0", true, "1")
	mk("phy0-mesh0", true, "1")
	mk("br-lan", false, "1")
	t.Setenv("QUIZGATE_WIFI_SYSFS", root)
	got := wifiIfaces()
	if len(got) != 1 || got[0] != "phy0-ap0" {
		t.Fatalf("接口枚举不对: %v", got)
	}
}

// 关联表解析：iw 优先，iwinfo 兜底；解析不出返回 ok=false
func TestStationsOf(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755)
	}
	// 只有 iwinfo 的精简固件
	write("iw", "#!/bin/sh\nexit 1\n")
	write("iwinfo", "#!/bin/sh\necho 'AA:BB:CC:00:11:22  -55 dBm / -95 dBm (SNR 40)  120 ms ago'\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	m, ok := stationsOf("phy0-ap0")
	if !ok || !m["AA:BB:CC:00:11:22"] {
		t.Fatalf("iwinfo 兜底失败: ok=%v m=%v", ok, m)
	}
	write("iw", "#!/bin/sh\necho 'Station f6:a1:84:10:07:ab (on phy0-ap0)'\necho '	inactive time:	100 ms'\n")
	m, ok = stationsOf("phy0-ap0")
	if !ok || !m["F6:A1:84:10:07:AB"] {
		t.Fatalf("iw 解析失败: ok=%v m=%v", ok, m)
	}
}

// 没连着 Wi-Fi 的设备：隐藏（connected=false），状态显示未连接
func TestViewHidesWiFiDisconnected(t *testing.T) {
	a := &App{
		state:     State{Devices: map[string]*Device{}},
		wifiAssoc: map[string]bool{"F6:A1:84:10:07:AB": true},
		wifiKnown: true,
	}
	on := &Device{MAC: "F6:A1:84:10:07:AB", LastSeen: time.Now()}
	off := &Device{MAC: "AA:BB:CC:00:11:22", LastSeen: time.Now()}
	a.state.Devices[on.MAC], a.state.Devices[off.MAC] = on, off
	if v := a.view(on); !v.Connected || !v.Wifi {
		t.Fatalf("连着 Wi-Fi 却被隐藏: %+v", v)
	}
	if v := a.view(off); v.Connected || v.StatusText != "未连接" {
		t.Fatalf("没连 Wi-Fi 没隐藏: %+v", v)
	}
	// 换了 MAC：旧 MAC 连着也算连着
	rot := &Device{MAC: "11:22:33:44:55:66", OldMACs: []string{"F6:A1:84:10:07:AB"}}
	if v := a.view(rot); !v.Connected {
		t.Fatalf("旧 MAC 关联未继承: %+v", v)
	}
}

// 新题型：职业分辨 / 生活辨别，两个难度都要能出题、答案在选项里
func TestJobAndLifeTypes(t *testing.T) {
	for _, level := range []string{"k", "p"} {
		for _, typ := range []string{"job", "life"} {
			seen := map[string]bool{}
			for i := 0; i < 60; i++ {
				q := genQuestionAt(level, typ)
				if q.Prompt == "" || q.Answer == "" || q.Hint == "" {
					t.Fatalf("%s/%s 题目不完整: %+v", level, typ, q)
				}
				if len(q.Options) != 4 {
					t.Fatalf("%s/%s 应该是 4 个选项，实际 %d", level, typ, len(q.Options))
				}
				if !contains(q.Options, q.Answer) {
					t.Fatalf("%s/%s 答案 %q 不在选项 %v", level, typ, q.Answer, q.Options)
				}
				if q.Level != level {
					t.Fatalf("%s/%s Level 应为 %s，实际 %s", level, typ, level, q.Level)
				}
				if typ == "job" {
					want := "/img/job_" + jobKeys[q.Answer] + ".jpg"
					if q.Visual != want {
						t.Fatalf("job 题「%s」配图应为 %s，实际 %q", q.Answer, want, q.Visual)
					}
					if _, err := webFiles.ReadFile("web" + want); err != nil {
						t.Fatalf("配图文件缺失 %s: %v", want, err)
					}
				}
				seen[q.Answer] = true
			}
			if len(seen) < 3 {
				t.Fatalf("%s/%s 出题重复率太高，只出现 %d 种答案", level, typ, len(seen))
			}
		}
	}
}

// 老配置升级后应自动补上两个新题型
func TestSchemaMigrationAddsNewTypes(t *testing.T) {
	a := newTestApp(t)
	dir := t.TempDir()
	a.dataDir = dir
	a.cfg = Config{Enabled: true, Schema: 4, Types: map[string][]string{"k": {"count", "add"}, "p": {"mul"}}}
	a.saveConfig()
	b := &App{dataDir: dir, state: State{Devices: map[string]*Device{}}, demo: true, dryRun: true}
	b.loadConfig()
	for lvl, want := range map[string]string{"k": "job", "p": "life"} {
		if !contains(b.cfg.Types[lvl], want) {
			t.Fatalf("%s 的题型没有补上 %s: %v", lvl, want, b.cfg.Types[lvl])
		}
	}
	if b.cfg.Schema != configSchema {
		t.Fatalf("schema 应升到 %d，实际 %d", configSchema, b.cfg.Schema)
	}
}

func TestImgOverrideUploadAndReset(t *testing.T) {
	a := newTestApp(t)
	h := a.routes()

	// 1) 没有磁盘覆盖时回落到内嵌图
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/img/job_doctor.jpg", nil))
	if rec.Code != 200 || rec.Body.Len() == 0 {
		t.Fatalf("内嵌图没取到：code=%d len=%d", rec.Code, rec.Body.Len())
	}
	embedded := rec.Body.Bytes()

	// 2) 上传一张 800x600 的 PNG，应被裁成 320x240 的 JPEG
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	src := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for i := 0; i < 800*600; i++ {
		src.Pix[i*4] = 200
		src.Pix[i*4+1] = 40
		src.Pix[i*4+2] = 40
		src.Pix[i*4+3] = 255
	}
	if err := png.Encode(fw, src); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/api/img?name=job_doctor.jpg", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("上传失败 %d %s", rec.Code, rec.Body.String())
	}

	onDisk, err := os.ReadFile(filepath.Join(a.dataDir, "img", "job_doctor.jpg"))
	if err != nil || len(onDisk) == 0 {
		t.Fatalf("磁盘没写出来：%v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(onDisk))
	if err != nil {
		t.Fatalf("不是合法 JPEG：%v", err)
	}
	if b := img.Bounds(); b.Dx() != imgWidth || b.Dy() != imgHeight {
		t.Fatalf("尺寸应为 %dx%d，实际 %dx%d", imgWidth, imgHeight, b.Dx(), b.Dy())
	}

	// 3) 再取图应拿到磁盘版本，而不是内嵌
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/img/job_doctor.jpg", nil))
	if bytes.Equal(rec.Body.Bytes(), embedded) {
		t.Fatal("覆盖后仍返回内嵌图")
	}

	// 4) 非法文件名要被拒
	req = httptest.NewRequest("POST", "/api/img?name=../etc/passwd", &buf)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Fatal("非法文件名不该通过")
	}

	// 5) reset 回到内嵌图
	req = httptest.NewRequest("POST", "/api/img?name=job_doctor.jpg&action=reset", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("reset 失败 %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/img/job_doctor.jpg", nil))
	if !bytes.Equal(rec.Body.Bytes(), embedded) {
		t.Fatal("reset 后没有回到内嵌图")
	}
}

// 每一道生成的题都必须有图或动画：幼儿园/小学、每种题型都抽查一遍。
func TestEveryGeneratedQuestionHasVisualOrScene(t *testing.T) {
	for _, lv := range []string{"k", "p"} {
		for _, ty := range levelTypes[lv] {
			for i := 0; i < 30; i++ {
				q := genQuestionAt(lv, ty)
				hasImg := strings.HasPrefix(q.Visual, "/img/")
				if q.Scene == nil && !hasImg {
					t.Fatalf("%s/%s 第 %d 次生成既没配图也没动画：%q", lv, ty, i, q.Prompt)
				}
				if q.Scene != nil && q.Scene.Kind == "" {
					t.Fatalf("%s/%s 场景缺 kind：%q", lv, ty, q.Prompt)
				}
			}
		}
	}
}

func TestNormScene(t *testing.T) {
	if normScene(nil) != nil {
		t.Fatal("nil 应该还是 nil")
	}
	if normScene(&Scene{Kind: "unknown-kind"}) != nil {
		t.Fatal("不认识的 kind 应该丢掉")
	}
	s := normScene(&Scene{Kind: " SUM ", Op: "-", A: 999, B: -3, Glyph: "🍎🍎🍎🍎🍎🍎🍎🍎🍎🍎🍎"})
	if s == nil {
		t.Fatal("合法 kind 不该被丢")
	}
	if s.Kind != "sum" || s.Op != "-" {
		t.Fatalf("kind/op 没归一：%q %q", s.Kind, s.Op)
	}
	if s.A != 24 || s.B != 0 {
		t.Fatalf("数字没夹住：a=%d b=%d", s.A, s.B)
	}
	if len([]rune(s.Glyph)) > 8 {
		t.Fatalf("图形太长：%d 个字符", len([]rune(s.Glyph)))
	}

	big := normScene(&Scene{Kind: "shapes", Glyphs: []string{"○", " ", "△", "□", "★", "1", "2", "3", "4", "5", "6", "7", "8", "9"}})
	if len(big.Glyphs) > 12 {
		t.Fatalf("glyphs 没截断：%d", len(big.Glyphs))
	}
	for _, g := range big.Glyphs {
		if strings.TrimSpace(g) == "" {
			t.Fatal("空白 glyph 应该被过滤")
		}
	}
}

// 题库里带 scene 的题，下发给孩子端时必须把 scene 一起带下去。
func TestPublicQuestionsCarryScene(t *testing.T) {
	qs := normalizeBank([]Question{{
		Type: "add", Prompt: "2 加 3 等于几？", Options: []string{"4", "5", "6"}, Answer: "5",
		Scene: &Scene{Kind: "sum", Op: "+", A: 2, B: 3, Glyph: "🍎"},
	}})
	if len(qs) != 1 {
		t.Fatalf("题目被误删：%d", len(qs))
	}
	if qs[0].Scene == nil || qs[0].Scene.A != 2 || qs[0].Scene.B != 3 {
		t.Fatalf("scene 没保留：%+v", qs[0].Scene)
	}
	pub := publicQuestions(qs)
	sc, ok := pub[0]["scene"].(*Scene)
	if !ok || sc == nil || sc.Kind != "sum" {
		t.Fatalf("下发数据里没有 scene：%#v", pub[0]["scene"])
	}
}

// 答错必须记账：家长端「错题」页要能看到选了啥、正确答案是啥
func TestMistakesRecordedAndListed(t *testing.T) {
	a := newTestApp(t)
	srv := httptest.NewServer(a.routes())
	defer srv.Close()

	qs := genBank("k", []string{"add", "count"}, 2)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": qs})
	if res, _ := doJSON(t, srv, "POST", "/api/push", string(b), ""); res.StatusCode != 200 {
		t.Fatalf("推送失败: %d", res.StatusCode)
	}
	if res, _ := doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/lock", "{}", ""); res.StatusCode != 200 {
		t.Fatalf("锁定失败: %d", res.StatusCode)
	}

	q := qs[0]
	wrong := q.Options[0]
	if wrong == q.Answer {
		wrong = q.Options[1]
	}
	cb, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "id": q.ID, "choice": wrong})
	if _, chk := doJSON(t, srv, "POST", "/api/quiz/check", string(cb), ""); chk["ok"] != false {
		t.Fatalf("错误答案应判错: %v", chk)
	}

	d := a.state.Devices["AA:BB:CC:DD:EE:01"]
	if d.WrongTotal != 1 {
		t.Fatalf("答错计数应为 1，实际 %d", d.WrongTotal)
	}
	if len(d.Mistakes) != 1 {
		t.Fatalf("应该有 1 条错题，实际 %d", len(d.Mistakes))
	}
	m := d.Mistakes[0]
	if m.QID != q.ID || m.Choice != wrong || m.Answer != q.Answer || m.Prompt != q.Prompt || m.Device == "" {
		t.Fatalf("错题字段不全: %+v", m)
	}
	if m.At.IsZero() {
		t.Fatal("错题时间没记")
	}

	// 答对不该再记一条
	cb, _ = json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "id": q.ID, "choice": q.Answer})
	if _, chk := doJSON(t, srv, "POST", "/api/quiz/check", string(cb), ""); chk["ok"] != true {
		t.Fatalf("正确答案应判对: %v", chk)
	}
	if len(d.Mistakes) != 1 || d.WrongTotal != 1 {
		t.Fatalf("答对后不该新增错题: %d 条 / 计数 %d", len(d.Mistakes), d.WrongTotal)
	}

	// 家长端列表
	_, out := doJSON(t, srv, "GET", "/api/mistakes", "", "")
	if out["total"].(float64) != 1 {
		t.Fatalf("错题总数应为 1: %v", out["total"])
	}
	items := out["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("错题列表应为 1 条: %d", len(items))
	}
	it := items[0].(map[string]interface{})
	if it["prompt"] != q.Prompt || it["choice"] != wrong || it["answer"] != q.Answer {
		t.Fatalf("列表字段不对: %v", it)
	}

	// 清空
	if _, clr := doJSON(t, srv, "POST", "/api/mistakes", "{}", ""); clr["ok"] != true {
		t.Fatalf("清空失败: %v", clr)
	}
	_, out = doJSON(t, srv, "GET", "/api/mistakes", "", "")
	if out["total"].(float64) != 0 || len(out["items"].([]interface{})) != 0 {
		t.Fatalf("清空后应为空: %v", out)
	}
	if d.WrongTotal != 0 {
		t.Fatalf("清空后计数也应归零: %d", d.WrongTotal)
	}
}

// ---- 内置读音（/audio）覆盖自检 ----
// 设备自带语音引擎在国产平板 / captive portal WebView 里经常没有声音，
// 所以读题靠 web/audio 里预先生成的语音片段。这里守住两件事：
// 1) index.json 存在且引用的文件都在二进制里（不会 404）；
// 2) 生成器会出的每一道题（题干 + 选项）都能整句或按数字切段凑出读音。
// 改了 genQuestionAt 的文案却没重跑 tools/gen_audio.py，这里就会红。

var audioSym = strings.NewReplacer(
	"○", "圆形", "●", "圆形", "◯", "圆形", "⚪", "圆形",
	"△", "三角形", "▲", "三角形", "🔺", "三角形", "🔻", "三角形",
	"■", "正方形", "□", "正方形", "◻", "正方形",
	"★", "星星", "☆", "星星",
	"×", "乘", "÷", "除以", "+", "加", "=", "等于",
	"🍎", "苹果", "🍌", "香蕉", "🍇", "葡萄", "🐟", "鱼", "🐱", "小猫", "🐶", "小狗",
	"☀️", "太阳", "☀", "太阳", "⭐", "星星", "🌙", "月亮",
	"🔴", "红色", "🔵", "蓝色", "🟢", "绿色",
)

func audioNorm(s string) string {
	s = audioSym.Replace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 0x1F000 && r <= 0x1FAFF,
			r >= 0x2600 && r <= 0x27BF,
			r >= 0x2B00 && r <= 0x2BFF,
			r >= 0x2190 && r <= 0x21FF,
			r >= 0x1F1E6 && r <= 0x1F1FF,
			r == 0xFE0F, r == 0x200D:
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func audioFrags(s string) []string {
	s = audioNorm(s)
	var out []string
	var buf []rune
	flush := func() {
		v := strings.TrimSpace(string(buf))
		buf = buf[:0]
		if v == "" {
			return
		}
		for _, r := range v {
			if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= 0x4E00 && r <= 0x9FFF) {
				out = append(out, v)
				return
			}
		}
	}
	inNum := false
	num := []rune{}
	closeNum := func() {
		if len(num) > 0 {
			out = append(out, string(num))
			num = num[:0]
		}
		inNum = false
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			flush()
			inNum = true
			num = append(num, r)
			continue
		}
		if inNum {
			closeNum()
		}
		buf = append(buf, r)
	}
	closeNum()
	flush()
	return out
}

func audioIndex(t *testing.T) map[string]string {
	t.Helper()
	raw, err := webFiles.ReadFile("web/audio/index.json")
	if err != nil {
		t.Fatalf("读不到 web/audio/index.json：%v（先跑 tools/gen_audio.py）", err)
	}
	var idx map[string]string
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("index.json 解析失败：%v", err)
	}
	if len(idx) < 300 {
		t.Fatalf("读音表只有 %d 条，太少，reading 会大面积退回设备嗓音", len(idx))
	}
	return idx
}

func audioPlayable(idx map[string]string, text string) bool {
	n := audioNorm(text)
	if n == "" {
		return true // 只有图标/标点的选项不用念
	}
	if _, ok := idx[n]; ok {
		return true
	}
	frags := audioFrags(n)
	if len(frags) == 0 {
		return false
	}
	for _, f := range frags {
		if _, ok := idx[f]; !ok {
			return false
		}
	}
	return true
}

// 给 tools/gen_audio.py 导出「孩子端会念到的所有文本」清单：
//
//	QG_DUMP_TEXTS=/tmp/gen_texts.json go test -run TestDumpSpeakableTexts
//
// 改了 jobCards / lifeCards / genQuestionAt 的文案后重跑一次，再跑 gen_audio.py 补语音。
func TestDumpSpeakableTexts(t *testing.T) {
	out := os.Getenv("QG_DUMP_TEXTS")
	if out == "" {
		t.Skip("未设置 QG_DUMP_TEXTS，跳过导出")
	}
	set := map[string]bool{}
	add := func(s string) {
		if strings.TrimSpace(s) != "" {
			set[s] = true
		}
	}
	for _, c := range jobCards {
		add(c.clue)
		add(c.name)
	}
	for _, c := range lifeCards {
		add(c.prompt)
		add(c.answer)
		for _, w := range c.wrong {
			add(w)
		}
	}
	for _, lv := range []string{"k", "p"} {
		for _, typ := range levelTypes[lv] {
			for i := 0; i < 60; i++ {
				q := genQuestionAt(lv, typ)
				add(q.Prompt)
				for _, o := range q.Options {
					add(o)
				}
			}
		}
	}
	texts := make([]string, 0, len(set))
	for k := range set {
		texts = append(texts, k)
	}
	sort.Strings(texts)
	b, err := json.MarshalIndent(map[string]interface{}{"texts": texts}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("导出 %d 条文本 → %s", len(texts), out)
}

func TestAudioIndexFilesExist(t *testing.T) {
	idx := audioIndex(t)
	for text, file := range idx {
		if _, err := webFiles.ReadFile("web/audio/" + file); err != nil {
			t.Fatalf("读音表里的文件缺失：%q → %s", text, file)
		}
	}
}

func TestEveryGeneratedQuestionIsSpeakable(t *testing.T) {
	idx := audioIndex(t)
	for _, lv := range []string{"k", "p"} {
		for _, typ := range levelTypes[lv] {
			for i := 0; i < 12; i++ {
				q := genQuestionAt(lv, typ)
				if !audioPlayable(idx, q.Prompt) {
					t.Fatalf("%s/%s 题干没有读音：%q", lv, typ, q.Prompt)
				}
				for _, o := range q.Options {
					if !audioPlayable(idx, o) {
						t.Fatalf("%s/%s 选项没有读音：%q（题干 %q）", lv, typ, o, q.Prompt)
					}
				}
				// 客户端念选项时会先说「请选择：」，这句是运行时拼的，得单独有
				if _, ok := idx[audioNorm("请选择：")]; !ok {
					t.Fatalf("读音表缺少「请选择：」，选项念不出来")
				}
			}
		}
	}
}

// 错题上限 60 条，不能把 state.json 撑爆
func TestMistakesCapped(t *testing.T) {
	var list []Mistake
	for i := 0; i < 100; i++ {
		list = appendMistakes(list, Mistake{QID: "q", Choice: "1", At: time.Now()})
	}
	if len(list) != maxMistakes {
		t.Fatalf("错题上限应为 %d，实际 %d", maxMistakes, len(list))
	}
	merged := mergeMistakes([]Mistake{{QID: "a", Choice: "1"}}, []Mistake{{QID: "b", Choice: "2"}})
	if len(merged) != 2 {
		t.Fatalf("归并后应有 2 条: %d", len(merged))
	}
}

func TestUnanswerableQuestionNeverServed(t *testing.T) {
	// 题库里混进「答案不在选项里」的坏题时，孩子怎么点都会被判错，
	// 下发前必须踢掉并补新题，判定和交卷用同一份
	a := newTestApp(t)
	badQ := Question{ID: "bad1", Type: "add", Level: "k", Prompt: "1 加 1 等于几？",
		Options: []string{"7", "8", "9"}, Answer: "2"}
	goodQ := Question{ID: "good1", Type: "add", Level: "k", Prompt: "2 加 2 等于几？",
		Options: []string{"4", "5", "6"}, Answer: "4"}
	a.state.Devices["AA:BB:CC:DD:EE:01"] = &Device{MAC: "AA:BB:CC:DD:EE:01",
		Policy: &Policy{Minutes: 30, Level: "k", Random: false, Questions: []Question{badQ, goodQ}}}

	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/lock", "{}", "")
	_, quiz := doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "")
	list, _ := quiz["questions"].([]interface{})
	if len(list) != 2 {
		t.Fatalf("坏题被换掉后仍应有 2 题, 实际 %d", len(list))
	}
	for _, it := range list {
		q := it.(map[string]interface{})
		opts := q["options"].([]interface{})
		if len(opts) < 2 {
			t.Fatalf("选项太少: %v", q)
		}
		if q["id"] == "bad1" {
			t.Fatal("答案不在选项里的坏题不该下发")
		}
	}
	// 交卷要用换过之后的题，不能拿坏题卡住孩子
	saved := a.state.Devices["AA:BB:CC:DD:EE:01"].Quiz
	for _, q := range saved {
		if q.ID == "bad1" {
			t.Fatal("设备上存的题目也应同步剔除坏题")
		}
		if !answerable(q) {
			t.Fatalf("设备上的题目必须可答对: %v", q)
		}
	}
}

func TestSceneLayoutRules(t *testing.T) {
	// 左右对比必须分开并带标签；数目大时要降级/方阵，别把选项挤出屏幕
	sc, _ := webFiles.ReadFile("web/scene.js")
	s := string(sc)
	for _, want := range []string{"scn-side", "左边", "右边", "scn-grp", "scn-rows", "scn-num"} {
		if !strings.Contains(s, want) {
			t.Fatalf("scene.js 缺少布局要素 %q", want)
		}
	}
	css, _ := webFiles.ReadFile("web/scene.css")
	c := string(css)
	for _, want := range []string{".scn-cmp{display:flex;flex-direction:row", ".scn-grp.grid", ".scn-rows"} {
		if !strings.Contains(c, want) {
			t.Fatalf("scene.css 缺少布局规则 %q", want)
		}
	}
}

func TestIDsNeverCollide(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20000; i++ {
		id := newID()
		if seen[id] {
			t.Fatalf("题目 ID 撞了: %s", id)
		}
		seen[id] = true
	}
}

func TestSpeakEveryDefaultShortened(t *testing.T) {
	// v8：老默认 12 秒对小孩太长，升级时自动缩到 5 秒；
	// 但家长自己调过的秒数（比如 9 秒）必须原封不动。
	for _, tc := range []struct{ saved, want int }{{12, defaultSpeakEvery}, {9, 9}, {0, 0}, {30, 30}} {
		a := newTestApp(t)
		a.cfg.Schema = 7
		a.cfg.SpeakEvery = tc.saved
		a.saveConfig()
		a.cfg = Config{}
		a.loadConfig()
		if a.cfg.Schema != configSchema {
			t.Fatalf("迁移后 schema 应为 %d, 实际 %d", configSchema, a.cfg.Schema)
		}
		if a.cfg.SpeakEvery != tc.want {
			t.Fatalf("saved=%d 迁移后应 %d, 实际 %d", tc.saved, tc.want, a.cfg.SpeakEvery)
		}
	}
	// 全新安装（无配置文件）也要是短间隔
	a := newTestApp(t)
	a.cfg = Config{}
	a.loadConfig()
	if a.cfg.SpeakEvery != defaultSpeakEvery {
		t.Fatalf("全新安装默认应为 %d 秒, 实际 %d", defaultSpeakEvery, a.cfg.SpeakEvery)
	}
}

func TestSoundSettingsReachKidPage(t *testing.T) {
	// 老配置（schema 5，没有 sound/speak）启动后应该默认开声音，且版本升到 6
	a := newTestApp(t)
	a.cfg.Schema = 5
	a.cfg.Sound, a.cfg.Speak = false, false
	a.saveConfig()
	a.cfg = Config{}
	a.loadConfig()
	if a.cfg.Schema != configSchema || !a.cfg.Sound || !a.cfg.Speak {
		t.Fatalf("老配置迁移应默认开声音: schema=%d sound=%v speak=%v", a.cfg.Schema, a.cfg.Sound, a.cfg.Speak)
	}
	if a.cfg.SpeakEvery != defaultSpeakEvery {
		t.Fatalf("老配置迁移应默认 %d 秒重念一遍, 实际 %d", defaultSpeakEvery, a.cfg.SpeakEvery)
	}

	srv := httptest.NewServer(a.routes())
	defer srv.Close()

	qs := genBank("k", []string{"add", "count"}, 2)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": qs})
	doJSON(t, srv, "POST", "/api/push", string(b), "")
	doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/lock", "{}", "")

	_, quiz := doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "")
	if quiz["state"] != "locked" {
		t.Fatalf("应进入答题页: %v", quiz["state"])
	}
	if quiz["sound"] != true || quiz["speak"] != true {
		t.Fatalf("答题页应下发默认开声音: sound=%v speak=%v", quiz["sound"], quiz["speak"])
	}
	if quiz["speakEvery"] != float64(defaultSpeakEvery) {
		t.Fatalf("答题页应下发默认 %d 秒重念间隔, 实际 %v", defaultSpeakEvery, quiz["speakEvery"])
	}

	// 家长关掉两个开关后，孩子端必须收到 false
	cb, _ := json.Marshal(map[string]interface{}{
		"enabled": true, "lan": "br-lan", "defaultMinutes": 30, "portalPort": 8080,
		"sound": false, "speak": false, "speakEvery": 0, "schema": 7,
	})
	if res, _ := doJSON(t, srv, "POST", "/api/config", string(cb), ""); res.StatusCode != 200 {
		t.Fatalf("保存设置失败: %d", res.StatusCode)
	}
	if a.cfg.Sound || a.cfg.Speak {
		t.Fatal("保存后应为关闭")
	}
	_, quiz = doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "")
	if quiz["sound"] != false || quiz["speak"] != false {
		t.Fatalf("关掉后孩子端应收到 false: sound=%v speak=%v", quiz["sound"], quiz["speak"])
	}
	if quiz["speakEvery"] != float64(0) {
		t.Fatalf("填 0 应表示只念一次, 实际 %v", quiz["speakEvery"])
	}
	// 超范围的值要夹回来，不能让家长填 99999 秒把设备念疯
	if a.cfg.SpeakEvery != 0 {
		t.Fatalf("保存 0 应保持 0, 实际 %d", a.cfg.SpeakEvery)
	}
	cb2, _ := json.Marshal(map[string]interface{}{
		"enabled": true, "lan": "br-lan", "defaultMinutes": 30, "portalPort": 8080,
		"sound": true, "speak": true, "speakEvery": 9999, "schema": 7,
	})
	doJSON(t, srv, "POST", "/api/config", string(cb2), "")
	if a.cfg.SpeakEvery != 300 {
		t.Fatalf("9999 秒应夹到上限 300, 实际 %d", a.cfg.SpeakEvery)
	}
	// 孩子端要真有「发呆重念」的逻辑
	kd, _ := webFiles.ReadFile("web/kid.js")
	if !strings.Contains(string(kd), "startIdleSpeak") || !strings.Contains(string(kd), "speakEvery") {
		t.Fatal("kid.js 缺少发呆重念逻辑")
	}
	// 手机浏览器不允许页面自动出声：必须有「听题目」按钮，等孩子碰一下
	if !strings.Contains(string(kd), "say-btn") {
		t.Fatal("kid.js 缺少「听题目」按钮")
	}
	sd, _ := webFiles.ReadFile("web/sound.js")
	if !strings.Contains(string(sd), "gestured") || !strings.Contains(string(sd), "userActivation") {
		t.Fatal("sound.js 必须先等用户手势再出声，否则手机上一句都不念")
	}
	// 进页面就念，而且题干念完要念选项
	if !strings.Contains(string(sd), "请选择：") || !strings.Contains(string(kd), "S.ask(") {
		t.Fatal("读题要念题干 + 选项（ask）")
	}
	if !strings.Contains(string(kd), "tap-hint") || !strings.Contains(string(sd), "onNeedTap") {
		t.Fatal("自动播放被浏览器拦下时要有「点一下」提示")
	}

	// 两个页面都要引到 sound.js，嵌入资源里也得真有这个文件
	for _, f := range []string{"web/kid.html", "web/index.html"} {
		b, err := webFiles.ReadFile(f)
		if err != nil {
			t.Fatalf("%s 读不到: %v", f, err)
		}
		if !strings.Contains(string(b), "/sound.js") {
			t.Fatalf("%s 没引入 /sound.js", f)
		}
	}
	js, err := webFiles.ReadFile("web/sound.js")
	if err != nil || len(js) < 800 {
		t.Fatalf("sound.js 没内嵌或内容为空: %v", err)
	}
	if !strings.Contains(string(js), "AudioContext") || !strings.Contains(string(js), "speechSynthesis") {
		t.Fatal("sound.js 应同时有合成音效和语音读题")
	}
	// 设备连语音引擎都没有时，不能一直显示「点一下屏幕，我来读题」骗人
	if !strings.Contains(string(js), "onNoVoice") || !strings.Contains(string(js), "voiceCount") {
		t.Fatal("sound.js 缺少「没有语音引擎」的识别与提示")
	}
}

// ---------- 答题漏洞管控：首答即定 + 错题重做轮 ----------

func strictApp(t *testing.T) (*App, *httptest.Server) {
	t.Helper()
	a := newTestApp(t)
	a.cfg.QuizStrict = true
	srv := httptest.NewServer(a.routes())
	t.Cleanup(srv.Close)
	qs := genBank("k", []string{"count", "add", "shape"}, 3)
	b, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "minutes": 30, "questions": qs})
	if res, _ := doJSON(t, srv, "POST", "/api/push", string(b), ""); res.StatusCode != 200 {
		t.Fatalf("推送失败: %d", res.StatusCode)
	}
	if res, _ := doJSON(t, srv, "POST", "/api/device/AA:BB:CC:DD:EE:01/lock", "{}", ""); res.StatusCode != 200 {
		t.Fatalf("锁定失败: %d", res.StatusCode)
	}
	return a, srv
}

func checkQ(t *testing.T, srv *httptest.Server, id, choice string, round int) map[string]interface{} {
	t.Helper()
	body, _ := json.Marshal(map[string]interface{}{
		"mac": "AA:BB:CC:DD:EE:01", "id": id, "choice": choice, "round": round, "ms": 3200,
	})
	_, out := doJSON(t, srv, "POST", "/api/quiz/check", string(body), "")
	return out
}

func wrongAnswer(q Question) string {
	for _, o := range q.Options {
		if o != q.Answer {
			return o
		}
	}
	return q.Answer
}

// 首轮答错后，同一题再点（不管点对点错）都必须被拒；
// 刷新页面重来也绕不过，因为记账在服务端。
func TestStrictFirstAnswerIsFinal(t *testing.T) {
	a, srv := strictApp(t)
	_, quiz := doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "192.168.1.50:5555")
	if quiz["strict"] != true {
		t.Fatalf("答题页应标记严格模式: %v", quiz)
	}
	qs := quizQuestions(a.state.Devices["AA:BB:CC:DD:EE:01"])
	q := qs[0]

	if out := checkQ(t, srv, q.ID, wrongAnswer(q), 1); out["ok"] != false || out["final"] != true {
		t.Fatalf("首轮答错应判错并本轮作废: %v", out)
	}
	// 点对也不算：这一题这轮已经用掉了唯一一次机会
	if out := checkQ(t, srv, q.ID, q.Answer, 1); out["dup"] != true || out["ok"] != false {
		t.Fatalf("同一题首轮的第二次尝试必须被拒: %v", out)
	}
	// 重做轮之前，直接用正确答案重放也算重放（round 2 还未开放）
	if out := checkQ(t, srv, q.ID, q.Answer, 2); out["dup"] != true {
		t.Fatalf("重做轮尚未开始就答题应被拒: %v", out)
	}
	// 刷新答题页，服务端仍然记着这题已经答过
	_, quiz2 := doJSON(t, srv, "GET", "/api/quiz?mac=AA:BB:CC:DD:EE:01", "", "192.168.1.50:5555")
	marks, _ := quiz2["marks"].(map[string]interface{})
	if marks[q.ID] != float64(markRetry) {
		t.Fatalf("刷新后应保留答题记录: %v", quiz2["marks"])
	}
}

// 只答了一部分就交卷，不给过；首轮错的题进重做轮，重做答对才放行。
func TestStrictRedoRound(t *testing.T) {
	a, srv := strictApp(t)
	qs := quizQuestions(a.state.Devices["AA:BB:CC:DD:EE:01"])

	// 一题都没答就交卷
	if _, out := doJSON(t, srv, "POST", "/api/quiz/submit", `{"mac":"AA:BB:CC:DD:EE:01","answers":{}}`, ""); out["need"] != "answer" {
		t.Fatalf("没答完不该放行: %v", out)
	}

	// 第一题答错，其余答对
	checkQ(t, srv, qs[0].ID, wrongAnswer(qs[0]), 1)
	for _, q := range qs[1:] {
		if out := checkQ(t, srv, q.ID, q.Answer, 1); out["ok"] != true {
			t.Fatalf("答对却没判对: %v", out)
		}
	}
	// 交卷：应要求重做那一道
	_, out := doJSON(t, srv, "POST", "/api/quiz/submit", `{"mac":"AA:BB:CC:DD:EE:01","answers":{}}`, "")
	if out["need"] != "redo" {
		t.Fatalf("应进错题重做轮: %v", out)
	}
	redo, _ := out["redo"].([]interface{})
	if len(redo) != 1 || redo[0] != qs[0].ID {
		t.Fatalf("重做题应只有首轮答错的那道: %v", out["redo"])
	}
	if a.state.Devices["AA:BB:CC:DD:EE:01"].Blocked != true {
		t.Fatal("重做轮之前不该解锁")
	}

	// 重做答对 → 放行
	if o := checkQ(t, srv, qs[0].ID, qs[0].Answer, 2); o["ok"] != true {
		t.Fatalf("重做答对应判对: %v", o)
	}
	_, out = doJSON(t, srv, "POST", "/api/quiz/submit", `{"mac":"AA:BB:CC:DD:EE:01","answers":{}}`, "")
	if out["ok"] != true {
		t.Fatalf("重做后应交卷通过: %v", out)
	}
	d := a.state.Devices["AA:BB:CC:DD:EE:01"]
	if d.Blocked || d.Passed != 1 || d.Round != 2 {
		t.Fatalf("放行后状态不对: %+v", d)
	}
	// 通过一轮后本轮记账要清空，下一轮重新开始
	if len(d.QuizMarks) != 0 || d.Quiz != nil {
		t.Fatalf("通过后应清掉本轮记录: %v", d.QuizMarks)
	}
}

// 重做也错：放行但记账，并把正确答案交回页面给孩子看。
func TestStrictRedoMissedStillPasses(t *testing.T) {
	a, srv := strictApp(t)
	qs := quizQuestions(a.state.Devices["AA:BB:CC:DD:EE:01"])
	bad := wrongAnswer(qs[0])
	checkQ(t, srv, qs[0].ID, bad, 1)
	for _, q := range qs[1:] {
		checkQ(t, srv, q.ID, q.Answer, 1)
	}
	if _, out := doJSON(t, srv, "POST", "/api/quiz/submit", `{"mac":"AA:BB:CC:DD:EE:01","answers":{}}`, ""); out["need"] != "redo" {
		t.Fatalf("应进重做轮: %v", out)
	}
	out := checkQ(t, srv, qs[0].ID, bad, 2)
	if out["missed"] != true || out["answer"] != qs[0].Answer {
		t.Fatalf("重做仍错应给答案和讲解: %v", out)
	}
	_, fin := doJSON(t, srv, "POST", "/api/quiz/submit", `{"mac":"AA:BB:CC:DD:EE:01","answers":{}}`, "")
	if fin["ok"] != true {
		t.Fatalf("重做也错也要放行（不能把孩子锁死）: %v", fin)
	}
	missed, _ := fin["missed"].([]interface{})
	if len(missed) != 1 {
		t.Fatalf("应回报没做对的题: %v", fin["missed"])
	}
	d := a.state.Devices["AA:BB:CC:DD:EE:01"]
	if len(d.Mistakes) < 2 {
		t.Fatalf("两次答错都要记入错题: %d", len(d.Mistakes))
	}
	if d.Mistakes[len(d.Mistakes)-1].Attempt != 2 {
		t.Fatalf("错题应记录是第几次作答: %+v", d.Mistakes[len(d.Mistakes)-1])
	}
}

// 老客户端（不发 round）不能被卡死：退回旧行为。
func TestLegacyClientNotBlocked(t *testing.T) {
	a, srv := strictApp(t)
	qs := quizQuestions(a.state.Devices["AA:BB:CC:DD:EE:01"])
	body, _ := json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "id": qs[0].ID, "choice": wrongAnswer(qs[0])})
	_, out := doJSON(t, srv, "POST", "/api/quiz/check", string(body), "")
	if out["ok"] != false || out["final"] == true {
		t.Fatalf("老客户端答错应还是可重试: %v", out)
	}
	body, _ = json.Marshal(map[string]interface{}{"mac": "AA:BB:CC:DD:EE:01", "id": qs[0].ID, "choice": qs[0].Answer})
	if _, out = doJSON(t, srv, "POST", "/api/quiz/check", string(body), ""); out["ok"] != true {
		t.Fatalf("老客户端答对要能判对: %v", out)
	}
}

// 严格模式开关变化时，半截的答题记录要作废，否则孩子会被旧 mark 卡住。
func TestStrictToggleResetsMarks(t *testing.T) {
	a, srv := strictApp(t)
	qs := quizQuestions(a.state.Devices["AA:BB:CC:DD:EE:01"])
	checkQ(t, srv, qs[0].ID, wrongAnswer(qs[0]), 1)
	if len(a.state.Devices["AA:BB:CC:DD:EE:01"].QuizMarks) == 0 {
		t.Fatal("答错后应有记账")
	}
	// 家长把严格模式关掉（真正改变开关才会清账）
	off := a.cfg
	off.QuizStrict = false
	cfg, _ := json.Marshal(off)
	doJSON(t, srv, "POST", "/api/config", string(cfg), "")
	if len(a.state.Devices["AA:BB:CC:DD:EE:01"].QuizMarks) != 0 {
		t.Fatal("切严格开关后应清掉本轮记账")
	}
}

// 孩子端页面：读题门、round 上报、重做轮提示都得在，否则服务端约束等于没有 UI。
func TestKidPageEnforcesReading(t *testing.T) {
	js, err := webFiles.ReadFile("web/kid.js")
	if err != nil {
		t.Fatalf("kid.js 读不到: %v", err)
	}
	s := string(js)
	for _, want := range []string{"GATE_MS", "read-gate", "round, ms", "res.dup", "res.missed", "shuffle(", "onNoVoice"} {
		if !strings.Contains(s, want) {
			t.Fatalf("kid.js 缺少 %q（读题门/一次机会不生效）", want)
		}
	}
	html, err := webFiles.ReadFile("web/kid.html")
	if err != nil {
		t.Fatalf("kid.html 读不到: %v", err)
	}
	for _, want := range []string{".opt[disabled]", ".read-gate", ".teach", ".no-voice"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("kid.html 缺少样式 %q", want)
		}
	}
}
