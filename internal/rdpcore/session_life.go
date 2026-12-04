package rdp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/fastpath"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mcs"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mppc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/tpkt"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/x224"
)

// Close interrupts a live or connecting transport. Its reader releases the
// decoder and desktop buffers after leaving the packet loop.
func (c *Client) Close() error {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if !c.closed {
		c.closed = true
		close(c.stopping)
		c.closeTransportLocked()
	}
	return nil
}

// WaitReleased waits for the receive loop to release the connection buffers.
// Call it after Close, off the window and receive goroutines.
func (c *Client) WaitReleased() {
	c.connectMu.Lock()
	c.closeMu.Lock()
	done := c.receiveLoopDone
	c.closeMu.Unlock()
	c.connectMu.Unlock()
	if done != nil {
		<-done
	}
}

func (c *Client) closeTransportLocked() {
	c.setState(StateDisconnected)
	select {
	case <-c.done:
	default:
		close(c.done)
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *Client) releaseConnection() {
	if h := c.clipHandler.Swap(nil); h != nil {
		h.Close()
	}
	if c.soundHandler != nil {
		c.soundHandler.Close()
		c.soundHandler = nil
	}
	if c.egfxHandler != nil {
		c.egfxHandler.Close()
		c.egfxHandler = nil
	}
	c.closeMu.Lock()
	c.conn = nil
	c.closeMu.Unlock()
	c.writeMu.Lock()
	c.tpktConn, c.tlsConn, c.crypto = nil, nil, nil
	c.channelMap, c.channelOpts = nil, nil
	c.userChannelID, c.ioChannelID, c.messageChannelID = 0, 0, 0
	c.sendBuf = nil
	c.writeMu.Unlock()
	c.displayMu.Lock()
	c.dispReady.Store(false)
	c.dispHandler = nil
	c.pendingResizeW, c.pendingResizeH, c.pendingMonitors = 0, 0, nil
	c.displayMu.Unlock()

	c.frameMu.Lock()
	c.framebufMu.Lock()
	c.framebuf = nil
	c.framebufMu.Unlock()
	c.bitmapCache.Reset()
	c.brushCache.Reset()
	c.glyphCache = orders.GlyphCache{}
	c.desktopSaveBuf = orders.DesktopSaveCache{}
	c.bitmapTiles = bitmapTileCache{}
	c.orderState = orders.DecoderState{}
	c.decompBuf, c.bitmapScratch, c.nscodecBuf, c.scrBltBuf = nil, nil, nil, nil
	c.egfxBitmapUpdate = BitmapUpdate{}
	clear(c.pointerCache[:])
	c.pointerBuf = nil
	c.frameMu.Unlock()

	c.channelIDs, c.channelHandlers = nil, nil
	c.vcReassembly, c.vcReassemblyTotal = nil, 0
	c.dvc, c.soundDVC = nil, nil
	c.serverSec, c.serverCaps, c.rawNTLM = nil, 0, false
	probe := &c.autodetect
	probe.window = bandwidthMeasurement{}
	probe.sampleMu.Lock()
	probe.average, probe.measured = 0, time.Time{}
	probe.sampleMu.Unlock()
	c.serverBpp = int(c.opts.Depth)
	c.selectedProtocol = 0
	c.shareID.Store(0)
	c.fastUpdates, c.fragments = nil, fastpath.Fragments{}
	c.mppcDecomp = mppc.Decompressor{}
}

func (c *Client) receiveLoop(done chan struct{}) {
	defer close(done)
	defer c.releaseConnection()
	var err error
	closed := c.Done()
	defer func() {
		if fault := recover(); fault != nil {
			err = fmt.Errorf("%w: RDP packet parser failed: %v", ErrDisconnected, fault)
		}
		c.handleDisconnect(err)
	}()
	for {
		select {
		case <-closed:
			return
		default:
		}
		kind, action, packet, fault := c.tpktConn.ReadPacket()
		if fault == nil {
			fault = c.dispatchPacket(kind, action, packet)
		}
		if fault != nil {
			err = fault
			return
		}
	}
}

func (c *Client) dispatchPacket(kind tpkt.PacketType, action byte, packet []byte) error {
	c.frameMu.Lock()
	defer c.frameMu.Unlock()
	if kind == tpkt.PacketFastPath {
		return c.handleFastPathPDU(action, packet)
	}
	domain, err := x224.DecodeDataTPDU(packet)
	if err != nil {
		return err
	}
	switch mcs.PDUType(domain) {
	case mcs.DomainMCSPDUDisconnectProviderUltimatum:
		return c.providerDisconnect(domain)
	case mcs.DomainMCSPDUSendDataIndication:
	default:
		return nil
	}
	id, body, err := mcs.DecodeSendDataIndication(c.logMcs, domain)
	if err != nil {
		return err
	}
	if id == c.messageChannelID && id != 0 {
		return c.handleMessageChannel(body)
	}
	data, redirect := c.decryptSlowPath(body)
	if data == nil {
		return nil
	}
	if err := c.autodetect.received(len(data)); err != nil {
		return err
	}
	if id != c.ioChannelID {
		c.handleVirtualChannelData(id, data)
		return nil
	}
	if redirect {
		return c.parseRedirect(data, false)
	}
	return c.handleSlowPathPDU(data)
}

func (c *Client) handleDisconnect(err error) {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return
	}
	c.closeTransportLocked()
	if c.reconnecting {
		c.closeMu.Unlock()
		return
	}
	if err == nil {
		err = ErrDisconnected
	}
	retry := c.opts.AutoReconnect && !errors.Is(err, ErrDisconnected) && !errors.Is(err, ErrServerRedirect)
	if retry {
		c.reconnecting = true
		done := c.receiveLoopDone
		c.closeMu.Unlock()
		go c.reopen(done, c.opts.MaxReconnectAttempts, 3*time.Second)
	} else {
		c.closed = true
		close(c.stopping)
		c.closeMu.Unlock()
		if notify := c.loadOnDisconnect(); notify != nil {
			notify(err)
		}
	}
}

