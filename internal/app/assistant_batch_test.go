package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAssistantNativeQueries(t *testing.T) {
	for _, tc := range []struct{ kind, format, batch, answer string }{
		{"OpenAI", "Chat Completions", `"choices":[{"message":{"tool_calls":[{"function":{"name":"terminal_size","arguments":"{}"}},{"function":{"name":"terminal_output","arguments":"{}"}}]}}]`, `"choices":[{"message":{"content":"done"}}]`},
		{"OpenAI", "Responses", `"output":[{"type":"function_call","name":"terminal_size","arguments":"{}"},{"type":"function_call","name":"terminal_output","arguments":"{}"}]`, `"output":[{"content":[{"type":"output_text","text":"done"}]}]`},
		{"Anthropic", "", `"content":[{"type":"tool_use","name":"terminal_size","input":{}},{"type":"tool_use","name":"terminal_output","input":{}}]`, `"content":[{"type":"text","text":"done"}]`},
	} {
		t.Run(tc.kind+tc.format, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				reply := tc.batch
				switch requests.Add(1) {
				case 1:
				case 2:
					for _, want := range []string{"fixture-size", "fixture-screen", "Tool budget exhausted"} {
						if !strings.Contains(string(data), want) {
							t.Errorf("missing %s", want)
						}
					}
					reply = tc.answer
				default:
					t.Error("unexpected request")
					w.WriteHeader(400)
					return
				}
				io.WriteString(w, `{"usage":{"input_tokens":5,"output_tokens":2},`+reply+"}")
			}))
			defer srv.Close()
			p := aiProvider{Kind: tc.kind, Format: tc.format, Model: "demo", Endpoint: srv.URL}
			var events []string
			approve := func(c assistantCall) error { events = append(events, "confirm "+c.name); return nil }
			run := func(c assistantCall) (string, error) {
				events = append(events, c.name)
				if c.name == "terminal_size" {
					return "fixture-size", nil
				}
				return "fixture-screen", nil
			}
			var usage tokenUsage
			got, err := (&chatBinding{}).runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "check display"}}, aiPrefs{Permission: autoReview, MaxSteps: new(2)}, p.appRequest(""), approve, run, &usage)
			if err != nil || got != "done" || requests.Load() != 2 || usage != (tokenUsage{Input: 10, Output: 4}) || !slices.Equal(events, []string{"terminal_size", "confirm terminal_output", "terminal_output"}) {
				t.Fatal(got, err, events, usage, requests.Load())
			}
		})
	}
}

func TestAssistantRejectsUnsafeBatch(t *testing.T) {
	first := `{"type":"tool_use","name":"terminal_size","input":{}}`
	for _, other := range []string{
		first,
		`{"type":"tool_use","name":"restart_app","input":{}}`,
		`{"type":"tool_use","name":"not_registered","input":{}}`,
		`{"type":"tool_use","name":"pwd","input":null}`,
		`{"type":"tool_use","name":"pwd","input":{"sshsail_tool":"restart_app"}}`,
		`{"type":"tool_use","name":"read_note","input":{}}`,
		strings.Repeat(first+",", 7) + first,
	} {
		var reply modelReply
		if err := json.Unmarshal([]byte(`{"content":[`+first+","+other+"]}"), &reply); err != nil {
			t.Fatal(err)
		}
		if calls, err := reply.toolRequests("/messages"); err == nil || len(calls) != 0 {
			t.Fatal("accepted batch", other)
		}
	}
	var mixed modelReply
	if err := json.Unmarshal([]byte(`{"output":[{"type":"function_call","name":"terminal_size","arguments":"{}"}],"content":[`+first+"]}"), &mixed); err != nil {
		t.Fatal(err)
	}
	if _, err := mixed.toolRequests("/responses"); err == nil {
		t.Fatal("accepted mixed protocols")
	}
}

