package sftpclient

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"
)

// Destinations on a worker share one remote namespace. Local destinations
// share the process namespace, including downloads from different hosts.
var activeDestinations sync.Map

type stageKey struct {
	host *Worker
	path string
}

func reserveStage(host *Worker, name string) (func(), error) {
	if host == nil {
		var err error
		name, err = filepath.Abs(name)
		if err != nil {
			return nil, err
		}
	} else {
		name = path.Clean(name)
	}
	k := stageKey{host, name}
	if _, busy := activeDestinations.LoadOrStore(k, struct{}{}); busy {
		return nil, fmt.Errorf("sftp: transfer already writing %s", name)
	}
	return func() { activeDestinations.Delete(k) }, nil
}

type fileProbe func(string) (fs.FileInfo, error)

func existing(probe fileProbe, name string) (fs.FileInfo, bool, error) {
	info, err := probe(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return info, err == nil, err
}

func remoteLstat(r transferRemote, name string) (fs.FileInfo, bool, error) {
	return existing(r.Lstat, name)
}
func localLstat(name string) (fs.FileInfo, bool, error) { return existing(os.Lstat, name) }

// Inspect both ends before opening a writable handle. Links are copied by the
// directory walker; a link in place of a regular file is never followed here.
func fileAt(probe fileProbe, name string) (fs.FileInfo, error) {
	info, _, err := existing(probe, name)
	if err != nil {
		return nil, err
	}
	if info != nil && !info.Mode().IsRegular() {
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s", ErrSymbolicLink, name)
		}
		return nil, &ConflictError{Path: name}
	}
	return info, nil
}

type stagePlan struct {
	name                  string
	exists, replace, skip bool
}

func planStage(probe fileProbe, dst, source string, local bool, policy ExistingPolicy) (stagePlan, error) {
	var plan stagePlan
	final, err := fileAt(probe, dst)
	if err != nil {
		return plan, err
	}
	plan.replace = final != nil
	if plan.replace {
		switch policy {
		case ExistingFail:
			return plan, &ConflictError{Path: dst}
		case ExistingSkip:
			plan.skip = true
			return plan, nil
		}
	}
	if local {
		plan.name = localPartialPath(dst)
	} else {
		plan.name = remotePartialPath(dst, source)
	}
	info, err := fileAt(probe, plan.name)
	plan.exists = info != nil
	return plan, err
}

func (s stagePlan) flags() int {
	if s.exists {
		return os.O_RDWR
	}
	return os.O_RDWR | os.O_CREATE | os.O_EXCL
}

