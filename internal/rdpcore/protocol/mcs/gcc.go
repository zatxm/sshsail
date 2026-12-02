package mcs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"unicode/utf16"
)

// GCC data block types — client to server
const (
	ClientCoreDataType     uint16 = 0xC001
	ClientSecurityDataType uint16 = 0xC002
	ClientNetworkDataType  uint16 = 0xC003
	ClientClusterDataType  uint16 = 0xC004
	ClientMonitorDataType  uint16 = 0xC005
)

// GCC data block types — server to client
const (
	ServerCoreDataType     uint16 = 0x0C01
	ServerSecurityDataType uint16 = 0x0C02
	ServerNetworkDataType  uint16 = 0x0C03
)

// RDP version constants
const (
	VersionRDP4  uint32 = 0x00080001
	VersionRDP5  uint32 = 0x00080004
	VersionRDP10 uint32 = 0x00080005
	VersionRDP61 uint32 = 0x00080006
)

// Color depth constants
const (
	ColorDepthRNS_UD_COLOR_4BPP  uint16 = 0xCA00
	ColorDepthRNS_UD_COLOR_8BPP  uint16 = 0xCA01
	ColorDepthRNS_UD_COLOR_16BPP uint16 = 0xCA02
	ColorDepthRNS_UD_COLOR_24BPP uint16 = 0xCA03
)

// High color depth constants
const (
	HighColor4BPP  uint16 = 0x0004
	HighColor8BPP  uint16 = 0x0008
	HighColor15BPP uint16 = 0x000F
	HighColor16BPP uint16 = 0x0010
	HighColor24BPP uint16 = 0x0018
)

// Supported color depth flags
const (
	SupportColor24BPP uint16 = 0x0001
	SupportColor16BPP uint16 = 0x0002
	SupportColor15BPP uint16 = 0x0004
	SupportColor32BPP uint16 = 0x0008
)

// Early capability flags
const (
	EarlyCapSupportErrInfoPDU        uint16 = 0x0001
	EarlyCapWant32BPPSession         uint16 = 0x0002
	EarlyCapSupportStatusInfoPDU     uint16 = 0x0004
	EarlyCapStrongAsymmetricKeys     uint16 = 0x0008
	EarlyCapValidConnectionType      uint16 = 0x0020
	EarlyCapSupportMonitorLayout     uint16 = 0x0040
	EarlyCapSupportNetCharAutodetect uint16 = 0x0080
	EarlyCapSupportDynvcGfxProtocol  uint16 = 0x0100
)

// Keyboard types
const (
	KeyboardIBMPC     uint32 = 0x00000001
	KeyboardIBMAT     uint32 = 0x00000002
	KeyboardJapan     uint32 = 0x00000003
	KeyboardEnhanced  uint32 = 0x00000004
	KeyboardNokia1050 uint32 = 0x00000005
	KeyboardNokia9140 uint32 = 0x00000006
	KeyboardJapanese  uint32 = 0x00000007
)

// Connection type constants
const (
	ConnectionTypeModem      uint8 = 0x01
	ConnectionTypeBroadLow   uint8 = 0x02
	ConnectionTypeSatellite  uint8 = 0x03
	ConnectionTypeBroadHigh  uint8 = 0x04
	ConnectionTypeWAN        uint8 = 0x05
	ConnectionTypeLAN        uint8 = 0x06
	ConnectionTypeAutoDetect uint8 = 0x07
)

// SAS (Secure Attention Sequence) constant
const SASSequenceRDP uint16 = 0xAA03

// Channel option flags
const (
	ChannelOptionInitialized  uint32 = 0x80000000
	ChannelOptionEncryptRDP   uint32 = 0x40000000
	ChannelOptionEncryptSC    uint32 = 0x20000000
	ChannelOptionEncryptCS    uint32 = 0x10000000
	ChannelOptionPriHigh      uint32 = 0x08000000
	ChannelOptionPriMed       uint32 = 0x04000000
	ChannelOptionPriLow       uint32 = 0x02000000
	ChannelOptionCompressRDP  uint32 = 0x00800000
	ChannelOptionCompress     uint32 = 0x00400000
	ChannelOptionShowProtocol uint32 = 0x00200000
)

const (
	clientMessageChannelType uint16 = 0xc006
	serverMessageChannelType uint16 = 0x0c04

	RedirectionSupported          uint32 = 1
	RedirectedSessionIDFieldValid uint32 = 2
	RedirectionVersion5           uint32 = 4
	MonitorPrimary                uint32 = 1
)

type ClientCoreData struct {
	Version                                                    uint32
	DesktopWidth, DesktopHeight, ColorDepth, SASSequence       uint16
	KeyboardLayout, ClientBuild                                uint32
	ClientName                                                 string
	KeyboardType, KeyboardSubType, KeyboardFunctionKey         uint32
	ImeFileName                                                string
	PostBeta2ColorDepth, ClientProductID                       uint16
	SerialNumber                                               uint32
	HighColorDepth, SupportedColorDepths, EarlyCapabilityFlags uint16
	ClientDigProductID                                         string
	ConnectionType, Pad1Octet                                  uint8
	ServerSelectedProtocol                                     uint32
	DesktopPhysicalWidth, DesktopPhysicalHeight                uint32
	DesktopOrientation                                         uint16
	DesktopScaleFactor, DeviceScaleFactor                      uint32
}

