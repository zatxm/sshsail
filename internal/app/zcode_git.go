package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	errZCodeTree    = errors.New("无法准备Git工作树，请检查项目状态和磁盘空间")
	errZCodeMerge   = errors.New("改动冲突或无法应用，已保留项目中的文件")
	errZCodeDiff    = errors.New("无法提取子任务改动，请检查文件大小和Git状态")
	errZCodeCleanup = errors.New("临时工作树清理失败，请检查Git工作树")
)

// A batch shares an immutable snapshot of the current working files, including
// unstaged edits and non-ignored new files. All temporary objects and indexes
// live outside the user's repository. No branch, stash or real index changes.
type zCodeGit struct {
	git, root, temp, head, tree string
	objects                     []string
	worktrees                   *sync.Mutex
}

func (g *zCodeGit) gitCmd(ctx context.Context, dir, index string, input []byte, args ...string) ([]byte, error) {
	// Git enumerates all registered worktrees during removal. A concurrent
	// removal can make a sibling's registration disappear mid-scan.
	if len(args) > 0 && args[0] == "worktree" {
		g.worktrees.Lock()
		defer g.worktrees.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := backgroundCommand(ctx, g.git, append([]string{"--no-pager", "--literal-pathspecs", "-c", "core.hooksPath=" + filepath.Join(g.temp, "no-hooks"), "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = dir
	for _, s := range cmd.Environ() {
		k, _, _ := strings.Cut(s, "=")
		if !strings.HasPrefix(strings.ToUpper(k), "GIT_") {
			cmd.Env = append(cmd.Env, s)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	if index != "" {
		cmd.Env = append(cmd.Env, g.objects...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(g.temp, index))
	}
	cmd.Stdin = bytes.NewReader(input)
	out := &zCodeOutput{cancel: cancel, limit: 16 << 20}
	cmd.Stdout = out
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	return out.data.Bytes(), err
}

func newZCodeGit(ctx context.Context, root string, worktrees *sync.Mutex) (*zCodeGit, error) {
	bin, e := exec.LookPath("git")
	if e != nil {
		return nil, nil
	}
	g := &zCodeGit{root: root, git: bin, worktrees: worktrees}
	top, e := g.gitCmd(ctx, root, "", nil, "rev-parse", "--show-toplevel")
	if e != nil {
		return nil, nil
	}
	from, e := os.Stat(root)
	to, err := os.Stat(strings.TrimRight(string(top), "\r\n"))
	if e != nil || err != nil || !os.SameFile(from, to) {
		return nil, nil // Never expand a selected subdirectory to its parent repo.
	}
	head, e := g.gitCmd(ctx, root, "", nil, "rev-parse", "--verify", "HEAD")
	if e != nil {
		return nil, nil
	}
	g.head = strings.TrimSpace(string(head))
	path, e := g.gitCmd(ctx, root, "", nil, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	objects := strings.TrimRight(string(path), "\r\n")
	if e != nil || !filepath.IsAbs(objects) || strings.ContainsRune(objects, os.PathListSeparator) {
		return nil, errZCodeTree
	}
	g.temp, e = os.MkdirTemp("", "sshsail-team-*")
	if e != nil {
		return nil, errZCodeTree
	}
	// A temp folder inside the selected project would be part of the snapshot.
	rel, e := filepath.Rel(root, g.temp)
	if e == nil && filepath.IsLocal(rel) {
		os.RemoveAll(g.temp)
		return nil, errZCodeTree
	}
	db := filepath.Join(g.temp, "objects")
	g.objects = []string{"GIT_OBJECT_DIRECTORY=" + db, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + objects}
	if os.Mkdir(db, 0700) == nil {
		if _, e = g.gitCmd(ctx, root, "base", nil, "read-tree", g.head); e == nil {
			if g.tree, e = g.snapshot(ctx, root, "base"); e == nil {
				return g, nil
			}
		}
	}
	os.RemoveAll(g.temp)
	return nil, errZCodeTree
}

func (g *zCodeGit) snapshot(ctx context.Context, dir, index string) (string, error) {
	if _, err := g.gitCmd(ctx, dir, index, nil, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	out, err := g.gitCmd(ctx, dir, index, nil, "write-tree")
	return strings.TrimSpace(string(out)), err
}

func (g *zCodeGit) worktree(ctx context.Context, index, dir, tree string) (string, error) {
	// Do not interrupt Git while it registers a new worktree. The subsequent
	// checkout and worker still observe cancellation, then remove the registration.
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if _, e := g.gitCmd(context.WithoutCancel(ctx), g.root, "", nil, "worktree", "add", "--detach", "--no-checkout", dir, g.head); e != nil {
		return "", errZCodeTree
	}
	// Populate files with the private snapshot, but give the CLI a normal
	// detached worktree whose index references only real repository objects.
	if _, e := g.gitCmd(ctx, dir, index, nil, "read-tree", "--reset", "-u", tree); e != nil {
		return dir, errZCodeTree
	}
	if _, e := g.gitCmd(ctx, dir, "", nil, "read-tree", g.head); e != nil {
		return dir, errZCodeTree
	}
	return dir, nil
}

func (g *zCodeGit) remove(dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, e := g.gitCmd(ctx, g.root, "", nil, "worktree", "remove", "--force", dir); e != nil {
		return errZCodeCleanup
	}
	return nil
}

func (g *zCodeGit) changes(ctx context.Context, dir string, n int) (string, error) {
	index := strconv.Itoa(n)
	tree, e := g.snapshot(ctx, dir, index)
	if e != nil {
		return "", errZCodeDiff
	}
	if tree == g.tree {
		return "", nil
	}
	// The snapshot is private to this dispatch and outlives its worktrees.
	// Keep only a tree ID while other jobs or the lead are still running.
	return tree, nil
}

// All trees and indexes used for integration live in the private object store.
func (g *zCodeGit) paths(ctx context.Context, from, to string) ([]string, error) {
	out, err := g.gitCmd(ctx, g.root, "base", nil, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", from, to)
	if err != nil {
		return nil, errZCodeDiff
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), nil
}

func (g *zCodeGit) patch(ctx context.Context, from, to string, args ...string) ([]byte, error) {
	return g.gitCmd(ctx, g.root, "base", nil, append([]string{"diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", from, to}, args...)...)
}

// Git versions such as 2.43 require commit inputs. These disposable objects
// have no refs and only exist in the batch's private object directory.
func (g *zCodeGit) mergeInput(ctx context.Context, tree, parent string) (string, error) {
	args := []string{"-c", "user.name=ZCode", "-c", "user.email=zcode@localhost", "commit-tree", tree, "-m", "ZCode"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	id, err := g.gitCmd(ctx, g.root, "base", nil, args...)
	if err != nil {
		return "", errZCodeTree
	}
	return strings.TrimSpace(string(id)), nil
}

// merge-tree leaves conflict markers in a private tree, never in the user's files.
func (g *zCodeGit) mergeTree(ctx context.Context, current, worker string) (string, map[string]string, error) {
	if current == g.tree || current == worker {
		return worker, nil, nil
	}
	base, err := g.mergeInput(ctx, g.tree, "")
	if err != nil {
		return "", nil, err
	}
	ours, err := g.mergeInput(ctx, current, base)
	if err != nil {
		return "", nil, err
	}
	theirs, err := g.mergeInput(ctx, worker, base)
	if err != nil {
		return "", nil, err
	}
	out, err := g.gitCmd(ctx, g.root, "base", nil, "-c", "merge.conflictStyle=diff3", "merge-tree", "--write-tree", "--no-messages", "-z", ours, theirs)
	tree, entries, ok := strings.Cut(string(out), "\x00")
	if !ok || tree == "" {
		return "", nil, errZCodeMerge
	}
	if err == nil {
		return tree, nil, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || entries == "" {
		return "", nil, errZCodeMerge
	}
	// Only regular text files can be handed to the resolver. Git stages are
	// 1 = base, 2 = current workspace, 3 = worker. Missing stages denote deletes.
	stages := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSuffix(entries, "\x00"), "\x00") {
		meta, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || path == "" || len(fields) != 3 || fields[0] != "100644" && fields[0] != "100755" {
			return tree, nil, errZCodeMerge
		}
		stages[path] += fields[2]
	}
	for path, stage := range stages {
		switch stage {
		case "12":
			stages[path] = "worker deleted, workspace modified"
		case "13":
			stages[path] = "workspace deleted, worker modified"
		case "123", "23":
			stages[path] = "text conflict"
		default:
			return tree, nil, errZCodeMerge
		}
	}
	return tree, stages, nil
}

// Recheck affected files after the (possibly long) review. Never apply hunks
// independently, update the user's index or put conflict markers in their tree.
func (g *zCodeGit) apply(ctx context.Context, current, tree string, paths []string) error {
	if current == tree {
		return nil
	}
	patch, err := g.patch(ctx, current, tree)
	if err != nil || len(patch) == 0 {
		return errZCodeDiff
	}
	if _, err = g.gitCmd(ctx, g.root, "", patch, "apply", "--check", "--whitespace=nowarn", "-"); err != nil {
		return errZCodeMerge
	}
	args := append([]string{"diff", "--quiet", "--no-ext-diff", current, "--"}, paths...)
	if _, err = g.gitCmd(ctx, g.root, "base", nil, args...); err != nil || ctx.Err() != nil {
		return errZCodeMerge
	}
	if _, err = g.gitCmd(context.WithoutCancel(ctx), g.root, "", patch, "apply", "--whitespace=nowarn", "-"); err != nil {
		return errZCodeMerge
	}
	return nil
}
