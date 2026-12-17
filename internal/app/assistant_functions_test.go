package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestModelControlsApp(t *testing.T) {
	previous := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previous })
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.build()
	a.generalSettings()
	h := ui.NewDocumentTester(a.doc, 1080, 720)
	defer h.Close()
	const prompt = "帮我把主题改成黑色！"
	for _, test := range []struct{ kind, format, reply string }{
		{"OpenAI", "Chat Completions", `{"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"set_preferences","arguments":"{\"theme\":\"dark\"}"}}]}}]}`},
		{"OpenAI", "Responses", `{"output":[{"type":"function_call","name":"set_preferences","arguments":"{\"theme\":\"dream-blue\"}"}]}`},
		{"Anthropic", "", `{"content":[{"type":"tool_use","name":"set_preferences","input":{"theme":"midnight","command_completion":"on"}}]}`},
	} {
		t.Run(test.kind+test.format, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var body struct{ Tools []json.RawMessage }
				if json.Unmarshal(raw, &body) != nil || len(body.Tools) != len(assistantTools) || !strings.Contains(string(raw), prompt) || !strings.Contains(string(raw), "restart_app") || !strings.Contains(string(raw), "set_preferences") {
					t.Error("missing tools or user prompt")
				}
				io.WriteString(w, test.reply)
			}))
			defer srv.Close()
			p := aiProvider{Endpoint: srv.URL, Kind: test.kind, Format: test.format, Model: "demo"}
			req := func(ctx context.Context, turns []chatTurn, count *tokenUsage) (string, error) {
				return providerAnswer(ctx, p, "", turns, nil, count, true)
			}
			result, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: prompt}}, aiPrefs{Permission: allowAll}, req, nil, a.runAssistantAction, &tokenUsage{})
			if err != nil {
				t.Fatal(err)
			}
			want := "dark"
			if test.format == "Responses" {
				want = "dream-blue"
			} else if test.kind == "Anthropic" {
				want = "midnight"
			}
			saved, err := loadSettings()
			h.Step()
			if err != nil || saved.Theme != want || a.cfg.Theme != want || !strings.Contains(result, appThemes[themeIndex(want)].label) || h.Snapshot().RGBAAt(0, 0) != a.cfg.colorTheme().Sidebar {
				t.Fatalf("model preference not saved or rendered: %q %q %v", result, saved.Theme, err)
			}
			if test.kind == "Anthropic" && !saved.Terminal.Completion {
				t.Fatal("second setting was lost")
			}
		})
	}
}

func TestModelDecidesRestart(t *testing.T) {
	for _, tc := range []struct {
		reply             string
		level, asks, runs int
	}{
		{"不会重启", allowAll, 0, 0},
		{`{"sshsail_tool":"restart_app"}`, allowAll, 0, 1},
		{`{"sshsail_tool":"restart_app"}`, autoReview, 1, 0},
		{`{"sshsail_tool":"restart_app"}`, askEveryTime, 1, 0},
	} {
		calls, asks, runs := 0, 0, 0
		request := func(ctx context.Context, h []chatTurn, u *tokenUsage) (string, error) {
			calls++
			if h[len(h)-1].Content != "重启本应用" {
				t.Fatal("missing prompt")
			}
			return tc.reply, nil
		}
		confirm := func(assistantCall) error { asks++; return context.Canceled }
		run := func(c assistantCall) (string, error) {
			runs++
			if c.name != "restart_app" {
				t.Fatal(c)
			}
			return "ok", nil
		}
		_, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "重启本应用"}}, aiPrefs{Permission: tc.level}, request, confirm, run, &tokenUsage{})
		if calls != 1 || asks != tc.asks || runs != tc.runs || errors.Is(err, context.Canceled) != (tc.asks == 1) {
			t.Fatalf("requests %d confirmations %d restarts %d err %v", calls, asks, runs, err)
		}
	}
}

func TestAssistantHostResolution(t *testing.T) {
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.cfg.Hosts = []Profile{{Name: "huawei.SG.amd", Address: "192.0.2.10", Protocol: "SSH"}, {Name: "db", Address: "192.0.2.12", Protocol: "SSH"}}
	for _, name := range []string{"sg", "SG", "huawei.SG.amd", "192.0.2.10"} {
		if matches := a.cfg.assistantHostMatches(name); len(matches) != 1 || matches[0] != 0 {
			t.Fatal(name, matches)
		}
	}
	a.cfg.Hosts = append(a.cfg.Hosts, Profile{Name: "prod-sg", Address: "192.0.2.11", Protocol: "SSH"})
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 720, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	answer, err := a.runAssistantAction(assistantCall{name: "open_host", host: "sg"})
	v.Event(fego.Event{Kind: fego.Paint})
	if err != nil || len(a.tabs) != 0 || !strings.Contains(answer, "选择") || h.node("prod-sg").Bounds.Empty() || h.node("huawei.SG.amd").Bounds.Empty() {
		t.Fatal(answer, err)
	}
	a.doc.CloseDialog()
	if _, err := a.runAssistantAction(assistantCall{name: "delete_host", host: "sg"}); err == nil {
		t.Fatal("partial match accepted for deletion")
	}
	a.cfg.Hosts = append(a.cfg.Hosts, Profile{Name: "sg"})
	if hits := a.cfg.assistantHostMatches("sg"); len(hits) != 1 || hits[0] != 3 {
		t.Fatal("exact match must win", hits)
	}
}

func TestAssistantPreferenceBoundaries(t *testing.T) {
	for _, v := range []string{`{"sshsail_tool":"restart_app","host":"server"}`, `{"sshsail_tool":"set_preferences"}`, `{"sshsail_tool":"set_preferences","theme":"missing"}`, `{"sshsail_tool":"set_preferences","theme":"dark","permission":"allowAll"}`} {
		if _, err := parseAssistantCall(v); err == nil {
			t.Fatal("accepted", v)
		}
	}
	for k, p := range preferenceTools() {
		for id := range p.options {
			var s Settings
			p.write(&s, id)
			if p.read(s) != id {
				t.Fatal(k, id)
			}
		}
	}
}

func TestAppModeProviderSeparation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []chatTurn
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		msg := body.Messages[len(body.Messages)-1].Content
		switch msg {
		case "general":
			if len(body.Tools) != 0 {
				t.Error("tools registered for general chat")
			}
		case "fallback":
			if len(body.Tools) > 0 {
				http.Error(w, "tools not supported", 400)
				return
			}
			if !strings.Contains(body.Messages[0].Content, "sshsail_tool") {
				t.Error("missing fallback instructions")
			}
		case "native":
			if len(body.Tools) == 0 {
				t.Error("no tools")
			}
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"sshsail_tool\":\"restart_app\"}"}}]}`)
	}))
	defer srv.Close()
	p := aiProvider{Endpoint: srv.URL, Kind: "OpenAI", Model: "demo"}
	if _, err := requestAnswer(t.Context(), p, "", []chatTurn{{Role: "user", Content: "general"}}); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"fallback", "native"} {
		called := false
		request := func(ctx context.Context, h []chatTurn, u *tokenUsage) (string, error) {
			return providerAnswer(ctx, p, "", h, nil, u, true)
		}
		_, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: mode}}, aiPrefs{Permission: allowAll}, request, nil, func(c assistantCall) (string, error) { called = true; return "ok", nil }, &tokenUsage{})
		if called != (mode == "fallback") || (err != nil) != (mode == "native") {
			t.Fatal(mode, called, err)
		}
	}
}
