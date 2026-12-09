package main

import (
	"image"
	"math"
	"slices"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type windowPresetTestHost struct {
	*historyTestHost
	a *workspace
}

func (h windowPresetTestHost) Size() (int, int, float32) {
	return h.a.layoutWindowContent(h.Tester.Size())
}

func TestWindowSizePresetEditor(t *testing.T) {
	previousDir := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previousDir })

	a := &workspace{w: &fego.Window{}, ctx: t.Context(), cfg: Settings{
		WindowSizes: []windowSize{{1120, 720}, {1280, 720}},
	}}
	a.build()
	host := windowPresetTestHost{historyTestHost: &historyTestHost{
		Tester: &ui.Tester{Document: a.doc, Width: 1720, Height: 960, Scale: 1.25},
	}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	frame := func() { a.view.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, action, value string) {
		t.Helper()
		node := host.node(label)
		if node.ID == 0 || node.Disabled {
			t.Fatalf("%q is unavailable: %+v", label, node)
		}
		a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: action, Text: value})
		frame()
	}
	click := func(label string) { act(label, "press", "") }
	resolution := func(host windowPresetTestHost) fego.AccessNode {
		t.Helper()
		for _, node := range host.nodes {
			if node.Label == "分辨率" && node.Role == "button" && !node.Disabled {
				return node
			}
		}
		t.Fatal("the resolution selector is unavailable")
		return fego.AccessNode{}
	}
	chooseResolution := func(label string) {
		t.Helper()
		a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: resolution(host).ID, Action: "press"})
		frame()
		click(label)
		if value := resolution(host).Value; value != label {
			t.Fatalf("resolution shows %q, want %q", value, label)
		}
	}
	checkSizes := func(want ...windowSize) {
		t.Helper()
		saved, err := loadSettings()
		if err != nil || saved.WindowSizes == nil || !slices.Equal(saved.WindowSizes, want) ||
			!slices.Equal(a.cfg.windowSizes(), append([]windowSize{{}}, want...)) {
			t.Fatalf("window sizes = %v, saved = %v, error = %v, want %v", a.cfg.windowSizes(), saved.WindowSizes, err, want)
		}
	}
	checkContent := func(host windowPresetTestHost, scale float32) {
		t.Helper()
		a := host.a
		rail, bar := a.rail.Bounds(), a.bar.Bounds()
		width, height := float32(host.Width)/scale, float32(host.Height)/scale
		if rail.X != 0 || rail.Y != 0 || math.Abs(float64(bar.X+bar.W-width)) > .01 ||
			math.Abs(float64(rail.H-height)) > .01 ||
			a.contentScale() != scale {
			t.Fatalf("content left a margin: rail %v, tab bar %v, window %g × %g at scale %g (want %g)",
				rail, bar, width, height, a.contentScale(), scale)
		}
		if got := host.Snapshot().Bounds().Size(); got != image.Pt(host.Width, host.Height) {
			t.Fatalf("changing the preset resized the window framebuffer to %v", got)
		}
	}

	a.generalSettings()
	frame()
	if value := resolution(host).Value; value != "跟随系统" {
		t.Fatalf("resolution shows %q before choosing a preset", value)
	}
	chooseResolution("1280 × 720")
	checkContent(host, float32(960)/720)
	host.Width, host.Height = 1920, 1200
	a.view.Event(fego.Event{Kind: fego.Resize})
	frame()
	checkContent(host, 1.5)
	a.generalSettings()
	frame()
	if value := resolution(host).Value; value != "1280 × 720" {
		t.Fatalf("resolution lost the chosen preset after reopening general settings: %q", value)
	}
	saved, err := loadSettings()
	if err != nil || saved.WindowPreset != (windowSize{1280, 720}) {
		t.Fatalf("could not reload the selected preset: %v, %v", saved.WindowPreset, err)
	}
	restarted := &workspace{w: &fego.Window{}, ctx: t.Context(), cfg: saved}
	restarted.build()
	restartHost := windowPresetTestHost{historyTestHost: &historyTestHost{
		Tester: &ui.Tester{Document: restarted.doc, Width: host.Width, Height: host.Height, Scale: host.Scale},
	}, a: restarted}
	restarted.view = restarted.doc.Mount(restartHost)
	defer restarted.view.Close()
	restarted.generalSettings()
	restarted.view.Event(fego.Event{Kind: fego.Paint})
	checkContent(restartHost, 1.5)
	if value := resolution(restartHost).Value; value != "1280 × 720" {
		t.Fatalf("resolution lost the saved preset after restarting: %q", value)
	}
	click("管理分辨率")
	parent := a.currentDialog()
	click("跟随系统")
	for _, action := range []string{"删除尺寸", "上移", "下移"} {
		if node := host.node(action); node.ID == 0 || !node.Disabled {
			t.Fatalf("%q is enabled for the fixed default preset", action)
		}
	}
	click("添加尺寸")
	act("宽度", "setValue", "640")
	act("高度", "setValue", "480")
	click("添加")
	if host.node("请输入有效的宽度和高度，至少为1036 × 640。").ID == 0 {
		t.Fatal("the minimum window size is not enforced")
	}
	act("宽度", "setValue", "1120")
	act("高度", "setValue", "720")
	click("添加")
	if host.node("此尺寸已存在").ID == 0 {
		t.Fatal("duplicate size was accepted")
	}
	act("宽度", "setValue", "1440")
	act("高度", "setValue", "900")
	click("添加")
	first, second, added := windowSize{1120, 720}, windowSize{1280, 720}, windowSize{1440, 900}
	checkSizes(first, second, added)
	if a.currentDialog() != parent || !host.node("下移").Disabled {
		t.Fatal("the newly added preset was not selected at the end")
	}
	click("上移")
	checkSizes(first, added, second)
	click("下移")
	checkSizes(first, second, added)
	click("删除尺寸")
	checkSizes(first, second)
	click("删除尺寸")
	click("删除尺寸")
	checkSizes()
	saved, err = loadSettings()
	if err != nil || saved.WindowPreset != (windowSize{}) {
		t.Fatalf("removed preset is still saved: %v, %v", saved.WindowPreset, err)
	}
	if node := host.node("跟随系统"); node.ID == 0 || !node.Selected || !host.node("删除尺寸").Disabled {
		t.Fatal("deleting all editable sizes did not leave the system preset")
	}
	a.doc.CloseDialog()
	frame()
	chooseResolution("跟随系统")
	checkContent(host, 1.25)
}

