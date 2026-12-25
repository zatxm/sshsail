package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/zatxm/sshsail/internal/filelock"
)

var (
	errZChangeRead  = errors.New("无法读取本轮变更，记录可能已被清理")
	errZChangeSave  = errors.New("未能记录本轮变更，项目文件不受影响")
	errZUndoChanged = errors.New("项目或文件已变化，无法安全撤销。未修改任何文件。")
	errZUndoUnsafe  = errors.New("本轮包含无法安全还原的文件，仅支持查看变更")
	errZUndoApply   = errors.New("撤销失败，请检查项目状态和文件权限")
	errZUndoRecover = errors.New("撤销未完成，原文件已保留在以下目录")
)

// Only the summary is serialized with the chat. Patches may contain private
// source and never belong in model context, backups or application logs.
type zTurnChanges struct {
	ID                    string
	Count, Added, Deleted int
	local                 atomic.Pointer[[]byte]
	undone                atomic.Bool
}

type zChangeFile struct {
	Path           string
	Added, Deleted int
	Binary         bool
	start, end     int
}

type zChangeData struct {
	Nonce, Root, Revision string
	Stamps                []string
	Before                []os.FileMode
	files                 []zChangeFile
	patch                 []byte
}

func (c *zTurnChanges) path() string {
	dir, err := dataDirectory()
	if err != nil || !filepath.IsAbs(dir) || len(c.ID) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(c.ID); err != nil {
		return ""
	}
	return filepath.Join(dir, "zcode-changes", c.ID)
}

func (c *zTurnChanges) save() error {
	path := c.path()
	if path == "" || os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return errZChangeSave
	}
	if c.isUndone() {
		path += ".undone"
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := writeAtomic(path, bytes.NewReader(*c.local.Load())); err != nil {
		return errZChangeSave
	}
	return nil
}

func (c *zTurnChanges) load() (*zChangeData, error) {
	var raw []byte
	if b := c.local.Load(); b != nil {
		raw = *b
	} else {
		path := c.path()
		if path == "" {
			return nil, errZChangeRead
		}
		f, err := os.Open(path)
		if os.IsNotExist(err) {
			f, err = os.Open(path + ".undone")
		}
		if err != nil {
			return nil, errZChangeRead
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, 24<<20))
		if err != nil {
			return nil, errZChangeRead
		}
	}
	var d zChangeData
	header, diff, ok := bytes.Cut(raw, []byte{'\n'})
	if !ok || shaText(raw) != c.ID || json.Unmarshal(header, &d) != nil || !filepath.IsAbs(d.Root) || !d.parse(diff) || len(d.files) != c.Count {
		return nil, errZChangeRead
	}
	return &d, nil
}

// -z makes paths with spaces and tabs unambiguous. Using a single diff keeps
// the numstat entries and patch sections in the same order.
func (d *zChangeData) parse(raw []byte) bool {
	stats, patch, ok := bytes.Cut(raw, []byte{0, 0})
	if !ok || !bytes.HasPrefix(patch, []byte("diff --git ")) {
		return false
	}
	d.patch = patch
	for _, line := range bytes.Split(stats, []byte{0}) {
		fields := bytes.SplitN(line, []byte{'\t'}, 3)
		if len(fields) != 3 || len(fields[2]) == 0 {
			return false
		}
		f := zChangeFile{Path: string(fields[2]), Binary: string(fields[0]) == "-"}
		if !f.Binary {
			add, e1 := strconv.Atoi(string(fields[0]))
			del, e2 := strconv.Atoi(string(fields[1]))
			if e1 != nil || e2 != nil || add < 0 || del < 0 {
				return false
			}
			f.Added, f.Deleted = add, del
		}
		if len(patch) == 0 {
			return false
		}
		f.start = len(d.patch) - len(patch)
		n := bytes.Index(patch, []byte("\ndiff --git "))
		if n < 0 {
			n = len(patch) - 1
		}
		patch = patch[n+1:]
		f.end = len(d.patch) - len(patch)
		d.files = append(d.files, f)
	}
	return len(patch) == 0
}

func (g *zCodeGit) revision(ctx context.Context) string {
	branch, _ := g.gitCmd(ctx, g.root, "", nil, "symbolic-ref", "-q", "HEAD")
	head, _ := g.gitCmd(ctx, g.root, "", nil, "rev-parse", "--verify", "HEAD")
	return string(branch) + string(head)
}

