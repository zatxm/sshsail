package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func chatTestTerminal(t *testing.T, a *workspace, label string) *tab {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	tab := &tab{title: "sensitive shell title", customTitle: label}
	tab.term = &terminalTab{a: a, tab: tab, ctx: ctx, cancel: cancel, link: &assistantTestLink{}, screen: term.New(80, 24, 0)}
	return tab
}

func TestChatTerminalDialog(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1060, Height: 740, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatal("missing control", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		paint()
	}
	left, right := chatTestTerminal(t, a, "same"), chatTestTerminal(t, a, "same")
	ended := chatTestTerminal(t, a, "ended")
	ended.term.ended = true
	a.tabs = []*tab{left, ended, {title: "settings"}, right}
	a.active = right
	var selected assistantSession
	open := func(ctx context.Context) {
		t.Helper()
		d, err := a.chatTerminalDialog(ctx, a.aiGeneration, assistantCall{name: "terminal_output"}, "TestProvider", func(ref assistantSession) { selected = ref })
		if err != nil {
			t.Fatal(err)
		}
		a.showDialog(d, nil)
		paint()
	}
	open(t.Context())
	if n := h.node("选择连接"); n.Value != "4 · same" {
		t.Fatal("wrong default", n.Value)
	}
	act("取消", "press", "")
	if selected.tab != nil || a.aiTarget != nil || a.currentDialog() != nil {
		t.Fatal("cancellation linked a terminal")
	}
	open(t.Context())
	right.term.ended = true
	act("关联并继续", "press", "")
	if selected.tab != nil || a.aiTarget != nil || a.currentDialog() == nil {
		t.Fatal("closed target was accepted or silently replaced")
	}
	act("选择连接", "select", "0")
	act("关联并继续", "press", "")
	if selected.tab != left || a.aiTarget != left || a.active != right || a.currentDialog() != nil {
		t.Fatal("incorrect link or changed the visible tab")
	}
	a.linkChatTerminal(nil)
	selected = assistantSession{}
	ctx, cancel := context.WithCancel(t.Context())
	open(ctx)
	cancel()
	act("关联并继续", "press", "")
	if a.aiTarget != nil || selected.tab != nil || a.currentDialog() != nil {
		t.Fatal("linked after cancellation")
	}
	left.term.cancel()
	if _, err := a.chatTerminalDialog(t.Context(), a.aiGeneration, assistantCall{name: "terminal_output"}, "TestProvider", nil); err == nil {
		t.Fatal("offered disconnected sessions")
	}
}

func TestAssistantLinkAndQuery(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	left, right := chatTestTerminal(t, a, "lab"), chatTestTerminal(t, a, "stage")
	a.tabs = []*tab{left, right}
	a.active, a.aiTarget = left, left
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	binding := chatBinding{cancel: cancel}
	binding.bind(assistantSession{left, "lab"})
	defer binding.release()
	steps := []string{
		`{"sshsail_tool":"list_sessions"}`,
		`{"sshsail_tool":"terminal_size"}`,
		`{"sshsail_tool":"select_chat_session","session":"2","more":true}`,
		`{"sshsail_tool":"terminal_size"}`,
		"done",
	}
	i := 0
	request := func(_ context.Context, h []chatTurn, _ *tokenUsage) (string, error) {
		msg := h[len(h)-1].Content
		if i >= len(steps) {
			t.Fatal("extra request")
		}
		if i == 2 && !strings.Contains(msg, "old-size") {
			t.Fatal(msg)
		}
		if i >= 3 && (strings.Contains(msg, "old-size") || strings.Contains(msg, "list_sessions")) {
			t.Fatal("stale data", msg)
		}
		if i == 4 && !strings.Contains(msg, "new-size") {
			t.Fatal(msg)
		}
		i++
		return steps[i-1], nil
	}
	execute := func(c assistantCall) (string, error) {
		if c.name == "terminal_size" {
			if binding.tab != a.aiTarget {
				t.Fatal("binding diverged from selection")
			}
			if binding.tab == left {
				return "old-size", nil
			}
			left.term.cancel()
			return "new-size", nil
		}
		result, err := a.runAssistantAction(c)
		if err == nil {
			binding.applied(c)
		}
		return result, err
	}
	answer, err := runAppChat(ctx, []chatTurn{{Role: "user", Content: "link stage and check size"}}, aiPrefs{Permission: allowAll}, request, nil, execute, &tokenUsage{})
	if err != nil || !strings.Contains(answer, "stage") || !strings.Contains(answer, "done") || ctx.Err() != nil || a.active != left || binding.tab != right {
		t.Fatal(answer, err)
	}
	right.term.cancel()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("closing linked terminal did not stop request")
	}
	if _, err := execute(assistantCall{name: "unlink_chat_session"}); err != nil || binding.tab != nil || a.aiTarget != nil || len(a.tabs) != 2 {
		t.Fatal("failed to unlink", err)
	}
}

func TestAssistantRejectSessionLink(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	target := chatTestTerminal(t, a, "test")
	a.tabs = []*tab{target}
	round := 0
	req := func(_ context.Context, _ []chatTurn, _ *tokenUsage) (string, error) {
		round++
		if round == 1 {
			return `{"sshsail_tool":"list_sessions"}`, nil
		}
		return `{"sshsail_tool":"select_chat_session","session":"1","more":true}`, nil
	}
	confirm := func(c assistantCall) error {
		if c.name == "select_chat_session" {
			return context.Canceled
		}
		return nil
	}
	_, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "link"}}, aiPrefs{Permission: autoReview}, req, confirm, a.runAssistantAction, &tokenUsage{})
	if !errors.Is(err, context.Canceled) || round != 2 || a.aiTarget != nil {
		t.Fatal(err)
	}
}
