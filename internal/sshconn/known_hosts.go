package sshconn

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// KnownHostEntry describes one row in the application's trust file. The
// original bytes identify the row during edits, including its comment.
type KnownHostEntry struct {
	Line                                      int
	Hosts, Marker, Type, Fingerprint, Comment string
	Address                                   string
	Hashed                                    bool
	text                                      string
}

var ErrKnownHostsChanged = errors.New("sshconn: the known-hosts file changed")

func ListKnownHosts(path string) ([]KnownHostEntry, int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var entries []KnownHostEntry
	invalid, line := 0, 0
	for raw := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
		line++
		row := bytes.TrimSpace(raw)
		if len(row) == 0 || row[0] == '#' {
			continue
		}
		marker, names, key, comment, _, err := ssh.ParseKnownHosts(row)
		if err != nil || len(names) == 0 || marker != "" && marker != "revoked" && marker != "cert-authority" {
			invalid++
			continue
		}
		entry := KnownHostEntry{
			Line: line, Hosts: strings.Join(names, ","), Marker: marker, Type: key.Type(),
			Fingerprint: ssh.FingerprintSHA256(key), Comment: comment, text: string(raw),
		}
		for _, name := range names {
			entry.Hashed = entry.Hashed || strings.HasPrefix(name, "|1|")
		}
		if len(names) == 1 && marker == "" {
			entry.Address = literalKnownHost(names[0])
		}
		entries = append(entries, entry)
	}
	return entries, invalid, nil
}

func literalKnownHost(pattern string) string {
	if pattern == "" || strings.ContainsAny(pattern, "*?!|/\\ \t\r\n\x00") {
		return ""
	}
	host, port, err := net.SplitHostPort(pattern)
	if err != nil {
		host, port = strings.TrimSuffix(strings.TrimPrefix(pattern, "["), "]"), "22"
		if strings.Contains(host, ":") {
			if _, err := netip.ParseAddr(host); err != nil {
				return ""
			}
		}
	}
	value, err := strconv.ParseUint(port, 10, 16)
	if host == "" || strings.ContainsAny(host, "[]") || value == 0 || err != nil {
		return ""
	}
	return net.JoinHostPort(host, strconv.FormatUint(value, 10))
}

// EditKnownHosts deletes the selected rows, or replaces them with explicitly
// approved host keys. Rows changed after selection cause the entire edit to fail.
func EditKnownHosts(path string, entries []KnownHostEntry, replacements map[string]ssh.PublicKey) error {
	if len(entries) == 0 {
		return nil
	}
	byLine := make(map[int]KnownHostEntry, len(entries))
	for _, entry := range entries {
		byLine[entry.Line] = entry
	}
	return editTrustFile(path, func(data []byte) ([]byte, error) {
		if replacements != nil {
			keys := &hostKeys{path: path}
			if err := keys.read(path, true); err != nil {
				return nil, err
			}
			for _, entry := range entries {
				key := replacements[entry.Address]
				if entry.Address == "" || key == nil {
					return nil, errors.New("sshconn: missing approved host key")
				}
				if err := keys.check(entry.Address, nil, key); !isHostKeyDecision(err) {
					return nil, err
				}
			}
		}
		updated := make([]byte, 0, len(data))
		written := make(map[string]bool, len(replacements))
		line, matched := 0, 0
		for raw := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
			line++
			entry, selected := byLine[line]
			if !selected {
				updated = append(updated, raw...)
				continue
			}
			if entry.text == "" || !bytes.Equal(raw, []byte(entry.text)) {
				return nil, ErrKnownHostsChanged
			}
			matched++
			if replacements == nil || written[entry.Address] {
				continue
			}
			written[entry.Address] = true
			key := replacements[entry.Address]
			if entry.Fingerprint == ssh.FingerprintSHA256(key) {
				updated = append(updated, raw...)
				continue
			}
			updated = append(updated, knownhosts.Line([]string{entry.Address}, key)...)
			if entry.Comment != "" {
				updated = append(updated, ' ')
				updated = append(updated, entry.Comment...)
			}
			if bytes.HasSuffix(raw, []byte("\r\n")) {
				updated = append(updated, '\r')
			}
			if bytes.HasSuffix(raw, []byte("\n")) {
				updated = append(updated, '\n')
			}
		}
		if matched != len(byLine) {
			return nil, ErrKnownHostsChanged
		}
		return updated, nil
	})
}

// ObservedHostKey ends an inspection connection before target authentication.
type ObservedHostKey struct {
	Address string
	Key     ssh.PublicKey
}

func (*ObservedHostKey) Error() string { return "sshconn: host key observed" }

func isHostKeyDecision(err error) bool {
	var pending *knownhosts.KeyError
	return err == nil || errors.As(err, &pending)
}
