// Package telnet provides the TCP terminal transport and its option negotiation.
package telnet

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/zatxm/sshsail/internal/termsize"
)

const (
	endOption   byte = 240
	beginOption byte = 250
	offer       byte = 251
	withdraw    byte = 252
	request     byte = 253
	decline     byte = 254
	command     byte = 255

	binaryData   byte = 0
	serverEcho   byte = 1
	noGoAhead    byte = 3
	terminalName byte = 24
	windowSize   byte = 31

	inputLimit  = 64 << 10
	outputLimit = 8 << 20
)

type Config struct {
	Cols, Rows int
	Term       string
	Notify     func()
	KeepAlive  time.Duration
}

type Dialer func(context.Context, string) (net.Conn, error)

func Dial(ctx context.Context, address string, timeout time.Duration, dial Dialer, cfg Config) (*Session, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var conn net.Conn
	var err error
	if dial == nil {
		conn, err = new(net.Dialer).DialContext(ctx, "tcp", address)
	} else {
		conn, err = dial(ctx, address)
	}
	if err != nil {
		return nil, err
	}
	return Start(conn, cfg), nil
}

type Session struct {
	conn  net.Conn
	cfg   Config
	done  chan struct{}
	ready chan struct{}

	mu          sync.Mutex
	in, out     bytes.Buffer
	failure     error
	closed      bool
	local, peer [256]bool
	lastCR      bool
}

func Start(conn net.Conn, cfg Config) *Session {
	if cfg.Term == "" {
		cfg.Term = "xterm-256color"
	}
	s := &Session{cfg: cfg, conn: conn, done: make(chan struct{}), ready: make(chan struct{}, 1)}
	go s.transmit()
	go func() { s.finish(s.receive()) }()
	if cfg.KeepAlive > 0 {
		go s.keepAlive()
	}
	return s
}

func (s *Session) keepAlive() {
	ticker := time.NewTicker(s.cfg.KeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.mu.Lock()
			_ = s.enqueue([]byte{command, 241}) // IAC NOP
			s.mu.Unlock()
		}
	}
}

func (s *Session) notify() {
	if s.cfg.Notify != nil {
		s.cfg.Notify()
	}
}

func (s *Session) finish(err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		s.failure = err
	}
	s.in.Reset()
	s.mu.Unlock()
	_ = s.conn.Close()
	close(s.done)
	s.notify()
}

func (s *Session) Close()                { s.finish(nil) }
func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failure
}

func (s *Session) Drain(dst []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	dst = append(dst, s.out.Bytes()...)
	if s.out.Cap() > 256<<10 {
		s.out = bytes.Buffer{}
	} else {
		s.out.Reset()
	}
	return dst
}

// All writes, including option replies, share a byte-ordered queue.
func (s *Session) enqueue(data []byte) bool {
	if s.closed || len(data) > inputLimit-s.in.Len() {
		return false
	}
	s.in.Write(data)
	select {
	case s.ready <- struct{}{}:
	default:
	}
	return true
}

func (s *Session) transmit() {
	var batch bytes.Buffer
	for {
		select {
		case <-s.done:
			return
		case <-s.ready:
			s.mu.Lock()
			s.in, batch = batch, s.in
			s.mu.Unlock()
			if batch.Len() != 0 {
				_ = s.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if _, err := batch.WriteTo(s.conn); err != nil {
					s.finish(err)
					return
				}
			}
		}
	}
}

