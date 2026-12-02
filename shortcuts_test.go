package main

import (
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/sshsail/internal/term"
)

func TestShortcutOverrideAndConflict(t *testing.T) {
	first, second := bindings[0], bindings[1]
	s := Settings{}
	original := first.defaultKey()
	custom := shortcutFromEvent(fego.Event{Key: "J", Control: true, Alt: true})
	if !custom.valid() || custom.label() != "Ctrl+Alt+J" {
		t.Fatalf("invalid recorded shortcut: %+v", custom)
	}
	if !s.matchesShortcut(first, original) || s.shortcutConflict(first.action, second.defaultKey()) != second.name {
		t.Fatal("default shortcut or its conflict is missing")
	}
	s.Shortcuts = map[string]shortcutKey{first.action: custom}
	if s.matchesShortcut(first, original) || !s.matchesShortcut(first, custom) {
		t.Fatal("custom shortcut did not replace the default")
	}
	if s.shortcutConflict(second.action, custom) != first.name {
		t.Fatal("custom shortcut conflict is missing")
	}
	delete(s.Shortcuts, first.action)
	if !s.matchesShortcut(first, original) {
		t.Fatal("removing the override did not restore the default")
	}
}

func TestShortcutCaptureDoesNotTakeOrdinaryTyping(t *testing.T) {
	for _, key := range []string{"a", "escape", "space", "control"} {
		if (shortcutKey{Key: key}).valid() {
			t.Fatalf("accepted unmodified %q", key)
		}
	}
	if !(shortcutKey{Key: "f11"}).valid() || !(shortcutKey{Key: "pageup", Shift: true}).valid() {
		t.Fatal("existing function key and scrolling bindings must be recordable")
	}
}

func TestSelectAllSessionShortcut(t *testing.T) {
	a := &workspace{active: &tab{}}
	tt := &terminalTab{a: a, tab: a.active, screen: term.New(12, 2, 20)}
	a.active.term = tt
	tt.screen.Write([]byte("one\r\ntwo\r\nthree\r\nfour"))
	tt.screen.Scroll(1)
	key := fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: "A"}
	if !a.handleShortcut(key) || !tt.selected || tt.screen.SelectedRange(tt.anchor, tt.focus) != "one\ntwo\nthree\nfour" || tt.screen.ViewOffset() != 1 {
		t.Fatal("default shortcut must select retained terminal text without scrolling")
	}
	a.uiTyping = true
	if a.handleShortcut(key) {
		t.Fatal("terminal shortcut intercepted input outside the terminal")
	}
	a.uiTyping = false
	a.cfg.Shortcuts = map[string]shortcutKey{"select-all": {Control: true, Alt: true, Key: "u"}}
	if a.handleShortcut(key) {
		t.Fatal("custom shortcut left the old binding active")
	}
	tt.ended, tt.selected = true, false
	if !a.handleShortcut(fego.Event{Kind: fego.KeyDown, Control: true, Alt: true, Key: "U"}) || !tt.selected {
		t.Fatal("custom shortcut did not select disconnected session text")
	}
}
