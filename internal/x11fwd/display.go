// Package x11fwd connects SSH display channels to the user's X server.
package x11fwd

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/cryptobyte"
)

const cookieProtocol = "MIT-MAGIC-COOKIE-1"

type Environ struct {
	Display, Xauthority, Home, Hostname, GOOS string
	ReadFile                                  func(string) ([]byte, error)
}

func CurrentEnviron() Environ {
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	env := Environ{Display: os.Getenv("DISPLAY"), Xauthority: os.Getenv("XAUTHORITY"), GOOS: runtime.GOOS, Hostname: host, Home: home}
	if env.Display != "" {
		return env
	}
	switch runtime.GOOS {
	case "windows":
		env.Display = ":0"
	case "darwin":
		// Glob returns sockets in lexical order.
		files, _ := filepath.Glob("/private/tmp/com.apple.launchd.*/org.xquartz:*")
		if len(files) > 0 {
			env.Display = files[0]
		}
	default:
		if _, err := os.Stat("/tmp/.X11-unix/X0"); err == nil {
			env.Display = ":0"
		}
	}
	return env
}

type destination struct {
	network, address, host, display string
	screen                          uint32
	auth                            []byte
}

func displayNumber(text string, max int) (int, error) {
	if text == "" || len(text) > 5 || strings.Trim(text, "0123456789") != "" {
		return 0, errors.New("invalid X display number")
	}
	n, err := strconv.Atoi(text)
	if err != nil || n > max {
		return 0, errors.New("X display number out of range")
	}
	return n, nil
}

func resolve(env Environ) (destination, error) {
	value := strings.TrimSpace(env.Display)
	colon := strings.LastIndexByte(value, ':')
	if colon < 0 || strings.ContainsAny(value, "\x00\r\n") {
		return destination{}, errors.New("no valid local X display")
	}
	host := value[:colon]
	number, screen, explicitScreen := strings.Cut(value[colon+1:], ".")
	n, err := displayNumber(number, 65535-6000)
	if err != nil {
		return destination{}, err
	}
	dst := destination{display: strconv.Itoa(n), network: "tcp"}
	if explicitScreen {
		s, err := displayNumber(screen, 9999)
		if err != nil {
			return destination{}, err
		}
		dst.screen = uint32(s)
	}
	switch {
	case strings.HasPrefix(host, "/"):
		dst.network, dst.address = "unix", host+":"+number
	case host == "" || host == "unix":
		dst.network, dst.address = "unix", "/tmp/.X11-unix/X"+dst.display
		if env.GOOS == "windows" {
			dst.network, dst.address = "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(6000+n))
		}
	default:
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
		if host == "" || strings.ContainsAny(host, "/ []\t") {
			return destination{}, errors.New("invalid X display host")
		}
		dst.host = host
		dst.address = net.JoinHostPort(host, strconv.Itoa(6000+n))
	}
	filename := env.Xauthority
	if filename == "" && env.Home != "" {
		filename = filepath.Join(env.Home, ".Xauthority")
	}
	if filename != "" {
		read := env.ReadFile
		if read == nil {
			read = readAuthority
		}
		if raw, err := read(filename); err == nil && len(raw) <= 1<<20 {
			dst.auth = dst.cookie(raw, env.Hostname)
		}
	}
	return dst, nil
}

func readAuthority(filename string) ([]byte, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20+1))
}

// Prefer an explicit display number, then an explicit address. Keep the first
// matching record on ties, including when a later record is truncated.
func (d destination) cookie(raw []byte, hostname string) []byte {
	records := cryptobyte.String(raw)
	var best []byte
	bestRank := -1
	for !records.Empty() {
		var family uint16
		var address, number, protocol, value cryptobyte.String
		if !records.ReadUint16(&family) || !records.ReadUint16LengthPrefixed(&address) ||
			!records.ReadUint16LengthPrefixed(&number) || !records.ReadUint16LengthPrefixed(&protocol) || !records.ReadUint16LengthPrefixed(&value) {
			break
		}
		if string(protocol) != cookieProtocol || len(value) == 0 || len(value) > 1024 {
			continue
		}
		rank := 0
		if len(number) > 0 {
			if string(number) != d.display {
				continue
			}
			rank += 2
		}
		if family != 65535 {
			if !d.matches(family, address, hostname) {
				continue
			}
			rank++
		}
		if rank > bestRank {
			bestRank, best = rank, value
		}
	}
	return append([]byte(nil), best...)
}

func (d destination) matches(family uint16, address []byte, hostname string) bool {
	ip := net.ParseIP(d.host)
	local := d.host == "" || strings.EqualFold(d.host, "localhost") || ip.IsLoopback()
	if family == 256 {
		if !local {
			return strings.EqualFold(string(address), d.host)
		}
		first, _, _ := strings.Cut(hostname, ".")
		other, _, _ := strings.Cut(string(address), ".")
		return first != "" && strings.EqualFold(first, other)
	}
	if !(family == 0 && len(address) == 4 || family == 6 && len(address) == 16) {
		return false
	}
	remote := net.IP(address)
	return local && remote.IsLoopback() || ip != nil && ip.Equal(remote)
}

func (d destination) connect(timeout time.Duration) (net.Conn, error) {
	conn, err := net.DialTimeout(d.network, d.address, timeout)
	if err != nil {
		return nil, fmt.Errorf("connect to X display %s: %w", d.address, err)
	}
	return conn, nil
}
