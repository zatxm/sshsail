package sftpclient

import (
	"errors"
	"io"
	"slices"
	"sync/atomic"
	"time"
)

const (
	DefaultParallel       = 2
	MaxParallel           = 6
	rateWindow            = 400 * time.Millisecond
	progressFrameInterval = time.Second / 60
)

type TransferState uint8

const (
	TransferQueued TransferState = iota + 1
	TransferRunning
	TransferCompleted
	TransferFailed
	TransferCanceled
	TransferPaused
	TransferInterrupted
)

// TransferSnapshot is a point-in-time copy. QueueOrder sorts attempts from
// separate hosts even when the system clock returns the same timestamp.
type TransferSnapshot struct {
	ID                      uint64
	Operation               Operation
	Source, Destination     string
	Recursive               bool
	State                   TransferState
	FilesDone, FilesTotal   int
	BytesDone, BytesTotal   int64
	SourceModTime           time.Time
	BytesPerSecond, Resumed int64
	Error                   string
	Retryable               bool
	QueuedAt                time.Time
	QueueOrder              uint64
	StartedAt, FinishedAt   time.Time
}

var transferQueueOrder atomic.Uint64

// A slot stays occupied until the copy returns, including while it is paused or
// unwinding a cancellation. History and pending work share a bounded FIFO.
type transferRecord struct {
	request        request
	snapshot       TransferSnapshot
	active         bool
	canceledByUser bool
	conflict       bool
	source         io.Closer
	rateAt         time.Time
	rateBytes      int64
	rate           float64
}

func (s TransferState) ended() bool {
	switch s {
	case TransferCompleted, TransferFailed, TransferInterrupted, TransferCanceled:
		return true
	}
	return false
}

func (w *Worker) removeLocked(job *transferRecord) {
	i := slices.Index(w.transfers, job)
	w.transfers = slices.Delete(w.transfers, i, i+1)
	delete(w.byID, job.request.id)
}

func (w *Worker) Upload(local, remote string) bool {
	_, ok := w.QueueUpload(local, remote, false, ExistingReplace)
	return ok
}

func (w *Worker) Download(remote, local string) bool {
	_, ok := w.QueueDownload(remote, local, false, ExistingReplace)
	return ok
}

func (w *Worker) QueueUpload(local, remote string, directory bool, policy ExistingPolicy) (uint64, bool) {
	return w.enqueueTransfer(request{operation: OperationUpload, remote: remote, local: local, policy: policy, recursive: directory})
}

// QueueUploadNewOrEmptyDirectory accepts a missing or empty destination and
// returns a conflict when the destination already contains entries.
func (w *Worker) QueueUploadNewOrEmptyDirectory(local, remote string) (uint64, bool) {
	return w.enqueueTransfer(request{operation: OperationUpload, remote: remote, local: local, policy: ExistingFail, recursive: true, requireDirectory: true})
}

// QueueRebuildUploadDirectory replaces the directory identified by a confirmed
// conflict. The worker checks the path again before deleting any contents.
func (w *Worker) QueueRebuildUploadDirectory(local, remote string, conflict *ConflictError) (uint64, bool) {
	if conflict == nil || !conflict.IsDirectory() {
		return 0, false
	}
	return w.enqueueTransfer(request{operation: OperationUpload, remote: remote, local: local, policy: ExistingFail,
		recursive: true, requireDirectory: true, rebuildDirectory: conflict.directory})
}

func (w *Worker) QueueDownload(remote, local string, directory bool, policy ExistingPolicy) (uint64, bool) {
	return w.enqueueTransfer(request{operation: OperationDownload, remote: remote, local: local, policy: policy, recursive: directory})
}

// QueueUploadResume carries forward acknowledged bytes only when the previous
// attempt identified the source file. The transfer validates it again on open.
func (w *Worker) QueueUploadResume(local, remote string, acknowledged, size int64, modified time.Time) (uint64, bool) {
	r := request{operation: OperationUpload, local: local, remote: remote, policy: ExistingResume}
	if acknowledged > 0 && acknowledged <= size && !modified.IsZero() {
		r.trusted, r.trustedTotal, r.trustedModTime = acknowledged, size, modified
	}
	return w.enqueueTransfer(r)
}

func (w *Worker) QueueRemoteCopy(batch RemoteCopyRequest) (uint64, bool) {
	if batch.Destination == "" || batch.SourceRoot == "" || batch.Source == nil || len(batch.Sources) == 0 {
		return 0, false
	}
	r := request{operation: OperationRemoteCopy, copySource: batch.Source, copyRoot: batch.SourceRoot,
		destination: batch.Destination, recursive: batch.Recursive, policy: batch.Policy,
		copySources: slices.Clone(batch.Sources)}
	return w.enqueueTransfer(r)
}

func (w *Worker) enqueueTransfer(r request) (uint64, bool) {
	w.mu.Lock()
	if w.closedLocked() {
		w.mu.Unlock()
		return 0, false
	}
	if len(w.transfers) == maxQueuedRequests {
		index := slices.IndexFunc(w.transfers, func(job *transferRecord) bool {
			return !job.active && job.snapshot.State.ended()
		})
		if index < 0 {
			w.mu.Unlock()
			return 0, false
		}
		w.removeLocked(w.transfers[index])
	}
	w.nextID++
	r.id = w.nextID
	w.appendAttemptLocked(r)
	w.mu.Unlock()
	w.changed()
	return r.id, true
}

