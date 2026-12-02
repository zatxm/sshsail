package rfb

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/desktop"
)

type displayTestSink struct {
	*desktop.Frame
	resized chan struct{}
}

func (s displayTestSink) Resize(w, h int) {
	s.Frame.Resize(w, h)
	if w > 0 && h > 0 {
		close(s.resized)
	}
}

func (displayTestSink) Bell()             {}
func (displayTestSink) ServerText(string) {}

type displayTestScreen struct {
	w, h int
	pix  []byte
}

func (s *displayTestScreen) Resize(w, h int) { s.w, s.h = w, h }
func (s *displayTestScreen) Update(_, _, _, _ int, p []byte, _ int) {
	s.pix = bytes.Clone(p)
}

func TestDisplayArrivesAfterEmptyServerInit(t *testing.T) {
	conn, server := net.Pipe()
	defer server.Close()
	defer conn.Close()
	server.SetDeadline(time.Now().Add(8 * time.Second))
	client := &Client{conn: conn, r: bufio.NewReader(conn), active: true}
	sink := displayTestSink{desktop.NewFrame(nil), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- client.Run(sink) }()
	expectRequest := func(incremental byte, w, h int) {
		t.Helper()
		var m [10]byte
		if _, err := io.ReadFull(server, m[:]); err != nil {
			t.Fatal(err)
		}
		if m[0] != 3 || m[1] != incremental || binary.BigEndian.Uint32(m[2:6]) != 0 ||
			int(binary.BigEndian.Uint16(m[6:8])) != w || int(binary.BigEndian.Uint16(m[8:])) != h {
			t.Fatalf("unexpected framebuffer update request %x", m)
		}
	}
	expectRequest(0, 1, 1)
	// A server with no capture source ignores the first request.
	expectRequest(0, 1, 1)
	client.SetActive(false)
	if _, err := server.Write([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 1, 255, 255, 255, 33}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sink.resized:
	case <-time.After(time.Second):
		t.Fatal("client did not apply desktop resize")
	}
	screen := &displayTestScreen{}
	if sink.Present(screen) {
		t.Fatal("presented a blank framebuffer before receiving pixels")
	}
	// Resume must request the whole new desktop even when the resize arrived in a hidden tab.
	go client.SetActive(true)
	expectRequest(0, 2, 1)
	if _, err := server.Write([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 1, 0, 0, 0, 0, 8, 77, 129, 0, 9, 78, 130, 0}); err != nil {
		t.Fatal(err)
	}
	expectRequest(1, 2, 1)
	if !sink.Present(screen) || screen.w != 2 || screen.h != 1 || !bytes.Equal(screen.pix, []byte{8, 77, 129, 0, 9, 78, 130, 0}) {
		t.Fatalf("missing first picture: %dx%d %x", screen.w, screen.h, screen.pix)
	}
	server.Close()
	<-done
}
