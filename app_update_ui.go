package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"go.uber.org/zap"
)

type appUpdatePhase uint8

const (
	updateIdle appUpdatePhase = iota
	updateDownloading
	updateInstalling
	updateInstalled
)

const appUpdateCheckHours = 6

type appUpdateState struct {
	release      appUpdate
	phase        appUpdatePhase
	checking     bool
	prompt       bool
	nextCheck    time.Time
	checkErr     error
	installErr   error
	savedPath    string
	installedExe string
	progress     appUpdateProgress
}

func (u *appUpdateState) canCheck() bool {
	return !u.checking && u.phase == updateIdle
}

func (a *workspace) appUpdateSection() (*ui.Element, func()) {
	label := a.tr("自动更新")
	hint := a.trf("开启时和每次启动时检查，运行期间每%d小时检查一次。确认更新后自动下载、安装并重启。", appUpdateCheckHours)
	auto := ui.Switch("", a.cfg.AutoCheckUpdates).Label(label).Tooltip(hint)
	timing := ui.WrappedText(hint).Muted().FontSize(13)
	auto.OnToggle(func(on bool) {
		next := a.cfg
		next.AutoCheckUpdates = on
		if !a.savePreferences(next) {
			auto.SetChecked(a.cfg.AutoCheckUpdates)
			return
		}
		timing.Hidden(!on)
		if on {
			a.checkAppUpdate(true)
		} else {
			a.update.prompt = false
		}
	})
	autoRow := ui.Row(glyph("refresh"), ui.Column(ui.Text(label), timing).Gap(4).Grow(1), auto).
		Gap(12).Padding(8, 18).MinHeight(52).FillWidth()
	proxyRow, refreshProxy := a.appUpdateProxyRow()

	current := ui.Column(ui.Text(a.tr("当前版本")).Muted().FontSize(13), ui.Text(version).Bold()).Gap(4).Grow(1)
	check := ui.Button(a.tr("检查更新"), func() {
		if a.update.phase == updateInstalled {
			a.restartAfterUpdate()
			return
		}
		a.checkAppUpdate(false)
	})
	var message string
	statusLabel := a.tr("更新状态")
	folder := iconButton("folder", a.tr("打开下载文件夹"), func() {
		if path := a.update.savedPath; path != "" {
			go func() {
				if err := openDirectory(filepath.Dir(path)); err != nil {
					a.post(func() { a.notice(a.trf("无法打开文件夹：%s", err.Error())) })
				}
			}()
		}
	})
	status := iconButton("info", statusLabel, func() {
		folder.Hidden(a.update.savedPath == "" || a.update.installErr == nil)
		a.showDialog(ui.Dialog(statusLabel, ui.WrappedText(message),
			folder, ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(500), nil)
	})
	versions := ui.Row(glyph("info"), current, status, check).Gap(10).Padding(12, 18).FillWidth()
	refresh := func() {
		u := &a.update
		auto.SetChecked(a.cfg.AutoCheckUpdates)
		timing.Hidden(!a.cfg.AutoCheckUpdates)
		refreshProxy()
		working := u.phase == updateDownloading || u.phase == updateInstalling
		check.Busy(u.checking || working).Disabled(u.checking || working).SetText(a.tr("检查更新"))
		if u.phase == updateInstalled {
			check.SetText(a.tr("重启"))
		}
		message = ""
		switch {
		case u.installErr != nil:
			message = a.trf("更新失败：%s", a.tr(u.installErr.Error()))
		case u.checkErr != nil:
			message = a.trf("检查更新失败：%s", a.tr(u.checkErr.Error()))
		case u.phase == updateDownloading:
			message = a.tr("正在下载并校验安装包")
		case u.phase == updateInstalling:
			message = a.tr("正在安装更新")
		case u.phase == updateInstalled:
			message = a.tr("更新已安装，重启后生效。")
		case u.release.Newer && u.release.Asset.Name == "":
			message = a.tr("适用于此设备的安装包暂不可下载，请稍后重试。")
		case !u.release.Newer && u.release.Version != "":
			message = a.tr("当前没有可用的更新。")
		}
		status.Hidden(message == "" || working)
		check.Tooltip("")
		if working {
			check.Tooltip(message)
		}
	}
	refresh()
	return settingsSection(a.tr("应用更新"), settingsCard(autoRow, proxyRow, versions)), refresh
}

func (a *workspace) appUpdateProxyRow() (*ui.Element, func()) {
	label, title := a.tr("代理"), a.tr("设置更新代理")
	toggle := ui.Switch("", false).Label(label)
	address := ui.WrappedText("").FillWidth().Muted().FontSize(13)
	edit := iconButton("edit", title, nil)
	refresh := func() {
		on := a.cfg.UpdateProxy != ""
		toggle.SetChecked(on)
		address.SetText(a.cfg.UpdateProxy).Hidden(!on)
		edit.Hidden(!on)
	}
	save := func(value string) bool {
		next := a.cfg
		next.UpdateProxy = value
		ok := value == a.cfg.UpdateProxy || a.savePreferences(next)
		refresh()
		return ok
	}
	open := func() {
		field := ui.TextInput(a.cfg.UpdateProxy).FloatingLabel(a.tr("代理地址")).
			Placeholder("socks5://127.0.0.1:1081").PersistentPlaceholder(true).FillWidth()
		status := ui.WrappedText("").FillWidth().TextColor(a.cfg.colorTheme().Danger).Hidden(true)
		confirm := func() {
			value := strings.TrimSpace(field.Text())
			if _, err := httpProxyURL(value); err != nil {
				status.SetText(a.tr(err.Error())).Hidden(false)
			} else if save(value) {
				a.doc.CloseDialog()
			}
		}
		field.OnSubmit(confirm)
		a.showDialog(ui.Dialog(title, ui.Column(field, status),
			ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), confirm)).Width(460), nil)
	}
	edit.OnClick(open)
	toggle.OnToggle(func(on bool) {
		if on {
			toggle.SetChecked(false)
			open()
		} else {
			save("")
		}
	})
	info := ui.Column(ui.Text(label), address).Gap(4).Grow(1)
	return ui.Row(glyph("port"), info, edit, toggle).Gap(12).Padding(8, 18).MinHeight(52).FillWidth(), refresh
}