// Reject links, git metadata and non-regular objects even when a patch would
// apply cleanly. Include permissions and raw bytes, including line endings.
func zChangeStamp(root *os.Root, path string) (string, error) {
	name, err := filepath.Localize(path)
	if err != nil || !filepath.IsLocal(name) || !reviewable(path, 4096, false) {
		return "", errZUndoUnsafe
	}
	part := ""
	for _, p := range strings.Split(path, "/") {
		if strings.EqualFold(p, ".git") {
			return "", errZUndoUnsafe
		}
		part = filepath.Join(part, p)
		info, e := root.Lstat(part)
		if os.IsNotExist(e) {
			return "missing", nil
		}
		if e != nil || info.Mode()&os.ModeSymlink != 0 || part == name && !info.Mode().IsRegular() {
			return "", errZUndoUnsafe
		}
	}
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errZUndoUnsafe
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%o:%x", info.Mode().Perm(), h.Sum(nil)), nil
}

// An isolated index keeps line endings and raw file contents intact, even for
// filters, subdirectories and folders that do not have their own repository.
func (g *zCodeGit) initReviewRepo(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "sshsail-review-*")
	if err != nil {
		return err
	}
	g.temp = dir
	if rel, e := filepath.Rel(g.root, dir); e == nil && filepath.IsLocal(rel) {
		return errZChangeSave
	}
	if _, err = g.gitCmd(ctx, g.root, "", nil, "init", "--bare", "--quiet", dir); err != nil {
		return err
	}
	g.objects = []string{"GIT_DIR=" + dir, "GIT_WORK_TREE=" + g.root}
	if err = os.MkdirAll(filepath.Join(dir, "info"), 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "info", "attributes"), []byte("* -text -filter -ident -working-tree-encoding -eol\n"), 0600)
}

// Read tracked and non-ignored names from the user's checkout, but never
// write to its index or include files above the chosen folder.
func (g *zCodeGit) reviewTree(ctx context.Context, modes map[string]os.FileMode) (string, error) {
	args := []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "."}
	index := ""
	if _, err := g.gitCmd(ctx, g.root, "", nil, "rev-parse", "--show-toplevel"); err != nil {
		index = "base"
	}
	if g.tree == "" {
		// A later .gitignore edit must not turn existing files into additions.
		ignored, e := g.gitCmd(ctx, g.root, index, nil, "ls-files", "-z", "--others", "--ignored", "--directory", "--exclude-standard", "--", ".")
		if e != nil {
			return "", e
		}
		for b := range bytes.SplitSeq(ignored, []byte{0}) {
			if len(b) > 0 {
				modes[strings.TrimSuffix(string(b), "/")] = os.ModeDir
			}
		}
	}
	names, err := g.gitCmd(ctx, g.root, index, nil, args...)
	if err != nil {
		return "", err
	}
	r, err := os.OpenRoot(g.root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	var paths bytes.Buffer
	var size int64
	seen := make(map[string]bool)
files:
	for b := range bytes.SplitSeq(names, []byte{0}) {
		file := string(b)
		if file == "" || seen[file] {
			continue
		}
		name, e := filepath.Localize(file)
		if e != nil {
			return "", errZChangeSave
		}
		for p := file; p != "."; p = path.Dir(p) {
			if modes[p].IsDir() {
				continue files
			}
		}
		info, e := r.Lstat(name)
		if os.IsNotExist(e) || e == nil && info.IsDir() {
			continue
		}
		if e != nil || ctx.Err() != nil || !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return "", errZChangeSave
		}
		size += info.Size()
		if len(seen) >= 50000 || size > 256<<20 {
			return "", errZChangeSave
		}
		seen[file] = true
		if g.tree == "" {
			modes[file] = info.Mode()
		}
		paths.Write(b)
		paths.WriteByte(0)
	}
	// Reuse the index for untouched files, including in large repositories.
	if g.tree != "" {
		for name, mode := range modes {
			if !mode.IsDir() && !seen[name] {
				paths.WriteString(name)
				paths.WriteByte(0)
			}
		}
	}
	if _, err = g.gitCmd(ctx, g.root, "base", paths.Bytes(), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
		return "", err
	}
	out, err := g.gitCmd(ctx, g.root, "base", nil, "write-tree")
	return strings.TrimSpace(string(out)), err
}

