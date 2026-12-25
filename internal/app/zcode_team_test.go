package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func teamFixture(t *testing.T, root, lead, a, b string) zCodeTask {
	t.Helper()
	dir := t.TempDir()
	override := map[string]string{
		"claude": zWireFixture(t, dir, "claude", lead),
		"pi":     zWireFixture(t, dir, "pi", a),
		"codex":  zWireFixture(t, dir, "codex", b),
	}
	p := zCodePrefs{Enabled: true, Paths: override}
	task, err := p.task(zCodeSelection{root, []string{"claude", "pi", "codex"}}, p.agents(), nil)
	if err != nil || len(task.agents) != 3 || task.parallel != 4 || task.reports != 0 || task.sessions != 0 || task.timeout != 0 {
		t.Fatal(task, err)
	}
	task.timeout = 5 * time.Second
	task.history = []chatTurn{{Role: "user", Content: "first conversation"}}
	task.question = "check $(touch INJECTION)"
	return task
}

func teamGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	o, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatal(e, string(o))
	}
	return strings.TrimSpace(string(o))
}

func teamRepo(t *testing.T) string {
	t.Helper()
	previous := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previous })
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	teamGit(t, root, "init", "-q")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("tracked", "initial\n")
	write("staged", "old\n")
	write(".gitignore", "ignored\n")
	teamGit(t, root, "add", ".")
	teamGit(t, root, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base")
	write("staged", "saved\n")
	teamGit(t, root, "add", "staged")
	write("tracked", "dirty\n")
	write("新 文件", "user\n")
	write("ignored", "ignored\n")
	t.Cleanup(func() {
		if trees := teamGit(t, root, "worktree", "list", "--porcelain"); strings.Count(trees, "worktree ") != 1 {
			t.Error("leftover trees", trees)
		}
		if teamGit(t, root, "show", ":staged") != "saved" || teamGit(t, root, "diff", "--cached", "--name-only") != "staged" {
			t.Error("real index changed")
		}
	})
	return root
}

func TestZCodeParallelSessions(t *testing.T) {
	root := teamRepo(t)
	t.Setenv("SYNC_DIR", t.TempDir())
	task := teamFixture(t, root, `
p=$(cat)
echo "$p" | grep -qF '$(touch INJECTION)'
echo "$p" | grep -q 'first conversation'
if echo "$p" | grep -q 'Some tasks are still pending'; then
  echo '{"zcode":"wait"}'
elif echo "$p" | grep -q 'FOLLOW_REPLY'; then
  echo "$p" | grep -q '追加问题'
  echo FINAL_REPORT
elif echo "$p" | grep -q 'FIRST_REPLY'; then
  echo "$p" | grep -q SECOND_REPLY
  if echo "$p" | grep -q private-fixture; then exit 1; fi
  grep -q edited tracked
  grep -q created 'new file'
  echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"follow up","session":1}]}'
else
  echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"pi-only"},{"agent":"codex","task":"codex-only"}]}'
fi`, `
p=$(cat)
if echo "$p" | grep -q 'codex-only\|SECOND_REPLY'; then exit 1; fi
if echo "$p" | grep -q 'follow up'; then
  echo "$p" | grep -q FIRST_REPLY
  grep -q created 'new file'
  echo FOLLOW_REPLY
else
  echo "$p" | grep -q pi-only
  test -f .git
  grep -q dirty tracked
  grep -q saved staged
  grep -q user '新 文件'
  test ! -e ignored
  pwd > "$SYNC_DIR/a"
  while [ ! -e "$SYNC_DIR/b" ]; do sleep 0.02; done
  echo edited >> tracked
  echo 'FIRST_REPLY token=private-fixture'
fi`, `
p=$(cat)
echo "$p" | grep -q codex-only
if echo "$p" | grep -q 'pi-only\|FIRST_REPLY'; then exit 1; fi
pwd > "$SYNC_DIR/b"
while [ ! -e "$SYNC_DIR/a" ]; do sleep 0.02; done
echo created > 'new file'
echo SECOND_REPLY`)
	var leads int
	got, err := task.run(t.Context(), func(e zCodeEvent) {
		if e.index < 0 {
			leads++
		}
		if e.index == 1 && e.job.State == "running" && !task.inbox.add("追加问题") {
			t.Error("could not queue")
		}
	})
	if err != nil || got.answer != "FINAL_REPORT" || leads < 3 || len(got.jobs) != 3 || !slices.Equal(got.additions, []string{"追加问题"}) {
		t.Fatalf("%v %+v %d", err, got, leads)
	}
	if got.jobs[2].Session != 1 || !got.jobs[0].Isolated || got.jobs[2].State != "done" || strings.Contains(got.jobs[0].Report, "private-fixture") {
		t.Fatal(got)
	}
	if task.inbox.add("late") {
		t.Error("accepted after completion")
	}
	if _, e := os.Stat(filepath.Join(root, "INJECTION")); !os.IsNotExist(e) {
		t.Fatal("prompt interpreted by shell")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "tracked")); string(b) != "dirty\nedited\n" {
		t.Fatal(string(b))
	}
	for _, name := range []string{"a", "b"} {
		path, e := os.ReadFile(filepath.Join(os.Getenv("SYNC_DIR"), name))
		if e != nil || isZCodeDir(strings.TrimSpace(string(path))) {
			t.Error("worktree not removed", string(path))
		}
	}
	data, _ := json.Marshal(chatTurn{ZCodeJobs: got.jobs})
	var restored chatTurn
	if json.Unmarshal(data, &restored) != nil || !slices.Equal(restored.ZCodeJobs, got.jobs) {
		t.Error("subsession history lost")
	}
}

