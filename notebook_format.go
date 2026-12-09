package main

import (
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type notebookTextStyle struct {
	Size                            uint8  `json:",omitempty"`
	Color                           uint32 `json:",omitempty"`
	Bold, Normal, Italic, Underline bool   `json:",omitempty"`
	Strikethrough                   bool   `json:",omitempty"`
}

type notebookFormat struct {
	Start, End int
	notebookTextStyle
}

type notebookTypingStyle struct {
	item  string
	style notebookTextStyle
}

func (s *notebookTypingStyle) clear() { *s = notebookTypingStyle{} }

const notebookMaxFormats = 8192

var notebookLineSpacings = [...]uint16{0, 100, 115, 150, 200, 250, 300}

func validNotebookLineSpacing(value uint16) bool {
	return value == 0 || slices.Contains(notebookLineSpacings[1:], value)
}

func appendNotebookFormat(formats []notebookFormat, start, end int, style notebookTextStyle) []notebookFormat {
	if end <= start || style == (notebookTextStyle{}) {
		return formats
	}
	if n := len(formats); n > 0 && formats[n-1].End == start && formats[n-1].notebookTextStyle == style {
		formats[n-1].End = end
		return formats
	}
	return append(formats, notebookFormat{start, end, style})
}

func clipNotebookFormats(formats []notebookFormat, start, end int) []notebookFormat {
	var clipped []notebookFormat
	for _, f := range formats {
		clipped = appendNotebookFormat(clipped, max(start, f.Start)-start, min(end, f.End)-start, f.notebookTextStyle)
	}
	return clipped
}

func (b notebookBlock) textStyles(yield func(notebookFormat) bool) {
	before := 0
	for _, f := range b.Formats {
		if before < f.Start && !yield(notebookFormat{Start: before, End: f.Start}) || !yield(f) {
			return
		}
		before = f.End
	}
	if length := utf8.RuneCountInString(b.Text); before < length {
		yield(notebookFormat{Start: before, End: length})
	}
}

func (b notebookBlock) formatSelection(start, end int, change func(notebookTextStyle) notebookTextStyle) []notebookFormat {
	var formats []notebookFormat
	for f := range b.textStyles {
		lo, hi := max(f.Start, start), min(f.End, end)
		if lo >= hi {
			formats = appendNotebookFormat(formats, f.Start, f.End, f.notebookTextStyle)
			continue
		}
		formats = appendNotebookFormat(formats, f.Start, lo, f.notebookTextStyle)
		formats = appendNotebookFormat(formats, lo, hi, change(f.notebookTextStyle))
		formats = appendNotebookFormat(formats, hi, f.End, f.notebookTextStyle)
	}
	return formats
}

func (b *notebookBlock) replaceText(value string, typing *notebookTextStyle, carets ...notebookCaret) {
	if (len(b.Formats) != 0 || typing != nil) && b.Text != value {
		old, next := []rune(b.Text), []rune(value)
		start := 0
		for start < min(len(old), len(next)) && old[start] == next[start] {
			start++
		}
		end, nextEnd := len(old), len(next)
		for end > start && nextEnd > start && old[end-1] == next[nextEnd-1] {
			end--
			nextEnd--
		}
		if len(carets) != 0 && carets[0].text == b.Text {
			at := carets[0]
			lo, hi := at.start, at.end
			nextHi := len(next) - (len(old) - hi)
			if lo >= 0 && hi >= lo && hi <= len(old) && nextHi >= lo && nextHi <= len(next) &&
				slices.Equal(old[:lo], next[:lo]) && slices.Equal(old[hi:], next[nextHi:]) {
				start, end, nextEnd = lo, hi, nextHi
			}
		}
		before := clipNotebookFormats(b.Formats, 0, start)
		inherit := max(0, start-1)
		if start < end {
			inherit = start
		}
		if typing != nil {
			before = appendNotebookFormat(before, start, nextEnd, *typing)
		} else {
			for _, f := range b.Formats {
				if inherit >= f.Start && inherit < f.End {
					before = appendNotebookFormat(before, start, nextEnd, f.notebookTextStyle)
					break
				}
			}
		}
		for _, f := range clipNotebookFormats(b.Formats, end, len(old)) {
			before = appendNotebookFormat(before, nextEnd+f.Start, nextEnd+f.End, f.notebookTextStyle)
		}
		b.Formats = before
	}
	b.Text = value
}

func (c *notebookCanvas) formatTarget(at notebookCaret) *notebookBlock {
	if at.item == "" || at.start < 0 || at.start > at.end {
		return nil
	}
	b := c.block(at.item)
	if b == nil || b.Kind == "code" || b.Asset != "" || b.Text != at.text || at.end > utf8.RuneCountInString(b.Text) {
		return nil
	}
	return b
}

func noteStyleAt(b notebookBlock, offset int) notebookTextStyle {
	for _, f := range b.Formats {
		if f.Start <= offset && offset < f.End {
			return f.notebookTextStyle
		}
	}
	return notebookTextStyle{}
}

func (c *notebookCanvas) editStyle(b notebookBlock, at notebookCaret) notebookTextStyle {
	if at.start == at.end && c.pending.item == at.item {
		return c.pending.style
	}
	if at.start < at.end {
		return noteStyleAt(b, at.start)
	}
	return noteStyleAt(b, max(0, at.offset-1))
}

func (c *notebookCanvas) applyFormat(at notebookCaret, change func(notebookTextStyle) notebookTextStyle) {
	if at.item == "" && c.draft == nil {
		x, y := c.nextPosition()
		if !c.compact && (y-c.y)*c.zoom+120 > c.layer.Bounds().H {
			c.y = max(0, y-24)
		}
		if c.insert(notebookBlock{Kind: "text", X: int(x), Y: int(y), Width: 280, Height: 112}, true) {
			at.block, at.item = c.draft.ID, c.draft.ID
		}
	} else if at.item == "" {
		at = notebookCaret{block: c.draft.ID, item: c.draft.ID, text: c.draft.Text}
	}
	b := c.formatTarget(at)
	if b == nil {
		return
	}
	if at.start == at.end {
		c.pending = notebookTypingStyle{item: at.item, style: change(c.editStyle(*b, at))}
		c.caret = at
		c.focus, c.focusOffset = at.item, at.offset
		c.updateSelectionTools()
		return
	}
	next := b.formatSelection(at.start, at.end, change)
	count := len(next) - len(b.Formats)
	for item := range c.page.editors {
		count += len(item.Formats)
	}
	if count > notebookMaxFormats {
		c.message(c.n.a.tr("笔记文字样式已达上限"))
		return
	}
	b.Formats = next
	c.pending.clear()
	c.caret = at
	for w := range c.visibleWidgets {
		if w.id == b.ID && w.richText != nil {
			w.formatted = b.hasRichText()
			w.styleRevision++
			w.richText.Refresh()
			break
		}
	}
	c.changed()
	c.updateSelectionTools()
}

func (c *notebookCanvas) selectionTools() *ui.Element {
	a := c.n.a
	menu := func(icon, label string, choices func(notebookCaret) []ui.MenuItem) *ui.Element {
		var button *ui.Element
		button = sizedIconButton(icon, a.tr(label), 15, func() {
			c.openMenu(button, choices(c.caret))
		}).Size(26, 30)
		return button
	}
	size := menu("font", "字号", func(at notebookCaret) []ui.MenuItem {
		var items []ui.MenuItem
		for _, value := range []uint8{0, 12, 14, 16, 18, 20, 24, 28, 32} {
			label := strconv.Itoa(int(value))
			if value == 0 {
				label = a.tr("默认")
			}
			items = append(items, ui.MenuItem{Label: label, Action: func() {
				c.applyFormat(at, func(s notebookTextStyle) notebookTextStyle { s.Size = value; return s })
			}})
		}
		return items
	})
	c.formatSize = ui.Text("").FontSize(10).Hidden(true)
	size.Children(ui.Column(sizedGlyph("font", 13), c.formatSize).Gap(0).AlignItems(ui.Center)).Width(28)
	color := c.colorButton()
	toggle := func(label string, enabled func(notebookTextStyle) bool, set func(*notebookTextStyle, bool),
		draw func(*ui.Painter, bool)) *ui.Element {
		icon := ui.Canvas(18, 19, func(p *ui.Painter) {
			active := enabled(c.formatStyle)
			if active {
				p.RoundRect(ui.Rect{X: 0, Y: 0, W: 18, H: 19}, 4, p.Theme().Raised)
			}
			draw(p, active)
		})
		return ui.Box(icon).Size(26, 30).Center().Radius(7).Label(a.tr(label)).Tooltip(a.tr(label)).OnClick(func() {
			at := c.caret
			on := enabled(c.formatStyle)
			if b := c.formatTarget(at); b != nil && at.start < at.end {
				on = true
				for f := range b.textStyles {
					f.Bold = f.Bold || !f.Normal && (b.Bold || b.Kind == "heading")
					if f.Start < at.end && f.End > at.start && !enabled(f.notebookTextStyle) {
						on = false
						break
					}
				}
			}
			c.applyFormat(at, func(s notebookTextStyle) notebookTextStyle {
				set(&s, !on)
				return s
			})
		})
	}
	bold := toggle("加粗", func(s notebookTextStyle) bool { return s.Bold }, func(s *notebookTextStyle, on bool) {
		s.Bold, s.Normal = on, !on
	}, func(p *ui.Painter, active bool) {
		p.Label("B", 4, 0, 16, p.Theme().Text, active)
	})
	italic := toggle("斜体", func(s notebookTextStyle) bool { return s.Italic }, func(s *notebookTextStyle, on bool) {
		s.Italic = on
	}, func(p *ui.Painter, active bool) {
		ink, width := p.Theme().Text, float32(1.2)
		if active {
			width = 1.8
		}
		p.Line(9, 4, 15, 4, width, ink)
		p.Line(11.5, 4, 6.5, 15, width, ink)
		p.Line(3, 15, 9, 15, width, ink)
	})
	underline := toggle("下划线", func(s notebookTextStyle) bool { return s.Underline }, func(s *notebookTextStyle, on bool) {
		s.Underline = on
	}, func(p *ui.Painter, active bool) {
		p.Label("U", 4, 0, 15, p.Theme().Text, active)
		p.Line(4, 16.5, 14, 16.5, 1, p.Theme().Text)
	})
	strikethrough := toggle("删除线", func(s notebookTextStyle) bool { return s.Strikethrough }, func(s *notebookTextStyle, on bool) {
		s.Strikethrough = on
	}, func(p *ui.Painter, active bool) {
		p.Label("S", 4, 0, 15, p.Theme().Text, active)
		p.Line(3, 9.5, 15, 9.5, 1, p.Theme().Text)
	})
	bullets := menu("format-bullets", "项目符号库", func(at notebookCaret) []ui.MenuItem {
		return c.listMenu(at, notebookBulletStyles)
	})
	numbers := menu("format-numbers", "编号库", func(at notebookCaret) []ui.MenuItem {
		return c.listMenu(at, notebookNumberStyles)
	})
	spacing := menu("line-spacing", "行距", func(at notebookCaret) []ui.MenuItem {
		items := make([]ui.MenuItem, 0, len(notebookLineSpacings))
		for _, value := range notebookLineSpacings {
			label := a.tr("默认")
			if value != 0 {
				label = strconv.FormatFloat(float64(value)/100, 'f', -1, 64)
			}
			items = append(items, ui.MenuItem{Label: label, Action: func() { c.applyLineSpacing(at, value) }})
		}
		return items
	})
	c.formatButtons = []*ui.Element{size, color, bold, italic, underline, strikethrough, bullets, numbers, spacing}
	if c.compact && c.formatColumns > 0 && c.formatColumns < len(c.formatButtons) {
		var rows []*ui.Element
		for buttons := range slices.Chunk(c.formatButtons, c.formatColumns) {
			rows = append(rows, ui.Row(buttons...).Gap(1).FillWidth())
		}
		c.formatBar = ui.Column(rows...).Gap(1)
	} else {
		c.formatBar = ui.Row(c.formatButtons...).Gap(1)
	}
	c.updateSelectionTools()
	return c.formatBar
}

func (c *notebookCanvas) applyLineSpacing(at notebookCaret, value uint16) {
	block := c.block(at.block)
	if block == nil || c.formatTarget(at) == nil {
		c.message(c.n.a.tr("请先在内容块内选择插入位置"))
		return
	}
	block.LineSpacing = value
	if root := c.widgets[block.ID]; root != nil {
		for _, w := range append([]*notebookWidget{root}, root.items...) {
			if w.richText != nil && !w.code && w.lineSpacing != value {
				w.lineSpacing = value
				w.styleRevision++
				w.richText.Refresh()
			}
		}
	}
	c.focus, c.focusOffset = at.item, at.offset
	if block != c.draft {
		c.changed()
	}
}

func (c *notebookCanvas) updateSelectionTools() {
	if c.formatBar == nil {
		return
	}
	style := notebookTextStyle{}
	if b := c.formatTarget(c.caret); b != nil {
		style = c.editStyle(*b, c.caret)
		style.Bold = style.Bold || !style.Normal && (b.Bold || b.Kind == "heading")
	}
	if style.Size == 0 {
		c.formatSize.Hidden(true)
	} else {
		c.formatSize.SetText(strconv.Itoa(int(style.Size))).Hidden(false)
	}
	if style != c.formatStyle {
		c.formatStyle = style
		c.formatBar.Refresh()
	}
}

func (c *notebookCanvas) openMenu(owner *ui.Element, items []ui.MenuItem) {
	bounds := owner.Bounds()
	c.menuOpen = true
	c.n.a.doc.ContextMenu(owner, bounds.X, bounds.Y+bounds.H, items...)
}

func (c *notebookCanvas) menuEvent(e fego.Event) bool {
	if c.popupEvent(e) {
		return true
	}
	if !c.menuOpen {
		return false
	}
	switch e.Kind {
	case fego.PointerUp, fego.PointerCancel, fego.AccessAction:
		c.menuOpen = false
	case fego.KeyDown:
		switch e.Key {
		case "Escape", "Tab", "Enter", "Space":
			c.menuOpen = false
		}
	case fego.PointerDown, fego.PointerMove, fego.Scroll, fego.KeyUp:
	default:
		return false
	}
	c.n.a.view.Event(e)
	return true
}
