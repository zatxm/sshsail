// Package termtransfer handles file transfers negotiated on an interactive terminal.
package termtransfer

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"sync"
	"time"

	zmodem "github.com/hq0101/zmodem-go"
)

type Request struct {
	Protocol          string
	Filename          string
	Upload, Directory bool
}

type Selection struct {
	Files     []string
	Directory string
	// Mobile document providers expose file descriptors rather than native paths.
	Finish func(success bool) error
}

type Status struct {
	Request
	Name               string
	Bytes, Size        int64
	Completed, Skipped int
	Done               bool
	Err                error
}

// Feed, Active, Cancel and Close run on the UI thread. Only an actual offer
// creates a worker. Choose and Send run off the UI thread.
type Filter struct {
	Post   func(func()) bool
	Print  func([]byte)
	Send   func([]byte) bool
	Choose func(context.Context, Request) (Selection, error)
	Notify func(Status)

	pending []byte
	flush   *time.Timer
	active  *job
}

func (f *Filter) Active() bool { return f != nil && f.active != nil }
func (f *Filter) Cancel() {
	if f.Active() {
		f.active.cancel()
	}
}
func (f *Filter) Close() {
	if f == nil {
		return
	}
	if f.flush != nil {
		f.flush.Stop()
		f.flush = nil
		f.Print(f.pending)
	}
	f.pending = nil
	f.Cancel()
	f.active = nil
}

const zStart = "**\x18B"
const tStart = "::TRZSZ:TRANSFER:"

var trzHeader = regexp.MustCompile(`^::TRZSZ:TRANSFER:([RDSF]):[0-9]+\.[0-9]+\.[0-9]+(:[0-9]+){0,2}\r*\n`)

// Validate the full initiation frame before opening a local picker.
func isZHeader(b []byte) bool {
	if b[18] != '\r' || b[19]&127 != '\n' {
		return false
	}
	var data [7]byte
	if _, err := hex.Decode(data[:], b[4:18]); err != nil || data[0] > 1 {
		return false
	}
	return crc16(data[:]) == 0
}

