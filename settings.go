package main

import (
	"fmt"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) savePreferences(s Settings) bool {
	s.AI.DefaultProvider = s.defaultAIProvider()
	if err := saveSettings(s); err != nil {
		a.notice(a.tr(err.Error()))
		return false
	}
	a.applyPreferences(s)
	return true
}

func (a *workspace) applyPreferences(s Settings) {
	modelsChanged := !reflect.DeepEqual(a.cfg.Providers, s.Providers)
	resetEmptyChat := a.cfg.defaultAIProvider() != s.defaultAIProvider() && len(a.aiChat) == 0 && a.chatID == "" && a.aiDraft == "" && len(a.aiImages) == 0 && a.aiCancel == nil
	saveModeChanged := a.cfg.AI.savesChats() != s.AI.savesChats()
	oldDisplay := a.cfg.Terminal
	oldDisplay.Completion = s.Terminal.Completion
	displayChanged := oldDisplay != s.Terminal
	cursorChanged := a.cfg.Terminal.CursorBlink != s.Terminal.CursorBlink
	presetChanged := a.cfg.WindowPreset != s.WindowPreset
	if a.cfg.activeSync() != s.activeSync() {
		a.syncStatus = ""
		a.nextSync = time.Time{}
	}
	a.cfg = s
	if presetChanged && a.bar != nil {
		a.refreshTabs()
	}
	if !s.Terminal.Completion {
		for _, tab := range a.tabs {
			if tab.term != nil && tab.term.completion != nil {
				tab.term.hideCompletion()
				tab.term.completion = nil
			}
		}
	}
	if resetEmptyChat {
		a.aiProviderID, a.aiModel = "", ""
	}
	if a.aiNav != nil && (modelsChanged || resetEmptyChat) {
		a.updateAssistantEntries()
		if !s.assistantAvailable() && a.aiPaneOpen && a.aiPanePage == "chat" {
			a.closeAssistant()
		}
		if a.aiPanePage == "chat" {
			if a.aiPaneOpen {
				a.showChat()
			} else {
				a.aiPanePage = ""
				a.aiPane.Children()
			}
		}
	}
	if saveModeChanged && a.aiPaneContext != nil {
		a.aiPaneContext()
	}
	if displayChanged && a.doc != nil {
		if cursorChanged {
			a.refreshSystemCaret()
			a.stopCursorBlink()
		}
		a.updateTerminalFont()
		for _, tab := range a.tabs {
			if tab.term != nil {
				tab.term.setTheme(a.cfg.colorTheme())
				tab.term.repaint(true)
			}
		}
		a.layoutTerminal()
	}
	if a.mcp != nil {
		for _, j := range a.mcp.jobs {
			if !j.shared(s.MCP) {
				j.stop()
			}
		}
	}
}

func settingsCard(rows ...*ui.Element) *ui.Element {
	children := make([]*ui.Element, 0, len(rows)*2-1)
	for i, row := range rows {
		if i > 0 {
			children = append(children, ui.Separator().FillWidth())
		}
		children = append(children, row)
	}
	return ui.Card(children...).Radius(12).Padding(0).Gap(0).FillWidth()
}

func listPagination(page, pages, total int, onChange func(int)) *ui.Element {
	return ui.PaginationWithTotal(page, pages, total, onChange).Justify(ui.End)
}

func settingControl(icon, label string, controls ...*ui.Element) *ui.Element {
	return ui.Row(append([]*ui.Element{glyph(icon), ui.Text(label)}, controls...)...).Gap(8)
}

func settingsSection(title string, content *ui.Element, actions ...*ui.Element) *ui.Element {
	heading := ui.Text(title).Bold()
	if len(actions) > 0 {
		heading = ui.Row(append([]*ui.Element{heading.Grow(1)}, actions...)...).Gap(4).FillWidth()
	}
	return ui.Column(heading, content).Gap(10).FillWidth()
}

func settingsRow(icon, label string, controls ...*ui.Element) *ui.Element {
	content := append([]*ui.Element{glyph(icon), ui.Text(label).Grow(1)}, controls...)
	return ui.Row(content...).Height(52).Gap(10).Padding(0, 18).FillWidth()
}