func (c *ClientCoreData) EncodeBlock() []byte {
	size := 212
	if c.DesktopScaleFactor != 0 {
		size += 18
	}
	block := newGCCBlock(ClientCoreDataType, size)
	payload := block[4:]
	u16, u32 := binary.LittleEndian.PutUint16, binary.LittleEndian.PutUint32
	u32(payload, c.Version)
	for i, n := range [...]uint16{c.DesktopWidth, c.DesktopHeight, c.ColorDepth, c.SASSequence} {
		u16(payload[4+2*i:], n)
	}
	u32(payload[12:], c.KeyboardLayout)
	u32(payload[16:], c.ClientBuild)
	putGCCString(payload[20:52], c.ClientName)
	u32(payload[52:], c.KeyboardType)
	u32(payload[56:], c.KeyboardSubType)
	u32(payload[60:], c.KeyboardFunctionKey)
	putGCCString(payload[64:128], c.ImeFileName)
	u16(payload[128:], c.PostBeta2ColorDepth)
	u16(payload[130:], c.ClientProductID)
	u32(payload[132:], c.SerialNumber)
	u16(payload[136:], c.HighColorDepth)
	u16(payload[138:], c.SupportedColorDepths)
	u16(payload[140:], c.EarlyCapabilityFlags)
	putGCCString(payload[142:206], c.ClientDigProductID)
	payload[206], payload[207] = c.ConnectionType, c.Pad1Octet
	u32(payload[208:], c.ServerSelectedProtocol)
	if c.DesktopScaleFactor != 0 {
		u32(payload[212:], c.DesktopPhysicalWidth)
		u32(payload[216:], c.DesktopPhysicalHeight)
		u16(payload[220:], c.DesktopOrientation)
		u32(payload[222:], c.DesktopScaleFactor)
		u32(payload[226:], c.DeviceScaleFactor)
	}
	return block
}

func putGCCString(field []byte, s string) {
	usable := field[:len(field)-2]
	for _, ch := range s {
		if ch == 0 || len(usable) < 2 {
			break
		}
		if ch <= 0xffff {
			binary.LittleEndian.PutUint16(usable, uint16(ch))
			usable = usable[2:]
			continue
		}
		if len(usable) < 4 {
			break
		}
		high, low := utf16.EncodeRune(ch)
		binary.LittleEndian.PutUint16(usable, uint16(high))
		binary.LittleEndian.PutUint16(usable[2:], uint16(low))
		usable = usable[4:]
	}
}

func DefaultClientCoreData(width, height, depth uint16, selectedProtocol uint32) *ClientCoreData {
	c := &ClientCoreData{
		Version: VersionRDP5, DesktopWidth: width, DesktopHeight: height,
		ColorDepth: ColorDepthRNS_UD_COLOR_8BPP, SASSequence: SASSequenceRDP,
		KeyboardLayout: 0x0409, ClientBuild: 2600, ClientName: "SshSail", KeyboardType: KeyboardEnhanced,
		KeyboardFunctionKey: 12, PostBeta2ColorDepth: ColorDepthRNS_UD_COLOR_24BPP,
		ClientProductID: 1, HighColorDepth: HighColor24BPP,
		SupportedColorDepths: SupportColor24BPP | SupportColor16BPP | SupportColor15BPP | SupportColor32BPP,
		EarlyCapabilityFlags: EarlyCapSupportErrInfoPDU | EarlyCapStrongAsymmetricKeys | EarlyCapValidConnectionType,
		ConnectionType:       ConnectionTypeLAN, ServerSelectedProtocol: selectedProtocol,
	}
	switch depth {
	case 8:
		c.HighColorDepth, c.PostBeta2ColorDepth = HighColor8BPP, ColorDepthRNS_UD_COLOR_8BPP
	case 15, 16:
		c.HighColorDepth, c.PostBeta2ColorDepth = depth, ColorDepthRNS_UD_COLOR_16BPP
	case 32:
		c.EarlyCapabilityFlags |= EarlyCapWant32BPPSession
	}
	return c
}

type ClientSecurityData struct {
	EncryptionMethods, ExtEncryptionMethods uint32
}

func (c *ClientSecurityData) EncodeBlock() []byte {
	return twoFieldBlock(ClientSecurityDataType, c.EncryptionMethods, c.ExtEncryptionMethods)
}

type ClientClusterData struct {
	Flags, RedirectedSessionID uint32
}

func (c *ClientClusterData) EncodeBlock() []byte {
	return twoFieldBlock(ClientClusterDataType, c.Flags, c.RedirectedSessionID)
}

func EncodeClientMessageChannel() []byte { return newGCCBlock(clientMessageChannelType, 4) }

