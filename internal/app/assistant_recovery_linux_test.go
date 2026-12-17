package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

// Exercise real Fego Post dispatch with no visible window, provider key or disk history.
func TestChatDesktopRecovery(t *testing.T) {
	if os.Getenv("SSHSAIL_TEST_DESKTOP") != "1" {
		t.Skip("requires a desktop event loop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous := runningDataDir
	runningDataDir = t.TempDir()
	defer func() { runningDataDir = previous }()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch requests.Add(1) {
		case 1:
			http.Error(w, "private provider error", 401)
		case 2:
			if !strings.Contains(string(body), "reference contents") || !strings.Contains(string(body), "second-model") {
				t.Error("lost reference or model")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"first part"},"finish_reason":"length"}]}`+"\n\n")
		case 3:
			if !strings.Contains(string(body), "first part") || strings.Contains(string(body), "reference contents") || strings.Contains(string(body), errOutputLimit.Error()) {
				t.Error("wrong continuation context")
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"second part"}}]}`)
		case 4:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"keep this"}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-ctx.Done():
			case <-r.Context().Done():
			}
		case 5, 6, 7:
			payload := string(body)
			if strings.Contains(payload, "keep this") || strings.Contains(payload, "first part") || strings.Contains(payload, "private-pixels") {
				t.Error("old history disclosed across a context boundary")
			}
			if !strings.Contains(payload, "new subject") || requests.Load() == 7 && !strings.Contains(payload, "follow up") {
				t.Error("missing expected conversation")
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	defer cancel()
	loop := fego.NewAppWithOptions(fego.AppOptions{KeepAlive: true})
	a := &workspace{ctx: ctx, w: &fego.Window{}, app: loop, aiGeneralChat: true}
	a.cfg.Providers = []aiProvider{{Name: "Demo", Kind: "OpenAI", ID: "demo", Endpoint: srv.URL, Model: "demo", Models: []string{"demo", "second-model"}}}
	a.cfg.AI.KeepHistory = new(false)
	a.build()
	a.aiReferences = []chatReference{{label: "@note:test", body: "reference contents"}}
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 860, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	frame := func() {
		for range 3 {
			view.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
	}
	act := func(label, action, value string) {
		n := h.node(label)
		if n.ID == 0 || n.Disabled {
			t.Errorf("control unavailable: %s", label)
			loop.Quit()
			return
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	step := 0
	var tick func()
	tick = func() {
		if ctx.Err() != nil {
			t.Errorf("timeout at %d", step)
			loop.Quit()
			return
		}
		frame()
		if step == 4 && h.node("keep this").ID != 0 {
			act("停止", "press", "")
			step++
		} else if a.aiCancel == nil {
			switch step {
			case 0:
				act("问题", "setValue", "first question")
				act("发送", "press", "")
				act("问题", "setValue", "another draft")
			case 1:
				a.aiModel = "second-model"
				a.showChat()
				frame()
				if a.aiRetry == nil || len(a.aiChat) != 0 || h.node("问题").Value != "another draft" || !h.node("重新编辑").Disabled {
					t.Error("retry would overwrite draft")
				}
				act("问题", "setValue", "")
				act("重新编辑", "press", "")
				if a.aiDraft != "first question" || len(a.aiReferences) != 1 || a.aiRetry != nil {
					t.Error("failed to restore draft")
				}
				act("发送", "press", "")
			case 2:
				if len(a.aiChat) != 2 || !a.aiChat[1].Failed || a.aiChat[1].Content != "first part" || a.aiChat[1].Notice != errOutputLimit.Error() {
					t.Error("partial answer and error not separated")
				}
				act("继续生成", "press", "")
			case 3:
				if len(a.aiChat) != 4 || a.aiChat[3].Content != "second part" || h.node("继续生成").ID != 0 {
					t.Error("wrong continuation result")
				}
				act("问题", "setValue", "cancel test")
				act("发送", "press", "")
			case 4:
				t.Error("stream stopped before cancellation")
				loop.Quit()
				return
			case 5:
				if len(a.aiChat) != 6 || a.aiChat[5].Content != "keep this" || a.aiChat[5].Failed || !a.aiChat[5].Interrupted || requests.Load() != 4 {
					t.Error("cancel did not preserve text")
				}
				a.aiChat[0].Images = []chatImage{{Name: "hidden.png", MIME: "image/png", Base64: "private-pixels"}}
				a.cfg.Providers = append(a.cfg.Providers, aiProvider{ID: "other", Name: "Other", Kind: "OpenAI", Endpoint: srv.URL, Model: "demo"})
				a.aiProviderID = "other"
				a.showChat()
				frame()
				n := h.node("附带之前的对话和图片")
				view.Event(fego.Event{Kind: fego.Scroll, X: 880, Y: 300, DY: 2000})
				frame()
				resume := h.node("继续生成")
				if n.ID == 0 || n.Checked || resume.ID == 0 || !resume.Disabled {
					t.Errorf("sharing control %d checked=%v, resume %+v", n.ID, n.Checked, resume)
				}
				act("问题", "setValue", "new subject")
				act("发送", "press", "")
			case 6:
				if len(a.aiChat) != 8 || !a.aiChat[6].ContextStart || h.node("附带之前的对话和图片").ID != 0 {
					t.Error("invalid context boundary")
				}
				act("问题", "setValue", "follow up")
				act("发送", "press", "")
			case 7:
				a.aiProviderID = "demo"
				a.showChat()
				frame()
				act("附带之前的对话和图片", "press", "")
				act("问题", "setValue", "explicit sharing")
				act("发送", "press", "")
			case 8:
				if len(a.aiChat) != 12 || a.aiChat[10].ContextStart || requests.Load() != 7 {
					t.Error("sharing did not preserve context")
				}
				loop.Quit()
				return
			}
			step++
		}
		time.AfterFunc(15*time.Millisecond, func() { loop.Post(tick) })
	}
	loop.WhenReady(tick)
	if err := loop.Run(); err != nil {
		t.Fatal(err)
	}
}
