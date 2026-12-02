package sshconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

func ExpandProxyCommand(template, host string, port int, user string) (string, error) {
	if strings.TrimSpace(template) == "" || len(template) > 2048 || strings.ContainsAny(template, "\x00\r\n") {
		return "", errors.New("proxy command must be a nonempty line of at most 2048 bytes")
	}
	for _, value := range []string{host, user} {
		if strings.HasPrefix(value, "-") || strings.IndexFunc(value, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(".-_:@+", r)
		}) >= 0 {
			return "", fmt.Errorf("invalid proxy command argument %q", value)
		}
	}
	var out strings.Builder
	out.Grow(len(template))
	for {
		literal, rest, found := strings.Cut(template, "%")
		out.WriteString(literal)
		if !found {
			return out.String(), nil
		}
		if rest == "" {
			return "", errors.New("incomplete proxy command token")
		}
		switch rest[0] {
		case 'h':
			out.WriteString(host)
		case 'p':
			out.WriteString(strconv.Itoa(port))
		case 'r':
			if user == "" {
				return "", errors.New("proxy command requires a username for %r")
			}
			out.WriteString(user)
		case '%':
			out.WriteByte('%')
		default:
			return "", fmt.Errorf("invalid proxy command token %%%c", rest[0])
		}
		template = rest[1:]
	}
}

func CheckProxyCommand(template string) error {
	_, err := ExpandProxyCommand(template, "destination", 22, "user")
	return err
}

type childGroup struct{ kill, release func() }

func (p *Proxy) dialCommand(ctx context.Context, host string, port int, user string) (net.Conn, error) {
	line, err := ExpandProxyCommand(p.Command, host, port, user)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd, err := newProxyProcess(line)
	if err != nil {
		return nil, err
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	stderr := &commandLog{}
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	group, err := startChildGroup(cmd)
	if err != nil {
		input.Close()
		output.Close()
		return nil, fmt.Errorf("start proxy command: %w", err)
	}
	outgoing, incoming := net.Pipe()
	tunnel := &processTunnel{Conn: outgoing, child: group, address: proxyDestination(net.JoinHostPort(host, strconv.Itoa(port))), finished: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { _ = tunnel.Close() })
	go func() {
		_, _ = io.Copy(input, incoming)
		_ = input.Close()
	}()
	go func() {
		defer incoming.Close()
		_, _ = io.Copy(incoming, output)
		failure := cmd.Wait()
		if message := lastLine(string(stderr.data)); message != "" {
			if failure != nil {
				failure = fmt.Errorf("%w: %s", failure, message)
			} else {
				failure = errors.New(message)
			}
		}
		if failure != nil {
			tunnel.result = fmt.Errorf("proxy command: %w", failure)
		}
		group.release()
		close(tunnel.finished)
		stop()
	}()
	return tunnel, nil
}

type proxyDestination string

func (proxyDestination) Network() string  { return "proxy-command" }
func (a proxyDestination) String() string { return string(a) }

type processTunnel struct {
	net.Conn
	child     childGroup
	address   proxyDestination
	finished  chan struct{}
	closeOnce sync.Once
	result    error
}

func (t *processTunnel) RemoteAddr() net.Addr { return t.address }
func (t *processTunnel) Read(p []byte) (int, error) {
	n, err := t.Conn.Read(p)
	if errors.Is(err, io.EOF) {
		<-t.finished
		if t.result != nil {
			return n, t.result
		}
	}
	return n, err
}
func (t *processTunnel) Close() error {
	t.closeOnce.Do(func() {
		_ = t.Conn.Close()
		t.child.kill()
		t.child.release()
	})
	return nil
}

type commandLog struct{ data []byte }

func (l *commandLog) Write(p []byte) (int, error) {
	const capacity = 4096
	original := len(p)
	if len(p) >= capacity {
		l.data = append(l.data[:0], p[len(p)-capacity:]...)
	} else {
		trim := max(0, len(l.data)+len(p)-capacity)
		n := copy(l.data, l.data[trim:])
		l.data = append(l.data[:n], p...)
	}
	return original, nil
}

func lastLine(output string) string {
	output = strings.TrimSpace(output)
	output = output[strings.LastIndexByte(output, '\n')+1:]
	output = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(output))
	if len(output) <= 300 {
		return output
	}
	cut := 300
	for !utf8.RuneStart(output[cut]) {
		cut--
	}
	return output[:cut] + "…"
}

func RunProcessTree(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	isolateProcess(cmd)
	cmd.WaitDelay = time.Second
	group, err := startChildGroup(cmd)
	if err != nil {
		return err
	}
	defer group.release()
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { group.kill(); close(cancelled) })
	err = cmd.Wait()
	if !stop() {
		<-cancelled
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
