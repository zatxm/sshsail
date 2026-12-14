package sshconn

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zatxm/sshsail/internal/filelock"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type hostKeys struct {
	path    string
	records []hostTrustRecord
	revoked map[[32]byte]knownhosts.KnownKey
}

func newHostKeys(path string, imported ...string) (*hostKeys, error) {
	if path == "" {
		return nil, errors.New("sshconn: no known-hosts file configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	keys := &hostKeys{path: path}
	if err := keys.read(path, true); err != nil {
		return nil, err
	}
	for _, path := range imported {
		if err := keys.read(path, false); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

func (keys *hostKeys) algorithms(address string) []string {
	host := knownhosts.Normalize(address)
	var result []string
	for _, record := range keys.records {
		if !record.primary || record.authority || !record.matches(host) {
			continue
		}
		for _, algorithm := range keyAlgorithms(record.Key.Type()) {
			if !slices.Contains(result, algorithm) {
				result = append(result, algorithm)
			}
		}
	}
	return result
}

func keyAlgorithms(keyType string) []string {
	switch keyType {
	case ssh.KeyAlgoRSA:
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	case ssh.CertAlgoRSAv01:
		return []string{ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSAv01}
	default:
		return []string{keyType}
	}
}

func matchesStoredHost(pattern, host string) bool {
	if pattern == host {
		return true
	}
	hash, ok := strings.CutPrefix(pattern, "|1|")
	if !ok {
		return false
	}
	encodedSalt, encodedDigest, ok := strings.Cut(hash, "|")
	if !ok {
		return false
	}
	salt, saltErr := base64.StdEncoding.DecodeString(encodedSalt)
	digest, digestErr := base64.StdEncoding.DecodeString(encodedDigest)
	if saltErr != nil || digestErr != nil {
		return false
	}
	calculated := hmac.New(sha1.New, salt)
	calculated.Write([]byte(host))
	return hmac.Equal(calculated.Sum(nil), digest)
}

func (keys *hostKeys) save(address string, key ssh.PublicKey, replace bool) error {
	host := knownhosts.Normalize(address)
	if host == "" || strings.ContainsAny(host, " \t\r\n,*?!|") {
		return errors.New("sshconn: invalid host in known-hosts record")
	}
	return editTrustFile(keys.path, func(original []byte) ([]byte, error) {
		data := original
		if replace {
			data = make([]byte, 0, len(original)+128)
			for raw := range bytes.SplitAfterSeq(original, []byte{10}) {
				data = append(data, withoutHost(raw, host, key.Type())...)
			}
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
		data = append(data, knownhosts.Line([]string{address}, key)...)
		return append(data, '\n'), nil
	})
}

// An entry may name several hosts sharing the key. Remove the exact address
// but keep aliases, wildcards, CA and revocation records in the trust store.
func withoutHost(record []byte, host, keyType string) []byte {
	marker, names, key, _, _, err := ssh.ParseKnownHosts(record)
	if err != nil || marker != "" || key.Type() != keyType {
		return record
	}
	names = slices.DeleteFunc(names, func(name string) bool { return matchesStoredHost(name, host) })
	left := bytes.TrimLeft(record, " \t")
	nameEnd := bytes.IndexAny(left, " \t")
	if len(names) == 0 {
		return nil
	}
	if nameEnd < 0 || strings.Join(names, ",") == string(left[:nameEnd]) {
		return record
	}
	out := append([]byte(nil), record[:len(record)-len(left)]...)
	out = append(out, strings.Join(names, ",")...)
	return append(out, left[nameEnd:]...)
}

func (conn *Conn) verifyHostKey(keys *hostKeys, hostname string, remote net.Addr, key ssh.PublicKey) error {
	// Some Windows adapter names have brackets inside an IPv6 scope.
	// The SSH address is used for lookup, but the remote address must parse.
	if tcp, ok := remote.(*net.TCPAddr); ok && strings.ContainsAny(tcp.Zone, "[]") {
		withoutZone := *tcp
		withoutZone.Zone = ""
		remote = &withoutZone
	}
	err := keys.check(hostname, remote, key)
	if err == nil {
		return nil
	}
	var pending *knownhosts.KeyError
	if !errors.As(err, &pending) {
		return err
	}
	info := HostKeyInfo{
		Address: hostname, Type: key.Type(), File: keys.path,
		Fingerprint: ssh.FingerprintSHA256(key),
	}
	for _, old := range pending.Want {
		if old.Key.Type() == info.Type {
			info.Known = append(info.Known, ssh.FingerprintSHA256(old.Key))
		}
	}
	info.Changed = len(info.Known) != 0
	answer, err := conn.ask(PhaseHostKeyPrompt, func(s *Status) { s.HostKey = info })
	if err != nil {
		return err
	}
	if !answer.accept {
		return ErrHostKeyRejected
	}
	if answer.save {
		if err := keys.save(hostname, key, info.Changed); err != nil {
			return fmt.Errorf("sshconn: remember host key: %w", err)
		}
	}
	return nil
}

func replaceTrustFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".known-hosts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// MergeTrustFile applies the changes between base and target to the current
// file so a host accepted since the backup snapshot does not get lost.
func MergeTrustFile(path, base, target string) error {
	return editTrustFile(path, func(data []byte) ([]byte, error) {
		if string(data) == target {
			return data, nil
		}
		if string(data) == base {
			return []byte(target), nil
		}
		original := trustRecords(base)
		desired := trustRecords(target)
		var merged strings.Builder
		present := make(map[string]bool)
		for line := range bytes.SplitSeq(data, []byte{10}) {
			row := string(line)
			if row != "" && (!original[row] || desired[row]) {
				merged.WriteString(row + "\n")
				present[row] = true
			}
		}
		for row := range strings.SplitSeq(target, "\n") {
			if row != "" && !present[row] && !original[row] {
				merged.WriteString(row + "\n")
				present[row] = true
			}
		}
		return []byte(merged.String()), nil
	})
}

func editTrustFile(path string, edit func([]byte) ([]byte, error)) error {
	lease, err := filelock.Acquire(path+".lock", filelock.Write)
	if err != nil {
		return err
	}
	defer lease.Close()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	updated, err := edit(data)
	if err != nil || bytes.Equal(updated, data) {
		return err
	}
	return replaceTrustFile(path, updated)
}

func trustRecords(text string) map[string]bool {
	records := make(map[string]bool)
	for row := range strings.SplitSeq(text, "\n") {
		records[row] = true
	}
	return records
}
