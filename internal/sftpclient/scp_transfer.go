package sftpclient

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/zatxm/sshsail/internal/scpclient"
)

type scpJob struct {
	worker     *Worker
	req        request
	generation uint64
	files      int
	bytes      int64
}

func (j *scpJob) ready() error {
	if j.req.id != 0 {
		if j.worker.holdWhilePaused(j.generation, j.req.id) {
			return nil
		}
	} else if !j.worker.canceled(j.generation) {
		return nil
	}
	return ErrCanceled
}

func (j *scpJob) progress(files int, bytes int) {
	j.files += files
	j.bytes += int64(bytes)
	j.worker.setProgress(j.req.id, j.files, j.bytes, 0)
}

func (j *scpJob) local(relative string) (string, error) {
	if relative == "." {
		return j.req.local, nil
	}
	return joinLocalWithin(j.req.local, relative)
}

func (j *scpJob) Dir(relative string, mode fs.FileMode, _ time.Time) error {
	if err := j.ready(); err != nil {
		return err
	}
	if relative == "." {
		return ensureLocalRoot(j.req.local, j.req.policy)
	}
	dir, err := j.local(relative)
	if err != nil {
		return err
	}
	return ensureLocalDirectory(dir, mode)
}

// SCP cannot resume at an offset. Stage each complete file next to its
// destination; another transfer of the same name has a separate staging file.
type incomingFile struct {
	job      *scpJob
	final    string
	stage    *os.File
	modified time.Time
	mode     fs.FileMode
}

func (j *scpJob) File(relative string, mode fs.FileMode, modified time.Time, size int64) (scpclient.FileWriter, error) {
	if err := j.ready(); err != nil {
		return nil, err
	}
	dst, err := j.local(relative)
	if err != nil {
		return nil, err
	}
	if relative == "." {
		j.worker.setTotals(j.req.id, 1, size)
	}
	f := &incomingFile{job: j, final: dst, modified: modified, mode: mode}
	info, err := os.Lstat(dst)
	switch {
	case err == nil:
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, dst)
		}
		if !info.Mode().IsRegular() || j.req.policy == ExistingFail {
			return nil, &ConflictError{Path: dst}
		}
		if j.req.policy == ExistingSkip {
			return f, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	parent := filepath.Dir(dst)
	if err = os.MkdirAll(parent, 0755); err != nil {
		return nil, err
	}
	f.stage, err = os.CreateTemp(parent, ".sshsail-scp-*.part")
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (f *incomingFile) Write(b []byte) (int, error) {
	if err := f.job.ready(); err != nil {
		return 0, err
	}
	n := len(b)
	var err error
	if f.stage != nil {
		n, err = f.stage.Write(b)
	}
	f.job.progress(0, n)
	return n, err
}

func (f *incomingFile) Commit() error {
	if f.stage != nil {
		tmp := f.stage.Name()
		defer os.Remove(tmp)
		err := f.stage.Chmod(f.mode.Perm())
		if err == nil && f.job.worker.preserveTimes() && !f.modified.IsZero() {
			_ = os.Chtimes(tmp, f.modified, f.modified)
		}
		if err == nil {
			err = f.stage.Sync()
		}
		closeErr := f.stage.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		// A file can appear after its header and before the transfer finishes.
		if f.job.req.policy == ExistingFail || f.job.req.policy == ExistingSkip {
			err = moveLocal(tmp, f.final, false)
			if errors.Is(err, fs.ErrExist) {
				if f.job.req.policy == ExistingFail {
					return &ConflictError{Path: f.final}
				}
				err = nil
			}
		} else {
			err = moveLocal(tmp, f.final, true)
		}
		if err != nil {
			return err
		}
	}
	f.job.progress(1, 0)
	return nil
}

func (f *incomingFile) Abort() {
	if f.stage != nil {
		f.stage.Close()
		os.Remove(f.stage.Name())
	}
}

func (w *Worker) scpDownload(r *scpRemote, req request, gen uint64) (int, int64, int64, error) {
	job := &scpJob{worker: w, req: req, generation: gen}
	stats, err := r.client.Download(req.remote, req.recursive, job)
	return stats.Files, stats.Bytes, 0, err
}

type outgoingFile struct {
	file *os.File
	job  *scpJob
}

func (f outgoingFile) Read(b []byte) (int, error) {
	if err := f.job.ready(); err != nil {
		return 0, err
	}
	n, err := f.file.Read(b)
	if n > 0 {
		f.job.progress(0, n)
	}
	return n, err
}

func (j *scpJob) send(s *scpclient.Sender, item transferEntry, name string, keepTime bool) error {
	if err := j.ready(); err != nil {
		return err
	}
	var stamp time.Time
	if keepTime {
		stamp = item.info.ModTime()
	}
	if item.info.IsDir() {
		return s.EnterDir(name, item.info.Mode(), stamp)
	}
	f, err := os.Open(item.source)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, item.info) || info.Size() != item.info.Size() {
		return fmt.Errorf("%w: %s", scpclient.ErrSourceChanged, item.source)
	}
	if err = s.File(name, info.Mode(), stamp, info.Size(), outgoingFile{f, j}); err != nil {
		return err
	}
	j.progress(1, 0)
	return nil
}

