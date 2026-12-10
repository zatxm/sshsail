package main

import (
	"errors"
	"image"
	"net"
	"net/url"
	"strconv"
	"strings"

	rdpcore "github.com/zatxm/sshsail/internal/rdpcore"
)

type sshTunnel struct {
	Address    string `json:",omitempty"`
	Port       int    `json:",omitempty"`
	User       string `json:",omitempty"`
	Auth       string `json:",omitempty"`
	Credential string `json:",omitempty"`
	Secret     string `json:",omitempty"`
	Identity   string `json:",omitempty"`
	Key        string `json:",omitempty"`
}

func (t sshTunnel) profile() Profile {
	return Profile{
		Name: t.Address, Protocol: "SSH", Address: t.Address, Port: t.Port, User: t.User,
		Auth: t.Auth, Credential: t.Credential, Secret: t.Secret, Identity: t.Identity, Key: t.Key,
	}
}

func tunnelFromProfile(p Profile) sshTunnel {
	return sshTunnel{Address: p.Address, Port: p.Port, User: p.User, Auth: p.Auth,
		Credential: p.Credential, Secret: p.Secret, Identity: p.Identity, Key: p.Key}
}

func (p Profile) hasSSHRoute() bool {
	return p.JumpHost != "" || p.Jump != "" || p.Tunnel.Address != ""
}

func (p Profile) tunnelHop() Profile {
	hop := p.Tunnel.profile()
	hop.Name = ""
	hop.trialPassword = p.trialTunnelPassword
	return hop
}

func parseHostProxy(value string) (kind, address string, err error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", nil
	}
	invalid := errors.New("请输入有效的代理地址，例如socks5://127.0.0.1:3066")
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Path != "" && u.Path != "/" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return "", "", invalid
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h":
		kind = "SOCKS5"
	case "http":
		kind = "HTTP CONNECT"
	default:
		return "", "", invalid
	}
	host, port, err := net.SplitHostPort(u.Host)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || !hostName.MatchString(host) && net.ParseIP(host) == nil {
		return "", "", invalid
	}
	return kind, u.Host, nil
}

func (p Profile) proxyURL() string {
	switch p.ProxyType {
	case "SOCKS5":
		return "socks5://" + p.ProxyAddress
	case "HTTP CONNECT":
		return "http://" + p.ProxyAddress
	default:
		return ""
	}
}

var rdpResolutions = []string{"", "remote", "640x480", "800x600", "1024x768", "1152x864", "1280x720", "1280x960",
	"1400x1050", "1600x900", "1920x1080", "2560x1440", "3840x2160", "custom"}

func rdpResolutionSize(value string) image.Point {
	w, h, ok := strings.Cut(value, "x")
	width, wx := strconv.Atoi(w)
	height, hy := strconv.Atoi(h)
	if !ok || wx != nil || hy != nil || width < 200 || height < 200 || width > rdpcore.MaxDesktopSize || height > rdpcore.MaxDesktopSize || width%2 != 0 {
		return image.Point{}
	}
	return image.Pt(width, height)
}