// Consult the opened handle for its size. A trusted offset is valid only for
// the source revision checked by the caller. Otherwise compare the prefix.
func (w *Worker) positionStage(s stagePlan, f TransferFile, src io.Reader, size, trusted int64, policy ExistingPolicy, gen, id uint64) (int64, error) {
	if !s.exists || policy != ExistingResume {
		return 0, nil
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	n := info.Size()
	if n < 0 || n > size {
		return 0, fmt.Errorf("%w: %s", ErrResumeMismatch, s.name)
	}
	if trusted <= 0 || trusted > n {
		if err := w.verifyPrefix(src, f, n, gen, id); err != nil {
			if errors.Is(err, ErrCanceled) {
				return 0, err
			}
			return 0, fmt.Errorf("%w: %s: %w", ErrResumeMismatch, s.name, err)
		}
		return n, nil
	}
	seeker, ok := src.(io.Seeker)
	if !ok {
		return 0, fmt.Errorf("sftp: source does not support resume")
	}
	if _, err := seeker.Seek(trusted, io.SeekStart); err != nil {
		return 0, err
	}
	if _, err := f.Seek(trusted, io.SeekStart); err != nil {
		return 0, err
	}
	if n != trusted {
		if err := f.Truncate(trusted); err != nil {
			return 0, err
		}
	}
	return trusted, nil
}

func (w *Worker) stageRequest(gen, id uint64, timeout time.Duration, op string, run func() error) (<-chan struct{}, error) {
	done := make(chan struct{})
	var err error
	go func() { defer close(done); err = run() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		if err != nil {
			return nil, fmt.Errorf("sftp %s: %w", op, err)
		}
		return nil, nil
	case <-timer.C:
		w.interruptIfAlone(gen, id)
		return done, fmt.Errorf("%w: %s", ErrUploadFinalizeTimeout, op)
	}
}

func supportsPosixRename(r any) bool {
	server, ok := r.(interface{ HasExtension(string) (string, bool) })
	if !ok {
		return true
	}
	revision, available := server.HasExtension(posixRenameExtension)
	return available && revision == "1"
}

// CommitRemote publishes a complete temporary file beside its destination.
func CommitRemote(r interface {
	Remote
	remoteRenamer
	remoteFileRemover
	PosixRename(string, string) error
}, stage, dst string, overwrite bool) error {
	if !overwrite {
		return creationError(r, dst, r.Rename(stage, dst))
	}
	if supportsPosixRename(r) {
		return r.PosixRename(stage, dst)
	}
	// V3 has no replace primitive. Keep the original until the new file is in
	// place. If a rollback fails, report where the original can be recovered.
	saved := path.Join(path.Dir(dst), ".sshsail-replace-"+rand.Text())
	if err := r.Rename(dst, saved); err != nil {
		return err
	}
	if err := r.Rename(stage, dst); err != nil {
		if restore := r.Rename(saved, dst); restore != nil {
			return fmt.Errorf("sftp: original at %s: %w", saved, errors.Join(err, restore))
		}
		return err
	}
	return r.Remove(saved)
}

func prepareDirectory(probe fileProbe, mkdir func(string) error, name string, exclusive bool) error {
	info, ok, err := existing(probe, name)
	if err != nil {
		return err
	}
	if !ok {
		return mkdir(name)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymbolicLink, name)
	}
	if exclusive || !info.IsDir() {
		conflict := &ConflictError{Path: name}
		if info.IsDir() {
			conflict.directory = info
		}
		return conflict
	}
	return nil
}
func prepareUploadDirectory(r interface {
	Remote
	remoteLinker
}, name string, mkdir func(string) error, allowEmpty bool) error {
	err := prepareDirectory(r.Lstat, mkdir, name, true)
	if !allowEmpty {
		return err
	}
	conflict, ok := errors.AsType[*ConflictError](err)
	if !ok || !conflict.IsDirectory() {
		return err
	}
	var empty bool
	var listErr error
	if scp, ok := r.(*scpRemote); ok {
		empty, listErr = scp.directoryEmpty(name)
	} else {
		var entries []fs.FileInfo
		entries, listErr = r.ReadDir(name)
		empty = len(entries) == 0
	}
	if listErr != nil {
		return fmt.Errorf("sftp: check destination %s: %w", name, listErr)
	}
	if !empty {
		return err
	}
	current, statErr := r.Lstat(name)
	if statErr != nil {
		return statErr
	}
	if !current.IsDir() || current.Mode() != conflict.directory.Mode() || !current.ModTime().Equal(conflict.directory.ModTime()) {
		return err
	}
	return nil
}

func ensureRemoteRoot(r transferRemote, name string, p ExistingPolicy) error {
	return prepareDirectory(r.Lstat, r.Mkdir, name, p == ExistingFail)
}
func ensureRemoteDirectory(r transferRemote, name string) error {
	return ensureRemoteRoot(r, name, ExistingReplace)
}
func ensureLocalRoot(name string, p ExistingPolicy) error {
	return prepareDirectory(os.Lstat, func(s string) error { return os.MkdirAll(s, 0755) }, name, p == ExistingFail)
}
func ensureLocalDirectory(name string, mode fs.FileMode) error {
	return prepareDirectory(os.Lstat, func(s string) error { return os.MkdirAll(s, mode.Perm()) }, name, false)
}

