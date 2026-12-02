package mcs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/ber"
)

const (
	TagConnectInitial  = 101
	TagConnectResponse = 102

	DomainMCSPDUErectDomainRequest          byte = 0x04
	DomainMCSPDUAttachUserRequest           byte = 0x28
	DomainMCSPDUAttachUserConfirm           byte = 0x2c
	DomainMCSPDUChannelJoinRequest          byte = 0x38
	DomainMCSPDUChannelJoinConfirm          byte = 0x3c
	DomainMCSPDUDisconnectProviderUltimatum byte = 0x20
	DomainMCSPDUSendDataRequest             byte = 0x64
	DomainMCSPDUSendDataIndication          byte = 0x68

	firstUserID = 1001
	maxPERSize  = 16383
)

var errPERSize = errors.New("mcs: value exceeds the RDP PER length limit")

type ConnectInitial struct {
	CallingDomainSelector, CalledDomainSelector            []byte
	UpwardFlag                                             bool
	TargetParameters, MinimumParameters, MaximumParameters ber.DomainParameters
	UserData                                               []byte
}

func (ci *ConnectInitial) Encode() []byte {
	var body, envelope bytes.Buffer
	// Writes to bytes.Buffer always complete.
	ber.WriteOctetString(&body, ci.CallingDomainSelector)
	ber.WriteOctetString(&body, ci.CalledDomainSelector)
	ber.WriteBoolean(&body, ci.UpwardFlag)
	for _, p := range [...]ber.DomainParameters{ci.TargetParameters, ci.MinimumParameters, ci.MaximumParameters} {
		ber.WriteDomainParameters(&body, p)
	}
	ber.WriteOctetString(&body, ci.UserData)
	ber.WriteTag(&envelope, ber.ClassApplication, ber.Constructed, TagConnectInitial)
	ber.WriteLength(&envelope, body.Len())
	envelope.Write(body.Bytes())
	return envelope.Bytes()
}

type ConnectResponse struct {
	Result, CalledConnectID int
	DomainParameters        ber.DomainParameters
	UserData                []byte
}

func DecodeConnectResponse(_ *slog.Logger, frame []byte) (*ConnectResponse, error) {
	reader := bytes.NewReader(frame)
	body, err := readBERBody(reader, frame, ber.ClassApplication, true, TagConnectResponse)
	if err != nil {
		return nil, fmt.Errorf("mcs connect response: %w", err)
	}
	reader.Reset(body)

	var response ConnectResponse
	if response.Result, err = ber.ReadEnumerated(reader); err != nil {
		return nil, fmt.Errorf("mcs connect result: %w", err)
	}
	if response.CalledConnectID, err = ber.ReadInteger(reader); err != nil {
		return nil, fmt.Errorf("mcs connect ID: %w", err)
	}
	if response.DomainParameters, err = ber.ReadDomainParameters(reader); err != nil {
		return nil, fmt.Errorf("mcs domain parameters: %w", err)
	}
	data, err := readBERBody(reader, body, ber.ClassUniversal, false, ber.TagOctetString)
	if err != nil {
		return nil, fmt.Errorf("mcs connect user data: %w", err)
	}
	response.UserData = bytes.Clone(data)
	return &response, nil
}

func readBERBody(r *bytes.Reader, packet []byte, class byte, compound bool, number int) ([]byte, error) {
	actualClass, actualCompound, actualNumber, err := ber.ReadTag(r)
	if err != nil {
		return nil, err
	}
	if actualClass != class || actualCompound != compound || actualNumber != number {
		return nil, fmt.Errorf("unexpected BER type: class %d, constructed %t, number %d", actualClass, actualCompound, actualNumber)
	}
	size, err := ber.ReadLength(r)
	if err != nil {
		return nil, err
	}
	if size > r.Len() {
		return nil, io.ErrUnexpectedEOF
	}
	start := len(packet) - r.Len()
	return packet[start : start+size], nil
}

// GCC ConnectData identifies ITU-T T.124 with OID 0.0.20.124.0.1.
const gccIdentifier = "\x00\x05\x00\x14\x7c\x00\x01"
const gccRequestFields = "\x00\x08\x00\x10\x00\x01\xc0\x00Duca"

func EncodeGCCConferenceCreateRequest(blocks []byte) ([]byte, error) {
	fieldSize := 1
	if len(blocks) >= 128 {
		fieldSize++
	}
	innerSize := len(gccRequestFields) + fieldSize + len(blocks)
	if innerSize > maxPERSize {
		return nil, errPERSize
	}
	out := make([]byte, 0, len(gccIdentifier)+2+innerSize)
	out = append(out, gccIdentifier...)
	out = appendPERSize(out, innerSize)
	out = append(out, gccRequestFields...)
	out = appendPERSize(out, len(blocks))
	return append(out, blocks...), nil
}

func DecodeGCCConferenceCreateResponse(packet []byte) ([]byte, error) {
	if !bytes.HasPrefix(packet, []byte(gccIdentifier)) {
		return nil, errors.New("gcc: unexpected ConnectData key")
	}
	// Servers may send a fixed connectPDU length regardless of its actual size.
	// The user-data length at the end is authoritative.
	_, body, err := perSize(packet[len(gccIdentifier):])
	if err != nil {
		return nil, err
	}
	if len(body) < 3 || body[0] != 0x14 {
		return nil, errors.New("gcc: expected ConferenceCreateResponse with user data")
	}
	tagSize, body, err := perSize(body[3:])
	if err != nil || tagSize > len(body) {
		return nil, io.ErrUnexpectedEOF
	}
	body = body[tagSize:]
	// Successful conference creation, one present H.221 value keyed by McDn.
	const rdServerData = "\x00\x01\xc0\x00McDn"
	if !bytes.HasPrefix(body, []byte(rdServerData)) {
		return nil, errors.New("gcc: server did not send the McDn data set")
	}
	return perPayload(body[len(rdServerData):])
}

func appendPERSize(dst []byte, size int) []byte {
	if size < 128 {
		return append(dst, byte(size))
	}
	return append(dst, 0x80|byte(size>>8), byte(size))
}

func perSize(p []byte) (int, []byte, error) {
	if len(p) == 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	if p[0] < 128 {
		return int(p[0]), p[1:], nil
	}
	if p[0]&0x40 != 0 {
		return 0, nil, errPERSize
	}
	if len(p) < 2 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return int(binary.BigEndian.Uint16(p) & maxPERSize), p[2:], nil
}

func perPayload(p []byte) ([]byte, error) {
	n, data, err := perSize(p)
	if err != nil {
		return nil, err
	}
	if n > len(data) {
		return nil, io.ErrUnexpectedEOF
	}
	return data[:n], nil
}
