package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestOpenSSHUsesAppTrustForTargetAndJump(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH executable unavailable")
	}
	oldDir := runningDataDir
	runningDataDir = filepath.Join(t.TempDir(), "SshSail data")
	t.Cleanup(func() { runningDataDir = oldDir })
	target, targetRecord := serveTrustFixture(t, "")
	jump, jumpRecord := serveTrustFixture(t, target.String())
	p := Profile{Name: "target", Address: target.IP.String(), Port: target.Port, User: "fixture", Protocol: "SSH", Auth: "openssh"}
	allRecords := targetRecord + jumpRecord
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir, _, err := p.openSSHTrustConfig(true)
	if err != nil {
		t.Fatal(err)
	}
	ambientTrust := filepath.ToSlash(filepath.Join(dir, "ambient_known_hosts"))
	write(ambientTrust, allRecords)
	ambientConfig := filepath.ToSlash(filepath.Join(dir, "ambient.conf"))
	write(ambientConfig, fmt.Sprintf(`Host jump-test
  HostName %s
  Port %d
  User fixture
Host *
  UserKnownHostsFile %q
  GlobalKnownHostsFile %q
  StrictHostKeyChecking no
  NoHostAuthenticationForLocalhost yes
`, jump.IP, jump.Port, ambientTrust, ambientTrust))
	connect := func(p Profile, batch bool, askpass string) ([]byte, error) {
		t.Helper()
		args, dir, err := connectionArgs(p, batch)
		if err != nil {
			t.Fatal(err)
		}
		config, err := os.ReadFile(filepath.Join(dir, args[1]))
		if err != nil {
			t.Fatal(err)
		}
		// Substitute isolated defaults for the user's real SSH configuration.
		fixture := strings.SplitN(string(config), "  Include ~/.ssh/config\n", 2)[0]
		fixture += fmt.Sprintf("  Include %q\n", ambientConfig)
		write(filepath.Join(dir, "fixture.conf"), fixture)
		args[1] = "./fixture.conf"
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		cmd := backgroundSSH(ctx, append(args, "-T", "--", p.Address, "test")...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "LC_ALL=C", "SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS="+askpass)
		return cmd.CombinedOutput()
	}
	verify := func(p Profile, success bool) {
		t.Helper()
		output, err := connect(p, true, "")
		if success {
			if err != nil || !bytes.Contains(output, []byte("connected")) {
				t.Fatalf("managed connection failed: %v\n%s", err, output)
			}
		} else if err == nil || !bytes.Contains(output, []byte("Host key verification failed")) {
			t.Fatalf("expected host verification to fail: %v\n%s", err, output)
		}
	}
	verify(p, false)
	if runtime.GOOS != "windows" {
		askpass := filepath.Join(dir, "approve")
		if err := os.WriteFile(askpass, []byte("#!/bin/sh\nprintf 'yes\\n'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		output, err := connect(p, false, askpass)
		if err != nil || !bytes.Contains(output, []byte("connected")) {
			t.Fatalf("first trust confirmation failed: %v\n%s", err, output)
		}
		if content, err := os.ReadFile(sshTrustPath(runningDataDir)); err != nil || string(content) != targetRecord {
			t.Fatalf("confirmation didn't save the key to the app: %v, %q", err, content)
		}
	} else {
		write(sshTrustPath(runningDataDir), targetRecord)
	}
	verify(p, true)
	manual := p
	manual.manualSync = true
	verify(manual, false)
	write(SyncTrustPath(runningDataDir), targetRecord)
	verify(manual, true)
	p.Jump = "jump-test"
	verify(p, false)
	write(sshTrustPath(runningDataDir), jumpRecord)
	verify(p, false)
	write(sshTrustPath(runningDataDir), allRecords)
	verify(p, true)
	if content, err := os.ReadFile(ambientTrust); err != nil || string(content) != allRecords {
		t.Fatalf("ambient trust was changed: %v", err)
	}
}

func serveTrustFixture(t *testing.T, forward string) (*net.TCPAddr, string) {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(key)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				conn, channels, requests, err := ssh.NewServerConn(c, server)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				for request := range channels {
					if forward == "" && request.ChannelType() == "session" || forward != "" && request.ChannelType() == "direct-tcpip" {
						go serveTrustFixtureChannel(request, forward)
					} else {
						_ = request.Reject(ssh.UnknownChannelType, "unexpected channel")
					}
				}
			}()
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	return addr, knownhosts.Line([]string{addr.String()}, key.PublicKey()) + "\n"
}

func serveTrustFixtureChannel(request ssh.NewChannel, forward string) {
	channel, requests, err := request.Accept()
	if err != nil {
		return
	}
	defer channel.Close()
	if forward == "" {
		for r := range requests {
			exec := r.Type == "exec"
			_ = r.Reply(exec || r.Type == "pty-req" || r.Type == "shell", nil)
			if exec {
				_, _ = io.WriteString(channel, "connected\n")
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
				return
			}
		}
		return
	}
	go ssh.DiscardRequests(requests)
	remote, err := net.DialTimeout("tcp", forward, time.Second)
	if err != nil {
		return
	}
	defer remote.Close()
	go func() {
		_, _ = io.Copy(remote, channel)
		_ = remote.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(channel, remote)
}
