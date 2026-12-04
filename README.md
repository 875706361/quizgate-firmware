# quizgate-firmware

用 GitHub Actions 给小米 R3G（ramips/mt7621）编 Lean OpenWrt 固件，
预装 QuizGate（家长端 + 孩子答题页），默认 LAN 192.168.10.1。

- 源码：coolsnowwolf/lede（workflow 里现场 clone，不入库）
- 产物：sysupgrade.bin（artifact，7 天过期）
- 触发：Actions → build-r3g → Run workflow
