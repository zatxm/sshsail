// Package assets provides the artwork and terminal palettes shared with installers.
package assets

import _ "embed"

//go:embed sshsail.png
var IconPNG string

//go:embed sshsail-palettes.txt
var OriginalPalettes string

//go:embed classic-palettes.txt
var ClassicPalettes string

//go:embed notebook-emoji.ttf
var NotebookEmoji string
