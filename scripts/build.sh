#!/usr/bin/env bash
# walle 三平台打包：GUI（根 main.go，外置 resources/frontend）+ CLI（cmd/walle，可选入包）
# 原生旁路工具来源于 assets/bin/<os>-<arch>/，打包到 resources/bin/<os>-<arch>/。
# portable 生成平台 zip；installer 生成后续安装器可消费的暂存布局。
# 六目标交叉编译到临时目录。纯 Go 链路（modernc.org/sqlite 免 CGO）：
#   - windows/amd64、windows/arm64构建；
#   - darwin/linux 需 -tags purego（Wails CGO-free 后端，见 wails internal/buildguard）。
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

ASSETS=assets/bin
DEFAULT_TARGETS=(windows/amd64 windows/arm64 darwin/amd64 darwin/arm64 linux/amd64 linux/arm64)
PACKAGE_MODE="${WALLE_PACKAGE_MODE:-portable}"
SKIP_FRONTEND_BUILD="${WALLE_SKIP_FRONTEND_BUILD:-0}"
SKIP_SEARCH_TOOLS="${WALLE_SKIP_SEARCH_TOOLS:-0}"
BUILTIN_API_KEY="${WALLE_BUILTIN_API_KEY:-}"

usage() {
  cat <<'EOF'
usage: bash scripts/build.sh

环境变量：
  WALLE_PACKAGE_MODE=portable|installer   默认 portable；portable 生成平台 zip
  WALLE_TARGETS="windows/amd64 ..."       仅构建指定目标，默认完整六目标矩阵
  WALLE_OUT_DIR=目录                       最终目录，默认 dist/v<版本>
  WALLE_SKIP_FRONTEND_BUILD=1              跳过 pnpm 前端构建，仅使用现有 frontend/dist
  WALLE_BUNDLE_SEARCH_TOOLS=auto|0|1       auto 允许新增 ARM64 目标缺少资产；1 强制携带
  WALLE_SKIP_SEARCH_TOOLS=1                强制不携带 rg/fd
  WALLE_BUNDLE_CLI=auto|0|1                默认 auto=0，安装包不携带 walle-cli
  WALLE_BUILTIN_API_KEY=...                构建期注入内置真实模型 Key；不写入 Git，但会进入二进制
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi

case "$PACKAGE_MODE" in
  portable|installer) ;;
  *)
    echo "unsupported WALLE_PACKAGE_MODE: $PACKAGE_MODE (expected portable or installer)" >&2
    exit 2
    ;;
esac

case "$SKIP_FRONTEND_BUILD" in
  0|1) ;;
  *)
    echo "unsupported WALLE_SKIP_FRONTEND_BUILD: $SKIP_FRONTEND_BUILD (expected 0 or 1)" >&2
    exit 2
    ;;
esac

case "$SKIP_SEARCH_TOOLS" in
  0|1) ;;
  *)
    echo "unsupported WALLE_SKIP_SEARCH_TOOLS: $SKIP_SEARCH_TOOLS (expected 0 or 1)" >&2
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

case "${WALLE_BUNDLE_CLI:-auto}" in
  auto|0|1) ;;
  *)
    echo "unsupported WALLE_BUNDLE_CLI: ${WALLE_BUNDLE_CLI} (expected auto, 0 or 1)" >&2
    exit 2
    ;;
esac

if [[ "$BUILTIN_API_KEY" =~ [[:space:]] ]]; then
  echo "WALLE_BUILTIN_API_KEY must not contain whitespace" >&2
  exit 2
fi

if [[ "$SKIP_SEARCH_TOOLS" == "1" ]]; then
  BUNDLE_SEARCH_TOOLS=0
elif [[ "${WALLE_BUNDLE_SEARCH_TOOLS:-auto}" == "0" ]]; then
  BUNDLE_SEARCH_TOOLS=0
else
  BUNDLE_SEARCH_TOOLS=1
fi

if [[ "${WALLE_BUNDLE_CLI:-auto}" == "1" ]]; then
  BUNDLE_CLI=1
else
  BUNDLE_CLI=0
fi

if [[ -n "${WALLE_TARGETS:-}" ]]; then
  read -r -a TARGETS <<< "$WALLE_TARGETS"
else
  TARGETS=("${DEFAULT_TARGETS[@]}")
