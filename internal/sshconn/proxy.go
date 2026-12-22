package sshconn

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type ProxyKind uint8

const (
	ProxyNone ProxyKind = iota
	ProxySOCKS5
	ProxyHTTPConnect
	ProxyCommand
)

type Proxy struct {
	Kind               ProxyKind
	TLS, PreferDirect  bool
	Address            string
	Command            string
	Username, Password string
	Bypass             []string
	Err                error
}

var ErrProxyRefused = errors.New("the proxy refused the connection")

func (p *Proxy) Configured() bool {
	if p == nil {
		return false
	}
	switch p.Kind {
	case ProxySOCKS5, ProxyHTTPConnect:
		return p.Address != ""
	case ProxyCommand:
		return p.Command != ""
	}
	return false
}
func (p *Proxy) Uses(destination string) bool {
	if !p.Configured() {
		return false
	}
	host, _, err := net.SplitHostPort(destination)
	if err != nil {
		host = destination
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	address, _ := netip.ParseAddr(host)
	address = address.Unmap()
	for _, rule := range p.Bypass {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "" {
			continue
		}
		if rule == host {
			return false
		}
		if prefix, err := netip.ParsePrefix(rule); err == nil {
			if prefix.Contains(address.WithZone("")) {
				return false
			}
			continue
		}
		if suffix, ok := strings.CutPrefix(strings.TrimPrefix(rule, "*"), "."); ok && suffix != "" {
			if suffix == host || strings.HasSuffix(host, "."+suffix) {
				return false
			}
		} else if addr, err := netip.ParseAddr(rule); err == nil && addr.Unmap() == address {
			return false
		}
	}
	return true
}

func (p *Proxy) Dial(ctx context.Context, timeout time.Duration, address string) (net.Conn, error) {
	return p.DialAs(ctx, timeout, address, "")
}
func (p *Proxy) DialAs(ctx context.Context, timeout time.Duration, address, user string) (net.Conn, error) {
	if !p.Configured() {
		return nil, errors.New("sshconn: no proxy configured")
	}
	if p.Err != nil {
		return nil, p.Err
	}
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(service, 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("sshconn: invalid destination port %q", service)
	}
	if p.Kind == ProxyCommand {
		return p.dialCommand(ctx, host, int(port), user)
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// Only fall back before connecting. Never replay a login or transfer.
	if p.PreferDirect {
		direct := net.Dialer{Timeout: 4 * time.Second}
		if c, e := direct.DialContext(ctx, "tcp", address); e == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	var wire net.Conn
	if p.TLS {
		wire, err = (&tls.Dialer{}).DialContext(ctx, "tcp", p.Address)
	} else {
		wire, err = (&net.Dialer{}).DialContext(ctx, "tcp", p.Address)
	}
	if err != nil {
		return nil, fmt.Errorf("dial proxy %s: %w", p.Address, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = wire.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		_ = wire.SetDeadline(deadline)
	}
	var tunnel net.Conn = wire
	if p.Kind == ProxySOCKS5 {
		err = p.connectSOCKS(wire, host, uint16(port))
	} else {
		tunnel, err = p.connectHTTP(wire, net.JoinHostPort(host, strconv.FormatUint(port, 10)))
	}
	stop()
	if cause := ctx.Err(); cause != nil {
		err = cause
	}
	if err != nil {
		_ = wire.Close()
		return nil, fmt.Errorf("proxy %s: %w", p.Address, err)
	}
	_ = wire.SetDeadline(time.Time{})
	return tunnel, nil
}

func (p *Proxy) connectSOCKS(wire net.Conn, host string, port uint16) error {
	request, err := socksAddress(host, port)
	if err != nil {
		return err
	}
	login := p.Username != "" || p.Password != ""
	offer := []byte{5, 1, 0}
	if login {
		offer = []byte{5, 2, 0, 2}
	}
	if len(p.Username) > 255 || len(p.Password) > 255 {
		return errors.New("SOCKS5 credentials exceed 255 bytes")
	}
	if _, err := wire.Write(offer); err != nil {
		return err
	}
	var choice [2]byte
	if _, err := io.ReadFull(wire, choice[:]); err != nil {
		return err
	}
	if choice[0] != 5 {
		return errors.New("invalid SOCKS5 negotiation")
	}
	switch {
	case choice[1] == 0:
	case choice[1] == 2 && login:
		fields := make([]byte, 0, 3+len(p.Username)+len(p.Password))
		fields = append(fields, 1, byte(len(p.Username)))
		fields = append(fields, p.Username...)
		fields = append(fields, byte(len(p.Password)))
		fields = append(fields, p.Password...)
		_, err := wire.Write(fields)
		clear(fields)
		if err != nil {
			return err
		}
		if _, err := io.ReadFull(wire, choice[:]); err != nil {
			return err
		}
		if choice != [2]byte{1, 0} {
			return fmt.Errorf("%w: SOCKS5 credentials rejected", ErrProxyRefused)
		}
	default:
		return fmt.Errorf("%w: SOCKS5 has no accepted authentication method", ErrProxyRefused)
	}
	if _, err := wire.Write(request); err != nil {
		return err
	}
	var reply [4]byte
	if _, err := io.ReadFull(wire, reply[:]); err != nil {
		return err
	}
	if reply[0] != 5 || reply[2] != 0 {
		return errors.New("invalid SOCKS5 reply")
	}
	if code := reply[1]; code != 0 {
		reasons := [...]string{"", "server failure", "blocked by rules", "network unreachable", "host unreachable", "connection refused", "TTL expired", "unsupported command", "unsupported address type"}
		if int(code) < len(reasons) {
			return fmt.Errorf("%w: SOCKS5 %s", ErrProxyRefused, reasons[code])
		}
		return fmt.Errorf("%w: SOCKS5 error %d", ErrProxyRefused, code)
	}
	var addressBytes byte
	switch reply[3] {
	case 1:
		addressBytes = 4
	case 4:
		addressBytes = 16
	case 3:
		var field [1]byte
		if _, err := io.ReadFull(wire, field[:]); err != nil {
			return err
		}
		addressBytes = field[0]
	default:
		return errors.New("invalid SOCKS5 reply address type")
	}
	_, err = io.CopyN(io.Discard, wire, int64(addressBytes)+2)
	return err
}

func socksAddress(host string, port uint16) ([]byte, error) {
	wire := make([]byte, 3, 3+1+1+len(host)+16+2)
	wire[0], wire[1] = 5, 1
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		kind := byte(4)
		if addr.Is4() {
			kind = 1
		}
		wire = append(wire, kind)
		wire = append(wire, addr.AsSlice()...)
	} else {
		if len(host) == 0 || len(host) > 255 {
			return nil, errors.New("invalid SOCKS5 destination name")
		}
		wire = append(wire, 3, byte(len(host)))
		wire = append(wire, host...)
	}
	return binary.BigEndian.AppendUint16(wire, port), nil
}

func (p *Proxy) connectHTTP(wire net.Conn, address string) (net.Conn, error) {
	if strings.IndexFunc(address, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return nil, errors.New("invalid HTTP CONNECT destination")
	}
	var request strings.Builder
	fmt.Fprintf(&request, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", address, address)
	if p.Username != "" || p.Password != "" {
		fmt.Fprintf(&request, "Proxy-Authorization: Basic %s\r\n", base64.StdEncoding.EncodeToString([]byte(p.Username+":"+p.Password)))
	}
	request.WriteString("\r\n")
	if _, err := io.WriteString(wire, request.String()); err != nil {
		return nil, err
	}
	limit := &io.LimitedReader{R: wire, N: 8 << 10}
	reader := bufio.NewReaderSize(limit, 1024)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, fmt.Errorf("HTTP CONNECT response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: HTTP %s", ErrProxyRefused, strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, response.Status))
	}
	// Keep prefetched tunnel bytes, then read directly from the same socket.
	if reader.Buffered() == 0 {
		return wire, nil
	}
	limit.N = math.MaxInt64
	return &proxyStream{Conn: wire, reader: reader}, nil
}

type proxyStream struct {
	net.Conn
	reader *bufio.Reader
}

func (s *proxyStream) Read(p []byte) (int, error) { return s.reader.Read(p) }