// Keep both groups at the edges. Only wrap when their measured widths no longer fit.
func settingsPair(left, right *ui.Element, height, inset float32) (*ui.Element, func()) {
	row := ui.Row(left, right).Justify(ui.SpaceBetween).Gap(12).Padding(0, inset).Height(height).FillWidth()
	second := ui.Row().Justify(ui.End).Padding(0, inset).Height(height).FillWidth().Hidden(true)
	stacked := false
	layout := func() {
		width := row.Bounds().W
		if width <= 0 || left.Bounds().W <= 0 || right.Bounds().W <= 0 {
			return
		}
		wrap := left.Bounds().W+right.Bounds().W+2*inset+12 > width
		if wrap == stacked {
			return
		}
		stacked = wrap
		if wrap {
			row.Children(left)
			second.Children(right).Hidden(false)
		} else {
			second.Children().Hidden(true)
			row.Children(left, right)
		}
	}
	return ui.Column(row, second).Gap(0).FillWidth(), layout
}

func settingsGroup(title string, rows ...*ui.Element) *ui.Element {
	return ui.Column(ui.Text(title).Muted().FontSize(13), settingsCard(rows...)).Gap(10).FillWidth()
}

func settingsSurface(children ...*ui.Element) *ui.Element {
	return ui.ScrollView(ui.Column(children...).Gap(22).Padding(28, 32).FillWidth()).Fill()
}

func (a *workspace) isSettingsTab(t *tab) bool {
	return a.preferences != nil && t == &a.preferences.tab
}

func (a *workspace) settingsVisible() bool {
	return a.preferences != nil && a.page == a.preferences.page
}

func (a *workspace) visiblePageTab() *tab {
	if a.settingsVisible() {
		return &a.preferences.tab
	}
	if a.toolbox != nil && a.page == "toolbox" {
		return &a.toolbox.tab
	}
	if a.notebookVisible() {
		return &a.notes.notebook.tab
	}
	return nil
}

func (a *workspace) isPageTab(t *tab) bool {
	return a.isSettingsTab(t) || a.isToolboxTab(t) || a.isNotebookTab(t)
}

func (a *workspace) selectedTab() *tab {
	if t := a.visiblePageTab(); t != nil {
		return t
	}
	return a.active
}

func (a *workspace) openSettings() {
	if a.preferences == nil {
		a.settings()
	} else if !a.settingsVisible() {
		a.preferences.resume()
	}
}

func (a *workspace) showSettingsPage(id string, content *ui.Element) {
	if a.preferences == nil {
		a.preferences = &settingsTab{}
		a.tabs = append(a.tabs, &a.preferences.tab)
	}
	p := a.preferences
	p.pairLayouts = nil
	p.refreshUpdate = nil
	if id == "settings" {
		p.parents = nil
	}
	p.page = id
	p.resume = func() { a.showPage(id, content) }
	switch id {
	case "security":
		p.resume = a.securityPage
	case "backup":
		p.resume = a.backupPage
	case "mcp":
		p.resume = a.mcpPage
	case "mcp-activity":
		p.resume = a.mcpActivityPage
	}
	a.showPage(id, content)
}

