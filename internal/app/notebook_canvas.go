package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

type notebookWidget struct {
	slot, editor, picture, grip          *ui.Element
	frame, filename, richText            *ui.Element
	textSurface, textSurfaceBody         *ui.Element
	italicLayer                          *ui.Element
	table                                *notebookTableView
	italicBounds                         ui.Rect
	id                                   string
	items                                []*notebookWidget
	measuredText                         string
	measuredWidth                        float32
	measuredScale                        float32
	previewHeight, measuredPreviewHeight float32
	lineSpacing                          uint16
	code                                 bool
	borderless                           bool
	plainLine                            bool
	formatted                            bool
	styleRevision                        uint64
	accessID                             uint64
	flow                                 notebookFlowLayout
	x, y, w, h, scale                    float32
	requested                            bool
}

type notebookDrag struct {
	id, mode string
	x, y     float32
	start    notebookBlock
}

// The page editor only needs the UI services common to both platforms.
type notebookHost struct {
	file         string
	filePicker   func(string, string, string, bool, func(string), ...zenity.Option)
	noticeError  func(string)
	visible      func() bool
	editingTitle func() bool
	release      func()

	ctx               context.Context
	app               *fego.Application
	w                 *fego.Window
	view              fego.View
	doc               *ui.Document
	cfg               *Settings
	post              func(func())
	showDialog        func(*ui.Element, func())
	currentDialog     func() *ui.Element
	setNotebookCursor func(string)
	contentScale      func() float32
}

func (a *notebookHost) tr(message string) string { return localize(a.cfg.Language, message) }
func (a *notebookHost) trf(message string, args ...any) string {
	return fmt.Sprintf(a.tr(message), args...)
}

func (a *workspace) notebookHost() *notebookHost {
	return &notebookHost{
		ctx: a.ctx, app: a.app, w: a.w, view: a.view, doc: a.doc, cfg: &a.cfg,
		post: a.post, showDialog: a.showDialog, currentDialog: a.currentDialog,
		setNotebookCursor: a.setNotebookCursor, contentScale: a.contentScale,
		visible: a.notebookVisible, noticeError: a.noticeError, filePicker: a.filePicker,
	}
}

type notebookCanvas struct {
	host                        *notebookHost
	mobile                      *MobileNotebook
	id                          string
	page                        notebookPage
	draft, clickedAway          *notebookBlock
	layer, status, zoomTag      *ui.Element
	horizontalBar               *ui.Element
	toolbarSlot                 *ui.Element
	drawingToggle, drawingTools *ui.Element
	drawing                     *notebookDrawing
	insertButtons               []*ui.Element
	formatButtons               []*ui.Element
	formatBar                   *ui.Element
	formatSize                  *ui.Element
	formatStyle                 notebookTextStyle
	popupArea, popupSlot        *ui.Element
	popup                       *notebookPopup
	pageArea, paper             *ui.Element
	emojiFont                   *notebookEmojiFont
	pending                     notebookTypingStyle
	textDrag                    *notebookWidget
	objectTip                   *ui.Element
	objectTipBounds             ui.Rect
	objectTipText               string
	textAnchor                  int
	inlinePress                 rune
	menuOpen                    bool
	caret                       notebookCaret
	toolColumns                 int
	formatColumns               int
	pageRight, pageBottom       float32
	lastViewport                ui.Rect
	visible                     []string
	textHeights                 map[string]float32
	widgets                     map[string]*notebookWidget
	zoom, x, y                  float32
	manualZoom                  bool
	drag                        notebookDrag
	stop                        func()
	dirty, closed, compact      bool
	loading, importing, viewing bool
	thumbnailsDirty             bool
	focus                       string
	focusOffset                 int
	lineEdit                    notebookLineEdit
	guideX, guideY              float32
	guides                      *ui.Element
}

func (c *notebookCanvas) block(id string) *notebookBlock {
	if c.draft != nil && c.draft.ID == id {
		return c.draft
	}
	for i := range c.page.Blocks {
		b := &c.page.Blocks[i]
		if b.ID == id {
			return b
		}
		for j := range b.Items {
			if b.Items[j].ID == id {
				return &b.Items[j]
			}
		}
	}
	return nil
}

func (c *notebookCanvas) message(text string) {
	c.status.SetText(text).Hidden(text == "")
}

func (c *notebookCanvas) changed() {
	c.dirty = true
	if c.stop != nil {
		c.stop()
	}
	if c.host.app != nil && c.host.w != nil {
		c.stop = c.host.w.After(600*time.Millisecond, func() {
			c.stop = nil
			c.flush()
		})
	}
}

func (c *notebookCanvas) flush() bool {
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
	if !c.dirty {
		return true
	}
	var revision string
	var err error
	if c.mobile != nil {
		revision, err = c.mobile.savePage()
	} else {
		revision, err = saveNotebookPage(c.host.file, c.id, c.page)
	}
	if err != nil {
		c.message(c.host.tr(err.Error()))
		return false
	}
	c.page.Revision, c.dirty = revision, false
	c.message("")
	return true
}

