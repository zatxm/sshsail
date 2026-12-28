package app

import (
	"image"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestHostProxyInputRoundTrip(t *testing.T) {
	for _, address := range []string{"", "socks5://127.0.0.1:3066", "http://[::1]:8080"} {
		p := Profile{Protocol: "SSH", Auth: "auto", UseProxy: address != ""}
		f := (&workspace{cfg: Settings{ProxyURL: address}}).newHostFormOptions(p, nil)
		if f.proxy.Checked() != p.UseProxy {
			t.Fatal("host proxy switch")
		}
		got := Profile{Protocol: "SSH", Auth: "auto"}
		if err := f.collect(&got); err != nil || got.UseProxy != p.UseProxy {
			t.Fatalf("proxy switch %t: %v", got.UseProxy, err)
		}
	}
	for _, invalid := range []string{"localhost:8080", "socks5://localhost", "http://localhost:65536", "file:///tmp/example", "http://localhost:8080/path"} {
		if _, err := httpProxyURL(invalid); err == nil {
			t.Errorf("accepted invalid proxy %q", invalid)
		}
	}
}

func TestHostAdvancedProtocolFields(t *testing.T) {
	for _, protocol := range []string{"Telnet", "串口", "FTP", "VNC", "RDP", "Mosh", "SFTP"} {
		t.Run(protocol, func(t *testing.T) {
			f := (&workspace{}).newHostFormOptions(Profile{Protocol: protocol}, nil)
			f.update(protocol, "auto")
			h := &historyTestHost{Tester: &ui.Tester{Document: ui.View(ui.Column(f.route, f.general, f.keepAliveRow, f.desktop)), Width: 690, Height: 840, Scale: 1}}
			v := h.Document.Mount(h)
			defer v.Close()
			v.Event(fego.Event{Kind: fego.Paint})
			line := protocol == "Telnet" || protocol == "串口"
			encoding, alive := h.node("字符编码").Bounds, h.node("保活间隔（秒）").Bounds
			if line && (encoding.Empty() || alive.Empty() || encoding.Dx() != alive.Dx() || encoding.Min.Y != alive.Min.Y) {
				t.Fatalf("encoding and keepalive are not aligned: %v %v", encoding, alive)
			}
			if protocol == "FTP" && (alive.Empty() || !encoding.Empty()) {
				t.Fatal("FTP should expose keepalive with its proxy")
			}
			if protocol == "SFTP" && h.node("文件传输").ID != 0 || protocol == "Mosh" && h.node("文件传输").ID == 0 {
				t.Fatal("unexpected SSH file transport field")
			}
			if protocol == "RDP" {
				depth, resolution := h.node("色深").Bounds, h.node("分辨率").Bounds
				if depth.Empty() || depth.Dx() != resolution.Dx() || depth.Min.Y != resolution.Min.Y {
					t.Fatalf("RDP settings are not aligned: %v %v", depth, resolution)
				}
			}
		})
	}
}

func TestHostRDPResolutionRoundTrip(t *testing.T) {
	for _, mode := range []string{"", "remote", "1280x720", "2048x1152"} {
		f := (&workspace{}).newHostFormOptions(Profile{Protocol: "RDP", RDPResolution: mode}, nil)
		p := Profile{Protocol: "RDP"}
		if err := f.collect(&p); err != nil || p.RDPResolution != mode || p.validateOptions() != nil {
			t.Fatalf("could not restore %q: got %q, %v", mode, p.RDPResolution, err)
		}
	}
	if rdpResolutionSize("3840x2160") != image.Pt(3840, 2160) || rdpResolutionSize("1921x1080").X != 0 {
		t.Fatal("incorrect RDP custom resolution validation")
	}
}

func TestHostTunnelPickerExcludesCurrentHostAndOtherProtocols(t *testing.T) {
	hosts := []Profile{
		{Name: "current", Protocol: "SSH", Address: "current.example"},
		{Name: "bastion", Protocol: "SSH", Address: "bastion.example"},
		{Name: "files", Protocol: "SFTP", Address: "files.example"},
		{Name: "desktop", Protocol: "RDP", Address: "desktop.example"},
	}
	for _, jump := range []string{"", "bastion", "current", "files", "missing"} {
		t.Run(jump, func(t *testing.T) {
			p := Profile{Name: "current", Protocol: "SSH", Auth: "auto", JumpHost: jump}
			f := (&workspace{}).newHostFormOptions(p, hosts)
			if !slices.Equal(f.hops, []string{"", "bastion"}) {
				t.Fatalf("unexpected SSH channel candidates: %v", f.hops)
			}
			next := Profile{Protocol: p.Protocol, Auth: p.Auth}
			err := f.collect(&next)
			if jump == "" || jump == "bastion" {
				if err != nil || next.JumpHost != jump {
					t.Fatalf("valid route did not round-trip: %q, %v", next.JumpHost, err)
				}
			} else if err == nil || f.jump.Selected() != -1 {
				t.Fatal("an invalid saved route should require a new selection")
			}
		})
	}
}

func TestCustomSSHChannelStaysInHostDraft(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &workspace{doc: ui.View(ui.Box())}
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	a.newHost("")
	parent := a.currentDialog()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	press := func(label string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 || node.Disabled {
			t.Fatalf("missing action %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: "press"})
		frame()
	}
	frame()
	press("高级设置")
	v.Event(fego.Event{Kind: fego.Scroll, X: 560, Y: 450, DY: 144})
	frame()
	if h.node("自定义SSH通道").ID != 0 {
		t.Fatal("custom tunnel should be offered only inside the selector")
	}
	press("SSH通道")
	press("自定义SSH通道")
	if a.currentDialog() == parent {
		t.Fatal("creating the tunnel did not open a child form")
	}
	press("取消")
	if a.currentDialog() != parent || h.node("SSH通道").Value != "直连" {
		t.Fatal("canceling the custom tunnel changed the current route")
	}
	press("SSH通道")
	press("自定义SSH通道")
	for _, field := range []string{"目录", "协议", "高级设置", "保存并连接"} {
		if h.node(field).ID != 0 {
			t.Fatalf("tunnel editor includes host-only field %q", field)
		}
	}
	auth := h.node("认证方式")
	if auth.ID == 0 {
		t.Fatal("tunnel authentication field is missing")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: auth.ID, Action: "select", Text: "2"})
	frame()
	if h.node("SSH私钥").ID == 0 {
		t.Fatal("tunnel cannot use a private key")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("SSH私钥").ID, Action: "select", Text: "1"})
	frame()
	checkKeyFileFields(t, h)
	path := filepath.Join(t.TempDir(), "tunnel")
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("私钥文件").ID, Action: "setValue", Text: path})
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("私钥口令").ID, Action: "setValue", Text: "channel secret"})
	address := h.node("主机地址")
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: address.ID, Action: "setValue", Text: "bastion.example"})
	frame()
	press("保存")
	if a.currentDialog() != parent || h.node("SSH通道").Value != "自定义SSH通道 · bastion.example" {
		t.Fatal("the saved tunnel draft was not selected in the parent")
	}
	if cfg, err := loadSettings(); err != nil || len(cfg.Hosts) != 0 {
		t.Fatalf("saving the tunnel draft created a host: %v", err)
	}
	press("SSH通道")
	press("自定义SSH通道 · bastion.example")
	if h.node("主机地址").Value != "bastion.example" || h.node("认证方式").Value != "私钥" {
		t.Fatal("the tunnel draft did not prefill on reopen")
	}
	press("显示私钥口令")
	if h.node("私钥文件").Value != path || h.node("私钥口令").Value != "channel secret" {
		t.Fatal("tunnel draft lost the file or its passphrase")
	}
}