func (s *Session) Write(input []byte) bool {
	if len(input) == 0 {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(input) > inputLimit-s.in.Len() {
		return false
	}
	if bytes.IndexByte(input, '\r') < 0 && bytes.IndexByte(input, command) < 0 {
		return s.enqueue(input)
	}
	wire := make([]byte, 0, len(input))
	for i, b := range input {
		wire = append(wire, b)
		if b == command {
			wire = append(wire, command)
		} else if b == '\r' && !s.local[binaryData] && (i+1 == len(input) || input[i+1] != '\n') {
			wire = append(wire, 0)
		}
	}
	return s.enqueue(wire)
}

func optionFrame(option byte, payload []byte) []byte {
	frame := []byte{command, beginOption, option}
	for _, b := range payload {
		frame = append(frame, b)
		if b == command {
			frame = append(frame, command)
		}
	}
	return append(frame, command, endOption)
}

func (s *Session) sizeFrame() []byte {
	var size [4]byte
	binary.BigEndian.PutUint16(size[:2], uint16(min(65535, max(1, s.cfg.Cols))))
	binary.BigEndian.PutUint16(size[2:], uint16(min(65535, max(1, s.cfg.Rows))))
	return optionFrame(windowSize, size[:])
}
func (s *Session) Resize(size termsize.Size) {
	s.mu.Lock()
	s.cfg.Cols, s.cfg.Rows = size.Cols, size.Rows
	ok := !s.local[windowSize] || s.enqueue(s.sizeFrame())
	s.mu.Unlock()
	if !ok {
		s.finish(errBacklog)
	}
}

var errBacklog = errors.New("telnet: outgoing data exceeds buffer limit")

func (s *Session) negotiate(verb, opt byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := &s.peer[opt]
	accept := opt == binaryData || opt == noGoAhead || opt == serverEcho
	yes, no := request, decline
	if verb == request || verb == decline {
		enabled = &s.local[opt]
		accept = opt == binaryData || opt == noGoAhead || opt == terminalName || opt == windowSize
		yes, no = offer, withdraw
	}
	wanted := verb == offer || verb == request
	next := wanted && accept
	if *enabled == next && (!wanted || accept) {
		return nil
	}
	*enabled = next
	reply := []byte{command, no, opt}
	if next {
		reply[1] = yes
		if verb == request && opt == windowSize {
			reply = append(reply, s.sizeFrame()...)
		}
	}
	if !s.enqueue(reply) {
		return errBacklog
	}
	return nil
}

func (s *Session) suboption(r *bufio.Reader) error {
	// Only TERMINAL-TYPE SEND needs an answer. Consume other options without
	// allocating storage for a payload of arbitrary length.
	var first [2]byte
	count := 0
	for {
		b, err := r.ReadByte()
		if err != nil {
			return err
		}
		if b == command {
			b, err = r.ReadByte()
			if err != nil {
				return err
			}
			if b == endOption {
				break
			}
			if b != command {
				continue
			}
		}
		if count < len(first) {
			first[count] = b
			count++
		}
	}
	if count == 2 && first == [2]byte{terminalName, 1} {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.local[terminalName] && !s.enqueue(optionFrame(terminalName, append([]byte{0}, s.cfg.Term...))) {
			return errBacklog
		}
	}
	return nil
}

func (s *Session) display(block []byte) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return net.ErrClosed
	}
	if len(block) > outputLimit-s.out.Len() {
		s.mu.Unlock()
		return errors.New("telnet: terminal output exceeds buffer limit")
	}
	notify := s.out.Len() == 0
	if s.peer[binaryData] {
		s.lastCR = false
		s.out.Write(block)
	} else {
		for _, b := range block {
			if !(s.lastCR && b == 0) {
				s.out.WriteByte(b)
			}
			s.lastCR = b == '\r'
		}
	}
	s.mu.Unlock()
	if notify {
		s.notify()
	}
	return nil
}

func (s *Session) receive() error {
	r := bufio.NewReader(s.conn)
	for {
		if _, err := r.Peek(1); err != nil {
			return err
		}
		available, _ := r.Peek(r.Buffered())
		n := bytes.IndexByte(available, command)
		if n < 0 {
			n = len(available)
		}
		if n > 0 {
			if err := s.display(available[:n]); err != nil {
				return err
			}
			r.Discard(n)
			continue
		}
		r.Discard(1)
		code, err := r.ReadByte()
		if err != nil {
			return err
		}
		switch code {
		case command:
			err = s.display([]byte{command})
		case beginOption:
			err = s.suboption(r)
		case offer, withdraw, request, decline:
			var opt byte
			opt, err = r.ReadByte()
			if err == nil {
				err = s.negotiate(code, opt)
			}
		}
		if err != nil {
			return err
		}
	}
}
