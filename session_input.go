package main

import (
	"image"

	"github.com/zatxm/fego/v26"
)

func (a *workspace) sessionWantsTextInput() bool {
	if a.active == nil || a.page != "" || a.doc.OverlayOpen() ||
		a.noteLayer.ContainsFocus() || a.aiPaneOpen && a.aiPane.ContainsFocus() ||
		a.monitor != nil && a.monitor.visible && a.monitorPane.ContainsFocus() {
		return false
	}
	if t := a.active.term; t != nil {
		return !t.ended
	}
	r := a.active.remote
	return r != nil && r.live && r.hasDisplay()
}

func (a *workspace) setUIInput(host fego.Host, active bool, caret image.Rectangle) {
	a.uiTyping = active
	// A paint with no editor focused must leave native character events
	// enabled for the terminal or remote desktop.
	if !active && a.sessionWantsTextInput() {
		return
	}
	a.sessionCaret = image.Rectangle{}
	if active {
		if c := a.editingNotebookCanvas(); c != nil {
			if positioned := c.flowCaret(); !positioned.Empty() {
				caret = positioned
			}
		}
	}
	host.TextInput(active, caret)
}

func (a *workspace) syncSessionInput(host fego.Host, scale float32) {
	if a.uiTyping {
		return
	}
	if !a.sessionWantsTextInput() {
		if !a.sessionCaret.Empty() {
			a.sessionCaret = image.Rectangle{}
			host.TextInput(false, image.Rectangle{})
		}
		return
	}
	var caret image.Rectangle
	if t := a.active.term; t != nil {
		r := t.panel.Bounds()
		c := t.screen.Cursor()
		face := t.fontStyle()
		x := int((r.X + termPad + float32(c.X*face.cellWidth)) * scale)
		y := int((r.Y + termPad + float32(c.Y*face.cellHeight)) * scale)
		caret = image.Rect(x, y, x+1, y+int(float32(face.cellHeight)*scale))
	} else {
		// The remote application's caret is not available to the local IME.
		r := a.canvas.Bounds()
		x, y := int(r.X*scale), int(r.Y*scale)
		caret = image.Rect(x, y, x+1, y+1)
	}
	if caret != a.sessionCaret {
		host.TextInput(true, caret)
		a.sessionCaret = caret
	}
}
