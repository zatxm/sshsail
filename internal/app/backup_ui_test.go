package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestSyncConflictShownInlineWithoutToast(t *testing.T) {
	for _, tc := range []struct{ mode, language, want string }{
		{"sync", "zh-CN", "同步失败：同步冲突 · note/review-page"},
		{"auto", "en", "Sync failed: Sync conflict · note/review-page"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			a := &workspace{w: &fego.Window{}, syncStatus: tc.want, syncFailed: true}
			a.cfg.Language = tc.language
			a.build()
			a.backupPage()
			h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 710, Height: 950, Scale: 1.33}}
			view := a.doc.Mount(h)
			defer view.Close()
			view.Event(fego.Event{Kind: fego.Paint})
			want := h.Snapshot()
			a.syncStatus, a.syncFailed = "", false
			a.refreshBackupPage()
			a.backupProblem(tc.mode, "merge", syncPrefs{Kind: "GitHub Gist"}, errors.New("同步冲突 · note/review-page"))
			a.refreshBackupPage()
			view.Event(fego.Event{Kind: fego.Paint})
			if !a.syncFailed || a.syncStatus != tc.want || h.node(tc.want).Bounds.Empty() || a.currentDialog() != nil {
				t.Fatalf("missing inline conflict reason: %q", a.syncStatus)
			}
			if !bytes.Equal(want.Pix, h.Snapshot().Pix) {
				t.Fatal("sync failure added a toast or other feedback outside the status row")
			}
		})
	}
}

func TestBackupSyncStatusWithNarrowSettings(t *testing.T) {
	for _, scale := range []float32{1, 1.33, 1.5, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			a := &workspace{w: &fego.Window{}, syncStatus: "12-07 17:07 · 同步完成"}
			a.build()
			a.backupPage()
			h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: int(minWindowWidth * scale), Height: int(740 * scale), Scale: scale}}
			v := a.doc.Mount(h)
			defer v.Close()
			paint := func(width int) fego.AccessNode {
				t.Helper()
				h.Width = int(float32(width) * scale)
				v.Event(fego.Event{Kind: fego.Resize})
				v.Event(fego.Event{Kind: fego.Paint})
				text := h.node(a.syncStatus)
				title, button := h.node("同步操作"), h.node("立即同步")
				if text.Bounds.Empty() || text.Bounds.Min.X != title.Bounds.Min.X || text.Bounds.Min.Y < title.Bounds.Max.Y ||
					text.Bounds.Max.X > button.Bounds.Min.X {
					t.Fatalf("status must stay below the title and clear of the buttons: status %v, title %v, action %v", text.Bounds, title.Bounds, button.Bounds)
				}
				return text
			}
			wide := paint(minWindowWidth).Bounds
			fullFrame := h.Snapshot()
			narrow := paint(630).Bounds
			frame := h.Snapshot()
			if narrow.Dy() > wide.Dy()+1 {
				t.Fatalf("the short status should fit on one line: wide %v, narrow %v", wide, narrow)
			}
			// The subtitle can move vertically when the hint above it wraps.
			// Compare how far the text is painted from its left edge.
			lastInk := func(img *image.RGBA, area image.Rectangle) int {
				for x := area.Max.X - 1; x >= area.Min.X; x-- {
					for y := area.Min.Y; y < area.Max.Y; y++ {
						if img.RGBAAt(x, y).R < 200 {
							return x - area.Min.X
						}
					}
				}
				return -1
			}
			fullEnd, end := lastInk(fullFrame, wide), lastInk(frame, narrow)
			if end < 0 || end < fullEnd-1 || end+2 >= narrow.Dx() {
				t.Fatalf("status clipped at a narrower width: full text ends at %d, narrow at %d of %d", fullEnd, end, narrow.Dx())
			}
			a.syncStatus = "12-07 17:07 · Cloud backup overwritten"
			a.refreshBackupPage()
			if short := paint(395).Bounds; short.Dy() <= wide.Dy() {
				t.Fatalf("long status should wrap when the settings area gets narrower: %v", short)
			}
		})
	}
}

func TestBackupFailureLogRecordsStageAndRedactsCredentials(t *testing.T) {
	core, entries := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	p := syncPrefs{Kind: "WebDAV", URL: server.URL + "/backup.ssbak", AllowHTTP: true}
	_, _, err := syncBackup(context.Background(), p, "", "test-only-password", t.TempDir(), nil, nil)
	if err == nil {
		t.Fatal("sync unexpectedly succeeded")
	}
	logBackupFailure("sync", "sync", p.Kind, err)
	logBackupFailure("test", "connect", "GitHub Gist", &url.Error{
		Op: "Get", URL: "https://example.invalid/?access_token=secret-token-value", Err: errors.New("PASSWORD=secret-password-value: connection refused"),
	})
	logBackupFailure("auto", "sync", p.Kind, context.Canceled)
	logs := entries.All()
	if len(logs) != 2 {
		t.Fatalf("got %d log entries", len(logs))
	}
	fields := logs[0].ContextMap()
	if fields["operation"] != "sync" || fields["stage"] != "read-remote" || fields["provider"] != "WebDAV" || fields["error"] != "WebDAV HTTP 403" {
		t.Fatalf("sync failure lost diagnostic context: %v", fields)
	}
	message := logs[1].ContextMap()["error"].(string)
	if strings.Contains(message, "secret-") || !strings.Contains(message, "connection refused") {
		t.Fatalf("log did not preserve only the safe error details: %s", message)
	}
}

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
	if !slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool {
		return n.Role == "switch" && n.Label == "笔记"
	}) {
		t.Fatal("missing Notes backup switch")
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
	success := h.node("连接成功").Bounds
	frame := h.Snapshot()
	green := false
	for y := success.Min.Y; y < success.Max.Y && !green; y++ {
		for x := success.Min.X; x < success.Max.X; x++ {
			c := frame.RGBAAt(x, y)
			if int(c.G) > int(c.R)+40 && c.G > c.B {
				green = true
				break
			}
		}
	}
	if !green {
		t.Fatal("missing green connection success message")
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
