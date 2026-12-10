// QuizGate — 孩子上网时间管家（OpenWrt）
//
// 家长在 Web 界面里为某台设备设置「每刷 N 分钟必须做一套幼儿园题目」，
// 并亲手挑选要推送到设备的题目；时间到后由 nftables 断网，
// 孩子手机弹出答题页，全部答对即自动解锁，重新计时。
package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed web
var webFiles embed.FS

var appVersion = "1.5.24"

const nftTable = "quizgate"

// ---------------------------------------------------------------- 数据结构

type Question struct {
	ID      string   `json:"id"`
	Type    string   `json:"type"`
	Level   string   `json:"level"`
	Label   string   `json:"label"`
	Prompt  string   `json:"prompt"`
	Visual  string   `json:"visual"`
	Scene   *Scene   `json:"scene,omitempty"`
	Options []string `json:"options"`
	Answer  string   `json:"answer"`
	Hint    string   `json:"hint"`
}

// Scene 是题目的小动画描述：孩子端用纯 HTML/CSS 画出来，离线可用、不占体积。
// 没配 visual 的题也一定配一个 scene，这样每题都有图或动画。
type Scene struct {
	Kind    string   `json:"kind"`             // sum | count | groups | split | shapes | pattern | compare | icon
	Op      string   `json:"op,omitempty"`     // sum 用：+ - ×
	Glyph   string   `json:"glyph,omitempty"`  // 主图形（emoji）
	Glyph2  string   `json:"glyph2,omitempty"` // compare 用：右边那一组
	Glyphs  []string `json:"glyphs,omitempty"` // shapes/pattern/icon 用
	A       int      `json:"a,omitempty"`
	B       int      `json:"b,omitempty"`
	Per     int      `json:"per,omitempty"`
	Groups  int      `json:"groups,omitempty"`
	Caption string   `json:"caption,omitempty"`
}

type Policy struct {
	Minutes   int        `json:"minutes"`
	Level     string     `json:"level"`
	Random    bool       `json:"random"`
	RandCount int        `json:"randCount"`
	Questions []Question `json:"questions,omitempty"`
	PushedAt  time.Time  `json:"pushedAt"`
}

// QuizResult 上一轮答题的结果，家长端用来判断孩子是真会还是乱点
type QuizResult struct {
	At     time.Time `json:"at"`
	Total  int       `json:"total"`
	First  int       `json:"first"`  // 首轮就答对
	Redo   int       `json:"redo"`   // 重做补对
	Missed int       `json:"missed"` // 两次都没对
}

// Mistake 一次答错的记录（家长端「错题」页用）：孩子选了什么、正确答案是什么
type Mistake struct {
	At      time.Time `json:"at"`
	Device  string    `json:"device"`
	QID     string    `json:"id"`
	Type    string    `json:"type"`
	Label   string    `json:"label"`
	Prompt  string    `json:"prompt"`
	Visual  string    `json:"visual,omitempty"`
	Scene   *Scene    `json:"scene,omitempty"`
	Choice  string    `json:"choice"`
	Answer  string    `json:"answer"`
	Attempt int       `json:"attempt,omitempty"` // 这题第几次作答（1 首轮 / 2 重做）
	Ms      int       `json:"ms,omitempty"`      // 从出题到点选项的耗时，秒选会被家长端标出来
}

type Device struct {
	MAC         string     `json:"mac"`
	IP          string     `json:"ip"`
	Host        string     `json:"host"`
	Policy      *Policy    `json:"policy,omitempty"`
	UsedSec     int        `json:"usedSec"`
	Round       int        `json:"round"`
	Passed      int        `json:"passed"`
	Correct     int        `json:"correct"`
	WrongTotal  int        `json:"wrongTotal"`
	Attempts    int        `json:"attempts"`
	Blocked     bool       `json:"blocked"`
	QuizPending bool       `json:"quizPending"`
	Ignored     bool       `json:"ignored"`
	LastSeen    time.Time  `json:"lastSeen"`
	UnlockUntil time.Time  `json:"unlockUntil"`
	LastBytes   uint64     `json:"lastBytes"`
	Quiz        []Question `json:"quiz,omitempty"`
	QuizAt      time.Time  `json:"quizAt"`
	OldMACs     []string   `json:"oldMacs,omitempty"`     // 同一台设备历史上用过的 MAC（随机 MAC 轮换）
	Probation   bool       `json:"probation,omitempty"`   // 新设备试用期：试用结束后按默认时长
	AutoAdopted bool       `json:"autoAdopted,omitempty"` // 是否由「自动纳管」创建
	MergedInto  string     `json:"mergedInto,omitempty"`  // 被并入哪台设备（历史 MAC 又出现时并回去）
	Addrs       []string   `json:"-"`                     // 当前邻居表里的全部 IP（v4+v6）
	BlockAddrs  []string   `json:"blockAddrs,omitempty"`  // 断网时下发的 IP，放行时按它清理
	Mistakes    []Mistake  `json:"mistakes,omitempty"`    // 最近答错的题（最多 60 条）
	// 本轮答题的「每题状态」，服务端记账：刷新页面、重开浏览器都清不掉，
	// 这样「一直点直到点对」的刷法在协议层就失效了。
	QuizMarks map[string]int `json:"quizMarks,omitempty"`
	// 1 = 首轮（还没交过卷）；2 = 错题重做轮（交卷被告知有错题之后才开放）
	QuizStage int         `json:"quizStage,omitempty"`
	LastQuiz  *QuizResult `json:"lastQuiz,omitempty"`
}

type LogEntry struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // info | lock | pass | fail | push | unlock
	Text string    `json:"text"`
}

type State struct {
	Devices map[string]*Device `json:"devices"`
	Logs    []LogEntry         `json:"logs"`
	Day     string             `json:"day"`

	// 试用额度按天累计，按「同一台设备」（主机名）共用，防止换 MAC 反复领试用；
	// 主机名拿不到的设备记在空键里，也不影响别的新设备。
	GraceDay      string         `json:"graceDay"`
	GraceSpentSec int            `json:"graceSpentSec,omitempty"` // 旧版字段，仅兼容读取
	GraceSpent    map[string]int `json:"graceSpent,omitempty"`

	// 在线题库：家长端可点一下更新，程序也会每天自动拉一次
	OnlineBank *OnlineBank `json:"onlineBank,omitempty"`
}

// OnlineBank 从服务器拉下来的题库
type OnlineBank struct {
	Version   string     `json:"version"`
	UpdatedAt time.Time  `json:"updatedAt"`
	Source    string     `json:"source"`
	Questions []Question `json:"questions"`
}

type Config struct {
	Enabled        bool                `json:"enabled"`
	LAN            string              `json:"lan"`
	DefaultMinutes int                 `json:"defaultMinutes"`
	ResetMidnight  bool                `json:"resetMidnight"`
	PortalPort     int                 `json:"portalPort"`
	Level          string              `json:"level"` // 上次选择的难度：k / p
	Types          map[string][]string `json:"types"` // 每个难度上次勾选的题型

	// 防「随机 MAC 逃逸」：手机开着私有 Wi-Fi 地址时每次换 MAC 就是一台"新设备"
	AutoManage        bool `json:"autoManage"`        // 新设备自动纳管
	NewDeviceGraceMin int  `json:"newDeviceGraceMin"` // 新设备先给几分钟试用，0 = 立即答题

	// 孩子端答题页的声音：提示音是现场合成的，读题用设备自带中文语音
	Sound      bool   `json:"sound"`             // 答对/答错/完成的提示音
	Speak      bool   `json:"speak"`             // 语音念题干
	SpeakEvery int    `json:"speakEvery"`        // 孩子多久没动就再念一遍题干（秒，0 = 只念一次）
	QuizStrict bool   `json:"quizStrict"`        // 严格答题：每题首答即定，错题只有一次重做机会
	BankURL    string `json:"bankUrl,omitempty"` // 在线题库地址（空 = 不联网）
	Schema     int    `json:"schema"`            // 配置迁移版本
}

type App struct {
	mu       sync.Mutex
	cfg      Config
	state    State
	dataDir  string
	demo     bool
	dryRun   bool
	static   bool
	started  time.Time
	lastNft  time.Time
	logMu    sync.Mutex
	sysLogs  []SysLog
	nftSig   string
	offload  string
	bankBusy bool

	// Wi-Fi 关联表：只有真正连着 Wi-Fi 的终端才算「在线」，离开就隐藏
	wifiAssoc map[string]bool
	wifiKnown bool
	wifiAt    time.Time
}

// SysLog 运行日志：给家长/运维排查用，最多保留 500 条
type SysLog struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Msg   string    `json:"msg"`
}

func (a *App) logf(level, format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	// 落盘，重启后仍能查（超过 1MB 轮转一份）
	if a.dataDir != "" {
		path := filepath.Join(a.dataDir, "runtime.log")
		if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
			_ = os.Rename(path, path+".1")
		}
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); err == nil {
			fmt.Fprintf(f, "%s [%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), level, msg)
			f.Close()
		}
	}
	a.logMu.Lock()
	a.sysLogs = append(a.sysLogs, SysLog{Time: time.Now(), Level: level, Msg: msg})
	if len(a.sysLogs) > 500 {
		a.sysLogs = a.sysLogs[len(a.sysLogs)-500:]
	}
	a.logMu.Unlock()
	log.Printf("[%s] %s", level, msg)
}

// ---------------------------------------------------------------- 题目生成

type qType struct {
	Label string
	Level string // k = 幼儿园，p = 小学
	Emoji string
}

var typeMeta = map[string]qType{
	"count":   {"数一数", "k", "🔢"},
	"add":     {"10以内加法", "k", "➕"},
	"sub":     {"10以内减法", "k", "➖"},
	"compare": {"比多少", "k", "⚖️"},
	"shape":   {"认图形", "k", "🔺"},
	"pattern": {"找规律", "k", "🔁"},
	"job":     {"职业分辨", "k", "👩‍⚕️"},
	"life":    {"生活辨别", "k", "🏠"},
	"add20":   {"20以内加减", "p", "➕"},
	"mul":     {"乘法口诀", "p", "✖️"},
	"div":     {"表内除法", "p", "➗"},
	"cmp2":    {"比大小", "p", "⚖️"},
	"word":    {"应用题", "p", "📖"},
	"seq":     {"数列规律", "p", "🔢"},
}

var levelNames = map[string]string{"k": "幼儿园", "p": "小学"}

var levelTypes = map[string][]string{
	"k": {"count", "add", "sub", "compare", "shape", "pattern", "job", "life"},
	"p": {"add20", "mul", "div", "cmp2", "word", "seq", "job", "life"},
}

func typeLabel(typ string) string {
	if t, ok := typeMeta[typ]; ok {
		return t.Label
	}
	return "小题目"
}

func typeLevel(typ string) string {
	if t, ok := typeMeta[typ]; ok {
		return t.Level
	}
	return "k"
}

func normLevel(l string) string {
	if l == "p" {
		return "p"
	}
	return "k"
}

var emojis = []string{"🍎", "🍓", "🐟", "🎈", "⭐", "🍪", "🐣", "🌸"}

func rep(s string, n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat(s, n)
}

func joinNums(vals []int) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, strconv.Itoa(v))
	}
	return out
}

