package sshconn

import (
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// A deferred key contains only its public half until the server asks for a
// signature. Both encrypted files and hardware keys use the same mechanism.
type deferredKey struct {
	public     ssh.PublicKey
	algorithms []string
	resolve    func() (ssh.Signer, error)
}

func newDeferredKey(public ssh.PublicKey, open func() (ssh.Signer, error)) *deferredKey {
	algorithms := []string{public.Type()}
	if public.Type() == ssh.KeyAlgoRSA {
		algorithms = []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA}
	}
	return &deferredKey{public: public, algorithms: algorithms, resolve: sync.OnceValues(open)}
}

func (k *deferredKey) PublicKey() ssh.PublicKey { return k.public }
func (k *deferredKey) Algorithms() []string     { return k.algorithms }
func (k *deferredKey) Sign(random io.Reader, message []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(random, message, "")
}
func (k *deferredKey) SignWithAlgorithm(random io.Reader, message []byte, algorithm string) (*ssh.Signature, error) {
	key, err := k.resolve()
	if err != nil {
		return nil, err
	}
	return signMessage(key, random, message, algorithm)
}

func signMessage(key ssh.Signer, random io.Reader, message []byte, algorithm string) (*ssh.Signature, error) {
	if algorithm != "" {
		if selectable, ok := key.(ssh.AlgorithmSigner); ok {
			return selectable.SignWithAlgorithm(random, message, algorithm)
		}
	}
	return key.Sign(random, message)
}

type hardwareSigner struct {
	ssh.Signer
	conn       *Conn
	algorithms []string
}

func (c *Conn) watchHardware(signer ssh.Signer) ssh.Signer {
	if !keyidentity.IsSecurityKey(signer.PublicKey()) {
		return signer
	}
	public := signer.PublicKey()
	if cert, ok := public.(*ssh.Certificate); ok {
		public = cert.Key
	}
	algorithms := []string{public.Type()}
	if multi, ok := signer.(ssh.MultiAlgorithmSigner); ok {
		algorithms = multi.Algorithms()
	}
	return &hardwareSigner{Signer: signer, conn: c, algorithms: algorithms}
}

func (k *hardwareSigner) Algorithms() []string { return k.algorithms }
func (k *hardwareSigner) Sign(random io.Reader, message []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(random, message, "")
}
func (k *hardwareSigner) SignWithAlgorithm(random io.Reader, message []byte, algorithm string) (*ssh.Signature, error) {
	k.conn.update(func(s *Status) { s.SecurityKey = true })
	defer k.conn.update(func(s *Status) { s.SecurityKey = false })
	return signMessage(k.Signer, random, message, algorithm)
}

func (c *Conn) hardwareIdentity(path string, public ssh.PublicKey) (ssh.Signer, error) {
	var helperErr error
	if prepare := c.config.SecurityKeyAgent; prepare != nil {
		address, release, err := prepare(SecurityKeyRequest{Path: path, PublicKey: public})
		switch {
		case err != nil || address == "":
			if release != nil {
				release()
			}
			helperErr = err
		default:
			key, err := c.preparedSigner(address, public)
			if err == nil {
				if release != nil {
					c.addCloser(closerFunc(release))
				}
				return key, nil
			}
			if release != nil {
				release()
			}
			helperErr = err
		}
	}

	link, err := c.agentLink()
	if err == nil {
		if key, err := findAgentSigner(link, public); err == nil {
			return c.watchHardware(key), nil
		}
	}
	if helperErr != nil {
		return nil, helperErr
	}
	return nil, fmt.Errorf("ssh-agent has no signer for hardware key %s", ssh.FingerprintSHA256(public))
}

func (c *Conn) preparedSigner(address string, public ssh.PublicKey) (ssh.Signer, error) {
	socket, err := dialAgent(address)
	if err != nil {
		return nil, agentUnreachable(address, err)
	}
	closeSocket := c.agentSocketCloser(socket)
	key, err := findAgentSigner(agent.NewClient(socket), public)
	if err != nil {
		_ = closeSocket.Close()
		return nil, err
	}
	c.addCloser(closeSocket)
	return c.watchHardware(key), nil
}

func findAgentSigner(link agent.Agent, public ssh.PublicKey) (ssh.Signer, error) {
	keys, err := link.Signers()
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if samePublicKey(public, key.PublicKey()) {
			return key, nil
		}
	}
	return nil, errors.New("the agent did not list the requested key")
}

type closerFunc func()

func (release closerFunc) Close() error {
	release()
	return nil
}
