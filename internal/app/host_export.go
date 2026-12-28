package app

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zatxm/sshsail/internal/keyidentity"
)

const (
	exportKeysRecord = "export-keys/hosts"
	hostFileFormat   = "sshsail-hosts/v1"
	hostCipher       = "AES-256-GCM"
	hostFileLimit    = 32 << 20
	hostCountLimit   = 10000
)

var (
	errHostKeys = errors.New("密钥不匹配或文件损坏，请输入导出时的三项密钥")
	errHostFile = errors.New("主机文件无效或格式不受支持")
	errNoHosts  = errors.New("没有可导入的主机")
)

type hostExportKeys struct{ Key, Secret, DataKey string }

func generateHostKeys() hostExportKeys {
	var raw [32]byte
	rand.Read(raw[:])
	return hostExportKeys{rand.Text(), rand.Text(), base64.RawURLEncoding.EncodeToString(raw[:])}
}
func (k hostExportKeys) valid() bool {
	for _, v := range []string{k.Key, k.Secret, k.DataKey} {
		if strings.TrimSpace(v) == "" || len(v) > 256 || strings.ContainsAny(v, "\x00\r\n") {
			return false
		}
	}
	return true
}
func (s Settings) exportKeys() (hostExportKeys, error) {
	var k hostExportKeys
	if !safeID(s.ExportKeyRef) {
		return k, errors.New("请先在安全设置中配置主机导出密钥")
	}
	v, err := credentials.Get("export-" + s.ExportKeyRef)
	if err != nil || json.Unmarshal([]byte(v), &k) != nil || !k.valid() {
		return k, errors.New("无法读取已保存的凭据")
	}
	return k, nil
}
func releaseExportKeys(old, next string) {
	if safeID(old) && old != next {
		_ = credentials.Delete("export-" + old)
	}
}
func saveExportKeys(old string, k hostExportKeys) (Settings, error) {
	if !k.valid() {
		return Settings{}, errors.New("请填写全部三项密钥，每项最多256字节")
	}
	id := rand.Text()
	b, _ := json.Marshal(k)
	if err := credentials.Set("export-"+id, string(b)); err != nil {
		return Settings{}, errors.New("无法保存凭据")
	}
	next, err := updateSettings(func(s *Settings) error {
		if s.ExportKeyRef != old {
			return errors.New("本机数据已更改，请重试")
		}
		s.ExportKeyRef = id
		return nil
	})
	if err != nil {
		releaseExportKeys(id, "")
	} else {
		releaseExportKeys(old, id)
	}
	return next, err
}
func (k hostExportKeys) box(salt []byte) (cipher.AEAD, error) {
	if !k.valid() {
		return nil, errHostKeys
	}
	// Encode the three fields separately so shifting a boundary changes the derived key.
	material, _ := json.Marshal([]string{hostFileFormat, k.Key, k.Secret, k.DataKey})
	defer clear(material)
	key, err := passwordKey(string(material), salt)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	return keyAEAD(key)
}

type hostTransfer struct {
	Profile
	Password       string `json:"password,omitempty"`
	OTP            string `json:"otp,omitempty"`
	TunnelPassword string `json:"tunnelPassword,omitempty"`
}
type HostBundle struct {
	Hosts       []hostTransfer              `json:"hosts"`
	Folders     []string                    `json:"folders"`
	Keys        map[string]backupIdentity   `json:"keys"`
	Credentials map[string]backupCredential `json:"credentials,omitempty"`
}
type hostDocument struct {
	Format  string `json:"format"`
	Salt    []byte `json:"salt,omitempty"`
	Payload []byte `json:"payload,omitempty"`
	*HostBundle
}

func (s Settings) selectHosts(group, name string) HostBundle {
	b := HostBundle{Folders: []string{}}
	for _, p := range s.Hosts {
		if (name == "" || p.Name == name) && (group == "" || noteInFolder(p.Group, group)) {
			b.Hosts = append(b.Hosts, hostTransfer{Profile: p})
			if name != "" {
				if p.Group != "" {
					b.Folders = append(b.Folders, p.Group)
				}
				return b
			}
		}
	}
	if name == "" {
		for _, f := range s.HostGroups {
			if group == "" || noteInFolder(f, group) {
				b.Folders = append(b.Folders, f)
			}
		}
	}
	return b
}

