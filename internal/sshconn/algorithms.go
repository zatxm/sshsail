package sshconn

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/crypto/ssh"
)

type Algorithms struct {
	KeyExchanges, Ciphers, MACs, HostKeys []string
}

func (a Algorithms) IsZero() bool {
	return len(a.KeyExchanges) == 0 && len(a.Ciphers) == 0 && len(a.MACs) == 0 && len(a.HostKeys) == 0
}

func CompatibleAlgorithms() Algorithms {
	preferred, legacy := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
	return Algorithms{
		KeyExchanges: append(preferred.KeyExchanges, legacy.KeyExchanges...),
		Ciphers:      append(preferred.Ciphers, legacy.Ciphers...),
		MACs:         append(preferred.MACs, legacy.MACs...),
		HostKeys:     append(preferred.HostKeys, legacy.HostKeys...),
	}
}

type UnknownAlgorithmError struct{ Name string }

func (e *UnknownAlgorithmError) Error() string {
	return fmt.Sprintf("sshconn: %q is not an algorithm this program implements", e.Name)
}

type algorithmGroup uint8

const (
	kexGroup algorithmGroup = iota + 1
	cipherGroup
	macGroup
	hostGroup
)

var algorithmGroups = sync.OnceValue(func() map[string]algorithmGroup {
	all := CompatibleAlgorithms()
	groups := make(map[string]algorithmGroup)
	for _, group := range []struct {
		kind  algorithmGroup
		names []string
	}{
		{kexGroup, all.KeyExchanges},
		{cipherGroup, all.Ciphers},
		{macGroup, all.MACs},
		{hostGroup, all.HostKeys},
	} {
		for _, name := range group.names {
			if groups[name] == 0 {
				groups[name] = group.kind
			}
		}
	}
	return groups
})

// ParseAlgorithms retains the caller's preference order within each kind.
func ParseAlgorithms(list string) (Algorithms, error) {
	names := strings.FieldsFuncSeq(list, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	var result Algorithms
	for name := range names {
		var list *[]string
		switch algorithmGroups()[name] {
		case kexGroup:
			list = &result.KeyExchanges
		case cipherGroup:
			list = &result.Ciphers
		case macGroup:
			list = &result.MACs
		case hostGroup:
			list = &result.HostKeys
		default:
			return Algorithms{}, &UnknownAlgorithmError{Name: name}
		}
		if !slices.Contains(*list, name) {
			*list = append(*list, name)
		}
	}
	return result, nil
}

var legacyAlgorithms = sync.OnceValue(func() map[string]bool {
	legacy := ssh.InsecureAlgorithms()
	names := make(map[string]bool)
	for _, group := range [...][]string{legacy.KeyExchanges, legacy.Ciphers, legacy.MACs, legacy.HostKeys} {
		for _, name := range group {
			names[name] = true
		}
	}
	return names
})

func legacyFrom(groups ...[]string) []string {
	var result []string
	legacy := legacyAlgorithms()
	for _, values := range groups {
		for _, name := range values {
			if legacy[name] && !slices.Contains(result, name) {
				result = append(result, name)
			}
		}
	}
	return result
}

func (a Algorithms) Weak() []string {
	return legacyFrom(a.KeyExchanges, a.Ciphers, a.MACs, a.HostKeys)
}

type Negotiated struct {
	KeyExchange, HostKey, Cipher, MAC string
}

func (n Negotiated) String() string {
	result := strings.Join([]string{n.KeyExchange, n.HostKey, n.Cipher}, " · ")
	if n.MAC != "" {
		result += " · " + n.MAC
	}
	return result
}

func (n Negotiated) Weak() []string {
	return legacyFrom([]string{n.KeyExchange, n.HostKey, n.Cipher, n.MAC})
}

func negotiatedFrom(metadata ssh.ConnMetadata) (Negotiated, bool) {
	value, ok := metadata.(ssh.AlgorithmsConnMetadata)
	if !ok {
		return Negotiated{}, false
	}
	chosen := value.Algorithms()
	return Negotiated{chosen.KeyExchange, chosen.HostKey, chosen.Read.Cipher, chosen.Read.MAC}, true
}

func hostKeyAlgorithms(trusted, policy []string) []string {
	if len(trusted) == 0 {
		return policy
	}
	if len(policy) == 0 {
		preferred, legacy := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
		policy = append(preferred.HostKeys, legacy.HostKeys...)
	}
	priority := make([]string, 0, len(trusted)+len(policy))
	for _, key := range trusted {
		if slices.Contains(policy, key) && !slices.Contains(priority, key) {
			priority = append(priority, key)
		}
	}
	// A trusted key still gets first offer when none of its signature types
	// match the policy. Verification remains independent of preference.
	if len(priority) == 0 {
		priority = append(priority, trusted...)
	}
	for _, key := range policy {
		if !slices.Contains(priority, key) {
			priority = append(priority, key)
		}
	}
	return priority
}
