package toolbox

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func ParseTime(input string, unit int) (time.Time, error) {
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

func Codec(kind int, input string, decode bool) (string, error) {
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

func Digest(kind int, input string) string {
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
		out := sha256.Sum256(data)
		return hex.EncodeToString(out[:])
	}
}

func UUID() string {
	var value [16]byte
	rand.Read(value[:])
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
}

func Password(length int, sets []string) (string, error) {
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
