#!/usr/bin/env bash
# wild-work3 主项目独立构建脚本：克隆本仓后 `bash build.sh` 即可产出四个二进制，不依赖任何外部脚本。
# 产物：本仓 dist/
#   wild-work3(.exe)     gateway（对外唯一出口）
#   ww3-core(.exe)       core（业务运行时）
#   custom-api-ext(.exe) 官方渠道样板
#   agent-hook(.exe)     官方拦截器样板（死循环守卫 + 工具总线仪表盘）
# 用法：bash build.sh [--target os/arch] [--clean] [--debug] [--zip]
#   --target 交叉编译目标（windows|linux|darwin / amd64|arm64），缺省 = 本机
#   --clean  只清本仓 dist/ 里的产物（不动运行数据目录）
#   --debug  保留符号表/DWARF 与本机路径，便于本地排障
#   --zip    给两个官方样板再各打一个插件包 + 打 main.zip（core + 两样板），包名带平台后缀
#
# 包名带平台后缀是强制约定（W3-55）：同一版本要为 6 个平台各发一个包，
# 注册文件的 versions[].file 靠它区分。单一可执行文件在各平台的形态：
#   Windows  <stem>.exe   PE/COFF
#   Linux    <stem>       ELF，无扩展名
#   macOS    <stem>       Mach-O，无扩展名
# 本脚本支持交叉编译（CI 用）：纯 Go 无 cgo，CGO_ENABLED=0 即可跨平台；
# 交叉时目标二进制在本机跑不起来，manifest/--version 用本机 helper 现编现跑。
# 例外：gateway 的 macOS 托盘依赖 systray 的 cgo（Cocoa），darwin 目标必须在 macOS runner
# 上原生编译（cgo 默认开），其余平台均可 CGO_ENABLED=0 交叉编译。
set -euo pipefail
SELF="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"   # --help 里读自己：cd 之后 $0 的相对路径就失效了
cd "$(dirname "$0")"

OUT="$PWD/dist"
BUILD_FLAGS=(-trimpath "-ldflags=-s -w")   # -trimpath 见 README：不把本机路径烧进公开产物
DO_ZIP=0
TARGET=""                  # 空 = 本机

# 目标表：词干 = 产物文件名（Windows 追加 .exe，其余平台无扩展名）；入口包
STEMS=("wild-work3:./gateway" "ww3-core:./core" \
       "custom-api-ext:./custom-api-ext" "agent-hook:./agent-hook")
# 需要打插件包的两项（gateway/core 是运行时交付物，不走插件包形状）
SAMPLES=(custom-api-ext agent-hook)

while [ $# -gt 0 ]; do
  case "$1" in
    --target)   [ $# -ge 2 ] || { echo "--target 需要 os/arch" >&2; exit 2; }; TARGET="$2"; shift 2 ;;
    --target=*) TARGET="${1#--target=}"; shift ;;
    --clean)
      for f in "$OUT"/*.exe "$OUT"/wild-work3 "$OUT"/ww3-core "$OUT"/custom-api-ext "$OUT"/agent-hook \
               "$OUT"/*.zip "$OUT"/*.sha256 "$OUT"/*.manifest.json; do
        if [ -e "$f" ]; then
          rm -f "$f" 2>/dev/null || echo "[clean] 进程占用，跳过：$(basename "$f")"
        fi
      done
      rm -rf "$OUT/.data" "$OUT/.helper"; shift ;;
    --debug) BUILD_FLAGS=(); shift ;;
    --zip)   DO_ZIP=1; shift ;;
    -h|--help) sed -n '2,23p' "$SELF"; exit 0 ;;
    *) echo "未知参数: $1（可用 --target / --clean / --debug / --zip）" >&2; exit 2 ;;
  esac
done

# 目标平台：显式 --target 优先，否则取 go 的本机默认值
if [ -n "$TARGET" ]; then
  GOOS_T="${TARGET%%/*}"; GOARCH_T="${TARGET##*/}"
else
  GOOS_T=$(go env GOOS); GOARCH_T=$(go env GOARCH)
