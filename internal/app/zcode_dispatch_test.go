package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The slow worker can only finish after a follow-up has run in the fast
// worker's session. A batch barrier or a fresh session would deadlock here.
func TestZCodeEarlyReport(t *testing.T) {
	root := teamRepo(t)
	t.Setenv("SYNC_DIR", t.TempDir())
	task := teamFixture(t, root, `
p=$(cat)
if ! echo "$p" | grep -q '^Session '; then
 echo '{"zcode":"delegate","tasks":[{"agent":"codex","task":"slow"},{"agent":"pi","task":"fast"}]}'
elif echo "$p" | grep -q 'FIRST_RESULT' && ! echo "$p" | grep -q 'Assignment: wake slow'; then
 echo "$p" | grep -q 'Session 1 (codex), round 1, running'
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"wake slow","session":2}]}'
elif echo "$p" | grep -q 'Some tasks are still pending'; then
 echo '{"zcode":"wait"}'
else
 echo "$p" | grep -q 'SECOND_RESULT'
 echo "$p" | grep -q 'SLOW_RESULT'
 grep -q merged changed
 echo ALL_DONE
fi`, `
p=$(cat)
if echo "$p" | grep -q 'wake slow'; then
 echo "$p" | grep -q 'FIRST_RESULT'
 echo merged > changed
 touch "$SYNC_DIR/wake"
 echo SECOND_RESULT
else
 echo FIRST_RESULT
fi`, `
cat >/dev/null
while [ ! -e "$SYNC_DIR/wake" ]; do sleep .02; done
echo SLOW_RESULT`)
	task.parallel, task.sessions = 2, 2
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	r, err := task.run(ctx, func(zCodeEvent) {})
	if err != nil || len(r.jobs) != 3 || r.jobs[2].Session != 2 || r.answer != "ALL_DONE" {
		t.Fatal(err, r)
	}
}

func TestZCodeWideQueueAndReportLimit(t *testing.T) {
	task := teamFixture(t, teamRepo(t), `
p=$(cat)
if echo "$p" | grep -q '^Session '; then
 echo "$p" | grep -q 'No delegation available'
 test "$(echo "$p" | grep -c ', done$')" -eq 5
 echo "$p" | grep -q 'Session 4 .* stopped$'
 echo reviewed
else
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"a"},{"agent":"pi","task":"b"},{"agent":"pi","task":"c"},{"agent":"pi","task":"d"},{"agent":"pi","task":"e"},{"agent":"pi","task":"f"}]}'
fi`, `cat >/dev/null
echo '{"zcode":"delegate","tasks":[{"agent":"codex","task":"no recursion"}]}'`, "exit 1")
	task.parallel, task.reports = 2, 1
	var starts []int
	var running, peak, calls int
	r, err := task.run(t.Context(), func(e zCodeEvent) {
		if e.index < 0 {
			calls++
			return
		}
		switch e.job.State {
		case "queued":
			if e.index == 3 {
				e.cancel()
			}
		case "running":
			running++
			peak = max(peak, running)
			starts = append(starts, e.index)
		case "done":
			running--
		}
	})
	if err != nil || r.answer != "reviewed" || calls != 2 || peak != 2 || running != 0 || !slices.Equal(starts, []int{0, 1, 2, 4, 5}) || len(r.jobs) != 6 || r.jobs[3].State != "stopped" {
		t.Fatal(err, r, calls, peak, running, starts)
	}
}

func TestZCodeSteerWhileRunning(t *testing.T) {
	root := teamRepo(t)
	syncDir := t.TempDir()
	t.Setenv("SYNC_DIR", syncDir)
	task := teamFixture(t, root, `
p=$(cat)
if ! echo "$p" | grep -q '^Session '; then
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"hold"}]}'
elif echo "$p" | grep -q ', running$'; then
 echo "$p" | grep -q 'new request 7'
 touch "$SYNC_DIR/continue"
 echo '{"zcode":"wait"}'
else
 echo "$p" | grep -q 'RELEASED'
 echo complete
fi`, `cat >/dev/null
while [ ! -e "$SYNC_DIR/continue" ]; do sleep .02; done
echo RELEASED`, "exit 1")
	task.reports = 1
	task.timeout = 0
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	calls := 0
	r, err := task.run(ctx, func(e zCodeEvent) {
		if e.index < 0 {
			calls++
		}
		if e.job.State == "running" {
			for _, n := range "1234567" {
				if !task.inbox.add("new request " + string(n)) {
					t.Error("follow-up lost")
				}
			}
		}
	})
	if err != nil || calls != 3 || len(r.additions) != 7 || r.answer != "complete" {
		t.Fatal(err, calls, r)
	}
}

