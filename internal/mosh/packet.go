package mosh

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"sync"
	"time"
)

const (
	dirToClient uint64 = 1 << 63
	seqMask            = dirToClient - 1
	minDatagram        = 8 + 16 // sequence number and authentication tag
)

type packetStream struct {
	key                       *OCB
	direction, sent, received uint64
	echo                      uint16
	heard                     bool
}

func (s *packetStream) seal(f Fragment, now time.Time) []byte {
	s.sent++
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], s.direction|s.sent)
	body := make([]byte, 4, 4+fragmentHeaderSize+len(f.Payload))
	binary.BigEndian.PutUint16(body, uint16(now.UnixMilli()))
	binary.BigEndian.PutUint16(body[2:], s.echo)
	encrypted := s.key.Encrypt(nonce[:], f.appendTo(body))
	out := make([]byte, 8, 8+len(encrypted))
	copy(out, nonce[4:])
	return append(out, encrypted...)
}
func (s *packetStream) open(packet []byte) ([]byte, uint16, bool) {
	if len(packet) < minDatagram+4 {
		return nil, 0, false
	}
	header := binary.BigEndian.Uint64(packet)
	seq := header & seqMask
	if header&dirToClient == s.direction || (s.heard && seq <= s.received) {
		return nil, 0, false
	}
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], header)
	body := s.key.Decrypt(nonce[:], packet[8:])
	if body == nil {
		return nil, 0, false
	}
	s.heard = true
	s.received = seq
	s.echo = binary.BigEndian.Uint16(body)
	return body[4:], binary.BigEndian.Uint16(body[2:]), true
}

type pathTiming struct {
	average, variation, timeout time.Duration
	measured                    bool
}

func (t *pathTiming) observe(milliseconds uint16) {
	if milliseconds > 30000 {
		return
	}
	sample := time.Duration(milliseconds) * time.Millisecond
	if t.measured {
		change := sample - t.average
		t.variation += (change.Abs() - t.variation) / 4
		t.average += change / 8
	} else {
		t.measured = true
		t.average = sample
		t.variation = sample / 2
	}
	t.timeout = min(maxRTO, max(minRTO, t.average+4*t.variation))
}

var compressors = sync.Pool{New: func() any { return zlib.NewWriter(io.Discard) }}

func compressInstruction(b []byte) []byte {
	var out bytes.Buffer
	encoder := compressors.Get().(*zlib.Writer)
	encoder.Reset(&out)
	encoder.Write(b)
	encoder.Close()
	encoder.Reset(io.Discard)
	compressors.Put(encoder)
	return out.Bytes()
}
func decodeInstruction(b []byte, msg *TransportInstruction) bool {
	if len(b) == 0 {
		return false
	}
	decoder, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return false
	}
	defer decoder.Close()
	raw, err := io.ReadAll(io.LimitReader(decoder, maxReassembledSize+1))
	return err == nil && len(raw) <= maxReassembledSize && msg.Unmarshal(raw) == nil
}