func (a *workspace) openUpdateNotes() {
	if address := a.update.release.NotesURL; address != "" {
		if err := openBrowserURL(address); err != nil {
			a.notice(a.trf("无法打开链接：%s", err.Error()))
		}
	}
}

func (a *workspace) refreshAppUpdate() {
	if a.preferences != nil && a.preferences.refreshUpdate != nil {
		a.preferences.refreshUpdate()
	}
}

func (a *workspace) tickAppUpdate(now time.Time) {
	if a.cfg.AutoCheckUpdates && !a.isLocked() && !now.Before(a.update.nextCheck) {
		a.checkAppUpdate(true)
	}
}

func (a *workspace) checkAppUpdate(automatic bool) {
	if !a.update.canCheck() {
		return
	}
	u := &a.update
	u.checking, u.checkErr, u.installErr = true, nil, nil
	u.nextCheck = time.Now().Add(appUpdateCheckHours * time.Hour)
	a.refreshAppUpdate()
	proxy := a.cfg.UpdateProxy
	go func() {
		var format string
		if runtime.GOOS == "linux" {
			executable, _ := os.Executable()
			osRelease, err := os.ReadFile("/etc/os-release")
			if err != nil {
				osRelease, _ = os.ReadFile("/usr/lib/os-release")
			}
			format = linuxUpdateFormat(executable, string(osRelease))
		}
		var result appUpdate
		client, release, err := appUpdateClient(proxy)
		if err == nil {
			defer release()
			result, err = fetchAppUpdate(a.ctx, client, updateLatestAPI, version, runtime.GOOS, runtime.GOARCH, format)
		}
		if err != nil && a.ctx.Err() == nil {
			zap.L().Warn("检查应用更新失败", zap.Error(err))
		}
		a.post(func() {
			u := &a.update
			u.checking, u.checkErr = false, err
			if err == nil {
				u.release = result
				if automatic {
					u.prompt = result.Asset.Name != "" && a.cfg.AutoCheckUpdates
				} else {
					u.prompt = !result.Newer || result.Asset.Name != ""
				}
			}
			a.refreshAppUpdate()
			a.showPendingAppUpdate()
		})
	}()
}

