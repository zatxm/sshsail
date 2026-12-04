package main

import (
	"runtime"
	"slices"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type tabStripItem struct {
	tab                   *tab
	row, label, close     *ui.Element
	beforeMark, afterMark *ui.Element
}

type tabDragState struct {
	source   *tab
	x, y     float32
	dragging bool
	mark     *ui.Element
}

func tabElementHit(element *ui.Element, x, y float32) bool {
	r := element.Bounds()
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

func (a *workspace) tabStripHit(x, y float32) *tabStripItem {
	for i := range a.tabStrip {
		item := &a.tabStrip[i]
		if tabElementHit(item.row, x, y) {
			return item
		}
	}
	return nil
}

func (a *workspace) markTabDrop(mark *ui.Element) {
	if a.tabDrag.mark == mark {
		return
	}
	if a.tabDrag.mark != nil {
		a.tabDrag.mark.Background(ui.Color{})
	}
	a.tabDrag.mark = mark
	if mark != nil {
		mark.Background(a.cfg.colorTheme().Accent)
	}
}

func (a *workspace) cancelTabDrag() {
	if a.tabDrag.dragging {
		a.markTabDrop(nil)
		a.restoreUICursor()
	}
	a.tabDrag = tabDragState{}
}

func (a *workspace) handleTabPointer(e fego.Event) bool {
	d := &a.tabDrag
	if a.doc.OverlayOpen() || e.Kind == fego.PointerCancel || e.Kind == fego.Focus && !e.Focused {
		a.cancelTabDrag()
		return false
	}
	if e.Kind == fego.KeyDown && e.Key == "Escape" && d.dragging {
		a.cancelTabDrag()
		return true
	}
	contextClick := e.Button == 3 || runtime.GOOS == "darwin" && e.Button == 1 && e.Control
	switch e.Kind {
	case fego.PointerDown, fego.PointerUp:
		if e.Button != 1 && !contextClick {
			return false
		}
	case fego.PointerMove, fego.Scroll:
		if d.source == nil {
			return false
		}
	default:
		return false
	}

	if a.tabEdit != nil || len(a.tabStrip) == 0 || a.page == "" && a.active != nil && a.active.remote != nil && a.hideBars {
		return false
	}
	_, _, scale := a.w.Size()
	if scale <= 0 {
		scale = 1
	}
	x, y := e.X/scale, e.Y/scale

	if contextClick && (e.Kind == fego.PointerDown || e.Kind == fego.PointerUp) {
		item := a.tabStripHit(x, y)
		if item == nil {
			return false
		}
		if e.Kind == fego.PointerUp {
			a.cancelTabDrag()
			a.lastTitleTab = nil
			a.setTextCursor(false)
			a.doc.ContextMenu(a.bar, x, y, a.tabMenu(item.tab)...)
		}
		return true
	}

	switch e.Kind {
	case fego.PointerDown:
		item := a.tabStripHit(x, y)
		if item == nil || tabElementHit(item.close, x, y) {
			return false
		}
		*d = tabDragState{source: item.tab, x: x, y: y}
	case fego.PointerMove:
		if !d.dragging {
			dx, dy := x-d.x, y-d.y
			if len(a.tabs) <= 1 || dx*dx+dy*dy < 36 {
				return false
			}
			d.dragging = true
			a.lastTitleTab = nil
			a.view.Event(fego.Event{Kind: fego.PointerCancel})
			a.w.SetCursor("move")
		}
		item := a.tabStripHit(x, y)
		if item == nil {
			a.markTabDrop(nil)
		} else {
			mark := item.beforeMark
			if tabDropAfter(item, x) {
				mark = item.afterMark
			}
			a.markTabDrop(mark)
		}
		return true
	case fego.Scroll:
		if d.dragging && len(a.tabStrip) < len(a.tabs) && tabElementHit(a.bar, x, y) {
			step := sign(e.DX)
			if step == 0 {
				step = sign(e.DY)
			}
			if start := min(len(a.tabs)-len(a.tabStrip), max(0, a.tabStripStart+step)); start != a.tabStripStart {
				a.tabStripStart = start
				a.refreshTabs()
			}
			return true
		}
	case fego.PointerUp:
		if d.source == nil {
			return false
		}
		source, dragging := d.source, d.dragging
		item := a.tabStripHit(x, y)
		a.cancelTabDrag()
		if dragging {
			if item != nil && moveTab(a.tabs, source, item.tab, tabDropAfter(item, x)) {
				a.refreshTabs()
			}
			a.view.Event(fego.Event{Kind: fego.PointerMove, X: e.X, Y: e.Y})
			return true
		}
		if item != nil && item.tab == source && source == a.active && a.page == "" &&
			source == a.lastTitleTab && time.Since(a.lastTitleClick) <= 450*time.Millisecond &&
			tabElementHit(item.label, x, y) {
			a.lastTitleTab = nil
			a.beginTitleEdit(source)
			return true
		}
	}
	return false
}

func tabDropAfter(item *tabStripItem, x float32) bool {
	b := item.row.Bounds()
	return x >= b.X+b.W/2
}

func moveTab(tabs []*tab, source, target *tab, after bool) bool {
	from, to := slices.Index(tabs, source), slices.Index(tabs, target)
	if from < 0 || to < 0 || from == to {
		return false
	}
	if after {
		to++
	}
	if from < to {
		to--
	}
	switch {
	case from < to:
		copy(tabs[from:to], tabs[from+1:to+1])
	case from > to:
		copy(tabs[to+1:from+1], tabs[to:from])
	default:
		return false
	}
	tabs[to] = source
	return true
}
