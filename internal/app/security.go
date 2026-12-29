package app

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/filelock"
)

type lockRecord struct {
	Salt, Hash []byte
	Epoch      string
	System     bool `json:",omitempty"`
}

func loadLock(file string) (r lockRecord, err error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	if err == nil && (len(r.Salt) != 16 || len(r.Hash) != 32 || r.Epoch == "") {
		err = errors.New("应用锁配置损坏")
	}
	return r, err
}
func passwordKey(s string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, s, salt, 600000, 32)
}
func verifies(r lockRecord, s string) bool {
	k, e := passwordKey(s, r.Salt)
	return e == nil && len(r.Hash) == 32 && subtle.ConstantTimeCompare(k, r.Hash) == 1
}

type appGuard struct {
	lastInput time.Time
	fileInfo  os.FileInfo
	file      string
	record    lockRecord
	locked    bool
	windows   map[*workspace]struct{}
}

func newGuard(dir string) (*appGuard, error) {
	g := &appGuard{file: filepath.Join(dir, "app-lock.json"), windows: make(map[*workspace]struct{})}
	r, e := loadLock(g.file)
	g.record = r
	g.locked = len(r.Hash) > 0
	return g, e
}
func (g *appGuard) change(old, next string, disable bool) error {
	if !disable && utf8.RuneCountInString(next) < 6 {
		return errors.New("主密码至少需要6个字符")
	}
	lock, err := filelock.Acquire(g.file+".lock", filelock.Write)
	if err != nil {
		return err
	}
	defer lock.Close()
	r, e := loadLock(g.file)
	if e != nil {
		return e
	}
	updated, e := r.Change(old, next, disable)
	if e != nil {
		return e
	}
	if disable {
		if len(r.Hash) > 0 {
			if e = os.Remove(g.file); e != nil {
				return e
			}
		}
		g.record = lockRecord{}
		g.lastInput = time.Time{}
		return nil
	}
	r = updated
	data, _ := json.Marshal(r)
	if e = writeAtomic(g.file, bytes.NewReader(data)); e == nil {
		g.record = r
	}
	return e
}
func (g *appGuard) lock() error {
	lock, err := filelock.Acquire(g.file+".lock", filelock.Write)
	if err != nil {
		return err
	}
	defer lock.Close()
	r, e := loadLock(g.file)
	if e != nil {
		return e
	}
	if len(r.Hash) == 0 {
		return errors.New("请先设置主密码")
	}
	r.Epoch = rand.Text()
	data, _ := json.Marshal(r)
	if e = writeAtomic(g.file, bytes.NewReader(data)); e != nil {
		return e
	}
	g.record = r
	g.switchLock(true)
	return nil
}
func (g *appGuard) check() {
	if g == nil {
		return
	}
	info, statErr := os.Stat(g.file)
	if statErr == nil && g.fileInfo != nil && os.SameFile(info, g.fileInfo) && info.ModTime() == g.fileInfo.ModTime() && info.Size() == g.fileInfo.Size() {
		return
	}
	if errors.Is(statErr, os.ErrNotExist) && g.record.Epoch == "" && !g.locked {
		return
	}
	r, err := loadLock(g.file)
	if err != nil {
		g.switchLock(true)
		return
	}
	g.fileInfo = info
	if r.Epoch != g.record.Epoch || r.System != g.record.System || (g.locked && r.Epoch == "") {
		g.record = r
		for w := range g.windows {
			if w.lockNav != nil {
				w.lockNav.Disabled(!w.canLock())
			}
		}
		g.switchLock(r.Epoch != "")
	}
}
func (g *appGuard) switchLock(on bool) {
	if g.locked == on {
		return
	}
	g.locked = on
	g.lastInput = time.Now().UTC()
	for a := range g.windows {
		if on {
			a.blockWorkspace()
		} else {
			a.resumeWorkspace()
		}
	}
}
func (a *workspace) isLocked() bool { return a.guard != nil && a.guard.locked }
func (a *workspace) blockWorkspace() {
	if batch := a.scriptBatch; batch != nil && batch.running {
		batch.cancel()
	}
	a.syncMonitor()
	a.setNotebookCursor("")
	a.dismissNotice()
	a.closeChatPopup()
	if a.active != nil && a.active.term != nil {
		a.active.term.endSelectionDrag()
	}
	a.endTitleEdit(true)
	if a.w == nil {
		return
	}
	if a.notes != nil {
		a.notes.flush()
	}
	if a.modelCancel != nil {
		a.modelCancel()
	}
	if a.aiCancel != nil {
		a.aiCancel()
	}
	if a.backupCancel != nil {
		a.backupCancel()
	}
	a.stopMCP()
	if a.visibleRemote != nil {
		t := a.visibleRemote
		t.remote.surface.layout(t.bounds, false)
		t.visible = false
		a.visibleRemote = nil
	}
	a.stopCursorBlink()
	if a.lockView != nil {
		a.lockView.Close()
	}
	a.lockView = a.unlockScreen().Mount(a.w)
	a.lockView.Event(fego.Event{Kind: fego.Paint})
	a.lockView.Event(fego.Event{Kind: fego.KeyDown, Key: "Tab"})
	a.w.Invalidate()
}

