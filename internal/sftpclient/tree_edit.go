package sftpclient

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
)

const maxRemoveDepth = 96

var (
	errRemoveLimit = errors.New("sftp: removal tree is too large")
	errChmodLimit  = errors.New("sftp: permission change tree is too large")
)

type PartialChmodError struct {
	Failed int
	First  error
}
type PartialRemoveError struct {
	Failed int
	First  error
}

func partialMessage(action string, count int, cause error) string {
	message := fmt.Sprintf("sftp: %s failed for %d items", action, count)
	if cause != nil {
		message += ": " + cause.Error()
	}
	return message
}
func (e *PartialRemoveError) Error() string { return partialMessage("remove", e.Failed, e.First) }
func (e *PartialRemoveError) Unwrap() error { return e.First }
func (e *PartialChmodError) Error() string  { return partialMessage("chmod", e.Failed, e.First) }
func (e *PartialChmodError) Unwrap() error  { return e.First }
func IsFatalRemoveError(err error) bool {
	return errors.Is(err, ErrCanceled) || errors.Is(err, ErrPathTraversal) || errors.Is(err, errRemoveLimit)
}

// Both rmdir and restrictive chmod must visit directories after their children.
type treeEdit struct {
	worker                   *Worker
	remote                   Remote
	generation               uint64
	remove, force            bool
	mode                     fs.FileMode
	changed, failed, visited int
	first                    error
}

func (t *treeEdit) failure(name string, err error) error {
	t.failed++
	if t.first == nil {
		t.first = fmt.Errorf("%s: %w", name, err)
	}
	if t.remove && !t.force {
		return t.first
	}
	return nil
}

func (t *treeEdit) apply(name string, dir bool) error {
	if t.worker.canceled(t.generation) {
		return ErrCanceled
	}
	var err error
	switch {
	case !t.remove:
		err = chmod(t.remote, name, t.mode)
	case !dir:
		_, err = removeFile(t.remote, name, t.force)
	default:
		op, ok := t.remote.(remoteDirectoryRemover)
		if ok {
			err = op.RemoveDirectory(name)
		} else {
			err = ErrUnsupported
		}
		if t.force && IsPathNotFound(err) {
			err = nil
		}
	}
	if err != nil {
		return t.failure(name, err)
	}
	t.changed++
	return nil
}

func (t *treeEdit) visit(name string, mode fs.FileMode, depth int) error {
	if t.worker.canceled(t.generation) {
		return ErrCanceled
	}
	if mode.IsDir() && depth > maxRemoveDepth {
		if t.remove {
			return errRemoveLimit
		}
		return errChmodLimit
	}
	if mode&fs.ModeSymlink != 0 && !t.remove {
		return nil
	}
	if mode.Type() != fs.ModeDir {
		return t.apply(name, false)
	}
	files, err := t.remote.ReadDir(name)
	if err != nil {
		if t.remove {
			if IsPathNotFound(err) {
				t.changed++
				return nil
			}
			// rmdir can succeed on an unreadable but empty directory.
			if t.worker.canceled(t.generation) {
				return ErrCanceled
			}
			if op, ok := t.remote.(remoteDirectoryRemover); ok && op.RemoveDirectory(name) == nil {
				t.changed++
				return nil
			}
		}
		return t.failure(name, err)
	}
	for _, f := range files {
		if f == nil {
			continue
		}
		if t.worker.canceled(t.generation) {
			return ErrCanceled
		}
		t.visited++
		if t.visited > maxTransferItems {
			if t.remove {
				return errRemoveLimit
			}
			return errChmodLimit
		}
		leaf := f.Name()
		if !safeRemoteName(leaf) {
			return fmt.Errorf("%w: %q", ErrPathTraversal, leaf)
		}
		child := path.Join(name, leaf)
		mode := f.Mode()
		if mode.Type() == fs.ModeDir {
			// A listed directory may have been replaced by a symlink before descent.
			info, err := t.remote.(remoteLinker).Lstat(child)
			if err != nil {
				if t.remove && t.force && IsPathNotFound(err) {
					t.changed++
					continue
				}
				if stop := t.failure(child, err); stop != nil {
					return stop
				}
				continue
			}
			mode = info.Mode()
		}
		if err := t.visit(child, mode, depth+1); err != nil {
			return err
		}
	}
	return t.apply(name, true)
}

// Check every parent before using the recursive remover. User approval is
// tied to the displayed directory, including its observed mode and mtime.
func (w *Worker) removeApprovedUploadDirectory(r Remote, req request, gen uint64) error {
	if req.rebuildDirectory == nil {
		return nil
	}
	name := path.Clean(req.remote)
	if !path.IsAbs(name) || name == "/" || w.stopped(gen, req.id) {
		return fs.ErrInvalid
	}
	stat, ok := r.(remoteLinker)
	if !ok {
		return ErrUnsupported
	}
	for dir := path.Dir(name); dir != "/"; dir = path.Dir(dir) {
		info, err := stat.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrPathTraversal, dir)
		}
	}
	info, err := stat.Lstat(name)
	if IsPathNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode() != req.rebuildDirectory.Mode() || !info.ModTime().Equal(req.rebuildDirectory.ModTime()) {
		return fmt.Errorf("sftp: destination directory changed: %s", name)
	}
	if _, ok := r.(remoteDirectoryRemover); !ok {
		return ErrUnsupported
	}
	job := treeEdit{worker: w, remote: r, generation: gen, remove: true}
	return job.visit(name, info.Mode(), 0)
}

func (w *Worker) removeDirectory(r Remote, name string, force bool, gen uint64) (int, error) {
	if name == "" {
		return 0, fs.ErrInvalid
	}
	stat, ok := r.(remoteLinker)
	if !ok {
		return 0, ErrUnsupported
	}
	info, err := stat.Lstat(name)
	if err != nil {
		if force && IsPathNotFound(err) {
			return 1, nil
		}
		return 0, err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		if !info.IsDir() {
			return 0, fs.ErrInvalid
		}
		if _, ok := r.(remoteDirectoryRemover); !ok {
			return 0, ErrUnsupported
		}
	}
	job := treeEdit{worker: w, remote: r, generation: gen, remove: true, force: force}
	err = job.visit(name, info.Mode(), 0)
	if err == nil && job.failed != 0 {
		err = &PartialRemoveError{job.failed, job.first}
	}
	return job.changed, err
}

func (w *Worker) chmodSelection(r Remote, paths []string, mode fs.FileMode, recursive bool, gen uint64) (int, int, error) {
	job := treeEdit{worker: w, remote: r, generation: gen, mode: mode}
	stat, ok := r.(remoteLinker)
	for _, name := range paths {
		if w.canceled(gen) {
			return job.changed, job.failed, ErrCanceled
		}
		var err error
		switch {
		case !recursive:
			err = job.apply(name, false)
		case name == "":
			err = job.failure(name, fs.ErrInvalid)
		case !ok:
			err = job.failure(name, ErrUnsupported)
		default:
			info, statErr := stat.Lstat(name)
			if statErr != nil {
				err = job.failure(name, statErr)
			} else {
				err = job.visit(name, info.Mode(), 0)
			}
		}
		if err != nil {
			return job.changed, job.failed, err
		}
	}
	if job.failed != 0 {
		return job.changed, job.failed, &PartialChmodError{job.failed, job.first}
	}
	return job.changed, 0, nil
}