func (w *Worker) uploadStream(r transferRemote, open func() (io.ReadCloser, error), info fs.FileInfo, identity, dst string, policy ExistingPolicy, gen, id uint64, trusted int64, m progressSink) (written, resumed int64, err error) {
	release, err := reserveStage(w, dst)
	if err != nil {
		return 0, 0, err
	}
	var stage TransferFile
	var late <-chan struct{}
	owns := true
	defer func() {
		if late == nil {
			release()
			return
		}
		// A late write, rename or cleanup still owns this filename. A retry
		// must not open it until the server has returned the previous request.
		go func() {
			<-late
			if owns && stage != nil {
				_ = stage.Close()
			}
			release()
		}()
	}()
	s, err := planStage(r.Lstat, dst, identity, false, policy)
	if err != nil {
		return 0, 0, err
	}
	if s.skip {
		m.addResumed(info.Size())
		return info.Size(), info.Size(), nil
	}
	source, err := open()
	if err != nil {
		return 0, 0, err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	if ftp, ok := r.(interface {
		OpenUploadStage(string, bool) (TransferFile, error)
	}); ok {
		stage, err = ftp.OpenUploadStage(s.name, s.exists && policy == ExistingResume)
	} else {
		if s.exists && policy != ExistingResume {
			if err = r.Remove(s.name); err != nil {
				return 0, 0, err
			}
			s.exists = false
		}
		stage, err = r.OpenTransferFile(s.name, s.flags())
	}
	if err != nil {
		return 0, 0, err
	}
	defer func() {
		if !owns || late != nil {
			return
		}
		cleanup := func() error {
			e := stage.Close()
			if policy != ExistingResume && w.canceledByUser(id) && !w.canceled(gen) {
				e = errors.Join(e, r.Remove(s.name))
			}
			return e
		}
		if w.stopped(gen, id) {
			owns = false
			var e error
			late, e = w.stageRequest(gen, id, w.cancelGrace, "cancel", cleanup)
			if late == nil {
				err = errors.Join(err, e)
			}
		} else {
			err = errors.Join(err, cleanup())
		}
	}()
	resumed, err = w.positionStage(s, stage, source, info.Size(), trusted, policy, gen, id)
	if err != nil {
		return 0, 0, err
	}
	m.addResumed(resumed)
	n, err := w.uploadCopyTo(stage, source, gen, id, resumed, m)
	written = resumed + n
	var pending *pendingWrite
	if errors.As(err, &pending) {
		late = pending.done
		return written, resumed, ErrCanceled
	}
	timeout := w.finalizeTimeout
	if timeout <= 0 {
		timeout = uploadFinalizeTimeout
	}
	call := func(op string, run func() error) error {
		var e error
		late, e = w.stageRequest(gen, id, timeout, op, run)
		return e
	}
	if err != nil {
		if !w.canceled(gen) && (policy == ExistingResume || !w.canceledByUser(id)) {
			err = errors.Join(err, call("truncate", func() error { return stage.Truncate(written) }))
		}
		return written, resumed, err
	}
	if written != info.Size() {
		return written, resumed, fmt.Errorf("sftp: source size changed during upload of %s", dst)
	}
	if e := call("flush", stage.Sync); e != nil && !isUnsupportedSFTP(e) && !errors.Is(e, errors.ErrUnsupported) {
		return written, resumed, e
	}
	owns = false
	if err = call("close", stage.Close); err != nil {
		return written, resumed, err
	}
	if e := call("chmod", func() error { return r.Chmod(s.name, info.Mode().Perm()) }); errors.Is(e, ErrUploadFinalizeTimeout) {
		return written, resumed, e
	}
	if times, ok := r.(remoteChtimes); ok && w.preserveTimes() {
		if e := call("times", func() error { return times.Chtimes(s.name, info.ModTime(), info.ModTime()) }); errors.Is(e, ErrUploadFinalizeTimeout) {
			return written, resumed, e
		}
	}
	if !w.holdWhilePaused(gen, id) {
		if policy != ExistingResume && w.canceledByUser(id) && !w.canceled(gen) {
			late, _ = w.stageRequest(gen, id, w.cancelGrace, "cancel", func() error { return r.Remove(s.name) })
		}
		return written, resumed, ErrCanceled
	}
	err = call("rename", func() error { return CommitRemote(r, s.name, dst, s.replace) })
	return written, resumed, err
}

func (w *Worker) downloadFile(r transferRemote, src, dst string, mode fs.FileMode, mtime time.Time, size int64, policy ExistingPolicy, gen, id uint64, m progressSink) (written, resumed int64, err error) {
	release, err := reserveStage(nil, dst)
	if err != nil {
		return 0, 0, err
	}
	defer release()
	s, err := planStage(os.Lstat, dst, "", true, policy)
	if err != nil {
		return 0, 0, err
	}
	if s.skip {
		m.addResumed(size)
		return size, size, nil
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return 0, 0, err
	}
	source, err := r.OpenTransferFile(src, os.O_RDONLY)
	if err != nil {
		return 0, 0, err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	if s.exists && policy != ExistingResume {
		if err = os.Remove(s.name); err != nil {
			return 0, 0, err
		}
		s.exists = false
	}
	f, err := openLocalStage(s.name, s.flags())
	if err != nil {
		return 0, 0, err
	}
	defer func() {
		if f != nil {
			err = errors.Join(err, f.Close())
		}
	}()
	resumed, err = w.positionStage(s, f, source, size, 0, policy, gen, id)
	if err != nil {
		return 0, 0, err
	}
	m.addResumed(resumed)
	n, err := w.stream(f, source, gen, id, m, true)
	written = resumed + n
	if err != nil {
		return written, resumed, err
	}
	if written != size {
		return written, resumed, fmt.Errorf("sftp: source size changed during download of %s", src)
	}
	if err = f.Chmod(mode.Perm()); err == nil {
		err = f.Sync()
	}
	if err != nil {
		return written, resumed, err
	}
	err = f.Close()
	f = nil
	if err != nil {
		return written, resumed, err
	}
	if w.preserveTimes() && !mtime.IsZero() {
		_ = os.Chtimes(s.name, mtime, mtime)
	}
	if !w.holdWhilePaused(gen, id) {
		return written, resumed, ErrCanceled
	}
	err = moveLocal(s.name, dst, s.replace)
	if !s.replace && errors.Is(err, fs.ErrExist) {
		err = &ConflictError{Path: dst}
	}
	return written, resumed, err
}
