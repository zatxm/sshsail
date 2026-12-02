#!/usr/bin/env bash
set -euo pipefail
prefix="$HOME/.local"
id=io.github.zatxm.SshSail
rm -f "$prefix/bin/sshsail" "$prefix/share/applications/$id.desktop" \
 "$prefix/share/icons/hicolor/scalable/apps/$id.svg" "$prefix/share/icons/hicolor/128x128/apps/$id.png"
rm -rf "$prefix/share/doc/sshsail"