func (t zCodeTask) reviewRepo(ctx context.Context, modes map[string]os.FileMode) (*zCodeGit, error) {
	if ctx.Err() != nil || !filepath.IsAbs(t.directory) {
		return nil, nil
	}
	bin, err := exec.LookPath("git")
	if err != nil {
		return nil, nil
	}
	if t.defaultDir {
		if err := os.MkdirAll(t.directory, 0700); err != nil {
			return nil, err
		}
		if info, e := os.Lstat(t.directory); e != nil || !info.IsDir() {
			return nil, errZChangeSave
		}
	}
	root, err := filepath.EvalSymlinks(t.directory)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	data, _ := dataDirectory()
	if resolved, e := filepath.EvalSymlinks(data); e == nil {
		data = resolved
	}
	if rel, e := filepath.Rel(root, data); root == home || filepath.Dir(root) == root || e == nil && filepath.IsLocal(rel) {
		return nil, nil
	}
	g := &zCodeGit{root: root, git: bin}
	if err = g.initReviewRepo(ctx); err == nil {
		g.tree, err = g.reviewTree(ctx, modes)
	}
	if err != nil {
		os.RemoveAll(g.temp)
		return nil, err
	}
	return g, nil
}

// Capture outside the scheduler: the lead can edit the main checkout even
// without workers or when the reply is interrupted.
func (t zCodeTask) runWithChanges(ctx context.Context, progress func(zCodeEvent)) (zCodeResult, error) {
	modes := make(map[string]os.FileMode)
	g, err := t.reviewRepo(ctx, modes)
	var d zChangeData
	if g != nil {
		defer os.RemoveAll(g.temp)
		d = zChangeData{Root: g.root, Revision: g.revision(ctx), Nonce: rand.Text()}
	}
	result, runErr := t.run(ctx, progress)
	if g != nil {
		result.changes, err = d.finish(context.WithoutCancel(ctx), g, modes)
	}
	result.changeFailed = err != nil
	return result, runErr
}

