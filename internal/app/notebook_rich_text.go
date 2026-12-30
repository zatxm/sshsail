package app

import (
	"image"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
)

type notebookTextRun struct {
	text                    string
	lines                   []string
	emoji                   image.Image
	x, y, w, height         float32
	size                    float32
	ink                     ui.Color
	bold, italic, underline bool
	strikethrough           bool
	token                   rune
	kind                    string
	checked                 bool
}

type notebookFlowLine struct {
	start, end  int
	y, h, width float32
}

type notebookFlowLayout struct {
	caret                 notebookCaret
	preedit               string
	width, scale, height  float32
	left, top, lineHeight float32
	revision              uint64
	italic                bool
	runs                  []notebookTextRun
	lines                 []notebookFlowLine
	x                     []float32
	images                map[rune]image.Image
}

func noteFormatColor(color uint32) ui.Color {
	if color >= notebookColorRGB {
		return ui.RGB(uint8(color>>16), uint8(color>>8), uint8(color))
	}
	if color == notebookColorAutomatic {
		return ui.Light.Text
	}
	if color == 1 {
		return ui.RGB(18, 91, 170)
	}
	return noteBlockColor(int(color))
}

func (c *notebookCanvas) drawsTextFlow(w *notebookWidget) bool {
	return w.code || w.formatted || w.lineSpacing != 0 || c.page.Color != 0 ||
		(w.borderless || darkColor(c.host.cfg.colorTheme().Background)) && w.editor.ContainsFocus()
}

// The block clips the native focus ring to its rectangular bounds. Restore
// just the paper outside the rounded frame without repainting text or the caret.
func paintNoteCorners(p *ui.Painter, paper ui.Color) {
	r := p.Bounds()
	const radius = notebookBlockRadius
	const control = radius * (1 - 0.55228475) // quarter-circle cubic
	var corner ui.Path
	draw := func(x, y, dx, dy float32) {
		corner.Reset()
		corner.MoveTo(x-dx, y-dy)
		corner.LineTo(x+radius*dx, y-dy)
		corner.LineTo(x+radius*dx, y)
		corner.CubicTo(x+control*dx, y, x, y+control*dy, x, y+radius*dy)
		corner.LineTo(x-dx, y+radius*dy)
		corner.Close()
		p.FillPath(&corner, paper)
	}
	draw(0, 0, 1, 1)
	draw(r.W, 0, -1, 1)
	draw(0, r.H, 1, -1)
	draw(r.W, r.H, -1, -1)
}

func (c *notebookCanvas) styledTextSurface(w *notebookWidget, body *ui.Element, base float32, background ui.Color) *ui.Element {
	var surface *ui.Element
	w.richText = ui.Canvas(1, 1, func(p *ui.Painter) {
		if !w.code && !w.borderless && w.editor.ContainsFocus() {
			paintNoteCorners(p, c.paperColor())
		}
		if !c.drawsTextFlow(w) {
			if w.plainLine && strings.TrimSpace(w.editor.Text()) == "" {
				p.Rect(p.Bounds(), c.paperColor())
			}
			w.previewHeight = 0
			w.flow.runs, w.flow.lines, w.flow.x, w.flow.images = nil, nil, nil, nil
			w.flow.italic = false
			return
		}
		if w.code {
			p.UseMonospace()
		}
		f := &w.flow
		r := p.Bounds()
		leading := max(0, w.editor.Bounds().X-surface.Bounds().X)
		f.left, f.top, f.lineHeight = leading+12, 10, base+4
		width, scale := max(1, r.W-leading-27), c.scale()
		if len(f.lines) == 0 || f.width != width || f.scale != scale || f.revision != w.styleRevision {
			if b := c.block(w.id); b != nil {
				c.layoutStyledText(p, f, *b, base, width, scale, max(1, float32(w.lineSpacing)/100))
			}
			f.width, f.scale, f.revision = width, scale, w.styleRevision
			w.italicBounds = ui.Rect{}
		}
		w.previewHeight = f.height + 20
		if w.code {
			f.paintCodeGutter(p, r, base, background, c.paperColor())
		} else {
			inset, radius := float32(1), float32(notebookBlockRadius-1)
			if w.borderless {
				inset, radius = 0, 0
			}
			p.RoundRect(ui.Rect{X: leading + inset, Y: inset, W: max(0, r.W-leading-2*inset), H: max(0, r.H-2*inset)}, radius, c.paperColor())
		}
		if w.editor.Text() == "" && f.preedit == "" {
			label := ""
			switch block := c.block(w.id); {
			case w.code:
				label = "输入代码"
			case block != nil && block.Kind == "task":
				label = "输入任务"
			case c.compact && !w.borderless:
				label = "输入笔记内容"
			}
			if label != "" {
				p.Label(c.host.tr(label), f.left, f.top, base, ui.Light.Muted, false)
			}
		}
		f.paint(p, w.editor.ContainsFocus(), r, c.host.tr("附件"))
	}).Fill()
	w.textSurface = ui.Stack(body, w.richText).Fill()
	w.textSurfaceBody = body
	surface = w.textSurface
	return surface
}

