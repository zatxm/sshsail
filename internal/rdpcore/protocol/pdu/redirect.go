package pdu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"
)

const (
	TypeRedirect         uint16 = 0x0014
	TypeEnhancedRedirect uint16 = 0x001a
)

const (
	LBTargetNetAddress      uint32 = 1 << 0
	LBLoadBalanceInfo       uint32 = 1 << 1
	LBUsername              uint32 = 1 << 2
	LBDomain                uint32 = 1 << 3
	LBPassword              uint32 = 1 << 4
	LBDontStoreUsername     uint32 = 1 << 5
	LBSmartcardLogon        uint32 = 1 << 6
	LBNoRedirect            uint32 = 1 << 7
	LBTargetFQDN            uint32 = 1 << 8
	LBTargetNetBIOS         uint32 = 1 << 9
	LBTargetNetAddresses    uint32 = 1 << 11
	LBClientTSVURL          uint32 = 1 << 12
	LBServerTSVCapable      uint32 = 1 << 13
	LBPasswordIsPKEncrypted uint32 = 1 << 14
	LBRedirectionGUID       uint32 = 1 << 15
	LBTargetCertificate     uint32 = 1 << 16
)

type RedirectInfo struct {
	SessionID       uint32
	Flags           uint32
	Server          string
	Domain          string
	Username        string
	Password        []byte
	LoadBalanceInfo []byte
}

// DecodeRedirectPDU accepts the decrypted Redirection Packet. The enhanced
// wrapper adds two padding bytes between the Share Control Header and packet.
func DecodeRedirectPDU(data []byte, enhanced bool) (*RedirectInfo, error) {
	if enhanced {
		if len(data) < 2 {
			return nil, io.ErrUnexpectedEOF
		}
		data = data[2:]
	}
	const headerSize = 12
	if len(data) < headerSize {
		return nil, io.ErrUnexpectedEOF
	}
	if binary.LittleEndian.Uint16(data) != 0x0400 {
		return nil, errors.New("rdp redirection: invalid packet identifier")
	}
	end := int(binary.LittleEndian.Uint16(data[2:]))
	if end < headerSize || end > len(data) {
		return nil, errors.New("rdp redirection: invalid packet length")
	}
	result := RedirectInfo{
		SessionID: binary.LittleEndian.Uint32(data[4:]),
		Flags:     binary.LittleEndian.Uint32(data[8:]),
	}
	fields := redirectFields(data[headerSize:end])
	var address, dns, netbios string
	for _, field := range [...]struct {
		flag   uint32
		text   *string
		opaque *[]byte
	}{
		{LBTargetNetAddress, &address, nil},
		{LBLoadBalanceInfo, nil, &result.LoadBalanceInfo},
		{LBUsername, &result.Username, nil},
		{LBDomain, &result.Domain, nil},
		{LBPassword, nil, &result.Password},
		{LBTargetFQDN, &dns, nil},
		{LBTargetNetBIOS, &netbios, nil},
		{LBClientTSVURL, nil, nil},
		{LBRedirectionGUID, nil, nil},
		{LBTargetCertificate, nil, nil},
		{LBTargetNetAddresses, nil, nil},
	} {
		if result.Flags&field.flag == 0 {
			continue
		}
		value, err := fields.next()
		if err == nil && field.text != nil {
			*field.text, err = redirectString(value)
		}
		if err != nil {
			return nil, fmt.Errorf("rdp redirection field %#x: %w", field.flag, err)
		}
		if field.opaque != nil {
			*field.opaque = bytes.Clone(value)
		}
	}
	if result.Flags&LBNoRedirect == 0 {
		for _, target := range [...]string{dns, address, netbios} {
			if target != "" {
				result.Server = target
				break
			}
		}
	}
	return &result, nil
}

type redirectFields []byte

func (f *redirectFields) next() ([]byte, error) {
	if len(*f) < 4 {
		return nil, io.ErrUnexpectedEOF
	}
	n := binary.LittleEndian.Uint32(*f)
	data := (*f)[4:]
	if uint64(n) > uint64(len(data)) {
		return nil, io.ErrUnexpectedEOF
	}
	*f = data[n:]
	return data[:n], nil
}

func redirectString(data []byte) (string, error) {
	if len(data)%2 != 0 {
		return "", errors.New("invalid UTF-16LE length")
	}
	units := make([]uint16, 0, len(data)/2)
	for len(data) > 0 {
		unit := binary.LittleEndian.Uint16(data)
		if unit == 0 {
			break
		}
		units = append(units, unit)
		data = data[2:]
	}
	return string(utf16.Decode(units)), nil
}
