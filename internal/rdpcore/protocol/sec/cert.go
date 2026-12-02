package sec

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"slices"
)

const (
	randomSize  = 32
	rsaTrailer  = 8
	maxRSABytes = 2048
)

type ServerSecurityBlob struct {
	ServerRandom []byte
	PublicKey    *rsa.PublicKey
}

// DecodeServerSecurityBlob reads the random and certificate from SC_SECURITY.
func DecodeServerSecurityBlob(wire []byte) (ServerSecurityBlob, error) {
	const certStart = 8 + randomSize
	if len(wire) < certStart || binary.LittleEndian.Uint32(wire) != randomSize {
		return ServerSecurityBlob{}, errors.New("RDP: invalid server random")
	}
	n := binary.LittleEndian.Uint32(wire[4:])
	if n == 0 || uint64(n) > uint64(len(wire)-certStart) {
		return ServerSecurityBlob{}, errors.New("RDP: invalid server certificate length")
	}
	key, err := DecodeServerCertificate(wire[certStart : certStart+int(n)])
	if err != nil {
		return ServerSecurityBlob{}, err
	}
	return ServerSecurityBlob{ServerRandom: wire[8:certStart:certStart], PublicKey: key}, nil
}

// DecodeServerCertificate extracts the legacy exchange key from SERVER_CERTIFICATE.
func DecodeServerCertificate(wire []byte) (*rsa.PublicKey, error) {
	if len(wire) < 4 {
		return nil, errors.New("RDP: short server certificate")
	}
	switch ver := binary.LittleEndian.Uint32(wire) & 0x7fffffff; ver {
	case 1:
		return proprietaryKey(wire[4:])
	case 2:
		return chainKey(wire[4:])
	default:
		return nil, fmt.Errorf("RDP: unsupported server certificate version %d", ver)
	}
}

func proprietaryKey(body []byte) (*rsa.PublicKey, error) {
	u16, u32 := binary.LittleEndian.Uint16, binary.LittleEndian.Uint32
	if len(body) < 12 || u32(body) != 1 || u32(body[4:]) != 1 || u16(body[8:]) != 6 {
		return nil, errors.New("RDP: invalid proprietary server certificate header")
	}
	n := int(u16(body[10:]))
	if n < 20+rsaTrailer || n > len(body)-12 {
		return nil, errors.New("RDP: invalid public key blob length")
	}
	blob := body[12 : 12+n]
	size := n - 20 - rsaTrailer
	if string(blob[:4]) != "RSA1" || size > maxRSABytes ||
		u32(blob[4:]) != uint32(size+rsaTrailer) || u32(blob[8:]) != uint32(size*8) ||
		u32(blob[12:]) != uint32(size-1) {
		return nil, errors.New("RDP: invalid proprietary RSA key dimensions")
	}
	key := &rsa.PublicKey{N: littleInteger(blob[20 : 20+size]), E: int(u32(blob[16:]))}
	if key.Size() != size {
		return nil, errors.New("RDP: invalid proprietary RSA modulus")
	}
	return validateRSA(key)
}

func chainKey(body []byte) (*rsa.PublicKey, error) {
	if len(body) < 4 {
		return nil, errors.New("RDP: missing X.509 certificate count")
	}
	count := binary.LittleEndian.Uint32(body)
	body = body[4:]
	if count == 0 || uint64(count) > uint64(len(body)/4) {
		return nil, errors.New("RDP: invalid X.509 certificate count")
	}
	var leaf []byte
	for range count {
		if len(body) < 4 {
			return nil, errors.New("RDP: incomplete X.509 certificate chain")
		}
		n := binary.LittleEndian.Uint32(body)
		body = body[4:]
		if n == 0 || uint64(n) > uint64(len(body)) {
			return nil, errors.New("RDP: truncated X.509 certificate")
		}
		leaf, body = body[:int(n)], body[int(n):]
	}
	// The last certificate carries the exchange key. Older peers can send
	// certificates with extensions rejected by crypto/x509.
	certificate, err := x509.ParseCertificate(leaf)
	if err == nil {
		return rsaFromPublic(certificate.PublicKey)
	}
	public, fallbackErr := legacySubjectKey(leaf)
	if fallbackErr != nil {
		return nil, fmt.Errorf("RDP: read X.509 key: %w", errors.Join(err, fallbackErr))
	}
	return rsaFromPublic(public)
}

func legacySubjectKey(der []byte) (any, error) {
	var envelope struct {
		TBS struct {
			Version              int `asn1:"optional,explicit,tag:0,default:0"`
			Serial               asn1.RawValue
			Signature            asn1.RawValue
			Issuer               asn1.RawValue
			Validity             asn1.RawValue
			Subject              asn1.RawValue
			SubjectPublicKeyInfo asn1.RawValue
		}
		SignatureAlgorithm asn1.RawValue
		Signature          asn1.BitString
	}
	rest, err := asn1.Unmarshal(der, &envelope)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("RDP: trailing bytes in X.509 certificate")
	}
	return x509.ParsePKIXPublicKey(envelope.TBS.SubjectPublicKeyInfo.FullBytes)
}

func rsaFromPublic(public any) (*rsa.PublicKey, error) {
	key, ok := public.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("RDP: server certificate does not contain an RSA key")
	}
	return validateRSA(key)
}

func validateRSA(key *rsa.PublicKey) (*rsa.PublicKey, error) {
	if key.N == nil || key.N.Sign() <= 0 || key.N.Bit(0) == 0 || key.N.BitLen() < 512 ||
		key.Size() > maxRSABytes || key.E < 3 || key.E%2 == 0 || uint64(key.E) > 1<<32-1 {
		return nil, errors.New("RDP: invalid server RSA key")
	}
	return key, nil
}

// EncryptRandom applies the raw RSA primitive required by Standard RDP
// Security and licensing. The wire ciphertext has eight trailing zero bytes.
func EncryptRandom(key *rsa.PublicKey, random []byte) ([]byte, error) {
	value := littleInteger(random)
	if value.Cmp(key.N) >= 0 {
		return nil, errors.New("RDP: RSA input is larger than the modulus")
	}
	value.Exp(value, big.NewInt(int64(key.E)), key.N)
	wire := make([]byte, key.Size()+rsaTrailer)
	value.FillBytes(wire[:key.Size()])
	slices.Reverse(wire[:key.Size()])
	return wire, nil
}

func littleInteger(wire []byte) *big.Int {
	bytes := slices.Clone(wire)
	slices.Reverse(bytes)
	return new(big.Int).SetBytes(bytes)
}