func (c *notebookCanvas) close() {
	c.host.setNotebookCursor("")
	c.closePopup()
	c.hideObjectTip()
	if c.drawing != nil {
		c.finishInk(false)
	}
	if !c.flush() && c.mobile == nil {
		if raw, err := json.Marshal(c.page.saved()); err == nil {
			name := "recovered-notebook-" + c.id + "-" + rand.Text() + ".json"
			if err := writeAtomic(filepath.Join(filepath.Dir(c.host.file), name), strings.NewReader(string(raw))); err == nil {
				c.host.noticeError(c.host.tr("笔记页面保存失败，草稿已保留"))
			}
		}
	}
	c.closed = true
	if c.emojiFont != nil {
		if c.emojiFont.system != nil {
			c.emojiFont.system.close()
		}
		c.emojiFont = nil
	}
	c.layer.Children()
	c.drawing = nil
	c.visible = nil
	c.widgets, c.textHeights = nil, nil
	c.caret = notebookCaret{}
	c.page, c.draft, c.clickedAway = notebookPage{}, nil, nil
	c.textDrag = nil
}

func (n *notesView) newCanvas(id string, compact bool) (*notebookCanvas, error) {
	p, err := readNotebookPage(n.file, id)
	if err != nil {
		return nil, err
	}
	c := canvasForPage(n.a.notebookHost(), id, compact, p)
	c.host.file = n.file
	c.host.release = func() {
		if n.canvas == c && !n.a.notebookVisible() && !c.importing {
			n.suspendNotebook()
		}
	}
	c.host.editingTitle = func() bool {
		t := n.notebook
		return t != nil && (t.query.ContainsFocus() || t.title != nil && t.title.ContainsFocus())
	}
	return c, nil
}

func canvasForPage(host *notebookHost, id string, compact bool, p notebookPage) *notebookCanvas {
	p.combineInlineRows()
	c := &notebookCanvas{host: host, id: id, page: p, zoom: 1, compact: compact, widgets: make(map[string]*notebookWidget)}
	c.status = ui.WrappedText("").TextColor(host.cfg.colorTheme().Danger).Hidden(true)

	c.layer = ui.Stack().Fill().Clip().Background(c.paperColor()).Label(host.tr("笔记画布"))
	c.objectTip = ui.Box().Hidden(true)
	c.guides = ui.Canvas(1, 1, func(p *ui.Painter) {
		if c.guideX >= 0 {
			p.Line(c.guideX, 0, c.guideX, p.Bounds().H, 1, ui.Light.Accent)
		}
		if c.guideY >= 0 {
			p.Line(0, c.guideY, p.Bounds().W, c.guideY, 1, ui.Light.Accent)
		}
	}).Fill().Hidden(true)
	c.guideX, c.guideY = -1, -1
	c.horizontalBar = c.newHorizontalBar()
	return c
}

func (c *notebookCanvas) insert(b notebookBlock, draft bool) bool {
	if c.page.blockCount() >= notebookMaxBlocks {
		c.message(c.host.tr("页面内容块已达上限"))
		return false
	}
	if c.draft != nil {
		delete(c.textHeights, c.draft.ID)
		c.draft = nil
	}
	b.ID = rand.Text()
	b.X, b.Y = min(1000000, max(0, b.X)), min(1000000, max(0, b.Y))
	if draft {
		c.draft, c.focus, c.focusOffset = &b, b.ID, 0
	} else {
		c.page.Blocks = append(c.page.Blocks, b)
		c.changed()
	}
	if c.compact && c.lastViewport.W > 0 {
		c.revealBlock(b)
	}
	c.layout()
	return true
}

func (c *notebookCanvas) discardDraft() {
	delete(c.textHeights, c.draft.ID)
	c.draft, c.focus = nil, ""
	c.layout()
}

func (c *notebookCanvas) draftClickedAway(e fego.Event) *notebookBlock {
	switch e.Kind {
	case fego.PointerDown:
		c.clickedAway = nil
		scale := c.scale()
		x, y := e.X/scale, e.Y/scale
		for _, b := range c.insertButtons {
			if e.Button == 1 && tabElementHit(b, x, y) {
				if c.layer.ContainsFocus() && c.host.view != nil {
					c.host.view.(interface{ PaintIfDirty() }).PaintIfDirty()
				}
				return nil
			}
		}
		if e.Button == 1 {
			for _, b := range c.formatButtons {
				if tabElementHit(b, x, y) {
					if c.layer.ContainsFocus() && c.host.view != nil {
						c.host.view.(interface{ PaintIfDirty() }).PaintIfDirty()
					}
					return nil
				}
			}
		}
		c.caret = notebookCaret{}
		if c.draft != nil {
			r := c.layer.Bounds()
			if tabElementHit(c.layer, x, y) {
				if id, _ := c.blockHit(x-r.X, y-r.Y, r); id == c.draft.ID {
					return nil
				}
			}
			c.clickedAway = c.draft
		}
	case fego.PointerUp:
		draft := c.clickedAway
		c.clickedAway = nil
		return draft
	case fego.PointerCancel:
		c.clickedAway = nil
	}
	return nil
}

func (c *notebookCanvas) nextPosition() (float32, float32) {
	y := float32(20)
	for _, b := range c.page.Blocks {
		y = max(y, float32(b.Y)+c.blockHeight(b)+12)
	}
	return 20 + c.x, max(20+c.y, y)
}

