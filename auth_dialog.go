package main

import (
	"context"
	"errors"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sshconn"
)

type promptWorkspace struct{}
type authReply struct {
	choice  string
	answers []string
}

// Group a server's challenge into one dialog. Concurrent connections wait their
// turn without replacing one another's fields or blocking the UI thread.
func authDialog(ctx context.Context, title, detail string, questions []sshconn.Question, choices []string) (string, []string, error) {
	a, _ := ctx.Value(promptWorkspace{}).(*workspace)
	if a == nil {
		return "", nil, errors.New("需要交互式认证")
	}
	select {
	case a.promptGate <- struct{}{}:
	case <-ctx.Done():
		return "", nil, ctx.Err()
	}
	defer func() { <-a.promptGate }()
	done := make(chan authReply, 1)
	var panel *ui.Element
	a.post(func() {
		if ctx.Err() != nil || a.isLocked() {
			select {
			case done <- authReply{}:
			default:
			}
			return
		}
		body := ui.Column(ui.Text(a.tr(detail))).Gap(10)
		var entries []*ui.Element
		for _, q := range questions {
			input := ui.TextInput("")
			field := input
			if q.Secret {
				field = a.secretEditor(input, "显示密码", "隐藏密码").row
			}
			entries = append(entries, input)
			body.Append(ui.Field(q.Text, field, ""))
		}
		var buttons []*ui.Element
		buttons = append(buttons, ui.Button(a.tr("取消"), a.doc.CloseDialog))
		answer := func(choice string) {
			r := authReply{choice: choice}
			for _, e := range entries {
				r.answers = append(r.answers, e.Text())
				e.SetText("")
			}
			done <- r
			a.doc.CloseDialog()
		}
		for i, choice := range choices {
			fn := func() { answer(choice) }
			if i == len(choices)-1 {
				buttons = append(buttons, ui.PrimaryButton(a.tr(choice), fn))
			} else {
				buttons = append(buttons, ui.Button(a.tr(choice), fn))
			}
		}
		if len(entries) > 0 && len(choices) == 1 {
			entries[len(entries)-1].OnSubmit(func() { answer(choices[0]) })
		}
		panel = ui.Dialog(a.tr(title), body, buttons...)
		a.showDialog(panel, func() {
			select {
			case done <- authReply{}:
			default:
			}
		})
	})
	select {
	case <-ctx.Done():
		a.post(func() {
			if a.currentDialog() == panel && panel != nil {
				a.doc.CloseDialog()
			}
		})
		return "", nil, ctx.Err()
	case r := <-done:
		if r.choice == "" {
			return "", nil, context.Canceled
		}
		return r.choice, r.answers, nil
	}
}
