package main

import (
	"context"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

// OpenSSH starts its askpass helper in a separate process without a workspace.
func askpassPassword(ctx context.Context, kind, title, prompt string) (string, error) {
	lang, _ := ctx.Value(connectionLocale{}).(string)
	a := workspace{cfg: Settings{Language: lang}}
	app := fego.NewAppWithOptions(fego.AppOptions{Name: appName, ID: "io.github.zatxm.SshSail.Askpass"})
	var windowErr error
	var answer string
	var accepted bool
	app.WhenReady(func() {
		label, show, hide := "密码", "显示密码", "隐藏密码"
		if kind == "passphrase" {
			label, show, hide = "私钥口令", "显示私钥口令", "隐藏私钥口令"
		}
		entry := a.secretEditor(ui.TextInput("").FloatingLabel(a.tr(label)), show, hide)
		submit := func() { answer = entry.Text(); accepted = true; entry.SetText(""); app.Quit() }
		entry.OnSubmit(submit)
		actions := ui.Row(ui.Button(a.tr("取消"), app.Quit), ui.PrimaryButton(a.tr("确定"), submit)).Gap(8)
		root := ui.Column(ui.ScrollView(ui.Text(prompt)).Grow(1), entry.row, actions).Gap(12).Padding(16)
		_, windowErr = app.NewWindow(fego.WindowOptions{Title: title, Width: 480, Height: 230, Content: ui.View(root)})
		if windowErr != nil {
			app.Quit()
		}
	})
	stop := context.AfterFunc(ctx, app.Quit)
	defer stop()
	if err := app.Run(); err != nil {
		return "", err
	}
	if windowErr != nil {
		return "", windowErr
	}
	if !accepted {
		return "", context.Canceled
	}
	return answer, nil
}