func (w *Worker) scpUpload(r *scpRemote, req request, gen uint64) (int, int64, int64, error) {
	target := path.Clean(req.remote)
	name := path.Base(target)
	if name == "/" || name == "." || name == ".." {
		return 0, 0, 0, fs.ErrInvalid
	}
	tree, err := localTransferSource().plan(req.local, req.recursive, func() bool { return w.stopped(gen, req.id) })
	if err != nil {
		return 0, 0, 0, err
	}
	files, bytes := tree.files, tree.bytes
	root := tree.entries[0].info
	if req.requireDirectory && !root.IsDir() {
		return 0, 0, 0, fs.ErrInvalid
	}
	w.setTotals(req.id, files, bytes)
	if err := w.removeApprovedUploadDirectory(r, req, gen); err != nil {
		return 0, 0, 0, err
	}
	if req.requireDirectory {
		if !w.holdWhilePaused(gen, req.id) {
			return 0, 0, 0, ErrCanceled
		}
		mkdir := func(name string) error {
			return creationError(r, name, r.change("mkdir -- {}", name))
		}
		if err := prepareUploadDirectory(r, target, mkdir, req.rebuildDirectory == nil); err != nil {
			return 0, 0, 0, err
		}
	} else {
		dst, err := r.Lstat(target)
		switch {
		case err == nil:
			if dst.Mode()&fs.ModeSymlink != 0 {
				return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, target)
			}
			if dst.IsDir() != root.IsDir() || req.policy == ExistingFail {
				conflict := &ConflictError{Path: target}
				if dst.IsDir() {
					conflict.directory = dst
				}
				return 0, 0, 0, conflict
			}
			if req.policy == ExistingSkip {
				w.setProgress(req.id, files, bytes, bytes)
				return files, bytes, bytes, nil
			}
		case !errors.Is(err, fs.ErrNotExist):
			return 0, 0, 0, err
		}
	}
	job := scpJob{worker: w, req: req, generation: gen}
	keepTime := w.preserveTimes()
	err = r.client.Upload(path.Dir(target), root.IsDir(), func(out *scpclient.Sender) error {
		if !root.IsDir() {
			return job.send(out, tree.entries[0], name, keepTime)
		}
		if err := job.send(out, tree.entries[0], name, keepTime); err != nil {
			return err
		}
		// The source was inspected in directory order. Reuse
		// this plan for the wire stream and the subsequent link creation.
		current := "."
		for _, entry := range tree.entries[1:] {
			if entry.link != "" {
				continue
			}
			parent := path.Dir(entry.relative)
			for current != parent {
				if current == "." {
					return fs.ErrInvalid
				}
				if err := out.LeaveDir(); err != nil {
					return err
				}
				current = path.Dir(current)
			}
			if err := job.send(out, entry, path.Base(entry.relative), keepTime); err != nil {
				return err
			}
			if entry.info.IsDir() {
				current = entry.relative
			}
		}
		return nil
	})
	if err == nil {
		for _, entry := range tree.entries[1:] {
			if entry.link == "" {
				continue
			}
			if err = job.ready(); err != nil {
				break
			}
			destination, pathErr := joinRemoteWithin(target, entry.relative)
			if pathErr != nil {
				return job.files, job.bytes, 0, pathErr
			}
			if err = putRemoteLink(r, destination, entry.link, req.policy); err != nil {
				break
			}
		}
	}
	return job.files, job.bytes, 0, err
}
