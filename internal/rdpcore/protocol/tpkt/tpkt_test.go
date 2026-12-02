package tpkt

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
)

type shortSocket struct{ net.Conn }

func (s shortSocket) Write(data []byte) (int, error) {
	return s.Conn.Write(data[:min(3, len(data))])
}

func TestMixedFramingAndShortWrites(t *testing.T) {
	wire, peer := net.Pipe()
	defer wire.Close()
	defer peer.Close()
	sender := NewConn(shortSocket{wire}, nil)
	receiver := NewConn(peer, nil)
	done := make(chan error, 1)
	go func() {
		if err := sender.Write([]byte{0xf0, 1, 2}); err != nil {
			done <- err
			return
		}
		if err := sender.WriteDirect([]byte{0x80, 0x80, 5, 3, 4}); err != nil {
			done <- err
			return
		}
		done <- sender.Write([]byte{5, 6, 7})
	}()
	handshake, err := receiver.Read()
	if err != nil || !bytes.Equal(handshake, []byte{0xf0, 1, 2}) {
		t.Fatalf("handshake: %x, %v", handshake, err)
	}
	format, action, body, err := receiver.ReadPacket()
	if err != nil || format != PacketFastPath || action != 0x80 || !bytes.Equal(body, []byte{3, 4}) {
		t.Fatalf("fast-path: %d, %02x, %x, %v", format, action, body, err)
	}
	format, _, body, err = receiver.ReadPacket()
	if err != nil || format != PacketTPKT || !bytes.Equal(body, []byte{5, 6, 7}) || handshake[0] != 0xf0 {
		t.Fatalf("following slow-path: %d, %x, %v; first=%x", format, body, err, handshake)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTruncatedPacket(t *testing.T) {
	wire, peer := net.Pipe()
	defer wire.Close()
	go func() {
		defer peer.Close()
		_, _ = peer.Write([]byte{3, 0, 0, 7, 1})
	}()
	_, _, payload, err := NewConn(wire, nil).ReadPacket()
	if payload != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("partial frame was accepted: %v, %v", payload, err)
	}
}
