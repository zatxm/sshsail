package sshconn

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/termsize"
)

func TestShellOutputUnblocksWhenClosed(t *testing.T) {
	wake := make(chan struct{}, 1)
	out := shellOutput{wake: func() { wake <- struct{}{} }}
	out.changed = sync.NewCond(&out.mu)
	type result struct {
		n   int
		err error
	}
	finished := make(chan result, 1)
	go func() {
		n, err := out.Write(bytes.Repeat([]byte{'x'}, maxPendingOutput+1))
		finished <- result{n, err}
	}()
	defer out.finish()
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("buffer did not notify the owner")
	}
	out.finish()
	select {
	case written := <-finished:
		if written.n != maxPendingOutput || !errors.Is(written.err, io.ErrClosedPipe) {
			t.Fatalf("writer passed the output limit: %+v", written)
		}
	case <-time.After(time.Second):
		t.Fatal("writer remained blocked on close")
	}
	if data := out.drain(nil); len(data) != maxPendingOutput || out.data != nil {
		t.Fatal("final drain lost data or kept its buffer")
	}
}

func TestShellQueueKeepsResizeOrdering(t *testing.T) {
	in := shellInput{ready: make(chan struct{}, 1), closed: make(chan struct{})}
	paste := []byte("original")
	in.enqueue(paste, termsize.Size{})
	paste[0] = 'X'
	in.enqueue(nil, termsize.Size{Cols: 70, Rows: 20})
	in.enqueue(nil, termsize.Size{Cols: 71, Rows: 21})
	in.enqueue([]byte("next"), termsize.Size{})
	in.enqueue(nil, termsize.Size{Cols: 72, Rows: 22})
	for _, want := range []shellWrite{
		{data: []byte("original")},
		{size: termsize.Size{Cols: 71, Rows: 21}},
		{data: []byte("next")},
		{size: termsize.Size{Cols: 72, Rows: 22}},
	} {
		got, ok := in.next()
		if !ok || !bytes.Equal(got.data, want.data) || got.size != want.size {
			t.Fatalf("queue returned %#v, expected %#v", got, want)
		}
		in.sent(len(got.data))
	}
	in.stop()
	if _, ok := in.next(); ok || in.enqueue([]byte("after close"), termsize.Size{}) {
		t.Fatal("closed queue accepted input")
	}
}
