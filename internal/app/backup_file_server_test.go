package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/zalando/go-keyring"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestFileServerBackupOverFTP(t *testing.T) {
	ctx, host, root := ftpTestHost(t)
	password := host.trialPassword
	host.Name, host.trialPassword = "", ""
	testFileServerBackup(t, ctx, syncPrefs{Kind: "FTP", Server: host, File: "SshSail/team/" + defaultDriveFile}, password, root)
}

func TestSSHFileServerBackups(t *testing.T) {
	dir := t.TempDir()
	old := runningDataDir
	runningDataDir = dir
	t.Cleanup(func() { runningDataDir = old })
	keyring.MockInit()
	credentialID := rand.Text()
	if err := keyring.Set(credentialsService, "password-"+credentialID, "test-password"); err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"SFTP", "SSH"} {
		t.Run(protocol, func(t *testing.T) {
			root := t.TempDir()
			host := sshBackupTestHost(t, protocol == "SFTP", root, dir)
			profile := host
			profile.Secret = credentialID
			if err := saveSettings(Settings{Hosts: []Profile{profile}}); err != nil {
				t.Fatal(err)
			}
			if protocol == "SFTP" {
				// A saved SSH host also supplies the login for a service that
				// specifically requires the SFTP subsystem.
				service := syncPrefs{Kind: "SFTP", Server: host, File: "SshSail/team/" + defaultDriveFile}
				testFileServerBackup(t, t.Context(), service, "", root)
				t.Run("manual-password", func(t *testing.T) {
					service.Server.Name, service.Server.Protocol = "", "SFTP"
					if err := testSyncTarget(t.Context(), service, "test-password"); err != nil {
						t.Fatal(err)
					}
				})
				return
			}
			testFileServerBackup(t, t.Context(), syncPrefs{Kind: "SSH", Server: host, File: "SshSail/team/" + defaultDriveFile}, "", root)
		})
	}
}

func testFileServerBackup(t *testing.T, ctx context.Context, service syncPrefs, password, root string) {
	t.Helper()
	const hello = "encrypted fixture A"
	const updated = "encrypted fixture B"
	if err := testSyncTarget(ctx, service, password); err != nil {
		t.Fatal("test connection", err)
	}
	call := func(method, text, previous string) (remoteBackup, error) {
		t.Helper()
		return remoteObject(ctx, service, password, method, []byte(text), previous)
	}
	if result, err := call("GET", "", ""); err != nil || result.version != "" {
		t.Fatalf("missing backup: %v %v", result, err)
	}
	if _, err := call("PUT", hello, ""); err != nil {
		t.Fatal("first upload", err)
	}
	first, err := call("GET", "", "")
	if err != nil || !bytes.Equal(first.data, []byte(hello)) || first.version == "" {
		t.Fatalf("download: %v %v", first, err)
	}
	results := make(chan error, 2)
	for _, content := range []string{updated, updated + " alternate"} {
		go func() {
			_, err := remoteObject(ctx, service, password, "PUT", []byte(content), first.version)
			results <- err
		}()
	}
	if firstErr, secondErr := <-results, <-results; (firstErr == nil) == (secondErr == nil) {
		t.Fatalf("expected exactly one concurrent overwrite: %v, %v", firstErr, secondErr)
	}
	if _, err = call("PUT", "stale", first.version); err == nil || err.Error() != "远程文件已更改，请重试" {
		t.Fatalf("stale overwrite: %v", err)
	}
	got, err := call("GET", "", "")
	if err != nil || !strings.HasPrefix(string(got.data), updated) {
		t.Fatalf("download after overwrite: %v %v", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Join(root, filepath.FromSlash(service.File))))
	if err != nil || len(entries) != 1 || entries[0].Name() != defaultDriveFile {
		t.Fatalf("unexpected staging files: %v %v", entries, err)
	}
	attachment := notebookBlock{Asset: "test-file", Cloud: &notebookCloudFile{Target: notebookAttachmentTarget(service)}}
	target, err := notebookAttachmentObject(service, attachment)
	if err != nil || target.File != path.Join(path.Dir(service.File), "sshsail-attachment-test-file.ssfile") {
		t.Fatalf("attachment location: %q, %v", target.File, err)
	}
}

func sshBackupTestHost(t *testing.T, subsystem bool, root, settingsDir string) Profile {
	t.Helper()
	if !subsystem {
		if runtime.GOOS == "windows" {
			t.Skip("requires a POSIX shell")
		}
		if _, err := exec.LookPath("scp"); err != nil {
			t.Skip("requires OpenSSH scp")
		}
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if conn.User() == "demo" && string(password) == "test-password" {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	addr := listener.Addr().(*net.TCPAddr)
	file := sshTrustPath(settingsDir)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(knownhosts.Line([]string{addr.String()}, signer.PublicKey())+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { listener.Close(); <-done })
	go func() {
		defer close(done)
		var peers sync.WaitGroup
		defer peers.Wait()
		for {
			wire, err := listener.Accept()
			if err != nil {
				return
			}
			peers.Go(func() {
				defer wire.Close()
				_ = wire.SetDeadline(time.Now().Add(10 * time.Second))
				conn, channels, requests, err := ssh.NewServerConn(wire, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "session" {
						_ = incoming.Reject(ssh.UnknownChannelType, "")
						continue
					}
					ch, reqs, err := incoming.Accept()
					if err == nil {
						go serveBackupSession(t.Context(), root, subsystem, ch, reqs)
					}
				}
			})
		}
	}()
	return Profile{Name: "Stored", Protocol: "SSH", Address: "127.0.0.1", Port: addr.Port, User: "demo", Auth: "password"}
}

func serveBackupSession(ctx context.Context, root string, subsystem bool, ch ssh.Channel, requests <-chan *ssh.Request) {
	defer ch.Close()
	for req := range requests {
		switch {
		case subsystem && req.Type == "subsystem":
			server, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
			_ = req.Reply(err == nil, nil)
			if err == nil {
				_ = server.Serve()
				_ = server.Close()
			}
			return
		case !subsystem && req.Type == "exec":
			var payload struct{ Command string }
			if ssh.Unmarshal(req.Payload, &payload) != nil {
				_ = req.Reply(false, nil)
				return
			}
			cmd := exec.CommandContext(ctx, "sh", "-c", payload.Command)
			cmd.Dir, cmd.Stdout, cmd.Stderr = root, ch, ch.Stderr()
			input, err := cmd.StdinPipe()
			if err != nil {
				_ = req.Reply(false, nil)
				return
			}
			_ = req.Reply(true, nil)
			go func() { _, _ = io.Copy(input, ch); input.Close() }()
			var status uint32
			if cmd.Run() != nil {
				status = 1
			}
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}