func shuffleStrings(in []string) []string {
	out := append([]string(nil), in...)
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// idSeq 保证同一次运行里生成的题目 ID 一定不重复。
// 老实现只靠 nano%100000 + rand(999)，同一微秒内连着出题会撞 ID；
// 一旦撞了，孩子点对的选项会被判成另一道题的答案，看着就像「答案全是错的」。
var idSeq uint32

func newID() string {
	n := atomic.AddUint32(&idSeq, 1)
	return fmt.Sprintf("q%d_%d", time.Now().UnixNano(), n)
}

// answerable 题目必须有一个选项等于正确答案，否则孩子怎么点都是错的
func answerable(q Question) bool {
	if q.Answer == "" || len(q.Options) < 2 {
		return false
	}
	return contains(q.Options, q.Answer)
}

func numOptions(answer int, pool []int) []string {
	set := map[int]bool{answer: true}
	vals := []int{answer}
	for _, p := range pool {
		if p >= 0 && len(vals) < 3 && !set[p] {
			set[p] = true
			vals = append(vals, p)
		}
	}
	return shuffleStrings(joinNums(vals))
}

func mkQuestion(typ, prompt, visual string, options []string, answer, hint string) Question {
	return mkQuestionAt(typeLevel(typ), typ, prompt, visual, options, answer, hint)
}

func mkQuestionAt(level, typ, prompt, visual string, options []string, answer, hint string) Question {
	return Question{
		ID: newID(), Type: typ, Level: level, Label: typeLabel(typ),
		Prompt: prompt, Visual: visual, Options: options, Answer: answer, Hint: hint,
	}
}

// withScene 给题目挂上小动画；生成器里每道题都带一个，
// 这样即使没有在线题库、没有配图，孩子端也不会出现"纯文字题"。
func withScene(q Question, s Scene) Question {
	q.Scene = normScene(&s)
	return q
}

// lifeGlyph 从生活题里挑一个贴题的 emoji 当动画主角
func lifeGlyph(p string) string {
	for _, kv := range lifeGlyphs {
		if strings.Contains(p, kv[0]) {
			return kv[1]
		}
	}
	return "💡"
}

var lifeGlyphs = [][2]string{
	{"红灯", "🚦"}, {"斑马线", "🚸"}, {"饭前", "🧼"}, {"洗", "🧼"},
	{"雨伞", "☂️"}, {"打雷", "⛈️"}, {"水果", "🍎"}, {"插座", "🔌"},
	{"陌生", "🙅"}, {"敲门", "🚪"}, {"睡觉", "🪥"}, {"刷牙", "🪥"},
	{"着火", "🔥"}, {"消防", "🧯"}, {"指甲", "✂️"}, {"冬天", "🧥"},
	{"垃圾", "🗑️"}, {"汤", "🧻"}, {"喷嚏", "🤧"}, {"走散", "🏬"},
	{"水壶", "🫖"}, {"开水", "🫖"}, {"绘本", "📚"}, {"书架", "📚"},
}

type jobCard struct{ icon, name, clue, hint string }

var jobCards = []jobCard{
	{"/img/job_doctor.jpg", "医生", "生病了去医院找他看病，开药方", "医生穿白大褂，用听诊器"},
	{"/img/job_nurse.jpg", "护士", "在医院给病人打针、量体温", "护士推着小车换药"},
	{"/img/job_police.jpg", "警察", "抓坏人、指挥交通，遇到危险就打 110", "警察穿制服、戴警帽"},
	{"/img/job_firefighter.jpg", "消防员", "着火了开着消防车来灭火", "消防员穿消防服、戴头盔"},
	{"/img/job_chef.jpg", "厨师", "在饭店里掌勺做饭", "厨师戴高高的白帽子"},
	{"/img/job_teacher.jpg", "老师", "在学校里教小朋友读书写字", "老师站在讲台上上课"},
	{"/img/job_farmer.jpg", "农民", "在田里种水稻、收麦子", "农民在田地里干活"},
	{"/img/job_driver.jpg", "司机", "开公交车送大家上班上学", "司机坐在方向盘后面"},
	{"/img/job_postman.jpg", "邮递员", "把信和报纸送到家门口的信箱", "邮递员骑绿色邮政车"},
	{"/img/job_barber.jpg", "理发师", "给大家把长头发剪短", "理发师拿剪刀和梳子"},
	{"/img/job_worker.jpg", "建筑工人", "盖房子、修马路", "建筑工人戴安全帽"},
	{"/img/job_astronaut.jpg", "宇航员", "坐火箭飞到太空去", "宇航员穿白色航天服"},
	{"/img/job_mechanic.jpg", "修理工", "水管漏了、电器不转了他来修", "修理工拎着工具箱"},
	{"/img/job_courier.jpg", "快递员", "把网购的包裹送到你家门口", "快递员骑着三轮车送包裹"},
	{"/img/job_delivery.jpg", "外卖员", "把热乎的饭菜送到你手上", "外卖员戴头盔、背保温箱"},
	{"/img/job_security.jpg", "保安", "在小区门口站岗、登记来访的人", "保安穿制服、拿对讲机"},
	{"/img/job_waiter.jpg", "服务员", "在餐厅里点菜、端菜", "服务员穿围裙、端托盘"},
	{"/img/job_scientist.jpg", "科学家", "在实验室里做实验、研究新东西", "科学家穿白大褂、用显微镜"},
	{"/img/job_singer.jpg", "歌手", "站在舞台上唱歌给大家听", "歌手拿麦克风唱歌"},
	{"/img/job_athlete.jpg", "运动员", "跑步、打球，参加比赛拿奖牌", "运动员穿运动服训练"},
	{"/img/job_programmer.jpg", "程序员", "写代码让手机和电脑里的软件跑起来", "程序员对着电脑敲代码"},
	{"/img/job_dentist.jpg", "牙医", "检查牙齿、补牙拔牙", "牙医拿小镜子和钻头看牙"},
	{"/img/job_electrician.jpg", "电工", "接电线、修电灯", "电工戴绝缘手套、带验电笔"},
	{"/img/job_tailor.jpg", "裁缝", "量尺寸、做衣服、改裤脚", "裁缝用针线和缝纫机"},
	{"/img/job_fisherman.jpg", "渔民", "开船出海打鱼", "渔民撒网捕鱼"},
	{"/img/job_vet.jpg", "兽医", "给小动物看病打针", "兽医给小狗检查身体"},
	{"/img/job_librarian.jpg", "图书管理员", "在图书馆整理书、帮人找书", "管理员把书放回书架"},
	{"/img/job_cleaner.jpg", "保洁员", "打扫楼道、擦玻璃，让地方变干净", "保洁员拿拖把和抹布"},
}

// jobKeys 职业中文名 -> web/img/job_<key>.jpg 配图文件名（照片取自 Wikimedia Commons，见 web/img/CREDITS.txt）
var jobKeys = map[string]string{
	"医生":    "doctor",
	"护士":    "nurse",
	"警察":    "police",
	"消防员":   "firefighter",
	"厨师":    "chef",
	"老师":    "teacher",
	"农民":    "farmer",
	"司机":    "driver",
	"邮递员":   "postman",
	"理发师":   "barber",
	"建筑工人":  "worker",
	"宇航员":   "astronaut",
	"修理工":   "mechanic",
	"快递员":   "courier",
	"外卖员":   "delivery",
	"保安":    "security",
	"服务员":   "waiter",
	"科学家":   "scientist",
	"歌手":    "singer",
	"运动员":   "athlete",
	"程序员":   "programmer",
	"牙医":    "dentist",
	"电工":    "electrician",
	"裁缝":    "tailor",
	"渔民":    "fisherman",
	"兽医":    "vet",
	"图书管理员": "librarian",
	"保洁员":   "cleaner",
}

// 生活辨别：日常该怎么做 / 哪个对
type lifeCard struct {
	prompt string
	answer string
	wrong  []string
	hint   string
}

var lifeCards = []lifeCard{
	{"过马路时红灯亮了，应该怎么做？", "停下来，等绿灯再走",
		[]string{"快点跑过去", "边走边看手机", "跟在别人后面闯过去"}, "红灯停、绿灯行"},
	{"饭前应该先做什么？", "把手洗干净",
		[]string{"先看电视", "先吃零食", "先睡一觉"}, "手上有很多看不见的细菌"},
	{"下雨出门要带什么？", "雨伞",
		[]string{"太阳镜", "扇子", "泳圈"}, "下雨要挡雨"},
	{"下面哪个是水果？", "🍎 苹果",
		[]string{"🥕 胡萝卜", "🥔 土豆", "🧄 大蒜"}, "水果洗干净可以直接吃"},
	{"插座和电器能不能用手摸？", "不能摸，会触电",
		[]string{"可以随便摸", "湿手摸更凉快", "摸一摸没关系"}, "电很危险，要请大人来"},
	{"陌生人给你糖，还让你跟他走，怎么办？", "不吃也不要走，去找爸爸妈妈",
		[]string{"拿着糖跟他走", "自己一个人跑远", "跟他上车再说"}, "陌生人给的东西不能要"},
	{"晚上睡觉前要做什么？", "刷牙洗脸",
		[]string{"再吃一块糖", "一直看动画片", "把玩具扔地上"}, "睡前刷牙不容易蛀牙"},
	{"着火了火很大，应该怎么办？", "赶快离开，并让大人打 119",
		[]string{"躲在床底下", "自己端水去救", "坐电梯下楼"}, "火灾要先逃生，再报警"},
	{"剪指甲要用什么？", "指甲刀",
		[]string{"剪刀乱剪", "牙齿咬", "菜刀"}, "指甲刀才不会剪到手"},
	{"冬天出门应该穿什么？", "棉衣和外套",
		[]string{"短袖短裤", "泳衣", "凉鞋"}, "冬天冷，要穿厚一点"},
	{"垃圾应该扔到哪里？", "垃圾桶",
		[]string{"地上", "窗外", "沙发缝里"}, "垃圾要分类扔进垃圾桶"},
	{"吃饭时把汤洒在桌上，怎么办？", "用纸巾擦干净",
		[]string{"当作没看见", "用手抹到地上", "换个位子坐"}, "自己弄脏的自己收拾"},
}

func genQuestion(typ string) Question { return genQuestionAt(typeLevel(typ), typ) }

func genQuestionAt(level, typ string) Question {
	e := emojis[rand.Intn(len(emojis))]
	switch typ {
	// ---------------- 幼儿园
	case "add":
		a := 1 + rand.Intn(5)
		b := 1 + rand.Intn(5)
		if a+b > 10 {
			b = 10 - a
		}
		ans := a + b
		return withScene(mkQuestion(typ, "一共有几个？", rep(e, a)+"  +  "+rep(e, b),
			numOptions(ans, []int{ans - 1, ans + 1, ans + 2}), strconv.Itoa(ans),
			fmt.Sprintf("先数左边 %d 个，再往后数 %d 个", a, b)),
			Scene{Kind: "sum", Op: "+", A: a, B: b, Glyph: e})
	case "sub":
		a := 4 + rand.Intn(6) // 4..9
		b := 1 + rand.Intn(a-2)
		ans := a - b
		return withScene(mkQuestion(typ, fmt.Sprintf("篮子里有 %d 个%s，拿走 %d 个，还剩几个？", a, e, b), rep(e, a),
			numOptions(ans, []int{ans + 1, ans - 1, ans + 2}), strconv.Itoa(ans),
			fmt.Sprintf("从 %d 往前数 %d 个数", a, b)),
			Scene{Kind: "sum", Op: "-", A: a, B: b, Glyph: e})
	case "compare":
		l := 2 + rand.Intn(5)
		r := 2 + rand.Intn(5)
		ans := "左边多"
		if r > l {
			ans = "右边多"
		} else if r == l {
			ans = "一样多"
		}
		return withScene(mkQuestion(typ, "哪一边更多呢？", "左边 "+rep(e, l)+"\n右边 "+rep("🐟", r),
			shuffleStrings([]string{"左边多", "右边多", "一样多"}), ans,
			"两边一个一个配对，剩下没人配的那边更多"),
			Scene{Kind: "compare", A: l, B: r, Glyph: e, Glyph2: "🐟"})
	case "shape":
		type sh struct{ icon, name string }
		all := []sh{{"▲", "三角形"}, {"●", "圆形"}, {"■", "正方形"}, {"★", "星星"}}
		target := all[rand.Intn(len(all))]
		opts := make([]string, 0, 4)
		for _, s := range all {
			opts = append(opts, s.icon)
		}
		icons := []string{all[0].icon, all[1].icon, all[2].icon, all[3].icon}
		return withScene(mkQuestion(typ, "点一点，"+target.name+"在哪里？", "",
			shuffleStrings(opts), target.icon, "三角形有 3 个尖尖的角哦"),
			Scene{Kind: "shapes", Glyphs: icons})
	case "pattern":
		pairs := [][2]string{{"🔴", "🔵"}, {"🌞", "🌙"}, {"🐰", "🥕"}, {"🔺", "🔻"}}
		p := pairs[rand.Intn(len(pairs))]
		n := 2 + rand.Intn(2)
		var sb strings.Builder
		for i := 0; i < n; i++ {
			sb.WriteString(p[0] + p[1])
		}
		sb.WriteString(p[0] + "❓")
		seq := make([]string, 0, 2*n)
		for i := 0; i < n; i++ {
			seq = append(seq, p[0], p[1])
		}
		return withScene(mkQuestion(typ, "找规律，问号后面应该是什么？", sb.String(),
			shuffleStrings([]string{p[0], p[1]}), p[1], "看看前面是不是一直两个两个重复出现"),
			Scene{Kind: "pattern", Glyphs: seq})

	case "job":
		card := jobCards[rand.Intn(len(jobCards))]
		opts := []string{card.name}
		used := map[string]bool{card.name: true}
		for len(opts) < 4 {
			o := jobCards[rand.Intn(len(jobCards))].name
			if used[o] {
				continue
			}
			used[o] = true
			opts = append(opts, o)
		}
		return mkQuestionAt(level, typ, "「"+card.clue+"」，他是谁？", card.icon,
			shuffleStrings(opts), card.name, card.hint)
	case "life":
		card := lifeCards[rand.Intn(len(lifeCards))]
		opts := append([]string{card.answer}, card.wrong...)
		return withScene(mkQuestionAt(level, typ, card.prompt, "", shuffleStrings(opts), card.answer, card.hint),
			Scene{Kind: "icon", Glyph: lifeGlyph(card.prompt)})

	// ---------------- 小学
	case "add20":
		a := 6 + rand.Intn(10) // 6..15
		b := 1 + rand.Intn(9)
		if a+b > 20 {
			b = 20 - a
		}
		ans := a + b
		return withScene(mkQuestion(typ, "算一算，答案是多少？", fmt.Sprintf("%d + %d = ?", a, b),
			numOptions(ans, []int{ans - 2, ans + 1, ans + 2, ans - 10}), strconv.Itoa(ans),
			fmt.Sprintf("把 %d 拆成 %d 和 %d，先凑十", b, 10-a%10, b-(10-a%10))),
			Scene{Kind: "sum", Op: "+", A: a, B: b, Glyph: "🟦"})
	case "mul":
		a := 2 + rand.Intn(8)
		b := 2 + rand.Intn(8)
		ans := a * b
		sc := Scene{Kind: "groups", A: a, Per: a, B: b, Groups: b, Glyph: "🍪"}
		if a*b > 24 { // 元素太多，退化成「主角 + 说明」，别把卡片撑爆
			sc = Scene{Kind: "icon", Glyph: "✖️", Caption: fmt.Sprintf("每份 %d 个，一共 %d 份", a, b)}
		}
		return withScene(mkQuestion(typ, "背一背乘法口诀，等于几？", fmt.Sprintf("%d × %d = ?", a, b),
			numOptions(ans, []int{ans - a, ans + a, ans - 1, ans + 2}), strconv.Itoa(ans),
			fmt.Sprintf("想一想「%d 几得 %d」的口诀", a, ans)), sc)
	case "div":
		b := 2 + rand.Intn(8)
		q := 2 + rand.Intn(8)
		a := b * q
		return withScene(mkQuestion(typ, "平均分一分，每份是多少？", fmt.Sprintf("%d ÷ %d = ?", a, b),
			numOptions(q, []int{q + 1, q - 1, q + 2}), strconv.Itoa(q),
			fmt.Sprintf("想一想 %d 乘几等于 %d", b, a)),
			Scene{Kind: "split", A: a, B: b, Glyph: "🍎"})
	case "cmp2":
		x := 11 + rand.Intn(80)
		y := 11 + rand.Intn(80)
		for y == x {
			y = 11 + rand.Intn(80)
		}
		ans := x
		if y > x {
			ans = y
		}
		return withScene(mkQuestion(typ, "下面哪个数更大？", fmt.Sprintf("%d      %d", x, y),
			shuffleStrings([]string{strconv.Itoa(x), strconv.Itoa(y)}), strconv.Itoa(ans),
			"先比十位，十位一样再比个位"),
			Scene{Kind: "icon", Glyphs: []string{strconv.Itoa(x), strconv.Itoa(y)}, Caption: "比一比哪个数大"})
	case "word":
		kind := rand.Intn(4)
		var prompt, visual, hint string
		sc := Scene{Kind: "icon", Glyph: "📖"}
		var ans int
		switch kind {
		case 0:
			a := 8 + rand.Intn(11)
			b := 2 + rand.Intn(a-3)
			ans = a - b
			prompt = fmt.Sprintf("小明有 %d 颗糖，吃掉了 %d 颗，还剩几颗？", a, b)
			hint = "吃掉就是减去"
			sc = Scene{Kind: "sum", Op: "-", A: a, B: b, Glyph: "🍬"}
		case 1:
			a := 5 + rand.Intn(9)
			b := 5 + rand.Intn(9)
			ans = a + b
			prompt = fmt.Sprintf("班里有 %d 个男生，%d 个女生，一共有多少人？", a, b)
			hint = "一共就是把两部分合起来"
			sc = Scene{Kind: "sum", Op: "+", A: a, B: b, Glyph: "🧒", Glyph2: "👧"}
		case 2:
			a := 2 + rand.Intn(8)
			b := 2 + rand.Intn(8)
			ans = a * b
			prompt = fmt.Sprintf("一本书每天看 %d 页，%d 天看完，这本书一共多少页？", a, b)
			hint = "每天看的页数乘天数"
			sc = Scene{Kind: "groups", Per: a, Groups: b, A: a, B: b, Glyph: "📄"}
		default:
			b := 2 + rand.Intn(7)
			q := 2 + rand.Intn(8)
			ans = q
			prompt = fmt.Sprintf("有 %d 个苹果，平均分给 %d 个小朋友，每人分到几个？", b*q, b)
			hint = "平均分就是用除法"
			sc = Scene{Kind: "split", A: b * q, B: b, Glyph: "🍎"}
		}
		visual = ""
		return withScene(mkQuestion(typ, prompt, visual,
			numOptions(ans, []int{ans + 1, ans - 1, ans + 3, ans - 2}), strconv.Itoa(ans), hint), sc)
	case "seq":
		d := 2 + rand.Intn(8)
		start := 1 + rand.Intn(9)
		nums := []string{}
		for i := 0; i < 4; i++ {
			nums = append(nums, strconv.Itoa(start+i*d))
		}
		ans := start + 4*d
		return withScene(mkQuestion(typ, "找规律，问号处应该填几？", strings.Join(nums, ", ")+", ?",
			numOptions(ans, []int{ans - d, ans + d, ans + 1}), strconv.Itoa(ans),
			fmt.Sprintf("后一个数都比前一个数大 %d", d)),
			Scene{Kind: "pattern", Glyphs: nums})

	// ---------------- 幼儿园：数一数（默认）
	default:
		n := 3 + rand.Intn(7) // 3..9
		return withScene(mkQuestion("count", "数一数，图里有几个？", rep(e, n),
			numOptions(n, []int{n - 1, n + 1, n + 2}), strconv.Itoa(n),
			"用小手指着，一个一个地数"),
			Scene{Kind: "count", A: n, Glyph: e})
	}
}

func genBank(level string, types []string, n int) []Question {
	level = normLevel(level)
	if n < 1 {
		n = 1
	}
	if n > 60 {
		n = 60
	}
	allowed := map[string]bool{}
	for _, t := range levelTypes[level] {
		allowed[t] = true
	}
	clean := make([]string, 0, len(types))
	for _, t := range types {
		if allowed[t] {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		clean = levelTypes[level]
	}
	out := make([]Question, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, genQuestionAt(level, clean[i%len(clean)]))
	}
	return out
}

// ---------------------------------------------------------------- nftables
//
// 断网分三层，任一层失效还有下一层兜底：
//  1. netdev/ingress 按 MAC 丢包：IPv4/IPv6 全覆盖，设备换 IP 也逃不掉；
//  2. inet/ip6 prerouting 把 80/53 重定向到答题页（弹门户）；
//  3. inet/forward 再按 IPv4 drop 一次（老内核无 netdev 支持时兜底）。
//
// 关键：必须关闭 flow offload（HWNAT）。开启时已建立的连接直接走硬件快路径，
// 不再经过 netfilter——计数器一直是 0、断网也不生效，这就是手机/平板
// 「管控没反应」的根因。启动时强制 uci 关闭并 reload firewall。

const (
	nft6Table   = "quizgate6"
	nftDevTable = "quizgate_lan"
)

func (a *App) nftBin() string {
	p, err := exec.LookPath("nft")
	if err != nil {
		return ""
	}
	return p
}

func (a *App) runNft(script string) error {
	bin := a.nftBin()
	if bin == "" {
		return fmt.Errorf("nft 未安装")
	}
	cmd := exec.Command(bin, "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *App) lanDev() string {
	if a.cfg.LAN != "" {
		return a.cfg.LAN
	}
	return "br-lan"
}

// lanAddrs 读 LAN 网桥上的 IPv4/IPv6 地址，用于放行「到路由器本身」的流量
// （答题页、DNS、DHCP），其余一律丢弃。
func (a *App) lanAddrs() (v4, v6 []string) {
	out, err := exec.Command("ip", "addr", "show", "dev", a.lanDev()).Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "inet":
			if ip, _, err := net.ParseCIDR(f[1]); err == nil {
				v4 = append(v4, ip.String())
			}
		case "inet6":
			if ip, _, err := net.ParseCIDR(f[1]); err == nil {
				v6 = append(v6, ip.String())
			}
		}
	}
	return
}

