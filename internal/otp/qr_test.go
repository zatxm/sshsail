package otp

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func photograph(t *testing.T, value string) []byte {
	t.Helper()
	matrix, err := qrcode.NewQRCodeWriter().Encode(value, gozxing.BarcodeFormat_QR_CODE, 350, 350, nil)
	if err != nil {
		t.Fatal(err)
	}
	return encodePNG(t, matrix)
}

func exportAddress(data []byte) string {
	return "otpauth-migration://offline?data=" + url.QueryEscape(base64.StdEncoding.EncodeToString(data))
}

func blob(tag byte, value []byte) []byte {
	header := binary.AppendUvarint([]byte{tag}, uint64(len(value)))
	return append(header, value...)
}

func TestCameraAndAuthenticatorImport(t *testing.T) {
	base := blob(10, []byte("0123456789abcdef"))
	a := bytes.Join([][]byte{base, blob(18, []byte("Office:desk")), blob(26, []byte("HQ")), {32, 2, 40, 2, 48, 2}}, nil)
	b := bytes.Join([][]byte{base, blob(18, []byte("Admin:bob")), {32, 3, 40, 3, 48, 1, 56, 99}}, nil)
	// Include ignorable varint, 64-bit and 32-bit fields in the export.
	wire := append([]byte{16, 1, 25, 0, 0, 0, 0, 0, 0, 0, 0, 37, 1, 2, 3, 4}, blob(10, a)...)
	wire = append(wire, blob(10, b)...)
	picture := photograph(t, exportAddress(wire))
	file := filepath.Join(t.TempDir(), "accounts.png")
	if err := os.WriteFile(file, picture, 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := FromImageFile(file)
	if err != nil || len(entries) != 2 {
		t.Fatalf("multi-token import: %v", err)
	}
	first, second := entries[0], entries[1]
	if first.Kind != TOTP || first.Issuer != "HQ" || first.Account != "desk" || first.Digits != 8 || first.Algorithm != "SHA256" {
		t.Fatal("first token settings")
	}
	if second.Kind != HOTP || second.Issuer != "Admin" || second.Account != "bob" || second.Counter != 99 || second.Digits != 7 || second.Algorithm != "SHA512" {
		t.Fatal("counter token settings")
	}
	single, err := FromImage(photograph(t, first.String()))
	if err != nil || len(single) != 1 || single[0].String() != first.String() {
		t.Fatal("single-token import")
	}
}

func TestReadQRTextFile(t *testing.T) {
	const content = "  https://example.org/qr\n设备：终端  "
	file := filepath.Join(t.TempDir(), "qr.png")
	if err := os.WriteFile(file, photograph(t, content), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadQRTextFile(file); err != nil || got != content {
		t.Fatalf("read QR text: got %q, %v", got, err)
	}
	if _, err := FromImageFile(file); !errors.Is(err, ErrNotOTPQRCode) {
		t.Fatalf("OTP import should reject a plain-text QR code: %v", err)
	}
}

func TestInvalidQRImports(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		err  error
	}{
		{[]byte("text"), ErrNotImage}, {photograph(t, "hello")[:50], ErrNotImage},
		{encodePNG(t, image.NewGray(image.Rect(0, 0, 100, 100))), ErrNoQRCode},
		{photograph(t, "https://example.org"), ErrNotOTPQRCode}, {photograph(t, "otpauth://hotp/?secret=!"), ErrSecret},
		{make([]byte, maxImageBytes+1), ErrImageTooLarge},
	} {
		if _, err := FromImage(tc.data); !errors.Is(err, tc.err) {
			t.Errorf("wanted %v, got %v", tc.err, err)
		}
	}
	name := filepath.Join(t.TempDir(), "input")
	if _, err := FromImageFile(name); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(maxImageBytes + 1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FromImageFile(name); !errors.Is(err, ErrImageTooLarge) {
		t.Error(err)
	}
	seed := blob(10, []byte("1234567890"))
	for _, wire := range [][]byte{nil, {0}, {10, 255}, {10, 2, 10, 0}, blob(10, append(seed, 32, 4)), blob(10, append(seed, 48, 9)), bytes.Repeat(blob(10, seed), 257)} {
		if _, err := ParseMigration(exportAddress(wire)); !errors.Is(err, ErrMigration) {
			t.Error("invalid export accepted")
		}
	}
	if _, err := FromQRText("otpauth-migration://offline?data=%%%"); !errors.Is(err, ErrMigration) {
		t.Error(err)
	}
}
