package app

import (
	"crypto/rand"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type notebookCaret struct {
	block, item, text  string
	offset, start, end int
}

type notebookLineEdit struct {
	id, original, text string
	start, end         int
}

func (a *workspace) editingNotebookCanvas() *notebookCanvas {
	n := a.notes
	if n == nil || a.currentDialog() != nil {
		return nil
	}
	if a.notebookVisible() {
		return n.canvas
	}
	return n.compact
}

func (a *workspace) captureNotebookCaret(nodes []fego.AccessNode) {
	a.editingNotebookCanvas().captureSelection(nodes)
}

func (c *notebookCanvas) captureSelection(nodes []fego.AccessNode) {
	if c == nil {
		return
	}
	if !c.layer.ContainsFocus() {
		// The toolbar takes focus on mouse-down, before its action runs on mouse-up.
		if c.menuOpen || c.popup != nil || c.formatBar.ContainsFocus() ||
			slices.ContainsFunc(c.insertButtons, (*ui.Element).ContainsFocus) {
			return
		}
		c.caret = notebookCaret{}
		c.updateSelectionTools()
		return
	}
	for _, node := range nodes {
		if !node.Focused || node.Role != "input" {
			continue
		}
		for _, id := range c.visible {
			w := c.widgets[id]
			if !w.slot.ContainsFocus() {
				continue
			}
			if w.editor != nil && w.editor.ContainsFocus() {
				w.accessID = node.ID
				c.captureCaret(w, notebookCaret{id, id, node.Value, node.Caret, node.SelectionStart, node.SelectionEnd})
				return
			}
			for _, child := range w.items {
				if child.editor != nil && child.editor.ContainsFocus() {
					child.accessID = node.ID
					c.captureCaret(child, notebookCaret{id, child.id, node.Value, node.Caret, node.SelectionStart, node.SelectionEnd})
					return
				}
			}
		}
	}
	c.caret = notebookCaret{}
	c.updateSelectionTools()
}

func (c *notebookCanvas) captureCaret(w *notebookWidget, at notebookCaret) {
	if c.pending.item != "" && c.pending.item != at.item {
		c.pending.clear()
	}
	c.caret = at
	if w.richText != nil && w.flow.caret != at {
		w.flow.caret = at
		if c.drawsTextFlow(w) {
			w.richText.Refresh()
		}
	}
	c.updateSelectionTools()
}

func (c *notebookCanvas) focusedEditor() *notebookWidget {
	for w := range c.visibleWidgets {
		if w.editor != nil && w.editor.ContainsFocus() {
			return w
		}
	}
	return nil
}

func (c *notebookCanvas) insertAtCaret(at notebookCaret, inserted notebookBlock) bool {
	if c.closed {
		return false
	}
	block, item := c.block(at.block), c.block(at.item)
	if block == nil || item == nil || item.Text != at.text || item.Asset != "" {
		c.message(c.host.tr("插入位置已变化，请重新选择"))
		return false
	}
	inline := block.Kind == "group"
	index := 0
	if inline {
		index = slices.IndexFunc(block.Items, func(b notebookBlock) bool { return b.ID == at.item })
		if index < 0 {
			return false
		}
	}
	text := []rune(item.Text)
	start := min(len(text), max(0, at.offset))
	end := start
	if inserted.Kind == "code" && at.end > at.start {
		lo := min(len(text), max(0, at.start))
		hi := min(len(text), max(lo, at.end))
		selected := string(text[lo:hi])
		if !strings.ContainsFunc(selected, notebookObjectRune) {
			start, end, inserted.Text = lo, hi, selected
		}
	}
	inserted.ID = rand.Text()
	var items []notebookBlock
	prefix, suffix := string(text[:start]), string(text[end:])
	if prefix != "" && (inserted.Kind == "table" || item.Kind == "code" || strings.TrimSpace(prefix) != "") {
		before := *item
		before.ID, before.Text = rand.Text(), prefix
		before.Formats = clipNotebookFormats(item.Formats, 0, start)
		before.Objects = before.liveObjects()
		items = append(items, before)
	}
	items = append(items, inserted)
	if suffix != "" && (inserted.Kind == "table" || item.Kind == "code" || strings.TrimSpace(suffix) != "") {
		after := *item
		after.ID, after.Text = rand.Text(), suffix
		after.Formats = clipNotebookFormats(item.Formats, end, len(text))
		after.Objects = after.liveObjects()
		items = append(items, after)
	}
	// While typing at the end of a draft, the canvas block is still unsaved.
	count := c.page.blockCount() + len(items) + inserted.tableCellCount()
	if inline {
		count--
	}
	if block == c.draft {
		count++
	}
	if count > notebookMaxBlocks {
		c.message(c.host.tr("页面内容块已达上限"))
		return false
	}
	if inserted.Kind == "table" {
		block.Width = max(block.Width, notebookTableWidth(len(inserted.Table[0])))
	}
	delete(c.textHeights, item.ID)
	if inline {
		block.Items = slices.Replace(block.Items, index, index+1, items...)
	} else {
		block.Kind, block.Text, block.Items, block.Formats, block.Objects = "group", "", items, nil, nil
		block.Bold, block.Checked, block.Color = false, false, 0
		if block == c.draft {
			c.page.Blocks = append(c.page.Blocks, *block)
			c.draft = nil
		}
	}

	c.caret = notebookCaret{}
	c.updateSelectionTools()
	delete(c.widgets, at.block)
	if inserted.Asset == "" {
		c.focusGroupItem(block, inserted.ID, utf8.RuneCountInString(inserted.Text))
	}
	c.changed()
	c.layout()
	return true
}

func (c *notebookCanvas) blockLineMenu(parent, id string, items []ui.MenuItem) []ui.MenuItem {
	a := c.host
	before, _ := c.blankLineBeside(parent, id, true)
	after, _ := c.blankLineBeside(parent, id, false)
	return append(items,
		ui.MenuItem{Label: a.tr("前回车"), Action: func() { c.insertLineBesideItem(parent, id, true) }},
		ui.MenuItem{Label: a.tr("后回车"), Action: func() { c.insertLineBesideItem(parent, id, false) }},
		ui.MenuItem{Label: a.tr("删除前空行"), Disabled: before.id == "", Action: func() { c.deleteLineBesideItem(parent, id, true) }},
		ui.MenuItem{Label: a.tr("删除后空行"), Disabled: after.id == "", Action: func() { c.deleteLineBesideItem(parent, id, false) }})
}

func notebookNeighboringText(group *notebookBlock, index int, before bool) *notebookBlock {
	if before {
		index--
	} else {
		index++
	}
	if index < 0 || index >= len(group.Items) {
		return nil
	}
	part := &group.Items[index]
	if part.Kind != "text" && part.Kind != "heading" || part.Asset != "" {
		return nil
	}
	return part
}

func (c *notebookCanvas) blankLineBeside(parent, id string, before bool) (edit notebookLineEdit, whole bool) {
	group := c.block(parent)
	if group == nil {
		return
	}
	index := slices.IndexFunc(group.Items, func(b notebookBlock) bool { return b.ID == id })
	if index < 0 {
		return
	}
	return notebookBlankEdge(notebookNeighboringText(group, index, before), before)
}

func notebookBlankEdge(part *notebookBlock, before bool) (edit notebookLineEdit, whole bool) {
	if part == nil {
		return
	}
	value := part.Text
	start, end := 0, len(value)
	newline := strings.IndexByte(value, '\n')
	blank := value
	if before {
		newline = strings.LastIndexByte(value, '\n')
		if newline >= 0 {
			blank, start = value[newline+1:], newline
			if start > 0 && value[start-1] == '\r' {
				start--
			}
		}
	} else if newline >= 0 {
		blank, end = value[:newline], newline+1
	}
	if strings.TrimSpace(blank) != "" {
		return
	}
	return notebookLineEdit{id: part.ID, original: value, start: utf8.RuneCountInString(value[:start]),
		end: utf8.RuneCountInString(value[:end])}, newline < 0
}

func (c *notebookCanvas) deleteLineBesideItem(parent, id string, before bool) {
	edit, whole := c.blankLineBeside(parent, id, before)
	if c.closed || edit.id == "" {
		return
	}
	if whole {
		c.removeBlock(edit.id, parent)
		return
	}
	c.lineEdit = edit
	c.focusGroupItem(c.block(parent), edit.id, edit.start)
	c.layout()
}

func (c *notebookCanvas) deleteBlankRow(at notebookCaret, backwards bool) bool {
	if at.start != at.end || at.block == at.item ||
		backwards && at.offset != 0 || !backwards && at.offset != utf8.RuneCountInString(at.text) {
		return false
	}
	group := c.block(at.block)
	if group == nil || len(group.Items) < 2 {
		return false
	}
	index := slices.IndexFunc(group.Items, func(item notebookBlock) bool { return item.ID == at.item })
	if index < 0 || group.Items[index].Text != at.text {
		return false
	}
	id, focus, offset := at.item, at.item, at.offset
	if strings.TrimSpace(at.text) == "" {
		edit, whole := notebookBlankEdge(&group.Items[index], !backwards)
		if !whole {
			c.lineEdit = edit
			c.focusGroupItem(group, edit.id, edit.start)
			c.layout()
			return true
		}
		if index > 0 {
			previous := &group.Items[index-1]
			focus, offset = previous.ID, utf8.RuneCountInString(previous.Text)
		} else {
			focus, offset = group.Items[index+1].ID, 0
		}
	} else {
		part := notebookNeighboringText(group, index, backwards)
		if _, whole := notebookBlankEdge(part, backwards); !whole {
			return false
		}
		id = part.ID
	}
	c.removeBlock(id, group.ID)
	y := c.y
	c.focusGroupItem(group, focus, offset)
	if c.y != y {
		c.layout()
	}
	return true
}

func (c *notebookCanvas) insertLineBesideItem(parent, id string, before bool) {
	item := c.block(id)
	if c.closed || item == nil {
		return
	}
	group := c.block(parent)
	index, added := 0, 2
	if group != nil {
		index = slices.IndexFunc(group.Items, func(b notebookBlock) bool { return b.ID == id })
		if index < 0 {
			return
		}
		added = 1
		if part := notebookNeighboringText(group, index, before); part != nil {
			offset, caret := 0, 0
			if before {
				offset = utf8.RuneCountInString(part.Text)
				caret = offset + 1
			}
			c.lineEdit = notebookLineEdit{id: part.ID, original: part.Text, text: "\n", start: offset, end: offset}
			c.focusGroupItem(group, part.ID, caret)
			c.layout()
			return
		}
	}
	if c.page.blockCount()+added > notebookMaxBlocks {
		c.message(c.host.tr("页面内容块已达上限"))
		return
	}
	if group == nil {
		child := *item
		child.ID = rand.Text()
		group = item
		group.Kind, group.Text, group.Table, group.Items = "group", "", nil, []notebookBlock{child}
		group.Color, group.Bold, group.Checked = 0, false, false
		delete(c.textHeights, group.ID)
	}
	if !before {
		index++
	}
	line := notebookBlock{ID: rand.Text(), Kind: "text", Width: group.Width, Height: 112}
	group.Items = slices.Insert(group.Items, index, line)
	delete(c.widgets, group.ID)
	c.focusGroupItem(group, line.ID, 0)
	c.changed()
	c.layout()
}

func (c *notebookCanvas) focusGroupItem(block *notebookBlock, id string, offset int) {
	c.focus, c.focusOffset = id, offset
	if c.lastViewport.H <= 0 {
		return
	}
	y := float32(block.Y) + (c.blockHeaderHeight()+notebookFramePadding)/c.zoom
	for _, item := range block.Items {
		height := c.itemHeight(item, block.Width)
		if item.ID == id {
			if y < c.y || y+height > c.y+c.lastViewport.H/c.zoom {
				c.y = max(0, y-12/c.zoom)
			}
			break
		}
		y += height + notebookItemGap/c.zoom
	}
}
