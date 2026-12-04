package main

import (
	"fmt"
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

var bindings = append([]binding{
	{"new", "新建本地终端", shortcutKey{Key: "t", Control: true, Shift: true}},
	{"close", "关闭当前标签页", shortcutKey{Key: "w", Control: true, Shift: true}},
	{"next", "下一个标签页", shortcutKey{Key: "tab", Control: true}},
	{"previous", "上一个标签页", shortcutKey{Key: "tab", Control: true, Shift: true}},
	{"hosts", "打开主机", shortcutKey{Key: "h", Control: true, Shift: true}},
	{"restart", "重启应用", shortcutKey{Key: "r", Control: true, Shift: true}},
	{"assistant", "打开AI", shortcutKey{Key: "i", Control: true, Shift: true}},
	{"settings", "设置", shortcutKey{Key: "g", Control: true, Shift: true}},
	{"send-snippet", "快捷命令", shortcutKey{Key: "k", Control: true, Shift: true}},
	{"command-completion", "切换命令补全", shortcutKey{Key: "space", Control: true, Shift: true}},
	{"record", "录制", shortcutKey{Key: "d", Control: true, Shift: true}},
	{"stop-recording", "停止录制", shortcutKey{Key: "x", Control: true, Shift: true}},
	{"session-notes", "笔记", shortcutKey{Key: "n", Control: true, Shift: true}},
	{"files", "SFTP", shortcutKey{Key: "s", Control: true, Shift: true}},
	{"copy", "复制选区", shortcutKey{Key: "c", Control: true, Shift: true}},
	{"paste", "粘贴到终端", shortcutKey{Key: "v", Control: true, Shift: true}},
	{"scroll-up", "向上滚动终端历史", shortcutKey{Key: "pageup", Shift: true}},
	{"scroll-down", "向下滚动终端历史", shortcutKey{Key: "pagedown", Shift: true}},
	{"chrome", "显示或隐藏远程桌面工具栏", shortcutKey{Key: "b", Control: true, Shift: true}},
	{"maximize", "最大化或还原", shortcutKey{Key: "f11"}},
	lockBinding,
	{"select-all", "全选会话文本", shortcutKey{Key: "a", Control: true, Shift: true}},
}, numberedTabBindings()...)

func numberedTabBindings() []binding {
	items := make([]binding, 0, 9)
	for n := 1; n <= 9; n++ {
		digit := strconv.Itoa(n)
		items = append(items, binding{"tab-" + digit, "切换到第%s个标签页", shortcutKey{Key: digit, Control: true}})
	}
	return items
}

func (b binding) nameIn(language string) string {
	name := localize(language, b.name)
	if digit, ok := strings.CutPrefix(b.action, "tab-"); ok {
		return fmt.Sprintf(name, digit)
	}
	return name
}

func (b binding) defaultKey() shortcutKey {
	key := b.fallback
	// macOS reserves Command+Tab for switching apps.
	if runtime.GOOS == "darwin" && key.Control && key.Key != "tab" && b.action != "select-all" {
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
	if key != b.defaultKey() && key != b.fallback {
		return false
	}
	// New defaults must yield to shortcuts already saved by the user.
	for _, custom := range s.Shortcuts {
		if custom == key {
			return false
		}
	}
	return true
}

func (s Settings) shortcutConflict(action string, key shortcutKey) string {
	for _, b := range bindings {
		if b.action != action && s.matchesShortcut(b, key) {
			return b.nameIn(s.Language)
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
	case "tab":
		key = "Tab"
	case "space":
		key = "Space"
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
	if a.completionToggleHeld != "" && strings.EqualFold(e.Key, a.completionToggleHeld) {
		switch e.Kind {
		case fego.KeyUp:
			a.completionToggleHeld = ""
			return true
		case fego.KeyDown:
			return true
		}
	}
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
		case "assistant":
			if !a.cfg.assistantAvailable() {
				return false
			}
		case "command-completion":
			if e.Kind == fego.KeyDown {
				a.completionToggleHeld = e.Key
				a.shortcut(b.action)
			}
			return true
		case "send-snippet", "record", "stop-recording", "session-notes", "files":
			run := a.sessionAction(b.action)
			if run == nil {
				return false
			}
			if e.Kind == fego.KeyDown {
				run()
			}
			return true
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
		label := b.nameIn(a.cfg.Language)
		change := ui.Button(a.cfg.shortcutKey(b).label(), func() { a.editShortcut(b) }).Width(188).Clip()
		change.Label(a.trf("修改「%s」的快捷键", label))
		rows = append(rows, ui.Row(ui.Text(label).Grow(1), change).Height(52).Padding(0, 18).Gap(10).FillWidth())
	}
	completion := make([]*ui.Element, 0, 6)
	for _, key := range []struct{ label, keys, description string }{
		{"接受整条内联建议", "→ / End", ""},
		{"接受下一个词", "Alt+→ / Ctrl+→", ""},
		{"选择补全候选", "↑ / ↓ · PgUp / PgDn · Home / End", ""},
		{"填入补全候选", "Enter", "填入选中的候选，不执行命令。"},
		{"关闭补全列表", "Esc", ""},
		{"Shell 补全", "Tab", "关闭列表并将 Tab 交给 Shell。"},
	} {
		label := ui.Text(a.tr(key.label))
		if key.description != "" {
			label = ui.Column(label, ui.WrappedText(a.tr(key.description)).Muted().FontSize(12)).Gap(2)
		}
		row := ui.Row(label.Grow(1), ui.Text(key.keys).Muted()).Height(54).Padding(0, 18).Gap(10).FillWidth()
		completion = append(completion, row)
	}
	a.showSettingsPage("settings-shortcuts", settingsSurface(header, settingsCard(rows...),
		settingsSection(a.tr("命令补全"), settingsCard(completion...))))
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
			showError(a.trf("此快捷键已用于「%s」", other))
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
			showError(a.trf("此快捷键已用于「%s」", other))
			return
		}
		showError("")
		selection = key
		confirm.Disabled(selection == a.cfg.shortcutKey(b))
	}
	body := ui.Column(ui.Text(b.nameIn(a.cfg.Language)).Bold(), ui.Text(a.tr("请按下新的快捷键")).Muted(), preview, status).Gap(10)
	panel := ui.Dialog(a.tr("修改快捷键"), body,
		ui.Button(a.tr("恢复默认"), func() { save(b.defaultKey()) }).Disabled(selection == b.defaultKey()),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(460)
	a.recordShortcut = &shortcutRecorder{panel: panel, keyDown: record}
	a.showDialog(panel, func() { a.recordShortcut = nil })
}
