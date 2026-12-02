package sftpclient

import (
	"errors"
	"io"
	"sync"
	"time"
)

const uploadChunkSize = 32 << 10
const uploadWindow = 64
const uploadCancelGrace = 3 * time.Second
const uploadFinalizeTimeout = 30 * time.Second
const posixRenameExtension = "posix-rename@openssh.com"

var uploadChunkPool = sync.Pool{New: func() any { return new([uploadChunkSize]byte) }}

type pendingWrite struct{ done <-chan struct{} }

func (*pendingWrite) Error() string { return "sftp: write outstanding on canceled channel" }
func (*pendingWrite) Unwrap() error { return ErrCanceled }

type progressSink interface {
	addBytes(int64)
	addResumed(int64)
}

type transferProgress struct {
	worker         *Worker
	id             uint64
	mu             sync.Mutex
	files          int
	bytes, resumed int64
}

func newFileSink(w *Worker, id uint64, files int, previous int64) *transferProgress {
	return &transferProgress{worker: w, id: id, files: files, bytes: previous}
}

func (p *transferProgress) advance(files int, bytes, resumed int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.files += files
	p.bytes += bytes
	p.resumed += resumed
	if p.id != 0 {
		p.worker.setProgress(p.id, p.files, p.bytes, p.resumed)
	}
}
func (p *transferProgress) addBytes(n int64)   { p.advance(0, n, 0) }
func (p *transferProgress) addResumed(n int64) { p.advance(0, n, n) }
func (p *transferProgress) fileFinished()      { p.advance(1, 0, 0) }
func (p *transferProgress) counts() (int, int64, int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.files, p.bytes, p.resumed
}

type streamWriter struct {
	target    io.Writer
	ready     func() bool
	progress  progressSink
	count     int64
	attempted bool
}

func (s *streamWriter) Write(p []byte) (int, error) {
	s.attempted = true
	if s.ready != nil && !s.ready() {
		return 0, ErrCanceled
	}
	n, err := s.target.Write(p)
	if n > 0 {
		s.count += int64(n)
		s.progress.addBytes(int64(n))
	}
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	return n, err
}

type pacedReader struct {
	source io.Reader
	ready  func() bool
}

func (r pacedReader) Read(p []byte) (int, error) {
	if !r.ready() {
		return 0, ErrCanceled
	}
	return r.source.Read(p)
}

func (w *Worker) stream(dst io.Writer, src io.Reader, gen, id uint64, meter progressSink, fastRead bool) (int64, error) {
	s := streamWriter{target: dst, ready: func() bool { return w.holdWhilePaused(gen, id) }, progress: meter}
	if s.ready != nil && !s.ready() {
		return 0, ErrCanceled
	}
	if writer, ok := src.(io.WriterTo); fastRead && ok {
		_, err := writer.WriteTo(&s)
		if err == nil || s.attempted {
			return s.count, err
		}
		// Servers can refuse the initial fstat used by concurrent reads.
		// The source has not written a byte yet and can still use READ.
	}
	buf := uploadChunkPool.Get().(*[uploadChunkSize]byte)
	defer uploadChunkPool.Put(buf)
	r := pacedReader{src, s.ready}
	s.ready = nil
	_, err := io.CopyBuffer(&s, r, buf[:])
	return s.count, err
}

func (w *Worker) copy(dst io.Writer, src io.Reader, gen, id uint64, files int, base, resumed int64) (int64, error) {
	m := newFileSink(w, id, files, base)
	m.addResumed(resumed)
	return w.stream(dst, src, gen, id, m, false)
}

func (w *Worker) downloadCopy(dst io.Writer, src io.Reader, gen, id uint64, files int, base, resumed int64) (int64, error) {
	m := newFileSink(w, id, files, base)
	m.addResumed(resumed)
	return w.stream(dst, src, gen, id, m, true)
}

func (w *Worker) uploadCopy(dst io.Writer, src io.Reader, gen, id uint64, files int, base, offset int64) (int64, error) {
	m := newFileSink(w, id, files, base)
	m.addResumed(offset)
	return w.uploadCopyTo(dst, src, gen, id, offset, m)
}

// The transfer owns the source. Fence access to it before returning even if a
// server never responds to the final outstanding write.
type uploadReader struct {
	source             io.Reader
	ready              func() bool
	meter              progressSink
	mu                 sync.Mutex
	closed             bool
	reported, consumed int64
	posted             time.Time
	speculative        bool
}

