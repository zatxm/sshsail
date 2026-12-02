#!/usr/bin/env bash
set -euo pipefail
umask 022
cd "$(dirname "$0")/.."
version=$(sed -n 's/^var version = "\([0-9.]*\)"/\1/p' app.go)
platforms=(windows darwin)
arches=(amd64 arm64)
release=false
if (( $# > 0 )); then
 [[ $# == 4 && $1 == --release && $2 =~ ^(windows|darwin)$ && $3 =~ ^(amd64|arm64)$ ]]
 release=true
 platforms=("$2")
 arches=("$3")
 version=$4
fi
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
out=${SSHSAIL_DIST_DIR:-dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)
export CGO_ENABLED=0 GOWORK=off
for GOOS in "${platforms[@]}"; do
 export GOOS
 for GOARCH in "${arches[@]}"; do
  export GOARCH
  bundle="$stage/${GOOS}_$GOARCH"
  mkdir -p "$bundle"
  flags="-s -w -buildid= -X main.version=$version"
  if [[ $GOOS == windows ]]; then
   exe="$bundle/SshSail.exe"
   flags+=" -H=windowsgui"
   doc="$bundle/doc"
  else
   contents="$bundle/SshSail.app/Contents"
   mkdir -p "$contents/MacOS" "$contents/Resources"
   exe="$contents/MacOS/sshsail"
   doc="$contents/Resources/doc"
   install -m644 assets/sshsail.icns "$contents/Resources/SshSail.icns"
   sed "s/@VERSION@/$version/g" packaging/Info.plist > "$contents/Info.plist"
  fi
  go build -mod=readonly -trimpath -buildvcs=false -ldflags="$flags" -o "$exe" .
  bash scripts/install-notices.sh "$doc"
  if ! $release; then
   (cd "$bundle" && zip -qr -9 "$stage/app.zip" .)
   install -m644 "$stage/app.zip" "$out/sshsail_${version}_${GOOS}_${GOARCH}.zip"
   rm "$stage/app.zip"
  fi
  if [[ $GOOS == windows ]]; then
   setup="sshsail_${version}_windows_${GOARCH}_setup.exe"
   target=(-DSETUP_TARGET=amd64-unicode)
   if [[ $GOARCH == arm64 ]]; then target=(-DSETUP_TARGET=x86-unicode); fi
   if $release; then
    setup="SshSail-$version-windows-$GOARCH-setup.exe"
    # The default Unicode x86 installer runs on both Windows architectures.
    target=()
    upx --best "$exe"
    upx -t "$exe"
   fi
   notices="$stage/notices-$GOARCH.zip"
   (cd "$doc" && zip -qr -9 "$notices" .)
   makensis -NOCD -V2 "${target[@]}" "-DVERSION=$version" \
    "-DPAYLOAD=$exe" "-DNOTICES=$notices" "-DOUTPUT=$stage/$setup" packaging/SshSail.nsi
   install -m644 "$stage/$setup" "$out/$setup"
  else
   installer="$stage/setup-$GOARCH"
   if $release; then installer="$contents/Helpers"; fi
   helper="$installer/Install SshSail.app/Contents"
   mkdir -p "$helper/MacOS" "$helper/Resources"
   if ! $release; then cp -R "$bundle/SshSail.app" "$helper/Resources/"; fi
   install -m644 assets/sshsail.icns "$helper/Resources/SshSail.icns"
   sed -e 's|<string>io.github.zatxm.SshSail</string>|<string>io.github.zatxm.SshSail.Installer</string>|' \
    -e 's|<string>SshSail</string>|<string>Install SshSail</string>|g' \
    -e 's|<string>sshsail</string>|<string>install-sshsail</string>|' \
    "$contents/Info.plist" > "$helper/Info.plist"
   go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$helper/MacOS/install-sshsail" ./cmd/macos-installer
   if $release; then
    # Preserve bundle permissions on the way to the native macOS packaging job.
    tar -C "$bundle" -czf "$out/app.tar.gz" SshSail.app
   else
    setup="sshsail_${version}_darwin_${GOARCH}_setup.zip"
    (cd "$installer" && zip -qr -9 "$stage/$setup" .)
    install -m644 "$stage/$setup" "$out/$setup"
   fi
  fi
 done
done
