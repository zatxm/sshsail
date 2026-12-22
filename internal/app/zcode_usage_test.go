package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestZCodeUsageAndReuse(t *testing.T) {
	for _, agent := range zCodeCLIs {
		t.Run(agent.program, func(t *testing.T) {
			t.Setenv("ZCODE_TEST_USAGE", "yes")
			dir := t.TempDir()
			agent.path = zWireFixture(t, dir, agent.program, "cat")
			agent.options = zCodeOptions{Model: "test", Effort: "high"}
			l := &zCodeLive{persist: true, start: time.Now()}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			call := func(id int, prompt string) {
				t.Helper()
				ok := newZCodeApprovals(func(context.Context, zCodeRequest) zDecision { return zOnce })
				result, err := agent.executeTurn(ctx, dir, zCodePrompt{full: "entire request", delta: "only update"}, ok, id, l)
				if err != nil || result != prompt {
					t.Fatal(id, err, result)
				}
			}
			call(0, "entire request")
			call(1, "entire request")
			call(2, "entire request")
			if l.record.Cache.Input != 100 || l.record.Cache.Read != 60 || l.record.Cache.Until != 0 {
				t.Fatal("cache estimate without TTL or worker metrics in lead", l.record.Cache)
			}
			if r := l.record.Usage; r.Calls != 3 || r.Reported != 3 || r.Input != 300 || r.Output != 30 || r.Cached != 180 || r.CacheInput != 300 {
				t.Fatal(r)
			}
			t.Setenv("SSHSAIL_EXPECT_RESUME", "again")
			call(0, "only update")
			call(1, "only update")
			t.Setenv("SSHSAIL_EXPECT_RESUME", "")
			n := l.threads[0]
			n.compact = true
			l.threads[0] = n
			call(0, "entire request")
			call(3, "entire request")
			l.persist = false
			call(1, "entire request")
			if l.record.Usage.Calls != 8 {
				t.Fatal(l.record.Usage)
			}
		})
	}
}

func TestZCodeUsageCounters(t *testing.T) {
	l := &zCodeLive{start: time.Now(), persist: true}
	s := zCodeWire{live: l}
	s.remember("thread1")
	s.delivery("q")
	send := func(line string) {
		t.Helper()
		var p zObj
		d := json.NewDecoder(strings.NewReader(line))
		d.UseNumber()
		if d.Decode(&p) != nil {
			t.Fatal(line)
		}
		s.codexTokens(p)
	}
	send(`{"threadId":"other","tokenUsage":{"total":{"inputTokens":250,"outputTokens":10}}}`)
	s.native.codexTotal = zCodeUsage{Input: 400, Output: 90, Cached: 100, CacheInput: 400}
	s.resume = "thread1"
	for range 2 {
		send(`{"tokenUsage":{"total":{"inputTokens":500,"outputTokens":93,"cachedInputTokens":140},"last":{"inputTokens":100,"outputTokens":3},"modelContextWindow":120}}`)
	}
	if got := l.record.Usage; got.Input != 100 || got.Output != 3 || got.CacheInput != 100 || got.Cached != 40 || got.Reported != 1 || !l.record.Compact {
		t.Fatal(got, l.record)
	}
	send(`{"tokenUsage":{"total":{"inputTokens":530,"outputTokens":96,"cachedInputTokens":150},"last":{"inputTokens":30,"outputTokens":3},"modelContextWindow":120}}`)
	if got := l.record.Usage; got.tokens() != 136 || got.Cached != 50 || l.record.Compact {
		t.Fatal(got)
	}
	s = zCodeWire{live: l}
	s.delivery("next")
	cl := zObj{"id": "one", "usage": zObj{"input_tokens": json.Number("70"), "output_tokens": json.Number("4")}}
	s.claudeTokens(cl, false)
	s.claudeTokens(cl, false)
	if l.record.Usage.tokens() != 210 {
		t.Fatal("repeated block double counted")
	}
	s.claudeTokens(zObj{"usage": zObj{"input_tokens": json.Number("80"), "output_tokens": json.Number("6")}}, true)
	if got := l.record.Usage; got.tokens() != 222 || got.CacheInput != 130 || got.Reported != 2 {
		t.Fatal(got)
	}
	s = zCodeWire{live: l}
	s.delivery("more")
	s.acpProgress(zObj{"sessionUpdate": "usage_update", "used": json.Number("800"), "size": json.Number("1000")})
	if !s.native.compact || l.record.Usage.tokens() != 222 {
		t.Fatal("context occupancy counted as usage")
	}
	a := &workspace{}
	label := a.zUsageText(l.record.Usage, 250)
	for _, part := range []string{"38.5%", "部分输入", "2/3", "即将达到上限"} {
		if !strings.Contains(label, part) {
			t.Fatal(label)
		}
	}
	if a.zUsageText(zCodeUsage{Calls: 1}, 0) != "" || strings.Contains(a.zUsageText(zCodeUsage{Input: 9, Calls: 1, Reported: 1}, 0), "缓存") {
		t.Fatal("absent metrics shown as zero")
	}
}

