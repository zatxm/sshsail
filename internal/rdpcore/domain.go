package rdp

import (
	"fmt"
	"os"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/ber"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/clearcodec"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/cliprdr"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/disp"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/dvc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/egfx"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mcs"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rdpsnd"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/x224"
)

func (c *Client) mcsConnect() error {
	channels := c.staticChannelOffer()
	userData, err := mcs.EncodeGCCConferenceCreateRequest(c.conferenceBlocks(channels))
	if err != nil {
		return fmt.Errorf("%w: build GCC conference: %w", ErrMCSConnectFailed, err)
	}
	params := func(channels, users, tokens, size int) ber.DomainParameters {
		return ber.DomainParameters{MaxChannelIDs: channels, MaxUserIDs: users, MaxTokenIDs: tokens,
			NumPriorities: 1, MaxHeight: 1, MaxMCSPDUSize: size, ProtocolVersion: 2}
	}
	initial := mcs.ConnectInitial{CallingDomainSelector: []byte{1}, CalledDomainSelector: []byte{1}, UpwardFlag: true,
		TargetParameters: params(34, 2, 0, 65535), MinimumParameters: params(1, 1, 1, 1056),
		MaximumParameters: params(65535, 64535, 65535, 65535), UserData: userData}
	reply, err := c.exchangeDomain(initial.Encode())
	if err != nil {
		return fmt.Errorf("%w: exchange GCC conference: %w", ErrMCSConnectFailed, err)
	}
	confirmed, err := mcs.DecodeConnectResponse(c.logMcs, reply)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMCSConnectFailed, err)
	}
	if confirmed.Result != 0 {
		return fmt.Errorf("%w: connect result %d", ErrMCSConnectFailed, confirmed.Result)
	}
	blocks, err := mcs.DecodeGCCConferenceCreateResponse(confirmed.UserData)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMCSConnectFailed, err)
	}
	_, security, network, err := mcs.DecodeServerData(c.logMcs, blocks)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMCSConnectFailed, err)
	}
	c.serverSec = security
	c.ioChannelID, c.messageChannelID = network.IOChannelID, network.MessageChannelID
	c.channelIDs = network.ChannelIDs
	c.channelMap = make(map[uint16]string, len(c.channelIDs))
	c.channelOpts = make(map[uint16]uint32, len(c.channelIDs))
	for i, id := range network.ChannelIDs[:min(len(network.ChannelIDs), len(channels))] {
		c.channelMap[id], c.channelOpts[id] = channels[i].Name, channels[i].Options
	}
	c.installChannelHandlers()
	return nil
}

func (c *Client) conferenceBlocks(channels []mcs.ChannelDef) []byte {
	o := c.opts
	var monitors []byte
	if len(o.Monitors) > 1 {
		var left, top, right, bottom int
		list := mcs.ClientMonitorData{Monitors: make([]mcs.MonitorDef, len(o.Monitors))}
		for i, m := range o.Monitors {
			x, y := m.X+m.Width, m.Y+m.Height
			left, top, right, bottom = min(left, m.X), min(top, m.Y), max(right, x), max(bottom, y)
			def := &list.Monitors[i]
			def.Left, def.Top, def.Right, def.Bottom = int32(m.X), int32(m.Y), int32(x-1), int32(y-1)
			if m.Primary {
				def.Flags = mcs.MonitorPrimary
			}
		}
		o.Width, o.Height = uint16(right-left), uint16(bottom-top)
		monitors = list.EncodeBlock()
	}
	core := mcs.DefaultClientCoreData(o.Width, o.Height, o.Depth, c.selectedProtocol)
	core.Version, core.ConnectionType = mcs.VersionRDP10, mcs.ConnectionTypeAutoDetect
	core.EarlyCapabilityFlags |= mcs.EarlyCapSupportMonitorLayout | mcs.EarlyCapSupportNetCharAutodetect | mcs.EarlyCapValidConnectionType
	if o.GFX {
		core.EarlyCapabilityFlags |= mcs.EarlyCapSupportDynvcGfxProtocol
	}
	if o.DesktopScaleFactor != 0 {
		dpi := 96 * float64(o.DesktopScaleFactor) / 100
		core.DesktopScaleFactor = o.DesktopScaleFactor
		core.DeviceScaleFactor = max(o.DeviceScaleFactor, 100)
		core.DesktopPhysicalWidth, core.DesktopPhysicalHeight = uint32(float64(o.Width)*25.4/dpi), uint32(float64(o.Height)*25.4/dpi)
	}
	cluster := mcs.ClientClusterData{Flags: mcs.RedirectionSupported | mcs.RedirectionVersion5<<2}
	if o.ConsoleSession {
		cluster.Flags |= mcs.RedirectedSessionIDFieldValid
	}
	security := mcs.ClientSecurityData{}
	if c.selectedProtocol == x224.ProtocolRDP {
		security.EncryptionMethods = sec.Method128Bit | sec.Method56Bit | sec.Method40Bit
	}
	network := mcs.ClientNetworkData{Channels: channels}
	dst := core.EncodeBlock()
	for _, b := range [...][]byte{cluster.EncodeBlock(), security.EncodeBlock(), network.EncodeBlock(), monitors, mcs.EncodeClientMessageChannel()} {
		dst = append(dst, b...)
	}
	return dst
}

