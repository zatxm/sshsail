package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/chacha20poly1305"
)

func parseToolboxTime(input string, unit int) (time.Time, error) {
	input = strings.TrimSpace(input)
	if unit != 2 {
		n, err := strconv.ParseInt(input, 10, 64)
		if err != nil {
			return time.Time{}, errors.New("请输入整数时间戳")
		}
		if unit == 0 {
			return time.Unix(n, 0), nil
		}
		return time.UnixMilli(n), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.DateTime, "2006-01-02T15:04:05", time.DateOnly} {
		if value, err := time.ParseInLocation(layout, input, time.Local); err == nil {
			return value, nil
		}
	}
	return time.Time{}, errors.New("请输入有效的日期时间")
}

func toolboxCodec(kind int, input string, decode bool) (string, error) {
	var result []byte
	var err error
	switch kind {
	case 0, 1:
		enc := base64.StdEncoding
		if kind == 1 {
			enc = base64.URLEncoding
		}
		if !decode {
			return enc.EncodeToString([]byte(input)), nil
		}
		input = strings.TrimSpace(input)
		if !strings.HasSuffix(input, "=") {
			enc = enc.WithPadding(base64.NoPadding)
		}
		result, err = enc.DecodeString(input)
	case 2:
		if !decode {
			return url.QueryEscape(input), nil
		}
		var decoded string
		decoded, err = url.QueryUnescape(input)
		result = []byte(decoded)
	case 3:
		if !decode {
			return hex.EncodeToString([]byte(input)), nil
		}
		result, err = hex.DecodeString(strings.TrimSpace(input))
	}
	if err != nil {
		return "", errors.New("输入格式无效")
	}
	if !utf8.Valid(result) {
		return "", errors.New("结果不是有效的UTF-8文本")
	}
	return string(result), nil
}

func toolboxDigest(kind int, input string) string {
	data := []byte(input)
	switch kind {
	case 1:
		out := sha512.Sum512(data)
		return hex.EncodeToString(out[:])
	case 2:
		out := sha1.Sum(data)
		return hex.EncodeToString(out[:])
	case 3:
		out := md5.Sum(data)
		return hex.EncodeToString(out[:])
	default:
		return shaText(data)
	}
}

func toolboxJSON(input string, compact bool) (string, error) {
	var out bytes.Buffer
	var err error
	if compact {
		err = json.Compact(&out, []byte(input))
	} else {
		input = strings.TrimSpace(input)
		// Each structural separator can add an indented line outside strings.
		// Bound the formatted size before json.Indent allocates the result.
		depth, budget := 0, (1<<20)-len(input)
		for i := 0; i < len(input); i++ {
			switch input[i] {
			case '"':
				for i++; i < len(input) && input[i] != '"'; i++ {
					if input[i] == '\\' {
						i++
					}
				}
			case '{', '[':
				depth++
				budget -= 1 + 2*depth
			case '}', ']':
				depth = max(0, depth-1)
				budget -= 1 + 2*depth
			case ',':
				budget -= 1 + 2*depth
			case ':':
				budget--
			}
			if budget < 0 {
				return "", errors.New("输入内容过长")
			}
		}
		err = json.Indent(&out, []byte(input), "", "  ")
	}
	if err != nil {
		return "", errors.New("JSON格式无效")
	}
	return out.String(), nil
}

const (
	toolboxTextLimit    = 256 << 10
	toolboxCipherPrefix = "sshsail:v1:"
	toolboxSaltSize     = 16
	toolboxNonceSize    = 12
	toolboxAuthTagSize  = 16
	toolboxOverhead     = toolboxSaltSize + toolboxNonceSize + toolboxAuthTagSize
)

var toolboxCipherIDs = [...]string{"aes-256-gcm", "chacha20-poly1305"}

