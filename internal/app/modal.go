package app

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
	if theme := a.cfg.colorTheme(); darkColor(theme.Background) {
		panel.Background(theme.Raised)
	}
	a.closeChatPopup()
	a.setNotebookCursor("")
	if a.completionOwner != nil {
		a.completionOwner.hideCompletion()
	}
	a.endTitleEdit(true)
	a.dialogs = append(a.dialogs, modal{panel, dismissed})
	a.presentDialog()
}

func (a *workspace) presentDialog() {
	entry := a.dialogs[len(a.dialogs)-1]
	if a.modalBackdrop != nil && len(a.dialogs) > 1 {
		a.modalBackdrop.Children().Hidden(true)
	}
	a.sessionCaret = image.Rectangle{}
	a.doc.ShowDialogWithDismiss(entry.panel, func() {
		// Replacing a panel to show a child suspends its dismiss handler.
		if a.currentDialog() != entry.panel {
			return
		}
		a.dialogs[len(a.dialogs)-1] = modal{}
		a.dialogs = a.dialogs[:len(a.dialogs)-1]
		if a.modalBackdrop != nil && len(a.dialogs) > 0 {
			a.modalBackdrop.Children().Hidden(true)
		}
		if entry.dismissed != nil {
			entry.dismissed()
		}
		if !a.closed && a.currentDialog() != nil {
			a.presentDialog()
		}
		a.showPendingAppUpdate()
	})
	if a.modalBackdrop != nil && a.currentDialog() == entry.panel && len(a.dialogs) > 1 {
		parents := make([]*ui.Element, 0, len(a.dialogs)-1)
		for _, parent := range a.dialogs[:len(a.dialogs)-1] {
			parents = append(parents, parent.panel)
		}
		a.modalBackdrop.Children(parents...).Hidden(false)
	}
}
