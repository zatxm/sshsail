package app

import (
	"crypto/rand"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestHostGroupSubtree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := Profile{Name: "api", Protocol: "SSH", Address: "localhost", Port: 22, Group: "A/team/ops"}
	cfg := Settings{Hosts: []Profile{host}, HostGroups: []string{"B", "C/team", "D/1/2/3/4"}}
	if err := saveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	dir, _ := dataDirectory()
	file := filepath.Join(dir, notebookIndex)
	if _, err := changeNotes(file, func(l *noteLibrary) error {
		l.Notes = []libraryNote{{ID: "n", Groups: []string{"A/team/ops", "C/team"}, Hosts: []string{"api"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadSettings()
	if err != nil || !cfg.hasHostGroup("A/team") || !cfg.hasHostGroup("D/1/2/3") {
		t.Fatal("missing ancestors", err)
	}
	for _, parent := range []string{"A/team/ops", "C", "D/1/2/3", "missing"} {
		if cfg.canMoveGroup("A/team", parent) {
			t.Fatalf("invalid destination %q", parent)
		}
		if _, err := persistHostGroup("A/team", parent+"/team", false); err == nil {
			t.Fatalf("accepted invalid move to %q", parent)
		}
	}
	cfg, err = persistHostGroup("A/team", "B/team", false)
	if err != nil || cfg.Hosts[0].Group != "B/team/ops" || cfg.hasHostGroup("A/team") {
		t.Fatal("move", cfg.HostGroups, err)
	}
	lib, err := readNoteLibrary(file)
	if err != nil || !slices.Equal(lib.Notes[0].Groups, []string{"B/team/ops", "C/team"}) {
		t.Fatal("moved links", err)
	}
	cfg, err = persistHostGroup("B/team", "", true)
	if err != nil || cfg.Hosts[0].Group != "B" || cfg.hasHostGroup("B/team/ops") || !cfg.hasHostGroup("C/team") {
		t.Fatal("delete", cfg.HostGroups, err)
	}
	lib, err = readNoteLibrary(file)
	if err != nil || !slices.Equal(lib.Notes[0].Groups, []string{"C/team"}) || !slices.Equal(lib.Notes[0].Hosts, []string{"api"}) {
		t.Fatal("deleted links", err)
	}
	cfg, err = persistHostGroup("B", "", true)
	if err != nil || len(cfg.Hosts) != 1 || cfg.Hosts[0].Group != "" {
		t.Fatal("top-level deletion lost host", err)
	}
}

func TestHostAndNoteGroupDepth(t *testing.T) {
	var cfg Settings
	var notes noteLibrary
	parent := ""
	for i := range 5 {
		p, err := childGroup(parent, "child")
		if err != nil || (hostGroupChoice{path: p, create: true}).apply(&cfg) != nil {
			t.Fatal("host folder level", i+1, err)
		}
		n, err := notes.addFolder(parent, "child")
		if err != nil || n != p {
			t.Fatal("note folder level", i+1, err)
		}
		parent = p
	}
	if _, err := childGroup(parent, "six"); err == nil {
		t.Fatal("host UI allows a sixth level")
	}
	if err := (hostGroupChoice{path: parent + "/six", create: true}).apply(&cfg); err == nil {
		t.Fatal("host storage accepts a sixth level")
	}
	if _, err := notes.addFolder(parent, "six"); err == nil {
		t.Fatal("note library accepts a sixth level")
	}
	for _, invalid := range []string{"", "/", "..", "a/b"} {
		if _, err := childGroup("", invalid); err == nil {
			t.Fatal("valid host leaf", invalid)
		}
		if _, err := notes.addFolder("", invalid); err == nil {
			t.Fatal("valid note leaf", invalid)
		}
	}
	if err := (hostGroupChoice{path: "child", create: true}).apply(&cfg); err == nil {
		t.Fatal("form accepted duplicate")
	}
	if err := (hostGroupChoice{path: "missing"}).apply(&cfg); err == nil {
		t.Fatal("form accepted deleted group")
	}
}

func TestHostCopyIP(t *testing.T) {
	a := &workspace{}
	for _, tc := range []struct {
		protocol, address string
		port              int
		want              string
	}{
		{"SSH", "192.0.2.1", 22, "192.0.2.1:22"},
		{"SFTP", "2001:db8::1", 2222, "[2001:db8::1]:2222"},
		{"RDP", "desk.example", 3389, "desk.example:3389"},
		{"ADB", "192.0.2.2:5555", 0, "192.0.2.2:5555"},
		{"ADB", "emulator-5554", 0, ""},
		{"串口", "COM1", 0, ""},
	} {
		p := Profile{Name: "demo", Protocol: tc.protocol, Address: tc.address, Port: tc.port, User: "user", JumpHost: "jump"}
		if got := HostEndpoint(p.Protocol, p.Address, p.Port); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.protocol, got, tc.want)
		}
		if !slices.ContainsFunc(a.hostMenu(p), func(m ui.MenuItem) bool {
			return m.Label == "复制IP" && m.Action != nil && m.Disabled == (tc.want == "")
		}) {
			t.Errorf("%s %s: unexpected copy action", p.Protocol, p.Address)
		}
	}
}

func TestHostControlMenus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := Profile{Name: "build", Protocol: "SSH", Address: "localhost", Port: 22, User: "user", Secret: rand.Text(), Group: "A"}
	a := &workspace{cfg: Settings{HostGroups: []string{"A", "B", "B/1/2/3/4"}, Hosts: []Profile{p}}}
	if err := saveSettings(a.cfg); err != nil {
		t.Fatal(err)
	}
	item := func(items []ui.MenuItem, label string) ui.MenuItem {
		t.Helper()
		i := slices.IndexFunc(items, func(m ui.MenuItem) bool { return m.Label == label })
		if i < 0 {
			t.Fatal("missing menu item", label)
		}
		return items[i]
	}
	if !item(a.hostGroupMenu("B"), "粘贴").Disabled || !item(a.hostGroupMenu("B/1/2/3/4"), "新建目录").Disabled {
		t.Fatal("group menu should disable unavailable actions")
	}
	item(a.hostMenu(p), "复制").Action()
	paste := item(a.hostGroupMenu("B"), "粘贴")
	if paste.Disabled {
		t.Fatal("copy didn't enable paste")
	}
	paste.Action()
	paste.Action()
	cfg, err := loadSettings()
	if err != nil || len(cfg.Hosts) != 3 || cfg.Hosts[0] != p {
		t.Fatal("paste changed source or failed to persist", err)
	}
	for i, name := range []string{"build副本", "build副本 2"} {
		want := p
		want.Name, want.Group = name, "B"
		if cfg.Hosts[i+1] != want {
			t.Fatal("copy lost profile settings", name)
		}
	}
	a.tabs = []*tab{{profile: &p, term: &terminalTab{}}}
	for _, label := range []string{"修改", "删除"} {
		if !item(a.hostMenu(p), label).Disabled {
			t.Fatal("live SSH session permits", label)
		}
	}
	if item(a.hostMenu(p), "打开SFTP").Disabled || item(a.hostMenu(p), "移动到目录").Disabled || item(a.hostMenu(p), "复制IP").Disabled {
		t.Fatal("valid actions disabled")
	}
	a.tabs[0].term.ended = true
	if item(a.hostMenu(p), "修改").Disabled {
		t.Fatal("closed SSH session still locks the host")
	}
	p.Protocol = "RDP"
	if slices.ContainsFunc(a.hostMenu(p), func(m ui.MenuItem) bool { return m.Label == "打开SFTP" }) {
		t.Fatal("RDP unexpectedly offers SFTP")
	}
}

func TestHostFormGroupPicker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	host := Profile{Name: "host", Protocol: "SSH", Address: "localhost", Port: 22, Group: "B/team"}
	a := &workspace{cfg: Settings{Hosts: []Profile{host}, HostGroups: []string{"A/team", "B/team", "A/deep/2/3/4"}}}
	a.cfg.normalizeHostGroups()
	a.doc = ui.View(ui.Box())
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	press := func(label string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 || n.Disabled {
			t.Fatal("missing action", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: n.ID})
		frame()
	}
	a.newHost("A/team")
	frame()
	if h.node("目录").Value != "A/team" {
		t.Fatal("create didn't inherit the selected group")
	}
	press("目录")
	press("B/team")
	if h.node("目录").Value != "B/team" {
		t.Fatal("ambiguous sibling names")
	}
	a.doc.CloseDialog()
	a.editHost(0)
	frame()
	if h.node("目录").Value != "B/team" {
		t.Fatal("edit lost the saved group")
	}
	press("目录")
	press("新建目录…")
	if h.node("上级目录").Value != "B/team" || h.node("新目录名称").ID == 0 {
		t.Fatal("inline group creation lost its parent")
	}
	press("上级目录")
	if h.node("A/deep/2/3/4").ID != 0 || h.node("A/deep/2/3").ID == 0 {
		t.Fatal("parent selection depth")
	}
}

func TestHostFormAgentFollowsInteractiveLogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{doc: ui.View(ui.Box())}
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	a.hostForm(-1, Profile{Protocol: "SSH", Port: 22, Auth: "auto", Jump: "bastion-alias"})
	v.Event(fego.Event{Kind: fego.Paint})
	name, protocol := h.node("名称").Bounds, h.node("协议").Bounds
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("高级设置").ID, Action: "press"})
	v.Event(fego.Event{Kind: fego.Paint})
	if hop := h.node("SSH通道"); hop.Value != "bastion-alias" {
		t.Fatalf("saved jump alias is missing from the dropdown: %+v", hop)
	}
	v.Event(fego.Event{Kind: fego.Scroll, X: 560, Y: 450, DY: 1200})
	v.Event(fego.Event{Kind: fego.Paint})
	interactive := h.node("仅交互式登录").Bounds
	agent := h.node("转发系统SSH Agent").Bounds
	alive := h.node("保活间隔（秒）").Bounds
	if interactive.Empty() || agent.Empty() || alive.Empty() || interactive.Max.Y > agent.Min.Y || agent.Max.Y > alive.Min.Y {
		t.Fatalf("agent forwarding is not immediately below interactive login: %v, %v, %v", interactive, agent, alive)
	}
	if name.Empty() || protocol.Empty() || alive.Min.X != name.Min.X || alive.Max.X != protocol.Max.X {
		t.Fatalf("keepalive input does not fill the form width: %v, want x=%d to %d", alive, name.Min.X, protocol.Max.X)
	}
	if h.node("手动指定跳板（OpenSSH别名）").ID != 0 {
		t.Fatal("the manual jump field is still present")
	}
}

