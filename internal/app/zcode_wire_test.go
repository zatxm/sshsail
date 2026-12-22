package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func zWireFixture(t *testing.T, dir, program, body string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSHSAIL_TEST_EXE", exe)
	path := filepath.Join(dir, "mock "+program)
	zCodeFixture(t, path+".body", body)
	return zCodeFixture(t, path, `export SSHSAIL_MOCK_BODY="$0.body"
exec "$SSHSAIL_TEST_EXE" -test.run=^TestZCodeShim$ -- "$@"`)
}

// This subprocess speaks the CLI protocols over real pipes. Only the mock
// executable invokes the test script, with the decoded prompt on stdin.
func TestZCodeShim(t *testing.T) {
	script := os.Getenv("SSHSAIL_MOCK_BODY")
	if script == "" {
		return
	}
	args := os.Args[3:]
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	read := func() zObj {
		var m zObj
		if dec.Decode(&m) != nil {
			os.Exit(2)
		}
		return m
	}
	write := func(m zObj) {
		if enc.Encode(m) != nil {
			os.Exit(3)
		}
	}
	result := func(m zObj, r zObj) { write(zObj{"id": m["id"], "result": r}) }
	run := func(prompt string) string {
		if prompt == "" {
			os.Exit(4)
		}
		cmd := exec.Command(script)
		cmd.Stdin = strings.NewReader(prompt)
		text, err := cmd.Output()
		if err != nil {
			os.Exit(5)
		}
		return string(text)
	}
	check := func(ok bool) {
		if !ok {
			os.Exit(6)
		}
	}
	review := os.Getenv("SSHSAIL_EXPECT_APPROVAL") == "yes"
	resume := os.Getenv("SSHSAIL_EXPECT_RESUME")
	switch args[0] {
	case "app-server":
		result(read(), zObj{})
		check(read()["method"] == "initialized")
		m := read()
		if m["method"] == "model/list" {
			result(m, zObj{"data": []any{zObj{"model": "test", "isDefault": true, "supportedReasoningEfforts": []any{zObj{"reasoningEffort": "high"}}}}})
			os.Exit(0)
		}
		if review {
			p := zChild(m, "params")
			check(p["model"] == "test" && p["sandbox"] == "read-only" && p["approvalPolicy"] == "untrusted")
		}
		if resume != "" {
			want := "session"
			if resume == "again" {
				want = "thread"
			}
			check(m["method"] == "thread/resume" && zChild(m, "params")["threadId"] == want && zChild(m, "params")["sandbox"] == "read-only")
		}
		threadID := "thread"
		if m["method"] == "thread/resume" {
			threadID = zStr(zChild(m, "params"), "threadId")
		}
		result(m, zObj{"thread": zObj{"id": threadID}})
		m = read()
		p := zChild(m, "params")
		if review {
			check(p["effort"] == "high")
		}
		result(m, zObj{})
		if review {
			write(zObj{"id": 14, "method": "item/commandExecution/requestApproval", "params": zObj{"command": "pwd"}})
			check(zChild(read(), "result")["decision"] == "accept")
		}
		write(zObj{"method": "item/started", "params": zObj{"item": zObj{"type": "commandExecution", "id": "one", "command": "pwd"}}})
		write(zObj{"method": "item/completed", "params": zObj{"item": zObj{"type": "commandExecution", "id": "one", "status": "completed", "exitCode": 0, "aggregatedOutput": "/project"}}})
		write(zObj{"method": "item/agentMessage/delta", "params": zObj{"delta": "live update"}})
		out := run(zStr(zMap(zList(p["input"])[0]), "text"))
		write(zObj{"method": "item/completed", "params": zObj{"item": zObj{"type": "agentMessage", "text": out}}})
		if os.Getenv("ZCODE_TEST_USAGE") != "" {
			count := zObj{"inputTokens": 100, "cachedInputTokens": 60, "outputTokens": 10}
			for range 2 {
				write(zObj{"method": "thread/tokenUsage/updated", "params": zObj{"threadId": threadID, "tokenUsage": zObj{"last": count, "total": count, "modelContextWindow": 1000}}})
			}
		}
		write(zObj{"method": "turn/completed", "params": zObj{"turn": zObj{"status": "completed"}}})
	case "--print":
		req := read()
		check(req["type"] == "control_request")
		if resume != "" {
			check(strings.Contains(strings.Join(args, " "), "--resume session") && !slices.Contains(args, "--no-session-persistence"))
		}
		write(zObj{"type": "control_response", "response": zObj{"subtype": "success", "request_id": req["request_id"], "response": zObj{"models": []any{zObj{"value": "test", "supportedEffortLevels": []string{"high"}}}}}})
		m := read()
		if review {
			check(strings.Contains(strings.Join(args, " "), "--model test --effort high"))
			write(zObj{"type": "control_request", "request_id": "one", "request": zObj{"subtype": "can_use_tool", "tool_name": "Bash", "input": zObj{"command": "pwd"}}})
			check(zChild(zChild(read(), "response"), "response")["behavior"] == "allow")
		}
		write(zObj{"type": "system", "subtype": "init", "session_id": "session"})
		write(zObj{"type": "stream_event", "event": zObj{"type": "content_block_start", "content_block": zObj{"type": "tool_use", "name": "Bash", "id": "one"}}})
		write(zObj{"type": "assistant", "message": zObj{"content": []zObj{{"type": "tool_use", "name": "Bash", "id": "one", "input": zObj{"command": "pwd"}}}}})
		write(zObj{"type": "user", "message": zObj{"content": []zObj{{"type": "tool_result", "tool_use_id": "one", "content": "/project"}}}})
		write(zObj{"type": "stream_event", "event": zObj{"type": "content_block_delta", "delta": zObj{"type": "text_delta", "text": "progress"}}})
		reply := zObj{"type": "result", "result": run(zStr(zChild(m, "message"), "content"))}
		if os.Getenv("ZCODE_TEST_USAGE") != "" {
			reply["usage"] = zObj{"input_tokens": 30, "output_tokens": 10, "cache_read_input_tokens": 60, "cache_creation_input_tokens": 10}
		}
		write(reply)
	case "--mode":
		check(read()["type"] == "get_state")
		if resume != "" {
			check(strings.Contains(strings.Join(args, " "), "--session-id session") && !slices.Contains(args, "--no-session"))
		}
		model := zObj{"id": "test", "provider": "p"}
		write(zObj{"type": "extension_ui_request", "method": "notify", "message": "sshsail-ready"})
		write(zObj{"type": "response", "command": "get_state", "success": true, "data": zObj{"model": model, "sessionId": "session"}})
		m := read()
		if m["type"] == "get_available_models" {
			write(zObj{"type": "response", "command": m["type"], "success": true, "data": zObj{"models": []zObj{model}}})
			check(read()["type"] == "get_available_thinking_levels")
			write(zObj{"type": "response", "command": "get_available_thinking_levels", "success": true, "data": zObj{"levels": []string{"high", "low"}}})
			os.Exit(0)
		}
		if review {
			check(strings.Contains(strings.Join(args, " "), "--model p/test --thinking high --extension"))
			write(zObj{"type": "extension_ui_request", "method": "confirm", "title": "bash", "message": "pwd", "id": "confirm"})
			check(read()["confirmed"] == true)
		}
		write(zObj{"type": "tool_execution_start", "toolName": "bash", "toolCallId": "one", "args": zObj{"command": "pwd"}})
		write(zObj{"type": "tool_execution_end", "toolCallId": "one", "result": zObj{"content": []zObj{{"type": "text", "text": "/project"}}}})
		write(zObj{"type": "message_update", "assistantMessageEvent": zObj{"type": "text_delta", "delta": "progress"}})
		msg := zObj{"role": "assistant", "content": []zObj{{"type": "text", "text": run(zStr(m, "message"))}}}
		if os.Getenv("ZCODE_TEST_USAGE") != "" {
			msg["usage"] = zObj{"input": 30, "output": 10, "cacheRead": 60, "cacheWrite": 10}
		}
		write(zObj{"type": "message_end", "message": msg})
		write(zObj{"type": "agent_settled"})
	case "acp", "--acp", "--profile":
		caps := zObj{"loadSession": true}
		resumeMethod := "session/load"
		modelValue := "test"
		effort := zObj{"id": "reason", "category": "thought_level"}
		if args[0] == "--profile" {
			check(slices.Equal(args, []string{"--profile", "acp"}))
			caps = zObj{"sessionCapabilities": zObj{"resume": zObj{}}}
			resumeMethod = "session/resume"
			modelValue = `["deepseek-official","test"]`
			effort = zObj{"id": "reasoning_effort"}
		}
		effort["options"] = []zObj{{"value": "high"}}
		result(read(), zObj{"protocolVersion": 1, "agentCapabilities": caps})
		open := read()
		if resume != "" {
			if resume == "legacy" || resume == "mismatch" {
				check(open["method"] == "session/list")
				result(open, zObj{"sessions": []zObj{{"cwd": zChild(open, "params")["cwd"], "updatedAt": time.Now().Add(-time.Minute).Format(time.RFC3339), "sessionId": "session"}}})
				open = read()
			}
			check(open["method"] == resumeMethod && zChild(open, "params")["sessionId"] == "session")
			write(zObj{"method": "session/update", "params": zObj{"update": zObj{"sessionUpdate": "agent_message_chunk", "content": zObj{"type": "text", "text": "old message"}}}})
			write(zObj{"method": "session/update", "params": zObj{"update": zObj{"sessionUpdate": "user_message_chunk", "content": zObj{"type": "text", "text": "Original user request:\nfix issue\n"}}}})
			if resume == "mismatch" {
				result(open, zObj{})
				open = read()
				check(open["method"] == "session/new")
			}
		}
		result(open, zObj{"sessionId": "session", "configOptions": []zObj{
			{"id": "model", "currentValue": "old", "options": []any{zObj{"group": "group", "options": []zObj{{"value": modelValue}}}}},
			effort,
		}})
		for _, val := range []string{modelValue, "high"} {
			m := read()
			check(m["method"] == "session/set_config_option" && zChild(m, "params")["value"] == val)
			result(m, zObj{})
		}
		m := read()
		check(m["method"] == "session/prompt")
		write(zObj{"id": "review", "method": "session/request_permission", "params": zObj{"toolCall": zObj{"kind": "execute", "title": "Shell", "rawInput": "pwd"}, "options": []zObj{{"kind": "allow_once", "optionId": "single"}}}})
		check(zChild(zChild(read(), "result"), "outcome")["optionId"] == "single")
		write(zObj{"method": "session/update", "params": zObj{"update": zObj{"sessionUpdate": "tool_call", "kind": "execute", "toolCallId": "one", "rawInput": zObj{"command": "pwd"}}}})
		write(zObj{"method": "session/update", "params": zObj{"update": zObj{"sessionUpdate": "tool_call_update", "toolCallId": "one", "status": "completed", "content": []zObj{{"type": "content", "content": zObj{"type": "text", "text": "/project"}}}}}})
		out := run(zStr(zMap(zList(zChild(m, "params")["prompt"])[0]), "text"))
		write(zObj{"method": "session/update", "params": zObj{"update": zObj{"sessionUpdate": "agent_message_chunk", "content": zObj{"type": "text", "text": out}}}})
		response := zObj{"stopReason": "end_turn"}
		if os.Getenv("ZCODE_TEST_USAGE") != "" {
			response["usage"] = zObj{"inputTokens": 100, "outputTokens": 10, "cachedReadTokens": 60, "totalTokens": 110}
		}
		result(m, response)
	default:
		os.Exit(7)
	}
	os.Exit(0)
}

