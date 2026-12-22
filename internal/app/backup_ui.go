package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/httpclient"
	"go.uber.org/zap"
)

type syncConnectionTest struct {
	receipt *operationReceipt
	target  syncPrefs
	done    bool
	err     error
}

func (a *workspace) syncTestContext(ctx context.Context, p syncPrefs) context.Context {
	if p.isFileServer() {
		ctx = context.WithValue(ctx, promptWorkspace{}, a)
		ctx = context.WithValue(ctx, sshAllowTestTrust{}, true)
	}
	return ctx
}

func testSyncTarget(ctx context.Context, p syncPrefs, entered string) error {
	credential, err := p.credential(entered)
	if err != nil {
		logBackupFailure("test", "read-credential", p.Kind, err)
		return err
	}
	_, err = remoteObject(ctx, p, credential, "probe", nil, "")
	logBackupFailure("test", "connect", p.Kind, err)
	return err
}

func logBackupFailure(operation, stage, provider string, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	var failure backupStageError
	if errors.As(err, &failure) {
		stage = failure.stage
	}
	zap.L().Warn("备份和同步操作失败", zap.String("operation", operation), zap.String("stage", stage),
		zap.String("provider", provider), logError(err))
}

func (a *workspace) backupProblem(mode, stage string, p syncPrefs, err error) {
	logBackupFailure(mode, stage, p.Kind, err)
	a.recordBackupOutcome(mode, p, err)
	if mode == "sync" || mode == "auto" {
		reason := redactSensitive(httpclient.RedactError(err).Error())
		if record, ok := strings.CutPrefix(reason, "同步冲突 · "); ok {
			reason = a.trf("同步冲突 · %s", record)
		} else {
			reason = a.tr(reason)
		}
		a.syncStatus, a.syncFailed = a.trf("同步失败：%s", reason), true
		return
	}
	a.noticeError(err.Error())
}

func (a *workspace) syncTestResult(err error) string {
	if err != nil {
		return a.trf("连接失败：%s", a.tr(err.Error()))
	}
	return a.tr("连接成功")
}

