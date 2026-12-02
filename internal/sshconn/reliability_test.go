package sshconn

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestTimedOutProbeIsSharedUntilPeerReplies(t *testing.T) {
	requests := make(chan *ssh.Request, 4)
	owner := sshTestClient(t, func(_ *ssh.ServerConn, incoming <-chan *ssh.Request) error {
		for req := range incoming {
			requests <- req
		}
		return nil
	})
	owner.ctx, owner.cancel = context.WithCancel(context.Background())
	defer owner.cancel()
	owner.done = make(chan struct{})
	owner.status.Phase = PhaseConnected
	owner.probes = newAuxiliaryProbes()
	tab, err := owner.Share(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := owner.Ping(ctx)
		finished <- err
	}()
	var req *ssh.Request
	select {
	case req = <-requests:
		if req.Type != keepAliveRequest {
			t.Fatalf("unexpected request: %s", req.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("SSH peer did not see the probe")
	}
	if err := <-finished; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out ping: %v", err)
	}
	owner.Cancel()
	owner.Cancel()
	if owner.ctx.Err() != nil || tab.Status().Phase != PhaseConnected {
		t.Fatal("closing the original tab ended the shared transport")
	}
	if err := tab.Verify(context.Background()); !errors.Is(err, ErrPingPending) {
		t.Fatalf("the remaining tab created an overlapping probe: %v", err)
	}
	owner.ping.mu.Lock()
	active := owner.ping.active
	owner.ping.mu.Unlock()
	if active == nil {
		t.Fatal("timed out caller released the outstanding probe")
	}
	if err := req.Reply(false, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("peer reply did not free the probe")
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	go func() { finished <- tab.Verify(ctx) }()
	select {
	case req := <-requests:
		if err := req.Reply(false, nil); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("the remaining tab did not send a fresh probe")
	}
	if err := <-finished; err != nil {
		t.Fatalf("peer sent a reply but Verify failed: %v", err)
	}
	tab.Close()
	if owner.ctx.Err() == nil {
		t.Fatal("closing the last tab left the transport running")
	}
}

func TestKeepAliveCountDisconnectsUnresponsiveTransport(t *testing.T) {
	requests := make(chan *ssh.Request, 4)
	conn := sshTestClient(t, func(_ *ssh.ServerConn, incoming <-chan *ssh.Request) error {
		for req := range incoming {
			requests <- req // Keep the probe outstanding.
		}
		return nil
	})
	conn.ctx, conn.cancel = context.WithCancel(context.Background())
	defer conn.cancel()
	defer conn.closeAuxiliary()
	limit := 1
	socket := &aliveSocket{received: make(chan struct{}, 1)}
	conn.startCountKeepAlive(conn.client, socket, KeepAliveConfig{Interval: 25 * time.Millisecond, CountMax: &limit}, true)
	waiting := make(chan error, 1)
	go func() { waiting <- conn.client.Wait() }()
	select {
	case <-requests:
	case <-time.After(time.Second):
		t.Fatal("automatic probe did not reach the peer")
	}
	select {
	case err := <-waiting:
		if cause := conn.closedError(err); !errors.Is(cause, ErrKeepAliveTimeout) || !errors.Is(cause, ErrDisconnected) {
			t.Fatalf("transport failure lost its keepalive cause: %v", cause)
		}
	case <-time.After(time.Second):
		t.Fatal("unresponsive connection stayed open")
	}
}
