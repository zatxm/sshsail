package app

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestProcessTreeMemory(t *testing.T) {
	proc := t.TempDir()
	for path, data := range map[string]string{
		"10/statm":            "100 20",
		"10/smaps_rollup":     "Pss: 40 kB\n",
		"10/task/10/children": "11 ",
		"10/task/15/children": "12 11 13 ", // Another thread, duplicate and exited child.
		"11/stat":             "11 (child shell) S 10 11 11",
		"11/statm":            "80 12",
		"11/smaps_rollup":     "Pss: 16 kB\n",
		"11/task/11/children": "14 ",
		"12/stat":             "12 (cli) S 10 12 12",
		"12/statm":            "20 3",
		"14/stat":             "14 (sub) command) R 11 12 12",
		"14/statm":            "10 2",
		"20/stat":             "20 (other) S 1 20 20",
		"20/statm":            "500 300", // Unrelated process.
	} {
		name := filepath.Join(proc, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page := uint64(os.Getpagesize() / 1024)
	if got, want := processTreeMemoryKiB(proc, 10, false), 37*page; got != want {
		t.Fatalf("RSS %d KiB, want %d", got, want)
	}
	if err := os.RemoveAll(filepath.Join(proc, "10/task")); err != nil {
		t.Fatal(err)
	}
	if got, want := processTreeMemoryKiB(proc, 10, true), 56+5*page; got != want {
		t.Fatalf("PSS with per-process RSS fallback %d KiB, want %d", got, want)
	}
}

func TestAndroidMemory(t *testing.T) {
	if got := androidPSS("Rss: 192000 kB\nPss: 49000 kB\nPss_Anon: 32000 kB\nSwapPss: 10 kB\n"); got != 49000 {
		t.Fatalf("PSS %d", got)
	}
	if got := androidPSS("Rss: 192000 kB\nPss_Anon: 32000 kB\nSwapPss: 10 kB\n"); got != 0 {
		t.Fatalf("expected fallback without PSS, got %d", got)
	}
}

func TestAppThemeVariants(t *testing.T) {
	if themeIndex("") != themeIndex("light") || themeIndex("unknown") != themeIndex("light") {
		t.Fatal("missing and unknown themes must use classic white")
	}
	for i, preset := range appThemes {
		if themeIndex(preset.id) != i || localize("en", preset.label) == preset.label {
			t.Errorf("invalid theme choice %q", preset.id)
		}
		want := ui.Light
		switch preset.id {
		case "dark", "midnight", "twilight", "pine", "black-gold",
			"deep-sea", "indigo", "olive", "burgundy", "graphite":
			want = ui.Dark
		}
		theme := Settings{Theme: preset.id}.colorTheme()
		if darkColor(theme.Text) == darkColor(theme.Background) || darkColor(theme.AccentText) == darkColor(theme.Accent) {
			t.Errorf("text and background have matching brightness in %s", preset.id)
		}
		if displayColors("", theme).cursor != displayColors("", want).cursor ||
			displayColors("潮汐", theme) != displayColors("潮汐", want) {
			t.Errorf("wrong terminal palette variant for %s", preset.id)
		}
	}
}

func TestThemeMenuAtMinimumWindowSize(t *testing.T) {
	previous := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previous })
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.build()
	a.generalSettings()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	view.Event(fego.Event{Kind: fego.Paint})
	for _, n := range h.nodes {
		if n.Label == "主题" && n.Value != "" {
			h.Click(float32(n.Bounds.Max.X-12), float32(n.Bounds.Min.Y+n.Bounds.Dy()/2))
			break
		}
	}
	first := h.node(appThemes[0].label).Bounds
	if first.Empty() {
		t.Fatal("theme menu did not open")
	}
	h.Send(fego.Event{Kind: fego.Scroll, X: float32(first.Min.X + 10), Y: float32(first.Min.Y + 10), DY: 1200})
	want := appThemes[len(appThemes)-1]
	r := h.node(want.label).Bounds
	if r.Empty() || r.Max.Y > h.Height {
		t.Fatalf("last theme outside menu: %v", r)
	}
	h.Click(float32(r.Min.X+r.Dx()/2), float32(r.Min.Y+r.Dy()/2))
	if a.cfg.Theme != want.id || h.Snapshot().RGBAAt(0, 0) != want.colors.Sidebar {
		t.Fatalf("last theme not applied: %q", a.cfg.Theme)
	}
	if saved, err := loadSettings(); err != nil || saved.Theme != want.id {
		t.Fatalf("saved theme = %q, err = %v", saved.Theme, err)
	}
}