fi
if [[ ${#TARGETS[@]} -eq 0 ]]; then
  echo "WALLE_TARGETS must not be empty" >&2
  exit 2
fi
for target in "${TARGETS[@]}"; do
  case "$target" in
    windows/amd64|windows/arm64|darwin/amd64|darwin/arm64|linux/amd64|linux/arm64) ;;
    *)
      echo "unsupported target: $target" >&2
      exit 2
      ;;
  esac
done

for command in go node; do
  if ! command -v "$command" >/dev/null 2>&1; then
    echo "required command not found: $command" >&2
    exit 1
  fi
done
if [[ "$SKIP_FRONTEND_BUILD" != "1" ]] && ! command -v pnpm >/dev/null 2>&1; then
  echo "required command not found: pnpm" >&2
  exit 1
fi

if [[ "$SKIP_FRONTEND_BUILD" != "1" ]]; then
  echo "==> frontend production build"
  # Corepack 按进程启动时的目录选择 pnpm；必须从前端目录启动，才能读取 packageManager 固定版本。
  (cd frontend && pnpm build)
fi
if [[ ! -f frontend/dist/index.html ]]; then
  echo "frontend/dist/index.html not found; run (cd frontend && pnpm build) first" >&2
  exit 1
fi
if [[ ! -f assets/bin/versions.json ]]; then
  echo "assets/bin/versions.json not found" >&2
  exit 1
fi

APP_VERSION=$(node scripts/package-manifest.mjs version)
if [[ -z "$APP_VERSION" ]]; then
  echo "failed to resolve app version from build/config.yml" >&2
  exit 1
fi
APP_COMMIT=$(git rev-parse --short=12 HEAD 2>/dev/null || true)
APP_BUILD_DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS=(-s -w
  "-X walle-agent/internal/app.version=${APP_VERSION}"
  "-X walle-agent/internal/app.commit=${APP_COMMIT}"
  "-X walle-agent/internal/app.buildDate=${APP_BUILD_DATE}")
if [[ -n "$BUILTIN_API_KEY" ]]; then
  LDFLAGS+=("-X walle-agent/internal/provider.builtinAPIKey=${BUILTIN_API_KEY}")
else
  echo "==> 未注入内置模型 API Key；内置真实模型将跳过初始化" >&2
fi

copy_native_tools() {
  local goos="$1"
  local goarch="$2"
  local resources_dir="$3"
  local platform="${goos}-${goarch}"
  local source="${ASSETS}/${platform}"

  local suffix=""
  [[ "$goos" != windows ]] || suffix=.exe
  if [[ ! -d "$source" && "${WALLE_BUNDLE_SEARCH_TOOLS:-auto}" == auto && ( "$platform" == windows-arm64 || "$platform" == linux-arm64 ) ]]; then
    echo "warning: $platform 未捆绑 rg/fd，使用 PATH 或内置回退" >&2
    return 0
  fi
  if [[ ! -s "$source/rg$suffix" || ! -s "$source/fd$suffix" ]]; then
    echo "bundled native tools not found: $source" >&2
    exit 1
  fi
  mkdir -p "${resources_dir}/bin"
  mkdir -p "$resources_dir/bin/$platform"
  cp "$source/rg$suffix" "$source/fd$suffix" "$resources_dir/bin/$platform/"
  cp "${ASSETS}/versions.json" "${resources_dir}/bin/versions.json"
}

stage_frontend() {
  local resources_dir="$1"
  mkdir -p "$resources_dir"
  cp -R frontend/dist "${resources_dir}/frontend"
}

create_zip() {
  local source_dir="$1"
  local output_file="$2"
  go run scripts/zip.go "$source_dir" "$output_file"
}

stage_portable_payload() {
  local goos="$1"
  local goarch="$2"
  local ext="$3"
  local platform="${goos}-${goarch}"
  local stage="${OUT}/package/${APP}-${platform}"
  local os="$goos" arch="$goarch"
  [[ "$os" != darwin ]] || os=macos
  if [[ "$arch" == amd64 ]]; then
    arch=x64
    [[ "$os" != macos ]] || arch=intel
  fi
  local zip_file="$OUT/$APP-v$APP_VERSION-$os-$arch.zip"

  rm -rf -- "$stage"
  mkdir -p "$stage/resources"
  cp "${OUT}/${APP}-${platform}${ext}" "$stage/${APP}${ext}"
  if [[ "$BUNDLE_CLI" == "1" ]]; then
    cp "${OUT}/${APP}-cli-${platform}${ext}" "$stage/${APP}-cli${ext}"
  fi
  stage_frontend "$stage/resources"
  if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
    copy_native_tools "$goos" "$goarch" "$stage/resources"
  fi
  node scripts/package-manifest.mjs write "$stage" "${goos}/${goarch}" resources resources/frontend/index.html

  rm -f -- "$zip_file" "${zip_file}.sha256"
  create_zip "$stage" "$zip_file"
  node scripts/package-manifest.mjs checksum "$zip_file"
}

stage_install_payload() {
  local goos="$1"
  local goarch="$2"
  local ext="$3"
  local platform="${goos}-${goarch}"
  local stage="${DEST}/installer/${platform}"
  local contents
  local resources_dir

  mkdir -p "$DEST/installer"
  mkdir "$stage" || { echo "请使用空的安装暂存目录: $stage" >&2; exit 1; }
  case "$goos" in
    windows)
      mkdir -p "$stage"
      cp "${OUT}/${APP}-${platform}${ext}" "$stage/${APP}${ext}"
      if [[ "$BUNDLE_CLI" == "1" ]]; then
        cp "${OUT}/${APP}-cli-${platform}${ext}" "$stage/${APP}-cli${ext}"
      fi
      resources_dir="$stage/resources"
      stage_frontend "$resources_dir"
      if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
        copy_native_tools "$goos" "$goarch" "$resources_dir"
      fi
      node scripts/package-manifest.mjs write "$stage" "${goos}/${goarch}" resources resources/frontend/index.html
      ;;
    darwin)
      contents="$stage/${APP}.app/Contents"
      mkdir -p "$contents/MacOS" "$contents/Resources"
      cp "${OUT}/${APP}-${platform}${ext}" "$contents/MacOS/${APP}"
      if [[ "$BUNDLE_CLI" == "1" ]]; then
        cp "${OUT}/${APP}-cli-${platform}${ext}" "$contents/MacOS/${APP}-cli"
      fi
      resources_dir="$contents/Resources"
      stage_frontend "$resources_dir"
      if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
        copy_native_tools "$goos" "$goarch" "$resources_dir"
      fi
      node scripts/package-manifest.mjs write "$contents" "${goos}/${goarch}" Resources Resources/frontend/index.html
      ;;
    linux)
      mkdir -p "$stage/bin" "$stage/lib/${APP}"
      cp "${OUT}/${APP}-${platform}${ext}" "$stage/bin/${APP}"
      if [[ "$BUNDLE_CLI" == "1" ]]; then
        cp "${OUT}/${APP}-cli-${platform}${ext}" "$stage/bin/${APP}-cli"
      fi
      resources_dir="$stage/lib/${APP}/resources"
      stage_frontend "$resources_dir"
      if [[ "$BUNDLE_SEARCH_TOOLS" == "1" ]]; then
        copy_native_tools "$goos" "$goarch" "$resources_dir"
      fi
      node scripts/package-manifest.mjs write "$stage" "${goos}/${goarch}" "lib/${APP}/resources" "lib/${APP}/resources/frontend/index.html"
      ;;
  esac
}

