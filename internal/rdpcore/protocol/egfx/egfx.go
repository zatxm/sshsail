// Package egfx handles the RDP graphics dynamic virtual channel.
package egfx

import (
	"encoding/binary"
	"image"
	"log/slog"
	"sync"
	"time"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rfx"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/zgfx"
)

const ChannelName = "Microsoft::Windows::RDS::Graphics"

// PDU command IDs (MS-RDPEGFX 2.2.2).
const (
	CmdWireToSurface1           = 0x0001
	CmdWireToSurface2           = 0x0002
	CmdDeleteEncodingCtx        = 0x0003
	CmdSolidFill                = 0x0004
	CmdSurfaceToSurface         = 0x0005
	CmdSurfaceToCache           = 0x0006
	CmdCacheToSurface           = 0x0007
	CmdEvictCacheEntry          = 0x0008
	CmdCreateSurface            = 0x0009
	CmdDeleteSurface            = 0x000A
	CmdStartFrame               = 0x000B
	CmdEndFrame                 = 0x000C
	CmdFrameAcknowledge         = 0x000D
	CmdResetGraphics            = 0x000E
	CmdMapSurfaceToOutput       = 0x000F
	CmdCapsAdvertise            = 0x0012
	CmdCapsConfirm              = 0x0013
	CmdMapSurfaceToWindow       = 0x0015
	CmdQoEFrameAcknowledge      = 0x0016 // MS-RDPEGFX 2.2.3.2 (v10+)
	CmdMapSurfaceToScaledOutput = 0x0017
)

// Codec IDs (MS-RDPEGFX 2.2.2.1).
const (
	CodecUncompressed = 0x0000
	CodecRemoteFX     = 0x0003 // CAVIDEO
	CodecClearCodec   = 0x0008
	CodecProgressive  = 0x0009 // CAPROGRESSIVE (RemoteFX Progressive, v8.1+)
	CodecPlanar       = 0x000A
	CodecAVC420       = 0x000B
	CodecAlpha        = 0x000C
	CodecAVC444       = 0x000E
	CodecAVC444v2     = 0x000F
)

// Pixel formats.
const (
	PixelFormatXRGB8888 = 0x20
	PixelFormatARGB8888 = 0x21
)

// Capability versions.
const (
	CapVersion8   = 0x00080004
	CapVersion81  = 0x00080105
	CapVersion10  = 0x000A0002
	CapVersion101 = 0x000A0100
	CapVersion102 = 0x000A0200
	CapVersion103 = 0x000A0301
	CapVersion104 = 0x000A0400
	CapVersion105 = 0x000A0502
	CapVersion106 = 0x000A0600
	CapVersion107 = 0x000A0701
)

// Capability flags.
const (
	FlagThinsClient   = 0x00000001
	FlagSmallCache    = 0x00000002
	FlagAVC420Enabled = 0x00000010 // v8.1: enable AVC420
	FlagAVCDisabled   = 0x00000020
	FlagAVCThinclient = 0x00000040 // v10.3+: thin client AVC
)

type ClearCodecDecoder interface {
	Decompress(dst []byte, width, height int, src []byte) ([]byte, error)
	ResetState()
}

type H264Region struct {
	Left, Top, Right, Bottom uint16
	QPVal, QualityVal        byte
}

type H264Frame struct {
	SurfaceID                    uint16
	CodecMode                    byte
	AVC444v2                     bool
	Left, Top, Right, Bottom     int
	OutputOriginX, OutputOriginY int
	Regions                      []H264Region
	NALData                      []byte
}

type Surface struct {
	ID, Width, Height uint16
	Data              []byte // top-down RGBA
}

type cacheEntry struct {
	data          []byte
	width, height int
}

const (
	maxSurfaceBytes = 512 << 20
	maxCacheBytes   = 100 << 20
	maxCacheEntries = 8192
)

