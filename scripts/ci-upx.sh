#!/usr/bin/env bash
set -euo pipefail
arch=${1:?runner architecture}
case "$arch" in
 amd64) sha=79cea8a50b6fa102d10c7b79a419cd77dead3cc2d78661de2dc5e5815dc505c1 ;;
 arm64) sha=2a4afa860ac7aa6968f88df7841823746e5d00ba56affdf9342c2f5254fb776f ;;
 *) exit 2 ;;
esac
cd "$RUNNER_TEMP"
name="upx-5.3.0-${arch}_linux"
curl -fsSL --retry 3 "https://github.com/upx/upx/releases/download/v5.3.0/$name.tar.xz" -o upx.tar.xz
echo "$sha  upx.tar.xz" | sha256sum -c -
tar -xf upx.tar.xz "$name/upx"
echo "$RUNNER_TEMP/$name" >> "$GITHUB_PATH"
