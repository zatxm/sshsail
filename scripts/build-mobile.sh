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
if [[ -n ${SSHSAIL_VERSION:-} ]]; then
  [[ "$SSHSAIL_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
  sed -i.bak "s|-ldflags '-s -w'|-ldflags '-s -w -X github.com/zatxm/sshsail/internal/mobile.version=$SSHSAIL_VERSION -X github.com/zatxm/sshsail/internal/app.version=$SSHSAIL_VERSION'|" "$stage/scripts/build-mobile.sh"
fi
if [[ $target == android ]]; then
  export ANDROID_ARCHS=${ANDROID_ARCHS:-arm64}
  export CGO_LDFLAGS="${CGO_LDFLAGS:-} -Wl,--pack-dyn-relocs=android"
  [[ $ANDROID_ARCHS == arm64 || $ANDROID_ARCHS == amd64 ]] || { echo "Choose one Android architecture: arm64 or amd64" >&2; exit 2; }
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
  else
    # A fresh CI runner has a different debug signer. Never replace another signer's data.
    if [[ -n ${JAVA_HOME:-} ]]; then export PATH="$JAVA_HOME/bin:$PATH"; fi
    key=${FEGO_KEYSTORE:-$HOME/.android/debug.keystore}
    if [[ -z ${FEGO_KEYSTORE:-} && ! -e "$key" ]]; then
      mkdir -p "$(dirname "$key")"
      keytool -genkeypair -keystore "$key" -storepass android -keypass android -alias androiddebugkey \
        -keyalg RSA -keysize 2048 -validity 10000 -dname 'CN=Android Debug,O=Android,C=US'
    fi
    pass=(-storepass android)
    if [[ -n ${FEGO_KEYSTORE:-} ]]; then
      IFS= read -rs -p 'Test signing password: ' password
      printf '%s\n' "$password" > "$stage/password"
      unset password
      pass=(-storepass:file "$stage/password")
      exec < "$stage/password"
    fi
    signer=$(keytool -list -rfc -keystore "$key" "${pass[@]}" |
      openssl x509 -noout -fingerprint -sha256 | cut -d= -f2 | tr -d ':' | tr A-F a-f | cut -c1-12)
    [[ "$signer" =~ ^[0-9a-f]{12}$ ]]
    FEGO_APP_ID="$FEGO_APP_ID.test.s$signer"
    sed -i.bak 's/android:label="SshSail"/android:label="SshSail 测试版"/' "$d/AndroidManifest.xml"
  fi
  cp packaging/android/SailActivity.java "$d/org/fego/"
  sed -i.bak 's/public final class FegoActivity/public class FegoActivity/' "$d/org/fego/FegoActivity.java"
  mkdir -p "$stage/res/drawable"
  cp assets/sshsail.png "$stage/res/drawable/"
  sed -i.bak '/"[$]tools\/aapt2" link/i\
  "$tools/aapt2" compile --dir "$root/res" -o "$tmp/res.zip"
  s|link -I|link "$tmp/res.zip" -I|
  s|zip -q -0 -r|zip -q -9 -r|' "$stage/scripts/build-mobile.sh"
else
  plist="$stage/mobile/ios/Info.plist"
  /usr/libexec/PlistBuddy -c 'Set :CFBundleName SshSail' -c 'Add :CFBundleDisplayName string SshSail' -c 'Add :UIFileSharingEnabled bool true' -c 'Add :LSSupportsOpeningDocumentsInPlace bool true' "$plist"
fi
output=${2:-dist/SshSail.$ext}
bash "$stage/scripts/build-mobile.sh" "$target" ./cmd/mobile "$output"
if [[ $target == android ]]; then
  python3 - "$output" "$ANDROID_ARCHS" <<'PY'
import sys, zipfile

abi = {"arm64": "arm64-v8a", "amd64": "x86_64"}[sys.argv[2]]
with zipfile.ZipFile(sys.argv[1]) as apk:
    libs = [entry for entry in apk.infolist() if entry.filename.endswith(".so")]
    if len(libs) != 1 or libs[0].filename != f"lib/{abi}/libfego.so" or libs[0].compress_type != zipfile.ZIP_DEFLATED:
        sys.exit(f"Expected one compressed native library for {abi}")
    if b"github.com/zatxm/sshsail/internal/app.(*workspace)." in apk.read(libs[0]):
        sys.exit("Android binary includes the desktop workspace")
PY
fi
