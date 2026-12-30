package mobile

import (
	"errors"
	"slices"
	"time"

	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/sshconn"
)

type tunnel struct {
	Address, User, Auth string
	Port                int
}
type endpointLogin struct{ pass, phrase string }
type loginSet map[sshconn.Endpoint]*endpointLogin

// A challenge from a jump host must never consume the target's password.
func (logins loginSet) submit(conn *sshconn.Conn, st sshconn.Status) bool {
	login := logins[st.Endpoint]
	if login == nil {
		return false
	}
	switch st.Phase {
	case sshconn.PhasePasswordPrompt:
		if login.pass != "" && len(st.Questions) == 1 && st.Questions[0].Secret && st.Questions[0].Text == "" {
			conn.SubmitPassword(login.pass)
			login.pass = ""
			return true
		}
	case sshconn.PhaseKeyPassphrasePrompt:
		if login.phrase != "" {
			conn.SubmitKeyPassphrase(login.phrase)
			login.phrase = ""
			return true
		}
	}
	return false
}

func (h host) endpoint() sshconn.Endpoint {
	return sshconn.Endpoint{Host: h.Address, Port: uint16(h.Port), User: h.User}
}

const mobileKeepAliveSeconds = 15

func connectionConfig(h host, r backup.Records, trust, proxy string, notify func()) (cfg sshconn.Config, logins loginSet, err error) {
	cfg = sshconn.Config{Host: h.Address, Port: uint16(h.Port), User: h.User, KnownHostsPath: trust, InteractiveOnly: h.InteractiveOnly, NoProbes: true, DialTimeout: 15 * time.Second, Notify: notify, Authentication: map[sshconn.Endpoint]sshconn.Authentication{}}
	if h.UseProxy {
		cfg.Proxy, err = app.MobileProxy(proxy)
		if err != nil {
			return cfg, nil, err
		}
	}
	// Use an idle-only probe on mobile without changing synced host settings.
	interval := h.KeepAlive
	if interval == 0 {
		interval = mobileKeepAliveSeconds
	}
	// A short probe interval must not turn a brief radio outage into a disconnect.
	missed := max(3, (120+interval-1)/interval)
	cfg.KeepAlive = sshconn.KeepAliveConfig{Interval: time.Duration(interval) * time.Second, CountMax: &missed}
	logins = loginSet{}
	materials := map[string]backup.Identity{}
	cfg.StoredKey = func(ref string) ([]byte, error) {
		key, ok := materials[ref]
		if !ok {
			return nil, errors.New("未找到关联的私钥")
		}
		return slices.Clone(key.Material.Private), nil
	}
	cfg.StoredCertificate = func(ref string) ([]byte, error) { return []byte(materials[ref].Certificate), nil }
	prefix := ""
	for {
		if err := h.validate(); err != nil {
			return cfg, nil, err
		}
		endpoint := h.endpoint()
		if logins[endpoint] != nil || len(cfg.ProxyJumps) > 32 {
			return cfg, nil, errors.New("SSH 通道重复或形成循环")
		}
		if len(logins) > 0 {
			cfg.ProxyJumps = append(cfg.ProxyJumps, endpoint)
		}
		auth := sshconn.Authentication{IdentityFiles: []string{}}
		link := get[backup.KeyLink](r, prefix+"key-link/"+h.Name)
		if link.Account != h.Account {
			link = backup.KeyLink{}
		}
		switch h.Auth {
		case "auto", "":
		case "password":
			auth.Methods = sshconn.AuthPassword | sshconn.AuthKeyboardInteractive
		case "key":
			if link.Identity == "" {
				return cfg, nil, errors.New("请先为主机关联私钥")
			}
			auth.Methods = sshconn.AuthPublicKey | sshconn.AuthKeyboardInteractive
			auth.RequirePublicKey = true
		case "interactive":
			auth.Methods = sshconn.AuthKeyboardInteractive
		default:
			return cfg, nil, errors.New("此主机使用桌面专属认证方式，请修改认证方式后再连接")
		}
		login := get[backup.Login](r, prefix+"login/"+h.Name)
		secret := &endpointLogin{}
		if login.Account == h.Account {
			secret.pass = login.Password
			if login.Shared != "" {
				c := get[backup.Credential](r, "credential/"+login.Shared)
				if c.User != "" && c.User != h.User {
					return cfg, nil, errors.New("共享凭据用户名已更改")
				}
				secret.pass = c.Password
			}
		}
		if id := link.Identity; id != "" {
			key := get[backup.Identity](r, "identity/"+id)
			if len(key.Material.Private) == 0 {
				return cfg, nil, errors.New("未找到关联的私钥")
			}
			ref := sshconn.StoredKeyPrefix + id
			materials[ref] = key
			auth.IdentityFiles = []string{ref}
			secret.phrase = string(key.Material.Passphrase)
		}
		cfg.Authentication[endpoint] = auth
		logins[endpoint] = secret
		if h.JumpHost != "" {
			h = get[host](r, "host/"+h.JumpHost)
			if h.Protocol != "SSH" {
				return cfg, nil, errors.New("找不到对应的 SSH 通道主机")
			}
			continue
		}
		if t := h.Tunnel; t.Address != "" {
			prefix = "tunnel-"
			h = host{Name: h.Name, Auth: t.Auth, Account: backup.Account{Protocol: "SSH", User: t.User, Address: t.Address, Port: t.Port}}
			continue
		}
		if h.Jump != "" {
			return cfg, nil, errors.New("请在高级设置中重新选择 SSH 通道")
		}
		break
	}
	slices.Reverse(cfg.ProxyJumps)
	return cfg, logins, nil
}