func twoFieldBlock(kind uint16, first, second uint32) []byte {
	data := newGCCBlock(kind, 8)
	binary.LittleEndian.PutUint32(data[4:], first)
	binary.LittleEndian.PutUint32(data[8:], second)
	return data
}

type MonitorDef struct {
	Left, Top, Right, Bottom int32
	Flags                    uint32
}

type ClientMonitorData struct{ Monitors []MonitorDef }

func (c *ClientMonitorData) EncodeBlock() []byte {
	data := newGCCBlock(ClientMonitorDataType, 8+20*len(c.Monitors))
	binary.LittleEndian.PutUint32(data[8:], uint32(len(c.Monitors)))
	for i, m := range c.Monitors {
		off := 12 + 20*i
		for j, n := range [...]uint32{uint32(m.Left), uint32(m.Top), uint32(m.Right), uint32(m.Bottom), m.Flags} {
			binary.LittleEndian.PutUint32(data[off+4*j:], n)
		}
	}
	return data
}

type ChannelDef struct {
	Name    string
	Options uint32
}

type ClientNetworkData struct{ Channels []ChannelDef }

func (c *ClientNetworkData) EncodeBlock() []byte {
	data := newGCCBlock(ClientNetworkDataType, 4+12*len(c.Channels))
	binary.LittleEndian.PutUint32(data[4:], uint32(len(c.Channels)))
	for i, ch := range c.Channels {
		start := 8 + 12*i
		copy(data[start:start+7], ch.Name) // Leave the eighth byte for NUL.
		binary.LittleEndian.PutUint32(data[start+8:], ch.Options)
	}
	return data
}

func newGCCBlock(kind uint16, size int) []byte {
	data := make([]byte, 4+size)
	binary.LittleEndian.PutUint16(data, kind)
	binary.LittleEndian.PutUint16(data[2:], uint16(len(data)))
	return data
}

type ServerCoreData struct {
	Version, ClientRequestedProto, EarlyCapabilityFlags uint32
}

type ServerSecurityData struct {
	EncryptionMethod, EncryptionLevel uint32
	RawData                           []byte
}

type ServerNetworkData struct {
	IOChannelID      uint16
	ChannelIDs       []uint16
	MessageChannelID uint16
}

func DecodeServerData(_ *slog.Logger, data []byte) (*ServerCoreData, *ServerSecurityData, *ServerNetworkData, error) {
	var core *ServerCoreData
	var security *ServerSecurityData
	var network *ServerNetworkData
	var message uint16
	var haveMessage bool
	for len(data) > 0 {
		if len(data) < 4 {
			return nil, nil, nil, errors.New("gcc: incomplete server block header")
		}
		kind := binary.LittleEndian.Uint16(data)
		size := int(binary.LittleEndian.Uint16(data[2:]))
		if size < 4 || size > len(data) {
			return nil, nil, nil, fmt.Errorf("gcc: invalid server block length for %#x", kind)
		}
		block := data[4:size]
		data = data[size:]
		switch kind {
		case ServerCoreDataType:
			if len(block) < 4 || core != nil {
				return nil, nil, nil, errors.New("gcc: invalid server core block")
			}
			core = &ServerCoreData{Version: binary.LittleEndian.Uint32(block)}
			if len(block) >= 8 {
				core.ClientRequestedProto = binary.LittleEndian.Uint32(block[4:])
			}
			if len(block) >= 12 {
				core.EarlyCapabilityFlags = binary.LittleEndian.Uint32(block[8:])
			}
		case ServerSecurityDataType:
			if len(block) < 8 || security != nil {
				return nil, nil, nil, errors.New("gcc: invalid server security block")
			}
			security = &ServerSecurityData{
				EncryptionMethod: binary.LittleEndian.Uint32(block),
				EncryptionLevel:  binary.LittleEndian.Uint32(block[4:]),
				RawData:          bytes.Clone(block[8:]),
			}
		case ServerNetworkDataType:
			if len(block) < 4 || network != nil {
				return nil, nil, nil, errors.New("gcc: invalid server network block")
			}
			count := int(binary.LittleEndian.Uint16(block[2:]))
			if count > (len(block)-4)/2 {
				return nil, nil, nil, errors.New("gcc: missing server channel IDs")
			}
			network = &ServerNetworkData{IOChannelID: binary.LittleEndian.Uint16(block), ChannelIDs: make([]uint16, count)}
			for i := range network.ChannelIDs {
				network.ChannelIDs[i] = binary.LittleEndian.Uint16(block[4+2*i:])
			}
		case serverMessageChannelType:
			if len(block) != 2 || haveMessage {
				return nil, nil, nil, errors.New("gcc: invalid server message channel")
			}
			message = binary.LittleEndian.Uint16(block)
			haveMessage = true
		}
	}
	if network == nil || network.IOChannelID == 0 {
		return nil, nil, nil, errors.New("gcc: no server I/O channel")
	}
	if message != 0 && (message == network.IOChannelID || slices.Contains(network.ChannelIDs, message)) {
		return nil, nil, nil, errors.New("gcc: the message channel overlaps another channel")
	}
	network.MessageChannelID = message
	return core, security, network, nil
}
