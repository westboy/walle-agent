#!/usr/bin/env bash
# walle 三平台打包：GUI（根 main.go，内嵌 frontend/dist）+ CLI（cmd/walle）
# 交叉编译到 bin/。纯 Go 链路（modernc.org/sqlite 免 CGO）：
#   - windows/amd64 原生构建；
#   - darwin/linux 需 -tags purego（Wails CGO-free 后端，见 wails internal/buildguard）。
# 前端有变更时先执行：cd frontend && npm run build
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
done

echo "完成：${OUT}/ 下共 $(( ${#TARGETS[@]} * 2 )) 个产物"
