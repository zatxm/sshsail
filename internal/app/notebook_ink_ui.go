package app

import (
	"fmt"

	"github.com/zatxm/fego/v26/ui"
)

var notebookInkColors = [...]uint32{
	0xC42C3A, 0xFF9327, 0xFFCD31, 0xF6DF21,
	0x94CC27, 0x16813B, 0x6BD936, 0x43ACE1,
	0x2259AC, 0x8052BA, 0xE9629A, 0x874822,
	0x242424, 0x737373, 0xB7B7B7, 0xF3F3F3,
}

var notebookInkWidths = [...]float32{1, 2, 3, 4, 6, 9, 12, 16, 22}

func (c *notebookCanvas) toggleDrawing() {
	c.initDrawing()
	d := c.drawing
	if d.active {
		c.finishInk(false)
	}
	c.closePopup()
	d.mode = !d.mode
	if d.mode {
		if c.draft != nil {
			c.discardDraft()
		}
		c.caret, c.textDrag = notebookCaret{}, nil
		c.hideObjectTip()
		c.updateSelectionTools()
		if d.undoButton == nil {
			c.drawingTools.Children(c.drawingToolbar())
		}
	} else {
		c.host.setNotebookCursor("")
	}
	c.drawingTools.Hidden(!d.mode)
	if c.mobile != nil {
		c.formatBar.Hidden(d.mode)
	}
	c.refreshDrawingToolbar()
	c.layout()
}

func (c *notebookCanvas) drawingToolbar() *ui.Element {
	a, d := c.host, c.drawing
	button := func(icon, label string, click func()) *ui.Element {
		return sizedIconButton(icon, a.tr(label), 16, click).Size(28, 30)
	}
	for i, icon := range []string{"ink-pen", "ink-marker", "ink-eraser"} {
		tool := notebookInkTool(i)
		label := [...]string{"笔", "荧光笔", "橡皮擦"}[i]
		d.toolButtons[i] = button(icon, label, func() {
			d.tool = tool
			if tool != notebookEraser {
				d.brush = tool
			}
			c.refreshDrawingToolbar()
		})
	}
	swatch := ui.Canvas(19, 19, func(p *ui.Painter) {
		style := d.styles[d.brush]
		p.Circle(9.5, 9.5, 9, p.Theme().Muted)
		p.Circle(9.5, 9.5, 7.5, ui.RGB(uint8(style.color>>16), uint8(style.color>>8), uint8(style.color)))
	})
	d.colorButton = ui.Box(swatch).Size(28, 30).Center().Radius(7).Label(a.tr("绘图颜色")).Tooltip(a.tr("绘图颜色")).
		OnClick(c.openInkColors)
	d.widthButton = button("ink-width", "粗细", c.openInkWidths)
	d.undoButton = button("ink-undo", "撤销笔迹", func() { c.stepInk(false) })
	d.redoButton = button("ink-redo", "重做笔迹", func() { c.stepInk(true) })
	buttons := []*ui.Element{d.toolButtons[0], d.toolButtons[1], d.toolButtons[2],
		d.colorButton, d.widthButton, d.undoButton, d.redoButton}
	if c.mobile != nil {
		for _, button := range buttons {
			button.Size(1, 38).Grow(1)
		}
	}
	return ui.Row(buttons...).Gap(2).FillWidth()
}

func (c *notebookCanvas) refreshDrawingToolbar() {
	d := c.drawing
	if c.drawingToggle != nil {
		color := ui.Color{}
		if d.mode {
			color = c.host.cfg.colorTheme().Raised
		}
		c.drawingToggle.Background(color)
	}
	if d.undoButton == nil {
		return
	}
	for i, button := range d.toolButtons {
		color := ui.Color{}
		if notebookInkTool(i) == d.tool {
			color = c.host.cfg.colorTheme().Raised
		}
		button.Background(color)
	}
	erasing := d.tool == notebookEraser
	d.colorButton.Disabled(erasing).Refresh()
	d.widthButton.Disabled(erasing)
	d.undoButton.Disabled(len(d.undo) == 0)
	d.redoButton.Disabled(len(d.redo) == 0)
}

func (c *notebookCanvas) openInkColors() {
	a, d := c.host, c.drawing
	var dots []*ui.Element
	for _, value := range notebookInkColors {
		label := fmt.Sprintf("#%06X", value)
		color := ui.RGB(uint8(value>>16), uint8(value>>8), uint8(value))
		dot := ui.Canvas(22, 22, func(p *ui.Painter) {
			p.Circle(11, 11, 9, color)
			if value == d.styles[d.brush].color {
				p.Circle(11, 11, 11, p.Theme().Text)
				p.Circle(11, 11, 9.5, p.Theme().Surface)
				p.Circle(11, 11, 8, color)
			}
		})
		dots = append(dots, ui.Box(dot).Height(27).Center().Radius(5).Label(label).Tooltip(label).OnClick(func() {
			d.styles[d.brush].color = value
			c.closePopup()
			c.refreshDrawingToolbar()
		}))
	}
	title := ui.Text(a.tr("绘图颜色")).Bold()
	card := ui.Card(ui.Column(title, ui.Grid(4, dots...).Gap(2).FillWidth()).Fill().Gap(6)).
		Padding(8).Clip()
	c.openPopup(notebookPopup{anchor: d.colorButton, card: card, width: 148, height: 158})
}

func (c *notebookCanvas) openInkWidths() {
	a, d := c.host, c.drawing
	var rows []*ui.Element
	for _, width := range notebookInkWidths {
		label := a.trf("粗细 %g", width)
		line := ui.Canvas(1, 29, func(p *ui.Painter) {
			b, theme := p.Bounds(), p.Theme()
			ink := theme.Text
			if d.brush == notebookHighlighter {
				color := d.styles[d.brush].color
				ink = ui.RGBA(uint8(color>>16), uint8(color>>8), uint8(color), 96)
			}
			p.Rect(ui.Rect{X: 9, Y: (b.H - width) / 2, W: max(0, b.W-18), H: width}, ink)
		}).Fill()
		row := ui.Box(line).Height(31).FillWidth().Radius(4).Label(label).Tooltip(label).OnClick(func() {
			d.styles[d.brush].width = width
			c.closePopup()
		})
		if width == d.styles[d.brush].width {
			theme := a.cfg.colorTheme()
			row.Background(theme.Surface).Border(theme.Ring)
		}
		rows = append(rows, row)
	}
	card := ui.Card(ui.ScrollView(ui.Column(rows...).Gap(2).FillWidth()).Fill()).Padding(6).Clip()
	c.openPopup(notebookPopup{anchor: d.widthButton, card: card, width: 166, height: 318})
}
