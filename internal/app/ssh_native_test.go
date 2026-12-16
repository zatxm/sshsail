package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"github.com/zatxm/sshsail/internal/otp"
	"github.com/zatxm/sshsail/internal/sftpclient"
	"github.com/zatxm/sshsail/internal/sshconn"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestOpenSSHConfigLineEndings(t *testing.T) {
	for _, ending := range []string{"\n", "\r\n"} {
		output := strings.Join([]string{"hostname 192.0.2.10", "user deploy", "port 16797", ""}, ending)
		got := readOpenSSHConfig(sshconn.Endpoint{Host: "alias", Port: 22}, output)
		want := sshconn.Endpoint{Host: "192.0.2.10", User: "deploy", Port: 16797}
		if got != want {
			t.Fatalf("OpenSSH config with line ending %q: got %+v, want %+v", ending, got, want)
		}
	}
}

func TestSSHLoginCommands(t *testing.T) {
	for _, tc := range []struct{ commands, input string }{
		{"  whoami", "  whoami\r"},
		{"cd /tmp\r\n \t\n pwd\rwhoami\n", "cd /tmp\r pwd\rwhoami\r"},
		{"\r\n \t\n", ""},
	} {
		a := &workspace{}
		f := a.newHostFormOptions(Profile{Protocol: "SSH", LoginCommand: tc.commands}, nil)
		p := Profile{Protocol: "SSH", Auth: "auto"}
		f.collect(&p)
		if err := p.validateOptions(); err != nil {
			t.Fatalf("could not save login commands %q: %v", tc.commands, err)
		}
		if got := string(loginCommandInput(p.LoginCommand)); got != tc.input {
			t.Fatalf("login commands %q produced %q, want %q", tc.commands, got, tc.input)
		}
	}
	if err := (Profile{Protocol: "SSH", LoginCommand: "whoami\x00"}).validateOptions(); err == nil {
		t.Fatal("login commands accepted a NUL character")
	}
}

