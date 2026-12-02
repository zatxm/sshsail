package sshconn

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func dialAuthTest(t *testing.T, server *ssh.ServerConfig, configure func(*Config, Endpoint), request func(*ssh.Request)) (*Conn, <-chan struct{}) {
	t.Helper()
	server.AddHostKey(trustTestSigner(t))
	address, _ := testTCPPeer(t, func(wire net.Conn) error {
		peer, incoming, requests, err := ssh.NewServerConn(wire, server)
		if err != nil {
			return err
		}
		defer peer.Close()
		go func() {
			for ch := range incoming {
				_ = ch.Reject(ssh.UnknownChannelType, "test SSH peer")
			}
		}()
		for req := range requests {
			if request != nil {
				request(req)
			} else if req.WantReply {
				_ = req.Reply(true, nil)
			}
		}
		return nil
	})
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := Endpoint{Host: host, Port: uint16(number), User: "fixture"}
	changed := make(chan struct{}, 1)
	cfg := Config{
		Host: endpoint.Host, Port: endpoint.Port, User: endpoint.User,
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		IdentityFiles:  []string{}, NoProbes: true, DialTimeout: 2 * time.Second,
		Notify: func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	}
	if configure != nil {
		configure(&cfg, endpoint)
	}
	conn := Dial(cfg)
	t.Cleanup(conn.Cancel)
	return conn, changed
}

func waitAuthPhase(t *testing.T, c *Conn, changed <-chan struct{}, phase Phase, predicate func(Status) bool) Status {
	t.Helper()
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for {
		s := c.Status()
		if s.Phase == phase && (predicate == nil || predicate(s)) {
			return s
		}
		if s.Phase == PhaseFailed || s.Phase == PhaseClosed {
			t.Fatalf("waiting for phase %d: stopped at %d (%v)", phase, s.Phase, s.Err)
		}
		select {
		case <-changed:
		case <-timeout.C:
			t.Fatalf("waiting for phase %d: last saw %d (%v)", phase, s.Phase, s.Err)
		}
	}
}

func TestDialPublicKeyAndInteractiveFactor(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("fixture passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	ref := StoredKeyPrefix + "test"

	server := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, offered ssh.PublicKey) (*ssh.Permissions, error) {
			if !samePublicKey(key.PublicKey(), offered) {
				return nil, errors.New("fixture rejected this key")
			}
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
				KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
					answer, err := ask("", "", []string{"Account", "OTP"}, []bool{true, false})
					if err != nil {
						return nil, err
					}
					if len(answer) != 2 || answer[0] != "fixture" || answer[1] != "123456" {
						return nil, errors.New("fixture rejected these answers")
					}
					return nil, nil
				},
			}}
		},
	}
	requested := 0
	conn, changed := dialAuthTest(t, server, func(cfg *Config, endpoint Endpoint) {
		cfg.Authentication = map[Endpoint]Authentication{
			endpoint: {
				Methods: AuthPublicKey | AuthKeyboardInteractive, RequirePublicKey: true,
				IdentityFiles: []string{ref},
			},
		}
		cfg.StoredKey = func(string) ([]byte, error) {
			requested++
			return pem.EncodeToMemory(wrapped), nil
		}
	}, nil)
	waitAuthPhase(t, conn, changed, PhaseHostKeyPrompt, nil)
	if requested != 0 {
		t.Fatal("read a private key before the host was trusted")
	}
	conn.TrustHostKey(false)
	first := waitAuthPhase(t, conn, changed, PhaseKeyPassphrasePrompt, nil)
	if first.IdentityPath != ref || first.Attempt != 1 {
		t.Fatalf("unexpected key prompt: %+v", first)
	}
	conn.SubmitKeyPassphrase("wrong passphrase")
	waitAuthPhase(t, conn, changed, PhaseKeyPassphrasePrompt, func(s Status) bool { return s.Attempt == 2 })
	conn.SubmitKeyPassphrase("fixture passphrase")
	second := waitAuthPhase(t, conn, changed, PhasePasswordPrompt, nil)
	if second.Attempt != 1 || len(second.Questions) != 2 || second.Questions[0].Secret || !second.Questions[1].Secret {
		t.Fatalf("unexpected second factor: %+v", second)
	}
	conn.SubmitAnswers([]string{"fixture", "123456"})
	connected := waitAuthPhase(t, conn, changed, PhaseConnected, nil)
	if connected.Method != "keyboard-interactive" || requested != 2 || len(connected.Questions) != 0 {
		t.Fatalf("unexpected login state: %+v; key opened %d times", connected, requested)
	}
}