func TestZCodeTokenLimit(t *testing.T) {
	t.Setenv("ZCODE_TEST_USAGE", "yes")
	for _, limit := range []int{110, 220, 330} {
		task := teamFixture(t, t.TempDir(), `p=$(cat)
if echo "$p" | grep -q '^Session '; then echo done;else
echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"one"}]}'
fi`, "cat >/dev/null; echo OK", "exit 1")
		task.live = &zCodeLive{start: time.Now()}
		task.tokenLimit = limit
		r, err := task.run(t.Context(), func(zCodeEvent) {})
		if limit < 330 && !errors.Is(err, errZTokenLimit) || limit == 330 && (err != nil || r.answer != "done") || task.live.record.Usage.tokens() != int64(limit) {
			t.Fatal(err, limit, r, task.live.record.Usage)
		}
		if limit >= 220 {
			record, _, _, _ := task.live.snapshot(0)
			if len(record.ByCLI) != 2 || record.ByCLI[0].Name != "Claude Code" || record.ByCLI[1].Name != "Pi" || record.ByCLI[1].Usage.tokens() != 110 || record.ByCLI[0].Usage.tokens() != int64(limit)-110 {
				t.Fatal(record.ByCLI)
			}
			record.ByCLI[0].Usage.Input = 0
			if task.live.record.ByCLI[0].Usage.Input == 0 {
				t.Fatal("shared usage snapshot")
			}
		}
		if limit >= 220 && (len(r.jobs) != 1 || r.jobs[0].State != "done") {
			t.Fatal("lost successful worker", r)
		}
	}
}

func TestZCodeBatchSummaryAndRead(t *testing.T) {
	dir := t.TempDir()
	task := teamFixture(t, dir, `p=$(cat)
if [ ! -f dispatched ]; then
 echo "$p" | grep -q 'first conversation'
 touch dispatched
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"one"},{"agent":"codex","task":"two"}]}'
elif [ ! -f requested ]; then
 if echo "$p" | grep -q 'first conversation\|DETAIL\|Original user';then exit 1;fi
 echo "$p" | grep -q 'Report #1: summary'
 echo "$p" | grep -q 'Report #2: summary'
 touch requested
 echo '{"zcode":"read","reports":[2]}'
else
 if echo "$p" | grep -q 'DETAIL_A\|Report #1';then exit 1;fi
 echo "$p" | grep -q 'DETAIL_B'
 echo final
fi`, `cat >/dev/null;printf "summary%01000dDETAIL_A%01000dend" 0 0`, `cat >/dev/null;printf "summary%01000dDETAIL_B%01000dend" 0 0`)
	task.live = &zCodeLive{start: time.Now(), persist: true}
	leads := 0
	r, err := task.run(t.Context(), func(e zCodeEvent) {
		if e.index < 0 {
			leads++
		}
	})
	if err != nil || leads != 3 || r.answer != "final" || len(r.jobs) != 2 || !strings.Contains(r.jobs[0].Report, "DETAIL_A") {
		t.Fatal(err, leads, r.answer)
	}
	s := &zCodeScheduler{zCodeTask: task, read: map[int]bool{}, view: r.jobs}
	for _, p := range []string{`{"zcode":"read","reports":[0]}`, `{"zcode":"read","reports":[3]}`, `{"zcode":"read","reports":[1,2,1]}`, `{"zcode":"read","reports":[1],"tasks":[]}`} {
		if _, err = s.accept(p); !errors.Is(err, errZCodePlan) {
			t.Fatal(p, err)
		}
	}
}

