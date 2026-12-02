#!/usr/bin/env bash
# Package the same tested binary, desktop integration and notices as the deb.
set -euo pipefail
cd "$(dirname "$0")/.."
export SSHSAIL_VERSION=${1:?version} ARCH=${2:?architecture}
out=$(cd "${3:?directory containing deb}" && pwd)
case "$ARCH" in amd64) machine=x86_64 ;; arm64) machine=aarch64 ;; *) exit 2 ;; esac
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
name="sshsail-$SSHSAIL_VERSION-linux-$ARCH"
deb="$out/sshsail_${SSHSAIL_VERSION}_$ARCH.deb"
[[ $(dpkg-deb -f "$deb" Architecture) == "$ARCH" && $(dpkg-deb -f "$deb" Version) == "$SSHSAIL_VERSION" ]]
dpkg-deb -x "$deb" "$stage"
install -m755 packaging/linux/{install,uninstall}.sh "$stage/"
cp packaging/linux/nfpm.yaml "$stage/"
cd "$stage"
nfpm package --config nfpm.yaml --packager rpm --target "$out/sshsail-$SSHSAIL_VERSION-1.$machine.rpm"
nfpm package --config nfpm.yaml --packager archlinux --target "$out/sshsail-$SSHSAIL_VERSION-1-$machine.pkg.tar.zst"
mv usr "$name"
mv install.sh uninstall.sh "$name/"
tar -czf "$out/$name.tar.gz" -C "$stage" "$name"
