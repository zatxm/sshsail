package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAssistantDiagnosticRounds(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Messages []chatTurn }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || r.URL.Path != "/chat/completions" || len(payload.Messages) == 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		prompt := payload.Messages[len(payload.Messages)-1].Content
		reply := "80 by 24"
		switch {
		case !strings.Contains(prompt, `"terminal_size":"80x24"`):
			reply = `{"sshsail_tool":"terminal_size"}`
		case !strings.Contains(prompt, `"terminal_output":"allowed text"`):
			reply = `{"sshsail_tool":"terminal_output"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": chatTurn{Role: "assistant", Content: reply}}}, "usage": map[string]int{"prompt_tokens": 3, "completion_tokens": 1}})
	}))
	defer api.Close()
	req := func(ctx context.Context, h []chatTurn, use *tokenUsage) (string, error) {
		return answerProgress(ctx, aiProvider{Endpoint: api.URL, Kind: "OpenAI", Model: "test"}, "", h, nil, use)
	}
	turns := []chatTurn{{Role: "user", Content: "Check display"}}
	var confirms, reads []string
	consent := func(s string) error { confirms = append(confirms, s); return nil }
	read := func(s string) (string, error) {
		reads = append(reads, s)
		if s == "terminal_size" {
			return "80x24", nil
		}
		return "allowed text", nil
	}
	var u tokenUsage
	got, err := diagnoseSession(context.Background(), turns, aiPrefs{AutoRisk: 2, MaxSteps: 2}, req, consent, read, &u)
	if err != nil || got != "80 by 24" || len(confirms) != 1 || confirms[0] != "终端可见文本" || len(reads) != 2 || u.Input != 9 || u.Output != 3 || turns[0].Content != "Check display" {
		t.Fatalf("answer %q, err %v, confirmations %v, reads %v, tokens %v", got, err, confirms, reads, u)
	}
	confirms = nil
	reads = nil
	_, err = diagnoseSession(context.Background(), turns, aiPrefs{MaxSteps: 1}, req, consent, read, &u)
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
		{"uptime", 0, true}, {"uptime", 1, false}, {"disk_free", 1, true}, {"disk_free", 2, false}, {"terminal_output", 2, true}, {"unknown", 2, false},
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
			_, err := diagnoseSession(context.Background(), []chatTurn{{Role: "user", Content: "test"}}, aiPrefs{AutoRisk: test.risk}, req, func(string) error { asked = true; return context.Canceled }, func(string) (string, error) { reads++; return "sample", nil }, &tokenUsage{})
			if asked != test.ask || test.ask && !errors.Is(err, context.Canceled) || (test.ask || test.tool == "unknown") && reads != 0 || !test.ask && test.tool != "unknown" && (err != nil || reads != 1) || test.tool == "unknown" && err == nil {
				t.Fatalf("ask %v, reads %d, err %v", asked, reads, err)
			}
		})
	}
}
