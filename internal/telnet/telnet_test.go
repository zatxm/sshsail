package telnet

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/termsize"
)

func TestKeepAliveSendsTelnetNOP(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	session := Start(client, Config{KeepAlive: 10 * time.Millisecond})
	defer session.Close()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	var reply [2]byte
	if _, err := io.ReadFull(peer, reply[:]); err != nil || reply != [2]byte{255, 241} {
		t.Fatalf("keepalive = %x, %v", reply, err)
	}
}

func TestTerminalNegotiation(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(3 * time.Second))
	session := Start(client, Config{Cols: 255, Rows: 24})
	defer session.Close()
	check := func(want []byte) {
		t.Helper()
		b := make([]byte, len(want))
		if _, err := io.ReadFull(peer, b); err != nil || !bytes.Equal(b, want) {
			t.Fatalf("got %x want %x, %v", b, want, err)
		}
	}
	// Deliver individual octets so that all negotiation boundaries are crossed.
	send := func(data ...byte) {
		t.Helper()
		for _, b := range data {
			if _, err := peer.Write([]byte{b}); err != nil {
				t.Fatal(err)
			}
		}
	}
	send(255, 253, 31)
	check([]byte{255, 251, 31, 255, 250, 31, 0, 255, 255, 0, 24, 255, 240})
	session.Resize(termsize.Size{Cols: 100, Rows: 40})
	check([]byte{255, 250, 31, 0, 100, 0, 40, 255, 240})
	send(255, 253, 24, 255, 250, 24, 1, 255, 240)
	check(append([]byte{255, 251, 24, 255, 250, 24, 0}, append([]byte("xterm-256color"), 255, 240)...))
	send(255, 251, 80)
	check([]byte{255, 254, 80})
	if !session.Write([]byte{'A', '\r', 255, 'B'}) {
		t.Fatal("queue rejected")
	}
	check([]byte{'A', '\r', 0, 255, 255, 'B'})
	send('A', '\r', 0, 'B', 255, 255, 255, 251, 0)
	check([]byte{255, 253, 0})
	send('\r', 0, 'C')
	peer.Close()
	select {
	case <-session.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not exit")
	}
	if got := session.Drain(nil); !bytes.Equal(got, []byte{'A', '\r', 'B', 255, '\r', 0, 'C'}) || session.Err() != nil {
		t.Fatalf("final output %x, %v", got, session.Err())
	}
}