func (w *Worker) appendAttemptLocked(r request) *transferRecord {
	src, dst := r.local, r.remote
	switch r.operation {
	case OperationDownload:
		src, dst = r.remote, r.local
	case OperationRemoteCopy:
		src, dst = r.copyRoot, r.destination
	}
	job := &transferRecord{request: r, snapshot: TransferSnapshot{
		ID: r.id, State: TransferQueued, Operation: r.operation, Source: src, Destination: dst,
		Recursive: r.recursive, QueueOrder: transferQueueOrder.Add(1), QueuedAt: w.clock(),
	}}
	w.transfers = append(w.transfers, job)
	w.byID[r.id] = job
	w.dispatchLocked()
	return job
}

func (w *Worker) SetParallel(count int) {
	w.mu.Lock()
	w.parallel = min(MaxParallel, max(1, count))
	w.dispatchLocked()
	w.mu.Unlock()
}

func (w *Worker) dispatchLocked() {
	if w.closedLocked() || w.slotsUsed >= w.parallel {
		return
	}
	gen := w.generation
	for _, job := range w.transfers {
		if job.snapshot.State != TransferQueued {
			continue
		}
		job.active = true
		job.snapshot.State = TransferRunning
		job.snapshot.StartedAt = w.clock()
		job.rateAt = job.snapshot.StartedAt
		w.slotsUsed++
		w.transferGroup.Go(func() { w.runCopy(job, gen) })
		if w.slotsUsed == w.parallel {
			break
		}
	}
}

func (w *Worker) runCopy(job *transferRecord, gen uint64) {
	r := w.execute(job.request, gen)
	r.QueueOrder = job.snapshot.QueueOrder
	w.mu.Lock()
	job.active = false
	job.snapshot.FilesDone, job.snapshot.BytesDone, job.snapshot.Resumed = r.Files, r.Bytes, r.Resumed
	switch {
	case job.snapshot.State == TransferInterrupted:
		r.Err = ErrInterrupted
	case r.Err == nil:
		job.end(TransferCompleted, nil, w.clock())
	case job.snapshot.State == TransferCanceled || errors.Is(r.Err, ErrCanceled):
		r.Err = ErrCanceled
		job.end(TransferCanceled, r.Err, w.clock())
	default:
		job.conflict = errors.Is(r.Err, ErrDestinationExists)
		job.end(TransferFailed, r.Err, w.clock())
	}
	w.mu.Unlock()
	w.changed()
	w.publish(r)
	w.mu.Lock()
	// Keep the slot until the result has a reader or buffer space.
	w.slotsUsed--
	w.dispatchLocked()
	w.mu.Unlock()
}

func (job *transferRecord) end(state TransferState, err error, now time.Time) {
	s := &job.snapshot
	s.State, s.FinishedAt, s.BytesPerSecond = state, now, 0
	s.Retryable = !job.active && (state == TransferCanceled || state == TransferFailed)
	s.Error = ""
	if err != nil {
		s.Error = err.Error()
	}
}

func (w *Worker) Pause(id uint64) bool {
	w.mu.Lock()
	j := w.byID[id]
	if j == nil || (j.snapshot.State != TransferRunning && j.snapshot.State != TransferQueued) {
		w.mu.Unlock()
		return false
	}
	j.snapshot.State, j.snapshot.BytesPerSecond, j.rate = TransferPaused, 0, 0
	w.mu.Unlock()
	w.changed()
	return true
}

func (w *Worker) Resume(id uint64) bool {
	w.mu.Lock()
	j := w.byID[id]
	if j == nil || j.snapshot.State != TransferPaused {
		w.mu.Unlock()
		return false
	}
	if j.active {
		j.snapshot.State = TransferRunning
		j.rateAt, j.rateBytes = w.clock(), j.snapshot.BytesDone
		w.wakeLocked()
	} else {
		j.snapshot.State = TransferQueued
		w.dispatchLocked()
	}
	w.mu.Unlock()
	w.changed()
	return true
}

func (w *Worker) ForgetTransfer(id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	j := w.byID[id]
	if j == nil || j.active || !j.snapshot.State.ended() {
		return false
	}
	w.removeLocked(j)
	return true
}

func (w *Worker) Transfers(dst []TransferSnapshot) []TransferSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	dst = slices.Grow(dst[:0], len(w.transfers))
	for _, j := range w.transfers {
		dst = append(dst, j.snapshot)
	}
	return dst
}

// Transfer returns one attempt without copying the queue.
func (w *Worker) Transfer(id uint64) (TransferSnapshot, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if j := w.byID[id]; j != nil {
		return j.snapshot, true
	}
	return TransferSnapshot{}, false
}

func (w *Worker) Retry(id uint64, policy ExistingPolicy) bool {
	return w.RetryAttempt(id, 0, policy)
}

