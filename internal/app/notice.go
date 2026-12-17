package app

import (
	"image"
	"time"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
)

type noticeToast struct {
	layer, card, text *ui.Element
	cancel            func()
}

func (a *workspace) buildNotice() *ui.Element {
	n := &a.toast
	n.text = ui.WrappedText("").FontSize(13)
	n.card = ui.Card(n.text).Padding(8, 12).MaxWidth(440).Radius(8)
	n.layer = ui.Box(n.card).Padding(0, 14, 14, 0).Hidden(true)
	return n.layer
}

func (a *workspace) showNotice(message string, failed bool) {
	a.dismissNotice()
	if message == "" || a.toast.layer == nil {
		return
	}
	// Give hinted glyphs a little room at fractional display scales.
	color := a.cfg.colorTheme().Text
	if failed {
		color = a.cfg.colorTheme().Danger
	}
	a.toast.text.TextColor(color).Padding(0, min(16, float32(utf8.RuneCountInString(message)+2)), 0, 0).SetText(message)
	a.toast.layer.Hidden(false)
	if a.app != nil && a.w != nil {
		a.toast.cancel = a.w.After(4*time.Second, a.dismissNotice)
	}
}

func (a *workspace) dismissNotice() {
	n := &a.toast
	if n.cancel != nil {
		n.cancel()
		n.cancel = nil
	}
	if n.text != nil && n.text.Text() != "" {
		n.layer.Hidden(true)
		n.text.SetText("")
	}
}

func (n *noticeToast) bounds(scale float32) image.Rectangle {
	if n.text == nil || n.text.Text() == "" {
		return image.Rectangle{}
	}
	return remotePixelBounds(n.card.Bounds(), scale)
}
