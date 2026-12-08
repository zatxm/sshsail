package main

import (
	"bytes"
	"context"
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

func fitNotebookImage(img image.Image) *ui.Element {
	return ui.Canvas(1, 1, func(p *ui.Painter) {
		r, b := p.Bounds(), img.Bounds()
		zoom := min(r.W/float32(b.Dx()), r.H/float32(b.Dy()))
		w, h := float32(b.Dx())*zoom, float32(b.Dy())*zoom
		p.Image(img, ui.Rect{X: (r.W - w) / 2, Y: (r.H - h) / 2, W: w, H: h})
	}).Fill().Label("Image")
}

func (c *notebookCanvas) pickImage() {
	a := c.n.a
	a.filePicker(a.tr("插入图片"), a.tr("打开"), "", false, func(path string) {
		c.importFile(path, true)
	}, zenity.FileFilter{Name: a.tr("图片文件"), Patterns: []string{"*.png", "*.jpg", "*.jpeg", "*.gif", "*.webp", "*.bmp"}, CaseFold: true})
}

func (c *notebookCanvas) pasteImage() {
	c.importAttachment("clipboard.png", true, readNotebookClipboard)
}

func (c *notebookCanvas) loadVisibleThumbnail() {
	if c.closed {
		return
	}

	if c.loading {
		return
	}
	for _, id := range c.visible {
		w := c.widgets[id]
		if w == nil || w.picture == nil || w.requested {
			continue
		}
		w.requested = true
		asset := c.block(id).Asset
		c.loading = true
		go func() {
			img, err := readNotebookThumbnail(c.n.file, asset)
			c.n.a.post(func() {
				c.loading = false
				if c.closed {
					return
				}
				if w == c.widgets[id] && w.requested {
					if err != nil {
						w.picture.Children(ui.Text(c.n.a.tr("无法读取图片")).Muted())
					} else {
						w.picture.Children(fitNotebookImage(img))
					}
				}
				c.loadVisibleThumbnail()
			})
		}()
		return
	}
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
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	ratio := min(1, float64(768)/float64(max(b.Dx(), b.Dy())))
	w, h := max(1, int(float64(b.Dx())*ratio)), max(1, int(float64(b.Dy())*ratio))
	thumb := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), src, b, draw.Src, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, thumb, &jpeg.Options{Quality: 80}); err == nil {
		_ = writeNotebookFile(file, notebookThumbnails, key, out.Bytes())
	}
	return thumb, nil
}

func (c *notebookCanvas) viewImage(asset string) {
	a := c.n.a
	if c.closed || c.viewing {
		return
	}
	c.viewing = true
	go func() {
		data, err := readNotebookImage(c.n.file, asset)
		var img image.Image
		if err == nil {
			img, _, err = image.Decode(bytes.NewReader(data))
		}
		a.post(func() {
			c.viewing = false
			if c.closed {
				return
			}
			if err != nil {
				c.message(a.tr(err.Error()))
				return
			}
			a.showDialog(ui.Dialog(a.tr("原图"), fitNotebookImage(img).Grow(1)).Size(1000, 680), nil)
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
