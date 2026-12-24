#!/usr/bin/env bash
set -euo pipefail
doc=$1
mkdir -p "$doc"
install -m644 README.md README.en.md "$doc/"

section() {
 printf '\n===== %s =====\n\n' "$1"
 cat "$2"
 printf '\n'
}

# Keep attribution with every installer, including portable archives. Collect
# only the modules linked by the target platform's application build.
{
 section SshSail LICENSE
 section 'Classic terminal palettes' assets/classic-palettes-LICENSES.txt
 section 'Notebook emoji (Noto Color Emoji subset)' assets/notebook-emoji-LICENSE.txt
 section 'Go runtime' "$(go env GOROOT)/LICENSE"
 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/desktop | LC_ALL=C sort -u |
 while read -r mod location; do
  [[ -n "$mod" ]] || continue
  for file in "$location"/{LICENSE,LICENSE.txt,LICENSE.md,COPYING,NOTICE,PATENTS}; do
   if [[ -f "$file" ]]; then section "$mod — ${file##*/}" "$file"; fi
  done
 done
} > "$doc/copyright"
