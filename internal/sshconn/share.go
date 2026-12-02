package sshconn

import (
	"context"
	"errors"
	"slices"
)

var ErrNotShareable = errors.New("sshconn: the connection cannot be shared")

// Share gives a new tab its own lifecycle while sharing the established
// transport. The final tab closes the connection.
func (conn *Conn) Share(notify func()) (*Conn, error) {
	owner := conn.transport()
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.client == nil || owner.terminated || owner.ctx.Err() != nil || conn.ctx.Err() != nil {
		return nil, ErrNotShareable
	}
	if !owner.retired && owner.status.Phase != PhaseConnected {
		return nil, ErrNotShareable
	}
	config := owner.config
	config.Notify = notify
	sharedStatus := owner.status
	sharedStatus.Phase = PhaseConnected
	sharedStatus.Version = 1
	sharedStatus.Attempt = 0
	sharedStatus.IdentityPath = ""
	sharedStatus.Questions = nil
	sharedStatus.Skipped = nil
	sharedStatus.Err = nil
	view := &Conn{
		config: config, done: make(chan struct{}),
		status: sharedStatus, owner: owner, client: owner.client, probes: owner.probes,
	}
	view.ctx, view.cancel = context.WithCancel(context.Background())
	owner.shares = append(owner.shares, view)
	return view, nil
}

func (conn *Conn) Shared() bool {
	if conn.owner != nil {
		return true
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return len(conn.shares) != 0
}

func (conn *Conn) releaseTab() {
	if conn.owner != nil {
		conn.cancel()
		conn.owner.detachShare(conn)
		conn.endShare(nil)
		return
	}

	conn.mu.Lock()
	if conn.retired || conn.terminated {
		conn.mu.Unlock()
		return
	}
	retire := len(conn.shares) > 0 && conn.client != nil
	if retire {
		conn.retired = true
		conn.status.Phase, conn.status.Err = PhaseClosed, nil
		conn.status.Version++
	} else {
		conn.terminated = true
	}
	conn.mu.Unlock()

	if retire {
		conn.notify()
		conn.finish()
	} else {
		conn.cancel()
	}
}

func (conn *Conn) detachShare(view *Conn) {
	conn.mu.Lock()
	index := slices.Index(conn.shares, view)
	last := false
	if index >= 0 {
		conn.shares = slices.Delete(conn.shares, index, index+1)
		last = conn.retired && len(conn.shares) == 0
		if last {
			conn.terminated = true
		}
	}
	conn.mu.Unlock()
	if last {
		conn.cancel()
	}
}

func (conn *Conn) endShare(err error) {
	refused := err != nil && conn.probeState().refused()
	conn.mu.Lock()
	if conn.status.Phase == PhaseClosed {
		conn.mu.Unlock()
		return
	}
	conn.client = nil
	conn.status.Phase, conn.status.Err, conn.status.ProbeRefused = PhaseClosed, err, refused
	conn.status.Version++
	conn.mu.Unlock()
	conn.cancel()
	conn.notify()
	conn.finish()
}

func (conn *Conn) endShares(err error) {
	conn.mu.Lock()
	conn.terminated = true
	active := conn.shares
	conn.shares = nil
	conn.mu.Unlock()
	for _, view := range active {
		view.endShare(err)
	}
}
