package rfb

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"image"
	"testing"

	"github.com/zatxm/sshsail/internal/desktop"
)

func TestZRLEStreamContinuesAcrossRectangles(t *testing.T) {
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	var wire []byte
	for _, value := range []byte{42, 72, 99} {
		if _, err := z.Write([]byte{1, value, 12, 11}); err != nil {
			t.Fatal(err)
		}
		if err := z.Flush(); err != nil {
			t.Fatal(err)
		}
		wire = binary.BigEndian.AppendUint32(wire, uint32(compressed.Len()))
		wire = append(wire, compressed.Bytes()...)
		compressed.Reset()
	}
	defer z.Close()
	r := bufio.NewReader(bytes.NewReader(wire))
	var d decoder
	defer d.close()
	frame := displayTestSink{Frame: desktop.NewFrame(nil)}
	area := image.Rect(0, 0, 5, 3)
	frame.Frame.Resize(area.Dx(), area.Dy())
	for _, want := range []byte{42, 72, 99} {
		if err := d.zrle(r, frame, area, Pixel32); err != nil {
			t.Fatal(err)
		}
		var got displayTestScreen
		if !frame.Present(&got) || got.pix[0] != want {
			t.Fatalf("expected %d in %v", want, got.pix)
		}
	}
}

func TestZRLERejectsRunBeyondTile(t *testing.T) {
	// 128 selects plain RLE, followed by one BGR pixel and length minus one.
	wire := bytes.NewReader([]byte{128, 2, 3, 4, 6})
	if err := decodeTile(wire, Pixel32, 3, 2, make([]byte, 24)); !errors.Is(err, ErrProtocol) {
		t.Fatalf("overrun: %v", err)
	}
}
