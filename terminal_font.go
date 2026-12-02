package main

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

type terminalFontStyle struct {
	regular, bold         *sfnt.Font
	family, style         string
	points                float64
	pixels, left, top     float32
	cellWidth, cellHeight int
}

var terminalFont = sync.OnceValue(func() terminalFontStyle { return readSystemTerminalFont(terminalFontStyle{}) })

func readSystemTerminalFont(previous terminalFontStyle) terminalFontStyle {
	family, style, points := desktopTerminalFont()
	if previous.family != family || previous.style != style {
		regular, bold := systemTerminalFonts(family, style)
		previous = terminalFontStyle{regular: regular, bold: bold, family: family, style: style}
	}
	return previous.sized(points, 10, 10)
}

func (f terminalFontStyle) sized(points float64, line, column int) terminalFontStyle {
	f.points = points
	f.pixels = float32(points * 96 / 72)
	advance := func(face *sfnt.Font) float64 {
		if face == nil {
			return 0
		}
		var buf sfnt.Buffer
		idx, _ := face.GlyphIndex(&buf, 'M')
		w, _ := face.GlyphAdvance(&buf, idx, fixed.Int26_6(math.Round(float64(f.pixels)*64)), font.HintingNone)
		return float64(w) / 64
	}
	w := max(advance(f.regular), advance(f.bold))
	if w <= 0 {
		w = float64(f.pixels) * 0.6
	}
	baseW := math.Ceil(w)
	baseH := math.Ceil(points * 2)
	f.cellWidth = max(1, int(math.Round(baseW*float64(spacing(column))/10)))
	f.cellHeight = max(1, int(math.Round(baseH*float64(spacing(line))/10)))
	f.left = float32(float64(f.cellWidth)-baseW) / 2
	f.top = float32(float64(f.cellHeight)-baseH)/2 + float32(points/11)
	return f
}

func (a *workspace) updateTerminalFont() {
	d := a.cfg.Terminal
	if a.systemFace.cellWidth == 0 || !d.CustomFont && a.fontSelection.CustomFont {
		a.systemFace = readSystemTerminalFont(a.systemFace)
	}
	f := a.systemFace
	points := f.points
	if d.CustomFont {
		if d.Points > 0 {
			points = float64(min(72, max(6, d.Points)))
		}
		if a.fontSelection.CustomFont && a.fontSelection.Family == d.Family && a.fontSelection.Style == d.Style {
			f = a.termFace
		} else if d.Family != "" {
			if face := installedTerminalFace(d.Family, d.Style); face.regular != nil {
				f = face
			}
		}
	}
	if a.termFace.cellWidth == 0 || a.termFace.regular != f.regular || a.termFace.bold != f.bold {
		a.doc.MonospaceFont(f.regular, f.bold)
	}
	a.termFace = f.sized(points, d.LineSpacing, d.ColumnSpacing)
	a.fontSelection = d
}

func (t *terminalTab) fontStyle() terminalFontStyle {
	if t.a != nil && t.a.termFace.cellWidth > 0 {
		return t.a.termFace
	}
	return terminalFont()
}

func systemTerminalFonts(family, style string) (*sfnt.Font, *sfnt.Font) {
	if runtime.GOOS != "linux" {
		defaultFamily := "Menlo"
		if runtime.GOOS == "windows" {
			defaultFamily = "Consolas"
		}
		if family != defaultFamily || style != "Regular" {
			if face := installedTerminalFace(family, style); face.regular != nil {
				return face.regular, face.bold
			}
		}
	}
	switch runtime.GOOS {
	case "linux":
		regularPath, regularIndex := matchTerminalFont(family, style)
		regular := readTerminalFont(regularPath, regularIndex)
		if regular == nil && family != "monospace" {
			family = "monospace"
			regularPath, regularIndex = matchTerminalFont(family, "Regular")
			regular = readTerminalFont(regularPath, regularIndex)
		}
		if regular != nil {
			boldStyle := "Bold"
			if strings.Contains(style, "Italic") {
				boldStyle = "Bold Italic"
			} else if strings.Contains(style, "Oblique") {
				boldStyle = "Bold Oblique"
			}
			boldPath, boldIndex := matchTerminalFont(family, boldStyle)
			if boldPath != regularPath || boldIndex != regularIndex {
				return regular, readTerminalFont(boldPath, boldIndex)
			}
		}
		return regular, nil
	case "windows":
		windows := os.Getenv("WINDIR")
		if windows == "" {
			windows = `C:\Windows`
		}
		dir := filepath.Join(windows, "Fonts")
		return readTerminalFont(filepath.Join(dir, "consola.ttf"), 0), readTerminalFont(filepath.Join(dir, "consolab.ttf"), 0)
	case "darwin":
		data, err := os.ReadFile("/System/Library/Fonts/Menlo.ttc")
		if err != nil {
			return nil, nil
		}
		collection, err := sfnt.ParseCollection(data)
		if err != nil {
			return nil, nil
		}
		var regular, bold *sfnt.Font
		for i := range collection.NumFonts() {
			face, err := collection.Font(i)
			if err != nil {
				continue
			}
			style, _ := face.Name(nil, sfnt.NameIDSubfamily)
			switch strings.ToLower(style) {
			case "regular":
				regular = face
			case "bold":
				bold = face
			}
		}
		return regular, bold
	default:
		return nil, nil
	}
}

func matchTerminalFont(family, style string) (string, int) {
	data, err := exec.Command("fc-match", "-f", "%{file}\t%{index}", family+":style="+style).Output()
	if err != nil {
		return "", 0
	}
	path, index, _ := strings.Cut(string(data), "\t")
	n, err := strconv.Atoi(index)
	if err != nil || n < 0 {
		return "", 0
	}
	// The high bits select a named variable instance that sfnt cannot open.
	return path, n & 0xffff
}

func readTerminalFont(path string, index int) *sfnt.Font {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	collection, err := sfnt.ParseCollection(data)
	if err != nil {
		return nil
	}
	face, _ := collection.Font(index)
	return face
}
