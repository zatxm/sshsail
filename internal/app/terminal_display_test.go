package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func TestDisplayPaletteAndBlinkPixels(t *testing.T) {
	catalog := terminalPalettes()
	const originalPaletteCount = 46
	if len(catalog) != originalPaletteCount+45 {
		t.Fatal("palette count", len(catalog))
	}
	seen := make(map[string]bool)
	originals := 0
	for _, p := range catalog {
		if p.name == "" || seen[p.name] || p.light.ink == p.light.paper || p.dark.ink == p.dark.paper {
			t.Fatal("invalid palette", p.name)
		}
		// Some classic palettes intentionally reuse an ANSI color for bright text.
		if !p.classic {
			originals++
			for _, variant := range []terminalColors{p.light, p.dark} {
				colors := make(map[[3]uint8]bool)
				for index, rgb := range variant.ansi {
					if colors[rgb] {
						t.Fatalf("%s repeats ANSI color %d", p.name, index)
					}
					colors[rgb] = true
				}
			}
		}
		seen[p.name] = true
	}
	if originals != originalPaletteCount {
		t.Fatal("original palette count", originals)
	}
	theme := Settings{Theme: "warm-paper"}.colorTheme()
	warm := displayColors("暖纸", ui.Light)
	if warm.paper != theme.Background || warm.ink != theme.Text || warm.cursor != theme.Accent || warm.selection != theme.Raised {
		t.Fatal("warm paper palette must match the application theme")
	}
	for _, name := range []string{"3024", "Ubuntu", "Windows Terminal", "MacOS Terminal", "Rosé Pine Dawn", "XTerm"} {
		if !seen[name] || displayColors(name, ui.Dark) == displayColors("", ui.Dark) {
			t.Fatal("missing classic palette", name)
		}
	}
	p := displayColors("潮汐", ui.Light)
	if p == displayColors("", ui.Light) || displayColors("潮汐", ui.Dark).paper == p.paper || displayColors("retired-palette", ui.Light) != displayColors("", ui.Light) {
		t.Fatal("潮汐 variants")
	}
	for mode, want := range map[string][2]bool{"": {true, true}, "never": {}, "focused": {false, true}, "unfocused": {true, false}} {
		d := terminalDisplay{TextBlink: mode}
		if d.blinkText(false) != want[0] || d.blinkText(true) != want[1] {
			t.Fatal("wrong text blink", mode)
		}
	}
	a := &workspace{cfg: Settings{Terminal: terminalDisplay{Palette: "潮汐", CursorShape: "bar"}}}
	tab := &terminalTab{a: a, screen: term.New(4, 2, 0), panel: ui.Column()}
	tab.setTheme(ui.Light)
	tab.screen.Write([]byte("\x1b[?25l\x1b[5;31;44;4mA\x1b[25mB"))
	w, h := tab.fontStyle().cellWidth, tab.fontStyle().cellHeight
	canvas := ui.Canvas(float32(4*w), float32(h), func(p *ui.Painter) { tab.drawRow(p, 0) })
	tester := ui.NewTester(ui.Box(canvas).Background(p.paper), 4*w, h)
	defer tester.Close()
	before := tester.Snapshot()
	tab.textOff = true
	canvas.Refresh()
	after := tester.Snapshot()
	red := ui.RGB(p.ansi[1][0], p.ansi[1][1], p.ansi[1][2])
	blue := ui.RGB(p.ansi[4][0], p.ansi[4][1], p.ansi[4][2])
	if before.RGBAAt(w/2, h-2) != red || after.RGBAAt(w/2, h-2) != blue || after.RGBAAt(w+w/2, h-2) != red {
		t.Fatal("blink must hide the marked glyph and underline, keep its background and preserve adjacent text")
	}
	if tab.screen.Cursor().Style != term.CursorBar {
		t.Fatal("cursor preference not applied")
	}
	tab.screen.Write([]byte("\x1b[4 q"))
	a.cfg.Terminal.CursorShape = ""
	tab.setTheme(ui.Dark)
	if tab.screen.Cursor().Style != term.CursorUnderline {
		t.Fatal("program cursor overridden")
	}
	tab.screen.Write([]byte("\x1b[0 q"))
	if tab.screen.Cursor().Style != term.CursorBlock {
		t.Fatal("default cursor not restored")
	}
}

