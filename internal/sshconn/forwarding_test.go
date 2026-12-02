package sshconn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func sshTestClient(t *testing.T, serve func(*ssh.ServerConn, <-chan *ssh.Request) error) *Conn {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(host)
	addr, server := testTCPPeer(t, func(wire net.Conn) error {
		peer, channels, requests, err := ssh.NewServerConn(wire, serverConfig)
		if err != nil {
			return err
		}
		defer peer.Close()
		go func() {
			for c := range channels {
				_ = c.Reject(ssh.UnknownChannelType, "fixture")
			}
		}()
		return serve(peer, requests)
	})
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "fixture", HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		select {
		case err := <-server:
			if err != nil && !errors.Is(err, io.EOF) {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("SSH peer did not stop")
		}
	})
	return &Conn{client: client, ctx: context.Background()}
}

func TestClosingALateRemoteListenerKeepsOtherSessionsAvailable(t *testing.T) {
	first, allow := make(chan struct{}), make(chan struct{})
	requestsSeen := make(chan string, 4)
	conn := sshTestClient(t, func(peer *ssh.ServerConn, requests <-chan *ssh.Request) error {
		for request := range requests {
			requestsSeen <- request.Type
			if request.Type == "tcpip-forward" {
				select {
				case <-first:
				default:
					close(first)
					<-allow
				}
			}
			if err := request.Reply(true, nil); err != nil {
				return err
			}
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	firstResult := make(chan error, 1)
	go func() {
		listener, err := conn.ListenContext(ctx, "tcp", "127.0.0.1:27001", nil)
		if listener != nil {
			_ = listener.Close()
		}
		firstResult <- err
	}()
	select {
	case <-first:
	case <-ctx.Done():
		close(allow)
		t.Fatal("first listener did not start")
	}
	cancel()
	err := <-firstResult
	close(allow)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	following, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	listener, err := conn.ListenContext(following, "tcp", "127.0.0.1:27002", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"tcpip-forward", "cancel-tcpip-forward", "tcpip-forward", "cancel-tcpip-forward"} {
		if got := <-requestsSeen; got != want {
			t.Fatalf("request %d: %s, want %s", i, got, want)
		}
	}
}

func TestAgentForwardingReusesTheLocalSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix socket")
	}
	dir, err := os.MkdirTemp("", "sshsail-agent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "agent")
	listen, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listen.Close()
	keyring := agent.NewKeyring()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Add(agent.AddedKey{PrivateKey: private, Comment: "fixture"}); err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := listen.Accept(); err == nil {
			defer c.Close()
			_ = agent.ServeAgent(keyring, c)
		}
	}()
	requested := make(chan struct{})
	verified := make(chan error, 1)
	conn := sshTestClient(t, func(peer *ssh.ServerConn, requests <-chan *ssh.Request) error {
		go ssh.DiscardRequests(requests)
		<-requested
		channel, requests, err := peer.OpenChannel("auth-agent@openssh.com", nil)
		if err != nil {
			verified <- err
			return err
		}
		defer channel.Close()
		go ssh.DiscardRequests(requests)
		keys, err := agent.NewClient(channel).List()
		if err == nil && (len(keys) != 1 || keys[0].Comment != "fixture") {
			err = errors.New("forwarded list differs from local agent")
		}
		verified <- err
		return err
	})
	defer conn.closeAuxiliary()
	conn.config.AgentAddress = socket
	first, err := conn.agentLink()
	if err != nil {
		close(requested)
		t.Fatal(err)
	}
	second, err := conn.agentLink()
	if err != nil || first != second {
		close(requested)
		t.Fatal("agent socket not reused", err)
	}
	if err := conn.forwardAgent(); err != nil {
		close(requested)
		t.Fatal(err)
	}
	if err := conn.forwardAgent(); err != nil {
		close(requested)
		t.Fatal(err)
	}
	close(requested)
	select {
	case err := <-verified:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent forwarding stalled")
	}
}
