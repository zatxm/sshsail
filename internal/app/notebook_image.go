package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"golang.org/x/image/draw"
)

const notebookThumbnails = "notebook-thumbnails"

func fitNotebookImage(img image.Image, alignLeft bool) *ui.Element {
	return ui.Canvas(1, 1, func(p *ui.Painter) {
		r, b := p.Bounds(), img.Bounds()
		zoom := min(r.W/float32(b.Dx()), r.H/float32(b.Dy()))
		w, h := float32(b.Dx())*zoom, float32(b.Dy())*zoom
		x := float32(0)
		if !alignLeft {
			x = (r.W - w) / 2
		}
		p.Image(img, ui.Rect{X: x, Y: (r.H - h) / 2, W: w, H: h})
	}).Fill().Label("Image")
}

func (c *notebookCanvas) pickImage(at notebookCaret) {
	if c.mobile != nil {
		c.mobile.pick(at, true)
		return
	}
	a := c.host
	a.filePicker(a.tr("插入图片"), a.tr("打开"), "", false, func(path string) {
		c.importFile(path, true, at)
	}, zenity.FileFilter{Name: a.tr("图片文件"), Patterns: []string{"*.png", "*.jpg", "*.jpeg", "*.gif", "*.webp", "*.bmp"}, CaseFold: true})
}

func (c *notebookCanvas) pasteImage(at notebookCaret) {
	c.importAttachment("clipboard.png", true, readNotebookClipboard, at)
}

func (c *notebookCanvas) loadVisibleThumbnail() {
	if c.closed || c.loading || !c.thumbnailsDirty || c.host.app == nil {
		return
	}
	view := c.layer.Bounds()
	for w := range c.visibleWidgets {
		if c.loadFlowThumbnail(w, view) {
			return
		}
		if w.picture == nil || w.requested {
			continue
		}
		r := w.picture.Bounds()
		if r.W <= 0 || r.H <= 0 || r.X >= view.X+view.W || r.X+r.W <= view.X ||
			r.Y >= view.Y+view.H || r.Y+r.H <= view.Y {
			continue
		}
		w.requested = true
		asset := c.block(w.id).Asset
		c.loading = true
		read := c.imageReader(asset, true)
		go func() {
			img, err := read()
			c.host.post(func() {
				c.loading = false
				if c.closed {
					return
				}
				for live := range c.visibleWidgets {
					if live != w {
						continue
					}
					if err != nil {
						w.picture.Children(ui.Text(c.host.tr("无法读取图片")).TextColor(ui.Light.Muted))
					} else {
						w.picture.Children(fitNotebookImage(img, true))
					}
					break
				}
				c.loadVisibleThumbnail()
			})
		}()
		return
	}
	c.thumbnailsDirty = false
}

func (c *notebookCanvas) loadFlowThumbnail(w *notebookWidget, view ui.Rect) bool {
	if !w.formatted || w.richText == nil || len(w.flow.runs) == 0 {
		return false
	}
	r := w.richText.Bounds()
	for _, run := range w.flow.runs {
		_, loaded := w.flow.images[run.token]
		if run.kind != "image" || loaded || r.X+w.flow.left+run.x >= view.X+view.W ||
			r.X+w.flow.left+run.x+run.w <= view.X || r.Y+w.flow.top+run.y >= view.Y+view.H ||
			r.Y+w.flow.top+run.y+run.height <= view.Y {
			continue
		}
		item := c.block(w.id)
		if item == nil || item.object(run.token) == nil {
			continue
		}
		if w.flow.images == nil {
			w.flow.images = make(map[rune]image.Image)
		}
		w.flow.images[run.token] = nil
		asset := item.object(run.token).Asset
		c.loading = true
		read := c.imageReader(asset, true)
		go func() {
			img, err := read()
			c.host.post(func() {
				c.loading = false
				if c.closed {
					return
				}
				if err == nil {
					for live := range c.visibleWidgets {
						if _, stillNeeded := w.flow.images[run.token]; live == w && stillNeeded {
							w.flow.images[run.token] = img
							w.richText.Refresh()
							break
						}
					}
				}
				c.loadVisibleThumbnail()
			})
		}()
		return true
	}
	return false
}

