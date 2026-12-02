#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
prefix="$HOME/.local"
install -Dm755 bin/sshsail "$prefix/bin/sshsail"
id=io.github.zatxm.SshSail
for icon in "scalable/apps/$id.svg" "128x128/apps/$id.png"; do
 install -Dm644 "share/icons/hicolor/$icon" "$prefix/share/icons/hicolor/$icon"
done
mkdir -p "$prefix/share/doc/sshsail" "$prefix/share/applications"
cp -R share/doc/sshsail/. "$prefix/share/doc/sshsail/"
# Desktop launchers do not always inherit ~/.local/bin in PATH.
exe="$prefix/bin/sshsail"
exe=${exe//\\/\\\\}
exe=${exe//\"/\\\"}
exe=${exe//\$/\\$}
exe=${exe//\`/\\\`}
exe=${exe//%/%%}
while IFS= read -r line; do
 if [[ $line == Exec=* ]]; then
  printf 'Exec="%s"\n' "${exe//\\/\\\\}"
 else
  printf '%s\n' "$line"
 fi
done < "share/applications/$id.desktop" > "$prefix/share/applications/$id.desktop"
