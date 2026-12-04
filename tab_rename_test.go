package main

import (
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestLocalTitleOverride(t *testing.T) {
	a := &workspace{w: &fego.Window{}, bar: ui.Row()}
	local := &tab{title: "~"}
	term := &terminalTab{a: a, tab: local}
	local.term = term
	a.active = local
	a.tabs = []*tab{local}
	edit := func(text string) {
		field := ui.TextInput(text)
		a.tabEdit = &tabTitleEdit{tab: local, field: field, row: ui.Row(field), initial: local.displayTitle()}
	}
	edit("113")
	a.endTitleEdit(true)
	if local.displayTitle() != "113" {
		t.Fatal(local.displayTitle())
	}
	term.updateLocalTitle("/tmp", "sleep 1")
	if local.displayTitle() != "113" || a.tabDescription(local) != "113" {
		t.Fatal("foreground command replaced manual title")
	}
	edit("other")
	a.endTitleEdit(false)
	if local.displayTitle() != "113" {
		t.Fatal("cancel changed title")
	}
	edit("")
	a.endTitleEdit(true)
	if local.displayTitle() != "/tmp — sleep 1" {
		t.Fatal("lost latest automatic title", local.displayTitle())
	}
	edit(local.displayTitle())
	term.updateLocalTitle("/tmp", "")
	a.endTitleEdit(true)
	if local.displayTitle() != "/tmp" {
		t.Fatal("unchanged edit pinned an obsolete title")
	}
}