fi
case "$GOOS_T/$GOARCH_T" in
  */*) ;;
  *) echo "--target 格式应为 os/arch（如 linux/arm64）" >&2; exit 2 ;;
esac

mkdir -p "$OUT"
echo "[build] wild-work3/main -> dist/  target=$GOOS_T/$GOARCH_T  flags=${BUILD_FLAGS[*]:-none}"
for t in "${STEMS[@]}"; do
  stem=${t%%:*}; pkg=${t##*:}
  exe="$stem"; [ "$GOOS_T" = "windows" ] && exe="$stem.exe"
  # gateway 的 macOS 托盘依赖 systray 的 cgo（Cocoa framework），darwin 必须原生 cgo 编译
  # （在 macOS runner 上跑）。显式 CGO_ENABLED=1：交叉（如 arm64 机编 amd64）时 Go 会自动禁
  # cgo 导致 systray 的 Objective-C 实现被排除（undefined: nativeLoop），而 macOS clang 支持
  # -arch 交叉，显式开启即可。其余目标纯 Go，CGO_ENABLED=0 交叉编译（含 gateway 的 windows/linux）。
  if [ "$stem" = "wild-work3" ] && [ "$GOOS_T" = "darwin" ]; then
    CGO_ENABLED=1 GOOS="$GOOS_T" GOARCH="$GOARCH_T" go build "${BUILD_FLAGS[@]}" -o "$OUT/$exe" "$pkg"
  else
    CGO_ENABLED=0 GOOS="$GOOS_T" GOARCH="$GOARCH_T" go build "${BUILD_FLAGS[@]}" -o "$OUT/$exe" "$pkg"
  fi
done

# manifest 由刚产出的 exe 自己吐：保证包内清单与二进制同源，不在仓里手抄一份版本号。
# 交叉编译时目标二进制在本机跑不起来，另建本机 helper 出清单/读版本——manifest 是纯 JSON
# 描述（不含平台信息），谁吐都等价。
if [ "$DO_ZIP" = 1 ]; then
  ZIPPER=$(command -v zip || true)
  [ -n "$ZIPPER" ] || ZIPPER=$(command -v bsdtar || true)
  if [ -z "$ZIPPER" ]; then
    for t in /c/Windows/System32/tar.exe "$SYSTEMROOT/System32/tar.exe"; do
      [ -f "$t" ] && ZIPPER="$t" && break
    done
  fi
  [ -n "$ZIPPER" ] || { echo "[zip] 找不到 zip / bsdtar / tar.exe，无法打插件包" >&2; exit 1; }

  # 交叉编译时给「需要跑起来」的二进制各建一个本机 helper：两个样板（吐 manifest）+ core（读版本）
  HOST_OS=$(go env GOOS); HOST_ARCH=$(go env GOARCH)
  HELPER="$OUT/.helper"; rm -rf "$HELPER"; mkdir -p "$HELPER"
  hx() { # hx <stem> <pkg> -> 打印本机可跑的 helper 路径（交叉才重编，否则直接用目标产物）
    local stem="$1" pkg="$2" bin
    bin="$OUT/$stem"
    [ "$HOST_OS" = "windows" ] && bin="$bin.exe"
    if [ "$GOOS_T" != "$HOST_OS" ] || [ "$GOARCH_T" != "$HOST_ARCH" ]; then
      bin="$HELPER/$stem"; [ "$HOST_OS" = "windows" ] && bin="$bin.exe"
      CGO_ENABLED=0 GOOS="$HOST_OS" GOARCH="$HOST_ARCH" go build "${BUILD_FLAGS[@]}" -o "$bin" "$pkg"
    fi
    echo "$bin"
  }

  # 两个官方样板的插件包
  for stem in "${SAMPLES[@]}"; do
    pkg="./$stem"
    bin=$(hx "$stem" "$pkg")
    tmp="$OUT/manifest-$stem.json"
    WW3_DATA="$OUT/.data" "$bin" manifest --out "$tmp"   # 临时数据根：否则插件会在 dist/ 落下 logs/
    id=$(sed -n 's/.*"id":[[:space:]]*"\([^"]*\)".*/\1/p' "$tmp" | head -1)
    ver=$(sed -n 's/.*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$tmp" | head -1)
    [ -n "$id" ] && [ -n "$ver" ] || { echo "[zip] $stem 的 manifest 缺 id/version" >&2; exit 1; }
    pkg_exe="$stem"
    [ "$GOOS_T" = "windows" ] && pkg_exe="$stem.exe"
    pkgname="$id-$ver-$GOOS_T-$GOARCH_T.zip"
    work="$OUT/pkg-$id"
    rm -rf "$work"; mkdir -p "$work"
    cp "$OUT/$pkg_exe" "$work/$pkg_exe"                     # W3-58：包根只有可执行文件（不再放 manifest.json）
    rm -f "$tmp"
    rm -f "$OUT/$pkgname"
    case "$ZIPPER" in
      */zip) ( cd "$work" && zip -q "../$pkgname" "$pkg_exe" ) ;;
      *)     ( cd "$work" && "$ZIPPER" -a -cf "../$pkgname" "$pkg_exe" ) ;;
    esac
    rm -rf "$work"
    if command -v sha256sum >/dev/null; then
      ( cd "$OUT" && sha256sum "$pkgname" | tee "$pkgname.sha256" )
    elif command -v shasum >/dev/null; then
      ( cd "$OUT" && shasum -a 256 "$pkgname" | tee "$pkgname.sha256" )
    fi
    echo "[zip] dist/$pkgname"
  done

  # main.zip = core + 两个官方样板（W3-48 §3.2：gateway 不在包内，它不自动更新）
  # 安装器按 `<exe 词干>.manifest.json` 配对（main.zip 是唯一保留清单的交付物，W3-58），故样板清单改名
  cbin=$(hx "ww3-core" "./core")
  cver=$("$cbin" --version 2>/dev/null | sed -n 's/^ww3-core \([0-9][0-9.]*\).*/\1/p' | head -1)
  [ -n "$cver" ] || { echo "[zip] 读不出 ww3-core 版本号" >&2; exit 1; }
  work="$OUT/pkg-main"
  rm -rf "$work"; mkdir -p "$work"
  core_exe="ww3-core"
  [ "$GOOS_T" = "windows" ] && core_exe="ww3-core.exe"
  cp "$OUT/$core_exe" "$work/$core_exe"
  for stem in "${SAMPLES[@]}"; do
    pkg="./$stem"
    bin=$(hx "$stem" "$pkg")
    s_exe="$stem"
    [ "$GOOS_T" = "windows" ] && s_exe="$stem.exe"
    WW3_DATA="$OUT/.data" "$bin" manifest --out "$work/$stem.manifest.json"
    cp "$OUT/$s_exe" "$work/$s_exe"
  done
  rm -rf "$OUT/.data" "$HELPER"
  pkgname="main-$cver-$GOOS_T-$GOARCH_T.zip"
  rm -f "$OUT/$pkgname"
  case "$ZIPPER" in
    */zip) ( cd "$work" && zip -q "../$pkgname" ./* ) ;;
    *)     ( cd "$work" && "$ZIPPER" -a -cf "../$pkgname" ./* ) ;;
  esac
  rm -rf "$work"
  if command -v sha256sum >/dev/null; then
    ( cd "$OUT" && sha256sum "$pkgname" | tee "$pkgname.sha256" )
  elif command -v shasum >/dev/null; then
    ( cd "$OUT" && shasum -a 256 "$pkgname" | tee "$pkgname.sha256" )
  fi
  echo "[zip] dist/$pkgname (core + ${SAMPLES[*]})"
  rm -rf "$OUT/.data" "$HELPER"
fi

# 摘要行跨平台：不能用 GNU ls 的 --block-size（macOS BSD ls 不认，darwin/amd64 CI 实测报错）；
# 两平台的 ls -l 第 5 列都是字节数，直接 awk 换算 MB。
ls -l "$OUT" | awk 'NR>1 && $NF ~ /\.(exe|zip)$/ {printf "  %-34s %8.2f MB\n", $NF, $5/1048576}'
