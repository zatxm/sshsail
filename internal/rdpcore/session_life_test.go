package rdp

import (
	"net"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/tpkt"
)

func TestCloseReleasesDesktopStateAfterReaderStops(t *testing.T) {
	o := DefaultOptions()
	o.Host = "loopback"
	o.AutoReconnect = true
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	local, peer := net.Pipe()
	defer peer.Close()
	c.conn, c.tpktConn = local, tpkt.NewConn(local, c.logTpkt)
	c.framebuf = NewFramebuffer(640, 480)
	c.decompBuf = make([]byte, 640*480*4)
	c.setState(StateConnected)
	didRetry := make(chan struct{}, 1)
	c.OnReconnecting(func() { didRetry <- struct{}{} })
	reader := make(chan struct{})
	c.receiveLoopDone = reader
	go c.receiveLoop(reader)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		c.WaitReleased()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("connection was still retaining decoder state after Close")
	}
	if w, h := c.FramebufferDims(); w != 0 || h != 0 || c.decompBuf != nil {
		t.Fatalf("desktop storage still retained at %d×%d", w, h)
	}
	select {
	case <-didRetry:
		t.Fatal("explicit close started an automatic reconnect")
	default:
	}
}

func TestNestedFrameUpdatesKeepOneBatch(t *testing.T) {
	c := &Client{}
	var transitions []string
	c.OnBeginPaint(func() { transitions = append(transitions, "begin") })
	c.OnEndPaint(func() { transitions = append(transitions, "end") })
	c.beginPaint()
	c.beginPaint()
	c.endPaint()
	if len(transitions) != 1 || transitions[0] != "begin" {
		t.Fatalf("nested update ended the outer frame: %v", transitions)
	}
	c.endPaint()
	if len(transitions) != 2 || transitions[1] != "end" {
		t.Fatalf("unexpected frame callbacks: %v", transitions)
	}
}
