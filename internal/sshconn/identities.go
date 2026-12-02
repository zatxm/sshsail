package sshconn

import (
	"bytes"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"

	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
)

func identityPaths(auth Authentication) iter.Seq[string] {
	return func(yield func(string) bool) {
		if auth.IdentityFiles == nil {
			if home, err := os.UserHomeDir(); err == nil {
				directory := filepath.Join(home, ".ssh")
				for _, file := range [...]string{"id_ed25519", "id_ecdsa", "id_rsa"} {
					if !yield(filepath.Join(directory, file)) {
						return
					}
				}
			}
		}
		for _, paths := range [...][]string{auth.IdentityFiles, auth.AdditionalIdentityFiles} {
			for _, path := range paths {
				if path != "none" && !yield(path) {
					return
				}
			}
		}
	}
}

// identities runs inside PublicKeysCallback, after host verification. Offer
// agent keys named in the profile first, then any unnamed agent keys, then
// local signers. Only opening an encrypted key without a public half requires
// a prompt before the server has shown interest in it.
func (c *Conn) identities(auth Authentication) ([]ssh.Signer, error) {
	var notes []string
	var orderedAgent []string
	var agentByKey map[string]ssh.Signer
	if auth.Agent {
		link, err := c.agentLink()
		var keys []ssh.Signer
		if err == nil {
			keys, err = link.Signers()
		}
		if err != nil && c.config.AgentAddress != "" {
			notes = append(notes, fmt.Sprintf("ssh-agent (%v)", err))
		}
		if len(keys) > 0 {
			orderedAgent = make([]string, 0, len(keys))
			agentByKey = make(map[string]ssh.Signer, len(keys))
		}
		for _, key := range keys {
			encoded := string(key.PublicKey().Marshal())
			if _, present := agentByKey[encoded]; !present {
				agentByKey[encoded] = key
				orderedAgent = append(orderedAgent, encoded)
			}
		}
	}

	takeAgent := func(public ssh.PublicKey) ssh.Signer {
		if public == nil || len(agentByKey) == 0 ||
			(c.config.SecurityKeyAgent != nil && keyidentity.IsSecurityKey(public)) {
			return nil
		}
		id := string(public.Marshal())
		if key, ok := agentByKey[id]; ok {
			delete(agentByKey, id)
			return c.watchHardware(key)
		}
		return nil
	}

	var selected, files []ssh.Signer
	var hardwareKeys map[string]struct{}
	for path := range identityPaths(auth) {
		if c.ctx.Err() != nil {
			return nil, ErrCanceled
		}
		var public ssh.PublicKey
		if len(agentByKey) > 0 && !IsStoredKey(path) {
			// When the matching key is already in the agent there is no
			// reason to read or decrypt the private file.
			publicPath := path
			if !strings.HasSuffix(path, ".pub") {
				publicPath += ".pub"
			}
			public = readIdentityPublicKey(publicPath)
		}
		key := takeAgent(public)
		var readErr error
		if key == nil {
			key, public, readErr = c.inspectIdentity(path, public, len(agentByKey) > 0)
			if fromAgent := takeAgent(public); fromAgent != nil {
				key, readErr = fromAgent, nil
				c.appendIdentity(&selected, &notes, path, key)
				continue
			}
		} else {
			c.appendIdentity(&selected, &notes, path, key)
			continue
		}

		var locked *ssh.PassphraseMissingError
		isLocked := errors.As(readErr, &locked)
		if public == nil && (isLocked || errors.Is(readErr, os.ErrNotExist)) &&
			!IsStoredKey(path) && len(agentByKey) == 0 {
			public = readIdentityPublicKey(path + ".pub")
		}
		switch {
		case keyidentity.IsSecurityKey(public):
			id := string(public.Marshal())
			if _, duplicate := hardwareKeys[id]; duplicate {
				continue
			}
			if hardwareKeys == nil {
				hardwareKeys = make(map[string]struct{})
			}
			hardwareKeys[id] = struct{}{}
			key = newDeferredKey(public, func() (ssh.Signer, error) {
				resolved, err := c.hardwareIdentity(path, public)
				if err != nil {
					c.skipIdentity(identityNote(path, err))
				}
				return resolved, err
			})
		case isLocked:
			if public == nil {
				var err error
				key, err = c.decryptIdentity(path, nil)
				if errors.Is(err, ErrCanceled) {
					return nil, err
				}
				if err != nil {
					notes = append(notes, identityNote(path, err))
					continue
				}
			} else {
				key = newDeferredKey(public, func() (ssh.Signer, error) {
					resolved, err := c.decryptIdentity(path, public)
					if err != nil && !errors.Is(err, ErrCanceled) {
						c.skipIdentity(identityNote(path, err))
					}
					return resolved, err
				})
			}
		case readErr != nil:
			if !errors.Is(readErr, os.ErrNotExist) || IsStoredKey(path) {
				notes = append(notes, identityNote(path, readErr))
			}
			continue
		}
		c.appendIdentity(&files, &notes, path, key)
	}
	if !auth.IdentitiesOnly {
		for _, id := range orderedAgent {
			if key := agentByKey[id]; key != nil {
				selected = append(selected, c.watchHardware(key))
			}
		}
	}
	if len(notes) > 0 {
		c.update(func(s *Status) { s.Skipped = append(s.Skipped, notes...) })
	}
	return append(selected, files...), nil
}