func (a *workspace) unlockScreen() *ui.Document {
	theme := a.cfg.colorTheme()
	p := a.secretEditor(ui.TextInput("").Label(a.tr("主密码")).Height(42), "显示密码", "隐藏密码")
	p.eye.Size(32, 32).Radius(16).OnClick(func() {
		p.setVisible(!p.visible)
		if a.lockView != nil && p.eye.ContainsFocus() {
			a.lockView.Event(fego.Event{Kind: fego.KeyDown, Key: "Tab", Shift: true})
		}
	})
	enter := iconButton("arrow-right", a.tr("进入"), nil).Size(34, 34).Radius(17).Disabled(true)
	msg := ui.WrappedText("").TextColor(theme.Danger).MinHeight(22)
	clearPassword := func() {
		p.setVisible(false)
		p.SetText("")
		enter.Disabled(true)
	}
	unlock := func() {
		password := p.Text()
		if password == "" || a.restartHandoff != nil {
			return
		}
		clearPassword()
		r, e := loadLock(a.guard.file)
		if e != nil || len(r.Hash) != 0 && !verifies(r, password) {
			msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr("主密码错误"))
			if a.lockView != nil && !p.ContainsFocus() {
				a.lockView.Event(fego.Event{Kind: fego.KeyDown, Key: "Tab"})
			}
			return
		}
		a.guard.record = r
		a.guard.switchLock(false)
	}
	p.OnSubmit(unlock)
	enter.OnClick(unlock)
	p.OnChange(func(text string) {
		enter.Disabled(text == "")
		if text != "" {
			msg.SetText("")
		}
	})
	// The icon avoids loading a second CJK font just for the idle password hint.
	p.row.Children(ui.Box(glyph("lock")).Size(30, 34).Center(), p.Element, p.eye, enter).Height(46).Radius(12).Padding(2, 6).AlignItems(ui.Center).
		Background(theme.Raised).Border(theme.Raised)
	verify := ui.Button(a.tr("系统解锁"), nil)
	verify.Hidden(!a.guard.record.System || verificationProgram() == "").OnClick(func() {
		if a.restartHandoff != nil {
			return
		}
		clearPassword()
		epoch := a.guard.record.Epoch
		verify.Busy(true).Disabled(true)
		msg.Muted().SetText(a.tr("请完成系统验证"))
		go func() {
			err := verifyDevice(a.ctx)
			a.post(func() {
				verify.Busy(false).Disabled(false)
				if !a.isLocked() {
					return
				}
				if err != nil {
					msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(err.Error()))
					return
				}
				r, e := loadLock(a.guard.file)
				if e != nil || !r.System || r.Epoch != epoch {
					msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr("系统验证未通过"))
					return
				}
				a.guard.record = r
				a.guard.switchLock(false)
			})
		}()
	})
	avatar := ui.Box(ui.Image(a.logo).Size(76, 76)).Size(128, 128).Center().Radius(64).
		Background(theme.Raised)
	identity := ui.Column(avatar, ui.Text(appName).FontSize(26)).Gap(20).AlignItems(ui.Center)
	form := ui.Column(identity, p.row, msg, verify).Width(388).Gap(20).AlignItems(ui.Center)
	content := ui.Box(form).Fill().Center()
	if a.titleMove != nil {
		// Keep the password first in the keyboard focus order.
		content = ui.Stack(content, a.windowTitleBar().Background(theme.Sidebar)).Fill()
	}
	return ui.View(content).Theme(theme)
}
func (a *workspace) resumeWorkspace() {
	a.syncMonitor()
	if a.lockView != nil {
		a.lockView.Close()
		a.lockView = nil
	}
	if a.closed || a.w == nil {
		return
	}
	a.sessionCaret = image.Rectangle{}
	if a.view != nil {
		a.view.(interface{ ResetPresenter() }).ResetPresenter()
		a.view.Event(fego.Event{Kind: fego.Paint})
	}
	if a.guardReady != nil {
		fn := a.guardReady
		a.guardReady = nil
		fn()
	}
	a.w.Invalidate()
	a.layoutTerminal()
	a.ensureMCP()
	if a.page == "ai-models" {
		a.previousSettingsPage()
	}
	a.showPendingAppUpdate()
}
func (a *workspace) canLock() bool { return a.guard != nil && len(a.guard.record.Hash) > 0 }
func (a *workspace) lockWorkspace() {
	if a.canLock() {
		if err := a.guard.lock(); err != nil {
			a.noticeError(err.Error())
			// A failure to notify other processes must not leave this one unlocked.
			a.guard.switchLock(true)
		}
	}
}

