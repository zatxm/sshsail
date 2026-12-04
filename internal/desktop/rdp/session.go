// Package rdp connects a workspace tab to an rdpcore client.
package rdp

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/zatxm/sshsail/internal/audio"
	"github.com/zatxm/sshsail/internal/desktop"
	rdpcore "github.com/zatxm/sshsail/internal/rdpcore"
	"go.uber.org/zap"
	"go.uber.org/zap/exp/zapslog"
)

const (
	DefaultWidth     = 1600
	DefaultHeight    = 900
	minSize          = 200
	maxSize          = rdpcore.MaxDesktopSize
	handshakeTimeout = 45 * time.Second
)

var (
	ErrAuthRequired = errors.New("rdp: password required")
	ErrAuthFailed   = errors.New("rdp: credentials refused")
	ErrTLSFailed    = rdpcore.ErrTLSFailed
)

type Session struct {
	client         *rdpcore.Client
	info           desktop.Info
	notify         func()
	done           chan struct{}
	mu             sync.Mutex
	stopping       bool
	err            error
	cursor         desktop.PointerShape
	cursorKind     desktop.PointerKind
	cursorRevision int
	screen         displayState
	clip           clipboardState
	input          inputState
}

func applyQuality(c *rdpcore.Options, o desktop.Options) {
	c.GFX = o.ColorDepth != 16 && o.ColorDepth != 24
	if !c.GFX {
		c.Depth = uint16(o.ColorDepth)
	}
	effects := desktop.DefaultEffects()
	if o.Effects != nil {
		effects = *o.Effects
	}
	c.Theming, c.Wallpaper, c.CursorShadow = effects.Themes, effects.Wallpaper, effects.CursorShadow
	c.DesktopComposition, c.FontSmoothing = effects.Composition, effects.FontSmoothing
	c.FullWindowDrag, c.MenuAnimations = effects.WindowDrag, effects.Animations
}

func clampSize(w, h int) (int, int) {
	return min(maxSize, max(minSize, w)) &^ 1, min(maxSize, max(minSize, h))
}
func scalePercent(scale float32) uint32 {
	levels := [...]uint32{100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500}
	for i := 1; i < len(levels); i++ {
		if scale*200 <= float32(levels[i]+levels[i-1]) {
			return levels[i-1]
		}
	}
	return levels[len(levels)-1]
}

// The core may open a new socket while negotiating security. Cancel the actual
// transport during the handshake, including a dial still waiting on a proxy.
type handshake struct {
	mu       sync.Mutex
	wire     net.Conn
	deadline time.Time
}

func (h *handshake) timeout(t time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.deadline = t
	if h.wire != nil {
		_ = h.wire.SetDeadline(t)
	}
}

func (h *handshake) interrupt() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.wire != nil {
		_ = h.wire.Close()
	}
}

