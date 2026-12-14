package sshconn

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestKnownHostsEditsPreserveOtherRows(t *testing.T) {
	file := filepath.Join(t.TempDir(), "known_hosts")
	old := trustTestSigner(t).PublicKey()
	next := trustTestSigner(t).PublicKey()
	revoked := trustTestSigner(t).PublicKey()
	const address = "server.test:2202"
	hashed := knownhosts.HashHostname("hidden.test")
	oldLine := knownhosts.Line([]string{address}, old) + " old comment\r\n"
	hashLine := knownhosts.Line([]string{hashed}, old) + "\n"
	revokedLine := "@revoked " + knownhosts.Line([]string{address}, revoked)
	data := "# header\r\n" + oldLine + hashLine + "bad row\n" + revokedLine
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	rows, skipped, err := ListKnownHosts(file)
	if err != nil || skipped != 1 || len(rows) != 3 || rows[0].Line != 2 || rows[0].Address != address || rows[0].Comment != "old comment" ||
		!rows[1].Hashed || rows[1].Address != "" || rows[2].Marker != "revoked" || rows[2].Address != "" {
		t.Fatalf("known host rows: %+v (skipped %d, error %v)", rows, skipped, err)
	}
	if err = EditKnownHosts(file, rows[:1], map[string]ssh.PublicKey{address: revoked}); err == nil {
		t.Fatal("retrust accepted a revoked key")
	}
	if err = EditKnownHosts(file, rows[:1], map[string]ssh.PublicKey{address: next}); err != nil {
		t.Fatal(err)
	}
	if err = EditKnownHosts(file, rows[:1], nil); !errors.Is(err, ErrKnownHostsChanged) {
		t.Fatalf("stale selection changed the replacement record: %v", err)
	}
	if err = EditKnownHosts(file, rows[1:2], nil); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(file)
	want := "# header\r\n" + knownhosts.Line([]string{address}, next) + " old comment\r\n" + "bad row\n" + revokedLine
	if err != nil || string(updated) != want {
		t.Fatalf("unselected rows or comments changed: %q (%v)", updated, err)
	}
}

func TestInspectHostKeyStopsBeforeAuthentication(t *testing.T) {
	var auth atomic.Int32
	var file string
	var original []byte
	old := trustTestSigner(t).PublicKey()
	server := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		auth.Add(1)
		return nil, errors.New("unexpected target authentication")
	}}
	conn, changed := dialAuthTest(t, server, func(cfg *Config, endpoint Endpoint) {
		file = cfg.KnownHostsPath
		original = []byte(knownhosts.Line([]string{endpoint.address()}, old) + "\n")
		if err := os.WriteFile(file, original, 0600); err != nil {
			t.Fatal(err)
		}
		cfg.InspectHostKey = true
	}, nil)
	status := waitAuthPhase(t, conn, changed, PhaseFailed, nil)
	var observed *ObservedHostKey
	if !errors.As(status.Err, &observed) || observed.Key == nil || !strings.HasPrefix(observed.Address, "127.0.0.1:") ||
		ssh.FingerprintSHA256(observed.Key) == ssh.FingerprintSHA256(old) || auth.Load() != 0 {
		t.Fatalf("inspection did not stop at the new host key: %+v, auth attempts %d", status, auth.Load())
	}
	updated, err := os.ReadFile(file)
	if err != nil || string(updated) != string(original) {
		t.Fatalf("inspection modified trust without approval: %q, %v", updated, err)
	}
}