func (c *notebookCanvas) fitItalicRuns(w *notebookWidget) {
	f := &w.flow
	if !w.formatted || !f.italic {
		if w.italicLayer != nil {
			w.textSurface.Children(w.textSurfaceBody, w.richText)
			w.italicLayer = nil
		}
		return
	}
	view, r := c.layer.Bounds(), w.richText.Bounds()
	left, top := max(0, view.X-r.X), max(0, view.Y-r.Y)
	right, bottom := min(r.W, view.X+view.W-r.X), min(r.H, view.Y+view.H-r.Y)
	visible := ui.Rect{X: left, Y: top, W: right - left, H: bottom - top}
	if visible == w.italicBounds {
		return
	}
	w.italicBounds = visible
	if w.italicLayer == nil {
		w.italicLayer = ui.Stack().Fill().Clip()
		w.textSurface.Append(w.italicLayer)
	}
	var children []*ui.Element
	for _, run := range f.runs {
		x, y := f.left+run.x, f.top+run.y
		width := run.w + max(4, run.size*.25)
		if !run.italic || x+width <= left || x >= right || y+run.height <= top || y >= bottom {
			continue
		}
		label := ui.RichText(ui.Span{Text: run.text, Color: run.ink, Bold: run.bold, Italic: true}).FontSize(run.size).Fill()
		children = append(children, ui.Box(label).Size(x+width, y+run.height).Padding(y, 0, 0, x))
	}
	w.italicLayer.Children(children...)
}

