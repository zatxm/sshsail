package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZCodeMergeWorkers(t *testing.T) {
	for _, tt := range []struct {
		name, first, second, review, want string
		calls                             int
		failed                            bool
	}{
		{"separate lines", "sed -i.bak '1s/a/one/' tracked; rm tracked.bak", "sed -i.bak '5s/e/two/' tracked; rm tracked.bak", "exit 1", "one\nb\nc\nd\ntwo\n", 0, false},
		{"identical", "echo same > tracked", "echo same > tracked", "exit 1", "same\n", 0, false},
		{"resolve", "echo one > tracked", "echo two > tracked", `grep -q '^<<<<<<< ' tracked && grep -q '^||||||| ' tracked && grep -q '^two' tracked || exit 1
echo both > tracked; echo RESOLVED`, "both\n", 1, false},
		{"delete vs edit", "rm tracked", "echo two > tracked", `echo "$p" | grep -q 'workspace deleted' || exit 1
rm tracked; echo RESOLVED`, "", 1, false},
		{"edit vs delete", "echo one > tracked", "rm tracked", `echo "$p" | grep -q 'worker deleted' || exit 1
echo RESOLVED`, "one\n", 1, false},
		{"binary", `printf 'x\0001' > tracked`, `printf 'x\0002' > tracked`, "exit 1", "x\x001", 0, true},
		{"unresolved", "echo one > tracked", "echo two > tracked", "echo RESOLVED", "one\n", 2, true},
		{"out of scope", "echo one > tracked", "echo two > tracked", "echo bad > staged; echo both > tracked; echo RESOLVED", "one\n", 1, true},
		{"fix after check", "echo one > tracked", "echo 'bad space ' > extra", "echo fixed > extra; echo RESOLVED", "one\n", 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := teamRepo(t)
			tracked := filepath.Join(root, "tracked")
			if err := os.WriteFile(tracked, []byte("a\nb\nc\nd\ne\n"), 0600); err != nil {
				t.Fatal(err)
			}
			head := teamGit(t, root, "rev-parse", "HEAD")
			objects := teamGit(t, root, "count-objects")
			t.Setenv("PRIMARY", root)
			t.Setenv("COUNT", filepath.Join(t.TempDir(), "calls"))
			task := teamFixture(t, root, `p=$(cat)
if echo "$p" | grep -q '^ZCode merge review'; then
  echo x >> "$COUNT"
  test "$PWD" != "$PRIMARY" || exit 1
  `+tt.review+`
elif echo "$p" | grep -q 'Some tasks are still pending'; then echo '{"zcode":"wait"}'
elif echo "$p" | grep -q '^Session '; then echo reviewed
else echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"first"},{"agent":"codex","task":"second"}]}'; fi`,
				"cat >/dev/null; "+tt.first+"; echo ok", "cat >/dev/null; "+tt.second+"; echo ok")
			task.autoMerge = true
			task.approvals = newZCodeApprovals(func(_ context.Context, req zCodeRequest) zDecision {
				t.Errorf("automatic merge prompted: %+v", req)
				return zDeny
			})
			stages := make(map[string]int)
			result, err := task.run(t.Context(), func(e zCodeEvent) { stages[e.job.State]++ })
			calls, _ := os.ReadFile(os.Getenv("COUNT"))
			if err != nil || len(result.jobs) != 2 || result.jobs[0].State != "done" || strings.Count(string(calls), "x") != tt.calls || stages["merging"] != 2 {
				t.Fatalf("jobs=%+v err=%v calls=%s stages=%v", result.jobs, err, calls, stages)
			}
			second := result.jobs[1]
			if (second.State == "failed") != tt.failed || (second.Recovery != "") != tt.failed {
				t.Fatalf("job=%+v stages=%v", second, stages)
			}
			if tt.failed {
				if second.Conflicts != "tracked" {
					t.Fatal("missing conflict paths", second)
				}
				info, err := os.Stat(filepath.Join(second.Recovery, "worker.patch"))
				if err != nil || info.Size() == 0 || info.Mode().Perm() != 0600 {
					t.Fatal("missing or insecure recovery patch", err)
				}
			}
			data, err := os.ReadFile(tracked)
			if string(data) != tt.want || tt.want == "" && !os.IsNotExist(err) {
				t.Fatalf("tracked=%q want=%q err=%v", data, tt.want, err)
			}
			if teamGit(t, root, "rev-parse", "HEAD") != head || teamGit(t, root, "count-objects") != objects {
				t.Fatal("changed HEAD or stored merge objects in the project")
			}
			if data, _ := os.ReadFile(filepath.Join(root, "staged")); string(data) != "saved\n" {
				t.Fatal("modified unrelated file")
			}
			if tt.name == "fix after check" {
				if b, _ := os.ReadFile(filepath.Join(root, "extra")); string(b) != "fixed\n" || stages["repairing"] != 1 {
					t.Fatal("validation did not trigger repair", string(b), stages)
				}
			}
		})
	}
}

