#!/bin/bash
# ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
# Use of this source code is governed by a MIT-style license in LICENSE.
set -euo pipefail

case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "Unsupported compiler host: $(uname -m)" >&2; exit 1 ;;
esac

fetch=(curl --fail --location --silent --show-error --retry 3 --proto '=https' --tlsv1.2)
releases=https://github.com/hayabusa-cloud/go/releases
case "${1:-1.27.x}" in
  1.27.x)
    compiler=go1.27.4-atomix.4f6a8029de04
    case "$arch" in
      amd64) digest=10feb8a526107c7200f83fd7721a0f8e59dd4187ecff6812ab30ea01d90125d4 ;;
      arm64) digest=488dcce53ca0a4a344e27b701820c48444dfd9e351f73e78c1e40fee1ae95523 ;;
    esac
    ;;
  stable)
    sums="$RUNNER_TEMP/urex-compiler-SHA256SUMS"
    echo "Fetching stable compiler checksums"
    "${fetch[@]}" "$releases/latest/download/SHA256SUMS" -o "$sums"

    # The manifest names the tagged archive even if the latest release changes.
    tag='go[0-9]+\.[0-9]+\.[0-9]+-atomix(\.[0-9a-f]+)?'
    mapfile -t entries < <(grep -E "^[0-9a-f]{64}[[:blank:]]+$tag\.linux-$arch\.tar\.gz$" "$sums")
    if (( ${#entries[@]} != 1 )); then
      echo "Expected one stable compiler checksum for linux/$arch" >&2
      exit 1
    fi
    read -r digest filename <<< "${entries[0]}"
    compiler=${filename%.linux-"$arch".tar.gz}
    ;;
  *) echo "Unsupported compiler selection: $1" >&2; exit 1 ;;
esac

asset="$compiler.linux-$arch.tar.gz"
archive="$RUNNER_TEMP/$asset"
echo "Downloading $asset"
"${fetch[@]}" "$releases/download/$compiler/$asset" -o "$archive"
echo "$digest  $archive" | sha256sum -c -
mkdir "$RUNNER_TEMP/urex-compiler"
tar -xzf "$archive" -C "$RUNNER_TEMP/urex-compiler"
echo "GOROOT=$RUNNER_TEMP/urex-compiler/go" >> "$GITHUB_ENV"
echo "UREX_COMPILER=$compiler" >> "$GITHUB_ENV"
echo "$RUNNER_TEMP/urex-compiler/go/bin" >> "$GITHUB_PATH"
