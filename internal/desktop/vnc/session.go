// Package vnc connects the desktop workspace to an RFB server.
package vnc

import (
	"context"
	"errors"
	"sync"

	"github.com/zatxm/sshsail/internal/desktop"
	"github.com/zatxm/sshsail/internal/rfb"
)

type Session struct {
	*desktop.Frame
	connection  *rfb.Client
	description desktop.Info
	done        chan struct{}
	notify      func()
	clipboard   bool
	mu          sync.Mutex
	text        *string
	bells       int
	stopping    bool
	result      error
}

func parameters(depth int, preference desktop.Encoding) (rfb.PixelFormat, []int32) {
	format := rfb.Pixel32
	switch depth {
	case 8:
		format = rfb.Pixel8
	case 16:
		format = rfb.Pixel16
	}
	switch preference {
	case desktop.EncodingRaw:
		return format, rfb.PreferEncoding(rfb.EncodingRaw)
	case desktop.EncodingHextile:
		return format, rfb.PreferEncoding(rfb.EncodingHextile)
	case desktop.EncodingZRLE:
		return format, rfb.PreferEncoding(rfb.EncodingZRLE)
	}
	return format, nil
}

func Open(ctx context.Context, dial desktop.Dialer, address string, opts desktop.Options) (*Session, error) {
	wire, err := dial(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	interrupt := context.AfterFunc(ctx, func() { wire.Close() })
	var cfg rfb.Config
	cfg.PixelFormat, cfg.Encodings = parameters(opts.ColorDepth, opts.Encoding)
	cfg.Username, cfg.Password = opts.Username, opts.Password
	cfg.AskCredentials, cfg.AskPassword = opts.AskCredentials, opts.AskPassword
	if verify := opts.VerifyServerKey; verify != nil {
		cfg.VerifyServerKey = func(der []byte) error { return verify(address, der) }
	}
	client, err := rfb.Connect(wire, cfg)
	interrupt()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		wire.Close()
		return nil, err
	}

	s := &Session{Frame: desktop.NewFrame(opts.Notify), connection: client, done: make(chan struct{}), notify: opts.Notify, clipboard: opts.Clipboard}
	s.description = desktop.Info{Name: client.Name, Protocol: "VNC", Encrypted: client.Encrypted || opts.Encrypted}
	go s.listen()
	return s, nil
}

func (s *Session) listen() {
	err := s.connection.Run(s)
	s.connection.Close()
	s.Frame.Release()
	s.mu.Lock()
	if !s.stopping {
		s.result = err
	}
	s.text = nil
	s.mu.Unlock()
	close(s.done)
	s.changed()
}

func (s *Session) changed() {
	if s.notify != nil {
		s.notify()
	}
}
func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Info() desktop.Info    { return s.description }
func (s *Session) SetActive(on bool)     { s.connection.SetActive(on) }
func (s *Session) SetQuality(depth int, pref desktop.Encoding) error {
	return s.connection.SetQuality(parameters(depth, pref))
}
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}
func (s *Session) Close() error {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	return s.connection.Close()
}
func (s *Session) Bell() {
	s.mu.Lock()
	s.bells++
	s.mu.Unlock()
	s.changed()
}
func (s *Session) Bells() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := s.bells
	s.bells = 0
	return count
}
func (s *Session) ServerText(value string) {
	if s.clipboard {
		s.mu.Lock()
		s.text = &value
		s.mu.Unlock()
		s.changed()
	}
}
func (s *Session) RemoteClipboard() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.text == nil {
		return "", false
	}
	v := *s.text
	s.text = nil
	return v, true
}
func (s *Session) SetClipboard(value string) error {
	if s.clipboard {
		return s.connection.SendClipboard(value)
	}
	return nil
}

const heldButtons = desktop.ButtonLeft | desktop.ButtonMiddle | desktop.ButtonRight

func (s *Session) SendPointer(x, y int, b desktop.Buttons) error {
	return s.connection.SendPointer(x, y, uint8(b&heldButtons))
}

func (s *Session) SendWheel(x, y int, w desktop.Wheel, b desktop.Buttons) error {
	base := uint8(b & heldButtons)
	for axis, delta := range [...]int{w.Y, w.X} {
		mask := uint8(1) << (3 + axis*2)
		delta = min(10, max(-10, delta))
		if delta > 0 {
			mask <<= 1
		} else {
			delta = -delta
		}
		for range delta {
			if err := s.connection.SendPointer(x, y, base|mask); err != nil {
				return err
			}
			if err := s.connection.SendPointer(x, y, base); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *Session) SendKey(e desktop.KeyEvent) error {
	if sym := keysymFor(e); !e.Repeat && sym != 0 {
		return s.connection.SendKey(sym, e.Down)
	}
	return nil
}

func (s *Session) SendText(text string) error {
	const limit = 16 << 10
	count := 0
	for _, r := range text {
		count++
		if count > limit {
			return errors.New("vnc: text too long to type")
		}
		key := desktop.KeyEvent{Rune: r}
		if r == '\n' {
			key = desktop.KeyEvent{Key: desktop.KeyEnter}
		}
		sym := keysymFor(key)
		if sym == 0 {
			continue
		}
		if err := s.connection.SendKey(sym, true); err != nil {
			return err
		}
		if err := s.connection.SendKey(sym, false); err != nil {
			return err
		}
	}
	return nil
}
