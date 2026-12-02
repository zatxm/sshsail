package cliprdr

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	CBFileContentsRequest  uint16 = 0x0008
	CBFileContentsResponse uint16 = 0x0009
)

// FileContentsRequest flags (MS-RDPECLIP 2.2.5.3).
const (
	FileContentsSize  uint32 = 0x00000001
	FileContentsRange uint32 = 0x00000002
)

// The registered clipboard format names of a file list. Their numbers are chosen
// here, in the application-defined range, and the peer learns them by name.
const (
	FormatFileGroupDescriptorW = "FileGroupDescriptorW"
	FormatFileContents         = "FileContents"

	formatIDFileGroupDescriptorW uint32 = 0xC001
	formatIDFileContents         uint32 = 0xC002
)

// FILEDESCRIPTORW (MS-RDPECLIP 2.2.5.2.3.1).
const (
	fileDescriptorSize = 592
	fileNameUnits      = 260 // cFileName, including the terminating NUL

	fdAttributes   uint32 = 0x00000004
	fdWriteTime    uint32 = 0x00000020
	fdFileSize     uint32 = 0x00000040
	fdProgressUI   uint32 = 0x00004000
	attrDirectory  uint32 = 0x00000010
	attrNormal     uint32 = 0x00000080
	maxNameUnits          = fileNameUnits - 1
	hugeFileSize   uint64 = 1 << 32
	filetimeOffset int64  = 11644473600 // seconds from 1601 to 1970
)

// Limits. They bound what a selection of files, or a server's requests, can make
// this side hold or read; they are not sizes a person is expected to reach.
const (
	// MaxOfferEntries is the most files and folders one offer lists, folders
	// included. A bigger selection is refused rather than cut: a paste that
	// silently lacks files is worse than one that did not start.
	MaxOfferEntries = 20000
	maxOfferDepth   = 32
	// maxContentsRequest is the most bytes one FILECONTENTS_REQUEST may ask for.
	// Windows asks for at most 64 KiB at a time.
	maxContentsRequest = 16 << 20
	// maxLockedSnapshots is how many lists the server may hold locked at once.
	maxLockedSnapshots = 8
)

// The limits a test lowers, so it need not make 20000 files or a 4 GiB one.
var (
	offerEntryLimit = MaxOfferEntries
	hugeFileLimit   = hugeFileSize
)

// Errors of an offer. For the ones about a particular file, the Offer returned
// with the error names it in FirstSkipped.
var (
	// ErrFileClipUnsupported: the server did not negotiate file transfer.
	ErrFileClipUnsupported = errors.New("the server does not take files through the clipboard")
	// ErrNotReady: the clipboard channel has not finished its handshake.
	ErrNotReady = errors.New("the clipboard channel is not ready")
	// ErrClipboardDisabled: clipboard sharing is switched off.
	ErrClipboardDisabled = errors.New("clipboard sharing is off")
	// ErrNothingToOffer: no readable file or folder is left to offer.
	ErrNothingToOffer = errors.New("there is no file to offer")
	// ErrTooManyFiles: the selection holds more than MaxOfferEntries entries.
	ErrTooManyFiles = fmt.Errorf("the selection holds more than %d files and folders", MaxOfferEntries)
	// ErrNameTooLong: a file's path inside its folder does not fit the 259
	// characters of a descriptor.
	ErrNameTooLong = errors.New("the file's path is too long to offer")
)

// Offer says what a SetLocalFiles put on the clipboard.
type Offer struct {
	// Files and Folders count what is offered; Bytes is the total size of the files.
	Files, Folders int
	Bytes          uint64
	// Skipped counts what was left out because it cannot be copied: a link, a
	// device, a socket, a file over 4 GiB the server cannot take, or an entry that
	// could not be read. FirstSkipped names the first such path; with an error it
	// names the path that caused it.
	Skipped      int
	FirstSkipped string
}

type fileEntry struct {
	wireName, path string
	info           fs.FileInfo
}

type fileSnapshot struct {
	entries []fileEntry
}

