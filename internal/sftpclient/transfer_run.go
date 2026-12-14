package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
)

func (w *Worker) execute(req request, gen uint64) Result {
	out := Result{Operation: req.operation, TransferID: req.id, Path: req.remote, LocalPath: req.local, Destination: req.destination}
	if w.stopped(gen, req.id) {
		out.Err = ErrCanceled
		return out
	}
	r, err := w.remote(gen)
	switch {
	case err != nil:
		out.Err = err
	case req.operation == OperationRemoteCopy:
		out.Path = req.destination
		out.Files, out.Bytes, out.Resumed, out.Err = w.relay(r, req, gen)
	case req.remote == "" || req.local == "":
		out.Err = fs.ErrInvalid
	default:
		if scp, ok := r.(*scpRemote); ok {
			if req.operation == OperationUpload {
				out.Files, out.Bytes, out.Resumed, out.Err = w.scpUpload(scp, req, gen)
			} else {
				out.Files, out.Bytes, out.Resumed, out.Err = w.scpDownload(scp, req, gen)
			}
		} else if server, ok := r.(transferRemote); ok {
			out.Files, out.Bytes, out.Resumed, out.Err = w.transferPath(server, req, gen)
		} else {
			out.Bytes, out.Err = w.basicTransfer(r, req, gen)
			if out.Err == nil {
				out.Files = 1
			}
		}
	}
	if w.canceled(gen) && (!errors.Is(out.Err, ErrUploadFinalizeTimeout) || w.canceledByUser(req.id)) {
		out.Err = ErrCanceled
	}
	return out
}

func (w *Worker) transferPath(server transferRemote, req request, gen uint64) (int, int64, int64, error) {
	push := req.operation == OperationUpload
	side, root := remoteTransferSource(server), req.remote
	if push {
		side, root = localTransferSource(), req.local
	}
	tree, err := side.plan(root, req.recursive, func() bool { return w.stopped(gen, req.id) })
	if err != nil {
		return 0, 0, 0, err
	}
	info := tree.entries[0].info
	if req.requireDirectory && !info.IsDir() {
		return 0, 0, 0, fs.ErrInvalid
	}
	w.setTotals(req.id, tree.files, tree.bytes)
	if push && info.IsDir() {
		return w.uploadTree(server, req, gen, tree)
	}
	m := newFileSink(w, req.id, 0, 0)
	if push {
		w.setSourceModTime(req.id, info.ModTime())
		trust := int64(0)
		if req.trustedTotal == info.Size() && req.trustedModTime.Equal(info.ModTime()) {
			trust = req.trusted
		}
		_, _, err = w.uploadFile(server, root, req.remote, info, req.policy, gen, req.id, trust, m)
		if err == nil {
			m.fileFinished()
		}
	} else {
		err = w.receiveTree(tree, req.local, server, nil, req, gen, m)
	}
	files, n, res := m.counts()
	return files, n, res, err
}

func (w *Worker) uploadFile(server transferRemote, source, dst string, info fs.FileInfo, policy ExistingPolicy, gen, id uint64, trusted int64, m progressSink) (int64, int64, error) {
	return w.uploadStream(server, func() (io.ReadCloser, error) { return os.Open(source) }, info, source, dst, policy, gen, id, trusted, m)
}

