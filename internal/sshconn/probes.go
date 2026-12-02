package sshconn

import (
	"sync"
	"time"
)

const auxiliaryProbeSettle = 250 * time.Millisecond
const auxiliaryProbeWindow = 3 * time.Second

// A transport can go away in response to an optional request made to the
// server. Let requests already in flight report their results before the UI
// classifies the disconnect.
type auxiliaryProbes struct {
	mu        sync.Mutex
	inFlight  int
	lastError time.Time
	progress  chan struct{}
}

func newAuxiliaryProbes() *auxiliaryProbes { return &auxiliaryProbes{progress: make(chan struct{}, 1)} }
func (p *auxiliaryProbes) begin() {
	p.mu.Lock()
	p.inFlight++
	p.mu.Unlock()
}
func (p *auxiliaryProbes) end(err error) {
	p.mu.Lock()
	if err != nil {
		p.lastError = time.Now()
	}
	p.inFlight--
	p.mu.Unlock()
	select {
	case p.progress <- struct{}{}:
	default:
	}
}
func (p *auxiliaryProbes) settle(limit time.Duration) bool {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		pending, recent := p.snapshot()
		if recent || pending == 0 {
			return recent
		}
		select {
		case <-p.progress:
		case <-deadline.C:
			return p.refused()
		}
	}
}
func (p *auxiliaryProbes) snapshot() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inFlight, time.Since(p.lastError) <= auxiliaryProbeWindow
}
func (p *auxiliaryProbes) refused() bool {
	_, ok := p.snapshot()
	return ok
}
func (c *Conn) probeState() *auxiliaryProbes { return c.transport().probes }