func TestZCodeConflictIsAtomic(t *testing.T) {
	dir := teamRepo(t)
	task := teamFixture(t, dir, `
p=$(cat)
if echo "$p" | grep -q 'Some tasks are still pending'; then echo '{"zcode":"wait"}'
elif echo "$p" | grep -q ', failed'; then echo reviewed; else
echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"one"},{"agent":"codex","task":"two"}]}'
fi`, "cat >/dev/null; echo one > tracked; echo ok", "cat >/dev/null; echo two > tracked; echo no > extra; echo ok")
	result, e := task.run(t.Context(), func(zCodeEvent) {})
	if e != nil || result.answer != "reviewed" || len(result.jobs) != 2 || result.jobs[0].State != "done" || result.jobs[1].State != "failed" || result.jobs[1].Report != errZCodeMerge.Error() {
		t.Fatal(e, result)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "tracked")); string(b) != "one\n" {
		t.Error(string(b))
	}
	if _, e := os.Stat(filepath.Join(dir, "extra")); !os.IsNotExist(e) {
		t.Fatal("partial patch")
	}
	replay := t.TempDir()
	recovery := result.jobs[1].Recovery
	if !filepath.IsAbs(recovery) {
		t.Fatal("missing recovery directory")
	}
	if err := os.WriteFile(filepath.Join(replay, "tracked"), []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	teamGit(t, replay, "apply", filepath.Join(recovery, "base.patch"))
	teamGit(t, replay, "apply", filepath.Join(recovery, "worker.patch"))
	for name, want := range map[string]string{"tracked": "two\n", "extra": "no\n"} {
		if b, err := os.ReadFile(filepath.Join(replay, name)); err != nil || string(b) != want {
			t.Fatalf("replayed %s: %q %v", name, b, err)
		}
	}
}

func TestZCodeOnlySelectedWorkers(t *testing.T) {
	task := teamFixture(t, t.TempDir(), "cat >/dev/null; echo SIMPLE", "exit 99", "exit 99")
	result, e := task.run(t.Context(), func(zCodeEvent) {})
	if e != nil || result.answer != "SIMPLE" || len(result.jobs) != 0 {
		t.Fatal(e, result)
	}
	for _, text := range []string{
		`{"zcode":"delegate","tasks":[{"agent":"agy","task":"unselected"}]}`,
		`{"zcode":"delegate","tasks":[{"agent":"claude","task":"self"}]}`,
		`{"zcode":"delegate","tasks":[{"agent":"pi","task":"oops","path":"other"}]}`,
		`{"zcode":"delegate","tasks":[{"agent":"pi","task":"oops","session":9}]}`,
		`{"zcode":"delegate","tasks":[{"agent":"pi","task":"oops","session":1}]}`,
		`{"zcode":"delegate","tasks":[]}`,
	} {
		if _, e := task.plan(text, []zCodeJob{{zCodeAssignment: zCodeAssignment{Session: 1, Agent: "codex"}}}, 1); !errors.Is(e, errZCodePlan) {
			t.Error(text, e)
		}
	}
	valid := `{"zcode":"delegate","tasks":[{"agent":"pi","task":"work"}]}`
	if _, e := task.plan(valid, nil, 101); e != nil {
		t.Fatal("unexpected round limit", e)
	}
	if p, e := task.plan("example: "+valid, nil, 1); e != nil || p != nil {
		t.Fatal("executed quoted data")
	}
}

