package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sshconn"
)

// Display a saved credential without placing its value in the editor or clipboard.
const savedSecretMask = "••••••••"

func systemPrompt(ctx context.Context, kind, title, prompt string) (string, error) {
	if !desktopPrompts {
		return "", errors.New("需要交互式认证")
	}
	opts := []zenity.Option{zenity.Title(title), zenity.Context(ctx)}
	switch kind {
	case "password", "passphrase":
		if a, _ := ctx.Value(promptWorkspace{}).(*workspace); a != nil {
			label := "密码"
			if kind == "passphrase" {
				label = "私钥口令"
			}
			_, answers, err := authDialog(ctx, title, prompt, []sshconn.Question{{Text: connectionText(ctx, label), Secret: true}}, []string{"确定"})
			if err != nil {
				return "", err
			}
			return answers[0], nil
		}
		return askpassPassword(ctx, kind, title, prompt)
	case "confirm":
		return "yes", zenity.Question(prompt, opts...)
	case "text":
		return zenity.Entry(prompt, opts...)
	case "info":
		return "", zenity.Info(prompt, opts...)
	default:
		return zenity.Entry(prompt, append(opts, zenity.HideText())...)
	}
}

func (a *workspace) chooseFile(title, action, start string, chosen func(string)) {
	a.filePicker(title, action, start, false, chosen)
}
func (a *workspace) filePicker(title, action, start string, save bool, chosen func(string), extra ...zenity.Option) {
	a.pickFile(title, action, start, save, chosen, nil, extra...)
}

func (a *workspace) pickFile(title, action, start string, save bool, chosen func(string), rejected func(string), extra ...zenity.Option) {
	a.pickFiles(a.ctx, title, action, start, save, false, func(names []string) { chosen(names[0]) }, rejected, extra...)
}

func (a *workspace) pickFiles(ctx context.Context, title, action, start string, save, multiple bool, chosen func([]string), rejected func(string), extra ...zenity.Option) {
	reject := func(reason string) {
		if rejected != nil {
			rejected(reason)
		}
	}
	if a.fileDialogOpen {
		reject("请先关闭当前弹窗")
		return
	}
	options := []zenity.Option{
		zenity.Title(title), zenity.OKLabel(action), zenity.CancelLabel(a.tr("取消")),
		zenity.Context(ctx), zenity.Modal(), zenity.ShowHidden(),
	}
	if start != "" {
		dir := filepath.Clean(start)
		if !save && !strings.HasSuffix(dir, string(os.PathSeparator)) {
			dir += string(os.PathSeparator)
		}
		options = append(options, zenity.Filename(dir))
	}
	if parent := a.fileDialogParent(); parent != nil {
		options = append(options, zenity.Attach(parent))
	}
	choose := zenity.SelectFile
	if save {
		choose = zenity.SelectFileSave
		options = append(options, zenity.ConfirmOverwrite())
	}
	options = append(options, extra...)
	a.fileDialogOpen = true
	dialog, tab := a.currentDialog(), a.active
	go func() {
		var names []string
		var err error
		if multiple {
			names, err = zenity.SelectFileMultiple(options...)
		} else {
			var name string
			name, err = choose(options...)
			names = []string{name}
		}
		a.post(func() {
			a.fileDialogOpen = false
			defer a.showPendingAppUpdate()
			if ctx.Err() != nil || a.isLocked() || a.currentDialog() != dialog || (dialog == nil && a.active != tab) || errors.Is(err, zenity.ErrCanceled) || (err == nil && (len(names) == 0 || names[0] == "")) {
				reject("已取消选择，未开始传输")
				return
			}
			if err != nil {
				reject("无法选择文件")
				a.showDialog(ui.Dialog(a.tr("无法选择文件"), ui.WrappedText(err.Error()).TextColor(a.cfg.colorTheme().Danger), ui.Button(a.tr("关闭"), a.doc.CloseDialog)), nil)
				return
			}
			chosen(names)
		})
	}()
}

func (a *workspace) deleteButton(action func()) *ui.Element {
	return ui.PrimaryButton(a.tr("确定"), action).Background(a.cfg.colorTheme().Danger)
}

func (a *workspace) deleteDialog(target string, detail, confirm *ui.Element) *ui.Element {
	body := ui.Column(ui.Text(a.trf("确定删除%s？", target))).FillWidth().Gap(8)
	if detail != nil {
		body.Append(detail)
	}
	return ui.Dialog(a.tr("删除"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm)
}
