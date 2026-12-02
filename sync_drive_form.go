package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

// A newly authorized credential stays in the dialog until Save commits it to the keyring.
func (a *workspace) driveLoginFields(ctx context.Context, p syncPrefs, id, secret, secretRow *ui.Element, route func() syncPrefs, live func() bool, feedback func(string, bool)) (*ui.Element, func(*syncPrefs) string) {
	help := "在Google Cloud启用Drive API，创建桌面应用OAuth凭据。各设备使用同一应用和账号，备份保存在应用专用目录。"
	if p.Kind == oneDrive {
		help = "在微软应用注册中添加桌面重定向地址http://localhost，授予Files.ReadWrite.AppFolder委托权限。各设备使用同一应用和账号。"
	}
	secretRow.Hidden(p.Kind != googleDrive)
	authorize := iconButton("open", a.tr("浏览器授权"), nil).Size(30, 30)
	state := ui.Text("").Muted()
	var pending, account string
	var authorizedID string
	update := func() {
		label := "尚未授权"
		if pending != "" && authorizedID == strings.TrimSpace(id.Text()) || p.KeyRef != "" && p.User == strings.TrimSpace(id.Text()) {
			label = "已授权"
		}
		state.SetText(a.tr(label))
	}
	changed := func(string) { pending, account, authorizedID = "", "", ""; update() }
	id.OnChange(changed)
	secret.OnChange(changed)
	update()
	authorize.OnClick(func() {
		q := route()
		q.User, q.File = strings.TrimSpace(id.Text()), defaultDriveFile
		if err := q.validate(); err != nil {
			feedback(err.Error(), true)
			return
		}
		entered := secret.Text()
		authorize.Busy(true).Disabled(true)
		feedback("请在浏览器中完成授权", false)
		go func() {
			s := entered
			if s == "" && p.Kind == googleDrive && p.User == q.User && p.KeyRef != "" {
				if old, err := p.credential(""); err == nil {
					var auth driveLogin
					if json.Unmarshal([]byte(old), &auth) == nil {
						s = auth.Secret
					}
				}
			}
			token, who, err := authorizeDrive(ctx, q, s)
			a.post(func() {
				if ctx.Err() != nil || !live() {
					return
				}
				authorize.Busy(false).Disabled(false)
				now := route()
				if q.User != strings.TrimSpace(id.Text()) || entered != secret.Text() || q.Proxy != now.Proxy || q.PreferDirect != now.PreferDirect {
					feedback("", false)
					return
				}
				if err != nil {
					feedback(err.Error(), true)
					return
				}
				pending, account, authorizedID = token, who, q.User
				update()
				feedback("授权成功，保存后生效", false)
			})
		}()
	})
	read := func(q *syncPrefs) string {
		q.User = strings.TrimSpace(id.Text())
		if pending != "" && authorizedID == q.User {
			q.Account = account
			if q.User == p.User && account == p.Account {
				q.PassRef = p.PassRef
			}
			return pending
		}
		if q.User == p.User {
			q.KeyRef, q.Account, q.PassRef = p.KeyRef, p.Account, p.PassRef
		}
		return ""
	}
	return ui.Column(ui.Text(a.tr(help)).Muted().FillWidth(), id, secretRow, ui.Row(state, authorize).Gap(6)).FillWidth().Gap(10), read
}