func TestMandatoryKeyDoesNotFallBackToPassword(t *testing.T) {
	server := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, _ []byte) (*ssh.Permissions, error) {
			t.Error("the mandatory key policy allowed password authentication")
			return nil, nil
		},
	}
	conn, changed := dialAuthTest(t, server, func(cfg *Config, endpoint Endpoint) {
		cfg.Authentication = map[Endpoint]Authentication{
			endpoint: {Methods: AuthPublicKey | AuthPassword, RequirePublicKey: true, IdentityFiles: []string{}},
		}
	}, nil)
	waitAuthPhase(t, conn, changed, PhaseHostKeyPrompt, nil)
	conn.TrustHostKey(false)
	status := waitAuthPhase(t, conn, changed, PhaseFailed, nil)
	if !errors.Is(status.Err, ErrAuthFailed) {
		t.Fatal(status.Err)
	}
}

func TestTrustOnceSurvivesRekeyAndSharedTabClose(t *testing.T) {
	server := &ssh.ServerConfig{NoClientAuth: true, Config: ssh.Config{RekeyThreshold: 256}}
	payload := bytes.Repeat([]byte("r"), 4096)
	conn, changed := dialAuthTest(t, server, nil, func(req *ssh.Request) {
		_ = req.Reply(true, payload)
	})
	waitAuthPhase(t, conn, changed, PhaseHostKeyPrompt, nil)
	conn.TrustHostKey(false)
	online := waitAuthPhase(t, conn, changed, PhaseConnected, nil)
	view, err := conn.Share(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Cancel)
	conn.Close()

	client, err := view.SessionClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		ok, reply, err := client.SendRequest("test-data", true, payload)
		if err != nil || !ok || !bytes.Equal(payload, reply) {
			t.Fatalf("SSH request through shared tab failed: %t %v", ok, err)
		}
	}
	if s := conn.Status(); s.Phase != PhaseClosed || s.Version != online.Version+1 {
		t.Fatalf("negotiation after retiring the original tab affected its status: %+v", s)
	}
	view.Close()
	if _, err := view.SessionClient(t.Context()); !errors.Is(err, ErrCanceled) || view.Client() != nil {
		t.Fatal("the closed view retained a client:", err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- client.Wait() }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("last view closed but transport stayed open")
	}
}

func TestCancelDuringAgentListClosesSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a local Unix agent socket")
	}
	socket, err := net.Listen("unix", filepath.Join(t.TempDir(), "agent"))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	waiting := make(chan struct{})
	go func() {
		link, err := socket.Accept()
		if err != nil {
			return
		}
		defer link.Close()
		var data [64]byte
		if _, err := link.Read(data[:]); err != nil {
			return
		}
		close(waiting)
		// The peer deliberately keeps the request unanswered.
		_, _ = link.Read(data[:])
	}()
	server := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, errors.New("fixture only detects agent activity")
		},
	}
	conn, changed := dialAuthTest(t, server, func(cfg *Config, _ Endpoint) {
		cfg.Agent, cfg.AgentAddress = true, socket.Addr().String()
	}, nil)
	waitAuthPhase(t, conn, changed, PhaseHostKeyPrompt, nil)
	conn.TrustHostKey(false)
	select {
	case <-waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("the agent did not receive a list request")
	}
	conn.Cancel()
	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not unblock the agent request")
	}
	if status := conn.Status(); !errors.Is(status.Err, ErrCanceled) {
		t.Fatal(status.Err)
	}
}

func TestCanceledSessionContext(t *testing.T) {
	server := &ssh.ServerConfig{NoClientAuth: true}
	conn, changed := dialAuthTest(t, server, nil, nil)
	waitAuthPhase(t, conn, changed, PhaseHostKeyPrompt, nil)
	conn.TrustHostKey(false)
	waitAuthPhase(t, conn, changed, PhaseConnected, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := conn.SessionClient(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