func TestZCodeMergeTokenLimit(t *testing.T) {
	root := teamRepo(t)
	t.Setenv("ZCODE_TEST_USAGE", "yes")
	task := teamFixture(t, root, `cat >/dev/null; echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"first"}]}'`,
		"cat >/dev/null; echo patch > tracked; echo ok", "exit 1")
	task.live = &zCodeLive{}
	task.tokenLimit, task.autoMerge = 220, true
	path := filepath.Join(root, "tracked")
	result, err := task.run(t.Context(), func(e zCodeEvent) {
		if e.job.State == "ready" {
			if err := os.WriteFile(path, []byte("user\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	})
	data, _ := os.ReadFile(path)
	if !errors.Is(err, errZTokenLimit) || task.live.record.Usage.tokens() != 220 || len(result.jobs) != 1 || result.jobs[0].Recovery == "" || string(data) != "user\n" {
		t.Fatal(err, task.live.record.Usage, result.jobs, string(data))
	}
}

func TestZCodeMergeChoice(t *testing.T) {
	for _, mode := range []string{"once", "manual", "defer", "changed again", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			root := teamRepo(t)
			path := filepath.Join(root, "tracked")
			t.Setenv("COUNT", filepath.Join(t.TempDir(), "calls"))
			task := teamFixture(t, root, `p=$(cat)
if echo "$p" | grep -q '^ZCode merge review'; then echo x >> "$COUNT"; echo combined > tracked; echo RESOLVED
elif echo "$p" | grep -q '^Session '; then echo finished
else echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"first"}]}'; fi`, "cat >/dev/null; echo patch > tracked; echo ok", "exit 1")
			var prompts []string
			write := func(file, data string) {
				if err := os.WriteFile(file, []byte(data+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var stop context.CancelFunc
			task.approvals = newZCodeApprovals(func(_ context.Context, req zCodeRequest) zDecision {
				prompts = append(prompts, req.Merge)
				if req.Session != 1 || !strings.HasPrefix(req.Detail, "tracked") {
					t.Fatal(req)
				}
				if req.Merge == "choose" {
					if req.Directory != root || len(prompts) != 1 {
						t.Fatal(req, prompts)
					}
					if mode == "once" {
						return zOnce
					}
					return zManual
				}
				if req.Merge != "manual" || req.Directory == root || len(prompts) > 3 {
					t.Fatal(req, prompts)
				}
				if mode == "manual" && len(prompts) == 2 {
					return zOnce // unresolved markers must not be written to the original
				}
				draft := filepath.Join(req.Directory, "tracked")
				if data, err := os.ReadFile(draft); err != nil || !strings.Contains(string(data), "<<<<<<< ") {
					t.Fatalf("missing markers %q, %v", data, err)
				}
				write(draft, "resolved")
				switch mode {
				case "defer":
					return zManual
				case "changed again":
					write(path, "new edit")
				case "cancel":
					stop()
					return zDeny
				}
				return zOnce
			})
			result, err := task.run(t.Context(), func(e zCodeEvent) {
				if e.job.State == "ready" {
					write(path, "user")
				}
				if e.job.State == "manual" {
					stop = e.cancel
				}
			})
			data, _ := os.ReadFile(path)
			want := map[string]string{"once": "combined", "manual": "resolved", "defer": "user", "changed again": "new edit", "cancel": "user"}[mode]
			state := map[string]string{"once": "done", "manual": "done", "defer": "deferred", "changed again": "failed", "cancel": "stopped"}[mode]
			calls, _ := os.ReadFile(os.Getenv("COUNT"))
			if err != nil || len(result.jobs) != 1 || result.jobs[0].State != state || string(data) != want+"\n" || (mode == "once") != (len(calls) > 0) {
				t.Fatal(err, prompts, string(data), result.jobs, string(calls))
			}
			if state != "done" {
				patch, err := os.ReadFile(filepath.Join(result.jobs[0].Recovery, "merge.patch"))
				if err != nil || !strings.Contains(string(patch), "+resolved") {
					t.Fatal("manual work not preserved", err, string(patch))
				}
			}
		})
	}
}