// trackedMACs 需要计时的设备（有规则且没被忽略）
func (a *App) trackedMACs() []string {
	out := make([]string, 0, len(a.state.Devices))
	for mac, d := range a.state.Devices {
		if d.Policy == nil || d.Ignored {
			continue
		}
		if _, err := net.ParseMAC(mac); err != nil {
			continue
		}
		out = append(out, mac)
	}
	sort.Strings(out)
	return out
}

func (a *App) ruleset() string {
	var sb strings.Builder
	lan := a.lanDev()
	v4, v6 := a.lanAddrs()

	sb.WriteString("table netdev " + nftDevTable + " {\n")
	sb.WriteString("\tset blocked_macs {\n\t\ttype ether_addr\n\t\tflags timeout\n\t\tcomment \"quizgate-blocked\"\n\t}\n")
	sb.WriteString("\tchain track {\n")
	sb.WriteString("\t\ttype filter hook ingress device \"" + lan + "\" priority -400; policy accept;\n")
	for _, mac := range a.trackedMACs() {
		sb.WriteString("\t\tether saddr " + mac + " counter comment \"qg:" + mac + "\"\n")
	}
	sb.WriteString("\t}\n")
	sb.WriteString("\tchain gate {\n")
	sb.WriteString("\t\ttype filter hook ingress device \"" + lan + "\" priority -500; policy accept;\n")
	sb.WriteString("\t\tether saddr @blocked_macs ether type arp accept\n")
	sb.WriteString("\t\tether saddr @blocked_macs icmpv6 type { nd-router-solicit, nd-router-advert, nd-neighbor-solicit, nd-neighbor-advert } accept\n")
	sb.WriteString("\t\tether saddr @blocked_macs udp dport 67 accept\n")
	if len(v4) > 0 {
		sb.WriteString("\t\tether saddr @blocked_macs ip daddr { " + strings.Join(v4, ", ") + " } accept\n")
	}
	if len(v6) > 0 {
		sb.WriteString("\t\tether saddr @blocked_macs ip6 daddr { " + strings.Join(v6, ", ") + " } accept\n")
	}
	// 只有 IPv4 放行 80/53（交给 prerouting 重定向到答题页）；IPv6 一律丢，
	// 否则手机会优先走 IPv6，直接绕过封锁。
	sb.WriteString("\t\tether saddr @blocked_macs ip saddr 0.0.0.0/0 tcp dport 80 accept\n")
	sb.WriteString("\t\tether saddr @blocked_macs ip saddr 0.0.0.0/0 udp dport 53 accept\n")
	sb.WriteString("\t\tether saddr @blocked_macs ip saddr 0.0.0.0/0 tcp dport 53 accept\n")
	sb.WriteString("\t\tether saddr @blocked_macs counter drop\n")
	sb.WriteString("\t}\n}\n")

	sb.WriteString("table inet " + nftTable + " {\n")
	sb.WriteString("\tset blocked {\n\t\ttype ipv4_addr\n\t\tflags timeout\n\t}\n")
	sb.WriteString("\tchain enforce {\n\t\ttype filter hook forward priority -20; policy accept;\n\t\tip saddr @blocked counter drop\n\t}\n")
	sb.WriteString("\tchain portal {\n\t\ttype nat hook prerouting priority dstnat; policy accept;\n")
	sb.WriteString(fmt.Sprintf("\t\tip saddr @blocked tcp dport 80 redirect to :%d\n", a.cfg.PortalPort))
	sb.WriteString("\t\tip saddr @blocked udp dport 53 redirect to :53\n")
	sb.WriteString("\t\tip saddr @blocked tcp dport 53 redirect to :53\n")
	sb.WriteString("\t}\n}\n")

	sb.WriteString("table ip6 " + nft6Table + " {\n")
	sb.WriteString("\tset blocked6 {\n\t\ttype ipv6_addr\n\t\tflags timeout\n\t}\n")
	sb.WriteString("\tchain portal6 {\n\t\ttype nat hook prerouting priority dstnat; policy accept;\n")
	sb.WriteString(fmt.Sprintf("\t\tip6 saddr @blocked6 tcp dport 80 redirect to :%d\n", a.cfg.PortalPort))
	sb.WriteString("\t\tip6 saddr @blocked6 udp dport 53 redirect to :53\n")
	sb.WriteString("\t\tip6 saddr @blocked6 tcp dport 53 redirect to :53\n")
	sb.WriteString("\t}\n}\n")
	return sb.String()
}

func (a *App) nftSignature() string {
	return a.lanDev() + "|" + strings.Join(a.trackedMACs(), ",")
}

// elemCmd 生成 add/delete element 语句；IPv4 进 inet 表，IPv6 进 ip6 表
func elemCmd(action, ip, timeout string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ""
	}
	if parsed.To4() != nil {
		return fmt.Sprintf("%s element inet %s blocked { %s%s }\n", action, nftTable, ip, timeout)
	}
	return fmt.Sprintf("%s element ip6 %s blocked6 { %s%s }\n", action, nft6Table, ip, timeout)
}

// syncNft 重建三张表，并把当前 blocked 状态写回
func (a *App) syncNft() {
	script := a.ruleset()
	if a.dryRun || a.demo {
		_ = os.WriteFile(filepath.Join(a.dataDir, "quizgate.nft"), []byte(script), 0o644)
		return
	}
	if a.nftBin() == "" {
		return
	}
	for _, t := range []string{"inet " + nftTable, "ip6 " + nft6Table, "netdev " + nftDevTable} {
		_ = a.runNft("delete table " + t + "\n")
	}
	full := script
	for _, d := range a.state.Devices {
		if !d.Blocked || d.MAC == "" {
			continue
		}
		// 历史 MAC 一并封上：手机换回旧随机 MAC 也上不了网
		for _, mac := range a.blockMACs(d) {
			full += fmt.Sprintf("add element netdev %s blocked_macs { %s timeout 12h }\n", nftDevTable, mac)
		}
		for _, ip := range d.BlockAddrs {
			full += elemCmd("add", ip, " timeout 12h")
		}
		if d.IP != "" && len(d.BlockAddrs) == 0 {
			full += elemCmd("add", d.IP, " timeout 12h")
		}
	}
	if err := a.runNft(full); err != nil {
		log.Printf("同步 nft 失败: %v", err)
		a.logf("error", "同步 nft 失败: %v", err)
	}
	for _, d := range a.state.Devices {
		d.LastBytes = 0
	}
}

// applyBlock 按 MAC + 当前所有 IP 断网/放行。逐条下发，删除不存在的元素不算错。
func (a *App) applyBlock(d *Device, blocked bool) {
	if d == nil {
		return
	}
	if a.dryRun || a.demo {
		log.Printf("[demo] %s(%s) blocked=%v", d.Host, d.MAC, blocked)
		return
	}
	if a.nftBin() == "" {
		return
	}
	var lines []string
	if blocked {
		d.BlockAddrs = mergeAddrs(d.BlockAddrs, append([]string{d.IP}, d.Addrs...)...)
		for _, mac := range a.blockMACs(d) {
			lines = append(lines, fmt.Sprintf("add element netdev %s blocked_macs { %s timeout 12h }", nftDevTable, mac))
		}
		for _, ip := range d.BlockAddrs {
			if c := elemCmd("add", ip, " timeout 12h"); c != "" {
				lines = append(lines, strings.TrimSpace(c))
			}
		}
	} else {
		for _, mac := range a.blockMACs(d) {
			lines = append(lines, fmt.Sprintf("delete element netdev %s blocked_macs { %s }", nftDevTable, mac))
		}
		for _, ip := range d.BlockAddrs {
			if c := elemCmd("delete", ip, ""); c != "" {
				lines = append(lines, strings.TrimSpace(c))
			}
		}
		for _, ip := range d.Addrs {
			if c := elemCmd("delete", ip, ""); c != "" {
				lines = append(lines, strings.TrimSpace(c))
			}
		}
		d.BlockAddrs = nil
	}
	for _, ln := range lines {
		_ = a.runNft(ln + "\n")
	}
	if blocked {
		for _, ip := range d.BlockAddrs {
			a.flushConntrack(ip)
		}
		a.logf("info", "已断网 %s（mac=%s ip=%s）", a.name(d), d.MAC, strings.Join(d.BlockAddrs, ","))
	} else {
		a.logf("info", "已放行 %s（mac=%s）", a.name(d), d.MAC)
	}
}

// flushConntrack 清掉旧连接，避免已建立的流继续偷跑
func (a *App) flushConntrack(ip string) {
	bin, err := exec.LookPath("conntrack")
	if err != nil {
		return
	}
	_ = exec.Command(bin, "-D", "-s", ip).Run()
	_ = exec.Command(bin, "-D", "-d", ip).Run()
}

func mergeAddrs(base []string, extra ...string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(base)+len(extra))
	for _, group := range [][]string{base, extra} {
		for _, ip := range group {
			ip = strings.TrimSpace(ip)
			if ip == "" || net.ParseIP(ip) == nil || seen[ip] {
				continue
			}
			seen[ip] = true
			out = append(out, ip)
		}
	}
	return out
}

