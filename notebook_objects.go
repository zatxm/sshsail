package main

import (
	"crypto/rand"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
)

// A reference occupies one editor character, so selection and deletion treat it as a unit.
const notebookObjectFirst rune = 0xF0000
const notebookObjectLast rune = 0xFFFFD

type notebookObject struct {
	Token rune
	Block notebookBlock
}

func notebookObjectRune(r rune) bool { return r >= notebookObjectFirst && r <= notebookObjectLast }

func (b notebookBlock) hasRichText() bool {
	return len(b.Formats) != 0 || len(b.Objects) != 0 && strings.ContainsFunc(b.Text, notebookObjectRune) ||
		b.Kind != "code" && strings.ContainsFunc(b.Text, isNotebookEmoji)
}

func (b *notebookBlock) object(r rune) *notebookBlock {
	for i := range b.Objects {
		if b.Objects[i].Token == r {
			return &b.Objects[i].Block
		}
	}
	return nil
}

func (b *notebookBlock) addObject(item notebookBlock) (rune, bool) {
	token := notebookObjectFirst
	if len(b.Objects) > 0 {
		token = b.Objects[len(b.Objects)-1].Token + 1
	}
	if token > notebookObjectLast {
		return 0, false
	}
	if item.ID == "" {
		item.ID = rand.Text()
	}
	b.Objects = append(b.Objects, notebookObject{Token: token, Block: item})
	return token, true
}

func notebookPlainText(value, attachment string, labels map[rune]string) string {
	var text strings.Builder
	offset := 0
	for i, r := range value {
		if notebookObjectRune(r) {
			text.WriteString(value[offset:i])
			if label := labels[r]; label != "" {
				text.WriteString(label)
			} else {
				text.WriteString(attachment)
			}
			offset = i + utf8.RuneLen(r)
		}
	}
	if offset == 0 {
		return value
	}
	text.WriteString(value[offset:])
	return text.String()
}

func (b notebookBlock) inlineLabels() map[rune]string {
	labels := b.listLabels()
	for token, label := range labels {
		labels[token] = label + " "
	}
	for _, object := range b.Objects {
		if object.Block.Kind == "link" {
			if labels == nil {
				labels = make(map[rune]string)
			}
			labels[object.Token] = object.Block.Text
		}
	}
	return labels
}

