package main

import (
	"maps"
	"runtime"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type shortcutKey struct {
	Key     string
	Control bool `json:",omitempty"`
	Shift   bool `json:",omitempty"`
	Alt     bool `json:",omitempty"`
	Super   bool `json:",omitempty"`
}

type binding struct {
	action, name string
	fallback     shortcutKey
}

type shortcutRecorder struct {
	panel   *ui.Element
	keyDown func(fego.Event)
}

var lockBinding = binding{"lock", "锁定工作区", shortcutKey{Key: "l", Control: true, Shift: true}}

var bindings = []binding{
	{"new", "新建本地终端", shortcutKey{Key: "t", Control: true, Shift: true}},
	{"close", "关闭当前标签页", shortcutKey{Key: "w", Control: true, Shift: true}},
	{"next", "下一个标签页", shortcutKey{Key: "pagedown", Control: true}},
	{"previous", "上一个标签页", shortcutKey{Key: "pageup", Control: true}},
	{"hosts", "打开主机", shortcutKey{Key: "h", Control: true, Shift: true}},
	{"files", "浏览当前SSH会话的文件", shortcutKey{Key: "s", Control: true, Shift: true}},
	{"copy", "复制选区", shortcutKey{Key: "c", Control: true, Shift: true}},
	{"paste", "粘贴到终端", shortcutKey{Key: "v", Control: true, Shift: true}},
	{"scroll-up", "向上滚动终端历史", shortcutKey{Key: "pageup", Shift: true}},
	{"scroll-down", "向下滚动终端历史", shortcutKey{Key: "pagedown", Shift: true}},
	{"chrome", "显示或隐藏远程桌面工具栏", shortcutKey{Key: "b", Control: true, Shift: true}},
	{"maximize", "最大化或还原", shortcutKey{Key: "f11"}},
	lockBinding,
	{"select-all", "全选会话文本", shortcutKey{Key: "a", Control: true, Shift: true}},
}

func (b binding) defaultKey() shortcutKey {
	key := b.fallback
	if runtime.GOOS == "darwin" && key.Control && b.action != "select-all" {
		key.Control, key.Super = false, true
		if b.action == "copy" || b.action == "paste" {
			key.Shift = false
		}
	}
	return key
}

func (s Settings) shortcutKey(b binding) shortcutKey {
	if key, ok := s.Shortcuts[b.action]; ok {
		return key
	}
	return b.defaultKey()
}

func (s Settings) matchesShortcut(b binding, key shortcutKey) bool {
	if custom, ok := s.Shortcuts[b.action]; ok {
		return custom == key
	}
	return key == b.defaultKey() || runtime.GOOS == "darwin" && key == b.fallback
}

func (s Settings) shortcutConflict(action string, key shortcutKey) string {
	for _, b := range bindings {
		if b.action != action && s.matchesShortcut(b, key) {
			return b.name
		}
	}
	return ""
}

func shortcutFromEvent(e fego.Event) shortcutKey {
	return shortcutKey{Key: strings.ToLower(e.Key), Control: e.Control, Shift: e.Shift, Alt: e.Alt, Super: e.Super}
}

func (k shortcutKey) valid() bool {
	switch k.Key {
	case "", "control", "shift", "alt", "super", "escape":
		return false
	}
	if k.Control || k.Alt || k.Super {
		return true
	}
	if k.Shift && (k.Key == "pageup" || k.Key == "pagedown") {
		return true
	}
	if number, ok := strings.CutPrefix(k.Key, "f"); ok {
		n, err := strconv.Atoi(number)
		return err == nil && n >= 1 && n <= 24
	}
	return false
}

func (k shortcutKey) label() string {
	var labels []string
	if k.Control {
		labels = append(labels, "Ctrl")
	}
	if k.Alt {
		labels = append(labels, "Alt")
	}
	if k.Shift {
		labels = append(labels, "Shift")
	}
	if k.Super {
		name := "Super"
		if runtime.GOOS == "darwin" {
			name = "⌘"
		}
		labels = append(labels, name)
	}
	key := strings.ToUpper(k.Key)
	switch k.Key {
	case "pageup":
		key = "Page Up"
	case "pagedown":
		key = "Page Down"
	case "arrowup":
		key = "↑"
	case "arrowdown":
		key = "↓"
	case "arrowleft":
		key = "←"
	case "arrowright":
		key = "→"
	}
	return strings.Join(append(labels, key), "+")
}

func (a *workspace) handleShortcut(e fego.Event) bool {
	if e.Kind != fego.KeyDown && e.Kind != fego.KeyUp ||
		!(e.Control || e.Alt || e.Super || e.Shift || strings.HasPrefix(e.Key, "F")) {
		return false
	}
	key := shortcutFromEvent(e)
	for _, b := range bindings {
		if !a.cfg.matchesShortcut(b, key) {
			continue
		}
		switch b.action {
		case "lock":
			return false // guardEvent handles locking even when a dialog is open.
		case "files":
			if !a.activeFileSession() {
				return false
			}
		case "select-all", "copy", "paste", "scroll-up", "scroll-down":
			if a.page != "" || a.uiTyping || (a.noteOwner != nil && a.noteLayer.ContainsFocus()) || (a.aiPaneOpen && a.aiPane.ContainsFocus()) || a.active == nil || a.active.term == nil {
				return false
			}
			if a.active.term.ended && b.action != "copy" && b.action != "select-all" {
				return false
			}
			if e.Kind == fego.KeyDown {
				a.active.term.shortcut(b.action)
			}
			return true
		}
		if e.Kind == fego.KeyDown {
			a.shortcut(b.action)
		}
		return true
	}
	return false
}

func (a *workspace) shortcutLabel(action string) string {
	for _, b := range bindings {
		if b.action == action {
			return a.cfg.shortcutKey(b).label()
		}
	}
	return ""
}

func (a *workspace) shortcutSettings() {
	back := ui.Row(glyph("back"), ui.Text(a.tr("设置"))).Gap(8).Label(a.tr("返回设置")).OnClick(a.settings)
	title := a.tr("键盘快捷键")
	header := ui.Row(back, ui.Text(title).FontSize(19).Bold().Grow(1)).Gap(22)
	rows := make([]*ui.Element, 0, len(bindings))
	for _, b := range bindings {
		label := a.tr(b.name)
		change := ui.Button(a.cfg.shortcutKey(b).label(), func() { a.editShortcut(b) }).Width(188).Clip()
		change.Label(a.trf("修改「%s」的快捷键", label))
		rows = append(rows, ui.Row(ui.Text(label).Grow(1), change).Height(52).Padding(0, 18).Gap(10).FillWidth())
	}
	a.showSettingsPage("settings-shortcuts", settingsSurface(header, settingsCard(rows...)))
	a.notice(title)
}

func (a *workspace) editShortcut(b binding) {
	selection := a.cfg.shortcutKey(b)
	preview := ui.Text(selection.label()).Bold()
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	showError := func(s string) { status.SetText(s).Hidden(s == "") }

	save := func(key shortcutKey) {
		other := a.cfg.shortcutConflict(b.action, key)
		if other == "" && key == b.defaultKey() {
			other = a.cfg.shortcutConflict(b.action, b.fallback)
		}
		if other != "" {
			showError(a.trf("此快捷键已用于「%s」", a.tr(other)))
			return
		}
		next := a.cfg
		next.Shortcuts = maps.Clone(next.Shortcuts)
		if key == b.defaultKey() {
			delete(next.Shortcuts, b.action)
		} else {
			if next.Shortcuts == nil {
				next.Shortcuts = make(map[string]shortcutKey)
			}
			next.Shortcuts[b.action] = key
		}
		if !a.savePreferences(next) {
			showError(a.tr("无法保存快捷键"))
			return
		}
		a.doc.CloseDialog()
		a.shortcutSettings()
	}
	confirm := ui.PrimaryButton(a.tr("保存"), func() { save(selection) }).Disabled(true)
	record := func(e fego.Event) {
		switch e.Key {
		case "Escape":
			a.doc.CloseDialog()
			return
		case "Shift", "Control", "Alt", "Super", "":
			return
		}
		key := shortcutFromEvent(e)
		preview.SetText(key.label())
		confirm.Disabled(true)
		if !key.valid() {
			showError(a.tr("请使用功能键或带修饰键的组合"))
			return
		}
		if other := a.cfg.shortcutConflict(b.action, key); other != "" {
			showError(a.trf("此快捷键已用于「%s」", a.tr(other)))
			return
		}
		showError("")
		selection = key
		confirm.Disabled(selection == a.cfg.shortcutKey(b))
	}
	body := ui.Column(ui.Text(a.tr(b.name)).Bold(), ui.Text(a.tr("请按下新的快捷键")).Muted(), preview, status).Gap(10)
	panel := ui.Dialog(a.tr("修改快捷键"), body,
		ui.Button(a.tr("恢复默认"), func() { save(b.defaultKey()) }).Disabled(selection == b.defaultKey()),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(460)
	a.recordShortcut = &shortcutRecorder{panel: panel, keyDown: record}
	a.showDialog(panel, func() { a.recordShortcut = nil })
}
