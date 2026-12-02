// Package lic encodes RDP licensing messages as specified in MS-RDPELE.
package lic

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
)

const (
	LicenseRequest    byte = 0x01
	PlatformChallenge byte = 0x02
	NewLicense        byte = 0x03
	UpgradeLicense    byte = 0x04
	newLicenseRequest byte = 0x13
	challengeResponse byte = 0x15
	ErrorAlert        byte = 0xff

	StatusValidClient      uint32 = 7
	preambleSize                  = 4
	protocolVersion               = 3
	randomSize                    = 32
	clientPlatformID              = 0x04000401
	blobServerCertificate         = 3
	blobPremaster                 = 2
	blobExchangeAlgorithms        = 13
	blobScope                     = 14
	blobClientUser                = 15
	blobClientMachine             = 16
	blobEncrypted                 = 9
	exchangeRSA                   = 1
)

var errWire = errors.New("RDP: invalid licensing message")

type Preamble struct {
	MsgType byte
	Flags   byte
	MsgSize uint16
}

// DecodePreamble limits the returned body to the size declared on the wire.
func DecodePreamble(packet []byte) (Preamble, []byte, error) {
	if len(packet) < preambleSize {
		return Preamble{}, nil, errWire
	}
	size := binary.LittleEndian.Uint16(packet[2:])
	if size < preambleSize || int(size) > len(packet) {
		return Preamble{}, nil, errWire
	}
	p := Preamble{MsgType: packet[0], Flags: packet[1], MsgSize: size}
	return p, packet[preambleSize:size:size], nil
}

type LicenseRequestData struct {
	ServerRandom, ServerCert []byte
	ScopeCount               uint32
}

// DecodeLicenseRequest reads the fields used for a new license and checks all
// advertised lengths without allocating a slice for the server's scope count.
func DecodeLicenseRequest(body []byte) (LicenseRequestData, error) {
	if len(body) < randomSize+4 {
		return LicenseRequestData{}, errWire
	}
	req := LicenseRequestData{ServerRandom: body[:randomSize:randomSize]}
	fields := body[randomSize+4:] // skip product version
	for range 2 {
		if len(fields) < 4 {
			return LicenseRequestData{}, errWire
		}
		n := binary.LittleEndian.Uint32(fields)
		fields = fields[4:]
		if uint64(n) > uint64(len(fields)) {
			return LicenseRequestData{}, errWire
		}
		fields = fields[int(n):]
	}
	kind, algorithms, fields, err := readBlob(fields)
	if err != nil || kind != blobExchangeAlgorithms || len(algorithms)%4 != 0 {
		return LicenseRequestData{}, errWire
	}
	offerRSA := false
	for i := 0; i < len(algorithms); i += 4 {
		offerRSA = offerRSA || binary.LittleEndian.Uint32(algorithms[i:]) == exchangeRSA
	}
	if !offerRSA {
		return LicenseRequestData{}, errors.New("RDP: licensing server did not offer RSA")
	}
	kind, cert, fields, err := readBlob(fields)
	if err != nil || kind != blobServerCertificate || len(fields) < 4 {
		return LicenseRequestData{}, errWire
	}
	req.ServerCert = cert
	req.ScopeCount = binary.LittleEndian.Uint32(fields)
	fields = fields[4:]
	if uint64(req.ScopeCount) > uint64(len(fields)/4) {
		return LicenseRequestData{}, errWire
	}
	for range req.ScopeCount {
		kind, _, rest, err := readBlob(fields)
		if err != nil || kind != blobScope {
			return LicenseRequestData{}, errWire
		}
		fields = rest
	}
	return req, nil
}

func readBlob(input []byte) (kind uint16, contents, remaining []byte, err error) {
	if len(input) < 4 {
		return 0, nil, nil, errWire
	}
	end := 4 + int(binary.LittleEndian.Uint16(input[2:]))
	if end > len(input) {
		return 0, nil, nil, errWire
	}
	return binary.LittleEndian.Uint16(input), input[4:end:end], input[end:], nil
}

func appendBlob(out []byte, kind uint16, value []byte) []byte {
	out = binary.LittleEndian.AppendUint16(out, kind)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(value)))
	return append(out, value...)
}

func textBlob(out []byte, kind uint16, value string) []byte {
	out = binary.LittleEndian.AppendUint16(out, kind)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(value)+1))
	out = append(out, value...)
	return append(out, 0)
}

func licensePacket(kind byte, size int) []byte {
	msg := make([]byte, preambleSize, size)
	msg[0], msg[1] = kind, protocolVersion
	binary.LittleEndian.PutUint16(msg[2:], uint16(size))
	return msg
}

func EncodeNewLicenseRequest(random, encryptedSecret []byte, user, machine string) ([]byte, error) {
	const fixed = preambleSize + 8 + randomSize + 3*4 + 2
	n := fixed + len(encryptedSecret) + len(user) + len(machine)
	if len(random) != randomSize || len(encryptedSecret) == 0 || n > math.MaxUint16 ||
		strings.ContainsRune(user, 0) || strings.ContainsRune(machine, 0) {
		return nil, errWire
	}
	out := licensePacket(newLicenseRequest, n)
	out = binary.LittleEndian.AppendUint32(out, exchangeRSA)
	out = binary.LittleEndian.AppendUint32(out, clientPlatformID)
	out = append(out, random...)
	out = appendBlob(out, blobPremaster, encryptedSecret)
	out = textBlob(out, blobClientUser, user)
	return textBlob(out, blobClientMachine, machine), nil
}

type ErrorAlertData struct {
	ErrorCode, StateTransition uint32
}

func DecodeErrorAlert(body []byte) (ErrorAlertData, error) {
	if len(body) < 8 {
		return ErrorAlertData{}, errWire
	}
	if len(body) > 8 {
		if _, _, _, err := readBlob(body[8:]); err != nil {
			return ErrorAlertData{}, err
		}
	}
	u32 := binary.LittleEndian.Uint32
	return ErrorAlertData{ErrorCode: u32(body), StateTransition: u32(body[4:])}, nil
}
