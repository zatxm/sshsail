package cliprdr

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type RemoteFile struct {
	Name     string
	Size     uint64
	HasSize  bool
	Modified time.Time
	Dir      bool
	reparse  bool
}

// RemoteFiles describes the staged clipboard selection. The caller owns Dir
// after the callback and may offer Paths to the local clipboard.
type RemoteFiles struct {
	Dir     string
	Paths   []string
	Files   int
	Folders int
	Bytes   uint64
	Skipped int
}

type RemoteFilesProgress struct {
	Name        string
	Done, Total uint64
	Active      bool
	HasTotal    bool
}

const (
	downloadBlock       = 64 << 10
	fileResponseTimeout = time.Minute
)

var errFileListRefused = errors.New("RDP clipboard: remote file list was refused")

// RequestRemoteFiles begins an MS-RDPECLIP descriptor request. Each file is
// subsequently read from its server-side index with FILECONTENTS requests.
func (h *Handler) RequestRemoteFiles() error {
	h.requestMu.Lock()
	defer h.requestMu.Unlock()
	h.mu.Lock()
	if !h.enabled || !h.remoteHasFiles {
		off := !h.enabled
		h.mu.Unlock()
		if off {
			return ErrClipboardDisabled
		}
		return ErrFileClipUnsupported
	}
	id := h.remoteFileListID
	lock, fresh := h.reserveFileLock()
	request, queued := h.enqueueDataRequestLocked(id, true, lock)
	h.mu.Unlock()
	if !queued {
		if fresh {
			h.dropUnsentFileLock(lock)
		}
		return errFormatRequestsBusy
	}
	if fresh {
		if err := h.sendFn(encodeLockClipData(CBLockClipData, lock)); err != nil {
			h.mu.Lock()
			h.removeDataRequestLocked(request.id)
			h.mu.Unlock()
			h.dropUnsentFileLock(lock)
			return err
		}
	}
	if err := h.sendFn(encodeFormatDataRequest(id)); err != nil {
		h.mu.Lock()
		h.removeDataRequestLocked(request.id)
		h.mu.Unlock()
		h.releaseRemoteLockIfIdle(lock)
		return err
	}
	return nil
}

func (h *Handler) reserveFileLock() (uint32, bool) {
	if h.remoteLockID != 0 || h.serverCaps&CBCanLockClipData == 0 {
		return h.remoteLockID, false
	}
	h.remoteLockNext++
	if h.remoteLockNext == 0 {
		h.remoteLockNext = 1
	}
	h.remoteLockID = h.remoteLockNext
	return h.remoteLockID, true
}

func (h *Handler) dropUnsentFileLock(id uint32) {
	h.mu.Lock()
	if h.remoteLockID == id {
		h.remoteLockID = 0
	}
	h.mu.Unlock()
}

func (h *Handler) releaseRemoteLockIfIdle(id uint32) {
	h.mu.Lock()
	unlock := id != 0 && h.remoteLockID == id && h.downloadClipID != id
	if unlock {
		for _, request := range h.pendingData {
			if request.clipID == id {
				unlock = false
				break
			}
		}
	}
	if unlock {
		h.remoteLockID = 0
	}
	h.mu.Unlock()
	if unlock {
		h.sendResponse(encodeLockClipData(CBUnlockClipData, id))
	}
}

func (h *Handler) OnRemoteFilesProgress(fn func(RemoteFilesProgress)) {
	h.mu.Lock()
	h.onFilesProgress = fn
	h.mu.Unlock()
}

func (h *Handler) CancelRemoteFiles() {
	h.mu.Lock()
	if h.downloadCancel != nil {
		h.downloadCancel()
	}
	h.mu.Unlock()
}

func (h *Handler) finishRemoteFiles(generation uint64, files RemoteFiles, err error) {
	h.mu.Lock()
	callback := h.onFilesData
	valid := h.enabled && h.downloadGeneration == generation
	h.mu.Unlock()
	if valid && callback != nil {
		callback(files, err)
	} else if files.Dir != "" {
		_ = os.RemoveAll(files.Dir)
	}
}

