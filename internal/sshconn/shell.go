package sshconn

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/zatxm/sshsail/internal/termsize"
	"github.com/zatxm/sshsail/internal/x11fwd"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type ShellConfig struct {
	Cols, Rows              int
	PixelWidth, PixelHeight int
	Term                    string
	Command                 string
	Notify                  func() // May run on an SSH goroutine and must return promptly.
	X11                     *x11fwd.Environ
	AgentForward            bool
	SkipUTF8Locale          bool
}

func (config ShellConfig) Size() termsize.Size {
	return termsize.Size{
		Cols: config.Cols, Rows: config.Rows,
		PixelWidth: config.PixelWidth, PixelHeight: config.PixelHeight,
	}
}

type Shell struct {
	session  *ssh.Session
	finished chan struct{}
	notify   func()
	exitErr  error // Read only after finished closes.
	close    sync.Once
	input    shellInput
	output   shellOutput

	revokeX11       func()
	x11Err          error
	agentForwardErr error
}

func (conn *Conn) OpenShell(config ShellConfig) (*Shell, error) {
	client := conn.Client()
	if client == nil {
		return nil, errors.New("sshconn: not connected")
	}
	// The login shell gets the first session before optional probes open one.
	defer conn.releasePrimaryShell()
	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("open session: %w", err)
	}
	shell := &Shell{session: session, finished: make(chan struct{}), notify: config.Notify}
	shell.output.changed = sync.NewCond(&shell.output.mu)
	shell.output.wake = shell.wake
	shell.input.ready = make(chan struct{}, 1)
	shell.input.closed = make(chan struct{})
	if err := conn.prepareShell(client, shell, config); err != nil {
		shell.Close()
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		shell.Close()
		return nil, fmt.Errorf("open stdin: %w", err)
	}
	session.Stdout, session.Stderr = &shell.output, &shell.output
	if config.Command == "" {
		err = session.Shell()
	} else {
		err = session.Start(config.Command)
	}
	if err != nil {
		shell.Close()
		return nil, fmt.Errorf("start interactive session: %w", err)
	}
	go shell.send(stdin)
	go shell.wait()
	return shell, nil
}

func (conn *Conn) prepareShell(client *ssh.Client, shell *Shell, config ShellConfig) error {
	session := shell.session
	// Some menu-based gateways disconnect on environment requests.
	if !conn.config.InteractiveOnly && standardImplementation(conn.Status().ServerVersion) {
		if !config.SkipUTF8Locale {
			_ = session.Setenv("LANG", utf8Locale())
		}
		_ = session.Setenv("COLORTERM", "truecolor")
	}
	term := config.Term
	if term == "" {
		term = "xterm-256color"
	}
	if err := requestPty(session, term, config.Size()); err != nil {
		return fmt.Errorf("request pty: %w", err)
	}
	if config.X11 != nil {
		access, err := conn.requestX11(client, session, *config.X11)
		shell.x11Err = err
		if access != nil {
			shell.revokeX11 = sync.OnceFunc(access.Release)
		}
	}
	if config.AgentForward {
		shell.agentForwardErr = conn.forwardAgent()
		if shell.agentForwardErr == nil {
			shell.agentForwardErr = agent.RequestAgentForwarding(session)
		}
	}
	return nil
}

func utf8Locale() string {
	for _, variable := range [...]string{"LC_ALL", "LC_CTYPE", "LANG"} {
		value := os.Getenv(variable)
		folded := strings.ToLower(value)
		if strings.Contains(folded, "utf-8") || strings.Contains(folded, "utf8") {
			return value
		}
	}
	return "en_US.UTF-8"
}

func (shell *Shell) wake() {
	if shell.notify != nil {
		shell.notify()
	}
}

func (shell *Shell) Done() <-chan struct{} { return shell.finished }

func (shell *Shell) Err() error {
	select {
	case <-shell.finished:
		return shell.exitErr
	default:
		return nil
	}
}

func (shell *Shell) Drain(dst []byte) []byte { return shell.output.drain(dst) }

func (shell *Shell) Pending() int {
	shell.output.mu.Lock()
	defer shell.output.mu.Unlock()
	return len(shell.output.data)
}

func (shell *Shell) Write(data []byte) bool { return shell.input.enqueue(data, termsize.Size{}) }

func (shell *Shell) Resize(size termsize.Size) {
	if size.Cols > 0 && size.Rows > 0 {
		shell.input.enqueue(nil, size)
	}
}

func (shell *Shell) Close() {
	shell.close.Do(func() {
		shell.input.stop()
		shell.output.finish()
		if shell.revokeX11 != nil {
			shell.revokeX11()
		}
		_ = shell.session.Close()
	})
}

func (shell *Shell) wait() {
	shell.exitErr = shell.session.Wait()
	shell.input.stop()
	shell.output.finish()
	if shell.revokeX11 != nil {
		shell.revokeX11()
	}
	close(shell.finished)
	shell.wake()
}

func (shell *Shell) send(stdin io.WriteCloser) {
	defer stdin.Close()
	for {
		item, ok := shell.input.next()
		if !ok {
			return
		}
		var err error
		if item.data == nil {
			err = windowChange(shell.session, item.size)
		} else {
			_, err = stdin.Write(item.data)
			shell.input.sent(len(item.data))
		}
		if err != nil {
			shell.input.stop()
			return
		}
	}
}