func (u *uploadReader) Read(p []byte) (int, error) {
	if !u.ready() {
		return 0, ErrCanceled
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return 0, ErrCanceled
	}
	n, e := u.source.Read(p)
	if u.speculative && n > 0 {
		u.consumed += int64(n)
		if now := time.Now(); now.Sub(u.posted) >= progressFrameInterval {
			u.meter.addBytes(u.consumed - u.reported)
			u.reported, u.posted = u.consumed, now
		}
	}
	return n, e
}
func (u *uploadReader) confirmed(n int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.closed && n != u.reported {
		u.meter.addBytes(n - u.reported)
		u.reported = n
	}
}
func (u *uploadReader) finish(n int64) int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closed = true
	if n < 0 {
		n = u.reported
		if u.speculative {
			n = 0
		}
	}
	if n != u.reported {
		u.meter.addBytes(n - u.reported)
	}
	return n
}

type uploadResult struct {
	n   int64
	err error
}
type orderedDestination interface {
	ReadFromWithConcurrency(io.Reader, int) (int64, error)
}

func (w *Worker) uploadCopyTo(dst io.Writer, src io.Reader, gen, id uint64, offset int64, meter progressSink) (int64, error) {
	ordered, native := dst.(orderedDestination)
	at, random := dst.(io.WriterAt)
	if !native && !random {
		return w.stream(dst, src, gen, id, meter, false)
	}
	in := &uploadReader{source: src, ready: func() bool { return w.holdWhilePaused(gen, id) }, meter: meter, speculative: native}
	var result uploadResult
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		if native {
			result.n, result.err = ordered.ReadFromWithConcurrency(in, uploadWindow)
			if result.err != nil {
				result.n = 0
				if seek, ok := dst.(io.Seeker); ok {
					if pos, err := seek.Seek(0, io.SeekCurrent); err == nil && pos >= offset {
						result.n = pos - offset
					}
				}
			}
		} else {
			result.n, result.err = writeOffsets(at, in, offset)
		}
	}()
	var timer *time.Timer
	var expired <-chan time.Time
	disconnected := false
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		wake := w.wakeChannel()
		if timer == nil && w.stopped(gen, id) {
			timer = time.NewTimer(w.cancelGrace)
			expired = timer.C
		}
		select {
		case <-completed:
			n := in.finish(result.n)
			if w.stopped(gen, id) {
				return n, ErrCanceled
			}
			return n, result.err
		case <-wake:
		case <-expired:
			if disconnected {
				return in.finish(-1), &pendingWrite{done: completed}
			}
			disconnected = w.interruptIfAlone(gen, id)
			timer.Reset(w.cancelGrace)
		}
	}
}

// Each lane owns its buffer until its offset is acknowledged. Collect lanes
// in file order so an out-of-order success never extends a resumable prefix.
func writeOffsets(dst io.WriterAt, src *uploadReader, start int64) (int64, error) {
	type lane struct {
		done  sync.WaitGroup
		block *[uploadChunkSize]byte
		n     int
		err   error
	}
	const lanes = 16
	var slots [lanes]lane
	var sent, collected int
	var issued, confirmed int64
	var firstErr error
	collect := func() {
		s := &slots[collected%lanes]
		s.done.Wait()
		collected++
		if firstErr == nil {
			firstErr = s.err
			if firstErr == nil {
				confirmed += int64(s.n)
				src.confirmed(confirmed)
			}
		}
	}
	var readErr error
	for readErr == nil && firstErr == nil {
		if sent-collected == lanes {
			collect()
			if firstErr != nil {
				break
			}
		}
		s := &slots[sent%lanes]
		if s.block == nil {
			s.block = uploadChunkPool.Get().(*[uploadChunkSize]byte)
		}
		s.n, readErr = io.ReadFull(src, s.block[:])
		if s.n == 0 {
			break
		}
		pos := start + issued
		issued += int64(s.n)
		sent++
		s.done.Go(func() {
			n, err := dst.WriteAt(s.block[:s.n], pos)
			if err == nil && n != s.n {
				err = io.ErrShortWrite
			}
			s.err = err
		})
	}
	for collected < sent {
		collect()
	}
	for i := range slots {
		if slots[i].block != nil {
			uploadChunkPool.Put(slots[i].block)
		}
	}
	if firstErr != nil {
		return confirmed, firstErr
	}
	if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
		readErr = nil
	}
	return confirmed, readErr
}
