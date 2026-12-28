package app

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

// A newly authorized credential stays in the dialog until Save commits it to the keyring.
func (a *workspace) driveLoginFields(ctx context.Context, p syncPrefs, id, secret, secretRow, appName *ui.Element, route func() syncPrefs, live func() bool, feedback func(string, ui.Color)) (*ui.Element, func(*syncPrefs) string) {
	help := "在Google Cloud启用Drive API。\n创建桌面应用凭据，各设备使用同一应用和账号。"
	if p.Kind == oneDrive {
		help = "在微软应用注册中添加桌面重定向地址http://localhost，授予Files.ReadWrite.AppFolder委托权限。各设备使用同一应用和账号。"
	}
	if p.Kind == baiduDrive {
		help = "在百度网盘开放平台登记回调地址 %s。授权时选中应用专用目录。"
	}
	helpText := a.tr(help)
	if p.Kind == baiduDrive {
		helpText = a.trf(help, baiduCallback)
	}
	secretRow.Hidden(p.Kind == oneDrive)
	authorize := iconButton("open", a.tr("浏览器授权"), nil).Size(30, 30)
	statusWidth := float32(74)
	if a.cfg.language() == "en" {
		statusWidth = 118
	}
	state := ui.Text("").Muted().MinWidth(statusWidth)
	var pending, account string
	var authorizedID, authorizedApp string
	readApp := func() string {
		if appName != nil {
			return strings.TrimSpace(appName.Text())
		}
		return ""
	}
	savedLogin := func() bool {
		return p.KeyRef != "" && p.User == strings.TrimSpace(id.Text()) && p.URL == readApp()
	}
	update := func() {
		if pending != "" || savedLogin() && (p.Kind != baiduDrive || secret.Text() == "") {
			state.SetText(a.tr("已授权")).TextColor(SuccessColor(a.cfg.colorTheme().Background))
		} else {
			state.SetText(a.tr("尚未授权")).Muted()
		}
	}
	changed := func(string) { pending, account, authorizedID, authorizedApp = "", "", "", ""; update() }
	id.OnChange(changed)
	secret.OnChange(changed)
	if appName != nil {
		appName.OnChange(changed)
	}
	update()
	authorize.OnClick(func() {
		q := route()
		q.User, q.File, q.URL = strings.TrimSpace(id.Text()), defaultDriveFile, readApp()
		if err := q.validate(); err != nil {
			feedback(err.Error(), a.cfg.colorTheme().Danger)
			return
		}
		entered := secret.Text()
		authorize.Busy(true).Disabled(true)
		feedback("请在浏览器中完成授权", a.cfg.colorTheme().Text)
		go func() {
			s := entered
			if s == "" && (p.Kind == googleDrive || p.Kind == baiduDrive) && p.User == q.User && p.URL == q.URL && p.KeyRef != "" {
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
				if q.User != strings.TrimSpace(id.Text()) || q.URL != readApp() || entered != secret.Text() || q.Connection != now.Connection || q.proxyURL != now.proxyURL {
					feedback("", a.cfg.colorTheme().Text)
					return
				}
				if err != nil {
					feedback(err.Error(), a.cfg.colorTheme().Danger)
					return
				}
				pending, account, authorizedID, authorizedApp = token, who, q.User, q.URL
				update()
				feedback("授权成功，保存后生效", SuccessColor(a.cfg.colorTheme().Background))
			})
		}()
	})
	read := func(q *syncPrefs) string {
		q.User = strings.TrimSpace(id.Text())
		q.URL = readApp()
		if pending != "" && authorizedID == q.User && authorizedApp == q.URL {
			q.Account = account
			q.GoogleVisible = q.Kind == googleDrive
			if q.User == p.User && q.URL == p.URL && account == p.Account {
				q.PassRef = p.PassRef
			}
			return pending
		}
		if savedLogin() && (q.Kind != baiduDrive || secret.Text() == "") {
			q.KeyRef, q.Account, q.PassRef = p.KeyRef, p.Account, p.PassRef
			q.GoogleVisible = p.GoogleVisible
		}
		return ""
	}
	children := []*ui.Element{ui.WrappedText(helpText).Muted()}
	if p.Kind == googleDrive && !p.GoogleVisible && p.KeyRef != "" {
		children = append(children, ui.WrappedText(a.tr("当前授权使用旧版隐藏目录。重新授权后可使用网盘中的可见目录。")).Muted())
	}
	if appName != nil {
		children = append(children, appName)
	}
	children = append(children, id, secretRow, ui.Row(state, authorize).AlignItems(ui.Center).Gap(6).FillWidth())
	return ui.Column(children...).FillWidth().Gap(10), read
}
