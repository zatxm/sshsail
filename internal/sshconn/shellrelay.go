package sshconn

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zatxm/sshsail/internal/term"
	"github.com/zatxm/sshsail/internal/termsize"
	"golang.org/x/crypto/ssh"
)

const (
	maxRelayCommand = 2048
	relayPrefix     = "SSHSAIL"
	relayQuiet      = 400 * time.Millisecond
	relayGrace      = 4 * time.Second
	relayLogBytes   = 8 << 10
)

var relayStartTimeout = 30 * time.Second

type Relay struct {
	Prelude string
	Command string
}

func CheckRelay(relay Relay) error {
	_, err := relay.expand("host", 22, "user")
	return err
}

func (relay Relay) expand(host string, port int, user string) (string, error) {
	if len(relay.Prelude) > maxRelayCommand || strings.IndexFunc(relay.Prelude, func(r rune) bool { return r < ' ' || r == 0x7f }) >= 0 {
		return "", errors.New("sshconn: relay prelude must be one line of at most 2048 bytes")
	}
	command, err := ExpandProxyCommand(relay.Command, host, port, user)
	if err != nil {
		return "", fmt.Errorf("sshconn: invalid relay command: %w", err)
	}
	if len(command) > maxRelayCommand {
		return "", errors.New("sshconn: expanded relay command exceeds the terminal line limit")
	}
	return command, nil
}

func (conn *Conn) dialRelay(client *ssh.Client, hop Endpoint, relay Relay, next Endpoint) (net.Conn, error) {
	command, err := relay.expand(next.Host, int(next.Port), next.User)
	if err != nil {
		return nil, err
	}
	return conn.startRelay(conn.ctx, client, hop, next.address(), relay.Prelude, command, true)
}

// DialShellContext carries an endpoint through the relay command configured
// for this authenticated connection.
func (conn *Conn) DialShellContext(ctx context.Context, command, address string) (net.Conn, error) {
	client := conn.Client()
	if client == nil {
		return nil, errNotConnected
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("sshconn: invalid relay destination: %w", err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("sshconn: relay port must be between 1 and 65535")
	}
	hop := Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}
	expanded, err := (Relay{Command: command}).expand(host, int(port), hop.User)
	if err != nil {
		return nil, err
	}
	return conn.startRelay(ctx, client, hop.normalized(), address, "", expanded, false)
}

func (conn *Conn) startRelay(parent context.Context, client *ssh.Client, hop Endpoint, destination, prelude, command string, wantSSH bool) (net.Conn, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, relayStartTimeout)
	defer cancel()
	if conn.ctx != nil {
		stop := context.AfterFunc(conn.ctx, cancel)
		defer stop()
		if conn.ctx.Err() != nil {
			return nil, ErrCanceled
		}
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(nonce[:])

	socket, err := conn.openRelay(ctx, client, destination)
	if err != nil {
		return nil, fmt.Errorf("sshconn: open relay shell on %s: %w", hop.address(), err)
	}
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = socket.SetDeadline(deadline)

	var log relayOutput
	err = socket.awaitShell(ctx, deadline, &log)
	if err == nil {
		line := fmt.Sprintf("stty raw -echo -iexten && printf '%%s%%s\\n' %s %s && exec %s; exit",
			relayPrefix[:3], relayPrefix[3:]+token, command)
		if prelude != "" {
			line = prelude + "\r" + line
		}
		_, err = io.WriteString(socket, line+"\r")
	}
	if err == nil {
		err = socket.awaitMarker(relayPrefix+token, &log)
	}
	if err == nil && wantSSH {
		err = socket.awaitSSH(&log)
	}
	if err != nil {
		_ = socket.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, relayError(hop, err, log, command, prelude)
	}
	if !stop() {
		_ = socket.Close()
		return nil, ctx.Err()
	}
	_ = socket.SetDeadline(time.Time{})
	return socket, nil
}

type relayPTY struct {
	stdin  io.WriteCloser
	stdout io.Reader
}

