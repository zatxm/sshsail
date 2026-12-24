package app

import (
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
)

type HostKeys = hostExportKeys

const HostFileLimit = hostFileLimit

func NewHostKeys() HostKeys    { return generateHostKeys() }
func (k HostKeys) Valid() bool { return k.valid() }
func HostFileTypes() []string {
	return slices.DeleteFunc(slices.Clone(hostImportTypes), func(x string) bool { return x == xshellFolder })
}

func ReadHostDocument(kind, name string, data []byte, keys HostKeys, password string, skip bool) (HostBundle, int, error) {
	if !slices.Contains(HostFileTypes(), kind) || len(data) > hostFileLimit {
		return HostBundle{}, 0, errHostFile
	}
	if kind == "SshSail" {
		b, e := decodeHosts(data, keys)
		return b, 0, e
	}
	r := hostReader{kind: kind, input: hostSourceInput{password: password, skipUnlock: skip}, groups: map[string]sourceFolder{}, members: map[string]string{}, remaining: hostFileLimit}
	return r.readFile(filepath.Base(name), data)
}
func (b HostBundle) ImportRecords(r backup.Records, group, kind string, savePasswords bool) (int, error) {
	if r == nil {
		return 0, errHostFile
	}
	_, count, err := b.selectedLogins(kind, savePasswords).importCatalog(group, r)
	return count, err
}
func vaultCatalog(r portableRecords) Settings {
	var s Settings
	for k, v := range r {
		kind, id, _ := strings.Cut(k, "/")
		switch kind {
		case "host":
			var p Profile
			if json.Unmarshal(v, &p) == nil && p.Name == id {
				s.Hosts = append(s.Hosts, p)
			}
		case "host-group":
			s.HostGroups = append(s.HostGroups, id)
		case "credential":
			var c backupCredential
			if json.Unmarshal(v, &c) == nil {
				s.Credentials = append(s.Credentials, sharedCredential{ID: id, Name: c.Name, User: c.User})
			}
		}
	}
	s.normalizeHostGroups()
	return s
}
func vaultIdentities(r portableRecords) []Identity {
	var out []Identity
	for k, v := range r {
		id, ok := strings.CutPrefix(k, "identity/")
		if !ok {
			continue
		}
		var x backupIdentity
		if json.Unmarshal(v, &x) != nil {
			continue
		}
		signer, err := keyidentity.Parse(x.Material.Private, x.Material.Passphrase)
		if err == nil {
			out = append(out, Identity{id, x.Name, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), x.Certificate})
		}
	}
	return out
}
func storeImportedHosts(r portableRecords, folders []string, hosts []Profile, records portableRecords) error {
	put := func(k string, v any) { records[k], _ = json.Marshal(v) }
	link := func(p Profile, prefix, name string) {
		if p.Credential != "" {
			var login backupLogin
			k := prefix + "login/" + name
			if records[k] != nil {
				_ = json.Unmarshal(records[k], &login)
			}
			login.Account, login.Shared = accountOf(p), p.Credential
			put(k, login)
		}
		if p.Identity != "" {
			put(prefix+"key-link/"+name, backupKeyLink{Account: accountOf(p), Identity: p.Identity})
		}
	}
	for _, p := range hosts {
		link(p, "", p.Name)
		if p.Tunnel.Address != "" {
			link(p.Tunnel.profile(), "tunnel-", p.Name)
		}
	}
	s := Settings{Hosts: hosts, HostGroups: folders}
	s.normalizeHostGroups()
	for k, v := range portable(s, noteLibrary{}, false) {
		if backupCategory(k) == "hosts" {
			records[k] = v
		}
	}
	maps.Copy(r, records)
	return nil
}

func ChangeHostFolder(r backup.Records, old, parent, leaf string, remove bool) error {
	var dest string
	if !remove {
		var e error
		dest, e = childGroup(parent, leaf)
		if e != nil {
			return e
		}
	}
	s := vaultCatalog(r)
	if err := s.changeHostGroup(&noteLibrary{}, old, dest, remove); err != nil {
		return err
	}
	for key := range r {
		if strings.HasPrefix(key, "host-group/") {
			delete(r, key)
		}
	}
	for _, f := range s.HostGroups {
		r["host-group/"+f], _ = json.Marshal(f)
	}
	for _, p := range s.Hosts {
		k := "host/" + p.Name
		var fields portableRecords
		if json.Unmarshal(r[k], &fields) != nil || fields == nil {
			return errHostFile
		}
		var oldGroup string
		if json.Unmarshal(fields["Group"], &oldGroup) == nil && oldGroup == p.Group {
			continue
		}
		fields["Group"], _ = json.Marshal(p.Group)
		r[k], _ = json.Marshal(fields)
	}
	return nil
}
func ExportHostRecords(r backup.Records, group, name string, keys *HostKeys) ([]byte, error) {
	s := vaultCatalog(r)
	slices.SortFunc(s.Hosts, func(a, b Profile) int { return strings.Compare(a.Name, b.Name) })
	b := s.selectHosts(group, name)
	if len(b.Hosts) == 0 || len(b.Hosts) > hostCountLimit {
		return nil, errNoHosts
	}
	if keys == nil {
		return s.encodeHosts(b, nil, nil)
	}
	b.Keys = map[string]backupIdentity{}
	b.Credentials = map[string]backupCredential{}
	link := func(p *Profile, prefix, name string, password, seed *string) error {
		p.Secret, p.Identity, p.Credential, p.Key, p.OTPRef = "", "", "", "", ""
		var login backupLogin
		if json.Unmarshal(r[prefix+"login/"+name], &login) == nil && login.Account == accountOf(*p) {
			*password = login.Password
			if seed != nil {
				*seed = login.OTP
			}
			if id := login.Shared; id != "" {
				var c backupCredential
				if json.Unmarshal(r["credential/"+id], &c) != nil || c.Password == "" || c.User != "" && c.User != p.User {
					return errors.New("找不到主机关联的登录凭据")
				}
				if c.User == "" && p.User != "" {
					// A portable shared login has one fixed username.
					*password = c.Password
				} else {
					b.Credentials[id] = c
					p.Credential = id
				}
			}
		}
		var key backupKeyLink
		if json.Unmarshal(r[prefix+"key-link/"+name], &key) == nil && key.Account == accountOf(*p) {
			var x backupIdentity
			if json.Unmarshal(r["identity/"+key.Identity], &x) != nil || len(x.Material.Private) == 0 {
				return errors.New("找不到主机关联的私钥")
			}
			b.Keys[key.Identity] = x
			p.Identity = key.Identity
		}
		return nil
	}
	for i := range b.Hosts {
		h := &b.Hosts[i]
		if e := link(&h.Profile, "", h.Name, &h.Password, &h.OTP); e != nil {
			return nil, e
		}
		if h.Tunnel.Address != "" {
			hop := h.Tunnel.profile()
			if e := link(&hop, "tunnel-", h.Name, &h.TunnelPassword, nil); e != nil {
				return nil, e
			}
			h.Tunnel = tunnelFromProfile(hop)
		}
	}
	return b.encode(keys)
}
