package sshconn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"testing"
	"time"
)

func testTCPPeer(t *testing.T, handle func(net.Conn) error) (string, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	result := make(chan error, 1)
	go func() {
		client, err := listener.Accept()
		if err != nil {
			result <- err
			return
		}
		defer client.Close()
		_ = client.SetDeadline(time.Now().Add(3 * time.Second))
		result <- handle(client)
	}()
	return listener.Addr().String(), result
}

func TestHTTPProxyPreservesBytesReadWithConnectReply(t *testing.T) {
	const payload = "SSH-2.0-local-backend\r\n"
	address, server := testTCPPeer(t, func(wire net.Conn) error {
		r, err := http.ReadRequest(bufio.NewReader(wire))
		if err != nil {
			return err
		}
		if r.Method != "CONNECT" || r.Host != "gateway.internal:22" || r.Header.Get("Proxy-Authorization") != "Basic dTpw" {
			return errors.New("unexpected CONNECT request")
		}
		_, err = io.WriteString(wire, "HTTP/1.1 200 Connection established\r\n\r\n"+payload)
		return err
	})
	p := Proxy{Kind: ProxyHTTPConnect, Address: address, Username: "u", Password: "p"}
	wire, err := p.Dial(context.Background(), 2*time.Second, "gateway.internal:22")
	if err != nil {
		t.Fatal(err)
	}
	defer wire.Close()
	full := make([]byte, len(payload))
	if _, err := io.ReadFull(wire, full); err != nil || string(full) != payload {
		t.Fatalf("tunnel bytes %q: %v", full, err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
}
func TestSOCKSProxyCredentialsAndRemoteResolution(t *testing.T) {
	peer, server := testTCPPeer(t, func(wire net.Conn) error {
		exchange := func(expected, response []byte) error {
			got := make([]byte, len(expected))
			if _, err := io.ReadFull(wire, got); err != nil {
				return err
			}
			if !slices.Equal(got, expected) {
				return errors.New("unexpected SOCKS5 message")
			}
			_, err := wire.Write(response)
			return err
		}
		if err := exchange([]byte{5, 2, 0, 2}, []byte{5, 2}); err != nil {
			return err
		}
		if err := exchange([]byte{1, 1, 'u', 1, 'p'}, []byte{1, 0}); err != nil {
			return err
		}
		address := []byte{5, 1, 0, 3, 4, 'n', 'o', 'd', 'e', 0, 22}
		return exchange(address, []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0, 42})
	})
	p := Proxy{Kind: ProxySOCKS5, Address: peer, Username: "u", Password: "p"}
	tunnel, err := p.Dial(context.Background(), 2*time.Second, "node:22")
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	var got [1]byte
	if _, err := io.ReadFull(tunnel, got[:]); err != nil || got[0] != 42 {
		t.Fatalf("tunnel payload %v: %v", got, err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
	address, err := socksAddress("2001:db8::1", 22)
	if err != nil || len(address) != 22 || !bytes.Equal(address[:8], []byte{5, 1, 0, 4, 0x20, 1, 0x0d, 0xb8}) {
		t.Fatal(address, err)
	}
}
func TestProxyHandshakeCanBeCancelled(t *testing.T) {
	ready := make(chan struct{})
	peer, server := testTCPPeer(t, func(wire net.Conn) error {
		if _, err := io.CopyN(io.Discard, wire, 3); err != nil {
			return err
		}
		close(ready)
		var one [1]byte
		_, err := wire.Read(one[:])
		if err != io.EOF {
			return fmt.Errorf("expected closed socket: %w", err)
		}
		return nil
	})
	p := Proxy{Kind: ProxySOCKS5, Address: peer}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		wire, err := p.Dial(ctx, 0, "node:22")
		if wire != nil {
			wire.Close()
		}
		result <- err
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("handshake didn't start")
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
}
func TestProxyBypassAndCommandTokens(t *testing.T) {
	p := Proxy{Kind: ProxyHTTPConnect, Address: "127.0.0.1:8080", Bypass: []string{"*.internal", "10.0.0.0/8", "::1"}}
	for _, bypassed := range []string{"db.Internal:22", "internal:22", "10.9.8.7:22", "[::1]:22"} {
		if p.Uses(bypassed) {
			t.Errorf("%q used proxy", bypassed)
		}
	}
	if !p.Uses("internal.example:22") {
		t.Fatal("suffix matched the start of the name")
	}
	cmd, err := ExpandProxyCommand("helper --host %h --port %p --user %r %%", "node", 2222, "alice")
	if err != nil || cmd != "helper --host node --port 2222 --user alice %" {
		t.Fatal(cmd, err)
	}
	if _, err := ExpandProxyCommand("helper %h", "not a host", 22, ""); err == nil {
		t.Fatal("unsafe argument accepted")
	}
}
func TestProxyCommandActsAsACancellableTransport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses /bin/cat")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := Proxy{Kind: ProxyCommand, Command: "/bin/cat"}
	tunnel, err := p.Dial(ctx, time.Second, "node:22")
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	_ = tunnel.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.WriteString(tunnel, "hello"); err != nil {
		t.Fatal(err)
	}
	var reply [5]byte
	if _, err := io.ReadFull(tunnel, reply[:]); err != nil || string(reply[:]) != "hello" {
		t.Fatal(reply, err)
	}
	cancel()
	select {
	case <-tunnel.(*processTunnel).finished:
	case <-time.After(3 * time.Second):
		t.Fatal("proxy process survived cancellation")
	}
}

func TestProxyDirectFirstOnlyFallsBackOnConnectFailure(t *testing.T) {
	// A closed listener makes the first connection fail without waiting for DNS.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := closed.Addr().String()
	closed.Close()
	direct, served := testTCPPeer(t, func(c net.Conn) error {
		_, err := io.WriteString(c, "direct\n")
		return err
	})
	proxy, tunneled := testTCPPeer(t, func(c net.Conn) error {
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			return err
		}
		if req.Method != "CONNECT" || req.Host != target {
			return fmt.Errorf("unexpected proxy request: %s %s", req.Method, req.Host)
		}
		_, err = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\nproxy\n")
		return err
	})
	p := Proxy{Kind: ProxyHTTPConnect, Address: proxy, PreferDirect: true}
	check := func(addr, expect string, done <-chan error) {
		t.Helper()
		conn, err := p.Dial(t.Context(), time.Second*3, addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil || line != expect+"\n" {
			t.Fatal(addr, line, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	check(direct, "direct", served)
	check(target, "proxy", tunneled)
}
