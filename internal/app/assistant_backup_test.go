package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
)

func (a *workspace) runAssistantAction(c assistantCall) (string, error) {
	d := a.startAssistantAction(a.ctx, c)
	return d.text, d.err
}

func TestAssistantBackupStatus(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	p := syncPrefs{Kind: "WebDAV", ID: "private-id", URL: "https://private-host/backup", User: "private-user", PassRef: "private-pass", AutoRef: "private-token"}
	a.cfg.putSyncService(p)
	a.cfg.BackupScope.set("trust", true)
	a.cfg.BackupScope.set("notes", false)
	a.syncTests = map[string]*syncConnectionTest{p.ID: {target: p, done: true, err: errors.New("private-connection-error")}}
	a.backupProblem("sync", "merge", p, errors.New("同步冲突 · note/private-note"))
	a.recordBackupOutcome("export", syncPrefs{}, nil)
	a.backupBusy, a.backupMode = true, "auto"
	report := func() string {
		t.Helper()
		s, err := a.runAssistantAction(assistantCall{name: "backup_status"})
		if err != nil || strings.Contains(s, "private") || !json.Valid([]byte(s)) {
			t.Fatal(s, err)
		}
		return s
	}
	s := report()
	for _, want := range []string{`"Provider":"WebDAV"`, `"AutoSync":true`, `"Busy":true`, `"Operation":"auto"`, `"ConnectionTest":"failed"`, `"Result":"conflict"`, `"ConflictCategory":"notes"`, `"Result":"success"`, "SSH主机信任记录"} {
		if !strings.Contains(s, want) {
			t.Fatal(want, s)
		}
	}
	if strings.Contains(s, "笔记") {
		t.Fatal(s)
	}
	cfg := a.cfg
	cfg.putSyncService(syncPrefs{ID: "private-other", Kind: "SFTP"})
	cfg.ActiveSyncID = "private-other"
	a.applyPreferences(cfg)
	a.backupBusy = false
	if s := report(); strings.Contains(s, "LastSync") || strings.Contains(s, "ConnectionTest") || !strings.Contains(s, "SFTP") {
		t.Fatal(s)
	}
	if _, err := a.runAssistantAction(assistantCall{name: "sync_now"}); err == nil || a.currentDialog() != nil {
		t.Fatal("accepted changed service")
	}
}

func TestAssistantBackupActions(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	run := func(name string) (string, error) {
		return a.runAssistantAction(assistantCall{name: name, backupRevision: a.backupRevision})
	}
	for _, name := range []string{"sync_now", "restore_cloud_backup", "test_sync_service", "overwrite_cloud_backup"} {
		if _, err := run(name); err == nil || a.currentDialog() != nil {
			t.Fatal("unconfigured", name)
		}
	}
	p := syncPrefs{ID: "active", Kind: "WebDAV", URL: "https://private.example/backup"}
	a.cfg.putSyncService(p)
	if _, err := a.runAssistantAction(assistantCall{name: "sync_now", provider: "SFTP"}); err == nil {
		t.Fatal("used wrong target")
	}
	for _, name := range []string{"sync_now", "export_backup", "restore_backup", "restore_cloud_backup", "overwrite_cloud_backup"} {
		a.backupBusy = true
		if _, err := run(name); err == nil || a.currentDialog() != nil {
			t.Fatal("overlap", name)
		}
		a.backupBusy = false
		answer, err := run(name)
		if err != nil || a.currentDialog() == nil || a.backupBusy || strings.Contains(answer, "private") || strings.Contains(answer, "完成") {
			t.Fatal(name, answer, err)
		}
		a.doc.CloseDialog()
		if a.backupBusy || a.backupCancel != nil {
			t.Fatal("started on cancellation", name)
		}
	}
	a.syncTests = map[string]*syncConnectionTest{p.ID: {target: p}}
	probe := a.syncTests[p.ID]
	if _, err := run("test_sync_service"); err != nil || a.syncTests[p.ID] != probe {
		t.Fatal("duplicate test", err)
	}
}

