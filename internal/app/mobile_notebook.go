package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
)

// The editor uses the phone's encrypted vault and Android document picker.
// No notebook index, recovery file or thumbnail cache is written to disk.
type MobileNotebook struct {
	Items     backup.Records
	Save      func(Note, Note, backup.Records) error
	Browse    func(string) bool
	Read      func(int) (string, []byte, error)
	Write     func(context.Context, string, []byte) error
	Cloud     func(string) (SyncTarget, string, NotebookObject)
	c         *notebookCanvas
	pending   backup.Records
	x, y      float32
	cancelled bool
	scale     float32
	dialog    *ui.Element
	zoom      *ui.Element
}

func (m *MobileNotebook) Open(ctx context.Context, a *fego.Application, w *fego.Window, doc *ui.Document, v fego.View, n Note) (*ui.Element, error) {
	if !n.Canvas || n.Document == nil || n.Document.validate() != nil {
		return nil, errors.New("无效的笔记页面")
	}
	m.scale = 1
	host := &notebookHost{app: a, w: w, ctx: ctx, view: v, doc: doc, cfg: &Settings{},
		post: func(fn func()) { a.Post(fn) }, contentScale: func() float32 { return m.scale },
		setNotebookCursor: func(string) {}, currentDialog: func() *ui.Element { return m.dialog },
		showDialog: func(panel *ui.Element, dismiss func()) {
			m.dialog = panel
			doc.ShowDialogWithDismiss(panel, func() {
				m.dialog = nil
				if dismiss != nil {
					dismiss()
				}
			})
		},
	}
	c := canvasForPage(host, n.ID, true, *n.Document)
	m.c, c.mobile = c, m
	m.pending = backup.Records{}
	content := c.content()
	m.zoom = ui.Row(c.zoomButtons()...).Gap(4).AlignItems(ui.Center)
	return content, nil
}

func (m *MobileNotebook) Zoom() *ui.Element {
	return m.zoom
}

func (m *MobileNotebook) savePage() (string, error) {
	c := m.c
	var n Note
	if err := json.Unmarshal(m.Items["note/"+c.id], &n); err != nil {
		return "", errors.New("笔记页面已变化，请重新打开")
	}
	n = n.Page()
	if n.Document == nil || n.Document.Revision != c.page.Revision {
		return "", errors.New("笔记页面已变化，请重新打开")
	}
	page := c.page.saved()
	page.Revision = rand.Text()
	previous := n
	n.Document = &page
	var assets backup.Records
	if len(m.pending) > 0 {
		assets = backup.Records{}
		for b := range page.contents {
			key := noteAssetKey(b)
			if data := m.pending[key]; data != nil {
				assets[key] = data
			}
		}
	}
	if err := m.Save(previous, n, assets); err != nil {
		return "", err
	}
	clear(m.pending)
	return page.Revision, nil
}

func (m *MobileNotebook) Close() bool {
	if m.c.popup != nil {
		m.c.closePopup()
		return false
	}
	if !m.c.flush() {
		return false
	}
	m.c.close()
	return true
}

func (m *MobileNotebook) Layout() {
	if !m.c.host.doc.OverlayOpen() {
		m.c.layoutVisible()
	}
}
func (m *MobileNotebook) Selection(nodes []fego.AccessNode) {
	if m.dialog == nil {
		m.c.captureSelection(nodes)
	}
}
func (m *MobileNotebook) Clipboard(text string, copy bool) string {
	return m.c.filterClipboard(text, copy)
}

// Android changes a vertical drag to Cancel + Scroll. Keep captured strokes
// and grip drags continuous, leaving ordinary swipes to pan the canvas.
func (m *MobileNotebook) Event(e fego.Event, scale float32) {
	c := m.c
	a := c.host
	m.scale = scale
	if e.Kind == fego.Focus && !e.Focused {
		c.pointer(e)
		c.flush()
	}
	if c.menuEvent(e) {
		return
	}
	if !a.doc.OverlayOpen() {
		captured := c.drag.id != "" || c.drawing != nil && c.drawing.active
		if m.cancelled && e.Kind != fego.Scroll && e.Kind != fego.Paint {
			c.pointer(fego.Event{Kind: fego.PointerCancel})
			m.cancelled = false
			captured = false
		}
		if captured && e.Kind == fego.PointerCancel {
			m.cancelled = true
			return
		}
		if captured && e.Kind == fego.Scroll && e.ScrollPhase != 0 {
			m.cancelled = false
			e.Kind, e.Button = fego.PointerMove, 1
			if e.ScrollPhase == 2 {
				e.Kind = fego.PointerUp
			}
			e.X, e.Y = m.x-e.DX, m.y-e.DY
		}
		if e.Kind == fego.PointerDown || e.Kind == fego.PointerMove {
			m.x, m.y = e.X, e.Y
		}
		if e.Kind == fego.PointerDown || e.Kind == fego.PointerUp || e.Kind == fego.PointerCancel {
			if draft := c.draftClickedAway(e); draft != nil {
				defer func() {
					if c.draft == draft {
						c.discardDraft()
					}
				}()
			}
		}
		if (e.Kind == fego.Text || e.Kind == fego.TextEdit) && strings.ContainsFunc(e.Text, notebookObjectRune) {
			e.Text = m.Clipboard(e.Text, false)
		}
		if c.pointer(e) || c.flowKey(e) {
			return
		}
	}
	a.view.Event(e)
}

func (m *MobileNotebook) asset(key string) json.RawMessage {
	if data := m.pending[key]; data != nil {
		return data
	}
	return m.Items[key]
}

func (m *MobileNotebook) pick(at notebookCaret, picture bool) {
	c := m.c
	if c.importing {
		return
	}
	c.importing = true
	go func() {
		name, data, err := m.Read(notebookCloudAttachmentLimit)
		c.host.post(func() {
			c.importing = false
			if c.closed || errors.Is(err, context.Canceled) {
				return
			}
			if err != nil {
				c.message(err.Error())
				return
			}
			c.importAttachment(filepath.Base(name), picture, func(context.Context) ([]byte, error) { return data, nil }, at)
		})
	}()
}

func (m *MobileNotebook) download(b notebookBlock) {
	c := m.c
	if c.importing {
		return
	}
	a := c.host
	encoded := m.asset(noteAssetKey(&b))
	var p SyncTarget
	var object NotebookObject
	if b.Cloud != nil {
		p, _, object = m.Cloud(b.Cloud.Target)
		if object == nil {
			c.message("请配置此附件原来使用的同步服务")
			return
		}
	}
	c.importing = true
	go func() {
		var data []byte
		var err error
		if b.Cloud == nil {
			err = json.Unmarshal(encoded, &data)
		} else {
			data, err = downloadNoteFile(a.ctx, p, b, object)
		}
		if err == nil {
			err = m.Write(a.ctx, b.Text, data)
		}
		a.post(func() {
			c.importing = false
			if !c.closed && err != nil && !errors.Is(err, context.Canceled) {
				c.message("附件下载失败，请检查同步服务或保存位置")
			}
		})
	}()
}