func (a *workspace) generalSettings() {
	languages := []string{"zh-CN", "zh-TW", "en"}
	language := ui.Select([]string{"简体中文", "繁體中文", "English"}, slices.Index(languages, a.cfg.language())).Width(136)
	language.Label(a.tr("语言")).OnSelect(func(i int) {
		next := a.cfg
		next.Language = languages[i]
		if !a.savePreferences(next) {
			language.SetSelected(slices.Index(languages, a.cfg.language()))
			return
		}
		a.refreshLanguage()
		a.generalSettings()
	})

	themes := []string{"light", "dark"}
	theme := ui.Select(a.trOptions([]string{"浅色", "深色"}), max(0, slices.Index(themes, a.cfg.Theme))).Width(136)
	theme.Label(a.tr("主题")).OnSelect(func(i int) {
		next := a.cfg
		next.Theme = themes[i]
		if !a.savePreferences(next) {
			theme.SetSelected(max(0, slices.Index(themes, a.cfg.Theme)))
			return
		}
		a.applyTheme()
		a.refreshNav()
	})
	appearance, layout := settingsPair(
		settingControl("language", a.tr("语言"), language),
		settingControl("theme", a.tr("主题"), theme),
		74, 18)

	startupLabel := a.tr("启动后窗口")
	modes := []string{"maximized", "last", "default"}
	startup := ui.Select(a.trOptions([]string{"最大化", "上次关闭", "默认"}), slices.Index(modes, a.cfg.windowMode())).Width(150).Label(startupLabel)
	startup.OnSelect(func(i int) {
		next := a.cfg
		next.StartupWindow, next.Maximized = modes[i], nil
		if !a.savePreferences(next) {
			startup.SetSelected(slices.Index(modes, a.cfg.windowMode()))
		}
	})
	gpuLabel := a.tr("GPU呈现")
	gpu := ui.Switch("", a.w.GPUActive()).Label(gpuLabel)
	gpu.OnToggle(func(on bool) {
		next := a.cfg
		next.GPU = on
		if a.savePreferences(next) {
			a.w.SetGPUEnabled(on)
		}
		gpu.SetChecked(a.w.GPUActive())
	})
	windowRows := []*ui.Element{
		settingsRow("window", startupLabel, startup),
		settingsRow("chip", gpuLabel, gpu),
		a.windowSizesRow(),
	}
	if runtime.GOOS == "linux" {
		windowRows = append(windowRows, a.displayBackendRow())
	}

	updates, refreshUpdate := a.appUpdateSection()
	a.featurePage("general", "通用", settingsCard(appearance), settingsSection(a.tr("窗口"), settingsCard(windowRows...)), updates)
	a.preferences.pairLayouts = []func(){layout}
	a.preferences.refreshUpdate = refreshUpdate
}

func (a *workspace) resetGeneralSettings() {
	previous := a.cfg
	next := previous
	next.Language, next.Theme, next.StartupWindow, next.Display = "", "", "", ""
	next.GPU, next.AutoCheckUpdates, next.Maximized = false, false, nil
	next.WindowSizes, next.WindowPreset = nil, windowSize{}
	if !a.savePreferences(next) {
		return
	}
	a.update.prompt = false
	a.w.SetGPUEnabled(false)
	if previous.language() != next.language() {
		a.refreshLanguage()
	}
	if previous.Theme != next.Theme {
		a.applyTheme()
	}
	a.generalSettings()
	if runtime.GOOS == "linux" && previous.Display != next.Display {
		a.confirmRestart()
	}
}

func (a *workspace) refreshLanguage() {
	a.relabelNavigation()
	a.refreshControlRows()
	if a.fileView != nil {
		a.updateFileSlot()
		a.fileView.render()
	}
	for _, tab := range a.tabs {
		if tab.remote != nil {
			tab.remote.localize()
		}
	}
}

// displayBackendRow chooses the Linux window system, applied at the next start.
func (a *workspace) displayBackendRow() *ui.Element {
	backends := []string{"", "wayland", "x11"}
	label := a.tr("窗口系统")
	selected := func() int { return max(0, slices.Index(backends, a.cfg.Display)) }
	display := ui.Select(a.trOptions([]string{"自动", "Wayland", "X11"}), selected()).Width(150).Label(label)
	display.OnSelect(func(i int) {
		if backends[i] == a.cfg.Display {
			return
		}
		next := a.cfg
		next.Display = backends[i]
		if !a.savePreferences(next) {
			display.SetSelected(selected())
			return
		}
		a.confirmRestart()
	})
	return settingsRow("window", label, display)
}

