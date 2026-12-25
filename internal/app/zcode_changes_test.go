package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func changeFixture(t *testing.T, root, script string, save bool) *zTurnChanges {
	t.Helper()
	task := teamFixture(t, root, "cat >/dev/null; "+script+"; echo OK", "exit 1", "exit 1")
	task.agents = task.agents[:1]
	task.live = &zCodeLive{persist: save}
	r, e := task.runWithChanges(t.Context(), func(zCodeEvent) {})
	if r.changeFailed || e != nil || r.answer != "OK" {
		t.Fatal(e, r.answer)
	}
	if c := r.changes; c != nil && save {
		if e := c.save(); e != nil {
			t.Fatal(e)
		}
		c.local.Store(nil)
	}
	return r.changes
}

func TestZCodeChangesAndUndo(t *testing.T) {
	dir := teamRepo(t)
	status := teamGit(t, dir, "status", "--porcelain")
	c := changeFixture(t, dir, `echo final > tracked; echo single > tracked; rm '新 文件'; echo plus >> staged; mkdir -p 'new dir'; echo 'added secret text' > 'new dir/新 文件'; printf 'bin\000ary' > raw; touch empty`, true)
	if c == nil || c.Count != 6 || c.Added != 3 || c.Deleted != 2 || c.local.Load() != nil {
		t.Fatalf("wrong summary: %+v", c)
	}
	info, err := os.Stat(c.path())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(err, info)
	}
	raw, _ := json.Marshal(chatTurn{Role: "assistant", Changes: c})
	var saved chatTurn
	if bytes.Contains(raw, []byte("secret")) || json.Unmarshal(raw, &saved) != nil {
		t.Fatal("patch stored in chat")
	}
	c = saved.Changes
	d, err := c.load()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range d.files {
		if f.Binary != (f.Path == "raw") || !bytes.HasPrefix(d.patch[f.start:f.end], []byte("diff --git ")) {
			t.Fatal(f)
		}
	}
	if _, err = c.undo(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "empty")); err != nil {
		t.Fatal("preview edited workspace")
	}
	if _, err = c.undo(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := teamGit(t, dir, "status", "--porcelain"); got != status {
		t.Fatal(got, status)
	}
	for path, want := range map[string]string{"tracked": "dirty\n", "staged": "saved\n", "新 文件": "user\n", "ignored": "ignored\n"} {
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || string(data) != want {
			t.Fatal(path, string(data), err)
		}
	}
	if _, err = c.undo(t.Context(), true); !errors.Is(err, errZUndoChanged) || !c.isUndone() {
		t.Fatal("repeated undo", err)
	}
	if _, err = c.load(); err != nil {
		t.Fatal("lost historical patch", err)
	}
}