func TestTerminalSettingsControls(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 1260, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	press := func(label string) {
		t.Helper()
		for _, n := range host.nodes {
			if n.Label == label && n.Role != "text" && n.Role != "label" {
				if n.Disabled {
					t.Fatalf("disabled %q", label)
				}
				view.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: n.ID})
				frame()
				return
			}
		}
		t.Fatalf("missing action %q", label)
	}
	a.settings()
	frame()
	press("通用")
	for _, width := range []int{minWindowWidth, 2400} {
		host.Width = width
		view.Event(fego.Event{Kind: fego.Resize, Width: width, Height: host.Height})
		for _, n := range host.nodes {
			if n.Label == "主题" && n.Value != "" && width-n.Bounds.Max.X != 50 {
				t.Fatalf("theme at width %d: %v", width, n.Bounds)
			}
		}
	}
	press("返回设置")
	press("终端")
	if a.page != "terminal-settings" {
		t.Fatal(a.page)
	}
	selectPaletteGroup := func(index string) {
		t.Helper()
		group := host.node("调色板类别")
		if group.ID == 0 {
			t.Fatal("palette collection selector is missing")
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: group.ID, Action: "select", Text: index})
		frame()
	}
	selectPaletteGroup("1")
	press("Ubuntu")
	if a.cfg.Terminal.Palette != "Ubuntu" {
		t.Fatal("featured classic palette could not be selected")
	}
	a.terminalSettings()
	frame()
	if host.node("调色板类别").Value != "经典" {
		t.Fatal("settings did not open to the selected palette's collection")
	}
	selectPaletteGroup("0")
	if a.cfg.Terminal.Palette != "Ubuntu" {
		t.Fatal("browsing original palettes changed the applied palette")
	}
	press("潮汐")
	press("增大行间距")
	press("增大列间距")
	press("使用系统字体")
	if host.node("选择字体").ID == 0 {
		t.Fatal("font selector not revealed")
	}
	lastTop := 0
	for _, title := range []string{"调色板", "字体", "光标"} {
		n := host.node(title)
		if n.ID == 0 || n.Bounds.Min.Y <= lastTop {
			t.Fatalf("missing or misplaced section %s: %v", title, n.Bounds)
		}
		lastTop = n.Bounds.Min.Y
	}
	for _, pair := range [][2]string{{"使用系统字体", "闪烁文本"}, {"行间距", "列间距"}, {"光标形状", "光标闪烁"}} {
		left, right := host.node(pair[0]).Bounds, host.node(pair[1]).Bounds
		if left.Empty() || right.Empty() || left.Max.X >= right.Min.X || left.Min.Y+left.Max.Y != right.Min.Y+right.Max.Y {
			t.Fatalf("%v not aligned: %v, %v", pair, left, right)
		}
	}
	for _, width := range []int{minWindowWidth, 2400} {
		host.Width = width
		view.Event(fego.Event{Kind: fego.Resize, Width: width, Height: host.Height})
		for _, label := range []string{"使用系统字体", "闪烁文本", "行间距", "列间距", "光标形状", "光标闪烁"} {
			var caption, control fego.AccessNode
			for _, n := range host.nodes {
				if n.Label != label {
					continue
				}
				if n.Role == "text" {
					caption = n
				} else {
					control = n
				}
			}
			if (label == "闪烁文本" || label == "光标闪烁") && width-control.Bounds.Max.X != 48 {
				t.Fatalf("%s at width %d: right edge %d", label, width, control.Bounds.Max.X)
			}
			gap := control.Bounds.Min.X - caption.Bounds.Max.X
			if caption.ID == 0 || control.ID == 0 || caption.Bounds.Dx() > 110 || gap < 7 || gap > 9 {
				t.Fatalf("%s at width %d: caption %v, control %v, gap %d", label, width, caption.Bounds, control.Bounds, gap)
			}
		}
	}
	press("闪烁文本")
	press("未聚焦")
	press("光标形状")
	press("I形")
	press("光标闪烁")
	press("已禁用")
	want := terminalDisplay{Palette: "潮汐", CustomFont: true, LineSpacing: 11, ColumnSpacing: 11, TextBlink: "unfocused", CursorShape: "bar", CursorBlink: "off"}
	cfg, err := loadSettings()
	if err != nil || cfg.Terminal != want {
		t.Fatalf("saved %+v, %v", cfg.Terminal, err)
	}
	press("显示更多调色板")
	scroll := func(dy float32) {
		view.Event(fego.Event{Kind: fego.Scroll, X: 600, Y: 600, DY: dy})
		frame()
	}
	scroll(740)
	press("子夜航线")
	scroll(-740)
	press("显示较少调色板")
	cfg, err = loadSettings()
	if err != nil || cfg.Terminal.Palette != "子夜航线" || host.node("子夜航线").ID == 0 {
		t.Fatalf("expanded palette selection not retained: %v", err)
	}
	colors := displayColors(cfg.Terminal.Palette, ui.Light)
	if colors == displayColors(cfg.Terminal.Palette, ui.Dark) || colors == displayColors("", ui.Light) {
		t.Fatal("selected palette must have distinct light and dark variants")
	}
	press("使用系统字体")
	if host.node("选择字体").ID != 0 {
		t.Fatal("system font still shows picker")
	}
	for range 9 {
		press("增大行间距")
	}
	if !host.node("增大行间距").Disabled || a.cfg.Terminal.LineSpacing != 20 {
		t.Fatal("spacing limit")
	}
	for range 10 {
		press("减小行间距")
	}
	if !host.node("减小行间距").Disabled || a.cfg.Terminal.LineSpacing != 10 {
		t.Fatal("spacing minimum")
	}
}

