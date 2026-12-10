// Package ftpclient implements passive FTP file access for the file panel.
package ftpclient

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Dialer func(context.Context, string, string) (net.Conn, error)
type Client struct {
	ctx                            context.Context
	cancel                         context.CancelFunc
	dial                           Dialer
	endpoint, host, user, password string
	mu                             sync.Mutex
	idle                           []*control
}
type socket struct {
	net.Conn
	stop func() bool
}

func (s *socket) Close() error { s.stop(); return s.Conn.Close() }
func (c *Client) socket(addr string) (*socket, error) {
	conn, err := c.dial(c.ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return &socket{conn, context.AfterFunc(c.ctx, func() { conn.Close() })}, nil
}

type control struct {
	*socket
	reader *textproto.Reader
	limit  *io.LimitedReader
}

func Dial(ctx context.Context, addr, user, pass string, dial Dialer) (*Client, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(user+pass, "\x00\r\n") {
		return nil, errors.New("invalid FTP credentials")
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &Client{ctx: ctx, cancel: cancel, dial: dial, endpoint: addr, host: host, user: user, password: pass}
	s, err := c.session()
	if err != nil {
		cancel()
		return nil, err
	}
	c.release(s, nil)
	return c, nil
}
func (c *Client) Close() error {
	c.cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.idle {
		s.Close()
	}
	c.idle = nil
	return nil
}

// KeepAlive checks only authenticated idle control sockets. Transfers retain
// exclusive ownership of their control connection until release.
func (c *Client) KeepAlive(interval time.Duration) {
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				c.mu.Lock()
				idle := c.idle
				c.idle = nil
				c.mu.Unlock()
				for _, s := range idle {
					_, _, err := s.cmd(200, "NOOP", "")
					c.release(s, err)
				}
			}
		}
	}()
}
func (c *Client) session() (*control, error) {
	c.mu.Lock()
	if n := len(c.idle); n > 0 {
		s := c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.mu.Unlock()
		return s, nil
	}
	c.mu.Unlock()
	raw, err := c.socket(c.endpoint)
	if err != nil {
		return nil, err
	}
	l := &io.LimitedReader{R: raw}
	s := &control{raw, textproto.NewReader(bufio.NewReader(l)), l}
	code, _, err := s.response(0)
	if err == nil && code == 120 {
		code, _, err = s.response(220)
	}
	if err == nil && code != 220 {
		err = fmt.Errorf("FTP greeting %d", code)
	}
	if err == nil {
		var msg string
		code, msg, err = s.cmd(0, "USER", c.user)
		if err == nil {
			switch code {
			case 230:
			case 331:
				_, _, err = s.cmd(230, "PASS", c.password)
			default:
				err = &textproto.Error{Code: code, Msg: msg}
			}
		}
	}
	if err == nil {
		_, _, err = s.cmd(200, "TYPE", "I")
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
func (c *Client) release(s *control, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil || c.ctx.Err() != nil || len(c.idle) >= 2 {
		s.Close()
		return
	}
	c.idle = append(c.idle, s)
}
func (s *control) response(want int) (int, string, error) {
	s.SetReadDeadline(time.Now().Add(30 * time.Second))
	s.limit.N = 64 << 10
	return s.reader.ReadResponse(want)
}
func (s *control) cmd(want int, verb, arg string) (int, string, error) {
	if strings.ContainsAny(arg, "\r\n\x00") {
		return 0, "", errors.New("invalid FTP argument")
	}
	line := verb
	if arg != "" || verb == "PASS" {
		line += " " + arg
	}
	s.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(s, line+"\r\n"); err != nil {
		return 0, "", err
	}
	return s.response(want)
}
func (c *Client) action(want int, verb, arg string) (string, error) {
	s, err := c.session()
	if err != nil {
		return "", err
	}
	_, reply, err := s.cmd(want, verb, arg)
	c.release(s, err)
	return reply, err
}
func (c *Client) Getwd() (string, error) {
	msg, err := c.action(257, "PWD", "")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(msg, "\"") {
		return "", errors.New("invalid FTP working directory")
	}
	var b strings.Builder
	for i := 1; i < len(msg); i++ {
		if msg[i] == '"' {
			if i+1 == len(msg) || msg[i+1] != '"' {
				if !path.IsAbs(b.String()) {
					break
				}
				return b.String(), nil
			}
			i++
		}
		b.WriteByte(msg[i])
	}
	return "", errors.New("invalid FTP working directory")
}
func (c *Client) Mkdir(p string) error           { _, e := c.action(257, "MKD", p); return e }
func (c *Client) Remove(p string) error          { _, e := c.action(250, "DELE", p); return e }
func (c *Client) RemoveDirectory(p string) error { _, e := c.action(250, "RMD", p); return e }
func (c *Client) Chmod(p string, m os.FileMode) error {
	_, e := c.action(200, "SITE", "CHMOD "+strconv.FormatUint(uint64(m.Perm()), 8)+" "+p)
	return e
}
func (c *Client) Rename(from, to string) error {
	s, e := c.session()
	if e != nil {
		return e
	}
	_, _, e = s.cmd(350, "RNFR", from)
	if e == nil {
		_, _, e = s.cmd(250, "RNTO", to)
	}
	c.release(s, e)
	return e
}
func (c *Client) PosixRename(from, to string) error { return c.Rename(from, to) }
func unsupported(e error) bool {
	var v *textproto.Error
	return errors.As(e, &v) && (v.Code == 500 || v.Code == 501 || v.Code == 502 || v.Code == 504 || v.Code == 522)
}
func passivePort(reply string, extended bool) (int, error) {
	start := strings.LastIndexByte(reply, '(')
	end := strings.IndexByte(reply, ')')
	if start >= 0 && end > start+1 {
		args := reply[start+1 : end]
		if extended {
			parts := strings.Split(args, args[:1])
			if len(parts) == 5 && parts[1] == "" && parts[2] == "" && parts[4] == "" {
				n, e := strconv.ParseUint(parts[3], 10, 16)
				if e == nil && n > 0 {
					return int(n), nil
				}
			}
		} else {
			fields := strings.Split(args, ",")
			if len(fields) == 6 {
				var v [6]uint64
				for i, f := range fields {
					n, e := strconv.ParseUint(strings.TrimSpace(f), 10, 8)
					if e != nil {
						return 0, e
					}
					v[i] = n
				}
				if port := v[4]*256 + v[5]; port != 0 {
					return int(port), nil
				}
			}
		}
	}
	return 0, errors.New("invalid FTP passive port")
}

type stream struct {
	*socket
	c                 *Client
	s                 *control
	reading, finished bool
	result            error
}

func (c *Client) data(verb, p string, offset int64) (*stream, error) {
	s, e := c.session()
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			s.Close()
		}
	}()
	_, msg, e := s.cmd(229, "EPSV", "")
	extended := true
	if unsupported(e) {
		extended = false
		_, msg, e = s.cmd(227, "PASV", "")
	}
	if e != nil {
		return nil, e
	}
	port, e := passivePort(msg, extended)
	if e != nil {
		return nil, e
	}
	// Both channels go through the same configured host and proxy. The IPv4
	// address in PASV replies is often private and is not a redirect.
	d, e := c.socket(net.JoinHostPort(c.host, strconv.Itoa(port)))
	if e != nil {
		return nil, e
	}
	if offset > 0 {
		_, _, e = s.cmd(350, "REST", strconv.FormatInt(offset, 10))
	}
	if e == nil {
		_, _, e = s.cmd(1, verb, p)
	}
	if e != nil {
		d.Close()
		return nil, e
	}
	ok = true
	return &stream{socket: d, c: c, s: s, reading: verb != "STOR"}, nil
}
func (d *stream) finish(abort bool) error {
	if d.finished {
		return d.result
	}
	d.finished = true
	d.socket.Close()
	if abort {
		d.s.Close()
		return nil
	}
	_, _, d.result = d.s.response(2)
	d.c.release(d.s, d.result)
	return d.result
}
func (d *stream) Read(p []byte) (int, error) {
	if d.finished {
		if d.result != nil {
			return 0, d.result
		}
		return 0, io.EOF
	}
	d.SetReadDeadline(time.Now().Add(time.Minute))
	n, e := d.Conn.Read(p)
	if e == io.EOF {
		if err := d.finish(false); err != nil {
			e = err
		}
	} else if e != nil {
		d.finish(true)
	}
	return n, e
}
func (d *stream) Write(p []byte) (int, error) {
	d.SetWriteDeadline(time.Now().Add(time.Minute))
	n, e := d.Conn.Write(p)
	if e != nil {
		d.finish(true)
		d.result = e
	}
	return n, e
}
func (d *stream) Close() error                         { return d.finish(d.reading) }
func (c *Client) Open(p string) (io.ReadCloser, error) { return c.data("RETR", p, 0) }
func (c *Client) ReadDir(p string) ([]os.FileInfo, error) {
	d, e := c.data("MLSD", p, 0)
	machine := true
	if unsupported(e) {
		machine = false
		d, e = c.data("LIST", p, 0)
	}
	if e != nil {
		return nil, e
	}
	defer d.Close()
	scan := bufio.NewScanner(io.LimitReader(d, 32<<20+1))
	scan.Buffer(make([]byte, 4096), 128<<10)
	var entries []os.FileInfo
	var total int
	for scan.Scan() {
		line := bytes.TrimSuffix(scan.Bytes(), []byte("\r"))
		total += len(line) + 1
		if total > 32<<20 || len(entries) >= 200000 {
			return nil, errors.New("FTP directory too large")
		}
		info, e := parseEntry(string(line), machine)
		if e != nil {
			return nil, e
		}
		if info != nil {
			entries = append(entries, info)
		}
	}
	if e := scan.Err(); e != nil {
		return nil, e
	}
	if !d.finished {
		return nil, errors.New("FTP directory too large")
	}
	return entries, nil
}
func (c *Client) Lstat(p string) (os.FileInfo, error) {
	p = path.Clean(p)
	if p == "/" {
		return entry{name: "/", mode: os.ModeDir | 0755}, nil
	}
	// MLST returns facts for a single entry on the control channel. If the
	// server cannot stat it, list its parent to distinguish a missing file
	// from a directory the account cannot read.
	reply, err := c.action(250, "MLST", p)
	if err == nil {
		for line := range strings.SplitSeq(reply, "\n") {
			facts, name, found := strings.Cut(strings.TrimSpace(line), " ")
			if !found || !strings.Contains(facts, "=") || path.Base(name) != path.Base(p) {
				continue
			}
			if info, parseErr := parseEntry(facts+" "+path.Base(p), true); parseErr != nil || info != nil {
				return info, parseErr
			}
		}
	} else {
		var response *textproto.Error
		if !unsupported(err) && !(errors.As(err, &response) && response.Code == 550) {
			return nil, err
		}
	}
	list, e := c.ReadDir(path.Dir(p))
	if e != nil {
		return nil, e
	}
	for _, it := range list {
		if it.Name() == path.Base(p) {
			return it, nil
		}
	}
	return nil, &os.PathError{Op: "stat", Path: p, Err: os.ErrNotExist}
}