func TestZCodeChangesConflict(t *testing.T) {
	for _, name := range []string{"modified", "recreated", "new file", "branch", "symlink", "unrelated"} {
		t.Run(name, func(t *testing.T) {
			root := teamRepo(t)
			c := changeFixture(t, root, `echo first > tracked; echo extra > extra; rm '新 文件'`, false)
			if c == nil || c.Count != 3 {
				t.Fatal(c)
			}
			_, err := c.load()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.undo(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			nameOnDisk := map[string]string{"modified": "tracked", "recreated": "新 文件", "new file": "extra", "unrelated": "other"}[name]
			switch name {
			case "branch":
				teamGit(t, root, "checkout", "-qb", "other")
			case "symlink":
				if os.Remove(filepath.Join(root, "extra")) != nil || os.Symlink("tracked", filepath.Join(root, "extra")) != nil {
					t.Fatal("symlink")
				}
			default:
				if err := os.WriteFile(filepath.Join(root, nameOnDisk), []byte("personal\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			conflicts, err := c.undo(t.Context(), true)
			if name == "unrelated" {
				b, _ := os.ReadFile(filepath.Join(root, "other"))
				if err != nil || string(b) != "personal\n" {
					t.Fatal(err, string(b))
				}
				return
			}
			if !errors.Is(err, errZUndoChanged) || name != "branch" && len(conflicts) != 1 {
				t.Fatal(err, conflicts)
			}
			if _, err = os.Lstat(filepath.Join(root, "extra")); err != nil {
				t.Fatal("partial undo")
			}
			if name != "modified" {
				data, _ := os.ReadFile(filepath.Join(root, "tracked"))
				if string(data) != "first\n" {
					t.Fatal("partial undo", string(data))
				}
			}
		})
	}
}

func TestZCodeChangesTeam(t *testing.T) {
	dir := teamRepo(t)
	task := teamFixture(t, dir, `p=$(cat)
if echo "$p" | grep -q 'Some tasks are still pending'; then echo '{"zcode":"wait"}'
elif echo "$p" | grep -q '^Session '; then echo lead > lead; echo final
else echo '{"zcode":"delegate","tasks":[{"agent":"pi","task":"a"},{"agent":"codex","task":"b"}]}';fi`,
		"cat >/dev/null; echo one > tracked; echo ok", "cat >/dev/null; echo two > tracked; echo secret > extra; echo ok")
	task.approvals = newZCodeApprovals(func(context.Context, zCodeRequest) zDecision { return zManual })
	r, e := task.runWithChanges(t.Context(), func(zCodeEvent) {})
	c := r.changes
	if e != nil || r.changeFailed || c == nil || c.Count != 2 || len(r.jobs) != 2 || r.jobs[1].State != "deferred" {
		t.Fatal(r, e, c)
	}
	d, err := c.load()
	if err != nil || strings.Contains(string(d.patch), "secret") || !strings.Contains(string(d.patch), "+one") || !strings.Contains(string(d.patch), "+lead") {
		t.Fatal("bad net changes", err)
	}
	if _, err = c.undo(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}

func TestZCodeChangesNoOp(t *testing.T) {
	root := teamRepo(t)
	if c := changeFixture(t, root, "echo skip >> ignored; touch temp; rm temp", true); c != nil {
		t.Fatal(c)
	}
}

func TestZCodeChangesPlainAndSubdirectory(t *testing.T) {
	repo := teamRepo(t)
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{sub, t.TempDir()} {
		c := changeFixture(t, dir, "echo hi > added", false)
		if c == nil || c.Count != 1 {
			t.Fatal(dir, c)
		}
		d, err := c.load()
		realDir, _ := filepath.EvalSymlinks(dir)
		if err != nil || d.Root != realDir {
			t.Fatal(d, err)
		}
		if _, err = c.undo(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{".git", "added"} {
			if _, e := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(e) {
				t.Fatal("unexpected file", file, dir, e)
			}
		}
	}
}

func TestZCodeChangesHistory(t *testing.T) {
	dir := teamRepo(t)
	c := changeFixture(t, dir, "echo recheck > tracked", false)
	if _, e := os.Stat(c.path()); !os.IsNotExist(e) {
		t.Fatal("unsaved patch on disk")
	}
	if err := editChats(func(chats []savedChat) ([]savedChat, error) {
		return append(chats, savedChat{ID: "one", ZCode: &zCodeSelection{Directory: dir}, Turns: []chatTurn{{Role: "assistant", Changes: c}}}), nil
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := readChats(chatFile())
	if err != nil || len(saved) != 1 {
		t.Fatal(err)
	}
	c = saved[0].Turns[0].Changes
	_, err = c.load()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path(), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.load(); err == nil {
		t.Fatal("modified patch accepted")
	}
	if _, err = c.undo(t.Context(), true); !errors.Is(err, errZChangeRead) {
		t.Fatal("accepted corrupt history", err)
	}
	if err := editChats(func([]savedChat) ([]savedChat, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.path()); !os.IsNotExist(err) {
		t.Fatal("history deletion left patch")
	}
	if _, err = c.undo(t.Context(), true); err == nil {
		t.Fatal("accepted a deleted record")
	}
}

func TestZCodeChangesRawRestore(t *testing.T) {
	dir := teamRepo(t)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitattributes", "*.txt text eol=lf\n")
	write("private.txt", "secret\r\noriginal\r\n")
	write("old", "original\n")
	write(".gitignore", "ignored\nhidden/\n")
	if err := os.Mkdir(filepath.Join(dir, "hidden"), 0700); err != nil {
		t.Fatal(err)
	}
	write("hidden/keep", "personal\n")
	c := changeFixture(t, dir, `echo modified > private.txt; chmod 755 private.txt; rm old .gitignore`, false)
	if c == nil || c.Count != 3 {
		t.Fatalf("unexpected changes after ignore rules changed: %+v", c)
	}
	if _, err := c.undo(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	for path, original := range map[string]string{"private.txt": "secret\r\noriginal\r\n", "old": "original\n", "hidden/keep": "personal\n", "ignored": "ignored\n"} {
		file := filepath.Join(dir, path)
		data, err := os.ReadFile(file)
		info, statErr := os.Stat(file)
		if err != nil || statErr != nil || string(data) != original || info.Mode().Perm() != 0600 {
			t.Fatal(path, err, statErr, info)
		}
	}
}

func TestZCodeChangesBoundaries(t *testing.T) {
	dir := teamRepo(t)
	c := changeFixture(t, dir, `ln -s tracked link; echo change > tracked`, false)
	if _, err := c.undo(t.Context(), true); !errors.Is(err, errZUndoUnsafe) {
		t.Fatal("accepted link", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "tracked")); string(b) != "change\n" {
		t.Fatal("changed another file")
	}
	if err := os.Truncate(filepath.Join(dir, "tracked"), 257<<20); err != nil {
		t.Fatal(err)
	}
	task := teamFixture(t, dir, "cat >/dev/null; echo OK", "exit 1", "exit 1")
	task.agents = task.agents[:1]
	result, err := task.runWithChanges(t.Context(), func(zCodeEvent) {})
	if err != nil || result.answer != "OK" || !result.changeFailed || result.changes != nil {
		t.Fatal("oversized project blocked CLI", err)
	}
}

func TestZCodeChangesRollback(t *testing.T) {
	dir := teamRepo(t)
	c := changeFixture(t, dir, `echo agent > tracked; mkdir z; echo late > z/file`, true)
	if _, e := c.undo(t.Context(), false); e != nil {
		t.Fatal(e)
	}
	z := filepath.Join(dir, "z")
	if err := os.Chmod(z, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(z, 0700)
	if f, err := os.Create(filepath.Join(z, "probe")); err == nil {
		f.Close()
		t.Skip("directory permissions not enforced")
	}
	if _, e := c.undo(t.Context(), true); !errors.Is(e, errZUndoApply) || c.isUndone() {
		t.Fatal("failed rollback", e)
	}
	for name, want := range map[string]string{"tracked": "agent\n", "z/file": "late\n"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Fatal("partial reversal", name, err)
		}
	}
	if err := os.Chmod(z, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.undo(t.Context(), true); err != nil {
		t.Fatal("unable to retry", err)
	}
	if left, err := filepath.Glob(filepath.Join(dir, ".sshsail-undo-*")); err != nil || len(left) > 0 {
		t.Fatal(left, err)
	}
}