func (h *Handler) startRemoteFiles(files []RemoteFile, generation uint64, clipID uint32) {
	h.mu.Lock()
	if !h.enabled || generation != h.downloadGeneration || h.onFilesData == nil {
		h.mu.Unlock()
		h.releaseRemoteLockIfIdle(clipID)
		return
	}
	if h.downloadCancel != nil {
		h.downloadCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.downloadCancel = cancel
	h.downloadClipID = clipID
	h.downloadSerial++
	serial := h.downloadSerial
	h.mu.Unlock()
	go func() {
		defer cancel()
		h.downloadMu.Lock()
		defer h.downloadMu.Unlock()
		defer h.completeDownload(serial, clipID)
		if ctx.Err() != nil {
			return
		}
		job := fileDownload{handler: h, ctx: ctx, serial: serial, clipID: clipID}
		result, err := job.stage(files)
		if ctx.Err() != nil {
			if result.Dir != "" {
				_ = os.RemoveAll(result.Dir)
			}
			return
		}
		h.finishRemoteFiles(generation, result, err)
	}()
}

func (h *Handler) completeDownload(serial uint64, clipID uint32) {
	h.mu.Lock()
	var notify func(RemoteFilesProgress)
	if h.downloadSerial == serial {
		h.downloadCancel = nil
		h.downloadClipID = 0
		notify = h.onFilesProgress
	}
	h.mu.Unlock()
	h.releaseRemoteLockIfIdle(clipID)
	if notify != nil {
		notify(RemoteFilesProgress{})
	}
}

type fileDownload struct {
	handler      *Handler
	ctx          context.Context
	serial       uint64
	clipID       uint32
	waiter       fileRange
	packet       [36]byte
	timer        *time.Timer
	progress     RemoteFilesProgress
	lastProgress time.Time
}

func (d *fileDownload) updateProgress(force bool) {
	now := time.Now()
	if !force && now.Sub(d.lastProgress) < 50*time.Millisecond {
		return
	}
	d.lastProgress = now
	h := d.handler
	h.mu.Lock()
	notify := h.onFilesProgress
	current := h.downloadSerial == d.serial && h.enabled
	h.mu.Unlock()
	if current && notify != nil {
		notify(d.progress)
	}
}

func (d *fileDownload) stage(entries []RemoteFile) (RemoteFiles, error) {
	dir, err := os.MkdirTemp("", "sshsail-rdp-clipboard-")
	if err != nil {
		return RemoteFiles{}, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return RemoteFiles{}, err
	}
	defer root.Close()
	defer func() {
		if d.timer != nil {
			d.timer.Stop()
		}
	}()

	d.progress = RemoteFilesProgress{Active: true, HasTotal: true}
	for _, entry := range entries {
		if entry.Dir {
			continue
		}
		if !entry.HasSize || math.MaxUint64-d.progress.Total < entry.Size {
			d.progress.HasTotal, d.progress.Total = false, 0
			break
		}
		d.progress.Total += entry.Size
	}
	d.updateProgress(true)

	result := RemoteFiles{Dir: dir}
	tops := make(map[string]struct{})
	for i, entry := range entries {
		if err := d.ctx.Err(); err != nil {
			return RemoteFiles{}, err
		}
		rel, valid := clipboardRelativePath(entry.Name)
		if !valid || entry.reparse {
			result.Skipped++
			continue
		}
		if entry.Dir {
			if err := root.MkdirAll(rel, 0o700); err != nil {
				result.Skipped++
				continue
			}
			result.Folders++
		} else {
			d.progress.Name = entry.Name
			d.progress.Done = result.Bytes
			d.updateProgress(true)
			n, err := d.writeFile(root, rel, i, entry)
			if err != nil {
				d.handler.log.Debug("clipboard file skipped", "name", entry.Name, "error", err)
				result.Skipped++
				continue
			}
			result.Bytes += n
			result.Files++
		}
		top, _, _ := strings.Cut(rel, string(filepath.Separator))
		tops[top] = struct{}{}
	}
	if len(tops) == 0 {
		return RemoteFiles{}, errors.New("RDP clipboard: no files could be received")
	}
	for top := range tops {
		result.Paths = append(result.Paths, filepath.Join(dir, top))
	}
	slices.Sort(result.Paths)
	keep = true
	return result, nil
}

func (d *fileDownload) writeFile(root *os.Root, rel string, index int, entry RemoteFile) (uint64, error) {
	size := entry.Size
	if !entry.HasSize {
		data, err := d.rangeRequest(index, FileContentsSize, 0, 8)
		if err != nil {
			return 0, err
		}
		size = binary.LittleEndian.Uint64(data)
	}
	if size > math.MaxInt64 {
		return 0, errors.New("RDP clipboard: file size is out of range")
	}
	if err := root.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
		return 0, err
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = f.Close()
			_ = root.Remove(rel)
		}
	}()
	received := uint64(0)
	base := d.progress.Done
	for received < size {
		chunk, err := d.rangeRequest(index, FileContentsRange, received, uint32(min(downloadBlock, size-received)))
		if err != nil {
			return 0, err
		}
		if _, err = f.Write(chunk); err != nil {
			return 0, err
		}
		received += uint64(len(chunk))
		d.progress.Done = base + received
		d.updateProgress(false)
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	if !entry.Modified.IsZero() {
		_ = root.Chtimes(rel, entry.Modified, entry.Modified)
	}
	complete = true
	return received, nil
}

