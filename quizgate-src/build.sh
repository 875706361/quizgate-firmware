#!/bin/sh
# 交叉编译 + 打 ipk
set -e
cd "$(dirname "$0")"

VERSION="1.5.24"

# OpenWrt SDK 包需要一份独立源码目录
rm -rf src && mkdir -p src && cp main.go img.go audio.go go.mod src/ && cp -r web src/
LDFLAGS="-s -w -X main.appVersion=$VERSION"

build() {
	arch=$1; goarch=$2; goarm=$3; gomips=$4
	out="dist/$arch"
	mkdir -p "$out"
	echo ">> $arch"
	GOOS=linux GOARCH="$goarch" GOARM="$goarm" GOMIPS="$gomips" CGO_ENABLED=0 \
		go build -trimpath -ldflags "$LDFLAGS" -o "$out/quizgate" .
}

build mipsel_24kc                 mipsle  ""  softfloat
build aarch64_cortex-a53          arm64   ""  ""
build arm_cortex-a7_neon-vfpv4    arm     7   ""
build x86_64                      amd64   ""  ""

echo ">> 打包 ipk（24.10+ 新格式）"
python3 packaging/make_ipk.py

echo ">> 打包 ipk（23.05 及更早的 legacy ar 格式）"
QUIZGATE_LEGACY_IPK=1 python3 packaging/make_ipk.py

ls -lh dist/*.ipk
