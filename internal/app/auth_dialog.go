package app

import (
	"context"
	"errors"
	"runtime"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sshconn"
)

// Mobile provides its own prompts. Linking desktop dialogs pulls in the entire workspace.
const desktopPrompts = runtime.GOOS != "android" && runtime.GOOS != "ios"

type promptWorkspace struct{}
type authReply struct {
	choice  string
	answers []string
}

// Group a server's challenge into one dialog. Concurrent connections wait their
// turn without replacing one another's fields or blocking the UI thread.
func authDialog(ctx context.Context, title, detail string, questions []sshconn.Question, choices []string) (string, []string, error) {
	return authDialogWithPreview(ctx, title, detail, "", questions, choices)
}

func authDialogWithPreview(ctx context.Context, title, detail, preview string, questions []sshconn.Question, choices []string) (string, []string, error) {
	a, _ := ctx.Value(promptWorkspace{}).(*workspace)
	if !desktopPrompts || a == nil {
		return "", nil, errors.New("需要交互式认证")
	}
	var reply authReply
	err := a.waitForDialog(ctx, func() (*ui.Element, error) {
		message := ui.Text(a.tr(detail))
		if len(questions) == 0 {
			message = ui.WrappedText(a.tr(detail)).FillWidth()
		}
		body := ui.Column(message).Gap(10)
		if preview != "" {
			body.Append(ui.ScrollView(ui.WrappedText(preview).SelectableText().FillWidth()).Height(160).FillWidth())
		}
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
			reply = r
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
		return ui.Dialog(a.tr(title), body, buttons...), nil
	})
	if err != nil {
		return "", nil, err
	}
	if reply.choice == "" {
		return "", nil, context.Canceled
	}
	return reply.choice, reply.answers, nil
}

// Serialize interactive prompts. The UI thread publishes the choice on dismissal,
// so a following tool cannot run while the approval dialog is still visible.
func (a *workspace) waitForDialog(ctx context.Context, build func() (*ui.Element, error)) error {
	select {
	case a.promptGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-a.promptGate }()
	done := make(chan error, 1)
	var panel *ui.Element
	if !a.app.Post(func() {
		if a.closed || ctx.Err() != nil || a.isLocked() {
			done <- context.Canceled
			return
		}
		var err error
		panel, err = build()
		if err != nil {
			done <- err
			return
		}
		a.showDialog(panel, func() { done <- nil })
	}) {
		return context.Canceled
	}
	select {
	case <-ctx.Done():
		a.post(func() {
			if panel != nil && a.currentDialog() == panel {
				a.doc.CloseDialog()
			}
		})
		return ctx.Err()
	case err := <-done:
		return err
	}
}
