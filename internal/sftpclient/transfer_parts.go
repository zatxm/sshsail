package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"path"
	"sync"
)

// Take a new entry only after the previous one finishes. On failure, wait
// for the operations already using the connection before returning it.
func runTransferParts(count, parallel int64, run func(int64) error) error {
	if count == 1 {
		return run(0)
	}
	var mu sync.Mutex
	var next int64
	var failure error
	var wg sync.WaitGroup
	for range min(count, parallel) {
		wg.Go(func() {
			for {
				mu.Lock()
				if next == count || failure != nil {
					mu.Unlock()
					return
				}
				index := next
				next++
				mu.Unlock()
				if err := run(index); err != nil {
					mu.Lock()
					if failure == nil {
						failure = err
					}
					mu.Unlock()
					return
				}
			}
		})
	}
	wg.Wait()
	return failure
}

const uploadFilesInFlight = 32

func (w *Worker) uploadTree(r transferRemote, req request, gen uint64, tree transferTree) (int, int64, int64, error) {
	if err := w.removeApprovedUploadDirectory(r, req, gen); err != nil {
		return 0, 0, 0, err
	}
	var err error
	if req.requireDirectory {
		if !w.holdWhilePaused(gen, req.id) {
			return 0, 0, 0, ErrCanceled
		}
		err = prepareUploadDirectory(r, req.remote, r.Mkdir, req.rebuildDirectory == nil)
	} else {
		err = ensureRemoteRoot(r, req.remote, req.policy)
	}
	if err != nil {
		return 0, 0, 0, err
	}
	var folders [][]int
	var links, files []int
	for i := 1; i < len(tree.entries); i++ {
		entry := tree.entries[i]
		switch {
		case entry.info.IsDir():
			level := pathDepth(entry.relative) - 1
			for len(folders) <= level {
				folders = append(folders, nil)
			}
			folders[level] = append(folders[level], i)
		case entry.link != "":
			links = append(links, i)
		default:
			files = append(files, i)
		}
	}
	progress := transferProgress{worker: w, id: req.id}
	apply := func(indices []int, parallel int64, op func(transferEntry, string) error) error {
		return runTransferParts(int64(len(indices)), parallel, func(index int64) error {
			if !w.holdWhilePaused(gen, req.id) {
				return ErrCanceled
			}
			entry := tree.entries[indices[index]]
			return op(entry, path.Join(req.remote, entry.relative))
		})
	}
	for _, level := range folders {
		if err := apply(level, uploadFilesInFlight, func(_ transferEntry, dst string) error {
			if req.requireDirectory {
				return prepareDirectory(r.Lstat, r.Mkdir, dst, true)
			}
			return ensureRemoteDirectory(r, dst)
		}); err != nil {
			return 0, 0, 0, err
		}
	}
	for _, index := range links {
		if !w.holdWhilePaused(gen, req.id) {
			return 0, 0, 0, ErrCanceled
		}
		entry := tree.entries[index]
		if err := putRemoteLink(r, path.Join(req.remote, entry.relative), entry.link, req.policy); err != nil {
			return 0, 0, 0, err
		}
	}
	err = apply(files, uploadFilesInFlight, func(entry transferEntry, dst string) error {
		_, _, err := w.uploadFile(r, entry.source, dst, entry.info, req.policy, gen, req.id, 0, &progress)
		if err == nil {
			progress.fileFinished()
		}
		return err
	})
	n, b, resumed := progress.counts()
	return n, b, resumed, err
}

type offsetReader interface {
	io.ReaderAt
	io.Seeker
}

func (w *Worker) verifyPrefix(src, staged io.Reader, length int64, gen, job uint64) error {
	if length <= 0 {
		return nil
	}
	const block = int64(32 << 10)
	at, seekSrc := src.(offsetReader)
	bt, seekDst := staged.(offsetReader)
	parallel := seekSrc && seekDst
	check := func(index int64) error {
		if !w.holdWhilePaused(gen, job) {
			return ErrCanceled
		}
		pos := index * block
		n := min(length-pos, block)
		buffers := bufferPool.Get().(*[2][32 * 1024]byte)
		defer bufferPool.Put(buffers)
		read := func(buf []byte, stream io.Reader, file offsetReader) error {
			if !parallel {
				_, err := io.ReadFull(stream, buf)
				return err
			}
			got, err := file.ReadAt(buf, pos)
			if got == len(buf) && errors.Is(err, io.EOF) {
				return nil
			}
			if got < len(buf) && (err == nil || errors.Is(err, io.EOF)) {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		if err := read(buffers[0][:n], src, at); err != nil {
			return err
		}
		if err := read(buffers[1][:n], staged, bt); err != nil {
			return err
		}
		if !bytes.Equal(buffers[0][:n], buffers[1][:n]) {
			return ErrResumeMismatch
		}
		return nil
	}
	blocks := 1 + (length-1)/block
	if !parallel {
		for i := range blocks {
			if err := check(i); err != nil {
				return err
			}
		}
		return nil
	}
	if err := runTransferParts(blocks, 8, check); err != nil {
		return err
	}
	if _, err := at.Seek(length, io.SeekStart); err != nil {
		return err
	}
	_, err := bt.Seek(length, io.SeekStart)
	return err
}