// 读取每台设备的累计字节（netdev ingress 计数，按 MAC）
func (a *App) readCounters() map[string]uint64 {
	out := map[string]uint64{}
	if a.dryRun || a.demo {
		return out
	}
	bin := a.nftBin()
	if bin == "" {
		return out
	}
	raw, err := exec.Command(bin, "-j", "list", "chain", "netdev", nftDevTable, "track").Output()
	if err != nil {
		return out
	}
	var doc struct {
		Nftables []map[string]json.RawMessage `json:"nftables"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	for _, item := range doc.Nftables {
		ruleRaw, ok := item["rule"]
		if !ok {
			continue
		}
		var rule struct {
			Comment string                       `json:"comment"`
			Expr    []map[string]json.RawMessage `json:"expr"`
		}
		if json.Unmarshal(ruleRaw, &rule) != nil {
			continue
		}
		if !strings.HasPrefix(rule.Comment, "qg:") {
			continue
		}
		mac := strings.TrimPrefix(rule.Comment, "qg:")
		for _, e := range rule.Expr {
			if c, ok := e["counter"]; ok {
				var cnt struct {
					Bytes uint64 `json:"bytes"`
				}
				if json.Unmarshal(c, &cnt) == nil {
					out[mac] = cnt.Bytes
				}
			}
		}
	}
	return out
}

// ensureNoFlowOffload 关闭 HWNAT/flow offload：不关的话计数与断网都会被绕过
func (a *App) ensureNoFlowOffload() string {
	if a.demo || a.dryRun {
		return "demo"
	}
	get := func(k string) string {
		out, _ := exec.Command("uci", "-q", "get", k).Output()
		return strings.TrimSpace(string(out))
	}
	changed := false
	for _, k := range []string{"firewall.@defaults[0].flow_offloading", "firewall.@defaults[0].flow_offloading_hw"} {
		if get(k) == "0" {
			continue
		}
		if _, err := exec.Command("uci", "set", k+"=0").CombinedOutput(); err != nil {
			a.logf("error", "关闭 %s 失败: %v", k, err)
			continue
		}
		changed = true
	}
	if changed {
		_ = exec.Command("uci", "commit", "firewall").Run()
		if out, err := exec.Command("/etc/init.d/firewall", "reload").CombinedOutput(); err != nil {
			a.logf("error", "firewall reload 失败: %v: %s", err, strings.TrimSpace(string(out)))
		} else {
			a.logf("info", "已关闭 flow offload 并重载防火墙（否则断网/计时会被硬件加速绕过）")
		}
	}
	st := get("firewall.@defaults[0].flow_offloading") + "/" + get("firewall.@defaults[0].flow_offloading_hw")
	a.offload = st
	return st
}

var demoDevices = []struct {
	MAC, IP, Host string
	Used, Budget  int
	Blocked       bool
}{
	{"A4:CF:12:8E:31:07", "192.168.1.36", "小雨的iPad", 18 * 60, 30, false},
	{"7C:8B:CA:44:19:E2", "192.168.1.58", "Redmi Note 12（姐姐）", 30 * 60, 30, true},
	{"AC:DE:48:11:22:33", "192.168.1.61", "妈妈的小米13", 0, 0, false},
	{"F0:18:98:AE:55:12", "192.168.1.72", "步步高学习机", 6 * 60, 45, false},
}

func (a *App) refreshDevices() {
	// DHCP 租约
	leases, err := os.ReadFile("/tmp/dhcp.leases")
	if err == nil {
		for _, line := range strings.Split(string(leases), "\n") {
			f := strings.Fields(line)
			if len(f) < 4 {
				continue
			}
			ip, mac, host := f[2], strings.ToUpper(f[1]), f[3]
			if net.ParseIP(ip) == nil {
				continue
			}
			d := a.state.Devices[mac]
			if d == nil {
				d = &Device{MAC: mac, Round: 1}
				a.state.Devices[mac] = d
				a.logf("info", "发现新设备 %s ip=%s mac=%s（DHCP 租约）", host, ip, mac)
			}
			d.IP = ip
			if host != "*" {
				d.Host = host
			}
			d.LastSeen = time.Now()
		}
	}

	// 邻居表（ARP/NDP）：静态 IP、没有 DHCP 租约的手机/平板也能发现；
	// 同时收集每个 MAC 当前的全部 IPv4/IPv6 地址，断网时按 MAC 全封。
	addrs := map[string][]string{}
	if a.cfg.LAN != "" {
		for _, fam := range []string{"-4", "-6"} {
			out, err := exec.Command("ip", fam, "neigh", "show", "dev", a.lanDev()).Output()
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(out), "\n") {
				f := strings.Fields(line)
				if len(f) < 4 {
					continue
				}
				ip := net.ParseIP(f[0])
				if ip == nil {
					continue
				}
				mac := ""
				for i := 0; i+1 < len(f); i++ {
					if f[i] == "lladdr" {
						mac = strings.ToUpper(f[i+1])
						break
					}
				}
				if _, e := net.ParseMAC(mac); e != nil {
					continue
				}
				addrs[mac] = append(addrs[mac], ip.String())
				d := a.state.Devices[mac]
				if d == nil {
					d = &Device{MAC: mac, Round: 1, Host: "*"}
					a.state.Devices[mac] = d
					a.logf("info", "发现新设备 ip=%s mac=%s（邻居表，可能是静态 IP）", ip, mac)
				}
				if d.IP == "" && ip.To4() != nil {
					d.IP = ip.String()
				}
				// 邻居表里的 STALE 只是旧的 ARP 缓存，设备早就走了；
				// 拿它当「在线」会让已下线的机器一直算在线，还会跟新 MAC 抢身份。
				// 新发现设备例外（第一次出现时就是靠这条记录认人的）。
				fresh := d.LastSeen.IsZero()
				for _, w := range f {
					switch w {
					case "REACHABLE", "DELAY", "PROBE", "PERMANENT", "NOARP":
						fresh = true
					case "FAILED", "INCOMPLETE":
						fresh = false
					}
				}
				if fresh && !strings.Contains(line, "FAILED") && !strings.Contains(line, "INCOMPLETE") {
					d.LastSeen = time.Now()
				}
			}
		}
	}
	for mac, d := range a.state.Devices {
		if list := addrs[mac]; len(list) > 0 {
			sort.Strings(list)
			d.Addrs = list
		}
	}

	// 之前合并掉的旧 MAC 又冒出来（设备换回去了）：并回原来那条记录，不能让它变成「不管控」
	for _, d := range a.state.Devices {
		if d.MergedInto == "" || time.Since(d.LastSeen) > 90*time.Second {
			continue
		}
		if tgt := a.state.Devices[d.MergedInto]; tgt != nil && !tgt.Ignored {
			a.absorbDevice(tgt, d)
			continue
		}
		d.MergedInto = ""
		d.Ignored = false
		d.AutoAdopted = false
	}

	// 新设备自动纳管：随机 MAC / 刚接入的设备也逃不掉
	for _, d := range a.state.Devices {
		a.adoptDevice(d)
	}
	// 合并同一台设备因 MAC 变化产生的重复条目
	a.mergeByHost()
}

func sameAddrs(a1, a2 []string) bool {
	if len(a1) != len(a2) {
		return false
	}
	x := append([]string(nil), a1...)
	y := append([]string(nil), a2...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func (a *App) addLog(kind, text string) {
	a.state.Logs = append([]LogEntry{{At: time.Now(), Kind: kind, Text: text}}, a.state.Logs...)
	if len(a.state.Logs) > 200 {
		a.state.Logs = a.state.Logs[:200]
	}
}

func (a *App) save() error {
	b, err := json.MarshalIndent(a.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(a.dataDir, "state.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(a.dataDir, "state.json"))
}

func (a *App) load() {
	b, err := os.ReadFile(filepath.Join(a.dataDir, "state.json"))
	if err != nil {
		return
	}
	_ = json.Unmarshal(b, &a.state)
	if a.state.Devices == nil {
		a.state.Devices = map[string]*Device{}
	}
}

func (a *App) loadConfig() {
	b, err := os.ReadFile(filepath.Join(a.dataDir, "config.json"))
	if err == nil {
		_ = json.Unmarshal(b, &a.cfg)
	}
	if a.cfg.LAN == "" {
		a.cfg.LAN = "br-lan"
	}
	if a.cfg.DefaultMinutes == 0 {
		a.cfg.DefaultMinutes = 30
	}
	if a.cfg.PortalPort == 0 {
		a.cfg.PortalPort = 8080
	}
	if a.cfg.Schema < 1 {
		a.cfg.NewDeviceGraceMin = 5
		a.cfg.Schema = 1
	}
	// v2：新设备默认不管控（家长加进来的设备才计时）。
	// 只有「同一台设备换了 MAC」才继续继承，不算新设备。
	if a.cfg.Schema < 2 {
		a.cfg.AutoManage = false
		a.cfg.Schema = 2
	}
	if a.cfg.Schema < 3 {
		a.cfg.NewDeviceGraceMin = 5
		a.cfg.Schema = 3
	}
	// v4：默认挂上在线题库（留空=家长手动停用过，不覆盖）
	if a.cfg.Schema < 4 {
		if strings.TrimSpace(a.cfg.BankURL) == "" {
			a.cfg.BankURL = defaultBankURL
		}
		a.cfg.Schema = 4
	}
	// v5：新增「职业分辨」「生活辨别」。老配置里勾过题型的，自动补上这两个，
	// 否则家长不手动重选就永远看不到新题。
	if a.cfg.Schema < 5 {
		for lvl, extra := range map[string][]string{"k": {"job", "life"}, "p": {"job", "life"}} {
			if saved, ok := a.cfg.Types[lvl]; ok && len(saved) > 0 {
				for _, t := range extra {
					if !contains(saved, t) {
						saved = append(saved, t)
					}
				}
				a.cfg.Types[lvl] = saved
			}
		}
		a.cfg.Schema = 5
	}
	// v6：孩子端加声音，老配置默认两个都开（家长在设置里随时能关）
	if a.cfg.Schema < 6 {
		a.cfg.Sound = true
		a.cfg.Speak = true
		a.cfg.Schema = 6
	}
	// v7：孩子发呆不答题时，自动把题干再念一遍（0 = 只念一次）
	if a.cfg.Schema < 7 {
		a.cfg.SpeakEvery = defaultSpeakEvery
		a.cfg.Schema = 7
	}
	// v8：默认间隔从 12 秒缩到 5 秒；只改「还停在老默认值」的配置，
	// 家长自己调过的秒数一律保留。
	if a.cfg.Schema < 8 {
		if a.cfg.SpeakEvery == 12 {
			a.cfg.SpeakEvery = defaultSpeakEvery
		}
		a.cfg.Schema = 8
	}
	// v9：答题漏洞管控。老配置一律开严格模式，家长在设置里能关回去。
	if a.cfg.Schema < 9 {
		a.cfg.QuizStrict = true
		a.cfg.Schema = 9
	}
	if a.cfg.SpeakEvery < 0 {
		a.cfg.SpeakEvery = 0
	}
	if a.cfg.SpeakEvery > 300 {
		a.cfg.SpeakEvery = 300
	}
	if a.cfg.NewDeviceGraceMin < 0 || a.cfg.NewDeviceGraceMin > 120 {
		a.cfg.NewDeviceGraceMin = 5
	}
	a.cfg.Level = normLevel(a.cfg.Level)
	if a.cfg.Types == nil {
		a.cfg.Types = map[string][]string{}
	}
}

func (a *App) saveConfig() {
	b, _ := json.MarshalIndent(a.cfg, "", "  ")
	_ = os.WriteFile(filepath.Join(a.dataDir, "config.json"), b, 0o644)
}

// ---------------------------------------------------------------- 主循环

func (a *App) deviceOnline(d *Device) bool {
	return time.Since(d.LastSeen) < 150*time.Second
}

// wifiSysfs 无线接口信息目录；测试时可用环境变量指到假目录
func wifiSysfs() string {
	if v := os.Getenv("QUIZGATE_WIFI_SYSFS"); v != "" {
		return v
	}
	return "/sys/class/net"
}

// wifiIfaces 列出所有带无线物理设备的接口（不依赖 iw 是否存在）
func wifiIfaces() []string {
	root := wifiSysfs()
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		name := e.Name()
		if _, err := os.Stat(filepath.Join(root, name, "phy80211")); err != nil {
			continue
		}
		// 只算 AP/主接口，mesh/客户端口没有 station
		if b, err := os.ReadFile(filepath.Join(root, name, "type")); err == nil {
			if strings.TrimSpace(string(b)) != "1" { // ARPHRD_ETHER，mesh 点对点是 2
				continue
			}
		}
		if strings.Contains(name, "-mesh") || strings.Contains(name, "-sta") || strings.HasPrefix(name, "mesh") {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// stationsOf 取一个接口上已经关联（连上 Wi-Fi）的终端 MAC
func stationsOf(iface string) (map[string]bool, bool) {
	out := map[string]bool{}
	if b, err := exec.Command("iw", "dev", iface, "station", "dump").Output(); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && f[0] == "Station" {
				if _, e := net.ParseMAC(f[1]); e == nil {
					out[strings.ToUpper(f[1])] = true
				}
			}
		}
		return out, true
	}
	// 精简固件可能只带 iwinfo
	if b, err := exec.Command("iwinfo", iface, "assoclist").Output(); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 1 {
				if _, e := net.ParseMAC(f[0]); e == nil {
					out[strings.ToUpper(f[0])] = true
				}
			}
		}
		return out, true
	}
	return out, false
}

// refreshWifiAssoc 每 10 秒刷新一次 Wi-Fi 关联表；探测不到无线接口时退化为按流量判断在线
func (a *App) refreshWifiAssoc() {
	if time.Since(a.wifiAt) < 10*time.Second {
		return
	}
	a.wifiAt = time.Now()
	ifaces := wifiIfaces()
	if len(ifaces) == 0 {
		a.wifiAssoc, a.wifiKnown = nil, false
		return
	}
	assoc := map[string]bool{}
	ok := false
	for _, ifc := range ifaces {
		if m, good := stationsOf(ifc); good {
			ok = true
			for mac := range m {
				assoc[mac] = true
			}
		}
	}
	a.wifiAssoc = assoc
	a.wifiKnown = ok
	// 无线关联就是在线的硬证据：刷新一下最后出现时间，避免「连着 Wi-Fi 却显示离线」
	if ok {
		now := time.Now()
		for mac := range assoc {
			if d := a.state.Devices[mac]; d != nil {
				d.LastSeen = now
			}
		}
	}
}

// wifiConnected 这台设备（含它换过的旧 MAC）此刻是否连在 Wi-Fi 上
func (a *App) wifiConnected(d *Device) bool {
	if d == nil || !a.wifiKnown {
		return false
	}
	if a.wifiAssoc[d.MAC] {
		return true
	}
	for _, m := range d.OldMACs {
		if a.wifiAssoc[m] {
			return true
		}
	}
	// 被并进别人的历史条目：看目标设备
	if d.MergedInto != "" {
		return a.wifiConnected(a.state.Devices[d.MergedInto])
	}
	return false
}

// connected 只有连着 Wi-Fi 才算看得见；没有无线接口（软路由/有线）时按流量判断
func (a *App) connected(d *Device) bool {
	if a.demo {
		return a.deviceOnline(d)
	}
	if !a.wifiKnown {
		return a.deviceOnline(d)
	}
	return a.wifiConnected(d)
}

func (a *App) tick() {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.demo {
		a.refreshWifiAssoc()
		a.refreshDevices()
	}
	if sig := a.nftSignature(); sig != a.nftSig {
		a.syncNft()
		a.nftSig = sig
	}

	a.bankAutoRefresh()

	// 试用额度每天清零（与新的一天是否清计时无关）
	today0 := time.Now().Format("2006-01-02")
	if a.state.GraceDay != today0 {
		a.state.GraceDay = today0
		a.state.GraceSpentSec = 0
		a.state.GraceSpent = nil
	}

	// 午夜重置
	if a.cfg.ResetMidnight {
		today := time.Now().Format("2006-01-02")
		if a.state.Day != "" && a.state.Day != today {
			for _, d := range a.state.Devices {
				if d.Blocked {
					a.applyBlock(d, false)
				}
				d.UsedSec = 0
				d.Blocked = false
				d.QuizPending = false
			}
			a.addLog("info", "新的一天，全部设备的计时已重置")
		}
		a.state.Day = today
	}

	counters := a.readCounters()
	now := time.Now()

	for _, d := range a.state.Devices {
		if a.demo {
			d.LastSeen = now
		}
		if d.Ignored || d.Policy == nil || d.IP == "" {
			continue
		}
		if !a.cfg.Enabled {
			continue
		}
		// 家长临时放行：这段时间「照常计时」，只是到点不断网。
		// 以前这里直接 continue，放行期间面板的已用时间一直不涨，
		// 家长看到的就是「临时解锁后不计时了」，而且放行结束也不恢复管控。
		unlocked := false
		if !d.UnlockUntil.IsZero() {
			if now.Before(d.UnlockUntil) {
				unlocked = true
				if d.Blocked {
					d.Blocked = false
					a.applyBlock(d, false)
				}
			} else {
				d.UnlockUntil = time.Time{}
			}
		}
		if d.Blocked {
			// 手机重连换了 IP：按 MAC 继续封，同时补上新 IP
			if !sameAddrs(d.BlockAddrs, d.Addrs) {
				a.applyBlock(d, true)
			}
			continue
		}
		if !a.deviceOnline(d) {
			continue
		}
		bytes := counters[d.MAC]
		active := a.addUsageTick(d, bytes)
		if a.demo && !a.static {
			active = true
		}
		if active {
			d.UsedSec += 3
			if d.Probation {
				a.ensureGraceMap()
				a.state.GraceSpent[graceBucket(d)] += 3
			}
		}
		if d.UsedSec >= d.Policy.Minutes*60 {
			d.UsedSec = d.Policy.Minutes * 60
			if unlocked {
				continue // 放行中：用量记满，但不打断孩子
			}
			d.Blocked = true
			d.QuizPending = true
			a.applyBlock(d, true)
			d.Quiz = a.freshQuiz(d, d.Policy)
			d.QuizAt = time.Now()
			a.addLog("lock", fmt.Sprintf("%s 使用满 %d 分钟，已断网，等待答题", a.name(d), d.Policy.Minutes))
			a.logf("warn", "%s 用满 %d 分钟，锁定并出题（%d 题）", a.name(d), d.Policy.Minutes, len(d.Quiz))
		}
	}
	_ = a.save()
}

// addUsageTick 用本轮计数增量判断这 3 秒算不算「在用」。
// 单独拆出来是为了能被测试直接喂字节数，不依赖 nft。
func (a *App) addUsageTick(d *Device, bytes uint64) bool {
	delta := uint64(0)
	if bytes >= d.LastBytes {
		delta = bytes - d.LastBytes
	}
	d.LastBytes = bytes
	return delta >= 1500
}

func (a *App) name(d *Device) string {
	if d.Host != "" && d.Host != "*" {
		return d.Host
	}
	return d.IP
}

func (a *App) loop() {
	t := time.NewTicker(3 * time.Second)
	for range t.C {
		a.tick()
	}
}

// ---------------------------------------------------------------- HTTP

type deviceView struct {
	MAC          string    `json:"mac"`
	IP           string    `json:"ip"`
	Host         string    `json:"host"`
	Online       bool      `json:"online"`
	Wifi         bool      `json:"wifi"`      // 此刻连着 Wi-Fi
	Connected    bool      `json:"connected"` // 是否显示（没连着就隐藏）
	Managed      bool      `json:"managed"`   // 是否设了规则（用于置顶/统计）
	Status       string    `json:"status"`
	StatusText   string    `json:"statusText"`
	UsedSec      int       `json:"usedSec"`
	BudgetSec    int       `json:"budgetSec"`
	RemainingSec int       `json:"remainingSec"`
	Minutes      int       `json:"minutes"`
	Level        string    `json:"level"`
	Mode         string    `json:"mode"`
	RandCount    int       `json:"randCount"`
	Round        int       `json:"round"`
	Passed       int       `json:"passed"`
	Correct      int       `json:"correct"`
	WrongTotal   int       `json:"wrongTotal"`
	Questions    int       `json:"questions"`
	Blocked      bool      `json:"blocked"`
	Ignored      bool      `json:"ignored"`
	UnlockUntil  time.Time `json:"unlockUntil"`
	LastSeen     time.Time `json:"lastSeen"`
	RandomMAC    bool      `json:"randomMac"`
	Probation    bool      `json:"probation"`
	AutoAdopted  bool      `json:"autoAdopted"`
	OldMACs      []string  `json:"oldMacs,omitempty"`
	// 本轮答题的实时进度 / 一次答对情况，家长端用来判断孩子是真会还是乱点
	QuizDone   int         `json:"quizDone,omitempty"`   // 已定下来的题数（答过或跳过）
	QuizFirst  int         `json:"quizFirst,omitempty"`  // 首轮就答对的题数
	QuizRedo   int         `json:"quizRedo,omitempty"`   // 首轮错、在重做轮补对的题数
	QuizMissed int         `json:"quizMissed,omitempty"` // 两次都没做对的题数
	QuizRush   int         `json:"quizRush,omitempty"`   // 出题 1.2 秒内就点下去的「秒选」次数
	LastQuiz   *QuizResult `json:"lastQuiz,omitempty"`
}

func policyCount(p *Policy) int {
	if p == nil {
		return 0
	}
	if p.Random {
		if p.RandCount < 1 {
			return 5
		}
		return p.RandCount
	}
	return len(p.Questions)
}

// newQuizFor 生成本轮题目：随机模式每次重新抽，手动模式用家长选好的
func (a *App) newQuizFor(p *Policy) []Question {
	if p == nil {
		return nil
	}
	if p.Random {
		n := p.RandCount
		if n < 1 {
			n = 5
		}
		return a.mixBank(normLevel(p.Level), nil, n)
	}
	return append([]Question(nil), p.Questions...)
}

// quizQuestions 返回当前这一轮的题目
func quizQuestions(d *Device) []Question {
	if len(d.Quiz) > 0 {
		return d.Quiz
	}
	if d.Policy != nil {
		return d.Policy.Questions
	}
	return nil
}

// mergeByHost 处理手机重连后 MAC 变化（私有 Wi-Fi 地址）导致的重复设备
func (a *App) mergeByHost() {
	a.mergeByHostCounters(a.readCounters())
}

func (a *App) mergeByHostCounters(counters map[string]uint64) {
	leaseMACs := map[string]bool{}
	if b, err := os.ReadFile("/tmp/dhcp.leases"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 3 {
				leaseMACs[strings.ToUpper(f[1])] = true
			}
		}
	}
	groups := map[string][]*Device{}
	for _, d := range a.state.Devices {
		h := normalizeHost(d.Host)
		if h == "" {
			continue
		}
		groups[h] = append(groups[h], d)
	}
	for _, list := range groups {
		if len(list) < 2 {
			continue
		}
		// 身份跟着「当前在线的那台」走：换 MAC 后旧条目往往还在邻居表里且时间更新，
		// 不能让旧 MAC 抢回身份，否则之后按新 MAC 统计的流量就记不到这台设备上。
		sort.Slice(list, func(i, j int) bool {
			li, lj := leaseMACs[list[i].MAC], leaseMACs[list[j].MAC]
			if li != lj {
				return li // 租约里的 MAC 才是这台设备现在真正在用的
			}
			oi, oj := a.deviceOnline(list[i]), a.deviceOnline(list[j])
			if oi != oj {
				return oi
			}
			return list[i].LastSeen.After(list[j].LastSeen)
		})
		keep := list[0]
		for _, o := range list[1:] {
			a.absorbDevice(keep, o)
		}
		// 计数器基线只在「回退」时对齐（nft 表重建、计数归零）。
		// 每轮无条件对齐会把这一轮的真实增量吞掉，表现为「用了半小时只算几分钟」。
		if v, ok := counters[keep.MAC]; ok && v < keep.LastBytes {
			keep.LastBytes = v
		}
	}
	a.inheritRotated()
	// 清理 7 天没出现、也没规则的僵尸条目
	for mac, d := range a.state.Devices {
		if d.Policy == nil && time.Since(d.LastSeen) > 7*24*time.Hour {
			delete(a.state.Devices, mac)
		}
	}
}

// adoptDevice 新设备自动纳管：先给少量试用时长，试用用完后按默认时长走。
// 这样「换一个随机 MAC 就重新领一份额度」的漏洞就失效了。
func (a *App) adoptDevice(d *Device) {
	if a.demo || !a.cfg.Enabled || !a.cfg.AutoManage || d == nil {
		return
	}
	if d.Ignored || d.Policy != nil || d.AutoAdopted {
		return
	}
	if time.Since(d.LastSeen) > 10*time.Minute {
		return
	}
	grace := a.cfg.NewDeviceGraceMin * 60
	bucket := graceBucket(d)
	if grace > 0 {
		a.ensureGraceMap()
		if left := grace - a.state.GraceSpent[bucket]; left < grace {
			grace = left
		}
	}
	if grace < 0 {
		grace = 0
	}
	graceMin := grace / 60
	if grace > 0 && graceMin == 0 {
		graceMin = 1
	}
	d.Policy = &Policy{Minutes: graceMin, Level: a.cfg.Level, Random: true, RandCount: 3, PushedAt: time.Now()}
	d.Probation = true
	d.AutoAdopted = true
	if d.Round == 0 {
		d.Round = 1
	}
	if graceMin == 0 {
		a.logf("info", "新设备 %s（%s）自动纳管：当天试用额度已用完，连上即答题（每 %d 分钟一轮）", hostLabel(d), macKind(d.MAC), a.cfg.DefaultMinutes)
	} else {
		a.logf("info", "新设备 %s（%s）自动纳管：先试用 %d 分钟（这台设备当天剩余 %d 秒），之后每 %d 分钟答题", hostLabel(d), macKind(d.MAC), graceMin, grace, a.cfg.DefaultMinutes)
	}
}

func (a *App) ensureGraceMap() {
	if a.state.GraceSpent == nil {
		a.state.GraceSpent = map[string]int{}
	}
}

// graceBucket 试用额度的归属：同一台设备换了随机 MAC，主机名不变 → 还是同一份额度；
// 家里新买的设备主机名不同 → 各领各的，不会被别人的轮换扣光。
func graceBucket(d *Device) string {
	h := strings.ToLower(strings.TrimSpace(d.Host))
	if h == "" || h == "*" || h == "?" || h == "-" {
		return ""
	}
	return h
}

// absorbDevice 把 o 的状态并入 keep（同一台设备换了 MAC），然后用过的 MAC 记进历史，
// 断网时历史 MAC 一起封，防止换回旧 MAC 继续上网。
func (a *App) absorbDevice(keep, o *Device) {
	if keep == nil || o == nil || keep == o {
		return
	}
	// 已经并过、且没有新状态要搬：直接返回。
	// 否则 refreshDevices 每 3 秒都会把邻居表/租约里的旧 MAC 再并一次，
	// 日志刷屏、每轮多 fork 一次 nft，还会把计时基线打乱。
	if o.Ignored && strings.EqualFold(o.MergedInto, keep.MAC) && o.Policy == nil && !o.Blocked {
		return
	}
	if o.Policy != nil {
		if keep.Policy == nil || (keep.Probation && !o.Probation) || o.UsedSec > keep.UsedSec {
			keep.Policy = o.Policy
			keep.UsedSec = o.UsedSec
			keep.Round = o.Round
			keep.Passed = o.Passed
			keep.Correct = o.Correct
			keep.WrongTotal = o.WrongTotal
			keep.Mistakes = mergeMistakes(keep.Mistakes, o.Mistakes)
			keep.Attempts = o.Attempts
			keep.Probation = o.Probation
			keep.AutoAdopted = o.AutoAdopted
			keep.Blocked = o.Blocked
			keep.QuizPending = o.QuizPending
			keep.Quiz = o.Quiz
			keep.QuizAt = o.QuizAt
			keep.UnlockUntil = o.UnlockUntil
		} else if o.Blocked && !keep.Blocked {
			keep.Blocked = true
			keep.QuizPending = o.QuizPending
			keep.Quiz = o.Quiz
			keep.QuizAt = o.QuizAt
		}
	}
	if o.Blocked {
		keep.Blocked = true
		if len(keep.Quiz) == 0 {
			keep.Quiz = o.Quiz
			keep.QuizAt = o.QuizAt
			keep.QuizPending = o.QuizPending
		}
		if keep.UsedSec < o.UsedSec {
			keep.UsedSec = o.UsedSec
		}
	}
	if o.MAC != "" && !strings.EqualFold(o.MAC, keep.MAC) && !contains(keep.OldMACs, o.MAC) {
		keep.OldMACs = append(keep.OldMACs, o.MAC)
	}
	for _, m := range o.OldMACs {
		if !strings.EqualFold(m, keep.MAC) && !contains(keep.OldMACs, m) {
			keep.OldMACs = append(keep.OldMACs, m)
		}
	}
	o.Policy = nil
	o.Blocked = false
	o.QuizPending = false
	o.Quiz = nil
	o.UnlockUntil = time.Time{}
	o.Ignored = true
	o.MergedInto = keep.MAC
	if keep.IP != "" {
		a.applyBlock(keep, keep.Blocked)
	}
	a.logf("info", "同一台设备换了 MAC：%s → %s，计时与断网状态已继承", o.MAC, keep.MAC)
}

// inheritRotated 主机名拿不到（dnsmasq 里是 *）时的兜底：
// 一台被锁的设备刚刚离线，紧接着出现一台随机 MAC 的新设备，就认为是同一台机器。
func (a *App) inheritRotated() {
	now := time.Now()
	for _, d := range a.state.Devices {
		if d.Ignored || d.Passed > 0 {
			continue
		}
		// 候选：试用期内的自动纳管设备，或者根本没纳管的新 MAC。
		// 后者是 autoManage 关闭时的主要逃逸口：孩子换随机 MAC 就成了「新设备」。
		managedTrial := d.Probation && d.UsedSec <= 60
		unmanaged := d.Policy == nil && !d.Blocked && d.UsedSec == 0
		if !managedTrial && !unmanaged {
			continue
		}
		if now.Sub(d.LastSeen) > 10*time.Minute {
			continue
		}
		var best *Device
		ambiguous := false
		for _, o := range a.state.Devices {
			if o == d || o.Ignored || strings.EqualFold(o.MAC, d.MAC) {
				continue
			}
			if now.Sub(o.LastSeen) > 20*time.Minute {
				continue
			}
			if unmanaged && !o.Blocked && !o.QuizPending {
				continue // 只认「正在被断网/正在答题」的那台，别把同名的另一台新设备误吞
			}
			sameIP := d.IP != "" && d.IP == o.IP
			randPair := isRandomMAC(o.MAC) && isRandomMAC(d.MAC)
			// 同一台设备换了 MAC：主机名相同；或同一个 IP 上原先那台正在被断网。
			// 后者不能要求「旧设备已离线」——被断网的设备本来就不产生流量，等不到离线。
			sameH := sameHost(o.Host, d.Host) && strings.TrimSpace(d.Host) != "*"
			if !sameH && !(sameIP && randPair) {
				continue
			}
			// 试用期内的设备仍按「旧设备已离线」判断，避免与合并逻辑打架
			if !unmanaged && a.deviceOnline(o) {
				continue
			}
			if best != nil {
				ambiguous = true
				break
			}
			best = o
		}
		if best != nil && !ambiguous {
			a.absorbDevice(d, best)
			a.logf("info", "识别为同一台设备（MAC 轮换）：%s 的 %s → %s，直接继承断网状态", hostLabel(best), best.MAC, d.MAC)
		}
	}
}

// blockMACs 断网时要封的全部 MAC：当前 MAC + 这台设备用过的历史 MAC
func (a *App) blockMACs(d *Device) []string {
	out := make([]string, 0, len(d.OldMACs)+1)
	if d.MAC != "" {
		out = append(out, d.MAC)
	}
	for _, m := range d.OldMACs {
		if m != "" && !strings.EqualFold(m, d.MAC) {
			out = append(out, m)
		}
	}
	return out
}

// isRandomMAC 判断是否是「本地管理地址」，即手机私有/随机 MAC
func isRandomMAC(mac string) bool {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) < 1 {
		return false
	}
	return hw[0]&0x02 != 0
}

func macKind(mac string) string {
	if isRandomMAC(mac) {
		return "随机 MAC"
	}
	return "固定 MAC"
}

func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "" || h == "*" || h == "?" || h == "-" || strings.HasPrefix(h, "android-") && len(h) < 9 {
		return ""
	}
	return h
}

func sameHost(a1, a2 string) bool {
	x, y := normalizeHost(a1), normalizeHost(a2)
	return x != "" && x == y
}

func hostLabel(d *Device) string {
	if h := normalizeHost(d.Host); h != "" {
		return d.Host
	}
	return d.MAC
}

func policyLevel(p *Policy) string {
	if p == nil {
		return "k"
	}
	if p.Level != "" {
		return normLevel(p.Level)
	}
	if len(p.Questions) > 0 {
		return normLevel(p.Questions[0].Level)
	}
	return "k"
}

func (a *App) view(d *Device) deviceView {
	v := deviceView{
		MAC: d.MAC, IP: d.IP, Host: d.Host, Online: a.deviceOnline(d),
		Wifi: a.wifiConnected(d), Connected: a.connected(d), Managed: d.Policy != nil,
		UsedSec: d.UsedSec, Round: d.Round, Passed: d.Passed, Correct: d.Correct, WrongTotal: d.WrongTotal,
		Blocked: d.Blocked, Ignored: d.Ignored, UnlockUntil: d.UnlockUntil, LastSeen: d.LastSeen,
		RandomMAC: isRandomMAC(d.MAC), Probation: d.Probation, AutoAdopted: d.AutoAdopted, OldMACs: d.OldMACs,
	}
	for _, m := range d.QuizMarks {
		v.QuizDone++
		switch m {
		case markRight:
			v.QuizFirst++
		case markRedoOK:
			v.QuizRedo++
		case markMissed:
			v.QuizMissed++
		}
	}
	for _, m := range d.Mistakes {
		if m.Ms > 0 && m.Ms < 1200 {
			v.QuizRush++
		}
	}
	v.LastQuiz = d.LastQuiz
	if d.Policy != nil {
		v.Minutes = d.Policy.Minutes
		v.Level = policyLevel(d.Policy)
		v.Questions = policyCount(d.Policy)
		if d.Policy.Random {
			v.Mode = "random"
		} else {
			v.Mode = "manual"
		}
		v.RandCount = d.Policy.RandCount
		v.BudgetSec = d.Policy.Minutes * 60
		v.RemainingSec = v.BudgetSec - d.UsedSec
		if v.RemainingSec < 0 {
			v.RemainingSec = 0
		}
	}
	switch {
	case d.Ignored:
		v.Status, v.StatusText = "free", "不管控"
	case !d.UnlockUntil.IsZero() && time.Now().Before(d.UnlockUntil):
		left := int(time.Until(d.UnlockUntil).Minutes()) + 1
		v.Status, v.StatusText = "unlock", fmt.Sprintf("临时放行 · 剩 %d 分钟", left)
	case d.Blocked:
		v.Status, v.StatusText = "locked", "已断网 · 待答题"
	case !v.Connected:
		v.Status, v.StatusText = "offline", "未连接"
	case d.Policy == nil:
		v.Status, v.StatusText = "free", "未设置"
	case !v.Online:
		v.Status, v.StatusText = "offline", "离线"
	case d.UsedSec == 0:
		v.Status, v.StatusText = "running", "刚开始使用"
	default:
		v.Status, v.StatusText = "running", "使用中"
	}
	return v
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) handleRuntimeLog(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	level := r.URL.Query().Get("level")
	a.logMu.Lock()
	logs := make([]SysLog, 0, len(a.sysLogs))
	for _, l := range a.sysLogs {
		if level != "" && level != "all" && l.Level != level {
			continue
		}
		logs = append(logs, l)
	}
	a.logMu.Unlock()
	if len(logs) > limit {
		logs = logs[len(logs)-limit:]
	}
	writeJSON(w, 200, map[string]interface{}{
		"logs":    logs,
		"version": appVersion,
		"uptime":  int(time.Since(a.started).Seconds()),
	})
}

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	views := make([]deviceView, 0, len(a.state.Devices))
	for _, d := range a.state.Devices {
		if d.Ignored {
			continue
		}
		views = append(views, a.view(d))
	}
	sort.Slice(views, func(i, j int) bool {
		mi, mj := views[i].Managed, views[j].Managed
		if mi != mj {
			return mi // 管控中的设备置顶
		}
		return views[i].UsedSec > views[j].UsedSec
	})
	v4, v6 := a.lanAddrs()
	writeJSON(w, 200, map[string]interface{}{
		"devices":      views,
		"config":       a.cfg,
		"logs":         a.state.Logs,
		"version":      appVersion,
		"demo":         a.demo,
		"nftAvailable": a.nftAvailable() || a.demo || a.dryRun,
		"offload":      a.offload,
		"lanAddrs":     append(v4, v6...),
		"bank":         a.bankView(),
		"wifiKnown":    a.wifiKnown,
		"serverNow":    time.Now(),
	})
}

func (a *App) handlePush(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MAC       string     `json:"mac"`
		Minutes   int        `json:"minutes"`
		Level     string     `json:"level"`
		Random    bool       `json:"random"`
		Count     int        `json:"count"`
		Questions []Question `json:"questions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	if req.Minutes < 1 || req.Minutes > 480 {
		writeJSON(w, 400, map[string]string{"error": "时长需在 1~480 分钟之间"})
		return
	}

	if req.Random {
		if req.Count < 1 {
			req.Count = 5
		}
		if req.Count > 10 {
			writeJSON(w, 400, map[string]string{"error": "随机题目数量需在 1~10 之间"})
			return
		}
		req.Level = normLevel(req.Level)
		req.Questions = nil
	} else {
		if len(req.Questions) < 1 || len(req.Questions) > 6 {
			writeJSON(w, 400, map[string]string{"error": "请选择 1~6 道题目"})
			return
		}
		for i, q := range req.Questions {
			if q.Prompt == "" || len(q.Options) < 2 || q.Answer == "" {
				writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("第 %d 题内容不完整", i+1)})
				return
			}
			if !contains(q.Options, q.Answer) {
				writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("第 %d 题的答案不在选项里", i+1)})
				return
			}
			req.Questions[i].Label = typeLabel(q.Type)
			req.Questions[i].Level = typeLevel(q.Type)
		}
		req.Level = typeLevel(req.Questions[0].Type)
		req.Count = len(req.Questions)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.state.Devices[req.MAC]
	if d == nil {
		writeJSON(w, 404, map[string]string{"error": "设备不存在"})
		return
	}
	d.Policy = &Policy{
		Minutes: req.Minutes, Level: req.Level, Random: req.Random,
		RandCount: req.Count, Questions: req.Questions, PushedAt: time.Now(),
	}
	d.UsedSec = 0
	d.Blocked = false
	d.QuizPending = false
	d.Quiz = nil
	d.QuizMarks = nil
	d.Probation = false
	d.UnlockUntil = time.Time{}
	if d.Round == 0 {
		d.Round = 1
	}
	a.applyBlock(d, false)
	mode := fmt.Sprintf("%d 道题", req.Count)
	if req.Random {
		mode = fmt.Sprintf("随机 %d 道题", req.Count)
	}
	a.addLog("push", fmt.Sprintf("已向 %s 推送规则：每使用 %d 分钟答 %s", a.name(d), req.Minutes, mode))
	a.logf("info", "推送规则：%s 每 %d 分钟 %s（%s）", a.name(d), req.Minutes, mode, req.Level)
	_ = a.save()
	writeJSON(w, 200, map[string]interface{}{"ok": true, "device": a.view(d)})
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (a *App) handleDeviceAction(w http.ResponseWriter, r *http.Request) {
	// /api/device/{mac}/{action}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/device/"), "/")
	if len(parts) != 2 {
		writeJSON(w, 400, map[string]string{"error": "路径错误"})
		return
	}
	mac, action := parts[0], parts[1]
	var body struct {
		Minutes int  `json:"minutes"`
		On      bool `json:"on"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.state.Devices[mac]
	if d == nil {
		writeJSON(w, 404, map[string]string{"error": "设备不存在"})
		return
	}
	switch action {
	case "lock":
		if d.Policy == nil {
			writeJSON(w, 400, map[string]string{"error": "请先设置题目再锁定"})
			return
		}
		d.Blocked = true
		d.QuizPending = true
		d.UnlockUntil = time.Time{} // 手动断网优先于之前的临时放行
		d.UsedSec = d.Policy.Minutes * 60
		d.Quiz = a.freshQuiz(d, d.Policy)
		d.QuizAt = time.Now()
		a.applyBlock(d, true)
		a.addLog("lock", fmt.Sprintf("家长手动断网：%s", a.name(d)))
		a.logf("info", "家长手动断网：%s", a.name(d))
	case "unlock":
		m := body.Minutes
		if m <= 0 {
			m = 15
		}
		d.Blocked = false
		d.QuizPending = false
		// 不清零已用时长：临时放行就是「多给 m 分钟」，这段时间照常计时，
		// 到点后按真实用量继续判断，否则每次放行等于白送一整轮额度。
		d.UnlockUntil = time.Now().Add(time.Duration(m) * time.Minute)
		a.applyBlock(d, false)
		a.addLog("unlock", fmt.Sprintf("家长临时放行 %s %d 分钟", a.name(d), m))
		a.logf("info", "家长临时放行 %s %d 分钟", a.name(d), m)
	case "reset":
		if d.Blocked {
			a.applyBlock(d, false)
		}
		d.Policy = nil
		d.UsedSec = 0
		d.Blocked = false
		d.QuizPending = false
		d.UnlockUntil = time.Time{}
		d.Round = 0
		a.addLog("info", fmt.Sprintf("已取消 %s 的管控", a.name(d)))
	case "ignore":
		d.Ignored = body.On
		if d.Ignored && d.Blocked {
			d.Blocked = false
			a.applyBlock(d, false)
		}
	default:
		writeJSON(w, 400, map[string]string{"error": "未知操作"})
		return
	}
	_ = a.save()
	writeJSON(w, 200, map[string]interface{}{"ok": true, "device": a.view(d)})
}

func (a *App) handleBank(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	level := normLevel(q.Get("level"))
	n, _ := strconv.Atoi(q.Get("count"))
	if n <= 0 {
		n = 12
	}
	var types []string
	for _, t := range strings.Split(q.Get("types"), ",") {
		if _, ok := typeMeta[t]; ok {
			types = append(types, t)
		}
	}
	writeJSON(w, 200, map[string]interface{}{
		"level": level, "questions": a.mixBank(level, types, n),
	})
}

func (a *App) nftAvailable() bool {
	_, err := exec.LookPath("nft")
	return err == nil
}

// ensureNft 尽力自动装好依赖（离线时返回 false，由界面提示家长）
func (a *App) ensureNft() bool {
	if a.nftAvailable() {
		return true
	}
	if a.demo || a.dryRun {
		return true
	}
	log.Printf("缺少 nftables，尝试自动安装依赖")
	for _, args := range [][]string{{"update"}, {"install", "nftables"}, {"install", "kmod-nft-nat"}} {
		cmd := exec.Command("opkg", args...)
		cmd.Env = append(os.Environ(), "IPKG_NO_SCRIPT=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("opkg %v 失败: %v %s", args, err, strings.TrimSpace(string(out)))
		}
	}
	ok := a.nftAvailable()
	if ok {
		log.Printf("依赖安装完成，重新下发 nft 规则")
		a.mu.Lock()
		a.syncNft()
		a.mu.Unlock()
	}
	return ok
}

func (a *App) handleRepair(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.ensureNoFlowOffload()
	a.mu.Unlock()
	ok := a.ensureNft()
	if ok {
		a.mu.Lock()
		a.addLog("info", "依赖检查完成，nftables 可用")
		a.mu.Unlock()
	} else {
		a.mu.Lock()
		a.addLog("info", "nftables 仍不可用，请检查网络后手动 opkg install nftables")
		a.mu.Unlock()
	}
	writeJSON(w, 200, map[string]interface{}{"ok": ok, "nftAvailable": ok})
}

func (a *App) handleConfig(w http.ResponseWriter, r *http.Request) {
	var req Config
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if req.DefaultMinutes < 1 || req.DefaultMinutes > 480 {
		writeJSON(w, 400, map[string]string{"error": "默认时长不合法"})
		return
	}
	if req.NewDeviceGraceMin < 0 || req.NewDeviceGraceMin > 120 {
		writeJSON(w, 400, map[string]string{"error": "新设备试用时长需在 0-120 分钟"})
		return
	}
	// 重念间隔：0 = 只念一次，上限 5 分钟，别让手滑填出个一天一次
	if req.SpeakEvery < 0 {
		req.SpeakEvery = 0
	}
	if req.SpeakEvery > 300 {
		req.SpeakEvery = 300
	}
	req.Level = normLevel(req.Level)
	req.Schema = configSchema
	if req.Types == nil {
		req.Types = map[string][]string{}
	}
	// 严格模式开关一改，本轮已有的半截记录就作废：不然孩子会被上一套规则
	// 记下的 mark 卡住（比如已在重做轮，家长关掉严格后又打不开）。
	strictChanged := a.cfg.QuizStrict != req.QuizStrict
	a.cfg = req
	if strictChanged {
		for _, d := range a.state.Devices {
			d.QuizMarks = nil
			d.QuizStage = 0
		}
	}
	a.saveConfig()
	if !a.cfg.Enabled {
		for _, d := range a.state.Devices {
			if d.Blocked {
				d.Blocked = false
				d.QuizPending = false
				a.applyBlock(d, false)
			}
		}
	} else {
		a.syncNft()
	}
	a.addLog("info", "家长更新了全局设置")
	_ = a.save()
	writeJSON(w, 200, map[string]interface{}{"ok": true, "config": a.cfg})
}

// ------- 孩子端

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (a *App) findDevice(r *http.Request) *Device {
	if mac := r.URL.Query().Get("mac"); mac != "" {
		if d := a.state.Devices[strings.ToUpper(mac)]; d != nil {
			return d
		}
	}
	ip := clientIP(r)
	for _, d := range a.state.Devices {
		if d.IP == ip {
			return d
		}
	}
	return nil
}

func publicQuestions(qs []Question) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(qs))
	for _, q := range qs {
		out = append(out, map[string]interface{}{
			"id": q.ID, "type": q.Type, "label": q.Label, "prompt": q.Prompt,
			"visual": q.Visual, "scene": q.Scene, "options": q.Options, "hint": q.Hint,
		})
	}
	return out
}

func (a *App) handleQuiz(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.findDevice(r)
	if d == nil {
		writeJSON(w, 404, map[string]string{"error": "没有识别到设备，请连接家中 Wi-Fi 后再试"})
		return
	}
	preview := r.URL.Query().Get("preview") == "1"
	if d.Policy == nil {
		writeJSON(w, 200, map[string]interface{}{"state": "ok", "mac": d.MAC, "device": a.name(d), "minutes": 0, "questions": []interface{}{}, "sound": a.cfg.Sound, "speak": a.cfg.Speak, "speakEvery": a.cfg.SpeakEvery})
		return
	}
	if !d.Blocked && !d.QuizPending && !preview {
		writeJSON(w, 200, map[string]interface{}{
			"state": "ok", "mac": d.MAC, "device": a.name(d), "minutes": d.Policy.Minutes,
			"remain": d.Policy.Minutes*60 - d.UsedSec, "questions": []interface{}{},
			"sound": a.cfg.Sound, "speak": a.cfg.Speak, "speakEvery": a.cfg.SpeakEvery,
		})
		return
	}
	qs := quizQuestions(d)
	if d.Blocked || d.QuizPending {
		if len(qs) == 0 {
			d.Quiz = a.freshQuiz(d, d.Policy)
			d.QuizAt = time.Now()
			qs = d.Quiz
			_ = a.save()
		}
	} else if preview {
		qs = a.newQuizFor(d.Policy)
	}
	// 兜底：题库里混进「答案不在选项里」的坏题，孩子怎么点都错，绝不能下发
	if bad := a.dropUnanswerable(&qs); bad > 0 {
		a.logf("warn", "有 %d 道题的答案不在选项里，已换成新题", bad)
		// 判定和交卷都要用换过之后的这一份，否则交卷时又拿坏题来比对，
		// 孩子明明都答对了还是过不了
		if d.Blocked || d.QuizPending {
			d.Quiz = qs
			d.QuizMarks = nil
			d.QuizAt = time.Now()
			_ = a.save()
		}
	}
	writeJSON(w, 200, map[string]interface{}{
		"state":      "locked",
		"mac":        d.MAC,
		"device":     a.name(d),
		"minutes":    d.Policy.Minutes,
		"round":      d.Round,
		"random":     d.Policy.Random,
		"questions":  publicQuestions(qs),
		"strict":     a.cfg.QuizStrict,
		"marks":      d.QuizMarks,
		"stage":      d.QuizStage,
		"preview":    preview,
		"sound":      a.cfg.Sound,
		"speak":      a.cfg.Speak,
		"speakEvery": a.cfg.SpeakEvery,
	})
}

// dropUnanswerable 踢掉答不对的坏题，并用生成题补齐，避免孩子卡死
func (a *App) dropUnanswerable(qs *[]Question) int {
	list := *qs
	kept := make([]Question, 0, len(list))
	dropped := 0
	for _, q := range list {
		if answerable(q) {
			kept = append(kept, q)
			continue
		}
		dropped++
	}
	if dropped == 0 {
		return 0
	}
	if len(kept) > 0 {
		ref := kept[0]
		for i := 0; i < dropped && i < 20; i++ {
			if nq := genQuestionAt(ref.Level, ref.Type); answerable(nq) {
				kept = append(kept, nq)
			}
		}
	}
	*qs = kept
	return dropped
}

// handleCheck 单题判定：孩子点一下就能知道对错，但答案始终留在路由器上
func (a *App) handleCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MAC    string `json:"mac"`
		ID     string `json:"id"`
		Choice string `json:"choice"`
		Round  int    `json:"round"` // 1 = 首轮，2 = 错题重做；缺省说明是老客户端
		Ms     int    `json:"ms"`    // 从出题到点下选项用了多少毫秒（识别秒选）
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.state.Devices[strings.ToUpper(req.MAC)]
	if d == nil || d.Policy == nil {
		writeJSON(w, 404, map[string]string{"error": "没有答题任务"})
		return
	}
	round := req.Round
	if round < 1 {
		round = 1
	}
	// 老客户端不发 round：为了不让缓存里的旧页面卡死，这一种请求退回旧行为
	// （可以反复点）；新页面一定带 round，所以正常孩子端是被约束的。
	strict := a.cfg.QuizStrict && req.Round > 0
	for _, q := range quizQuestions(d) {
		if q.ID != req.ID {
			continue
		}
		if d.QuizMarks == nil {
			d.QuizMarks = map[string]int{}
		}
		mark := d.QuizMarks[q.ID]
		// 首答即定：这一轮里答过的题不再接受第二次尝试。
		// 刷新页面、重开浏览器、重放请求都绕不过，因为记账在路由器上。
		if strict {
			// 首轮：这题没答过、且还没进重做阶段；重做轮：必须服务端已经放行到重做，
			// 而且这题确实是首轮错的。客户端自己说 round=2 不算，得看服务端的阶段。
			if round == 1 && (mark != 0 || d.QuizStage == 2) {
				writeJSON(w, 200, map[string]interface{}{"ok": false, "dup": true, "final": true})
				return
			}
			if round >= 2 && (mark != markRetry || d.QuizStage != 2) {
				writeJSON(w, 200, map[string]interface{}{"ok": false, "dup": true, "final": true})
				return
			}
		}
		if req.Choice == q.Answer {
			if strict {
				if round >= 2 {
					d.QuizMarks[q.ID] = markRedoOK
				} else {
					d.QuizMarks[q.ID] = markRight
				}
				_ = a.save()
			}
			writeJSON(w, 200, map[string]interface{}{"ok": true})
			return
		}
		// 答错当场记账：家长端「错题」页要能看到孩子选了什么、正确答案是什么
		d.WrongTotal++
		d.Mistakes = appendMistakes(d.Mistakes, Mistake{
			At: time.Now(), Device: a.name(d), QID: q.ID, Type: q.Type, Label: q.Label,
			Prompt: q.Prompt, Visual: q.Visual, Scene: q.Scene,
			Choice: req.Choice, Answer: q.Answer, Attempt: round, Ms: req.Ms,
		})
		a.addLog("fail", fmt.Sprintf("%s 答错「%s」：选了 %s，正确是 %s", a.name(d), truncRunes(q.Prompt, 22), req.Choice, q.Answer))
		a.logf("warn", "%s 答错一题（%s）选 %s / 正解 %s", a.name(d), q.ID, req.Choice, q.Answer)
		if strict && round >= 2 {
			// 重做也错：这题算没学会，把答案和提示交回去让孩子照着看一遍
			d.QuizMarks[q.ID] = markMissed
			_ = a.save()
			writeJSON(w, 200, map[string]interface{}{
				"ok": false, "final": true, "missed": true,
				"answer": q.Answer, "hint": q.Hint,
			})
			return
		}
		if strict {
			d.QuizMarks[q.ID] = markRetry
			_ = a.save()
			writeJSON(w, 200, map[string]interface{}{"ok": false, "final": true})
			return
		}
		_ = a.save()
		writeJSON(w, 200, map[string]interface{}{"ok": false})
		return
	}
	writeJSON(w, 404, map[string]string{"error": "题目不存在"})
}

const maxMistakes = 60

// appendMistakes 追加一条并只留最近 maxMistakes 条
func appendMistakes(list []Mistake, m Mistake) []Mistake {
	list = append(list, m)
	if len(list) > maxMistakes {
		list = list[len(list)-maxMistakes:]
	}
	return list
}

// mergeMistakes 合并两台记录（随机 MAC 归并时用），按时间排序去重
func mergeMistakes(a, b []Mistake) []Mistake {
	seen := map[string]bool{}
	out := make([]Mistake, 0, len(a)+len(b))
	for _, m := range append(append([]Mistake{}, a...), b...) {
		k := m.QID + "|" + m.Choice + "|" + m.At.Format(time.RFC3339Nano)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	if len(out) > maxMistakes {
		out = out[len(out)-maxMistakes:]
	}
	return out
}

// handleMistakes 家长端「错题」：GET 列出（新的在前），POST 清空
func (a *App) handleMistakes(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Method == http.MethodPost {
		for _, d := range a.state.Devices {
			d.Mistakes = nil
			d.WrongTotal = 0
		}
		_ = a.save()
		writeJSON(w, 200, map[string]interface{}{"ok": true})
		return
	}
	all := []Mistake{}
	for _, d := range a.state.Devices {
		all = append(all, d.Mistakes...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].At.After(all[j].At) })
	total := len(all)
	if len(all) > 100 {
		all = all[:100]
	}
	writeJSON(w, 200, map[string]interface{}{"total": total, "items": all})
}

func (a *App) handleSubmit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MAC     string            `json:"mac"`
		Answers map[string]string `json:"answers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.state.Devices[strings.ToUpper(req.MAC)]
	if d == nil || d.Policy == nil {
		writeJSON(w, 404, map[string]string{"error": "设备没有答题任务"})
		return
	}
	qs := quizQuestions(d)
	correct := 0
	wrong := []string{}
	missed := []string{}
	if a.cfg.QuizStrict {
		// 严格模式：不看客户端交上来的 answers（那玩意能伪造），
		// 只认服务端记的每题 mark。没答完 → 让孩子回去答；
		// 首轮错、还没重做 → 让他进重做轮；重做也错的放行但留账。
		redo := []string{}
		pending := []string{}
		for _, q := range qs {
			switch d.QuizMarks[q.ID] {
			case markRight, markRedoOK:
			case markRetry:
				redo = append(redo, q.ID)
			case markMissed:
				missed = append(missed, q.ID)
			default:
				pending = append(pending, q.ID)
			}
		}
		if len(pending) > 0 {
			writeJSON(w, 200, map[string]interface{}{"ok": false, "need": "answer", "pending": pending})
			return
		}
		if len(redo) > 0 {
			d.QuizStage = 2
			_ = a.save()
			a.logf("info", "%s 首轮错 %d 题，进重做轮", a.name(d), len(redo))
			writeJSON(w, 200, map[string]interface{}{"ok": false, "need": "redo", "redo": redo})
			return
		}
		correct = len(qs) - len(missed)
		if len(missed) > 0 {
			a.addLog("fail", fmt.Sprintf("%s 有 %d 道题重做也没做对，已放行并记入错题", a.name(d), len(missed)))
			a.logf("warn", "%s 重做仍错 %d 题，放行（记错题）", a.name(d), len(missed))
		}
	} else {
		for _, q := range qs {
			if req.Answers[q.ID] == q.Answer {
				correct++
			} else {
				wrong = append(wrong, q.ID)
			}
		}
	}
	if correct != len(qs) && !a.cfg.QuizStrict {
		d.Attempts++
		d.WrongTotal += len(qs) - correct
		for _, q := range qs {
			choice, ok := req.Answers[q.ID]
			if ok && choice == q.Answer {
				continue
			}
			if choice == "" {
				choice = "（没答）"
			}
			d.Mistakes = appendMistakes(d.Mistakes, Mistake{
				At: time.Now(), Device: a.name(d), QID: q.ID, Type: q.Type, Label: q.Label,
				Prompt: q.Prompt, Visual: q.Visual, Scene: q.Scene,
				Choice: choice, Answer: q.Answer,
			})
		}
		a.addLog("fail", fmt.Sprintf("%s 答对 %d/%d 题，继续作答", a.name(d), correct, len(qs)))
		a.logf("warn", "%s 答错 %d 题（答对 %d/%d），仍锁定", a.name(d), len(qs)-correct, correct, len(qs))
		_ = a.save()
		writeJSON(w, 200, map[string]interface{}{"ok": false, "correct": correct, "total": len(qs), "wrong": wrong})
		return
	}
	res := &QuizResult{At: time.Now(), Total: len(qs)}
	for _, q := range qs {
		switch d.QuizMarks[q.ID] {
		case markRight:
			res.First++
		case markRedoOK:
			res.Redo++
		case markMissed:
			res.Missed++
		}
	}
	d.LastQuiz = res
	d.Blocked = false
	d.QuizPending = false
	d.Quiz = nil
	d.QuizMarks = nil
	d.QuizStage = 0
	d.UsedSec = 0
	d.LastBytes = 0
	if d.Probation {
		// 试用期结束：之后按家长设的默认时长走
		d.Probation = false
		if d.Policy != nil {
			d.Policy.Minutes = a.cfg.DefaultMinutes
		}
		a.logf("info", "%s 试用期结束，之后每 %d 分钟答题一次", a.name(d), a.cfg.DefaultMinutes)
	}
	d.Round++
	d.Passed++
	d.Correct += correct
	d.Attempts = 0
	a.applyBlock(d, false)
	a.addLog("pass", fmt.Sprintf("%s 全部答对，解锁并重新计时 %d 分钟", a.name(d), d.Policy.Minutes))
	a.logf("info", "%s 答对 %d 题，解锁，下一轮 %d 分钟", a.name(d), len(qs), d.Policy.Minutes)
	_ = a.save()
	writeJSON(w, 200, map[string]interface{}{
		"ok": true, "correct": correct, "total": len(qs), "minutes": d.Policy.Minutes, "device": a.name(d),
		"missed": missed,
	})
}

func (a *App) handlePortal(w http.ResponseWriter, r *http.Request) {
	b, err := webFiles.ReadFile("web/kid.html")
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

// 安卓/iOS/Windows 的联网探测请求：被锁时 302 到答题页，正常时回 204
func (a *App) handleProbe(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	d := a.findDevice(r)
	locked := d != nil && (d.Blocked || d.QuizPending)
	a.mu.Unlock()
	if locked {
		http.Redirect(w, r, "/portal", http.StatusFound)
		return
	}
	w.WriteHeader(204)
}

func main() {
	listen := flag.String("listen", "[::]:8080", "监听地址")
	dataDir := flag.String("data", "/etc/quizgate", "数据目录")
	demo := flag.Bool("demo", false, "演示模式（不需要路由器环境）")
	dryRun := flag.Bool("dry-run", false, "只打印 nft 规则不执行")
	static := flag.Bool("static", false, "演示模式下冻结计时（截图用）")
	lan := flag.String("lan", "", "LAN 网桥名，默认读取配置或 br-lan")
	flag.Parse()

	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}
	a := &App{
		dataDir: *dataDir, demo: *demo, dryRun: *dryRun, static: *static,
		state:   State{Devices: map[string]*Device{}},
		started: time.Now(),
	}
	a.cfg = Config{Enabled: true, LAN: "br-lan", DefaultMinutes: 30, ResetMidnight: false, PortalPort: 8080}
	a.loadConfig()
	a.load()
	if *lan != "" {
		a.cfg.LAN = *lan
	}
	if a.demo {
		a.state.Devices = map[string]*Device{}
		a.state.Logs = nil
		for _, dd := range demoDevices {
			a.state.Devices[dd.MAC] = &Device{
				MAC: dd.MAC, IP: dd.IP, Host: dd.Host, UsedSec: dd.Used,
				Blocked: dd.Blocked, QuizPending: dd.Blocked, Round: 1,
				LastSeen: time.Now(),
			}
		}
		a.state.Devices["A4:CF:12:8E:31:07"].Passed = 3
		a.state.Devices["A4:CF:12:8E:31:07"].Correct = 14
		a.state.Devices["A4:CF:12:8E:31:07"].WrongTotal = 3
		a.state.Devices["7C:8B:CA:44:19:E2"].Passed = 2
		a.state.Devices["7C:8B:CA:44:19:E2"].Correct = 8
		a.state.Devices["7C:8B:CA:44:19:E2"].WrongTotal = 2
		a.state.Devices["F0:18:98:AE:55:12"].Passed = 1
		a.state.Devices["F0:18:98:AE:55:12"].Correct = 5
		a.state.Devices["F0:18:98:AE:55:12"].WrongTotal = 1
		a.state.Devices["A4:CF:12:8E:31:07"].Policy = &Policy{Minutes: 30, Level: "k", Questions: genBank("k", []string{"count", "add", "compare", "shape"}, 4), PushedAt: time.Now()}
		a.state.Devices["7C:8B:CA:44:19:E2"].Policy = &Policy{Minutes: 30, Level: "k", Questions: genBank("k", []string{"count", "sub", "pattern", "compare"}, 4), PushedAt: time.Now()}
		for _, dd := range demoDevices {
			if dev := a.state.Devices[dd.MAC]; dev != nil && dev.Passed > 0 {
				dev.Round = dev.Passed + 1
			}
		}
		a.state.Devices["F0:18:98:AE:55:12"].Policy = &Policy{Minutes: 45, Level: "p", Questions: genBank("p", []string{"mul", "word", "seq"}, 4), PushedAt: time.Now()}
		a.addLog("pass", "Redmi Note 12（姐姐）全部答对，解锁并重新计时 30 分钟")
		a.addLog("lock", "Redmi Note 12（姐姐）使用满 30 分钟，已断网，等待答题")
		a.addLog("push", "已向 小雨的iPad 推送规则：每使用 30 分钟答 4 道题")
		a.addLog("info", "系统启动，管控已开启")
	}
	if !a.demo {
		a.ensureNoFlowOffload()
		a.syncNft()
		a.nftSig = a.nftSignature()
	}
	if a.state.Logs == nil {
		a.state.Logs = []LogEntry{}
	}

	mux := a.routes()
	go a.loop()
	if !a.demo && !a.dryRun {
		go a.ensureNft() // 缺依赖时后台自动安装并重新下发规则，不阻塞启动
	}
	log.Printf("QuizGate %s 已启动，监听 %s（demo=%v dryRun=%v）", appVersion, *listen, *demo, *dryRun)
	a.logf("info", "QuizGate %s 启动，监听 %s，数据目录 %s", appVersion, *listen, a.dataDir)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil && err != io.EOF {
		log.Fatal(err)
	}
}

// routes 汇总所有 HTTP 路由（测试也走这里）
func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", a.handleState)
	mux.HandleFunc("/api/push", a.handlePush)
	mux.HandleFunc("/api/device/", a.handleDeviceAction)
	mux.HandleFunc("/api/bank", a.handleBank)
	mux.HandleFunc("/api/bank/online", a.handleBankOnline)
	mux.HandleFunc("/api/config", a.handleConfig)
	mux.HandleFunc("/api/repair", a.handleRepair)
	mux.HandleFunc("/api/runtime-log", a.handleRuntimeLog)
	mux.HandleFunc("/api/quiz", a.handleQuiz)
	mux.HandleFunc("/api/quiz/submit", a.handleSubmit)
	mux.HandleFunc("/api/quiz/check", a.handleCheck)
	mux.HandleFunc("/api/mistakes", a.handleMistakes)
	mux.HandleFunc("/portal", a.handlePortal)
	mux.HandleFunc("/img/", a.handleImg)
	mux.HandleFunc("/audio/", a.handleAudio)
	mux.HandleFunc("/api/img", a.handleImgUpload)
	mux.HandleFunc("/api/img/list", a.handleImgList)
	for _, p := range []string{"/generate_204", "/gen_204", "/hotspot-detect.html", "/connecttest.txt", "/ncsi.txt", "/canonical.html", "/success.txt"} {
		mux.HandleFunc(p, a.handleProbe)
	}
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(sub)))
	return mux
}

