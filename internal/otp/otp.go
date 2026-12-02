// Package otp supplies second-factor codes for interactive SSH authentication.
package otp

import (
	"crypto"
	"crypto/hmac"
	_ "crypto/sha1"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type Kind uint8

const (
	TOTP Kind = iota
	HOTP
)

type Secret struct {
	Kind            Kind
	Key             []byte
	Digits, Period  int
	Algorithm       string
	Counter         uint64
	Issuer, Account string
}

var (
	ErrEmpty       = errors.New("otp: missing input")
	ErrSecret      = errors.New("otp: invalid base32 key")
	ErrScheme      = errors.New("otp: unknown provisioning address")
	ErrParameter   = errors.New("otp: invalid token settings")
	ErrNoSecretKey = errors.New("otp: missing secret parameter")
	seedEncoding   = base32.StdEncoding.WithPadding(base32.NoPadding)
	algorithms     = map[string]crypto.Hash{"SHA1": crypto.SHA1, "SHA256": crypto.SHA256, "SHA512": crypto.SHA512}
)

func standardToken() Secret { return Secret{Digits: 6, Period: 30, Algorithm: "SHA1"} }

func (s *Secret) setLabel(label, issuer string) {
	before, after, split := strings.Cut(label, ":")
	if split {
		label = after
		if issuer == "" {
			issuer = strings.TrimSpace(before)
		}
	}
	s.Account, s.Issuer = strings.TrimSpace(label), issuer
}

func boundedOption(q url.Values, name string, fallback, minimum, maximum int) (int, error) {
	raw := q.Get(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minimum || n > maximum {
		return 0, ErrParameter
	}
	return n, nil
}

func Parse(input string) (Secret, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return Secret{}, ErrEmpty
	}
	s := standardToken()
	seed := input
	if scheme, _, ok := strings.Cut(input, ":"); ok && strings.EqualFold(scheme, "otpauth") {
		u, err := url.Parse(input)
		if err != nil {
			return Secret{}, ErrScheme
		}
		q := u.Query()
		switch strings.ToLower(u.Host) {
		case "hotp":
			s.Kind = HOTP
			if raw := q.Get("counter"); raw != "" {
				s.Counter, err = strconv.ParseUint(raw, 10, 64)
				if err != nil {
					return Secret{}, ErrParameter
				}
			}
		case "totp":
		default:
			return Secret{}, ErrScheme
		}
		s.setLabel(strings.TrimPrefix(u.Path, "/"), q.Get("issuer"))
		if s.Digits, err = boundedOption(q, "digits", 6, 6, 8); err != nil {
			return Secret{}, err
		}
		if s.Period, err = boundedOption(q, "period", 30, 1, 3600); err != nil {
			return Secret{}, err
		}
		if v := q.Get("algorithm"); v != "" {
			s.Algorithm = strings.ToUpper(v)
			if _, ok := algorithms[s.Algorithm]; !ok {
				return Secret{}, ErrParameter
			}
		}
		seed = q.Get("secret")
		if seed == "" {
			return Secret{}, ErrNoSecretKey
		}
	}
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' || r == '=' {
			return -1
		}
		return unicode.ToUpper(r)
	}, seed)
	if len(normalized) > seedEncoding.EncodedLen(1024) {
		return Secret{}, ErrSecret
	}
	key, err := seedEncoding.DecodeString(normalized)
	if err != nil || len(key) < 10 || len(key) > 1024 {
		return Secret{}, ErrSecret
	}
	s.Key = key
	return s, nil
}

func (s Secret) String() string {
	kind := "totp"
	values := url.Values{"secret": {seedEncoding.EncodeToString(s.Key)}}
	if s.Kind == HOTP {
		kind = "hotp"
		values.Set("counter", strconv.FormatUint(s.Counter, 10))
	} else if s.Period != 30 {
		values.Set("period", strconv.Itoa(s.Period))
	}
	if s.Digits != 6 {
		values.Set("digits", strconv.Itoa(s.Digits))
	}
	if s.Algorithm != "SHA1" {
		values.Set("algorithm", s.Algorithm)
	}
	label := url.PathEscape(s.Account)
	if s.Issuer != "" {
		values.Set("issuer", s.Issuer)
		label = url.PathEscape(s.Issuer) + ":" + label
	}
	return "otpauth://" + kind + "/" + label + "?" + values.Encode()
}

func (s Secret) Next() Secret {
	if s.Kind == HOTP {
		s.Counter++
	}
	return s
}

func (s Secret) Remaining(at time.Time) time.Duration {
	if s.Kind != TOTP || s.Period <= 0 {
		return 0
	}
	seconds := int64(s.Period) - at.Unix()%int64(s.Period)
	return time.Duration(seconds)*time.Second - time.Duration(at.Nanosecond())
}

func (s Secret) Code(at time.Time) string {
	counter := s.Counter
	if s.Kind == TOTP {
		if s.Period < 1 {
			return ""
		}
		counter = uint64(at.Unix() / int64(s.Period))
	}
	h := algorithms[s.Algorithm]
	if h == 0 && s.Algorithm == "" {
		h = crypto.SHA1
	}
	if h == 0 || s.Digits < 6 || s.Digits > 8 {
		return ""
	}
	mac := hmac.New(h.New, s.Key)
	mac.Write(binary.BigEndian.AppendUint64(nil, counter))
	digest := mac.Sum(nil)
	from := digest[len(digest)-1] & 15
	number := binary.BigEndian.Uint32(digest[from:]) & 0x7fffffff
	var digits [8]byte
	for i := len(digits) - 1; i >= len(digits)-s.Digits; i-- {
		digits[i] = '0' + byte(number%10)
		number /= 10
	}
	return string(digits[len(digits)-s.Digits:])
}

func LooksLikeQuestion(prompt string) bool {
	text := strings.ToLower(prompt)
	for _, hint := range []string{"code", "otp", "verification", "authenticator", "one-time", "one time", "token", "two-factor", "two factor", "2fa", "mfa", "校验", "校驗", "令牌", "權杖", "验证码", "驗證碼", "动态", "動態", "一次性口令", "一次性密碼"} {
		if strings.Contains(text, hint) {
			return true
		}
	}
	return false
}
