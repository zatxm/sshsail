package sftpclient

// One SFTP subsystem serves the browsing loop and all concurrent transfers.
// Waiters share the outcome of the same open attempt. Dropping the connection
// wakes them even if the opener is still blocked in the transport.
type subsystemOpen struct {
	done chan struct{}
	err  error
}

func (w *Worker) remote(gen uint64) (Remote, error) {
	w.mu.Lock()
	if w.generation != gen || w.closedLocked() {
		w.mu.Unlock()
		return nil, ErrCanceled
	}
	if c := w.client; c != nil {
		w.mu.Unlock()
		return c, nil
	}
	if call := w.opening; call != nil {
		w.mu.Unlock()
		<-call.done
		w.mu.Lock()
		defer w.mu.Unlock()
		if gen != w.generation {
			return nil, ErrCanceled
		}
		if call.err != nil {
			return nil, call.err
		}
		return w.client, nil
	}
	call := &subsystemOpen{done: make(chan struct{})}
	w.opening = call
	w.mu.Unlock()

	c, err := w.open()
	w.mu.Lock()
	if w.opening != call {
		w.mu.Unlock()
		if c != nil {
			_ = c.Close()
		}
		return nil, ErrCanceled
	}
	if err == nil {
		w.client = c
	}
	call.err = err
	close(call.done)
	w.opening = nil
	w.mu.Unlock()
	return c, err
}

func (w *Worker) detachLocked() Remote {
	w.generation++
	w.ids, w.idsTried = IDNames{}, false
	if call := w.opening; call != nil {
		call.err = ErrCanceled
		close(call.done)
		w.opening = nil
	}
	c := w.client
	w.client = nil
	return c
}
