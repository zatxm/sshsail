package app

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/crypto/argon2"
)

var (
	errSourcePassword   = errors.New("请输入导出密码")
	errSourceUnlock     = errors.New("密码错误或密文已损坏")
	errOptionalPassword = errors.New("可以解锁登录密码，也可以只导入连接。")
)

func openHostData(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errHostFile
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(nonce) != gcm.NonceSize() || len(ciphertext) < gcm.Overhead() {
		return nil, errHostFile
	}
	data, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errSourceUnlock
	}
	return data, nil
}

func openMottyCatalog(data []byte, password string) ([]byte, error) {
	var file struct {
		Format  string
		Version int
		KDF     struct {
			Name    string
			Time    uint32
			Memory  uint32 `json:"memory_kib"`
			Threads uint8
			Salt    []byte
		}
		Nonce, Data []byte
	}
	if json.Unmarshal(data, &file) != nil || file.Format != "motty-host-catalog-encrypted" || file.Version != 1 {
		return nil, errHostFile
	}
	// Bound file-controlled work before allocating Argon2 memory.
	k := file.KDF
	if k.Name != "argon2id" || k.Time < 1 || k.Time > 16 || k.Memory < 8 || k.Memory > 256*1024 || uint64(k.Time)*uint64(k.Memory) > 1024*1024 ||
		k.Threads < 1 || k.Threads > 16 || len(k.Salt) < 8 || len(k.Salt) > 1024 || len(file.Nonce) != 12 || len(file.Data) < 16 {
		return nil, errHostFile
	}
	if password == "" {
		return nil, errSourcePassword
	}
	key := argon2.IDKey([]byte(password), k.Salt, k.Time, k.Memory, k.Threads, 32)
	defer clear(key)
	header := fmt.Sprintf("%s/%d/%s/%d/%d/%d/", file.Format, file.Version, k.Name, k.Time, k.Memory, k.Threads)
	return openHostData(key, file.Nonce, file.Data, append([]byte(header), k.Salt...))
}

func readMottyCatalog(data []byte, password string) (HostBundle, int, error) {
	var header struct{ Format string }
	if json.Unmarshal(data, &header) != nil {
		return HostBundle{}, 0, errHostFile
	}
	protected := header.Format == "motty-host-catalog-encrypted"
	if protected {
		plain, err := openMottyCatalog(data, password)
		if err != nil {
			return HostBundle{}, 0, err
		}
		defer clear(plain)
		data = plain
	}
	var catalog struct {
		Format  string
		Version int
		Hosts   []struct {
			ID, Label, Group, Address, User, Protocol, Terminal, Credential, Authentication, Line, Flow string
			Port                                                                                        uint16
		}
		Groups      []struct{ Name string }
		Credentials []struct{ ID, User, Auth string }
		Secrets     []struct{ Name, Value string }
	}
	if json.Unmarshal(data, &catalog) != nil || catalog.Format != "motty-host-catalog" || catalog.Version < 1 || catalog.Version > 5 ||
		len(catalog.Hosts) > hostCountLimit || len(catalog.Groups) > hostCountLimit || len(catalog.Credentials) > hostCountLimit || len(catalog.Secrets) > hostCountLimit*8 {
		return HostBundle{}, 0, errHostFile
	}
	var b HostBundle
	for _, g := range catalog.Groups {
		if name := groupPath(g.Name); name != "" {
			b.Folders = append(b.Folders, name)
		}
	}
	logins := map[string]string{}
	users := map[string]string{}
	if protected {
		for _, s := range catalog.Secrets {
			logins[s.Name] = s.Value
		}
		for _, c := range catalog.Credentials {
			if c.ID != "" && (c.Auth == "" || c.Auth == "password") {
				users[c.ID] = c.User
			}
		}
	}
	var r hostReader
	for _, v := range catalog.Hosts {
		h := sourceHost{name: v.Label, group: v.Group, address: v.Address, user: v.User, protocol: v.Protocol}
		if v.Port != 0 {
			h.port = fmt.Sprint(v.Port)
		}
		if h.protocol == "serial" {
			line := strings.Fields(v.Line)
			flow, ok := map[string]string{"": "n", "none": "n", "rtscts": "h", "xonxoff": "x"}[v.Flow]
			if len(line) != 2 || len(line[1]) != 3 || !ok {
				r.skipped++
				continue
			}
			flags := line[1]
			r.serialPort(h, line[0], flags[:1], flags[2:], flags[1:2], flow)
			continue
		}
		if v.Terminal != "" && (v.Protocol == "" || v.Protocol == "ssh") {
			h.protocol = v.Terminal
		}
		if user, ok := users[v.Credential]; ok {
			if h.user == "" {
				h.user = user
			}
			if user == "" || h.user == user {
				h.password = logins["credential:"+v.Credential]
			}
		} else if v.ID != "" && !strings.Contains(v.ID, ":") && (v.Authentication == "" || v.Authentication == "password" || v.Authentication == "auto") {
			h.password = logins["host:"+v.ID+":password"]
		}
		r.hosts = append(r.hosts, h)
	}
	return r.bundle(b)
}