func buildSnapshot(paths []string, huge bool) (*fileSnapshot, Offer, error) {
	var offer Offer
	selection := new(fileSnapshot)
	skip := func(name string) {
		offer.Skipped++
		if offer.FirstSkipped == "" {
			offer.FirstSkipped = name
		}
	}
	for _, path := range paths {
		anchor, err := filepath.EvalSymlinks(path)
		if err != nil {
			skip(path)
			continue
		}
		base := clipboardName(filepath.Base(path))
		err = filepath.WalkDir(anchor, func(name string, entry fs.DirEntry, accessErr error) error {
			if accessErr != nil {
				skip(name)
				return nil
			}
			info, err := entry.Info()
			if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) || !huge && uint64(info.Size()) >= hugeFileLimit && !info.IsDir() {
				skip(name)
				return nil
			}
			rel, err := filepath.Rel(anchor, name)
			if err != nil {
				return err
			}
			var remote strings.Builder
			remote.WriteString(base)
			depth := 0
			if rel != "." {
				for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
					depth++
					remote.WriteByte('\\')
					remote.WriteString(clipboardName(part))
				}
			}
			wireName := remote.String()
			if depth > maxOfferDepth || nameUnits(wireName) > maxNameUnits {
				offer.FirstSkipped = name
				return ErrNameTooLong
			}
			if len(selection.entries) >= offerEntryLimit {
				offer.FirstSkipped = name
				return ErrTooManyFiles
			}
			selection.entries = append(selection.entries, fileEntry{wireName, name, info})
			if info.IsDir() {
				offer.Folders++
			} else {
				offer.Files++
				offer.Bytes += uint64(info.Size())
			}
			return nil
		})
		if err != nil {
			return nil, Offer{FirstSkipped: offer.FirstSkipped}, err
		}
	}
	if len(selection.entries) == 0 {
		return nil, offer, ErrNothingToOffer
	}
	return selection, offer, nil
}

func clipboardName(value string) string {
	if strings.IndexFunc(value, badClipboardNameRune) == -1 {
		return value
	}
	return strings.Map(func(r rune) rune {
		if badClipboardNameRune(r) {
			return '_'
		}
		return r
	}, value)
}

func badClipboardNameRune(r rune) bool {
	return r < ' ' || strings.ContainsRune("\\:*?\"<>|", r)
}

func nameUnits(name string) int {
	total := 0
	for _, r := range name {
		total += utf16.RuneLen(r)
	}
	return total
}

// FILEDESCRIPTORW fields are written directly into the format data response.
func (snapshot *fileSnapshot) descriptorResponse() []byte {
	entries := snapshot.entries
	packet := wirePDU(CBFormatDataResponse, CBResponseOK, 4+fileDescriptorSize*len(entries))
	body := packet[pduHeaderSize:]
	binary.LittleEndian.PutUint32(body, uint32(len(entries)))
	body = body[4:]
	for i, entry := range entries {
		wire := body[i*fileDescriptorSize:][:fileDescriptorSize]
		flags := fdAttributes | fdWriteTime | fdProgressUI
		attributes := attrDirectory
		if !entry.info.IsDir() {
			flags |= fdFileSize
			attributes = attrNormal
			length := uint64(entry.info.Size())
			binary.LittleEndian.PutUint32(wire[64:], uint32(length>>32))
			binary.LittleEndian.PutUint32(wire[68:], uint32(length))
		}
		binary.LittleEndian.PutUint32(wire, flags)
		binary.LittleEndian.PutUint32(wire[36:], attributes)
		binary.LittleEndian.PutUint64(wire[56:], encodeFileTime(entry.info.ModTime()))
		dst := wire[72:]
		for _, r := range entry.wireName {
			if r <= 0xffff {
				binary.LittleEndian.PutUint16(dst, uint16(r))
				dst = dst[2:]
			} else {
				first, second := utf16.EncodeRune(r)
				binary.LittleEndian.PutUint16(dst, uint16(first))
				binary.LittleEndian.PutUint16(dst[2:], uint16(second))
				dst = dst[4:]
			}
		}
	}
	return packet
}

func encodeFileTime(t time.Time) uint64 {
	seconds := t.Unix()
	if t.IsZero() || seconds < -filetimeOffset || seconds > math.MaxInt64/10_000_000-filetimeOffset-1 {
		return 0
	}
	return uint64(seconds+filetimeOffset)*10_000_000 + uint64(t.Nanosecond()/100)
}

