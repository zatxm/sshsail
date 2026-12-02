package sshconn

import (
	"context"
	"errors"
	"net"
)

type listenResult struct {
	listener net.Listener
	err      error
}

// A port forward opens through an SSH global request. It has no request-level
// cancellation once sent, so the worker retains its slot until any late
// listener has been released.
func (c *Conn) ListenContext(ctx context.Context, network, address string, check func(net.Listener) error) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	transport := c.Client()
	if transport == nil {
		return nil, errors.New("sshconn: not connected")
	}
	if c.ctx != nil {
		cancelCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(c.ctx, cancel)
		defer cancel()
		defer stop()
		if c.ctx.Err() != nil {
			cancel()
		}
		ctx = cancelCtx
	}
	root := c.transport()
	root.mu.Lock()
	if root.listenPending == nil {
		root.listenPending = make(chan struct{}, 1)
	}
	slot := root.listenPending
	root.mu.Unlock()
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	completed := make(chan listenResult)
	go func() {
		defer func() { <-slot }()
		if ctx.Err() != nil {
			return
		}
		listener, err := transport.Listen(network, address)
		if err == nil && ctx.Err() == nil && check != nil {
			err = check(listener)
		}
		if ctx.Err() == nil {
			result := listenResult{err: err}
			if err == nil {
				result.listener = listener
			}
			select {
			case completed <- result:
				if result.listener != nil {
					return
				}
			case <-ctx.Done():
			}
		}
		if listener != nil {
			_ = listener.Close()
		}
	}()
	select {
	case result := <-completed:
		return result.listener, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
