package mosh

import (
	"bytes"
	"encoding/base64"
	"net"
	"testing"
	"time"
)

func TestOfflineSessionBoundsAndClose(t *testing.T) {
	socket, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	peer, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		socket.Close()
		t.Fatal(e)
	}
	defer peer.Close()
	client, e := Dial(Config{Conn: socket, Server: peer.LocalAddr(), Key: base64.StdEncoding.EncodeToString(make([]byte, 16))})
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	data := bytes.Repeat([]byte{'k'}, inputLimit)
	if client.SendInput(data) == 0 || client.SendInput(data[:1]) != 0 {
		t.Fatal("offline input budget")
	}
	for i := 0; i < 300; i++ {
		client.Resize(30+i, 20)
	}
	client.mu.Lock()
	n := len(client.queue)
	client.mu.Unlock()
	if n > 3 {
		t.Fatal("offline resizes should coalesce", n)
	}
	client.Close()
	select {
	case <-client.Done():
	case <-time.After(time.Second):
		t.Fatal("closing an unheard peer waited for the network")
	}
	if client.SendInput([]byte("x")) != 0 || client.Err() != nil {
		t.Fatal("closed session accepted input or returned an error")
	}
}
