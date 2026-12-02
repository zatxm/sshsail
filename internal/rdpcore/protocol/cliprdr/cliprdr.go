// Package cliprdr implements the MS-RDPECLIP bidirectional clipboard channel.
package cliprdr

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"
)

const (
	CBMonitorReady       = 1
	CBFormatList         = 2
	CBFormatListResponse = 3
	CBFormatDataRequest  = 4
	CBFormatDataResponse = 5
	CBTempDirectory      = 6
	CBClipCaps           = 7
	CBLockClipData       = 0x0a
	CBUnlockClipData     = 0x0b

	CBResponseOK   = 1
	CBResponseFail = 2

	CBCapsGeneral            = 1
	CBCapsVersion2           = 2
	CBUseLongFormatNames     = 0x02
	CBStreamFileclipEnabled  = 0x04
	CBFileclipNoFilePaths    = 0x08
	CBCanLockClipData        = 0x10
	CBHugeFileSupportEnabled = 0x20

	CFDIB         = 8
	CFUnicodeText = 13
)

const clientCaps = CBUseLongFormatNames | CBStreamFileclipEnabled | CBFileclipNoFilePaths | CBCanLockClipData | CBHugeFileSupportEnabled

var errFormatRequestsBusy = errors.New("RDP clipboard is waiting for a server response")

// Handler owns the two clipboard selections and the outstanding requests.
// Callbacks and channel writes always happen outside mu.
type Handler struct {
	sendFn func([]byte) error
	log    *slog.Logger

	mu             sync.Mutex
	serverCaps     uint32
	ready, enabled bool
	localText      string
	localImage     []byte
	files          *fileSnapshot
	locked         map[uint32]*fileSnapshot

	remoteFileListID uint32
	remoteHasFiles   bool
	remoteLockID     uint32
	remoteLockNext   uint32
	requestMu        sync.Mutex // preserves wire order of untagged format requests
	pendingData      []formatDataRequest
	pendingNextID    uint64

	onRemoteCopy    func(bool, bool, bool)
	onTextData      func(string)
	onImageData     func([]byte)
	onFilesData     func(RemoteFiles, error)
	onFilesProgress func(RemoteFilesProgress)

	downloadMu         sync.Mutex // serializes local staging
	downloadCancel     context.CancelFunc
	downloadGeneration uint64
	downloadSerial     uint64
	downloadClipID     uint32
	fileStream         uint32
	requestedRange     *fileRange
}

type formatDataRequest struct {
	id         uint64
	generation uint64
	format     uint32
	clipID     uint32
	files      bool
	sent       time.Time
}

func NewHandler(send func([]byte) error, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.Default()
	}
	return &Handler{sendFn: send, log: log, enabled: true}
}

func (h *Handler) enqueueDataRequestLocked(format uint32, files bool, lock uint32) (formatDataRequest, bool) {
	now := time.Now()
	// Responses have no request ID. Keep the oldest request in the queue
	// until it answers so a late response cannot be mistaken for another format.
	if len(h.pendingData) == 16 || len(h.pendingData) != 0 && now.Sub(h.pendingData[0].sent) > time.Minute {
		return formatDataRequest{}, false
	}
	h.pendingNextID++
	req := formatDataRequest{id: h.pendingNextID, generation: h.downloadGeneration,
		format: format, clipID: lock, files: files, sent: now}
	h.pendingData = append(h.pendingData, req)
	return req, true
}

func (h *Handler) removeDataRequestLocked(id uint64) {
	index := slices.IndexFunc(h.pendingData, func(req formatDataRequest) bool { return req.id == id })
	if index != -1 {
		h.pendingData = slices.Delete(h.pendingData, index, index+1)
	}
}

func (h *Handler) sendResponse(packet []byte) {
	if err := h.sendFn(packet); err != nil {
		h.log.Debug("RDP clipboard channel write failed", "error", err)
	}
}

func encodeLockClipData(kind uint16, id uint32) []byte {
	body := wirePDU(kind, 0, 4)
	binary.LittleEndian.PutUint32(body[8:], id)
	return body
}

func (h *Handler) resetRemoteLocked() uint32 {
	h.downloadGeneration++
	if h.downloadCancel != nil {
		h.downloadCancel()
	}
	lock := h.remoteLockID
	h.remoteLockID = 0
	return lock
}

func (h *Handler) unlockRemote(lock uint32) {
	if lock != 0 {
		h.sendResponse(encodeLockClipData(CBUnlockClipData, lock))
	}
}

