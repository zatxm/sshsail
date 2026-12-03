package main

import (
	"image"
	"strconv"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type appUpdateProgress struct {
	layer, card, title, bar, percent, close *ui.Element
	shown, pressed                          bool
}

func (a *workspace) buildAppUpdateProgress() *ui.Element {
	p := &a.update.progress
	p.title = ui.Text("").FontSize(14).Bold()
	p.percent = ui.Text("0%").Muted().FontSize(12).MinWidth(30)
	p.bar = ui.Progress(0).Width(144).Height(5).Grow(1)
	p.close = sizedIconButton("close", a.tr("关闭"), 14, p.hide).Size(24, 24)
	header := ui.Row(p.title, p.close).Justify(ui.SpaceBetween).Gap(10).FillWidth()
	track := ui.Row(p.bar, p.percent).Gap(8).FillWidth()
	p.card = ui.Card(header, track).Padding(8, 12).Radius(9).Gap(5)
	p.layer = ui.Box(p.card).Padding(0, 14, 14, 0).Hidden(true)
	return p.layer
}

func (p *appUpdateProgress) show(title, closeLabel string) {
	p.shown = true
	p.title.SetText(title)
	p.close.Label(closeLabel).Tooltip(closeLabel)
	p.bar.Label(title)
	p.set(0)
	p.layer.Hidden(false)
}

func (p *appUpdateProgress) set(percent int) {
	if p.shown {
		p.bar.SetValue(float64(percent) / 100)
		p.percent.SetText(strconv.Itoa(percent) + "%")
	}
}

func (p *appUpdateProgress) hide() {
	if p.shown {
		p.shown, p.pressed = false, false
		p.layer.Hidden(true)
	}
}

func (p *appUpdateProgress) bounds(scale float32) image.Rectangle {
	if !p.shown {
		return image.Rectangle{}
	}
	return remotePixelBounds(p.card.Bounds(), scale)
}

func (a *workspace) handleAppUpdateProgressPointer(event fego.Event) bool {
	p := &a.update.progress
	if !p.shown {
		return false
	}
	switch event.Kind {
	case fego.PointerDown, fego.PointerUp, fego.PointerMove, fego.PointerCancel, fego.Scroll:
	default:
		return false
	}
	if a.active != nil && a.page == "" && a.active.remote != nil && a.active.remote.buttons != 0 && !p.pressed {
		return false
	}
	_, _, scale := a.w.Size()
	if !p.pressed && !image.Pt(int(event.X), int(event.Y)).In(p.bounds(scale)) {
		return false
	}
	switch event.Kind {
	case fego.Scroll:
		return true
	case fego.PointerDown:
		p.pressed = event.Button == 1
	case fego.PointerUp, fego.PointerCancel:
		p.pressed = false
	}
	a.setTextCursor(false)
	a.view.Event(event)
	return true
}