func TestZCodeCancelChild(t *testing.T) {
	dir := teamRepo(t)
	task := teamFixture(t, dir, `
p=$(cat)
if echo "$p" | grep -q 'Some tasks are still pending'; then echo '{"zcode":"wait"}'
elif echo "$p" | grep -q ', stopped'; then echo completed; else
echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"stop"},{"agent":"codex","task":"continue"}]}'
fi`, "sleep 20", "cat >/dev/null; echo ok > continued; echo done")
	r, err := task.run(t.Context(), func(e zCodeEvent) {
		if e.index == 0 && e.job.State == "running" {
			e.cancel()
		}
	})
	if err != nil || r.answer != "completed" || len(r.jobs) != 2 || r.jobs[0].State != "stopped" || r.jobs[1].State != "done" {
		t.Fatal(r, err)
	}
}

func TestZCodeSerialAndStopAll(t *testing.T) {
	dir := t.TempDir()
	task := teamFixture(t, dir, `
cat >/dev/null
echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"start"},{"agent":"codex","task":"stop"}]}'`,
		"cat >/dev/null; echo first > marker; echo OK", "exit 88")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, e := task.run(ctx, func(ev zCodeEvent) {
		if ev.index == 0 && ev.job.State == "done" {
			cancel()
		}
	})
	if !errors.Is(e, context.Canceled) || len(r.jobs) != 2 || r.jobs[0].Isolated || r.jobs[1].State != "stopped" {
		t.Fatal(e, r)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "marker")); string(b) != "first\n" {
		t.Fatal("serial project")
	}
}

func TestZCodeCancelLiveWorkers(t *testing.T) {
	root := teamRepo(t)
	syncDir := t.TempDir()
	t.Setenv("SYNC_DIR", syncDir)
	child := `cat >/dev/null; echo interrupted > tracked; pwd > "$SYNC_DIR/$(basename "$PWD")"; sleep 15`
	task := teamFixture(t, root, `cat >/dev/null
echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"one"},{"agent":"codex","task":"two"}]}'`, child, child)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := task.run(ctx, func(zCodeEvent) {})
		done <- e
	}()
	deadline := time.Now().Add(4 * time.Second)
	var active int
	for time.Now().Before(deadline) {
		entries, _ := os.ReadDir(syncDir)
		active = len(entries)
		if active == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) || active != 2 {
		t.Fatal("expected two live tasks and clean cancellation", active, e)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "tracked")); string(b) != "dirty\n" {
		t.Fatal("canceled edits were applied")
	}
	for _, name := range []string{"job-0", "job-1"} {
		file, e := os.ReadFile(filepath.Join(syncDir, name))
		if e != nil || isZCodeDir(filepath.Dir(strings.TrimSpace(string(file)))) {
			t.Fatal("temporary tree left behind", string(file), e)
		}
	}
}

func TestZCodeInboxDuringLead(t *testing.T) {
	task := teamFixture(t, t.TempDir(), `
if grep -q 'extra request'; then echo 'extra processed'; else echo 'initial result'; fi`, "exit 1", "exit 1")
	turns := 0
	r, err := task.run(t.Context(), func(e zCodeEvent) {
		turns++
		if turns == 1 && !task.inbox.add("extra request") {
			t.Error("lead refused follow-up")
		}
	})
	if err != nil || turns != 2 || r.answer != "extra processed" || task.inbox.add("after run") {
		t.Fatal(r, err, turns)
	}
}

func TestZCodeConcurrentUserEdit(t *testing.T) {
	root := teamRepo(t)
	task := teamFixture(t, root, `if grep -q ', failed'; then echo conflict; else echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"work"}]}'; fi`,
		"cat >/dev/null; echo patch >> tracked; echo result", "exit 1")
	r, e := task.run(t.Context(), func(e zCodeEvent) {
		if e.job.State == "ready" {
			if err := os.WriteFile(filepath.Join(root, "tracked"), []byte("manual\n"), 0600); err != nil {
				t.Error(err)
			}
		}
	})
	if e != nil || r.answer != "conflict" {
		t.Fatal(r, e)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "tracked")); string(b) != "manual\n" {
		t.Error(string(b))
	}
}