// A nil destination writes to local storage. Both routes consume the same
// manifest and account for verified bytes across the whole selection.
func (w *Worker) receiveTree(tree transferTree, root string, src, dst transferRemote, req request, gen uint64, m *transferProgress) error {
	join := joinLocalWithin
	if dst != nil {
		join = joinRemoteWithin
	}
	for i, e := range tree.entries {
		if !w.holdWhilePaused(gen, req.id) {
			return ErrCanceled
		}
		name, err := join(root, e.relative)
		if err != nil {
			return err
		}
		switch {
		case e.info.IsDir():
			if dst != nil {
				p := ExistingReplace
				if i == 0 {
					p = req.policy
				}
				err = ensureRemoteRoot(dst, name, p)
			} else if i == 0 {
				err = ensureLocalRoot(name, req.policy)
			} else {
				err = ensureLocalDirectory(name, e.info.Mode())
			}
		case e.link != "":
			if dst == nil {
				err = putLocalLink(name, e.link, req.policy)
			} else {
				err = putRemoteLink(dst, name, e.link, req.policy)
			}
		default:
			if dst == nil {
				_, _, err = w.downloadFile(src, e.source, name, e.info.Mode(), e.info.ModTime(), e.info.Size(), req.policy, gen, req.id, m)
			} else {
				open := func() (io.ReadCloser, error) { return src.OpenTransferFile(e.source, os.O_RDONLY) }
				_, _, err = w.uploadStream(dst, open, e.info, e.source, name, req.policy, gen, req.id, 0, m)
			}
			if err == nil {
				m.fileFinished()
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type sourceCloser func() error

func (f sourceCloser) Close() error { return f() }

func (w *Worker) relay(target Remote, req request, gen uint64) (files int, n, res int64, err error) {
	dst, ok := target.(transferRemote)
	if !ok {
		return 0, 0, 0, errors.New("sftp: remote copy requires SFTP on both servers")
	}
	peer, err := req.copySource()
	if err != nil {
		return 0, 0, 0, err
	}
	closeSource := sourceCloser(sync.OnceValue(peer.Close))
	defer func() { err = errors.Join(err, closeSource()) }()
	src, ok := peer.(transferRemote)
	if !ok {
		return 0, 0, 0, errors.New("sftp: remote copy requires SFTP on both servers")
	}
	w.mu.Lock()
	job := w.byID[req.id]
	if job == nil || w.stoppedLocked(gen, req.id) {
		w.mu.Unlock()
		return 0, 0, 0, ErrCanceled
	}
	job.source = closeSource
	w.mu.Unlock()
	defer func() { w.mu.Lock(); job.source = nil; w.mu.Unlock() }()
	var selections []transferTree
	stop := func() bool { return w.stopped(gen, req.id) }
	var items, count int
	var size int64
	for _, root := range req.copySources {
		if !safeRemoteName(path.Base(root)) {
			return 0, 0, 0, fmt.Errorf("%w: %q", ErrPathTraversal, root)
		}
		plan, e := remoteTransferSource(src).plan(root, req.recursive, stop)
		if e != nil {
			return 0, 0, 0, e
		}
		items += len(plan.entries)
		if items > maxTransferItems {
			return 0, 0, 0, fmt.Errorf("sftp: selection exceeds %d entries", maxTransferItems)
		}
		selections = append(selections, plan)
		count += plan.files
		size += plan.bytes
	}
	w.setTotals(req.id, count, size)
	m := newFileSink(w, req.id, 0, 0)
	for i, plan := range selections {
		name := path.Join(req.destination, path.Base(req.copySources[i]))
		if err = w.receiveTree(plan, name, src, dst, req, gen, m); err != nil {
			break
		}
	}
	if stop() {
		err = ErrCanceled
	}
	files, n, res = m.counts()
	return
}

func (w *Worker) basicTransfer(r Remote, req request, gen uint64) (n int64, err error) {
	if req.recursive || req.policy != ExistingReplace {
		return 0, fmt.Errorf("sftp: transfer policy unavailable on this connection")
	}
	if req.operation == OperationUpload {
		op, ok := r.(remoteCreator)
		if !ok {
			return 0, ErrUnsupported
		}
		f, e := os.Open(req.local)
		if e != nil {
			return 0, e
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		if info, e := f.Stat(); e == nil {
			w.setTotals(req.id, 1, info.Size())
		}
		dst, e := op.Create(req.remote)
		if e != nil {
			return 0, e
		}
		defer func() { err = errors.Join(err, dst.Close()) }()
		return w.uploadCopy(dst, f, gen, req.id, 0, 0, 0)
	}
	src, e := r.Open(req.remote)
	if e != nil {
		return 0, e
	}
	defer func() { err = errors.Join(err, src.Close()) }()
	tmp, e := os.CreateTemp(filepath.Dir(req.local), ".sshsail-download-*")
	if e != nil {
		return 0, e
	}
	defer os.Remove(tmp.Name())
	n, err = w.downloadCopy(tmp, src, gen, req.id, 0, 0, 0)
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err == nil {
		if !w.holdWhilePaused(gen, req.id) {
			return n, ErrCanceled
		}
		err = moveLocal(tmp.Name(), req.local, true)
	}
	return
}
