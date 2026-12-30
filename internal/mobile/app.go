package mobile

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"maps"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/assets"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

var (
	blue    = ui.RGB(32, 91, 206)
	pale    = ui.RGB(231, 240, 255)
	paper   = ui.RGB(245, 248, 253)
	ink     = ui.RGB(19, 38, 69)
	muted   = ui.RGB(92, 111, 138)
	edge    = ui.RGB(219, 228, 241)
	red     = ui.RGB(198, 42, 56)
	white   = ui.RGB(255, 255, 255)
	green   = app.SuccessColor(white)
	logo, _ = png.Decode(strings.NewReader(assets.IconPNG))
)

type phone struct {
	sessionService      func(bool)
	serviceActive       bool
	browse              func(string) bool
	install             func(string) bool
	checkingUpdate      context.Context
	stopUpdateTimer     func()
	background, syncing bool
	revision            uint64

	locked bool
	*fego.Application
	doc                  *ui.Document
	editor               *app.MobileNotebook
	documentView         documentView
	root, status, notice *ui.Element
	win                  *fego.Window
	store                vault
	state
	pick                        func(string) (*os.File, error)
	back                        func()
	page                        context.Context
	leave                       context.CancelFunc
	sessions                    []*session
	active                      *session
	command                     commandSend
	listing, rootPage           bool
	busy                        bool
	chat                        []message
	general                     bool
	chatID, modelID, chatSource string
	chatSession                 *session
	collapsed                   map[string]bool
}

func Run(dir string, key []byte, pick func(string) (*os.File, error), browse, install func(string) bool, service func(bool)) {
	a := &phone{Application: fego.NewApp(), sessionService: service, pick: pick, browse: browse, install: install}
	var err error
	a.store, a.state, err = openVault(dir, key)
	if err == nil {
		a.migrateAI()
	}
	clear(key)
	a.init(err)
	a.WhenReady(func() {
		w, e := a.NewWindow(fego.WindowOptions{Title: "SshSail", Content: a, Width: 390, Height: 820})
		if e != nil {
			a.Quit()
			return
		}
		a.win = w
		w.After(time.Second, releaseMemory)
		w.After(3*time.Second, a.autoSync)
		if err == nil {
			a.scheduleUpdate(6 * time.Second)
		}
		w.OnClose(func(e *fego.CloseEvent) {
			if a.doc.OverlayOpen() {
				e.PreventDefault()
				a.doc.CloseDialog()
				return
			}
			if a.back != nil {
				e.PreventDefault()
				a.back()
			}
		})
	})
	_ = a.Run()
	a.leave()
	for _, s := range a.sessions {
		s.close()
	}
}

func (a *phone) init(err error) {
	t := ui.Light
	t.DialogBackdrop = ui.RGBA(ink.R, ink.G, ink.B, 76)
	t.Text, t.Muted, t.Border, t.InputBorder, t.Accent, t.Ring, t.Background, t.Raised, t.FontSize = ink, muted, edge, edge, blue, blue, paper, pale, 15
	a.root = ui.Column().Padding(0).Gap(0).Fill()
	a.doc = ui.View(a.root).Theme(t)
	a.page, a.leave = context.WithCancel(context.Background())
	if err != nil {
		a.root.Children(ui.WrappedText(err.Error()).TextColor(red).Padding(24))
		return
	}
	if a.Lock.Enabled() {
		a.lock()
		return
	}
	a.home()
}

type documentView interface {
	fego.View
	PaintIfDirty()
	RefreshAccessibility()
	ResetPresenter()
}

type view struct {
	documentView
	a    *phone
	host fego.Host
}

type noteWindow struct {
	*fego.Window
	a *phone
}

func (h noteWindow) AccessibilityActive() bool {
	return h.a.editor != nil || h.Window.AccessibilityActive()
}
func (h noteWindow) SetAccessibility(nodes []fego.AccessNode) {
	if m := h.a.editor; m != nil {
		m.Selection(nodes)
	}
	if h.Window.AccessibilityActive() {
		h.Window.SetAccessibility(nodes)
	}
}
func (h noteWindow) SetClipboard(text string) {
	if m := h.a.editor; m != nil {
		text = m.Clipboard(text, true)
	}
	h.Window.SetClipboard(text)
}
func (h noteWindow) Clipboard() string {
	text := h.Window.Clipboard()
	if m := h.a.editor; m != nil {
		text = m.Clipboard(text, false)
	}
	return text
}

func (a *phone) Mount(h fego.Host) fego.View {
	if w, ok := h.(*fego.Window); ok {
		h = noteWindow{w, a}
	}
	a.documentView = a.doc.Mount(h).(documentView)
	return &view{a.documentView, a, h}
}