func (s Settings) encodeHosts(b HostBundle, k *hostExportKeys, ask func(string) (string, error)) ([]byte, error) {
	if len(b.Hosts) == 0 || len(b.Hosts) > hostCountLimit {
		return nil, errHostFile
	}
	b.Hosts = slices.Clone(b.Hosts)
	b.Keys = map[string]backupIdentity{}
	b.Credentials = map[string]backupCredential{}
	defer func() {
		for _, key := range b.Keys {
			clear(key.Material.Private)
			clear(key.Material.Passphrase)
		}
	}()
	files := map[string]string{}
	size := 0
	login := func(p *Profile, pass, seed *string) error {
		if p.Credential != "" {
			c, err := s.credentialProfile(*p)
			if err != nil {
				return err
			}
			p.User = c.User
			if sshAuthProtocol(p.Protocol) && p.Auth == "" {
				p.Auth = "auto"
			}
			if k != nil {
				if _, ok := b.Credentials[p.Credential]; !ok {
					v, err := readLoginSecret("password-", c.Secret)
					if err != nil {
						return err
					}
					i := slices.IndexFunc(s.Credentials, func(x sharedCredential) bool { return x.ID == p.Credential })
					b.Credentials[p.Credential] = backupCredential{Name: s.Credentials[i].Name, User: c.User, Password: v}
				}
			}
			p.Secret = ""
		}
		if sshAuthProtocol(p.Protocol) {
			p.Auth = p.authMethod()
		}
		keyPassRef := p.KeyPassRef
		p.KeyPassRef = ""
		if k == nil {
			p.Credential, p.Secret, p.OTPRef, p.Key, p.Identity, p.LoginCommand, p.Tags = "", "", "", "", "", "", ""
			if p.Auth == "key" {
				p.Auth = "auto"
			}
			return nil
		}
		var err error
		if *pass, err = readLoginSecret("password-", p.Secret); err != nil {
			return err
		}
		if seed != nil {
			if *seed, err = readLoginSecret("otp-", p.OTPRef); err != nil {
				return err
			}
		}
		p.Secret, p.OTPRef = "", ""
		if p.Key != "" {
			id := files[p.Key]
			if id == "" {
				data, e := keyidentity.ReadFile(p.Key)
				if e != nil {
					return e
				}
				info, e := keyidentity.InspectData(p.Key, data)
				if e != nil {
					return e
				}
				var phrase string
				if info.Encrypted {
					if keyPassRef != "" {
						phrase, e = readLoginSecret("keypass-", keyPassRef)
					} else if ask != nil {
						phrase, e = ask(filepath.Base(p.Key))
					} else {
						return errors.New("需要私钥口令")
					}
					if e != nil {
						return e
					}
				}
				if _, e = keyidentity.Parse(data, []byte(phrase)); e != nil {
					return errors.New("无法解锁私钥")
				}
				id = rand.Text()
				size += len(data)
				files[p.Key] = id
				b.Keys[id] = backupIdentity{Name: filepath.Base(p.Key), Material: identitySecret{Private: data, Passphrase: []byte(phrase)}}
			}
			p.Identity, p.Key = id, ""
		}
		if id := p.Identity; id != "" {
			if _, ok := b.Keys[id]; !ok {
				key, material, e := identityMaterial(id)
				if e != nil {
					return e
				}
				size += len(material.Private) + len(material.Passphrase)
				b.Keys[id] = backupIdentity{Name: key.Name, Certificate: key.Certificate, Material: material}
			}
		}
		return nil
	}
	for i, row := range b.Hosts {
		h := hostTransfer{Profile: row.Profile}
		if err := login(&h.Profile, &h.Password, &h.OTP); err != nil {
			return nil, err
		}
		if h.Tunnel.Address != "" {
			hop := h.Tunnel.profile()
			if err := login(&hop, &h.TunnelPassword, nil); err != nil {
				return nil, err
			}
			h.Tunnel = tunnelFromProfile(hop)
		} else {
			h.Tunnel = sshTunnel{}
		}
		size += len(h.Password) + len(h.OTP) + len(h.TunnelPassword)
		if size > hostFileLimit {
			return nil, errors.New("配置文件过大")
		}
		b.Hosts[i] = h
	}
	return b.encode(k)
}

func (b HostBundle) encode(k *hostExportKeys) ([]byte, error) {
	doc := hostDocument{Format: hostFileFormat, HostBundle: &b}
	if k != nil {
		doc.Salt = make([]byte, 16)
		rand.Read(doc.Salt)
		box, err := k.box(doc.Salt)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		defer clear(data)
		doc.HostBundle = nil
		doc.Payload = box.Seal(nil, nil, data, []byte(hostFileFormat+":"+hostCipher))
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if len(out) > hostFileLimit {
		return nil, errors.New("配置文件过大")
	}
	return out, err
}

func decodeHosts(data []byte, k hostExportKeys) (HostBundle, error) {
	var doc struct {
		hostDocument
		Cipher string `json:"cipher"` // Only older exports include this field.
	}
	if len(data) > hostFileLimit || json.Unmarshal(data, &doc) != nil || doc.Format != hostFileFormat {
		return HostBundle{}, errHostFile
	}
	encrypted := doc.Payload != nil || doc.Salt != nil || doc.Cipher != ""
	if encrypted {
		if (doc.Cipher != "" && doc.Cipher != hostCipher) || len(doc.Salt) != 16 || len(doc.Payload) < 28 || doc.HostBundle != nil {
			return HostBundle{}, errHostFile
		}
		box, err := k.box(doc.Salt)
		if err != nil {
			return HostBundle{}, err
		}
		plain, err := box.Open(nil, nil, doc.Payload, []byte(hostFileFormat+":"+hostCipher))
		if err != nil {
			return HostBundle{}, errHostKeys
		}
		defer clear(plain)
		if json.Unmarshal(plain, &doc.HostBundle) != nil {
			return HostBundle{}, errHostFile
		}
	}
	if doc.HostBundle == nil || len(doc.Hosts) == 0 || len(doc.Hosts) > hostCountLimit {
		return HostBundle{}, errHostFile
	}
	if !encrypted {
		if len(doc.Keys)+len(doc.Credentials) > 0 {
			return HostBundle{}, errHostFile
		}
		for _, h := range doc.Hosts {
			if h.Identity != "" || h.Credential != "" || h.Tunnel.Identity != "" || h.Tunnel.Credential != "" || h.LoginCommand != "" || h.Password != "" || h.TunnelPassword != "" || h.OTP != "" {
				return HostBundle{}, errHostFile
			}
		}
	}
	return *doc.HostBundle, nil
}
