package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestZCodeInlineQuotes(t *testing.T) {
	task := zCodeTask{agents: []zCodeAgent{{program: "agy"}, {program: "codex"}}}
	code := "`len(parts) == 1 && !parts[0].bold && parts[0].text == \"\" && parts[0].color.A == 0`"
	body := `{"zcode":"delegate","tasks":[{"agent":"codex","task":"first","session":0},{"agent":"codex","task":"check ` + code + ` here","session":0},{"agent":"codex","task":"third","session":0}]}`
	got, e := task.plan(body, nil, 1)
	if e != nil || len(got) != 3 || got[1].Task != "check "+code+" here" {
		t.Fatal(got, e)
	}
	for _, invalid := range []string{strings.Replace(body, "codex", "other", 1), strings.Replace(body, `"session"`, `"external"`, 1), body + body, strings.Replace(body, "first", `malformed " value`, 1)} {
		if _, err := task.plan(invalid, nil, 1); !errors.Is(err, errZCodePlan) {
			t.Error("invalid delegation accepted", err)
		}
	}
}

func TestZCodeVisibleActivity(t *testing.T) {
	l := &zCodeLive{start: time.Now()}
	s := &zCodeWire{live: l, agent: zCodeAgent{name: "Antigravity CLI", program: "agy"}}
	update := func(u zObj) {
		t.Helper()
		if err := s.handleRPC(zObj{"method": "session/update", "params": zObj{"update": u}}); err != nil {
			t.Fatal(err)
		}
	}
	update(zObj{"sessionUpdate": "agent_thought_chunk", "content": zObj{"type": "text", "text": "hidden"}})
	for _, kind := range []string{"read", "execute", "search", "edit"} {
		update(zObj{"sessionUpdate": "tool_call", "kind": kind, "status": "in_progress", "title": "hidden", "rawInput": "hidden"})
		update(zObj{"sessionUpdate": "tool_call_update", "kind": kind, "status": "completed"})
	}
	update(zObj{"sessionUpdate": "plan", "entries": []any{zObj{"status": "in_progress", "content": "validate"}}})
	for _, v := range []string{"public reply ", "api_key=", "hidden"} {
		update(zObj{"sessionUpdate": "agent_message_chunk", "content": zObj{"type": "text", "text": v}})
	}
	r, txt, seq, _ := l.snapshot(0)
	b, _ := json.Marshal(r)
	if strings.Contains(string(b)+txt, "hidden") || !strings.Contains(string(b), "正在思考") || !strings.Contains(string(b), "validate") || !strings.HasPrefix(txt, "public reply") || r.Reads != 1 || r.Edits != 1 || r.Commands != 1 || r.Searches != 1 {
		t.Fatal(string(b), txt)
	}
	if _, txt, next, _ := l.snapshot(seq); txt != "" || seq != next {
		t.Error("idle redraw")
	}
	s.liveText(`{"zcode":"delegate","tasks":[`, true)
	if _, txt, _, _ := l.snapshot(0); txt != "" {
		t.Fatal("exposed scheduling JSON")
	}
	for range 200 {
		s.tool("execute", "")
		s.activity("工具执行完成", "")
	}
	if next, _, _, _ := l.snapshot(0); len(next.Events) > 96 || next.Commands != 201 || r.Commands != 1 {
		t.Fatal("unbounded timeline or mutable snapshot")
	}
}

func TestZCodeResume(t *testing.T) {
	for _, mode := range []string{"agy", "opencode", "qodercli", "dsh", "claude", "pi", "codex", "legacy", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SSHSAIL_EXPECT_RESUME", mode)
			dir := t.TempDir()
			p := mode
			if mode == "legacy" || mode == "mismatch" {
				p = "agy"
			}
			a := zCodeAgent{program: p, name: p, options: zCodeOptions{Model: "test", Effort: "high"}, path: zWireFixture(t, dir, p, `grep -q 'skip completed steps'; echo resumed`)}
			l := &zCodeLive{start: time.Now(), persist: true}
			task := zCodeTask{agents: []zCodeAgent{a}, directory: dir, timeout: 5 * time.Second, question: "继续", live: l, approvals: newZCodeApprovals(func(context.Context, zCodeRequest) zDecision { return zOnce })}
			record := &zCodeRecord{Session: "session"}
			q := "fix issue"
			if mode == "legacy" || mode == "mismatch" {
				record = nil
			}
			if mode == "mismatch" {
				q = "different request"
			}
			z := &zCodeSession{source: task.source(), legacySource: task.nativeSource(), updated: time.Now(), turns: []chatTurn{{Role: "user", Content: q}, {Role: "assistant", Failed: true, ZCodeRun: record}}}
			task.recoverTurn(z)
			got, err := task.run(t.Context(), func(zCodeEvent) {})
			if err != nil || got.answer != "resumed" {
				t.Fatal(got, err)
			}
			r, _, _, _ := l.snapshot(0)
			if r.Commands != 1 {
				t.Error("missing or repeated command activity", r.Commands)
			}
			for _, e := range r.Events {
				if e.Stage == "正在执行命令" && (e.command != "pwd" || e.output != "/project" || e.Status != "工具执行完成") {
					t.Errorf("incomplete CLI activity: %+v", e)
				}
			}
			if r.Session == "" {
				t.Error("native session not recorded")
			}
			task.live = &zCodeLive{}
			task.recovery = ""
			z.source = "different"
			task.recoverTurn(z)
			if task.recovery != "" || task.live.resume != "" {
				t.Fatal("resumed a different project")
			}
			z.source = task.source()
			task.question = "new task"
			task.recoverTurn(z)
			if task.recovery != "" || task.live.resume != "" {
				t.Fatal("resumed without user request")
			}
		})
	}
}

