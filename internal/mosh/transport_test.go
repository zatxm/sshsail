package mosh

import (
	"bytes"
	"testing"
	"time"
)

func TestRevisionLossReorderingAndExpiry(t *testing.T) {
	key, err := NewOCB(make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(42, 0)
	p := newProtocol(key, 30, 4, now)
	peer := packetStream{key: key, direction: dirToClient}
	var id uint64
	receive := func(msg TransportInstruction) []byte {
		id++
		msg.ProtocolVersion = 2
		var vt []byte
		for _, f := range Fragmentize(id, compressInstruction(msg.Marshal())) {
			vt = append(vt, p.incoming(peer.seal(f, now), now)...)
		}
		return vt
	}
	text := func(base, rev, drop uint64, s string) []byte {
		return receive(TransportInstruction{OldNum: base, NewNum: rev, ThrowawayNum: drop, Diff: MarshalHostMessage([]HostInstruction{{Hoststring: []byte(s), EchoAckNum: -1}})})
	}
	p.startBatch([]byte("unacknowledged"), now)
	first := p.outgoing(now)
	if len(first) != 1 || p.serial != 1 {
		t.Fatal("initial send")
	}
	now = now.Add(responseDelay)
	if vt := text(0, 2, 0, "two"); !bytes.Contains(vt, []byte("two")) {
		t.Fatal("first display", string(vt))
	}
	now = now.Add(responseDelay)
	if len(p.outgoing(now)) != 1 {
		t.Fatal("screen change not acknowledged")
	}
	if !p.next().Equal(time.Unix(42, 0).Add(maxRTO)) {
		t.Fatal("display ACK postponed retransmission", p.next())
	}
	now = p.next()
	resent := p.outgoing(now)
	if len(resent) != 1 || p.serial != 1 || bytes.Equal(first[0], resent[0]) {
		t.Fatal("retry must reuse revision but renew nonce")
	}
	if vt := text(0, 1, 0, "one"); len(vt) != 0 || p.displayID != 2 {
		t.Fatal("late frame replaced display")
	}
	if vt := text(1, 3, 1, "more"); len(vt) == 0 || len(p.history) != 3 {
		t.Fatal("cannot branch from a late revision")
	}
	if vt := text(0, 4, 1, "stale"); len(vt) != 0 || p.displayID != 3 {
		t.Fatal("expired revision accepted")
	}
	receive(TransportInstruction{OldNum: 3, NewNum: 3, AckNum: 1})
	if p.payload != nil || p.accepted != 1 || !p.retry.IsZero() {
		t.Fatal("input not retired")
	}
	now = now.Add(time.Second)
	p.close(now)
	if len(p.outgoing(now)) != 1 || len(p.outgoing(now)) != 0 {
		t.Fatal("shutdown retries without waiting")
	}
	p.outgoing(now.Add(closeLimit))
	if !p.finished {
		t.Fatal("unacknowledged shutdown did not end")
	}
}
