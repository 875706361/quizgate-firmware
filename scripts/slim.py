#!/usr/bin/env python3
"""把 Lean 的 DEFAULT_PACKAGES.router 换成精简集（去掉 xray/ssr-plus 等全家桶）。"""
import re
import pathlib

p = pathlib.Path("lede/include/target.mk")
s = p.read_text()
new = """DEFAULT_PACKAGES.router:=\\
\tdnsmasq-full firewall4 nftables-json iptables ppp ppp-mod-pppoe odhcp6c odhcpd-ipv6only ip6tables libip6tc kmod-ipt-nat6 \\
\tblock-mount coremark kmod-nf-nathelper kmod-nf-nathelper-extra kmod-tun \\
\tipset ip-full default-settings luci luci-proto-ipv6 \\
\tluci-app-firewall luci-i18n-firewall-zh-cn luci-app-package-manager luci-theme-bootstrap luci-theme-argon luci-theme-design \\
\tcurl ca-certificates kmod-sched-core kmod-sched-bpf kmod-xdp-sockets-diag kmod-veth

"""
s2, n = re.subn(r"DEFAULT_PACKAGES\.router:=.*?\n\n", new + "\n", s, flags=re.S)
assert n == 1, f"replace count {n}"
p.write_text(s2)
print(s2[s2.index("DEFAULT_PACKAGES.router"):][:700])
