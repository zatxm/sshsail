package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/sftpclient"
)

func TestAssistantTransferReport(t *testing.T) {
	report, err := transferReport([]sftpclient.TransferSnapshot{
		{State: sftpclient.TransferQueued, Source: "private-source"},
		{State: sftpclient.TransferRunning, Destination: "private-destination", BytesTotal: 50, BytesDone: 15, BytesPerSecond: 4},
		{State: sftpclient.TransferPaused, BytesTotal: 20, BytesDone: 10, BytesPerSecond: 2},
		{State: sftpclient.TransferCompleted, BytesTotal: 100, BytesDone: 100},
		{State: sftpclient.TransferFailed, Error: "private-error", BytesDone: 5},
		{State: sftpclient.TransferCanceled},
		{State: sftpclient.TransferInterrupted},
	})
	var got map[string]int64
	want := map[string]int64{
		"Total": 7, "Queued": 1, "Running": 1, "Paused": 1, "Completed": 1, "Failed": 1, "Canceled": 1, "Interrupted": 1,
		"ActiveBytesDone": 25, "ActiveBytesTotal": 70, "UnknownSize": 1, "BytesPerSecond": 4,
	}
	if err != nil || json.Unmarshal([]byte(report), &got) != nil || !maps.Equal(got, want) || strings.Contains(report, "private") {
		t.Fatal(report, err)
	}
	for _, name := range []string{"prepare_upload", "prepare_folder_upload"} {
		if _, err := parseAssistantCall(`{"sshsail_tool":"` + name + `","path":"/private"}`); err == nil {
			t.Fatal("model supplied local path accepted", name)
		}
	}
}

func TestAssistantTransferScope(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	left, right := chatTestTerminal(t, a, "lab"), chatTestTerminal(t, a, "lab")
	a.tabs = []*tab{left, right}
	a.active, a.aiTarget = left, right
	if a.canChooseTerminal(right, "prepare_upload") {
		t.Fatal("local terminal offered for upload")
	}
	p := a.cfg.Hosts[0]
	left.profile, right.profile = &p, &p
	w := sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		return nil, errors.New("unexpected dial")
	}, nil)
	defer w.Close()
	key := fileSession{profile: fileProfile(p), owner: left}
	b := &browser{app: a, fileSession: key, ctx: t.Context(), worker: w, dir: "/home/test"}
	a.fileViews = map[fileSession]*browser{key: b}
	a.fileView = b
	run := func(name string) (string, error) {
		return a.runAssistantAction(assistantCall{name: name})
	}
	if _, err := run("transfer_status"); err == nil {
		t.Fatal("read the queue for a different session on the same host")
	}
	a.aiTarget = left
	if s, err := run("transfer_status"); err != nil || !strings.Contains(s, `"Total":0`) {
		t.Fatal(s, err)
	}
	if _, err := run("open_transfer_queue"); err != nil || a.currentDialog() == nil {
		t.Fatal("missing queue", err)
	}
	a.doc.CloseDialog()
	a.fileDialogOpen = true
	if _, err := run("prepare_upload"); err == nil {
		t.Fatal("second chooser accepted")
	}
	a.fileDialogOpen = false
	// The headless window has no event loop for the sidebar animation.
	a.hostPanelOpen = true
	if a.controlList == nil {
		a.buildControlPanel()
	}
	b.initUI()
	b.loading = true
	if err := a.chatUpload(left, true); err != nil || b.afterDraftList == nil || a.fileDialogOpen {
		t.Fatal("must wait for directory", err)
	}
	a.aiTarget = right
	b.loading = false
	b.afterDraftList()
	if a.fileDialogOpen || len(w.Transfers(nil)) != 0 {
		t.Fatal("continued after chat target changed")
	}
	left.term.cancel()
	a.aiTarget = left
	if _, err := run("transfer_status"); err == nil {
		t.Fatal("disconnected terminal accepted")
	}
}

// Enable staged transfers against the same confined test directory as the
// file browser, including real destination conflicts and retry attempts.
func (r assistantFilePeer) Lstat(name string) (fs.FileInfo, error) {
	return r.root.Lstat(strings.TrimPrefix(name, "/work/"))
}
func (r assistantFilePeer) Chmod(name string, mode fs.FileMode) error {
	return r.root.Chmod(strings.TrimPrefix(name, "/work/"), mode)
}
func (r assistantFilePeer) PosixRename(from, to string) error { return r.Rename(from, to) }
func (r assistantFilePeer) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	return r.root.OpenFile(strings.TrimPrefix(name, "/work/"), flags, 0600)
}

