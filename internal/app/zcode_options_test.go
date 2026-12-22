package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestZCodePolicyAndTemporaryModels(t *testing.T) {
	dir := t.TempDir()
	agents := []zCodeAgent{{program: "codex", path: "A"}, {program: "claude", path: "B"}, {program: "pi", path: "C"}}
	cfg := zCodePrefs{Enabled: true, Defaults: map[string]zCodeOptions{
		"codex":  {Model: "default model", Effort: "low", Permission: zAsk},
		"pi":     {Permission: zFull},
		"claude": {Permission: zFull},
	}}
	selection := zCodeSelection{dir, []string{"codex", "pi", "claude"}}
	overrides := map[string]zCodeOptions{"codex": {Model: "temporary", Effort: "high", Permission: zAuto}}
	task, err := cfg.task(selection, agents, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if task.agents[0].options != overrides["codex"] || task.agents[1].options.Permission != zAuto || task.agents[2].options.Permission != zAsk {
		t.Fatal("wrong effective options", task.agents)
	}
	normal, e := cfg.task(selection, agents, nil)
	if e != nil || normal.agents[0].options.Model != "default model" || normal.source() != task.source() || cfg.Defaults["pi"].Permission != zFull {
		t.Fatal("default settings changed", normal, e)
	}
	for _, a := range normal.agents {
		if a.options.Permission != zAsk {
			t.Fatal("permission escalated", a)
		}
	}
	for _, o := range []zCodeOptions{{Permission: -1}, {Permission: zFull + 1}, {Model: "--noninteractive"}, {Effort: "low\nhigh"}, {Model: "bad\x00model"}} {
		overrides["codex"] = o
		if _, e := cfg.task(selection, agents, overrides); e == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
	data, e := json.Marshal((backupScope{}).part(portable(Settings{ZCode: cfg}, noteLibrary{}, true), true))
	if e != nil || strings.Contains(string(data), "default model") {
		t.Fatal("device defaults included in backup", e)
	}
}

func TestZCodeApprovalScope(t *testing.T) {
	calls := 0
	p := newZCodeApprovals(func(context.Context, zCodeRequest) zDecision {
		calls++
		if calls == 1 {
			return zAlways
		}
		if calls == 2 {
			return zOnce
		}
		return zDeny
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := zCodeWire{ctx: ctx, agent: zCodeAgent{name: "agent"}, dir: t.TempDir(), approvals: p}
	if !s.authorize("shell", "pwd", false) || !s.authorize("shell", "pwd", false) || calls != 1 {
		t.Fatal(calls)
	}
	if !s.authorize("shell", "ls", false) || s.authorize("shell", "ls", false) || calls != 3 {
		t.Fatal(calls)
	}
	s.session = 1
	if s.authorize("shell", "pwd", false) {
		t.Fatal("shared approval between agents")
	}
	s.agent.options.Permission = zEdit
	if !s.authorize("edit", "file", true) || s.authorize("shell", "pwd", false) {
		t.Fatal("edit permission mismatch")
	}
	s.agent.options.Permission = zFull
	if !s.authorize("shell", "pwd", false) {
		t.Fatal("no full access")
	}
	s.probe = &zCodeCatalog{}
	if s.authorize("shell", "pwd", false) {
		t.Fatal("approved during discovery")
	}
	s.probe = nil
	cancel()
	if s.authorize("shell", "pwd", false) {
		t.Fatal("approved after cancellation")
	}
}

func TestZCodeQueuedApprovalCancellation(t *testing.T) {
	first := make(chan struct{})
	p := newZCodeApprovals(func(ctx context.Context, r zCodeRequest) zDecision {
		close(first)
		<-ctx.Done()
		return zOnce
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	req := zCodeRequest{Tool: "command"}
	go func() { done <- p.allow(ctx, req) }()
	<-first
	blocked, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if p.allow(blocked, req) {
		t.Fatal("approved blocked worker")
	}
	cancel()
	if <-done {
		t.Fatal("approved cancelled worker")
	}
}

func TestZCodePermissionProtocol(t *testing.T) {
	s := zCodeWire{ctx: t.Context()}
	p := zObj{"toolCall": zObj{"title": "write", "kind": "edit", "rawInput": "sample"}, "options": []any{zObj{"kind": "allow_always", "optionId": "persistent"}, zObj{"kind": "reject_once", "optionId": "deny"}}}
	if zChild(s.acpApproval(p), "outcome")["optionId"] != "deny" {
		t.Fatal("no handler must deny")
	}
	s.agent.options.Permission = zFull
	if zChild(s.acpApproval(p), "outcome")["outcome"] != "cancelled" {
		t.Fatal("must not persist approval in CLI")
	}
	for perm, expected := range []string{"default", "acceptEdits", "auto", "bypassPermissions"} {
		s.agent.options.Permission = zPermission(perm)
		if !slices.Contains(s.claudeArgs(), expected) {
			t.Fatal(expected)
		}
	}
}
