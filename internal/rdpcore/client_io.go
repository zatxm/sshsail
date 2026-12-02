package rdp

import (
	"errors"
	"image"
	"slices"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/cliprdr"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/disp"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
)

type ClipboardFileOffer = cliprdr.Offer
type ClipboardFiles = cliprdr.RemoteFiles
type ClipboardFilesProgress = cliprdr.RemoteFilesProgress

var (
	ErrClipboardFilesUnsupported = cliprdr.ErrFileClipUnsupported
	ErrClipboardNotReady         = cliprdr.ErrNotReady
	ErrClipboardOff              = cliprdr.ErrClipboardDisabled
	ErrNothingToOffer            = cliprdr.ErrNothingToOffer
	ErrTooManyFiles              = cliprdr.ErrTooManyFiles
	ErrFileNameTooLong           = cliprdr.ErrNameTooLong

	ErrResizeUnsupported = errors.New("rdp: the server cannot change the desktop size in a running session")
)

func (c *Client) clipboard(fn func(*cliprdr.Handler) error) error {
	if handler := c.clipHandler.Load(); handler != nil {
		return fn(handler)
	}
	return ErrNotConnected
}

func (c *Client) SetClipboard(text string) error {
	return c.clipboard(func(h *cliprdr.Handler) error { return h.SetLocalClipboard(text) })
}
func (c *Client) SetClipboardImage(png []byte) error {
	return c.clipboard(func(h *cliprdr.Handler) error { return h.SetLocalImage(png) })
}
func (c *Client) SetClipboardFiles(paths []string) (offer ClipboardFileOffer, err error) {
	err = c.clipboard(func(h *cliprdr.Handler) error {
		var fault error
		offer, fault = h.SetLocalFiles(paths)
		return fault
	})
	return
}
func (c *Client) RequestClipboard() error { return c.clipboard((*cliprdr.Handler).RequestRemoteText) }
func (c *Client) RequestClipboardImage() error {
	return c.clipboard((*cliprdr.Handler).RequestRemoteImage)
}
func (c *Client) RequestClipboardFiles() error {
	return c.clipboard((*cliprdr.Handler).RequestRemoteFiles)
}
func (c *Client) ClipboardFilesInForce() bool {
	h := c.clipHandler.Load()
	return h != nil && h.FileClipboardInForce()
}
func (c *Client) CancelClipboardFiles() {
	if h := c.clipHandler.Load(); h != nil {
		h.CancelRemoteFiles()
	}
}
func (c *Client) SetClipboardEnabled(enabled bool) {
	if h := c.clipHandler.Load(); h != nil {
		h.SetEnabled(enabled)
	}
}

func (c *Client) Done() <-chan struct{} {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	return c.done
}

func (c *Client) input(kind, flags, a, b uint16) error {
	if c.State() != StateConnected && kind != pdu.InputSynchronize {
		return ErrNotConnected
	}
	var frame [pdu.SingleInputSize]byte
	pdu.WriteInputEvent(&frame, kind, flags, a, b)
	return c.sendDataPDU(pdu.PDUType2Input, frame[:])
}

func (c *Client) sendInputSynchronize() {
	if err := c.input(pdu.InputSynchronize, 0, 0, 0); err != nil {
		c.log.Debug("RDP input synchronization failed", "error", err)
	}
}

func keyFlags(pressed, repeat bool) uint16 {
	switch {
	case !pressed:
		return pdu.KbdFlagsRelease
	case repeat:
		return pdu.KbdFlagsDown
	default:
		return 0
	}
}

func (c *Client) SendKeyboard(scan uint16, pressed, repeat bool) error {
	flags := keyFlags(pressed, repeat)
	if scan>>8 == 0xe0 {
		flags |= pdu.KbdFlagsExtended
		scan &= 255
	}
	return c.input(pdu.InputScancode, flags, scan, 0)
}
func (c *Client) SendUnicode(code uint16, pressed, repeat bool) error {
	return c.input(pdu.InputUnicode, keyFlags(pressed, repeat), code, 0)
}
func (c *Client) SendMouse(x, y int, buttons uint16) error {
	return c.input(pdu.InputMouse, buttons, uint16(x), uint16(y))
}
func (c *Client) SendMouseWheel(x, y, delta int, horizontal bool) error {
	flags := pdu.PtrFlagsWheel
	if horizontal {
		flags = pdu.PtrFlagsHWheel
	}
	// Wheel rotations are 9-bit signed values, limited to 255 units per event.
	rotation := min(255, max(-255, min(3, max(-3, delta))*120))
	return c.SendMouse(x, y, flags|uint16(rotation&511))
}

func (c *Client) CanResize() bool { return c.dispReady.Load() }

func (c *Client) Resize(width, height int) error {
	return c.resize(width, height, 0, false)
}

func (c *Client) ResizeDisplay(width, height int, scale uint32) error {
	return c.resize(width, height, scale, true)
}

func (c *Client) resize(width, height int, scale uint32, live bool) error {
	c.displayMu.Lock()
	defer c.displayMu.Unlock()
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	o, control := c.opts, c.dispHandler
	if live && (control == nil || !c.dispReady.Load()) {
		return ErrResizeUnsupported
	}
	w, h := uint16(min(max(width, 1), MaxDesktopSize)), uint16(min(max(height, 1), MaxDesktopSize))
	if !live {
		scale = o.DesktopScaleFactor
	}
	if control != nil && control.Ready() {
		if err := resizeMonitor(control, w, h, scale, o.DeviceScaleFactor); err != nil {
			return err
		}
	} else if control == nil {
		defer func() { go c.resizeViaReconnect() }()
	} else {
		c.pendingResizeW, c.pendingResizeH, c.pendingMonitors = w, h, nil
	}
	o.Width, o.Height, o.DesktopScaleFactor = w, h, scale
	return nil
}