func (a *workspace) showPendingAppUpdate() {
	u := &a.update
	if !u.prompt || !u.canCheck() || a.closed ||
		a.isLocked() || a.currentDialog() != nil || a.fileDialogOpen {
		return
	}
	u.prompt = false
	if !u.release.Newer {
		a.showDialog(ui.Dialog(a.tr("检查更新"),
			ui.WrappedText(a.tr("当前没有可用的更新。")),
			ui.PrimaryButton(a.tr("确定"), a.doc.CloseDialog)).Width(420), nil)
		return
	}
	body := ui.Column(
		ui.Text(version+" → "+u.release.Version).Bold(),
		ui.Column(
			ui.WrappedText(a.tr("确认后将自动下载并安装。系统可能要求授权。")),
			ui.WrappedText(a.tr("更新会关闭当前会话，安装成功后自动重启。")),
		).Gap(4).FillWidth(),
	).Gap(10).FillWidth()
	notes := iconButton("file-link", a.tr("查看版本说明"), a.openUpdateNotes).Hidden(u.release.NotesURL == "")
	a.showDialog(ui.Dialog(a.tr("更新SshSail"), body,
		notes,
		ui.Button(a.tr("稍后"), a.doc.CloseDialog),
		ui.PrimaryButton(a.tr("更新"), a.startAppUpdate)).Width(550), nil)
}

func (a *workspace) startAppUpdate() {
	u := &a.update
	if !u.canCheck() || u.release.Asset.Name == "" || a.isLocked() {
		return
	}
	if a.notes != nil && !a.notes.flush() {
		return
	}
	target := u.release
	executable, err := os.Executable()
	if err != nil {
		a.appUpdateFailed(err)
		return
	}
	u.phase, u.installErr, u.checkErr = updateDownloading, nil, nil
	a.doc.CloseDialog()
	a.refreshAppUpdate()
	a.update.progress.show(a.tr("正在下载并校验安装包"), a.tr("关闭"))
	proxy := a.cfg.UpdateProxy
	go func() {
		client, release, err := appUpdateClient(proxy)
		if err != nil {
			a.post(func() { a.appUpdateFailed(err) })
			return
		}
		defer release()
		dir, err := os.MkdirTemp("", "sshsail-update-*")
		if err != nil {
			a.post(func() { a.appUpdateFailed(err) })
			return
		}
		path := filepath.Join(dir, target.Asset.Name)
		report := func(percent int) {
			a.post(func() {
				if a.update.phase == updateDownloading {
					a.update.progress.set(percent)
				}
			})
		}
		if err := downloadAppUpdate(a.ctx, client, target.Asset, path, report); err != nil {
			removeAppInstaller(path)
			a.post(func() { a.appUpdateFailed(err) })
			return
		}
		a.post(func() { a.installAppUpdate(path, executable, target.Version) })
	}()
}

func (a *workspace) installAppUpdate(path, executable, latest string) {
	u := &a.update
	removeAppInstaller(u.savedPath)
	u.savedPath = path
	if a.notes != nil && !a.notes.flush() {
		a.appUpdateFailed(errors.New("请先保存笔记再更新。"))
		return
	}
	u.phase = updateInstalling
	u.progress.title.SetText(a.tr("正在安装更新"))
	u.progress.set(100)
	a.refreshAppUpdate()
	message := a.tr("安装更新失败，可使用已下载的安装包重试。")
	go func() {
		quit, err := applyAppInstaller(path, executable, latest, message)
		if err == nil && !quit {
			removeAppInstaller(path)
		}
		a.post(func() {
			u.progress.hide()
			if err != nil {
				a.appUpdateFailed(err)
			} else if quit {
				a.saveWindowState()
				a.app.Quit()
			} else {
				u.phase, u.savedPath = updateInstalled, ""
				u.installedExe = executable
				a.refreshAppUpdate()
				a.restartAfterUpdate()
			}
		})
	}()
}

func (a *workspace) restartAfterUpdate() {
	if a.notes != nil && !a.notes.flush() {
		return
	}
	a.saveWindowState()
	if err := a.beginRestart(a.update.installedExe); err != nil {
		a.showNotice(a.trf("重启应用失败：%s", err.Error()))
	}
}

func (a *workspace) appUpdateFailed(err error) {
	u := &a.update
	u.progress.hide()
	u.phase, u.installErr = updateIdle, err
	zap.L().Warn("应用更新失败", zap.Error(err))
	a.refreshAppUpdate()
	a.showNotice(a.tr("更新失败，请在通用设置中查看。"))
}
