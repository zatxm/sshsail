package main

import (
	"errors"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestInactiveBackupOverwriteConfirmation(t *testing.T) {
	a := &workspace{w: &fego.Window{}}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 720, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	target := syncPrefs{ID: "inactive", Kind: "WebDAV", URL: "https://example.invalid/backup.ssbak"}
	confirmed := 0
	for i, action := range []string{"取消", "覆盖"} {
		a.confirmInactiveBackupOverwrite(target, func() { confirmed++ })
		v.Event(fego.Event{Kind: fego.Paint})
		if !a.backupBusy || h.node("覆盖已有备份").ID == 0 || h.node(target.targetLabel()).ID == 0 || confirmed != 0 {
			t.Fatal("upload started without explicit confirmation, or confirmation is missing")
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node(action).ID, Action: "press"})
		if confirmed != i || a.currentDialog() != nil || a.backupBusy {
			t.Fatal("dialog action did not honor the user's decision")
		}
	}
}

func TestBackupActions(t *testing.T) {
	a := &workspace{w: &fego.Window{}}
	a.build()
	a.backupPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 850, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	check := func(label string, enabled bool) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 || n.Disabled == enabled || n.Bounds.Empty() || n.Bounds.Dx()-n.Bounds.Dy() > 1 || n.Bounds.Dy()-n.Bounds.Dx() > 1 {
			t.Fatalf("%q: expected a square icon, enabled=%v, got %+v", label, enabled, n)
		}
	}
	hintVisible := func() {
		t.Helper()
		hint := h.node("工作区解锁且没有备份任务时，开启后首次检查即同步，随后每5分钟同步一次。")
		if hint.Role != "text" || hint.Bounds.Empty() {
			t.Fatal("automatic sync schedule should be visible without hovering")
		}
	}
	paint()
	hintVisible()
	if h.node("备份和同步").ID == 0 {
		t.Fatal("missing page title")
	}
	check("导出加密备份", true)
	check("恢复备份", true)
	check("添加同步服务", true)
	check("立即同步", false)
	check("从云端恢复", false)
	check("覆盖云端备份", false)
	if h.node("云备份").ID == 0 || h.node("备份内容").ID == 0 {
		t.Fatal("missing backup section title")
	}
	if h.node("暂无记录").ID == 0 {
		t.Fatal("missing sync service empty state")
	}
	service := syncPrefs{ID: "first", Kind: "WebDAV", URL: "https://example.invalid/backup.ssbak"}
	a.cfg.putSyncService(service)
	a.refreshBackupPage()
	paint()
	check("修改", true)
	check("更多", true)
	check("立即同步", true)
	check("从云端恢复", true)
	check("覆盖云端备份", true)
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("覆盖云端备份").ID, Action: "press"})
	paint()
	if a.currentDialog() == nil || h.node(service.targetLabel()).ID == 0 || h.node("覆盖").ID == 0 || a.backupBusy {
		t.Fatal("expected confirmation before upload")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("取消").ID, Action: "press"})
	paint()
	if a.currentDialog() != nil || a.backupBusy {
		t.Fatal("cancel unexpectedly started a backup")
	}
	inactive := syncPrefs{ID: "inactive", Kind: "WebDAV", URL: "https://second.invalid/backup.ssbak"}
	a.cfg.putSyncService(inactive)
	if a.backupTargetValid("overwrite", inactive) {
		t.Fatal("inactive overwrite target accepted")
	}
	a.refreshBackupPage()
	paint()
	hintVisible()
	var menus []uint64
	for _, node := range h.nodes {
		if node.Label == "更多" {
			menus = append(menus, node.ID)
		}
	}
	if len(menus) != 2 {
		t.Fatal("missing sync service menus")
	}
	for i, menu := range menus {
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: menu, Action: "press"})
		paint()
		for _, label := range []string{"测试", "备份", "启用", "删除"} {
			n := h.node(label)
			if n.ID == 0 || n.Disabled != (i == 0 && (label == "备份" || label == "启用")) {
				t.Fatalf("service %d: unexpected menu item %q: %+v", i, label, n)
			}
		}
		v.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
		paint()
	}
	a.remoteBackupAction("upload", service)
	if a.currentDialog() != nil || a.backupBusy {
		t.Fatal("active service accepted a separate backup")
	}
	a.cfg.SyncServices = a.cfg.SyncServices[:1]
	probe := &syncConnectionTest{target: service, done: true}
	a.syncTests = map[string]*syncConnectionTest{service.ID: probe}
	a.backupPage()
	paint()
	if h.node("连接成功").ID == 0 {
		t.Fatal("missing row feedback")
	}
	probe.err = errors.New("HTTP 401")
	a.refreshBackupPage()
	paint()
	if h.node("连接失败：HTTP 401").ID == 0 {
		t.Fatal("missing failure details")
	}
	service.URL = "https://other.invalid/backup"
	a.cfg.putSyncService(service)
	a.refreshBackupPage()
	paint()
	if h.node("连接失败：HTTP 401").ID != 0 {
		t.Fatal("previous target's feedback still visible")
	}
	a.backupBusy = true
	a.refreshBackupPage()
	paint()
	check("导出加密备份", false)
	check("立即同步", false)
	a.backupBusy = false
	a.refreshBackupPage()
	paint()
	n := h.node("导出加密备份")
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
	paint()
	if a.currentDialog() == nil || h.node("备份密码").ID == 0 || h.node("再次输入密码").ID == 0 {
		t.Fatal("export icon did not open encrypted export")
	}
}
