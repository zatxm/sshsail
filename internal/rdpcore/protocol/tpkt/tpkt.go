package tpkt

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
)

const (
	Version       = 3
	HeaderSize    = 4
	MaxPacketSize = 1<<16 - 1
)

type PacketType uint8

const (
	PacketTPKT PacketType = iota
	PacketFastPath
)

// Conn reads one TPKT or RDP fast-path frame at a time. ReadPacket borrows
// its data; the initial handshake uses Read when it needs an owned buffer.
type Conn struct {
	socketMu sync.RWMutex
	socket   net.Conn
	log      *slog.Logger

	header [HeaderSize]byte
	input  []byte

	writeMu sync.Mutex
	packet  []byte
}

func NewConn(socket net.Conn, log *slog.Logger) *Conn {
	return &Conn{socket: socket, log: log}
}

func (c *Conn) Read() ([]byte, error) {
	socket := c.GetTCPConn()
	if _, err := io.ReadFull(socket, c.header[:]); err != nil {
		return nil, fmt.Errorf("read TPKT header: %w", err)
	}
	size, err := payloadSize(c.header)
	if err != nil {
		return nil, err
	}
	return c.readBody(socket, make([]byte, size), PacketTPKT)
}

func payloadSize(header [HeaderSize]byte) (int, error) {
	if header[0] != Version {
		return 0, fmt.Errorf("unexpected TPKT version %d", header[0])
	}
	total := int(binary.BigEndian.Uint16(header[2:]))
	if total < HeaderSize {
		return 0, fmt.Errorf("invalid TPKT length %d", total)
	}
	return total - HeaderSize, nil
}

func (c *Conn) ReadPacket() (PacketType, byte, []byte, error) {
	socket := c.GetTCPConn()
	if _, err := io.ReadFull(socket, c.header[:2]); err != nil {
		return 0, 0, nil, fmt.Errorf("read RDP packet header: %w", err)
	}
	kind, action := PacketTPKT, c.header[0]
	var size int
	if action == Version {
		if _, err := io.ReadFull(socket, c.header[2:]); err != nil {
			return 0, 0, nil, fmt.Errorf("read TPKT length: %w", err)
		}
		var err error
		size, err = payloadSize(c.header)
		if err != nil {
			return 0, 0, nil, err
		}
	} else {
		kind = PacketFastPath
		total, used := int(c.header[1]), 2
		if total&128 != 0 {
			if _, err := io.ReadFull(socket, c.header[2:3]); err != nil {
				return 0, 0, nil, fmt.Errorf("read RDP fast-path length: %w", err)
			}
			total, used = (total&127)<<8|int(c.header[2]), 3
		}
		size = total - used
		if size < 0 {
			return 0, 0, nil, fmt.Errorf("invalid RDP fast-path length %d", total)
		}
	}
	if cap(c.input) < size {
		c.input = make([]byte, size)
	}
	payload, err := c.readBody(socket, c.input[:size], kind)
	return kind, action, payload, err
}

func (c *Conn) readBody(socket net.Conn, dst []byte, kind PacketType) ([]byte, error) {
	if _, err := io.ReadFull(socket, dst); err != nil {
		return nil, fmt.Errorf("read RDP packet body: %w", err)
	}
	if c.log != nil {
		c.log.LogAttrs(context.Background(), slog.LevelDebug, "RDP packet received", slog.Int("kind", int(kind)), slog.Int("bytes", len(dst)))
	}
	return dst, nil
}

func (c *Conn) Write(payload []byte) error {
	if len(payload) > MaxPacketSize-HeaderSize {
		return errors.New("TPKT payload exceeds frame size")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	frame := append(c.packet[:0], Version, 0, 0, 0)
	frame = append(frame, payload...)
	binary.BigEndian.PutUint16(frame[2:], uint16(len(frame)))
	c.packet = frame
	return writePacket(c.GetTCPConn(), frame)
}

func (c *Conn) WriteDirect(frame []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writePacket(c.GetTCPConn(), frame)
}

func writePacket(socket net.Conn, frame []byte) error {
	for len(frame) > 0 {
		n, err := socket.Write(frame)
		if err != nil {
			return fmt.Errorf("write RDP packet: %w", err)
		}
		if n <= 0 || n > len(frame) {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}

func (c *Conn) Close() error         { return c.GetTCPConn().Close() }
func (c *Conn) LocalAddr() net.Addr  { return c.GetTCPConn().LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr { return c.GetTCPConn().RemoteAddr() }

func (c *Conn) GetTCPConn() net.Conn {
	c.socketMu.RLock()
	defer c.socketMu.RUnlock()
	return c.socket
}

func (c *Conn) SetTCPConn(socket net.Conn) {
	c.socketMu.Lock()
	c.socket = socket
	c.socketMu.Unlock()
}