func (c *Conn) inspectIdentity(path string, companion ssh.PublicKey, parsePublic bool) (ssh.Signer, ssh.PublicKey, error) {
	data, err := c.identityData(path)
	if err != nil {
		return nil, companion, err
	}
	defer clear(data)
	key, err := keyidentity.Parse(data, nil)
	if key != nil {
		return key, key.PublicKey(), nil
	}
	var locked *ssh.PassphraseMissingError
	var hardware *keyidentity.SecurityKeyError
	switch {
	case errors.As(err, &hardware):
		companion = hardware.PublicKey
	case errors.As(err, &locked) && locked.PublicKey != nil:
		companion = locked.PublicKey
	case companion == nil && parsePublic:
		companion, _, _, _, _ = ssh.ParseAuthorizedKey(data)
	}
	return nil, companion, err
}

func readIdentityPublicKey(path string) ssh.PublicKey {
	data, err := keyidentity.ReadFile(path)
	if err != nil {
		return nil
	}
	key, _, _, _, _ := ssh.ParseAuthorizedKey(data)
	return key
}

func (c *Conn) identityData(path string) ([]byte, error) {
	if !IsStoredKey(path) {
		return keyidentity.ReadFile(path)
	}
	if c.config.StoredKey == nil {
		return nil, errors.New("saved keys are unavailable for this connection")
	}
	data, err := c.config.StoredKey(path)
	if err != nil {
		return nil, fmt.Errorf("open saved key: %w", err)
	}
	return data, nil
}

func (c *Conn) appendIdentity(keys *[]ssh.Signer, notes *[]string, path string, key ssh.Signer) {
	certified, err := c.attachUserCertificate(path, key)
	if err != nil {
		*notes = append(*notes, identityNote(path, err))
		return
	}
	*keys = append(*keys, certified)
}

func identityNote(path string, err error) string {
	return fmt.Sprintf("%s (%v)", path, err)
}

func (c *Conn) skipIdentity(note string) {
	c.update(func(s *Status) { s.Skipped = append(s.Skipped, note) })
}

var errKeyLocked = errors.New("the private key was not unlocked")

func (c *Conn) decryptIdentity(path string, public ssh.PublicKey) (ssh.Signer, error) {
	// Read lazily and reuse the encrypted bytes across retries rather than
	// reopen the file for every passphrase. Reading after the first answer
	// also lets a skipped identity avoid the second file read entirely.
	var data []byte
	defer func() { clear(data) }()
	for attempt := 1; attempt <= maxPasswordAttempts; attempt++ {
		answer, err := c.ask(PhaseKeyPassphrasePrompt, func(s *Status) {
			s.Attempt, s.IdentityPath = attempt, path
		})
		if err != nil {
			return nil, err
		}
		if !answer.accept {
			break
		}
		if len(answer.answers) != 1 {
			c.resumeAuthentication()
			return nil, errors.New("sshconn: one passphrase is required")
		}
		if data == nil {
			data, err = c.identityData(path)
			if err != nil {
				c.resumeAuthentication()
				return nil, err
			}
		}
		passphrase := []byte(answer.answers[0])
		answer.answers[0] = ""
		signer, err := keyidentity.Parse(data, passphrase)
		clear(passphrase)
		if err == nil {
			c.resumeAuthentication()
			if public != nil && !samePublicKey(public, signer.PublicKey()) {
				return nil, errors.New("the private key does not match the public key offered")
			}
			return signer, nil
		}
	}
	c.resumeAuthentication()
	return nil, errKeyLocked
}

func samePublicKey(first, second ssh.PublicKey) bool {
	return first.Type() == second.Type() && bytes.Equal(first.Marshal(), second.Marshal())
}
