// Package sec handles Standard RDP Security as specified in MS-RDPBCGR.
package sec

import (
	"encoding/binary"
	"errors"
)

const (
	ExchangePkt      uint16 = 0x0001
	TransportReq     uint16 = 0x0002
	Encrypt          uint16 = 0x0008
	InfoPkt          uint16 = 0x0040
	LicensePkt       uint16 = 0x0080
	LicenseEncryptCS uint16 = 0x0200
	RedirectionPkt   uint16 = 0x0400
	SecureChecksum   uint16 = 0x0800
	AutodetectReq    uint16 = 0x1000
	AutodetectRsp    uint16 = 0x2000
	Heartbeat        uint16 = 0x4000
)

const basicHeaderSize = 4

type BasicSecurityHeader struct {
	Flags, FlagsHi uint16
}

func DecodeBasicSecurityHeader(data []byte) (BasicSecurityHeader, []byte, error) {
	if len(data) < basicHeaderSize {
		return BasicSecurityHeader{}, nil, errors.New("RDP: incomplete security header")
	}
	value := binary.LittleEndian.Uint32(data)
	return BasicSecurityHeader{Flags: uint16(value), FlagsHi: uint16(value >> 16)}, data[basicHeaderSize:], nil
}

func EncodeBasicSecurityHeader(h BasicSecurityHeader) []byte {
	return binary.LittleEndian.AppendUint32(nil, uint32(h.Flags)|uint32(h.FlagsHi)<<16)
}

func EncodeSecurityExchange(ciphertext []byte) []byte {
	wire := make([]byte, 8, 8+len(ciphertext))
	binary.LittleEndian.PutUint16(wire, ExchangePkt)
	binary.LittleEndian.PutUint32(wire[4:], uint32(len(ciphertext)))
	return append(wire, ciphertext...)
}
