package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/httpclient"
)

const notebookFiles = "notebook-files"
const notebookLocalAttachmentLimit = 2 << 20
const notebookCloudAttachmentLimit = 20 << 20
const notebookMaxFileBytes = 12 << 20 // Existing local attachments and archives.

var errNotebookAttachmentTooLarge = errors.New("图片或附件超过20MiB，无法上传")

func validNotebookFilename(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func readNotebookFile(path string) ([]byte, error) {
	return readNotebookFileLimit(path, notebookMaxFileBytes)
}

func readNotebookFileLimit(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("请选择普通文件")
	}
	tooLarge := errNotebookAttachmentTooLarge
	if limit == notebookMaxFileBytes {
		tooLarge = errors.New("附件必须是12MiB以内的普通文件")
	}
	if info.Size() > int64(limit) {
		return nil, tooLarge
	}
	data, err := readSized(f, info.Size(), int64(limit))
	if len(data) > limit {
		return nil, tooLarge
	}
	return data, err
}

func (c *notebookCanvas) importFile(path string, picture bool, at notebookCaret) {
	if c.closed || c.importing {
		return
	}
	a := c.host
	info, err := os.Stat(path)
	if err != nil {
		c.message(a.tr(err.Error()))
		return
	}
	name := filepath.Base(path)
	read := func(context.Context) ([]byte, error) {
		return readNotebookFileLimit(path, notebookCloudAttachmentLimit)
	}
	switch {
	case !info.Mode().IsRegular():
		c.message(a.tr("请选择普通文件"))
	case info.Size() > notebookCloudAttachmentLimit:
		c.message(a.tr(errNotebookAttachmentTooLarge.Error()))
	case info.Size() > notebookLocalAttachmentLimit:
		c.confirmCloudAttachment(name, read, at)
	default:
		c.importAttachment(name, picture, read, at)
	}
}

func (c *notebookCanvas) importAttachment(name string, picture bool, read func(context.Context) ([]byte, error), at notebookCaret) {
	if c.closed || c.importing {
		return
	}
	a := c.host
	if !validNotebookFilename(name) {
		c.message(a.tr("无效的附件文件名"))
		return
	}
	if c.page.blockCount() >= notebookMaxBlocks {
		c.message(a.tr("页面内容块已达上限"))
		return
	}
	c.importing = true
	c.message("")
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		raw, err := read(ctx)
		if err == nil && len(raw) > notebookCloudAttachmentLimit {
			err = errNotebookAttachmentTooLarge
		}
		if err == nil && len(raw) > notebookLocalAttachmentLimit {
			a.post(func() {
				c.importing = false
				if !c.closed {
					c.confirmCloudAttachment(name, func(context.Context) ([]byte, error) {
						return raw, nil
					}, at)
				}
				c.releaseAfterImport()
			})
			return
		}
		b := notebookBlock{Kind: "file", Text: name, Asset: rand.Text(), Width: 280, Height: 90}
		dir := notebookFiles
		if err == nil && picture {
			var cfg image.Config
			cfg, err = notebookImageConfig(raw)
			b.Kind, b.Text, dir = "image", "", notebookImages
			b.Width = min(460, max(120, cfg.Width))
			if err == nil {
				b.Height = min(900, max(86, 24+b.Width*cfg.Height/cfg.Width))
			}
		}
		if err == nil && c.mobile == nil {
			err = writeNotebookFile(c.host.file, dir, b.Asset, raw)
		}
		a.post(func() {
			c.importing = false
			defer c.releaseAfterImport()
			if err != nil {
				if !c.closed {
					c.message(a.tr(err.Error()))
				}
				return
			}
			if c.mobile != nil {
				if !c.closed {
					key := noteAssetKey(&b)
					c.mobile.pending[key], _ = json.Marshal(raw)
					if !c.placeAttachment(b, at) {
						delete(c.mobile.pending, key)
					}
				}
			} else if c.closed || !c.placeAttachment(b, at) {
				_ = os.Remove(notebookPath(c.host.file, dir, b.Asset))
			}
		})
	}()
}

