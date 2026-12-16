package toolbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	TextLimit    = 256 << 10
	cipherPrefix = "sshsail:v1:"
	saltSize     = 16
	nonceSize    = 12
	authTagSize  = 16
	overhead     = saltSize + nonceSize + authTagSize
)

const (
	AES256GCM        = "aes-256-gcm"
	ChaCha20Poly1305 = "chacha20-poly1305"
)

func Crypt(algorithm, input, password string, decrypt bool) (string, error) {
	if utf8.RuneCountInString(password) < 8 || len(password) > 1024 {
		return "", errors.New("密码须至少8个字符，最多1024字节")
	}
	if !decrypt && len(input) > TextLimit || decrypt && len(input) > base64.RawStdEncoding.EncodedLen(TextLimit+overhead)+64 {
		return "", errors.New("输入内容过长")
	}
	var salt [saltSize]byte
	var data []byte
	if decrypt {
		encoded, prefixed := strings.CutPrefix(strings.TrimSpace(input), cipherPrefix)
		var body string
		var ok bool
		algorithm, body, ok = strings.Cut(encoded, ":")
		var err error
		data, err = base64.RawStdEncoding.DecodeString(body)
		if !prefixed || !ok || err != nil || len(data) < overhead || len(data) > TextLimit+overhead {
			return "", errors.New("密文格式无效")
		}
		copy(salt[:], data[:len(salt)])
		data = data[len(salt):]
	} else {
		rand.Read(salt[:])
	}
	if algorithm != AES256GCM && algorithm != ChaCha20Poly1305 {
		return "", errors.New("密文格式无效")
	}
	key, err := pbkdf2.Key(sha256.New, password, salt[:], 600000, 32)
	if err != nil {
		return "", err
	}
	defer clear(key)
	var box cipher.AEAD
	if algorithm == AES256GCM {
		block, _ := aes.NewCipher(key)
		box, err = cipher.NewGCM(block)
	} else {
		box, err = chacha20poly1305.New(key)
	}
	if err != nil {
		return "", err
	}
	label := cipherPrefix + algorithm + ":"
	if decrypt {
		nonceSize := box.NonceSize()
		plain, err := box.Open(nil, data[:nonceSize], data[nonceSize:], []byte(label))
		if err != nil {
			return "", errors.New("密码错误或密文已损坏")
		}
		defer clear(plain)
		if !utf8.Valid(plain) {
			return "", errors.New("结果不是有效的UTF-8文本")
		}
		return string(plain), nil
	}
	var header [saltSize + nonceSize]byte
	copy(header[:], salt[:])
	nonce := header[len(salt):]
	rand.Read(nonce)
	sealed := box.Seal(header[:], nonce, []byte(input), []byte(label))
	return label + base64.RawStdEncoding.EncodeToString(sealed), nil
}

const (
	navicatKey = "libcckeylibcckey"
	navicatIV  = "libcciv libcciv " // The trailing space is part of the 16-byte IV.
)

func NavicatDecrypt(input string) (string, error) {
	plain, err := decryptCBC(input, navicatKey, navicatIV)
	if err != nil {
		return "", errors.New("Navicat密文无效或格式不受支持")
	}
	return plain, nil
}

func decryptCBC(input, key, iv string) (string, error) {
	if len(iv) != aes.BlockSize {
		return "", errors.New("IV必须正好为16字节")
	}
	rawKey := []byte(key)
	defer clear(rawKey)
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return "", errors.New("AES密钥须为16、24或32字节")
	}
	input = strings.TrimSpace(input)
	if len(input) > hex.EncodedLen(TextLimit+aes.BlockSize) {
		return "", errors.New("输入内容过长")
	}
	if len(input) == 0 || len(input)%hex.EncodedLen(aes.BlockSize) != 0 {
		return "", errors.New("密文格式无效")
	}
	data, err := hex.DecodeString(input)
	if err != nil {
		return "", errors.New("密文格式无效")
	}
	defer clear(data)
	plain, err := openCBC(block, []byte(iv), data)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(plain) {
		return "", errors.New("结果不是有效的UTF-8文本")
	}
	return string(plain), nil
}

