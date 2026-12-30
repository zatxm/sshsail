package app

import (
	"fmt"
	"slices"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const (
	notebookColorAutomatic = 5
	notebookColorRGB       = 1 << 24
)

var notebookThemeColors = [...]uint32{
	0xFFFFFF, 0x000000, 0xEEECE1, 0x1F497D, 0x4F81BD, 0xC0504D, 0x9BBB59, 0x8064A2, 0x4BACC6, 0xF79646,
}

var notebookShadeColors = [...]uint32{
	0xF2F2F2, 0x7F7F7F, 0xDDD9C3, 0xC6D9F0, 0xDBE5F1, 0xF2DCDB, 0xEBF1DE, 0xE5E0EC, 0xDBEEF3, 0xFDEADA,
	0xD8D8D8, 0x595959, 0xC4BD97, 0x8DB3E2, 0xB8CCE4, 0xE5B9B7, 0xD7E3BC, 0xCCC1D9, 0xB7DDE8, 0xFBD5B5,
	0xBFBFBF, 0x3F3F3F, 0x938953, 0x548DD4, 0x95B3D7, 0xD99694, 0xC3D69B, 0xB2A2C7, 0x92CDDC, 0xFAC090,
	0xA5A5A5, 0x262626, 0x494429, 0x17365D, 0x366092, 0x953734, 0x76923C, 0x5F497A, 0x31859B, 0xE36C09,
	0x7F7F7F, 0x0C0C0C, 0x1D1B10, 0x0F243E, 0x244061, 0x632423, 0x4F6228, 0x3F3151, 0x215968, 0x974806,
}

var notebookStandardColors = [...]uint32{
	0xC00000, 0xFF0000, 0xFFC000, 0xFFFF00, 0x92D050, 0x00B050, 0x00B0F0, 0x0070C0, 0x002060, 0x7030A0,
}

var notebookPageColors = [...]uint32{
	0xE8F1F8, 0xEAF6F3, 0xEEF7EE, 0xFAEEEE,
	0xEEF0F9, 0xEDF7F9, 0xEFF7E8, 0xFBF1F4,
	0xF1EEF8, 0xF3F5F7, 0xF2F6E7, 0xF7EFE7,
	0xF8EFF6, 0xFAEEF4, 0xFCF7E7, 0xFCF2E7,
}

func validNotebookPageColor(color uint32) bool {
	return color == 0 || slices.Contains(notebookPageColors[:], color)
}

func (c *notebookCanvas) paperColor() ui.Color {
	if color := c.page.Color; color != 0 {
		return ui.RGB(uint8(color>>16), uint8(color>>8), uint8(color))
	}
	return ui.Light.Background
}

func (c *notebookCanvas) paintPageColor() {
	color := c.paperColor()
	c.layer.Background(color)
	c.paper.Background(color)
	if c.pageArea != nil {
		area := color
		if c.page.Color == 0 {
			area = ui.Color{}
		}
		c.pageArea.Background(area)
	}
	for w := range c.visibleWidgets {
		if w.frame != nil {
			w.frame.Background(color)
		}
		if w.richText != nil && !w.code {
			if w.textSurfaceBody != w.editor {
				w.textSurfaceBody.Background(color).Border(color)
			}
			w.richText.Refresh()
		}
	}
}

func (c *notebookCanvas) openPageColors(anchor *ui.Element) {
	a := c.host
	choose := func(color uint32) {
		c.closePopup()
		if c.page.Color != color {
			c.page.Color = color
			c.paintPageColor()
			c.changed()
		}
	}
	var colors []*ui.Element
	for _, value := range notebookPageColors {
		label := fmt.Sprintf("#%06X", value)
		dot := ui.Canvas(19, 19, func(p *ui.Painter) {
			theme := p.Theme()
			p.Circle(9.5, 9.5, 9, theme.InputBorder)
			p.Circle(9.5, 9.5, 8, ui.RGB(uint8(value>>16), uint8(value>>8), uint8(value)))
			if c.page.Color == value {
				p.Circle(9.5, 9.5, 3, ui.Light.Muted)
			}
		})
		colors = append(colors, ui.Box(dot).Center().Height(26).Label(label).Tooltip(label).
			OnClick(func() { choose(value) }))
	}
	reset := ui.Box(ui.Text(a.tr("无颜色"))).Height(28).Padding(4, 6).Label(a.tr("无颜色")).
		OnClick(func() { choose(0) })
	card := ui.Card(ui.Column(ui.Grid(4, colors...).Gap(2).FillWidth(), ui.Separator(), reset).Gap(5).Fill()).
		Padding(8).Clip()
	c.openPopup(notebookPopup{anchor: anchor, card: card, width: 155, height: 164})
}

func validNotebookTextColor(color uint32) bool {
	return color <= notebookColorAutomatic || color >= notebookColorRGB && color < 2*notebookColorRGB
}

type notebookPopup struct {
	anchor, card  *ui.Element
	bounds        ui.Rect
	width, height float32
	pointerMove   func(x, y float32)
}

func (c *notebookCanvas) colorButton() *ui.Element {
	var button *ui.Element
	icon := ui.Canvas(25, 22, func(p *ui.Painter) {
		theme := p.Theme()
		p.Label("A", 3, -1, 17, theme.Text, false)
		p.RoundRect(ui.Rect{X: 1, Y: 16, W: 15, H: 5}, 2, theme.Muted)
		p.RoundRect(ui.Rect{X: 2, Y: 17, W: 13, H: 3}, 1, noteFormatColor(c.formatStyle.Color))
		p.Line(18, 9, 21, 12, 1, theme.Muted)
		p.Line(21, 12, 24, 9, 1, theme.Muted)
	})
	button = ui.Box(icon).Center().Radius(7).Size(34, 30).
		Label(c.host.tr("文字颜色")).Tooltip(c.host.tr("文字颜色")).OnClick(func() {
		if c.popup != nil {
			c.closePopup()
			return
		}
		c.openColors(button)
	})
	return button
}

func (c *notebookCanvas) openColors(anchor *ui.Element) {
	if c.popupSlot == nil {
		return
	}
	a := c.host
	at := c.caret
	current := c.formatStyle.Color
	choose := func(value uint32) {
		c.closePopup()
		c.applyFormat(at, func(s notebookTextStyle) notebookTextStyle {
			s.Color = value
			return s
		})
		if at.start != at.end {
			for w := range c.visibleWidgets {
				if w.id == at.item && w.accessID != 0 && w.editor != nil && w.editor.Text() == at.text {
					a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: w.accessID, Action: "focus"})
					if w.editor.ContainsFocus() {
						c.flowSelect(at.start+at.end-at.offset, at.offset)
					}
					break
				}
			}
		}
	}
	selected := false
	grid := func(values []uint32) *ui.Element {
		children := make([]*ui.Element, 0, len(values))
		for _, rgb := range values {
			value := notebookColorRGB | rgb
			label := fmt.Sprintf("#%06X", rgb)
			active := !selected && value == current
			selected = selected || active
			dot := ui.Canvas(20, 20, func(p *ui.Painter) {
				r, theme := p.Bounds(), p.Theme()
				cx, cy := r.W/2, r.H/2
				radius := min(float32(9), cx, cy)
				p.Circle(cx, cy, radius, theme.InputBorder)
				p.Circle(cx, cy, max(0, radius-.8), noteFormatColor(value))
				if active {
					p.Circle(cx, cy, radius+1, theme.Accent)
					p.Circle(cx, cy, max(0, radius-1), theme.Surface)
					p.Circle(cx, cy, max(0, radius-2.2), noteFormatColor(value))
				}
			})
			children = append(children, ui.Box(dot).Height(23).Center().Radius(6).Label(label).Tooltip(label).OnClick(func() { choose(value) }))
		}
		return ui.Grid(10, children...).Gap(2).FillWidth()
	}
	auto := ui.Box(ui.Row(ui.Canvas(20, 20, func(p *ui.Painter) {
		theme := p.Theme()
		p.Circle(10, 10, 9, theme.InputBorder)
		p.Circle(10, 10, 7.5, ui.Light.Text)
	}), ui.Text(a.tr("自动")).Grow(1)).Gap(8).FillWidth()).
		Label(a.tr("自动")).Height(30).Padding(3, 3).Radius(6).FillWidth().
		OnClick(func() {
			value := uint32(0)
			if b := c.formatTarget(at); b != nil && b.Color != 0 {
				value = notebookColorAutomatic
			}
			choose(value)
		})
	if current == 0 || current == notebookColorAutomatic {
		auto.Background(a.cfg.colorTheme().Raised)
	}
	content := ui.Column(auto, ui.Separator(), grid(notebookThemeColors[:]), ui.Separator(),
		grid(notebookShadeColors[:]), ui.Separator(), ui.Text(a.tr("标准颜色")).FontSize(12).Bold(),
		grid(notebookStandardColors[:])).Gap(5).Padding(2).FillWidth()
	card := ui.Card(ui.ScrollView(content).Fill()).Padding(7).Radius(8).Clip()
	c.openPopup(notebookPopup{anchor: anchor, card: card, width: 310, height: 268})
}

