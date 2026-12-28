package app

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) hostKeyFields() (*ui.Element, func() hostExportKeys, func(hostExportKeys)) {
	field := func(label string) *secretEditor {
		return a.secretEditor(ui.TextInput("").FloatingLabel(a.tr(label)).Grow(1), "显示密钥", "隐藏密钥")
	}
	key, secret, data := field("Key"), field("Secret"), field("数据加密密钥")
	return ui.Column(key.row, secret.row, data.row).Gap(12).FillWidth(),
		func() hostExportKeys { return hostExportKeys{key.Text(), secret.Text(), data.Text()} },
		func(k hostExportKeys) {
			key.setVisible(false)
			secret.setVisible(false)
			data.setVisible(false)
			key.SetText(k.Key)
			secret.SetText(k.Secret)
			data.SetText(k.DataKey)
		}
}

func (a *workspace) editHostExportKeys() {
	fields, values, set := a.hostKeyFields()
	status := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).FillWidth().Hidden(true)
	hint := ui.WrappedText(a.tr("三项密钥需一起保存。更换后，旧文件仍需原密钥才能导入。")).Muted().FontSize(13).FillWidth()
	cfg := a.cfg
	save := ui.PrimaryButton(a.tr("保存"), nil)
	generate := ui.Button(a.tr("自动生成"), func() { set(generateHostKeys()); status.Hidden(true) })
	busy := func(on bool) { save.Busy(on).Disabled(on); generate.Disabled(on); fields.Disabled(on) }
	panel := ui.Dialog(a.tr("主机导出密钥"), ui.Column(fields, hint, status).Gap(12).FillWidth(), generate, ui.Button(a.tr("取消"), a.doc.CloseDialog), save).Width(480)
	save.OnClick(func() {
		keys := values()
		busy(true)
		go func() {
			next, err := saveExportKeys(cfg.ExportKeyRef, keys)
			a.post(func() {
				if err == nil {
					a.cfg = next
				}
				if a.currentDialog() != panel || a.isLocked() {
					return
				}
				busy(false)
				if err != nil {
					status.SetText(a.tr(err.Error())).Hidden(false)
					return
				}
				a.doc.CloseDialog()
				a.noticeSuccess(a.tr("已保存主机导出密钥"))
			})
		}()
	})
	a.showDialog(panel, func() { set(hostExportKeys{}) })
	if cfg.ExportKeyRef != "" {
		busy(true)
		go func() {
			keys, err := cfg.exportKeys()
			a.post(func() {
				if a.currentDialog() != panel || a.isLocked() {
					return
				}
				busy(false)
				if err != nil {
					status.SetText(a.tr(err.Error())).Hidden(false)
					return
				}
				set(keys)
			})
		}()
	}
}

func (a *workspace) hostImportItem(group string) ui.MenuItem {
	return ui.MenuItem{Label: a.tr("导入"), Action: func() { a.importHostDialog(group) }}
}
func (a *workspace) hostExportItem(group, name string) ui.MenuItem {
	disabled := true
	for _, p := range a.cfg.Hosts {
		if (group == "" || noteInFolder(p.Group, group)) && (name == "" || name == p.Name) {
			disabled = false
			break
		}
	}
	return ui.MenuItem{Label: a.tr("导出"), Disabled: disabled, Action: func() {
		b := a.cfg.selectHosts(group, name)
		if len(b.Hosts) > 0 {
			a.exportHostDialog(b)
		}
	}}
}

