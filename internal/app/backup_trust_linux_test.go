package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestBackupFirstSSHTrust(t *testing.T) {
	if os.Getenv("SSHSAIL_TEST_DESKTOP") != "1" {
		t.Skip("requires a desktop event loop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old := runningDataDir
	runningDataDir = t.TempDir()
	defer func() { runningDataDir = old }()
	keyring.MockInit()
	root := t.TempDir()
	host := sshBackupTestHost(t, true, root, runningDataDir, nil)
	host.Name, host.Protocol = "", "SFTP"
	p := syncPrefs{ID: "demo", Kind: "SFTP", Server: host, File: "team/backup.ssbak", KeyRef: "demo-login"}
	if err := credentials.Set(p.KeyRef, "test-password"); err != nil {
		t.Fatal(err)
	}
	loop := fego.NewAppWithOptions(fego.AppOptions{KeepAlive: true})
	a := &workspace{app: loop, w: &fego.Window{}, guard: &appGuard{}, promptGate: make(chan struct{}, 1)}
	a.ctx = context.WithValue(t.Context(), promptWorkspace{}, a)
	a.cfg.putSyncService(p)
	if err := saveSettings(a.cfg); err != nil {
		t.Fatal(err)
	}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1060, Height: 740, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	start := func() { a.startBackup("auto", "", "backup-password", p) }
	deadline := time.Now().Add(15 * time.Second)
	var tick func()
	round, prompts := 0, 0
	tick = func() {
		if time.Now().After(deadline) {
			t.Error("backup timed out", round, prompts)
			loop.Quit()
			return
		}
		if a.currentDialog() != nil {
			view.Event(fego.Event{Kind: fego.Paint})
			button := h.node("信任并保存")
			if button.ID == 0 || h.node("仅信任本次").ID != 0 || prompts != round || round > 1 {
				t.Error("unexpected trust dialog", round, prompts)
				loop.Quit()
				return
			}
			if round == 0 {
				button = h.node("取消")
			}
			prompts++
			view.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: button.ID})
		}
		if !a.backupBusy {
			trust, err := os.ReadFile(SyncTrustPath(runningDataDir))
			_, fileErr := os.Stat(filepath.Join(root, p.File))
			if round == 0 {
				if err != nil || len(trust) != 0 || !os.IsNotExist(fileErr) || !strings.Contains(a.syncStatus, "未信任此服务器") {
					t.Error("cancelled backup", err, fileErr, a.syncStatus)
				}
			} else if err != nil || fileErr != nil || a.syncFailed || prompts != 2 || strings.Count(string(trust), "\n") != 1 {
				t.Error("backup did not reuse one saved fingerprint", err, fileErr, a.syncStatus, prompts)
			}
			if round == 2 || t.Failed() {
				loop.Quit()
				return
			}
			round++
			start()
		}
		time.AfterFunc(10*time.Millisecond, func() { loop.Post(tick) })
	}
	loop.WhenReady(func() { start(); tick() })
	if err := loop.Run(); err != nil {
		t.Fatal(err)
	}
}
