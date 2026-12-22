#!/usr/bin/env bash
# walle 三平台打包：GUI（根 main.go，内嵌 frontend/dist）+ CLI（cmd/walle）
# WALLE_PACKAGE_MODE=portable（默认）携带旁路 rg/fd；installer 生成安装包暂存布局，默认不携带。
# 交叉编译到 bin/。纯 Go 链路（modernc.org/sqlite 免 CGO）：
#   - windows/amd64 原生构建；
#   - darwin/linux 需 -tags purego（Wails CGO-free 后端，见 wails internal/buildguard）。
# 前端有变更时先执行：pnpm --dir frontend build
set -euo pipefail

cd "$(dirname "$0")/.."

# Git Bash 调用 Windows Go 时，用户配置的 CRLF 会把回车留在路径等值中。
if [[ "${OSTYPE:-}" == msys* && "${GOENV:-}" != off ]] &&
    walle_goenv=$(GOTOOLCHAIN=local go env GOENV) && [[ -n "$walle_goenv" ]]; then
  walle_goenv=$(cygpath -u -- "$walle_goenv")
  if [[ -f "$walle_goenv" ]] && grep -Uq $'\r$' -- "$walle_goenv"; then
    walle_goenv_lf=$(mktemp)
    trap 'rm -f -- "$walle_goenv_lf"' EXIT
    sed -b 's/\r$//' -- "$walle_goenv" > "$walle_goenv_lf"
    GOENV=$(cygpath -am -- "$walle_goenv_lf")
    export GOENV
  fi
fi

APP=walle
OUT=bin
TARGETS=(windows/amd64 darwin/amd64 darwin/arm64 linux/amd64)
PACKAGE_MODE="${WALLE_PACKAGE_MODE:-portable}"

case "$PACKAGE_MODE" in
  portable|installer) ;;
  *)
    echo "unsupported WALLE_PACKAGE_MODE: $PACKAGE_MODE (expected portable or installer)" >&2
    exit 2
    ;;
esac

case "${WALLE_BUNDLE_SEARCH_TOOLS:-auto}" in
  auto|0|1) ;;
  *)
    echo "unsupported WALLE_BUNDLE_SEARCH_TOOLS: ${WALLE_BUNDLE_SEARCH_TOOLS} (expected auto, 0 or 1)" >&2
    exit 2
    ;;
esac

if [[ "${WALLE_SKIP_SEARCH_TOOLS:-0}" == "1" ]]; then
  BUNDLE_SEARCH_TOOLS=0
elif [[ "${WALLE_BUNDLE_SEARCH_TOOLS:-auto}" == "1" ]]; then
  BUNDLE_SEARCH_TOOLS=1
elif [[ "${WALLE_BUNDLE_SEARCH_TOOLS:-auto}" == "0" ]]; then
  BUNDLE_SEARCH_TOOLS=0
elif [[ "$PACKAGE_MODE" == "portable" ]]; then
  BUNDLE_SEARCH_TOOLS=1
else
  BUNDLE_SEARCH_TOOLS=0
fi

stage_install_payload() {
  local goos="$1"
  local goarch="$2"
  local ext="$3"
  local stage="${OUT}/installer/${goos}-${goarch}"
  local contents

  rm -rf -- "$stage"
  case "$goos" in
    windows)
      mkdir -p "$stage"
      cp "${OUT}/${APP}-${goos}-${goarch}${ext}" "$stage/${APP}${ext}"
      cp "${OUT}/${APP}-cli-${goos}-${goarch}${ext}" "$stage/${APP}-cli${ext}"
      if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
        bash scripts/fetch-search-tools.sh "$goos" "$goarch" "$stage/search-tools/${goos}-${goarch}"
      fi
      ;;
    darwin)
      contents="$stage/${APP}.app/Contents"
      mkdir -p "$contents/MacOS" "$contents/Resources"
      cp "${OUT}/${APP}-${goos}-${goarch}${ext}" "$contents/MacOS/${APP}"
      cp "${OUT}/${APP}-cli-${goos}-${goarch}${ext}" "$contents/MacOS/${APP}-cli"
      if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
        bash scripts/fetch-search-tools.sh "$goos" "$goarch" "$contents/Resources/search-tools/${goos}-${goarch}"
      fi
      ;;
    linux)
      mkdir -p "$stage/bin" "$stage/lib/${APP}"
      cp "${OUT}/${APP}-${goos}-${goarch}${ext}" "$stage/bin/${APP}"
      cp "${OUT}/${APP}-cli-${goos}-${goarch}${ext}" "$stage/bin/${APP}-cli"
      if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
        bash scripts/fetch-search-tools.sh "$goos" "$goarch" "$stage/lib/${APP}/search-tools/${goos}-${goarch}"
      fi
      ;;
  esac
}

mkdir -p "$OUT"
for target in "${TARGETS[@]}"; do
  goos="${target%/*}"
  goarch="${target#*/}"
  ext=""
  [ "$goos" = "windows" ] && ext=".exe"
  tags=""
  [ "$goos" != "windows" ] && tags="-tags purego"

  echo "==> ${APP}-${goos}-${goarch}${ext}"
  # shellcheck disable=SC2086
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w" $tags -o "${OUT}/${APP}-${goos}-${goarch}${ext}" .
  # shellcheck disable=SC2086
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w" $tags -o "${OUT}/${APP}-cli-${goos}-${goarch}${ext}" ./cmd/walle
  if [[ "$PACKAGE_MODE" == "installer" ]]; then
    stage_install_payload "$goos" "$goarch" "$ext"
  elif [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
    bash scripts/fetch-search-tools.sh "$goos" "$goarch" "${OUT}/search-tools/${goos}-${goarch}"
  fi
done

if [[ "$PACKAGE_MODE" == "installer" ]]; then
  echo "完成：${OUT}/ 下共 $(( ${#TARGETS[@]} * 2 )) 个应用产物；安装包暂存于 ${OUT}/installer/<os>-<arch>/"
  if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
    echo "安装包已按平台资源布局携带 rg/fd"
  else
    echo "安装包默认不携带 rg/fd，请由安装器声明系统依赖或设置 WALLE_BUNDLE_SEARCH_TOOLS=1"
  fi
else
  echo "完成：${OUT}/ 下共 $(( ${#TARGETS[@]} * 2 )) 个应用产物"
  if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
    echo "便携包已携带对应平台的 rg/fd 旁路工具"
  else
    echo "便携包未携带 rg/fd，将使用 PATH 中的工具或内置回退"
  fi
fi