func resizeMonitor(control *disp.Handler, w, h uint16, scale, deviceScale uint32) error {
	if scale == 0 {
		return control.Resize(uint32(w), uint32(h))
	}
	return control.ResizeWithDPI(uint32(w), uint32(h), scale, deviceScale)
}

func (c *Client) ResizeMulti(layout []disp.MonitorLayout) error {
	c.displayMu.Lock()
	defer c.displayMu.Unlock()
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	if len(layout) == 0 {
		return errors.New("RDP monitor layout is empty")
	}
	o, control := c.opts, c.dispHandler
	monitors := slices.Clone(layout)
	var x0, y0, x1, y1 int64
	for i := range monitors {
		m := &monitors[i]
		x, y := int64(m.Left), int64(m.Top)
		x0, y0 = min(x0, x), min(y0, y)
		x1, y1 = max(x1, x+int64(m.Width)), max(y1, y+int64(m.Height))
		if m.DesktopScaleFactor == 0 {
			m.DesktopScaleFactor = o.DesktopScaleFactor
		}
		if m.DeviceScaleFactor == 0 {
			m.DeviceScaleFactor = o.DeviceScaleFactor
		}
	}
	if control != nil && control.Ready() {
		if err := control.ResizeMulti(monitors); err != nil {
			return err
		}
	} else if control == nil {
		o.Monitors = make([]MonitorConfig, len(monitors))
		for i, m := range monitors {
			o.Monitors[i] = MonitorConfig{X: int(m.Left), Y: int(m.Top), Width: int(m.Width), Height: int(m.Height), Primary: m.Flags&1 != 0}
		}
		defer func() { go c.resizeViaReconnect() }()
	} else {
		c.pendingResizeW, c.pendingResizeH, c.pendingMonitors = 0, 0, monitors
	}
	o.Width, o.Height = uint16(min(x1-x0, MaxDesktopSize)), uint16(min(y1-y0, MaxDesktopSize))
	return nil
}

func (c *Client) RefreshRect(x, y, w, h int) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	right, bottom := x+max(1, w)-1, y+max(1, h)-1
	return c.sendDataPDU(pdu.PDUType2RefreshRect, pdu.EncodeRefreshRect(uint16(x), uint16(y), uint16(right), uint16(bottom)))
}

func (c *Client) SetOutputSuppressed(suppressed bool) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	if suppressed {
		return c.sendDataPDU(pdu.PDUType2SuppressOutput, pdu.EncodeSuppressOutput(false, 0, 0, 0, 0))
	}
	w, h := c.FramebufferDims()
	if w == 0 || h == 0 {
		return nil
	}
	return c.sendDataPDU(pdu.PDUType2SuppressOutput,
		pdu.EncodeSuppressOutput(true, 0, 0, uint16(w-1), uint16(h-1)))
}

func (c *Client) palette() *[256][3]byte {
	if f := c.framebuf; f != nil {
		return &f.Palette
	}
	return nil
}

func (c *Client) FramebufferDims() (int, int) {
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	if f := c.framebuf; f != nil {
		return f.Width, f.Height
	}
	return 0, 0
}

// FramebufferTopDown allocates an independent RGBA snapshot.
func (c *Client) FramebufferTopDown() ([]byte, int, int) {
	c.frameMu.RLock()
	defer c.frameMu.RUnlock()
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	if f := c.framebuf; f != nil {
		rgba := make([]byte, len(f.Pixels))
		copyScreenRows(f, rgba)
		return rgba, f.Width, f.Height
	}
	return nil, 0, 0
}

// FramebufferWriteTopDown writes an RGBA snapshot into caller-owned storage.
func (c *Client) FramebufferWriteTopDown(dst []byte) (int, int) {
	c.frameMu.RLock()
	defer c.frameMu.RUnlock()
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	if f := c.framebuf; f != nil && len(dst) >= len(f.Pixels) {
		copyScreenRows(f, dst)
		return f.Width, f.Height
	}
	return 0, 0
}

func copyScreenRows(f *Framebuffer, dst []byte) {
	for y := 0; y < f.Height; y++ {
		copy(dst[y*f.Stride:], f.scanline(0, y, f.Width))
	}
}

// ReadRectBGRA supplies clipped top-down bands while the screen is stable.
// emit borrows the supplied scratch for the duration of each call.
func (c *Client) ReadRectBGRA(scratch []byte, x, y, w, h, bandRows int, emit func(int, int, int, int, []byte, int)) {
	if w < 1 || h < 1 || bandRows < 1 || emit == nil {
		return
	}
	c.frameMu.RLock()
	defer c.frameMu.RUnlock()
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	f := c.framebuf
	if f == nil {
		return
	}
	box := (image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(x+w, y+h)}).Intersect(f.bounds())
	if box.Empty() {
		return
	}
	stride := box.Dx() * 4
	bandRows = min(bandRows, len(scratch)/stride)
	if bandRows == 0 {
		return
	}
	for top := box.Min.Y; top < box.Max.Y; top += bandRows {
		rows := min(bandRows, box.Max.Y-top)
		for row := 0; row < rows; row++ {
			src := f.scanline(box.Min.X, top+row, box.Dx())
			dst := scratch[row*stride:][:stride]
			for i := 0; i < stride; i += 4 {
				dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
			}
		}
		emit(box.Min.X, top, box.Dx(), rows, scratch[:rows*stride], stride)
	}
}
