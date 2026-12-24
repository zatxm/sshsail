package backup

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
)

const backupMagic = "SshSail-backup-v1\n"
const MaxSize = 64 << 20

type Envelope struct {
	Format  string
	Records map[string]json.RawMessage
}

func Seal(records map[string]json.RawMessage, pass string) ([]byte, error) {
	if len([]rune(pass)) < 8 {
		return nil, errors.New("备份密码至少需要8个字符")
	}
	data, err := json.Marshal(Envelope{Format: "sshsail/1", Records: records})
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSize-128 {
		return nil, errors.New("备份超过64MiB")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pass, salt, 600000, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(c)
	if err != nil {
		return nil, err
	}
	header := append([]byte(backupMagic), salt...)
	return box.Seal(header, nil, data, header), nil
}
func Open(data []byte, pass string) (map[string]json.RawMessage, error) {
	return open(data, pass, false)
}

// OpenInPlace consumes the caller's buffer so restoring a large archive needs no plaintext copy.
func OpenInPlace(data []byte, pass string) (Records, error) {
	return open(data, pass, true)
}

func open(data []byte, pass string, inPlace bool) (Records, error) {
	start := len(backupMagic) + 16
	if len(data) < start+28 || len(data) > MaxSize || !bytes.HasPrefix(data, []byte(backupMagic)) {
		return nil, errors.New("无效的SshSail备份")
	}
	key, err := pbkdf2.Key(sha256.New, pass, data[len(backupMagic):start], 600000, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	c, _ := aes.NewCipher(key)
	box, _ := cipher.NewGCMWithRandomNonce(c)
	var dst []byte
	if inPlace {
		dst = data[start:start]
	}
	plain, err := box.Open(dst, nil, data[start:], data[:start])
	if err != nil {
		return nil, errors.New("备份密码错误或文件损坏")
	}
	defer clear(plain)
	var e Envelope
	if err = json.Unmarshal(plain, &e); err != nil || e.Format != "sshsail/1" || e.Records == nil {
		return nil, errors.New("无效的SshSail备份")
	}
	return e.Records, nil
}

func Read(r io.Reader) ([]byte, error) {
	data, e := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if len(data) > MaxSize {
		return nil, errors.New("备份超过64MiB")
	}
	return data, e
}