func (c *notebookCanvas) toolbarButtons() []*ui.Element {
	a := c.host
	button := func(icon, label string, insert func(notebookCaret)) *ui.Element {
		return iconButton(icon, a.tr(label), func() {
			at := c.caret
			if at.item == "" {
				c.message(a.tr("请先在内容块内选择插入位置"))
				return
			}
			insert(at)
		}).Size(28, 30)
	}
	c.insertButtons = []*ui.Element{
		button("format-fence", "添加代码块", func(at notebookCaret) {
			c.insertAtCaret(at, notebookBlock{Kind: "code", Width: 280, Height: 112})
		}),
		button("check-list", "添加任务", func(at notebookCaret) {
			c.insertObject(at, notebookBlock{Kind: "task", Width: 120, Height: 60})
		}),
		button("image", "插入图片", c.pickImage),
		button("paperclip", "添加附件", c.pickAttachment),
		button("file-link", "插入链接", c.insertLink),
	}
	var table *ui.Element
	table = button("format-table", "插入表格", func(at notebookCaret) { c.openTablePicker(table, at) })
	c.insertButtons = append(c.insertButtons, table)
	var symbols *ui.Element
	symbols = button("symbols", "符号", func(at notebookCaret) { c.openCharacterPicker(symbols, at, false) })
	c.insertButtons = append(c.insertButtons, symbols)
	var emojis, pageColor *ui.Element
	emojis = button("emoji", "表情符号", func(at notebookCaret) { c.openCharacterPicker(emojis, at, true) })
	pageColor = iconButton("page-color", a.tr("页面颜色"), func() { c.openPageColors(pageColor) }).Size(28, 30)
	c.drawingToggle = iconButton("ink-pen", a.tr("绘图"), c.toggleDrawing).Size(28, 30)
	c.insertButtons = append(c.insertButtons, emojis, pageColor, c.drawingToggle)
	return c.insertButtons
}

func (c *notebookCanvas) zoomButtons() []*ui.Element {
	a := c.host
	width := float32(45)
	if c.compact {
		width = 28
	}
	c.zoomTag = ui.Text(fmt.Sprintf("%.0f%%", c.zoom*100))
	if c.compact {
		c.zoomTag.FontSize(11)
	}
	return []*ui.Element{
		ui.Button("−", func() { c.setZoom(c.zoom/1.2, 0, 0) }).Size(28, 30).Label(a.tr("缩小画布")),
		ui.Box(c.zoomTag).Size(width, 30).Center(),
		ui.Button("+", func() { c.setZoom(c.zoom*1.2, 0, 0) }).Size(28, 30).Label(a.tr("放大画布")),
		iconButton("canvas-origin", a.tr("回到页面起点"), func() { c.x, c.y = 0, 0; c.setZoom(1, 0, 0) }).Size(28, 30),
	}
}

func (c *notebookCanvas) toolbar() *ui.Element {
	if c.mobile != nil {
		tools := c.toolbarButtons()
		format := c.selectionTools()
		for _, buttons := range [][]*ui.Element{tools, c.formatButtons} {
			for _, button := range buttons {
				button.Size(1, 38).Grow(1)
			}
		}
		return ui.Column(ui.Row(tools...).Gap(0).FillWidth(), format.FillWidth()).Gap(0).Padding(0, 5).FillWidth()
	}
	if c.compact {
		c.toolColumns, c.formatColumns = 10, 9
		c.toolbarSlot = ui.Box(c.wrappedTools()).FillWidth()
	} else {
		c.toolbarSlot = ui.Box(c.fullTools()).FillWidth()
	}
	return c.toolbarSlot
}

func (c *notebookCanvas) fullTools() *ui.Element {
	return ui.Row(c.toolbarButtons()...).Gap(2).FillWidth().Append(
		c.selectionTools(), ui.Box().Grow(1), ui.Row(c.zoomButtons()...).Gap(2))
}

func (c *notebookCanvas) wrappedTools() *ui.Element {
	tools := ui.Grid(c.toolColumns, c.toolbarButtons()...).Gap(2)
	if !c.compact {
		return ui.Column(tools.FillWidth(), c.selectionTools(), ui.Row(c.zoomButtons()...).Gap(2)).Gap(2).FillWidth()
	}
	zoom := ui.Grid(min(4, c.toolColumns), c.zoomButtons()...).Gap(2)
	return ui.Column(ui.Row(tools, ui.Box().Grow(1), zoom).FillWidth(), c.selectionTools()).Gap(4).FillWidth()
}

func (c *notebookCanvas) layoutToolbar() {
	if c.mobile != nil {
		return
	}
	width := c.toolbarSlot.Bounds().W
	if width <= 0 {
		return
	}
	columns, formatColumns := 0, 0
	if c.compact {
		columns = min(10, max(1, int((width-120)/30)))
		formatColumns = min(9, max(1, int((width-7)/27)))
		if formatColumns < 9 {
			formatColumns = min(6, formatColumns)
		}
	} else if width < 680 {
		columns = min(9, max(1, int((width+2)/30)))
		formatColumns = min(9, max(1, int(width/34)))
	}
	if columns != c.toolColumns || formatColumns != c.formatColumns {
		c.closePopup()
		c.toolColumns, c.formatColumns = columns, formatColumns
		if columns == 0 {
			c.toolbarSlot.Children(c.fullTools())
		} else {
			c.toolbarSlot.Children(c.wrappedTools())
		}
		if c.drawing != nil {
			c.refreshDrawingToolbar()
		}
	}
}

func (c *notebookCanvas) content() *ui.Element {
	c.paper = ui.Column(c.layer.Grow(1), c.horizontalBar).Gap(0).Background(c.paperColor()).Fill()
	c.popupSlot = ui.Box().Hidden(true)
	c.drawingTools = ui.Box().FillWidth().Hidden(true)
	if len(c.page.Ink) != 0 {
		c.initDrawing()
	}
	body := ui.Column(c.toolbar(), c.drawingTools, c.status, c.paper.Grow(1)).Gap(6).Fill()
	if c.mobile != nil {
		body.Gap(0)
		c.paper.Radius(0)
		c.layer.Radius(0)
	}
	c.popupArea = ui.Stack(body, c.popupSlot).Fill().Clip()
	return c.popupArea
}