func openCBC(block cipher.Block, iv, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("密文格式无效")
	}
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(data, data)
	pad := int(data[len(data)-1])
	valid := subtle.ConstantTimeLessOrEq(1, pad) & subtle.ConstantTimeLessOrEq(pad, aes.BlockSize)
	for i := 1; i <= aes.BlockSize; i++ {
		required := subtle.ConstantTimeLessOrEq(i, pad)
		equal := subtle.ConstantTimeByteEq(data[len(data)-i], byte(pad))
		valid &= 1 ^ (required & (1 ^ equal))
	}
	if valid != 1 {
		return nil, errors.New("解密失败，请检查密钥、IV和密文")
	}
	return data[:len(data)-pad], nil
}

var opensslCiphers = [...]struct {
	name     string
	keyBytes int
	ctr      bool
}{
	{"aes-128-cbc", 16, false},
	{"aes-192-cbc", 24, false},
	{"aes-256-cbc", 32, false},
	{"aes-128-ctr", 16, true},
	{"aes-192-ctr", 24, true},
	{"aes-256-ctr", 32, true},
}

func OpenSSLAlgorithms() []string {
	names := make([]string, len(opensslCiphers))
	for i, cipher := range opensslCiphers {
		names[i] = cipher.name
	}
	return names
}

func OpenSSLCrypt(algorithm int, asHex bool, input, key, iv string, decrypt bool) (string, error) {
	method := opensslCiphers[algorithm]
	// PHP's default OpenSSL options use bytes directly, padding or truncating them to fit.
	var fixedKey [32]byte
	var fixedIV [aes.BlockSize]byte
	copy(fixedKey[:method.keyBytes], key)
	copy(fixedIV[:], iv)
	block, err := aes.NewCipher(fixedKey[:method.keyBytes])
	clear(fixedKey[:])
	if err != nil {
		return "", err
	}

	if decrypt {
		maxCipherBytes := TextLimit
		if !method.ctr {
			maxCipherBytes += aes.BlockSize
		}
		input = strings.TrimSpace(input)
		var data []byte
		if asHex {
			if len(input) > hex.EncodedLen(maxCipherBytes) {
				return "", errors.New("输入内容过长")
			}
			data, err = hex.DecodeString(input)
		} else {
			if len(input) > base64.StdEncoding.EncodedLen(maxCipherBytes) {
				return "", errors.New("输入内容过长")
			}
			data, err = base64.StdEncoding.DecodeString(input)
		}
		defer clear(data)
		if err != nil {
			return "", errors.New("密文格式无效")
		}
		if len(data) > maxCipherBytes {
			return "", errors.New("输入内容过长")
		}
		plain := data
		if method.ctr {
			cipher.NewCTR(block, fixedIV[:]).XORKeyStream(data, data)
		} else {
			plain, err = openCBC(block, fixedIV[:], data)
			if err != nil {
				return "", err
			}
		}
		if len(plain) > TextLimit {
			return "", errors.New("输入内容过长")
		}
		if !utf8.Valid(plain) {
			return "", errors.New("结果不是有效的UTF-8文本")
		}
		return string(plain), nil
	}

	if len(input) > TextLimit {
		return "", errors.New("输入内容过长")
	}
	pad := 0
	if !method.ctr {
		pad = aes.BlockSize - len(input)%aes.BlockSize
	}
	data := make([]byte, len(input)+pad)
	copy(data, input)
	for i := len(input); i < len(data); i++ {
		data[i] = byte(pad)
	}
	if method.ctr {
		cipher.NewCTR(block, fixedIV[:]).XORKeyStream(data, data)
	} else {
		cipher.NewCBCEncrypter(block, fixedIV[:]).CryptBlocks(data, data)
	}
	if asHex {
		return hex.EncodeToString(data), nil
	}
	return base64.StdEncoding.EncodeToString(data), nil
}
