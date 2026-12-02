package rfb

import (
	"bufio"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/subtle"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"unicode/utf8"
)

const (
	ra2UserPass   = 1
	ra2Password   = 2
	ra2RandomSize = 16
)

type bufferedWire struct {
	net.Conn
	source io.Reader
}

func (w bufferedWire) Read(b []byte) (int, error) { return w.source.Read(b) }

func readRA2PublicKey(r io.Reader) (*rsa.PublicKey, []byte, error) {
	bits, err := readU32(r)
	if err != nil {
		return nil, nil, err
	}
	if bits < 1024 || bits > 8192 {
		return nil, nil, fmt.Errorf("%w: RSA-AES key size %d", ErrProtocol, bits)
	}
	size := int((bits + 7) / 8)
	wire := make([]byte, 4+2*size)
	binary.BigEndian.PutUint32(wire, bits)
	if _, err := io.ReadFull(r, wire[4:]); err != nil {
		return nil, nil, err
	}
	n := new(big.Int).SetBytes(wire[4 : 4+size])
	exponent := new(big.Int).SetBytes(wire[4+size:])
	if n.BitLen() != int(bits) || n.Bit(0) == 0 || exponent.BitLen() > 31 || exponent.Int64() < 3 || exponent.Bit(0) == 0 {
		return nil, nil, fmt.Errorf("%w: invalid RSA-AES public key", ErrProtocol)
	}
	return &rsa.PublicKey{N: n, E: int(exponent.Int64())}, wire, nil
}

func ra2PublicKeyWire(k *rsa.PublicKey) []byte {
	modulus := k.N.Bytes()
	n := len(modulus)
	wire := make([]byte, 4+2*n)
	binary.BigEndian.PutUint32(wire, uint32(k.N.BitLen()))
	copy(wire[4:], modulus)
	binary.BigEndian.PutUint32(wire[len(wire)-4:], uint32(k.E))
	return wire
}
func ra2Hash(first, second []byte) []byte {
	h := sha1.New()
	h.Write(first)
	h.Write(second)
	return h.Sum(nil)
}

func (c *Client) rsaAESLogin(cfg Config) error {
	if cfg.VerifyServerKey == nil {
		return ErrServerKeyRequired
	}
	server, serverHello, err := readRA2PublicKey(c.r)
	if err != nil {
		return err
	}
	key, err := x509.MarshalPKIXPublicKey(server)
	if err != nil {
		return err
	}
	if err := c.userWait(func() error { return cfg.VerifyServerKey(key) }); err != nil {
		return err
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	clientHello := ra2PublicKeyWire(&private.PublicKey)
	if err := c.write(clientHello); err != nil {
		return err
	}
	incoming, outgoing, err := c.exchangeSecrets(private, server)
	if err != nil {
		return err
	}
	defer clear(incoming)
	defer clear(outgoing)
	// Preserve ciphertext already fetched by the version reader.
	c.conn, err = newEAXConn(bufferedWire{Conn: c.conn, source: c.r}, incoming, outgoing)
	if err != nil {
		return err
	}
	c.r = bufio.NewReaderSize(c.conn, 64<<10)
	if err := c.write(ra2Hash(clientHello, serverHello)); err != nil {
		return err
	}
	var proof [sha1.Size]byte
	if _, err := io.ReadFull(c.r, proof[:]); err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(proof[:], ra2Hash(serverHello, clientHello)) != 1 {
		return fmt.Errorf("%w: RSA-AES handshake proof", ErrProtocol)
	}
	mode, err := c.r.ReadByte()
	if err != nil {
		return err
	}
	login, err := c.ra2Credentials(cfg, mode)
	if err != nil {
		return err
	}
	defer clear(login)
	if err := c.write(login); err != nil {
		return err
	}
	c.Encrypted = true
	return nil
}

func (c *Client) exchangeSecrets(private *rsa.PrivateKey, server *rsa.PublicKey) (incoming, outgoing []byte, err error) {
	var secrets [2][ra2RandomSize]byte
	if _, err = rand.Read(secrets[0][:]); err != nil {
		return nil, nil, err
	}
	if _, err = rand.Read(secrets[1][:]); err != nil {
		return nil, nil, err
	}
	defer clear(secrets[:])
	encrypted, err := rsa.EncryptPKCS1v15(rand.Reader, server, secrets[0][:])
	if err != nil {
		return nil, nil, err
	}
	if err := c.write(append(binary.BigEndian.AppendUint16(nil, uint16(len(encrypted))), encrypted...)); err != nil {
		return nil, nil, err
	}
	var count [2]byte
	if _, err := io.ReadFull(c.r, count[:]); err != nil {
		return nil, nil, err
	}
	if int(binary.BigEndian.Uint16(count[:])) != private.Size() {
		return nil, nil, fmt.Errorf("%w: RSA-AES secret length", ErrProtocol)
	}
	encrypted = make([]byte, private.Size())
	if _, err := io.ReadFull(c.r, encrypted); err != nil {
		return nil, nil, err
	}
	// Leave the randomly initialized destination untouched on bad padding.
	// The encrypted key proof will then fail without exposing padding validity.
	if err := rsa.DecryptPKCS1v15SessionKey(rand.Reader, private, encrypted, secrets[1][:]); err != nil {
		return nil, nil, fmt.Errorf("%w: RSA-AES secret", ErrProtocol)
	}
	return ra2Hash(secrets[0][:], secrets[1][:])[:ra2RandomSize], ra2Hash(secrets[1][:], secrets[0][:])[:ra2RandomSize], nil
}
func (c *Client) ra2Credentials(cfg Config, mode byte) ([]byte, error) {
	if mode != ra2UserPass && mode != ra2Password {
		return nil, fmt.Errorf("%w: RSA-AES login mode %d", ErrUnsupported, mode)
	}
	user, pass, err := c.credentials(cfg, mode == ra2UserPass)
	if err != nil {
		return nil, err
	}
	if len(user) > 255 || len(pass) > 255 || !utf8.ValidString(user) || !utf8.ValidString(pass) {
		return nil, fmt.Errorf("%w: RSA-AES credential encoding or length", ErrProtocol)
	}
	fields := make([]byte, 0, 2+len(user)+len(pass))
	fields = append(fields, byte(len(user)))
	fields = append(fields, user...)
	fields = append(fields, byte(len(pass)))
	return append(fields, pass...), nil
}