func TestZCodeDesktopNode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	nvm := filepath.Join(home, ".nvm")
	for _, v := range []string{"v22.15.1", "v26.0.0"} {
		zCodeFixture(t, filepath.Join(nvm, "versions", "node", v, "bin", "node"), "echo "+v)
	}
	if err := os.MkdirAll(filepath.Join(nvm, "alias"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvm, "alias", "default"), []byte("22\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "node")
	cmd.Env = zCodeEnv(cmd, filepath.Join(home, "cli", "agy"))
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "v22.15.1" || os.Getenv("PATH") != home {
		t.Fatal(string(out), err)
	}
}

func TestZCodeResumeFallbackBeforeDeliveryOnly(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		dir := t.TempDir()
		body := "grep -q 'saved request'; echo OK"
		if delivered {
			body = "cat >/dev/null; exit 1"
		}
		shim := zWireFixture(t, dir, "claude", body)
		t.Setenv("TEST_ZCODE_SHIM", shim)
		launcher := "echo launch >> starts\n"
		if !delivered {
			launcher += "case \"$*\" in *--resume*) exit 1;; esac\n"
		}
		path := zCodeFixture(t, filepath.Join(dir, "launcher"), launcher+"exec \"$TEST_ZCODE_SHIM\" \"$@\"")
		l := &zCodeLive{persist: true, start: time.Now(), resume: "session"}
		a := zCodeAgent{path: path, program: "claude"}
		got, err := a.executeTurn(t.Context(), dir, zCodePrompt{full: "saved request", delta: "new only"}, nil, 0, l)
		data, _ := os.ReadFile(filepath.Join(dir, "starts"))
		launches := strings.Count(string(data), "launch")
		if delivered {
			if err == nil || launches != 1 {
				t.Fatalf("repeated a delivered request: %d %v", launches, err)
			}
		} else if err != nil || got != "OK" || launches != 2 {
			t.Fatalf("did not recover: %d %v", launches, err)
		}
	}
}

func TestZCodeFlushSessionOnSuccess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEST_ZCODE_SHIM", zWireFixture(t, dir, "codex", "echo done"))
	// A CLI may only flush its session after the last response and stdin EOF.
	path := zCodeFixture(t, filepath.Join(dir, "launcher"), `"$TEST_ZCODE_SHIM" "$@"
cat >/dev/null
echo saved > journal`)
	a := zCodeAgent{program: "codex", path: path}
	l := &zCodeLive{persist: true, start: time.Now()}
	out, err := a.executeTurn(t.Context(), dir, zCodePrompt{full: "first"}, nil, 0, l)
	if err != nil || out != "done" {
		t.Fatal(out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "journal")); err != nil {
		t.Fatal("CLI was stopped before it could save the session", err)
	}
}

func TestZCodeParallelShellActivity(t *testing.T) {
	l := &zCodeLive{start: time.Now()}
	item := func(worker int, method string, fields zObj) {
		t.Helper()
		s := &zCodeWire{session: worker, agent: zCodeAgent{program: "codex", name: "Codex"}, live: l}
		fields["type"] = "commandExecution"
		if err := s.handleRPC(zObj{"method": "item/" + method, "params": zObj{"item": fields}}); err != nil {
			t.Fatal(err)
		}
	}
	item(1, "started", zObj{"id": "one", "command": "tool --token secret-1"})
	item(2, "started", zObj{"id": "one", "command": "go test ./..."})
	item(1, "started", zObj{"id": "two", "command": "pwd"})
	before, _, _, _ := l.snapshot(0)
	item(1, "completed", zObj{"id": "two", "aggregatedOutput": "/example", "status": "completed"})
	item(2, "completed", zObj{"id": "one", "aggregatedOutput": "failure", "status": "completed", "exitCode": json.Number("1")})
	item(1, "completed", zObj{"id": "one", "aggregatedOutput": "token=secret-2", "status": "completed"})
	after, _, _, _ := l.snapshot(0)
	if len(before.Events) != 3 || before.Events[0].Status != "" || len(after.Events) != 3 || after.Commands != 3 || after.Events[1].Status != "工具执行失败" || after.Events[2].output != "/example" || after.Events[1].output != "failure" {
		t.Fatal("parallel tool calls did not match", after.Events)
	}
	if strings.Contains(after.Events[0].command+after.Events[0].output, "secret-") {
		t.Fatal("unredacted secrets")
	}
	b, err := json.Marshal(after)
	if err != nil || strings.Contains(string(b), "go test") || strings.Contains(string(b), "/example") || strings.Contains(string(b), "secret-") {
		t.Fatal("persisted transient shell data", err)
	}
}

