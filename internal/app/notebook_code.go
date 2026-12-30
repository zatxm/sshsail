package app

import (
	"strconv"

	"github.com/zatxm/fego/v26/ui"
)

const notebookCodeGutter = 30

var notebookCodeInk = ui.RGB(28, 53, 87)

func (c *notebookCanvas) codeSurface(w *notebookWidget, size float32, parent string, remove func()) *ui.Element {
	a := c.host
	background := ui.RGB(231, 239, 249)
	w.editor.TextColor(notebookCodeInk)
	var more *ui.Element
	more = sizedIconButton("more", a.tr("更多"), 12, func() {
		c.openMenu(more, c.blockLineMenu(parent, w.id, []ui.MenuItem{
			{Label: a.tr("复制"), Action: func() { a.w.SetClipboard(w.editor.Text()) }},
			{Label: a.tr("删除"), Action: remove},
		}))
	}, &ui.Light).Size(22, 22)
	input := noteInlineInput(w.editor, ui.Box().Width(notebookCodeGutter), background)
	editor := c.styledTextSurface(w, input, size, background).Grow(1)
	return ui.Row(editor, more).Gap(0).AlignItems(ui.Start).Padding(0, 5, 0, 0).
		Background(background).Radius(6).Clip().Fill()
}

// A soft wrap continues the same line. Only a newline consumes a rune
// between the end of one visual line and the start of the next.
func (f *notebookFlowLayout) paintCodeGutter(p *ui.Painter, r ui.Rect, size float32, background, paper ui.Color) {
	// Cover the input group's focus ring behind the rounded left corners.
	p.Rect(ui.Rect{W: 6, H: r.H}, paper)
	p.RoundRect(ui.Rect{W: notebookCodeGutter + 6, H: r.H}, 6, ui.RGB(215, 228, 245))
	p.Rect(ui.Rect{X: notebookCodeGutter, W: max(0, r.W-notebookCodeGutter), H: r.H}, background)
	font := min(12, max(9, size-2))
	number := 0
	for i, line := range f.lines {
		if i > 0 && f.lines[i-1].end == line.start {
			continue
		}
		y := f.top + line.y
		if y >= r.H {
			break
		}
		number++
		label := strconv.Itoa(number)
		width, h := p.Measure(label, font*f.scale, false)
		p.Label(label, max(1, notebookCodeGutter-7-width/f.scale), y+(line.h-h/f.scale)/2, font, ui.RGB(65, 91, 125), false)
	}
}