func (d *zChangeData) finish(ctx context.Context, g *zCodeGit, modes map[string]os.FileMode) (*zTurnChanges, error) {
	after, err := g.reviewTree(ctx, modes)
	if err != nil {
		return nil, errZChangeSave
	}
	if after == g.tree {
		return nil, nil
	}
	raw, err := g.gitCmd(ctx, g.root, "base", nil, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--binary", "--full-index", "--src-prefix=a/", "--dst-prefix=b/", "--numstat", "-z", "--patch", g.tree, after)
	if err != nil || !d.parse(raw) {
		return nil, errZChangeSave
	}
	c := &zTurnChanges{Count: len(d.files)}
	root, err := os.OpenRoot(g.root)
	if err != nil {
		return nil, errZChangeSave
	}
	defer root.Close()
	for _, f := range d.files {
		c.Added += f.Added
		c.Deleted += f.Deleted
		stamp, e := zChangeStamp(root, f.Path)
		section := d.patch[f.start:f.end]
		header, _, _ := bytes.Cut(section, []byte("\n@@ "))
		mode, existed := modes[f.Path]
		if !existed {
			mode = os.ModeIrregular
		}
		deleted := bytes.Contains(header, []byte("\ndeleted file mode "))
		if e == nil && deleted == (stamp == "missing") && (!existed || mode.IsRegular()) && !bytes.Contains(header, []byte("mode 120000")) {
			d.Before = append(d.Before, mode)
			d.Stamps = append(d.Stamps, stamp)
		}
	}
	_, err = g.gitCmd(ctx, g.root, "base", nil, "diff", "--quiet", "--no-ext-diff", after, "--")
	if err != nil || len(d.Stamps) != len(d.files) || d.Revision != g.revision(ctx) {
		d.Stamps = nil
	}
	header, err := json.Marshal(d)
	if err != nil || len(header)+len(raw)+1 > 24<<20 {
		return nil, errZChangeSave
	}
	raw = append(append(header, '\n'), raw...)
	c.local.Store(&raw)
	c.ID = shaText(raw)
	return c, nil
}

func (c *zTurnChanges) isUndone() bool {
	if c.undone.Load() {
		return true
	}
	if path := c.path(); path != "" {
		_, err := os.Stat(path + ".undone")
		return err == nil
	}
	return false
}

// Revalidate the saved patch, branch and every affected path on confirmation.
func (c *zTurnChanges) undo(ctx context.Context, apply bool) (blocked []string, result error) {
	if apply {
		lock, err := filelock.WriteContext(ctx, chatFile()+".lock")
		if err != nil {
			return nil, errZUndoApply
		}
		defer lock.Close()
	}
	if c.isUndone() {
		return nil, errZUndoChanged
	}
	d, err := c.load()
	if err != nil {
		return nil, err
	}
	if len(d.Stamps) != len(d.files) || len(d.Before) != len(d.files) || len(d.files) == 0 {
		return nil, errZUndoUnsafe
	}
	bin, err := exec.LookPath("git")
	if err != nil {
		return nil, errZUndoUnsafe
	}
	g := &zCodeGit{root: d.Root, git: bin}
	if g.revision(ctx) != d.Revision {
		return nil, errZUndoChanged
	}
	err = g.initReviewRepo(ctx)
	defer os.RemoveAll(g.temp)
	if err != nil {
		return nil, errZUndoUnsafe
	}
	root, err := os.OpenRoot(d.Root)
	if err != nil {
		return nil, errZUndoChanged
	}
	defer root.Close()
	var conflicts []string
	for i, f := range d.files {
		stamp, e := zChangeStamp(root, f.Path)
		if e != nil || stamp != d.Stamps[i] {
			conflicts = append(conflicts, f.Path)
		}
	}
	if len(conflicts) > 0 {
		return conflicts, errZUndoChanged
	}
	args := []string{"apply", "--reverse", "--whitespace=nowarn"}
	if _, err = g.gitCmd(ctx, d.Root, "base", d.patch, append(args, "--check", "-")...); err != nil || ctx.Err() != nil {
		return nil, errZUndoChanged
	}
	if !apply {
		return nil, nil
	}

	// Git normally recreates private files using the process umask. Reverse
	// only in a private staging area, then restore original permissions.
	tmp := ".sshsail-undo-" + rand.Text()
	if root.Mkdir(tmp, 0700) != nil {
		return nil, errZUndoApply
	}
	clean := true
	defer func() {
		if clean {
			root.RemoveAll(tmp)
		}
	}()
	work := filepath.Join(tmp, "files")
	if root.Mkdir(work, 0700) != nil {
		return nil, errZUndoApply
	}
	for i, f := range d.files {
		if d.Stamps[i] == "missing" {
			continue
		}
		name := filepath.FromSlash(f.Path)
		dest := filepath.Join(work, name)
		if root.MkdirAll(filepath.Dir(dest), 0700) != nil {
			return nil, errZUndoApply
		}
		in, e := root.Open(name)
		if e != nil {
			return nil, errZUndoApply
		}
		out, e := root.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			_, e = io.Copy(out, in)
			e = errors.Join(e, out.Close())
		}
		in.Close()
		if e != nil {
			return nil, errZUndoApply
		}
	}
	stage := filepath.Join(d.Root, work)
	g.objects[1] = "GIT_WORK_TREE=" + stage
	if _, err = g.gitCmd(ctx, stage, "base", d.patch, append(args, "-")...); err != nil {
		return nil, errZUndoApply
	}
	for i, f := range d.files {
		if d.Before[i].IsRegular() {
			name := filepath.FromSlash(f.Path)
			if root.Chmod(filepath.Join(work, name), d.Before[i].Perm()) != nil || root.MkdirAll(filepath.Dir(name), 0700) != nil {
				return nil, errZUndoApply
			}
		}
	}
	if ctx.Err() != nil || g.revision(ctx) != d.Revision {
		return nil, errZUndoChanged
	}
	path := c.path()
	persisted := c.local.Load() == nil
	if persisted && os.Rename(path, path+".undone") != nil {
		return nil, errZUndoApply
	}
	// Keep originals on the same volume until the entire set succeeds.
	var rollback []func() error
	defer func() {
		if c.undone.Load() {
			return
		}
		for i := len(rollback) - 1; i >= 0; i-- {
			if rollback[i]() != nil {
				clean = false
			}
		}
		if !clean {
			blocked, result = []string{filepath.Join(d.Root, tmp)}, errZUndoRecover
		} else if persisted && os.Rename(path+".undone", path) != nil {
			result = errZUndoApply
		}
	}()
	for i, f := range d.files {
		name := filepath.FromSlash(f.Path)
		if d.Stamps[i] != "missing" {
			old := filepath.Join(tmp, "originals", name)
			if root.MkdirAll(filepath.Dir(old), 0700) != nil || root.Rename(name, old) != nil {
				return nil, errZUndoApply
			}
			rollback = append(rollback, func() error {
				if _, e := root.Lstat(name); !os.IsNotExist(e) {
					return errZUndoChanged
				}
				return root.Rename(old, name)
			})
			if stamp, e := zChangeStamp(root, filepath.ToSlash(old)); e != nil || stamp != d.Stamps[i] {
				return []string{f.Path}, errZUndoChanged
			}
		}
		if d.Before[i].IsRegular() {
			if root.Link(filepath.Join(work, name), name) != nil {
				return nil, errZUndoApply
			}
			rollback = append(rollback, func() error {
				info, e := root.Lstat(name)
				source, err := root.Lstat(filepath.Join(work, name))
				if e != nil || err != nil || !os.SameFile(info, source) {
					return errZUndoChanged
				}
				return root.Remove(name)
			})
		}
	}
	c.undone.Store(true)
	return nil, nil
}