func (c *Client) staticChannelOffer() []mcs.ChannelDef {
	const ordinary = mcs.ChannelOptionInitialized | mcs.ChannelOptionEncryptRDP |
		mcs.ChannelOptionCompressRDP | mcs.ChannelOptionShowProtocol
	offer := make([]mcs.ChannelDef, 0, 4)
	if c.opts.Clipboard {
		offer = append(offer, mcs.ChannelDef{Name: "cliprdr", Options: ordinary})
	}
	if c.opts.Sound != nil {
		// The Windows audio endpoint depends on a joined rdpdr channel.
		offer = append(offer, mcs.ChannelDef{Name: "rdpdr", Options: ordinary}, mcs.ChannelDef{Name: "rdpsnd", Options: ordinary})
	}
	return append(offer, mcs.ChannelDef{Name: "drdynvc", Options: mcs.ChannelOptionInitialized | mcs.ChannelOptionCompress})
}

func (c *Client) exchangeDomain(payload []byte) ([]byte, error) {
	if err := c.tpktConn.Write(x224.EncodeDataTPDU(payload)); err != nil {
		return nil, err
	}
	return c.readDomain()
}

func (c *Client) readDomain() ([]byte, error) {
	packet, err := c.tpktConn.Read()
	if err != nil {
		return nil, err
	}
	return x224.DecodeDataTPDU(packet)
}

func (c *Client) mcsErectDomain() error {
	return c.tpktConn.Write(x224.EncodeDataTPDU(mcs.EncodeErectDomainRequest()))
}

func (c *Client) mcsAttachUser() error {
	payload, err := c.exchangeDomain(mcs.EncodeAttachUserRequest())
	if err == nil {
		c.userChannelID, err = mcs.DecodeAttachUserConfirm(c.logMcs, payload)
	}
	if err != nil {
		return fmt.Errorf("%w: attach a user: %w", ErrMCSConnectFailed, err)
	}
	return nil
}

func (c *Client) mcsJoinChannels() error {
	for _, list := range [3][]uint16{{c.userChannelID, c.ioChannelID}, c.channelIDs, {c.messageChannelID}} {
		for _, id := range list {
			if id == 0 {
				continue
			}
			payload, err := c.exchangeDomain(mcs.EncodeChannelJoinRequest(c.userChannelID, id))
			if err == nil {
				_, err = mcs.DecodeChannelJoinConfirm(c.logMcs, payload)
			}
			if err != nil {
				return fmt.Errorf("%w: channel %d: %w", ErrMCSChannelJoinFailed, id, err)
			}
		}
	}
	return nil
}

func (c *Client) readDataPDU() (uint16, []byte, error) {
	payload, err := c.readDomain()
	if err != nil {
		return 0, nil, err
	}
	return mcs.DecodeSendDataIndication(c.logMcs, payload)
}

func (c *Client) channelWriter(name string) func([]byte) error {
	return func(data []byte) error { return c.sendChannelData(name, data) }
}

func (c *Client) installChannelHandlers() {
	if c.opts.Sound != nil {
		sound := rdpsnd.NewHandler(c.channelWriter("rdpsnd"), c.opts.Sound, c.log.With("channel", "rdpsnd"))
		c.soundHandler = sound
		c.registerChannelHandler("rdpdr", func(uint16, []byte) {})
		c.registerChannelHandler("rdpsnd", func(_ uint16, data []byte) {
			sound.SetSendFn(c.channelWriter("rdpsnd"))
			sound.ProcessPDU(data)
		})
	}
	if c.opts.Clipboard {
		clip := cliprdr.NewHandler(c.channelWriter("cliprdr"), c.log.With("channel", "cliprdr"))
		c.clipHandler.Store(clip)
		clip.OnRemoteCopy(func(text, image, files bool) {
			if notify := c.loadOnClipboardUpdate(); notify != nil {
				notify(text, image, files)
			}
		})
		clip.OnTextData(func(text string) {
			if notify := c.loadOnClipboardText(); notify != nil {
				notify(text)
			}
		})
		clip.OnImageData(func(png []byte) {
			if notify := c.loadOnClipboardImage(); notify != nil {
				notify(png)
			}
		})
		clip.OnRemoteFiles(func(files cliprdr.RemoteFiles, err error) {
			if notify := c.loadOnClipboardFiles(); notify != nil {
				notify(files, err)
			} else if files.Dir != "" {
				_ = os.RemoveAll(files.Dir)
			}
		})
		clip.OnRemoteFilesProgress(func(progress cliprdr.RemoteFilesProgress) {
			if notify := readCallback(c, &c.onClipboardFilesProgress); notify != nil {
				notify(progress)
			}
		})
		c.registerChannelHandler("cliprdr", func(_ uint16, data []byte) { clip.ProcessPDU(data) })
	}
	dynamic := dvc.NewHandler(c.channelWriter("drdynvc"), c.log.With("channel", "drdynvc"), vcChunkSize)
	c.dvc = dynamic
	dynamic.OnChannel(func(name string, ch *dvc.DynChannel) {
		write := func(data []byte) error { return dynamic.SendData(ch.ID, data) }
		switch name {
		case "Microsoft::Windows::RDS::Video::Control::v08.01", "Microsoft::Windows::RDS::Video::Data::v08.01", "AUDIO_PLAYBACK_LOSSY_DVC":
			ch.Reject()
			return
		case "AUDIO_PLAYBACK_DVC":
			sound := c.soundHandler
			if sound == nil {
				ch.Reject()
				return
			}
			c.soundDVC = ch
			ch.SetHandler(func(data []byte) {
				sound.SetSendFn(write)
				sound.ProcessPDU(data)
			})
			ch.OnClose(func() {
				if c.soundDVC == ch {
					c.soundDVC = nil
					sound.Reset()
				}
			})
			return
		case "ECHO":
			ch.SetHandler(func(data []byte) { _ = write(data) })
		case disp.ChannelName:
			c.bindDisplayControl(ch, write)
		case egfx.ChannelName:
			c.bindGraphics(ch, write)
		}
		if ready := c.loadOnDynChannel(); ready != nil {
			ready(name, ch)
		}
	})
	c.registerChannelHandler("drdynvc", func(_ uint16, data []byte) { dynamic.ProcessPDU(data) })
}