type contentQuery struct {
	index, stream, operation, size uint32
	offset                         uint64
}

func (snapshot *fileSnapshot) answer(q contentQuery) []byte {
	if snapshot == nil || uint64(q.index) >= uint64(len(snapshot.entries)) {
		return nil
	}
	entry := snapshot.entries[q.index]
	if entry.info.IsDir() {
		return nil
	}
	length := uint64(entry.info.Size())
	var size int
	switch q.operation {
	case FileContentsSize:
		if q.size != 8 {
			return nil
		}
		size = 8
	case FileContentsRange:
		if q.size == 0 || q.size > maxContentsRequest || q.offset >= length {
			return nil
		}
		size = int(min(uint64(q.size), length-q.offset))
	default:
		return nil
	}
	file, err := os.Open(entry.path)
	if err != nil {
		return nil
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(entry.info, current) ||
		current.Size() != entry.info.Size() || !current.ModTime().Equal(entry.info.ModTime()) {
		return nil
	}
	packet := wirePDU(CBFileContentsResponse, CBResponseOK, 4+size)
	binary.LittleEndian.PutUint32(packet[pduHeaderSize:], q.stream)
	out := packet[pduHeaderSize+4:]
	if q.operation == FileContentsSize {
		binary.LittleEndian.PutUint64(out, length)
	} else if _, err := file.ReadAt(out, int64(q.offset)); err != nil {
		return nil
	}
	return packet
}

func (h *Handler) canCopyFilesLocked() error {
	switch {
	case !h.enabled:
		return ErrClipboardDisabled
	case !h.ready:
		return ErrNotReady
	case h.serverCaps&CBStreamFileclipEnabled == 0:
		return ErrFileClipUnsupported
	}
	return nil
}

func (h *Handler) SetLocalFiles(paths []string) (Offer, error) {
	h.mu.Lock()
	err := h.canCopyFilesLocked()
	large := h.serverCaps&CBHugeFileSupportEnabled != 0
	h.mu.Unlock()
	if err != nil {
		return Offer{}, err
	}
	snapshot, offer, err := buildSnapshot(paths, large)
	if err != nil {
		return offer, err
	}
	h.mu.Lock()
	if err := h.canCopyFilesLocked(); err != nil {
		h.mu.Unlock()
		return Offer{}, err
	}
	h.files = snapshot
	response := h.encodeFormatListLocked(h.advertisedFormatsLocked())
	h.mu.Unlock()
	return offer, h.sendFn(response)
}

func (h *Handler) FileClipboardInForce() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.canCopyFilesLocked() == nil
}

func (h *Handler) dropFilesLocked() {
	h.files = nil
}

func (h *Handler) lock(id uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.files == nil || len(h.locked) >= maxLockedSnapshots || h.locked[id] != nil {
		return
	}
	if h.locked == nil {
		h.locked = make(map[uint32]*fileSnapshot)
	}
	h.locked[id] = h.files
}

func (h *Handler) unlock(id uint32) {
	h.mu.Lock()
	delete(h.locked, id)
	h.mu.Unlock()
}

func (h *Handler) handleFileContentsRequest(body []byte) {
	if len(body) != 24 && len(body) != 28 {
		return
	}
	u32 := binary.LittleEndian.Uint32
	q := contentQuery{
		stream: u32(body), index: u32(body[4:]), operation: u32(body[8:]),
		offset: binary.LittleEndian.Uint64(body[12:]), size: u32(body[20:]),
	}
	h.mu.Lock()
	var snapshot *fileSnapshot
	if h.enabled {
		snapshot = h.files
		if len(body) == 28 {
			snapshot = h.locked[u32(body[24:])]
		}
	}
	h.mu.Unlock()
	packet := snapshot.answer(q)
	if packet == nil {
		packet = wirePDU(CBFileContentsResponse, CBResponseFail, 4)
		binary.LittleEndian.PutUint32(packet[pduHeaderSize:], q.stream)
	}
	h.sendResponse(packet)
}