func (r *hostReader) unitermPasswords(doc hostObject, entries []hostObject) error {
	if r.input.skipUnlock || doc["encrypted"] != true {
		return nil
	}
	var key []byte
	for _, entry := range entries {
		value, _ := entry["password"].(string)
		if value == "" {
			continue
		}
		if r.input.password == "" {
			return errOptionalPassword
		}
		if key == nil {
			var kdf struct {
				Algo       string
				Iterations int
				Salt       []byte
			}
			params, e := json.Marshal(doc["kdf"])
			if e != nil || json.Unmarshal(params, &kdf) != nil || kdf.Algo != "pbkdf2-sha256" || kdf.Iterations < 1 || kdf.Iterations > 10_000_000 || len(kdf.Salt) == 0 || len(kdf.Salt) > 1024 {
				return errHostFile
			}
			key, e = pbkdf2.Key(sha256.New, r.input.password, kdf.Salt, kdf.Iterations, 32)
			if e != nil {
				return errHostFile
			}
			defer clear(key)
		}
		encoded, ok := strings.CutPrefix(value, "enc:v1:")
		iv, payload, found := strings.Cut(encoded, ":")
		nonce, e := base64.StdEncoding.DecodeString(iv)
		ciphertext, err := base64.StdEncoding.DecodeString(payload)
		if !ok || !found || e != nil || err != nil {
			return errHostFile
		}
		text, err := openHostData(key, nonce, ciphertext, nil)
		if err != nil {
			return err
		}
		entry["password"] = string(text)
		clear(text)
	}
	return nil
}

type tabbyAccount struct{ host, user, port string }

func (r *hostReader) tabbyConfig(doc hostObject) (hostObject, map[tabbyAccount]string, error) {
	vault := hostMap(doc["vault"])
	encrypted := doc["encrypted"] == true
	if !encrypted && (vault == nil || r.input.skipUnlock) {
		return doc, nil, nil
	}
	if vault == nil {
		return nil, nil, errHostFile
	}
	if r.input.password == "" {
		if encrypted {
			return nil, nil, errSourcePassword
		}
		return nil, nil, errOptionalPassword
	}
	salt, e := hex.DecodeString(hostField(vault, "keySalt"))
	iv, e2 := hex.DecodeString(hostField(vault, "iv"))
	buf, e3 := base64.StdEncoding.DecodeString(hostField(vault, "contents"))
	if hostField(vault, "version") != "1" || e != nil || e2 != nil || e3 != nil || len(salt) != 8 {
		return nil, nil, errHostFile
	}
	key, err := pbkdf2.Key(sha512.New, r.input.password, salt, 100000, 32)
	if err != nil {
		return nil, nil, errHostFile
	}
	defer clear(key)
	defer clear(buf)
	plain, err := openHostCBC(key, iv, buf)
	if err != nil {
		return nil, nil, err
	}
	var payload struct {
		Config  hostObject
		Secrets []hostObject
	}
	if json.Unmarshal(plain, &payload) != nil || payload.Config == nil && payload.Secrets == nil {
		return nil, nil, errSourceUnlock
	}
	if encrypted {
		doc = payload.Config
		if doc["profiles"] == nil {
			return nil, nil, errSourceUnlock
		}
	}
	logins := map[tabbyAccount]string{}
	for _, s := range payload.Secrets {
		if s["type"] != "ssh:password" {
			continue
		}
		k := hostMap(s["key"])
		login := tabbyAccount{hostField(k, "host"), hostField(k, "user"), hostField(k, "port")}
		if login.host != "" && login.user != "" && logins[login] == "" {
			logins[login], _ = s["value"].(string)
		}
	}
	return doc, logins, nil
}

