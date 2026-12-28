package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
)

func hostEndpoint(p Profile) backupAccount {
	a := accountOf(p)
	if ip, err := netip.ParseAddr(a.Address); err == nil {
		a.Address = ip.Unmap().String()
	} else if a.Protocol != "串口" && a.Protocol != "ADB" {
		a.Address = strings.ToLower(strings.TrimSuffix(a.Address, "."))
	}
	return a
}

type importNames map[string]int

func (names importNames) next(base string) string {
	if names[base] == 0 {
		names[base] = 1
		return base
	}
	for {
		names[base]++
		name := base + " (" + strconv.Itoa(names[base]) + ")"
		if names[name] == 0 {
			names[name] = 1
			return name
		}
	}
}

func (b HostBundle) importInto(group string) (Settings, int, error) {
	return b.importCatalog(group, nil)
}

// The phone vault stores portable records instead of desktop keyring references.
func (b HostBundle) importCatalog(group string, vault portableRecords) (Settings, int, error) {
	var undo func()
	count := 0
	apply := func(s *Settings) error {
		if !s.hasHostGroup(group) {
			return errors.New("目录已变更，请重新选择")
		}
		if len(b.Hosts) == 0 || len(b.Hosts) > hostCountLimit {
			return errHostFile
		}
		if group == "" {
			for _, f := range b.Folders {
				if !validNoteFolder(f) || folderDepth(f) > maxFolderLevels {
					return errHostFile
				}
				s.HostGroups = append(s.HostGroups, f)
			}
		}
		names := importNames{}
		users := map[string]string{}
		credentialNames := importNames{}
		for _, c := range s.Credentials {
			users[c.ID] = c.User
			credentialNames[c.Name] = 1
		}
		endpoints := map[backupAccount]string{}
		for _, p := range s.Hosts {
			if u, ok := users[p.Credential]; ok {
				p.User = u
			}
			names[p.Name] = 1
			endpoints[hostEndpoint(p)] = p.Name
		}
		// Only stage newly referenced secrets. File IDs must never resolve to local keyring entries.
		records := portableRecords{}
		put := func(key string, v any) error {
			data, e := json.Marshal(v)
			if e != nil {
				return e
			}
			if e = validateExtra(key, data); e != nil {
				return e
			}
			records[key] = data
			return nil
		}
		var local []Identity
		keyIDs, credentialIDs := map[string]string{}, map[string]string{}
		keyNames := importNames{}
		resolve := func(p *Profile) error {
			if id := p.Identity; id != "" {
				key, ok := b.Keys[id]
				if !ok || !safeID(id) || len(key.Material.Private) > 2<<20 || strings.TrimSpace(key.Name) == "" {
					return errHostFile
				}
				if keyIDs[id] == "" {
					if len(keyIDs) == 0 {
						var err error
						if vault == nil {
							local, err = identities()
						} else {
							local = vaultIdentities(vault)
						}
						if err != nil {
							return err
						}
						for _, k := range local {
							keyNames[k.Name] = 1
						}
					}
					signer, e := keyidentity.Parse(key.Material.Private, key.Material.Passphrase)
					if e != nil || validateCert(signer.PublicKey(), key.Certificate) != nil {
						return errHostFile
					}
					pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
					for _, k := range local {
						if k.Public == pub && k.Certificate == key.Certificate {
							keyIDs[id] = k.ID
							break
						}
					}
					if keyIDs[id] == "" {
						keyIDs[id] = rand.Text()
						key.Name = keyNames.next(key.Name)
						if err := put("identity/"+keyIDs[id], key); err != nil {
							return err
						}
						local = append(local, Identity{keyIDs[id], key.Name, pub, key.Certificate})
					}
				}
				p.Identity = keyIDs[id]
			}
			if id := p.Credential; id != "" {
				c, ok := b.Credentials[id]
				if !ok || !safeID(id) || c.User != p.User || !sharedAllowed(p.Protocol, p.authMethod()) {
					return errHostFile
				}
				if credentialIDs[id] == "" {
					for _, x := range s.Credentials {
						if x.Name == c.Name && x.User == c.User && safeID(x.Secret) {
							if value, e := credentials.Get("password-" + x.Secret); e == nil && value == c.Password {
								credentialIDs[id] = x.ID
								break
							}
						}
					}
					if credentialIDs[id] == "" {
						credentialIDs[id] = rand.Text()
						c.Name = credentialNames.next(c.Name)
						if err := put("credential/"+credentialIDs[id], c); err != nil {
							return err
						}
					}
				}
				p.Credential = credentialIDs[id]
			}
			return nil
		}
		var incoming restoreJournal
		renamed := map[string]string{}
		for _, h := range b.Hosts {
			p := h.Profile
			if group != "" {
				p.Group = group
			}
			if p.validateStored() != nil || !validNoteFolder(p.Group) || folderDepth(p.Group) > maxFolderLevels ||
				p.KeyPassRef != "" || p.Tunnel.KeyPassRef != "" || p.Secret != "" || p.OTPRef != "" || p.Key != "" || p.Tunnel.Secret != "" || p.Tunnel.Key != "" ||
				p.Credential != "" && h.Password != "" || p.Tunnel.Credential != "" && h.TunnelPassword != "" ||
				p.Tunnel.Address == "" && h.TunnelPassword != "" {
				return errHostFile
			}
			endpoint := hostEndpoint(p)
			if found := endpoints[endpoint]; found != "" {
				if renamed[p.Name] == "" {
					renamed[p.Name] = found
				}
				continue
			}
			original := p.Name
			p.Name = names.next(p.Name)
			if renamed[original] == "" {
				renamed[original] = p.Name
			}
			endpoints[endpoint] = p.Name
			if err := resolve(&p); err != nil {
				return err
			}
			if h.Password != "" || h.OTP != "" {
				if err := put("login/"+p.Name, backupLogin{Account: accountOf(p), Password: h.Password, OTP: h.OTP}); err != nil {
					return err
				}
			}
			if p.Tunnel.Address != "" {
				hop := p.Tunnel.profile()
				if err := resolve(&hop); err != nil {
					return err
				}
				p.Tunnel = tunnelFromProfile(hop)
				if h.TunnelPassword != "" {
					if err := put("tunnel-login/"+p.Name, backupLogin{Account: accountOf(hop), Password: h.TunnelPassword}); err != nil {
						return err
					}
				}
			}
			incoming.Settings.Hosts = append(incoming.Settings.Hosts, p)
		}
		hosts := incoming.Settings.Hosts
		for i, p := range hosts {
			if p.JumpHost != "" {
				if next, ok := renamed[p.JumpHost]; ok {
					hosts[i].JumpHost = next
				}
			}
		}
		if vault != nil {
			count = len(hosts)
			return storeImportedHosts(vault, s.HostGroups, hosts, records)
		}
		// The backup writer stages only this batch, never replacing unrelated local records.
		incoming.Settings.Hosts = slices.Clone(hosts)
		var e error
		undo, e = stageExtra(&incoming, records, nil, backupScope{PrivateKeys: true, Credentials: true})
		if e != nil {
			return e
		}
		for i, p := range hosts {
			// A login can have an OTP in addition to a shared credential.
			if p.Credential != "" {
				incoming.Settings.Hosts[i].Credential = p.Credential
			}
		}
		s.Credentials = append(s.Credentials, incoming.Settings.Credentials...)
		s.Hosts = append(s.Hosts, incoming.Settings.Hosts...)
		s.normalizeHostGroups()
		count = len(hosts)
		return nil
	}
	if vault != nil {
		s := vaultCatalog(vault)
		err := apply(&s)
		return s, count, err
	}
	cfg, err := updateSettings(apply)
	if err != nil {
		if undo != nil {
			undo()
		}
		return Settings{}, 0, err
	}
	return cfg, count, nil
}
