package rfb

import (
	"bufio"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"image"
	"io"
)

type decoder struct {
	wire, pixels []byte
	compressed   compressedRectangle
	zip          io.ReadCloser
	tile         []byte
}

func (d *decoder) close() {
	if d.zip != nil {
		_ = d.zip.Close()
	}
	*d = decoder{}
}
func buffer(b *[]byte, n int) []byte {
	if cap(*b) < n {
		*b = make([]byte, n)
	}
	return (*b)[:n]
}
func (d *decoder) rectangle(r *bufio.Reader, s Sink, area, bounds image.Rectangle, f PixelFormat, enc int32) error {
	switch enc {
	case EncodingRaw:
		return d.raw(r, s, area, f, 64<<10)
	case EncodingCopyRect:
		var p [4]byte
		if _, err := io.ReadFull(r, p[:]); err != nil {
			return err
		}
		x, y := int(binary.BigEndian.Uint16(p[:2])), int(binary.BigEndian.Uint16(p[2:]))
		if x+area.Dx() > bounds.Dx() || y+area.Dy() > bounds.Dy() {
			return fmt.Errorf("%w: CopyRect source outside the desktop", ErrProtocol)
		}
		s.Copy(area.Min.X, area.Min.Y, area.Dx(), area.Dy(), x, y)
	case EncodingRRE:
		return d.rre(r, s, area, f)
	case EncodingHextile:
		return d.hextile(r, s, area, f)
	case EncodingZRLE:
		return d.zrle(r, s, area, f)
	default:
		return fmt.Errorf("%w: encoding %d", ErrProtocol, enc)
	}
	return nil
}

func (d *decoder) raw(r io.Reader, s Sink, a image.Rectangle, f PixelFormat, budget int) error {
	if a.Empty() {
		return nil
	}
	stride := a.Dx() * f.size()
	rows := max(1, budget/stride)
	for y := a.Min.Y; y < a.Max.Y; {
		h := min(rows, a.Max.Y-y)
		wire := buffer(&d.wire, stride*h)
		if _, err := io.ReadFull(r, wire); err != nil {
			return err
		}
		pixels := wire
		if f == Pixel8 || f == Pixel16 {
			pixels = buffer(&d.pixels, a.Dx()*h*4)
			f.expand(pixels, wire)
		}
		s.Update(a.Min.X, y, a.Dx(), h, pixels, a.Dx()*4)
		y += h
	}
	return nil
}
func pixel(r io.Reader, f PixelFormat, n int) ([4]byte, error) {
	var wire [4]byte
	_, err := io.ReadFull(r, wire[:n])
	return f.color(wire[:]), err
}
func paint(s Sink, a image.Rectangle, c [4]byte) {
	s.Fill(a.Min.X, a.Min.Y, a.Dx(), a.Dy(), c[0], c[1], c[2])
}
func (d *decoder) rre(r io.Reader, s Sink, a image.Rectangle, f PixelFormat) error {
	n, err := readU32(r)
	if err != nil {
		return err
	}
	if int64(n) > int64(a.Dx())*int64(a.Dy()) {
		return fmt.Errorf("%w: too many RRE rectangles", ErrProtocol)
	}
	bg, err := pixel(r, f, f.size())
	if err != nil {
		return err
	}
	paint(s, a, bg)
	pixelBytes := f.size()
	for range n {
		var item [12]byte
		if _, err := io.ReadFull(r, item[:pixelBytes+8]); err != nil {
			return err
		}
		p := item[pixelBytes:]
		x, y := int(binary.BigEndian.Uint16(p[:2])), int(binary.BigEndian.Uint16(p[2:4]))
		w, h := int(binary.BigEndian.Uint16(p[4:6])), int(binary.BigEndian.Uint16(p[6:8]))
		if x+w > a.Dx() || y+h > a.Dy() {
			return fmt.Errorf("%w: RRE rectangle out of bounds", ErrProtocol)
		}
		paint(s, image.Rect(x, y, x+w, y+h).Add(a.Min), f.color(item[:pixelBytes]))
	}
	return nil
}

func (d *decoder) hextile(r *bufio.Reader, s Sink, a image.Rectangle, f PixelFormat) error {
	const (
		raw      = 1
		bg       = 2
		fg       = 4
		subrects = 8
		colored  = 16
	)
	var background, foreground [4]byte
	for tile := range tiles(a, 16) {
		flags, err := r.ReadByte()
		if err != nil {
			return err
		}
		if flags&raw != 0 {
			if err := d.raw(r, s, tile, f, 16*16*4); err != nil {
				return err
			}
			continue
		}
		if flags&bg != 0 {
			background, err = pixel(r, f, f.size())
			if err != nil {
				return err
			}
		}
		if flags&fg != 0 {
			foreground, err = pixel(r, f, f.size())
			if err != nil {
				return err
			}
		}
		paint(s, tile, background)
		if flags&subrects == 0 {
			continue
		}
		n, err := r.ReadByte()
		if err != nil {
			return err
		}
		for range n {
			color := foreground
			if flags&colored != 0 {
				color, err = pixel(r, f, f.size())
				if err != nil {
					return err
				}
			}
			var pos [2]byte
			if _, err := io.ReadFull(r, pos[:]); err != nil {
				return err
			}
			x, y := int(pos[0]>>4), int(pos[0]&15)
			w, h := int(pos[1]>>4)+1, int(pos[1]&15)+1
			if x+w > tile.Dx() || y+h > tile.Dy() {
				return fmt.Errorf("%w: Hextile subrectangle out of bounds", ErrProtocol)
			}
			paint(s, image.Rect(x, y, x+w, y+h).Add(tile.Min), color)
		}
	}
	return nil
}
func tiles(a image.Rectangle, side int) func(func(image.Rectangle) bool) {
	return func(yield func(image.Rectangle) bool) {
		for y := a.Min.Y; y < a.Max.Y; y += side {
			for x := a.Min.X; x < a.Max.X; x += side {
				if !yield(image.Rect(x, y, min(x+side, a.Max.X), min(y+side, a.Max.Y))) {
					return
				}
			}
		}
	}
}

