package sshconn

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type hostTrustRecord struct {
	knownhosts.KnownKey
	names              []string
	authority, primary bool
}

func (keys *hostKeys) read(path string, primary bool) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("ssh trust file: %w", err)
	}
	defer f.Close()
	input := bufio.NewScanner(f)
	line, valid := 0, 0
	var firstInvalid error
	for input.Scan() {
		line++
		row := bytes.TrimSpace(input.Bytes())
		if len(row) == 0 || row[0] == '#' {
			continue
		}
		marker, names, key, _, _, err := ssh.ParseKnownHosts(row)
		if err != nil || len(names) == 0 || (marker != "" && marker != "revoked" && marker != "cert-authority") {
			if firstInvalid == nil {
				firstInvalid = fmt.Errorf("ssh trust file %s:%d: invalid known_hosts entry", path, line)
			}
			continue
		}
		valid++
		entry := knownhosts.KnownKey{Key: key, Filename: path, Line: line}
		if marker == "revoked" {
			if keys.revoked == nil {
				keys.revoked = make(map[[32]byte]knownhosts.KnownKey)
			}
			keys.revoked[sha256.Sum256(key.Marshal())] = entry
			continue
		}
		keys.records = append(keys.records, hostTrustRecord{KnownKey: entry, names: names, authority: marker == "cert-authority", primary: primary})
	}
	if err := input.Err(); err != nil {
		return fmt.Errorf("ssh trust file %s: %w", path, err)
	}
	if valid == 0 {
		return firstInvalid
	}
	return nil
}

func (record hostTrustRecord) matches(host string) bool {
	matched := false
	for _, pattern := range record.names {
		name, reject := strings.CutPrefix(pattern, "!")
		if !matchHostPattern(name, host) {
			continue
		}
		if reject {
			return false
		}
		matched = true
	}
	return matched
}

func matchHostPattern(pattern, host string) bool {
	if strings.HasPrefix(pattern, "|") {
		return matchesStoredHost(pattern, host)
	}
	pattern, patternPort := trustHostPort(pattern)
	host, hostPort := trustHostPort(host)
	if patternPort != hostPort {
		return false
	}
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == host
	}
	star, retry := -1, 0
	p, h := 0, 0
	for h < len(host) {
		switch {
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == host[h]):
			p++
			h++
		case p < len(pattern) && pattern[p] == '*':
			star, retry = p, h
			p++
		case star >= 0:
			retry++
			h, p = retry, star+1
		default:
			return false
		}
	}
	return strings.TrimLeft(pattern[p:], "*") == ""
}

func trustHostPort(value string) (host, port string) {
	if host, port, err := net.SplitHostPort(value); err == nil {
		return host, port
	}
	return value, "22"
}

func (keys *hostKeys) check(address string, remote net.Addr, key ssh.PublicKey) error {
	if address == "" {
		if remote == nil {
			return errors.New("ssh: host key has no address")
		}
		address = remote.String()
	}
	hostname, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	host := knownhosts.Normalize(address)
	wire := key.Marshal()
	if revoked, ok := keys.revoked[sha256.Sum256(wire)]; ok {
		return &knownhosts.RevokedError{Revoked: revoked}
	}
	cert, certified := key.(*ssh.Certificate)
	var signer []byte
	if certified {
		if cert.CertType != ssh.HostCert || cert.SignatureKey == nil || cert.Key == nil {
			return errors.New("ssh: expected a host certificate")
		}
		signer = cert.SignatureKey.Marshal()
		if revoked, ok := keys.revoked[sha256.Sum256(signer)]; ok {
			return &knownhosts.RevokedError{Revoked: revoked}
		}
		if revoked, ok := keys.revoked[sha256.Sum256(cert.Key.Marshal())]; ok {
			return &knownhosts.RevokedError{Revoked: revoked}
		}
		check := ssh.CertChecker{}
		if err := check.CheckCert(hostname, cert); err != nil {
			return err
		}
	}
	var known knownhosts.KeyError
	for _, record := range keys.records {
		if !record.matches(host) {
			continue
		}
		if record.authority {
			if certified && bytes.Equal(record.Key.Marshal(), signer) {
				return nil
			}
			continue
		}
		if bytes.Equal(record.Key.Marshal(), wire) {
			return nil
		}
		known.Want = append(known.Want, record.KnownKey)
	}
	return &known
}