func (b notebookBlock) liveObjects() []notebookObject {
	if len(b.Objects) == 0 {
		return nil
	}
	used := make(map[rune]bool, len(b.Objects))
	for _, r := range b.Text {
		if notebookObjectRune(r) {
			used[r] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(b.Objects), func(object notebookObject) bool { return !used[object.Token] })
}

func (p notebookPage) saved() notebookPage {
	p.Blocks = slices.Clone(p.Blocks)
	for i := range p.Blocks {
		b := &p.Blocks[i]
		b.Objects = b.liveObjects()
		if len(b.Items) != 0 {
			b.Items = slices.Clone(b.Items)
			for j := range b.Items {
				b.Items[j].Objects = b.Items[j].liveObjects()
			}
		}
	}
	return p
}

// Old notebook pages stored inline media as separate rows in a group.
func (p *notebookPage) combineInlineRows() {
	for i := range p.Blocks {
		group := &p.Blocks[i]
		if group.Kind != "group" || !slices.ContainsFunc(group.Items, func(b notebookBlock) bool {
			return b.Asset != "" || b.Kind == "task"
		}) {
			continue
		}
		var combined []notebookBlock
		var flow notebookBlock
		previousText := false
		flush := func() {
			if flow.ID != "" {
				combined = append(combined, flow)
				flow = notebookBlock{}
			}
			previousText = false
		}
		for _, b := range group.Items {
			if b.Kind == "code" || b.Kind == "table" || len(b.Objects) != 0 {
				flush()
				combined = append(combined, b)
				continue
			}
			if flow.ID == "" {
				flow = notebookBlock{ID: rand.Text(), Kind: "text", Width: group.Width, Height: 112}
			}
			if b.Asset != "" || b.Kind == "task" {
				item := b
				if b.Kind == "task" {
					item.Text, item.Formats = "", nil
				}
				token, _ := flow.addObject(item)
				flow.Text += string(token)
				previousText = false
				if b.Asset != "" {
					continue
				}
			}
			if previousText && b.Kind != "task" && !strings.HasSuffix(flow.Text, "\n") && !strings.HasPrefix(b.Text, "\n") {
				flow.Text += "\n"
			}
			offset := utf8.RuneCountInString(flow.Text)
			for f := range b.textStyles {
				style := f.notebookTextStyle
				if b.Kind == "heading" && style.Size == 0 {
					style.Size = 20
				}
				style.Bold = style.Bold || !style.Normal && (b.Bold || b.Kind == "heading")
				if style.Color == 0 {
					style.Color = uint32(b.Color)
				}
				flow.Formats = appendNotebookFormat(flow.Formats, offset+f.Start, offset+f.End, style)
			}
			flow.Text += b.Text
			previousText = b.Kind != "task" && b.Text != ""
		}
		flush()
		group.Items = combined
	}
}

func (c *notebookCanvas) insertObject(at notebookCaret, object notebookBlock) bool {
	if c.closed {
		return false
	}
	if c.page.blockCount() >= notebookMaxBlocks {
		c.message(c.n.a.tr("页面内容块已达上限"))
		return false
	}
	if at.block == "" {
		x, y := c.nextPosition()
		if !c.compact && (y-c.y)*c.zoom+120 > c.layer.Bounds().H {
			c.y = max(0, y-24)
		}
		b := notebookBlock{Kind: "text", X: int(x), Y: int(y), Width: 280, Height: 112}
		token, _ := b.addObject(object)
		b.Text = string(token)
		if !c.insert(b, false) {
			return false
		}
		c.focus, c.focusOffset = c.page.Blocks[len(c.page.Blocks)-1].ID, 1
		return true
	}
	b := c.block(at.item)
	if b == nil || b.Text != at.text || b.Asset != "" {
		c.message(c.n.a.tr("插入位置已变化，请重新选择"))
		return false
	}
	if b.Kind == "code" {
		inline := notebookBlock{Kind: "text", Width: 280, Height: 112}
		token, _ := inline.addObject(object)
		inline.Text = string(token)
		return c.insertAtCaret(at, inline)
	}
	token, ok := b.addObject(object)
	if !ok {
		c.message(c.n.a.tr("页面内容块已达上限"))
		return false
	}
	text := []rune(b.Text)
	pos := min(len(text), max(0, at.offset))
	end := pos
	if object.Kind == "link" && at.end > at.start {
		pos = min(len(text), max(0, at.start))
		end = min(len(text), max(pos, at.end))
	}
	inserted, next := string(token), pos+1
	if object.Kind == "task" && pos > 0 && text[pos-1] != '\n' {
		inserted = "\n" + inserted
		next++
	}
	if a := c.n.a; a.view != nil && (c.compact || a.notebookVisible()) {
		for w := range c.visibleWidgets {
			if w.id == b.ID && w.editor != nil && w.editor.Text() == at.text && w.accessID != 0 {
				a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: w.accessID, Action: "focus"})
				if w.editor.ContainsFocus() {
					a.view.Event(fego.Event{Kind: fego.TextEdit, Start: pos, End: end, Text: inserted})
					return true
				}
				break
			}
		}
	}
	b.replaceText(string(text[:pos])+inserted+string(text[end:]), nil, notebookCaret{text: b.Text, start: pos, end: end})
	if b == c.draft {
		c.page.Blocks = append(c.page.Blocks, *b)
		c.draft = nil
	}
	for w := range c.visibleWidgets {
		if w.id == at.item && w.editor != nil {
			w.editor.SetText(b.Text)
			w.formatted = true
			w.styleRevision++
			w.richText.Refresh()
			break
		}
	}
	c.focus, c.focusOffset = at.item, next
	c.changed()
	c.layout()
	return true
}
