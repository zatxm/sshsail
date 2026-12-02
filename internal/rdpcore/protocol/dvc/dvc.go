package dvc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"sync"
)

const (
	CmdCreate    byte = 1
	CmdDataFirst byte = 2
	CmdData      byte = 3
	CmdClose     byte = 4
	CmdCaps      byte = 5
)

const (
	maxWirePDU    = 1600
	maxMessage    = 64 << 20
	maxSpare      = 1 << 20
	maxChannels   = 256
	maxVersion    = 2 // Compression in version 3 requires additional codecs.
	statusFailure = uint32(0xc0000001)
)

var errClosed = errors.New("rdp dynamic channel is closed")

type DynChannel struct {
	ID   uint32
	Name string

	data    func([]byte)
	opened  func()
	closed  func()
	reject  bool
	pending partialMessage
}

type partialMessage struct {
	left     uint32
	reserved uint32
	bytes    []byte
}

// SetHandler registers a synchronous callback. Its bytes are valid until it returns.
func (channel *DynChannel) SetHandler(fn func([]byte)) { channel.data = fn }
func (channel *DynChannel) OnOpen(fn func())           { channel.opened = fn }
func (channel *DynChannel) OnClose(fn func())          { channel.closed = fn }
func (channel *DynChannel) Reject()                    { channel.reject = true }

// Handler multiplexes uncompressed MS-RDPEDYC messages. A receive loop
// calls ProcessPDU; SendData and CloseChannel are safe from other goroutines.
type Handler struct {
	mu        sync.Mutex
	channels  map[uint32]*DynChannel
	version   uint16
	reserved  uint32
	spare     []byte // One reusable receive buffer for fragmented messages.
	onChannel func(string, *DynChannel)

	writeMu sync.Mutex
	send    func([]byte) error
	chunk   int
	logger  *slog.Logger
}

func NewHandler(send func([]byte) error, log *slog.Logger, maxPayload int) *Handler {
	if maxPayload <= 0 || maxPayload > maxWirePDU {
		maxPayload = maxWirePDU
	}
	return &Handler{send: send, logger: log, chunk: maxPayload, channels: make(map[uint32]*DynChannel)}
}

func (h *Handler) OnChannel(fn func(string, *DynChannel)) {
	h.mu.Lock()
	h.onChannel = fn
	h.mu.Unlock()
}

func (h *Handler) ProcessPDU(packet []byte) {
	if len(packet) == 0 {
		return
	}
	header := packet[0]
	op := header >> 4
	if op == CmdCaps {
		h.negotiate(packet)
		return
	}
	id, size := decodeNumber(packet[1:], header&3)
	if size == 0 {
		return
	}
	body := packet[1+size:]
	switch op {
	case CmdCreate:
		h.openChannel(header&3, id, body)
	case CmdDataFirst, CmdData:
		h.receive(id, op, header>>2&3, body)
	case CmdClose:
		h.writeMu.Lock()
		h.mu.Lock()
		channel := h.drop(id)
		h.mu.Unlock()
		var err error
		if channel != nil {
			err = h.writeClose(id)
		}
		h.writeMu.Unlock()
		if err != nil {
			h.report(err)
		}
		if channel != nil && channel.closed != nil {
			channel.closed()
		}
	}
}

func (h *Handler) negotiate(packet []byte) {
	if len(packet) < 4 {
		return
	}
	version := min(binary.LittleEndian.Uint16(packet[2:]), maxVersion)
	if version == 0 {
		return
	}
	response := [4]byte{CmdCaps << 4, 0, byte(version), 0}
	h.writeMu.Lock()
	err := h.send(response[:])
	h.writeMu.Unlock()
	if err != nil {
		h.report(err)
		return
	}
	h.mu.Lock()
	h.version = version
	h.mu.Unlock()
}

func (h *Handler) openChannel(idWidth byte, id uint32, body []byte) {
	name, _, ok := bytes.Cut(body, []byte{0})
	if !ok || len(name) == 0 || len(name) > 255 {
		return
	}
	channel := &DynChannel{ID: id, Name: string(name)}
	h.mu.Lock()
	callback := h.onChannel
	channel.reject = h.channels[id] != nil || len(h.channels) >= maxChannels
	h.mu.Unlock()
	if !channel.reject && callback != nil {
		callback(channel.Name, channel)
	}

	var wire [9]byte
	response := append(wire[:0], CmdCreate<<4|idWidth)
	response = appendNumber(response, id, idWidth)
	var status uint32
	if channel.reject {
		status = statusFailure
	}
	response = binary.LittleEndian.AppendUint32(response, status)
	h.writeMu.Lock()
	err := h.send(response)
	if err == nil && !channel.reject {
		h.mu.Lock()
		h.channels[id] = channel
		h.mu.Unlock()
	}
	h.writeMu.Unlock()
	if err != nil {
		h.report(err)
		return
	}
	if !channel.reject && channel.opened != nil {
		channel.opened()
	}
}