func (h *Handler) SetEnabled(enabled bool) {
	h.mu.Lock()
	if h.enabled == enabled {
		h.mu.Unlock()
		return
	}
	h.enabled = enabled
	var lock uint32
	var announcement []byte
	if enabled {
		if h.ready {
			announcement = h.encodeFormatListLocked(h.advertisedFormatsLocked())
		}
	} else {
		h.dropFilesLocked()
		lock = h.resetRemoteLocked()
	}
	h.mu.Unlock()
	h.unlockRemote(lock)
	if announcement != nil {
		h.sendResponse(announcement)
	}
}

func (h *Handler) Enabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.enabled
}

func (h *Handler) Close() {
	h.mu.Lock()
	h.enabled, h.ready = false, false
	h.localText, h.localImage = "", nil
	h.pendingData = nil
	h.dropFilesLocked()
	h.locked = nil
	lock := h.resetRemoteLocked()
	h.mu.Unlock()
	h.unlockRemote(lock)
}

func (h *Handler) OnRemoteCopy(fn func(bool, bool, bool)) {
	h.mu.Lock()
	h.onRemoteCopy = fn
	h.mu.Unlock()
}
func (h *Handler) OnTextData(fn func(string)) {
	h.mu.Lock()
	h.onTextData = fn
	h.mu.Unlock()
}
func (h *Handler) OnImageData(fn func([]byte)) {
	h.mu.Lock()
	h.onImageData = fn
	h.mu.Unlock()
}
func (h *Handler) OnRemoteFiles(fn func(RemoteFiles, error)) {
	h.mu.Lock()
	h.onFilesData = fn
	h.mu.Unlock()
}

func (h *Handler) ProcessPDU(packet []byte) {
	kind, flags, body, err := decodePDU(packet)
	if err != nil {
		h.log.Debug("RDP clipboard rejected malformed PDU", "error", err)
		return
	}
	switch kind {
	case CBClipCaps:
		if _, flags, err := decodeCapsPDU(body); err == nil {
			h.mu.Lock()
			h.serverCaps = flags
			h.mu.Unlock()
		}
	case CBMonitorReady:
		h.mu.Lock()
		h.ready = true
		var local []FormatListEntry
		if h.enabled {
			local = h.advertisedFormatsLocked()
		}
		formats := h.encodeFormatListLocked(local)
		h.mu.Unlock()
		h.sendResponse(encodeCapsPDU(CBCapsVersion2, clientCaps))
		h.sendResponse(formats)
	case CBFormatList:
		h.takeRemoteFormats(body, flags)
	case CBFormatListResponse:
		if flags&CBResponseOK == 0 {
			h.log.Debug("RDP clipboard format announcement was refused")
		}
	case CBFormatDataRequest:
		h.sendLocalFormat(body)
	case CBFormatDataResponse:
		h.takeRemoteData(body, flags&CBResponseOK != 0)
	case CBFileContentsRequest:
		h.handleFileContentsRequest(body)
	case CBFileContentsResponse:
		h.handleFileContentsResponse(flags, body)
	case CBLockClipData, CBUnlockClipData:
		if len(body) >= 4 {
			id := binary.LittleEndian.Uint32(body)
			if kind == CBLockClipData {
				h.lock(id)
			} else {
				h.unlock(id)
			}
		}
	}
}

func (h *Handler) encodeFormatListLocked(formats []FormatListEntry) []byte {
	return encodeFormatList(formats, h.serverCaps&CBUseLongFormatNames != 0)
}

func (h *Handler) advertisedFormatsLocked() []FormatListEntry {
	if h.files != nil {
		return []FormatListEntry{
			{FormatID: formatIDFileGroupDescriptorW, FormatName: FormatFileGroupDescriptorW},
			{FormatID: formatIDFileContents, FormatName: FormatFileContents},
		}
	}
	var items []FormatListEntry
	if h.localText != "" {
		items = append(items, FormatListEntry{FormatID: CFUnicodeText})
	}
	if len(h.localImage) != 0 {
		items = append(items, FormatListEntry{FormatID: CFDIB})
	}
	return items
}

