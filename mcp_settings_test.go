package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestMCPAccessLevel(t *testing.T) {
	p := mcpPrefs{Access: "observe", Terminal: true, Notes: true, LocalJobs: true, WriteText: true, Reports: true, Hosts: []string{"test"}, Roots: []string{"/shared"}}
	a := &workspace{cfg: Settings{MCP: p}}
	v, code, _ := a.callMCP(rpcRequest{Method: "tools/list"})
	tools := v.(map[string]any)["tools"].([]any)
	if code != 0 || len(tools) != 6 {
		t.Fatal("unexpected available tools", len(tools), code)
	}
	for _, tool := range tools {
		if !readOnlyMCPTool(tool.(map[string]any)["name"].(string)) {
			t.Fatal("listed a write tool", tool)
		}
	}
	for name := range mcpPermissionLabels {
		if readOnlyMCPTool(name) {
			continue
		}
		r := rpcRequest{Method: "tools/call"}
		r.Params.Name = name
		if _, code, _ := a.callMCP(r); code != -32001 {
			t.Fatal("direct invocation bypassed read-only level", name, code)
		}
	}
	if !(mcpPrefs{}).needsAccessPrompt("terminal_stop") || (mcpPrefs{Access: "allow", Ask: true}).needsAccessPrompt("sftp_report") || !(mcpPrefs{Access: "allow", Ask: true}).needsAccessPrompt("list_hosts") {
		t.Fatal("unexpected per-request prompt policy")
	}
	if (mcpPrefs{}).accessLevel() != "ask" || (mcpPrefs{Access: "invalid"}).accessLevel() != "observe" {
		t.Fatal("unexpected default or unknown access level")
	}
}