func TestZCodeAdapters(t *testing.T) {
	t.Setenv("SSHSAIL_EXPECT_APPROVAL", "yes")
	for _, agent := range zCodeCLIs {
		t.Run(agent.program, func(t *testing.T) {
			dir := t.TempDir()
			agent.path = zWireFixture(t, dir, agent.program, `grep -q 'QUESTION'; echo OK`)
			agent.options.Model = "test"
			if agent.program == "pi" {
				agent.options.Model = "p/test"
			}
			c, err := agent.catalog(t.Context())
			if err != nil || !slices.Contains(c.efforts[agent.options.Model], "high") {
				t.Fatal(c, err)
			}
			agent.options.Effort = "high"
			count := 0
			approvals := newZCodeApprovals(func(ctx context.Context, r zCodeRequest) zDecision {
				count++
				if !strings.Contains(r.Detail, "pwd") || r.Session != 7 || r.Agent != agent.name {
					t.Fatal(r)
				}
				return zOnce
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			got, err := agent.executeTurn(ctx, dir, zCodePrompt{full: "QUESTION"}, approvals, 7, nil)
			if err != nil || got != "OK" || count != 1 {
				t.Fatal(got, err, count)
			}
		})
	}
}

// Optional local integration check. Never send a prompt or use an account.
func TestZCodeNativeCodexProbe(t *testing.T) {
	if os.Getenv("SSHSAIL_TEST_CODEX_MODELS") != "1" {
		t.Skip("opt-in CLI discovery")
	}
	bin, e := exec.LookPath("codex")
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODEX_API_KEY", "")
	c, err := (zCodeAgent{path: bin, program: "codex"}).catalog(t.Context())
	if err != nil || len(c.models) == 0 {
		t.Fatal(err)
	}
	t.Logf("models %d, current %s, levels %v", len(c.models), c.current, c.efforts[c.current])
}
