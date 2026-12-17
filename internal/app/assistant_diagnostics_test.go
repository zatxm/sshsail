package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Drive the same loop with scripted, single-tool text replies.
func runAppChat(ctx context.Context, question []chatTurn, prefs aiPrefs, request func(context.Context, []chatTurn, *tokenUsage) (string, error), consent func(assistantCall) error, run func(assistantCall) (string, error), usage *tokenUsage) (string, error) {
	return (&chatBinding{}).runAppChat(ctx, question, prefs, func(ctx context.Context, h []chatTurn, r *appChatRound) (string, error) {
		return request(ctx, h, &r.usage)
	}, consent, run, usage)
}

func TestAssistantDiagnosticRounds(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Messages []chatTurn }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || r.URL.Path != "/chat/completions" || len(payload.Messages) == 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		prompt := payload.Messages[len(payload.Messages)-1].Content
		message := map[string]any{"role": "assistant", "content": "80 by 24"}
		tool := ""
		switch {
		case !strings.Contains(prompt, `"terminal_size":"80x24"`):
			tool = "terminal_size"
		case !strings.Contains(prompt, `"terminal_output":"allowed text"`):
			tool = "terminal_output"
		}
		if tool != "" {
			message["content"] = nil
			message["tool_calls"] = []any{map[string]any{"type": "function", "function": modelFunction{tool, "{}"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message}}, "usage": map[string]int{"prompt_tokens": 3, "completion_tokens": 1}})
	}))
	defer api.Close()
	req := aiProvider{Endpoint: api.URL, Kind: "OpenAI", Model: "test"}.appRequest("")
	turns := []chatTurn{{Role: "user", Content: "Check display"}}
	var confirms, reads []string
	consent := func(c assistantCall) error { confirms = append(confirms, c.title("")); return nil }
	read := func(c assistantCall) (string, error) {
		s := c.name
		reads = append(reads, s)
		if s == "terminal_size" {
			return "80x24", nil
		}
		return "allowed text", nil
	}
	var u tokenUsage
	got, err := (&chatBinding{}).runAppChat(context.Background(), turns, aiPrefs{Permission: autoReview, MaxSteps: new(2)}, req, consent, read, &u)
	if err != nil || got != "80 by 24" || len(confirms) != 1 || confirms[0] != "终端可见文本" || len(reads) != 2 || u.Input != 9 || u.Output != 3 || turns[0].Content != "Check display" {
		t.Fatalf("answer %q, err %v, confirmations %v, reads %v, tokens %v", got, err, confirms, reads, u)
	}
	confirms = nil
	reads = nil
	_, err = (&chatBinding{}).runAppChat(context.Background(), turns, aiPrefs{Permission: autoReview, MaxSteps: new(1)}, req, consent, read, &u)
	if err == nil || len(reads) != 1 || len(confirms) != 0 {
		t.Fatalf("tool budget: reads %v, confirmations %v, err %v", reads, confirms, err)
	}
}

func TestAssistantDiagnosticConsent(t *testing.T) {
	for _, test := range []struct {
		tool string
		risk int
		ask  bool
	}{
		{"uptime", 0, true}, {"uptime", 1, false}, {"disk_free", 1, false}, {"disk_free", 2, false}, {"terminal_output", 1, true}, {"terminal_output", 2, false}, {"unknown", 2, false},
	} {
		t.Run(test.tool, func(t *testing.T) {
			calls, asked, reads := 0, false, 0
			req := func(context.Context, []chatTurn, *tokenUsage) (string, error) {
				calls++
				if calls == 1 {
					return `{"sshsail_tool":"` + test.tool + `"}`, nil
				}
				return "ok", nil
			}
			_, err := runAppChat(context.Background(), []chatTurn{{Role: "user", Content: "test"}}, aiPrefs{Permission: test.risk}, req, func(assistantCall) error { asked = true; return context.Canceled }, func(assistantCall) (string, error) { reads++; return "sample", nil }, &tokenUsage{})
			if asked != test.ask || test.ask && !errors.Is(err, context.Canceled) || (test.ask || test.tool == "unknown") && reads != 0 || !test.ask && test.tool != "unknown" && (err != nil || reads != 1) || test.tool == "unknown" && err == nil {
				t.Fatalf("ask %v, reads %d, err %v", asked, reads, err)
			}
		})
	}
}

