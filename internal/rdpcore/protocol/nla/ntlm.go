package nla

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rc4"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/crypto/md4"
)

const (
	ntUnicode       uint32 = 0x00000001
	ntRequestTarget uint32 = 0x00000004
	ntSign          uint32 = 0x00000010
	ntSeal          uint32 = 0x00000020
	ntV2            uint32 = 0x00000200
	ntAlwaysSign    uint32 = 0x00008000
	ntExtended      uint32 = 0x00080000
	ntVersion       uint32 = 0x02000000
	nt128           uint32 = 0x20000000
	ntKeyExchange   uint32 = 0x40000000
	nt56            uint32 = 0x80000000

	ntRequired  = ntUnicode | ntSign | ntSeal | ntExtended
	ntOffer     = ntRequired | ntRequestTarget | ntV2 | ntAlwaysSign | ntVersion | nt128 | ntKeyExchange | nt56
	ntSignature = "NTLMSSP\x00"

	avEnd       uint16 = 0
	avFlags     uint16 = 6
	avTimestamp uint16 = 7
	avTarget    uint16 = 9
	avBinding   uint16 = 10
)

var wireVersion = [8]byte{10, 0, 0x61, 0x4a, 0, 0, 0, 15}

func ntlmMessage(kind uint32, size int) []byte {
	msg := make([]byte, size)
	copy(msg, ntSignature)
	binary.LittleEndian.PutUint32(msg[8:], kind)
	return msg
}

func ntlmNegotiate() []byte {
	msg := ntlmMessage(1, 40)
	binary.LittleEndian.PutUint32(msg[12:], ntOffer)
	copy(msg[32:], wireVersion[:])
	return msg
}

func unicodeLE(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if r <= 0xffff {
			out = binary.LittleEndian.AppendUint16(out, uint16(r))
			continue
		}
		hi, lo := utf16.EncodeRune(r)
		out = binary.LittleEndian.AppendUint16(out, uint16(hi))
		out = binary.LittleEndian.AppendUint16(out, uint16(lo))
	}
	return out
}

func macMD5(key []byte, fields ...[]byte) (result [16]byte) {
	h := hmac.New(md5.New, key)
	for _, field := range fields {
		h.Write(field)
	}
	h.Sum(result[:0])
	return result
}

func responseKey(user, domain, password string) [16]byte {
	h := md4.New()
	pass := unicodeLE(password)
	h.Write(pass)
	clear(pass)
	return macMD5(h.Sum(nil), unicodeLE(strings.ToUpper(user)+domain))
}

func challengeInfo(msg []byte) ([]byte, error) {
	if len(msg) == 32 {
		return nil, nil
	}
	if len(msg) < 48 {
		return nil, errors.New("NTLM challenge has an incomplete target info descriptor")
	}
	length := uint64(binary.LittleEndian.Uint16(msg[40:]))
	if length == 0 {
		return nil, nil
	}
	offset := uint64(binary.LittleEndian.Uint32(msg[44:]))
	header := uint64(48)
	if binary.LittleEndian.Uint32(msg[20:])&ntVersion != 0 {
		header += 8
	}
	if offset < header || offset+length > uint64(len(msg)) {
		return nil, errors.New("NTLM target info lies outside the challenge payload")
	}
	return msg[offset : offset+length], nil
}

func appendAV(dst []byte, id uint16, data []byte) []byte {
	dst = binary.LittleEndian.AppendUint16(dst, id)
	dst = binary.LittleEndian.AppendUint16(dst, uint16(len(data)))
	return append(dst, data...)
}

