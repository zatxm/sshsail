package sec

import (
	"crypto/hmac"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

const (
	infoMouse             uint32 = 1 << 0
	infoDisableCtrlAltDel uint32 = 1 << 1
	infoAutologon         uint32 = 1 << 3
	infoUnicode           uint32 = 1 << 4
	infoMaximizeShell     uint32 = 1 << 5
	infoLogonNotify       uint32 = 1 << 6
	infoEnableWinKey      uint32 = 1 << 8
	infoRemoteAudio       uint32 = 1 << 13
	infoNoAudioPlayback   uint32 = 1 << 19
	infoAudioCapture      uint32 = 1 << 21
)

const (
	PerfDisableWallpaper uint32 = 1 << iota
	PerfDisableFullWindowDrag
	PerfDisableMenuAnimations
	PerfDisableTheming
	PerfDisablePlaybackSounds
	PerfDisableCursorShadow
	PerfDisableCursorSettings
	PerfEnableFontSmoothing
	PerfEnableDesktopComposit
)

type ClientInfo struct {
	Domain, Username, Password               string
	PerfFlags                                uint32
	AudioInput, RemoteAudio, NoAudioPlayback bool
	AutoReconnectCookie                      *AutoReconnectCookie
}

type AutoReconnectCookie struct {
	LogonID      uint32
	ServerRandom [16]byte
	ClientRandom [32]byte
}

// EncodeClientInfo joins the standard and extended Client Info structures
// (MS-RDPBCGR 2.2.1.11.1.1). Only the three logon fields contain user data.
func EncodeClientInfo(info *ClientInfo) ([]byte, error) {
	const coreHeader = 18
	const timeZoneAndSession = 172 + 4
	const addr, module = "0.0.0.0", "C:\\WINNT\\System32\\mstscax.dll"
	const extSize = 6 + 2*(len(addr)+1+len(module)+1) + timeZoneAndSession + 4 + 2
	const terminators = 5 * 2
	const cookieSize = 28
	flags := infoMouse | infoDisableCtrlAltDel | infoUnicode | infoMaximizeShell | infoEnableWinKey
	if info.Username != "" {
		flags |= infoLogonNotify
		if info.Password != "" {
			flags |= infoAutologon
		}
	}
	if info.AudioInput {
		flags |= infoAudioCapture
	}
	if info.RemoteAudio {
		flags |= infoRemoteAudio
	}
	if info.NoAudioPlayback {
		flags |= infoNoAudioPlayback
	}
	logonFields := [...]string{info.Domain, info.Username, info.Password}
	var sizes [3]int
	capacity := coreHeader + extSize + terminators
	for i, value := range logonFields {
		if len(value) > 3*255 || strings.ContainsRune(value, 0) {
			return nil, errors.New("RDP: invalid logon field")
		}
		for _, r := range value {
			sizes[i] += 2 * utf16.RuneLen(r)
		}
		if sizes[i] > 510 {
			return nil, errors.New("RDP: logon field exceeds 255 UTF-16 units")
		}
		capacity += sizes[i]
	}
	arc := info.AutoReconnectCookie
	if arc != nil {
		capacity += cookieSize
	}
	wire := make([]byte, coreHeader, capacity)
	binary.LittleEndian.PutUint32(wire[4:], flags)
	for i, value := range logonFields {
		binary.LittleEndian.PutUint16(wire[8+2*i:], uint16(sizes[i]))
		wire = appendInfoString(wire, value)
	}
	wire = append(wire, 0, 0, 0, 0) // Empty alternate shell and working directory.

	wire = binary.LittleEndian.AppendUint16(wire, 2) // AF_INET
	for _, value := range [...]string{addr, module} {
		wire = binary.LittleEndian.AppendUint16(wire, uint16(2*(len(value)+1)))
		wire = appendInfoString(wire, value)
	}
	wire = append(wire, make([]byte, timeZoneAndSession)...)
	wire = binary.LittleEndian.AppendUint32(wire, info.PerfFlags)
	if arc == nil {
		return append(wire, 0, 0), nil
	}
	wire = binary.LittleEndian.AppendUint16(wire, cookieSize)
	wire = binary.LittleEndian.AppendUint32(wire, cookieSize)
	wire = binary.LittleEndian.AppendUint32(wire, 1)
	wire = binary.LittleEndian.AppendUint32(wire, arc.LogonID)
	mac := hmac.New(md5.New, arc.ServerRandom[:])
	mac.Write(arc.ClientRandom[:])
	return mac.Sum(wire), nil
}

func appendInfoString(out []byte, value string) []byte {
	for _, r := range value {
		if r <= 0xffff {
			out = binary.LittleEndian.AppendUint16(out, uint16(r))
		} else {
			hi, lo := utf16.EncodeRune(r)
			out = binary.LittleEndian.AppendUint16(out, uint16(hi))
			out = binary.LittleEndian.AppendUint16(out, uint16(lo))
		}
	}
	return append(out, 0, 0)
}
