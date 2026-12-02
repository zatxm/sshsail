package x224

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	TypeConnectionRequest  = 0xe0
	TypeConnectionConfirm  = 0xd0
	TypeDisconnectRequest  = 0x80
	TypeData               = 0xf0
	TypeDataAcknowledgment = 0x00
	TypeError              = 0x70
)

const (
	TypeRDPNegReq  byte = 1
	TypeRDPNegRsp  byte = 2
	TypeRDPNegFail byte = 3

	ProtocolRDP      uint32 = 0
	ProtocolSSL      uint32 = 1
	ProtocolHybrid   uint32 = 2
	ProtocolRDSTLS   uint32 = 4
	ProtocolHybridEx uint32 = 8
)

const (
	FailSSLRequiredByServer uint32 = iota + 1
	FailSSLNotAllowedByServer
	FailSSLCertNotOnServer
	FailInconsistentFlags
	FailHybridRequiredByServer
	FailSSLWithUserAuthRequired
)

const (
	connectionHeader = 7
	negotiationSize  = 8
	dataHeader       = 3
	cookiePrefix     = "Cookie: mstshash="
)

type ConnectionRequest struct {
	DestRef, SrcRef uint16
	Class           byte

	Cookie           string
	SendCookie       bool
	NegotiationFlags byte
	RequestedProtos  uint32
}

type ConnectionConfirm struct {
	DestRef, SrcRef            uint16
	Class, Type, Flags         byte
	SelectedProto, FailureCode uint32
}

// Encode writes an X.224 request followed by the optional routing cookie
// and the RDP security offer (MS-RDPBCGR 2.2.1.1).
func (r ConnectionRequest) Encode() []byte {
	includeCookie := r.SendCookie || r.Cookie != ""
	cookie := r.Cookie
	if i := strings.IndexAny(cookie, "\r\n\x00"); i >= 0 {
		cookie = cookie[:i]
	}
	maxCookie := 256 - connectionHeader - negotiationSize - len(cookiePrefix) - 2
	if len(cookie) > maxCookie {
		cookie = cookie[:maxCookie]
	}
	packetSize := connectionHeader + negotiationSize
	if includeCookie {
		packetSize += len(cookiePrefix) + len(cookie) + 2
	}
	p := make([]byte, 0, packetSize)
	p = append(p, byte(packetSize-1), TypeConnectionRequest)
	p = binary.BigEndian.AppendUint16(p, r.DestRef)
	p = binary.BigEndian.AppendUint16(p, r.SrcRef)
	p = append(p, r.Class)
	if includeCookie {
		p = append(p, cookiePrefix...)
		p = append(p, cookie...)
		p = append(p, '\r', '\n')
	}
	p = append(p, TypeRDPNegReq, r.NegotiationFlags)
	p = binary.LittleEndian.AppendUint16(p, negotiationSize)
	return binary.LittleEndian.AppendUint32(p, r.RequestedProtos)
}

func DecodeConnectionConfirm(p []byte) (*ConnectionConfirm, error) {
	if len(p) < connectionHeader || p[1]&0xf0 != TypeConnectionConfirm {
		return nil, errors.New("invalid X.224 connection confirmation")
	}
	declared := 1 + int(p[0])
	if declared != len(p) || declared < connectionHeader {
		return nil, errors.New("invalid X.224 confirmation length")
	}
	confirm := &ConnectionConfirm{
		DestRef: binary.BigEndian.Uint16(p[2:4]), SrcRef: binary.BigEndian.Uint16(p[4:6]), Class: p[6],
	}
	neg := p[connectionHeader:]
	if len(neg) == 0 {
		return confirm, nil // Classic RDP Security carries no negotiation record.
	}
	if len(neg) != negotiationSize || binary.LittleEndian.Uint16(neg[2:]) != negotiationSize {
		return nil, errors.New("invalid RDP negotiation response length")
	}
	confirm.Type, confirm.Flags = neg[0], neg[1]
	argument := binary.LittleEndian.Uint32(neg[4:])
	switch confirm.Type {
	case TypeRDPNegRsp:
		confirm.SelectedProto = argument
	case TypeRDPNegFail:
		confirm.FailureCode = argument
	default:
		return nil, fmt.Errorf("unknown RDP negotiation response %d", confirm.Type)
	}
	return confirm, nil
}

func EncodeDataTPDU(payload []byte) []byte {
	frame := make([]byte, 0, dataHeader+len(payload))
	frame = append(frame, dataHeader-1, TypeData, 0x80)
	return append(frame, payload...)
}

func DecodeDataTPDU(frame []byte) ([]byte, error) {
	if len(frame) < dataHeader || frame[1] != TypeData {
		return nil, errors.New("invalid X.224 data header")
	}
	start := 1 + int(frame[0])
	if start < dataHeader || start > len(frame) {
		return nil, errors.New("invalid X.224 data offset")
	}
	return frame[start:], nil
}

var protocolNames = [...]string{
	ProtocolRDP: "Standard RDP Security", ProtocolSSL: "TLS",
	ProtocolHybrid: "CredSSP (NLA)", ProtocolRDSTLS: "RDSTLS",
	ProtocolHybridEx: "CredSSP Extended",
}

func ProtocolName(protocol uint32) string {
	if protocol < uint32(len(protocolNames)) && protocolNames[protocol] != "" {
		return protocolNames[protocol]
	}
	return fmt.Sprintf("Unknown (0x%08X)", protocol)
}

var failureReasons = [...]string{
	FailSSLRequiredByServer:     "SSL required by server",
	FailSSLNotAllowedByServer:   "SSL not allowed by server",
	FailSSLCertNotOnServer:      "SSL certificate not on server",
	FailInconsistentFlags:       "Inconsistent flags",
	FailHybridRequiredByServer:  "CredSSP (NLA) required by server",
	FailSSLWithUserAuthRequired: "SSL with user auth required",
}

func FailureReason(code uint32) string {
	if code != 0 && code < uint32(len(failureReasons)) {
		return failureReasons[code]
	}
	return fmt.Sprintf("Unknown failure (0x%08X)", code)
}