func (h *Handler) takeRemoteFormats(body []byte, flags uint16) {
	h.mu.Lock()
	items, err := decodeFormatList(body, h.serverCaps&CBUseLongFormatNames != 0, flags)
	if err != nil {
		h.mu.Unlock()
		h.sendResponse(encodePDU(CBFormatListResponse, CBResponseFail, nil))
		return
	}
	var desc uint32
	var text, image, contents bool
	for _, item := range items {
		switch {
		case item.FormatID == CFUnicodeText:
			text = true
		case item.FormatID == CFDIB:
			image = true
		case item.FormatName == FormatFileGroupDescriptorW:
			desc = item.FormatID
		case item.FormatName == FormatFileContents:
			contents = item.FormatID != 0
		}
	}
	h.remoteFileListID, h.remoteHasFiles = desc, desc != 0 && contents
	haveFiles := h.remoteHasFiles
	lock := h.resetRemoteLocked()
	notify, enabled := h.onRemoteCopy, h.enabled
	h.mu.Unlock()
	h.unlockRemote(lock)
	if err := h.sendFn(encodePDU(CBFormatListResponse, CBResponseOK, nil)); err == nil && enabled && notify != nil {
		notify(text, image, haveFiles)
	}
}

func (h *Handler) sendLocalFormat(body []byte) {
	if len(body) < 4 {
		h.sendResponse(encodeFormatDataResponse(false, nil))
		return
	}
	format := binary.LittleEndian.Uint32(body)
	h.mu.Lock()
	enabled, text, image, files := h.enabled, h.localText, h.localImage, h.files
	h.mu.Unlock()
	var reply []byte
	if enabled {
		switch {
		case format == CFUnicodeText && text != "":
			reply = textToWire(text)
		case format == CFDIB && len(image) != 0:
			if dib, err := pngToDIB(image); err == nil {
				reply = dib
			}
		case format == formatIDFileGroupDescriptorW && files != nil:
			h.sendResponse(files.descriptorResponse())
			return
		}
	}
	h.sendResponse(encodeFormatDataResponse(reply != nil, reply))
}

func (h *Handler) takeRemoteData(data []byte, ok bool) {
	h.mu.Lock()
	if len(h.pendingData) == 0 {
		h.mu.Unlock()
		return
	}
	req := h.pendingData[0]
	h.pendingData = slices.Delete(h.pendingData, 0, 1)
	current := h.enabled && req.generation == h.downloadGeneration
	text, image := h.onTextData, h.onImageData
	h.mu.Unlock()
	if !current {
		h.releaseRemoteLockIfIdle(req.clipID)
		return
	}
	if req.files {
		err := errFileListRefused
		if ok {
			var entries []RemoteFile
			entries, err = decodeRemoteFileList(data)
			if err == nil {
				h.startRemoteFiles(entries, req.generation, req.clipID)
				return
			}
		}
		h.releaseRemoteLockIfIdle(req.clipID)
		h.finishRemoteFiles(req.generation, RemoteFiles{}, err)
		return
	}
	if ok {
		switch req.format {
		case CFUnicodeText:
			if text != nil {
				text(textFromWire(data))
			}
		case CFDIB:
			if image != nil {
				if png, err := dibToPNG(data); err == nil {
					image(png)
				}
			}
		}
	}
}

func (h *Handler) SetLocalClipboard(s string) error { return h.publishLocal(s, nil) }
func (h *Handler) SetLocalImage(png []byte) error   { return h.publishLocal("", png) }

func (h *Handler) publishLocal(text string, png []byte) error {
	h.mu.Lock()
	if !h.enabled {
		h.mu.Unlock()
		return nil
	}
	h.localText, h.localImage = text, png
	h.dropFilesLocked()
	packet := h.encodeFormatListLocked(h.advertisedFormatsLocked())
	h.mu.Unlock()
	return h.sendFn(packet)
}

func (h *Handler) RequestRemoteText() error  { return h.requestFormat(CFUnicodeText) }
func (h *Handler) RequestRemoteImage() error { return h.requestFormat(CFDIB) }

func (h *Handler) requestFormat(format uint32) error {
	h.requestMu.Lock()
	defer h.requestMu.Unlock()
	h.mu.Lock()
	if !h.enabled {
		h.mu.Unlock()
		return nil
	}
	req, ok := h.enqueueDataRequestLocked(format, false, 0)
	h.mu.Unlock()
	if !ok {
		return errFormatRequestsBusy
	}
	if err := h.sendFn(encodeFormatDataRequest(format)); err != nil {
		h.mu.Lock()
		h.removeDataRequestLocked(req.id)
		h.mu.Unlock()
		return err
	}
	return nil
}