func (c *notebookCanvas) layoutStyledText(p *ui.Painter, f *notebookFlowLayout, b notebookBlock, base, width, scale, spacing float32) {
	type glyphStyle struct {
		rune
		size float32
		bold bool
	}
	measured := make(map[glyphStyle]float32)
	advance := func(r rune, size float32, bold bool) float32 {
		key := glyphStyle{r, size, bold}
		if width, ok := measured[key]; ok {
			return width
		}
		width, _ := p.Measure(string(r), size*scale, bold)
		width /= scale
		measured[key] = width
		return width
	}
	objects := make(map[rune]*notebookBlock, len(b.Objects))
	for i := range b.Objects {
		objects[b.Objects[i].Token] = &b.Objects[i].Block
	}
	listLabels := b.listLabels()
	for token := range f.images {
		if !strings.ContainsRune(b.Text, token) {
			delete(f.images, token)
		}
	}
	clear(f.runs)
	f.italic = false
	f.runs, f.lines, f.x = f.runs[:0], f.lines[:0], f.x[:0]
	var x, y, indent float32
	firstRun, firstRune, index, offset := 0, 0, 0, 0
	lineHeight, textLineHeight := base+4, base+4
	newLine := func(next int) {
		for i := firstRun; i < len(f.runs); i++ {
			run := &f.runs[i]
			run.y = y + lineHeight - run.height
			if (run.kind == "task" || run.kind == notebookListMarker) && i+1 < len(f.runs) && f.runs[i+1].kind == "" {
				run.y += (run.height - f.runs[i+1].height) / 2
			}
		}
		f.lines = append(f.lines, notebookFlowLine{firstRune, index, y, lineHeight, x})
		y += lineHeight + textLineHeight*(spacing-1)
		x, lineHeight, textLineHeight, firstRun, firstRune = indent, base+4, base+4, len(f.runs), next
	}
	for span := range b.textStyles {
		end := offset
		for range span.End - span.Start {
			_, bytes := utf8.DecodeRuneInString(b.Text[end:])
			end += bytes
		}
		spanOffset := offset
		text := b.Text[spanOffset:end]
		offset = end
		size := base
		if span.Size != 0 {
			size = max(8, float32(span.Size)*c.zoom)
		}
		bold := span.Bold || !span.Normal && (b.Bold || b.Kind == "heading")
		ink := noteBlockColor(b.Color)
		if span.Color != 0 {
			ink = noteFormatColor(span.Color)
		} else if b.Kind == "code" {
			ink = notebookCodeInk
		}
		_, textHeight := p.Measure("Ag", size*scale, bold)
		textHeight = max(size+3, textHeight/scale+2)
		start, pieceX := 0, x
		emit := func(end int) {
			if end > start {
				f.italic = f.italic || span.Italic
				piece := text[start:end]
				if b.Kind == "code" {
					piece = strings.ReplaceAll(piece, "\t", "    ")
				}
				f.runs = append(f.runs, notebookTextRun{text: piece, x: pieceX, w: x - pieceX,
					size: size, height: textHeight, ink: ink, bold: bold, italic: span.Italic, underline: span.Underline,
					strikethrough: span.Strikethrough})
			}
		}
		for i, r := range text {
			if r == '\n' {
				emit(i)
				f.x = append(f.x, x)
				indent = 0
				newLine(index + 1)
				index++
				start, pieceX = i+1, 0
				continue
			}
			if object := objects[r]; object != nil {
				emit(i)
				run := c.objectRun(p, r, *object, listLabels[r], size, textHeight, width, scale)
				nextWidth := float32(0)
				if run.kind == "task" {
					next, _ := utf8.DecodeRuneInString(b.Text[spanOffset+i+utf8.RuneLen(r):])
					if next != utf8.RuneError && next != '\n' && !notebookObjectRune(next) {
						style := noteStyleAt(b, index+1)
						nextSize := base
						if style.Size != 0 {
							nextSize = max(8, float32(style.Size)*c.zoom)
						}
						nextWidth = advance(next, nextSize, style.Bold || !style.Normal && (b.Bold || b.Kind == "heading"))
					}
				}
				if x > indent && x+run.w+nextWidth > width {
					newLine(index)
				}
				if run.kind == notebookListMarker && (spanOffset+i == 0 || b.Text[spanOffset+i-1] == '\n') {
					indent = run.w
				}
				run.x = x
				f.runs = append(f.runs, run)
				f.x = append(f.x, x)
				x += run.w
				index++
				lineHeight = max(lineHeight, run.height)
				start, pieceX = i+utf8.RuneLen(r), x
				continue
			}
			if b.Kind != "code" && isNotebookEmoji(r) {
				if glyph := c.emojiGlyph(r); glyph != nil {
					emit(i)
					dx := size + 2
					if x > indent && x+dx > width {
						newLine(index)
					}
					f.runs = append(f.runs, notebookTextRun{emoji: glyph, x: x, w: dx, size: size, height: textHeight,
						ink: ink, underline: span.Underline, strikethrough: span.Strikethrough})
					f.x = append(f.x, x)
					x += dx
					index++
					lineHeight = max(lineHeight, textHeight)
					textLineHeight = max(textLineHeight, textHeight)
					start, pieceX = i+utf8.RuneLen(r), x
					continue
				}
			}
			dx := advance(r, size, bold)
			if b.Kind == "code" && r == '\t' {
				dx = 4 * advance(' ', size, bold)
			}
			if x > indent && x+dx > width {
				emit(i)
				newLine(index)
				start, pieceX = i, x
			}
			f.x = append(f.x, x)
			index++
			lineHeight = max(lineHeight, textHeight)
			textLineHeight = max(textLineHeight, textHeight)
			x += dx
		}
		emit(len(text))
	}
	f.x = append(f.x, x)
	newLine(index)
	last := f.lines[len(f.lines)-1]
	f.height = last.y + last.h
}

