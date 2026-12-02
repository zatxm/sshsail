//go:build !windows

package mosh

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type interruptedUDP struct {
	net.PacketConn
	muted   atomic.Bool
	dropped atomic.Uint32
}

func (c *interruptedUDP) WriteTo(b []byte, a net.Addr) (int, error) {
	if c.muted.Load() {
		c.dropped.Add(1)
		return len(b), nil
	}
	return c.PacketConn.WriteTo(b, a)
}

func TestServerSurvivesLostInput(t *testing.T) {
	bin, e := exec.LookPath("mosh-server")
	if e != nil {
		t.Skip("requires mosh-server")
	}
	log := filepath.Join(t.TempDir(), "received")
	script := `printf 'READY\n'; while IFS= read -r line; do printf '%s\n' "$line" >> "$1"; stty size >> "$1"; printf 'RECEIVED\n'; [ "$line" = exit ] && break; done`
	locale := "C.UTF-8"
	if runtime.GOOS == "darwin" {
		locale = "en_US.UTF-8"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "new", "-i", "127.0.0.1", "-p", "0", "--", "/bin/sh", "-c", script, "shell", log)
	cmd.Env = append(os.Environ(), "LC_ALL="+locale, "MOSH_SERVER_NETWORK_TMOUT=20")
	hello, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatal("could not launch mosh-server", e)
	}
	match := regexp.MustCompile(`detached, pid = ([0-9]+)`).FindSubmatch(hello)
	if len(match) > 1 {
		pid, _ := strconv.Atoi(string(match[1]))
		defer syscall.Kill(pid, syscall.SIGTERM)
	}
	m := regexp.MustCompile(`MOSH CONNECT ([0-9]+) (\S+)`).FindSubmatch(hello)
	if len(m) != 3 {
		t.Fatal("missing server greeting")
	}
	port, e := strconv.Atoi(string(m[1]))
	if e != nil {
		t.Fatal(e)
	}
	pc, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	sock := &interruptedUDP{PacketConn: pc}
	updates := make(chan struct{}, 1)
	cl, e := Dial(Config{Conn: sock, Server: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}, Key: string(m[2]), Notify: func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	}})
	if e != nil {
		t.Fatal(e)
	}
	defer cl.Close()
	waitText := func(marker string) {
		t.Helper()
		timeout := time.NewTimer(8 * time.Second)
		defer timeout.Stop()
		var buf []byte
		for !bytes.Contains(buf, []byte(marker)) {
			select {
			case <-updates:
				buf = cl.Drain(buf)
			case <-timeout.C:
				t.Fatalf("missing %q, bytes received: %d", marker, len(buf))
			}
		}
	}
	waitText("READY")
	sock.muted.Store(true)
	cl.Resize(111, 33)
	id := cl.SendInput([]byte("发送一次\r"))
	limit := time.Now().Add(2 * time.Second)
	for sock.dropped.Load() == 0 && time.Now().Before(limit) {
		time.Sleep(5 * time.Millisecond)
	}
	if id == 0 || sock.dropped.Load() == 0 {
		t.Fatal("outage did not intercept input")
	}
	sock.muted.Store(false)
	waitText("RECEIVED")
	for until := time.Now().Add(4 * time.Second); cl.AckedInput() < id && time.Now().Before(until); {
		time.Sleep(10 * time.Millisecond)
	}
	if cl.AckedInput() != id {
		t.Fatal("missing echo receipt")
	}
	cl.SendInput([]byte("exit\r"))
	select {
	case <-cl.Done():
	case <-time.After(6 * time.Second):
		t.Fatal("peer exit did not close session")
	}
	data, e := os.ReadFile(log)
	if e != nil || strings.TrimSpace(string(data)) != "发送一次\n33 111\nexit\n33 111" {
		t.Fatalf("remote input or window size incorrect: %q, %v", data, e)
	}
	if cl.Err() != nil {
		t.Fatal(cl.Err())
	}
}