func (a *workspace) backupPage() {
	p := a.cfg.activeSync()
	auto := ui.Switch("", p.AutoRef != "").Disabled(p.Kind == "" || a.backupBusy).Label(a.tr("自动同步")).OnToggle(func(on bool) {
		if on {
			if p.PassRef != "" {
				a.enableAutoSync("")
			} else {
				a.backupPage()
				a.backupPassword("auto", p)
			}
			return
		} else {
			a.disableAutoSync()
		}
		a.backupPage()
	})
	hint := a.tr("工作区解锁且没有备份任务时，开启后首次检查即同步，随后每5分钟同步一次。")
	autoRow := ui.Row(glyph("refresh"), ui.Column(ui.Text(a.tr("自动同步")),
		ui.WrappedText(hint).Muted().FontSize(13)).Gap(4).Grow(1), auto).
		Gap(10).Padding(12, 18).FillWidth()
	var categories []*ui.Element
	for _, c := range backupSections {
		sw := ui.Switch("", a.cfg.BackupScope.enabled(c.id)).Label(a.tr(c.title)).Disabled(a.backupBusy)
		if c.id == "zcode" {
			sw.Tooltip(a.tr("包含CLI路径、项目目录、模型、权限和代理开关，不包含登录信息和对话记录。"))
		}
		sw.OnToggle(func(on bool) {
			cfg := a.cfg
			cfg.BackupScope.set(c.id, on)
			if !a.savePreferences(cfg) {
				sw.SetChecked(!on)
			}
		})
		categories = append(categories, settingsRow(c.icon, a.tr(c.title), sw))
	}
	action := func(icon, title string, enabled bool, fn func()) *ui.Element {
		return iconButton(icon, a.tr(title), fn).Disabled(!enabled)
	}
	configured := p.Kind != ""
	ready := configured && !a.backupBusy
	local := settingsRow("save", a.tr("加密备份文件"),
		action("export", "导出加密备份", !a.backupBusy, func() { a.backupPassword("export", syncPrefs{}) }).Busy(a.backupBusy && a.backupMode == "export"),
		action("restore-backup", "恢复备份", !a.backupBusy, func() { a.backupPassword("restore", syncPrefs{}) }).Busy(a.backupBusy && a.backupMode == "restore"))
	var rows []*ui.Element
	for _, service := range a.cfg.SyncServices {
		rows = append(rows, a.syncServiceRow(service.withProxy(a.cfg.ProxyURL)))
	}
	if len(rows) == 0 {
		rows = append(rows, ui.Box(ui.Text(a.tr("暂无记录")).Muted()).Height(56).Center().FillWidth())
	}
	list := settingsCard(rows...)
	syncInfo := ui.Column(ui.Text(a.tr("同步操作")).FillWidth(),
		ui.WrappedText(a.syncStatus).TextColor(a.cfg.statusColor(a.syncFailed)).FontSize(13).Hidden(a.syncStatus == "")).Gap(4).Grow(1)
	sync := ui.Row(glyph("sync"), syncInfo,
		action("sync", "立即同步", ready, func() { a.remoteBackupAction("sync", p) }).Busy(a.backupBusy && a.backupMode == "sync"),
		action("cloud-upload", "覆盖云端备份", ready, func() { a.confirmCloudOverwrite(p) }).Busy(a.backupBusy && a.backupMode == "overwrite"),
		action("cloud-download", "从云端恢复", ready, func() { a.remoteBackupAction("remote", p) }).Busy(a.backupBusy && a.backupMode == "remote")).
		MinHeight(52).Padding(8, 18).Gap(10).FillWidth()
	add := action("plus", "添加同步服务", !a.backupBusy, func() { a.syncForm(syncPrefs{}) })
	a.featurePage("backup", "备份和同步", settingsSection(a.tr("本地备份"), settingsCard(local)),
		settingsSection(a.tr("云备份"), ui.Column(list, settingsCard(autoRow, sync)).Gap(10).FillWidth(), add),
		settingsSection(a.tr("备份内容"), settingsCard(categories...)))
}

func (a *workspace) syncServiceRow(p syncPrefs) *ui.Element {
	title := ui.Row(ui.Text(a.tr(p.Kind)).Bold()).Gap(8)
	active := p.ID == a.cfg.ActiveSyncID
	if active {
		title.Append(ui.Badge(a.tr("已启用")))
	}
	info := ui.Column(title, ui.WrappedText(p.targetLabel()).Muted()).Gap(4).Grow(1)
	probe := a.syncTests[p.ID]
	if probe != nil && probe.target != p {
		delete(a.syncTests, p.ID)
		probe = nil
	}
	testing := probe != nil && !probe.done
	if probe != nil && probe.done {
		result := ui.WrappedText(a.syncTestResult(probe.err))
		if probe.err != nil {
			result.TextColor(a.cfg.colorTheme().Danger)
		}
		info.Append(result)
	}
	edit := iconButton("edit", a.tr("修改"), func() { a.syncForm(p) }).Disabled(a.backupBusy)
	var more *ui.Element
	more = iconButton("more", a.tr("更多"), func() {
		r := more.Bounds()
		a.doc.ContextMenu(more, r.X, r.Y+r.H,
			ui.MenuItem{Label: a.tr("测试"), Disabled: testing, Action: func() { a.testSync(p) }},
			ui.MenuItem{Label: a.tr("备份"), Disabled: active || a.backupBusy, Action: func() { a.remoteBackupAction("upload", p) }},
			ui.MenuItem{Label: a.tr("启用"), Disabled: active || a.backupBusy, Action: func() { a.enableSyncService(p) }},
			ui.MenuItem{Label: a.tr("删除"), Disabled: a.backupBusy, Action: func() { a.removeSync(p) }},
		)
	})
	more.Busy(testing || (a.backupCancel != nil && a.backupMode == "upload" && a.backupTargetID == p.ID))
	return ui.Row(info, edit, more).Padding(12, 18).Gap(8).FillWidth()
}

