package keyidentity

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	_ "crypto/sha1"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"

	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/crypto/ssh"
)

type cbcFormat struct {
	size, width int
	block       func([]byte) (cipher.Block, error)
}

var cbcFormats = map[string]cbcFormat{
	"2.16.840.1.101.3.4.1.2":  {16, aes.BlockSize, aes.NewCipher},
	"2.16.840.1.101.3.4.1.22": {24, aes.BlockSize, aes.NewCipher},
	"2.16.840.1.101.3.4.1.42": {32, aes.BlockSize, aes.NewCipher},
	"1.2.840.113549.3.7":      {24, des.BlockSize, des.NewTripleDESCipher},
}

var pbkdfHashes = map[string]crypto.Hash{
	"": crypto.SHA1, "1.2.840.113549.2.7": crypto.SHA1, "1.2.840.113549.2.8": crypto.SHA224,
	"1.2.840.113549.2.9": crypto.SHA256, "1.2.840.113549.2.10": crypto.SHA384, "1.2.840.113549.2.11": crypto.SHA512,
}

type envelope struct {
	format            cbcFormat
	rounds            int
	hash              crypto.Hash
	salt, iv, content []byte
}

func decodeSequence(der []byte, v any) bool {
	rest, err := asn1.Unmarshal(der, v)
	return err == nil && len(rest) == 0
}

func readEnvelope(der []byte) (envelope, error) {
	var outer struct {
		Scheme pkix.AlgorithmIdentifier
		Data   []byte
	}
	var ciphers struct{ Derive, Encrypt pkix.AlgorithmIdentifier }
	var params struct {
		Salt       []byte
		Iterations int
		Length     int                      `asn1:"optional"`
		Hash       pkix.AlgorithmIdentifier `asn1:"optional"`
	}
	invalid := errors.New("invalid PKCS#8 encryption parameters")
	if !decodeSequence(der, &outer) || outer.Scheme.Algorithm.String() != "1.2.840.113549.1.5.13" {
		return envelope{}, errors.New("expected a PBES2 encrypted PKCS#8 key")
	}
	if !decodeSequence(outer.Scheme.Parameters.FullBytes, &ciphers) || ciphers.Derive.Algorithm.String() != "1.2.840.113549.1.5.12" {
		return envelope{}, errors.New("expected a PBKDF2 key derivation function")
	}
	if !decodeSequence(ciphers.Derive.Parameters.FullBytes, &params) || params.Iterations <= 0 || params.Iterations > 10_000_000 {
		return envelope{}, invalid
	}
	format, ok := cbcFormats[ciphers.Encrypt.Algorithm.String()]
	if !ok {
		return envelope{}, fmt.Errorf("unsupported PKCS#8 cipher %s", ciphers.Encrypt.Algorithm)
	}
	h, ok := pbkdfHashes[params.Hash.Algorithm.String()]
	if !ok {
		return envelope{}, fmt.Errorf("unsupported PKCS#8 hash %s", params.Hash.Algorithm)
	}
	var iv []byte
	if !decodeSequence(ciphers.Encrypt.Parameters.FullBytes, &iv) || len(iv) != format.width || len(outer.Data) == 0 || len(outer.Data)%format.width != 0 || (params.Length != 0 && params.Length != format.size) {
		return envelope{}, invalid
	}
	return envelope{format: format, rounds: params.Iterations, hash: h, salt: params.Salt, iv: iv, content: outer.Data}, nil
}

func (e envelope) open(pass []byte) (ssh.Signer, error) {
	key := pbkdf2.Key(pass, e.salt, e.rounds, e.format.size, e.hash.New)
	defer clear(key)
	block, err := e.format.block(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(e.content))
	defer clear(plain)
	cipher.NewCBCDecrypter(block, e.iv).CryptBlocks(plain, e.content)
	pad := int(plain[len(plain)-1])
	valid := subtle.ConstantTimeLessOrEq(1, pad) & subtle.ConstantTimeLessOrEq(pad, block.BlockSize())
	for offset := 1; offset <= block.BlockSize(); offset++ {
		required := subtle.ConstantTimeLessOrEq(offset, pad)
		equal := subtle.ConstantTimeByteEq(plain[len(plain)-offset], byte(pad))
		valid &= 1 ^ (required & (1 ^ equal))
	}
	if valid != 1 {
		return nil, x509.IncorrectPasswordError
	}
	private, err := x509.ParsePKCS8PrivateKey(plain[:len(plain)-pad])
	if err != nil {
		return nil, x509.IncorrectPasswordError
	}
	return ssh.NewSignerFromKey(private)
}
