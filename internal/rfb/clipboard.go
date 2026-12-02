package rfb

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"strings"
	"unicode/utf8"
)

const encodingExtendedClipboard int32 = -1063131698
const (
	clipUTF8         uint32 = 1
	clipCaps         uint32 = 1 << 24
	clipRequest      uint32 = 1 << 25
	clipPeek         uint32 = 1 << 26
	clipNotify       uint32 = 1 << 27
	clipProvide      uint32 = 1 << 28
	clipFormats      uint32 = 0xffff
	clipboardActions        = clipNotify | clipRequest | clipProvide
)

type clipboardState struct {
	available, extended, queued bool
	pending                     string
	current                     []byte
}

func cutMessage(extended bool, data []byte) []byte {
	header := make([]byte, 8, 8+len(data))
	header[0] = 6
	size := int32(len(data))
	if extended {
		size = -size
	}
	binary.BigEndian.PutUint32(header[4:], uint32(size))
	return append(header, data...)
}
func extendedMessage(flags uint32, payload []byte) []byte {
	data := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(payload)), flags)
	return cutMessage(true, append(data, payload...))
}

func (c *Client) SendClipboard(text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.clipboard.available {
		c.clipboard.pending = strings.Clone(text[:min(len(text), MaxClipboard*utf8.UTFMax)])
		c.clipboard.queued = true
		return nil
	}
	return c.publishClipboard(text)
}

func (c *Client) publishClipboard(text string) error {
	if c.clipboard.extended {
		c.clipboard.current = encodeClipboard(text, true)
		return c.write(extendedMessage(clipNotify|clipUTF8, nil))
	}
	return c.write(cutMessage(false, encodeClipboard(text, false)))
}

func encodeClipboard(text string, extended bool) []byte {
	out := make([]byte, 0, min(len(text)+1, MaxClipboard))
	for _, r := range text {
		if r == '\r' {
			continue
		}
		if !extended {
			if len(out) == MaxClipboard {
				break
			}
			if r > 255 {
				r = '?'
			}
			out = append(out, byte(r))
			continue
		}
		n := utf8.RuneLen(r)
		if r == '\n' {
			n = 2
		}
		if len(out)+n >= MaxClipboard {
			break
		}
		if r == '\n' {
			out = append(out, '\r')
		}
		out = utf8.AppendRune(out, r)
	}
	if extended {
		out = append(out, 0)
	}
	return out
}

func (c *Client) flushClipboard() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enableClipboard()
}

func (c *Client) enableClipboard() error {
	c.clipboard.available = true
	if !c.clipboard.queued {
		return nil
	}
	text := c.clipboard.pending
	c.clipboard.pending = ""
	c.clipboard.queued = false
	return c.publishClipboard(text)
}

func (c *Client) cutText(s Sink) error {
	var header [7]byte
	if _, err := io.ReadFull(c.r, header[:]); err != nil {
		return err
	}
	signed := int64(int32(binary.BigEndian.Uint32(header[3:])))
	size := max(signed, -signed)
	if signed < 0 && size < 4 {
		return fmt.Errorf("%w: short extended clipboard header", ErrProtocol)
	}
	if size > 16<<20 {
		return fmt.Errorf("%w: oversized clipboard", ErrProtocol)
	}
	limit := int64(MaxClipboard)
	if signed < 0 {
		limit = 2*MaxClipboard + 1024
	}
	if size > limit {
		_, err := io.CopyN(io.Discard, c.r, size)
		return err
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c.r, data); err != nil {
		return err
	}
	if signed >= 0 {
		var text strings.Builder
		text.Grow(len(data))
		for _, b := range data {
			if b != '\r' {
				text.WriteRune(rune(b))
			}
		}
		s.ServerText(text.String())
		return nil
	}
	flags := binary.BigEndian.Uint32(data)
	if flags&clipCaps != 0 {
		if len(data)-4 < 4*bits.OnesCount32(flags&clipFormats) {
			return fmt.Errorf("%w: clipboard capabilities size", ErrProtocol)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		const needed = clipboardActions | clipUTF8
		if flags&needed == needed {
			c.clipboard.extended = true
			if err := c.write(extendedMessage(clipCaps|needed, []byte{0, 0, 0, 0})); err != nil {
				return err
			}
		}
		return c.enableClipboard()
	}
	offer := flags&clipUTF8 != 0
	switch flags &^ clipFormats {
	case clipNotify:
		if offer {
			return c.write(extendedMessage(clipRequest|clipUTF8, nil))
		}
	case clipProvide:
		if offer {
			return readClipboardText(s, data[4:])
		}
	case clipRequest, clipPeek:
		c.mu.Lock()
		data := c.clipboard.current
		c.mu.Unlock()
		if flags&clipPeek != 0 {
			if data != nil {
				return c.write(extendedMessage(clipNotify|clipUTF8, nil))
			}
			return c.write(extendedMessage(clipNotify, nil))
		}
		if offer && data != nil {
			var compressed bytes.Buffer
			stream := zlib.NewWriter(&compressed)
			_, err := stream.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
			if err == nil {
				_, err = stream.Write(data)
			}
			closeErr := stream.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			return c.write(extendedMessage(clipProvide|clipUTF8, compressed.Bytes()))
		}
	}
	return nil
}

func readClipboardText(s Sink, compressed []byte) error {
	stream, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return fmt.Errorf("%w: clipboard zlib: %v", ErrProtocol, err)
	}
	defer stream.Close()
	size, err := readU32(stream)
	if err != nil {
		return fmt.Errorf("%w: clipboard text length: %v", ErrProtocol, err)
	}
	if size > MaxClipboard {
		return nil
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(stream, b); err != nil {
		return fmt.Errorf("%w: clipboard text: %v", ErrProtocol, err)
	}
	b, _, _ = bytes.Cut(b, []byte{0})
	text := strings.ReplaceAll(string(b), "\r", "")
	s.ServerText(strings.ToValidUTF8(text, "\uFFFD"))
	return nil
}