func TestHostFormFitsContentAndKeepsActionsVisible(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{doc: ui.View(ui.Box())}
	a.cfg.Credentials = []sharedCredential{{ID: "shared", Name: "Shared"}}
	const scale = 1.25
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1400, Height: 1125, Scale: scale}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	scroll := func(dy float32) {
		v.Event(fego.Event{Kind: fego.Scroll, X: 700, Y: float32(h.Height) / 2, DY: dy})
		paint()
	}
	toggleAdvanced := func() {
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("高级设置").ID, Action: "press"})
		paint()
	}
	a.newHost("")
	paint()
	panel := a.currentDialog()
	collapsed := panel.Bounds()
	advanced, save := h.node("高级设置").Bounds, h.node("保存").Bounds
	if gap := save.Min.Y - advanced.Max.Y; advanced.Empty() || save.Empty() || gap < 0 || gap > 32 {
		t.Fatalf("collapsed form has space between the last field and the actions: %v, %v", advanced, save)
	}
	scroll(1200)
	if h.node("高级设置").Bounds != advanced {
		t.Fatal("the collapsed form scrolls despite fitting in the window")
	}

	toggleAdvanced()
	expanded := panel.Bounds()
	save = h.node("保存").Bounds
	if expanded.H != 600 || expanded.H <= collapsed.H || save.Empty() || float32(save.Max.Y) > (expanded.Y+expanded.H)*scale {
		t.Fatalf("advanced settings should fit the capped dialog with visible actions: %v, %v", expanded, save)
	}
	scroll(1200)
	if h.node("保活间隔（秒）").Bounds.Empty() || h.node("保存").Bounds != save {
		t.Fatal("advanced fields should scroll without moving the actions")
	}
	scroll(-1200)
	toggleAdvanced()
	if panel.Bounds() != collapsed {
		t.Fatal("collapsing advanced settings did not shrink the dialog")
	}

	h.Height = 480
	v.Event(fego.Event{Kind: fego.Resize})
	paint()
	save = h.node("保存").Bounds
	scroll(1200)
	if save.Empty() || save.Max.Y > h.Height || h.node("保存").Bounds != save || h.node("高级设置").Bounds.Empty() {
		t.Fatal("a short window should scroll the basic fields and keep the actions visible")
	}
}
