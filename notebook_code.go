package main

import (
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

const notebookCodeGutter = 30

type notebookCodeLine struct {
	text, number string
}

func (c *notebookCanvas) codeSurface(w *notebookWidget, size float32, parent string, remove func()) *ui.Element {
	a := c.n.a
	background, bar := ui.RGB(231, 239, 249), ui.RGB(215, 228, 245)
	ink, numbers := ui.RGB(28, 53, 87), ui.RGB(65, 91, 125)
	w.editor.TextColor(ink)
	var more *ui.Element
	more = sizedIconButton("more", a.tr("更多"), 12, func() {
		c.openMenu(more, c.blockLineMenu(parent, w.id, []ui.MenuItem{
			{Label: a.tr("复制"), Action: func() { a.w.SetClipboard(w.editor.Text()) }},
			{Label: a.tr("删除"), Action: remove},
		}))
	}, &ui.Light).Size(22, 22)
	input := noteInlineInput(w.editor, ui.Box().Width(notebookCodeGutter), background)
	var source string
	var previousWidth, previousScale float32
	var lines []notebookCodeLine
	preview := ui.Canvas(1, 1, func(p *ui.Painter) {
		if w.editor.ContainsFocus() {
			w.previewHeight = 0
			return
		}
		r := p.Bounds()
		width := max(1, r.W-notebookCodeGutter-26)
		p.UseMonospace()
		scale := c.scale()
		fontSize := size * scale
		_, lineHeight := p.Measure("Ag", fontSize, false)
		lineHeight = max(size+2, lineHeight/scale+3)
		if value := w.editor.Text(); value != source || width != previousWidth || scale != previousScale {
			source, previousWidth, previousScale = value, width, scale
			clear(lines)
			lines = wrapNotebookCode(p, lines[:0], source, width*scale, fontSize)
		}
		w.previewHeight = 20 + float32(len(lines))*lineHeight
		p.Rect(r, background)
		p.Rect(ui.Rect{W: notebookCodeGutter, H: r.H}, bar)
		for i, line := range lines {
			y := 10 + float32(i)*lineHeight
			if y >= r.H {
				break
			}
			p.Label(line.number, 5, y, max(9, size-2), numbers, false)
			p.Label(line.text, notebookCodeGutter+12, y, size, ink, false)
		}
	}).Fill()
	editor := c.styledTextSurface(w, ui.Stack(input, preview).Fill(), size, background).Grow(1)
	return ui.Row(editor, more).Gap(0).AlignItems(ui.Start).Padding(0, 5, 0, 0).
		Background(background).Radius(6).Clip().Fill()
}

func wrapNotebookCode(p *ui.Painter, lines []notebookCodeLine, source string, width, fontSize float32) []notebookCodeLine {
	cell, _ := p.Measure("0", fontSize, false)
	row := 0
	for line := range strings.SplitSeq(source, "\n") {
		row++
		number := strconv.Itoa(row)
		line = strings.ReplaceAll(line, "\t", "    ")
		var x float32
		start := 0
		for i, r := range line {
			advance := cell
			if r > 127 {
				advance, _ = p.Measure(string(r), fontSize, false)
			}
			if i > start && x+advance > width {
				lines = append(lines, notebookCodeLine{line[start:i], number})
				start, number, x = i, "", 0
			}
			x += advance
		}
		lines = append(lines, notebookCodeLine{line[start:], number})
	}
	return lines
}
