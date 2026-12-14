package sftpclient

import (
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"
)

const (
	maxQueuedRequests = 32
	maxTransferItems  = 100_000
	maxTransferDepth  = 128
	maxLinkLookups    = 200
)

var (
	ErrCanceled              = errors.New("sftp: operation canceled")
	ErrDestinationExists     = errors.New("sftp: destination exists")
	ErrPathTraversal         = errors.New("sftp: path escapes transfer root")
	ErrSymbolicLink          = errors.New("sftp: symbolic links are not transferred")
	ErrResumeMismatch        = errors.New("sftp: partial file does not match source")
	ErrUploadFinalizeTimeout = errors.New("sftp: upload finalization timed out")
	ErrInterrupted           = errors.New("sftp: connection interrupted the transfer")
)

type ConflictError struct {
	Path      string
	directory fs.FileInfo
}

func (c *ConflictError) IsDirectory() bool { return c.directory != nil }

func (c *ConflictError) Error() string { return fmt.Sprintf("%s: %s", ErrDestinationExists, c.Path) }
func (*ConflictError) Unwrap() error   { return ErrDestinationExists }

type ExistingPolicy uint8

const (
	ExistingFail ExistingPolicy = iota
	ExistingReplace
	ExistingResume
	ExistingSkip
)

type Entry struct {
	Name                string
	Mode                fs.FileMode
	Size                int64
	ModTime             time.Time
	HasOwner            bool
	UID, GID            uint32
	Owner, Group        string
	LinkTarget          string
	LinkDir, LinkBroken bool
}

func (e Entry) IsDir() bool  { return e.LinkDir || e.Mode.IsDir() }
func (e Entry) IsLink() bool { return e.Mode&fs.ModeSymlink != 0 }

type Operation uint8

// These values also identify operations in transfer history.
const (
	OperationList Operation = iota + 1
	OperationDownload
	OperationUpload
	OperationCreateDirectory
	OperationCreateFile
	OperationRename
	OperationRemoveFile
	OperationRemoveDirectory
	OperationChmod
	OperationChown
	OperationOpenText
	OperationSaveText
	OperationSymlink
	OperationOpenDocument
	OperationSaveDocument
	OperationReadDocument
	OperationMoveSelection
	OperationOpenBinary
	OperationSaveBinary
	OperationRemoteCopy
	OperationChmodSelection
	OperationStoreText
	OperationStoreReport
)

type Result struct {
	Operation                                                  Operation
	ListID, TransferID                                         uint64
	Path, LocalPath, Destination                               string
	Owner, Group                                               string
	Mode                                                       fs.FileMode
	Entries                                                    []Entry
	LinksPending, FollowUp, Approximate, Background, NamesOnly bool
	Document                                                   TextDocument
	Data                                                       []byte
	Files, Removed, Failures                                   int
	Bytes, Resumed                                             int64
	Err                                                        error
	links                                                      *linkJob
}
type linkJob struct {
	client                  Remote
	entries                 []Entry
	directory               string
	listID, generation      uint64
	background, approximate bool
}

type RemoteSource func() (Remote, error)
type RemoteCopyRequest struct {
	Source                  RemoteSource
	Sources                 []string
	SourceRoot, Destination string
	Recursive               bool
	Policy                  ExistingPolicy
}
type request struct {
	operation                  Operation
	id                         uint64
	local, remote, destination string
	recursive                  bool
	requireDirectory           bool
	rebuildDirectory           fs.FileInfo
	policy                     ExistingPolicy
	trusted, trustedTotal      int64
	trustedModTime             time.Time
	copySource                 RemoteSource
	copyRoot                   string
	copySources                []string
}

var bufferPool = sync.Pool{New: func() any { return new([2][32 * 1024]byte) }}

type remoteChtimes interface {
	Chtimes(string, time.Time, time.Time) error
}

type Worker struct {
	open                         func() (Remote, error)
	notify                       func()
	requests                     chan panelAction
	results                      chan Result
	done, finished               chan struct{}
	close                        sync.Once
	mu                           sync.Mutex
	client                       Remote
	opening                      *subsystemOpen
	generation, nextID           uint64
	byID                         map[uint64]*transferRecord
	transfers                    []*transferRecord
	parallel, slotsUsed          int
	resume                       chan struct{}
	transferGroup, linksGroup    sync.WaitGroup
	progressAt                   time.Time
	clock                        func() time.Time
	cancelGrace, finalizeTimeout time.Duration
	ids                          IDNames
	idsTried, dropTimes          bool
}

func NewWorker(open func() (Remote, error), notify func()) *Worker {
	w := &Worker{open: open, notify: notify, clock: time.Now, parallel: DefaultParallel,
		requests: make(chan panelAction, maxQueuedRequests), results: make(chan Result, maxQueuedRequests),
		byID: make(map[uint64]*transferRecord), done: make(chan struct{}), finished: make(chan struct{}),
		resume: make(chan struct{}), cancelGrace: uploadCancelGrace, finalizeTimeout: uploadFinalizeTimeout}
	go w.run()
	return w
}
func (w *Worker) SetPreserveTimes(keep bool) { w.mu.Lock(); w.dropTimes = !keep; w.mu.Unlock() }
func (w *Worker) preserveTimes() bool        { w.mu.Lock(); defer w.mu.Unlock(); return !w.dropTimes }
func (w *Worker) Results() <-chan Result     { return w.results }
func (w *Worker) Done() <-chan struct{}      { return w.finished }
func (w *Worker) changed() {
	if w.notify != nil {
		w.notify()
	}
}
func (w *Worker) closedLocked() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}
func (w *Worker) snapshot() uint64         { w.mu.Lock(); defer w.mu.Unlock(); return w.generation }
func (w *Worker) canceled(gen uint64) bool { return gen != w.snapshot() }
func (w *Worker) publish(r Result) {
	select {
	case w.results <- r:
		w.changed()
	case <-w.done:
	}
}

// File-panel actions are ordered. Expensive link lookups run after the initial
// listing reaches the UI; transfers have a separate bounded scheduler.
func (w *Worker) run() {
	for {
		select {
		case <-w.done:
			w.linksGroup.Wait()
			w.transferGroup.Wait()
			close(w.results)
			close(w.finished)
			return
		case a := <-w.requests:
			gen := w.snapshot()
			r := a.result
			server, err := w.remote(gen)
			if err == nil {
				err = a.apply(server, gen, &r)
			}
			if w.canceled(gen) {
				err = ErrCanceled
			}
			r.Err = err
			w.publish(r)
			if r.links != nil && err == nil {
				job := *r.links
				w.linksGroup.Go(func() { w.resolveLinks(job) })
			}
		}
	}
}