func (c *Client) bindDisplayControl(ch *dvc.DynChannel, write func([]byte) error) {
	screen := disp.NewHandler(write, c.log.With("channel", "disp"))
	c.displayMu.Lock()
	c.dispHandler = screen
	c.displayMu.Unlock()
	ch.SetHandler(screen.ProcessPDU)
	screen.OnReady(func() {
		c.displayMu.Lock()
		defer c.displayMu.Unlock()
		c.dispReady.Store(true)
		w, h, monitors := c.pendingResizeW, c.pendingResizeH, c.pendingMonitors
		c.pendingResizeW, c.pendingResizeH, c.pendingMonitors = 0, 0, nil
		var err error
		switch {
		case monitors != nil:
			err = screen.ResizeMulti(monitors)
		case w > 0 && h > 0:
			if scale := c.opts.DesktopScaleFactor; scale != 0 {
				err = screen.ResizeWithDPI(uint32(w), uint32(h), scale, c.opts.DeviceScaleFactor)
			} else {
				err = screen.Resize(uint32(w), uint32(h))
			}
		}
		if err != nil {
			c.log.Debug("RDP queued resize did not complete", "error", err)
		}
	})
}

func (c *Client) bindGraphics(ch *dvc.DynChannel, write func([]byte) error) {
	gfx := egfx.NewHandler(write, c.log.With("channel", "rdpgfx"))
	c.egfxHandler = gfx
	gfx.SetClearCodecDecoder(clearcodec.New(c.log.With("codec", "clear")))
	if !c.opts.NoAVC && c.loadOnH264Frame() != nil {
		gfx.SetAVCEnabled(true)
		gfx.OnH264Frame(func(frame *egfx.H264Frame) {
			if emit := c.loadOnH264Frame(); emit != nil {
				emit(frame)
			}
		})
	}
	gfx.OnBeginPaint(c.beginPaint)
	gfx.OnEndPaint(c.endPaint)
	gfx.OnResetGraphics(c.resetGraphics)
	gfx.OnStridedBitmap(func(_ uint16, x, y, w, h int, pixels []byte, stride int) {
		if c.framebuf != nil {
			c.framebuf.WriteRectStridedTopDown(x, y, w, h, pixels, stride)
		}
		if emit := c.loadOnDamage(); emit != nil {
			emit(x, y, w, h)
		}
		if emit := c.loadOnStridedBitmap(); emit != nil {
			emit(x, y, w, h, pixels, stride)
		}
	})
	if c.loadOnBitmap() != nil && c.loadOnStridedBitmap() == nil {
		gfx.OnBitmap(func(_ uint16, x, y, w, h int, pixels []byte) {
			if emit := c.loadOnBitmap(); emit != nil {
				c.egfxBitmapUpdate = BitmapUpdate{X: x, Y: y, Width: w, Height: h, BitsPerPixel: 32, TopDown: true, Data: pixels}
				emit(&c.egfxBitmapUpdate)
			}
		})
	}
	ch.SetHandler(gfx.ProcessPDU)
	ch.OnOpen(func() {
		if err := gfx.SendCapsAdvertise(); err != nil {
			c.log.Debug("RDP graphics capability announcement failed", "error", err)
		}
	})
}

func (c *Client) resetGraphics(w, h int) {
	if w < 1 || h < 1 {
		return
	}
	w, h = min(w, MaxDesktopSize), min(h, MaxDesktopSize)
	c.displayMu.Lock()
	c.opts.Width, c.opts.Height = uint16(w), uint16(h)
	c.displayMu.Unlock()
	c.framebufMu.Lock()
	if c.framebuf != nil {
		c.framebuf.Resize(w, h)
	}
	c.framebufMu.Unlock()
	if notify := c.loadOnResize(); notify != nil {
		notify(w, h)
	}
}
