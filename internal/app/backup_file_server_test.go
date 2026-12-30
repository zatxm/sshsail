package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/keyidentity"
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
	old := runningDataDir
	t.Cleanup(func() { runningDataDir = old })
	keyring.MockInit()
	const phrase = " fixture key passphrase "
	client, err := keyidentity.Generate("file", []byte(phrase))
	if err != nil {
		t.Fatal(err)
	}
	authorized, _, _, _, err := ssh.ParseAuthorizedKey([]byte(client.Public))
	if err != nil {
		t.Fatal(err)
	}
	credentialID := rand.Text()
	if err := keyring.Set(credentialsService, "password-"+credentialID, "test-password"); err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"SFTP", "SSH"} {
		t.Run(protocol, func(t *testing.T) {
			root, dir := t.TempDir(), t.TempDir()
			runningDataDir = dir
			host := sshBackupTestHost(t, protocol == "SFTP", root, dir, authorized)
			profile := host
			profile.Secret = credentialID
			if err := saveSettings(Settings{Hosts: []Profile{profile}}); err != nil {
				t.Fatal(err)
			}
			// SFTP can also use a saved SSH host.
			saved := syncPrefs{Kind: protocol, Server: host, File: "SshSail/team/" + defaultDriveFile}
			// A first-use confirmation can save the host key after taking this snapshot.
			local := portableRecords{sshTrustBackupKey: []byte(`""`)}
			if _, err := readCloudBackup(t.Context(), saved, "", "GET", local); err != nil {
				t.Fatal(err)
			}
			var snapshot string
			trust, err := os.ReadFile(sshTrustPath(dir))
			if err != nil || len(trust) == 0 || json.Unmarshal(local[sshTrustBackupKey], &snapshot) != nil || snapshot != string(trust) {
				t.Fatal("backup did not include the newly trusted host")
			}
			testFileServerBackup(t, t.Context(), saved, "", root)
			host.Auth, host.Key = "key", filepath.Join(dir, "test_key")
			if err := os.WriteFile(host.Key, client.Private, 0600); err != nil {
				t.Fatal(err)
			}
			host.trialKeyPass = phrase
			conn, _, err := nativeSSHConnect(t.Context(), host, false, true)
			if err != nil {
				t.Fatal("unsaved key passphrase", err)
			}
			conn.Close()
			if err := saveHostSecrets(profile, &host, "", "", true, true); err != nil {
				t.Fatal(err)
			}
			if host.KeyPassRef == "" || host.Secret != "" || host.trialKeyPass != "" {
				t.Fatal("key passphrase was not isolated from the login password")
			}
			if err := saveSettings(Settings{Hosts: []Profile{host}}); err != nil {
				t.Fatal(err)
			}
			conn, _, err = nativeSSHConnect(t.Context(), host, false, false)
			if err != nil {
				t.Fatal("reconnect with saved key", err)
			}
			conn.Close()
			if err := testSyncTarget(t.Context(), saved, ""); err != nil {
				t.Fatal("saved host with encrypted identity", err)
			}
			manual := saved
			manual.Server.Name, manual.Server.Protocol = "", protocol
			manual.File = "manual/" + defaultDriveFile
			if err := testSyncTarget(t.Context(), manual, "test-password"); err == nil || !strings.Contains(err.Error(), "尚未信任") {
				t.Fatalf("manual sync used saved host trust: %v", err)
			}
			if b, err := os.ReadFile(SyncTrustPath(dir)); err != nil || len(b) != 0 {
				t.Fatalf("expected an empty sync trust file: %v, %q", err, b)
			}
			// A backup may request first trust, but cannot replace a previously saved key.
			address := net.JoinHostPort(host.Address, strconv.Itoa(host.Port))
			pinned := knownhosts.Line([]string{address}, authorized) + "\n"
			if err := os.WriteFile(SyncTrustPath(dir), []byte(pinned), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), promptWorkspace{}, &workspace{}), 5*time.Second)
			defer cancel()
			if _, err := remoteObject(ctx, manual, "test-password", "GET", nil, ""); err == nil || !strings.Contains(err.Error(), "密钥已改变") {
				t.Fatalf("changed backup host key was not blocked: %v", err)
			}
			if b, err := os.ReadFile(SyncTrustPath(dir)); err != nil || string(b) != pinned {
				t.Fatalf("backup replaced the trusted key: %v", err)
			}
			// Reverse the fixture: only the manual sync service trusts this key.
			if err := os.Rename(sshTrustPath(dir), SyncTrustPath(dir)); err != nil {
				t.Fatal(err)
			}
			if err := testSyncTarget(t.Context(), saved, ""); err == nil || !strings.Contains(err.Error(), "尚未信任") {
				t.Fatalf("saved host used manual sync trust: %v", err)
			}
			testFileServerBackup(t, t.Context(), manual, "test-password", root)
			manual.Server.Auth, manual.Server.Key = "key", host.Key
			if err := testSyncTarget(t.Context(), manual, ""); err == nil || !strings.Contains(err.Error(), "需要私钥口令") {
				t.Fatalf("manual service reused the saved host passphrase: %v", err)
			}
			if err := testSyncTarget(t.Context(), manual, "incorrect"); err == nil || !strings.Contains(err.Error(), "无法解锁私钥") {
				t.Fatalf("expected wrong key passphrase error: %v", err)
			}
			manual.KeyRef = "sync-" + rand.Text()
			if err := credentials.Set(manual.KeyRef, phrase); err != nil {
				t.Fatal(err)
			}
			if err := testSyncTarget(t.Context(), manual, ""); err != nil {
				t.Fatal("saved sync key passphrase", err)
			}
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

func sshBackupTestHost(t *testing.T, subsystem bool, root, settingsDir string, authorized ssh.PublicKey) Profile {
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
	config.PublicKeyCallback = func(conn ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() == "demo" && bytes.Equal(pub.Marshal(), authorized.Marshal()) {
			return nil, nil
		}
		return nil, os.ErrPermission
	}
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