var autoLockMinutes = []int{0, 1, 5, 10, 15, 30, 60}

// Check the deadline before counting the first input after a pause. Wall time
// includes sleep even on systems whose monotonic clock stops during suspend.
func (a *workspace) checkIdleLock(now time.Time, input bool) time.Duration {
	g := a.guard
	if a.cfg.AutoLockMinutes <= 0 || !a.canLock() || g.locked {
		return 0
	}
	now = now.UTC()
	limit := time.Duration(a.cfg.AutoLockMinutes) * time.Minute
	if g.lastInput.IsZero() || now.Before(g.lastInput) {
		g.lastInput = now
	}
	elapsed := now.Sub(g.lastInput)
	if elapsed >= limit {
		a.lockWorkspace()
		return 0
	}
	if input {
		g.lastInput = now
		return limit
	}
	return limit - elapsed
}

func (a *workspace) idleEvent(e fego.Event) bool {
	if a.cfg.AutoLockMinutes == 0 || a.isLocked() {
		return false
	}
	switch e.Kind {
	case fego.KeyDown, fego.KeyUp, fego.Text, fego.TextEdit, fego.TextPreedit, fego.PointerMove, fego.PointerDown, fego.PointerUp, fego.Scroll, fego.AccessAction:
		a.checkIdleLock(time.Now(), true)
	case fego.Focus:
		a.checkIdleLock(time.Now(), false)
	}
	return a.isLocked()
}

func (a *workspace) guardEvent(e fego.Event) bool {
	if a.guard == nil {
		return false
	}
	if e.Kind == fego.Focus && e.Focused {
		a.guard.check()
	}
	if a.isLocked() {
		if a.lockView != nil {
			a.lockView.Event(e)
		}
		return true
	}
	if (e.Kind == fego.KeyDown || e.Kind == fego.KeyUp) && a.canLock() && a.recordShortcut == nil && a.cfg.matchesShortcut(lockBinding, shortcutFromEvent(e)) {
		if e.Kind == fego.KeyDown {
			a.lockWorkspace()
		}
		return true
	}
	return false
}
func (a *workspace) guardTick() {
	if a.closed {
		return
	}
	a.guard.check()
	now := time.Now()
	remaining := a.checkIdleLock(now, false)
	a.tickAutoSync(now)
	a.tickAppUpdate(now)
	if !now.Before(a.nextMCPPrune) {
		if dir, err := dataDirectory(); err == nil {
			go pruneMCPActivity(dir)
		}
		a.nextMCPPrune = now.Add(24 * time.Hour)
	}
	interval := 2 * time.Second
	if a.guard.record.Epoch == "" {
		interval = 10 * time.Second
	} else if remaining > 0 {
		interval = min(interval, remaining)
	}
	a.guardTimer = a.w.After(interval, a.guardTick)
}
func (a *workspace) securityPage() {
	if a.guard != nil {
		a.loginCard = ui.Box(a.sharedCredentials()).Padding(0, 0, ui.CardShadowHeight, 0).FillWidth()
		lock, fitLock := a.lockSettings()
		history, fitHistory := a.journalSettings()
		known := a.tr("已知主机")
		knownRow := settingsRow("certificate", known, glyph("right")).Label(known).OnClick(a.knownHostsPage)
		a.featurePage("security", "安全", settingsSection(a.tr("应用锁"), settingsCard(lock, a.autoLockRow())),
			settingsSection(a.tr("登录凭证"), a.loginCard), settingsSection(a.tr("SSH主机信任记录"), settingsCard(knownRow)),
			settingsSection(a.tr("主机导出"), settingsCard(settingsRow("keychain", a.tr("主机导出密钥"), glyph("right")).Label(a.tr("主机导出密钥")).OnClick(a.editHostExportKeys))),
			settingsSection(a.tr("会话历史"), settingsCard(history)))
		a.preferences.pairLayouts = []func(){fitLock, fitHistory}
	}
}
func (a *workspace) autoLockRow() *ui.Element {
	options := []string{a.tr("关闭")}
	for _, minutes := range autoLockMinutes[1:] {
		options = append(options, a.trf("%d分钟", minutes))
	}
	label := a.tr("自动锁定")
	selector := ui.Select(options, slices.Index(autoLockMinutes, a.cfg.AutoLockMinutes)).Width(140).Label(label).Disabled(!a.canLock())
	selector.OnSelect(func(i int) {
		next := a.cfg
		next.AutoLockMinutes = autoLockMinutes[i]
		if !a.savePreferences(next) {
			selector.SetSelected(slices.Index(autoLockMinutes, a.cfg.AutoLockMinutes))
			return
		}
		a.guard.lastInput = time.Now().UTC()
	})
	return settingsRow("history", label, selector)
}

