package mosh

import (
	"encoding/base64"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

type InputID uint64

type Config struct {
	Conn       net.PacketConn
	Server     net.Addr
	Key        string
	Cols, Rows int
	Notify     func()
}

const (
	inputLimit  = 256 << 10
	actionLimit = 4096
	outputLimit = 1 << 20
)

type receipt struct {
	revision uint64
	input    InputID
}

// Only the socket loop touches the protocol. The lock covers messages crossing
// the UI boundary, including the deadline that wakes a sleeping reader.
type Client struct {
	socket  net.PacketConn
	address net.Addr
	notify  func()
	done    chan struct{}
	mu      sync.Mutex
	room    *sync.Cond
	closing bool
	failure error
	heard   time.Time
	output  []byte

	queue                               []UserInstruction
	ready                               time.Time
	queuedBytes, sentBytes, sentActions int
	latest, applied                     InputID
}

func Dial(config Config) (*Client, error) {
	if config.Conn == nil {
		return nil, errors.New("mosh: missing UDP socket")
	}
	if config.Server == nil {
		config.Conn.Close()
		return nil, errors.New("mosh: missing server address")
	}
	key, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(config.Key, "="))
	if err != nil {
		config.Conn.Close()
		return nil, errors.New("mosh: invalid session key encoding")
	}
	cipher, err := NewOCB(key)
	clear(key)
	if err != nil {
		config.Conn.Close()
		return nil, err
	}
	if config.Rows <= 0 || config.Cols <= 0 {
		config.Cols, config.Rows = 80, 24
	}
	c := &Client{socket: config.Conn, address: config.Server, notify: config.Notify, done: make(chan struct{})}
	c.room = sync.NewCond(&c.mu)
	c.Resize(config.Cols, config.Rows)
	go c.serve(newProtocol(cipher, config.Cols, config.Rows, time.Now()))
	return c, nil
}

// Only the first edit in a batch has to interrupt ReadFrom. Later edits join
// the same revision until its send deadline.
func (c *Client) scheduleLocked() {
	if c.ready.IsZero() {
		now := time.Now()
		c.ready = now.Add(batchDelay)
		c.socket.SetReadDeadline(now)
	}
}

func (c *Client) SendInput(data []byte) InputID {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(data) == 0 || c.closing || len(data) > inputLimit-c.queuedBytes-c.sentBytes || len(c.queue)+c.sentActions >= actionLimit {
		return 0
	}
	c.latest++
	c.queue = append(c.queue, UserInstruction{Keys: slices.Clone(data)})
	c.queuedBytes += len(data)
	c.scheduleLocked()
	return c.latest
}

func (c *Client) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return
	}
	size := UserInstruction{Width: int32(cols), Height: int32(rows)}
	if n := len(c.queue); n > 0 && c.queue[n-1].Width > 0 {
		c.queue[n-1] = size
	} else {
		c.queue = append(c.queue, size)
	}
	c.scheduleLocked()
}

func (c *Client) LastRecv() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.heard
}

func (c *Client) AckedInput() InputID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.applied
}

func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failure
}

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Drain(dst []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.output) == 0 {
		return dst
	}
	if dst == nil {
		dst, c.output = c.output, nil
	} else {
		dst = append(dst, c.output...)
		c.output = c.output[:0]
	}
	c.room.Signal()
	return dst
}

func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closing {
		c.closing = true
		c.room.Signal()
		c.socket.SetReadDeadline(time.Now())
	}
}

func (c *Client) signal() {
	if c.notify != nil {
		c.notify()
	}
}

func (c *Client) serve(p *protocol) {
	var err error
	defer func() {
		c.socket.Close()
		c.mu.Lock()
		c.closing = true
		c.failure = err
		c.queue = nil
		c.mu.Unlock()
		close(c.done)
		c.signal()
	}()
	var buf [65536]byte
	var delivered []receipt
	var linger time.Time
	for {
		c.mu.Lock()
		for len(c.output) >= outputLimit && !c.closing {
			c.room.Wait()
		}
		now := time.Now()
		if c.closing {
			if !p.wire.heard {
				c.mu.Unlock()
				return
			}
			p.close(now)
		}
		if p.accepted == p.serial {
			c.sentActions, c.sentBytes = 0, 0
			if !c.closing && !p.peerClosed && len(c.queue) > 0 && !now.Before(c.ready) {
				p.startBatch(MarshalUserMessage(c.queue), now)
				if c.queuedBytes > 0 {
					delivered = append(delivered, receipt{p.serial, c.latest})
					if len(delivered) > 1024 {
						delivered = delivered[1:]
					}
				}
				c.sentActions, c.sentBytes = len(c.queue), c.queuedBytes
				clear(c.queue)
				c.queue = c.queue[:0]
				c.queuedBytes = 0
				c.ready = time.Time{}
			}
		}
		c.mu.Unlock()

		for _, packet := range p.outgoing(now) {
			_, _ = c.socket.WriteTo(packet, c.address)
		}
		if p.finished {
			return
		}
		if p.peerClosed && linger.IsZero() {
			linger = now.Add(responseDelay)
		}
		if !linger.IsZero() && !now.Before(linger) {
			return
		}
		deadline := earlier(p.next(), linger)
		c.mu.Lock()
		if c.closing && p.closeBy.IsZero() {
			deadline = now
		}
		if !c.closing && !p.peerClosed && p.accepted == p.serial {
			deadline = earlier(deadline, c.ready)
		}
		c.socket.SetReadDeadline(deadline)
		c.mu.Unlock()
		n, _, readErr := c.socket.ReadFrom(buf[:])
		if readErr != nil {
			var netErr net.Error
			switch {
			case errors.As(readErr, &netErr) && netErr.Timeout():
			case errors.Is(readErr, syscall.ECONNREFUSED), errors.Is(readErr, syscall.ECONNRESET):
				time.Sleep(responseDelay)
			case errors.Is(readErr, net.ErrClosed):
				return
			default:
				err = readErr
				return
			}
			continue
		}
		output := p.incoming(buf[:n], time.Now())
		c.mu.Lock()
		c.heard = p.lastPacket
		previous := c.applied
		for len(delivered) > 0 && delivered[0].revision <= p.display.echo {
			c.applied = delivered[0].input
			delivered = delivered[1:]
		}
		c.output = append(c.output, output...)
		changed := previous != c.applied || len(output) > 0
		c.mu.Unlock()
		if changed {
			c.signal()
		}
	}
}
