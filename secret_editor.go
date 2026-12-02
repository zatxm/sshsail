package main

import (
	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26/ui"
)

type secretEditor struct {
	*ui.Element
	row, eye             *ui.Element
	showLabel, hideLabel string
	visible              bool
	reveal               func()
	ref, original        string
}

func (a *workspace) secretEditor(field *ui.Element, show, hide string) *secretEditor {
	s := &secretEditor{Element: field.Password(true), showLabel: a.tr(show), hideLabel: a.tr(hide)}
	s.eye = iconButton("eye", s.showLabel, func() {
		s.setVisible(!s.visible)
		if s.visible && s.reveal != nil {
			s.reveal()
		}
	})
	s.row = ui.InputGroup(field, nil, s.eye).FillWidth()
	return s
}

func (s *secretEditor) setVisible(on bool) {
	s.visible = on
	s.Password(!on)
	icon, label := "eye", s.showLabel
	if on {
		icon, label = "eye-off", s.hideLabel
	}
	s.eye.Children(glyph(icon)).Label(label).Tooltip(label)
}

// A previously saved value is loaded only when its eye is opened. Changing
// the account invalidates both the displayed value and any outstanding read.
func (s *secretEditor) bindKeyring(a *workspace, status func(string)) {
	s.reveal = func() {
		if s.Text() != "" || s.ref == "" {
			return
		}
		ref, panel := s.ref, a.currentDialog()
		go func() {
			value, err := keyring.Get(credentialsService, ref)
			a.post(func() {
				if a.isLocked() || a.currentDialog() != panel || s.ref != ref || !s.visible || s.Text() != "" {
					return
				}
				if err != nil {
					s.setVisible(false)
					status(a.tr("无法读取已保存的凭据"))
					return
				}
				s.original = value
				s.SetText(value)
			})
		}()
	}
}

func (s *secretEditor) savedRef(ref, emptyHint string) {
	if s.ref != ref {
		s.setVisible(false)
		if s.ref != "" {
			s.SetText("")
		}
		s.original = ""
		s.ref = ref
	}
	if ref != "" {
		s.Placeholder(savedSecretMask).PersistentPlaceholder(true)
	} else {
		s.Placeholder(emptyHint).PersistentPlaceholder(false)
	}
}

func (s *secretEditor) replacement() string {
	if s.Text() == s.original {
		return ""
	}
	return s.Text()
}
