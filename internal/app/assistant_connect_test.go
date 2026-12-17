package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestAssistantConnectAndQuery(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	addr, trust := serveTrustFixture(t, "")
	kh := sshTrustPath(runningDataDir)
	if err := os.MkdirAll(filepath.Dir(kh), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kh, []byte(trust), 0600); err != nil {
		t.Fatal(err)
	}
	p := Profile{Name: "Test-Lab", Protocol: "SSH", Address: addr.IP.String(), User: "fixture", Port: addr.Port, Auth: "password"}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	left, right := chatTestTerminal(t, a, "old"), chatTestTerminal(t, a, "lab")
	right.profile = &p
	right.term.link = nil
	a.tabs = []*tab{left, right}
	a.active, a.aiTarget = left, left
	b := chatBinding{cancel: cancel}
	b.bind(assistantSession{left, "old"})
	b.directory.dir = "/old"
	defer b.release()
	steps := []string{
		`{"sshsail_tool":"session_type"}`,
		`{"sshsail_tool":"connect_chat_host","host":"lab","more":true}`,
		`{"sshsail_tool":"uptime"}`,
		"done",
	}
	i := 0
	request := func(_ context.Context, history []chatTurn, _ *tokenUsage) (string, error) {
		prompt := history[len(history)-1].Content
		if i >= len(steps) || strings.Contains(prompt, "127.0.0.1") || strings.Contains(prompt, "fixture") {
			t.Fatal("unexpected model context", prompt)
		}
		if i == 2 && (strings.Contains(prompt, "old-type") || !strings.Contains(prompt, "已连接")) {
			t.Fatal("incorrect context after connect", prompt)
		}
		if i == 3 && !strings.Contains(prompt, "connected") {
			t.Fatal("missing remote response", prompt)
		}
		i++
		return steps[i-1], nil
	}
	run := func(c assistantCall) (string, error) {
		switch c.name {
		case "session_type":
			return "old-type", nil
		case "connect_chat_host":
			a.active = right
			job := newOperationReceipt()
			r := assistantConnection{ctx: ctx, previous: left, job: job, link: c.connected}
			r.watch(right.term)
			select {
			case <-job.done:
				t.Fatal("premature success")
			default:
			}
			client, err := startNativeShell(ctx, p, func() {})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.close)
			right.term.link = client
			right.term.reportNetworkResult(true)
			right.term.reportNetworkResult(false)
			v, err := (assistantDispatch{job: job}).outcome(ctx)
			if err == nil {
				b.applied(c)
			}
			return v, err
		case "uptime":
			if b.tab != right || a.aiTarget != right || b.directory.dir != "" || !b.tab.term.canMonitor() {
				t.Fatal("wrong target after SSH shell opened")
			}
			res, err := b.tab.term.link.(nativeShell).conn.Exec(ctx, "uptime", 4096)
			return string(res.Output), err
		}
		t.Fatal(c.name)
		return "", nil
	}
	got, err := runAppChat(ctx, []chatTurn{{Role: "user", Content: "连接lab，查看运行时间"}}, aiPrefs{Permission: allowAll}, request, nil, run, &tokenUsage{})
	if err != nil || i != len(steps) || !strings.HasSuffix(got, "done") {
		t.Fatal(got, err, i)
	}
}

