package rdp

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestStaticChannelAllocatesOnlyForBytesReceived(t *testing.T) {
	c := &Client{channelMap: map[uint16]string{1004: "virtual"}}
	var got []byte
	c.registerChannelHandler("virtual", func(_ uint16, data []byte) { got = bytes.Clone(data) })
	fragment := func(total, flags uint32, data string) {
		header := make([]byte, 8)
		binary.LittleEndian.PutUint32(header, total)
		binary.LittleEndian.PutUint32(header[4:], flags)
		c.handleVirtualChannelData(1004, append(header, data...))
	}
	fragment(maxChannelMessage, channelFirst, "hi")
	if c.vcReassemblyTotal > 16 || got != nil {
		t.Fatalf("allocated %d bytes for two received bytes", c.vcReassemblyTotal)
	}
	fragment(4, channelFirst, "ab")
	fragment(4, channelLast, "cd")
	if string(got) != "abcd" || c.vcReassemblyTotal != 0 {
		t.Fatalf("reassembled %q, outstanding memory %d", got, c.vcReassemblyTotal)
	}
	fragment(5, channelFirst, "abc")
	fragment(5, channelLast, "def")
	if string(got) != "abcd" || c.vcReassemblyTotal != 0 {
		t.Fatalf("inconsistent fragment was delivered or retained")
	}
}
