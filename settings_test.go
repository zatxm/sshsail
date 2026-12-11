package main

import (
	"reflect"
	"runtime"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestSettingsPageReset(t *testing.T) {
	oldDir := runningDataDir
	t.Cleanup(func() { runningDataDir = oldDir })
	legacyMaximized := false
	initial := Settings{
		Language: "en", Theme: "dark", StartupWindow: "last", Maximized: &legacyMaximized,
		GPU: true, Display: "x11", AutoCheckUpdates: true,
		UpdateProxy: "socks5://127.0.0.1:1081",
		Terminal:    terminalDisplay{Palette: "Ubuntu", LineSpacing: 14, CursorShape: "bar", Completion: true},
		Shortcuts:   map[string]shortcutKey{"new": {Key: "j", Control: true}},
		Hosts:       []Profile{{Name: "lab", Protocol: "SSH", Address: "localhost", Port: 22}},
	}
	general, terminal, shortcuts := initial, initial, initial
	general.Language, general.Theme, general.StartupWindow, general.Display = "", "", "", ""
	general.Maximized, general.GPU, general.AutoCheckUpdates = nil, false, false
	general.UpdateProxy = ""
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