func (v *view) PaintIfDirty() {
	v.documentView.PaintIfDirty()
	if m := v.a.editor; m != nil {
		m.Layout()
	}
}

var releasing atomic.Bool

// releaseMemory coalesces requests and keeps reclamation off the UI thread.
func releaseMemory() {
	if releasing.CompareAndSwap(false, true) {
		go func() {
			defer releasing.Store(false)
			debug.FreeOSMemory()
			releaseImagePages()
		}()
	}
}

func (v *view) Event(e fego.Event) {
	if c := &v.a.command; c.input != nil {
		switch e.Kind {
		case fego.PointerDown, fego.PointerUp:
			if e.Button == 1 && c.input.ContainsFocus() && !v.a.doc.OverlayOpen() {
				_, _, scale := v.host.Size()
				if c.tap(e, scale) {
					return
				}
			} else {
				c.pressed = false
			}
		case fego.PointerCancel, fego.Focus, fego.Resize:
			c.pressed = false
		}
	}
	if e.Kind == fego.Focus {
		if !e.Focused && !v.a.background {
			releaseMemory()
		}
		v.a.background = !e.Focused
	}
	if s := v.a.active; s != nil && s.canvas != nil && e.Kind == fego.Scroll && !v.a.doc.OverlayOpen() {
		if s.scroll(e) {
			return
		}
	}
	if m := v.a.editor; m != nil {
		_, _, scale := v.host.Size()
		m.Event(e, scale)
		if v.a.editor == m && (e.Kind == fego.Paint || e.Kind == fego.Resize) {
			m.Layout()
		}
		return
	}
	v.documentView.Event(e)
}
func row(c ...*ui.Element) *ui.Element { return ui.Row(c...).AlignItems(ui.Center).Gap(10).FillWidth() }
func col(c ...*ui.Element) *ui.Element { return ui.Column(c...).Gap(12).FillWidth() }
func tile(c ...*ui.Element) *ui.Element {
	return col(c...).Padding(14).Radius(15).Background(white).Border(edge)
}
func scroll(c ...*ui.Element) *ui.Element { return ui.ScrollView(col(c...).Padding(16)).Fill() }
func hint(text string) *ui.Element        { return ui.WrappedText(text).FontSize(13).Muted() }
func title(text string) *ui.Element       { return ui.Text(text).FontSize(16).Bold().Clip() }
func field(label, text string) *ui.Element {
	return ui.TextInput(text).FloatingLabel(label).FillWidth().Height(46)
}
func button(text string, fn func()) *ui.Element { return ui.Button(text, fn).Height(45).Radius(11) }
func primary(text string, fn func()) *ui.Element {
	return ui.PrimaryButton(text, fn).Height(45).Radius(12)
}
func action(text string, fn func()) *ui.Element {
	return ui.Row(ui.Text(text).TextColor(blue).Bold()).Padding(0, 10).Height(43).Center().OnClick(fn).Label(text)
}
func badge(name string) *ui.Element {
	return ui.Row(ui.Text(name).FontSize(12).TextColor(blue).Bold()).Padding(6, 9).Background(pale).Radius(9).Center()
}
func icon(name string, c ui.Color) *ui.Element {
	if name == "设置" {
		return app.MobileIcon("settings", 22, c)
	}
	return ui.Canvas(22, 22, func(p *ui.Painter) {
		line := func(x, y, u, v float32) { p.Line(x, y, u, v, 1.8, c) }
		rect := func(x, y, w, h float32) {
			line(x, y, x+w, y)
			line(x+w, y, x+w, y+h)
			line(x+w, y+h, x, y+h)
			line(x, y+h, x, y)
		}
		switch name {
		case "主机":
			for _, y := range []float32{3, 13} {
				rect(2, y, 18, 6)
				p.Circle(5.5, y+3, 1, c)
			}
		case "会话":
			rect(1.5, 3, 19, 16)
			line(5, 7, 9, 11)
			line(9, 11, 5, 15)
			line(11, 15, 16, 15)
		case "工具":
			rect(2, 2, 7, 7)
			rect(13, 2, 7, 7)
			rect(2, 13, 7, 7)
			rect(13, 13, 7, 7)
		case "返回":
			line(14, 3, 6, 11)
			line(6, 11, 14, 19)
		case "新增":
			line(3, 11, 19, 11)
			line(11, 3, 11, 19)
		case "更多":
			for _, x := range []float32{4, 11, 18} {
				p.Circle(x, 11, 1.8, c)
			}
		case "进入":
			line(8, 5, 14, 11)
			line(14, 11, 8, 17)
		}
	})
}
func glyph(name string, fn func()) *ui.Element {
	return ui.Row(icon(name, blue)).Size(42, 42).Center().Radius(12).OnClick(fn).Label(name)
}
func (a *phone) show(name string, back func(), content *ui.Element, actions ...*ui.Element) {
	if a.editor != nil {
		if !a.editor.Close() {
			return
		}
		a.editor = nil
	}
	a.leave()
	a.page, a.leave = context.WithCancel(context.Background())
	if a.active != nil {
		a.active.canvas = nil
	}
	a.active = nil
	a.command = commandSend{}
	a.listing = false
	a.rootPage = back == nil
	a.busy = false
	a.back = back
	bar := row().Height(60).Padding(0, 12).Background(white).Radius(0).Gap(4)
	var top []*ui.Element
	if back != nil && !a.locked {
		top = append(top, glyph("返回", back))
	} else if !a.locked {
		top = append(top, ui.Image(logo).Size(35, 35))
	}
	if name != "" {
		top = append(top, title(name).FontSize(20).Grow(1))
	}
	bar.Children(append(top, actions...)...)
	a.status = ui.WrappedText("").FontSize(14).FillWidth()
	a.notice = col(a.status).Padding(8, 16).Hidden(true)
	elems := []*ui.Element{bar, ui.Separator(), a.notice, content}
	if back == nil {
		links := []struct {
			name string
			fn   func()
		}{{"主机", a.home}, {"会话", a.sessionList}, {"工具", a.tools}, {"设置", a.settings}}
		nav := row().Padding(4, 8).Gap(2).Background(white).Radius(0).Height(65)
		var items []*ui.Element
		for _, link := range links {
			color := muted
			if name == link.name {
				color = blue
			}
			label := link.name
			if label == "会话" && len(a.sessions) > 0 {
				label = fmt.Sprintf("会话 %d", len(a.sessions))
			}
			item := ui.Column(icon(link.name, color), ui.Text(label).TextColor(color).FontSize(12)).Gap(4).Center().Grow(1).Height(55).Label(link.name).OnClick(link.fn)
			items = append(items, item)
		}
		nav.Children(items...)
		elems = append(elems, ui.Separator(), nav)
		if name != "主机" {
			a.back = a.home
		}
	}
	a.root.Children(elems...)
}
func (a *phone) showStatus(msg string, color ui.Color) {
	a.status.TextColor(color).SetText(msg)
	a.notice.Hidden(msg == "")
}
func (a *phone) info(msg string)    { a.showStatus(msg, blue) }
func (a *phone) success(msg string) { a.showStatus(msg, green) }
func (a *phone) transferSuccess(msg string) {
	a.success(msg)
	if a.win != nil {
		status := a.status
		a.win.After(4*time.Second, func() {
			if a.status == status && status.Text() == msg {
				a.info("")
			}
		})
	}
}
func (a *phone) fail(err error) {
	if errors.Is(err, context.Canceled) {
		a.info("")
		return
	}
	a.showStatus(err.Error(), red)
}
func (a *phone) confirm(name, msg, verb string, fn func()) {
	a.doc.ShowDialog(ui.Dialog(name, ui.WrappedText(msg), button("取消", a.doc.CloseDialog), primary(verb, func() { a.doc.CloseDialog(); fn() })).Width(330))
}
func (a *phone) save(next state) bool {
	if err := a.store.save(next); err != nil {
		a.fail(err)
		return false
	}
	a.state = next
	a.revision++
	return true
}
func (a *phone) change(fn func(backup.Records) error, after func()) {
	s := a.state
	s.Items = maps.Clone(s.Items)
	if err := fn(s.Items); err != nil {
		a.fail(err)
		return
	}
	if a.save(s) {
		after()
	}
}

func task[T any](a *phone, status string, control *ui.Element, fn func(context.Context) (T, error), done func(T)) {
	if a.busy {
		return
	}
	a.busy = true
	ctx := a.page
	if control != nil {
		control.Disabled(true)
	}
	a.info(status)
	go func() {
		result, err := fn(ctx)
		a.Post(func() {
			if ctx.Err() != nil {
				return
			}
			a.busy = false
			if control != nil {
				control.Disabled(false)
			}
			if err != nil {
				a.fail(err)
				return
			}
			a.info("")
			done(result)
		})
	}()
}

func virtual(n int, height float32, build func(int) *ui.Element) *ui.Element {
	return ui.VirtualList(ui.VirtualListOptions{Count: n, EstimatedHeight: height}, build).Element.Fill()
}