type fileRange struct {
	id     uint32
	want   int
	buffer []byte
	reply  chan error
}

func (d *fileDownload) rangeRequest(index int, kind uint32, offset uint64, size uint32) ([]byte, error) {
	if err := d.ctx.Err(); err != nil {
		return nil, err
	}
	h, waiting := d.handler, &d.waiter
	if waiting.reply == nil {
		waiting.reply = make(chan error, 1)
		waiting.buffer = make([]byte, downloadBlock)
	}
	h.mu.Lock()
	h.fileStream++
	waiting.id, waiting.want = h.fileStream, int(size)
	h.requestedRange = waiting
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.requestedRange == waiting {
			h.requestedRange = nil
		}
		h.mu.Unlock()
	}()

	body := d.packet[8:32]
	if d.clipID != 0 {
		body = d.packet[8:36]
		binary.LittleEndian.PutUint32(body[24:], d.clipID)
	}
	binary.LittleEndian.PutUint16(d.packet[:], CBFileContentsRequest)
	binary.LittleEndian.PutUint32(d.packet[4:], uint32(len(body)))
	binary.LittleEndian.PutUint32(body, waiting.id)
	binary.LittleEndian.PutUint32(body[4:], uint32(index))
	binary.LittleEndian.PutUint32(body[8:], kind)
	binary.LittleEndian.PutUint64(body[12:], offset)
	binary.LittleEndian.PutUint32(body[20:], size)
	if err := h.sendFn(d.packet[:8+len(body)]); err != nil {
		return nil, err
	}
	if d.timer == nil {
		d.timer = time.NewTimer(fileResponseTimeout)
	} else {
		d.timer.Reset(fileResponseTimeout)
	}
	defer d.timer.Stop()
	select {
	case err := <-waiting.reply:
		return waiting.buffer[:size], err
	case <-d.ctx.Done():
		return nil, d.ctx.Err()
	case <-d.timer.C:
		return nil, errors.New("RDP clipboard: file range timed out")
	}
}

func (h *Handler) handleFileContentsResponse(flags uint16, data []byte) {
	if len(data) < 4 {
		return
	}
	id := binary.LittleEndian.Uint32(data)
	h.mu.Lock()
	defer h.mu.Unlock()
	if waiting := h.requestedRange; waiting != nil && waiting.id == id {
		h.requestedRange = nil
		var err error
		switch {
		case flags&CBResponseOK == 0:
			err = errors.New("RDP clipboard: server refused file data")
		case len(data)-4 != waiting.want:
			err = fmt.Errorf("RDP clipboard: expected %d bytes, received %d", waiting.want, len(data)-4)
		default:
			copy(waiting.buffer, data[4:])
		}
		waiting.reply <- err
	}
}

func decodeRemoteFileList(data []byte) ([]RemoteFile, error) {
	if len(data) < 4 {
		return nil, errWire
	}
	n := binary.LittleEndian.Uint32(data)
	data = data[4:]
	if n == 0 || n > MaxOfferEntries || n > uint32(len(data)/fileDescriptorSize) {
		return nil, errWire
	}
	items := make([]RemoteFile, n)
	for i := range items {
		rec := data[i*fileDescriptorSize:][:fileDescriptorSize]
		flags := binary.LittleEndian.Uint32(rec)
		attr := binary.LittleEndian.Uint32(rec[36:])
		stamp := binary.LittleEndian.Uint64(rec[56:])
		item := &items[i]
		item.Name = textFromWire(rec[72:])
		item.Dir = attr&attrDirectory != 0
		item.reparse = attr&0x400 != 0
		item.HasSize = flags&fdFileSize != 0
		if item.HasSize {
			item.Size = uint64(binary.LittleEndian.Uint32(rec[64:]))<<32 |
				uint64(binary.LittleEndian.Uint32(rec[68:]))
		}
		if flags&fdWriteTime != 0 && stamp != 0 {
			item.Modified = time.Unix(int64(stamp/10_000_000)-filetimeOffset, int64(stamp%10_000_000)*100)
		}
	}
	return items, nil
}

func clipboardRelativePath(name string) (string, bool) {
	path := strings.ReplaceAll(name, "\\", "/")
	depth := 0
	for part := range strings.SplitSeq(path, "/") {
		depth++
		if depth > maxOfferDepth || part == "" || part == "." || part == ".." || strings.ContainsAny(part, ":\x00") {
			return "", false
		}
	}
	local, err := filepath.Localize(path)
	return local, err == nil && filepath.IsLocal(local)
}