func (c *notebookCanvas) setZoom(z, atX, atY float32) {
	c.manualZoom = true
	minZoom := float32(.5)
	if c.compact {
		minZoom = .35
	}
	z = min(2, max(minZoom, z))
	c.x = max(0, c.x+atX/c.zoom-atX/z)
	c.y = max(0, c.y+atY/c.zoom-atY/z)
	c.zoom = z
	c.zoomTag.SetText(fmt.Sprintf("%.0f%%", z*100))
	c.layout()
}

func noteBlockColor(color int) ui.Color {
	switch color {
	case 1:
		return ui.Light.Accent
	case 2:
		return ui.Light.Danger
	case 3:
		return ui.RGB(34, 128, 94)
	case 4:
		return ui.Light.Muted
	default:
		return ui.Light.Text
	}
}

func (c *notebookCanvas) widget(b notebookBlock, parent string, spacing uint16) *notebookWidget {
	a := c.host
	theme := ui.Light
	theme.Background, theme.Surface = c.paperColor(), c.paperColor()
	w := &notebookWidget{id: b.ID, formatted: b.hasRichText()}
	size := 14 * c.zoom
	if b.Kind == "heading" {
		size = 20 * c.zoom
	}
	draft := c.draft != nil && c.draft.ID == b.ID
	if c.compact {
		size = max(11, size)
	}
	header := ui.Row().Height(c.blockHeaderHeight()).Gap(2).FillWidth().Hidden(draft)
	if parent == "" {
		w.grip = ui.Row(ui.Canvas(18, 18, func(p *ui.Painter) {
			for y := float32(5); y <= 13; y += 4 {
				for x := float32(6); x <= 10; x += 4 {
					p.RoundRect(ui.Rect{X: x, Y: y, W: 2, H: 2}, 1, theme.Muted)
				}
			}
		})).AlignItems(ui.Center).Grow(1).FillHeight()
		header.Append(w.grip)
	}
	var actions []ui.MenuItem
	toolSize := min(22, c.blockHeaderHeight())
	tool := func(icon, label string, fn func()) {
		if parent == "" {
			header.Append(sizedIconButton(icon, a.tr(label), toolSize*.59, fn, &ui.Light).Size(toolSize, toolSize))
		} else {
			actions = append(actions, ui.MenuItem{Label: a.tr(label), Action: fn})
		}
	}
	deleteLabel, deleteTarget := "删除内容块", "内容块"
	if parent != "" {
		deleteLabel, deleteTarget = "删除此项", "此项"
	}
	remove := func() {
		a.showDialog(ui.Dialog(a.tr("删除"), ui.Text(a.trf("确定删除%s？", a.tr(deleteTarget))), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("确定"), func() {
			a.doc.CloseDialog()
			c.removeBlock(b.ID, parent)
		}).Background(a.cfg.colorTheme().Danger)).Width(360), nil)
	}
	var body *ui.Element
	if b.Kind == "group" {
		var children []*ui.Element
		for _, item := range b.Items {
			child := c.widget(item, b.ID, spacing)
			w.items = append(w.items, child)
			child.h = c.itemHeight(item, b.Width) * c.zoom
			children = append(children, child.slot.Height(child.h))
		}
		w.frame = ui.Column(children...).Gap(notebookItemGap).Padding(notebookFramePadding).
			Radius(notebookBlockRadius).Border(theme.InputBorder).Background(theme.Surface).Clip().Fill()
		body = w.frame
	} else if b.Kind == "table" {
		body = c.tableSurface(w, b, size, parent, remove)
	} else if b.Kind == "image" {
		body = ui.Box(ui.Text(a.tr("图片")).TextColor(theme.Muted)).Center().Fill()
		w.picture = body
		tool("eye", "查看原图", func() { c.viewImage(b.Asset) })
	} else if b.Kind == "file" || b.Kind == "cloud-file" {
		if parent != "" {
			label := "附件"
			if b.Cloud != nil {
				label = "云端附件"
			}
			name := ui.FitTextArea(b.Text).ReadOnly(true).Label(a.tr(label)).FontSize(size).TextColor(theme.Text).Fill()
			w.filename = name
			body = noteInlineInput(name, sizedGlyph("file-item", 14, &ui.Light), theme.Surface)
		} else if b.Cloud != nil {
			body = ui.WrappedText(b.Text).TextColor(theme.Text).FillWidth()
			body = ui.Column(body, ui.Text(a.tr("云端附件")).TextColor(theme.Muted).FontSize(12)).Gap(4).FillWidth()
		} else {
			body = ui.WrappedText(b.Text).TextColor(theme.Text).FillWidth()
		}
		tool("import", "下载附件", func() { c.downloadAttachment(b) })
	} else {
		editor := ui.FitTextArea(b.Text).Radius(notebookBlockRadius).Fill().FontSize(size).Label(a.tr("内容块"))
		if c.compact && parent == "" {
			editor.Placeholder(a.tr("输入笔记内容"))
		}
		if b.Kind == "code" {
			w.code = true
			editor.Label(a.tr("代码块")).Placeholder(a.tr("输入代码"))
		}
		if !w.code {
			w.lineSpacing = spacing
		}
		w.borderless = parent != "" && !w.code
		w.plainLine = w.borderless && (b.Kind == "text" || b.Kind == "heading")
		editor.TextColor(noteBlockColor(b.Color))
		if parent == "" && !w.code && b.Kind != "task" {
			editor.Border(theme.InputBorder)
		}
		if b.Bold || b.Kind == "heading" {
			editor.Bold()
		}
		w.editor = editor
		editor.OnChange(func(value string) {
			if current := c.block(b.ID); current != nil {
				var style *notebookTextStyle
				if c.pending.item == b.ID {
					style = &c.pending.style
				}
				current.replaceText(value, style, w.flow.caret)
				w.formatted = current.hasRichText()
				w.styleRevision++
				w.flow.preedit = ""
				if len(current.Objects) != 0 {
					c.thumbnailsDirty = true
				}
				if w.richText != nil {
					w.richText.Refresh()
				}
				if current == c.draft {
					if strings.TrimSpace(value) == "" {
						return
					}
					c.page.Blocks = append(c.page.Blocks, *current)
					c.draft = nil
					header.Hidden(false)
					c.layout()
				}
				c.changed()
			}
		})
		body = editor
		if w.code {
			body = c.codeSurface(w, size, parent, remove)
		} else if parent != "" && b.Kind != "task" {
			body = noteInlineInput(editor, nil, theme.Surface)
		}
		if b.Kind == "task" {
			editor.Label(a.tr("任务文字")).Placeholder(a.tr("输入任务"))
			background := theme.Background
			if parent != "" {
				background = theme.Surface
			}
			check := ui.Checkbox("", b.Checked).Size(18, max(26, size+18)).Border(theme.InputBorder).Label(a.tr("完成任务")).OnToggle(func(on bool) {
				if current := c.block(b.ID); current != nil {
					current.Checked = on
					if current != c.draft {
						c.changed()
					}
				}
			})
			body = noteInlineInput(editor, check, background)
		}
		if !w.code {
			background := theme.Surface
			if b.Kind == "task" && parent == "" {
				background = theme.Background
			}
			body = c.styledTextSurface(w, body, size, background)
		}
	}
	if w.borderless || parent != "" && (w.code || w.table != nil) {
		w.slot = ui.Box(body).FillWidth().Clip()
		return w
	}
	if !w.code && w.table == nil {
		tool("trash", deleteLabel, remove)
	}
	if parent != "" {
		var more *ui.Element
		more = sizedIconButton("more", a.tr("更多"), toolSize*.59, func() {
			c.openMenu(more, actions)
		}, &ui.Light).Size(toolSize, toolSize)
		w.slot = ui.Row(body.Grow(1), more).Gap(notebookItemGap).AlignItems(ui.Start).FillWidth().Clip()
		return w
	}
	content := ui.Column(header, body.Grow(1)).Gap(0).Fill().Grow(1)
	resize := ui.Canvas(1, 1, func(p *ui.Painter) {
		if c.draft != nil && c.draft.ID == b.ID {
			return
		}
		r := p.Bounds()
		x, y := r.W-5, min(r.H-5, c.blockHeaderHeight()+11)
		ink := theme.Muted
		p.Line(x-3, y, x+3, y, 1, ink)
		p.Line(x-3, y, x-1, y-2, 1, ink)
		p.Line(x-3, y, x-1, y+2, 1, ink)
		p.Line(x+3, y, x+1, y-2, 1, ink)
		p.Line(x+3, y, x+1, y+2, 1, ink)
	}).Fill()
	content = ui.Stack(content, resize).Fill().Grow(1)
	w.slot = ui.Box(content).Clip()
	return w
}

