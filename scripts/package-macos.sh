#!/usr/bin/env bash
set -euo pipefail
arch=${1:?architecture} version=${2:?version} archive=${3:?app bundle archive}
out=${4:?installer directory}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
case "$arch" in amd64) machine=x86_64 ;; arm64) machine=arm64 ;; *) exit 2 ;; esac
[[ $(uname -m) == "$machine" ]]
tar -xzf "$archive" -C "$stage"
app="$stage/SshSail.app"
helper='Contents/Helpers/Install SshSail.app'
codesign --force --sign - "$app/$helper"
codesign --force --sign - "$app"
mkdir -p "$out"
pkg="$out/SshSail-$version-macos-$arch.pkg"
pkgbuild --component "$app" --install-location /Applications --identifier io.github.zatxm.SshSail --version "$version" "$pkg"