func TestAssistantBackupConsent(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	a.cfg.putSyncService(syncPrefs{ID: "active", Kind: "WebDAV"})
	revision := a.backupRevision
	step := 0
	request := func(_ context.Context, h []chatTurn, _ *tokenUsage) (string, error) {
		step++
		if step == 1 {
			return `{"sshsail_tool":"backup_status"}`, nil
		}
		if !strings.Contains(h[len(h)-1].Content, "WebDAV") {
			t.Fatal("status not sent")
		}
		return `{"sshsail_tool":"sync_now","provider":"WebDAV"}`, nil
	}
	confirm := func(c assistantCall) error {
		if c.name != "sync_now" || !strings.Contains(c.title("en"), "WebDAV") {
			t.Fatal(c.name)
		}
		cfg := a.cfg
		cfg.BackupScope.set("credentials", true)
		a.applyPreferences(cfg)
		return nil
	}
	_, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "sync"}}, aiPrefs{Permission: autoReview}, request, confirm, func(c assistantCall) (string, error) {
		c.backupRevision = revision
		return a.runAssistantAction(c)
	}, &tokenUsage{})
	if err == nil || step != 2 || a.backupBusy || a.currentDialog() != nil || !strings.Contains(err.Error(), "已变更") {
		t.Fatal(err, step)
	}
}

func TestAssistantLocalOnlyParameters(t *testing.T) {
	for _, arg := range []string{`"export_backup","password":"secret"`, `"sync_now","force":true`, `"sync_now","provider":"https://example.invalid"`, `"restore_backup","file":"x"`, `"overwrite_cloud_backup","confirm":true`, `"start_recording","path":"test"`, `"open_recording","path":"test"`, `"recording_status","content":true`, `"stop_recording","session":"2"`} {
		if _, err := parseAssistantCall(`{"sshsail_tool":` + arg + "}"); err == nil {
			t.Fatal(arg)
		}
	}
	for _, name := range []string{"start_recording", "stop_recording", "open_recording", "sync_now", "restore_cloud_backup", "overwrite_cloud_backup", "export_backup", "restore_backup", "test_sync_service"} {
		c := assistantCall{name: name}
		if !c.needsConsent(autoReview) || !c.needsConsent(askEveryTime) || assistantTools[name].chain != (name == "test_sync_service" || name == "stop_recording") {
			t.Fatal(name)
		}
	}
}

func TestAssistantRecordingIsolation(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	a.app = &fego.Application{}
	left, right := chatTestTerminal(t, a, "same"), chatTestTerminal(t, a, "same")
	a.tabs = []*tab{left, right}
	a.active, a.aiTarget = left, right
	run := func(name string) (string, error) { return a.runAssistantAction(assistantCall{name: name}) }
	if _, err := run("start_recording"); err == nil || a.fileDialogOpen {
		t.Fatal("started on inactive tab")
	}
	if _, err := run("stop_recording"); err == nil {
		t.Fatal("stopped missing recording")
	}
	a.fileDialogOpen = true
	if _, err := run("open_recording"); err == nil {
		t.Fatal("second picker opened")
	}
	a.fileDialogOpen = false
	for _, tab := range a.tabs {
		tab.term.recording = &terminalRecording{wall: time.Now().Add(-3 * time.Second), active: true, cols: 80, rows: 24}
		tab.term.recordingPath = filepath.Join(t.TempDir(), "private.cast")
		tab.term.capture(terminalRecordingInput, []byte("private-text"))
	}
	s, err := run("recording_status")
	if err != nil || strings.Contains(s, "private") || !strings.Contains(s, `"Recording":true`) || !strings.Contains(s, `"Bytes":12`) {
		t.Fatal(s, err)
	}
	recorded := right.term.recordingPath
	save := a.startAssistantAction(a.ctx, assistantCall{name: "stop_recording"})
	a.recordingWrites.Wait()
	if text, err := save.outcome(t.Context()); err != nil || text != "录制已保存" {
		t.Fatal(text, err)
	}
	if left.term.recording == nil || right.term.recording != nil {
		t.Fatal("wrong recording stopped")
	}
	f, err := readRecording(recorded)
	if err != nil || len(f.events) != 1 || string(f.events[0].data) != "private-text" {
		t.Fatal("recording not saved", err)
	}
	if s, err := run("recording_status"); err != nil || !strings.Contains(s, `"Recording":false`) {
		t.Fatal(s, err)
	}
}