func (c *notebookCanvas) placeAttachment(b notebookBlock, at notebookCaret) bool {
	return c.insertObject(at, b)
}

func (c *notebookCanvas) releaseAfterImport() {
	if c.host.release != nil {
		c.host.release()
	}
}

func (c *notebookCanvas) pickAttachment(at notebookCaret) {
	if c.mobile != nil {
		c.mobile.pick(at, false)
		return
	}
	a := c.host
	a.filePicker(a.tr("添加附件"), a.tr("打开"), "", false, func(path string) {
		c.importFile(path, false, at)
	})
}

func (c *notebookCanvas) confirmCloudAttachment(name string, read func(context.Context) ([]byte, error), at notebookCaret) {
	a := c.host
	if !validNotebookFilename(name) {
		c.message(a.tr("无效的附件文件名"))
		return
	}
	if c.page.blockCount() >= notebookMaxBlocks {
		c.message(a.tr("页面内容块已达上限"))
		return
	}
	target := a.cfg.activeSync()
	var secret string
	var object NotebookObject
	if c.mobile != nil {
		target, secret, object = c.mobile.Cloud("")
	}
	if target.Kind == "" {
		c.message(a.tr("附件超过2MiB，请先在备份和同步中启用同步服务"))
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	body := ui.WrappedText(a.trf("「%s」超过2MiB。上传到%s后可下载，无法预览。", name, a.tr(target.Kind))).FillWidth()
	problem := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	upload := ui.PrimaryButton(a.tr("上传"), nil)
	panel := ui.Dialog(a.tr("上传云端附件"), ui.Column(body, problem).Gap(8),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), upload).Width(460)
	c.importing = true
	upload.OnClick(func() {
		upload.Busy(true).Disabled(true)
		problem.Hidden(true)
		go func() {
			var b notebookBlock
			raw, err := read(ctx)
			if err == nil && ctx.Err() == nil {
				if object != nil {
					b, err = uploadNoteFile(ctx, target, name, raw, secret, object)
				} else {
					b, err = uploadNotebookAttachment(ctx, target, name, raw)
				}
			}
			logBackupFailure("notebook-upload", "upload-attachment", target.Kind, err)
			a.post(func() {
				if c.closed || a.currentDialog() != panel {
					return
				}
				if err != nil {
					problem.SetText(a.tr(redactSensitive(httpclient.RedactError(err).Error()))).Hidden(false)
					upload.Busy(false).Disabled(false)
					return
				}
				c.placeAttachment(b, at)
				a.doc.CloseDialog()
			})
		}()
	})
	a.showDialog(panel, func() {
		cancel()
		c.importing = false
		c.releaseAfterImport()
	})
}

func (c *notebookCanvas) downloadAttachment(b notebookBlock) {
	if c.mobile != nil {
		c.mobile.download(b)
		return
	}
	a := c.host
	var target syncPrefs
	if b.Cloud != nil {
		for _, p := range a.cfg.SyncServices {
			if notebookAttachmentTarget(p) == b.Cloud.Target {
				target = p.withProxy(a.cfg.ProxyURL)
				break
			}
		}
		if target.Kind == "" {
			c.message(a.tr("请配置此附件原来使用的同步服务"))
			return
		}
	}
	a.filePicker(a.tr("下载附件"), a.tr("保存"), b.Text, true, func(path string) {
		go func() {
			var raw []byte
			var err error
			if b.Cloud != nil {
				raw, err = downloadNotebookAttachment(a.ctx, target, b)
				logBackupFailure("notebook-download", "download-attachment", target.Kind, err)
			} else {
				raw, err = readNotebookFile(notebookPath(c.host.file, notebookFiles, b.Asset))
			}
			if err == nil {
				err = writeAtomic(path, bytes.NewReader(raw))
			}
			if err != nil {
				a.post(func() {
					if !c.closed {
						c.message(a.tr(redactSensitive(httpclient.RedactError(err).Error())))
					}
				})
			}
		}()
	})
}
