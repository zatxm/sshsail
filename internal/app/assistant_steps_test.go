package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestChatStepList(t *testing.T) {
	var steps chatSteps
	for range 37 {
		steps.record("session_name", nil)
	}
	steps.record("check_updates", nil)
	steps.record("close_session", assistantJobFailure("已取消，未关闭会话"))
	steps.record("read_note", errors.New("private failure"))
	if len(steps) != recentChatSteps || steps[0].Number != 11 || steps.next() != 41 {
		t.Fatalf("unexpected trace window: %+v", steps)
	}
	raw, err := json.Marshal(chatTurn{Role: "assistant", Content: "reply", Steps: steps})
	if err != nil || strings.Contains(string(raw), "private") {
		t.Fatal(string(raw), err)
	}
	var turn chatTurn
	if err := json.Unmarshal(raw, &turn); err != nil || !slices.Equal(turn.Steps, steps) {
		t.Fatal(err)
	}
	payload, err := json.Marshal(chatMessages([]chatTurn{turn}, aiProvider{}))
	if err != nil || strings.Contains(string(payload), "read_note") || strings.Contains(string(payload), "steps") {
		t.Fatal(string(payload), err)
	}
	a := &workspace{}
	doc := ui.View(ui.ScrollView(a.chatReply(turn)).Fill())
	h := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: 248, Height: 1400, Scale: 1}}
	v := doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	paint()
	toggle := func() {
		t.Helper()
		n := h.node("操作记录 · 40步")
		if n.ID == 0 {
			t.Fatal("missing activity toggle")
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		paint()
	}
	if h.node("仅显示最近30步").ID != 0 {
		t.Fatal("trace expanded initially")
	}
	toggle()
	for _, name := range []string{"仅显示最近30步", "第11步 · 会话名称", "第40步 · 读取笔记", "已完成", "已发起", "失败", "已取消"} {
		n := h.node(name)
		if n.Bounds.Empty() || n.Bounds.Max.X > h.Width {
			t.Fatalf("missing or clipped %q: %v", name, n.Bounds)
		}
	}
	toggle()
	if h.node("仅显示最近30步").ID != 0 {
		t.Fatal("trace still mounted after collapsing")
	}
}

func TestAssistantCloseSessionReview(t *testing.T) {
	for _, test := range []string{"close", "close-active", "dismiss", "cancel", "rename", "reorder", "new-chat"} {
		t.Run(test, func(t *testing.T) {
			a, press := assistantScriptFixture(t)
			a.uiTyping = true // No native IME is attached to the headless window.
			left := a.aiTarget
			right := chatTestTerminal(t, a, "lab")
			right.term.panel = ui.Column().Fill()
			if test != "close-active" {
				a.active = right // The linked tab need not be the visible one.
			}
			a.tabs = append(a.tabs, right)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			binding := chatBinding{cancel: cancel}
			binding.bind(assistantSession{left, "lab"})
			defer binding.release()
			c := assistantCall{name: "close_session", session: "1", sessions: map[string]assistantSession{"1": {left, "lab"}}}
			binding.beforeClose(c)
			d := a.startAssistantAction(ctx, c)
			checkAssistantReceipt(t, d, "", false)
			switch test {
			case "cancel":
				cancel()
			case "rename":
				left.customTitle = "changed"
			case "reorder":
				a.tabs[0], a.tabs[1] = a.tabs[1], a.tabs[0]
			case "new-chat":
				a.aiGeneration++
			}
			if test == "dismiss" {
				press("取消")
			} else {
				press("确认关闭")
			}
			if test == "close" || test == "close-active" {
				checkAssistantReceipt(t, d, "已关闭会话", false)
				if len(a.tabs) != 1 || a.tabs[0] != right || a.aiTarget != nil || left.term.ctx.Err() == nil || ctx.Err() != nil {
					t.Fatal("wrong tab closed or chat interrupted")
				}
			} else {
				checkAssistantReceipt(t, d, "未关闭会话", true)
				if len(a.tabs) != 2 || left.term.ctx.Err() != nil {
					t.Fatal("stale confirmation closed the session")
				}
			}
		})
	}
}

func TestChatPermissionRevocation(t *testing.T) {
	for _, tc := range []struct {
		name                string
		from, to            int
		override            *int
		general, mask, stop bool
	}{
		{"ask", allowAll, askEveryTime, nil, false, false, true},
		{"review", allowAll, autoReview, nil, false, false, true},
		{"override", askEveryTime, autoReview, new(allowAll), false, false, true},
		{"loosen", askEveryTime, allowAll, nil, false, false, false},
		{"general", allowAll, askEveryTime, nil, true, false, false},
		{"general-mask", autoReview, autoReview, nil, true, true, true},
		{"mask", autoReview, autoReview, nil, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a := &workspace{aiCancel: cancel, aiGeneralChat: tc.general, aiPermission: tc.override}
			a.cfg.AI = aiPrefs{Permission: tc.from, ShowSecrets: tc.mask}
			cfg := a.cfg
			cfg.AI.Permission = tc.to
			cfg.AI.ShowSecrets = false
			a.applyPreferences(cfg)
			if (ctx.Err() != nil) != tc.stop || a.aiPolicyStopped != tc.stop || a.chatPermission() != tc.to {
				t.Fatal("incorrect in-flight permissions")
			}
			if tc.stop {
				c := assistantCall{name: "open_toolbox"}
				_, err := c.execute(ctx, aiPrefs{Permission: allowAll}, nil, func(assistantCall) (string, error) { t.Fatal("ran under revoked permission"); return "", nil })
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
		})
	}
}
