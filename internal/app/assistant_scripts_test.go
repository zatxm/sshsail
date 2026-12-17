package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func assistantScriptFixture(t *testing.T) (*workspace, func(string)) {
	t.Helper()
	a := &workspace{ctx: t.Context(), w: &fego.Window{}, cfg: Settings{
		Snippets: []snippet{
			{Name: "check", Command: "printf sample"},
			{Name: "folder", Command: "printf private", ShellScript: true, SelectFolder: true},
			{Name: "batch", Command: "printf private", ShellScript: true},
		},
		Hosts: []Profile{{Name: "private-host", Protocol: "SSH", Address: "private.example", Port: 22}},
	}}
	a.build()
	x := chatTestTerminal(t, a, "lab")
	x.term.localDir = t.TempDir()
	a.tabs = []*tab{x}
	a.active, a.aiTarget = x, x
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 800, Scale: 1}}
	view := a.doc.Mount(h)
	t.Cleanup(view.Close)
	return a, func(label string) {
		t.Helper()
		view.Event(fego.Event{Kind: fego.Paint})
		n := h.node(label)
		if n.ID == 0 || n.Disabled {
			t.Fatal("missing or disabled control", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
	}
}

func checkAssistantReceipt(t *testing.T, d assistantDispatch, want string, failed bool) {
	t.Helper()
	if d.err != nil || d.job == nil {
		t.Fatalf("missing receipt: %v", d.err)
	}
	select {
	case <-d.job.done:
		if want == "" {
			t.Fatal("completed before confirmation")
		}
		text, err := d.outcome(t.Context())
		if failed {
			var failure assistantJobFailure
			if !errors.As(err, &failure) {
				t.Fatalf("unexpected error: %v", err)
			}
			text = string(failure)
		}
		if (err != nil) != failed || !strings.Contains(text, want) || strings.Contains(text, "private") {
			t.Fatalf("unexpected receipt %q: %v", text, err)
		}
	default:
		if want != "" {
			t.Fatal("unfinished receipt:", want)
		}
	}
}

func TestAssistantSnippetReview(t *testing.T) {
	for _, step := range []string{"dismiss", "switch", "cancel", "send"} {
		t.Run(step, func(t *testing.T) {
			a, press := assistantScriptFixture(t)
			link := a.aiTarget.term.link.(*assistantTestLink)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := a.startAssistantAction(ctx, assistantCall{name: "prepare_snippet", snippetName: "check"})
			checkAssistantReceipt(t, d, "", false)
			if link.sent {
				t.Fatal("input sent without confirmation")
			}
			switch step {
			case "dismiss":
				a.doc.CloseDialog()
				checkAssistantReceipt(t, d, "已取消", true)
			case "switch", "cancel":
				if step == "switch" {
					a.aiTarget = nil
				} else {
					cancel()
				}
				press("发送")
				checkAssistantReceipt(t, d, "未运行", true)
			case "send":
				press("发送")
				checkAssistantReceipt(t, d, "未追加回车", false)
			}
			if link.sent != (step == "send") {
				t.Fatal("incorrect terminal delivery")
			}
		})
	}
}

func TestAssistantScriptFolderReview(t *testing.T) {
	a, press := assistantScriptFixture(t)
	d := a.startAssistantAction(t.Context(), assistantCall{name: "prepare_snippet", snippetName: "folder"})
	press("运行脚本")
	checkAssistantReceipt(t, d, "", false)
	if !a.scriptPaneOpen || a.scriptStatus().State != "awaiting_folder" {
		t.Fatal(a.scriptStatus())
	}
	a.setScriptPaneVisible(false)
	checkAssistantReceipt(t, d, "未运行", true)
	if a.scriptStatus().State != "upload_canceled" {
		t.Fatal(a.scriptStatus())
	}
}

func TestAssistantScriptBatchReport(t *testing.T) {
	a, press := assistantScriptFixture(t)
	d := a.startAssistantAction(t.Context(), assistantCall{name: "prepare_script_batch", snippetName: "batch"})
	press("选择所有匹配主机")
	checkAssistantReceipt(t, d, "", false)
	a.cfg.Hosts = nil // Invalidate every destination before approval, no network.
	press("批量运行")
	checkAssistantReceipt(t, d, "成功0台，失败1台，取消0台", true)
	if s := a.scriptStatus(); s.Mode != "batch" || s.State != "finished" || s.Total != 1 || s.Failed != 1 {
		t.Fatal(s)
	}
}

func TestAssistantScriptStatus(t *testing.T) {
	a, _ := assistantScriptFixture(t)
	status := func(want string) {
		t.Helper()
		text, err := a.runAssistantAction(assistantCall{name: "script_status"})
		if err != nil || !strings.Contains(text, `"State":"`+want+`"`) || strings.Contains(text, "private") {
			t.Fatal(text, err)
		}
	}
	status("none")
	open := assistantCall{name: "open_script_panel"}
	if _, err := a.runAssistantAction(open); err == nil {
		t.Fatal("opened absent panel")
	}
	target, _ := a.aiTarget.term.scriptTarget()
	p := a.buildScriptPanel("private-script", target)
	d := assistantDispatch{job: newOperationReceipt()}
	p.receipt = d.job
	p.run.cancel = func() {}
	p.run.send = func([]byte) bool { return true }
	p.run.grid.Write([]byte("private-output"))
	status("running")
	if _, err := a.runAssistantAction(open); err != nil || !a.scriptPaneOpen {
		t.Fatal(err)
	}
	a.setScriptPaneVisible(false)
	checkAssistantReceipt(t, d, "", false)
	p.run.uploading = true
	status("uploading")
	p.refreshSetup = func() {}
	status("awaiting_directory_choice")
	a.completeScript(p, errors.New("private-path"), false, true)
	checkAssistantReceipt(t, d, "上传失败", true)
	status("upload_failed")
	if !strings.Contains(p.run.result, "private-path") {
		t.Fatal("local detail missing")
	}
	s := scriptCompletion(nil, false, false)
	if s.State != "succeeded" || s.ExitCode == nil || *s.ExitCode != 0 {
		t.Fatal(s)
	}
}