func TestFeaturedPaletteNames(t *testing.T) {
	for _, test := range []struct{ language, original string }{
		{"zh-CN", "潮汐"}, {"zh-TW", "潮汐"}, {"en", "Tidal Pool"},
	} {
		t.Run(test.language, func(t *testing.T) {
			a := &workspace{cfg: Settings{Language: test.language}}
			doc := ui.View(a.paletteSettings())
			host := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: 860, Height: 530, Scale: 1}}
			view := doc.Mount(host)
			defer view.Close()
			view.Event(fego.Event{Kind: fego.Paint})
			if host.node(test.original).Bounds.Empty() || host.node(a.tr("暖纸")).Bounds.Empty() || host.node("Ubuntu").ID != 0 {
				t.Fatal("opening the default group should show localized original palettes")
			}
			group := host.node(a.tr("调色板类别"))
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: group.ID, Action: "select", Text: "1"})
			view.Event(fego.Event{Kind: fego.Paint})
			for _, name := range []string{"3024", "Ubuntu", "Windows Terminal", "MacOS Terminal"} {
				if host.node(name).Bounds.Empty() {
					t.Fatalf("classic group is missing %q", name)
				}
			}
			if host.node(test.original).ID != 0 {
				t.Fatal("classic group still shows original palettes")
			}
		})
	}
}

func TestSettingsTabLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{w: &fego.Window{}, ctx: context.Background(), uiTyping: true}
	a.build()
	shell := &tab{title: "Shell"}
	ctx, cancel := context.WithCancel(a.ctx)
	shell.term = &terminalTab{a: a, tab: shell, panel: ui.Column(), screen: term.New(80, 24, 0), ctx: ctx, cancel: cancel}
	a.add(shell)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1000, Height: 720, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	checkBar := func(want bool) {
		t.Helper()
		view.Event(fego.Event{Kind: fego.Paint})
		node := h.node("操作栏")
		if (node.ID != 0 && !node.Bounds.Empty()) != want {
			t.Fatalf("footer visible=%v, want %v", node.ID != 0, want)
		}
		if !want && a.aiRow.Bounds().Y+a.aiRow.Bounds().H < 719 {
			t.Fatalf("settings still reserves bottom space: %+v", a.aiRow.Bounds())
		}
	}
	checkBar(true)
	a.openSettings()
	checkBar(false)
	prefs := a.selectedTab()
	a.terminalSettings()
	checkBar(false)
	a.openSettings()
	if a.page != "terminal-settings" || len(a.tabs) != 2 || !a.isSettingsTab(prefs) {
		t.Fatal("settings was duplicated or reset")
	}
	a.shortcut("previous")
	checkBar(true)
	if a.selectedTab() != shell || a.page != "" {
		t.Fatal("previous tab did not return to shell")
	}
	a.shortcut("next")
	if a.selectedTab() != prefs || a.page != "terminal-settings" {
		t.Fatal("switching tabs lost settings subpage")
	}
	a.cfg.SessionHistory = true
	a.startVisit(prefs)
	if prefs.visitID != "" || a.journal != nil {
		t.Fatal("settings was recorded as a connection")
	}
	a.shortcut("close")
	if a.page != "" || a.active != shell || len(a.tabs) != 1 || ctx.Err() != nil {
		t.Fatal("closing settings affected the running shell")
	}
	a.openSettings()
	a.selectTab(shell)
	a.removeTab(&a.preferences.tab)
	if a.page != "" || a.active != shell || len(a.tabs) != 1 {
		t.Fatal("closing a background settings tab switched pages")
	}
	a.openSettings()
	a.removeTab(shell)
	if !a.settingsVisible() || a.active != nil || len(a.tabs) != 1 {
		t.Fatal("closing the background shell dismissed settings")
	}
	a.shortcut("close")
	if a.closed || a.preferences != nil || a.selectedTab() != nil || len(a.tabs) != 0 || a.page != "" {
		t.Fatal("closing the last settings tab did not leave an empty workspace")
	}
	a.openSettings()
	if len(a.tabs) != 1 || a.page != "settings" {
		t.Fatal("opening settings from the empty workspace")
	}
}

type displaySizeLink struct{ cols, rows int }

func (*displaySizeLink) send([]byte) bool  { return true }
func (l *displaySizeLink) resize(c, r int) { l.cols, l.rows = c, r }
func (*displaySizeLink) close()            {}

func TestDisplayResizesLiveTerminal(t *testing.T) {
	a := &workspace{ctx: context.Background()}
	a.build()
	link := &displaySizeLink{}
	panel := ui.Column().Gap(0).Padding(termPad).Fill()
	screen := term.New(80, 24, 0)
	tab := &terminalTab{a: a, screen: screen, panel: panel, link: link, ctx: a.ctx}
	tester := ui.NewTester(panel, 736, 512)
	defer tester.Close()
	tab.layout(1)
	startC, startR := screen.Size()
	initial := a.termFace
	a.cfg.Terminal = terminalDisplay{LineSpacing: 20, ColumnSpacing: 20}
	a.updateTerminalFont()
	tab.layout(2)
	c, r := screen.Size()
	if a.termFace.cellWidth != 2*initial.cellWidth || a.termFace.cellHeight != 2*initial.cellHeight || c != startC/2 || r != startR/2 || c != link.cols || r != link.rows {
		t.Fatalf("live grid %dx%d -> %dx%d; PTY %dx%d", startC, startR, c, r, link.cols, link.rows)
	}
	tester.Step()
	if tab.rows[0].element.Bounds().H != float32(a.termFace.cellHeight) {
		t.Fatal("row canvas stale")
	}
	var report string
	screen.SetReply(func(b []byte) { report = string(b) })
	screen.Write([]byte("\x1b[16t"))
	if want := fmt.Sprintf("\x1b[6;%d;%dt", a.termFace.cellHeight*2, a.termFace.cellWidth*2); report != want {
		t.Fatalf("HiDPI cell report %q, want %q", report, want)
	}
}