// A retry reuses its transfer ID. A nonzero order binds a dialog to the
// exact failed attempt the user saw, even if another attempt has failed since.
func (w *Worker) RetryAttempt(id, order uint64, policy ExistingPolicy) bool {
	w.mu.Lock()
	j := w.byID[id]
	if j == nil || j.active || !j.snapshot.Retryable || w.closedLocked() || order != 0 && order != j.snapshot.QueueOrder {
		w.mu.Unlock()
		return false
	}
	r := j.request
	r.policy, r.trusted, r.trustedTotal, r.trustedModTime = policy, 0, 0, time.Time{}
	if policy == ExistingResume && r.operation == OperationUpload && !r.recursive {
		r.trusted, r.trustedTotal, r.trustedModTime = j.snapshot.BytesDone, j.snapshot.BytesTotal, j.snapshot.SourceModTime
	}
	w.removeLocked(j)
	next := w.appendAttemptLocked(r)
	next.snapshot.FilesTotal, next.snapshot.BytesTotal = j.snapshot.FilesTotal, j.snapshot.BytesTotal
	next.snapshot.SourceModTime = j.snapshot.SourceModTime
	w.mu.Unlock()
	w.changed()
	return true
}

func (w *Worker) CancelTransfer(id uint64) bool {
	w.mu.Lock()
	j := w.byID[id]
	if j == nil || j.snapshot.State == TransferCanceled || j.snapshot.State == TransferCompleted {
		w.mu.Unlock()
		return false
	}
	j.canceledByUser = true
	j.end(TransferCanceled, ErrCanceled, w.clock())
	source := j.source
	j.source = nil
	var remote Remote
	// Uploads need the existing channel to clean up their partial. A download
	// waiting for network input can be stopped by closing its sole channel.
	if j.active && j.request.operation == OperationDownload && !w.hasOtherCopyLocked(id) {
		remote = w.detachLocked()
	}
	w.wakeLocked()
	w.mu.Unlock()
	if source != nil {
		_ = source.Close()
	}
	if remote != nil {
		_ = remote.Close()
	}
	w.changed()
	return true
}

func (w *Worker) Interrupt() {
	w.mu.Lock()
	now := w.clock()
	for _, j := range w.transfers {
		if j.request.operation == OperationRemoteCopy || j.canceledByUser {
			continue
		}
		if !j.snapshot.State.ended() || (j.snapshot.State == TransferFailed && j.snapshot.Retryable && !j.conflict) {
			j.end(TransferInterrupted, ErrInterrupted, now)
		}
	}
	w.wakeLocked()
	w.mu.Unlock()
	w.changed()
}

func (w *Worker) Cancel() { w.stopTransfers(false) }

func (w *Worker) Close() { w.close.Do(func() { w.stopTransfers(true) }) }

func (w *Worker) stopTransfers(closing bool) {
	w.mu.Lock()
	if closing {
		close(w.done)
	}
	now := w.clock()
	var sources []io.Closer
	for _, j := range w.transfers {
		if (j.active || closing) && !j.snapshot.State.ended() {
			j.end(TransferCanceled, ErrCanceled, now)
		}
		if j.source != nil {
			sources = append(sources, j.source)
			j.source = nil
		}
	}
	remote := w.detachLocked()
	w.wakeLocked()
	w.mu.Unlock()
	for _, s := range sources {
		_ = s.Close()
	}
	if remote != nil {
		_ = remote.Close()
	}
	w.changed()
}

func (w *Worker) wakeLocked() {
	close(w.resume)
	w.resume = make(chan struct{})
}

func (w *Worker) wakeChannel() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.resume
}

func (w *Worker) canceledByUser(id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	j := w.byID[id]
	return j != nil && j.canceledByUser
}

func (w *Worker) stoppedLocked(gen, id uint64) bool {
	if w.generation != gen || w.closedLocked() {
		return true
	}
	j := w.byID[id]
	return j != nil && j.snapshot.State.ended()
}

func (w *Worker) stopped(gen, id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stoppedLocked(gen, id)
}

func (w *Worker) holdWhilePaused(gen, id uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for !w.stoppedLocked(gen, id) {
		j := w.byID[id]
		if j == nil || j.snapshot.State != TransferPaused {
			return true
		}
		resumed := w.resume
		w.mu.Unlock()
		<-resumed
		w.mu.Lock()
	}
	return false
}

func (w *Worker) hasOtherCopyLocked(id uint64) bool {
	for _, j := range w.transfers {
		if j.active && j.request.id != id {
			return true
		}
	}
	return false
}

// A stalled finalization can discard its own connection. The ownership check
// and detach share a critical section with dispatch of other copies.
func (w *Worker) interruptIfAlone(gen, id uint64) bool {
	w.mu.Lock()
	if w.generation != gen {
		w.mu.Unlock()
		return true
	}
	if w.hasOtherCopyLocked(id) {
		w.mu.Unlock()
		return false
	}
	c := w.detachLocked()
	w.wakeLocked()
	w.mu.Unlock()
	if c != nil {
		go c.Close()
	}
	return true
}
