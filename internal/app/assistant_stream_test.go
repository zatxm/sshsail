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
	"time"
)

func TestChatStreamInterruption(t *testing.T) {
	const first = `data: {"choices":[{"delta":{"content":"开头"}}]}` + "\n\n"
	for _, tc := range []struct {
		name, tail, want string
		err              error
	}{
		{"disconnect", "", "开头", errStreamInterrupted},
		{"malformed", `data: {"choices":[`, "开头", nil},
		{"error", `data: {"error":{"message":"private"}}`, "开头", errStreamInterrupted},
		{"length", `data: {"choices":[{"delta":{"content":"文字"},"finish_reason":"length"}]}`, "开头文字", errOutputLimit},
		{"filtered", `data: {"choices":[{"delta":{},"finish_reason":"content_filter"}]}`, "开头", errFiltered},
		{"responses", `data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`, "开头", errOutputLimit},
		{"anthropic", `data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, "开头", errOutputLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := streamedAnswer(strings.NewReader(first+tc.tail+"\n\n"), nil, nil)
			var syntax *json.SyntaxError
			if got != tc.want || err == nil || strings.Contains(aiFailureMessage(err), "private") ||
				(tc.err == nil && !errors.As(err, &syntax)) || (tc.err != nil && !errors.Is(err, tc.err)) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestChatStreamStopsAtFinalEvent(t *testing.T) {
	for _, tc := range []struct{ name, events string }{
		{"chat", `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}

data: {"usage":{"completion_tokens":2}}

data: [DONE]`},
		{"responses", `data: {"type":"response.output_text.delta","delta":"ok"}

data: {"type":"response.completed","response":{"usage":{"output_tokens":2}}}`},
		{"anthropic", `data: {"type":"content_block_delta","delta":{"text":"ok"}}

data: {"type":"message_delta","usage":{"output_tokens":2},"delta":{"stop_reason":"end_turn"}}

data: {"type":"message_stop"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.events+"\n\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var usage tokenUsage
			p := aiProvider{Kind: "OpenAI", Model: "demo", Endpoint: server.URL}
			got, err := answerProgress(ctx, p, "", []chatTurn{{Role: "user", Content: "test"}}, func(string) {}, &usage)
			if err != nil || got != "ok" || usage.Output != 2 || ctx.Err() != nil {
				t.Fatal(got, err, usage)
			}
		})
	}
}

func TestAssistantIncompleteToolsNeverRun(t *testing.T) {
	for _, tc := range []struct{ kind, format, raw string }{
		{"OpenAI", "Chat Completions", `{"choices":[{"finish_reason":"length","message":{"tool_calls":[{"function":{"name":"restart_app","arguments":"{}"}}]}}]}`},
		{"OpenAI", "Responses", `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"function_call","name":"restart_app","arguments":"{}"}]}`},
		{"Anthropic", "", `{"stop_reason":"max_tokens","content":[{"type":"tool_use","name":"restart_app","input":{}}]}`},
	} {
		t.Run(tc.kind+tc.format, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.raw) }))
			defer srv.Close()
			p := aiProvider{Kind: tc.kind, Format: tc.format, Endpoint: srv.URL, Model: "test"}
			var round appChatRound
			text, err := p.appRequest("")(t.Context(), []chatTurn{{Role: "user", Content: "test"}}, &round)
			if !errors.Is(err, errOutputLimit) || len(round.calls) != 0 || text != "" {
				t.Fatal(text, err, len(round.calls))
			}
		})
	}
}