func TestZCodeLimitsAndReuse(t *testing.T) {
	task := teamFixture(t, t.TempDir(), "exit 99", "exit 99", "exit 99")
	task.sessions = 1
	start := `{"zcode":"delegate","tasks":[{"agent":"pi","task":"work"}]}`
	reuse := `{"zcode":"delegate","tasks":[{"agent":"pi","task":"follow","session":1}]}`
	jobs, err := task.plan(start, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = task.plan(start, jobs, 2); !errors.Is(err, errZCodeSessions) {
		t.Fatal(err)
	}
	for _, state := range []string{"queued", "running", "ready", "stopped"} {
		jobs[0].State = state
		if _, err = task.plan(reuse, jobs, 2); !errors.Is(err, errZCodePlan) {
			t.Fatal(state, err)
		}
	}
	jobs[0].State = "done"
	for n := 2; n <= 12; n++ {
		batch, err := task.plan(reuse, jobs, n)
		if err != nil || len(batch) != 1 || batch[0].Session != 1 {
			t.Fatal(n, batch, err)
		}
		batch[0].State = "done"
		jobs = append(jobs, batch...)
	}
	task.sessions = 2
	batch, err := task.plan(start, jobs, 13)
	if err != nil || len(batch) != 1 || batch[0].Session != 2 {
		t.Fatal(batch, err)
	}
	if _, err = task.plan(`{"zcode":"wait"}`, jobs, 14); !errors.Is(err, errZCodePlan) {
		t.Fatal("idle wait", err)
	}
}

func TestZCodeSharedDirectoryAndBudgetReset(t *testing.T) {
	root := t.TempDir()
	task := teamFixture(t, root, `
p=$(cat)
test ! -f busy
if ! echo "$p" | grep -q '^Session '; then
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"one"}]}'
elif ! echo "$p" | grep -q 'new work'; then
 echo stale
elif ! echo "$p" | grep -q 'Assignment: two'; then
 echo "$p" | grep -q 'Available local workers'
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","session":1,"task":"two"}]}'
else
 echo "$p" | grep -q 'No delegation available'
 echo reviewed
fi`, `cat >/dev/null
touch busy
echo finished >> log
rm busy
echo result`, "exit 1")
	task.parallel, task.reports, task.sessions = 0, 1, 1
	calls := 0
	r, err := task.run(t.Context(), func(e zCodeEvent) {
		if e.index < 0 {
			calls++
			if calls == 2 {
				task.inbox.add("new work")
			}
		}
	})
	b, _ := os.ReadFile(filepath.Join(root, "log"))
	if err != nil || calls != 4 || r.answer != "reviewed" || len(r.jobs) != 2 || strings.Count(string(b), "finished") != 2 {
		t.Fatal(r, err, calls, string(b))
	}
}

func TestZCodeStopDuringLeadAndPendingMerge(t *testing.T) {
	root := teamRepo(t)
	t.Setenv("SYNC_DIR", t.TempDir())
	task := teamFixture(t, root, `
p=$(cat)
if echo "$p" | grep -q '^Session '; then
 touch "$SYNC_DIR/lead"
 sleep 15
else
 echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"quick"},{"agent":"codex","task":"late"}]}'
fi`, "cat >/dev/null; echo result", `cat >/dev/null
while [ ! -e "$SYNC_DIR/lead" ]; do sleep .02; done
echo pending > tracked
echo complete`)
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	ready := false
	r, err := task.run(ctx, func(e zCodeEvent) {
		if e.job.State == "ready" {
			ready = true
			stop()
		}
	})
	if !ready || !errors.Is(err, context.Canceled) || len(r.jobs) != 2 || r.jobs[1].State != "stopped" {
		t.Fatal(err, r)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "tracked")); string(b) != "dirty\n" {
		t.Fatal("late patch applied after stop", string(b))
	}
	// A delayed UI checkpoint must not reopen a finished task.
	task.inbox.read(0, false)
	if task.inbox.add("late") {
		t.Fatal("accepted message after stop")
	}
}

func TestZCodeNoDispatchAfterReportLimit(t *testing.T) {
	task := teamFixture(t, t.TempDir(), `cat >/dev/null
echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"again"}]}'`, "cat >/dev/null; echo done", "exit 1")
	task.reports = 1
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := task.run(ctx, func(e zCodeEvent) {})
	if !errors.Is(err, errZCodeReports) || len(r.jobs) != 1 || r.jobs[0].State != "done" {
		t.Fatal(r, err)
	}
}