DEST="${WALLE_OUT_DIR:-dist/v$APP_VERSION}"
mkdir -p .build "$DEST"
OUT=$(mktemp -d .build/package.XXXXXXXX)
echo "暂存目录: $OUT"
for target in "${TARGETS[@]}"; do
  goos="${target%/*}"
  goarch="${target#*/}"
  platform="${goos}-${goarch}"
  ext=""
  [ "$goos" = "windows" ] && ext=".exe"
  tags=()
  [ "$goos" != "windows" ] && tags=(-tags purego)

  echo "==> ${APP}-${platform}${ext}"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "${LDFLAGS[*]}" "${tags[@]}" -o "${OUT}/${APP}-${platform}${ext}" .
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "${LDFLAGS[*]}" "${tags[@]}" -o "${OUT}/${APP}-cli-${platform}${ext}" ./cmd/walle

  if [[ "$PACKAGE_MODE" == "installer" ]]; then
    stage_install_payload "$goos" "$goarch" "$ext"
  else
    stage_portable_payload "$goos" "$goarch" "$ext"
  fi
done

if [[ "$PACKAGE_MODE" == installer ]]; then
  echo "安装包暂存于 $DEST/installer/"
else
  archives=("$OUT"/*.zip)
  [[ ${#archives[@]} -eq ${#TARGETS[@]} ]] || { echo '重复或缺失构建目标' >&2; exit 1; }
  cat "$OUT"/*.zip.sha256 > "$OUT/SHA256SUMS"
  for previous in "$DEST"/walle-v"$APP_VERSION"-*.zip; do
    if [[ -e "$previous" && ! -f "$OUT/${previous##*/}" ]]; then
      echo '输出目录已有其他目标，请用 WALLE_OUT_DIR 指定独立目录' >&2
      exit 1
    fi
  done
  mv "${archives[@]}" "$OUT/SHA256SUMS" "$DEST/"
  echo "完成：$DEST/ 下共 ${#archives[@]} 个 ZIP 和 SHA256SUMS"
fi
rm -rf -- "$OUT"
if [[ "$BUNDLE_CLI" == "1" ]]; then
  echo "已携带 walle-cli"
else
  echo "未携带 walle-cli；需要时设置 WALLE_BUNDLE_CLI=1"
fi
