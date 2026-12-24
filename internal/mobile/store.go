// Package mobile implements SshSail's touch interface. Only portable records
// cross the device boundary. Vault keys and service credentials stay local.
package mobile

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

type host struct {
	Name, Group string
	backup.Account
	Auth, Jump, JumpHost string
	InteractiveOnly      bool
	Tunnel               tunnel
	UseProxy             bool
	KeepAlive            int
}
type config struct {
	Target   app.SyncTarget
	HostName string
	KeyID    string

	URL, User, Password, Pass string
	Private                   bool
}
type state struct {
	DisableAutoUpdate bool
	TestNotified      string
	Others            []config
	Auto              bool
	Scope             app.BackupScope
	LastSync          string

	Lock          app.MobileLock
	LightTerminal bool
	Items, Base   backup.Records
	Sync          config
	AI            aiConfig
	History       []conversation
	Proxy         string
}
type vault struct {
	dir string
	box cipher.AEAD
}

func openVault(dir string, key []byte) (vault, state, error) {
	var v vault
	s := state{Items: backup.Records{}, DisableAutoUpdate: version == development}
	if dir == "" || len(key) != 32 {
		return v, s, errors.New("无法访问设备安全存储")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return v, s, err
	}
	c, err := aes.NewCipher(key)
	if err != nil {
		return v, s, err
	}
	v.dir = dir
	v.box, err = cipher.NewGCMWithRandomNonce(c)
	if err != nil {
		return v, s, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "vault"))
	if os.IsNotExist(err) {
		return v, s, nil
	}
	if err != nil {
		return v, s, err
	}
	plain, err := v.box.Open(raw[:0], nil, raw, nil)
	if err != nil {
		return v, s, errors.New("本机数据无法解锁，已保留原文件")
	}
	defer clear(plain)
	if err = json.Unmarshal(plain, &s); err != nil || s.Items == nil {
		return v, s, errors.New("本机数据损坏，已保留原文件")
	}
	// Records are replaced on edit. Reuse unchanged payloads for the sync baseline.
	for k, b := range s.Base {
		if local := s.Items[k]; bytes.Equal(b, local) {
			s.Base[k] = local
		}
	}
	return v, s, nil
}

func (v vault) save(s state) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	defer clear(b)
	f, err := os.CreateTemp(v.dir, "vault-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(v.box.Seal(b[:0], nil, b, nil))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(v.dir, "vault"))
}

