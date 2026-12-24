#!/usr/bin/env bash
set -euo pipefail
umask 022
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
pkg="$stage/package"
out=${SSHSAIL_DIST_DIR:-dist}
arch=$(dpkg --print-architecture)
case "$arch" in amd64|arm64) ;; *) echo "Unsupported architecture: $arch" >&2; exit 1;; esac
mkdir -p "$pkg"/{DEBIAN,usr/bin,usr/share/applications,usr/share/doc/sshsail} "$out"
export GOOS=linux GOARCH="$arch" CGO_ENABLED=0 GOWORK=off
flags='-s -w -buildid='
if [[ -n ${SSHSAIL_VERSION:-} ]]; then
 [[ $SSHSAIL_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
 flags+=" -X main.version=$SSHSAIL_VERSION"
fi
# Leave the binary uncompressed: the kernel maps it on demand and shares its
# pages, whereas a packed binary unpacks into private memory at every start.
# The package compresses it better than UPX would.
go build -buildmode=pie -mod=readonly -trimpath -buildvcs=false -ldflags="$flags" -o "$pkg/usr/bin/sshsail" ./cmd/desktop
version=$("$pkg/usr/bin/sshsail" --version | cut -d' ' -f2)
[[ $version == "${SSHSAIL_VERSION:-$version}" ]]
install -m644 packaging/*.desktop "$pkg/usr/share/applications/"
policy=io.github.zatxm.sshsail.unlock.policy
install -Dm644 "packaging/$policy" "$pkg/usr/share/polkit-1/actions/$policy"
for spec in '128x128 png' 'scalable svg'; do
 read -r size ext <<<"$spec"
 install -Dm644 "assets/sshsail.$ext" "$pkg/usr/share/icons/hicolor/$size/apps/io.github.zatxm.SshSail.$ext"
done
doc="$pkg/usr/share/doc/sshsail"
bash scripts/install-notices.sh "$doc"
cat > "$pkg/DEBIAN/control" <<CONTROL
Package: sshsail
Conflicts: termsail
Replaces: termsail
Version: $version
Architecture: $arch
Maintainer: zatxm <zatxm120@gmail.com>
Section: net
Priority: optional
Depends: libc6, libx11-6, libxrender1, libwayland-client0, libxkbcommon0, fontconfig, openssh-client, xdg-utils, zenity
Recommends: fonts-noto-cjk, libxext6, polkitd | policykit-1, wl-clipboard, xclip
Installed-Size: $(du -sk "$pkg/usr" | cut -f1)
Description: Native Linux terminal and remote desktop workspace
 Tabbed local shells, SSH, Telnet, serial, Mosh, FTP, SFTP, VNC and RDP.
CONTROL
dest="$out/sshsail_${version}_${arch}.deb"
dpkg-deb --root-owner-group -Zxz -z9 --build "$pkg" "$stage/sshsail.deb"
install -m644 "$stage/sshsail.deb" "$dest"
echo "$dest"
