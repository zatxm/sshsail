package app

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const notebookListMarker = "list-marker"

var notebookBulletStyles = []string{"disc", "circle", "square"}
var notebookNumberStyles = []string{"decimal", "lower-alpha", "lower-roman", "upper-alpha", "upper-roman"}

func notebookListLabel(style string, number int) string {
	switch style {
	case "disc":
		return "●"
	case "circle":
		return "○"
	case "square":
		return "▪"
	case "decimal":
		return strconv.Itoa(number) + "."
	case "lower-alpha", "upper-alpha":
		var letters [8]byte
		at := len(letters)
		for number > 0 {
			number--
			at--
			letters[at] = 'a' + byte(number%26)
			number /= 26
		}
		label := string(letters[at:]) + "."
		if style == "upper-alpha" {
			label = strings.ToUpper(label)
		}
		return label
	case "lower-roman", "upper-roman":
		var label strings.Builder
		for _, part := range []struct {
			count int
			text  string
		}{{1000, "M"}, {900, "CM"}, {500, "D"}, {400, "CD"}, {100, "C"}, {90, "XC"},
			{50, "L"}, {40, "XL"}, {10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"}} {
			for number >= part.count {
				label.WriteString(part.text)
				number -= part.count
			}
		}
		label.WriteByte('.')
		if style == "lower-roman" {
			return strings.ToLower(label.String())
		}
		return label.String()
	}
	return ""
}

func (b notebookBlock) listLabels() map[rune]string {
	var styles map[rune]string
	for _, object := range b.Objects {
		if object.Block.Kind == notebookListMarker {
			if styles == nil {
				styles = make(map[rune]string)
			}
			styles[object.Token] = object.Block.Text
		}
	}
	if len(styles) == 0 {
		return nil
	}
	labels := make(map[rune]string, len(styles))
	previous, number := "", 0
	for line := range strings.SplitSeq(b.Text, "\n") {
		mark, _ := utf8.DecodeRuneInString(line)
		style := styles[mark]
		if style != previous {
			number = 0
		}
		previous = style
		if style != "" {
			number++
			labels[mark] = notebookListLabel(style, number)
		}
	}
	for token, style := range styles {
		if labels[token] == "" {
			labels[token] = notebookListLabel(style, 1)
		}
	}
	return labels
}

func (c *notebookCanvas) listMenu(at notebookCaret, styles []string) []ui.MenuItem {
	items := make([]ui.MenuItem, 0, len(styles))
	for _, style := range styles {
		label := notebookListLabel(style, 1)
		if strings.HasSuffix(label, ".") {
			label += "    " + notebookListLabel(style, 2) + "    " + notebookListLabel(style, 3)
		}
		items = append(items, ui.MenuItem{Label: label, Action: func() { c.applyList(at, style) }})
	}
	return items
}

func (c *notebookCanvas) applyList(at notebookCaret, style string) {
	b := c.formatTarget(at)
	if b == nil {
		c.message(c.host.tr("请先在内容块内选择插入位置"))
		return
	}
	for w := range c.visibleWidgets {
		if w.id == at.item && w.accessID != 0 {
			view := c.host.view
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: w.accessID, Action: "focus"})
			if w.editor.ContainsFocus() {
				c.markListLines(b, at, style)
			}
			return
		}
	}
}

func (c *notebookCanvas) markListLines(b *notebookBlock, at notebookCaret, style string) {
	text := []rune(b.Text)
	start, end := notebookLineStart(text, at.start), at.end
	if end > at.start && text[end-1] == '\n' {
		end--
	}
	caret := at.offset
	for head := notebookLineStart(text, end); head >= start; head = notebookLineStart(text, head-1) {
		var existing *notebookBlock
		if head < len(text) {
			existing = b.object(text[head])
		}
		replace := existing != nil && existing.Kind == notebookListMarker
		if !replace || existing.Text != style {
			token := c.newListMarker(b, style)
			if token == 0 {
				break
			}
			tail := head
			if replace {
				tail++
			} else if head <= caret {
				caret++
			}
			c.host.view.Event(fego.Event{Kind: fego.TextEdit, Start: head, End: tail, Text: string(token)})
		}
		if head == 0 {
			break
		}
	}
	c.flowSelect(caret, caret)
}

func (c *notebookCanvas) newListMarker(b *notebookBlock, style string) rune {
	if c.page.blockCount() < notebookMaxBlocks {
		if token, ok := b.addObject(notebookBlock{Kind: notebookListMarker, Text: style, Width: 120, Height: 60}); ok {
			return token
		}
	}
	c.message(c.host.tr("页面内容块已达上限"))
	return 0
}

func notebookLineStart(text []rune, at int) int {
	for at > 0 && text[at-1] != '\n' {
		at--
	}
	return at
}

func (c *notebookCanvas) continueList() bool {
	view := c.host.view
	view.(interface{ PaintIfDirty() }).PaintIfDirty()
	at := c.caret
	b := c.formatTarget(at)
	if b == nil || len(b.Objects) == 0 || at.start == 0 {
		return false
	}
	text := []rune(b.Text)
	start := notebookLineStart(text, at.start)
	if start >= at.start {
		return false
	}
	marker := b.object(text[start])
	if marker == nil || marker.Kind != notebookListMarker {
		return false
	}
	if token := c.newListMarker(b, marker.Text); token != 0 {
		view.Event(fego.Event{Kind: fego.TextEdit, Start: at.start, End: at.end, Text: "\n" + string(token)})
	}
	return true
}
