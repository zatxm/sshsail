package rdp

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
)

const LevelTrace = slog.LevelDebug - 4

type KeyboardMode uint8

const (
	KeyboardScancode KeyboardMode = iota
	KeyboardUnicode
)

type SecurityMode uint8

const (
	// SecurityNegotiate requests TLS, with CredSSP when offered.
	SecurityNegotiate SecurityMode = iota
	// SecurityStandard selects legacy RDP security for a server configured for it.
	SecurityStandard
)

// Options describes the endpoint, desktop and features requested at login.
type Options struct {
	Host, Username, Password, Domain, Cookie string
	Port                                     int
	Security                                 SecurityMode
	LegacyTLS                                bool

	// Dial may provide a proxy or tunnel for the transport.
	Dial func(context.Context, string, string) (net.Conn, error)
	// VerifyCertificate runs before the authenticated login. SshSail supplies
	// the endpoint's trust policy here because RDP commonly uses private CAs.
	VerifyCertificate func([]byte) error
	// AskPassword supplies the password when Password is empty. The client
	// calls it once, after the server certificate is accepted and before the
	// password is first sent, and keeps the result for reconnects.
	AskPassword func() (string, error)

	Width, Height, Depth                  uint16
	DesktopScaleFactor, DeviceScaleFactor uint32
	Monitors                              []MonitorConfig
	GFX, NoAVC                            bool
	Wallpaper, FullWindowDrag             bool
	MenuAnimations, Theming               bool
	CursorShadow, CursorSettings          bool
	FontSmoothing, DesktopComposition     bool

	KeyboardMode KeyboardMode
	Clipboard    bool
	// Sound opens the PCM output sink. Leaving it nil disables remote sound.
	Sound func(sampleRate uint32, channels uint16) (io.WriteCloser, error)

	ConsoleSession       bool
	AutoReconnect        bool
	MaxReconnectAttempts int
	Logger               *slog.Logger
}

type MonitorConfig struct {
	X, Y, Width, Height int
	Primary             bool
}

func DefaultOptions() *Options {
	return &Options{Port: 3389, Width: 1600, Height: 900, Depth: 32, Clipboard: true,
		Theming: true, CursorShadow: true, CursorSettings: true, FontSmoothing: true,
		Logger: slog.New(slog.DiscardHandler)}
}

// Validate fills the wire defaults and checks the monitor topology and DPI.
func (o *Options) Validate() error {
	if o.Host == "" {
		return ErrNoHost
	}
	if o.Port < 1 || o.Port > 65535 {
		o.Port = 3389
	}
	for _, size := range [...]struct {
		value    *uint16
		fallback uint16
	}{{&o.Width, 1024}, {&o.Height, 768}, {&o.Depth, 32}} {
		if *size.value == 0 {
			*size.value = size.fallback
		}
	}
	scales := []uint32{0, 100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500}
	if !slices.Contains(scales, o.DesktopScaleFactor) {
		return fmt.Errorf("unsupported RDP desktop scale %d%%", o.DesktopScaleFactor)
	}
	switch o.DeviceScaleFactor {
	case 0, 100, 140, 180:
	default:
		o.DeviceScaleFactor = 0
	}
	primary := 0
	for i := range o.Monitors {
		m := &o.Monitors[i]
		m.Width &= ^1
		if !m.Primary {
			continue
		}
		if m.X != 0 || m.Y != 0 {
			return ErrMonitorPrimaryPosition
		}
		primary++
	}
	if len(o.Monitors) != 0 && primary != 1 {
		return ErrMonitorPrimaryCount
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return nil
}