func TestZCodeRepeatedContinue(t *testing.T) {
	task := zCodeTask{directory: t.TempDir(), question: "继续", live: &zCodeLive{persist: true}}
	z := &zCodeSession{source: task.source(), legacySource: task.nativeSource(), turns: []chatTurn{
		{Role: "user", Content: "original request"}, {Role: "assistant", Failed: true},
		{Role: "user", Content: "继续"}, {Role: "assistant", Interrupted: true, ZCodeRun: &zCodeRecord{Session: "current"}},
		{Role: "user", Content: "continue."}, {Role: "assistant", Interrupted: true, ZCodeRun: &zCodeRecord{Session: "latest"}},
	}}
	task.recoverTurn(z)
	if task.live.resume != "latest" || !strings.Contains(task.recovery, "original request") {
		t.Fatal("lost original request across stops", task.recovery)
	}
}

func TestZCodeSwitchLead(t *testing.T) {
	dir := t.TempDir()
	a, b := zCodeCLIs[0], zCodeCLIs[1]
	z := &zCodeSession{source: zCodeTask{directory: dir}.source()}
	ask := func(question string, agents ...zCodeAgent) *zCodeScheduler {
		t.Helper()
		s := zCodeScheduler{zCodeTask: zCodeTask{directory: dir, question: question, agents: agents, live: &zCodeLive{persist: true}}}
		if s.source() != z.source {
			t.Fatal("switching CLI or team started a different conversation")
		}
		s.recoverTurn(z)
		return &s
	}
	answer := func(s *zCodeScheduler, id, text string) {
		s.live.record.Session = id
		z.turns = append(z.turns, chatTurn{Role: "user", Content: s.question}, chatTurn{Role: "assistant", Content: text, ZCodeRun: &s.live.record})
	}
	first := ask("first question", a)
	first.live.record.Cache.Input = 150
	answer(first, "thread-a", "first answer")
	second := ask("second question", b)
	if second.live.resume != "" || second.live.previous.Input != 0 || !strings.Contains(second.prompt(nil).full, "first answer") {
		t.Fatal("new lead needs the transcript without another CLI's session or usage")
	}
	answer(second, "thread-b", "second answer token=private-fixture")
	back := ask("third question", a)
	p := back.prompt(nil)
	if back.live.resume != "thread-a" || back.live.previous.Input != 150 || strings.Contains(p.delta, "first answer") || !strings.Contains(p.full, "first answer") {
		t.Fatal("lost prior thread or replayed messages on resume")
	}
	for _, prompt := range []string{p.full, p.delta} {
		if strings.Contains(prompt, "private-fixture") || !strings.Contains(prompt, "second answer") || !strings.Contains(prompt, "second question") || !strings.Contains(prompt, "third question") {
			t.Fatal("missing or unredacted handoff", prompt)
		}
	}
	back.started = true
	if strings.Contains(back.prompt(nil).delta, "second answer") {
		t.Fatal("resent handoff inside a run")
	}
	if team := ask("change team", a, b); team.live.resume != "" || len(team.history) != 4 {
		t.Fatal("new team must keep chat without reusing an outdated roster")
	}
	back.live = &zCodeLive{persist: false}
	back.recoverTurn(z)
	if back.live.resume != "" || !strings.Contains(back.prompt(nil).full, "second answer") {
		t.Fatal("in-memory chat lost context or reused a persisted session")
	}
	z.turns[3].Interrupted = true
	resume := ask("继续", a)
	if !strings.Contains(resume.recovery, "second question") || strings.Count(resume.prompt(nil).delta, "second answer") != 1 {
		t.Fatal("missed or repeated interruption during handoff")
	}
	z.turns[2].Content = "继续"
	next := ask("继续", zCodeCLIs[2])
	if !strings.Contains(next.prompt(nil).full, "first answer") {
		t.Fatal("continuing across CLIs lost the last completed answer")
	}
	z.turns[3].ZCodeRun = &zCodeRecord{Session: "legacy-b"}
	z.legacySource = second.nativeSource()
	if cross := ask("继续", a); cross.live.resume != "" || cross.live.legacyQuestion != "" {
		t.Fatal("resumed another CLI's legacy session")
	}
}