func TestAssistantTestBeforeSync(t *testing.T) {
	for _, test := range []string{"success", "connection failure", "replaced probe", "changed scope"} {
		t.Run(test, func(t *testing.T) {
			a := assistantLibraryWorkspace(t)
			p := syncPrefs{ID: "service", Kind: "WebDAV", URL: "https://private.example/data"}
			a.cfg.putSyncService(p)
			a.lastSync = backupOutcome{Operation: "sync", Result: "success"}
			probe := &syncConnectionTest{target: p}
			a.syncTests = map[string]*syncConnectionTest{p.ID: probe}
			requests := []string{
				`{"sshsail_tool":"backup_status"}`,
				`{"sshsail_tool":"test_sync_service","provider":"WebDAV","more":true}`,
				`{"sshsail_tool":"sync_now","provider":"WebDAV"}`,
			}
			step, approvals := 0, 0
			request := func(_ context.Context, turns []chatTurn, _ *tokenUsage) (string, error) {
				h := turns[len(turns)-1].Content
				if step >= len(requests) || strings.Contains(h, "private") {
					t.Fatal(h)
				}
				if step == 2 && (strings.Contains(h, "backup_status") || !strings.Contains(h, "同步服务连接成功")) {
					t.Fatal("stale status or missing test result", h)
				}
				step++
				return requests[step-1], nil
			}
			approve := func(c assistantCall) error {
				approvals++
				if c.name == "sync_now" && test == "changed scope" {
					cfg := a.cfg
					cfg.BackupScope.set("trust", true)
					a.applyPreferences(cfg)
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			run := func(c assistantCall) (string, error) {
				d := a.startAssistantAction(a.ctx, c)
				switch c.name {
				case "test_sync_service":
					if d.job == nil || d.job != probe.receipt {
						t.Fatal("did not join the current test", d.err)
					}
					select {
					case <-d.job.done:
						t.Fatal("previous result used for pending test")
					default:
					}
					var failure error
					switch test {
					case "connection failure":
						failure = errors.New("private server message")
					case "replaced probe":
						a.syncTests[p.ID] = &syncConnectionTest{target: p}
					}
					a.finishSyncTest(probe, failure)
				case "sync_now":
					if test == "success" {
						if a.currentDialog() == nil || d.job == nil || a.backupBusy {
							t.Fatal("missing local password prompt")
						}
						a.doc.CloseDialog()
					}
				}
				return d.outcome(ctx)
			}
			answer, err := runAppChat(ctx, []chatTurn{{Role: "user", Content: "先测试，再同步"}}, aiPrefs{Permission: autoReview}, request, approve, run, &tokenUsage{})
			if err == nil || strings.Contains(err.Error()+answer, "private") || a.currentDialog() != nil || a.backupBusy || ctx.Err() != nil {
				t.Fatal(answer, err)
			}
			switch test {
			case "success", "changed scope":
				want := "已取消同步"
				if test == "changed scope" {
					want = "同步服务或备份内容已变更，请重新操作"
				}
				if step != 3 || approvals != 2 || answer != "同步服务连接成功" || err.Error() != want {
					t.Fatal(step, approvals, answer, err)
				}
			default:
				if step != 2 || approvals != 1 || answer != "" {
					t.Fatal("continued after failed test", step, approvals, answer, err)
				}
			}
		})
	}
}

func TestAssistantWaitCancellation(t *testing.T) {
	d := assistantDispatch{lang: "en", job: newOperationReceipt()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if msg, err := d.outcome(ctx); !errors.Is(err, context.Canceled) || !strings.Contains(msg, "still be running") {
		t.Fatal(msg, err)
	}
	// Leaving chat must not block the producer or consume another waiter's result.
	d.job.finish("同步完成", false)
	for range 2 {
		if text, err := d.outcome(t.Context()); err != nil || text != localize("en", "同步完成") {
			t.Fatal(text, err)
		}
	}
}

func TestAssistantRecordingRecovery(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	a.app = &fego.Application{}
	target := chatTestTerminal(t, a, "test")
	a.tabs, a.aiTarget = []*tab{target}, target
	target.term.recording = &terminalRecording{wall: time.Now(), active: true, cols: 80, rows: 24}
	target.term.recordingPath = filepath.Join(t.TempDir(), "missing", "private.cast")
	d := a.startAssistantAction(a.ctx, assistantCall{name: "stop_recording"})
	a.recordingWrites.Wait()
	text, err := d.outcome(t.Context())
	if text != "" || err == nil || err.Error() != "录制未能保存到指定位置，已在本机保留恢复副本" {
		t.Fatal(text, err)
	}
	files, err := filepath.Glob(filepath.Join(runningDataDir, "recovered-*.cast"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}
