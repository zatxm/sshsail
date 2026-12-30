package mobile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/sshconn"
)

type cloudClient struct {
	s         state
	trust     string
	saveToken func(string) error
	challenge func(string) error
}

func (a *phone) syncTrustPath(c config) string {
	if c.HostName != "" {
		return a.trustPath()
	}
	return app.SyncTrustPath(a.store.dir)
}

func (c config) target() app.SyncTarget {
	if c.Target.Kind == "" && c.URL != "" {
		return app.SyncTarget{URL: c.URL, User: c.User, Kind: "WebDAV", ID: "webdav"}
	}
	return c.Target
}
func (s state) scope() app.BackupScope {
	b := s.Scope
	if s.Sync.Private {
		b.PrivateKeys, b.Credentials = true, true
	}
	return b
}
func (c *cloudClient) object(ctx context.Context, method string, data []byte, prev string) ([]byte, string, error) {
	cfg := c.s.Sync
	p := cfg.target().WithRoute(c.s.Proxy)
	if err := p.Prepare(); err != nil {
		return nil, "", err
	}
	secret := cfg.Password
	if p.Kind != "SSH" && p.Kind != "SFTP" {
		if p.Kind == "FTP" && cfg.HostName != "" {
			h := get[host](c.s.Items, "host/"+cfg.HostName)
			if h.Protocol != "FTP" || h.User != p.Server.User || h.Address != p.Server.Address || h.Port != p.Server.Port {
				return nil, "", errors.New("已选主机已变更，请重新选择")
			}
			if secret == "" {
				secret = h.login(c.s.Items).Password
			}
		}
		return p.Object(ctx, secret, method, data, prev, func(value string) error {
			if c.saveToken != nil {
				if err := c.saveToken(value); err != nil {
					return err
				}
			}
			c.s.Sync.Password = value
			return nil
		})
	}
	h := host{Name: p.Server.Address, Auth: "auto", Account: backup.Account{Protocol: p.Kind, Address: p.Server.Address, Port: p.Server.Port, User: p.Server.User}}
	r := c.s.Items
	if cfg.HostName != "" {
		saved := get[host](r, "host/"+cfg.HostName)
		if saved.Address != h.Address || saved.Port != h.Port || saved.User != h.User || !(saved.Protocol == p.Kind || p.Kind == "SFTP" && saved.Protocol == "SSH") {
			return nil, "", errors.New("已选主机已变更，请重新选择")
		}
		h = saved
	} else {
		r = backup.Records{}
		if cfg.KeyID != "" {
			r["identity/"+cfg.KeyID] = c.s.Items["identity/"+cfg.KeyID]
			put(r, "key-link/"+h.Name, backup.KeyLink{Account: h.Account, Identity: cfg.KeyID})
		}
	}
	if e := h.validate(); e != nil {
		return nil, "", e
	}
	h.UseProxy = p.Connection != "" && c.s.Proxy != ""
	notify := make(chan struct{}, 1)
	config, logins, err := connectionConfig(h, r, c.trust, c.s.Proxy, func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	if err != nil {
		return nil, "", err
	}
	if secret != "" {
		logins[h.endpoint()].pass = secret
	}
	if config.Proxy != nil {
		config.Proxy.PreferDirect = p.Connection == "direct-first"
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	conn := sshconn.Dial(config)
	defer conn.Close()
	stop := context.AfterFunc(ctx, conn.Cancel)
	defer stop()
	var last uint64
	var trusted bool
	for {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-notify:
		}
		st := conn.Status()
		if st.Version == last {
			continue
		}
		last = st.Version
		switch st.Phase {
		case sshconn.PhaseHostKeyPrompt:
			if st.HostKey.KnownHost {
				return nil, "", errors.New("备份主机的密钥已改变，请核对新指纹")
			}
			if c.challenge == nil {
				return nil, "", errors.New("请先测试连接并核实主机密钥")
			}
			if err = c.challenge(st.HostKey.Address + "\n" + st.HostKey.Type + "\n" + st.HostKey.Fingerprint); err != nil {
				return nil, "", err
			}
			trusted = true
			conn.TrustHostKey(true)
		case sshconn.PhasePasswordPrompt, sshconn.PhaseKeyPassphrasePrompt:
			if !logins.submit(conn, st) {
				return nil, "", errors.New("请检查同步主机和通道的登录凭据")
			}
		case sshconn.PhaseConnected:
			if trusted && cfg.HostName != "" && method != "probe" && c.s.Scope.Trust {
				raw, err := os.ReadFile(c.trust)
				if err != nil {
					return nil, "", err
				}
				put(c.s.Items, trustKey, string(raw))
			}
			return p.SSHObject(ctx, conn.Client(), method, data, prev)
		case sshconn.PhaseFailed, sshconn.PhaseClosed:
			return nil, "", errors.New("无法连接同步主机，请检查地址、登录信息和主机密钥")
		}
	}
}

const trustKey = "trust/known-hosts"

func (s state) selection(r backup.Records) backup.Records {
	out := s.scope().SelectRecords(r)
	// Leave device-specific records on their originating devices during cloud sync.
	if d := get[backup.Records](out, "device/preferences"); d != nil {
		delete(out, "device/preferences")
		if d["Terminal"] != nil {
			setPalette(out, (state{Items: r}).paletteName())
		}
	}
	for k := range out {
		kind, id, _ := strings.Cut(k, "/")
		switch kind {
		case "host", "login", "key-link", "tunnel-login", "tunnel-key-link":
			if r["host/"+id] != nil && !get[host](r, "host/"+id).mobileProtocol() {
				delete(out, k)
			}
		}
	}
	return out
}
func (c *cloudClient) transfer(ctx context.Context, mode string) (state, error) {
	s := c.s
	if mode == "test" {
		_, _, err := c.object(ctx, "probe", nil, "")
		return s, err
	}
	if len([]rune(s.Sync.Pass)) < 8 {
		return s, errors.New("备份密码至少需要 8 个字符")
	}
	if mode == "overwrite" {
		_, version, e := c.object(ctx, "version", nil, "")
		if e != nil {
			return s, e
		}
		r := s.scope().SelectRecords(s.Items)
		if r["device/preferences"] != nil {
			delete(r, "device/preferences")
			setPalette(r, s.paletteName())
		}
		b, e := backup.Seal(s.scope().Describe(r), s.Sync.Pass)
		if e != nil {
			return s, e
		}
		_, _, e = c.object(ctx, "PUT", b, version)
		if e == nil {
			s.Base = s.selection(r)
		}
		return s, e
	}
	data, version, err := c.object(ctx, "GET", nil, "")
	if err != nil {
		return s, err
	}
	remote := backup.Records{}
	if data != nil {
		remote, err = app.OpenArchiveInPlace(data, s.Sync.Pass)
		if err != nil {
			return s, err
		}
	} else if mode == "restore" || len(s.Base) > 0 {
		return s, errors.New("找不到云端备份，请检查同步地址")
	}
	if mode == "restore" {
		incoming := s.scope().SelectRecords(remote)
		if len(incoming) == 0 {
			return s, errors.New("云端没有选中的备份内容")
		}
		if err := checkItems(incoming); err != nil {
			return s, err
		}
		s.Items = maps.Clone(s.Items)
		maps.Copy(s.Items, incoming)
		s.Base = s.selection(remote)
		return s, nil
	}
	local, incoming := s.selection(s.Items), s.selection(remote)
	next, err := app.MergeRecords(s.selection(s.Base), local, incoming)
	if err != nil {
		return s, err
	}
	if err = checkItems(next); err != nil {
		return s, err
	}
	for k := range next {
		if k != "device/preferences" && (remote[k] != nil && incoming[k] == nil || s.Items[k] != nil && local[k] == nil) {
			return s, fmt.Errorf("记录类型冲突 · %s", k)
		}
	}
	if !maps.EqualFunc(next, incoming, equalRecord) {
		applySelection(remote, incoming, next)
		b, e := backup.Seal(s.scope().Describe(remote), s.Sync.Pass)
		if e != nil {
			return s, e
		}
		if _, _, e = c.object(ctx, "PUT", b, version); e != nil {
			return s, e
		}
	}
	s.Items = maps.Clone(s.Items)
	applySelection(s.Items, local, next)
	s.Base = next
	return s, nil
}

// The phone edits only the terminal palette within desktop display preferences.
func applySelection(dst, previous, next backup.Records) {
	for k := range previous {
		if k == "device/preferences" {
			continue
		}
		delete(dst, k)
	}
	for k, v := range next {
		if k != "device/preferences" {
			dst[k] = v
		}
	}
	if previous["device/preferences"] != nil || next["device/preferences"] != nil {
		setPalette(dst, (state{Items: next}).paletteName())
	}
}

func (a *phone) snapshot() (state, error) {
	s := a.state
	s.Items = maps.Clone(s.Items)
	if s.Scope.Trust {
		raw, err := os.ReadFile(a.trustPath())
		if err != nil && !os.IsNotExist(err) {
			return s, err
		}
		put(s.Items, trustKey, string(raw))
	}
	if s.Scope.Enabled("preferences") {
		if s.Proxy != "" || s.Items["proxy/preferences"] != nil {
			fields := get[backup.Records](s.Items, "proxy/preferences")
			if fields == nil {
				fields = backup.Records{}
			}
			put(fields, "ProxyURL", s.Proxy)
			put(s.Items, "proxy/preferences", fields)
		}
		for _, c := range append(slices.Clone(s.Others), s.Sync) {
			if p := c.target(); p.Kind != "" {
				put(s.Items, p.RouteKey(), p.Connection)
			}
		}
	}
	return s, nil
}
func (a *phone) commitBackup(s state, prior string) bool {
	if s.Scope.Enabled("preferences") {
		applyRoute := func(c *config) {
			if p := c.target(); p.Kind != "" && s.Items[p.RouteKey()] != nil {
				p.Connection = get[string](s.Items, p.RouteKey())
				c.Target = p
			}
		}
		applyRoute(&s.Sync)
		s.Others = slices.Clone(s.Others)
		for i := range s.Others {
			applyRoute(&s.Others[i])
		}
	}
	target := get[string](s.Items, trustKey)
	if s.Scope.Trust && prior != target {
		if err := sshconn.MergeTrustFile(a.trustPath(), prior, target); err != nil {
			a.fail(err)
			return false
		}
	}
	delete(s.Items, trustKey)
	if v := get[struct{ ProxyURL string }](s.Items, "proxy/preferences"); s.Scope.Enabled("preferences") && s.Items["proxy/preferences"] != nil {
		s.Proxy = v.ProxyURL
	} else if s.Scope.Enabled("preferences") && a.Items["proxy/preferences"] != nil {
		s.Proxy = ""
	}
	if !a.save(s) {
		if s.Scope.Trust && prior != target {
			if err := sshconn.MergeTrustFile(a.trustPath(), target, prior); err != nil {
				a.fail(err)
			}
		}
		return false
	}
	return true
}

func (s *state) activate(cfg config) {
	old := s.Sync
	s.Others = slices.DeleteFunc(slices.Clone(s.Others), func(v config) bool { return v.Target.ID == cfg.Target.ID })
	if old.target().Kind != "" && old.target().ID != cfg.Target.ID {
		s.Others = append(s.Others, old)
	}
	if old.target().TargetID() != cfg.Target.TargetID() {
		s.Base = nil
		s.Auto = false
		s.LastSync = ""
	}
	s.Sync = cfg
}