func (a *workspace) lockSettings() (*ui.Element, func()) {
	g := a.guard
	enabled := a.canLock()
	master := ui.Switch("", enabled).Label(a.tr("主密码"))
	master.OnToggle(func(on bool) {
		master.SetChecked(enabled)
		if on {
			a.lockForm("password")
		} else {
			a.lockForm("disable")
		}
	})
	edit := iconButton("edit", a.tr("修改主密码"), func() { a.lockForm("password") }).Hidden(!enabled)
	system := ui.Switch("", g.record.System).Label(a.tr("系统解锁"))
	system.Disabled(!enabled || (!g.record.System && verificationProgram() == "")).OnToggle(func(bool) {
		system.SetChecked(g.record.System)
		a.lockForm("device")
	})
	return settingsPair(settingControl("lock", a.tr("主密码"), master, edit), settingControl("keychain", a.tr("系统解锁"), system), 54, 18)
}
func (a *workspace) lockForm(mode string) {
	g := a.guard
	r := g.record
	current := ui.TextInput("").Password(true).FloatingLabel(a.tr("当前主密码")).Hidden(len(r.Hash) == 0)
	next := ui.TextInput("").Password(true).FloatingLabel(a.tr("新主密码")).Hidden(mode != "password")
	again := ui.TextInput("").Password(true).FloatingLabel(a.tr("再次输入新主密码")).Hidden(mode != "password")
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	title := map[string]string{"password": "设置主密码", "disable": "关闭应用锁", "device": "启用系统解锁"}[mode]
	if mode == "password" && len(r.Hash) > 0 {
		title = "修改主密码"
	}
	if mode == "device" && r.System {
		title = "关闭系统解锁"
	}
	ok := ui.PrimaryButton(a.tr("确定"), nil)
	var panel *ui.Element
	var cancelVerification context.CancelFunc
	submit := func() {
		if cancelVerification != nil {
			return
		}
		old, newpass := current.Text(), next.Text()
		if mode == "password" && newpass != again.Text() {
			msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr("两次输入的密码不同"))
			return
		}
		if mode != "device" {
			if e := g.change(old, newpass, mode == "disable"); e != nil {
				msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(e.Error()))
				return
			}
			a.doc.CloseDialog()
			a.securityPage()
			return
		}
		if !verifies(r, old) {
			msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr("主密码错误"))
			return
		}
		ok.Busy(true).Disabled(true)
		ctx, cancel := context.WithCancel(a.ctx)
		cancelVerification = cancel
		if !r.System {
			msg.Muted().SetText(a.tr("请完成系统验证"))
		}
		go func() {
			var err error
			if !r.System {
				err = verifyDevice(ctx)
			}
			a.post(func() {
				cancel()
				cancelVerification = nil
				if a.isLocked() || a.currentDialog() != panel {
					return
				}
				ok.Busy(false).Disabled(false)
				if err == nil {
					err = g.setDevice(old, r.Epoch, !r.System)
				}
				if err != nil {
					msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(err.Error()))
					return
				}
				a.doc.CloseDialog()
				a.securityPage()
			})
		}()
	}
	ok.OnClick(submit)
	if mode == "password" {
		again.OnSubmit(submit)
	} else {
		current.OnSubmit(submit)
	}
	panel = ui.Dialog(a.tr(title), ui.Column(current, next, again, msg).Gap(9), ui.Button(a.tr("取消"), a.doc.CloseDialog), ok).Width(450)
	a.showDialog(panel, func() {
		if cancelVerification != nil {
			cancelVerification()
		}
	})
}

type MobileLock = lockRecord

func (r lockRecord) Enabled() bool          { return len(r.Hash) != 0 }
func (r lockRecord) Check(pass string) bool { return verifies(r, pass) }
func (r lockRecord) Change(old, next string, disable bool) (MobileLock, error) {
	if r.Enabled() && !r.Check(old) {
		return r, errors.New("主密码错误")
	}
	if disable {
		return MobileLock{}, nil
	}
	if utf8.RuneCountInString(next) < 6 {
		return r, errors.New("主密码至少需要6个字符")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	hash, err := passwordKey(next, salt)
	if err != nil {
		return r, err
	}
	return MobileLock{Salt: salt, Hash: hash, Epoch: rand.Text()}, nil
}