func noteInlineInput(editor, leading *ui.Element, background ui.Color) *ui.Element {
	return ui.InputGroup(editor, leading, nil).MinHeight(0).AlignItems(ui.Start).
		Radius(notebookBlockRadius).Background(background).Border(background).Fill()
}

func (c *notebookCanvas) removeBlock(id, parent string) {
	if c.draft != nil && c.draft.ID == id {
		c.discardDraft()
		return
	}
	if group := c.block(parent); parent != "" && group != nil {
		i := slices.IndexFunc(group.Items, func(b notebookBlock) bool { return b.ID == id })
		if i < 0 {
			return
		}
		group.Items = slices.Delete(group.Items, i, i+1)
		if len(group.Items) != 0 {
			delete(c.textHeights, id)
			delete(c.widgets, parent)
			c.changed()
			c.layout()
			return
		}
		delete(c.textHeights, id)
		id = parent
	}
	i := slices.IndexFunc(c.page.Blocks, func(b notebookBlock) bool { return b.ID == id })
	if i < 0 {
		return
	}
	for _, item := range c.page.Blocks[i].Items {
		delete(c.textHeights, item.ID)
	}
	c.page.Blocks = slices.Delete(c.page.Blocks, i, i+1)
	delete(c.textHeights, id)
	delete(c.widgets, id)
	c.changed()
	c.layout()
}

func (c *notebookCanvas) blockHeaderHeight() float32 {
	if c.compact {
		return max(18, 24*c.zoom)
	}
	return 24 * c.zoom
}

func (c *notebookCanvas) blockHeight(b notebookBlock) float32 {
	if b.Kind == "group" {
		height := (c.blockHeaderHeight() + 2*notebookFramePadding + notebookItemGap*float32(len(b.Items)-1)) / c.zoom
		for _, item := range b.Items {
			height += c.itemHeight(item, b.Width)
		}
		return height
	}
	body := c.textHeights[b.ID]
	if body <= 0 {
		return float32(b.Height)
	}
	if c.draft == nil || c.draft.ID != b.ID {
		body += c.blockHeaderHeight() / c.zoom
	}
	return body
}

