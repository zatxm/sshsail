package app

import (
	"context"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestScriptBatchHostPicker(t *testing.T) {
	hosts := []Profile{
		{Name: "First", Protocol: "SSH", Address: "first.example", Group: "Prod"},
		{Name: "Second", Protocol: "Mosh", Address: "second.example", Group: "Staging"},
		{Name: "Files", Protocol: "SFTP", Address: "files.example"},
		{Name: "Interactive", Protocol: "SSH", Address: "tty.example", InteractiveOnly: true},
	}
	a := &workspace{app: fego.NewApp(), ctx: t.Context(), cfg: Settings{Hosts: hosts}}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	act := func(label, action, text string) {
		t.Helper()
		view.Event(fego.Event{Kind: fego.Paint})
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: text})
	}
	a.pickScriptBatch(snippet{Name: "Test script", Command: "printf done", ShellScript: true})
	view.Event(fego.Event{Kind: fego.Paint})
	if h.node(scriptBatchHostLabel(hosts[2])).ID != 0 || h.node(scriptBatchHostLabel(hosts[3])).ID != 0 {
		t.Fatal("batch offers profiles without shell command support")
	}
	act("搜索主机", "setValue", "staging")
	act("选择所有匹配主机", "press", "")
	act("搜索主机", "setValue", "prod")
	act(scriptBatchHostLabel(hosts[0]), "press", "")
	view.Event(fego.Event{Kind: fego.Paint})
	if h.node("已选2台主机").ID == 0 {
		t.Fatal("selection did not survive host filtering")
	}
	// Simulate changes between selecting the hosts and starting the run.
	// Neither profile may start a connection using the stale destination.
	a.cfg.Hosts = nil
	act("批量运行", "press", "")
	b := a.scriptBatch
	if b == nil || b.running || b.failed != 2 || len(b.hosts) != 2 ||
		b.hosts[0].profile != hosts[0] || b.hosts[1].profile != hosts[1] || a.scriptPanel != nil {
		t.Fatalf("unexpected batch after a host change: %+v", b)
	}
	view.Event(fego.Event{Kind: fego.Paint})
	if h.node("主机配置已修改或删除，本次未运行").ID == 0 {
		t.Fatal("missing per-host failure detail")
	}
}

func TestScriptBatchRepliesAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := Profile{Name: "First", Protocol: "SSH"}
	second := Profile{Name: "Second", Protocol: "SSH"}
	a := &workspace{app: fego.NewApp(), ctx: t.Context(), cfg: Settings{Hosts: []Profile{first, second}}}
	a.build()
	b := &scriptBatch{
		ctx: ctx, cancel: cancel, running: true, activeIndex: 0, selected: 0, shownIndex: -1, next: 1,
		hosts:   []scriptBatchHost{{profile: first, state: scriptBatchRunning}, {profile: second, state: scriptBatchQueued}},
		list:    ui.VirtualList(ui.VirtualListOptions{Count: 2}, func(int) *ui.Element { return ui.Text("") }),
		summary: ui.Text(""), stop: ui.Button("", nil), body: ui.Column(),
	}
	panel := a.newScriptPanel("", scriptRunTarget{ctx: ctx, title: first.Name, profile: &first, batch: true})
	b.active, a.scriptPanel, a.scriptBatch, a.scriptPaneOpen = panel, panel, b, true
	var sent int
	panel.run.send = func([]byte) bool { sent++; return true }
	a.selectBatchHost(b, 0)
	if !a.activeScriptSession(panel) {
		t.Fatal("active batch host should accept input without a tab")
	}
	a.selectBatchHost(b, 1)
	if a.activeScriptSession(panel) {
		t.Fatal("input while reviewing another host must not go to the live host")
	}
	a.selectBatchHost(b, 0)
	panel.run.reply("test password", true)
	panel.run.writeOutput([]byte("test password\r\n"), true)
	cancel()
	if a.activeScriptSession(panel) {
		t.Fatal("input should be disabled as soon as the batch is stopped")
	}
	a.finishBatchHost(b, panel, true)
	if sent != 1 || b.running || b.canceled != 2 || b.hosts[1].state != scriptBatchCanceled {
		t.Fatalf("canceling the batch started another host: %+v", b)
	}
	if output := strings.Join(b.hosts[0].output, "\n"); strings.Contains(output, "test password") || !strings.Contains(output, "********") {
		t.Fatalf("completed host retained an unmasked password or lost its output: %q", output)
	}
}
