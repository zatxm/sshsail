package rdp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func TestNetworkMeasurements(t *testing.T) {
	probe := &Client{}
	start := time.Unix(10, 0)
	handle := func(packet []byte, now time.Time) []byte {
		t.Helper()
		reply, _, err := probe.autodetect.handle(packet, now)
		if err != nil {
			t.Fatal(err)
		}
		return reply.wire[:reply.size]
	}
	if got := handle([]byte{6, 0, 0xa2, 0x23, 1, 0x10}, start); !bytes.Equal(got, []byte{6, 1, 0xa2, 0x23, 0, 0}) {
		t.Fatalf("RTT request: %x", got)
	}
	handle([]byte{6, 0, 1, 0, 0x14, 0x10}, start)
	if err := probe.autodetect.received(300); err != nil {
		t.Fatal(err)
	}
	handle([]byte{8, 0, 2, 0, 2, 0, 2, 0, 11, 12}, start)
	end := start.Add(34 * time.Millisecond)
	reply := handle([]byte{8, 0, 3, 0, 0x2b, 0, 1, 0, 9}, end)
	if len(reply) != 14 || binary.LittleEndian.Uint16(reply[2:]) != 3 ||
		binary.LittleEndian.Uint16(reply[4:]) != 3 ||
		binary.LittleEndian.Uint32(reply[6:]) != 34 ||
		binary.LittleEndian.Uint32(reply[10:]) != 19 {
		t.Fatalf("connect-time measurement: %x", reply)
	}
	handle([]byte{6, 0, 4, 0, 0x14, 0}, start)
	if err := probe.autodetect.received(300); err != nil {
		t.Fatal(err)
	}
	reply = handle([]byte{6, 0, 5, 0, 0x29, 0x04}, end)
	if len(reply) != 14 || binary.LittleEndian.Uint16(reply[4:]) != 0x0b ||
		binary.LittleEndian.Uint32(reply[10:]) != 300 {
		t.Fatalf("continuous measurement: %x", reply)
	}
	handle([]byte{14, 0, 6, 0, 0x40, 0x08, 1, 0, 0, 0, 25, 0, 0, 0}, end)
	if rtt, sampled := probe.NetworkRTT(); rtt != 25*time.Millisecond || !sampled.Equal(end) {
		t.Fatalf("unexpected sample: %v at %v", rtt, sampled)
	}
	if _, _, err := probe.autodetect.handle([]byte{18, 0, 0, 0, 0xc0, 8}, end); !errors.Is(err, errNetworkRequest) {
		t.Fatalf("truncated result: %v", err)
	}
}