type dirtyRect struct {
	surfID                   uint16
	left, top, right, bottom int
}

type paintCallback func(surface uint16, x, y, width, height int, pixels []byte)
type stridedCallback func(surface uint16, x, y, width, height int, pixels []byte, stride int)

type Handler struct {
	log        *slog.Logger
	sendFn     func([]byte) error
	closed     chan struct{}
	writerDone chan struct{}
	closeOnce  sync.Once
	acks       chan frameAck

	zgfx                     zgfx.Decompressor
	clearcodec               ClearCodecDecoder
	remotefx                 *rfx.RemoteFXDecoder
	progressive              *rfx.Decoder
	avcEnabled               bool
	negotiatedCapVersion     uint32
	surfaces                 map[uint16]*Surface
	outputMap                map[uint16][2]int
	cache                    map[uint16]*cacheEntry
	surfaceBytes, cacheBytes int

	inFrame               bool
	framesDecoded         uint32
	frameStart            time.Time
	frameDirtyRects       []dirtyRect
	frameH264             []*H264Frame
	frameProgressiveTiles map[uint16]map[image.Point]uint64
	progressiveRegion     uint64

	onBitmap                         paintCallback
	onStridedBitmap                  stridedCallback
	onResetGraphics                  func(int, int)
	onBeginPaint, onEndPaint         func()
	onH264Frame                      func(*H264Frame)
	decompBuf, codecBuf, callbackBuf []byte
}

// NewHandler uses send to write DVC data. send consumes the bytes during the
// call. Graphics messages and paint callbacks run on the session reader.
func NewHandler(send func([]byte) error, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.Default()
	}
	h := &Handler{
		log: log, sendFn: send,
		closed: make(chan struct{}), writerDone: make(chan struct{}), acks: make(chan frameAck, 32),
		surfaces: make(map[uint16]*Surface), outputMap: make(map[uint16][2]int),
		cache:       make(map[uint16]*cacheEntry),
		progressive: rfx.NewDecoder(log), remotefx: rfx.NewRemoteFXDecoder(log),
		frameProgressiveTiles: make(map[uint16]map[image.Point]uint64),
	}
	go h.writeAcks()
	return h
}

func (h *Handler) Close()                                               { h.closeOnce.Do(func() { close(h.closed) }) }
func (h *Handler) SetClearCodecDecoder(decoder ClearCodecDecoder)       { h.clearcodec = decoder }
func (h *Handler) OnBitmap(fn func(uint16, int, int, int, int, []byte)) { h.onBitmap = fn }
func (h *Handler) OnStridedBitmap(fn func(uint16, int, int, int, int, []byte, int)) {
	h.onStridedBitmap = fn
}
func (h *Handler) OnResetGraphics(fn func(int, int)) { h.onResetGraphics = fn }
func (h *Handler) OnBeginPaint(fn func())            { h.onBeginPaint = fn }
func (h *Handler) OnEndPaint(fn func())              { h.onEndPaint = fn }
func (h *Handler) OnH264Frame(fn func(*H264Frame))   { h.onH264Frame = fn }
func (h *Handler) SetAVCEnabled(enabled bool)        { h.avcEnabled = enabled }

// ProcessPDU reads a ZGFX segment followed by one or more graphics commands.
func (h *Handler) ProcessPDU(data []byte) {
	var err error
	h.decompBuf, err = h.zgfx.Decompress(h.decompBuf[:0], data)
	if err != nil {
		h.log.Warn("RDP graphics decompression", "error", err)
		return
	}
	for stream := h.decompBuf; len(stream) != 0; {
		if len(stream) < 8 {
			return
		}
		length := binary.LittleEndian.Uint32(stream[4:])
		if length < 8 || uint64(length) > uint64(len(stream)) {
			h.log.Warn("invalid RDP graphics message length", "length", length)
			return
		}
		h.dispatch(binary.LittleEndian.Uint16(stream), stream[8:length])
		stream = stream[length:]
	}
}

