package backup

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// Records is the shared, per-item representation inside a SshSail archive.
type Records map[string]json.RawMessage
type Account struct {
	Protocol, Address, User string
	Port                    int
}
type Login struct {
	Account               Account
	Password, OTP, Shared string
}
type KeyLink struct {
	Account  Account
	Identity string
}
type IdentitySecret struct{ Private, Passphrase []byte }
type Identity struct {
	Name, Certificate string
	Material          IdentitySecret
}
type Credential struct{ Name, User, Password string }

func ValidID(id string) bool {
	return len(id) >= 26 && len(id) <= 64 && strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

// Merge compares both sides to their last common snapshot, including deletions.
// The caller may resolve application-specific conflicts (e.g. first trust sync).
func Merge(base, local, remote Records, equal func(string, json.RawMessage, json.RawMessage) bool, resolve func(string, json.RawMessage, json.RawMessage, json.RawMessage) (json.RawMessage, bool)) (Records, error) {
	out := maps.Clone(local)
	if out == nil {
		out = Records{}
	}
	keys := map[string]bool{}
	for _, r := range []Records{base, local, remote} {
		for k := range r {
			keys[k] = true
		}
	}
	for k := range keys {
		b, x, y := base[k], local[k], remote[k]
		if equal(k, x, y) || equal(k, y, b) {
			continue
		}
		if !equal(k, x, b) {
			if resolve != nil {
				if combined, ok := resolve(k, b, x, y); ok {
					out[k] = combined
					continue
				}
			}
			return nil, fmt.Errorf("同步冲突 · %s", k)
		}
		if y == nil {
			delete(out, k)
		} else {
			out[k] = y
		}
	}
	return out, nil
}
