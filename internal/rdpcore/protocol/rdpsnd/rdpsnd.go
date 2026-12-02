// Package rdpsnd receives PCM over the RDP audio output virtual channels.
package rdpsnd

import (
	"encoding/binary"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"
)

const (
	closeMessage       = 1
	waveInfoMessage    = 2
	waveConfirmMessage = 5
	trainingMessage    = 6
	formatsMessage     = 7
	qualityMessage     = 12
	wave2Message       = 13

	headerSize         = 4
	formatListHeader   = 20
	waveFormatSize     = 18
	maxProtocolVersion = 8
)

type Output func(sampleRate uint32, channels uint16) (io.WriteCloser, error)

type Handler struct {
	open Output
	log  *slog.Logger

	mu         sync.Mutex
	send       func([]byte) error
	closed     bool
	generation uint64
	player     *playback
	pending    splitSample
	scratch    []byte // owned by the receive goroutine
}

type splitSample struct {
	size   int
	format uint16
	stamp  uint16
	block  byte
	head   [4]byte
}

func NewHandler(send func([]byte) error, output Output, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Handler{send: send, open: output, log: log}
}

func (h *Handler) SetSendFn(send func([]byte) error) {
	h.mu.Lock()
	h.send = send
	h.mu.Unlock()
}

func (h *Handler) Reset() { h.stop(false) }
func (h *Handler) Close() { h.stop(true) }

func (h *Handler) stop(closing bool) {
	h.mu.Lock()
	old := h.player
	h.player, h.pending = nil, splitSample{}
	h.generation++
	h.closed = h.closed || closing
	h.mu.Unlock()
	if old != nil {
		old.stop()
	}
}

// ProcessPDU is called by the receive loop. Sample writes run on the player.
func (h *Handler) ProcessPDU(wire []byte) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	generation, send, out := h.generation, h.send, h.player
	split := h.pending
	h.pending = splitSample{}
	h.mu.Unlock()
	now := time.Now()
	if split.size != 0 {
		if len(wire) == split.size && binary.LittleEndian.Uint32(wire) == 0 {
			if cap(h.scratch) < len(wire) {
				h.scratch = make([]byte, len(wire))
			}
			wave := h.scratch[:len(wire)]
			copy(wave, split.head[:])
			copy(wave[4:], wire[4:])
			h.accept(out, split.format, sample{wave, split.stamp, split.block, now, send})
			return
		}
		h.confirm(sample{stamp: split.stamp, block: split.block, arrived: now, send: send})
		// A missing continuation can leave a normal PDU next in the stream.
	}
	if len(wire) < headerSize {
		return
	}
	n := int(binary.LittleEndian.Uint16(wire[2:]))
	message, body := wire[0], wire[headerSize:]
	if message == waveInfoMessage {
		if len(body) < 12 || n < 12 {
			return
		}
		h.mu.Lock()
		if h.generation == generation && !h.closed {
			h.pending = splitSample{
				size: n - 8, format: binary.LittleEndian.Uint16(body[2:]),
				stamp: binary.LittleEndian.Uint16(body), block: body[4], head: [4]byte(body[8:12]),
			}
		}
		h.mu.Unlock()
		return
	}
	if n > len(body) {
		h.log.Debug("rdpsnd: truncated packet", "message", message, "size", n)
		return
	}
	body = body[:n]
	switch message {
	case formatsMessage:
		h.negotiate(generation, send, body)
	case trainingMessage:
		if len(body) >= 4 {
			h.reply(send, trainingMessage, body[:4])
		}
	case wave2Message:
		if len(body) >= 12 {
			h.accept(out, binary.LittleEndian.Uint16(body[2:]), sample{
				body[12:], binary.LittleEndian.Uint16(body), body[4], now, send,
			})
		}
	case closeMessage:
		h.Reset()
	}
}

func (h *Handler) accept(p *playback, format uint16, value sample) {
	if format != 0 || p == nil || len(value.data) == 0 || len(value.data)%p.align != 0 || !p.queue(value) {
		h.confirm(value)
	}
}

type pcm struct {
	rate     uint32
	channels uint16
}

