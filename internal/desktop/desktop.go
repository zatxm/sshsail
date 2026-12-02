// Package desktop defines the remote display and input contracts used by the workspace.
package desktop

import (
	"context"
	"errors"
	"image"
	"net"
	"time"
)

type Dialer func(context.Context, string, string) (net.Conn, error)

type Options struct {
	Username, Password, Domain string
	AskCredentials             func() (string, string, error)
	AskPassword                func() (string, error)
	// The handshake asks the owner to verify the peer before requesting a password.
	VerifyCertificate func(string, []byte) error
	VerifyServerKey   func(string, []byte) error
	Notify            func()

	Width, Height, ColorDepth int
	Scale                     float32
	Encoding                  Encoding
	Effects                   *Effects

	Encrypted, Clipboard, Audio, Console bool
	StandardSecurity, LegacyTLS          bool
}

type Effects struct {
	Wallpaper     bool `json:"wallpaper,omitempty"`
	FontSmoothing bool `json:"font_smoothing,omitempty"`
	Composition   bool `json:"composition,omitempty"`
	WindowDrag    bool `json:"window_drag,omitempty"`
	Animations    bool `json:"animations,omitempty"`
	Themes        bool `json:"themes,omitempty"`
	CursorShadow  bool `json:"cursor_shadow,omitempty"`
}

func DefaultEffects() Effects { return Effects{Themes: true, CursorShadow: true, FontSmoothing: true} }

type Encoding string

const (
	EncodingRaw     Encoding = "raw"
	EncodingHextile Encoding = "hextile"
	EncodingZRLE    Encoding = "zrle"
	EncodingAuto    Encoding = ""
)

func (e Encoding) Valid() bool {
	return e == EncodingAuto || e == EncodingRaw || e == EncodingZRLE || e == EncodingHextile
}

type Info struct {
	Protocol, Name string
	Encrypted      bool
}

// Update consumes borrowed BGRX rows synchronously. Pitch includes any bytes
// between the end of the supplied rectangle and the next scanline.
type Presenter interface {
	Resize(w, h int)
	Update(x, y, w, h int, bgrx []byte, pitch int)
}

type Session interface {
	Info() Info
	Done() <-chan struct{}
	Err() error
	Close() error
	SetActive(bool)
	Size() (int, int)
	Present(Presenter) bool
	Bells() int
	SetClipboard(string) error
	RemoteClipboard() (string, bool)
	SendKey(KeyEvent) error
	SendText(string) error
	SendPointer(int, int, Buttons) error
	SendWheel(int, int, Wheel, Buttons) error
}

type Buttons uint8

const (
	ButtonLeft   Buttons = 1
	ButtonMiddle Buttons = 2
	ButtonRight  Buttons = 4
)

type Wheel struct{ X, Y int }
type KeyEvent struct {
	Key          Key
	Rune, Typed  rune
	Down, Repeat bool
}

// Named keys use X11 keysyms. Function keys are contiguous, as expected by
// the window event adapter. A character is carried in Rune, with IME/shifted
// text in Typed when available.
type Key uint16

const (
	KeyNone      Key = 0
	KeyBackspace Key = 0xff08
	KeyTab       Key = 0xff09
	KeyEnter     Key = 0xff0d
	KeyEscape    Key = 0xff1b
	KeyHome      Key = 0xff50
	KeyLeft      Key = 0xff51
	KeyUp        Key = 0xff52
	KeyRight     Key = 0xff53
	KeyDown      Key = 0xff54
	KeyPageUp    Key = 0xff55
	KeyPageDown  Key = 0xff56
	KeyEnd       Key = 0xff57
	KeyInsert    Key = 0xff63
	KeyMenu      Key = 0xff67
	KeyShift     Key = 0xffe1
	KeyControl   Key = 0xffe3
	KeyCapsLock  Key = 0xffe5
	KeyAlt       Key = 0xffe9
	KeyMeta      Key = 0xffeb
	KeyDelete    Key = 0xffff
)
const (
	KeyF1 Key = 0xffbe + iota
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
)

type PointerKind uint8

const (
	PointerNone PointerKind = iota
	PointerHidden
	PointerSystem
	PointerBitmap
)

type PointerShape struct {
	Width, Height, HotX, HotY int
	BGRA                      []byte
}

type PointerSource interface {
	Session
	PointerShape() (PointerKind, PointerShape, int)
}
type Resizer interface {
	Session
	CanResize() bool
	Resize(int, int, float32) error
}
type QualityAdjuster interface {
	Session
	SetQuality(int, Encoding) error
}
type LatencySource interface {
	NetworkRTT() (time.Duration, time.Time)
}

type FileClipboard interface {
	Session
	SetClipboardFiles([]string) (FileOffer, error)
}
type ImageClipboard interface {
	Session
	SetClipboardImage([]byte) error
}
type FileReceiver interface {
	Session
	RemoteFiles() (ReceivedFiles, bool)
	ReceivingFiles() (FileProgress, bool)
	CancelReceivingFiles()
}
type ReceivedFiles struct {
	Paths          []string
	Files, Folders int
	Bytes          uint64
	Skipped        int
	Err            error
}
type FileOffer struct {
	Files, Folders int
	Bytes          uint64
	Skipped        int
	FirstSkipped   string
}
type FileProgress struct {
	Name       string
	Done, Size int64
}

const MaxOfferFiles = 20000

var (
	ErrClipboardOff      = errors.New("clipboard sharing is disabled")
	ErrClipboardNotReady = errors.New("clipboard channel unavailable")
	ErrFilesUnsupported  = errors.New("peer does not support clipboard files")
	ErrPathTooLong       = errors.New("clipboard filename exceeds the protocol limit")
	ErrTooManyFiles      = errors.New("clipboard selection exceeds the file limit")
	ErrNothingToOffer    = errors.New("no transferable clipboard files")
)

// Damage bounds the number of repaint calls per UI frame. The fixed array
// lets a presenter take a value snapshot while the decoder starts another batch.
type Damage struct {
	areas [16]image.Rectangle
	count int
}

func (d *Damage) Add(r image.Rectangle) {
	if r.Empty() {
		return
	}
	if d.count == len(d.areas) {
		for _, a := range d.areas {
			r = r.Union(a)
		}
		d.count = 0
	}
	d.areas[d.count] = r
	d.count++
}
func (d *Damage) Rectangles() []image.Rectangle { return d.areas[:d.count] }