func (c *notebookCanvas) objectRun(p *ui.Painter, token rune, b notebookBlock, marker string, base, textHeight, width, scale float32) notebookTextRun {
	w, h := base+6, base+5
	run := notebookTextRun{text: marker, token: token, kind: b.Kind, checked: b.Checked, size: base}
	switch b.Kind {
	case "task":
		h = textHeight
	case notebookListMarker:
		label, _ := p.Measure(marker, base*scale, false)
		w, h = min(width, max(base*1.75, label/scale+8)), textHeight
	case "image":
		w = min(width, float32(b.Width)*c.zoom+4)
		h = 4 + float32(max(1, b.Height-24))*(w-4)/float32(b.Width)
	case "file", "cloud-file":
		label, _ := p.Measure(c.host.tr("附件"), base*scale, false)
		w = min(width, label/scale+24)
	case "link":
		label, _ := p.Measure(b.Text, base*scale, false)
		run.text, run.ink = b.Text, noteFormatColor(1)
		w, h = min(width, label/scale), textHeight
		if label/scale > width {
			run.lines = wrapNotebookLink(p, b.Text, width*scale, base*scale)
			h *= float32(len(run.lines))
		}
	}
	run.w, run.height = max(1, w), max(1, h)
	return run
}

func (f *notebookFlowLayout) paint(p *ui.Painter, focused bool, bounds ui.Rect, attachment string) {
	t := ui.Light
	start, end := f.caret.start, f.caret.end
	if focused && end > start {
		for _, line := range f.lines {
			a, b := max(start, line.start), min(end, line.end)
			if a < b {
				left, right := f.lineX(line, a), f.lineX(line, b)
				ink := t.Accent
				ink.A = 48
				p.Rect(ui.Rect{X: f.left + left, Y: f.top + line.y, W: right - left, H: line.h}, ink)
			}
		}
	}
	for _, run := range f.runs {
		x, y := f.left+run.x, f.top+run.y
		if y >= bounds.H {
			continue
		}
		switch run.kind {
		case notebookListMarker:
			p.Label(run.text, x, y, run.size, t.Text, false)
		case "image":
			r := ui.Rect{X: x, Y: y, W: max(1, run.w-4), H: max(1, run.height-4)}
			if img := f.images[run.token]; img != nil {
				p.Image(img, r)
			} else {
				p.RoundRect(r, 3, t.Raised)
			}
		case "task":
			box := ui.Rect{X: x + 1, Y: y + (run.height-run.size)/2, W: run.size, H: run.size}
			p.RoundRect(box, 3, t.InputBorder)
			box.X++
			box.Y++
			box.W -= 2
			box.H -= 2
			if run.checked {
				p.RoundRect(box, 2, t.Accent)
				p.Line(box.X+2, box.Y+box.H/2, box.X+box.W*.4, box.Y+box.H*.75, 1.3, t.AccentText)
				p.Line(box.X+box.W*.4, box.Y+box.H*.75, box.X+box.W-2, box.Y+2, 1.3, t.AccentText)
			} else {
				p.RoundRect(box, 2, t.Surface)
			}
		case "file", "cloud-file":
			p.RoundRect(ui.Rect{X: x, Y: y + 1, W: max(1, run.w-4), H: run.height - 2}, 5, t.Raised)
			p.Label(attachment, x+7, y+1, run.size, noteFormatColor(1), false)
		case "link":
			if len(run.lines) == 0 {
				paintNotebookLinkLine(p, run.text, x, y, run.size, run.height, run.w, run.ink)
			} else {
				height := run.height / float32(len(run.lines))
				for i, line := range run.lines {
					lineY := y + float32(i)*height
					if lineY >= bounds.H {
						break
					}
					width, _ := p.Measure(line, run.size*f.scale, false)
					paintNotebookLinkLine(p, line, x, lineY, run.size, height, min(run.w, width/f.scale), run.ink)
				}
			}
		default:
			if run.emoji != nil {
				bitmap := run.emoji.Bounds()
				w := run.size * float32(bitmap.Dx()) / float32(bitmap.Dy())
				p.Image(run.emoji, ui.Rect{X: x, Y: y + (run.height-run.size)/2, W: min(run.w, w), H: run.size})
			} else if !run.italic {
				p.Label(run.text, x, y, run.size, run.ink, run.bold)
			}
			if run.underline {
				lineY := y + run.height - max(2, run.size*.18)
				p.Line(x, lineY, x+run.w, lineY, max(1, run.size/16), run.ink)
			}
			if run.strikethrough {
				lineY := y + run.height*.58
				p.Line(x, lineY, x+run.w, lineY, max(1, run.size/16), run.ink)
			}
		}
	}
	if focused && start == end && len(f.lines) > 0 {
		r := f.caretRect(f.caret.offset)
		p.Rect(r, t.Accent)
		if f.preedit != "" {
			advance, _ := p.Measure(f.preedit, (f.lineHeight-4)*f.scale, false)
			p.Label(f.preedit, r.X+2, r.Y, f.lineHeight-4, t.Text, false)
			p.Line(r.X+2, r.Y+r.H, min(bounds.W, r.X+2+advance/f.scale), r.Y+r.H, 1, t.Muted)
		}
	}
}