func TestSessionNotesWrapTerminalAtVisibleEdge(t *testing.T) {
	a := &workspace{}
	a.build()
	link := &displaySizeLink{}
	panel := ui.Column().Padding(termPad).Fill()
	tm := &terminalTab{a: a, panel: panel, screen: term.New(80, 24, 10), link: link}
	tm.tab = &tab{term: tm}
	tester := ui.NewTester(panel, 1024, 512)
	defer tester.Close()
	tm.layout(1)
	full, rows := tm.screen.Size()
	a.noteOwner = tm.tab
	tm.layout(1)
	cols, height := tm.screen.Size()
	want := int(1024-a.sessionNoteWidth(1024)-2*termPad) / a.termFace.cellWidth
	if cols != want || link.cols != want || cols >= full || height != rows {
		t.Fatalf("visible grid %dx%d, PTY %d, want %dx%d", cols, height, link.cols, want, rows)
	}
	tm.screen.Write([]byte(strings.Repeat("x", cols) + "AB"))
	if c := tm.screen.Cursor(); c.X != 2 || c.Y != 1 || !tm.screen.Row(0).Wrapped {
		t.Fatal("long input did not wrap at the edge of the notes", c)
	}
	a.preferredNoteWidth = 620
	tm.layout(1)
	half := int(512-2*termPad) / a.termFace.cellWidth
	if cols, _ := tm.screen.Size(); cols != half || link.cols != half {
		t.Fatalf("terminal width did not follow the widened note: grid=%d PTY=%d want=%d", cols, link.cols, half)
	}
	a.noteOwner = nil
	tm.layout(1)
	if c, r := tm.screen.Size(); c != full || r != rows || link.cols != full || tm.screen.Cursor().Y != 0 {
		t.Fatal("closing notes did not restore sizing and reflow")
	}
}

func TestDisplayCursorBlinkPolicy(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		period  time.Duration
		enabled bool
	}{
		{"", 0, false}, {"", 600 * time.Millisecond, true}, {"off", 600 * time.Millisecond, false}, {"on", 0, true},
	} {
		d := terminalDisplay{CursorBlink: tc.mode}
		on, period := d.blinkCursor(tc.period)
		if on != tc.enabled || on && period <= 0 {
			t.Fatal(tc.mode, on, period)
		}
	}
}

func TestSettingsChildReturnPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	guard, err := newGuard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, ctx: context.Background(), guard: guard}
	a.build()
	a.settings()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1060, Height: 1950, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	paint := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	paint()
	bottom := 0
	for _, label := range []string{"应用", "终端", "安全", "备份和同步", "键盘快捷键", "日志", "工具", "查看录制"} {
		bounds := h.node(label).Bounds
		if bounds.Empty() || bounds.Min.Y < bottom {
			t.Fatalf("settings entry %q is missing or out of order: %v", label, bounds)
		}
		bottom = bounds.Max.Y
	}
	press := func(label, dest string) {
		t.Helper()
		for _, n := range h.nodes {
			if n.Label == label && n.Role != "text" && (label != "AI" || n.Bounds.Min.X > 46) && !n.Disabled && !n.Bounds.Empty() {
				view.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: n.ID})
				paint()
				if a.page != dest {
					t.Fatalf("%s: got %s, want %s", label, a.page, dest)
				}
				return
			}
		}
		t.Fatalf("missing %q in %s", label, a.page)
	}
	if h.node("MCP").ID != 0 {
		t.Fatal("MCP should not appear on the settings home page")
	}
	const back = "返回上一页"
	press("AI", "ai-settings")
	if !h.node("打开AI").Disabled {
		t.Fatal("chat entry enabled without a provider")
	}
	press("对话历史", "assistant-saved")
	press(back, "ai-settings")
	press(back, "settings")

	a.cfg.Providers = []aiProvider{{ID: "provider", Name: "Example", Model: "example-model"}}
	dir, err := dataDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := editChats(func([]savedChat) ([]savedChat, error) {
		return []savedChat{{ID: "one", Title: "Earlier chat", Provider: "provider", Model: "example-model"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	press("AI", "ai-settings")
	press("更多", "ai-settings")
	press("模型", "ai-models")
	press(back, "ai-settings")
	press("对话历史", "assistant-saved")
	press("打开", "assistant-saved")
	if !a.aiPaneOpen || a.aiPanePage != "chat" {
		t.Fatal("history did not open in right panel")
	}
	press("关闭AI", "assistant-saved")
	a.cfg.Providers = nil
	press("打开", "assistant-saved")
	if a.aiPanePage != "detail" {
		t.Fatal("missing read-only history")
	}
	press("关闭AI", "assistant-saved")
	press(back, "ai-settings")
	press("MCP", "mcp")
	press("查看记录", "mcp-activity")
	press("刷新", "mcp-activity")
	press(back, "mcp")
	press(back, "ai-settings")
	press(back, "settings")
	if _, err := a.runAssistantAction(assistantCall{name: "open_mcp"}); err != nil || a.page != "mcp" {
		t.Fatalf("AI shortcut did not open MCP: %v", err)
	}
	paint()
	press(back, "ai-settings")
	press(back, "settings")
	for _, section := range []struct{ name, id string }{
		{"通用", "general"}, {"终端", "terminal-settings"}, {"键盘快捷键", "settings-shortcuts"}, {"备份和同步", "backup"}, {"日志", "logs"},
	} {
		press(section.name, section.id)
		press("返回设置", "settings")
	}
	press("安全", "security")
	press("查看会话历史", "history")
	b := h.node("安全").Bounds
	if b.Empty() {
		t.Fatal("missing return to security")
	}
	x, y := float32(b.Min.X+b.Dx()/2), float32(b.Min.Y+b.Dy()/2)
	view.Event(fego.Event{Kind: fego.PointerDown, X: x, Y: y, Button: 1})
	view.Event(fego.Event{Kind: fego.PointerUp, X: x, Y: y, Button: 1})
	paint()
	if a.page != "security" {
		t.Fatal("history did not return to security")
	}
	press("返回设置", "settings")
	press("关于", "settings")
	if a.currentDialog() == nil {
		t.Fatal("about dialog did not open")
	}
	if h.node("版本号").ID == 0 || h.node("内存").ID != 0 {
		t.Fatal("expected version details without memory usage in About")
	}
	press("关闭", "settings")
	if a.currentDialog() != nil {
		t.Fatal("about dialog did not close")
	}
}

func TestTerminalRepaintDoesNotAllocate(t *testing.T) {
	a := &workspace{}
	a.build()
	panel := ui.Column().Gap(0).Padding(termPad).Fill()
	tm := &terminalTab{a: a, panel: panel, screen: term.New(80, 24, 100), link: &displaySizeLink{}}
	tm.setTheme(a.cfg.colorTheme())
	tester := ui.NewTester(panel, 640, 240)
	defer tester.Close()
	tm.layout(1)
	tm.screen.Write([]byte("\x1b[32mls -la\x1b[0m drwxr-xr-x 目录 ✓\r\n\x1b[1;31merror\x1b[0m: 失败"))
	tester.Step()
	repaint := func() {
		for i := range tm.rows {
			tm.rows[i].element.Refresh()
		}
		tester.Step()
	}
	// Glyph sprites are cached on their second use. Warm up before measuring steady redraws.
	repaint()
	if allocs := testing.AllocsPerRun(5, repaint); allocs != 0 {
		t.Fatalf("repainting the screen allocated %.0f times", allocs)
	}
}
