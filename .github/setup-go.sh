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
case "${1:-1.27.x}" in
  1.27.x)
    compiler=go1.27.4-atomix.4f6a8029de04
    case "$arch" in
      amd64) digest=10feb8a526107c7200f83fd7721a0f8e59dd4187ecff6812ab30ea01d90125d4 ;;
      arm64) digest=488dcce53ca0a4a344e27b701820c48444dfd9e351f73e78c1e40fee1ae95523 ;;
    esac
    ;;
  stable)
    release="$RUNNER_TEMP/urex-compiler-release.json"
    "${fetch[@]}" https://api.github.com/repos/hayabusa-cloud/go/releases/latest -o "$release"
    compiler=$(jq -er '.tag_name | select(test("^go[0-9]+\\.[0-9]+\\.[0-9]+-atomix(\\.[0-9a-f]+)?$"))' "$release")
    digest=$(jq -er --arg asset "$compiler.linux-$arch.tar.gz" '.assets[] | select(.name == $asset) | .digest | capture("^sha256:(?<hex>[0-9a-f]{64})$").hex' "$release")
    ;;
  *) echo "Unsupported compiler selection: $1" >&2; exit 1 ;;
esac

asset="$compiler.linux-$arch.tar.gz"
archive="$RUNNER_TEMP/$asset"
"${fetch[@]}" "https://github.com/hayabusa-cloud/go/releases/download/$compiler/$asset" -o "$archive"
echo "$digest  $archive" | sha256sum -c -
mkdir "$RUNNER_TEMP/urex-compiler"
tar -xzf "$archive" -C "$RUNNER_TEMP/urex-compiler"
echo "GOROOT=$RUNNER_TEMP/urex-compiler/go" >> "$GITHUB_ENV"
echo "UREX_COMPILER=$compiler" >> "$GITHUB_ENV"
echo "$RUNNER_TEMP/urex-compiler/go/bin" >> "$GITHUB_PATH"