func TestSavedCustomSSHChannelResolvesWithoutAnotherHost(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	target := Profile{Name: "target", Protocol: "SSH", Address: "target.example", Port: 22, Auth: "auto",
		Tunnel: sshTunnel{Address: "bastion.example", Port: 2200, User: "operator", Auth: "password"}}
	if err := saveSettings(Settings{Hosts: []Profile{target}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadSettings()
	if err != nil || !slices.Equal(cfg.Hosts, []Profile{target}) {
		t.Fatalf("custom tunnel was not saved on its owning host: %v", err)
	}
	route, err := hostRoute(cfg.Hosts[0])
	if err != nil || len(route) != 1 || route[0].Address != "bastion.example" || route[0].Port != 2200 || route[0].User != "operator" {
		t.Fatalf("unexpected custom route: %v", err)
	}
	route, err = hostRoute(Profile{Name: "desktop", Protocol: "RDP", JumpHost: target.Name})
	if err != nil || len(route) != 2 || route[0].Address != target.Tunnel.Address || route[1] != target {
		t.Fatalf("custom tunnel was lost when routing via its owning host: %v", err)
	}
}

func TestADBDetectionIconIsInsideDeviceInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{doc: ui.View(ui.Box())}
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	a.hostForm(-1, Profile{Protocol: "ADB"})
	v.Event(fego.Event{Kind: fego.Paint})
	device, detect := h.node("ADB设备"), h.node("检测ADB设备")
	if device.Bounds.Empty() || detect.Bounds.Empty() || device.Parent != detect.Parent || detect.Bounds.Min.X < device.Bounds.Max.X {
		t.Fatalf("ADB device and detection icon should share one input group: %v, %v", device.Bounds, detect.Bounds)
	}
}

func TestADBDiscoveryAndTerminalArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ADB fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	program := filepath.Join(dir, "adb")
	if err := os.WriteFile(program, []byte(`#!/bin/sh
case "$1" in
  devices) printf 'List of devices attached\nUSB123\tdevice\nLOCKED\tunauthorized\n' ;;
  connect) [ "$2" = '192.0.2.9:5555' ] ;;
  -s) [ "$2" = '192.0.2.9:5555' ] && [ "$3" = 'get-state' ] && printf 'device\n' ;;
  *) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := adbDevices(t.Context()); err != nil || !slices.Equal(got, []string{"USB123"}) {
		t.Fatalf("detected devices %v: %v", got, err)
	}
	p := Profile{Name: "Android", Protocol: "ADB", Address: "192.0.2.9:5555", ADBMirror: true}
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
	if err := checkADB(t.Context(), p.Address); err != nil {
		t.Fatal(err)
	}
	args, _, err := ptyCommand(t.Context(), &p)
	if err != nil || !slices.Equal(args, []string{program, "-s", p.Address, "shell", "-tt"}) {
		t.Fatalf("ADB terminal args %v: %v", args, err)
	}
}

func TestHostKeyFileFields(t *testing.T) {
	hostTransferHome(t)
	a := &workspace{doc: ui.View(ui.Box())}
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1280, Height: 1100, Scale: 1.25}}
	view := a.doc.Mount(h)
	defer view.Close()
	act := func(label, action, value string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 {
			t.Fatal("missing control", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: action, Text: value})
		view.Event(fego.Event{Kind: fego.Paint})
	}
	for _, proto := range []string{"SSH", "SFTP", "Mosh"} {
		a.hostForm(-1, Profile{Protocol: proto, Auth: "key", Port: 22})
		view.Event(fego.Event{Kind: fego.Paint})
		if h.node("私钥口令").ID != 0 {
			t.Fatal("automatic key selection must not show a file passphrase")
		}
		act("SSH私钥", "select", "1")
		checkKeyFileFields(t, h)
		act("私钥文件", "setValue", filepath.Join(runningDataDir, "key"))
		act("私钥口令", "setValue", "first")
		act("显示私钥口令", "press", "")
		if h.node("私钥口令").Value != "first" {
			t.Fatal("eye did not reveal the entered phrase")
		}
		act("私钥文件", "setValue", filepath.Join(runningDataDir, "other"))
		if h.node("私钥口令").Value != "" || h.node("显示私钥口令").ID == 0 {
			t.Fatal("file change must clear and mask the old passphrase")
		}
		act("取消", "press", "")
	}
}