func (h *handshake) dialer(ctx context.Context, address string, dial desktop.Dialer) desktop.Dialer {
	return func(limit context.Context, network, _ string) (net.Conn, error) {
		pending, cancel := context.WithCancel(limit)
		stop := context.AfterFunc(ctx, cancel)
		wire, err := dial(pending, network, address)
		stop()
		cancel()
		if err != nil {
			return nil, err
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if err := ctx.Err(); err != nil {
			wire.Close()
			return nil, err
		}
		_ = wire.SetDeadline(h.deadline)
		h.wire = wire
		return wire, nil
	}
}

func Open(ctx context.Context, dial desktop.Dialer, address string, o desktop.Options) (*Session, error) {
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(service, 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("rdp: invalid port %q", service)
	}
	if o.Password == "" && o.AskPassword == nil {
		return nil, ErrAuthRequired
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := rdpcore.DefaultOptions()
	c.Host, c.Port = host, int(port)
	c.Username, c.Password, c.Domain = o.Username, o.Password, o.Domain
	w, h := o.Width, o.Height
	if w <= 0 || h <= 0 {
		w, h = DefaultWidth, DefaultHeight
	}
	w, h = clampSize(w, h)
	c.Width, c.Height = uint16(w), uint16(h)
	if pct := scalePercent(o.Scale); pct != 100 {
		c.DesktopScaleFactor = pct
	}
	c.NoAVC = true // The negotiated codecs must have a local decoder.
	c.ConsoleSession, c.Clipboard, c.LegacyTLS = o.Console, o.Clipboard, o.LegacyTLS
	applyQuality(c, o)
	if l := zap.L(); l.Core().Enabled(zap.WarnLevel) {
		c.Logger = slog.New(zapslog.NewHandler(l.WithOptions(zap.IncreaseLevel(zap.WarnLevel)).Core(), zapslog.WithName("rdp")))
	}
	if o.Audio {
		c.Sound = func(rate uint32, channels uint16) (io.WriteCloser, error) {
			return audio.Open(audio.Format{Channels: int(channels), SampleRate: int(rate)})
		}
	}
	link := &handshake{deadline: time.Now().Add(handshakeTimeout)}
	c.Dial = link.dialer(ctx, address, dial)
	if o.StandardSecurity {
		c.Security = rdpcore.SecurityStandard
	}
	// The client keeps its own copy of these options; it asks for the password
	// itself, after the certificate is trusted, so the answer reaches the login.
	if o.AskPassword != nil {
		c.AskPassword = func() (string, error) {
			link.timeout(time.Time{})
			defer func() { link.timeout(time.Now().Add(handshakeTimeout)) }()
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return o.AskPassword()
		}
	}
	c.VerifyCertificate = func(der []byte) error {
		link.timeout(time.Time{})
		defer func() { link.timeout(time.Now().Add(handshakeTimeout)) }()
		if o.VerifyCertificate != nil {
			if err := o.VerifyCertificate(address, der); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	client, err := rdpcore.NewClient(c)
	if err != nil {
		return nil, err
	}
	s := &Session{client: client, done: make(chan struct{}), notify: o.Notify, info: desktop.Info{Protocol: "RDP", Name: host, Encrypted: !o.StandardSecurity}}
	s.screen.setBounds(image.Rect(0, 0, w, h))
	s.bindDisplay()
	if o.Clipboard {
		s.bindClipboard()
	}
	client.OnNetworkRTTChanged(s.wake)
	client.OnDisconnect(s.finish)
	stop := context.AfterFunc(ctx, link.interrupt)
	err = client.Connect()
	stop()
	if cause := ctx.Err(); cause != nil {
		err = cause
	}
	if err != nil {
		_ = client.Close()
		if errors.Is(err, rdpcore.ErrAuthFailed) {
			return nil, fmt.Errorf("%w: %w", ErrAuthFailed, err)
		}
		return nil, err
	}
	link.timeout(time.Time{})
	return s, nil
}

func (s *Session) wake() {
	if s.notify != nil {
		s.notify()
	}
}
func (s *Session) Done() <-chan struct{}                  { return s.done }
func (s *Session) Info() desktop.Info                     { return s.info }
func (s *Session) Bells() int                             { return 0 }
func (s *Session) NetworkRTT() (time.Duration, time.Time) { return s.client.NetworkRTT() }
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}
func (s *Session) finish(cause error) {
	s.mu.Lock()
	select {
	case <-s.done:
		s.mu.Unlock()
		return
	default:
	}
	if !s.stopping {
		s.err = cause
	}
	s.cursorKind = desktop.PointerSystem
	s.cursor = desktop.PointerShape{}
	s.cursorRevision++
	close(s.done)
	s.mu.Unlock()
	s.wake()
}
func (s *Session) Close() error {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	err := s.client.Close()
	s.finish(nil)
	return err
}

// WaitReleased is called by the connection worker after Close.
func (s *Session) WaitReleased() {
	s.client.WaitReleased()
	d := &s.screen
	d.mu.Lock()
	d.bounds, d.damage = image.Rectangle{}, desktop.Damage{}
	d.resize, d.band = false, nil
	d.mu.Unlock()
}
