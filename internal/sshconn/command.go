package sshconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

var ErrCommandOutputTooLarge = errors.New("sshconn: command output too large")

type ExecResult struct {
	Output         []byte
	Stdout, Stderr []byte
	Truncated      bool
	ExitCode       int
}

func (conn *Conn) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	return conn.RunCommandInput(ctx, command, nil, limit)
}

// RunCommandInput runs one command on an SSH channel and retains bounded stdout.
func (conn *Conn) RunCommandInput(ctx context.Context, command string, input []byte, limit int) ([]byte, error) {
	if limit < 1 {
		return nil, errors.New("sshconn: command output limit must be positive")
	}
	capture := &commandCapture{remaining: limit}
	stdout := capture.writer(false)
	err := conn.execute(ctx, command, func(session *ssh.Session) error {
		session.Stdout = stdout
		if len(input) > 0 {
			// The SSH copy may still be unwinding after cancellation returns.
			session.Stdin = bytes.NewReader(bytes.Clone(input))
		}
		return nil
	}, nil)
	result := capture.finish()
	switch {
	case result.Truncated:
		return result.Output, outputLimit(limit)
	case errors.Is(err, ErrCanceled), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil, err
	default:
		return result.Output, err
	}
}

// Exec retains bounded combined and individual output streams. A normal
// nonzero exit status belongs to the result.
func (conn *Conn) Exec(ctx context.Context, command string, limit int) (ExecResult, error) {
	if limit < 1 {
		return ExecResult{}, errors.New("sshconn: command output limit must be positive")
	}
	capture := &commandCapture{remaining: limit, split: true}
	err := conn.capture(ctx, command, capture.writer(false), capture.writer(true))
	result := capture.finish()
	return commandExit(result, err)
}

// ExecStream forwards each stdout and stderr write to the supplied sink.
// The two SSH copy goroutines can call the sink concurrently.
func (conn *Conn) ExecStream(ctx context.Context, command string, sink io.Writer) (ExecResult, error) {
	return commandExit(ExecResult{}, conn.capture(ctx, command, sink, sink))
}

func commandExit(result ExecResult, err error) (ExecResult, error) {
	var remote *ssh.ExitError
	if errors.As(err, &remote) && remote.Signal() == "" {
		result.ExitCode = remote.ExitStatus()
		err = nil
	}
	return result, err
}

func (conn *Conn) capture(ctx context.Context, command string, stdout, stderr io.Writer) error {
	return conn.execute(ctx, command, func(session *ssh.Session) error {
		session.Stdout, session.Stderr = stdout, stderr
		return nil
	}, nil)
}

func outputLimit(limit int) error {
	return fmt.Errorf("%w: limit %d bytes", ErrCommandOutputTooLarge, limit)
}

// execute owns only this session. Closing for cancellation must remain
// possible while either the channel-open or the exec acknowledgement is pending.
func (conn *Conn) execute(parent context.Context, command string, configure func(*ssh.Session) error, drain func() (bool, error)) error {
	if command == "" {
		return errors.New("sshconn: empty command")
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if conn.ctx != nil {
		stop := context.AfterFunc(conn.ctx, cancel)
		defer stop()
		if conn.ctx.Err() != nil {
			return ErrCanceled
		}
	}
	result := func(err error) error {
		if conn.ctx != nil && conn.ctx.Err() != nil {
			return ErrCanceled
		}
		if canceled := parent.Err(); canceled != nil {
			return canceled
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return result(err)
	}
	client, err := conn.SessionClient(ctx)
	if err != nil {
		return result(err)
	}
	session, err := openExecSession(ctx, client)
	if err != nil {
		return result(err)
	}

	terminate := func() {
		_ = session.Signal(ssh.SIGTERM)
		_ = session.Close()
	}
	abort := context.AfterFunc(ctx, terminate)
	stoppedEarly := false
	defer func() {
		if abort() {
			if stoppedEarly || ctx.Err() != nil {
				go terminate()
			} else {
				_ = session.Close()
			}
		}
	}()
	if err := configure(session); err != nil {
		return err
	}
	if err := startExec(ctx, session, command); err != nil {
		return result(err)
	}
	if drain != nil {
		stopped, err := drain()
		stoppedEarly = stopped || err != nil
		if stoppedEarly {
			go session.Wait()
			return result(err)
		}
	}
	exited := make(chan error, 1)
	go func() { exited <- session.Wait() }()
	select {
	case err = <-exited:
		return err
	case <-ctx.Done():
		return result(ctx.Err())
	}
}

func openExecSession(ctx context.Context, client *ssh.Client) (*ssh.Session, error) {
	type outcome struct {
		session *ssh.Session
		err     error
	}
	ready := make(chan outcome)
	go func() {
		if ctx.Err() != nil {
			return
		}
		s, err := client.NewSession()
		select {
		case ready <- outcome{s, err}:
		case <-ctx.Done():
			if s != nil {
				_ = s.Close()
			}
		}
	}()
	select {
	case opened := <-ready:
		return opened.session, opened.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func startExec(ctx context.Context, session *ssh.Session, command string) error {
	started := make(chan error)
	go func() {
		err := ctx.Err()
		if err == nil {
			err = session.Start(command)
		}
		select {
		case started <- err:
		case <-ctx.Done():
			if err == nil {
				_ = session.Wait()
			}
		}
	}()
	select {
	case err := <-started:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RunCommandPipes exchanges data over a single non-interactive exec channel
// on the authenticated connection. The callback returns when it has finished
// using the streams. Cancellation closes only this exec channel.
func (conn *Conn) RunCommandPipes(ctx context.Context, command string, exchange func(io.Writer, io.Reader) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
	defer stop()
	var input io.WriteCloser
	var output io.Reader
	return conn.execute(ctx, command, func(session *ssh.Session) error {
		var err error
		if input, err = session.StdinPipe(); err != nil {
			return err
		}
		output, err = session.StdoutPipe()
		return err
	}, func() (bool, error) {
		// The peer may delay replying to channel close. Closing the local pipe
		// wakes the exchange without waiting for that SSH acknowledgement.
		go func() {
			_, err := io.Copy(writer, output)
			_ = writer.CloseWithError(err)
		}()
		if err := exchange(input, reader); err != nil {
			return true, err
		}
		return false, input.Close()
	})
}
