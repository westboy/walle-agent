#!/usr/bin/env bash
# walle 三平台打包：GUI（根 main.go，内嵌 frontend/dist）+ CLI（cmd/walle）
# 交叉编译到 bin/。纯 Go 链路（modernc.org/sqlite 免 CGO）：
#   - windows/amd64 原生构建；
#   - darwin/linux 需 -tags purego（Wails CGO-free 后端，见 wails internal/buildguard）。
# 前端有变更时先执行：cd frontend && npm run build
set -euo pipefail

cd "$(dirname "$0")/.."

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