func TestWindowSizePresetsStayLocalInCloudBackup(t *testing.T) {
	local := Settings{WindowSizes: []windowSize{{1280, 720}, {1440, 900}}, WindowPreset: windowSize{1440, 900}}
	records := portable(local, noteLibrary{}, true)
	restore := func(r portableRecords) Settings {
		t.Helper()
		s, _, err := restorePortable(r, Settings{}, noteLibrary{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if cfg := restore(records); !slices.Equal(cfg.WindowSizes, local.WindowSizes) || cfg.WindowPreset != local.WindowPreset {
		t.Fatal("the local backup did not restore the presets and selection")
	}
	cloud := portable(local, noteLibrary{}, true)
	if err := copyBackupDeviceSettings(cloud, nil); err != nil {
		t.Fatalf("device-specific sizes entered the cloud backup: %v", err)
	}
	if cfg := restore(cloud); cfg.WindowSizes != nil || cfg.WindowPreset != (windowSize{}) {
		t.Fatal("the cloud backup contains the local presets or selection")
	}
	if err := copyBackupDeviceSettings(cloud, records); err != nil {
		t.Fatalf("restoring cloud preferences lost local sizes: %v", err)
	}
	if cfg := restore(cloud); !slices.Equal(cfg.WindowSizes, local.WindowSizes) || cfg.WindowPreset != local.WindowPreset {
		t.Fatal("restoring cloud preferences changed the local presets or selection")
	}
}
