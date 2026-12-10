# QuizGate · 孩子上网时间管家（OpenWrt）

给家里每台手机 / 平板设一个「每次能玩多久」，时间一到由 **路由器** 断网，设备上自动弹出
**幼儿园**（数数、10 以内加减、比多少、认图形、找规律）或 **小学**（20 以内加减、乘法口诀、
表内除法、比大小、应用题、数列规律）题目。**难度和题目都由家长选，选过一次就记住**，
全部答对才恢复上网，并重新开始计时。

- 家长端：`http://192.168.1.1:8080/` —— 设备列表、剩余时间、选题、推送、临时解锁、记录
- 孩子端：被断网后手机自动跳到答题页，无需装任何 App
- 断网在路由器 forward 链上执行，换 App、改 DNS、开热点都绕不过去
- **每题都有图或动画**：职业题是真人照片（内嵌，可在线更换），其余题型是纯 CSS 小动画
- **错题本**：孩子每点错一道，路由器就记下题目、他选的答案和正确答案，家长端「错题」页能直接看；看完点「清空」。
- **有声音**：点选项一声轻响，答对两声上行「叮咚」，答错两声低音，全部答完一段小旋律。读题优先用**路由器里内置的中文语音文件**（`web/audio/`，服务器上预生成，随固件装进路由器，断网也能念，平板没装语音引擎也能念）；内置读音缺的句子才退回设备自带语音。改了题目文案要重跑 `python3 tools/gen_audio.py bank.json samples.json`，`go test` 会检查题目是否都有读音。孩子发呆不答题时，默认每 5 秒把题干再念一遍（家长可调 1–300 秒，填 0 = 只念一次），一碰屏幕就重新计时，答完就不再念。打开答题页就自动念：先念题干，再念一遍「请选择：4、5、6」。手机浏览器多数不允许网页自动出声，这时页面会浮出「点一下屏幕，我来读题」，孩子碰一下就把整题念给他听，之后每题照样自动念；题干下面还有 **🔊 读题目和选项** 按钮可以随时重听；家长端「设置 → 孩子端声音」可分别关掉，并带试听和自检按钮（自检会同时报设备语音引擎数和内置读音条数）。

临时放行（家长面板「解锁 15 分钟」）期间**照常计时**，面板显示「临时放行 · 剩 N 分钟」；到点后按真实用量继续管控，不会被当成白送的一整轮。
  （小球飞进/糖被拿走/分组成盒/图形跳动），离线也能动，不占体积

## 它是怎么工作的

| 环节 | 做法 |
| --- | --- |
| 发现设备 | 读 `/tmp/dhcp.leases` + `ip neigh`，拿到 IP / MAC / 主机名 |
| 计时 | 独立 `inet quizgate` 表里给每台设备挂一条 `counter`，每 3 秒读增量；有真实流量才计时，息屏挂着不算 |
| 断网 | 时间用满 → 设备 IP 加入 `blocked` 集合，`forward` 链 `drop` 该 IP 的所有转发流量 |
| 弹答题页 | 被锁设备的 80 端口 `redirect` 到本机 8080；同时劫持 53 端口到 dnsmasq 保证解析正常。安卓 / iOS 的联网探测（`generate_204` 等）会收到 302，系统自动弹出「登录网络」页面，即答题页 |
| 答题 | 家长选中的题目存在路由器 `state.json`，孩子端只拿到题干和选项；点选后调 `/api/quiz/check` 由路由器判定，答案不出网 |
| 解锁 | 全部答对 → 移出 `blocked`、计时清零、轮次 +1，家长端记录一条「全部答对」 |

## 安装

### 方式一：装现成 ipk（推荐）

先看架构（`opkg print-architecture`）和版本（`cat /etc/openwrt_release`）：

```sh
# OpenWrt 24.10 及更新（ipk 是 tar.gz 新格式）
opkg install quizgate_1.0.0_mipsel_24kc.ipk

# OpenWrt 23.05 及更早（用 legacy 的 ar 格式包）
opkg install quizgate_1.0.0_mipsel_24kc_legacy.ipk
```

四个架构都有：`mipsel_24kc`（MT7621/MT7620）、`aarch64_cortex-a53`、`arm_cortex-a7_neon-vfpv4`、`x86_64`。

装完自动 `enable` 并启动。没装 nftables 的先 `opkg update && opkg install nftables`
（OpenWrt 22.03+ 的 fw4 默认就带）。

