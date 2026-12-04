package otp

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

var (
	ErrImageTooLarge  = errors.New("图片超过10 MiB")
	ErrImageDimension = errors.New("图片尺寸无效或过大")
	ErrNotImage       = errors.New("无法解析图片")
	ErrNoQRCode       = errors.New("未找到可识别的二维码")
	ErrNotOTPQRCode   = errors.New("otp: QR symbol does not contain a token")
	ErrMigration      = errors.New("otp: invalid authenticator export")
)

const maxImageBytes = 10 << 20

func FromImageFile(path string) ([]Secret, error) {
	text, err := ReadQRTextFile(path)
	if err != nil {
		return nil, err
	}
	return FromQRText(text)
}

// ReadQRTextFile returns the content of a QR code in a local image.
func ReadQRTextFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() > maxImageBytes {
		return "", ErrImageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImageBytes+1))
	if err != nil {
		return "", err
	}
	return readQRText(data)
}

func FromImage(data []byte) ([]Secret, error) {
	text, err := readQRText(data)
	if err != nil {
		return nil, err
	}
	return FromQRText(text)
}

func readQRText(data []byte) (string, error) {
	if len(data) > maxImageBytes {
		return "", ErrImageTooLarge
	}
	source := bytes.NewReader(data)
	size, _, err := image.DecodeConfig(source)
	if err != nil {
		return "", ErrNotImage
	}
	if size.Width <= 0 || size.Height <= 0 || size.Width > (16<<20)/size.Height {
		return "", ErrImageDimension
	}
	source.Reset(data)
	img, _, err := image.Decode(source)
	if err != nil {
		return "", ErrNotImage
	}
	bits, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", ErrNoQRCode
	}
	reader := qrcode.NewQRCodeReader()
	symbol, err := reader.Decode(bits, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil {
		return "", ErrNoQRCode
	}
	return symbol.GetText(), nil
}

func FromQRText(text string) ([]Secret, error) {
	text = strings.TrimSpace(text)
	scheme, _, _ := strings.Cut(text, ":")
	switch strings.ToLower(scheme) {
	case "otpauth-migration":
		return ParseMigration(text)
	case "otpauth":
		s, err := Parse(text)
		if err != nil {
			return nil, err
		}
		return []Secret{s}, nil
	default:
		return nil, ErrNotOTPQRCode
	}
}

// An authenticator export contains a sequence of protobuf fields. Decode just
// the four wire types needed by the export, including unknown optional fields.
type exportField struct {
	tag  uint64
	num  uint64
	data []byte
}

func readField(src *bytes.Reader) (exportField, error) {
	tag, err := binary.ReadUvarint(src)
	if err != nil || tag>>3 == 0 || tag>>3 >= 1<<29 {
		return exportField{}, ErrMigration
	}
	f := exportField{tag: tag}
	var length uint64
	switch tag & 7 {
	case 0:
		f.num, err = binary.ReadUvarint(src)
		return f, err
	case 1:
		length = 8
	case 5:
		length = 4
	case 2:
		length, err = binary.ReadUvarint(src)
		if err != nil {
			return f, ErrMigration
		}
	default:
		return f, ErrMigration
	}
	if length > uint64(src.Len()) {
		return f, ErrMigration
	}
	if tag&7 == 2 {
		f.data = make([]byte, int(length))
		_, err = io.ReadFull(src, f.data)
	} else {
		_, err = src.Seek(int64(length), io.SeekCurrent)
	}
	return f, err
}

func ParseMigration(input string) ([]Secret, error) {
	u, err := url.Parse(strings.TrimSpace(input))
	if err != nil || !strings.EqualFold(u.Scheme, "otpauth-migration") || !strings.EqualFold(u.Host, "offline") {
		return nil, ErrMigration
	}
	raw := strings.TrimRight(u.Query().Get("data"), "=")
	if len(raw) > 1<<20 {
		return nil, ErrMigration
	}
	raw = strings.NewReplacer(" ", "+", "-", "+", "_", "/").Replace(raw)
	data, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil {
		return nil, ErrMigration
	}
	message := bytes.NewReader(data)
	var entries []Secret
	for message.Len() > 0 {
		field, err := readField(message)
		if err != nil {
			return nil, ErrMigration
		}
		if field.tag != 10 {
			continue
		}
		if len(entries) >= 256 {
			return nil, ErrMigration
		}
		s, err := readAccount(field.data)
		if err != nil {
			return nil, err
		}
		entries = append(entries, s)
	}
	if len(entries) == 0 {
		return nil, ErrMigration
	}
	return entries, nil
}

func readAccount(data []byte) (Secret, error) {
	s := standardToken()
	r := bytes.NewReader(data)
	var label string
	for r.Len() > 0 {
		f, err := readField(r)
		if err != nil {
			return Secret{}, ErrMigration
		}
		switch f.tag {
		case 10:
			s.Key = f.data
		case 18:
			label = string(f.data)
		case 26:
			s.Issuer = string(f.data)
		case 32:
			names := [...]string{"SHA1", "SHA1", "SHA256", "SHA512"}
			if f.num >= uint64(len(names)) {
				return Secret{}, ErrMigration
			}
			s.Algorithm = names[f.num]
		case 40:
			widths := [...]int{6, 6, 8, 7}
			if f.num >= uint64(len(widths)) {
				return Secret{}, ErrMigration
			}
			s.Digits = widths[f.num]
		case 48:
			if f.num > 2 {
				return Secret{}, ErrMigration
			}
			if f.num == 1 {
				s.Kind = HOTP
			} else {
				s.Kind = TOTP
			}
		case 56:
			s.Counter = f.num
		}
	}
	if len(s.Key) < 10 || len(s.Key) > 1024 {
		return Secret{}, ErrMigration
	}
	s.setLabel(label, s.Issuer)
	return s, nil
}
