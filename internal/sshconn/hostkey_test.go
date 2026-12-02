package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func trustTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestHostKeyRotationPreservesAliases(t *testing.T) {
	const host, alias = "server.test:22", "alias.test:22"
	old := trustTestSigner(t).PublicKey()
	newKey := trustTestSigner(t).PublicKey()
	revoked := trustTestSigner(t).PublicKey()
	path := filepath.Join(t.TempDir(), "known_hosts")
	hash := knownhosts.HashHostname("server.test")
	entries := []string{
		knownhosts.Line([]string{host, alias}, old) + " keep this comment",
		knownhosts.Line([]string{hash}, old),
		"@revoked " + knownhosts.Line([]string{host}, revoked),
	}
	if err := os.WriteFile(path, []byte(strings.Join(entries, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if algorithms := keys.algorithms(host); len(algorithms) != 1 || algorithms[0] != ssh.KeyAlgoED25519 {
		t.Fatalf("unexpected algorithms: %v", algorithms)
	}
	if err := keys.save(host, newKey, true); err != nil {
		t.Fatal(err)
	}
	keys, err = newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}
	for address, key := range map[string]ssh.PublicKey{host: newKey, alias: old} {
		if err := keys.check(address, remote, key); err != nil {
			t.Fatalf("%s lost trust: %v", address, err)
		}
	}
	if err := keys.check(host, remote, old); err == nil {
		t.Fatal("rotated key still trusted")
	}
	var revokedError *knownhosts.RevokedError
	if err := keys.check(host, remote, revoked); !errors.As(err, &revokedError) {
		t.Fatalf("revocation lost: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(content), hash) || !strings.Contains(string(content), "keep this comment") {
		t.Fatalf("rotation did not preserve the expected entries: %q (%v)", content, err)
	}
}

func TestHostCertificatePinAndRevocation(t *testing.T) {
	const host = "server.test:2202"
	identity, authority := trustTestSigner(t), trustTestSigner(t)
	cert := &ssh.Certificate{
		Key: identity.PublicKey(), CertType: ssh.HostCert, ValidPrincipals: []string{"server.test"},
		ValidBefore: ssh.CertTimeInfinity,
	}
	if err := cert.SignCert(rand.Reader, authority); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	keys, err := newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2202}
	var ask *knownhosts.KeyError
	if err := keys.check(host, remote, cert); !errors.As(err, &ask) {
		t.Fatalf("expected first-use prompt for a valid certificate: %v", err)
	}
	if err := keys.save(host, cert, false); err != nil {
		t.Fatal(err)
	}
	keys, err = newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.check(host, remote, cert); err != nil {
		t.Fatalf("stored certificate was not accepted: %v", err)
	}
	if err := keys.check("other.test:2202", remote, cert); err == nil || errors.As(err, &ask) {
		t.Fatalf("certificate unexpectedly accepted or eligible for trust prompt on wrong host: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, "@revoked "+knownhosts.Line([]string{host}, authority.PublicKey())+"\n"...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err = newHostKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.check(host, remote, cert); err == nil || errors.As(err, &ask) {
		t.Fatalf("revoked certificate unexpectedly accepted or eligible for trust prompt: %v", err)
	}
}
