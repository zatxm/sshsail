package main

import (
	"reflect"
	"strings"

	"github.com/zatxm/fego/v26"
)

func (n *notesView) onFocus() {
	if n.a.doc.OverlayOpen() || n.a.fileDialogOpen {
		return
	}
	if !n.dirty {
		lib, err := readNoteLibrary(n.file)
		if err != nil {
			n.message(err.Error())
			return
		}
		if !reflect.DeepEqual(lib, n.lib) {
			n.lib = lib
			n.a.renderSessionNotes()
			n.a.refreshActions()
			n.restore(n.base.ID)
			if !lib.folderExists(n.folder) {
				n.folder = ""
			}
			n.build()
		}
	}
	if !n.usesNotebook() {
		n.refreshLinks()
	}
}

func (n *notesView) editorKey(e fego.Event) bool {
	if n.notebook != nil {
		return n.notebookEvent(e)
	}
	if n.findOpen && e.Kind == fego.KeyDown && strings.EqualFold(e.Key, "Escape") {
		n.toggleFind()
		return true
	}
	if n.base.ID == "" || (e.Kind != fego.KeyDown && e.Kind != fego.KeyUp) || !(e.Control || e.Super) || e.Shift || e.Alt {
		return false
	}
	switch strings.ToLower(e.Key) {
	case "s":
		if e.Kind == fego.KeyDown {
			n.flush()
		}
		return true
	case "f":
		if e.Kind == fego.KeyDown {
			n.toggleFind()
		}
		return true
	}
	return false
}
func (n *notesView) toggleFind() {
	if !n.flush() {
		return
	}
	n.findOpen = !n.findOpen
	if n.findOpen && n.mode == 1 {
		n.mode = 0
	}
	n.build()
}
