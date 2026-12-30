package app

import (
	"image"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func (c *notebookCanvas) flowPointer(e fego.Event) bool {
	a := c.host
	if a.view == nil || c.drag.mode != "" {
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove, fego.PointerUp, fego.PointerCancel:
	default:
		return false
	}
	scale := c.scale()
	x, y := e.X/scale, e.Y/scale
	w := c.textDrag
	if w == nil && tabElementHit(c.layer, x, y) {
		r := c.layer.Bounds()
		if id, mode := c.blockHit(x-r.X, y-r.Y, r); id != "" && mode == "" {
			hit := func(candidate *notebookWidget) bool {
				return candidate.richText != nil && len(candidate.flow.lines) > 0 &&
					c.drawsTextFlow(candidate) && tabElementHit(candidate.editor, x, y)
			}
			block := c.widgets[id]
			if hit(block) {
				w = block
			} else {
				for _, item := range block.items {
					if hit(item) {
						w = item
						break
					}
				}
			}
		}
	}
	if w == nil {
		c.hideObjectTip()
		return false
	}
	r := w.richText.Bounds()
	pos := w.flow.position(x-r.X, y-r.Y)
	token, target := w.flow.objectAt(x-r.X, y-r.Y)
	var object *notebookBlock
	if b := c.block(w.id); b != nil {
		object = b.object(token)
	}
	switch e.Kind {
	case fego.PointerMove:
		label, cursor := "", ""
		if object != nil {
			switch object.Kind {
			case "file", "cloud-file":
				label, cursor = object.Text, "pointer"
			case "task":
				label, cursor = a.tr("完成任务"), "pointer"
			case "link":
				label, cursor = object.URL, "pointer"
			}
		}
		if label != "" && c.textDrag == nil {
			viewport := c.layer.Bounds()
			target.X += r.X - viewport.X
			target.Y += r.Y - viewport.Y
			c.showObjectTip(label, target)
		} else {
			c.hideObjectTip()
		}
		a.setNotebookCursor(cursor)
		a.view.Event(e)
		if c.textDrag != nil {
			c.flowSelect(c.textAnchor, pos)
		}
		return true
	case fego.PointerDown:
		if e.Button == 3 && object != nil && (object.Kind == "image" || object.Kind == "link") {
			c.openObjectMenu(w, token, x, y)
			return true
		}
		if e.Button != 1 {
			return false
		}
		c.textDrag, c.textAnchor, c.inlinePress = w, pos, token
		if e.Shift && w.editor.ContainsFocus() {
			c.textAnchor = w.flow.caret.start
			if w.flow.caret.offset == w.flow.caret.start {
				c.textAnchor = w.flow.caret.end
			}
		}
		a.view.Event(e)
		c.flowSelect(c.textAnchor, pos)
		return true
	case fego.PointerUp, fego.PointerCancel:
		if c.textDrag == nil {
			return false
		}
		pressed := c.inlinePress
		c.textDrag, c.inlinePress = nil, 0
		a.view.Event(e)
		if e.Kind == fego.PointerUp {
			c.flowSelect(c.textAnchor, pos)
			if !e.Shift && c.textAnchor == pos && token != 0 && token == pressed && object != nil && object.Kind != "image" {
				if object.Kind == "link" {
					c.openLink(object.URL)
				} else {
					c.openObjectMenu(w, token, x, y)
				}
			}
		}
		return true
	}
	return false
}

func (c *notebookCanvas) showObjectTip(text string, bounds ui.Rect) {
	if c.objectTipText == text && c.objectTipBounds == bounds {
		return
	}
	c.objectTipText, c.objectTipBounds = text, bounds
	// A transparent target gives Fego the inline object's bounds without taking editor focus.
	c.objectTip.Size(bounds.X+bounds.W, bounds.Y+bounds.H).Padding(bounds.Y, 0, 0, bounds.X).
		Children(ui.Box().Fill().Tooltip(text)).Hidden(false)
	c.host.view.(interface{ PaintIfDirty() }).PaintIfDirty()
}

func (c *notebookCanvas) hideObjectTip() {
	if c.objectTipText != "" {
		c.objectTipText = ""
		c.objectTip.Children().Hidden(true)
	}
}

func (c *notebookCanvas) flowSelect(anchor, caret int) {
	c.host.view.Event(fego.Event{Kind: fego.TextSelection, Start: anchor, End: caret})
}

func (c *notebookCanvas) openObjectMenu(w *notebookWidget, token rune, x, y float32) {
	b := c.block(w.id)
	if b == nil {
		return
	}
	object := b.object(token)
	if object == nil {
		return
	}
	a := c.host
	if object.Kind == "task" {
		object.Checked = !object.Checked
		w.styleRevision++
		w.richText.Refresh()
		c.changed()
		return
	}
	copy := *object
	if copy.Kind == "link" {
		c.menuOpen = true
		a.doc.ContextMenu(w.richText, x, y,
			ui.MenuItem{Label: a.tr("打开链接"), Action: func() { c.openLink(copy.URL) }},
			ui.MenuItem{Label: a.tr("编辑链接"), Action: func() { c.editLink(w, token, copy) }},
			ui.MenuItem{Label: a.tr("复制链接地址"), Action: func() { a.w.SetClipboard(copy.URL) }},
			ui.MenuItem{Label: a.tr("删除"), Action: func() { c.deleteObject(w, token) }})
		return
	}
	label, action := "下载", func() { c.downloadAttachment(copy) }
	if object.Kind == "image" {
		label, action = "查看原图", func() { c.viewImage(copy.Asset) }
	}
	c.menuOpen = true
	a.doc.ContextMenu(w.richText, x, y, ui.MenuItem{Label: a.tr(label), Action: action},
		ui.MenuItem{Label: a.tr("删除"), Action: func() { c.deleteObject(w, token) }})
}

func (c *notebookCanvas) deleteObject(w *notebookWidget, token rune) {
	b := c.block(w.id)
	if b == nil {
		return
	}
	pos := 0
	for _, r := range b.Text {
		if r == token {
			if w.editor.ContainsFocus() {
				c.host.view.Event(fego.Event{Kind: fego.TextEdit, Start: pos, End: pos + 1})
			} else {
				text := []rune(b.Text)
				b.replaceText(string(text[:pos])+string(text[pos+1:]), nil)
				w.editor.SetText(b.Text)
				w.styleRevision++
				w.richText.Refresh()
				c.changed()
			}
			c.focus, c.focusOffset = w.id, pos
			return
		}
		pos++
	}
}

func (c *notebookCanvas) flowKey(e fego.Event) bool {
	if !c.layer.ContainsFocus() {
		return false
	}
	w := c.focusedEditor()
	if w == nil {
		return false
	}
	if w.plainLine && e.Kind == fego.KeyDown && !e.Control && !e.Super && !e.Alt && !e.Shift &&
		(e.Key == "Backspace" || e.Key == "Delete") {
		c.host.view.(interface{ PaintIfDirty() }).PaintIfDirty()
		if at := c.caret; at.item == w.id && at.text == w.editor.Text() && c.deleteBlankRow(at, e.Key == "Backspace") {
			return true
		}
	}
	if w.richText == nil || len(w.flow.lines) == 0 || !c.drawsTextFlow(w) {
		return false
	}
	f := &w.flow
	if e.Kind == fego.TextPreedit {
		f.preedit = e.Text
		w.richText.Refresh()
		return false
	}
	if e.Kind != fego.KeyDown || e.Control || e.Super {
		return false
	}
	if e.Key == "Enter" && !e.Alt && !e.Shift && w.formatted && c.continueList() {
		return true
	}
	if e.Key == "Delete" && !e.Alt && !e.Shift && f.caret.start == f.caret.end {
		c.host.view.(interface{ PaintIfDirty() }).PaintIfDirty()
		text, pos := []rune(w.editor.Text()), f.caret.offset
		if pos > 0 && pos <= len(text) && notebookObjectRune(text[pos-1]) &&
			(pos == len(text) || !notebookObjectRune(text[pos])) {
			c.deleteObject(w, text[pos-1])
			return true
		}
	}
	if e.Alt {
		if e.Key == "Enter" {
			at := f.caret.offset
			text := []rune(w.editor.Text())
			for _, index := range []int{at, at - 1} {
				if index >= 0 && index < len(text) && notebookObjectRune(text[index]) {
					field, caret := w.richText.Bounds(), f.caretRect(at)
					c.openObjectMenu(w, text[index], field.X+caret.X, field.Y+caret.Y+caret.H)
					return true
				}
			}
		}
		return false
	}
	at := f.caret.offset
	switch e.Key {
	case "Home", "End", "ArrowUp", "ArrowDown":
	default:
		return false
	}
	c.host.view.(interface{ PaintIfDirty() }).PaintIfDirty()
	at = f.caret.offset
	row := f.lineAt(at)
	line := f.lines[row]
	target := at
	switch e.Key {
	case "Home":
		target = line.start
	case "End":
		target = line.end
	case "ArrowUp", "ArrowDown":
		next := row - 1
		if e.Key == "ArrowDown" {
			next = row + 1
		}
		if next >= 0 && next < len(f.lines) {
			target = f.positionInLine(next, f.left+f.lineX(line, at))
		}
	}
	anchor := target
	if e.Shift {
		anchor = f.caret.start
		if f.caret.offset == f.caret.start {
			anchor = f.caret.end
		}
	}
	c.flowSelect(anchor, target)
	return true
}

func (c *notebookCanvas) flowCaret() image.Rectangle {
	w := c.focusedEditor()
	if w == nil || w.richText == nil || len(w.flow.lines) == 0 || !c.drawsTextFlow(w) {
		return image.Rectangle{}
	}
	field, caret := w.richText.Bounds(), w.flow.caretRect(w.flow.caret.offset)
	scale := c.scale()
	x, y := int((field.X+caret.X)*scale), int((field.Y+caret.Y)*scale)
	return image.Rect(x, y, x+1, y+int(caret.H*scale))
}

func (a *workspace) filterNotebookClipboard(text string, copy bool) string {
	return a.editingNotebookCanvas().filterClipboard(text, copy)
}

func (c *notebookCanvas) filterClipboard(text string, copy bool) string {
	if c == nil || !c.layer.ContainsFocus() {
		return text
	}
	w := c.focusedEditor()
	if w == nil {
		return text
	}
	if copy {
		var labels map[rune]string
		if b := c.block(w.id); b != nil && len(b.Objects) != 0 {
			labels = b.inlineLabels()
		}
		return notebookPlainText(text, c.host.tr("附件"), labels)
	}
	return strings.Map(func(r rune) rune {
		if notebookObjectRune(r) {
			return -1
		}
		return r
	}, text)
}
