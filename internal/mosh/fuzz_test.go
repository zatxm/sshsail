package mosh

import (
	"testing"
	"time"
)

// Exercise both wire directions and the authenticated instruction decoder.
// The input is untrusted even when delivered by a peer holding the session key.
func FuzzSSPWire(f *testing.F) {
	f.Add([]byte{})
	f.Add(MarshalHostMessage([]HostInstruction{{Hoststring: []byte("字"), EchoAckNum: 17}}))
	f.Add(TransportInstruction{ProtocolVersion: 2, NewNum: 3}.Marshal())
	key, err := NewOCB(make([]byte, 16))
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 64<<10 {
			return
		}
		p := newProtocol(key, 8, 2, time.Time{})
		now := time.Unix(123, 0)
		p.incoming(b, now)
		_, _ = UnmarshalFragment(b)
		_, _ = UnmarshalHostMessage(b)
		_, _ = unmarshalUserMessage(b)
		peer := packetStream{key: key, direction: dirToClient}
		for _, frag := range Fragmentize(1, compressInstruction(b)) {
			p.incoming(peer.seal(frag, now), now)
		}
		if len(p.history) > historyLimit {
			t.Fatal("unbounded history")
		}
	})
}
