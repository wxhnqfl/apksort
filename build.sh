#!/usr/bin/env bash
# 构建脚本：交叉编译四个架构 → 组装模块目录 → 打出可刷入 ZIP（同时生成普通版与 KernelSU/Magisk 通用版）。
# 用法：./build.sh [输出目录]；默认输出到工程目录的上一级（会话项目目录）。
set -euo pipefail

DEV_DIR="$(cd "$(dirname "$0")" && pwd)"
OUT_DIR="${1:-$(dirname "$DEV_DIR")}"
VERSION="$(grep '^version=' "$DEV_DIR/module/module.prop" | head -1 | cut -d= -f2 | tr -d '\r')"
NAME="APK与模块自动整理-v${VERSION}.zip"
BUILD="$DEV_DIR/build"
MOD="$BUILD/module"

export CGO_ENABLED=0 GOOS=linux GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
GO="${GO:-go}"
command -v "$GO" >/dev/null 2>&1 || GO=/opt/go/bin/go

rm -rf "$BUILD"
mkdir -p "$MOD"
cp -a "$DEV_DIR/module/." "$MOD/"
mkdir -p "$MOD/bin"

echo "== 交叉编译 =="
declare -A ARCHS=([arm64]=arm64 [arm]=arm [x64]=amd64 [x86]=386)
for arch in arm64 arm x64 x86; do
    mkdir -p "$MOD/bin/$arch"
    (cd "$DEV_DIR/src" && GOARCH="${ARCHS[$arch]}" "$GO" build -trimpath -ldflags "-s -w -buildid=" -o "$MOD/bin/$arch/apksort" .)
    printf '  %-5s -> %s\n' "$arch" "$(du -h "$MOD/bin/$arch/apksort" | cut -f1)"
done

# 安装时由 customize.sh 选择架构；确保脚本带执行权限、无多余文件。
find "$MOD" -name '.DS_Store' -delete
chmod 0755 "$MOD"/*.sh "$MOD/bin"/*/apksort

echo "== 打包 =="
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"
rm -f "$OUT_DIR/$NAME"
(cd "$MOD" && zip -q -r -9 "$OUT_DIR/$NAME" . -x '*.DS_Store')
echo "  输出：$OUT_DIR/$NAME ($(du -h "$OUT_DIR/$NAME" | cut -f1))"
unzip -l "$OUT_DIR/$NAME" | sed -n '1,40p'
