package cliprdr

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"unicode/utf16"
)

func appendUTF16(dst []byte, r rune) []byte {
	if r <= 0xffff {
		return binary.LittleEndian.AppendUint16(dst, uint16(r))
	}
	high, low := utf16.EncodeRune(r)
	dst = binary.LittleEndian.AppendUint16(dst, uint16(high))
	return binary.LittleEndian.AppendUint16(dst, uint16(low))
}

func findUTF16End(data []byte) int {
	for i := 0; i+1 < len(data); i += 2 {
		if data[i] == 0 && data[i+1] == 0 {
			return i
		}
	}
	return -1
}

func utf16String(wire []byte) string {
	var text strings.Builder
	text.Grow(len(wire) / 2)
	for len(wire) >= 2 {
		r := rune(binary.LittleEndian.Uint16(wire))
		wire = wire[2:]
		if r >= 0xd800 && r <= 0xdbff && len(wire) >= 2 {
			second := rune(binary.LittleEndian.Uint16(wire))
			if second >= 0xdc00 && second <= 0xdfff {
				r = utf16.DecodeRune(r, second)
				wire = wire[2:]
			}
		}
		text.WriteRune(r)
	}
	return text.String()
}

func textToWire(text string) []byte {
	wire := make([]byte, 0, 2*len(text)+2)
	prev := rune(0)
	for _, r := range text {
		if r == 0 {
			break
		}
		if r == '\n' && prev != '\r' {
			wire = append(wire, '\r', 0)
		}
		wire = appendUTF16(wire, r)
		prev = r
	}
	return append(wire, 0, 0)
}

func textFromWire(wire []byte) string {
	if end := findUTF16End(wire); end >= 0 {
		wire = wire[:end]
	}
	return strings.ReplaceAll(utf16String(wire), "\r\n", "\n")
}

const (
	infoHeaderSize     = 40
	rgbBitmap          = 0
	bitfieldsBitmap    = 3
	maxClipboardPixels = 8192 * 8192
)

var errBitmap = errors.New("RDP clipboard: invalid or unsupported bitmap")

func dibToPNG(src []byte) ([]byte, error) {
	le := binary.LittleEndian
	if len(src) < infoHeaderSize || le.Uint16(src[12:]) != 1 {
		return nil, errBitmap
	}
	header := le.Uint32(src)
	if header < infoHeaderSize || uint64(header) > uint64(len(src)) {
		return nil, errBitmap
	}
	w, h := int(int32(le.Uint32(src[4:]))), int(int32(le.Uint32(src[8:])))
	if w <= 0 || w > maxClipboardPixels || h == 0 || h < -maxClipboardPixels || h > maxClipboardPixels {
		return nil, errBitmap
	}
	topDown := h < 0
	if topDown {
		h = -h
	}
	if h > maxClipboardPixels/w {
		return nil, errBitmap
	}
	depth := le.Uint16(src[14:])
	start := int(header)
	useAlpha := depth == 32
	switch le.Uint32(src[16:]) {
	case rgbBitmap:
		if depth != 24 && depth != 32 {
			return nil, errBitmap
		}
	case bitfieldsBitmap:
		if depth != 32 || len(src) < infoHeaderSize+12 ||
			le.Uint32(src[40:]) != 0x00ff0000 || le.Uint32(src[44:]) != 0x0000ff00 || le.Uint32(src[48:]) != 0x000000ff {
			return nil, errBitmap
		}
		start = max(start, infoHeaderSize+12)
		useAlpha = header >= 56 && le.Uint32(src[52:]) == 0xff000000
	default:
		return nil, errBitmap
	}
	// High-depth DIBs can still carry a palette for display devices.
	paletteBytes := uint64(le.Uint32(src[32:])) * 4
	if paletteBytes > uint64(len(src)-start) {
		return nil, errBitmap
	}
	start += int(paletteBytes)
	step := int(depth / 8)
	rowSize := (w*step + 3) &^ 3
	if h > (len(src)-start)/rowSize {
		return nil, errBitmap
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	hasAlpha := false
	for y := range h {
		row := y
		if !topDown {
			row = h - 1 - y
		}
		pixels := src[start+row*rowSize:][:w*step]
		dst := img.Pix[y*img.Stride:][:w*4]
		for len(pixels) > 0 {
			alpha := byte(255)
			if useAlpha {
				alpha = pixels[3]
				hasAlpha = hasAlpha || alpha != 0
			}
			dst[0], dst[1], dst[2], dst[3] = pixels[2], pixels[1], pixels[0], alpha
			pixels, dst = pixels[step:], dst[4:]
		}
	}
	if useAlpha && !hasAlpha && le.Uint32(src[16:]) == rgbBitmap {
		// For BGRX bitmaps all unused high bytes can be zero.
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	var out bytes.Buffer
	err := png.Encode(&out, img)
	return out.Bytes(), err
}

func pngToDIB(data []byte) ([]byte, error) {
	header, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	w, h := header.Width, header.Height
	if w < 1 || h < 1 || h > maxClipboardPixels/w {
		return nil, errBitmap
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	rowSize := w * 4
	out := make([]byte, infoHeaderSize+rowSize*h)
	le := binary.LittleEndian
	le.PutUint32(out, infoHeaderSize)
	le.PutUint32(out[4:], uint32(w))
	le.PutUint32(out[8:], uint32(h))
	le.PutUint16(out[12:], 1)
	le.PutUint16(out[14:], 32)
	le.PutUint32(out[20:], uint32(rowSize*h))
	top := img.Bounds().Min
	for y := range h {
		dst := out[infoHeaderSize+(h-1-y)*rowSize:]
		for x := range w {
			p := color.NRGBAModel.Convert(img.At(top.X+x, top.Y+y)).(color.NRGBA)
			dst[0], dst[1], dst[2], dst[3] = p.B, p.G, p.R, p.A
			dst = dst[4:]
		}
	}
	return out, nil
}
