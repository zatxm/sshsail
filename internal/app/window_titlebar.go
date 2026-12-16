package app

import (
	"image"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const (
	titleBarHeight   = 34
	titleButtonWidth = 38
)

func (a *workspace) windowTitleBar() *ui.Element {
	button := func(icon, label string, action func()) *ui.Element {
		return sizedIconButton(icon, a.tr(label), 17, action).Size(titleButtonWidth, titleBarHeight)
	}
	row := ui.Row(ui.Box(ui.Image(a.logo).Size(20, 20)).Width(37).Center(), ui.Box().Grow(1),
		button("minimize", "最小化", a.titleMinimize),
		button("maximize", "最大化或还原", func() { a.maximize(2) }),
		button("close", "关闭", a.w.Close),
	).Height(titleBarHeight).FillWidth().Gap(0).AlignItems(ui.Center)
	return ui.Column(row, ui.Separator()).Gap(0).FillWidth()
}

func (a *workspace) handleTitlePointer(e fego.Event) bool {
	if a.titleMove == nil || e.Kind != fego.PointerMove && (e.Kind != fego.PointerDown || e.Button != 1) {
		return false
	}
	width, height, scale := a.w.Size()
	point := image.Pt(int(e.X), int(e.Y))
	cursor := ""
	if !a.lastWindow.Maximized {
		if direction, edgeCursor := titleResizeEdge(point, image.Pt(width, height), max(4, int(5*scale))); edgeCursor != "" {
			cursor = edgeCursor
			if e.Kind == fego.PointerDown {
				a.titleLastClick = time.Time{}
				a.titleMove(point.X, point.Y, direction)
				return true
			}
		}
	}
	if e.Kind == fego.PointerMove {
		if cursor != a.titleResizeCursor {
			a.titleResizeCursor = cursor
			a.w.SetCursor(cursor)
		}
		return cursor != ""
	}
	if !a.isLocked() {
		scale = a.contentScale()
	}
	if e.Y < 0 || e.Y >= titleBarHeight*scale || e.X >= float32(width)-3*titleButtonWidth*scale {
		return false
	}
	now := time.Now()
	if now.Sub(a.titleLastClick) <= 350*time.Millisecond && point.In(image.Rect(-5, -5, 6, 6).Add(a.titleClick)) {
		a.titleLastClick = time.Time{}
		a.maximize(2)
		return true
	}
	a.titleLastClick, a.titleClick = now, point
	a.titleMove(point.X, point.Y, 8) // EWMH move
	return true
}

func titleResizeEdge(point, size image.Point, border int) (int, string) {
	left, right := point.X < border, point.X >= size.X-border
	top, bottom := point.Y < border, point.Y >= size.Y-border
	switch {
	case top && left:
		return 0, "nwse-resize"
	case top && right:
		return 2, "nesw-resize"
	case bottom && right:
		return 4, "nwse-resize"
	case bottom && left:
		return 6, "nesw-resize"
	case top:
		return 1, "ns-resize"
	case right:
		return 3, "ew-resize"
	case bottom:
		return 5, "ns-resize"
	case left:
		return 7, "ew-resize"
	default:
		return 0, ""
	}
}
