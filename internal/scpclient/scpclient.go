// Package scpclient transfers files over the stdin and stdout of a remote scp process.
package scpclient

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"unicode"
)

type Channel interface {
	io.ReadWriteCloser
	CloseWrite() error
	Wait() error
	Stderr() string
}

type Start func(command string) (Channel, error)

type Limits struct {
	MaxFileSize, MaxTotalSize int64
	MaxEntries, MaxDepth      int
}

var DefaultLimits = Limits{1 << 40, 4 << 40, 100000, 128}

type Client struct {
	start  Start
	limits Limits
}

func New(start Start) *Client {
	return &Client{start: start, limits: DefaultLimits}
}

func (c *Client) SetLimits(l Limits) {
	c.limits = DefaultLimits
	if l.MaxFileSize > 0 {
		c.limits.MaxFileSize = l.MaxFileSize
	}
	if l.MaxTotalSize > 0 {
		c.limits.MaxTotalSize = l.MaxTotalSize
	}
	if l.MaxEntries > 0 {
		c.limits.MaxEntries = l.MaxEntries
	}
	if l.MaxDepth > 0 {
		c.limits.MaxDepth = l.MaxDepth
	}
}

var (
	ErrProtocol      = errors.New("invalid SCP record")
	ErrUnsafeName    = errors.New("invalid SCP filename")
	ErrTooLarge      = errors.New("SCP transfer limit exceeded")
	ErrSourceChanged = errors.New("SCP source ended before its declared size")
)

type RemoteError struct {
	Fatal   bool
	Message string
}

func (e *RemoteError) Error() string { return "scp: " + e.Message }
func (e *RemoteError) Is(target error) bool {
	m := strings.ToLower(e.Message)
	switch target {
	case fs.ErrPermission:
		return strings.Contains(m, "permission denied")
	case fs.ErrExist:
		return strings.Contains(m, "file exists")
	case fs.ErrNotExist:
		return strings.Contains(m, "no such file")
	}
	return false
}

func remoteMessage(s string, fatal bool) *RemoteError {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if b.Len() >= 300 {
			b.WriteRune('…')
			break
		}
		if unicode.IsControl(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	return &RemoteError{Fatal: fatal, Message: b.String()}
}

func checkName(s string) error {
	if s == "." || !filepath.IsLocal(s) || filepath.Base(s) != s || strings.ContainsAny(s, "/\r\n\x00") {
		return fmt.Errorf("%w: %q", ErrUnsafeName, s)
	}
	return nil
}

func Quote(s string) (string, error) {
	if s == "" || strings.ContainsAny(s, "\x00\r\n") {
		return "", ErrUnsafeName
	}
	return "'" + strings.Join(strings.Split(s, "'"), "'\\''") + "'", nil
}

// Command substitutes one shell word for each placeholder in a trusted template.
func Command(template string, args ...string) (string, error) {
	var cmd strings.Builder
	for _, a := range args {
		prefix, rest, ok := strings.Cut(template, "{}")
		if !ok {
			return "", errors.New("extra SCP command argument")
		}
		q, err := Quote(a)
		if err != nil {
			return "", err
		}
		cmd.WriteString(prefix)
		cmd.WriteString(q)
		template = rest
	}
	if strings.Contains(template, "{}") {
		return "", errors.New("missing SCP command argument")
	}
	cmd.WriteString(template)
	return cmd.String(), nil
}

type wire struct {
	ch     Channel
	input  *bufio.Reader
	buffer []byte
}

func (c *Client) transfer(direction, name string, tree bool, run func(*wire) error) (err error) {
	flags := direction
	if tree {
		flags += " -r"
	}
	cmd, err := Command("scp "+flags+" -p -- {}", name)
	if err != nil {
		return err
	}
	ch, err := c.start(cmd)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := ch.Close()
		if err == nil {
			err = closeErr
		}
	}()
	w := &wire{ch: ch, input: bufio.NewReaderSize(ch, 8192)}
	if err = run(w); err != nil {
		return err
	}
	_ = ch.CloseWrite()
	return exitStatus(ch)
}

func exitStatus(ch Channel) error {
	err := ch.Wait()
	if err == nil {
		return nil
	}
	msg := ch.Stderr()
	if strings.TrimSpace(msg) == "" {
		msg = err.Error()
	}
	return remoteMessage(msg, true)
}

func (w *wire) line() (string, error) {
	line, err := w.input.ReadSlice('\n')
	if len(line) > 4097 || errors.Is(err, bufio.ErrBufferFull) {
		return "", ErrProtocol
	}
	if err != nil {
		if err == io.EOF && len(line) != 0 {
			return "", io.ErrUnexpectedEOF
		}
		return "", err
	}
	return string(line[:len(line)-1]), nil
}

func (w *wire) status() error {
	var status [1]byte
	if _, err := io.ReadFull(w.input, status[:]); err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	switch status[0] {
	case 0:
		return nil
	case 1, 2:
		msg, err := w.line()
		if err != nil {
			return err
		}
		return remoteMessage(msg, status[0] == 2)
	default:
		return ErrProtocol
	}
}

func (w *wire) send(s string) error {
	n, err := io.WriteString(w.ch, s)
	if n != len(s) && err == nil {
		return io.ErrShortWrite
	}
	return err
}

// Reuse one buffer across the files in a directory transfer.
func (w *wire) copyBody(dst io.Writer, src io.Reader, length int64) error {
	if length == 0 {
		return nil
	}
	if w.buffer == nil {
		w.buffer = make([]byte, 32<<10)
	}
	n, err := io.CopyBuffer(dst, io.LimitReader(src, length), w.buffer)
	if err == nil && n != length {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (w *wire) exchange(s string) error {
	if err := w.send(s); err != nil {
		return err
	}
	return w.status()
}

func (c *Client) Run(command string, limit int) (out []byte, err error) {
	if limit < 0 {
		return nil, ErrTooLarge
	}
	ch, err := c.start(command)
	if err != nil {
		return nil, err
	}
	defer func() {
		closeErr := ch.Close()
		if err == nil {
			err = closeErr
		}
	}()
	_ = ch.CloseWrite()
	n := int64(limit)
	if n < math.MaxInt64 {
		n++
	}
	data, err := io.ReadAll(io.LimitReader(ch, n))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, ErrTooLarge
	}
	return data, exitStatus(ch)
}