// A server explicitly requires two factors and accepts only the selected key.
// No operating-system agent, SSH executable or desktop dialogs participate.
func TestNativeKeyAuthenticationWithOTP(t *testing.T) {
	root := t.TempDir()
	for _, k := range []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE", "AppData", "PATH"} {
		t.Setenv(k, root)
	}
	keyring.MockInit()
	gen := func(name string) keyidentity.Generated {
		v, e := keyidentity.Generate(name, nil)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	host, e := ssh.ParsePrivateKey(gen("server").Private)
	if e != nil {
		t.Fatal(e)
	}
	selected := gen("selected")
	id, e := storeIdentity("selected", selected.Private, nil, "")
	if e != nil {
		t.Fatal(e)
	}
	other, e := storeIdentity("other", gen("not authorized").Private, nil, "")
	if e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	addr := listener.Addr().(*net.TCPAddr)
	dir, e := dataDirectory()
	if e != nil {
		t.Fatal(e)
	}
	file := sshTrustPath(dir)
	legacy := filepath.Join(dir, "known_hosts")
	record := []byte(knownhosts.Line([]string{listener.Addr().String()}, host.PublicKey()) + "\n")
	if e = os.WriteFile(legacy, record, 0600); e != nil {
		t.Fatal(e)
	}
	seed, e := otp.Parse("JBSWY3DPEHPK3PXP")
	if e != nil {
		t.Fatal(e)
	}
	otpID := rand.Text()
	if e = keyring.Set(credentialsService, "otp-"+otpID, seed.String()); e != nil {
		t.Fatal(e)
	}
	approved, _, _, _, e := ssh.ParseAuthorizedKey([]byte(selected.Public))
	if e != nil {
		t.Fatal(e)
	}
	server := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(pub.Marshal(), approved.Marshal()) {
			return nil, errors.New("unselected key")
		}
		return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, e := challenge("fixture", "", []string{"Verification code:"}, []bool{false})
			if e != nil {
				return nil, e
			}
			if len(answers) != 1 || answers[0] != seed.Code(time.Now()) {
				return nil, errors.New("invalid OTP")
			}
			return nil, nil
		}}}
	}}
	// A separate file-only account exercises shared-password login to SFTP.
	server.PasswordCallback = func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if meta.User() == "files" && string(password) == "fixture-password" {
			return nil, nil
		}
		return nil, errors.New("wrong file login")
	}
	server.AddHostKey(host)
	var refuseSFTP atomic.Bool
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				s, ch, req, e := ssh.NewServerConn(c, server)
				if e != nil {
					return
				}
				defer s.Close()
				go ssh.DiscardRequests(req)
				for request := range ch {
					if request.ChannelType() != "session" {
						_ = request.Reject(ssh.Prohibited, "expected session")
						continue
					}
					channel, requests, err := request.Accept()
					if err != nil {
						return
					}
					go func() {
						defer channel.Close()
						req, ok := <-requests
						if !ok {
							return
						}
						var subsystem struct{ Name string }
						accept := req.Type == "subsystem" && ssh.Unmarshal(req.Payload, &subsystem) == nil && subsystem.Name == "sftp" && !refuseSFTP.Load()
						if req.Reply(accept, nil) != nil || !accept {
							return
						}
						files, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(root))
						if err == nil {
							_ = files.Serve()
							_ = files.Close()
						}
					}()
				}
			}()
		}
	}()
	p := Profile{Name: "fixture", Protocol: "SSH", Address: addr.IP.String(), Port: addr.Port, User: "test", Auth: "key", Identity: id.ID, OTPRef: otpID}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	conn, _, e := nativeSSHConnect(ctx, p, false, true)
	if conn != nil {
		conn.Close()
	}
	if e == nil || !strings.Contains(e.Error(), ssh.FingerprintSHA256(host.PublicKey())) {
		t.Fatalf("expected a trust prompt for a key in the legacy store only: %v", e)
	}
	if e = os.WriteFile(file, record, 0600); e != nil {
		t.Fatal(e)
	}
	conn, _, e = nativeSSHConnect(ctx, p, false, false)
	if e != nil {
		t.Fatal(e)
	}
	conn.Close()
	t.Run("SFTP over the authenticated channel", func(t *testing.T) {
		files, err := openFileBrowserRemote(ctx, p, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer files.Close()
		path, err := files.Getwd()
		if err != nil || path != filepath.ToSlash(root) {
			t.Fatalf("remote directory = %q, error = %v", path, err)
		}
	})
	t.Run("standalone SFTP with shared login", func(t *testing.T) {
		credential := sharedCredential{ID: rand.Text(), Secret: rand.Text(), User: "files"}
		host := Profile{Name: "file server", Protocol: "SFTP", Address: p.Address, Port: p.Port, User: "stale", Auth: "password", Credential: credential.ID}
		if err := saveSettings(Settings{Credentials: []sharedCredential{credential}, Hosts: []Profile{host}}); err != nil {
			t.Fatal(err)
		}
		if err := keyring.Set(credentialsService, "password-"+credential.Secret, "fixture-password"); err != nil {
			t.Fatal(err)
		}
		if result, err := testConnection(ctx, host, "zh-CN"); result != "SFTP目录访问成功" || err != nil {
			t.Fatal(result, err)
		}
		files, err := openFileBrowserRemote(ctx, host, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer files.Close()
		dir, err := files.Getwd()
		if err != nil || dir != filepath.ToSlash(root) {
			t.Fatal(dir, err)
		}
		if entries, err := files.ReadDir(dir); err != nil || len(entries) == 0 {
			t.Fatalf("directory listing: %d %v", len(entries), err)
		}
		refuseSFTP.Store(true)
		defer refuseSFTP.Store(false)
		if _, err := openFileBrowserRemote(ctx, host, nil); !errors.Is(err, errSFTPUnavailable) {
			t.Fatalf("standalone SFTP unexpectedly fell back: %v", err)
		}
		refuseSFTP.Store(false)
		settings, err := loadSettings()
		if err != nil {
			t.Fatal(err)
		}
		settings, err = deleteSharedCredential(settings, credential, func(k string) error { return keyring.Delete(credentialsService, k) })
		if err != nil {
			t.Fatal(err)
		}
		if err := saveSettings(settings); err != nil {
			t.Fatal(err)
		}
		// Reconnect from the original profile of the already-open file panel.
		conn, ep, err := nativeSSHConnect(ctx, host, false, false)
		if conn != nil {
			conn.Close()
		}
		if ep.User != credential.User || err == nil || err.Error() != "需要交互式认证" {
			t.Fatalf("expected a fresh password prompt for %s, got %s, %v", credential.User, ep.User, err)
		}
	})
	t.Run("only automatic transfer falls back to SCP", func(t *testing.T) {
		refuseSFTP.Store(true)
		files, err := openFileBrowserRemote(ctx, p, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer files.Close()
		if !sftpclient.IsSCP(files) {
			t.Fatalf("unexpected transfer client %T", files)
		}
		explicit := p
		explicit.Transfer = "sftp"
		if _, err := openFileBrowserRemote(ctx, explicit, nil); !errors.Is(err, errSFTPUnavailable) {
			t.Fatalf("explicit SFTP returned %v", err)
		}
	})
	p.Identity = other.ID
	conn, _, e = nativeSSHConnect(ctx, p, false, true)
	if e == nil {
		conn.Close()
		t.Fatal("authenticated using an unselected key")
	}
	if ctx.Err() != nil {
		t.Fatal(fmt.Errorf("connection did not finish for port %s: %w", strconv.Itoa(addr.Port), ctx.Err()))
	}
}