func (h *Handler) dispatch(command uint16, p []byte) {
	switch command {
	case CmdWireToSurface1:
		h.handleWireToSurface1(p)
	case CmdWireToSurface2:
		h.handleWireToSurface2(p)
	case CmdCreateSurface:
		h.handleCreateSurface(p)
	case CmdDeleteSurface:
		h.handleDeleteSurface(p)
	case CmdSolidFill:
		h.handleSolidFill(p)
	case CmdSurfaceToSurface:
		h.handleSurfaceToSurface(p)
	case CmdSurfaceToCache:
		h.handleSurfaceToCache(p)
	case CmdCacheToSurface:
		h.handleCacheToSurface(p)
	case CmdEvictCacheEntry:
		h.handleEvictCacheEntry(p)
	case CmdStartFrame:
		h.handleStartFrame(p)
	case CmdEndFrame:
		h.handleEndFrame(p)
	case CmdMapSurfaceToOutput:
		h.mapToOutput(p, 12)
	case CmdMapSurfaceToScaledOutput:
		h.mapToOutput(p, 20)
	case CmdResetGraphics:
		h.resetGraphics(p)
	case CmdCapsConfirm:
		if len(p) >= 12 && uint64(binary.LittleEndian.Uint32(p[4:])) <= uint64(len(p)-8) {
			h.negotiatedCapVersion = binary.LittleEndian.Uint32(p)
		}
	case CmdDeleteEncodingCtx:
		// Progressive refinement is tied to the surface lifetime.
	default:
		h.log.Debug("unsupported RDP graphics command", "command", command)
	}
}

func (h *Handler) mapToOutput(p []byte, minimum int) {
	if len(p) < minimum {
		return
	}
	id := binary.LittleEndian.Uint16(p)
	h.outputMap[id] = [2]int{int(int32(binary.LittleEndian.Uint32(p[4:]))), int(int32(binary.LittleEndian.Uint32(p[8:])))}
}

func (h *Handler) resetGraphics(p []byte) {
	if len(p) < 12 {
		return
	}
	h.inFrame = false
	h.frameStart = time.Time{}
	h.clearFrameUpdates()
	clear(h.frameProgressiveTiles)

	// The server may continue refining a surface across an output resize.
	// Explicit surface deletion governs pixel and coefficient lifetime.
	if h.clearcodec != nil {
		h.clearcodec.ResetState()
	}
	if h.onResetGraphics != nil {
		h.onResetGraphics(int(binary.LittleEndian.Uint32(p)), int(binary.LittleEndian.Uint32(p[4:])))
	}
}

func header(dst []byte, command uint16) {
	binary.LittleEndian.PutUint16(dst, command)
	binary.LittleEndian.PutUint16(dst[2:], 0)
	binary.LittleEndian.PutUint32(dst[4:], uint32(len(dst)))
}

func (h *Handler) SendCapsAdvertise() error {
	versions := [...]uint32{CapVersion107, CapVersion106, CapVersion105, CapVersion104, CapVersion103, CapVersion102, CapVersion10, CapVersion81, CapVersion8}
	var wire [10 + 12*len(versions)]byte
	header(wire[:], CmdCapsAdvertise)
	binary.LittleEndian.PutUint16(wire[8:], uint16(len(versions)))
	for i, version := range versions {
		entry := wire[10+i*12:][:12]
		binary.LittleEndian.PutUint32(entry, version)
		binary.LittleEndian.PutUint32(entry[4:], 4)
		var flags uint32
		if version == CapVersion81 && h.avcEnabled {
			flags = FlagAVC420Enabled
		} else if version >= CapVersion10 && !h.avcEnabled {
			flags = FlagAVCDisabled
		}
		binary.LittleEndian.PutUint32(entry[8:], flags)
	}
	return h.sendFn(wire[:])
}
