package main

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

type drainingConsole struct {
	closing, drained, closed chan struct{}
}

func (c *drainingConsole) Read([]byte) (int, error) {
	close(c.drained)
	return 0, io.EOF
}

func (*drainingConsole) Write(data []byte) (int, error) { return len(data), nil }

func (c *drainingConsole) Close() error {
	close(c.closing)
	<-c.drained
	close(c.closed)
	return nil
}

func TestWindowsPTYCancelDrainsAnAlreadyClosingConsole(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &drainingConsole{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	var resized atomic.Bool
	link := &lineLink{ctx: ctx, cancel: cancel, file: p, windowsPTY: true,
		setSize: func(_, _ int) { resized.Store(true) }}
	waitFor := func(done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("console close or resize blocked")
		}
	}
	link.closeFile()
	waitFor(p.closing)
	dispatch := make(chan struct{})
	go func() {
		link.resize(80, 24)
		link.close()
		link.close()
		close(dispatch)
	}()
	waitFor(dispatch)
	waitFor(p.closed)
	if resized.Load() {
		t.Fatal("resize reached a closing pseudoconsole")
	}
}