func TestMCPSettingsConfirmRunAll(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	a.settings()
	a.mcpPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1050, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	press := func(label string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 || n.Bounds.Empty() {
			t.Fatalf("missing control %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		frame()
	}
	check := func(want string, dialog bool) {
		t.Helper()
		s, err := loadSettings()
		if err != nil || s.MCP.accessLevel() != want || a.cfg.MCP.accessLevel() != want || (a.currentDialog() != nil) != dialog {
			t.Fatalf("want level %q and dialog %t, got saved %q, current %q, dialog %t, err %v",
				want, dialog, s.MCP.accessLevel(), a.cfg.MCP.accessLevel(), a.currentDialog() != nil, err)
		}
	}

	press("全部运行")
	check("ask", true)
	press("取消")
	check("ask", false)
	press("观察")
	check("observe", false)
	for _, dismiss := range []string{"Escape", "Close"} {
		press("全部运行")
		check("observe", true)
		if dismiss == "Escape" {
			v.Event(fego.Event{Kind: fego.KeyDown, Key: dismiss})
			frame()
		} else {
			press(dismiss)
		}
		check("observe", false)
	}
	press("全部运行")
	check("observe", true)
	press("确定")
	check("allow", false)
	press("询问")
	check("ask", false)
	press("全部运行")
	check("ask", true)
}

func TestMCPSettingsEditPortAndActivity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, err := dataDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	a.settings()
	a.mcpPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1050, Height: 1700, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	node := func(label, role string) fego.AccessNode {
		t.Helper()
		for _, n := range h.nodes {
			if n.Label == label && (role == "" || n.Role == role) && !n.Bounds.Empty() {
				return n
			}
		}
		t.Fatalf("missing %q (%s)", label, role)
		return fego.AccessNode{}
	}
	press := func(label string) {
		t.Helper()
		n := node(label, "")
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		frame()
	}
	clickPort := func() {
		t.Helper()
		for _, n := range h.nodes {
			if n.Label != "监听端口" || n.Role == "text" || n.Bounds.Empty() {
				continue
			}
			b := n.Bounds
			x, y := float32(b.Min.X+b.Dx()/2), float32(b.Min.Y+b.Dy()/2)
			v.Event(fego.Event{Kind: fego.PointerDown, Button: 1, X: x, Y: y})
			v.Event(fego.Event{Kind: fego.PointerUp, Button: 1, X: x, Y: y})
			return
		}
		t.Fatal("missing port input")
	}
	enter := func() { v.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"}); frame() }
	clickPort()
	v.Event(fego.Event{Kind: fego.Text, Text: "9"})
	enter()
	if a.cfg.MCP.listenPort() != defaultMCPPort {
		t.Fatal("port editable on first click")
	}
	a.mcpPage()
	frame()
	occupy := func() net.Listener {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	blocked := occupy()
	defer blocked.Close()
	tmp := occupy()
	port := tmp.Addr().(*net.TCPAddr).Port
	tmp.Close()
	clickPort()
	clickPort()
	v.Event(fego.Event{Kind: fego.Text, Text: strconv.Itoa(port)})
	if a.cfg.MCP.listenPort() != defaultMCPPort {
		t.Fatal("changed before Enter")
	}
	enter()
	if a.cfg.MCP.Port != port {
		t.Fatalf("double-click/enter: got %d want %d", a.cfg.MCP.Port, port)
	}
	n := node("启动MCP服务", "switch")
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
	frame()
	defer a.stopMCP()
	m := a.mcp
	if m == nil || !strings.Contains(m.address, fmt.Sprintf(":%d/", port)) {
		t.Fatal("listener did not start")
	}
	clickPort()
	clickPort()
	v.Event(fego.Event{Kind: fego.Text, Text: strconv.Itoa(blocked.Addr().(*net.TCPAddr).Port)})
	enter()
	if a.mcp != m || a.cfg.MCP.Port != port {
		t.Fatal("failed port change replaced live service")
	}
	s, err := loadSettings()
	if err != nil || s.MCP.Port != port {
		t.Fatal("failed port change persisted", err)
	}
	if strings.Contains(mcpClientConfig("Claude Code", "stdio-directory", "sshsail", "unused", "masked"), "unused") {
		t.Fatal("standalone config depends on HTTP")
	}
	file := filepath.Join(dir, "mcp-activity.log")
	var seed strings.Builder
	fmt.Fprintf(&seed, "%s   HTTP   old   0\n", time.Now().Add(-31*24*time.Hour).Format(time.DateTime))
	for i := range 110 {
		fmt.Fprintf(&seed, "%s   HTTP   tool-%03d   0\n", time.Now().Add(-29*24*time.Hour).Format(time.DateTime), i)
	}
	if err := os.WriteFile(file, []byte(seed.String()), 0600); err != nil {
		t.Fatal(err)
	}
	press("查看记录")
	if h.node("tool-109").ID == 0 || h.node("10 pages, 110 records").ID == 0 {
		t.Fatal("recent history is missing")
	}
	b, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(b), " old ") {
		t.Fatal("expired history still on disk", err)
	}
	press("Next page")
	if h.node("tool-097").ID == 0 {
		t.Fatal("wrong page")
	}
	press("清空记录")
	press("取消")
	if _, err := os.Stat(file); err != nil {
		t.Fatal("cancel deleted history", err)
	}
	press("清空记录")
	press("确定")
	if h.node("暂无记录").ID == 0 || h.node("Pagination").ID != 0 {
		t.Fatal("paging should disappear after clearing history")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("history file still exists", err)
	}
}

func TestAntigravityConfig(t *testing.T) {
	if !slices.Contains(mcpClients, "Antigravity") {
		t.Fatal("missing client option")
	}
	const exe = "C:\\Program Files\\SshSail\\sshsail.exe"
	const address = "http://127.0.0.1:42001/mcp"
	const token = "test-token"
	for _, tc := range []struct {
		mode string
		want map[string]any
	}{
		{"HTTP", map[string]any{"serverUrl": address, "headers": map[string]any{"Authorization": "Bearer " + token}}},
		{"stdio", map[string]any{"command": exe, "args": []any{"mcp-bridge"}, "env": map[string]any{"SSHSAIL_MCP_TOKEN": token, "SSHSAIL_MCP_URL": address}}},
		{"stdio-directory", map[string]any{"command": exe, "args": []any{"mcp-directory"}, "env": map[string]any{"SSHSAIL_MCP_TOKEN": token}}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var got map[string]any
			raw := mcpClientConfig("Antigravity", tc.mode, exe, address, token)
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"mcpServers": map[string]any{"sshsail": tc.want}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("unexpected client configuration: %s", raw)
			}
		})
	}
}
