package sshconn

import (
	"bufio"
	"context"
	"errors"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

type commandCapture struct {
	mu        sync.Mutex
	result    ExecResult
	remaining int
	split     bool
	sealed    bool
}

type commandCaptureWriter struct {
	capture *commandCapture
	stderr  bool
}

func (capture *commandCapture) writer(stderr bool) io.Writer {
	return commandCaptureWriter{capture, stderr}
}

func (w commandCaptureWriter) Write(p []byte) (int, error) {
	c := w.capture
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sealed {
		return len(p), nil
	}
	keep := min(c.remaining, len(p))
	c.remaining -= keep
	c.result.Truncated = c.result.Truncated || keep != len(p)
	c.result.Output = append(c.result.Output, p[:keep]...)
	if c.split {
		destination := &c.result.Stdout
		if w.stderr {
			destination = &c.result.Stderr
		}
		*destination = append(*destination, p[:keep]...)
	}
	return len(p), nil
}

func (capture *commandCapture) finish() ExecResult {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	capture.sealed = true
	return capture.result
}

func (conn *Conn) StreamCommand(ctx context.Context, command string, limit int, receive func([]byte) bool) error {
	return conn.stream(ctx, command, limit, false, receive)
}

func (conn *Conn) StreamCommandSkippingLongLines(ctx context.Context, command string, limit int, receive func([]byte) bool) error {
	return conn.stream(ctx, command, limit, true, receive)
}

func (conn *Conn) stream(ctx context.Context, command string, limit int, skip bool, receive func([]byte) bool) error {
	if limit < 1 {
		return errors.New("sshconn: command line limit must be positive")
	}
	var source io.Reader
	return conn.execute(ctx, command, func(session *ssh.Session) error {
		var err error
		source, err = session.StdoutPipe()
		return err
	}, func() (bool, error) {
		return deliverLines(source, limit, skip, receive)
	})
}

func deliverLines(source io.Reader, limit int, skip bool, receive func([]byte) bool) (bool, error) {
	reader := bufio.NewReaderSize(source, min(limit, (32<<10)-1)+1)
	var assembled []byte
	discard := false
	for {
		part, err := reader.ReadSlice('\n')
		if len(part) > limit-len(assembled) {
			if !skip {
				return false, outputLimit(limit)
			}
			discard = true
			assembled = assembled[:0]
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if !discard {
				assembled = append(assembled, part...)
			}
			continue
		}
		if !discard {
			if len(assembled) != 0 {
				part = append(assembled, part...)
				assembled = part[:0]
			}
			if len(part) != 0 && !receive(part) {
				return true, nil
			}
		}
		discard = false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return false, nil
			}
			return false, err
		}
	}
}