func openHostCBC(key, iv, buf []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil || len(iv) != aes.BlockSize || len(buf) == 0 || len(buf)%aes.BlockSize != 0 {
		return nil, errHostFile
	}
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(buf, buf)
	padding := int(buf[len(buf)-1])
	if padding < 1 || padding > aes.BlockSize || subtle.ConstantTimeCompare(buf[len(buf)-padding:], bytes.Repeat([]byte{byte(padding)}, padding)) != 1 {
		return nil, errSourceUnlock
	}
	return buf[:len(buf)-padding], nil
}

// Companion files are only available for an explicitly selected profile folder.
func (r *hostReader) windTermLogins(entries []hostObject) error {
	read := func(name string, dest any) bool {
		path, err := hostSourceFile(r.windRoot, name)
		if err != nil {
			return false
		}
		raw, err := readNotebookFileLimit(path, r.remaining)
		if err != nil {
			return false
		}
		defer clear(raw)
		r.remaining -= len(raw)
		return json.Unmarshal(bytes.TrimPrefix(raw, []byte{239, 187, 191}), dest) == nil
	}
	linked := map[string]any{}
	var accounts []hostObject
	if slices.ContainsFunc(entries, func(v hostObject) bool { return hostField(v, "session.oneKey") != "" }) && read("terminal/onekeys.config", &accounts) {
		for _, account := range accounts {
			id := hostField(account, "uuid")
			kind := strings.ToLower(hostField(account, "type"))
			if id != "" && (kind == "" || kind == "sshonekey" || kind == "accountonekey") {
				linked[id] = account["auth"]
			}
		}
	}
	var material []byte
	for _, entry := range entries {
		id := hostField(entry, "session.oneKey")
		if id != "" {
			entry["session.autoLogin"] = linked[id]
		}
		value, _ := entry["session.autoLogin"].(string)
		value = strings.TrimSpace(value)
		if value == "" || strings.HasPrefix(value, "{") || r.input.skipUnlock {
			continue
		}
		if material == nil {
			var config hostObject
			if !read("user.config", &config) {
				return nil
			}
			app := hostMap(config["application"])
			salt := hostField(config, "application.fingerprint")
			if salt == "" {
				salt = hostField(app, "fingerprint")
			}
			flag, ok := config["application.masterPassword"]
			if !ok {
				flag = app["masterPassword"]
			}
			if salt == "" || len(salt) > 1024 || !(flag == true || flag == float64(1) || flag == "1" || flag == "true") {
				return nil
			}
			if r.input.password == "" {
				return errOptionalPassword
			}
			var err error
			material, err = pbkdf2.Key(sha3.New512, r.input.password, []byte(salt), 100000, 48)
			if err != nil {
				return errHostFile
			}
			defer clear(material)
		}
		buf, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return errHostFile
		}
		plain, err := openHostCBC(material[:32], material[32:], buf)
		var login hostObject
		valid := err == nil && json.Unmarshal(plain, &login) == nil && login != nil
		clear(buf)
		if !valid {
			return errSourceUnlock
		}
		if id != "" {
			linked[id] = login
		}
		entry["session.autoLogin"] = login
	}
	return nil
}
