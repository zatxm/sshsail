package app

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/assets"
	"github.com/zatxm/sshsail/internal/term"
)

// Zero values keep existing installations on their SshSail theme and system font.
// Spacing is stored in tenths so a round trip through JSON never changes a step.
type terminalDisplay struct {
	Palette, Family, Style              string `json:",omitempty"`
	CustomFont, Completion              bool   `json:",omitempty"`
	Points, LineSpacing, ColumnSpacing  int    `json:",omitempty"`
	TextBlink, CursorShape, CursorBlink string `json:",omitempty"`
}

func spacing(v int) int { return min(20, max(10, v)) }

func (d terminalDisplay) shape() term.CursorStyle {
	switch d.CursorShape {
	case "bar":
		return term.CursorBar
	case "underline":
		return term.CursorUnderline
	}
	return term.CursorBlock
}

func (d terminalDisplay) blinkText(focused bool) bool {
	switch d.TextBlink {
	case "never":
		return false
	case "focused":
		return focused
	case "unfocused":
		return !focused
	default:
		return true
	}
}

func (d terminalDisplay) blinkCursor(period time.Duration) (bool, time.Duration) {
	switch d.CursorBlink {
	case "off":
		return false, cursorBlinkInterval
	case "on":
		return true, cursorBlinkInterval
	}
	return period > 0, period
}

// Recheck desktop accessibility preferences on focus without an idle polling timer.
func (a *workspace) refreshSystemCaret() {
	if a.app == nil || a.cfg.Terminal.CursorBlink != "" || time.Since(a.caretChecked) < 2*time.Second {
		return
	}
	a.caretChecked = time.Now()
	go func() {
		period := readDesktopCaret()
		a.post(func() {
			if a.caretPeriod != period {
				a.caretPeriod = period
				a.stopCursorBlink()
				a.updateCursorBlink()
			}
		})
	}()
}

type terminalColors struct {
	ink, paper, cursor, cursorText, selection, selectedText ui.Color
	ansi                                                    [16][3]uint8
}
type terminalPalette struct {
	name        string
	light, dark terminalColors
	classic     bool
}

// Each variant stores foreground, background, cursor, ANSI0–15, then the selection background.
var terminalPalettes = sync.OnceValue(func() []terminalPalette {
	parse := func(s string) terminalColors {
		fields := strings.Fields(s)
		color := func(i int) ui.Color {
			n, err := strconv.ParseUint(fields[i], 16, 24)
			if err != nil {
				panic(err)
			}
			return ui.RGB(uint8(n>>16), uint8(n>>8), uint8(n))
		}
		v := terminalColors{ink: color(0), paper: color(1), cursor: color(2)}
		v.cursorText = contrastInk(v.cursor)
		v.selection, v.selectedText = color(19), v.ink
		for i := range v.ansi {
			c := color(3 + i)
			v.ansi[i] = [3]uint8{c.R, c.G, c.B}
		}
		return v
	}
	var items []terminalPalette
	for i, data := range []string{assets.OriginalPalettes, assets.ClassicPalettes} {
		for line := range strings.SplitSeq(strings.TrimSpace(data), "\n") {
			fields := strings.Split(line, "\t")
			items = append(items, terminalPalette{name: fields[0], light: parse(fields[1]), dark: parse(fields[2]), classic: i == 1})
		}
	}
	return items
})

func contrastInk(c ui.Color) ui.Color {
	if !darkColor(c) {
		return ui.RGB(0, 0, 0)
	}
	return ui.RGB(255, 255, 255)
}

func displayColors(name string, theme ui.Theme) terminalColors {
	dark := darkColor(theme.Background)
	for _, p := range terminalPalettes() {
		if p.name == name {
			if dark {
				return p.dark
			}
			return p.light
		}
	}
	v := terminalColors{ink: theme.Text, paper: theme.Background, ansi: lightANSI, selection: ui.RGB(183, 219, 244), selectedText: theme.Text, cursor: ui.RGB(0, 0, 0)}
	if dark {
		v.ansi = darkANSI
		v.selection = ui.RGB(36, 67, 97)
		v.cursor = ui.RGB(255, 255, 255)
	}
	v.cursorText = contrastInk(v.cursor)
	return v
}

func PaletteNames() []string {
	var names []string
	for _, p := range terminalPalettes() {
		names = append(names, p.name)
	}
	return names
}
func PaletteColors(name string, light bool) (ui.Color, ui.Color, ui.Color, [16][3]uint8) {
	t := ui.Dark
	if light {
		t = ui.Light
	}
	c := displayColors(name, t)
	return c.ink, c.paper, c.cursor, c.ansi
}
