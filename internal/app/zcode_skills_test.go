package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestZCodeSkillDiscoveryAndSelection(t *testing.T) {
	project, home, data := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(base, path, body string) string {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for program, path := range map[string]string{
		"codex": ".codex/skills", "claude": ".claude/skills", "dsh": ".dsh/skills", "opencode": ".config/opencode/skills", "agy": ".gemini/config/skills", "pi": ".pi/agent/skills", "qodercli": ".qoder/skills",
	} {
		write(home, path+"/"+program+"/SKILL.md", "guide")
	}
	write(project, ".agents/skills/shared/SKILL.md", "project override")
	write(project, ".agents/skills/zcode-cache/SKILL.md", "masquerade")
	write(home, ".claude/plugins/cache/source/notes/1/.claude-plugin/plugin.json", "{}")
	write(home, ".claude/plugins/cache/source/notes/1/skills/plan/SKILL.md", "plan")
	write(data, "skills/shared/SKILL.md", "---\r\nname: shared\r\n---\r\nlocal guide\nAPI_KEY=private-fixture")
	write(data, "skills/huge/SKILL.md", strings.Repeat("a", zSkillBudget+1))
	external := write(t.TempDir(), "SKILL.md", "private")
	os.Symlink(filepath.Dir(external), filepath.Join(project, ".agents", "skills", "external"))
	list := zDiscoverSkills(t.Context(), project, home, data)
	got := map[string]zSkill{}
	for _, s := range list {
		if _, exists := got[s.name]; exists || s.body != "" {
			t.Fatal("duplicate or eager load", s.name)
		}
		got[s.name] = s
	}
	for _, a := range zCodeCLIs {
		if got[a.program].file == "" {
			t.Error("missing", a.program)
		}
	}
	if len(got) != len(zCodeCLIs)+4 || !got["notes"].plugin || got["plan"].file == "" || got["shared"].root != data {
		t.Fatal(got)
	}
	for _, s := range []zSkill{got["notes"], got["huge"], {root: data, file: "../SKILL.md"}} {
		if _, err := s.load(); err == nil {
			t.Fatal("accepted invalid skill", s.name)
		}
	}
	shared, err := got["shared"].load()
	if err != nil || !strings.HasPrefix(shared.body, "local guide") {
		t.Fatal(err, shared)
	}
	q, body := zSkillPrompt([]zSkill{shared, zTokenSkill}, "test")
	if q != "$shared $zcode-token-saver test" {
		t.Fatal(q)
	}
	s := zCodeScheduler{zCodeTask: zCodeTask{question: q, skillText: body, agents: zCodeCLIs, live: &zCodeLive{persist: true}}}
	for _, job := range []*zCodeJob{nil, {zCodeAssignment: zCodeAssignment{Session: 1, Agent: "pi"}}} {
		p := s.prompt(job)
		if strings.Count(p.full, zTokenSkill.body) != 1 || strings.Count(p.full, "local guide") != 1 || strings.Contains(p.full, "private-fixture") {
			t.Fatal(p.full)
		}
	}
	s.started = true
	if d := s.prompt(nil).delta; strings.Contains(d, "local guide") || strings.Contains(d, zTokenSkill.body) {
		t.Fatal("replayed selection", d)
	}
	for _, v := range []string{"shell$HOME", "$USER:~", "$(pwd)", "$1 test", "x $$"} {
		if _, ok := zSkillQuery(v); ok {
			t.Errorf("unexpected query %q", v)
		}
	}
}

func TestZCodeStablePrefixAndRoleReuse(t *testing.T) {
	a := slices.Clone(zCodeCLIs[:2])
	s := zCodeScheduler{zCodeTask: zCodeTask{agents: a, directory: t.TempDir(), live: &zCodeLive{persist: true}, question: "original request", sessions: 4}}
	first := s.prompt(nil).full
	s.result.jobs = []zCodeJob{{zCodeAssignment: zCodeAssignment{Task: "job", Session: 1}, State: "running"}}
	second := s.prompt(nil).full
	before, _, ok := strings.Cut(first, "New sessions available")
	if !ok || !strings.HasPrefix(second, before) || !strings.Contains(before, s.question) {
		t.Fatal(first, second)
	}
	r := &zCodeRecord{ReuseKey: s.reuseKey(), Session: "main"}
	z := &zCodeSession{source: s.source(), turns: []chatTurn{{Role: "user"}, {Role: "assistant", ZCodeRun: r}}}
	a[0].options.WorkerEffort = "high"
	a[1].options.Model = "other"
	s.recoverTurn(z)
	if s.live.resume != "main" {
		t.Fatal("worker settings reset lead")
	}
	a[0].options.Model = "new"
	s.live = &zCodeLive{persist: true}
	s.recoverTurn(z)
	if s.live.resume != "" || s.live.record.Cache.Reset != "主助手模型设置已更改" {
		t.Fatal("reused changed model")
	}
}

func TestZCodeCacheLifetimeAndDiagnosis(t *testing.T) {
	now := time.Now()
	l := &zCodeLive{cacheMinutes: 60, start: now, previous: zCodeCache{Input: 1000, Read: 900}}
	w := zCodeWire{live: l, submitted: true}
	w.claudeTokens(zObj{"usage": zObj{"input_tokens": json.Number("740"), "output_tokens": json.Number("3"), "cache_read_input_tokens": json.Number("200"), "cache_creation_input_tokens": json.Number("60"), "cache_creation": zObj{"ephemeral_5m_input_tokens": json.Number("60")}}}, true)
	c := l.record.Cache
	if c.Until < now.Unix()+300 || c.Until > time.Now().Unix()+300 || c.Drop != "缓存读取量减少，原因未报告" || c.Points != 70 {
		t.Fatal(c)
	}
	worker := zCodeWire{session: 1, live: l, submitted: true}
	worker.usage(zCodeUsage{Input: 3000, CacheInput: 3000, Cached: 3000})
	if l.record.Cache != c {
		t.Fatal("worker changed lead cache")
	}
	prev := l.previous
	c.Input, c.Read = 2000, 900
	c.compare(prev, now)
	if c.Drop != "新增输入较多，缓存读取量未减少" {
		t.Fatal(c)
	}
	prev.Until = now.Unix() - 1
	c.compare(prev, now)
	if c.Drop != "上轮缓存预计已到期" {
		t.Fatal(c)
	}
	c.Reset = "已自动压缩上下文"
	c.compare(prev, now)
	if c.Drop != c.Reset {
		t.Fatal(c)
	}
	c.Input = 0
	c.compare(prev, now)
	if c.Points != 0 || c.Drop != "" {
		t.Fatal("missing telemetry treated as a drop")
	}
	for _, n := range []int{0, 10, 1440, -1, 1441} {
		if (zCodePrefs{CacheMinutes: n}).validBackup() != (n >= 0 && n <= 1440) {
			t.Fatal(n)
		}
	}
}

func TestZCodeCompactHandoff(t *testing.T) {
	dir := t.TempDir()
	a := zCodeAgent{program: "codex", name: "Codex", path: zWireFixture(t, t.TempDir(), "codex", "cat")}
	past := []chatTurn{{Role: "user", Content: "keep this goal"}, {Role: "assistant", Content: "old message"}}
	for range 40 {
		past = append(past, chatTurn{Role: "user", Content: "middle"}, chatTurn{Role: "assistant", Content: strings.Repeat("中文", 1000)})
	}
	past = append(past, chatTurn{Role: "user", Content: "last change"}, chatTurn{Role: "assistant", Content: "last reply", ZCodeJobs: []zCodeJob{{zCodeAssignment: zCodeAssignment{Task: "check patch"}, State: "failed", Report: "retry build"}}})
	s := zCodeScheduler{zCodeTask: zCodeTask{directory: dir, history: past, question: "follow up", agents: []zCodeAgent{a}, live: &zCodeLive{resume: "old", persist: true, record: zCodeRecord{Compact: true}, start: time.Now()}}}
	reply, err := a.executeTurn(t.Context(), dir, s.prompt(nil), nil, 0, s.live)
	if err != nil || len(reply) > zHistoryBudget+2048 || s.live.record.Cache.Reset != "已自动压缩上下文" {
		t.Fatal(err, len(reply), s.live.record.Cache)
	}
	for _, part := range []string{"keep this goal", "last change", "last reply", "retry build", "follow up"} {
		if !strings.Contains(reply, part) {
			t.Fatal(part)
		}
	}
	if strings.Contains(reply, "old message") || past[1].Content != "old message" {
		t.Fatal("unbounded snapshot or mutated history")
	}
}

func TestZCodeSkillReuseAcrossCLIs(t *testing.T) {
	guide := zSkill{name: "review", body: strings.Repeat("review test cases\n", 256)}
	q, body := zSkillPrompt([]zSkill{guide}, "verify")
	for _, agent := range zCodeCLIs {
		t.Run(agent.program, func(t *testing.T) {
			dir := t.TempDir()
			agent.path = zWireFixture(t, dir, agent.program, "cat")
			agent.options = zCodeOptions{Model: "test", Effort: "high"}
			approvals := newZCodeApprovals(func(context.Context, zCodeRequest) zDecision { return zOnce })
			s := zCodeScheduler{zCodeTask: zCodeTask{agents: []zCodeAgent{agent}, directory: dir, question: q, skillText: body}}
			z := &zCodeSession{source: s.source()}
			run := func() string {
				t.Helper()
				s.live = &zCodeLive{persist: true, start: time.Now(), cacheMinutes: 10}
				s.recoverTurn(z)
				out, err := agent.executeTurn(t.Context(), dir, s.prompt(nil), approvals, 0, s.live)
				if err != nil {
					t.Fatal(err)
				}
				z.turns = append(z.turns, chatTurn{Role: "user", Content: q}, chatTurn{Role: "assistant", Content: "done", ZCodeRun: &s.live.record})
				return out
			}
			first := run()
			second := run()
			if !strings.Contains(first, guide.body) || second != q {
				t.Fatal(len(first), len(second))
			}
			s.skillText += "changed\n"
			if !strings.Contains(run(), "changed") {
				t.Fatal("missed skill edit")
			}
			s.live.record.Compact = true
			if !strings.Contains(run(), guide.body) {
				t.Fatal("lost skill while compacting")
			}
			t.Logf("prompt bytes %d -> %d", len(first), len(second))
		})
	}
}