// ------- 在线题库：家长端一键更新，程序每天自动拉一次 -------

const bankMaxBytes = 4 << 20 // 题库文件上限 4MB，防止拉个视频回来

// configSchema 当前配置版本；家长保存设置时必须原样带回，
// 否则下次启动会重新跑迁移把 autoManage 之类的改动冲掉。
const configSchema = 9

// 每题在本轮答题里的状态。首答即定：点错就记成 markRetry，
// 这题在本轮再点也不会被接受；只允许在「错题重做轮」再答一次。
const (
	markRight  = 1 // 首轮答对
	markRetry  = 2 // 首轮答错，等重做
	markRedoOK = 3 // 重做答对
	markMissed = 4 // 重做仍错，收卷时给讲解
)

// freshQuiz 出新一轮题：题目标识换了，旧的答题记录必须一起清掉，
// 否则新题会被上一轮的 mark 卡住，孩子怎么点都是「已经答过」。
func (a *App) freshQuiz(d *Device, p *Policy) []Question {
	d.QuizMarks = nil
	d.QuizStage = 1
	return a.newQuizFor(p)
}

// defaultSpeakEvery 孩子发呆多久再念遍题干（秒）。5 秒是实测下来的平衡点：
// 孩子刚看完题还没想完不会被追着念，真走神了又能很快拉回来。
const defaultSpeakEvery = 5

