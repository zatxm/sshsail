package main

import (
	"image"
	"slices"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	ds "github.com/zatxm/sshsail/internal/desktop"
	"github.com/zatxm/sshsail/internal/term"
)

type terminalInputTestHost struct {
	*ui.Tester
	a *workspace
}

func (h terminalInputTestHost) TextInput(active bool, caret image.Rectangle) {
	h.a.setUIInput(h.Tester, active, caret)
}

func TestTerminalKeepsNativeInputAcrossUIPaints(t *testing.T) {
	a := &workspace{noteLayer: ui.Box()}
	edit := ui.TextInput("").FillWidth()
	panel := ui.Box().Fill()
	terminal := &terminalTab{panel: panel, screen: term.New(80, 24, 0)}
	a.active = &tab{term: terminal}
	a.doc = ui.View(ui.Column(edit, panel).Fill())
	host := &ui.Tester{Document: a.doc, Width: 640, Height: 480, Scale: 1}
	view := a.doc.Mount(terminalInputTestHost{Tester: host, a: a})
	defer view.Close()
	paint := func() {
		view.Event(fego.Event{Kind: fego.Paint})
		a.syncSessionInput(host, host.Scale)
	}
	paint()
	caret := host.Caret
	edit.SetText("repaint without moving the terminal cursor")
	view.Event(fego.Event{Kind: fego.Paint})
	if !host.Editing || host.Caret != caret || caret.Empty() {
		t.Fatalf("terminal lost native input with unchanged caret: %v", host.Caret)
	}

	view.Event(fego.Event{Kind: fego.PointerDown, X: 16, Y: 16, Button: 1})
	paint()
	if !a.uiTyping || !host.Editing || host.Caret == caret {
		t.Fatal("the focused input did not take over native text input")
	}
	view.Event(fego.Event{Kind: fego.PointerUp, X: 16, Y: 16, Button: 1})
	view.Event(fego.Event{Kind: fego.PointerDown, X: 16, Y: 128, Button: 1})
	paint()
	if a.uiTyping || !host.Editing || host.Caret != caret {
		t.Fatal("the terminal did not regain native text input after focusing the editor")
	}

	a.page = "settings"
	paint()
	if host.Editing {
		t.Fatal("native terminal input remained enabled on the settings page")
	}
}

type sessionInputRecorder struct {
	ds.Session
	keys []ds.KeyEvent
	text string
}

func (s *sessionInputRecorder) SendKey(key ds.KeyEvent) error {
	s.keys = append(s.keys, key)
	return nil
}

func (s *sessionInputRecorder) SendText(text string) error {
	s.text += text
	return nil
}

func TestRemoteDesktopKeepsNativeTextInput(t *testing.T) {
	for _, protocol := range []string{"RDP", "VNC"} {
		t.Run(protocol, func(t *testing.T) {
			canvas := ui.Box().Fill()
			a := &workspace{canvas: canvas, noteLayer: ui.Box(), doc: ui.View(canvas)}
			tab := &tab{profile: &Profile{Protocol: protocol}}
			rec := &sessionInputRecorder{}
			r := &remoteTab{tab: tab, ctx: t.Context(), live: true, session: rec,
				surface: &surface{size: image.Pt(800, 600)}, held: map[string]ds.KeyEvent{},
				input: make(chan func(ds.Session) error, 4)}
			tab.remote, a.active = r, tab
			host := &ui.Tester{Document: a.doc, Width: 640, Height: 480, Scale: 1}
			view := a.doc.Mount(terminalInputTestHost{Tester: host, a: a})
			defer view.Close()
			view.Event(fego.Event{Kind: fego.Paint})
			a.syncSessionInput(host, host.Scale)
			if !host.Editing {
				t.Fatal("the remote session did not request native characters")
			}
			r.handle(fego.Event{Kind: fego.KeyDown, Key: "a"})
			r.handle(fego.Event{Kind: fego.Text, Text: "a"})
			r.handle(fego.Event{Kind: fego.KeyUp, Key: "a"})
			r.handle(fego.Event{Kind: fego.Text, Text: "输入"})
			drain := func() {
				for len(r.input) > 0 {
					if err := (<-r.input)(rec); err != nil {
						t.Fatal(err)
					}
				}
			}
			drain()
			if len(rec.keys) != 2 || rec.keys[0].Rune != 'a' || !rec.keys[0].Down || rec.keys[1].Down || rec.text != "输入" {
				t.Fatalf("unexpected remote input: %v, %q", rec.keys, rec.text)
			}
			r.syncWindowsModifiers(fego.Event{Kind: fego.KeyDown, Control: true})
			r.handle(fego.Event{Kind: fego.KeyDown, Key: "c", Control: true})
			r.handle(fego.Event{Kind: fego.KeyUp, Key: "c", Control: true})
			r.syncWindowsModifiers(fego.Event{Kind: fego.KeyUp})
			drain()
			want := []ds.KeyEvent{
				{Key: ds.KeyControl, Down: true},
				{Rune: 'c', Down: true},
				{Rune: 'c'},
				{Key: ds.KeyControl},
			}
			if !slices.Equal(rec.keys[2:], want) {
				t.Fatalf("unexpected Windows shortcut input: %v", rec.keys[2:])
			}
			r.live = false
			a.syncSessionInput(host, host.Scale)
			if host.Editing {
				t.Fatal("native input remained enabled for an inactive remote desktop")
			}
		})
	}
}