func (a *workspace) exportHostDialog(b HostBundle) {
	plain := ui.Button(a.tr("原文导出"), nil)
	hasKeys := safeID(a.cfg.ExportKeyRef)
	sealed := ui.PrimaryButton(a.tr("加密导出"), nil).Disabled(!hasKeys)
	if !hasKeys {
		sealed.Tooltip(a.tr("请先在「设置 → 安全 → 主机导出密钥」中配置三项密钥"))
	}
	label := a.tr("前往安全设置")
	link := ui.RichText(ui.Span{Text: label, Color: a.cfg.colorTheme().Accent}).FontSize(13)
	security := ui.Row(link, sizedGlyph("right", 14)).Gap(4).Height(30).Label(label).OnClick(func() {
		a.doc.CloseDialog()
		a.securityPage()
	})
	summary := ui.Text(a.trf("%d 台主机 · %d 个目录", len(b.Hosts), len(b.Folders))).Bold()
	note := ui.WrappedText(a.tr("原文导出不含密码、验证码、私钥和登录后命令。") + "\n" +
		a.tr("加密导出保留这些信息，导入时需要全部三项密钥。")).Muted().FontSize(13).FillWidth()
	status := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).FillWidth().Hidden(true)
	body := ui.Column(ui.Row(summary.Grow(1), security).FillWidth(), note, status).Gap(8).FillWidth()
	panel := ui.Dialog(a.tr("导出主机"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), plain, sealed).Width(480)
	ctx, cancel := context.WithCancel(a.connectionContext())
	export := func(encrypted bool) {
		cfg := a.cfg
		status.Hidden(true)
		a.filePicker(a.tr("导出主机"), a.tr("保存"), "sshsail-hosts.json", true, func(file string) {
			busy := func(on bool) {
				plain.Busy(on && !encrypted).Disabled(on)
				sealed.Busy(on && encrypted).Disabled(on || !hasKeys)
				security.Disabled(on)
			}
			busy(true)
			go func() {
				var keys *hostExportKeys
				var err error
				if encrypted {
					keys = new(hostExportKeys)
					*keys, err = cfg.exportKeys()
				}
				if err == nil {
					var data []byte
					data, err = cfg.encodeHosts(b, keys, func(name string) (string, error) {
						return systemPrompt(ctx, "passphrase", connectionText(ctx, "私钥口令"), name)
					})
					if err == nil && ctx.Err() == nil {
						err = writeAtomic(file, bytes.NewReader(data))
					}
					clear(data)
				}
				a.post(func() {
					if a.currentDialog() != panel || a.isLocked() {
						return
					}
					busy(false)
					if errors.Is(err, context.Canceled) {
						return
					}
					if err != nil {
						status.SetText(a.tr(err.Error())).Hidden(false)
						return
					}
					a.doc.CloseDialog()
					a.noticeSuccess(a.trf("已导出 %d 台主机", len(b.Hosts)))
				})
			}()
		})
	}
	plain.OnClick(func() { export(false) })
	sealed.OnClick(func() { export(true) })
	a.showDialog(panel, cancel)
}

var hostImportFiles = map[string]string{
	"PuTTY":                  ".reg / Sessions",
	"Xshell":                 ".xsh / .xts",
	xshellFolder:             "Sessions",
	"MobaXterm":              ".mxtsessions / .ini",
	"WindTerm":               "user.sessions",
	"Electerm":               "JSON",
	"Netcatty":               "CSV",
	"SecureCRT":              ".ini / Sessions",
	"FinalShell":             "conn / *_connect_config.json",
	"Xterminal":              "Xterminal / local-store.db",
	"XPipe":                  "storage / vault",
	"Tabby":                  "config.yaml",
	"WinSCP":                 "WinSCP.ini",
	"Remote Desktop Manager": "JSON / XML / CSV",
	"UniTerm":                ".utm",
	"mRemoteNG":              "confCons.xml",
	"Motty":                  "JSON",
	"Remmina":                ".remmina",
	"ServerBox":              "JSON / GZIP",
}

func hostImportRow(field, action, alternate *ui.Element) *ui.Element {
	// The floating label sits above the field's 42 dp frame.
	return ui.Row(field.Grow(1), action.Height(42), alternate.Height(42)).AlignItems(ui.End).Gap(8).FillWidth()
}

