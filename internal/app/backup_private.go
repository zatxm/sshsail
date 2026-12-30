package app

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"github.com/zatxm/sshsail/internal/otp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type backupIdentity = backup.Identity
type backupProviderKey struct{ Endpoint, Kind, Value string }
type backupCredential = backup.Credential
type backupAccount = backup.Account
type backupLogin = backup.Login
type backupKeyLink = backup.KeyLink

func accountOf(p Profile) backupAccount {
	return backupAccount{Protocol: p.Protocol, Address: p.Address, User: p.User, Port: p.Port}
}

func readLoginSecret(prefix, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if !safeID(id) {
		return "", errors.New("无效的凭据编号")
	}
	return credentials.Get(prefix + id)
}

func collectBackup(s Settings, l noteLibrary, device bool, opts ...backupScope) (portableRecords, error) {
	r := portable(s, l, device)
	if len(opts) == 0 {
		return r, nil
	}
	scope := opts[0]
	put := func(k string, v any) { r[k], _ = json.Marshal(v) }
	if scope.enabled("export-keys") && s.ExportKeyRef != "" {
		keys, err := s.exportKeys()
		if err != nil {
			return nil, err
		}
		put(exportKeysRecord, keys)
	}
	if scope.enabled("api-keys") {
		for _, p := range s.Providers {
			if p.KeyRef == "" || p.cli() {
				continue
			}
			if !strings.HasPrefix(p.KeyRef, "ai-") || !safeID(strings.TrimPrefix(p.KeyRef, "ai-")) {
				return nil, errors.New("无效的凭据编号")
			}
			v, e := providerKey(p)
			if e != nil {
				return nil, e
			}
			put("api-key/"+p.ID, backupProviderKey{p.Endpoint, p.Kind, v})
		}
	}
	if scope.PrivateKeys {
		keys, e := identities()
		if e != nil {
			return nil, e
		}
		for _, k := range keys {
			_, material, e := identityMaterial(k.ID)
			if e != nil {
				return nil, e
			}
			put("identity/"+k.ID, backupIdentity{Name: k.Name, Certificate: k.Certificate, Material: material})
			clear(material.Private)
			clear(material.Passphrase)
		}
		for _, p := range s.Hosts {
			if p.Identity != "" {
				put("key-link/"+p.Name, backupKeyLink{Account: accountOf(p), Identity: p.Identity})
			}
			if p.Tunnel.Identity != "" {
				put("tunnel-key-link/"+p.Name, backupKeyLink{Account: accountOf(p.Tunnel.profile()), Identity: p.Tunnel.Identity})
			}
		}
	}
	if scope.Credentials {
		for _, c := range s.Credentials {
			value, e := readLoginSecret("password-", c.Secret)
			if e != nil {
				return nil, e
			}
			put("credential/"+c.ID, backupCredential{Name: c.Name, User: c.User, Password: value})
		}
		login := func(key string, p Profile) error {
			if p.Secret == "" && p.OTPRef == "" && p.Credential == "" {
				return nil
			}
			pass, e := readLoginSecret("password-", p.Secret)
			if e != nil {
				return e
			}
			seed, e := readLoginSecret("otp-", p.OTPRef)
			if e != nil {
				return e
			}
			put(key, backupLogin{Account: accountOf(p), Password: pass, OTP: seed, Shared: p.Credential})
			return nil
		}
		for _, p := range s.Hosts {
			if err := login("login/"+p.Name, p); err != nil {
				return nil, err
			}
			if err := login("tunnel-login/"+p.Name, p.Tunnel.profile()); err != nil {
				return nil, err
			}
		}
	}
	if scope.Trust {
		if err := collectSSHTrust(r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func collectSSHTrust(r portableRecords) error {
	dir, err := dataDirectory()
	if err != nil {
		return err
	}
	b, err := readBackupFile(sshTrustPath(dir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	r[sshTrustBackupKey], err = json.Marshal(string(b))
	return err
}

// On first enablement, the two devices may each have accepted different hosts.
// Keep ambiguous address patterns and mismatched fingerprints as conflicts.
func mergeInitialSSHTrust(local, remote json.RawMessage) (json.RawMessage, bool) {
	var current, other string
	if json.Unmarshal(local, &current) != nil || json.Unmarshal(remote, &other) != nil {
		return nil, false
	}
	type hostAlgorithm struct{ host, algorithm string }
	keys := make(map[hostAlgorithm]string)
	comments := make(map[string]bool)
	var added strings.Builder
	for file, data := range []string{current, other} {
		for line := range strings.SplitSeq(data, "\n") {
			row := strings.TrimSpace(line)
			if row == "" {
				continue
			}
			if strings.HasPrefix(row, "#") {
				if file == 1 && !comments[row] {
					added.WriteString(line + "\n")
				}
				comments[row] = true
				continue
			}
			marker, names, key, _, _, err := ssh.ParseKnownHosts([]byte(row))
			if err != nil || marker != "" || len(names) != 1 || strings.ContainsAny(names[0], "*?!|") {
				return nil, false
			}
			id := hostAlgorithm{strings.ToLower(knownhosts.Normalize(names[0])), key.Type()}
			wire := string(key.Marshal())
			if previous, ok := keys[id]; ok {
				if previous != wire {
					return nil, false
				}
				continue
			}
			keys[id] = wire
			if file == 1 {
				added.WriteString(line + "\n")
			}
		}
	}
	if added.Len() == 0 {
		return local, true
	}
	if current != "" && !strings.HasSuffix(current, "\n") {
		current += "\n"
	}
	combined, err := json.Marshal(current + added.String())
	return combined, err == nil
}

func validateExtra(k string, v json.RawMessage) error {
	kind, id, _ := strings.Cut(k, "/")
	bad := errors.New("备份包含无效记录")
	switch kind {
	case "export-keys":
		var x hostExportKeys
		if k != exportKeysRecord || json.Unmarshal(v, &x) != nil || !x.valid() {
			return bad
		}
	case "api-key":
		var x backupProviderKey
		if !safeID(id) || json.Unmarshal(v, &x) != nil || x.Value == "" || (x.Kind != "OpenAI" && x.Kind != "Anthropic") {
			return bad
		}
		if _, e := endpointURL(x.Endpoint); e != nil {
			return bad
		}
	case "identity":
		var x backupIdentity
		if !safeID(id) || json.Unmarshal(v, &x) != nil || x.Name == "" || len(x.Material.Private) == 0 || len(x.Material.Private) > 2<<20 {
			return bad
		}
	case "login", "tunnel-login":
		var x backupLogin
		if json.Unmarshal(v, &x) != nil || x.Shared != "" && !safeID(x.Shared) {
			return bad
		}
		if kind == "tunnel-login" && (x.OTP != "" || x.Account.Protocol != "SSH") {
			return bad
		}
		if x.OTP != "" {
			if _, e := otp.Parse(x.OTP); e != nil {
				return bad
			}
		}
	case "credential":
		var x backupCredential
		if !safeID(id) || json.Unmarshal(v, &x) != nil || x.Name == "" || x.Password == "" || x.User != "" && !userName.MatchString(x.User) {
			return bad
		}
	case "key-link", "tunnel-key-link":
		var x backupKeyLink
		if json.Unmarshal(v, &x) != nil || !safeID(x.Identity) {
			return bad
		}
	case "trust":
		var x string
		if k != sshTrustBackupKey || json.Unmarshal(v, &x) != nil {
			return bad
		}
		for line := range strings.SplitSeq(x, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if _, _, _, _, _, e := ssh.ParseKnownHosts([]byte(line)); e != nil {
				return bad
			}
		}
	default:
		return bad
	}
	return nil
}
func stageExtra(j *restoreJournal, r, old portableRecords, opts ...backupScope) (func(), error) {
	var created []string
	var files []string
	undo := func() {
		for _, f := range files {
			_ = os.Remove(f)
		}
		for _, ref := range created {
			_ = credentials.Delete(ref)
		}
	}
	if len(opts) == 0 {
		return undo, nil
	}
	scope := opts[0]
	s := &j.Settings
	set := func(prefix, value string) (string, error) {
		if value == "" {
			return "", nil
		}
		id := rand.Text()
		ref := prefix + id
		if e := credentials.Set(ref, value); e != nil {
			return "", e
		}
		created = append(created, ref)
		return id, nil
	}
	fail := func(e error) (func(), error) { undo(); return nil, e }
	// Stage fresh secrets first; persisted settings contain only keyring references.
	if scope.PrivateKeys {
		for k, v := range r {
			if !strings.HasPrefix(k, "identity/") || bytes.Equal(v, old[k]) {
				continue
			}
			id := strings.TrimPrefix(k, "identity/")

			var x backupIdentity
			_ = json.Unmarshal(v, &x)
			if old[k] != nil {
				rec, e := readIdentity(id)
				if e != nil {
					return fail(e)
				}
				signer, e := keyidentity.Parse(x.Material.Private, x.Material.Passphrase)
				if e != nil {
					return fail(e)
				}
				pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
				if rec.Public != pub {
					return fail(errors.New("本机同编号SSH密钥内容不同"))
				}
				if e = validateCert(signer.PublicKey(), x.Certificate); e != nil {
					return fail(e)
				}
				encoded, e := credentials.Get("key-" + id)
				if e != nil {
					return fail(e)
				}
				enc, e := base64.StdEncoding.DecodeString(encoded)
				if e != nil {
					return fail(e)
				}
				box, e := keyAEAD(enc)
				clear(enc)
				if e != nil {
					return fail(e)
				}
				plain, _ := json.Marshal(x.Material)
				clear(x.Material.Private)
				clear(x.Material.Passphrase)
				rec.Encrypted = box.Seal(nil, nil, plain, []byte(id))
				clear(plain)
				rec.Name, rec.Certificate = x.Name, x.Certificate
				j.UpdatedKeys = append(j.UpdatedKeys, rec)
				continue
			}
			_, e := storeIdentityID(id, x.Name, x.Material.Private, x.Material.Passphrase, x.Certificate)
			clear(x.Material.Private)
			clear(x.Material.Passphrase)
			if e != nil {
				return fail(e)
			}
			dir, _ := identityDirectory()
			files = append(files, filepath.Join(dir, id+".json"))
			created = append(created, "key-"+id)
		}
	}
	if scope.Credentials {
		var creds []sharedCredential
		for k, v := range r {
			if !strings.HasPrefix(k, "credential/") {
				continue
			}
			id := strings.TrimPrefix(k, "credential/")
			i := slices.IndexFunc(s.Credentials, func(c sharedCredential) bool { return c.ID == id })
			if i >= 0 && bytes.Equal(v, old[k]) {
				creds = append(creds, s.Credentials[i])
				continue
			}
			var x backupCredential
			_ = json.Unmarshal(v, &x)
			ref, e := set("password-", x.Password)
			if e != nil {
				return fail(e)
			}
			creds = append(creds, sharedCredential{ID: id, Name: x.Name, User: x.User, Secret: ref})
		}
		slices.SortFunc(creds, func(a, b sharedCredential) int { return strings.Compare(a.Name, b.Name) })
		s.Credentials = creds
	}
	restoreLogin := func(p *Profile, key string) error {
		if scope.Credentials && !bytes.Equal(old[key], r[key]) {
			var x backupLogin
			if r[key] != nil {
				_ = json.Unmarshal(r[key], &x)
				if x.Account != accountOf(*p) {
					return nil
				}
			}
			if x.Shared != "" && !slices.ContainsFunc(s.Credentials, func(c sharedCredential) bool { return c.ID == x.Shared }) {
				return errors.New("找不到共享凭据")
			}
			pass, e := set("password-", x.Password)
			if e != nil {
				return e
			}
			seed, e := set("otp-", x.OTP)
			if e != nil {
				return e
			}
			p.Secret, p.OTPRef, p.Credential = pass, seed, x.Shared
		}
		return nil
	}
	restoreKey := func(p *Profile, key string) error {
		if scope.PrivateKeys {
			if v := r[key]; v != nil {
				var x backupKeyLink
				_ = json.Unmarshal(v, &x)
				if x.Account == accountOf(*p) {
					if _, e := readIdentity(x.Identity); e != nil {
						return e
					}
					p.Identity = x.Identity
					p.Key, p.KeyPassRef = "", ""
				}
			} else if old[key] != nil {
				p.Identity = ""
			}
		}
		return nil
	}
	for i := range s.Hosts {
		p := &s.Hosts[i]
		if err := restoreLogin(p, "login/"+p.Name); err != nil {
			return fail(err)
		}
		if err := restoreKey(p, "key-link/"+p.Name); err != nil {
			return fail(err)
		}
		if p.Tunnel.Address != "" {
			hop := p.Tunnel.profile()
			if err := restoreLogin(&hop, "tunnel-login/"+p.Name); err != nil {
				return fail(err)
			}
			if err := restoreKey(&hop, "tunnel-key-link/"+p.Name); err != nil {
				return fail(err)
			}
			p.Tunnel = tunnelFromProfile(hop)
		}
	}
	if scope.PrivateKeys {
		for k := range old {
			if strings.HasPrefix(k, "identity/") && r[k] == nil {
				id := strings.TrimPrefix(k, "identity/")
				if slices.ContainsFunc(s.Hosts, func(p Profile) bool { return p.Identity == id || p.Tunnel.Identity == id }) {
					return fail(errors.New("密钥已被使用，不能删除"))
				}
				j.RemovedKeys = append(j.RemovedKeys, id)
			}
		}
	}
	if scope.enabled("api-keys") {
		for i := range s.Providers {
			p := &s.Providers[i]
			k := "api-key/" + p.ID
			if bytes.Equal(r[k], old[k]) {
				continue
			}
			if r[k] == nil {
				p.KeyRef = ""
				continue
			}
			var x backupProviderKey
			_ = json.Unmarshal(r[k], &x)
			if x.Endpoint != p.Endpoint || x.Kind != p.Kind {
				continue
			}
			id, e := set("ai-", x.Value)
			if e != nil {
				return fail(e)
			}
			p.KeyRef = "ai-" + id
		}
	}
	if scope.enabled("export-keys") && !bytes.Equal(r[exportKeysRecord], old[exportKeysRecord]) {
		ref, err := set("export-", string(r[exportKeysRecord]))
		if err != nil {
			return fail(err)
		}
		s.ExportKeyRef = ref
	}
	if scope.Trust && r[sshTrustBackupKey] != nil && !bytes.Equal(old[sshTrustBackupKey], r[sshTrustBackupKey]) {
		var target, base string
		_ = json.Unmarshal(r[sshTrustBackupKey], &target)
		_ = json.Unmarshal(old[sshTrustBackupKey], &base)
		j.SSHTrust = &backupTrust{base, target}
	}
	return undo, nil
}