func (f pcm) frameBytes() int     { return int(f.channels) * 2 }
func (f pcm) bytesPerSecond() int { return f.frameBytes() * int(f.rate) }

func readFormats(body []byte) (uint16, []pcm, bool) {
	if len(body) < formatListHeader {
		return 0, nil, false
	}
	u16 := binary.LittleEndian.Uint16
	count := int(u16(body[14:]))
	version := min(u16(body[17:]), maxProtocolVersion)
	wire := body[formatListHeader:]
	if count > len(wire)/waveFormatSize {
		return 0, nil, false
	}
	var supported []pcm
	for range count {
		if len(wire) < waveFormatSize {
			return 0, nil, false
		}
		n := waveFormatSize + int(u16(wire[16:]))
		if len(wire) < n {
			return 0, nil, false
		}
		f := pcm{rate: binary.LittleEndian.Uint32(wire[4:]), channels: u16(wire[2:])}
		if u16(wire) == 1 && u16(wire[14:]) == 16 &&
			f.channels >= 1 && f.channels <= 2 && f.rate >= 8000 && f.rate <= 192000 {
			supported = append(supported, f)
		}
		wire = wire[n:]
	}
	slices.SortFunc(supported, func(a, b pcm) int {
		if a.channels != b.channels {
			return int(b.channels) - int(a.channels)
		}
		return int(b.rate) - int(a.rate)
	})
	return version, slices.Compact(supported), true
}

func (h *Handler) negotiate(generation uint64, send func([]byte) error, offer []byte) {
	version, formats, ok := readFormats(offer)
	if !ok {
		h.log.Debug("rdpsnd: malformed format list")
		return
	}
	h.mu.Lock()
	if h.closed || h.generation != generation {
		h.mu.Unlock()
		return
	}
	old := h.player
	h.player = nil
	h.mu.Unlock()
	if old != nil {
		old.stop()
	}

	var selected pcm
	var device io.WriteCloser
	if h.open != nil {
		for _, f := range formats {
			var err error
			device, err = h.open(f.rate, f.channels)
			if err == nil && device != nil {
				selected = f
				break
			}
			if device != nil {
				device.Close()
				device = nil
			}
		}
	}
	h.mu.Lock()
	if h.closed || h.generation != generation {
		h.mu.Unlock()
		if device != nil {
			device.Close()
		}
		return
	}
	if device != nil {
		h.player = newPlayback(device, selected, h.confirm, h.log)
	}
	h.mu.Unlock()
	h.reply(send, formatsMessage, clientFormats(version, selected))
	if version >= 6 {
		h.reply(send, qualityMessage, []byte{2, 0, 0, 0})
	}
}

func clientFormats(version uint16, f pcm) []byte {
	var body [formatListHeader + waveFormatSize]byte
	u16, u32 := binary.LittleEndian.PutUint16, binary.LittleEndian.PutUint32
	u32(body[:], 1) // TSSNDCAPS_ALIVE
	u16(body[17:], version)
	if f.channels == 0 {
		return body[:formatListHeader]
	}
	u16(body[14:], 1)
	fmt := body[formatListHeader:]
	u16(fmt, 1) // WAVE_FORMAT_PCM
	u16(fmt[2:], f.channels)
	u32(fmt[4:], f.rate)
	u32(fmt[8:], uint32(f.bytesPerSecond()))
	u16(fmt[12:], uint16(f.frameBytes()))
	u16(fmt[14:], 16)
	return body[:]
}

func (h *Handler) confirm(v sample) {
	var body [4]byte
	stamp := v.stamp + uint16(time.Since(v.arrived)/time.Millisecond)
	binary.LittleEndian.PutUint16(body[:], stamp)
	body[2] = v.block
	h.reply(v.send, waveConfirmMessage, body[:])
}

func (h *Handler) reply(send func([]byte) error, kind byte, body []byte) {
	if send == nil {
		return
	}
	wire := make([]byte, headerSize, headerSize+len(body))
	wire[0] = kind
	binary.LittleEndian.PutUint16(wire[2:], uint16(len(body)))
	if err := send(append(wire, body...)); err != nil {
		h.log.Debug("rdpsnd: could not send reply", "message", kind, "error", err)
	}
}