func (a *workspace) importHostDialog(group string) {
	kind := ui.Select(a.trOptions(hostImportTypes), 0).FloatingLabel(a.tr("导入类型"))
	target := a.tr("按文件中的目录导入，同一连接只保留一份。")
	if group != "" {
		target = a.trf("全部导入到「%s」，跳过已有连接。", group)
	}
	pathLabel := ui.Text("").Clip().Muted().Hidden(true).FillWidth()
	hint := ui.WrappedText("").Muted().FontSize(13).FillWidth()
	status := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true).FillWidth()
	summary := ui.WrappedText("").FillWidth().Hidden(true)
	destination := ui.Text(target).Clip().Tooltip(target).FillWidth()
	fields, values, set := a.hostKeyFields()
	choose := iconButton("folder-open", a.tr("选择文件"), nil)
	folder := iconButton("upload-folder", a.tr("选择文件夹"), nil)
	unlock := ui.Button(a.tr("验证密钥"), nil)
	retry := ui.Column(fields, unlock).Gap(10).FillWidth().Hidden(true)
	pass := a.secretEditor(ui.TextInput("").Grow(1), "显示密码", "隐藏密码")
	unlockFile := ui.Button(a.tr("解锁"), nil)
	skip := ui.Button(a.tr("仅导入连接"), nil)
	passwordRow := hostImportRow(pass.row, unlockFile, skip).Hidden(true)
	savePasswords := ui.Checkbox("", false).Hidden(true)
	confirm := ui.PrimaryButton(a.tr("导入"), nil).Disabled(true)
	body := ui.Column(hostImportRow(kind, choose, folder), hint, pathLabel, destination, status, retry, passwordRow, summary, savePasswords).Gap(12).FillWidth()
	panel := ui.Dialog(a.tr("导入主机"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(510)
	var b HostBundle
	var path string
	var optional, busyNow bool
	clearPass := func() {
		pass.SetText("")
		pass.setVisible(false)
	}
	busy := func(on bool) {
		busyNow = on
		pass.Disabled(on)
		unlockFile.Busy(on).Disabled(on)
		skip.Disabled(on)
		savePasswords.Disabled(on)
		kind.Disabled(on)
		choose.Disabled(on)
		folder.Disabled(on)
		unlock.Busy(on).Disabled(on)
		fields.Disabled(on)
		confirm.Disabled(on || len(b.Hosts) == 0)
	}
	reset := func(i int) {
		path = ""
		optional = false
		clearPass()
		passwordRow.Hidden(true)
		savePasswords.SetChecked(false).Hidden(true)
		b = HostBundle{}
		pathLabel.Hidden(true)
		hint.Hidden(false)
		destination.Hidden(false)
		status.Hidden(true)
		summary.Hidden(true)
		retry.Hidden(true)
		set(hostExportKeys{})
		confirm.Disabled(true)
		source := hostImportTypes[i]
		choose.Hidden(source == xshellFolder || source == "XPipe")
		folder.Hidden(!hostFolderSource(source))
		note := a.tr("第三方配置仅导入连接信息，密码和私钥需重新设置。")
		pass.FloatingLabel(a.tr("导出密码"))
		switch source {
		case "SshSail":
			note = a.tr("选择 SshSail 导出的 JSON 文件。加密文件会先尝试使用本机密钥。")
		case "Motty":
			note = a.tr("加密文件需要输入 Motty 导出时设置的密码。")
		case "Tabby":
			pass.FloatingLabel(a.tr("主密码"))
			note = a.tr("如有保险库，可用 Tabby 主密码解锁。")
		case "UniTerm":
			note = a.tr("加密的登录密码可用 UniTerm 导出密码解锁。")
		case "WindTerm":
			pass.FloatingLabel(a.tr("主密码"))
			note = a.tr("如需用主密码解锁，请选择包含 user.config 和 terminal 的配置目录。")
		case "Electerm", "Netcatty":
			note = a.tr("可选择保存文件中的明文登录密码。请妥善保管源文件。")
		}
		if hostImportFiles[source] != "" {
			note = hostImportFiles[source] + " · " + note
		}
		hint.SetText(note)
	}
	kind.OnSelect(reset)
	reset(0)
	read := func(input hostSourceInput) {
		if busyNow {
			return
		}
		clearPass()
		savePasswords.Hidden(true).SetChecked(false)
		source, file := hostImportTypes[kind.Selected()], path
		b = HostBundle{}
		busy(true)
		status.Hidden(true)
		summary.SetText(a.tr("正在读取主机配置…")).Hidden(false)
		pathLabel.SetText(filepath.Base(file)).Tooltip(file).Hidden(false)
		go func() {
			unlocking := input.password != ""
			bundle, skipped, err := readHostSource(source, file, input)
			a.post(func() {
				if a.currentDialog() != panel || a.isLocked() {
					return
				}
				b = bundle
				busy(false)
				if err != nil {
					summary.Hidden(true)
					needsKeys := errors.Is(err, errHostKeys)
					needsPassword := errors.Is(err, errSourcePassword) || errors.Is(err, errOptionalPassword)
					if needsPassword {
						optional = errors.Is(err, errOptionalPassword)
					}
					retryPassword := needsPassword || errors.Is(err, errSourceUnlock) || optional && unlocking
					skip.Hidden(!optional)
					passwordRow.Hidden(!retryPassword)
					hint.Hidden(needsKeys || retryPassword && !needsPassword)
					destination.Hidden(needsKeys)
					retry.Hidden(!needsKeys)
					if needsPassword {
						if optional {
							hint.SetText(a.tr(errOptionalPassword.Error()))
						}
					} else {
						status.SetText(a.tr(err.Error())).Hidden(false)
					}
					return
				}
				retry.Hidden(true)
				passwordRow.Hidden(true)
				if source != "SshSail" {
					count := 0
					for _, h := range b.Hosts {
						if h.Password != "" {
							count++
						}
					}
					if count > 0 {
						savePasswords.SetText(a.trf("同时保存登录密码（%d 台，仅新增主机）", count)).Hidden(false)
					}
				}
				hint.Hidden(source != "SshSail")
				destination.Hidden(false)
				set(hostExportKeys{})
				text := a.trf("识别到 %d 台主机", len(b.Hosts))
				if skipped > 0 {
					text = a.trf("识别到 %d 台主机，跳过 %d 条无效或不支持的记录", len(b.Hosts), skipped)
				}
				summary.SetText(text).Hidden(false)
			})
		}()
	}
	unlock.OnClick(func() {
		k := values()
		if !k.valid() {
			status.SetText(a.tr("请填写全部三项密钥，每项最多256字节")).Hidden(false)
			return
		}
		read(hostSourceInput{keys: k})
	})
	submitPassword := func() {
		if busyNow {
			return
		}
		if pass.Text() == "" {
			status.SetText(a.tr("请输入密码")).Hidden(false)
			return
		}
		read(hostSourceInput{password: pass.Text()})
	}
	unlockFile.OnClick(submitPassword)
	pass.OnSubmit(submitPassword)
	skip.OnClick(func() { read(hostSourceInput{skipUnlock: true}) })
	pick := func(extra ...zenity.Option) {
		a.filePicker(a.tr("导入主机"), a.tr("选择"), "", false, func(f string) {
			reset(kind.Selected())
			path = f
			read(hostSourceInput{})
		}, extra...)
	}
	choose.OnClick(func() { pick() })
	folder.OnClick(func() { pick(zenity.Directory()) })
	confirm.OnClick(func() {
		if busyNow || len(b.Hosts) == 0 {
			return
		}
		batch := b.selectedLogins(hostImportTypes[kind.Selected()], savePasswords.Checked())
		busy(true)
		confirm.Busy(true)
		status.Hidden(true)
		go func() {
			cfg, n, err := batch.importInto(group)
			a.post(func() {
				if err == nil {
					a.cfg = cfg
					a.hostsCollapsed = false
					a.revealHostGroup(group)
					a.refreshHostLogins()
					a.reloadControlKeys()
					a.refreshControlRows()
				}
				if a.currentDialog() != panel || a.isLocked() {
					return
				}
				busy(false)
				confirm.Busy(false)
				if err != nil {
					status.SetText(a.tr(err.Error())).Hidden(false)
					return
				}
				a.doc.CloseDialog()
				a.noticeSuccess(a.trf("已导入 %d 台主机，跳过 %d 台重复主机", n, len(batch.Hosts)-n))
			})
		}()
	})
	a.showDialog(panel, func() { b = HostBundle{}; set(hostExportKeys{}); clearPass() })
}