func (a *workspace) refreshBackupPage() {
	if a.page == "backup" && !a.isLocked() {
		a.backupPage()
	}
}

func (a *workspace) confirmCloudOverwrite(target syncPrefs) {
	if a.isLocked() || a.backupBusy || !a.backupTargetValid("overwrite", target) {
		return
	}
	detail := ui.Column(
		ui.WrappedText(a.trf("目标服务：%s", target.Kind)),
		ui.WrappedText(target.targetLabel()).Muted(),
		ui.WrappedText(a.tr("将用本机勾选的备份内容替换整个云端备份。仅在云端存在的记录及未勾选的类别将从此备份中移除。")),
	).FillWidth().Gap(8)
	confirm := ui.PrimaryButton(a.tr("覆盖"), func() {
		a.doc.CloseDialog()
		a.remoteBackupAction("overwrite", target)
	}).Background(a.cfg.colorTheme().Danger)
	a.showDialog(ui.Dialog(a.tr("覆盖云端备份"), detail, ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(500), nil)
}

func (a *workspace) confirmInactiveBackupOverwrite(target syncPrefs, onConfirm func()) {
	detail := ui.Column(ui.WrappedText(a.trf("目标服务：%s", target.Kind)), ui.WrappedText(target.targetLabel()).Muted(),
		ui.WrappedText(a.tr("此服务已有备份。确定用本机数据覆盖已勾选的类别？未勾选的类别将保留。"))).Gap(8).FillWidth()
	a.backupBusy = true
	confirm := ui.PrimaryButton(a.tr("覆盖"), func() {
		a.doc.CloseDialog()
		onConfirm()
	}).Background(a.cfg.colorTheme().Danger)
	a.showDialog(ui.Dialog(a.tr("覆盖已有备份"), detail, ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(500), func() {
		a.backupBusy = false
		a.refreshBackupPage()
	})
}

func (a *workspace) remoteBackupAction(mode string, target syncPrefs) {
	if !a.backupTargetValid(mode, target) || a.backupBusy {
		return
	}
	if target.PassRef != "" {
		a.startBackup(mode, "", "", target)
	} else {
		a.backupPassword(mode, target)
	}
}

func (a *workspace) backupPassword(mode string, target syncPrefs) {
	a.promptBackupPassword(mode, target, nil)
}

func (a *workspace) promptBackupPassword(mode string, target syncPrefs, receipt *operationReceipt) {
	if a.backupBusy {
		receipt.finish("已有备份或同步任务正在运行", true)
		return
	}
	title := map[string]string{"export": "导出加密备份", "restore": "恢复备份", "upload": "备份", "overwrite": "覆盖云端备份", "sync": "立即同步", "remote": "从云端恢复", "auto": "自动同步"}[mode]
	p := ui.TextInput("").Password(true).FloatingLabel(a.tr("备份密码"))
	passRow := p
	if target.ID != "" {
		passRow = a.secretEditor(p.Grow(1), "显示密码", "隐藏密码").row
	}
	revision := a.backupRevision
	confirm := ui.TextInput("").Password(true).FloatingLabel(a.tr("再次输入密码")).Hidden(mode != "export")
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	submit := func() {
		pass := p.Text()
		if utf8.RuneCountInString(pass) < 8 {
			msg.SetText(a.tr("备份密码至少需要8个字符"))
			return
		}
		if mode == "export" && confirm.Text() != pass {
			msg.SetText(a.tr("两次输入的密码不同"))
			return
		}
		// Transfer ownership before CloseDialog runs the dismiss callback.
		job := receipt
		receipt = nil
		a.doc.CloseDialog()
		if job != nil && revision != a.backupRevision {
			job.finish("同步服务或备份内容已变更，请重新操作", true)
			return
		}
		if mode == "auto" {
			if target == a.cfg.activeSync() {
				a.enableAutoSync(pass)
			}
			return
		}
		if target.ID != "" {
			a.runBackup(mode, "", pass, target, "", job)
			return
		}
		name := ""
		if mode == "export" {
			name = "sshsail-" + time.Now().Format("2006-01-02") + ".ssbak"
		}
		a.filePicker(a.tr(title), a.tr(title), name, mode == "export", func(f string) { a.startBackup(mode, f, pass, target) })
	}
	p.OnSubmit(submit)
	confirm.OnSubmit(submit)
	a.showDialog(ui.Dialog(a.tr(title), ui.Column(passRow, confirm, msg).Gap(10), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("继续"), submit)).Width(440), func() {
		receipt.finish("已取消同步", true)
	})
}
func (a *workspace) flushNotes() bool {
	if a.guard != nil {
		for w := range a.guard.windows {
			if w.notes != nil && !w.notes.flush() {
				return false
			}
		}
	}
	return true
}
func (a *workspace) backupTargetValid(mode string, p syncPrefs) bool {
	if mode == "export" || mode == "restore" {
		return p.ID == ""
	}
	if p.ID == "" || a.cfg.syncService(p.ID) != p {
		return false
	}
	if mode == "upload" {
		return a.cfg.ActiveSyncID != p.ID
	}
	return a.cfg.ActiveSyncID == p.ID
}

func (a *workspace) startBackup(mode, file, pass string, settings syncPrefs) {
	a.runBackup(mode, file, pass, settings, "", nil)
}

func (a *workspace) runBackup(mode, file, pass string, settings syncPrefs, uploadVersion string, receipt *operationReceipt) {
	if a.isLocked() || a.backupBusy || !a.backupTargetValid(mode, settings) || !a.flushNotes() {
		receipt.finish("任务未启动，请查看备份和同步页面", true)
		return
	}
	a.backupTargetID = settings.ID
	if settings.isSnippet() && settings.URL == "" && (mode == "sync" || mode == "auto" || mode == "upload" || mode == "overwrite") {
		a.createFirstSyncSnippet(settings, mode, pass, receipt)
		return
	}
	dir, e := dataDirectory()
	if e != nil {
		receipt.finish("任务未启动，请查看备份和同步页面", true)
		a.backupProblem(mode, "data-directory", settings, e)
		a.refreshBackupPage()
		return
	}
	scope := a.cfg.BackupScope
	device := true
	ctx, cancel := context.WithCancel(a.ctx)
	a.backupCancel = cancel
	a.backupBusy, a.backupMode = true, mode
	a.refreshBackupPage()
	go func() {
		stage := "read-local"
		local, err := loadPortable(device, scope)
		var imported portableRecords
		var encrypted []byte
		var existingVersion string
		if err == nil {
			switch mode {
			case "export":
				stage = "encrypt"
				encrypted, err = backup.Seal(scope.describe(scope.part(local, true)), pass)
				if err == nil && ctx.Err() == nil {
					stage = "write-local"
					err = writeAtomic(file, bytes.NewReader(encrypted))
				}
			case "restore":
				var raw []byte
				stage = "read-backup"
				raw, err = readBackupFile(file)
				if err == nil {
					stage = "decrypt"
					imported, err = unsealBackup(raw, pass)
				}

			case "sync", "auto", "remote", "upload", "overwrite":
				var credential string
				if settings.KeyRef != "" {
					stage = "read-credential"
					credential, err = credentials.Get(settings.KeyRef)
				}
				if err == nil {
					if pass == "" {
						stage = "read-password"
						pass, err = credentials.Get(settings.PassRef)
					}
					if err == nil {
						stage = "sync"
						if mode == "remote" {
							var obj remoteBackup
							stage = "read-remote"
							obj, err = remoteObject(ctx, settings, credential, "GET", nil, "")
							if err == nil && obj.version == "" {
								err = errors.New("远程服务尚无备份")
							}
							if err == nil {
								stage = "decrypt-remote"
								imported, err = unsealBackup(obj.data, pass)
							}
						} else if mode == "overwrite" {
							encrypted, err = overwriteCloudBackup(ctx, settings, credential, pass, local, scope)
						} else if mode == "upload" {
							if uploadVersion == "" {
								var current remoteBackup
								stage = "read-remote-version"
								current, err = remoteObject(ctx, settings, credential, "version", nil, "")
								existingVersion = current.version
							}
							if err == nil && existingVersion == "" {
								stage = "sync"
								imported, encrypted, err = syncBackup(ctx, settings, credential, pass, dir, local, &uploadVersion, scope)
							}
						} else {
							imported, encrypted, err = syncBackup(ctx, settings, credential, pass, dir, local, nil, scope)
						}
					}
				}
			}
		}
		a.post(func() {
			message, failed := "同步未完成，请查看备份和同步页面", true
			defer func() { receipt.finish(message, failed) }()
			a.backupBusy = false
			defer a.refreshBackupPage()
			a.backupCancel = nil
			canceled := ctx.Err() != nil
			cancel()
			if canceled || a.isLocked() || !reflect.DeepEqual(scope, a.cfg.BackupScope) || !a.backupTargetValid(mode, settings) {
				return
			}
			if err != nil {
				if strings.HasPrefix(err.Error(), "同步冲突 · ") {
					message = "同步冲突，请在备份和同步页面查看详情"
				}
				a.backupProblem(mode, stage, settings, err)
				return
			}
			if existingVersion != "" {
				a.confirmInactiveBackupOverwrite(settings, func() {
					if reflect.DeepEqual(scope, a.cfg.BackupScope) {
						a.runBackup("upload", "", pass, settings, existingVersion, nil)
					}
				})
				return
			}
			switch mode {
			case "restore", "remote":
				if mode == "remote" && scope.enabled("preferences") {
					if e := copyBackupDeviceSettings(imported, local); e != nil {
						a.backupProblem(mode, "select-restore-records", settings, e)
						return
					}
				}
				restored, effective, count, e := restoreSelection(scope, imported, local)
				if e != nil {
					a.backupProblem(mode, "select-restore-records", settings, e)
					return
				}
				imported = restored
				a.showDialog(ui.Dialog(a.tr("恢复备份"), ui.Text(a.trf("将用备份中的%d条记录替换本机数据，当前数据会先保存为加密备份。", count)).FillWidth(),
					ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("恢复"), func() {
						a.doc.CloseDialog()
						if a.backupTargetValid(mode, settings) {
							a.confirmRestore(imported, local, dir, pass, scope, effective, settings)
						}
					})).Width(500), nil)
			case "sync", "auto", "upload", "overwrite":
				if mode == "upload" || mode == "overwrite" || reflect.DeepEqual(local, imported) || a.applyImport(imported, local, true, scope, mode, settings) {
					if e := writeAtomic(syncBasePath(dir, settings), bytes.NewReader(encrypted)); e != nil {
						a.backupProblem(mode, "write-baseline", settings, e)
						return
					}
					message, failed = "同步完成", false
					a.recordBackupOutcome(mode, settings, nil)
					if mode == "overwrite" {
						a.syncFailed = false
						a.syncStatus = time.Now().Format("01-02 15:04") + " · " + a.tr("云端备份已覆盖")
						return
					}
					if mode == "upload" {
						a.notice("备份已保存")
						return
					}
					a.syncFailed = false
					a.syncStatus = time.Now().Format("01-02 15:04") + " · " + a.tr("同步完成")
				}
			default:
				a.recordBackupOutcome(mode, settings, nil)
				a.notice("备份已保存")
			}
		})
	}()
}
func (a *workspace) confirmRestore(imported, local portableRecords, dir, pass string, scope, effective backupScope, syncSettings syncPrefs) {
	if a.backupBusy || a.isLocked() {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.backupBusy, a.backupMode = true, "restore"
	remote := syncSettings.ID != ""
	if remote {
		a.backupMode = "remote"
	}
	a.refreshBackupPage()
	a.backupCancel = cancel
	go func() {
		var baseline []byte
		basePath := syncBasePath(dir, syncSettings)
		if remote {
			prior := portableRecords{}
			if raw, err := readBackupFile(basePath); err == nil {
				if old, err := unsealBackup(raw, pass); err == nil {
					prior = old
				}
			}
			next := effective.overlay(prior, imported)
			var e error
			baseline, e = backup.Seal(next, pass)
			if e != nil {
				a.post(func() {
					a.backupBusy = false
					a.backupCancel = nil
					cancel()
					a.refreshBackupPage()
					a.backupProblem("remote", "encrypt-baseline", syncSettings, e)
				})
				return
			}
		}
		original, e := backup.Seal(scope.describe(scope.part(local, true)), pass)
		stage := "encrypt-safety-backup"
		file := filepath.Join(dir, "before-restore-"+time.Now().Format("20060102-150405")+"-"+rand.Text()[:6]+".ssbak")
		if e == nil && ctx.Err() == nil {
			stage = "write-safety-backup"
			e = writeAtomic(file, bytes.NewReader(original))
		}
		a.post(func() {
			a.backupBusy = false
			defer a.refreshBackupPage()
			a.backupCancel = nil
			canceled := ctx.Err() != nil
			cancel()
			if canceled || a.isLocked() || remote && a.cfg.activeSync() != syncSettings {
				return
			}
			if e != nil {
				a.backupProblem(a.backupMode, stage, syncSettings, e)
				return
			}
			if a.applyImport(imported, local, true, scope, a.backupMode, syncSettings) {
				if remote {
					if e := writeAtomic(basePath, bytes.NewReader(baseline)); e != nil {
						a.backupProblem("remote", "write-baseline", syncSettings, e)
						return
					}
				}
				a.recordBackupOutcome(a.backupMode, syncSettings, nil)
				a.notice(a.trf("恢复完成，原备份已保存到%s", file))
			}
		})
	}()
}
func (a *workspace) applyImport(records, local portableRecords, device bool, scope backupScope, mode string, target syncPrefs) bool {
	if !a.flushNotes() {
		return false
	}
	cfg, e := applyPortable(records, local, device, scope)
	if e != nil {
		a.backupProblem(mode, "apply-local", target, e)
		return false
	}
	mcpListenerChanged := a.cfg.MCP.Enabled != cfg.MCP.Enabled || a.cfg.MCP.listenPort() != cfg.MCP.listenPort()
	if mcpListenerChanged {
		a.stopMCP()
	}
	gpuChanged := a.cfg.GPU != cfg.GPU
	a.applyPreferences(cfg)
	if gpuChanged && a.w != nil {
		a.w.SetGPUEnabled(cfg.GPU)
	}
	if mcpListenerChanged {
		a.ensureMCP()
	}
	a.relabelNavigation()
	a.applyTheme()
	a.refreshControlRows()
	for w := range a.guard.windows {
		if w.notes != nil {
			w.notes.reload()
		}
	}
	a.refreshNav()
	return true
}

func (a *workspace) disableAutoSync() {
	cfg := a.cfg
	p := cfg.activeSync()
	if p.ID == "" {
		return
	}
	p.AutoRef = ""
	cfg.putSyncService(p)
	a.savePreferences(cfg)
}

func (a *workspace) enableAutoSync(pass string) {
	cfg := a.cfg
	if cfg.activeSync().Kind == "" {
		return
	}
	if err := a.persistSync(cfg.activeSync(), "", pass, true); err != nil {
		a.backupProblem("enable-auto", "save-config", cfg.activeSync(), err)
	}
	a.nextSync = time.Now()
	a.backupPage()
}

func (a *workspace) createFirstSyncSnippet(p syncPrefs, mode, pass string, receipt *operationReceipt) {
	ctx, cancel := context.WithCancel(a.ctx)
	a.backupBusy, a.backupCancel, a.backupMode = true, cancel, mode
	a.refreshBackupPage()
	go func() {
		token, err := p.credential("")
		var id string
		if err == nil {
			id, err = createSnippet(ctx, p, token)
		}
		a.post(func() {
			a.backupBusy, a.backupCancel = false, nil
			defer func() { receipt.finish("同步未完成，请查看备份和同步页面", true) }()
			defer cancel()
			if ctx.Err() != nil || a.isLocked() || !a.backupTargetValid(mode, p) {
				a.refreshBackupPage()
				return
			}
			if err != nil {
				a.backupProblem(mode, "create-target", p, err)
				a.refreshBackupPage()
				return
			}
			cfg := a.cfg
			p.URL = id
			cfg.putSyncService(p)
			if !a.savePreferences(cfg) {
				a.refreshBackupPage()
				return
			}
			job := receipt
			receipt = nil
			a.runBackup(mode, "", pass, p, "", job)
		})
	}()
}

func (a *workspace) tickAutoSync(now time.Time) {
	p := a.cfg.activeSync()
	if p.AutoRef == "" || a.isLocked() || a.backupBusy || now.Before(a.nextSync) {
		return
	}
	a.nextSync = now.Add(5 * time.Minute)
	a.startBackup("auto", "", "", p)
}
func (a *workspace) testSync(p syncPrefs) *syncConnectionTest {
	if p.ID == "" || a.cfg.syncService(p.ID) != p || a.isLocked() {
		return nil
	}
	if prior := a.syncTests[p.ID]; prior != nil && prior.target == p && !prior.done {
		return prior
	}
	if a.syncTests == nil {
		a.syncTests = make(map[string]*syncConnectionTest)
	}
	probe := &syncConnectionTest{target: p}
	a.syncTests[p.ID] = probe
	a.refreshBackupPage()
	ctx := a.syncTestContext(a.connectionContext(), p)
	go func() {
		err := testSyncTarget(ctx, p, "")
		a.post(func() {
			a.finishSyncTest(probe, err)
		})
	}()
	return probe
}

func (a *workspace) finishSyncTest(probe *syncConnectionTest, err error) {
	p := probe.target
	if a.syncTests[p.ID] != probe {
		probe.receipt.finish("同步服务或备份内容已变更，请重新操作", true)
		return
	}
	if a.isLocked() || a.cfg.syncService(p.ID) != p {
		delete(a.syncTests, p.ID)
		probe.receipt.finish("同步服务测试已中断", true)
	} else {
		probe.done, probe.err = true, err
		switch {
		case a.cfg.activeSync() != p:
			probe.receipt.finish("同步服务或备份内容已变更，请重新操作", true)
		case err != nil:
			probe.receipt.finish("同步服务连接失败，请在备份和同步页面查看详情", true)
		default:
			probe.receipt.finish("同步服务连接成功", false)
		}
	}
	a.refreshBackupPage()
}

func (a *workspace) removeSync(p syncPrefs) {
	a.showDialog(a.deleteDialog(a.trf("同步服务「%s」", a.tr(p.Kind)), ui.WrappedText(p.targetLabel()), a.deleteButton(func() {
		if a.backupBusy || a.cfg.syncService(p.ID) != p {
			a.noticeError("同步服务已更改，请重试")
			return
		}
		if err := a.deleteSyncService(p); err != nil {
			a.noticeError(err.Error())
			return
		}
		a.doc.CloseDialog()
		a.backupPage()
	})), nil)
}
