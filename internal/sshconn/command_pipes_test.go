package sshconn

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestCommandPipesCancelKeepsSSHConnection(t *testing.T) {
	host := trustTestSigner(t)
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(host)
	addr, result := testTCPPeer(t, func(wire net.Conn) error {
		peer, channels, requests, err := ssh.NewServerConn(wire, config)
		if err != nil {
			return err
		}
		defer peer.Close()
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			channel, session, err := incoming.Accept()
			if err != nil {
				return err
			}
			go func() {
				defer channel.Close()
				for req := range session {
					if req.Type != "exec" {
						_ = req.Reply(false, nil)
						continue
					}
					var args struct{ Command string }
					if err := ssh.Unmarshal(req.Payload, &args); err != nil {
						_ = req.Reply(false, nil)
						return
					}
					_ = req.Reply(true, nil)
					if args.Command == "other" {
						_, _ = io.WriteString(channel, "still connected")
						_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						return
					}
					scanner := bufio.NewScanner(channel)
					for i := 0; i < 2 && scanner.Scan(); i++ {
						_, _ = io.WriteString(channel, scanner.Text()+"\n")
					}
					// The exec stays open and sends no more output.
				}
			}()
		}
		return nil
	})
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "fixture", HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		if err := <-result; err != nil {
			t.Error(err)
		}
	})
	conn := &Conn{client: client, ctx: t.Context()}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err = conn.RunCommandPipes(ctx, "monitor", func(input io.Writer, output io.Reader) error {
		lines := bufio.NewReader(output)
		for _, want := range []string{"snapshot 1\n", "snapshot 2\n"} {
			if _, err := io.WriteString(input, want); err != nil {
				return err
			}
			got, err := lines.ReadString('\n')
			if err != nil {
				return err
			}
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		cancel()
		_, err := lines.ReadByte()
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation: %v", err)
	}
	out, err := conn.RunCommand(t.Context(), "other", 1024)
	if err != nil || string(out) != "still connected" {
		t.Fatalf("monitor cancellation affected SSH: %s, %v", out, err)
	}
}
