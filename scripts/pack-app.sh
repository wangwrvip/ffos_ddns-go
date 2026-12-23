#!/usr/bin/env bash
# 将应用运行所需文件打包为 .opkg（tar.gz），manifest.json 位于包根。
# 只打包运行时白名单：manifest.json、可选 app-key.json / icon.svg、bin/server、ui/。
# 源码、文档、工具、测试、构建脚本与本地文件不会进入安装包。
# 用法：scripts/pack-app.sh <app-dir> <output.opkg>
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "用法：$0 <app-dir> <output.opkg>" >&2
  exit 1
fi

APP_DIR="$1"
OUTPUT="$2"

if [ ! -d "$APP_DIR" ]; then
  echo "错误：应用目录不存在：$APP_DIR" >&2
  exit 1
fi
if [ ! -f "$APP_DIR/manifest.json" ]; then
  echo "错误：应用目录缺少 manifest.json：$APP_DIR" >&2
  exit 1
fi
if [ ! -f "$APP_DIR/bin/server" ]; then
  echo "错误：缺少 bin/server，请先执行 make build" >&2
  exit 1
fi
if grep -q "ffos-app-unbuilt-placeholder" "$APP_DIR/bin/server" 2>/dev/null; then
  echo "错误：bin/server 尚未构建，请先执行 make build" >&2
  exit 1
fi
if [ ! -d "$APP_DIR/ui" ]; then
  echo "错误：应用目录缺少 ui 目录" >&2
  exit 1
fi

OUT_DIR="$(dirname "$OUTPUT")"
mkdir -p "$OUT_DIR"
OUT_ABS="$(cd "$OUT_DIR" && pwd)/$(basename "$OUTPUT")"

(
  cd "$APP_DIR"
  # 运行必需文件白名单；app-key.json 与 icon.svg 存在时才打入。
  entries=(manifest.json bin/server ui)
  if [ -f app-key.json ]; then
    entries+=(app-key.json)
  fi
  if [ -f icon.svg ]; then
    entries+=(icon.svg)
  fi
  tar -czf "$OUT_ABS" -- "${entries[@]}"
)

echo "已生成应用包：$OUTPUT"