func (h *Handler) receive(id uint32, op, lengthWidth byte, payload []byte) {
	h.mu.Lock()
	channel := h.channels[id]
	if channel == nil || channel.data == nil {
		h.mu.Unlock()
		return
	}
	if op == CmdDataFirst {
		total, n := decodeNumber(payload, lengthWidth)
		h.clearMessage(channel)
		if n == 0 || uint64(len(payload)-n) > uint64(total) {
			h.mu.Unlock()
			return
		}
		payload = payload[n:]
		if uint64(len(payload)) < uint64(total) {
			channel.pending.left = total
			if total <= maxMessage-h.reserved {
				h.reserved += total
				channel.pending.reserved = total
				channel.pending.bytes, h.spare = h.spare, nil
			}
		}
	}
	var reusable bool
	message := &channel.pending
	if message.left > 0 {
		if uint64(len(payload)) > uint64(message.left) {
			h.clearMessage(channel)
			h.mu.Unlock()
			return
		}
		message.left -= uint32(len(payload))
		if message.reserved > 0 {
			message.bytes = append(message.bytes, payload...)
		}
		if message.left > 0 {
			h.mu.Unlock()
			return
		}
		payload = message.bytes
		reusable = message.reserved > 0
		h.clearMessage(channel)
		if !reusable {
			h.mu.Unlock()
			return
		}
	}
	deliver := channel.data
	h.mu.Unlock()
	deliver(payload)
	if reusable && cap(payload) <= maxSpare {
		h.mu.Lock()
		if cap(payload) > cap(h.spare) {
			h.spare = payload[:0]
		}
		h.mu.Unlock()
	}
}

func (h *Handler) clearMessage(channel *DynChannel) {
	h.reserved -= channel.pending.reserved
	channel.pending = partialMessage{}
}

func (h *Handler) drop(id uint32) *DynChannel {
	channel := h.channels[id]
	if channel != nil {
		h.clearMessage(channel)
		delete(h.channels, id)
	}
	return channel
}

func (h *Handler) SendData(id uint32, payload []byte) error {
	if len(payload) > maxMessage {
		return errors.New("rdp dynamic channel message exceeds the send limit")
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	h.mu.Lock()
	channel := h.channels[id]
	h.mu.Unlock()
	if channel == nil {
		return errClosed
	}

	idWidth := numberWidth(id)
	var header [9]byte
	prefix := appendNumber(append(header[:0], CmdData<<4|idWidth), id, idWidth)
	if len(prefix)+len(payload) <= h.chunk {
		frame := make([]byte, 0, len(prefix)+len(payload))
		frame = append(frame, prefix...)
		return h.send(append(frame, payload...))
	}

	size := uint32(len(payload))
	lengthWidth := numberWidth(size)
	first := appendNumber(prefix, size, lengthWidth)
	first[0] = CmdDataFirst<<4 | lengthWidth<<2 | idWidth
	if len(first) >= h.chunk {
		return errors.New("rdp dynamic channel PDU too small for its header")
	}
	// The transport consumes each frame synchronously, so every fragment
	// can use the same scratch buffer.
	frame := make([]byte, 0, h.chunk)
	head := first
	for len(payload) != 0 {
		take := min(h.chunk-len(head), len(payload))
		frame = append(frame[:0], head...)
		frame = append(frame, payload[:take]...)
		if err := h.send(frame); err != nil {
			return err
		}
		payload = payload[take:]
		prefix[0] = CmdData<<4 | idWidth
		head = prefix
	}
	return nil
}

func (h *Handler) CloseChannel(id uint32) error {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	h.mu.Lock()
	channel := h.drop(id)
	h.mu.Unlock()
	if channel == nil {
		return nil
	}
	return h.writeClose(id)
}

func (h *Handler) writeClose(id uint32) error {
	width := numberWidth(id)
	var packet [5]byte
	frame := appendNumber(append(packet[:0], CmdClose<<4|width), id, width)
	return h.send(frame)
}

func numberWidth(value uint32) byte {
	switch {
	case value <= 0xff:
		return 0
	case value <= 0xffff:
		return 1
	default:
		return 2
	}
}

func decodeNumber(packet []byte, width byte) (uint32, int) {
	if width >= 3 || len(packet) < 1<<width {
		return 0, 0
	}
	switch width {
	case 0:
		return uint32(packet[0]), 1
	case 1:
		return uint32(binary.LittleEndian.Uint16(packet)), 2
	default:
		return binary.LittleEndian.Uint32(packet), 4
	}
}

func appendNumber(dst []byte, value uint32, width byte) []byte {
	switch width {
	case 0:
		return append(dst, byte(value))
	case 1:
		return binary.LittleEndian.AppendUint16(dst, uint16(value))
	default:
		return binary.LittleEndian.AppendUint32(dst, value)
	}
}

func (h *Handler) report(err error) {
	if h.logger != nil {
		h.logger.Debug("RDP dynamic channel response failed", "error", err)
	}
}

func (h *Handler) Version() uint16 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.version
}

func (h *Handler) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return fmt.Sprintf("DVC(version=%d, channels=%d)", h.version, len(h.channels))
}