func (f *notebookFlowLayout) lineX(line notebookFlowLine, at int) float32 {
	if at >= line.end {
		return line.width
	}
	return f.x[max(line.start, at)]
}

func (f *notebookFlowLayout) lineAt(pos int) int {
	return max(0, sort.Search(len(f.lines), func(i int) bool { return f.lines[i].start > pos })-1)
}

func (f *notebookFlowLayout) caretRect(pos int) ui.Rect {
	if len(f.lines) == 0 {
		return ui.Rect{}
	}
	line := f.lines[f.lineAt(pos)]
	return ui.Rect{
		X: f.left + f.lineX(line, pos), Y: f.top + line.y + line.h - f.lineHeight,
		W: 1, H: f.lineHeight,
	}
}

func (f *notebookFlowLayout) position(x, y float32) int {
	if len(f.lines) == 0 {
		return 0
	}
	line := sort.Search(len(f.lines), func(i int) bool { return f.top+f.lines[i].y+f.lines[i].h > y })
	return f.positionInLine(min(line, len(f.lines)-1), x)
}

func (f *notebookFlowLayout) positionInLine(row int, x float32) int {
	line := f.lines[row]
	return line.start + sort.Search(line.end-line.start, func(i int) bool {
		at := line.start + i
		return f.left+(f.x[at]+f.lineX(line, at+1))/2 >= x
	})
}

func (f *notebookFlowLayout) objectAt(x, y float32) (rune, ui.Rect) {
	for _, run := range f.runs {
		if run.token == 0 {
			continue
		}
		r := ui.Rect{X: f.left + run.x, Y: f.top + run.y, W: run.w, H: run.height}
		if x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H {
			return run.token, r
		}
	}
	return 0, ui.Rect{}
}