func TestSettingsCardShadow(t *testing.T) {
	for _, preset := range appThemes {
		theme := preset.id
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			last := ui.Box().Height(52).FillWidth()
			group := settingsGroup("Group", ui.Box().Height(52), last)
			single := ui.Box().Height(52).FillWidth()
			section := settingsSection("Section", settingsCard(single))
			doc := ui.View(settingsSurface(group, section)).Theme(Settings{Theme: theme}.colorTheme())
			host := &ui.Tester{Document: doc, Width: int(360 * scale), Height: int(340 * scale), Scale: scale}
			v := doc.Mount(host)
			v.Event(fego.Event{Kind: fego.Paint})
			img := host.Snapshot()
			v.Close()
			for _, row := range []*ui.Element{last, single} {
				r := remotePixelBounds(row.Bounds(), scale)
				x := r.Min.X + r.Dx()/2
				bg := img.RGBAAt(x, r.Max.Y+int(10*scale))
				for _, edge := range []int{r.Min.X + 1, r.Max.X - 2} {
					if img.RGBAAt(edge, r.Max.Y+int(5*scale)) != bg {
						t.Errorf("square shadow corner at x=%d for %s, scale %v", edge, theme, scale)
					}
				}
				if img.RGBAAt(x, r.Max.Y+int(3*scale)) == bg {
					t.Errorf("clipped bottom shadow at %v for %s, scale %v", r, theme, scale)
				}
			}
		}
	}
}

func TestSettingsPageReset(t *testing.T) {
	oldDir := runningDataDir
	t.Cleanup(func() { runningDataDir = oldDir })
	legacyMaximized := false
	initial := Settings{
		Language: "en", Theme: "dark", StartupWindow: "last", Maximized: &legacyMaximized,
		GPU: true, Display: "x11", AutoCheckUpdates: true,
		UseUpdateProxy: true, ProxyURL: "socks5://127.0.0.1:1081",
		Terminal:  terminalDisplay{Palette: "Ubuntu", LineSpacing: 14, CursorShape: "bar", Completion: true},
		Shortcuts: map[string]shortcutKey{"new": {Key: "j", Control: true}},
		Hosts:     []Profile{{Name: "lab", Protocol: "SSH", Address: "localhost", Port: 22}},
	}
	general, terminal, shortcuts := initial, initial, initial
	general.Language, general.Theme, general.StartupWindow, general.Display = "", "", "", ""
	general.Maximized, general.GPU, general.AutoCheckUpdates = nil, false, false
	general.ProxyURL = ""
	general.UseUpdateProxy = false
	terminal.Terminal = terminalDisplay{}
	shortcuts.Shortcuts = nil
	for _, tc := range []struct {
		id, title string
		open      func(*workspace)
		want      Settings
	}{
		{"general", "通用", (*workspace).generalSettings, general},
		{"terminal-settings", "终端", (*workspace).terminalSettings, terminal},
		{"settings-shortcuts", "键盘快捷键", (*workspace).shortcutSettings, shortcuts},
	} {
		t.Run(tc.id, func(t *testing.T) {
			runningDataDir = t.TempDir()
			a := &workspace{w: &fego.Window{}, cfg: initial, ctx: t.Context()}
			a.build()
			host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 900, Scale: 1}}
			view := a.doc.Mount(host)
			defer view.Close()
			frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
			tc.open(a)
			frame()
			reset := host.node(a.tr("恢复默认"))
			if reset.ID == 0 || reset.Disabled || reset.Bounds.Min.X < host.Width*3/4 || reset.Bounds.Min.Y > 100 {
				t.Fatalf("missing upper-right reset button: %+v", reset)
			}
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: reset.ID, Action: "press"})
			frame()
			saved, err := loadSettings()
			if err != nil || !reflect.DeepEqual(saved, tc.want) || !reflect.DeepEqual(a.cfg, tc.want) {
				t.Fatalf("reset did not save only %s defaults: %+v (%v)", tc.id, saved, err)
			}
			if tc.id == "general" && runtime.GOOS == "linux" {
				cancel := host.node("取消")
				if cancel.ID == 0 {
					t.Fatal("resetting the display backend should offer to restart")
				}
				view.Event(fego.Event{Kind: fego.AccessAction, AccessID: cancel.ID, Action: "press"})
				frame()
			}
			if a.page != tc.id || host.node(a.tr(tc.title)).ID == 0 {
				t.Fatal("the settings page was not refreshed in place")
			}
		})
	}
}