// 默认在线题库：放在用户自己的更新通道上，拉不到就用内置生成题，不影响管控
const defaultBankURL = "https://888888666.xyz/upd/quizgate/bank.json"

func (a *App) bankView() map[string]interface{} {
	out := map[string]interface{}{"url": a.cfg.BankURL, "busy": a.bankBusy}
	if b := a.state.OnlineBank; b != nil {
		out["version"] = b.Version
		out["count"] = len(b.Questions)
		out["updatedAt"] = b.UpdatedAt
		out["source"] = b.Source
	}
	return out
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// normScene 洗一遍题目动画：kind 不认识就丢掉（孩子端会退回纯文字），
// 数字/图形都夹到合理范围，防止题库塞一段怪东西进来。
func normScene(s *Scene) *Scene {
	if s == nil {
		return nil
	}
	s.Kind = strings.ToLower(strings.TrimSpace(s.Kind))
	switch s.Kind {
	case "sum", "count", "groups", "split", "shapes", "pattern", "compare", "icon":
	default:
		return nil
	}
	s.Op = strings.TrimSpace(s.Op)
	if s.Op != "+" && s.Op != "-" && s.Op != "×" && s.Op != "x" {
		s.Op = ""
	}
	clip := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	s.A = clip(s.A, 0, 24)
	s.B = clip(s.B, 0, 24)
	s.Per = clip(s.Per, 0, 12)
	s.Groups = clip(s.Groups, 0, 8)
	s.Glyph = truncRunes(strings.TrimSpace(s.Glyph), 8)
	s.Glyph2 = truncRunes(strings.TrimSpace(s.Glyph2), 8)
	s.Caption = truncRunes(strings.TrimSpace(s.Caption), 40)
	if len(s.Glyphs) > 12 {
		s.Glyphs = s.Glyphs[:12]
	}
	gs := make([]string, 0, len(s.Glyphs))
	for _, g := range s.Glyphs {
		g = truncRunes(strings.TrimSpace(g), 8)
		if g != "" {
			gs = append(gs, g)
		}
	}
	s.Glyphs = gs
	return s
}

// normalizeBank 洗一遍服务器给的题：缺字段、答案不在选项里的直接丢掉，
// 宁可少几道题，也不能出现「怎么选都是错」的题。
func normalizeBank(qs []Question) []Question {
	out := make([]Question, 0, len(qs))
	seen := map[string]bool{}
	for _, q := range qs {
		q.Prompt = truncRunes(strings.TrimSpace(q.Prompt), 120)
		q.Visual = truncRunes(strings.TrimSpace(q.Visual), 4000)
		q.Hint = truncRunes(strings.TrimSpace(q.Hint), 80)
		q.Scene = normScene(q.Scene)
		if q.Prompt == "" {
			continue
		}
		if q.Type == "" {
			q.Type = "count"
		}
		if _, ok := typeMeta[q.Type]; !ok {
			continue
		}
		q.Label = typeLabel(q.Type)
		if lv := strings.ToLower(strings.TrimSpace(q.Level)); lv != "k" && lv != "p" {
			q.Level = typeLevel(q.Type)
		} else {
			q.Level = lv
		}
		opts := make([]string, 0, len(q.Options))
		dup := map[string]bool{}
		for _, o := range q.Options {
			o = truncRunes(strings.TrimSpace(o), 40)
			if o == "" || dup[o] {
				continue
			}
			dup[o] = true
			opts = append(opts, o)
		}
		if len(opts) < 2 || len(opts) > 6 {
			continue
		}
		q.Options = opts
		q.Answer = strings.TrimSpace(q.Answer)
		ok := false
		for _, o := range opts {
			if o == q.Answer {
				ok = true
				break
			}
		}
		if !ok {
			continue
		}
		key := q.Prompt + "|" + q.Answer
		if seen[key] {
			continue
		}
		seen[key] = true
		if q.ID == "" {
			q.ID = newID()
		}
		out = append(out, q)
		if len(out) >= 400 {
			break
		}
	}
	return out
}

func fetchOnlineBank(url string) (*OnlineBank, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "quizgate/"+appVersion)
	cl := &http.Client{Timeout: 15 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("服务器返回 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, bankMaxBytes))
	if err != nil {
		return nil, err
	}
	var raw struct {
		Version   string     `json:"version"`
		Questions []Question `json:"questions"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("不是合法的题库 JSON：%v", err)
	}
	qs := normalizeBank(raw.Questions)
	if len(qs) == 0 {
		return nil, fmt.Errorf("题库里没有可用题目（检查 prompt/options/answer）")
	}
	ver := strings.TrimSpace(raw.Version)
	if ver == "" {
		ver = time.Now().Format("20060102")
	}
	return &OnlineBank{Version: ver, UpdatedAt: time.Now(), Source: url, Questions: qs}, nil
}

// onlineBankPool 取当前难度下的在线题目
func (a *App) onlineBankPool(level string) []Question {
	b := a.state.OnlineBank
	if b == nil || len(b.Questions) == 0 {
		return nil
	}
	level = normLevel(level)
	out := make([]Question, 0, len(b.Questions))
	for _, q := range b.Questions {
		if normLevel(q.Level) == level {
			out = append(out, q)
		}
	}
	return out
}

// mixBank 一半用在线题库、一半用内置生成：题库断网也不影响用，
// 在线题够多时孩子也不容易背答案。
func (a *App) mixBank(level string, types []string, n int) []Question {
	out := genBank(level, types, n)
	pool := a.onlineBankPool(level)
	if len(pool) == 0 || n <= 0 || len(out) == 0 {
		return out
	}
	rand.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	take := (n + 1) / 2
	if take > len(pool) {
		take = len(pool)
	}
	if take > len(out) {
		take = len(out)
	}
	key := func(q Question) string {
		return q.Prompt + "|" + q.Visual + "|" + strings.Join(q.Options, ",")
	}
	have := map[string]bool{}
	for _, q := range out {
		have[key(q)] = true
	}
	positions := rand.Perm(len(out))
	pi := 0
	for i := 0; i < take && pi < len(pool); i++ {
		for pi < len(pool) && have[key(pool[pi])] {
			pi++
		}
		if pi >= len(pool) {
			break
		}
		out[positions[i]] = pool[pi]
		have[key(pool[pi])] = true
		pi++
	}
	return out
}

// bankAutoRefresh 每天拉一次；离开 tick 的锁，避免网络卡住管控
func (a *App) bankAutoRefresh() {
	url := strings.TrimSpace(a.cfg.BankURL)
	if url == "" || a.bankBusy || a.demo {
		return
	}
	if b := a.state.OnlineBank; b != nil && b.Source == url && time.Since(b.UpdatedAt) < 24*time.Hour {
		return
	}
	a.bankBusy = true
	go func(u string) {
		nb, err := fetchOnlineBank(u)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.bankBusy = false
		if err != nil {
			a.logf("warn", "在线题库拉取失败：%v", err)
			return
		}
		a.state.OnlineBank = nb
		_ = a.save()
		a.logf("info", "在线题库已更新：%s，共 %d 道题", nb.Version, len(nb.Questions))
	}(url)
}

func (a *App) handleBankOnline(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		a.mu.Lock()
		v := a.bankView()
		a.mu.Unlock()
		writeJSON(w, 200, v)
		return
	}
	var req struct {
		Action string `json:"action"`
		URL    string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式错误"})
		return
	}
	if req.Action == "clear" {
		a.mu.Lock()
		a.state.OnlineBank = nil
		a.cfg.BankURL = ""
		a.saveConfig()
		_ = a.save()
		a.mu.Unlock()
		writeJSON(w, 200, map[string]interface{}{"ok": true, "bank": map[string]interface{}{"url": ""}})
		return
	}
	url := strings.TrimSpace(req.URL)
	if url == "" {
		a.mu.Lock()
		url = a.cfg.BankURL
		a.mu.Unlock()
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		writeJSON(w, 400, map[string]string{"error": "题库地址要以 http:// 或 https:// 开头"})
		return
	}
	nb, err := fetchOnlineBank(url)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "拉取失败：" + err.Error()})
		return
	}
	a.mu.Lock()
	a.cfg.BankURL = url
	a.saveConfig()
	a.state.OnlineBank = nb
	_ = a.save()
	a.logf("info", "在线题库已更新：%s，共 %d 道题", nb.Version, len(nb.Questions))
	v := a.bankView()
	a.mu.Unlock()
	writeJSON(w, 200, map[string]interface{}{"ok": true, "bank": v})
}
