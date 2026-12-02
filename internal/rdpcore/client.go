// Package rdp implements the SshSail Remote Desktop client.
package rdp

import (
	"crypto/tls"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/cliprdr"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/disp"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/dvc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/egfx"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/fastpath"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mcs"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mppc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rdpsnd"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/tpkt"
)

type ConnectionState int

const (
	StateDisconnected ConnectionState = iota
	StateConnecting
	StateX224Negotiation
	StateTLSHandshake
	StateCredSSPAuth
	StateMCSConnect
	StateSecurityExchange
	StateLicensing
	StateCapabilities
	StateFinalization
	StateConnected
)

func (s ConnectionState) String() string {
	switch s {
	case StateDisconnected:
		return "Disconnected"
	case StateConnecting:
		return "Connecting"
	case StateX224Negotiation:
		return "X.224 Negotiation"
	case StateTLSHandshake:
		return "TLS Handshake"
	case StateCredSSPAuth:
		return "CredSSP Auth"
	case StateMCSConnect:
		return "MCS Connect"
	case StateSecurityExchange:
		return "Security Exchange"
	case StateLicensing:
		return "Licensing"
	case StateCapabilities:
		return "Capabilities"
	case StateFinalization:
		return "Finalization"
	case StateConnected:
		return "Connected"
	default:
		return "Unknown(" + strconv.Itoa(int(s)) + ")"
	}
}

// BitmapUpdate borrows decoded pixels for the duration of a bitmap callback.
type BitmapUpdate struct {
	Data                  []byte
	X, Y, Width, Height   int
	BitsPerPixel          int
	TopDown, IsCompressed bool
}

const (
	PointerNull byte = iota
	PointerDefault
	PointerShape
	PointerCached
)

type PointerUpdate struct {
	Data               []byte
	Width, Height      uint16
	HotSpotX, HotSpotY uint16
	CacheIndex         uint16
	Type               byte
}

// Client owns one RDP session. The receive loop owns decoder state. Public
// callers access the desktop and writer via their respective locks.
type Client struct {
	opts                                                *Options
	log, logTpkt, logNla, logMcs, logPdu, logFp, logPtr *slog.Logger
	state                                               atomic.Int32
	connectMu, closeMu, writeMu                         sync.Mutex
	done, stopping, receiveLoopDone                     chan struct{}
	closed, reconnecting                                bool

	conn     net.Conn
	tlsConn  *tls.Conn
	tpktConn *tpkt.Conn
	sendBuf  []byte

	selectedProtocol uint32
	rawNTLM          bool
	clientRandom     [32]byte
	arcCookie        *sec.AutoReconnectCookie
	serverSec        *mcs.ServerSecurityData
	crypto           *sec.RDPCrypto
	shareID          atomic.Uint32
	serverCaps       uint32
	serverBpp        int

	userChannelID, ioChannelID, messageChannelID uint16
	channelIDs                                   []uint16
	channelMap                                   map[uint16]string
	channelOpts                                  map[uint16]uint32
	channelHandlers                              map[string]func(uint16, []byte)
	vcReassembly                                 map[uint16]channelMessage
	vcReassemblyTotal                            int
	autodetect                                   networkAutodetect

	clipHandler  atomic.Pointer[cliprdr.Handler]
	dvc          *dvc.Handler
	soundDVC     *dvc.DynChannel
	soundHandler *rdpsnd.Handler
	egfxHandler  *egfx.Handler

	displayMu                      sync.Mutex // protects negotiated desktop settings and pending requests
	dispReady                      atomic.Bool
	dispHandler                    *disp.Handler
	pendingResizeW, pendingResizeH uint16
	pendingMonitors                []disp.MonitorLayout

	frameMu, framebufMu                             sync.RWMutex
	framebuf                                        *Framebuffer
	paintDepth                                      int
	egfxBitmapUpdate                                BitmapUpdate
	bitmapTiles                                     bitmapTileCache
	bitmapScratch, decompBuf, nscodecBuf, scrBltBuf []byte
	fragments                                       fastpath.Fragments
	fastUpdates                                     []fastpath.Update
	mppcDecomp                                      mppc.Decompressor
	orderState                                      orders.DecoderState
	clipActive                                      bool
	clipLeft, clipTop, clipRight, clipBottom        int
	glyphCache                                      orders.GlyphCache
	brushCache                                      orders.BrushCache
	bitmapCache                                     orders.BitmapCache
	desktopSaveBuf                                  orders.DesktopSaveCache
	pointerCache                                    [128]*PointerUpdate
	pointerBuf                                      []byte

	cbMu                                                                  sync.RWMutex
	onNetworkRTT, onBeginPaint, onEndPaint, onReconnecting, onReconnected func()
	onDamage                                                              func(int, int, int, int)
	onBitmap                                                              func(*BitmapUpdate)
	onStridedBitmap                                                       func(int, int, int, int, []byte, int)
	onH264Frame                                                           func(*egfx.H264Frame)
	onPointer                                                             func(*PointerUpdate)
	onResize                                                              func(int, int)
	onDynChannel                                                          func(string, *dvc.DynChannel)
	onDisconnect                                                          func(error)
	onClipboardUpdate                                                     func(bool, bool, bool)
	onClipboardText                                                       func(string)
	onClipboardImage                                                      func([]byte)
	onClipboardFiles                                                      func(cliprdr.RemoteFiles, error)
	onClipboardFilesProgress                                              func(cliprdr.RemoteFilesProgress)
}

func NewClient(options *Options) (*Client, error) {
	settings := DefaultOptions()
	if options != nil {
		*settings = *options
		settings.Monitors = slices.Clone(options.Monitors)
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	c := &Client{opts: settings, log: settings.Logger, serverBpp: int(settings.Depth)}
	c.done, c.stopping = make(chan struct{}), make(chan struct{})
	c.logTpkt = c.log.With("component", "TPKT")
	c.logMcs = c.log.With("component", "MCS")
	c.logNla = c.log.With("component", "NLA")
	c.logPdu = c.log.With("component", "PDU")
	c.logFp = c.log.With("component", "FASTPATH")
	c.logPtr = c.log.With("component", "POINTER")
	return c, nil
}
