package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/charset"
	ds "github.com/zatxm/sshsail/internal/desktop"
	"github.com/zatxm/sshsail/internal/filelock"
	"github.com/zatxm/sshsail/internal/otp"
	"github.com/zatxm/sshsail/internal/sshconn"
)

func (p Profile) validateOptions() error {
	if p.Tunnel != (sshTunnel{}) {
		if p.Jump != "" || p.JumpHost != "" || !sshAuthProtocol(p.Protocol) && p.Protocol != "VNC" && p.Protocol != "RDP" ||
			p.authMethod() == "openssh" && sshAuthProtocol(p.Protocol) || p.Tunnel.Auth == "" || p.Tunnel.Auth == "openssh" {
			return errors.New("无效的自定义SSH通道")
		}
		if err := p.Tunnel.profile().validate(); err != nil {
			return err
		}
	}
	if !slices.Contains([]string{"", "sftp", "scp"}, p.Transfer) {
		return errors.New("未知文件传输协议")
	}
	if p.Encoding != "" && !charset.Valid(p.Encoding) {
		return errors.New("未知的终端字符编码")
	}
	if p.Credential != "" && !safeID(p.Credential) || p.Secret != "" && !safeID(p.Secret) || p.OTPRef != "" && !safeID(p.OTPRef) ||
		p.KeyPassRef != "" && (p.Key == "" || !safeID(p.KeyPassRef)) {
		return errors.New("无效的凭据编号")
	}
	if strings.ContainsRune(p.LoginCommand, '\x00') {
		return errors.New("登录后命令不能包含空字符")
	}
	if p.UseProxy && sshAuthProtocol(p.Protocol) && !p.nativeSSH() {
		return errors.New("系统OpenSSH无法使用此主机配置的应用内代理、通道或算法")
	}
	if p.AlgorithmMode != "" && p.AlgorithmMode != "默认" && p.AlgorithmMode != "兼容" && p.AlgorithmMode != "自定义" {
		return errors.New("未知SSH算法模式")
	}
	if p.AlgorithmMode == "自定义" {
		algorithms, err := sshconn.ParseAlgorithms(p.Algorithms)
		if err != nil {
			return err
		}
		if algorithms.IsZero() {
			return errors.New("请输入SSH算法名称")
		}
	}
	if p.Protocol == "VNC" && !slices.Contains([]int{0, 8, 16, 32}, p.ColorDepth) || p.Protocol == "RDP" && !slices.Contains([]int{0, 16, 24, 32}, p.ColorDepth) {
		return errors.New("无效的远程桌面色深")
	}
	if !ds.Encoding(p.PixelEncoding).Valid() {
		return errors.New("无效的VNC编码")
	}
	if p.Protocol == "RDP" && p.RDPResolution != "" && p.RDPResolution != "remote" && rdpResolutionSize(p.RDPResolution).X == 0 {
		return errors.New("分辨率须在200×200至7680×7680之间，宽度须为偶数")
	}
	return nil
}

// Resolve saved hosts from the outside in. A saved hop has its own user,
// authentication policy and credentials, never those of the final host.
func hostRoute(p Profile) ([]Profile, error) {
	if p.JumpHost == "" {
		if p.Tunnel.Address != "" {
			return []Profile{p.tunnelHop()}, nil
		}
		if p.Jump != "" {
			return []Profile{{Name: p.Jump, Protocol: "SSH", Address: p.Jump, Auth: "auto"}}, nil
		}
		return nil, nil
	}
	s, err := loadSettings()
	if err != nil {
		return nil, err
	}
	var route []Profile
	seen := map[string]bool{p.Name: true}
	for name := p.JumpHost; name != ""; {
		if seen[name] {
			return nil, errors.New("SSH跳板形成循环")
		}
		seen[name] = true
		i := slices.IndexFunc(s.Hosts, func(h Profile) bool { return h.Name == name && h.Protocol == "SSH" })
		if i < 0 {
			return nil, fmt.Errorf("SSH跳板主机不存在：%s", name)
		}
		h := s.Hosts[i]
		route = append(route, h)
		name = h.JumpHost
		if name == "" && h.Tunnel.Address != "" {
			route = append(route, h.tunnelHop())
		} else if name == "" && h.Jump != "" {
			route = append(route, Profile{Name: h.Jump, Protocol: "SSH", Address: h.Jump, Auth: "auto"})
		}
	}
	slices.Reverse(route)
	return route, nil
}
func hostOTP(ctx context.Context, id string) (string, error) {
	path, err := settingsPath()
	if err != nil {
		return "", err
	}
	lock, err := filelock.WriteContext(ctx, filepath.Join(filepath.Dir(path), ".otp-"+id+".lock"))
	if err != nil {
		return "", err
	}
	defer lock.Close()
	data, err := credentials.Get("otp-" + id)
	if err != nil {
		return "", err
	}
	seed, err := otp.Parse(data)
	if err != nil {
		return "", err
	}
	code := seed.Code(time.Now())
	if seed.Kind == otp.HOTP {
		if err := credentials.Set("otp-"+id, seed.Next().String()); err != nil {
			return "", err
		}
	}
	return code, nil
}
func sameAccount(a, b Profile) bool {
	return a.Protocol == b.Protocol && a.Address == b.Address && a.Port == b.Port && a.User == b.User
}
func saveHostSecrets(old Profile, p *Profile, password, seed string, forgetPass, forgetOTP bool) error {
	if sameAccount(old, *p) {
		if !forgetPass && old.Credential == "" {
			p.Secret = old.Secret
		}
		if !forgetOTP {
			p.OTPRef = old.OTPRef
		}
	}
	if password != "" {
		id := rand.Text()
		if err := credentials.Set("password-"+id, password); err != nil {
			return err
		}
		p.Secret = id
	}
	if p.trialKeyPass != "" {
		id := rand.Text()
		if err := credentials.Set("keypass-"+id, p.trialKeyPass); err != nil {
			return err
		}
		p.KeyPassRef, p.trialKeyPass = id, ""
	}
	if seed != "" {
		parsed, err := otp.Parse(seed)
		if err != nil {
			return err
		}
		id := rand.Text()
		if err := credentials.Set("otp-"+id, parsed.String()); err != nil {
			return err
		}
		p.OTPRef = id
	}
	return nil
}
func releaseHostSecrets(discard, keep Profile) {
	drop := savedLoginRefs(Settings{Hosts: []Profile{discard}})
	for ref := range savedLoginRefs(Settings{Hosts: []Profile{keep}}) {
		delete(drop, ref)
	}
	if len(drop) == 0 {
		return
	}
	// Copied hosts and restored backups can reference the same keyring item.
	cfg, err := loadSettings()
	if err != nil {
		return
	}
	inUse := savedLoginRefs(cfg)
	for ref := range drop {
		if inUse[ref] {
			continue
		}
		_ = credentials.Delete(ref)
		if ref == "otp-"+discard.OTPRef {
			if path, err := settingsPath(); err == nil {
				_ = os.Remove(filepath.Join(filepath.Dir(path), "."+ref+".lock"))
			}
		}
	}
}
