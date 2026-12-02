package dvc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func TestDynamicChannelRoundTrip(t *testing.T) {
	const gfxID, displayID = 0x0245, 0x01020304
	var sent [][]byte
	handler := NewHandler(func(wire []byte) error {
		sent = append(sent, bytes.Clone(wire))
		return nil
	}, nil, 48)
	var gfx, display []byte
	handler.OnChannel(func(name string, channel *DynChannel) {
		switch name {
		case "gfx":
			channel.SetHandler(func(payload []byte) { gfx = bytes.Clone(payload) })
			channel.OnOpen(func() {
				if err := handler.SendData(channel.ID, []byte("ready")); err != nil {
					t.Errorf("write in open callback: %v", err)
				}
			})
		case "display":
			channel.SetHandler(func(payload []byte) { display = bytes.Clone(payload) })
		default:
			channel.Reject()
		}
	})
	handler.ProcessPDU([]byte{0x50, 0, 3, 0})
	if handler.Version() != 2 || !bytes.Equal(sent[0], []byte{0x50, 0, 2, 0}) {
		t.Fatalf("capabilities response %x, version %d", sent, handler.Version())
	}
	handler.ProcessPDU([]byte{0x11, 0x45, 0x02, 'g', 'f', 'x', 0})
	if len(sent) != 3 || !bytes.Equal(sent[1], []byte{0x11, 0x45, 0x02, 0, 0, 0, 0}) ||
		!bytes.Equal(sent[2], []byte{0x31, 0x45, 0x02, 'r', 'e', 'a', 'd', 'y'}) {
		t.Fatalf("open and initial data: %x", sent)
	}
	handler.ProcessPDU([]byte{0x12, 4, 3, 2, 1, 'd', 'i', 's', 'p', 'l', 'a', 'y', 0})
	handler.ProcessPDU([]byte{0x11, 0x45, 0x02, 'g', 'f', 'x', 0})
	handler.ProcessPDU([]byte{0x10, 0x08, 'n', 'o', 0})
	if len(sent) != 6 || binary.LittleEndian.Uint32(sent[4][3:]) == 0 ||
		binary.LittleEndian.Uint32(sent[5][2:]) == 0 {
		t.Fatalf("open and rejections: %x", sent)
	}

	sent = nil
	payload := bytes.Repeat([]byte{0, 1, 2, 0xff}, 100)
	if err := handler.SendData(gfxID, payload); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 2 || !bytes.Equal(sent[0][:5], []byte{0x25, 0x45, 0x02, 0x90, 0x01}) {
		t.Fatalf("unexpected first fragment %x", sent)
	}
	for index, packet := range sent {
		if len(packet) > 48 || (index > 0 && packet[0] != 0x31) {
			t.Fatalf("unexpected fragment %d %x", index, packet)
		}
		handler.ProcessPDU(packet)
		if index == 0 {
			handler.ProcessPDU([]byte{0x32, 4, 3, 2, 1, 'a', 'b'})
			if gfx != nil || !bytes.Equal(display, []byte("ab")) {
				t.Fatalf("interleaved data: gfx %x, display %x", gfx, display)
			}
		}
	}
	if !bytes.Equal(payload, gfx) || handler.reserved != 0 {
		t.Fatalf("received %d bytes, reserved %d", len(gfx), handler.reserved)
	}
}

func TestDynamicChannelReassemblyLimitAndClose(t *testing.T) {
	var sent [][]byte
	var delivered, closed int
	handler := NewHandler(func(wire []byte) error {
		sent = append(sent, bytes.Clone(wire))
		return nil
	}, nil, 0)
	handler.OnChannel(func(_ string, channel *DynChannel) {
		channel.SetHandler(func([]byte) { delivered++ })
		channel.OnClose(func() { closed++ })
	})
	handler.ProcessPDU([]byte{0x10, 1, 'a', 0})
	handler.ProcessPDU([]byte{0x10, 2, 'b', 0})
	// The first frame can reserve the full budget without allocating it.
	handler.ProcessPDU([]byte{0x28, 1, 0, 0, 0, 4, 'x'})
	// A concurrent fragmented message cannot claim another reservation.
	handler.ProcessPDU([]byte{0x20, 2, 2, 'a'})
	handler.ProcessPDU([]byte{0x30, 2, 'b'})
	if handler.reserved != maxMessage || len(handler.channels[1].pending.bytes) != 1 || delivered != 0 {
		t.Fatalf("reserved %d, delivered %d", handler.reserved, delivered)
	}
	handler.ProcessPDU([]byte{0x40, 1})
	handler.ProcessPDU([]byte{0x40, 1})
	if closed != 1 || handler.reserved != 0 || len(sent) != 3 || !bytes.Equal(sent[2], []byte{0x40, 1}) {
		t.Fatalf("close response %x, reserved %d, closed %d", sent, handler.reserved, closed)
	}
	if err := handler.SendData(1, nil); !errors.Is(err, errClosed) {
		t.Fatalf("send on closed channel: %v", err)
	}
	handler.ProcessPDU([]byte{0x33, 2, 'x'}) // Reserved ID width.
	handler.ProcessPDU([]byte{0x20, 2, 2, 'a'})
	handler.ProcessPDU([]byte{0x30, 2, 'b'})
	if delivered != 1 {
		t.Fatalf("delivered %d", delivered)
	}
}
