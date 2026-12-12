#!/usr/bin/env sh
# 文件: .github/scripts/package-module.sh
# 功能: 使用标准 ZIP（Store + Deflate 9）打包模块，并对大型二进制预压为 .xz 降低包体积
# 用法: sh .github/scripts/package-module.sh <模块目录> <输出目录> <模块包名>
# 依赖: POSIX sh、7z、xz、unzip、mktemp

set -eu

test "$#" -eq 3
module_dir="$(CDPATH= cd -- "$1" && pwd)"
mkdir -p "$2"
output_dir="$(CDPATH= cd -- "$2" && pwd)"
module="$output_dir/$3"

test -f "$module_dir/module.prop"
# 拒绝更新已有归档，避免上次打包的已删除文件混入新版本。
test ! -e "$module"

xz_stage="$(mktemp -d)"
trap 'rm -rf "$xz_stage"' EXIT HUP INT TERM
has_xz_bins=false

for rel in bin/sing-box bin/netproxyctl; do
  if [ -f "$module_dir/$rel" ]; then
    mkdir -p "$xz_stage/$(dirname "$rel")"
    # 使用 -6（8 MiB 字典、标准 LZMA2）兼顾压缩率与 Android BusyBox 解压内存占用。
    xz -6 -T0 -c "$module_dir/$rel" > "$xz_stage/${rel}.xz"
    has_xz_bins=true
  fi
done

(
  cd "$module_dir"
  7z a -tzip -mm=Deflate -mx=9 -mfb=258 -mpass=15 "$module" . \
    -x!NetProxy.apk -x!module.prop -x!bin/sing-box -x!bin/netproxyctl
  7z a -tzip -mx=0 "$module" module.prop
)

if [ "$has_xz_bins" = true ]; then
  (
    cd "$xz_stage"
    7z a -tzip -mx=0 "$module" bin
  )
fi

7z t "$module"
unzip -tq "$module"