func toolboxCrypt(algorithm, input, password string, decrypt bool) (string, error) {
	if utf8.RuneCountInString(password) < 8 || len(password) > 1024 {
		return "", errors.New("密码须至少8个字符，最多1024字节")
	}
	if !decrypt && len(input) > toolboxTextLimit || decrypt && len(input) > base64.RawStdEncoding.EncodedLen(toolboxTextLimit+toolboxOverhead)+64 {
		return "", errors.New("输入内容过长")
	}
	var salt [toolboxSaltSize]byte
	var data []byte
	if decrypt {
		encoded, prefixed := strings.CutPrefix(strings.TrimSpace(input), toolboxCipherPrefix)
		var body string
		var ok bool
		algorithm, body, ok = strings.Cut(encoded, ":")
		var err error
		data, err = base64.RawStdEncoding.DecodeString(body)
		if !prefixed || !ok || err != nil || len(data) < toolboxOverhead || len(data) > toolboxTextLimit+toolboxOverhead {
			return "", errors.New("密文格式无效")
		}
		copy(salt[:], data[:len(salt)])
		data = data[len(salt):]
	} else {
		rand.Read(salt[:])
	}
	if algorithm != toolboxCipherIDs[0] && algorithm != toolboxCipherIDs[1] {
		return "", errors.New("密文格式无效")
	}
	key, err := pbkdf2.Key(sha256.New, password, salt[:], 600000, 32)
	if err != nil {
		return "", err
	}
	defer clear(key)
	var box cipher.AEAD
	if algorithm == toolboxCipherIDs[0] {
		block, _ := aes.NewCipher(key)
		box, err = cipher.NewGCM(block)
	} else {
		box, err = chacha20poly1305.New(key)
	}
	if err != nil {
		return "", err
	}
	label := toolboxCipherPrefix + algorithm + ":"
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
	var header [toolboxSaltSize + toolboxNonceSize]byte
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

func toolboxNavicatDecrypt(input string) (string, error) {
	plain, err := toolboxCBCDecrypt(input, navicatKey, navicatIV)
	if err != nil {
		return "", errors.New("Navicat密文无效或格式不受支持")
	}
	return plain, nil
}

func toolboxCBCDecrypt(input, key, iv string) (string, error) {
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
	if len(input) > hex.EncodedLen(toolboxTextLimit+aes.BlockSize) {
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
	plain, err := toolboxCBCOpen(block, []byte(iv), data)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(plain) {
		return "", errors.New("结果不是有效的UTF-8文本")
	}
	return string(plain), nil
}

func toolboxCBCOpen(block cipher.Block, iv, data []byte) ([]byte, error) {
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

var toolboxOpenSSLCiphers = [...]struct {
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

func toolboxOpenSSLCrypt(algorithm int, asHex bool, input, key, iv string, decrypt bool) (string, error) {
	method := toolboxOpenSSLCiphers[algorithm]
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
		maxCipherBytes := toolboxTextLimit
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
			plain, err = toolboxCBCOpen(block, fixedIV[:], data)
			if err != nil {
				return "", err
			}
		}
		if len(plain) > toolboxTextLimit {
			return "", errors.New("输入内容过长")
		}
		if !utf8.Valid(plain) {
			return "", errors.New("结果不是有效的UTF-8文本")
		}
		return string(plain), nil
	}

	if len(input) > toolboxTextLimit {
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

func toolboxUUID() string {
	var value [16]byte
	rand.Read(value[:])
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
}

func toolboxPassword(length int, sets []string) (string, error) {
	if length < 8 || length > 128 {
		return "", errors.New("密码长度须为8到128")
	}
	if len(sets) == 0 {
		return "", errors.New("请选择至少一种字符")
	}
	alphabet := strings.Join(sets, "")
	limit := big.NewInt(int64(len(alphabet)))
	out := make([]byte, length)
	defer clear(out)
	for {
		for i := range out {
			index, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return "", err
			}
			out[i] = alphabet[index.Int64()]
		}
		result := string(out)
		containsAll := true
		for _, set := range sets {
			containsAll = containsAll && strings.ContainsAny(result, set)
		}
		if containsAll {
			return result, nil
		}
	}
}