### 方式二：手动拷贝

```sh
scp dist/aarch64_cortex-a53/quizgate root@192.168.1.1:/usr/bin/quizgate
scp files/quizgate.init root@192.168.1.1:/etc/init.d/quizgate
scp files/quizgate.config root@192.168.1.1:/etc/config/quizgate
ssh root@192.168.1.1 'chmod +x /usr/bin/quizgate /etc/init.d/quizgate; \
  /etc/init.d/quizgate enable; /etc/init.d/quizgate start'
```

## 用起来

1. 手机 / 电脑连家里 Wi-Fi，打开 `http://192.168.1.1:8080/`
2. 在「家里的设备」里找到孩子那台，点 **设置题目并推送**
3. 选 **刷多久之后要做题**（10/15/20/30/45/60 分钟或自定义 5–180）
4. 选难度 **🧸 幼儿园 / 🎒 小学**，这个选择会存进路由器，下次打开自动还是它
5. 在题库里 **亲手勾选** 要推送到这台设备的题目（可先「换一批」，最多 6 道），
   点「👀 预览手机上效果」可看孩子会看到什么
6. 点 **推送到设备** —— 立刻生效，孩子用满时长后手机会弹出这几道题

家长端还能：**立即断网**（马上让孩子去做题）、**临时解锁** 15 分钟（不计时）、
**取消管控**、全局总开关、每天 0 点自动清零。

## 刷固件即用（预装进镜像）

`firmware/` 下是用官方 ImageBuilder 把本包预装进固件的一键脚本：

```sh
cd firmware
./build_firmware.sh 24.10.8 ramips/mt7621 xiaomi_mi-router-4a-gigabit mipsel_24kc
```

产物在 `firmware/out/`，刷入后 quizgate 已安装、已开机自启、`enabled=1`，
打开 `http://192.168.1.1:8080/` 就能用。**固件必须按具体机型编译**，
用 `ubus call system board` 拿 target/profile。详见 `firmware/README.md`。

## 依赖会自动装

- ipk 里已声明 `Depends: libc, nftables, kmod-nft-nat`，`opkg install` 时会自动拉取。
- 安装脚本 `postinst` 会再检查一遍：没有 `nft` 就执行 `opkg update && opkg install nftables kmod-nft-nat`。
- 开机时 init 脚本也会补装（后台执行，不阻塞开机）；服务启动时若仍缺依赖，
  会在后台安装并自动重新下发 nft 规则。
- 家长端「设置 → 运行环境」会显示依赖状态，缺了可以点「自动安装」立刻补。

## 配置

UCI（`/etc/config/quizgate`）：

```sh
uci set quizgate.main.enabled='1'      # 0 = 总开关关闭
uci set quizgate.main.listen='0.0.0.0:8080'
uci set quizgate.main.lan='br-lan'     # 设备识别用的网桥
uci commit quizgate && /etc/init.d/quizgate restart
```

运行数据在 `/etc/quizgate/`：`config.json`（家长端设置）、`state.json`（每台设备的计时、
轮次、题目、日志）。重启路由不丢。

## 编译

```sh
./build.sh          # 交叉编译 mipsel_24kc / aarch64 / armv7 / x86_64 并打 ipk
go test ./...       # 单元测试：题库、推送校验、锁定/答题/解锁、探测跳转、总开关
```

用 OpenWrt SDK 编译：把 `package/quizgate`（含本目录的 `src/`）放进 SDK 的 `package/`，
`make package/quizgate/compile V=s`。

## 注意

- 家长页默认只监听 LAN、无密码。若家里有会折腾的大孩子，可在
  `/etc/config/uhttpd` 加一个带 Basic Auth 的反代，或用防火墙只允许家长手机 MAC 访问 8080。
- 被锁设备只放行到答题页，其它流量全断；如果孩子开着「私人 DNS / DoH」，探测可能不弹窗，
  但网络依然是不通的，需要手动打开浏览器访问任意 http 网站（会被 302 到答题页）。
- 断网依赖 nftables。极老的 OpenWrt（19.x 及更早，iptables 时代）不支持。
- 卸载：`opkg remove quizgate`，会自动停服务并清掉 `inet quizgate` 表（`/etc/quizgate` 里
  的数据保留，手动删可彻底清理）。