func TestZCodeWorkerResumeAcrossWorktrees(t *testing.T) {
	t.Setenv("SAVE_DIR", t.TempDir())
	task := teamFixture(t, teamRepo(t), `p=$(cat)
if echo "$p" | grep -q 'second reply';then
  if echo "$p" | grep -q 'first reply';then exit 1;fi
  echo completed
elif echo "$p" | grep -q 'first reply';then
  echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"follow up","session":1}]}'
else
  echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"do one"}]}'
fi`, `p=$(cat)
if [ -f "$SAVE_DIR/path" ];then
  test "$PWD" = "$(cat "$SAVE_DIR/path")"
  test -f changed
  if echo "$p" | grep -q 'Original user\|do one\|first reply';then exit 1;fi
  echo "$p" | grep -q 'follow up'
  echo second reply
else
  pwd > "$SAVE_DIR/path"
  echo changed > changed
  echo first reply
fi`, "exit 1")
	task.live = &zCodeLive{start: time.Now(), persist: true}
	r, err := task.run(t.Context(), func(zCodeEvent) {})
	if err != nil || r.answer != "completed" || len(r.jobs) != 2 {
		t.Fatal(err, r)
	}
}

func TestZCodeWorkspaceDefaultsAndRole(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	a := zCodeAgent{program: "codex", path: zWireFixture(t, t.TempDir(), "codex", "cat >/dev/null; echo ok > retained; pwd")}
	b := zCodeAgent{program: "pi", path: "pi"}
	opts := zCodeOptions{Model: "lead", Effort: "high", WorkerModel: "light", WorkerEffort: "low", Permission: zFull}
	p := zCodePrefs{Enabled: true, Defaults: map[string]zCodeOptions{"codex": opts}, TokenLimit: 4000}
	task, err := p.task(zCodeSelection{Programs: []string{"codex"}}, []zCodeAgent{a}, nil)
	want := filepath.Join(runningDataDir, "zcode")
	if err != nil || task.directory != want || task.agents[0].options.Model != "lead" || isZCodeDir(want) {
		t.Fatal(err, task)
	}
	result, err := task.run(t.Context(), func(zCodeEvent) {})
	if err != nil || result.answer != want {
		t.Fatal(result, err)
	}
	if _, err := os.Stat(filepath.Join(want, "retained")); err != nil {
		t.Fatal(err)
	}
	team := zCodeSelection{Programs: []string{"pi", "codex"}}
	if _, err := p.task(team, []zCodeAgent{a, b}, nil); err == nil {
		t.Fatal("multi-agent project missing")
	}
	team.Directory = t.TempDir()
	task, err = p.task(team, []zCodeAgent{a, b}, nil)
	worker := task.agents[1].options
	if err != nil || task.directory != team.Directory || task.tokenLimit != 4000 || worker.Model != "light" || worker.Effort != "low" || worker.Permission != zAsk || !p.validBackup() {
		t.Fatal(err, task)
	}
	p.TokenLimit = -1
	if p.validBackup() {
		t.Fatal("negative limit")
	}
}

func TestZCodeCompactUTF8(t *testing.T) {
	s := strings.Repeat("中文🙂", 6000) + "last"
	var b strings.Builder
	zWriteHistory(&b, []chatTurn{{Role: "user", Content: s}, {Role: "assistant", Content: s}})
	out := b.String()
	if !utf8.ValidString(out) || len(out) > zHistoryBudget+64 || strings.Count(out, "last") != 2 {
		t.Fatal(len(out))
	}
}
func TestZCodeSessionBoundToChatPolicy(t *testing.T) {
	task := zCodeTask{directory: t.TempDir(), agents: []zCodeAgent{{program: "codex", path: "local-codex"}}}
	r := &zCodeRecord{Session: "from-chat", ReuseKey: task.reuseKey(), CodexTotal: zCodeUsage{Input: 100}}
	z := &zCodeSession{source: task.source(), turns: []chatTurn{{Role: "user", Content: "before"}, {Role: "assistant", Content: "answer", ZCodeRun: r}}}
	resume := func(want string, keep bool) {
		t.Helper()
		task.live = &zCodeLive{persist: keep}
		task.recoverTurn(z)
		if task.live.resume != want || (want != "" && task.live.record.CodexTotal.Input != 100) {
			t.Fatalf("wanted %s, got %s", want, task.live.resume)
		}
	}
	resume("from-chat", true)
	resume("", false)
	task.agents[0].options.Permission = zFull
	resume("", true)
	task.agents[0].options = zCodeOptions{Model: "other"}
	resume("", true)
	task.agents[0].options = zCodeOptions{}
	task.showSecrets = true
	resume("", true)
	task.showSecrets = false
	task.directory = t.TempDir()
	resume("", true)
}