const notebookFramePadding = 6
const notebookItemGap = 3
const notebookBlockRadius = 8

func (c *notebookCanvas) itemHeight(b notebookBlock, width int) float32 {
	tool := min(22, c.blockHeaderHeight())
	if b.Kind == "image" {
		available := max(1, float32(width)*c.zoom-2*notebookFramePadding-tool-notebookItemGap)
		return max(tool, float32(b.Height-24)*min(c.zoom, available/float32(b.Width))) / c.zoom
	}
	if height := c.textHeights[b.ID]; height > 0 {
		return max(tool/c.zoom, height)
	}
	if b.Kind == "table" {
		return float32(len(b.Table)) * c.tableMinRowHeight() / c.zoom
	}
	return max(34/c.zoom, tool/c.zoom)
}

func (c *notebookCanvas) visibleWidgets(yield func(*notebookWidget) bool) {
	for _, id := range c.visible {
		w := c.widgets[id]
		if !yield(w) {
			return
		}
		for _, item := range w.items {
			if !yield(item) {
				return
			}
		}
	}
}

// Fit the mounted editors using the same wrapping and font metrics as their painter.
func (c *notebookCanvas) fitTextBlocks() {
	changed := false
	scale := c.scale()
	for w := range c.visibleWidgets {
		if w.table != nil {
			changed = c.fitTable(w) || changed
			continue
		}
		if w.richText != nil {
			c.fitItalicRuns(w)
		}
		field := w.editor
		if field == nil {
			field = w.filename
		}
		if field == nil {
			continue
		}
		width, source := field.Bounds().W, field.Text()
		if width <= 0 || w.measuredWidth == width && w.measuredText == source && w.measuredScale == scale &&
			w.measuredPreviewHeight == w.previewHeight {
			continue
		}
		height := field.WrappedContentHeight()
		if height <= 0 {
			continue
		}
		if (w.code || w.formatted || w.lineSpacing != 0) && w.previewHeight > 0 {
			height = w.previewHeight
		} else {
			height = max(height, w.previewHeight)
		}
		w.measuredWidth, w.measuredText, w.measuredScale = width, source, scale
		w.measuredPreviewHeight = w.previewHeight
		height /= c.zoom
		if c.textHeights[w.id] != height {
			if c.textHeights == nil {
				c.textHeights = make(map[string]float32)
			}
			c.textHeights[w.id] = height
			changed = true
		}
	}
	if changed {
		c.layout()
	}
}

func (c *notebookCanvas) layout() {
	if c.closed {
		return
	}
	c.hideObjectTip()
	viewport := c.layer.Bounds()
	previous := c.lastViewport
	c.lastViewport = viewport
	if viewport.W <= 0 || viewport.H <= 0 {
		return
	}
	c.layoutNoteViewport(viewport, previous.W == 0)
	var visible []string
	var children []*ui.Element
	replaced := false
	blocks := c.page.Blocks
	if c.draft != nil {
		blocks = append(blocks[:len(blocks):len(blocks)], *c.draft)
	}
	for _, b := range blocks {
		x, y := (float32(b.X)-c.x)*c.zoom, (float32(b.Y)-c.y)*c.zoom
		width, height := float32(b.Width)*c.zoom, c.blockHeight(b)*c.zoom
		if x >= viewport.W || y >= viewport.H || x+width <= 0 || y+height <= 0 {
			continue
		}
		w := c.widgets[b.ID]
		if w == nil || w.scale != c.zoom {
			w = c.widget(b, "", b.LineSpacing)
			c.widgets[b.ID] = w
			w.scale = c.zoom
			replaced = true
		}
		if w.x != x || w.y != y || w.w != width || w.h != height || previous.W != viewport.W || previous.H != viewport.H {
			w.slot.Size(x+width, y+height).Padding(y, min(0, viewport.W-x-width), min(0, viewport.H-y-height), x)
			w.x, w.y, w.w, w.h = x, y, width, height
		}
		for i, item := range b.Items {
			child, height := w.items[i], c.itemHeight(item, b.Width)*c.zoom
			if height != child.h {
				child.slot.Height(height)
				child.h = height
			}
		}
		visible = append(visible, b.ID)
		children = append(children, w.slot)
	}
	if d := c.drawing; d != nil {
		if !d.mounted {
			d.mounted = true
			replaced = true
		}
		d.layer.Refresh()
		children = append(children, d.layer)
	}
	if replaced || !slices.Equal(visible, c.visible) {
		for _, id := range c.visible {
			if !slices.Contains(visible, id) {
				delete(c.widgets, id)
			}
		}
		c.visible = visible
		children = append(children, c.guides, c.objectTip)
		c.layer.Children(children...)
	}
	c.thumbnailsDirty = true
}

func (a *workspace) setNotebookCursor(cursor string) {
	if a.notebookCursor == cursor {
		return
	}
	a.notebookCursor = cursor
	if a.app == nil || a.w == nil {
		return
	}
	if cursor == "" {
		a.restoreUICursor()
	} else {
		a.w.SetCursor(cursor)
	}
}

func (c *notebookCanvas) blockHit(x, y float32, viewport ui.Rect) (id, mode string) {
	for i := len(c.visible) - 1; i >= 0; i-- {
		id := c.visible[i]
		w := c.widgets[id]
		if x < w.x || x >= w.x+w.w || y < w.y || y >= w.y+w.h {
			continue
		}
		if x >= w.x+w.w-10 && y >= w.y+c.blockHeaderHeight() && (c.draft == nil || c.draft.ID != id) {
			return id, "resize"
		}
		if tabElementHit(w.grip, x+viewport.X, y+viewport.Y) {
			return id, "move"
		}
		return id, ""
	}
	return "", ""
}