func readNotebookThumbnail(file, asset string) (image.Image, error) {
	if !safeID(asset) {
		return nil, errors.New("无效的图片编号")
	}
	key := asset + ".jpg"
	f, err := os.Open(notebookPath(file, notebookThumbnails, key))
	if err == nil {
		img, e := jpeg.Decode(f)
		f.Close()
		if e == nil {
			return img, nil
		}
	}
	raw, err := readNotebookImage(file, asset)
	if err != nil {
		return nil, err
	}
	thumb, err := notebookThumbnail(raw)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, thumb, &jpeg.Options{Quality: 80}); err == nil {
		_ = writeNotebookFile(file, notebookThumbnails, key, out.Bytes())
	}
	return thumb, nil
}

func notebookThumbnail(raw []byte) (image.Image, error) {
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	ratio := min(1, float64(768)/float64(max(b.Dx(), b.Dy())))
	w, h := max(1, int(float64(b.Dx())*ratio)), max(1, int(float64(b.Dy())*ratio))
	thumb := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), src, b, draw.Src, nil)
	return thumb, nil
}

// Snapshot the immutable record on the UI thread before decoding off-thread.
func (c *notebookCanvas) imageReader(asset string, thumbnail bool) func() (image.Image, error) {
	var encoded json.RawMessage
	if c.mobile != nil {
		encoded = c.mobile.asset("note-image/" + asset)
	}
	return func() (image.Image, error) {
		var raw []byte
		if c.mobile != nil {
			if err := json.Unmarshal(encoded, &raw); err != nil {
				return nil, err
			}
			if _, err := notebookImageConfig(raw); err != nil {
				return nil, err
			}
			if thumbnail {
				return notebookThumbnail(raw)
			}
		} else {
			if thumbnail {
				return readNotebookThumbnail(c.host.file, asset)
			}
			var err error
			raw, err = readNotebookImage(c.host.file, asset)
			if err != nil {
				return nil, err
			}
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		return img, err
	}
}

func (c *notebookCanvas) viewImage(asset string) {
	a := c.host
	if c.closed || c.viewing {
		return
	}
	c.viewing = true
	read := c.imageReader(asset, false)
	go func() {
		img, err := read()
		a.post(func() {
			c.viewing = false
			if c.closed {
				return
			}
			if err != nil {
				c.message(a.tr(err.Error()))
				return
			}
			a.showDialog(ui.Dialog(a.tr("原图"), fitNotebookImage(img, false).Grow(1)).Size(1000, 680), nil)
		})
	}()
}

func readNotebookClipboard(ctx context.Context) ([]byte, error) {
	noImage := errors.New("剪贴板没有可读取的图片，可用插入图片打开文件")
	switch runtime.GOOS {
	case "windows":
		powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		cmd := backgroundCommand(ctx, powershell, "-NoProfile", "-NonInteractive", "-STA", "-Command", `Add-Type -AssemblyName System.Windows.Forms
$im = [Windows.Forms.Clipboard]::GetImage()
if ($null -ne $im) { $im.Save([Console]::OpenStandardOutput(), [Drawing.Imaging.ImageFormat]::Png); $im.Dispose() }`)
		return notebookImageOutput(cmd, noImage)
	case "darwin":
		temp, err := os.CreateTemp("", "sshsail-clipboard-*.png")
		if err != nil {
			return nil, err
		}
		name := temp.Name()
		temp.Close()
		defer os.Remove(name)
		script := `on run argv
set dataPNG to the clipboard as «class PNGf»
set targetFile to open for access (POSIX file (item 1 of argv)) with write permission
try
    set eof targetFile to 0
    write dataPNG to targetFile
    close access targetFile
on error errText
    close access targetFile
    error errText
end try
end run`
		if err := exec.CommandContext(ctx, "osascript", "-e", script, name).Run(); err != nil {
			return nil, noImage
		}
		file, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(io.LimitReader(file, notebookCloudAttachmentLimit+1))
	default:
		var commands []*exec.Cmd
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			commands = append(commands, exec.CommandContext(ctx, "wl-paste", "--no-newline", "--type", "image/png"))
		}
		if os.Getenv("DISPLAY") != "" {
			commands = append(commands, exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", "image/png", "-o"))
		}
		for _, cmd := range commands {
			if data, err := notebookImageOutput(cmd, noImage); err == nil {
				return data, nil
			}
		}
		return nil, noImage
	}
}

func notebookImageOutput(cmd *exec.Cmd, noImage error) ([]byte, error) {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		pipe.Close()
		return nil, noImage
	}
	raw, readErr := io.ReadAll(io.LimitReader(pipe, notebookCloudAttachmentLimit+1))
	pipe.Close()
	if err := cmd.Wait(); readErr != nil || len(raw) == 0 || err != nil && len(raw) <= notebookCloudAttachmentLimit {
		return nil, noImage
	}
	return raw, nil
}