func crc16(b []byte) uint16 {
	var crc uint16
	for _, c := range b {
		crc ^= uint16(c) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func (f *Filter) Feed(b []byte) {
	if len(b) == 0 {
		return
	}
	if f.active != nil {
		f.active.push(b)
		return
	}
	if f.flush != nil {
		f.flush.Stop()
		f.flush = nil
		b = append(f.pending, b...)
		f.pending = nil
	}
	for i := 0; i < len(b); {
		n := bytes.IndexAny(b[i:], "*:")
		if n < 0 {
			break
		}
		i += n
		rest := b[i:]
		prefix := zStart
		if rest[0] == ':' {
			prefix = tStart
		}
		size := min(len(prefix), len(rest))
		if string(rest[:size]) != prefix[:size] {
			i++
			continue
		}
		if prefix == zStart && len(rest) >= 20 {
			if !isZHeader(rest) {
				i++
				continue
			}
			if i > 0 {
				f.Print(b[:i])
			}
			f.start(Request{Protocol: "ZMODEM", Upload: rest[5] == '1'}, rest)
			return
		}
		if prefix == tStart && (len(rest) >= 96 || bytes.IndexByte(rest, '\n') >= 0) {
			m := trzHeader.FindSubmatchIndex(rest[:min(96, len(rest))])
			if m == nil {
				i++
				continue
			}
			mode := rest[m[2]]
			if i > 0 {
				f.Print(b[:i])
			}
			if mode == 'F' { // The peer cannot select paths on the user's device.
				f.Send(action(false))
				b = rest[m[1]:]
				i = 0
				continue
			}
			f.start(Request{Protocol: "trzsz", Upload: mode != 'S', Directory: mode == 'D'}, rest[m[1]:])
			return
		}
		if i > 0 {
			f.Print(b[:i])
		}
		f.pending = bytes.Clone(rest)
		part := &f.pending[0]
		delay := 300 * time.Millisecond
		if len(rest) < 2 {
			delay = 50 * time.Millisecond
		}
		f.flush = time.AfterFunc(delay, func() {
			f.Post(func() {
				if len(f.pending) > 0 && &f.pending[0] == part {
					buf := f.pending
					f.flush = nil
					f.pending = nil
					f.Print(buf)
				}
			})
		})
		return
	}
	f.Print(b)
}

type job struct {
	f           *Filter
	ctx         context.Context
	cancel      context.CancelFunc
	status      Status
	last        time.Time
	mu          sync.Mutex
	input       bytes.Buffer
	ready, stop chan struct{}
	once        sync.Once
}

func (f *Filter) start(r Request, b []byte) {
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{f: f, ctx: ctx, cancel: cancel, status: Status{Request: r}, ready: make(chan struct{}, 1), stop: make(chan struct{})}
	f.active = j
	j.push(b)
	go j.run()
}

func (j *job) push(b []byte) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.input.Len()+len(b) > 2<<20 {
		j.cancel()
		return
	}
	j.input.Write(b)
	select {
	case j.ready <- struct{}{}:
	default:
	}
}

func (j *job) Read(b []byte) (int, error) {
	for {
		select {
		case <-j.stop:
			return 0, io.EOF
		case <-j.ctx.Done():
			return 0, j.ctx.Err()
		default:
		}
		j.mu.Lock()
		n, _ := j.input.Read(b)
		j.mu.Unlock()
		if n > 0 {
			return n, nil
		}
		select {
		case <-j.stop:
			return 0, io.EOF
		case <-j.ready:
		case <-j.ctx.Done():
			return 0, j.ctx.Err()
		case <-time.After(30 * time.Second):
			return 0, errors.New("传输超时")
		}
	}
}
func (j *job) Write(b []byte) (int, error) {
	if !j.f.Send(b) {
		return 0, io.ErrShortWrite
	}
	return len(b), nil
}
func (j *job) Close() error { j.once.Do(func() { close(j.stop) }); return nil }

func (j *job) progress() {
	if time.Since(j.last) < 200*time.Millisecond {
		return
	}
	j.last = time.Now()
	s := j.status
	j.f.Post(func() {
		if j.f.active == j {
			j.f.Notify(s)
		}
	})
}

func (j *job) run() {
	defer j.cancel()
	f := j.f
	sel, err := f.Choose(j.ctx, j.status.Request)
	if err == nil {
		err = j.ctx.Err()
	}
	var tail []byte
	if err != nil {
		j.mu.Lock()
		j.input.Reset()
		j.mu.Unlock()
		if j.status.Protocol != "trzsz" {
			f.Send([]byte("\x18\x18\x18\x18\x18\x18\x18\x18\b\b\b\b\b\b\b\b"))
		} else {
			f.Send(action(false))
		}
	} else if j.status.Protocol == "ZMODEM" {
		tail, err = j.zmodem(sel)
	} else if j.status.Protocol == "trzsz" {
		tail, err = j.trzsz(sel)
	} else {
		tail, err = j.xymodem(sel)
	}
	if sel.Finish != nil {
		if e := sel.Finish(err == nil); err == nil {
			err = e
		}
	}
	j.status.Done = true
	j.status.Err = err
	f.Post(func() {
		if f.active != j {
			return
		}
		f.active = nil
		f.Notify(j.status)
		j.mu.Lock()
		data := append(tail, j.input.Bytes()...)
		j.mu.Unlock()
		f.Feed(data)
	})
}

func (j *job) zmodem(sel Selection) ([]byte, error) {
	p := zmodem.Wrap(j)
	defer p.Close()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		s := p.Status()
		// One selection authorizes one offer, even if the peer starts another
		// transfer before the terminal has processed completion.
		if s.ID != "" && (s.ID != "1" || (s.Direction == "upload") != j.status.Upload) {
			_ = p.Cancel(s.ID)
			return nil, context.Canceled
		}
		j.status.Name, j.status.Bytes, j.status.Size = s.Name, s.Bytes, s.Size
		j.status.Completed, j.status.Skipped = s.Completed, s.Skipped
		switch s.Phase {
		case "idle":
			if j.ctx.Err() != nil {
				return nil, j.ctx.Err()
			}
		case "waiting":
			if j.ctx.Err() != nil {
				_ = p.Cancel(s.ID)
			} else if err := p.Accept(s.ID, sel.Files, sel.Directory); err != nil {
				return nil, err
			}
		case "transferring":
			j.progress()
			if j.ctx.Err() != nil {
				_ = p.Cancel(s.ID)
			}
		case "completed", "failed", "cancelled":
			// Preserve any shell prompt that arrived in the same read as the final OO.
			j.Close()
			timer := time.AfterFunc(time.Second, func() { p.Close() })
			tail, _ := io.ReadAll(io.LimitReader(p, 1<<20))
			timer.Stop()
			if s.Phase == "cancelled" || j.ctx.Err() != nil {
				return tail, context.Canceled
			}
			if s.Phase == "failed" {
				return tail, errors.New(s.Error)
			}
			return tail, nil
		}
		<-tick.C
	}
}
