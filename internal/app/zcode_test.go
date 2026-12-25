package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func zCodeFixture(t *testing.T, path, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestZCodeDiscoveryAndIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	codex := zCodeFixture(t, filepath.Join(home, ".nvm/versions/node/v22/bin/codex"), "exit 1")
	pi := zCodeFixture(t, filepath.Join(bin, "pi"), "exit 1")
	zCodeFixture(t, filepath.Join(bin, "gemini"), "exit 1")
	agy := zCodeFixture(t, filepath.Join(bin, "agy"), "exit 1")
	override := zCodeFixture(t, filepath.Join(home, "with spaces", "other"), "exit 1")
	zCodeFixture(t, filepath.Join(bin, "claude"), "exit 1")
	cfg := Settings{ZCode: zCodePrefs{Enabled: true, Directory: home, Paths: map[string]string{"opencode": override, "claude": filepath.Join(bin, "missing")}}}
	found := map[string]string{}
	for _, c := range cfg.ZCode.agents() {
		found[c.program] = c.path
	}
	if _, retired := found["gemini"]; retired || found["agy"] != "" || found["codex"] != "" || found["opencode"] != override || found["pi"] != "" || found["claude"] != "" {
		t.Fatal(found)
	}
	b, err := json.Marshal((backupScope{}).part(portable(cfg, noteLibrary{}, true), true))
	if err != nil || strings.Contains(string(b), home) || strings.Contains(string(b), "ZCode") {
		t.Fatalf("exported local executable preferences: %v", err)
	}
	if _, err := cfg.ZCode.task(zCodeSelection{home, []string{"pi"}}, cfg.ZCode.agents(), nil); err == nil {
		t.Fatal("unconfigured CLI on PATH was available")
	}
	for program, want := range map[string]string{"codex": codex, "pi": pi, "agy": agy} {
		if got := findZCodeCLI(t.Context(), program); got != want {
			t.Fatalf("detect %s: got %q, want %q", program, got, want)
		}
	}
	cfg.ZCode.Paths["pi"] = pi
	agents := cfg.ZCode.agents()
	for _, invalid := range [][]string{nil, {"gemini"}, {"missing"}, {"pi", "pi"}, {"claude"}} {
		if _, err := cfg.ZCode.task(zCodeSelection{home, invalid}, agents, nil); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
	if !cfg.assistantAvailable() || (Settings{}).assistantAvailable() {
		t.Fatal("availability is not independent of model providers")
	}
	cfg.ZCode.Enabled = false
	if _, err := cfg.ZCode.task(zCodeSelection{home, []string{"pi"}}, agents, nil); err == nil {
		t.Fatal("disabled ZCode dispatched")
	}
}

func TestZCodeStopAndLimits(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, script, want string }{
		{"exit", "echo private-fixture >&2; exit 1", "CLI执行失败"},
		{"timeout", "sleep 10", "deadline exceeded"},
		{"empty", "exit 0", "服务未返回文本"},
		{"excess", "head -c 3000000 /dev/zero", "回复过长"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := zCodeFixture(t, filepath.Join(dir, "agent"), tc.script)
			start := time.Now()
			task := zCodeTask{directory: dir, timeout: time.Second, agents: []zCodeAgent{{program: "claude", path: path}, {program: "pi", path: path}}}
			if tc.name == "timeout" {
				task.timeout = 80 * time.Millisecond
			}
			_, err := task.run(t.Context(), func(e zCodeEvent) {
				if e.index != -1 {
					t.Fatal("ran another step")
				}
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-fixture") || time.Since(start) > 3*time.Second {
				t.Fatal(err)
			}
		})
	}
	bin := zCodeFixture(t, filepath.Join(dir, "cancel"), "echo completed")
	task := zCodeTask{directory: dir, timeout: time.Second, agents: []zCodeAgent{{program: "pi", path: bin}, {program: "pi", path: bin}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := task.run(ctx, func(e zCodeEvent) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestZCodeModeAndSettings(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	root := t.TempDir()
	t.Setenv("PATH", root)
	t.Setenv("HOME", root)
	dsh := filepath.Join(root, "dsh")
	if runtime.GOOS == "windows" {
		dsh += ".exe"
	}
	if err := os.WriteFile(dsh, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := &workspace{ctx: t.Context(), w: &fego.Window{}, cfg: Settings{Theme: "dream-blue", ZCode: zCodePrefs{Directory: root, Paths: map[string]string{"claude": exe}}}}
	a.build()
	a.aiSettings()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 790, Height: 640, Scale: 1}}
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
		for _, node := range h.nodes {
			if node.Label == label && node.Role != "text" {
				n = node
			}
		}
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	frame()
	if !h.node("打开AI").Disabled {
		t.Fatal("assistant enabled without any config")
	}
	act("启用ZCode", "press", "")
	if !a.cfg.ZCode.Enabled || h.node("打开AI").Disabled {
		t.Fatal("could not enable standalone mode")
	}
	act("ZCode设置", "press", "")
	h.Height = 1650
	frame()
	if a.cfg.ZCode.AutoMerge {
		t.Fatal("auto-merge should be opt-in")
	}
	act("自动合并", "press", "")
	if h.node("自动查找").ID != 0 || h.node(dsh).ID != 0 || h.node("未设置").ID == 0 {
		t.Fatal("opening settings should not discover programs or show search actions in the list")
	}
	act("查找或选择 DeepSeek Harness", "press", "")
	if h.node("程序路径").Value != "" || h.node("选择程序").ID == 0 {
		t.Fatal("path dialog must start blank and allow manual selection")
	}
	field, button, folder := h.node("程序路径").Bounds, h.node("自动查找").Bounds, h.node("选择程序").Bounds
	// At 1× the floating label reserves 10 px above the visible input.
	if field.Min.Y+10+field.Max.Y != button.Min.Y+button.Max.Y || button.Min.Y != folder.Min.Y || button.Max.Y != folder.Max.Y {
		t.Fatalf("misaligned path controls: %v %v %v", field, button, folder)
	}
	act("自动查找", "press", "")
	if h.node("程序路径").Value != dsh || a.cfg.ZCode.Paths["dsh"] != "" {
		t.Fatal("detection should only fill the path input")
	}
	act("取消", "press", "")
	act("查找或选择 DeepSeek Harness", "press", "")
	if h.node("程序路径").Value != "" {
		t.Fatal("cancelled path restored")
	}
	act("自动查找", "press", "")
	act("保存", "press", "")
	detected, err := loadSettings()
	if err != nil || detected.ZCode.Paths["dsh"] != dsh || len(detected.ZCode.Paths) != 2 || !detected.ZCode.validBackup() {
		t.Fatal("did not persist only the selected CLI", err)
	}
	act("查找或选择 DeepSeek Harness", "press", "")
	act("程序路径", "setValue", "")
	act("保存", "press", "")
	cleared, err := loadSettings()
	if err != nil || cleared.ZCode.Paths["dsh"] != "" || h.node(dsh).ID != 0 {
		t.Fatal("cleared path was rediscovered", err)
	}
	for _, field := range []struct{ label, initial, value string }{
		{"最大并行数", "4", "100"},
		{"自动回报次数上限", "", "12"},
		{"子会话数量上限", "", "1"},
		{"单次任务Token上限", "", "300000"},
		{"缓存时间估算（分钟）", "", "5"},
		{"单步超时（分钟）", "", "180"},
	} {
		found := false
		for _, n := range h.nodes {
			if n.Role == "input" && n.Label == field.label {
				found = true
				if n.Value != field.initial {
					t.Fatal(field.label, n.Value)
				}
			}
		}
		if !found {
			t.Fatal("missing input", field.label)
		}
		act(field.label, "setValue", field.value)
	}
	act("最大并行数", "setValue", "101")
	if a.cfg.ZCode.parallel() != 100 || h.node("请输入1到100的整数或留空").ID == 0 {
		t.Fatal("bad parallel limit was not rejected")
	}
	act("单步超时（分钟）", "setValue", "0")
	if a.cfg.ZCode.minutes() != 180 || h.node("请输入有效的正整数分钟数或留空").ID == 0 {
		t.Fatal("bad timeout was not rejected")
	}
	saved, err := loadSettings()
	if err != nil || !saved.ZCode.AutoMerge || saved.ZCode.parallel() != 100 || saved.ZCode.Reports != 12 || saved.ZCode.Sessions != 1 || saved.ZCode.minutes() != 180 || saved.ZCode.TokenLimit != 300000 || saved.ZCode.CacheMinutes != 5 {
		t.Fatal(err, saved.ZCode)
	}
	for _, label := range []string{"最大并行数", "自动回报次数上限", "子会话数量上限", "单次任务Token上限", "缓存时间估算（分钟）", "单步超时（分钟）"} {
		act(label, "setValue", "")
	}
	saved, err = loadSettings()
	if err != nil || saved.ZCode.parallel() != 0 || saved.ZCode.Reports != 0 || saved.ZCode.Sessions != 0 || saved.ZCode.minutes() != 0 || saved.ZCode.TokenLimit != 0 || saved.ZCode.CacheMinutes != 0 {
		t.Fatal(err, saved.ZCode)
	}
	h.Height = 640
	frame()
	act("查找或选择 Codex", "press", "")
	act("程序路径", "setValue", "relative/file")
	act("保存", "press", "")
	if h.node("这个路径不可用，请检查路径或重新选择程序。").ID == 0 {
		t.Fatal("invalid path accepted")
	}
	act("程序路径", "setValue", exe)
	act("保存", "press", "")
	cfg, err := loadSettings()
	if err != nil || !cfg.ZCode.Enabled || cfg.ZCode.Paths["codex"] != exe {
		t.Fatal(err, cfg.ZCode)
	}
	a.assistant()
	frame()
	if !a.zCodeMode || h.node("选择模型").ID != 0 || !h.node("发送").Disabled {
		t.Fatal("wrong standalone composer")
	}
	act("对话模式", "press", "")
	if !h.node("App").Disabled || !h.node("通用").Disabled {
		t.Fatal("model modes must be disabled")
	}
	v.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
	frame()
	act("选择CLI", "press", "")

	if !slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool {
		return n.Label == "DeepSeek Harness" && n.Role == "checkbox" && n.Disabled
	}) {
		t.Fatal("unconfigured DeepSeek CLI still available in chat")
	}
	act("Claude Code", "press", "")
	act("Codex", "press", "")
	if a.aiPopup == nil || a.aiPopup.card.Bounds().W > a.aiPane.Bounds().W || a.aiPopup.card.Bounds().Y+a.aiPopup.card.Bounds().H > a.aiPopup.anchor.Bounds().Y {
		t.Fatal("team picker does not fit the narrow pane")
	}
	if !slices.Equal(a.zCode.Programs, []string{"claude", "codex"}) {
		t.Fatal("selection order", a.zCode.Programs)
	}
	act("设Codex为主Agent", "press", "")
	if !slices.Equal(a.zCode.Programs, []string{"codex", "claude"}) {
		t.Fatal("lead selection", a.zCode.Programs)
	}
	a.closeChatPopup()
	frame()
	act("问题", "setValue", "zcode draft")
	if h.node("发送").Disabled {
		t.Fatal("configured task should be ready")
	}
	act("发送", "press", "")
	if h.node("运行ZCode任务").ID == 0 || a.aiCancel != nil {
		t.Fatal("missing confirmation")
	}
	act("取消", "press", "")
	cfg.Providers = []aiProvider{{Name: "api", ID: "provider", Model: "test", Kind: "OpenAI"}}
	a.applyPreferences(cfg)
	frame()
	act("对话模式", "press", "")
	act("通用", "press", "")
	if a.zCodeMode || !a.aiGeneralChat || a.aiDraft != "" || a.zCode.draft != "zcode draft" {
		t.Fatal("draft leaked across modes")
	}
	act("问题", "setValue", "model draft")
	act("对话模式", "press", "")
	act("ZCode", "press", "")
	if !a.zCodeMode || h.node("问题").Value != "zcode draft" || a.aiDraft != "model draft" {
		t.Fatal("mode did not preserve drafts")
	}
	cfg.ZCode.Enabled = false
	a.applyPreferences(cfg)
	frame()
	if a.zCodeMode || !a.aiPaneOpen || a.aiDraft != "model draft" {
		t.Fatal("did not fall back to provider")
	}
	act("对话模式", "press", "")
	disabled := false
	for _, node := range h.nodes {
		if node.Label == "ZCode" && node.Disabled {
			disabled = true
		}
	}
	if !disabled {
		t.Fatal("disabled ZCode still selectable")
	}
}

func TestZCodeSameCLIConversation(t *testing.T) {
	old := runningDataDir
	t.Cleanup(func() { runningDataDir = old })
	for i, cli := range zCodeCLIs {
		t.Run(cli.program, func(t *testing.T) {
			runningDataDir = t.TempDir()
			bin := zWireFixture(t, t.TempDir(), cli.program, "cat")
			cfg := zCodePrefs{Enabled: true, Paths: map[string]string{cli.program: bin},
				Defaults: map[string]zCodeOptions{cli.program: {Model: "test", Effort: "high"}}}
			a := &workspace{ctx: t.Context(), w: &fego.Window{}, cfg: Settings{ZCode: cfg}}
			a.build()
			a.zCode.Programs = []string{cli.program}
			if i%2 == 0 {
				a.zCode.Directory = t.TempDir()
			}
			var chatID, session string
			for n, question := range []string{"first request", "follow up", "after reopening"} {
				if n > 0 {
					t.Setenv("SSHSAIL_EXPECT_RESUME", "again")
				}
				z := &a.zCode
				task, err := cfg.task(z.zCodeSelection, cfg.agents(), z.overrides)
				if err != nil {
					t.Fatal(err)
				}
				if n == 0 {
					z.source = task.source()
				}
				task.question = question
				task.approvals = newZCodeApprovals(func(context.Context, zCodeRequest) zDecision { return zOnce })
				task.live = &zCodeLive{persist: true, start: time.Now()}
				task.recoverTurn(z)
				res, err := task.run(t.Context(), func(zCodeEvent) {})
				if err != nil || n > 0 && res.answer != question {
					t.Fatalf("turn %d did not resume with only the new question: %v", n+1, err)
				}
				record, _, _, _ := task.live.snapshot(0)
				z.turns = append(z.turns, chatTurn{Role: "user", Content: question}, chatTurn{Role: "assistant", Content: res.answer, ZCodeRun: &record})
				a.saveZCode(nil)
				<-a.chatWriteDone
				if n == 0 {
					chatID, session = z.chatID, record.Session
				}
				chats, err := readChats(chatFile())
				if err != nil || len(chats) != 1 || chats[0].ID != chatID || len(chats[0].Turns) != (n+1)*2 || session == "" || record.Session != session {
					t.Fatalf("turn %d split the conversation: %v", n+1, err)
				}
				if n == 1 {
					a.zCode = zCodeSession{}
					a.resumeChat(chats[0])
				}
			}
		})
	}
}

func TestZCodeHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	a := &workspace{ctx: t.Context(), w: &fego.Window{}, cfg: Settings{ZCode: zCodePrefs{Enabled: true}}}
	a.build()
	a.aiChat = []chatTurn{{Role: "user", Content: "model only"}}
	a.aiDraft = "model draft"
	a.zCode = zCodeSession{zCodeSelection: zCodeSelection{Directory: t.TempDir(), Programs: []string{"claude", "pi"}}, draft: "next draft", source: "test-source", turns: []chatTurn{{Role: "user", Content: "fix bug"}, {Role: "assistant", Content: "done"}}}
	a.saveZCode(nil)
	<-a.chatWriteDone
	c, err := readSavedChat(t.Context(), chatFile(), a.zCode.chatID)
	if err != nil || c.ZCode == nil || !slices.Equal(c.ZCode.Programs, a.zCode.Programs) || c.ZCode.Directory != a.zCode.Directory || len(c.Turns) != 2 || c.Title != "ZCode · fix bug" {
		t.Fatal(c, err)
	}
	a.zCode = zCodeSession{}
	a.resumeChat(c)
	if !a.zCodeMode || a.aiCancel != nil || a.zCode.draft != "" || a.zCode.source != "test-source" || a.zCode.turns[1].Content != "done" || a.aiDraft != "model draft" || a.aiChat[0].Content != "model only" {
		t.Fatal("history restored to wrong conversation")
	}
	// Older chats were keyed by project and CLI paths. Those programs may
	// no longer be installed when the user switches to a new lead.
	a.cfg.ZCode.Paths = map[string]string{"claude": filepath.Join(runningDataDir, "claude"), "pi": filepath.Join(runningDataDir, "pi")}
	oldTask := zCodeTask{directory: c.ZCode.Directory, agents: []zCodeAgent{
		{program: "claude", path: a.cfg.ZCode.Paths["claude"]}, {program: "pi", path: a.cfg.ZCode.Paths["pi"]},
	}}
	c.Source = oldTask.nativeSource()
	c.Turns[1].ZCodeRun = &zCodeRecord{Session: "old"}
	a.resumeChat(c)
	next := zCodeTask{directory: oldTask.directory, agents: []zCodeAgent{{program: "codex"}}, live: &zCodeLive{persist: true}}
	next.recoverTurn(&a.zCode)
	if a.zCode.chatID != c.ID || len(next.history) != 2 || next.live.resume != "" || next.history[1].ZCodeRun.Lead != "claude" || c.Turns[1].ZCodeRun.Lead != "" {
		t.Fatal("did not preserve older chat when switching CLI")
	}
	next.directory = t.TempDir()
	next.recoverTurn(&a.zCode)
	if len(next.history) != 0 || len(next.missed) != 0 {
		t.Fatal("project switch leaked history")
	}
	c.ZCode.Programs = []string{"gemini", "agy", "pi"}
	a.resumeChat(c)
	if !slices.Equal(a.zCode.Programs, []string{"agy", "pi"}) || c.ZCode.Programs[0] != "gemini" {
		t.Fatal("retired CLI blocked the remaining team or changed saved history")
	}
	c.ZCode.Programs = []string{"gemini"}
	a.resumeChat(c)
	if len(a.zCode.Programs) != 0 || len(a.zCode.turns) != 2 {
		t.Fatal("retired CLI should leave the conversation ready for a new selection")
	}
	a.cfg.ZCode.Enabled = false
	a.resumeChat(c)
	if a.aiPanePage != "detail" || a.aiCancel != nil {
		t.Fatal("disabled mode may only view saved output")
	}
}

func TestZCodeSettingsAndChatOverrides(t *testing.T) {
	previous := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previous })
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.build()
	a.cfg.ZCode.Enabled = true
	a.cfg.ZCode.Paths = map[string]string{"codex": filepath.Join(runningDataDir, "offline")}
	a.zCodeSettings()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 810, Height: 630, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	frame := func() {
		for range 3 {
			view.Event(fego.Event{Kind: fego.Paint})
		}
	}
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	frame()
	if h.node("配置Codex").Bounds.Empty() {
		t.Fatal("missing agent settings")
	}
	agent := zCodeCLIs[0] // Offline editing, no executable.
	open := func(chat bool) {
		a.zCodeConfigure(agent, chat, func() {})
		frame()
	}
	open(false)
	act("模型", "select", "1")
	act("模型ID", "setValue", "gpt-6.3-astra")
	if h.node("推理强度").Bounds.Empty() {
		t.Fatal("missing effort for custom Codex model")
	}
	act("推理强度", "select", "4")
	act("权限", "select", "1")
	act("保存", "press", "")
	cfg, err := loadSettings()
	if err != nil || cfg.ZCode.Defaults["codex"] != (zCodeOptions{Model: "gpt-6.3-astra", Effort: "xhigh", Permission: zEdit}) {
		t.Fatal("settings not saved", cfg.ZCode.Defaults, err)
	}
	open(true)
	if h.node("推理强度").Bounds.Empty() {
		t.Fatal("missing effort after reopening")
	}
	act("推理强度", "select", "7")
	act("协作Agent模型", "press", "")
	act("模型", "select", "1")
	act("模型ID", "setValue", "small")
	act("推理强度", "select", "1")
	act("主Agent模型", "press", "")
	act("权限", "select", "3")
	act("保存", "press", "")
	if a.cfg.ZCode.Defaults["codex"].Effort != "xhigh" || a.zCode.overrides["codex"].WorkerModel != "small" || a.zCode.overrides["codex"].WorkerEffort != "low" || a.zCode.overrides["codex"].Effort != "persistent" || a.cfg.ZCode.Defaults["codex"].Permission != zEdit || a.zCode.overrides["codex"].Permission != zFull {
		t.Fatal("temporary permission leaked")
	}
	open(true)
	act("跟随默认设置", "press", "")
	if len(a.zCode.overrides) != 0 {
		t.Fatal("did not reset")
	}
}

func TestZCodeCodexDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	primary := zCodeFixture(t, filepath.Join(home, "codex"), "echo codex-cli 0.146.0")
	root := filepath.Join(home, ".vscode", "extensions")
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch == "" {
		t.Skip("no bundled CLI for this platform")
	}
	extension := zCodeFixture(t, filepath.Join(root, "openai.chatgpt-26.0", "bin", runtime.GOOS+"-"+arch, "codex"), "echo codex-cli 0.179.0-alpha.5.1")
	selected := func() string { return findZCodeCLI(t.Context(), "codex") }
	if selected() != primary {
		t.Fatal("unregistered extension")
	}
	if err := os.WriteFile(filepath.Join(root, "extensions.json"), []byte(`[{"identifier":{"id":"openai.chatgpt"},"relativeLocation":"openai.chatgpt-26.0"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if selected() != extension {
		t.Fatal("newer extension ignored")
	}
	p := zCodePrefs{Paths: map[string]string{"codex": primary}}
	if p.agents()[0].path != primary {
		t.Fatal("manual path overridden")
	}
	zCodeFixture(t, primary, "echo codex-cli 0.180.0")
	if selected() != primary {
		t.Fatal("newer standalone CLI ignored")
	}
	zCodeFixture(t, extension, "exit 1")
	if selected() != primary {
		t.Fatal("broken extension preferred")
	}
}
