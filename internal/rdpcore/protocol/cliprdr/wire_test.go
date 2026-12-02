package cliprdr

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"slices"
	"testing"
)

func TestFormatListWireVariants(t *testing.T) {
	long := []FormatListEntry{{CFUnicodeText, ""}, {0xc003, "片段🌊"}}
	short := []FormatListEntry{{CFUnicodeText, ""}, {0xc002, "FileGroupDescriptorW"}}
	for _, test := range []struct {
		long  bool
		forms []FormatListEntry
	}{{true, long}, {false, short}} {
		wire := encodeFormatList(test.forms, test.long)
		kind, flags, body, err := decodePDU(append(bytes.Clone(wire), 0, 0, 0, 0))
		if err != nil || kind != CBFormatList || (flags&asciiFormatNames != 0) == test.long || cap(body) != len(body) {
			t.Fatalf("invalid format list header: %x, %v", wire, err)
		}
		got, err := decodeFormatList(body, test.long, flags)
		if err != nil || !slices.Equal(got, test.forms) {
			t.Fatalf("decoded formats: %v, %v", got, err)
		}
		if _, _, _, err := decodePDU(wire[:len(wire)-1]); err == nil {
			t.Fatal("accepted missing packet bytes")
		}
		if _, err := decodeFormatList(body[:len(body)-1], test.long, flags); err == nil {
			t.Fatal("accepted a truncated format name")
		}
	}
	shortUTF16 := make([]byte, 36)
	binary.LittleEndian.PutUint32(shortUTF16, 0xc300)
	copy(shortUTF16[4:], []byte{0x47, 0, 0x3c, 0xd8, 0x0a, 0xdf})
	got, err := decodeFormatList(shortUTF16, false, 0)
	if err != nil || !slices.Equal(got, []FormatListEntry{{0xc300, "G🌊"}}) {
		t.Fatalf("Unicode short format decoded as %v: %v", got, err)
	}
}

func TestClipboardHandlerTransfersUnicodeText(t *testing.T) {
	var sent [][]byte
	handler := NewHandler(func(out []byte) error {
		sent = append(sent, out)
		return nil
	}, slog.New(slog.DiscardHandler))
	defer handler.Close()
	handler.ProcessPDU(encodeCapsPDU(2, CBUseLongFormatNames))
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if len(sent) != 2 {
		t.Fatalf("expected capabilities and format list, got %d packets", len(sent))
	}

	text := "边栏🌊\nsecond\r\nthird"
	want := "边栏🌊\nsecond\nthird"
	if err := handler.SetLocalClipboard(text); err != nil {
		t.Fatal(err)
	}
	handler.ProcessPDU(encodeFormatDataRequest(CFUnicodeText))
	kind, flag, wire, err := decodePDU(sent[len(sent)-1])
	if err != nil || kind != CBFormatDataResponse || flag != CBResponseOK ||
		!bytes.Equal(wire[len(wire)-2:], []byte{0, 0}) ||
		bytes.Count(wire, []byte{13, 0, 10, 0}) != 2 || textFromWire(wire) != want {
		t.Fatalf("outbound clipboard payload: %x, %v", wire, err)
	}
	var received string
	handler.OnTextData(func(text string) { received = text })
	if err := handler.RequestRemoteText(); err != nil {
		t.Fatal(err)
	}
	handler.ProcessPDU(encodeFormatDataResponse(true, wire))
	if received != want {
		t.Fatalf("received %q, want %q", received, want)
	}

	handler.ProcessPDU(encodePDU(CBFormatList, 0, []byte{13, 0, 0, 0, 0}))
	if kind, flag, _, err := decodePDU(sent[len(sent)-1]); err != nil || kind != CBFormatListResponse || flag != CBResponseFail {
		t.Fatalf("invalid format list acknowledgement: %d %d, %v", kind, flag, err)
	}
}

func TestClipboardBitmapRowsAndAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	colors := []color.NRGBA{{11, 22, 33, 77}, {17, 30, 40, 255}, {80, 20, 10, 255}, {90, 190, 220, 255}}
	for i, c := range colors {
		img.SetNRGBA(i%2, i/2, c)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	wire, err := pngToDIB(encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wire[40:44], []byte{10, 20, 80, 255}) {
		t.Fatalf("bitmap bottom row: %x", wire[40:44])
	}
	check := func(value []byte, expected color.NRGBA) {
		t.Helper()
		data, err := dibToPNG(value)
		if err != nil {
			t.Fatal(err)
		}
		got, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if actual := color.NRGBAModel.Convert(got.At(0, 0)); actual != expected {
			t.Fatalf("top left: %v, want %v", actual, expected)
		}
	}
	check(wire, colors[0])
	topDown := append(bytes.Clone(wire[:40]), wire[48:]...)
	topDown = append(topDown, wire[40:48]...)
	binary.LittleEndian.PutUint32(topDown[8:], 0xfffffffe)
	check(topDown, colors[0])
	for i := 43; i < len(topDown); i += 4 {
		topDown[i] = 0
	}
	check(topDown, color.NRGBA{11, 22, 33, 255})
	binary.LittleEndian.PutUint32(wire[8:], 0x80000000)
	if _, err := dibToPNG(wire); err == nil {
		t.Fatal("accepted unrepresentable bitmap height")
	}
}
