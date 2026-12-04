package rfb

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"sync"
	"time"
)

const (
	MaxDimension              = 16384
	MaxPixels                 = 7680 * 4320
	MaxClipboard              = 256 << 10
	EncodingRaw         int32 = 0
	EncodingCopyRect    int32 = 1
	EncodingRRE         int32 = 2
	EncodingHextile     int32 = 5
	EncodingZRLE        int32 = 16
	encodingLastRect    int32 = -224
	encodingDesktopSize int32 = -223
)

var (
	ErrAuthRequired      = errors.New("rfb: credentials required")
	ErrAuthFailed        = errors.New("rfb: authentication failed")
	ErrServerKeyRequired = errors.New("rfb: verify the server RSA key before signing in")
	ErrUnsupported       = errors.New("rfb: unsupported protocol or security mode")
	ErrProtocol          = errors.New("rfb: invalid protocol message")
)

type ServerError struct{ Reason string }

func (e *ServerError) Error() string { return "rfb: server refused the connection: " + e.Reason }

var DefaultEncodings = []int32{EncodingZRLE, EncodingHextile, EncodingRRE, EncodingCopyRect, EncodingRaw, encodingDesktopSize, encodingExtendedClipboard}

func PreferEncoding(preferred int32) []int32 {
	switch preferred {
	case EncodingZRLE, EncodingHextile, EncodingRaw, EncodingRRE:
		result := make([]int32, 1, len(DefaultEncodings))
		result[0] = preferred
		for _, enc := range DefaultEncodings {
			if enc != preferred {
				result = append(result, enc)
			}
		}
		return result
	}
	return DefaultEncodings
}

// A Sink consumes borrowed, synchronous BGRX updates in wire order.
type Sink interface {
	Resize(int, int)
	Update(x, y, w, h int, bgrx []byte, stride int)
	Copy(x, y, w, h, sourceX, sourceY int)
	Fill(x, y, w, h int, b, g, r byte)
	Bell()
	ServerText(string)
}

type Config struct {
	Username, Password string
	AskPassword        func() (string, error)
	AskCredentials     func() (string, string, error)
	VerifyServerKey    func([]byte) error
	Exclusive          bool
	Encodings          []int32
	PixelFormat        PixelFormat
	Timeout            time.Duration
}

type wireQuality struct {
	format    PixelFormat
	encodings []int32
}

type Client struct {
	conn              net.Conn
	r                 *bufio.Reader
	Name              string
	Version, Security int
	Encrypted         bool
	timeout           time.Duration

	writeMu                          sync.Mutex
	mu                               sync.Mutex
	bounds                           image.Rectangle
	active, running, requested, full bool
	retry                            *time.Timer
	format                           PixelFormat
	next                             *wireQuality
	clipboard                        clipboardState
	decoder                          decoder
}

func (c *Client) Size() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bounds.Dx(), c.bounds.Dy()
}
func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) write(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	for len(b) > 0 {
		n, err := c.conn.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func (c *Client) SetActive(active bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = active
	if !active {
		c.stopRetry()
	}
	if c.running {
		if err := c.request(); err != nil {
			_ = c.Close()
		}
	}
}

func (c *Client) SetQuality(format PixelFormat, encodings []int32) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	q := wireQuality{format: format, encodings: encodings}
	if len(encodings) > 65535 {
		return fmt.Errorf("%w: too many encodings", ErrProtocol)
	}
	if c.requested {
		q.encodings = append([]int32(nil), encodings...)
		c.next = &q
		return nil
	}
	return c.changeQuality(q)
}
func (c *Client) changeQuality(q wireQuality) error {
	order := q.encodings
	if order == nil {
		order = DefaultEncodings
	}
	message := q.format.pack()
	message = append(message, 2, 0)
	message = binary.BigEndian.AppendUint16(message, uint16(len(order)))
	for _, enc := range order {
		message = binary.BigEndian.AppendUint32(message, uint32(enc))
	}
	if err := c.write(message); err != nil {
		return err
	}
	c.format = q.format
	c.full = true
	return nil
}

func (c *Client) stopRetry() {
	if c.retry != nil {
		c.retry.Stop()
		c.retry = nil
	}
}

// Ask for a single outstanding update. Empty desktops are special: a 1x1
// probe wakes up servers that ignore requests until their capture starts.
func (c *Client) request() error {
	if !c.active {
		return nil
	}
	width, height := c.bounds.Dx(), c.bounds.Dy()
	incremental := !c.full
	if c.bounds.Empty() {
		if c.retry != nil {
			return nil
		}
		width, height = 1, 1
		incremental = false
	} else if c.requested {
		return nil
	}
	packet := [10]byte{3}
	if incremental {
		packet[1] = 1
	}
	binary.BigEndian.PutUint16(packet[6:], uint16(width))
	binary.BigEndian.PutUint16(packet[8:], uint16(height))
	if err := c.write(packet[:]); err != nil {
		return err
	}
	c.requested = true
	c.full = false
	if c.bounds.Empty() {
		// The callback takes mu before reading its identity.
		var timer *time.Timer
		timer = time.AfterFunc(2*time.Second, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.retry != timer {
				return
			}
			c.retry = nil
			if c.running {
				if err := c.request(); err != nil {
					_ = c.Close()
				}
			}
		})
		c.retry = timer
	}
	return nil
}