func TestAssistantConnectGuards(t *testing.T) {
	for _, test := range []string{"cancel", "close", "fail", "generation", "switch", "different target", "plain"} {
		t.Run(test, func(t *testing.T) {
			a := assistantLibraryWorkspace(t)
			left, right := chatTestTerminal(t, a, "old"), chatTestTerminal(t, a, "new")
			a.tabs = []*tab{left, right}
			a.aiTarget, a.active = left, right
			right.profile = &Profile{Protocol: "SSH", Name: "private-host"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := assistantConnection{ctx: ctx, previous: left, job: newOperationReceipt(), link: new(assistantSession)}
			if test == "plain" {
				r.link = nil
			}
			r.watch(right.term)
			switch test {
			case "cancel":
				cancel()
			case "close":
				right.term.close()
			case "fail":
				right.term.reportNetworkResult(false)
			case "generation":
				a.aiGeneration++
			case "switch":
				a.active = left
			case "different target":
				a.aiTarget = nil
			}
			right.term.reportNetworkResult(true)
			select {
			case <-r.job.done:
			default:
				t.Fatal("waiting after terminal result")
			}
			if r.job.failed != (test != "plain") || a.aiTarget == right || r.link != nil && r.link.tab != nil || strings.Contains(r.job.message, "private") || right.term.onNetworkResult != nil {
				t.Fatal("incorrect connection result", r.job.message)
			}
		})
	}
}

func TestAssistantConnectPicker(t *testing.T) {
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.cfg.Hosts = []Profile{{Name: "west-lab", Protocol: "SSH", Port: 22, Auth: "auto", Address: "host.invalid"}, {Name: "east-lab", Protocol: "SSH", Port: 22, Auth: "auto", Address: "host.invalid"}}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 720, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	for _, mode := range []string{"cancel", "changed", "stale"} {
		d := a.startAssistantAction(t.Context(), assistantCall{name: "connect_chat_host", host: "lab", connected: new(assistantSession)})
		if d.err != nil || d.job == nil || a.currentDialog() == nil {
			t.Fatal(d.err)
		}
		view.Event(fego.Event{Kind: fego.Paint})
		label := "west-lab"
		switch mode {
		case "cancel":
			label = "取消"
		case "changed":
			a.cfg.Hosts[0].User = "new-user"
		case "stale":
			a.aiGeneration++
		}
		n := h.node(label)
		if n.ID == 0 {
			t.Fatal("missing choice", label)
		}
		event := fego.Event{Kind: fego.PointerDown, Button: 1, X: float32(n.Bounds.Min.X + n.Bounds.Dx()/2), Y: float32(n.Bounds.Min.Y + n.Bounds.Dy()/2)}
		view.Event(event)
		event.Kind = fego.PointerUp
		view.Event(event)
		select {
		case <-d.job.done:
		default:
			t.Fatal("picker did not resolve", mode)
		}
		if !d.job.failed || len(a.tabs) != 0 || a.aiTarget != nil || a.currentDialog() != nil {
			t.Fatal("unexpected connection", mode)
		}
	}
}

func TestAssistantConnectBoundaries(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	for _, raw := range []string{`{"sshsail_tool":"connect_chat_host"}`, `{"sshsail_tool":"connect_chat_host","host":"dev","command":"other"}`, `{"sshsail_tool":"connect_chat_host","host":"dev","password":"x"}`} {
		if _, err := parseAssistantCall(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	c, err := parseAssistantCall(`{"sshsail_tool":"connect_chat_host","host":"dev","more":true}`)
	if err != nil || !c.needsConsent(autoReview) {
		t.Fatal(err)
	}
	if _, err := c.execute(t.Context(), aiPrefs{Permission: autoReview}, func(assistantCall) error { return context.Canceled }, func(assistantCall) (string, error) { t.Fatal("ran without consent"); return "", nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.connected = new(assistantSession)
	for _, proto := range []string{"FTP", "SSH", "VNC", "Telnet"} {
		a.cfg.Hosts[0].Protocol = proto
		a.cfg.Hosts[0].Auth = "openssh"
		if _, err := a.runAssistantAction(c); err == nil || len(a.tabs) != 0 {
			t.Fatal("unsupported connection", proto)
		}
	}
}

func TestAssistantSessionConnectionStates(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	x := chatTestTerminal(t, a, "lab")
	x.profile = &Profile{Protocol: "SSH", Auth: "auto"}
	a.tabs = []*tab{x}
	check := func(want string, link bool) {
		t.Helper()
		list, err := a.runAssistantAction(assistantCall{name: "list_sessions"})
		if err != nil || !strings.Contains(list, `"State":"`+want+`"`) || strings.Contains(list, `"CanLink":true`) != link || strings.Contains(list, "private") {
			t.Fatal(want, list, err)
		}
	}
	check("connected", true)
	x.profile.Auth = "openssh"
	check("open", true)
	x.profile.Auth = "auto"
	x.term.link = nil
	check("connecting", false)
	x.term.ended = true
	check("ended", false)
	a.tabs = []*tab{{profile: &Profile{Protocol: "RDP"}, remote: &remoteTab{}}}
	check("connecting", false)
	a.tabs[0].remote.failure = "private details"
	check("ended", false)
}
