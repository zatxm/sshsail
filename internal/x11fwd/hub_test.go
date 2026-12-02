package x11fwd

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

type testStream struct{ net.Conn }

func (s testStream) SendRequest(string, bool, []byte) (bool, error) { return false, nil }
func (s testStream) Stderr() io.ReadWriter                          { return s.Conn }
func (s testStream) CloseWrite() error                              { return nil }

func authorityRecord(family uint16, host, number string, cookie []byte) []byte {
	buf := binary.BigEndian.AppendUint16(nil, family)
	for _, p := range [][]byte{[]byte(host), []byte(number), []byte(cookieProtocol), cookie} {
		buf = binary.BigEndian.AppendUint16(buf, uint16(len(p)))
		buf = append(buf, p...)
	}
	return buf
}

func TestX11SessionHandshake(t *testing.T) {
	var listener net.Listener
	var err error
	// X11 display N maps to TCP port 6000+N. System ephemeral ports can be lower.
	for port := 36000; port < 36100; port++ {
		listener, err = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(8 * time.Second))
	number := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port - 6000)
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		t.Fatal(err)
	}
	authority := append(authorityRecord(65535, "", "", []byte("wildcard")), authorityRecord(256, "work", number, cookie)...)
	env := Environ{GOOS: "linux", Display: "127.0.0.1:" + number + ".2", Hostname: "work.lan", Xauthority: "fake.xauth", ReadFile: func(string) ([]byte, error) { return authority, nil }}
	h := NewHub()
	g, err := h.Register(env)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()
	token, err := hex.DecodeString(g.Cookie())
	if err != nil || bytes.Equal(token, cookie) || !bytes.Equal(g.display.auth, cookie) || g.Protocol() != cookieProtocol || g.Screen() != 2 {
		t.Fatal("incorrect session grant")
	}
	for _, byteOrder := range []byte{'l', 'B'} {
		req := greeting{order: binary.LittleEndian}
		if byteOrder == 'B' {
			req.order = binary.BigEndian
		}
		req.header[0] = byteOrder
		req.order.PutUint16(req.header[2:], 11)
		end, client := net.Pipe()
		client.SetDeadline(time.Now().Add(3 * time.Second))
		done := make(chan struct{})
		go func() { defer close(done); defer end.Close(); h.forward(testStream{end}) }()
		if _, err := client.Write(req.localSetup(token)); err != nil {
			t.Fatal(err)
		}
		server, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		server.SetDeadline(time.Now().Add(3 * time.Second))
		want := req.localSetup(cookie)
		got := make([]byte, len(want))
		if _, err := io.ReadFull(server, got); err != nil || !bytes.Equal(want, got) {
			t.Fatal("local display authentication", err)
		}
		if _, err := client.Write([]byte{42}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(server, got[:1]); err != nil || got[0] != 42 {
			t.Fatal("client request", err)
		}
		if _, err := server.Write([]byte{73}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(client, got[:1]); err != nil || got[0] != 73 {
			t.Fatal("display reply", err)
		}
		server.Close()
		client.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("forwarder still running")
		}
		g.Release()
		if _, _, err := h.authorize(bytes.NewReader(req.localSetup(token))); err == nil {
			t.Fatal("released grant was accepted")
		}
		g, err = h.Register(env)
		if err != nil {
			t.Fatal(err)
		}
		probe, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		probe.Close()
		token, _ = hex.DecodeString(g.Cookie())
	}
	g.Release()
}

func TestDesktopDisplayEndpoints(t *testing.T) {
	for _, v := range []struct{ os, name, network, address string }{
		{"linux", ":1.2", "unix", "/tmp/.X11-unix/X1"},
		{"windows", "unix:10", "tcp", "127.0.0.1:6010"},
		{"darwin", "/private/tmp/launchd.example/org.xquartz:0.1", "unix", "/private/tmp/launchd.example/org.xquartz:0"},
		{"linux", "[::1]:20", "tcp", "[::1]:6020"},
	} {
		got, err := resolve(Environ{Display: v.name, GOOS: v.os})
		if err != nil || got.network != v.network || got.address != v.address {
			t.Errorf("%s: %s %v", v.name, got.address, err)
		}
	}
}
