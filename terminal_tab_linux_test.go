package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/sfnt"
)

func TestSwitchBackToCurrentSystemFont(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("gsettings", []byte("#!/bin/sh\necho \"$SSHSAIL_TEST_DESKTOP_FONT\"\n"), 0755)
	write("fc-match", []byte(`#!/bin/sh
case "$3" in
  *Bold*) printf '%s/bold.ttf\t0' "$SSHSAIL_TEST_FONT_DIR" ;;
  *) printf '%s/regular.ttf\t0' "$SSHSAIL_TEST_FONT_DIR" ;;
esac
`), 0755)
	write("regular.ttf", gomono.TTF, 0600)
	write("bold.ttf", gomonobold.TTF, 0600)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSHSAIL_TEST_FONT_DIR", dir)
	t.Setenv("SSHSAIL_TEST_DESKTOP_FONT", "Go Mono 13")
	a := &workspace{}
	a.build()
	d := a.cfg
	d.Terminal = terminalDisplay{CustomFont: true, Points: 36, LineSpacing: 13, ColumnSpacing: 11}
	a.applyPreferences(d)
	if a.termFace.points != 36 {
		t.Fatal("custom size was not applied")
	}
	t.Setenv("SSHSAIL_TEST_DESKTOP_FONT", "Go Mono Bold 9.5")
	d.Terminal.CustomFont = false
	d.Terminal.Family, d.Terminal.Style = "Saved custom family", "Oblique"
	a.applyPreferences(d)
	f := a.termFace
	if f.regular == nil {
		t.Fatal("missing system face")
	}
	style, err := f.regular.Name(nil, sfnt.NameIDSubfamily)
	if err != nil || style != "Bold" || f.family != "Go Mono" || f.points != 9.5 || f.cellHeight != 25 {
		t.Fatalf("switched to %s %s %g pt, height %d; %v", f.family, style, f.points, f.cellHeight, err)
	}
}

func TestBlockCursorFillsCell(t *testing.T) {
	for _, tc := range []struct {
		name  string
		theme ui.Theme
		ink   ui.Color
	}{
		{"light", ui.Light, ui.RGB(0, 0, 0)},
		{"dark", ui.Dark, ui.RGB(255, 255, 255)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := &terminalTab{screen: term.New(2, 2, 0)}
			cellW, cellH := terminalFont().cellWidth, terminalFont().cellHeight
			row := ui.Canvas(float32(2*cellW), float32(cellH), func(p *ui.Painter) { tab.drawRow(p, 0) })
			tester := ui.NewDocumentTester(ui.View(row).Theme(tc.theme), 2*cellW, cellH)
			defer tester.Close()
			frame := tester.Snapshot()
			for y := range cellH {
				for x := range cellW {
					if got := frame.RGBAAt(x, y); got != tc.ink {
						t.Fatalf("cursor pixel (%d, %d) = %v, want %v", x, y, got, tc.ink)
					}
				}
			}

			tab.cursorOff = true
			row.Refresh()
			if got := tester.Snapshot().RGBAAt(cellW/2, cellH/2); got != tc.theme.Background {
				t.Fatalf("hidden cursor center = %v, want %v", got, tc.theme.Background)
			}
		})
	}
}

type inputCapture struct{ bytes.Buffer }

func (c *inputCapture) send(b []byte) bool { c.Write(b); return true }
func (*inputCapture) resize(int, int)      {}
func (*inputCapture) close()               {}

func TestTerminalUsesOneInputPerCommit(t *testing.T) {
	for _, mode := range []string{"", "\x1b[>1u", "\x1b[>8u"} {
		screen := term.New(80, 24, 0)
		screen.Write([]byte(mode))
		capture := &inputCapture{}
		tab := &terminalTab{screen: screen, link: capture, held: make(map[string]bool)}
		for _, e := range []fego.Event{
			{Kind: fego.KeyDown, Key: "a", Shift: true},
			{Kind: fego.Text, Text: "A"},
			{Kind: fego.KeyUp, Key: "a"},
			{Kind: fego.Text, Text: "终端"},
		} {
			tab.handle(e)
		}
		want := term.EncodeKeyEvent(term.KeyEvent{Text: "a", Typed: "A", Modifiers: term.ModifierShift}, screen.KeyboardFlags(), false)
		want = append(want, []byte("终端")...)
		if !bytes.Equal(capture.Bytes(), want) {
			t.Errorf("mode %q: received %q, want %q", mode, capture.Bytes(), want)
		}
	}
}

func TestCopyModifiersPreserveSelection(t *testing.T) {
	workspace := &workspace{}
	tab := &terminalTab{a: workspace, tab: &tab{}, screen: term.New(80, 24, 0), selected: true, held: make(map[string]bool)}
	for _, key := range []string{"Control", "Shift"} {
		tab.handle(fego.Event{Kind: fego.KeyDown, Key: key, Control: true})
		if !tab.selected {
			t.Fatalf("pressing %s removed the selection before copy", key)
		}
	}
}
