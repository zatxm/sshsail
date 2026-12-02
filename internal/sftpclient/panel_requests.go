package sftpclient

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
)

type panelAction struct {
	result Result
	apply  func(Remote, uint64, *Result) error
}

func (w *Worker) submit(r Result, apply func(Remote, uint64, *Result) error) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closedLocked() {
		return false
	}
	select {
	case w.requests <- panelAction{r, apply}:
		return true
	default:
		return false
	}
}

func (w *Worker) listing(name string, id uint64, prefetch, completion bool) bool {
	r := Result{Operation: OperationList, Path: name, ListID: id, Background: prefetch, NamesOnly: completion}
	return w.submit(r, func(c Remote, gen uint64, r *Result) error {
		var err error
		r.Path, r.Entries, err = w.readListing(c, name, gen, completion)
		r.Approximate = IsSCP(c)
		_, links := c.(remoteLinks)
		if err == nil && links && !completion && slices.ContainsFunc(r.Entries, Entry.IsLink) {
			r.LinksPending = true
			r.links = &linkJob{client: c, entries: slices.Clone(r.Entries), directory: r.Path, listID: id, generation: gen, background: prefetch, approximate: r.Approximate}
		}
		return err
	})
}
func (w *Worker) List(name string) bool                      { return w.listing(name, 0, false, false) }
func (w *Worker) ListWithID(name string, id uint64) bool     { return w.listing(name, id, false, false) }
func (w *Worker) ListNames(name string) bool                 { return w.listing(name, 0, false, true) }
func (w *Worker) Prefetch(name string) bool                  { return w.listing(name, 0, true, false) }
func (w *Worker) PrefetchWithID(name string, id uint64) bool { return w.listing(name, id, true, false) }

