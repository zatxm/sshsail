package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestAssistantEndpointErrors(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing authorization")
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"demo"}]}`)
		case "/v1/responses":
			http.Error(w, "private upstream error", http.StatusUnauthorized)
		case "/v1/chat/completions":
			http.Error(w, "private upstream error", http.StatusTooManyRequests)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p := aiProvider{Kind: "OpenAI", Endpoint: server.URL + "/v1", Model: "demo", Format: "Responses"}
	models, err := fetchModelList(t.Context(), p, "fixture")
	if err != nil || len(models) != 1 || models[0] != "demo" {
		t.Fatal(models, err)
	}
	for _, tc := range []struct{ format, want string }{{"Responses", "Responses认证失败"}, {"Chat Completions", "请求受限"}} {
		p.Format = tc.format
		for _, tools := range []*[]assistantCall{nil, new([]assistantCall)} {
			_, err := providerAnswer(t.Context(), p, "fixture", []chatTurn{{Role: "user", Content: "hello"}}, nil, nil, tools)
			if err == nil || !strings.Contains(aiFailureMessage(err), tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
		}
	}
	if requests.Load() != 5 {
		t.Fatal("unexpected automatic retry", requests.Load())
	}
}

func TestChatDraftClearedOnSubmit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, mode := range []string{"App", "General"} {
		t.Run(mode, func(t *testing.T) {
			body := make(chan string, 1)
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				body <- string(raw)
				<-release
				w.WriteHeader(401)
			}))
			defer server.Close()
			defer close(release)
			a := &workspace{ctx: t.Context(), w: &fego.Window{}, aiGeneralChat: mode == "General"}
			a.cfg.Providers = []aiProvider{{Name: "Example", ID: "demo", Kind: "OpenAI", Model: "demo", Endpoint: server.URL}}
			a.cfg.AI.KeepHistory = new(false)
			a.build()
			a.app = &fego.Application{}
			a.aiReferences = []chatReference{{label: "@note:demo", body: "fixture note"}}
			a.showChat()
			h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 740, Height: 640, Scale: 1}}
			v := a.doc.Mount(h)
			defer v.Close()
			frame := func() {
				for range 3 {
					v.Event(fego.Event{Kind: fego.Paint})
					a.layoutAssistant()
				}
			}
			act := func(label, action, value string) {
				t.Helper()
				n := h.node(label)
				if n.ID == 0 {
					t.Fatal("missing control", label)
				}
				v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
				frame()
			}
			frame()
			act("问题", "setValue", "first question")
			act("发送", "press", "")
			if a.aiCancel == nil || h.node("问题").Value != "" || a.aiDraft != "" || len(a.aiReferences) != 0 {
				t.Fatal("submitted draft still present")
			}
			defer a.aiCancel()
			act("问题", "setValue", "next draft")
			if a.aiDraft != "next draft" {
				t.Fatal("cannot prepare next draft")
			}
			select {
			case raw := <-body:
				if !strings.Contains(raw, "first question") || !strings.Contains(raw, "fixture note") || strings.Contains(raw, "next draft") {
					t.Fatal("incorrect submitted draft")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("missing request")
			}
		})
	}
}

func TestChatFailurePresentation(t *testing.T) {
	a := &workspace{}
	msg, stopped := a.chatFailure(&appStepError{2, "", errors.New("private network data")})
	if stopped || strings.Contains(msg, "private") || !strings.Contains(msg, "第2步后停止") {
		t.Fatal(msg)
	}
	for _, err := range []error{context.Canceled, assistantJobFailure("已取消，未连接主机")} {
		if _, stopped := a.chatFailure(&appStepError{2, "open_host", err}); !stopped {
			t.Fatal(err)
		}
	}
	for _, failed := range []bool{false, true} {
		raw, _ := json.Marshal(chatTurn{Role: "assistant", Content: "success\n\nFailure", Failed: failed})
		var turn chatTurn
		if err := json.Unmarshal(raw, &turn); err != nil || turn.Failed != failed {
			t.Fatal(err)
		}
		h := ui.NewDocumentTester(ui.View(a.chatReply(turn)), 320, 120)
		defer h.Close()
		h.Step()
		img := h.Snapshot()
		red := false
		for y := range img.Rect.Dy() {
			for x := range img.Rect.Dx() {
				c := img.RGBAAt(x, y)
				if int(c.R)-int(c.G) > 80 && int(c.R)-int(c.B) > 60 {
					if y < 14 {
						t.Fatal("success was rendered as an error")
					}
					red = true
				}
			}
		}
		if red != failed {
			t.Fatal("incorrect error color", failed)
		}
	}
}

func TestChatDiagnosticLog(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	provider := aiProvider{Kind: "OpenAI", Name: "private", Model: "private", Endpoint: "https://gateway.invalid/private", KeyRef: "private"}
	err := &url.Error{Op: "POST", URL: provider.Endpoint, Err: fmt.Errorf("%w (Client.Timeout or context cancellation while reading body)", context.DeadlineExceeded)}
	if msg, stopped := (&workspace{}).chatFailure(err); stopped || msg != "回复超时，请稍后重试" {
		t.Fatal(msg)
	}
	logAIFailure("general", provider, 2*time.Minute, err)
	logAIFailure("general", provider, time.Second, context.Canceled)
	logAIFailure("app", provider, time.Second, &appStepError{2, "", &providerHTTPError{"/chat/completions", 401}})
	logAIFailure("models", provider, time.Second, errors.New("private gateway echo"))
	items := logs.All()
	if len(items) != 3 {
		t.Fatal("unexpected log count", len(items))
	}
	for _, item := range items {
		if strings.Contains(fmt.Sprint(item.ContextMap()), "private") {
			t.Fatal("sensitive data in AI log")
		}
	}
	first := items[0].ContextMap()
	if first["route"] != "/chat/completions" || first["elapsed_ms"] != int64(120000) || first["error"] != "context deadline exceeded while reading body" {
		t.Fatal(first)
	}
	second := items[1].ContextMap()
	if second["step"] != int64(2) || second["status"] != int64(401) {
		t.Fatal(second)
	}
	if msg := aiFailureMessage(errors.New("private network error")); strings.Contains(msg, "private") {
		t.Fatal(msg)
	}
}