func (c *notebookCanvas) updateGripCursor(x, y float32, viewport ui.Rect) {
	cursor := ""
	if x >= 0 && x < viewport.W && y >= 0 && y < viewport.H {
		switch _, mode := c.blockHit(x, y, viewport); mode {
		case "move":
			cursor = "pointer"
		case "resize":
			cursor = horizontalResizeCursor()
		}
	}
	c.host.setNotebookCursor(cursor)
}

func (c *notebookCanvas) pointer(e fego.Event) bool {
	if e.Kind == fego.Focus && !e.Focused {
		c.pointer(fego.Event{Kind: fego.PointerCancel})
		return false
	}
	if e.Kind == fego.PointerCancel {
		c.host.setNotebookCursor("")
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove, fego.PointerUp, fego.PointerCancel, fego.Scroll:
	default:
		return false
	}
	if c.drawingPointer(e) {
		return true
	}
	if c.flowPointer(e) {
		return true
	}
	if c.horizontalBarPointer(e) {
		return true
	}
	scale := c.scale()
	r := c.layer.Bounds()
	x, y := e.X/scale-r.X, e.Y/scale-r.Y
	inside := x >= 0 && y >= 0 && x < r.W && y < r.H
	if !inside && c.drag.mode == "" {
		if e.Kind == fego.PointerMove {
			c.host.setNotebookCursor("")
		}
		return false
	}
	switch e.Kind {
	case fego.Scroll:
		if e.Control || e.Super {
			c.setZoom(c.zoom*float32(math.Pow(1.0025, -float64(e.DY/scale))), x, y)
		} else {
			dx, dy := e.DX, e.DY
			if e.Shift && dx == 0 {
				dx, dy = dy, 0
			}
			c.x = min(1000000, max(0, c.x+dx/(c.zoom*scale)))
			c.y = min(1000000, max(0, c.y+dy/(c.zoom*scale)))
			c.layout()
		}
		return true
	case fego.PointerDown:
		if e.Button == 2 {
			c.drag = notebookDrag{mode: "pan", x: x, y: y}
			return true
		}
		if e.Button != 1 {
			return false
		}
		if id, mode := c.blockHit(x, y, r); id != "" {
			if mode == "" {
				w := c.widgets[id]
				px, py := x+r.X, y+r.Y
				if !e.Shift && w.frame != nil && tabElementHit(w.frame, px, py) {
					for _, item := range w.items {
						if !item.plainLine {
							continue
						}
						row := item.editor.Bounds()
						if py >= row.Y && py < row.Y+row.H &&
							!tabElementHit(item.editor, px, py) && strings.TrimSpace(item.editor.Text()) == "" {
							e.X = max(row.X+min(1, row.W/2), r.X) * scale
							if !c.flowPointer(e) {
								c.host.view.Event(e)
							}
							return true
						}
					}
				}
				return false
			}
			c.drag = notebookDrag{id: id, mode: mode, x: x, y: y, start: *c.block(id)}
			if mode == "move" {
				cursor := "pointer"
				if runtime.GOOS == "linux" {
					cursor = "move"
				}
				c.host.setNotebookCursor(cursor)
			}
			return true
		}
		if c.draft == nil {
			c.drag = notebookDrag{mode: "new", x: x, y: y}
		}
		return true
	case fego.PointerMove:
		d := c.drag
		if d.mode == "" {
			c.updateGripCursor(x, y, r)
			return false
		}
		dx, dy := (x-d.x)/c.zoom, (y-d.y)/c.zoom
		if d.mode == "pan" {
			c.x = min(1000000, max(0, c.x-dx))
			c.y = min(1000000, max(0, c.y-dy))
			c.drag.x, c.drag.y = x, y
		} else if b := c.block(d.id); b != nil {
			if d.mode == "resize" {
				minimum := 120
				for _, item := range b.Items {
					if item.Kind == "table" {
						minimum = max(minimum, notebookTableWidth(len(item.Table[0])))
					}
				}
				b.Width = min(2400, max(minimum, d.start.Width+int(dx)))
			} else {
				b.X = min(1000000, max(0, d.start.X+int(dx)))
				b.Y = min(1000000, max(0, d.start.Y+int(dy)))
				if !e.Alt {
					c.snap(b)
				}
			}
		}
		c.layout()
		return true
	case fego.PointerUp, fego.PointerCancel:
		d := c.drag
		c.drag = notebookDrag{}
		if d.mode == "" {
			return false
		}
		c.guides.Hidden(true)
		if d.id != "" && e.Kind == fego.PointerUp && (x != d.x || y != d.y) {
			c.drag = d
			e.Kind = fego.PointerMove
			c.pointer(e)
			c.drag = notebookDrag{}
			c.guides.Hidden(true)
		}
		if (d.mode == "move" || d.mode == "resize") && e.Kind != fego.PointerCancel {
			c.updateGripCursor(x, y, r)
		}
		if d.mode == "new" && e.Kind != fego.PointerCancel && math.Hypot(float64(x-d.x), float64(y-d.y)) < 6 {
			c.insert(notebookBlock{Kind: "text", X: int(c.x + x/c.zoom), Y: int(c.y + y/c.zoom), Width: 280, Height: 112}, true)
		}
		if b := c.block(d.id); b != nil {
			if e.Kind == fego.PointerCancel {
				*b = d.start
				c.layout()
			} else if (b.X != d.start.X || b.Y != d.start.Y || b.Width != d.start.Width) && b != c.draft {
				c.changed()
			}
		}
		return true
	}
	return false
}

