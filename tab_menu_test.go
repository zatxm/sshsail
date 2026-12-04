package main

import (
	"slices"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestTabRightClickMenu(t *testing.T) {
	a := &workspace{w: &fego.Window{}, uiTyping: true}
	a.build()
	closed := false
	server := &tab{title: "服务器", profile: &Profile{Name: "服务器", Protocol: "RDP"}}
	server.remote = &remoteTab{a: a, tab: server, panel: ui.Box(), cancel: func() { closed = true }}
	a.add(server)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	openMenu := func(tab *tab) {
		t.Helper()
		frame()
		i := slices.IndexFunc(a.tabStrip, func(item tabStripItem) bool { return item.tab == tab })
		if i < 0 {
			t.Fatal("context-menu tab is not visible")
		}
		r := a.tabStrip[i].row.Bounds()
		e := fego.Event{Kind: fego.PointerDown, Button: 3, X: r.X + r.W/2, Y: r.Y + r.H/2}
		a.Event(e)
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	press := func(label string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 || node.Disabled {
			t.Fatalf("missing enabled menu item %q", label)
		}
		a.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: "press"})
		frame()
	}
	openMenu(server)
	for _, name := range []string{"设置名称", "关闭", "关闭其他", "关闭右侧", "全部关闭"} {
		if h.node(name).ID == 0 {
			t.Fatalf("missing menu item %q", name)
		}
	}
	if !h.node("关闭其他").Disabled || !h.node("关闭右侧").Disabled {
		t.Fatal("close commands with no targets should be disabled")
	}
	press("设置名称")
	if a.tabEdit == nil || !a.tabEdit.field.ContainsFocus() {
		t.Fatal("renaming did not focus the tab editor")
	}
	a.Event(fego.Event{Kind: fego.Text, Text: "临时名称"})
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
	if server.displayTitle() != "临时名称" || server.profile.Name != "服务器" {
		t.Fatal("renaming the connection tab changed the wrong name")
	}
	a.openToolbox()
	openMenu(&a.toolbox.tab)
	if h.node("设置名称").ID != 0 || h.node("关闭").ID == 0 {
		t.Fatal("toolbox tab should be closable without a rename action")
	}
	press("关闭")
	if a.toolbox != nil || a.selectedTab() != server || closed {
		t.Fatal("closing the toolbox also affected its neighboring session")
	}
}

func TestTabBatchCloseKeepsAssistantOpen(t *testing.T) {
	a := &workspace{w: &fego.Window{}, uiTyping: true}
	a.build()
	closed := make([]string, 0, 3)
	open := func(name string) *tab {
		server := &tab{title: name, profile: &Profile{Name: name, Protocol: "VNC"}}
		server.remote = &remoteTab{a: a, tab: server, panel: ui.Box(), cancel: func() { closed = append(closed, name) }}
		a.add(server)
		return server
	}
	a.openSettings()
	settings := &a.preferences.tab
	left := open("左侧连接")
	a.openToolbox()
	open("右侧连接")
	a.setHostPanel(true)
	a.aiPaneOpen = true
	a.aiPane.Hidden(false).Children(ui.Text("保留对话"))
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	run := func(tab *tab, label string, remaining ...*tab) {
		t.Helper()
		items := a.tabMenu(tab)
		i := slices.IndexFunc(items, func(item ui.MenuItem) bool { return item.Label == label })
		if i < 0 || items[i].Disabled {
			t.Fatalf("missing enabled action %q", label)
		}
		items[i].Action()
		v.Event(fego.Event{Kind: fego.Paint})
		if !slices.Equal(a.tabs, remaining) || !a.hostPanelOpen || !a.aiPaneOpen || h.node("保留对话").ID == 0 || a.closed {
			t.Fatalf("%q affected the wrong tabs or closed a side panel", label)
		}
	}
	run(left, "关闭右侧", settings, left)
	if a.toolbox != nil || a.selectedTab() != left || !slices.Equal(closed, []string{"右侧连接"}) {
		t.Fatal("closing tabs on the right did not release exactly the right-side connections")
	}
	run(settings, "关闭其他", settings)
	if !a.settingsVisible() || !slices.Equal(closed, []string{"右侧连接", "左侧连接"}) {
		t.Fatal("close others did not preserve the context-menu tab")
	}
	a.openToolbox()
	open("最后的连接")
	run(settings, "全部关闭")
	if a.active != nil || a.preferences != nil || a.toolbox != nil || !slices.Equal(closed, []string{"右侧连接", "左侧连接", "最后的连接"}) {
		t.Fatal("close all left a tab or session behind")
	}
}
