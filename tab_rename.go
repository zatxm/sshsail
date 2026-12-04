package main

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type tabTitleEdit struct {
	tab        *tab
	field, row *ui.Element
	initial    string
}

func (t *tab) displayTitle() string {
	if t.customTitle != "" {
		return t.customTitle
	}
	return t.title
}

func (t *tab) canRename() bool { return t.term != nil || t.remote != nil }

func (a *workspace) endTitleEdit(save bool) {
	edit := a.tabEdit
	if edit == nil {
		return
	}
	if name := edit.field.Text(); save && name != edit.initial {
		edit.tab.customTitle = strings.TrimSpace(name)
	}
	a.tabEdit = nil
	a.refreshTabs()
}

func (a *workspace) titleHit(field *ui.Element, e fego.Event) bool {
	if field == nil {
		return false
	}
	_, _, scale := a.w.Size()
	if scale <= 0 {
		scale = 1
	}
	return tabElementHit(field, e.X/scale, e.Y/scale)
}

func (a *workspace) beginTitleEdit(t *tab) {
	if !t.canRename() || !slices.Contains(a.tabs, t) {
		return
	}
	if t != a.selectedTab() {
		a.selectTab(t)
	}
	title := t.displayTitle()
	field := ui.TextInput(title).Label(a.tr("设置名称")).Height(28).Grow(1)
	field.OnSubmit(func() { a.endTitleEdit(true) })
	row := ui.Row(field).Height(34).Padding(0, 6).Radius(7).Background(a.cfg.colorTheme().Raised)
	a.tabEdit = &tabTitleEdit{tab: t, field: field, row: row, initial: title}
	a.view.Event(fego.Event{Kind: fego.PointerCancel})
	a.refreshTabs()
	a.view.Event(fego.Event{Kind: fego.Paint})
	_, _, scale := a.w.Size()
	if scale <= 0 {
		scale = 1
	}
	bounds := field.Bounds()
	e := fego.Event{
		Kind: fego.PointerDown, Button: 1,
		X: (bounds.X + bounds.W/2) * scale,
		Y: (bounds.Y + bounds.H/2) * scale,
	}
	a.view.Event(e)
	e.Kind = fego.PointerUp
	a.view.Event(e)
	a.view.Event(fego.Event{Kind: fego.TextSelection, Start: 0, End: utf8.RuneCountInString(title)})
}

func (a *workspace) handleTitleEdit(e fego.Event) bool {
	edit := a.tabEdit
	if edit == nil {
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove:
		if !a.titleHit(edit.field, e) {
			a.endTitleEdit(true)
			if e.Kind == fego.PointerDown {
				a.view.Event(fego.Event{Kind: fego.Paint})
			}
			return false
		}
		a.view.Event(e)
		return true
	case fego.PointerUp:
		if !a.titleHit(edit.field, e) {
			a.endTitleEdit(true)
			return true
		}
	case fego.KeyDown:
		if e.Key == "Escape" {
			a.endTitleEdit(false)
			return true
		}
		if e.Key == "Tab" {
			a.endTitleEdit(true)
			return true
		}
		fallthrough
	case fego.KeyUp, fego.Text, fego.TextEdit, fego.TextSelection:
		a.view.Event(e)
		return true
	case fego.Focus:
		if !e.Focused {
			a.endTitleEdit(true)
		}
	}
	return false
}
