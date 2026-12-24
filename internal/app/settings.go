package app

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
	"go.uber.org/zap"
)

func (a *workspace) savePreferences(s Settings) bool {
	s.AI.DefaultProvider = s.defaultAIProvider()
	if err := saveSettings(s); err != nil {
		zap.L().Error("保存设置失败", logError(err))
		a.noticeError(a.tr(err.Error()))
		return false
	}
	a.applyPreferences(s)
	return true
}

func (a *workspace) applyPreferences(s Settings) {
	proxyChanged := a.cfg.ProxyURL != s.ProxyURL
	zCodeChanged := !reflect.DeepEqual(a.cfg.ZCode, s.ZCode)
	modelsChanged := !reflect.DeepEqual(a.cfg.Providers, s.Providers)
	resetEmptyChat := a.cfg.defaultAIProvider() != s.defaultAIProvider() && len(a.aiChat) == 0 && a.chatID == "" && a.aiDraft == "" && len(a.aiImages) == 0 && len(a.aiReferences) == 0 && a.aiCancel == nil
	permissionChanged := a.cfg.AI.permission() != s.AI.permission()
	// An in-flight turn uses a snapshot of its permissions. Revoke that
	// snapshot before another tool can run under a less restrictive policy.
	if a.aiCancel != nil && (!a.zCodeMode && !a.aiGeneralChat && permissionChanged && s.AI.permission() < a.chatPermission() ||
		a.cfg.AI.ShowSecrets && !s.AI.ShowSecrets ||
		a.zCodeMode && (!s.ZCode.Enabled || !reflect.DeepEqual(a.cfg.ZCode.Defaults, s.ZCode.Defaults) || !reflect.DeepEqual(a.cfg.ZCode.Paths, s.ZCode.Paths))) {
		a.aiPolicyStopped = true
		a.aiCancel()
	}
	if permissionChanged {
		a.aiPermission = nil
		a.otherChat.permission = nil
	}
	saveModeChanged := a.cfg.AI.savesChats() != s.AI.savesChats()
	oldDisplay := a.cfg.Terminal
	oldDisplay.Completion = s.Terminal.Completion
	displayChanged := oldDisplay != s.Terminal
	cursorChanged := a.cfg.Terminal.CursorBlink != s.Terminal.CursorBlink
	presetChanged := a.cfg.WindowPreset != s.WindowPreset
	serviceChanged := a.cfg.activeSync() != s.activeSync()
	if serviceChanged || !reflect.DeepEqual(a.cfg.BackupScope, s.BackupScope) {
		a.backupRevision++
	}
	if serviceChanged {
		a.lastSync = backupOutcome{}
		if a.lastBackup.Operation == "remote" || a.lastBackup.Operation == "overwrite" {
			a.lastBackup = backupOutcome{}
		}
		a.syncStatus, a.syncFailed = "", false
		a.nextSync = time.Time{}
	}
	if a.logs != nil && a.cfg.Logs != s.Logs {
		a.logs.configure(s.Logs)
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
		a.aiEffort = nil
	}
	if a.aiNav != nil && (modelsChanged || resetEmptyChat || zCodeChanged) {
		a.updateAssistantEntries()
		if !s.assistantAvailable() && a.aiPaneOpen && a.aiPanePage == "chat" {
			a.closeAssistant()
		}
		// Changing an unrelated mode must not cancel a running request.
		rebuild := modelsChanged || resetEmptyChat || zCodeChanged && a.aiCancel == nil && len(availableModels(s.Providers)) == 0
		if a.zCodeMode {
			rebuild = zCodeChanged && (a.aiCancel == nil || !s.ZCode.Enabled)
		}
		if a.aiPanePage == "chat" && rebuild {
			if a.aiPaneOpen {
				a.showChat()
			} else {
				a.aiPanePage = ""
				a.aiPane.Children()
			}
		}
	}
	if (saveModeChanged || permissionChanged || proxyChanged) && a.aiPaneContext != nil {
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
	card := ui.Card(children...).Radius(12).Padding(0).Gap(0).FillWidth()
	return ui.Box(card).Padding(0, 0, ui.CardShadowHeight, 0).FillWidth()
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
	p.refreshLogs = nil
	p.page = id
	p.resume = func() { a.showPage(id, content) }
	switch id {
	case "logs":
		p.resume = a.logsPage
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

	labels := make([]string, len(appThemes))
	for i := range appThemes {
		labels[i] = a.tr(appThemes[i].label)
	}
	theme := ui.Select(labels, themeIndex(a.cfg.Theme)).Width(136)
	theme.Label(a.tr("主题")).OnSelect(func(i int) {
		next := a.cfg
		next.Theme = appThemes[i].id
		if !a.savePreferences(next) {
			theme.SetSelected(themeIndex(a.cfg.Theme))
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
	a.featurePage("general", "通用", settingsCard(appearance, a.generalProxyRow()), settingsSection(a.tr("窗口"), settingsCard(windowRows...)), updates)
	a.preferences.pairLayouts = []func(){layout}
	a.preferences.refreshUpdate = refreshUpdate
}

func (a *workspace) generalProxyRow() *ui.Element {
	label := a.tr("代理地址")
	field := ui.TextInput(a.cfg.ProxyURL).Label(label).Placeholder("socks5://127.0.0.1:1081").Grow(1).Height(36)
	warning := ui.WrappedText("").FillWidth().FontSize(13).TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	save := iconButton("save", a.tr("保存代理地址"), nil).Disabled(true)
	check := func(text string) {
		address := strings.TrimSpace(text)
		_, err := httpProxyURL(address)
		save.Disabled(err != nil || address == a.cfg.ProxyURL)
		warning.Hidden(err == nil)
		if err != nil {
			warning.SetText(a.tr(err.Error()))
		}
	}
	apply := func() {
		address := strings.TrimSpace(field.Text())
		if _, err := httpProxyURL(address); err != nil {
			return
		}
		next := a.cfg
		next.ProxyURL = address
		if address == a.cfg.ProxyURL || a.savePreferences(next) {
			field.SetText(address)
			check(address)
		}
	}
	field.OnChange(check).OnSubmit(apply)
	save.OnClick(apply)
	row := ui.Row(glyph("port"), ui.Text(label), field, save).Gap(10).FillWidth()
	return ui.Column(row, warning).Gap(4).Padding(10, 18).FillWidth()
}

func (a *workspace) resetGeneralSettings() {
	previous := a.cfg
	next := previous
	next.Language, next.Theme, next.StartupWindow, next.Display = "", "", "", ""
	next.GPU, next.AutoCheckUpdates, next.Maximized = false, false, nil
	next.ProxyURL, next.UseUpdateProxy = "", false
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

func (a *workspace) settingsLink(icon, key string, open func()) *ui.Element {
	title := a.tr(key)
	return settingsRow(icon, title, glyph("right")).Label(title).OnClick(open)
}

func (a *workspace) settings() {
	link := a.settingsLink
	about := a.tr("关于")
	recordings := a.tr("查看录制")
	recordingRow := settingsRow("playback", recordings, glyph("right")).Label(recordings)
	application := settingsGroup(a.tr("应用"),
		link("settings", "通用", a.generalSettings),
		link("terminal", "终端", a.terminalSettings),
		link("keychain", "安全", a.securityPage),
		link("cloud-sync", "备份和同步", a.backupPage),
		link("keys", "键盘快捷键", a.shortcutSettings),
		link("logs", "日志", a.logsPage),
		settingsRow("info", about, ui.Text(version).Muted(), glyph("right")).Label(about).OnClick(a.about))
	tools := settingsGroup(a.tr("工具"),
		recordingRow.OnClick(func() { a.openRecording(recordingRow) }),
		link("ai", "AI", a.aiSettings))
	a.showSettingsPage("settings", settingsSurface(application, tools))
}

func (a *workspace) about() {
	row := func(label, value string) *ui.Element {
		return ui.Row(ui.Text(a.tr(label)).Muted().Width(126), ui.Text(value).Grow(1)).
			Height(34).Gap(12).FillWidth()
	}
	var rows []*ui.Element
	for _, field := range AboutFields(version) {
		rows = append(rows, row(field[0], field[1]))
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

// A direct link from chat and a click in Settings share the same parent.
func (a *workspace) previousSettingsPage() {
	switch a.page {
	case "mcp-activity":
		a.mcpPage()
	case "mcp", "ai-models", "assistant-saved", "zcode-settings":
		a.aiSettings()
	default:
		a.settings()
	}
}

func (a *workspace) settingsBackIcon() *ui.Element {
	return iconButton("back", a.tr("返回上一页"), a.previousSettingsPage)
}

func AboutFields(version string) [][2]string {
	fegoVersion := ""
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range build.Deps {
			if dep.Path == "github.com/zatxm/fego/v26" {
				fegoVersion = strings.TrimPrefix(dep.Version, "v")
				break
			}
		}
	}
	rows := [][2]string{
		{"名称", appName},
		{"版本号", version},
		{"Golang", runtime.Version()},
		{"Fego", fegoVersion},
	}
	if runtime.GOOS == "android" {
		if data, err := os.ReadFile("/proc/self/smaps_rollup"); err == nil {
			if pss, rss := androidMemory(string(data)); pss > 0 && rss >= pss {
				return append(rows, [2]string{"内存", fmt.Sprintf("%.1f MiB (PSS)", float64(pss)/1024)},
					[2]string{"驻留内存", fmt.Sprintf("%.1f MiB (RSS)", float64(rss)/1024)})
			}
		}
	}
	if data, err := os.ReadFile("/proc/self/statm"); err == nil {
		if fields := strings.Fields(string(data)); len(fields) > 1 {
			if pages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				rows = append(rows, [2]string{"内存", fmt.Sprintf("%.1f MiB", float64(pages)*float64(os.Getpagesize())/(1<<20))})
			}
		}
	}
	return rows
}

func androidMemory(rollup string) (pss, rss uint64) {
	for line := range strings.Lines(rollup) {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		switch fields[0] {
		case "Pss:":
			pss, _ = strconv.ParseUint(fields[1], 10, 64)
		case "Rss:":
			rss, _ = strconv.ParseUint(fields[1], 10, 64)
		}
	}
	return pss, rss
}
