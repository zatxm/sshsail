package main

import (
	"context"
	"strconv"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func TestCompletionSettingsPlacement(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1000, Height: 900, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	a.terminalSettings()
	view.Event(fego.Event{Kind: fego.Paint})
	terminalHeading := h.node("命令补全")
	switches := 0
	for _, node := range h.nodes {
		if node.Role == "switch" && node.Label == "命令补全" {
			switches++
			if terminalHeading.Bounds.Empty() || terminalHeading.Bounds.Min.Y >= node.Bounds.Min.Y {
				t.Fatal("terminal settings should have a command completion heading above the switch")
			}
		}
	}
	if switches != 1 || h.node("接受整条内联建议").ID != 0 {
		t.Fatal("terminal settings should only contain one command completion switch")
	}
	a.shortcutSettings()
	view.Event(fego.Event{Kind: fego.Paint})
	if h.node("修改「切换命令补全」的快捷键").Role != "button" {
		t.Fatal("the editable completion toggle should appear among the existing shortcuts")
	}
	view.Event(fego.Event{Kind: fego.Scroll, X: 500, Y: 450, DY: 3000})
	view.Event(fego.Event{Kind: fego.Paint})
	heading, first, last := h.node("命令补全"), h.node("接受整条内联建议"), h.node("Shell 补全")
	if heading.Bounds.Empty() || first.Bounds.Empty() || last.Bounds.Empty() ||
		heading.Bounds.Min.Y >= first.Bounds.Min.Y || first.Bounds.Min.Y >= last.Bounds.Min.Y {
		t.Fatal("a titled completion key section should follow the existing shortcuts")
	}
}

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

func TestSidebarShortcuts(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: context.Background(), hostPanelOpen: true, panelSection: snippetSection}
	a.build()
	a.buildControlPanel()
	host := ui.NewDocumentTester(a.doc, 1080, 720)
	defer host.Close()
	press := func(key string) bool {
		return a.handleShortcut(fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: key})
	}
	if !press("h") || a.panelSection != hostSection || !a.hostPanelOpen {
		t.Fatal("host shortcut did not select the host section")
	}
	if press("i") || a.aiPaneOpen {
		t.Fatal("AI shortcut bypassed disabled sidebar entry")
	}
	a.cfg.Providers = []aiProvider{{ID: "example", Name: "Example", Kind: "OpenAI", Models: []string{"model"}}}
	if !press("i") || !a.aiPaneOpen || a.aiPanePage != "chat" {
		t.Fatal("AI shortcut did not open chat")
	}
	if !press("g") || !a.settingsVisible() {
		t.Fatal("settings shortcut did not open settings")
	}
	if !press("r") || a.currentDialog() == nil || a.closed || a.restartPath != "" {
		t.Fatal("restart shortcut did not open confirmation")
	}
	a.doc.CloseDialog()
}

func TestTabShortcutsFollowTabOrder(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: context.Background(), uiTyping: true}
	a.build()
	for i := 1; i <= 9; i++ {
		session := &tab{title: strconv.Itoa(i)}
		session.term = &terminalTab{a: a, tab: session, panel: ui.Column(), screen: term.New(80, 24, 0), ctx: a.ctx}
		a.tabs = append(a.tabs, session)
	}
	a.selectTab(a.tabs[0])
	a.openSettings()
	settings := a.selectedTab()

	press := func(key shortcutKey, want *tab) {
		t.Helper()
		event := fego.Event{Kind: fego.KeyDown, Key: key.Key, Control: key.Control, Shift: key.Shift, Alt: key.Alt, Super: key.Super}
		if !a.handleShortcut(event) || a.selectedTab() != want {
			t.Fatalf("%s selected %v, want %v", key.label(), a.selectedTab(), want)
		}
		event.Kind = fego.KeyUp
		if !a.handleShortcut(event) || a.selectedTab() != want {
			t.Fatalf("releasing %s changed the selected tab", key.label())
		}
	}
	press(shortcutKey{Key: "tab", Control: true}, a.tabs[0])
	press(shortcutKey{Key: "tab", Control: true, Shift: true}, settings)
	for _, key := range []string{"PageUp", "PageDown", "9"} {
		if a.handleShortcut(fego.Event{Kind: fego.KeyDown, Key: key, Control: key != "9"}) {
			t.Fatalf("unbound key %s was intercepted", key)
		}
	}

	numbered := numberedTabBindings()
	for i, b := range numbered {
		press(b.defaultKey(), a.tabs[i])
	}
	moveTab(a.tabs, settings, a.tabs[0], false)
	press(numbered[0].defaultKey(), settings)
	a.tabs = a.tabs[:2]
	press(numbered[8].defaultKey(), settings)

	custom := shortcutKey{Key: "u", Control: true, Alt: true}
	a.cfg.Shortcuts = map[string]shortcutKey{"tab-2": custom, "previous": numbered[0].defaultKey()}
	press(custom, a.tabs[1])
	press(numbered[0].defaultKey(), settings)
	if got := a.cfg.shortcutConflict("next", custom); got != "切换到第2个标签页" {
		t.Fatalf("numbered shortcut conflict reported as %q", got)
	}
	advance := shortcutKey{Key: "tab", Control: true}
	a.cfg.Shortcuts["tab-2"] = advance
	press(advance, a.tabs[1])
	press(advance, a.tabs[1])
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