// NTLMv2 binds the proof to the target service and TLS endpoint. Replace any
// server-supplied values for those two fields with the client's own values.
func clientTargetInfo(server []byte, target []byte, binding [16]byte) (info []byte, timestamp uint64, hasTime bool, err error) {
	info = make([]byte, 0, len(server)+len(target)+32)
	var flags uint32
	seenFlags := false
	for len(server) != 0 {
		if len(server) < 4 {
			return nil, 0, false, errors.New("incomplete NTLM target info")
		}
		id := binary.LittleEndian.Uint16(server)
		length := int(binary.LittleEndian.Uint16(server[2:]))
		server = server[4:]
		if length > len(server) {
			return nil, 0, false, errors.New("incomplete NTLM target attribute")
		}
		value := server[:length]
		server = server[length:]
		switch id {
		case avEnd:
			if length != 0 || len(server) != 0 {
				return nil, 0, false, errors.New("invalid NTLM target info terminator")
			}
		case avFlags:
			if length != 4 || seenFlags {
				return nil, 0, false, errors.New("invalid NTLM target flags")
			}
			flags = binary.LittleEndian.Uint32(value)
			seenFlags = true
		case avTimestamp:
			if length != 8 || hasTime {
				return nil, 0, false, errors.New("invalid NTLM target timestamp")
			}
			timestamp = binary.LittleEndian.Uint64(value)
			hasTime = true
			info = appendAV(info, id, value)
		case avBinding, avTarget:
		default:
			info = appendAV(info, id, value)
		}
	}
	if !hasTime {
		now := time.Now()
		timestamp = uint64(now.Unix()+11644473600)*10000000 + uint64(now.Nanosecond()/100)
	}
	info = appendAV(info, avFlags, binary.LittleEndian.AppendUint32(nil, flags|2))
	info = appendAV(info, avBinding, binding[:])
	info = appendAV(info, avTarget, target)
	return appendAV(info, avEnd, nil), timestamp, hasTime, nil
}

// buildNTLMAuth implements the NTLMv2 proof and AUTHENTICATE_MESSAGE from MS-NLMP.
func buildNTLMAuth(negotiate, challenge []byte, target, domain, user, password string, binding [16]byte) ([]byte, [16]byte, uint32, error) {
	var sessionKey [16]byte
	if len(challenge) < 32 || !bytes.HasPrefix(challenge, []byte(ntSignature)) || binary.LittleEndian.Uint32(challenge[8:]) != 2 {
		return nil, sessionKey, 0, errors.New("invalid NTLM challenge header")
	}
	flags := binary.LittleEndian.Uint32(challenge[20:]) & ntOffer
	if flags&ntRequired != ntRequired {
		return nil, sessionKey, 0, errors.New("server did not negotiate NTLM signing, sealing and extended session security")
	}
	serverInfo, err := challengeInfo(challenge)
	if err != nil {
		return nil, sessionKey, 0, err
	}
	targetName := unicodeLE(target)
	if len(targetName) > 65535 {
		return nil, sessionKey, 0, errors.New("NTLM target name is too long")
	}
	info, timestamp, hasTime, err := clientTargetInfo(serverInfo, targetName, binding)
	if err != nil {
		return nil, sessionKey, 0, err
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, sessionKey, 0, err
	}
	temp := make([]byte, 28, 32+len(info))
	temp[0], temp[1] = 1, 1
	binary.LittleEndian.PutUint64(temp[8:], timestamp)
	copy(temp[16:], nonce[:])
	temp = append(temp, info...)
	temp = binary.LittleEndian.AppendUint32(temp, 0)

	serverNonce := challenge[24:32]
	key := responseKey(user, domain, password)
	proof := macMD5(key[:], serverNonce, temp)
	ntResponse := append(proof[:16:16], temp...)
	var lmResponse [24]byte
	if !hasTime {
		lmProof := macMD5(key[:], serverNonce, nonce[:])
		copy(lmResponse[:16], lmProof[:])
		copy(lmResponse[16:], nonce[:])
	}
	sessionBase := macMD5(key[:], proof[:])
	sessionKey = sessionBase
	var encryptedKey []byte
	if flags&ntKeyExchange != 0 {
		if _, err := rand.Read(sessionKey[:]); err != nil {
			return nil, sessionKey, 0, err
		}
		cipher, _ := rc4.NewCipher(sessionBase[:])
		encryptedKey = make([]byte, len(sessionKey))
		cipher.XORKeyStream(encryptedKey, sessionKey[:])
	}

	msg := ntlmMessage(3, 88)
	binary.LittleEndian.PutUint32(msg[60:], flags)
	if flags&ntVersion != 0 {
		copy(msg[64:], wireVersion[:])
	}
	for i, data := range [][]byte{lmResponse[:], ntResponse, unicodeLE(domain), unicodeLE(user), nil, encryptedKey} {
		if len(data) > 65535 {
			return nil, sessionKey, 0, fmt.Errorf("NTLM authenticate field %d is too long", i)
		}
		field := msg[12+i*8:]
		binary.LittleEndian.PutUint16(field, uint16(len(data)))
		binary.LittleEndian.PutUint16(field[2:], uint16(len(data)))
		binary.LittleEndian.PutUint32(field[4:], uint32(len(msg)))
		msg = append(msg, data...)
	}
	mic := macMD5(sessionKey[:], negotiate, challenge, msg)
	copy(msg[72:], mic[:])
	return msg, sessionKey, flags, nil
}
