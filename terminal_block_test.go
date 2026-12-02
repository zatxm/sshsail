package main

import (
	"testing"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func TestTerminalBlockCharactersCoverCells(t *testing.T) {
	for _, theme := range []ui.Theme{ui.Light, ui.Dark} {
		const cellW, cellH = 11, 25
		screen := term.New(3, 2, 0)
		screen.Write([]byte("\x1b[?25l▀▄█\r\n▄▀█"))
		tab := terminalTab{
			a:      &workspace{termFace: terminalFontStyle{cellWidth: cellW, cellHeight: cellH, pixels: 14, left: 1, top: 3}},
			screen: screen,
			colors: displayColors("", theme),
		}
		panel := ui.Column().Gap(0).Background(tab.colors.paper)
		for row := range 2 {
			panel.Append(ui.Canvas(3*cellW, cellH, func(p *ui.Painter) { tab.drawRow(p, row) }))
		}
		view := ui.NewDocumentTester(ui.View(panel).Theme(theme), 3*cellW, 2*cellH)
		frame := view.Snapshot()
		view.Close()

		for y := range 2 * cellH {
			for x := range 3 * cellW {
				yInCell := y % cellH
				want := tab.colors.paper
				upper := (x/cellW == 0) == (y < cellH)
				if x >= 2*cellW || upper && yInCell < (cellH+1)/2 || !upper && yInCell >= cellH/2 {
					want = tab.colors.ink
				}
				if pixel := frame.RGBAAt(x, y); pixel != want {
					t.Fatalf("theme ink %v, pixel (%d, %d) = %v, want %v", tab.colors.ink, x, y, pixel, want)
				}
			}
		}
	}
}
