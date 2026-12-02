package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const credentialsService = "io.github.zatxm.SshSail"

type Identity struct{ ID, Name, Public, Certificate string }
type identitySecret struct{ Private, Passphrase []byte }
type identityRecord struct {
	Identity
	Encrypted []byte
}

func identityDirectory() (string, error) {
	p, err := settingsPath()
	return filepath.Join(filepath.Dir(p), "keys"), err
}
func identities() ([]Identity, error) {
	dir, err := identityDirectory()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []Identity
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		k, err := readIdentity(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			return nil, err
		}
		keys = append(keys, k.Identity)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Name < keys[j].Name })
	return keys, nil
}
func readIdentity(id string) (identityRecord, error) {
	var r identityRecord
	if !safeID(id) {
		return r, errors.New("无效的密钥编号")
	}
	dir, err := identityDirectory()
	if err != nil {
		return r, err
	}
	b, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(b, &r)
	if err == nil && r.ID != id {
		err = errors.New("密钥编号不匹配")
	}
	return r, err
}
func safeID(id string) bool {
	return len(id) >= 26 && len(id) <= 64 && strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}
func saveRecord(r identityRecord) error {
	dir, err := identityDirectory()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, r.ID+".json"))
}
func keyAEAD(key []byte) (cipher.AEAD, error) {
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(c)
}
func validateCert(pub ssh.PublicKey, cert string) error {
	if cert == "" {
		return nil
	}
	k, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(cert))
	if err == nil && len(bytes.TrimSpace(rest)) == 0 {
		c, ok := k.(*ssh.Certificate)
		if ok && c.CertType == ssh.UserCert && bytes.Equal(c.Key.Marshal(), pub.Marshal()) {
			return nil
		}
	}
	return errors.New("请选择与私钥配对的OpenSSH用户证书")
}
func storeIdentity(name string, private, pass []byte, cert string) (Identity, error) {
	return storeIdentityID(rand.Text(), name, private, pass, cert)
}
func storeIdentityID(id, name string, private, pass []byte, cert string) (Identity, error) {
	var empty Identity
	if !safeID(id) {
		return empty, errors.New("无效的密钥编号")
	}
	if _, e := readIdentity(id); e == nil {
		return empty, errors.New("密钥编号已存在")
	} else if !os.IsNotExist(e) {
		return empty, e
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return empty, errors.New("请输入密钥名称")
	}
	if len(pass) == 0 {
		pass = nil
	}
	signer, err := keyidentity.Parse(private, pass)
	if err != nil {
		return empty, fmt.Errorf("解析私钥：%w", err)
	}
	if err = validateCert(signer.PublicKey(), cert); err != nil {
		return empty, err
	}
	r := identityRecord{Identity: Identity{id, name, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), cert}}
	key := make([]byte, 32)
	rand.Read(key)
	defer clear(key)
	aead, err := keyAEAD(key)
	if err != nil {
		return empty, err
	}
	plain, err := json.Marshal(identitySecret{private, pass})
	if err != nil {
		return empty, err
	}
	defer clear(plain)
	r.Encrypted = aead.Seal(nil, nil, plain, []byte(id))
	if err = keyring.Set(credentialsService, "key-"+id, base64.StdEncoding.EncodeToString(key)); err != nil {
		return empty, fmt.Errorf("无法保存在系统密钥库：%w", err)
	}
	if err = saveRecord(r); err != nil {
		_ = keyring.Delete(credentialsService, "key-"+id)
		return empty, err
	}
	return r.Identity, nil
}
func identityMaterial(id string) (Identity, identitySecret, error) {
	r, err := readIdentity(id)
	if err != nil {
		return r.Identity, identitySecret{}, err
	}
	encoded, err := keyring.Get(credentialsService, "key-"+id)
	if err != nil {
		return r.Identity, identitySecret{}, err
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return r.Identity, identitySecret{}, err
	}
	defer clear(key)
	aead, err := keyAEAD(key)
	if err != nil {
		return r.Identity, identitySecret{}, err
	}
	plain, err := aead.Open(nil, nil, r.Encrypted, []byte(id))
	if err != nil {
		return r.Identity, identitySecret{}, err
	}
	defer clear(plain)
	var secret identitySecret
	err = json.Unmarshal(plain, &secret)
	if err != nil {
		return r.Identity, identitySecret{}, err
	}
	return r.Identity, secret, nil
}
func unlockIdentity(id string) (Identity, ssh.Signer, error) {
	meta, secret, err := identityMaterial(id)
	if err != nil {
		return meta, nil, err
	}
	defer clear(secret.Private)
	defer clear(secret.Passphrase)
	signer, err := keyidentity.Parse(secret.Private, secret.Passphrase)
	if err != nil {
		return meta, nil, err
	}
	if strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != meta.Public {
		return meta, nil, errors.New("密钥指纹不匹配")
	}
	return meta, signer, validateCert(signer.PublicKey(), meta.Certificate)
}
