#!/usr/bin/env bash
# Install and remove each package with the distribution's own package manager.
set -euo pipefail
arch=${1:?architecture} version=${2:?version}
out=$(cd "${3:?installer directory}" && pwd)
kind=${4:-all}
case "$arch" in
 amd64) machine=x86_64; arch_image=archlinux:base ;;
 arm64) machine=aarch64; arch_image=ghcr.io/menci/archlinuxarm:base ;;
 *) exit 2 ;;
esac
[[ $(uname -m) == "$machine" ]]
case "$kind" in
 all)
  failed=0
  for kind in deb portable rpm arch; do
   bash "$0" "$arch" "$version" "$out" "$kind" || failed=1
  done
  exit "$failed"
  ;;
 deb|portable) images=(ubuntu:24.04) ;;
 rpm) images=(fedora:44 opensuse/tumbleweed:latest) ;;
 arch) images=("$arch_image") ;;
 *) exit 2 ;;
esac
for image in "${images[@]}"; do
 docker run --rm -i --platform "linux/$arch" --mount "type=bind,src=$out,dst=/packages,readonly" \
  "$image" bash -euo pipefail -s -- "$image" "$arch" "$machine" "$version" "$kind" <<'TEST'
image=$1 arch=$2 machine=$3 version=$4 kind=$5
trap 'echo "Installer test failed in $image at line $LINENO: $BASH_COMMAND" >&2' ERR
expected="SshSail $version"
[[ $(uname -m) == "$machine" ]]
id=io.github.zatxm.SshSail
if [[ $kind == portable ]]; then
 export DEBIAN_FRONTEND=noninteractive
 apt-get update -qq
 apt-get install -y --no-install-recommends libx11-6 libxrender1 fontconfig openssh-client xdg-utils zenity
 useradd -m tester
 runuser -u tester -- mkdir /home/tester/.sshsail
 runuser -u tester -- touch /home/tester/.sshsail/release-test
 portable="sshsail-$version-linux-$arch"
 tar -xzf "/packages/$portable.tar.gz" -C /tmp
 cd "/tmp/$portable"
 [[ $(./bin/sshsail --version) == "$expected" ]]
 runuser -u tester -- ./install.sh
 runuser -u tester -- ./install.sh
 [[ $(runuser -u tester -- /home/tester/.local/bin/sshsail --version) == "$expected" ]]
 grep -Fxq 'Exec="/home/tester/.local/bin/sshsail"' "/home/tester/.local/share/applications/$id.desktop"
 runuser -u tester -- ./uninstall.sh
 test ! -e /home/tester/.local/bin/sshsail
 test -f /home/tester/.sshsail/release-test
 echo "Installer checks passed: $kind/$arch"
 exit 0
fi
case "$image" in
 ubuntu:*)
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y --no-install-recommends "/packages/sshsail_${version}_$arch.deb" xvfb xauth x11-utils fonts-dejavu-core
  useradd -m tester
  runuser -u tester -- xvfb-run -a bash -eu -c '
   sshsail --windowed >"$HOME/launch.log" 2>&1 &
   pid=$!
   trap "kill $pid 2>/dev/null || true; wait $pid || true" EXIT
   for i in {1..100}; do
    if xwininfo -root -tree | grep -F "io.github.zatxm.SshSail" >/dev/null; then exit 0; fi
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.2
   done
   cat "$HOME/launch.log" >&2
   exit 1'
  ;;
 fedora:*) dnf install -y --setopt=install_weak_deps=False "/packages/sshsail-$version-1.$machine.rpm" ;;
 opensuse/*)
  zypper --non-interactive --gpg-auto-import-keys refresh
  zypper --non-interactive install --allow-unsigned-rpm --no-recommends "/packages/sshsail-$version-1.$machine.rpm"
  ;;
 *)
  flags=(--noconfirm)
  if [[ $arch == arm64 ]]; then flags+=(--disable-sandbox-filesystem); fi
  pacman -Syu "${flags[@]}"
  pacman -U "${flags[@]}" "/packages/sshsail-$version-1-$machine.pkg.tar.zst"
  ;;
esac
[[ $(sshsail --version) == "$expected" ]]
# GNOME Resources falls back to matching the full executable path.
grep -Fxq 'Exec=/usr/bin/sshsail' "/usr/share/applications/$id.desktop"
test -s "/usr/share/icons/hicolor/scalable/apps/$id.svg"
test -s /usr/share/polkit-1/actions/io.github.zatxm.sshsail.unlock.policy
# Minimal distro images may deliberately omit installed documentation.
case "$image" in
 ubuntu:*) dpkg-deb --fsys-tarfile "/packages/sshsail_${version}_$arch.deb" | tar -tf - | sed 's,^\./,/,' > /tmp/sshsail-files ;;
 fedora:*|opensuse/*) rpm -ql sshsail > /tmp/sshsail-files ;;
 *) pacman -Qlq sshsail > /tmp/sshsail-files ;;
esac
for doc in README.md README.en.md copyright; do grep -Fx "/usr/share/doc/sshsail/$doc" /tmp/sshsail-files; done
case "$image" in
 ubuntu:*)
  runuser -u tester -- touch /home/tester/.sshsail/release-test
  apt-get purge -y sshsail
  test -f /home/tester/.sshsail/release-test
  ;;
 fedora:*|opensuse/*) rpm -e sshsail ;;
 *) pacman -R --noconfirm sshsail ;;
esac
test ! -e /usr/bin/sshsail
echo "Installer checks passed: $image/$arch"
TEST
done
