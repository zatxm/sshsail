package app

import (
	"image"
	"strconv"
	"strings"

	rdpcore "github.com/zatxm/sshsail/internal/rdpcore"
)

type sshTunnel struct {
	Address      string `json:",omitempty"`
	Port         int    `json:",omitempty"`
	User         string `json:",omitempty"`
	Auth         string `json:",omitempty"`
	Credential   string `json:",omitempty"`
	trialKeyPass string
	KeyPassRef   string `json:",omitempty"`
	Secret       string `json:",omitempty"`
	Identity     string `json:",omitempty"`
	Key          string `json:",omitempty"`
}

func (t sshTunnel) profile() Profile {
	return Profile{
		Name: t.Address, Protocol: "SSH", Address: t.Address, Port: t.Port, User: t.User,
		Auth: t.Auth, Credential: t.Credential, Secret: t.Secret, KeyPassRef: t.KeyPassRef, trialKeyPass: t.trialKeyPass, Identity: t.Identity, Key: t.Key,
	}
}

func tunnelFromProfile(p Profile) sshTunnel {
	return sshTunnel{Address: p.Address, Port: p.Port, User: p.User, Auth: p.Auth,
		Credential: p.Credential, Secret: p.Secret, KeyPassRef: p.KeyPassRef, trialKeyPass: p.trialKeyPass, Identity: p.Identity, Key: p.Key}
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
