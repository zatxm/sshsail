package rdp

import (
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/cliprdr"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/dvc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/egfx"
)

func (c *Client) State() ConnectionState         { return ConnectionState(c.state.Load()) }
func (c *Client) setState(value ConnectionState) { c.state.Store(int32(value)) }

func readCallback[T any](c *Client, slot *T) T {
	c.cbMu.RLock()
	fn := *slot
	c.cbMu.RUnlock()
	return fn
}

func writeCallback[T any](c *Client, slot *T, fn T) {
	c.cbMu.Lock()
	*slot = fn
	c.cbMu.Unlock()
}

func (c *Client) OnBitmap(fn func(*BitmapUpdate))        { writeCallback(c, &c.onBitmap, fn) }
func (c *Client) loadOnBitmap() func(*BitmapUpdate)      { return readCallback(c, &c.onBitmap) }
func (c *Client) OnH264Frame(fn func(*egfx.H264Frame))   { writeCallback(c, &c.onH264Frame, fn) }
func (c *Client) loadOnH264Frame() func(*egfx.H264Frame) { return readCallback(c, &c.onH264Frame) }
func (c *Client) OnStridedBitmap(fn func(int, int, int, int, []byte, int)) {
	writeCallback(c, &c.onStridedBitmap, fn)
}
func (c *Client) loadOnStridedBitmap() func(int, int, int, int, []byte, int) {
	return readCallback(c, &c.onStridedBitmap)
}
func (c *Client) OnPointer(fn func(*PointerUpdate))   { writeCallback(c, &c.onPointer, fn) }
func (c *Client) loadOnPointer() func(*PointerUpdate) { return readCallback(c, &c.onPointer) }
func (c *Client) OnResize(fn func(int, int))          { writeCallback(c, &c.onResize, fn) }
func (c *Client) loadOnResize() func(int, int)        { return readCallback(c, &c.onResize) }
func (c *Client) OnDynChannel(fn func(string, *dvc.DynChannel)) {
	writeCallback(c, &c.onDynChannel, fn)
}
func (c *Client) loadOnDynChannel() func(string, *dvc.DynChannel) {
	return readCallback(c, &c.onDynChannel)
}
func (c *Client) OnDisconnect(fn func(error))   { writeCallback(c, &c.onDisconnect, fn) }
func (c *Client) loadOnDisconnect() func(error) { return readCallback(c, &c.onDisconnect) }
func (c *Client) GetOnDisconnect() func(error)  { return c.loadOnDisconnect() }
func (c *Client) OnReconnecting(fn func())      { writeCallback(c, &c.onReconnecting, fn) }
func (c *Client) loadOnReconnecting() func()    { return readCallback(c, &c.onReconnecting) }
func (c *Client) GetOnReconnecting() func()     { return c.loadOnReconnecting() }
func (c *Client) OnReconnected(fn func())       { writeCallback(c, &c.onReconnected, fn) }
func (c *Client) loadOnReconnected() func()     { return readCallback(c, &c.onReconnected) }
func (c *Client) GetOnReconnected() func()      { return c.loadOnReconnected() }
func (c *Client) OnClipboardUpdate(fn func(bool, bool, bool)) {
	writeCallback(c, &c.onClipboardUpdate, fn)
}
func (c *Client) loadOnClipboardUpdate() func(bool, bool, bool) {
	return readCallback(c, &c.onClipboardUpdate)
}
func (c *Client) OnClipboardFiles(fn func(cliprdr.RemoteFiles, error)) {
	writeCallback(c, &c.onClipboardFiles, fn)
}
func (c *Client) loadOnClipboardFiles() func(cliprdr.RemoteFiles, error) {
	return readCallback(c, &c.onClipboardFiles)
}
func (c *Client) OnClipboardText(fn func(string))    { writeCallback(c, &c.onClipboardText, fn) }
func (c *Client) loadOnClipboardText() func(string)  { return readCallback(c, &c.onClipboardText) }
func (c *Client) OnClipboardImage(fn func([]byte))   { writeCallback(c, &c.onClipboardImage, fn) }
func (c *Client) loadOnClipboardImage() func([]byte) { return readCallback(c, &c.onClipboardImage) }
func (c *Client) OnClipboardFilesProgress(fn func(ClipboardFilesProgress)) {
	writeCallback(c, &c.onClipboardFilesProgress, fn)
}

func (c *Client) OnBeginPaint(fn func()) { writeCallback(c, &c.onBeginPaint, fn) }
func (c *Client) OnEndPaint(fn func())   { writeCallback(c, &c.onEndPaint, fn) }

func (c *Client) beginPaint() {
	c.paintDepth++
	if c.paintDepth == 1 {
		if emit := readCallback(c, &c.onBeginPaint); emit != nil {
			emit()
		}
	}
}

func (c *Client) endPaint() {
	if c.paintDepth != 0 {
		c.paintDepth--
		if c.paintDepth == 0 {
			if emit := readCallback(c, &c.onEndPaint); emit != nil {
				emit()
			}
		}
	}
}
