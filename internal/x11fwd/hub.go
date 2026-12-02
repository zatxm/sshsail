package x11fwd

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type Hub struct {
	mu     sync.RWMutex
	active map[[32]byte]*Grant
	slots  chan struct{}
}

func NewHub() *Hub { return &Hub{active: make(map[[32]byte]*Grant), slots: make(chan struct{}, 32)} }

type Grant struct {
	owner   *Hub
	display destination
	token   [16]byte
}

func (g *Grant) Cookie() string   { return hex.EncodeToString(g.token[:]) }
func (g *Grant) Protocol() string { return cookieProtocol }
func (g *Grant) Screen() uint32   { return g.display.screen }
func (g *Grant) Release() {
	g.owner.mu.Lock()
	delete(g.owner.active, sha256.Sum256(g.token[:]))
	g.owner.mu.Unlock()
}

func (h *Hub) Register(env Environ) (*Grant, error) {
	dst, err := resolve(env)
	if err != nil {
		return nil, err
	}
	probe, err := dst.connect(2 * time.Second)
	if err != nil {
		return nil, err
	}
	probe.Close()
	g := &Grant{owner: h, display: dst}
	if _, err = rand.Read(g.token[:]); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.active[sha256.Sum256(g.token[:])] = g
	h.mu.Unlock()
	return g, nil
}

func (h *Hub) Serve(in <-chan ssh.NewChannel) {
	for ch := range in {
		select {
		case h.slots <- struct{}{}:
			go func(req ssh.NewChannel) {
				defer func() { <-h.slots }()
				stream, requests, err := req.Accept()
				if err != nil {
					return
				}
				defer stream.Close()
				go ssh.DiscardRequests(requests)
				h.forward(stream)
			}(ch)
		default:
			ch.Reject(ssh.ResourceShortage, "X11 channel limit reached")
		}
	}
}

type greeting struct {
	header [12]byte
	order  binary.ByteOrder
}

func aligned(n int) int { return (n + 3) &^ 3 }

func (h *Hub) authorize(reader io.Reader) (greeting, *Grant, error) {
	var req greeting
	if _, err := io.ReadFull(reader, req.header[:]); err != nil {
		return req, nil, err
	}
	switch req.header[0] {
	case 'B':
		req.order = binary.BigEndian
	case 'l':
		req.order = binary.LittleEndian
	default:
		return req, nil, errors.New("invalid X11 byte order")
	}
	name, token := req.order.Uint16(req.header[6:]), req.order.Uint16(req.header[8:])
	if name != uint16(len(cookieProtocol)) || token != 16 {
		return req, nil, errors.New("X11 authorization required")
	}
	var body [36]byte // padded protocol name (20) and proxy cookie (16)
	if _, err := io.ReadFull(reader, body[:]); err != nil {
		return req, nil, err
	}
	if string(body[:name]) != cookieProtocol {
		return req, nil, errors.New("unrecognized X11 authorization protocol")
	}
	digest := sha256.Sum256(body[aligned(int(name)):])
	h.mu.RLock()
	g := h.active[digest]
	h.mu.RUnlock()
	if g == nil {
		return req, nil, errors.New("no matching X11 session")
	}
	return req, g, nil
}

func (req greeting) localSetup(secret []byte) []byte {
	protocol := ""
	if len(secret) != 0 {
		protocol = cookieProtocol
	}
	req.order.PutUint16(req.header[6:], uint16(len(protocol)))
	req.order.PutUint16(req.header[8:], uint16(len(secret)))
	packet := make([]byte, 12+aligned(len(protocol))+aligned(len(secret)))
	copy(packet, req.header[:])
	copy(packet[12:], protocol)
	copy(packet[12+aligned(len(protocol)):], secret)
	return packet
}

func (h *Hub) forward(stream ssh.Channel) {
	deadline := time.AfterFunc(10*time.Second, func() { stream.Close() })
	req, g, err := h.authorize(stream)
	if !deadline.Stop() || err != nil {
		return
	}
	local, err := g.display.connect(5 * time.Second)
	if err != nil {
		return
	}
	defer local.Close()
	if _, err = io.Copy(local, bytes.NewReader(req.localSetup(g.display.auth))); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_, err := io.Copy(local, stream)
		if end, ok := local.(interface{ CloseWrite() error }); ok && err == nil {
			end.CloseWrite()
		} else {
			local.Close()
		}
		close(done)
	}()
	_, _ = io.Copy(stream, local)
	// An X server that ended its reply stream will not process more requests.
	stream.CloseWrite()
	stream.Close()
	local.Close()
	<-done
}
