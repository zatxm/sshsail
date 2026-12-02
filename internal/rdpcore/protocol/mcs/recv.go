package mcs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
)

func PDUType(data []byte) byte {
	if len(data) == 0 {
		return 0
	}
	return data[0] & 0xfc
}

func EncodeErectDomainRequest() []byte {
	return []byte{DomainMCSPDUErectDomainRequest, 1, 0, 1, 0}
}

func EncodeAttachUserRequest() []byte {
	return []byte{DomainMCSPDUAttachUserRequest}
}

func DecodeAttachUserConfirm(_ *slog.Logger, data []byte) (uint16, error) {
	fields, err := successfulConfirm(data, DomainMCSPDUAttachUserConfirm, 2)
	if err != nil {
		return 0, fmt.Errorf("mcs attach user: %w", err)
	}
	if encoded := binary.BigEndian.Uint16(fields); encoded <= 65535-firstUserID {
		return encoded + firstUserID, nil
	}
	return 0, errors.New("mcs attach user: invalid user ID")
}

func EncodeChannelJoinRequest(userID, channelID uint16) []byte {
	out := []byte{DomainMCSPDUChannelJoinRequest, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(out[1:], userID-firstUserID)
	binary.BigEndian.PutUint16(out[3:], channelID)
	return out
}

func DecodeChannelJoinConfirm(_ *slog.Logger, data []byte) (uint16, error) {
	fields, err := successfulConfirm(data, DomainMCSPDUChannelJoinConfirm, 6)
	if err != nil {
		return 0, fmt.Errorf("mcs join channel: %w", err)
	}
	return binary.BigEndian.Uint16(fields[4:]), nil
}

func successfulConfirm(data []byte, expected byte, fields int) ([]byte, error) {
	if len(data) < 2 {
		return nil, io.ErrUnexpectedEOF
	}
	if PDUType(data) != expected {
		return nil, fmt.Errorf("unexpected PDU %#x", data[0])
	}
	if data[1] != 0 {
		return nil, fmt.Errorf("server returned result %d", data[1])
	}
	if len(data) < 2+fields {
		return nil, io.ErrUnexpectedEOF
	}
	return data[2 : 2+fields], nil
}

func EncodeSendDataRequest(userID, channelID uint16, payload []byte) ([]byte, error) {
	if len(payload) > maxPERSize {
		return nil, errPERSize
	}
	if userID < firstUserID {
		return nil, errors.New("mcs: invalid send data initiator")
	}
	data := make([]byte, 6, 8+len(payload))
	data[0] = DomainMCSPDUSendDataRequest
	binary.BigEndian.PutUint16(data[1:], userID-firstUserID)
	binary.BigEndian.PutUint16(data[3:], channelID)
	data[5] = 0x70 // High priority, one complete MCS segment.
	data = appendPERSize(data, len(payload))
	return append(data, payload...), nil
}

func DecodeSendDataIndication(_ *slog.Logger, packet []byte) (uint16, []byte, error) {
	if len(packet) < 7 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	if PDUType(packet) != DomainMCSPDUSendDataIndication {
		return 0, nil, fmt.Errorf("mcs: expected Send Data Indication, got %#x", packet[0])
	}
	data, err := perPayload(packet[6:])
	if err != nil {
		return 0, nil, fmt.Errorf("mcs indication length: %w", err)
	}
	return binary.BigEndian.Uint16(packet[3:]), data, nil
}

func DecodeDisconnectProviderUltimatum(_ *slog.Logger, data []byte) (int, error) {
	if len(data) < 2 {
		return 0, io.ErrUnexpectedEOF
	}
	if PDUType(data) != DomainMCSPDUDisconnectProviderUltimatum {
		return 0, fmt.Errorf("mcs: expected Disconnect Provider, got %#x", data[0])
	}
	return int(data[0]&3)*2 + int(data[1]>>7), nil
}
