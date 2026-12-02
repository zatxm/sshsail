package scpclient

import (
	"errors"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

type commandIO struct {
	*ssh.Session
	io.Reader
	input      io.WriteCloser
	stderrMu   sync.Mutex
	diagnostic []byte
}

// ssh.Session has drained Stderr before Wait returns. Only retain the final
// 2 KiB so a verbose command cannot grow the diagnostic buffer.
type diagnosticTail struct{ cmd *commandIO }

func (t diagnosticTail) Write(p []byte) (int, error) {
	t.cmd.stderrMu.Lock()
	defer t.cmd.stderrMu.Unlock()
	const capacity = 2048
	stored := t.cmd.diagnostic
	if len(p) >= capacity {
		t.cmd.diagnostic = append(stored[:0], p[len(p)-capacity:]...)
	} else {
		drop := max(0, len(stored)+len(p)-capacity)
		stored = stored[:copy(stored, stored[drop:])]
		t.cmd.diagnostic = append(stored, p...)
	}
	return len(p), nil
}

func (c *commandIO) Write(p []byte) (int, error) { return c.input.Write(p) }
func (c *commandIO) CloseWrite() error           { return c.input.Close() }
func (c *commandIO) Stderr() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return string(c.diagnostic)
}
func (c *commandIO) Close() error {
	err := c.Session.Close()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func SSH(client *ssh.Client) Start {
	return func(script string) (Channel, error) {
		session, err := client.NewSession()
		if err != nil {
			return nil, err
		}
		cmd := &commandIO{Session: session}
		cmd.input, err = session.StdinPipe()
		if err == nil {
			cmd.Reader, err = session.StdoutPipe()
		}
		if err == nil {
			session.Stderr = diagnosticTail{cmd}
			err = session.Start(script)
		}
		if err != nil {
			session.Close()
			return nil, err
		}
		return cmd, nil
	}
}