func (a *workspace) settings() {
	shortcuts := a.tr("键盘快捷键")
	about := a.tr("关于")
	recordings := a.tr("查看录制")
	recordingRow := settingsRow("playback", recordings, glyph("right")).Label(recordings)
	application := settingsGroup(a.tr("应用"),
		settingsRow("settings", a.tr("通用"), glyph("right")).Label(a.tr("通用")).OnClick(a.generalSettings),
		settingsRow("terminal", a.tr("终端"), glyph("right")).Label(a.tr("终端")).OnClick(a.terminalSettings),
		settingsRow("keys", shortcuts, glyph("right")).Label(shortcuts).OnClick(a.shortcutSettings),
		recordingRow.OnClick(func() { a.openRecording(recordingRow) }),
		settingsRow("info", about, ui.Text(version).Muted(), glyph("right")).Label(about).OnClick(a.about))
	var features []*ui.Element
	for _, item := range []struct {
		icon, title string
		open        func()
	}{{"keychain", "安全", a.securityPage}, {"cloud-sync", "备份和同步", a.backupPage}, {"ai", "AI", a.aiSettings}, {"mcp", "MCP", a.mcpPage}} {
		title := a.tr(item.title)
		features = append(features, settingsRow(item.icon, title, glyph("right")).Label(title).OnClick(item.open))
	}
	a.showSettingsPage("settings", settingsSurface(application, settingsGroup(a.tr("工具"), features...)))
}

func (a *workspace) about() {
	row := func(label, value string) *ui.Element {
		return ui.Row(ui.Text(a.tr(label)).Muted().Width(126), ui.Text(value).Grow(1)).
			Height(34).Gap(12).FillWidth()
	}
	fegoVersion := ""
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range build.Deps {
			if dep.Path == "github.com/zatxm/fego/v26" {
				fegoVersion = dep.Version
				break
			}
		}
	}
	rows := []*ui.Element{
		row("名称", appName),
		row("版本号", version),
		row("Golang", runtime.Version()),
		row("Fego", fegoVersion),
	}
	if data, err := os.ReadFile("/proc/self/statm"); err == nil {
		if fields := strings.Fields(string(data)); len(fields) > 1 {
			if pages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				rows = append(rows, row("本进程内存", fmt.Sprintf("%.1f MiB", float64(pages)*float64(os.Getpagesize())/(1<<20))))
			}
		}
	}
	a.showDialog(ui.Dialog(a.tr("关于"), ui.Column(rows...).Gap(8), ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(560).Radius(12), nil)
}

func (a *workspace) featurePage(id, title string, children ...*ui.Element) {
	back := ui.Row(glyph("back"), ui.Text(a.tr("设置"))).Label(a.tr("返回设置")).OnClick(a.settings)
	a.settingsContent(id, a.tr(title), back, children...)
}

func (a *workspace) settingsContent(id, title string, back *ui.Element, children ...*ui.Element) {
	head := ui.Row(back, ui.Text(title).Bold().FontSize(20)).Gap(16).FillWidth()
	if reset := a.settingsResetButton(id); reset != nil {
		head.Append(ui.Box().Grow(1), reset)
	}
	a.showSettingsPage(id, settingsSurface(append([]*ui.Element{head}, children...)...))
}

func (a *workspace) settingsResetButton(id string) *ui.Element {
	var reset func()
	switch id {
	case "general":
		reset = a.resetGeneralSettings
	case "terminal-settings":
		reset = func() {
			if a.saveDisplay(terminalDisplay{}) {
				a.terminalSettings()
			}
		}
	case "settings-shortcuts":
		reset = func() {
			next := a.cfg
			next.Shortcuts = nil
			if a.savePreferences(next) {
				a.shortcutSettings()
			}
		}
	default:
		return nil
	}
	return iconButton("reset", a.tr("恢复默认"), reset)
}

// Only explicit navigation adds a parent. Refreshing a page or reselecting
// the settings tab must leave its return path intact.
func (a *workspace) settingsChild(parent, open func()) func() {
	return func() {
		p := a.preferences
		page := p.page
		open()
		if p.page != page {
			p.parents = append(p.parents, parent)
		}
	}
}

func (a *workspace) previousSettingsPage() {
	p := a.preferences
	if n := len(p.parents); n > 0 {
		parent := p.parents[n-1]
		p.parents[n-1] = nil
		p.parents = p.parents[:n-1]
		parent()
		return
	}
	a.settings()
}

func (a *workspace) settingsBackIcon() *ui.Element {
	return iconButton("back", a.tr("返回上一页"), a.previousSettingsPage)
}
