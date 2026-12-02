package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

type fontChoice struct {
	family, style, path string
	index               int
}

func (f fontChoice) label() string { return f.family + " " + f.style }
func (f fontChoice) load() terminalFontStyle {
	face := terminalFontStyle{regular: readTerminalFont(f.path, f.index), family: f.family, style: f.style}
	style := strings.ToLower(f.style)
	if strings.Contains(style, "bold") {
		face.bold = face.regular
		return face
	}
	italic := func(s string) bool { return strings.Contains(s, "italic") || strings.Contains(s, "oblique") }
	for _, other := range installedTerminalFonts() {
		s := strings.ToLower(other.style)
		if other.family == f.family && strings.HasPrefix(s, "bold") && italic(s) == italic(style) {
			face.bold = readTerminalFont(other.path, other.index)
			break
		}
	}
	return face
}

func installedTerminalFace(family, style string) terminalFontStyle {
	for _, choice := range installedTerminalFonts() {
		if !strings.EqualFold(choice.family, family) {
			continue
		}
		if strings.EqualFold(choice.style, style) || style == "Regular" && (choice.style == "Book" || choice.style == "Normal") {
			return choice.load()
		}
	}
	return terminalFontStyle{}
}

// Cache names and locations only. Font files are opened when the user selects a face.
var installedTerminalFonts = sync.OnceValue(func() []fontChoice {
	var items []fontChoice
	if runtime.GOOS == "linux" {
		data, _ := exec.Command("fc-list", ":spacing=100", "-f", "%{family[0]}\t%{style[0]}\t%{file}\t%{index}\n").Output()
		for line := range strings.SplitSeq(string(data), "\n") {
			f := strings.Split(line, "\t")
			if len(f) != 4 || f[0] == "" || f[1] == "" || !isTerminalFontFile(f[2]) {
				continue
			}
			idx, err := strconv.Atoi(f[3])
			if err == nil && idx >= 0 && idx < 65536 {
				items = append(items, fontChoice{f[0], f[1], f[2], idx})
			}
		}
	} else {
		home, _ := os.UserHomeDir()
		dirs := []string{"/System/Library/Fonts", "/Library/Fonts", filepath.Join(home, "Library", "Fonts")}
		if runtime.GOOS == "windows" {
			dirs = []string{filepath.Join(os.Getenv("WINDIR"), "Fonts"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Windows", "Fonts")}
		}
		for _, dir := range dirs {
			filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if !isTerminalFontFile(path) {
					return nil
				}
				items = append(items, monospaceFaces(path)...)
				return nil
			})
		}
	}
	slices.SortFunc(items, func(a, b fontChoice) int { return strings.Compare(a.label(), b.label()) })
	return slices.CompactFunc(items, func(a, b fontChoice) bool { return a.family == b.family && a.style == b.style })
})

func isTerminalFontFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ttf", ".ttc", ".otf", ".otc":
		return true
	}
	return false
}

func monospaceFaces(path string) []fontChoice {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	c, err := sfnt.ParseCollectionReaderAt(f)
	if err != nil {
		return nil
	}
	var out []fontChoice
	for i := range c.NumFonts() {
		face, err := c.Font(i)
		if err != nil {
			continue
		}
		var buf sfnt.Buffer
		width := func(r rune) fixed.Int26_6 {
			g, _ := face.GlyphIndex(&buf, r)
			if g == 0 {
				return 0
			}
			w, _ := face.GlyphAdvance(&buf, g, fixed.I(20), font.HintingNone)
			return w
		}
		if w := width('i'); w == 0 || w != width('W') || w != width('0') {
			continue
		}
		family, _ := face.Name(&buf, sfnt.NameIDFamily)
		style, _ := face.Name(&buf, sfnt.NameIDSubfamily)
		if family != "" && style != "" {
			out = append(out, fontChoice{family, style, path, i})
		}
	}
	return out
}
