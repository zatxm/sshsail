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
sudo installer -pkg "$pkg" -target /
installed=/Applications/SshSail.app
codesign --verify --deep --strict "$installed"
for binary in Contents/MacOS/sshsail "$helper/Contents/MacOS/install-sshsail"; do
 [[ $(lipo -archs "$installed/$binary") == "$machine" ]]
done
[[ $("$installed/Contents/MacOS/sshsail" --version) == "SshSail $version" ]]
mkdir -p "$stage/home"
HOME="$stage/home" "$installed/Contents/MacOS/sshsail" --set-data-dir "$stage/user data"
[[ $(HOME="$stage/home" "$installed/Contents/MacOS/sshsail" --print-data-dir) == "$stage/user data" ]]
test -s "$installed/Contents/Resources/doc/README.en.md"
test -s "$installed/Contents/Resources/doc/README.md"
