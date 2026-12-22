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
// unstaged edits and non-ignored new files. Neither a commit nor a stash is
// made. Snapshot blobs and indexes live outside the user's repository.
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

func (g *zCodeGit) worktree(ctx context.Context, n int, dir string) (string, error) {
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
	if _, e := g.gitCmd(ctx, dir, strconv.Itoa(n), nil, "read-tree", "--reset", "-u", g.tree); e != nil {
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

// Called serially, in plan order. Do not overwrite a concurrent edit, even
// if a textual patch happens to match elsewhere in the changed file.
func (g *zCodeGit) apply(ctx context.Context, tree string) error {
	patch, e := g.gitCmd(ctx, g.root, "base", nil, "diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", g.tree, tree)
	if e != nil || len(patch) == 0 {
		return errZCodeDiff
	}
	stats, e := g.gitCmd(ctx, g.root, "", patch, "apply", "--numstat", "-z", "-")
	if e != nil || len(stats) == 0 {
		return errZCodeMerge
	}
	args := []string{"diff", "--quiet", "--no-ext-diff", g.tree, "--"}
	for row := range bytes.SplitSeq(stats, []byte{0}) {
		if len(row) == 0 {
			continue
		}
		fields := bytes.SplitN(row, []byte{'\t'}, 3)
		if len(fields) != 3 || len(fields[2]) == 0 {
			return errZCodeMerge
		}
		args = append(args, string(fields[2]))
	}
	if _, e = g.gitCmd(ctx, g.root, "base", nil, args...); e != nil {
		return errZCodeMerge
	}
	// Git's default is all-or-nothing. Never use --reject, --index or --3way.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, e = g.gitCmd(context.WithoutCancel(ctx), g.root, "", patch, "apply", "--whitespace=nowarn", "-"); e != nil {
		return errZCodeMerge
	}
	return nil
}
