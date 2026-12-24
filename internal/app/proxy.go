package app

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/zatxm/sshsail/internal/sshconn"
)

var errMissingProxy = errors.New("请先在「设置 → 通用」填写代理地址")

func httpProxyURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	bad := errors.New("请输入有效的代理地址")
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || strings.ContainsAny(raw, "?#") || u.Path != "" && u.Path != "/" ||
		!hostName.MatchString(u.Hostname()) && net.ParseIP(u.Hostname()) == nil {
		return nil, bad
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, bad
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, bad
	}
	return u, nil
}

func selectedProxy(enabled bool, address string) (*url.URL, error) {
	if !enabled {
		return nil, nil
	}
	if address == "" {
		return nil, errMissingProxy
	}
	return httpProxyURL(address)
}

func proxyTransport(enabled bool, address string) (*http.Transport, error) {
	u, err := selectedProxy(enabled, address)
	if err != nil {
		return nil, err
	}
	// An explicit direct connection must not inherit HTTP_PROXY from the desktop.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	if u != nil {
		tr.Proxy = http.ProxyURL(u)
	}
	return tr, nil
}

// Resolve saved hosts on each new connection, including reconnects and scripts.
// File transfers for sync carry the same route snapshot as OAuth and HTTP.
func (p Profile) proxy() (*sshconn.Proxy, error) {
	if !p.UseProxy {
		return nil, nil
	}
	address := p.syncProxyURL
	if address == "" {
		cfg, err := loadSettings()
		if err != nil {
			return nil, err
		}
		address = cfg.ProxyURL
	}
	u, err := selectedProxy(true, address)
	if err != nil {
		return nil, err
	}
	kind := sshconn.ProxyHTTPConnect
	if u.Scheme == "socks5" || u.Scheme == "socks5h" {
		kind = sshconn.ProxySOCKS5
	}
	return &sshconn.Proxy{Kind: kind, Address: u.Host, TLS: u.Scheme == "https", PreferDirect: p.preferDirect}, nil
}

// Only modify the child environment. Avoid inheriting a conflicting lowercase
// variable or a bypass list that silently overrides an explicit selection.
func cliProxyEnv(env []string, enabled bool, address string) ([]string, error) {
	u, err := selectedProxy(enabled, address)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(env)+8)
	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(name) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			continue
		}
		out = append(out, pair)
	}
	if u != nil {
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"} {
			value := u.String()
			if name == "NO_PROXY" {
				value = "localhost,127.0.0.1,::1"
			}
			out = append(out, name+"="+value, strings.ToLower(name)+"="+value)
		}
	}
	return out, nil
}

func MobileProxy(address string) (*sshconn.Proxy, error) {
	if address == "" {
		return nil, errMissingProxy
	}
	return (Profile{UseProxy: true, syncProxyURL: address}).proxy()
}