func (c *notebookCanvas) openPopup(p notebookPopup) {
	c.popup = &p
	c.popupSlot.Children(p.card).Hidden(false)
	c.layoutPopup()
}

func (c *notebookCanvas) layoutPopup() {
	p := c.popup
	if p == nil {
		return
	}
	area, anchor := c.popupArea.Bounds(), p.anchor.Bounds()
	if area.W <= 0 || area.H <= 0 || anchor.H <= 0 {
		c.closePopup()
		return
	}
	width, height := min(p.width, max(0, area.W-8)), min(p.height, max(0, area.H-8))
	x := max(4, min(anchor.X-area.X, area.W-width-4))
	y := anchor.Y + anchor.H - area.Y + 4
	if y+height > area.H-4 {
		y = max(4, min(anchor.Y-area.Y-height-4, area.H-height-4))
	}
	bounds := ui.Rect{X: x, Y: y, W: width, H: height}
	if bounds != p.bounds {
		p.bounds = bounds
		c.popupSlot.Size(x+width, y+height).Padding(y, 0, 0, x)
		p.card.Size(width, height)
	}
}

func (c *notebookCanvas) closePopup() {
	if c.popup != nil {
		c.popup = nil
		c.popupSlot.Children().Hidden(true)
	}
}

func (c *notebookCanvas) popupEvent(e fego.Event) bool {
	p := c.popup
	if p == nil {
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerUp, fego.PointerMove, fego.Scroll:
		x, y := e.X/c.scale(), e.Y/c.scale()
		if !tabElementHit(p.card, x, y) {
			if e.Kind == fego.PointerDown && !tabElementHit(p.anchor, x, y) {
				c.closePopup()
			}
			return false
		}
		if e.Kind == fego.PointerMove && p.pointerMove != nil {
			p.pointerMove(x, y)
		}
	case fego.KeyDown:
		if e.Key == "Escape" {
			c.closePopup()
			return true
		}
	case fego.KeyUp, fego.AccessAction:
	case fego.PointerCancel, fego.Focus:
		if e.Kind == fego.PointerCancel || !e.Focused {
			c.closePopup()
		}
		return false
	default:
		return false
	}
	c.host.view.Event(e)
	return true
}