func (c *Client) Run(sink Sink) error {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return fmt.Errorf("%w: client is already receiving", ErrProtocol)
	}
	c.running, c.full = true, true
	initial := c.bounds
	err := c.request()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.running, c.requested = false, false
		c.stopRetry()
		c.decoder.close()
		c.mu.Unlock()
	}()
	if err != nil {
		return err
	}
	sink.Resize(initial.Dx(), initial.Dy())
	for {
		kind, err := c.r.ReadByte()
		if err != nil {
			return err
		}
		switch kind {
		case 0:
			err = c.frame(sink)
		case 1:
			var h [5]byte
			if _, err = io.ReadFull(c.r, h[:]); err == nil {
				_, err = io.CopyN(io.Discard, c.r, 6*int64(binary.BigEndian.Uint16(h[3:])))
			}
		case 2:
			sink.Bell()
		case 3:
			err = c.cutText(sink)
		default:
			return fmt.Errorf("%w: server message %d", ErrProtocol, kind)
		}
		if err != nil {
			return err
		}
	}
}

func (c *Client) frame(sink Sink) error {
	if err := c.flushClipboard(); err != nil {
		return err
	}
	var lead [3]byte
	if _, err := io.ReadFull(c.r, lead[:]); err != nil {
		return err
	}
	c.mu.Lock()
	bounds, format := c.bounds, c.format
	c.mu.Unlock()
	resized := false
rectangles:
	for range binary.BigEndian.Uint16(lead[1:]) {
		var wire [12]byte
		if _, err := io.ReadFull(c.r, wire[:]); err != nil {
			return err
		}
		x := int(binary.BigEndian.Uint16(wire[0:]))
		y := int(binary.BigEndian.Uint16(wire[2:]))
		w := int(binary.BigEndian.Uint16(wire[4:]))
		h := int(binary.BigEndian.Uint16(wire[6:]))
		switch encoding := int32(binary.BigEndian.Uint32(wire[8:])); encoding {
		case encodingLastRect:
			break rectangles
		case encodingDesktopSize:
			var err error
			bounds, err = desktopBounds(w, h)
			if err != nil {
				return err
			}
			sink.Resize(w, h)
			resized = true
		default:
			if x+w > bounds.Dx() || y+h > bounds.Dy() {
				return fmt.Errorf("%w: rectangle outside desktop", ErrProtocol)
			}
			if err := c.decoder.rectangle(c.r, sink, image.Rect(x, y, x+w, y+h), bounds, format, encoding); err != nil {
				return err
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bounds = bounds
	c.requested = false
	c.full = c.full || resized
	if !bounds.Empty() {
		c.stopRetry()
	}
	if c.next != nil {
		if err := c.changeQuality(*c.next); err != nil {
			return err
		}
		c.next = nil
	}
	return c.request()
}

func desktopBounds(w, h int) (image.Rectangle, error) {
	if w > MaxDimension || h > MaxDimension || int64(w)*int64(h) > MaxPixels {
		return image.Rectangle{}, fmt.Errorf("%w: desktop size %dx%d", ErrProtocol, w, h)
	}
	return image.Rect(0, 0, w, h), nil
}

func (c *Client) SendPointer(x, y int, buttons uint8) error {
	msg := [6]byte{5, buttons}
	binary.BigEndian.PutUint16(msg[2:], uint16(min(65535, max(0, x))))
	binary.BigEndian.PutUint16(msg[4:], uint16(min(65535, max(0, y))))
	return c.write(msg[:])
}
func (c *Client) SendKey(sym uint32, down bool) error {
	msg := [8]byte{4}
	if down {
		msg[1] = 1
	}
	binary.BigEndian.PutUint32(msg[4:], sym)
	return c.write(msg[:])
}