func TestAssistantTransferConflict(t *testing.T) {
	for _, action := range []string{"替换", "取消", "跳过已有文件"} {
		t.Run(action, func(t *testing.T) {
			a, b, press := assistantFilePanel(t)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			dest := filepath.Join(t.TempDir(), "private")
			if err := os.WriteFile(dest, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			d := assistantDispatch{ctx: ctx}
			var progress string
			w, err := b.beginChatTransfer(assistantCall{progress: func(msg string) { progress = msg }}, &d)
			if err != nil {
				t.Fatal(err)
			}
			id, ok := b.worker.QueueDownload("/work/说明.txt", dest, false, sftpclient.ExistingFail)
			w.started(id, ok, sftpclient.ExistingFail)
			first := assistantFileResult(t, b, sftpclient.OperationDownload)
			if !errors.Is(first.Err, sftpclient.ErrDestinationExists) || first.QueueOrder == 0 {
				t.Fatal(first)
			}
			b.result(first)
			if a.currentDialog() == nil || progress != "请选择传输冲突处理方式" {
				t.Fatal(progress)
			}
			select {
			case <-d.job.done:
				t.Fatal("finished before choice")
			default:
			}
			press(action)
			want := "old"
			if action != "取消" {
				second := assistantFileResult(t, b, sftpclient.OperationDownload)
				if second.TransferID != id || second.QueueOrder == first.QueueOrder || second.Err != nil {
					t.Fatal(second)
				}
				b.result(first)
				if a.currentDialog() != nil || b.chatTransfer != w {
					t.Fatal("old attempt affected current transfer")
				}
				b.result(second)
				if action == "替换" {
					want = "test"
				}
			}
			text, err := d.outcome(ctx)
			if action == "取消" {
				if err == nil || err.Error() != "已取消重试" {
					t.Fatal(err)
				}
			} else if err != nil || strings.Contains(text, "private") || (action == "替换" && text != "下载完成 · 4 B") || (action == "跳过已有文件" && !strings.Contains(text, "跳过")) {
				t.Fatal(text, err)
			}
			if content, err := os.ReadFile(dest); err != nil || string(content) != want || b.chatTransfer != nil {
				t.Fatal(string(content), err)
			}
		})
	}
}

func TestAssistantTransferProgress(t *testing.T) {
	a := new(workspace)
	s := sftpclient.TransferSnapshot{State: sftpclient.TransferRunning, Operation: sftpclient.OperationDownload, Source: "private", BytesDone: 25, BytesTotal: 100, BytesPerSecond: 8}
	if v := a.chatTransferProgress(s); v != "下载 · 25% · 25 B / 100 B · 8 B/s" {
		t.Fatal(v)
	}
	s.BytesDone = 100
	if v := a.chatTransferProgress(s); !strings.Contains(v, "99%") {
		t.Fatal(v)
	}
	s.BytesTotal = 0
	if v := a.chatTransferProgress(s); strings.Contains(v, "%") || strings.Contains(v, "private") {
		t.Fatal(v)
	}
	s.State = sftpclient.TransferPaused
	if v := a.chatTransferProgress(s); v != "下载 · 已暂停" {
		t.Fatal(v)
	}
}

func TestAssistantTransferRetryGuard(t *testing.T) {
	a, b, press := assistantFilePanel(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	id, ok := b.worker.QueueDownload("/work/missing", filepath.Join(t.TempDir(), "private"), false, sftpclient.ExistingFail)
	if !ok {
		t.Fatal("queue")
	}
	first := assistantFileResult(t, b, sftpclient.OperationDownload)
	retry := func() assistantDispatch {
		d := a.startAssistantAction(ctx, assistantCall{name: "prepare_retry"})
		if d.err != nil || d.job == nil {
			t.Fatal(d.err)
		}
		return d
	}
	d := retry()
	if !b.worker.Retry(id, sftpclient.ExistingReplace) {
		t.Fatal("independent retry")
	}
	second := assistantFileResult(t, b, sftpclient.OperationDownload)
	press("替换")
	if _, err := d.outcome(ctx); err == nil || err.Error() != "无法重试，请检查会话和传输队列" || first.QueueOrder == second.QueueOrder {
		t.Fatal(err)
	}
	d = retry()
	press("替换")
	b.result(assistantFileResult(t, b, sftpclient.OperationDownload))
	if _, err := d.outcome(ctx); err == nil || !strings.HasPrefix(err.Error(), "传输失败") || strings.Contains(err.Error(), "missing") {
		t.Fatal(err)
	}
	d = retry()
	cancel()
	press("替换")
	if b.chatTransfer != nil || !d.job.failed {
		t.Fatal("canceled retry accepted")
	}
}
