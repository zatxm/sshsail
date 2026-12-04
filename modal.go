package main

import (
	"image"

	"github.com/zatxm/fego/v26/ui"
)

type modal struct {
	panel     *ui.Element
	dismissed func()
}

func (a *workspace) currentDialog() *ui.Element {
	if n := len(a.dialogs); n > 0 {
		return a.dialogs[n-1].panel
	}
	return nil
}

func (a *workspace) showDialog(panel *ui.Element, dismissed func()) {
	a.closeChatHistory()
	if a.completionOwner != nil {
		a.completionOwner.hideCompletion()
	}
	a.endTitleEdit(true)
	a.dialogs = append(a.dialogs, modal{panel, dismissed})
	a.presentDialog()
}

func (a *workspace) presentDialog() {
	entry := a.dialogs[len(a.dialogs)-1]
	a.terminalCaret = image.Rectangle{}
	a.doc.ShowDialogWithDismiss(entry.panel, func() {
		// Replacing a panel to show a child suspends its dismiss handler.
		if a.currentDialog() != entry.panel {
			return
		}
		a.dialogs[len(a.dialogs)-1] = modal{}
		a.dialogs = a.dialogs[:len(a.dialogs)-1]
		if entry.dismissed != nil {
			entry.dismissed()
		}
		if !a.closed && a.currentDialog() != nil {
			a.presentDialog()
		}
		a.showPendingAppUpdate()
	})
}