func (w *Worker) applyPath(op Operation, name string, fn func(Remote, string) error) bool {
	r := Result{Operation: op, Path: name}
	return w.submit(r, func(c Remote, _ uint64, _ *Result) error {
		return fn(c, name)
	})
}
func (w *Worker) CreateDirectory(name string) bool {
	return w.applyPath(OperationCreateDirectory, name, createDirectory)
}
func (w *Worker) CreateDirectories(name string) bool {
	return w.applyPath(OperationCreateDirectory, name, createDirectories)
}
func (w *Worker) CreateFile(name string) bool {
	return w.applyPath(OperationCreateFile, name, createFile)
}
func (w *Worker) Rename(oldName, newName string) bool {
	r := Result{Operation: OperationRename, Path: oldName, Destination: newName}
	return w.submit(r, func(c Remote, _ uint64, _ *Result) error {
		return rename(c, oldName, newName)
	})
}
func (w *Worker) Symlink(link, target string) bool {
	r := Result{Operation: OperationSymlink, Path: link, Destination: target}
	return w.submit(r, func(c Remote, _ uint64, _ *Result) error {
		return symlink(c, link, target)
	})
}
func (w *Worker) MoveSelection(names []string, dir string) bool {
	names = slices.Clone(names)
	return w.submit(Result{Operation: OperationMoveSelection, Destination: dir}, func(c Remote, gen uint64, r *Result) error {
		var errs []error
		for _, name := range names {
			if w.canceled(gen) {
				return ErrCanceled
			}
			if err := rename(c, name, path.Join(dir, path.Base(name))); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			} else {
				r.Files++
			}
		}
		return errors.Join(errs...)
	})
}
func (w *Worker) deletePath(name string, tree, force bool) bool {
	op := OperationRemoveFile
	if tree {
		op = OperationRemoveDirectory
	}
	return w.submit(Result{Operation: op, Path: name}, func(c Remote, gen uint64, r *Result) error {
		if tree {
			n, err := w.removeDirectory(c, name, force, gen)
			r.Removed = n
			var partial *PartialRemoveError
			if errors.As(err, &partial) {
				r.Failures = partial.Failed
			} else if err != nil {
				r.Failures = 1
			}
			return err
		}
		done, err := removeFile(c, name, force)
		if done {
			r.Removed = 1
		}
		if err != nil {
			r.Failures = 1
		}
		return err
	})
}
func (w *Worker) RemoveFile(name string) bool           { return w.deletePath(name, false, false) }
func (w *Worker) RemoveFileForce(name string) bool      { return w.deletePath(name, false, true) }
func (w *Worker) RemoveDirectory(name string) bool      { return w.deletePath(name, true, false) }
func (w *Worker) RemoveDirectoryForce(name string) bool { return w.deletePath(name, true, true) }
func (w *Worker) Chmod(name string, mode fs.FileMode) bool {
	r := Result{Operation: OperationChmod, Path: name, Mode: mode}
	return w.submit(r, func(c Remote, _ uint64, _ *Result) error {
		return chmod(c, name, mode)
	})
}
func (w *Worker) ChmodSelection(names []string, mode fs.FileMode, recursive bool) bool {
	names = slices.Clone(names)
	return w.submit(Result{Operation: OperationChmodSelection, Mode: mode}, func(c Remote, gen uint64, r *Result) error {
		count, failed, err := w.chmodSelection(c, names, mode, recursive, gen)
		r.Files, r.Failures = count, failed
		return err
	})
}
func (w *Worker) Chown(name, user, group string) bool {
	r := Result{Operation: OperationChown, Path: name, Owner: user, Group: group}
	return w.submit(r, func(c Remote, gen uint64, _ *Result) error {
		return w.chown(c, name, user, group, gen)
	})
}
func (w *Worker) fileRead(op Operation, name string, limit int) bool {
	return w.submit(Result{Operation: op, Path: name}, func(c Remote, gen uint64, r *Result) error {
		data, err := w.readFileBytes(c, name, gen, limit)
		r.Data = data
		return err
	})
}
func (w *Worker) fileWrite(op Operation, name string, data []byte, revision Revision, limit int) bool {
	data = slices.Clone(data)
	return w.submit(Result{Operation: op, Path: name}, func(c Remote, gen uint64, r *Result) error {
		err := w.replaceDocumentBytes(c, name, data, revision, limit, gen)
		if err == nil {
			r.Data = data
		}
		return err
	})
}
func (w *Worker) OpenDocument(name string, limit int) bool {
	return w.fileRead(OperationOpenDocument, name, limit)
}
func (w *Worker) ReadDocument(name string) bool {
	return w.fileRead(OperationReadDocument, name, MaxEditFileBytes)
}
func (w *Worker) OpenBinary(name string) bool {
	return w.fileRead(OperationOpenBinary, name, MaxExternalEditBytes)
}
func (w *Worker) SaveDocument(name string, data []byte, v Revision, limit int) bool {
	return w.fileWrite(OperationSaveDocument, name, data, v, limit)
}
func (w *Worker) SaveBinary(name string, data []byte, v Revision) bool {
	return w.fileWrite(OperationSaveBinary, name, data, v, MaxExternalEditBytes)
}
func (w *Worker) OpenText(name string) bool {
	return w.submit(Result{Operation: OperationOpenText, Path: name}, func(c Remote, gen uint64, r *Result) error {
		doc, err := w.openText(c, name, gen)
		r.Document = doc
		return err
	})
}
func (w *Worker) SaveText(name, text string, v Revision, bom bool) bool {
	return w.submit(Result{Operation: OperationSaveText, Path: name}, func(c Remote, gen uint64, r *Result) error {
		doc, err := w.saveText(c, name, text, v, bom, gen)
		r.Document = doc
		return err
	})
}
func (w *Worker) StoreReport(text string) bool {
	return w.submit(Result{Operation: OperationStoreReport}, func(c Remote, gen uint64, r *Result) error {
		name, err := w.storeReport(c, text, gen)
		r.Path = name
		return err
	})
}
func (w *Worker) StoreReviewedText(name, text string, overwrite bool) bool {
	return w.submit(Result{Operation: OperationStoreText, Path: name}, func(c Remote, gen uint64, _ *Result) error {
		return w.storeReviewedText(c, name, text, overwrite, gen)
	})
}
