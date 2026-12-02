package sftpclient

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

type queuePeer struct {
	Remote
	closed atomic.Int32
}

func (p *queuePeer) Open(name string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(name)), nil
}

func (p *queuePeer) Close() error { p.closed.Add(1); return nil }

func TestConcurrentDownloadsShareFirstSubsystem(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan struct{})
		var opens atomic.Int32
		peer := new(queuePeer)
		w := NewWorker(func() (Remote, error) {
			opens.Add(1)
			<-ready
			return peer, nil
		}, nil)
		for _, name := range []string{"one", "two"} {
			if !w.Download(name, filepath.Join(dir, name)) {
				t.Fatal("download rejected", name)
			}
		}
		synctest.Wait()
		close(ready)
		for range 2 {
			if r := <-w.Results(); r.Err != nil {
				t.Fatal(r.Err)
			}
		}
		w.Close()
		<-w.Done()
		if opens.Load() != 1 || peer.closed.Load() != 1 {
			t.Fatalf("subsystem opens=%d closes=%d", opens.Load(), peer.closed.Load())
		}
	})
	for _, name := range []string{"one", "two"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != name {
			t.Fatalf("%s received %q: %v", name, data, err)
		}
	}
}

func TestCancelDuringOpenDiscardsOnlyOldSubsystem(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls atomic.Int32
		old, fresh := new(queuePeer), new(queuePeer)
		w := NewWorker(func() (Remote, error) {
			if calls.Add(1) == 1 {
				<-release
				return old, nil
			}
			return fresh, nil
		}, nil)
		id, ok := w.QueueDownload("first", filepath.Join(dir, "a"), false, ExistingReplace)
		if !ok {
			t.Fatal("first download rejected")
		}
		synctest.Wait()
		if !w.CancelTransfer(id) || !w.Download("second", filepath.Join(dir, "b")) {
			t.Fatal("cancel or second download rejected")
		}
		if r := <-w.Results(); r.Err != nil || r.TransferID == id {
			t.Fatalf("second result: %+v", r)
		}
		close(release)
		if r := <-w.Results(); !errors.Is(r.Err, ErrCanceled) || r.TransferID != id {
			t.Fatalf("canceled result: %+v", r)
		}
		if old.closed.Load() != 1 || fresh.closed.Load() != 0 {
			t.Fatalf("old/fresh subsystem closes=%d/%d", old.closed.Load(), fresh.closed.Load())
		}
		w.Close()
		<-w.Done()
	})
}

func TestFullResultChannelBoundsTransferWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := NewWorker(func() (Remote, error) { return new(queuePeer), nil }, nil)
		w.SetParallel(1)
		defer func() { w.Close(); <-w.Done() }()
		// These invalid downloads finish without I/O. Leave their results unread.
		for range cap(w.results) + 1 {
			if !w.Download("", "unused") {
				t.Fatal("download rejected while filling result channel")
			}
			synctest.Wait()
		}
		id, ok := w.QueueDownload("", "next", false, ExistingReplace)
		if !ok {
			t.Fatal("expected room in history")
		}
		synctest.Wait()
		rows := w.Transfers(nil)
		if last := rows[len(rows)-1]; last.ID != id || last.State != TransferQueued {
			t.Fatalf("task started with previous worker blocked on result delivery: %+v", last)
		}
		<-w.Results()
		synctest.Wait()
		rows = w.Transfers(rows)
		if last := rows[len(rows)-1]; last.ID != id || last.State != TransferFailed {
			t.Fatalf("queue did not advance after a result was consumed: %+v", last)
		}
	})
}
