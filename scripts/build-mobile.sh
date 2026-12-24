#!/usr/bin/env bash
# Reuse the pinned Fego bootstrap, compiler and signing steps in a private staging tree.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off FEGO_APP_ID=io.github.zatxm.sshsail
target=${1:-android}
case "$target" in
  android) ext=apk ;;
  ios) ext=ipa ;;
  *) echo "usage: $0 android|ios [output]" >&2; exit 2 ;;
esac
go mod download github.com/zatxm/fego/v26
fego=$(go list -mod=readonly -m -f '{{.Dir}}' github.com/zatxm/fego/v26)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/scripts"
cp -R "$fego/mobile" "$stage/"
cp "$fego/scripts/build-mobile.sh" "$stage/scripts/"
chmod -R u+w "$stage"
if [[ $target == android ]]; then
  d="$stage/mobile/android"
  cp packaging/android/AndroidManifest.xml "$d/"
  if [[ -n ${SSHSAIL_VERSION:-} ]]; then
    # Release builds must never fall back to the Android debug signer.
    : "${FEGO_KEYSTORE:?Set FEGO_KEYSTORE to the Android release keystore}"
    [[ -f "$FEGO_KEYSTORE" && ${FEGO_KEYSTORE##*/} != debug.keystore ]]
    python3 - "$d/AndroidManifest.xml" "$SSHSAIL_VERSION" <<'PYVERSION'
from datetime import datetime
from pathlib import Path
import sys
import xml.etree.ElementTree as ET

manifest, version = Path(sys.argv[1]), sys.argv[2]
stamp = datetime.strptime(version, "%y.%m%d.%H%M%S")
code = int((stamp - datetime(2020, 1, 1)).total_seconds())
if stamp.strftime("%y.%m%d.%H%M%S") != version or not 1 < code <= 2100000000:
    sys.exit("Invalid Android release version")
ns = "http://schemas.android.com/apk/res/android"
ET.register_namespace("android", ns)
xml = ET.parse(manifest)
xml.getroot().set(f"{{{ns}}}versionName", version)
xml.getroot().set(f"{{{ns}}}versionCode", str(code))
xml.write(manifest, encoding="utf-8")
PYVERSION
  fi
  cp packaging/android/SailActivity.java "$d/org/fego/"
  sed -i.bak 's/public final class FegoActivity/public class FegoActivity/' "$d/org/fego/FegoActivity.java"
  mkdir -p "$stage/res/drawable"
  cp assets/sshsail.png "$stage/res/drawable/"
  sed -i.bak '/"[$]tools\/aapt2" link/i\
  "$tools/aapt2" compile --dir "$root/res" -o "$tmp/res.zip"
  s|link -I|link "$tmp/res.zip" -I|' "$stage/scripts/build-mobile.sh"
else
  plist="$stage/mobile/ios/Info.plist"
  /usr/libexec/PlistBuddy -c 'Set :CFBundleName SshSail' -c 'Add :CFBundleDisplayName string SshSail' -c 'Add :UIFileSharingEnabled bool true' -c 'Add :LSSupportsOpeningDocumentsInPlace bool true' "$plist"
fi
bash "$stage/scripts/build-mobile.sh" "$target" ./cmd/mobile "${2:-dist/SshSail.$ext}"