func (c *Client) resizeViaReconnect() {
	c.closeMu.Lock()
	if c.closed || c.reconnecting {
		c.closeMu.Unlock()
		return
	}
	done := c.receiveLoopDone
	c.reconnecting = true
	c.closeTransportLocked()
	c.closeMu.Unlock()
	c.reopen(done, 1, 0)
}

func (c *Client) reopen(previous <-chan struct{}, limit int, delay time.Duration) {
	if notify := c.loadOnReconnecting(); notify != nil {
		notify()
	}
	if previous != nil {
		<-previous
	}
	var err error
	for attempt := 0; limit == 0 || attempt < limit; attempt++ {
		if delay != 0 {
			timer := time.NewTimer(delay)
			select {
			case <-c.stopping:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		c.closeMu.Lock()
		if c.closed {
			c.closeMu.Unlock()
			return
		}
		c.done = make(chan struct{})
		c.closeMu.Unlock()
		err = c.Connect()
		if err == nil {
			c.closeMu.Lock()
			ready := !c.closed && c.State() == StateConnected
			if ready {
				c.reconnecting = false
			}
			readDone := c.receiveLoopDone
			c.closeMu.Unlock()
			if ready {
				if notify := c.loadOnReconnected(); notify != nil {
					notify()
				}
				return
			}
			<-readDone
			err = ErrDisconnected
		}
	}
	c.closeMu.Lock()
	c.reconnecting = false
	stop := c.closed
	if err != nil && !stop {
		c.closed = true
		close(c.stopping)
	}
	c.closeMu.Unlock()
	if !stop {
		if notify := c.loadOnDisconnect(); notify != nil {
			notify(fmt.Errorf("%w: %w", ErrReconnectFailed, err))
		}
	}
}

func (c *Client) decryptSlowPath(data []byte) ([]byte, bool) {
	if c.crypto == nil {
		return data, false
	}
	header, data, err := sec.DecodeBasicSecurityHeader(data)
	if err != nil {
		return nil, false
	}
	redirect := header.Flags&sec.RedirectionPkt != 0
	if header.Flags&(sec.Encrypt|sec.RedirectionPkt) != 0 {
		data, err = c.crypto.Decrypt(data, header.Flags)
		if err != nil {
			c.log.Debug("RDP slow-path signature or ciphertext refused", "error", err)
			return nil, false
		}
	}
	return data, redirect
}

func (c *Client) handleSlowPathPDU(packet []byte) error {
	for len(packet) != 0 {
		header, data, err := pdu.DecodeShareControlHeader(packet)
		if err != nil {
			return nil
		}
		packet = packet[header.TotalLength:]
		switch header.PDUType & 15 {
		case pdu.TypeDeactivateAll & 15:
			c.orderState = orders.DecoderState{}
			c.displayMu.Lock()
			w, h := int(c.opts.Width), int(c.opts.Height)
			c.displayMu.Unlock()
			c.resetGraphics(w, h)
			if err := c.handleCapabilitiesExchange(); err != nil {
				return err
			}
			return c.handleFinalization()
		case pdu.TypeRedirect & 15, pdu.TypeEnhancedRedirect & 15:
			return c.parseRedirect(data, header.PDUType&15 == pdu.TypeEnhancedRedirect&15)
		case pdu.TypeData & 15:
			c.shareOutput(data)
		}
	}
	return nil
}

func (c *Client) shareOutput(data []byte) {
	header, body, err := pdu.DecodeShareDataHeader(data)
	if err != nil {
		return
	}
	body, ok := c.expandBulk(body, header.CompressedType)
	if !ok {
		return
	}
	switch header.PDUType2 {
	case pdu.PDUType2Update:
		c.handleUpdatePDU(body)
	case pdu.PDUType2Pointer:
		c.handleSlowPathPointer(body)
	case pdu.PDUType2SaveSessionInfo:
		c.rememberLogon(body)
	case pdu.PDUType2AutoReconnectStatus:
		c.log.Debug("server declined the RDP reconnect cookie")
	case pdu.PDUType2SetErrorInfo:
		if len(body) >= 4 {
			if code := binary.LittleEndian.Uint32(body); code != 0 {
				c.log.Debug("server RDP status", "code", code, "reason", pdu.ErrorInfoName(code))
			}
		}
	}
}

func (c *Client) rememberLogon(data []byte) {
	le := binary.LittleEndian
	if len(data) < 42 || le.Uint32(data) != 3 || le.Uint32(data[6:])&1 == 0 || le.Uint32(data[10:]) < 28 {
		return
	}
	token := data[14:]
	if le.Uint32(token) != 28 || le.Uint32(token[4:]) != 1 {
		return
	}
	arc := &sec.AutoReconnectCookie{LogonID: le.Uint32(token[8:]), ClientRandom: c.clientRandom}
	copy(arc.ServerRandom[:], token[12:28])
	c.arcCookie = arc
}

type RedirectError struct{ Info *pdu.RedirectInfo }

func (e *RedirectError) Error() string {
	if e.Info == nil || e.Info.Server == "" {
		return ErrServerRedirect.Error()
	}
	return fmt.Sprintf("%s (%s)", ErrServerRedirect, e.Info.Server)
}

func (*RedirectError) Unwrap() error { return ErrServerRedirect }

func (c *Client) parseRedirect(data []byte, enhanced bool) error {
	info, err := pdu.DecodeRedirectPDU(data, enhanced)
	if err == nil && info.Flags&pdu.LBNoRedirect == 0 && (info.Server != "" || len(info.LoadBalanceInfo) != 0) {
		return &RedirectError{Info: info}
	}
	return nil
}