func (c *notebookCanvas) snap(b *notebookBlock) {
	c.guideX, c.guideY = -1, -1
	for _, other := range c.page.Blocks {
		if other.ID == b.ID {
			continue
		}
		if c.guideX < 0 && math.Abs(float64(b.X-other.X))*float64(c.zoom) < 6 {
			b.X = other.X
			c.guideX = (float32(b.X) - c.x) * c.zoom
		}
		if c.guideY < 0 && math.Abs(float64(b.Y-other.Y))*float64(c.zoom) < 6 {
			b.Y = other.Y
			c.guideY = (float32(b.Y) - c.y) * c.zoom
		}
	}
	c.guides.Hidden(c.guideX < 0 && c.guideY < 0).Refresh()
}

func (c *notebookCanvas) focusEditor() {
	if c.focus == "" || c.host.view == nil {
		return
	}
	for w := range c.visibleWidgets {
		if w.id != c.focus {
			continue
		}
		editor := w.editor
		if w.table != nil {
			editor = w.table.rows[0].fields[0]
		}
		if !c.placeEditorCaret(editor, c.focusOffset) {
			continue
		}
		c.focus = ""
		edit := c.lineEdit
		c.lineEdit = notebookLineEdit{}
		if edit.id == w.id && editor.Text() == edit.original {
			view := c.host.view
			view.Event(fego.Event{Kind: fego.TextSelection, Start: edit.start, End: edit.end})
			view.(interface{ PaintIfDirty() }).PaintIfDirty()
			view.Event(fego.Event{Kind: fego.TextEdit, Start: edit.start, End: edit.end, Text: edit.text})
			if end := edit.start + utf8.RuneCountInString(edit.text); end != c.focusOffset {
				view.Event(fego.Event{Kind: fego.TextSelection, Start: c.focusOffset, End: c.focusOffset})
			}
		}
		return
	}
}

func (c *notebookCanvas) placeEditorCaret(editor *ui.Element, offset int) bool {
	if editor == nil {
		return false
	}
	r, view := editor.Bounds(), c.layer.Bounds()
	left, top := max(r.X, view.X), max(r.Y, view.Y)
	right, bottom := min(r.X+r.W, view.X+view.W), min(r.Y+r.H, view.Y+view.H)
	if right <= left || bottom <= top {
		return false
	}
	a := c.host
	scale := c.scale()
	e := fego.Event{Kind: fego.PointerDown, Button: 1, X: (left + min(16, (right-left)/2)) * scale,
		Y: (top + min(14, (bottom-top)/2)) * scale}
	a.view.Event(e)
	e.Kind = fego.PointerUp
	a.view.Event(e)
	if !editor.ContainsFocus() {
		return false
	}
	a.view.Event(fego.Event{Kind: fego.TextSelection, Start: offset, End: offset})
	return true
}

func (c *notebookCanvas) scale() float32 {
	return c.host.contentScale()
}

func (c *notebookCanvas) key(e fego.Event) bool {
	if c.pointer(e) {
		return true
	}
	if c.draft != nil && e.Kind == fego.KeyDown && e.Key == "Escape" {
		c.discardDraft()
		return true
	}
	if c.editorShortcut(e) {
		return true
	}
	if (e.Kind != fego.KeyDown && e.Kind != fego.KeyUp) || !(e.Control || e.Super) || e.Alt || e.Shift {
		return false
	}
	switch strings.ToLower(e.Key) {
	case "s":
		if e.Kind == fego.KeyDown {
			c.flush()
		}
		return true
	case "v":
		if c.host.editingTitle != nil && c.host.editingTitle() {
			return false
		}
		if c.layer.ContainsFocus() && (c.focusedEditor() != nil || c.tableContainsFocus()) {
			return false
		}
		if e.Kind == fego.KeyDown {
			c.pasteImage(notebookCaret{})
		}
		return true
	}
	return false
}

func (c *notebookCanvas) editorShortcut(e fego.Event) bool {
	if c.drawingKey(e) || (c.drawing == nil || !c.drawing.mode) && c.flowKey(e) {
		return true
	}
	if e.Kind != fego.KeyDown || !c.layer.ContainsFocus() || c.host.view == nil || e.Alt || e.Shift {
		return false
	}
	clipboard := (e.Control || e.Super) && strings.EqualFold(e.Key, "v")
	indent := !e.Control && !e.Super && (e.Key == "Tab" || e.Key == "Enter")
	if !clipboard && !indent {
		return false
	}
	w := c.focusedEditor()
	if w == nil || indent && !w.code {
		return false
	}
	view := c.host.view
	if clipboard {
		view.(interface{ PaintIfDirty() }).PaintIfDirty()
		return false
	}
	text := "    "
	if e.Key == "Enter" {
		view.(interface{ PaintIfDirty() }).PaintIfDirty()
		text = "\n"
		at := c.caret
		if at.item == w.id && at.text == w.editor.Text() {
			runes := []rune(at.text)
			if at.start >= 0 && at.start <= len(runes) {
				line := string(runes[:at.start])
				line = line[strings.LastIndexByte(line, '\n')+1:]
				text += line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			}
		}
	}
	view.Event(fego.Event{Kind: fego.Text, Text: text})
	return true
}