func TestAppToolLimitsAndPermissions(t *testing.T) {
	var prefs aiPrefs
	if err := json.Unmarshal([]byte(`{"AutoRisk":2}`), &prefs); err != nil || prefs.permission() != askEveryTime || prefs.stepLimit() != 30 || prefs.attachmentLimit() != 2 {
		t.Fatal("unsafe defaults", prefs)
	}
	prefs.Permission = autoReview
	prefs.MaxSteps = new(0)
	raw, err := json.Marshal(prefs)
	if err != nil {
		t.Fatal(err)
	}
	var saved aiPrefs
	if err = json.Unmarshal(raw, &saved); err != nil || saved.stepLimit() != 0 {
		t.Fatal("zero limit lost", string(raw))
	}
	calls := 0
	request := func(ctx context.Context, turns []chatTurn, u *tokenUsage) (string, error) {
		if turns[0].Role != "system" || !strings.Contains(turns[0].Content, "SshSail") {
			t.Fatal("missing App instructions")
		}
		if calls == 35 {
			return "done", nil
		}
		return `{"sshsail_tool":"uptime"}`, nil
	}
	consent := func(c assistantCall) error { t.Fatal("unexpected confirmation"); return nil }
	run := func(c assistantCall) (string, error) { calls++; return "up", nil }
	answer, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "check"}}, saved, request, consent, run, &tokenUsage{})
	if err != nil || calls != 35 || answer != "done" {
		t.Fatal(answer, calls, err)
	}
	for _, input := range []string{`{"sshsail_tool":"open_host"}`, `{"sshsail_tool":"open_host","host":"x","command":"other"}`, `{"sshsail_tool":"shell"}`, `{"sshsail_tool":"new_host","host":"x"}`} {
		if _, err := parseAssistantCall(input); err == nil {
			t.Fatal("accepted unsupported request", input)
		}
	}
}

func TestAppHostActions(t *testing.T) {
	a := &workspace{ctx: t.Context()}
	a.cfg.Hosts = []Profile{{Name: "测试机", Protocol: "SSH", Address: "example.org", Port: 22, Secret: "private-reference"}}
	call, err := parseAssistantCall(`{"sshsail_tool":"open_host","host":"测试机"}`)
	if err != nil {
		t.Fatal(err)
	}
	run := func(c assistantCall) (string, error) { t.Fatal("denied tool ran"); return "", nil }
	_, err = call.execute(t.Context(), aiPrefs{Permission: autoReview}, func(c assistantCall) error { return context.Canceled }, run)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := a.runAssistantAction(assistantCall{name: "delete_host", host: "测试"}); err == nil {
		t.Fatal("partial name matched")
	}
	list, err := a.runAssistantAction(assistantCall{name: "list_hosts"})
	if err != nil || !strings.Contains(list, "测试机") || strings.Contains(list, "private-reference") || strings.Contains(list, "example.org") {
		t.Fatal("host list included private details or omitted the name")
	}
	rounds := 0
	request := func(ctx context.Context, turns []chatTurn, u *tokenUsage) (string, error) {
		rounds++
		return `{"sshsail_tool":"open_host","host":"测试机"}`, nil
	}
	answer, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "连接测试机"}}, aiPrefs{Permission: allowAll}, request, nil, func(c assistantCall) (string, error) {
		if c.name != call.name || c.host != call.host {
			t.Fatal(c)
		}
		return "connecting", nil
	}, &tokenUsage{})
	if err != nil || answer != "connecting" || rounds != 1 {
		t.Fatal("action repeated", rounds, err)
	}
}

func TestChatEffortRequests(t *testing.T) {
	for _, tc := range []struct{ kind, format, field string }{
		{"OpenAI", "Chat Completions", "reasoning_effort"},
		{"OpenAI", "Responses", "reasoning"},
		{"Anthropic", "", "output_config"},
	} {
		t.Run(tc.kind+tc.format, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if !strings.Contains(string(body[tc.field]), "high") {
					t.Error("missing effort", tc.field)
				}
				if tc.kind == "Anthropic" && (body["system"] == nil || strings.Contains(string(body["messages"]), "system")) {
					t.Error("system message in wrong field")
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"output":[{"content":[{"type":"output_text","text":"ok"}]}],"content":[{"type":"text","text":"ok"}]}`))
			}))
			defer srv.Close()
			p := aiProvider{Endpoint: srv.URL, Kind: tc.kind, Format: tc.format, Model: "model", Efforts: map[string]string{"model": "high"}}
			got, err := requestAnswer(t.Context(), p, "", []chatTurn{{Role: "system", Content: appInstructions}, {Role: "user", Content: "question"}})
			if err != nil || got != "ok" {
				t.Fatal(got, err)
			}
		})
	}
}
