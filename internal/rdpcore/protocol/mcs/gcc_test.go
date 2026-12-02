package mcs

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestClientGCCCoreCappedUTF16AndScale(t *testing.T) {
	core := DefaultClientCoreData(1440, 960, 32, 1)
	core.ClientName = strings.Repeat("x", 14) + "🌊"
	wire := core.EncodeBlock()
	le := binary.LittleEndian
	if len(wire) != 216 || int(le.Uint16(wire[2:])) != len(wire) ||
		le.Uint16(wire[8:]) != 1440 || le.Uint16(wire[10:]) != 960 ||
		le.Uint32(wire[212:]) != 1 || !bytes.Equal(wire[52:56], []byte{0, 0, 0, 0}) {
		t.Fatalf("base core: len=%d, fields=%x", len(wire), wire)
	}
	core.ClientName = "🌊"
	core.DesktopScaleFactor, core.DeviceScaleFactor = 150, 140
	wire = core.EncodeBlock()
	if len(wire) != 234 || int(le.Uint16(wire[2:])) != len(wire) ||
		!bytes.Equal(wire[24:30], []byte{0x3c, 0xd8, 0x0a, 0xdf, 0, 0}) ||
		le.Uint32(wire[226:]) != 150 || le.Uint32(wire[230:]) != 140 {
		t.Fatalf("scaled core: len=%d, fields=%x", len(wire), wire)
	}
}

func TestDecodeServerGCCBlocks(t *testing.T) {
	message := []byte{0x04, 0x0c, 6, 0, 0xee, 3}
	core := []byte{0x01, 0x0c, 16, 0, 4, 0, 8, 0, 1, 0, 0, 0, 5, 0, 0, 0}
	unknown := []byte{0xf0, 0x0c, 6, 0, 1, 2}
	security := []byte{0x02, 0x0c, 14, 0, 2, 0, 0, 0, 3, 0, 0, 0, 8, 9}
	network := []byte{0x03, 0x0c, 12, 0, 0xeb, 3, 1, 0, 0xec, 3, 0, 0}
	wire := bytes.Join([][]byte{message, core, unknown, security, network}, nil)
	c, s, n, err := DecodeServerData(nil, wire)
	if err != nil || c == nil || c.ClientRequestedProto != 1 || c.EarlyCapabilityFlags != 5 ||
		s == nil || s.EncryptionMethod != 2 || s.EncryptionLevel != 3 ||
		n.IOChannelID != 1003 || n.MessageChannelID != 1006 || len(n.ChannelIDs) != 1 || n.ChannelIDs[0] != 1004 {
		t.Fatalf("server blocks: %+v %+v %+v %v", c, s, n, err)
	}
	clear(wire)
	if !bytes.Equal(s.RawData, []byte{8, 9}) {
		t.Fatal("security data aliases the receive buffer")
	}
	for _, malformed := range [][]byte{
		append(bytes.Clone(network), 1), network[:len(network)-1],
		bytes.Join([][]byte{network, network}, nil), bytes.Join([][]byte{network, {4, 12, 6, 0, 0xeb, 3}}, nil),
		{3, 12, 8, 0, 0xeb, 3, 1, 0},
	} {
		if _, _, _, err := DecodeServerData(nil, malformed); err == nil {
			t.Errorf("accepted invalid server data %x", malformed)
		}
	}
}