func TestAssistantQueryStop(t *testing.T) {
	for _, reason := range []string{"budget", "cancel", "denied", "failure"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var picks, approvals, reads, requests int
			target := chatTestTerminal(t, &workspace{}, "fixture")
			b := chatBinding{cancel: cancel, choose: func(c assistantCall) (assistantSession, error) {
				picks++
				return assistantSession{target, "fixture"}, nil
			}}
			defer b.release()
			request := func(_ context.Context, _ []chatTurn, r *appChatRound) (string, error) {
				requests++
				if requests > 1 {
					t.Fatal("sent partial results")
				}
				r.calls = []assistantCall{{name: "terminal_size"}, {name: "terminal_output"}, {name: "pwd"}}
				return "", nil
			}
			confirm := func(c assistantCall) error {
				approvals++
				if reason == "denied" && c.name == "terminal_output" {
					return context.Canceled
				}
				return nil
			}
			run := func(c assistantCall) (string, error) {
				reads++
				if reason == "cancel" {
					cancel()
				}
				if reason == "failure" {
					return "", errors.New("unavailable")
				}
				return "private", nil
			}
			prefs := aiPrefs{Permission: askEveryTime, MaxSteps: new(0)}
			if reason == "budget" {
				prefs.MaxSteps = new(2)
			}
			answer, err := b.runAppChat(ctx, []chatTurn{{Role: "user", Content: "check"}}, prefs, request, confirm, run, &tokenUsage{})
			want := 1
			if reason == "budget" {
				want = 0
			}
			wantApprovals := 0
			if reason == "denied" {
				wantApprovals = 1
			}
			if err == nil || answer != "" || picks != want || reads != want || approvals != wantApprovals {
				t.Fatal(err, answer, picks, approvals, reads)
			}
		})
	}
}

func TestAssistantRepeatScope(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	one, two := chatTestTerminal(t, a, "same"), chatTestTerminal(t, a, "same")
	a.tabs = []*tab{one, two}
	a.active, a.aiTarget = one, one
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := chatBinding{cancel: cancel}
	b.bind(assistantSession{one, "same"})
	defer b.release()
	create := `{"sshsail_tool":"create_remote_folder","name":"logs","more":true}`
	replies := []string{
		`{"sshsail_tool":"list_sessions"}`,
		`{"sshsail_tool":"enter_remote_folder","name":"data","more":true}`,
		create,
		`{"sshsail_tool":"terminal_size"}`,
		`{"sshsail_tool":"select_chat_session","session":"2","more":true}`,
		`{"sshsail_tool":"enter_remote_folder","name":"data","more":true}`,
		create,
		`{"sshsail_tool":"select_chat_session","session":"1","more":true}`,
		create,
	}
	idx := 0
	request := func(_ context.Context, h []chatTurn, _ *appChatRound) (string, error) {
		if idx >= len(replies) {
			t.Fatal("repeat reached model")
		}
		if idx >= 5 && strings.Contains(h[len(h)-1].Content, "old-size") {
			t.Fatal("stale observation")
		}
		idx++
		return replies[idx-1], nil
	}
	var writes []*tab
	run := func(c assistantCall) (string, error) {
		switch c.name {
		case "enter_remote_folder":
			return "entered", nil
		case "terminal_size":
			return "old-size", nil
		case "create_remote_folder":
			writes = append(writes, b.tab)
			return "created", nil
		}
		value, err := a.runAssistantAction(c)
		if err == nil {
			b.applied(c)
		}
		return value, err
	}
	got, err := b.runAppChat(ctx, []chatTurn{{Role: "user", Content: "create logs on both"}}, aiPrefs{Permission: allowAll}, request, nil, run, &tokenUsage{})
	if err == nil || err.Error() != "已停止重复操作" || !slices.Equal(writes, []*tab{one, two}) || strings.Count(got, "created") != 2 || idx != len(replies) {
		t.Fatal(got, err, idx, len(writes))
	}
}
