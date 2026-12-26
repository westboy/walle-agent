#!/usr/bin/env bash
# 下载并校验随 walle 分发的 rg/fd 旁路工具；用于更新 assets/bin/<os>-<arch>/，构建脚本不再实时下载。
set -euo pipefail

RG_VERSION="15.0.0" # 与 assets/bin/versions.json 保持一致。
FD_VERSION="10.3.0" # 与 assets/bin/versions.json 保持一致；10.4.2 未提供 x86_64 macOS 发布资产。

usage() {
  echo "usage: $0 <windows|darwin|linux> <amd64|arm64> <output-dir>" >&2
  exit 2
}

[[ $# -eq 3 ]] || usage
goos="$1"
goarch="$2"
outdir="$3"

case "$goos/$goarch" in
  windows/amd64)
    rg_target="x86_64-pc-windows-msvc"
    rg_archive_ext="zip"
    rg_sha256="21a98bf42c4da97ca543c010e764cc6dec8b9b7538d05f8d21874016385e0860"
    fd_target="x86_64-pc-windows-msvc"
    fd_archive_ext="zip"
    fd_sha256="318aa2a6fa664325933e81fda60d523fff29444129e91ebf0726b5b3bcd8b059"
    binary_ext=".exe"
    ;;
  darwin/amd64)
    rg_target="x86_64-apple-darwin"
    rg_archive_ext="tar.gz"
    rg_sha256="44128c733d127ddbda461e01225a68b5f9997cfe7635242a797f645ca674a71a"
    fd_target="x86_64-apple-darwin"
    fd_archive_ext="tar.gz"
    fd_sha256="50d30f13fe3d5914b14c4fff5abcbd4d0cdab4b855970a6956f4f006c17117a3"
    binary_ext=""
    ;;
  darwin/arm64)
    rg_target="aarch64-apple-darwin"
    rg_archive_ext="tar.gz"
    rg_sha256="98bb2e61e7277ba0ea72d2ae2592497fd8d2940934a16b122448d302a6637e3b"
    fd_target="aarch64-apple-darwin"
    fd_archive_ext="tar.gz"
    fd_sha256="0570263812089120bc2a5d84f9e65cd0c25e4a4d724c80075c357239c74ae904"
    binary_ext=""
    ;;
  linux/amd64)
    rg_target="x86_64-unknown-linux-musl"
    rg_archive_ext="tar.gz"
    rg_sha256="253ad0fd5fef0d64cba56c70dccdacc1916d4ed70ad057cc525fcdb0c3bbd2a7"
    fd_target="x86_64-unknown-linux-musl"
    fd_archive_ext="tar.gz"
    fd_sha256="2b6bfaae8c48f12050813c2ffe1884c61ea26e750d803df9c9114550a314cd14"
    binary_ext=""
    ;;
  *)
    echo "unsupported search-tool target: $goos/$goarch" >&2
    exit 2
    ;;
esac

for command in curl sha256sum find cp awk tar; do
  if ! command -v "$command" >/dev/null 2>&1; then
    echo "required command not found: $command" >&2
    exit 1
  fi
done
if [[ "$rg_archive_ext" == "zip" ]] && ! command -v unzip >/dev/null 2>&1; then
  echo "required command not found: unzip" >&2
  exit 1
fi

tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/walle-search-tools.XXXXXX")
trap 'rm -rf -- "$tmpdir"' EXIT

download_verify() {
  local url="$1"
  local expected="$2"
  local destination="$3"
  curl --fail --location --silent --show-error --retry 3 "$url" --output "$destination"
  local actual
  actual=$(sha256sum "$destination" | awk '{print $1}')
  if [[ "${actual,,}" != "${expected,,}" ]]; then
    echo "SHA-256 mismatch for $url" >&2
    echo "expected: $expected" >&2
    echo "actual:   $actual" >&2
    exit 1
  fi
}

rg_asset="ripgrep-${RG_VERSION}-${rg_target}.${rg_archive_ext}"
fd_asset="fd-v${FD_VERSION}-${fd_target}.${fd_archive_ext}"
rg_url="https://github.com/BurntSushi/ripgrep/releases/download/${RG_VERSION}/${rg_asset}"
fd_url="https://github.com/sharkdp/fd/releases/download/v${FD_VERSION}/${fd_asset}"

download_verify "$rg_url" "$rg_sha256" "$tmpdir/$rg_asset"
download_verify "$fd_url" "$fd_sha256" "$tmpdir/$fd_asset"

mkdir -p "$tmpdir/rg" "$tmpdir/fd" "$outdir"
if [[ "$rg_archive_ext" == "zip" ]]; then
  unzip -q "$tmpdir/$rg_asset" -d "$tmpdir/rg"
else
  tar -xzf "$tmpdir/$rg_asset" -C "$tmpdir/rg"
fi
if [[ "$fd_archive_ext" == "zip" ]]; then
  unzip -q "$tmpdir/$fd_asset" -d "$tmpdir/fd"
else
  tar -xzf "$tmpdir/$fd_asset" -C "$tmpdir/fd"
fi

rg_binary=$(find "$tmpdir/rg" -type f \( -name rg -o -name rg.exe \) -print -quit)
fd_binary=$(find "$tmpdir/fd" -type f \( -name fd -o -name fd.exe \) -print -quit)
if [[ -z "$rg_binary" || -z "$fd_binary" ]]; then
  echo "downloaded archive did not contain rg/fd binaries" >&2
  exit 1
fi

cp "$rg_binary" "$outdir/rg$binary_ext"
cp "$fd_binary" "$outdir/fd$binary_ext"
if [[ "$goos" != "windows" ]]; then
  chmod +x "$outdir/rg$binary_ext" "$outdir/fd$binary_ext"
fi

echo "search tools: $outdir/rg$binary_ext ($RG_VERSION), $outdir/fd$binary_ext ($FD_VERSION)"