func get[T any](r backup.Records, k string) T {
	var x T
	if err := json.Unmarshal(r[k], &x); err != nil {
		var zero T
		return zero
	}
	return x
}
func put(r backup.Records, k string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	r[k] = raw
}
func keys(r backup.Records, prefix string) []string {
	var out []string
	for k := range r {
		if name, ok := strings.CutPrefix(k, prefix+"/"); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

var addressPattern = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$")
var userPattern = regexp.MustCompile(`^[[:alnum:]_.][[:alnum:]_.@+\\-]*$`)

func validName(s string) bool {
	return strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "\x00\n\r")
}
func (h host) validate() error {
	if !validName(h.Name) {
		return errors.New("请输入主机名称")
	}
	if !h.mobileProtocol() {
		return errors.New("仅支持 SSH 和 SFTP")
	}
	if !addressPattern.MatchString(h.Address) && net.ParseIP(h.Address) == nil {
		return errors.New("请输入有效的主机地址")
	}
	if h.Port < 1 || h.Port > 65535 {
		return errors.New("端口范围为 1–65535")
	}
	if h.KeepAlive < 0 || h.KeepAlive > 86400 {
		return errors.New("保活间隔超出范围")
	}
	if !userPattern.MatchString(h.User) {
		return errors.New("请输入有效的用户名")
	}
	return nil
}
func (h host) login(r backup.Records) backup.Login {
	l := get[backup.Login](r, "login/"+h.Name)
	if l.Account != h.Account {
		return backup.Login{}
	}
	return l
}
func (h host) identity(r backup.Records) string {
	l := get[backup.KeyLink](r, "key-link/"+h.Name)
	if l.Account == h.Account {
		return l.Identity
	}
	return ""
}
func dropHost(r backup.Records, name string) error {
	for _, id := range keys(r, "host") {
		if id != name && get[host](r, "host/"+id).JumpHost == name {
			return fmt.Errorf("主机 %s 正在使用此 SSH 通道", id)
		}
	}

	for _, kind := range []string{"host", "login", "key-link", "tunnel-login", "tunnel-key-link"} {
		delete(r, kind+"/"+name)
	}
	return nil
}

func writeHost(r backup.Records, old string, h host, password, key string, keep bool) error {
	if e := h.validate(); e != nil {
		return e
	}
	if old != h.Name && r["host/"+h.Name] != nil {
		return errors.New("主机名称已存在")
	}
	previous := get[host](r, "host/"+old)
	login := previous.login(r)
	fields := get[backup.Records](r, "host/"+old)
	if fields == nil {
		fields = backup.Records{}
	}
	if h.Auth == "" {
		h.Auth = "auto"
	}
	put(fields, "Auth", h.Auth)
	put(fields, "KeepAlive", h.KeepAlive)
	put(fields, "InteractiveOnly", h.InteractiveOnly)
	put(fields, "UseProxy", h.UseProxy)
	if h.JumpHost != "" {
		put(fields, "JumpHost", h.JumpHost)
	} else {
		delete(fields, "JumpHost")
	}
	if h.Tunnel.Address == "" {
		delete(fields, "Tunnel")
	}
	if h.Jump == "" {
		delete(fields, "Jump")
	}
	if old != "" && (old != h.Name || h.Protocol != "SSH") {
		for _, id := range keys(r, "host") {
			k := "host/" + id
			if get[host](r, k).JumpHost != old {
				continue
			}
			if h.Protocol != "SSH" {
				return errors.New("其他主机正在使用此 SSH 通道，无法更改协议")
			}
			obj := get[backup.Records](r, k)
			put(obj, "JumpHost", h.Name)
			put(r, k, obj)
		}
	}
	if old != "" && old != h.Name {
		for _, kind := range []string{"tunnel-login/", "tunnel-key-link/"} {
			if v := r[kind+old]; v != nil {
				r[kind+h.Name] = v
			}
		}
		if e := dropHost(r, old); e != nil {
			return e
		}
	}
	// Preserve settings unknown on mobile, including desktop-only display preferences.
	put(fields, "Name", h.Name)
	put(fields, "Protocol", h.Protocol)
	put(fields, "Group", h.Group)
	put(fields, "User", h.User)
	put(fields, "Address", h.Address)
	put(fields, "Port", h.Port)
	put(r, "host/"+h.Name, fields)
	if h.Group != "" {
		put(r, "host-group/"+h.Group, h.Group)
	}
	if h.Tunnel.Address == "" {
		delete(r, "tunnel-login/"+h.Name)
		delete(r, "tunnel-key-link/"+h.Name)
	}
	delete(r, "login/"+h.Name)
	delete(r, "key-link/"+h.Name)
	if keep && previous.Account == h.Account && login.Account == h.Account && password == "" {
		put(r, "login/"+h.Name, login)
	} else if password != "" {
		put(r, "login/"+h.Name, backup.Login{Account: h.Account, Password: password})
	}
	if key != "" {
		put(r, "key-link/"+h.Name, backup.KeyLink{Account: h.Account, Identity: key})
	}
	return nil
}

func (h host) mobileProtocol() bool { return h.Protocol == "SSH" || h.Protocol == "SFTP" }

func equalRecord(a, b json.RawMessage) bool { return bytes.Equal(a, b) }

func checkItems(items backup.Records) error {
	for k, b := range items {
		kind, id, _ := strings.Cut(k, "/")
		bad := fmt.Errorf("无效的备份记录 · %s", k)
		if !validName(id) || !json.Valid(b) {
			return bad
		}
		switch kind {
		case "host":
			h := get[host](items, k)
			if h.Name != id || h.Protocol == "" {
				return bad
			}
			if h.mobileProtocol() {
				if h.User == "" {
					h.User = "user"
				}
				if h.validate() != nil {
					return bad
				}
			}
		case "host-group", "command-group":
			if get[string](items, k) != id {
				return bad
			}
		case "identity":
			x := get[backup.Identity](items, k)
			if !backup.ValidID(id) || !validName(x.Name) || len(x.Material.Private) == 0 || len(x.Material.Private) > 2<<20 {
				return bad
			}
		case "login":
			x := get[backup.Login](items, k)
			if items["host/"+id] != nil && x.Account != get[host](items, "host/"+id).Account || x.Shared != "" && !backup.ValidID(x.Shared) {
				return bad
			}
		case "key-link":
			x := get[backup.KeyLink](items, k)
			if !backup.ValidID(x.Identity) || items["host/"+id] != nil && x.Account != get[host](items, "host/"+id).Account {
				return bad
			}
		case "credential":
			x := get[backup.Credential](items, k)
			if !backup.ValidID(id) || !validName(x.Name) || x.Password == "" || x.User != "" && !userPattern.MatchString(x.User) {
				return bad
			}
		case "command":
			c := get[command](items, k)
			if c.Name != id || c.Command == "" || c.ShellScript || c.ScriptFile != "" {
				return bad
			}
		case "note":
			n := get[note](items, k)
			if n.ID != id || n.Link != "" || len(n.Body) > 1<<20 {
				return bad
			}
		}
	}
	return app.ValidateBackup(items)
}
