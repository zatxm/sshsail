package mosh

import (
	"time"

	"github.com/zatxm/sshsail/internal/term"
)

const (
	minRTO        = 50 * time.Millisecond
	maxRTO        = time.Second
	idleInterval  = 3 * time.Second
	batchDelay    = 8 * time.Millisecond
	responseDelay = 100 * time.Millisecond
	closeLimit    = 5 * time.Second
	endState      = ^uint64(0)
	historyLimit  = 64
)

// An outstanding user state has exactly one immutable base. Retransmission
// updates the packet sequence and acknowledgement, but never repeats the input
// as a new state. Ack-only packets refer to themselves and carry no input.
type protocol struct {
	wire                             packetStream
	fragments                        FragmentAssembler
	rtt                              pathTiming
	serial, accepted, batchID        uint64
	payload                          []byte
	retry, heartbeat, reply, closeBy time.Time
	finished, peerClosed             bool

	history          map[uint64]snapshot
	display          snapshot
	displayID, floor uint64
	lastPacket       time.Time
}

func newProtocol(key *OCB, cols, rows int, now time.Time) *protocol {
	return &protocol{
		wire:      packetStream{key: key},
		rtt:       pathTiming{average: time.Second, timeout: maxRTO},
		heartbeat: now.Add(idleInterval),
		history:   map[uint64]snapshot{0: {grid: term.New(cols, rows, 0)}},
	}
}

func (p *protocol) startBatch(diff []byte, now time.Time) {
	p.serial++
	p.payload = diff
	p.retry = now
}

func (p *protocol) close(now time.Time) {
	if p.closeBy.IsZero() {
		p.closeBy = now.Add(closeLimit)
		p.retry = now
	}
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

func (p *protocol) next() time.Time {
	if p.peerClosed {
		return p.reply
	}
	if !p.closeBy.IsZero() {
		return earlier(p.retry, p.closeBy)
	}
	return earlier(p.heartbeat, earlier(p.retry, p.reply))
}

func (p *protocol) outgoing(now time.Time) [][]byte {
	due := p.next()
	if due.IsZero() || now.Before(due) || p.finished {
		return nil
	}
	ack := p.displayID
	m := TransportInstruction{ProtocolVersion: 2, OldNum: p.serial, NewNum: p.serial, ThrowawayNum: p.accepted}
	switch {
	case p.peerClosed:
		ack = endState
	case !p.closeBy.IsZero():
		if !now.Before(p.closeBy) {
			p.finished = true
			return nil
		}
		m.OldNum, m.NewNum = p.accepted, endState
		p.retry = now.Add(min(250*time.Millisecond, max(20*time.Millisecond, p.rtt.average/2)))
	case len(p.payload) > 0 && !now.Before(p.retry):
		m.OldNum, m.Diff = p.accepted, p.payload
		p.retry = now.Add(p.rtt.timeout)
	}
	m.AckNum = ack
	p.reply = time.Time{}
	p.heartbeat = now.Add(idleInterval)
	p.batchID++
	fragments := Fragmentize(p.batchID, compressInstruction(m.Marshal()))
	packets := make([][]byte, 0, len(fragments))
	for _, fragment := range fragments {
		packets = append(packets, p.wire.seal(fragment, now))
	}
	return packets
}

func (p *protocol) incoming(wire []byte, now time.Time) []byte {
	raw, echo, ok := p.wire.open(wire)
	if !ok {
		return nil
	}
	p.lastPacket = now
	if echo != 0 && echo != 0xffff {
		p.rtt.observe(uint16(now.UnixMilli()) - echo)
	}
	f, err := UnmarshalFragment(raw)
	if err != nil {
		return nil
	}
	var msg TransportInstruction
	if !decodeInstruction(p.fragments.Add(f), &msg) || msg.ProtocolVersion != 2 {
		return nil
	}
	if msg.AckNum == endState && !p.closeBy.IsZero() {
		p.finished = true
	}
	if msg.AckNum == p.serial && p.accepted != p.serial {
		p.accepted = p.serial
		p.payload = nil
		if p.closeBy.IsZero() {
			p.retry = time.Time{}
		}
	}
	if msg.NewNum == endState {
		p.reply = now
		if p.peerClosed {
			return nil
		}
		p.peerClosed = true
		base, ok := p.history[msg.OldNum]
		if !ok {
			base = p.display
		}
		if base.grid == nil || len(msg.Diff) == 0 {
			return nil
		}
		end, ok := base.advance(msg.Diff)
		if !ok {
			return nil
		}
		return p.present(end)
	}
	if p.peerClosed {
		return nil
	}
	base, ok := p.history[msg.OldNum]
	if !ok || msg.OldNum > msg.NewNum || msg.ThrowawayNum > msg.OldNum {
		return nil
	}
	if msg.ThrowawayNum > p.floor {
		p.floor = msg.ThrowawayNum
		for n := range p.history {
			if n < p.floor {
				delete(p.history, n)
			}
		}
	}
	if _, exists := p.history[msg.NewNum]; exists {
		// A repeated data frame often means our last ACK was lost.
		if len(msg.Diff) > 0 {
			p.reply = earlier(p.reply, now.Add(responseDelay))
		}
		return nil
	}
	if len(p.history) >= historyLimit {
		return nil
	}
	image, valid := base.advance(msg.Diff)
	if !valid {
		return nil
	}
	p.history[msg.NewNum] = image
	if msg.NewNum <= p.displayID {
		return nil
	}
	p.displayID = msg.NewNum
	p.reply = earlier(p.reply, now.Add(responseDelay))
	return p.present(image)
}

func (p *protocol) present(image snapshot) []byte {
	b := image.render(p.display)
	p.display = image
	return b
}