// A fresh wire byte limit for each rectangle feeds the same zlib stream.
// ReadByte prevents flate from wrapping this reader in another buffer.
type compressedRectangle struct {
	io.LimitedReader
	byte [1]byte
}

func (r *compressedRectangle) ReadByte() (byte, error) {
	_, err := io.ReadFull(&r.LimitedReader, r.byte[:])
	return r.byte[0], err
}

func (d *decoder) zrle(r io.Reader, s Sink, a image.Rectangle, f PixelFormat) error {
	length, err := readU32(r)
	if err != nil {
		return err
	}
	if int64(length) > int64(a.Dx())*int64(a.Dy())*5+(1<<20) {
		return fmt.Errorf("%w: ZRLE length %d", ErrProtocol, length)
	}
	if length == 0 {
		if a.Empty() {
			return nil
		}
		return fmt.Errorf("%w: empty ZRLE stream", ErrProtocol)
	}
	d.compressed.R, d.compressed.N = r, int64(length)
	if d.zip == nil {
		d.zip, err = zlib.NewReader(&d.compressed)
		if err != nil {
			return fmt.Errorf("%w: ZRLE header: %v", ErrProtocol, err)
		}
	}
	for tile := range tiles(a, 64) {
		dst := buffer(&d.tile, 4*tile.Dx()*tile.Dy())
		if err := decodeTile(d.zip, f, tile.Dx(), tile.Dy(), dst); err != nil {
			return err
		}
		s.Update(tile.Min.X, tile.Min.Y, tile.Dx(), tile.Dy(), dst, 4*tile.Dx())
	}
	_, err = io.CopyN(io.Discard, &d.compressed, d.compressed.N)
	return err
}

func decodeTile(r io.Reader, f PixelFormat, w, h int, dst []byte) error {
	var octet [1]byte
	next := func() (byte, error) { _, err := io.ReadFull(r, octet[:]); return octet[0], err }
	mode, err := next()
	if err != nil {
		return err
	}
	count := int(mode & 127)
	if mode == 129 || mode > 16 && mode < 128 {
		return fmt.Errorf("%w: ZRLE tile type %d", ErrProtocol, mode)
	}
	size := f.compressedSize()
	if mode == 0 {
		if size == 3 {
			// Expand backwards inside the output buffer, without per-pixel reads.
			n := w * h
			if _, err := io.ReadFull(r, dst[:n*3]); err != nil {
				return err
			}
			for i := n - 1; i >= 0; i-- {
				copy(dst[i*4:i*4+3], dst[i*3:i*3+3])
				dst[i*4+3] = 0
			}
			return nil
		}
		if _, err := io.ReadFull(r, dst[:w*h*size]); err != nil {
			return err
		}
		for i := w*h - 1; i >= 0; i-- {
			c := f.color(dst[i*size:])
			copy(dst[4*i:], c[:])
		}
		return nil
	}
	var palette [127][4]byte
	if count > 0 {
		var packed [127 * 3]byte
		if _, err := io.ReadFull(r, packed[:count*size]); err != nil {
			return err
		}
		for i := range count {
			palette[i] = f.color(packed[i*size:])
		}
	}
	if mode == 1 {
		fillPixels(dst, palette[0])
		return nil
	}
	if mode < 128 {
		bits := 1
		if count > 4 {
			bits = 4
		} else if count > 2 {
			bits = 2
		}
		for y := range h {
			var row [32]byte
			if _, err := io.ReadFull(r, row[:(w*bits+7)/8]); err != nil {
				return err
			}
			for x := range w {
				bit := x * bits
				index := int(row[bit/8]>>uint(8-bits-bit%8)) & (1<<bits - 1)
				if index >= count {
					return fmt.Errorf("%w: ZRLE palette index %d", ErrProtocol, index)
				}
				copy(dst[4*(y*w+x):], palette[index][:])
			}
		}
		return nil
	}
	for offset := 0; offset < len(dst); {
		runEncoded := count == 0
		var c [4]byte
		if count == 0 {
			c, err = pixel(r, f, size)
			if err != nil {
				return err
			}
		} else {
			index, err := next()
			if err != nil {
				return err
			}
			if int(index&127) >= count {
				return fmt.Errorf("%w: ZRLE palette index %d", ErrProtocol, index&127)
			}
			c = palette[index&127]
			runEncoded = index&128 != 0
		}
		run := 1
		available := (len(dst) - offset) / 4
		for runEncoded {
			extra, err := next()
			if err != nil {
				return err
			}
			run += int(extra)
			if run > available {
				return fmt.Errorf("%w: ZRLE run exceeds tile", ErrProtocol)
			}
			runEncoded = extra == 255
		}
		end := offset + run*4
		fillPixels(dst[offset:end], c)
		offset = end
	}
	return nil
}
func fillPixels(out []byte, c [4]byte) {
	n := copy(out, c[:])
	for n < len(out) {
		n += copy(out[n:], out[:n])
	}
}