func (conn *Conn) openRelay(ctx context.Context, client *ssh.Client, destination string) (*relaySocket, error) {
	session, err := openExecSession(ctx, client)
	if err != nil {
		return nil, err
	}
	type setupResult struct {
		pty relayPTY
		err error
	}
	result := make(chan setupResult)
	abort := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer abort()

	go func() {
		if ctx.Err() != nil {
			return
		}
		pty, err := conn.prepareRelay(client, session)
		select {
		case result <- setupResult{pty, err}:
		case <-ctx.Done():
		}
	}()

	select {
	case result := <-result:
		if result.err != nil {
			_ = session.Close()
			return nil, result.err
		}
		return newRelaySocket(session, result.pty, destination), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (conn *Conn) prepareRelay(client *ssh.Client, session *ssh.Session) (relayPTY, error) {
	if !conn.config.InteractiveOnly && standardImplementation(string(client.ServerVersion())) {
		_ = session.Setenv("LANG", utf8Locale())
	}
	if err := requestPty(session, "xterm", termsize.Size{Cols: 240, Rows: 24}); err != nil {
		return relayPTY{}, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return relayPTY{}, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return relayPTY{}, err
	}
	if err := session.Shell(); err != nil {
		return relayPTY{}, err
	}
	go session.Wait()
	return relayPTY{stdin: stdin, stdout: stdout}, nil
}

type relaySocket struct {
	net.Conn
	reader       *bufio.Reader
	readMu       sync.Mutex
	remote       proxyDestination
	session      *ssh.Session
	closeSession sync.Once
}

func newRelaySocket(session *ssh.Session, pty relayPTY, address string) *relaySocket {
	near, far := net.Pipe()
	s := &relaySocket{
		Conn: near, reader: bufio.NewReaderSize(near, relayLogBytes),
		session: session, remote: proxyDestination(address),
	}
	go func() {
		_, _ = io.Copy(pty.stdin, far)
		_ = pty.stdin.Close()
	}()
	go func() {
		_, _ = io.Copy(far, pty.stdout)
		_ = far.Close()
		s.stopShell()
	}()
	return s
}

func (s *relaySocket) Read(p []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	return s.reader.Read(p)
}

func (s *relaySocket) RemoteAddr() net.Addr { return s.remote }

func (s *relaySocket) Close() error {
	err := s.Conn.Close()
	s.stopShell()
	return err
}

func (s *relaySocket) stopShell() {
	s.closeSession.Do(func() { go s.session.Close() })
}

func (s *relaySocket) awaitShell(ctx context.Context, deadline time.Time, log *relayOutput) error {
	idle := relayGrace
	var data [4096]byte
	for {
		quietUntil := time.Now().Add(idle)
		if deadline.Before(quietUntil) {
			quietUntil = deadline
		}
		_ = s.SetReadDeadline(quietUntil)
		n, err := s.Read(data[:])
		if n > 0 {
			log.append(data[:n])
			idle = relayQuiet
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			_ = s.SetReadDeadline(deadline)
			if failure, ok := err.(net.Error); ok && failure.Timeout() {
				if !time.Now().Before(deadline) {
					return context.DeadlineExceeded
				}
				return nil
			}
			return err
		}
	}
}

func (s *relaySocket) awaitMarker(marker string, log *relayOutput) error {
	for {
		line, err := s.reader.ReadSlice('\n')
		log.append(line)
		if err == nil && bytes.HasSuffix(bytes.TrimRight(log.tail, "\r\n"), []byte(marker)) {
			log.tail = nil
			return nil
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

func (s *relaySocket) awaitSSH(log *relayOutput) error {
	atLineStart := true
	for {
		if atLineStart {
			head, err := s.reader.Peek(4)
			if err != nil {
				return err
			}
			if bytes.Equal(head, []byte("SSH-")) {
				return nil
			}
		}
		line, err := s.reader.ReadSlice('\n')
		log.append(line)
		atLineStart = err == nil
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

type relayOutput struct{ tail []byte }

func (l *relayOutput) append(data []byte) {
	if len(data) >= relayLogBytes {
		l.tail = append(l.tail[:0], data[len(data)-relayLogBytes:]...)
		return
	}
	if trim := len(l.tail) + len(data) - relayLogBytes; trim > 0 {
		l.tail = l.tail[:copy(l.tail, l.tail[trim:])]
	}
	l.tail = append(l.tail, data...)
}

func relayError(hop Endpoint, err error, log relayOutput, command, prelude string) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	detail := strings.ReplaceAll(string(log.tail), command, "")
	if prelude != "" {
		detail = strings.ReplaceAll(detail, prelude, "")
	}
	view := term.New(128, 6, 0)
	view.Write([]byte(detail))
	explanation := strings.Join(strings.Fields(string(view.AppendRetainedText(nil))), " ")
	if explanation == "" {
		return fmt.Errorf("sshconn: relay on %s: %w", hop.address(), err)
	}
	return fmt.Errorf("sshconn: relay on %s: %w (%s)", hop.address(), err, explanation)
}
