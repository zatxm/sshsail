package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	ds "github.com/zatxm/sshsail/internal/desktop"
	"github.com/zatxm/sshsail/internal/desktop/rdp"
	"github.com/zatxm/sshsail/internal/desktop/vnc"
	"go.uber.org/zap"
)

type remoteTab struct {
	pendingKey                                string
	a                                         *workspace
	tab                                       *tab
	ctx                                       context.Context
	cancel                                    context.CancelFunc
	surface                                   *surface
	session                                   ds.Session
	panel, failureText, connecting, reconnect *ui.Element
	failure                                   string
	pending                                   atomic.Bool
	live                                      bool
	input                                     chan func(ds.Session) error
	held                                      map[string]ds.KeyEvent
	buttons                                   ds.Buttons
	pos                                       image.Point
	resizeTarget                              image.Point
	stopResize                                func()
}

// remotePixelBounds maps layout edges to the same pixels used by the desktop surface.
func remotePixelBounds(bounds ui.Rect, scale float32) image.Rectangle {
	px := func(v float32) int { return int(math.Round(float64(v * scale))) }
	return image.Rect(px(bounds.X), px(bounds.Y), px(bounds.X+bounds.W), px(bounds.Y+bounds.H))
}

func (a *workspace) openRemote(p Profile) {
	language := a.cfg.language()
	original := p
	var err error
	p, err = loadCredentialProfile(p, true)
	if err != nil {
		a.problem(err)
		return
	}
	t := &tab{profile: &original, title: p.Name}
	display, err := a.newDisplay(t)
	if err != nil {
		a.problem(err)
		return
	}
	ctx, cancel := context.WithCancel(a.connectionContext())
	r := &remoteTab{a: a, ctx: ctx, cancel: cancel, tab: t, surface: display, held: map[string]ds.KeyEvent{}, input: make(chan func(ds.Session) error, 128)}
	t.remote = r
	r.connecting = ui.WrappedText(a.trf("正在连接%s…", p.Address)).Muted().FillWidth()
	r.panel = page(p.Name, r.connecting)
	a.add(t)
	scale := a.contentScale()
	view := remotePixelBounds(a.body.Bounds(), scale)
	address := net.JoinHostPort(p.Address, strconv.Itoa(p.Port))
	opts := ds.Options{Username: p.User, ColorDepth: p.ColorDepth, Encoding: ds.Encoding(p.PixelEncoding), Clipboard: p.Clipboard, Console: p.Console, Audio: p.Audio, LegacyTLS: p.LegacyTLS, StandardSecurity: p.StandardSecurity, Encrypted: p.hasSSHRoute(), Width: view.Dx(), Height: view.Dy(), Scale: scale, Notify: r.notify}
	if p.Protocol == "RDP" && p.RDPResolution != "" {
		size := rdpResolutionSize(p.RDPResolution)
		opts.Width, opts.Height = size.X, size.Y
	}
	if p.EffectsSet {
		opts.Effects = &p.Effects
	}
	if domain, user, ok := strings.Cut(p.User, "\\"); ok && p.Protocol == "RDP" {
		opts.Domain, opts.Username = domain, user
	}
	opts.AskPassword = func() (string, error) {
		if p.Secret != "" {
			password, err := keyring.Get(credentialsService, "password-"+p.Secret)
			if !errors.Is(err, keyring.ErrNotFound) {
				return password, err
			}
		}
		return systemPrompt(ctx, "password", "SshSail · "+p.Protocol, fmt.Sprintf(localize(language, "%s的密码"), address))
	}
	opts.AskCredentials = func() (string, string, error) { pass, err := opts.AskPassword(); return opts.Username, pass, err }
	verify := func(address string, der []byte) error { return verifyIdentity(ctx, p.Protocol, address, der, language) }
	opts.VerifyCertificate, opts.VerifyServerKey = verify, verify
	go func() {
		dial, closeRoute, err := hostDialer(ctx, p, false)
		if err != nil {
			r.failed(err)
			return
		}
		defer closeRoute()
		var s ds.Session
		if p.Protocol == "VNC" {
			s, err = vnc.Open(ctx, dial, address, opts)
		} else {
			s, err = rdp.Open(ctx, dial, address, opts)
		}
		if err != nil {
			r.failed(err)
			return
		}
		interrupt := context.AfterFunc(ctx, func() { _ = s.Close() })
		defer func() {
			interrupt()
			_ = s.Close()
			<-s.Done()
			if session, ok := s.(*rdp.Session); ok {
				session.WaitReleased()
			}
			reclaimReleasedMemory(reclaimBatchBytes)
		}()
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			r.session = s
			r.localize()
			a.visitConnected(t)
			if t == a.active && a.page == "" {
				a.selectTab(t)
			} else {
				s.SetActive(false)
			}
			r.frame()
		})
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.Done():
				err = s.Err()
				if err == nil {
					err = errors.New("远程桌面已断开")
				}
				r.failed(err)
				return
			case fn := <-r.input:
				if err := fn(s); err != nil {
					r.failed(err)
					return
				}
			}
		}
	}()
}

func verifyIdentity(ctx context.Context, protocol, address string, der []byte, language string) error {
	cfg, err := settingsPath()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(der)
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	dir := filepath.Join(filepath.Dir(cfg), "identities")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	name := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(protocol+" "+address))))
	content := protocol + " " + address + " " + fp + "\n"
	check := func() error {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if string(b) != content {
			return fmt.Errorf(localize(language, "%s的服务器身份已改变，请核对%s"), address, name)
		}
		return nil
	}
	if err = check(); !os.IsNotExist(err) {
		return err
	}
	prompt := fmt.Sprintf(localize(language, "首次连接 %s %s\n\n服务器指纹\n%s\n\n确认信任并保存？"), protocol, address, fp)
	if _, err = systemPrompt(ctx, "confirm", localize(language, "SshSail · 服务器身份"), prompt); err != nil {
		return errors.New("未信任此服务器")
	}
	tmp, err := os.CreateTemp(dir, ".pin-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(content)
	err = errors.Join(err, tmp.Close())
	if err != nil {
		return err
	}
	if err = os.Link(tmp.Name(), name); os.IsExist(err) {
		return check()
	}
	return err
}
func (r *remoteTab) failed(err error) {
	r.a.post(func() {
		if r.ctx.Err() != nil || r.surface == nil {
			return
		}
		r.cancel()
		r.releaseDisplay()

		p := *r.tab.profile
		zap.L().Warn("远程桌面连接中断", zap.String("protocol", p.Protocol), zap.Error(err))
		r.a.endVisit(r.tab, "连接中断")
		r.failure = err.Error()
		r.connecting = nil
		r.failureText = ui.Text(r.a.tr(r.failure)).TextColor(r.a.cfg.colorTheme().Danger)
		r.reconnect = ui.Button(r.a.tr("重新连接"), func() { r.a.openRemote(p); r.a.removeTab(r.tab) }).MinWidth(128)
		r.panel = page(p.Name, r.failureText, r.reconnect)
		if r.a.active == r.tab && r.a.page == "" {
			r.a.selectTab(r.tab)
		}
	})
}

func (r *remoteTab) localize() {
	if r.failureText != nil {
		r.failureText.SetText(r.a.tr(r.failure))
		r.reconnect.SetText(r.a.tr("重新连接"))
	} else if r.session != nil && r.tab.profile.Protocol == "VNC" {
		r.connecting.SetText(r.a.tr("VNC已连接，正在等待远端画面。请确认远端已选择并共享屏幕。"))
	} else if r.connecting != nil {
		r.connecting.SetText(r.a.trf("正在连接%s…", r.tab.profile.Address))
	}
}
func (r *remoteTab) close() {
	if r.session != nil && (len(r.held) != 0 || r.buttons != 0) {
		// Deliver held key and mouse releases before closing the transport.
		timeout := time.AfterFunc(time.Second, r.cancel)
		r.releaseInput()
		r.send(func(ds.Session) error {
			timeout.Stop()
			r.cancel()
			return nil
		})
	} else {
		r.cancel()
	}
	r.releaseDisplay()
}

func (r *remoteTab) releaseDisplay() {
	if r.stopResize != nil {
		r.stopResize()
		r.stopResize = nil
	}
	r.live = false
	r.session = nil
	r.tab.visible = false
	if r.a.visibleRemote == r.tab {
		r.a.visibleRemote = nil
	}
	if r.surface != nil {
		r.surface.close()
		r.surface = nil
	}
}

func (r *remoteTab) notify() {
	if r.ctx.Err() != nil || !r.pending.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(time.Second/60, func() {
		r.a.post(func() {
			r.pending.Store(false)
			if r.ctx.Err() == nil && r.live {
				r.frame()
			}
		})
	})
}
func (r *remoteTab) frame() {
	if r.live && r.session != nil && r.tab.profile.Clipboard {
		if value, ok := r.session.RemoteClipboard(); ok {
			r.a.w.SetClipboard(value)
		}
	}
	if r.session == nil || !r.live {
		return
	}
	r.resizeRemoteDesktop()
	hadPicture := r.hasDisplay()
	if r.session.Present(r.surface) {
		r.surface.drawDamage()
		if hadPicture != r.hasDisplay() {
			// Activation may already be laying out a tab. Switch the panel after it finishes.
			r.a.post(func() {
				if r.session != nil && r.tab == r.a.active && r.a.page == "" {
					r.a.selectTab(r.tab)
				}
			})
		}
	}
}
func (r *remoteTab) hasDisplay() bool {
	return r.session != nil && (r.tab.profile.Protocol != "VNC" || r.surface.size.X > 0 && r.surface.size.Y > 0)
}

func (r *remoteTab) resizeView() {
	r.surface.view = r.tab.bounds
	r.surface.fitView()
	r.resizeRemoteDesktop()
}

func (r *remoteTab) resizeRemoteDesktop() {
	p := r.tab.profile
	s, ok := r.session.(ds.Resizer)
	if !ok || !r.live || p == nil || p.Protocol != "RDP" || p.RDPResolution != "" || !s.CanResize() || r.a.app == nil {
		return
	}
	size := r.tab.bounds.Size()
	size.X &^= 1
	if size.X < 200 || size.Y < 200 || size == r.resizeTarget {
		return
	}
	if r.stopResize != nil {
		r.stopResize()
		r.stopResize = nil
	}
	r.resizeTarget = size
	if w, h := s.Size(); image.Pt(w, h) == size {
		return
	}
	r.stopResize = r.a.w.After(180*time.Millisecond, func() {
		r.stopResize = nil
		if !r.live || r.session != s {
			r.resizeTarget = image.Point{}
			return
		}
		scale := r.a.contentScale()
		r.send(func(ds.Session) error {
			if err := s.Resize(size.X, size.Y, scale); err != nil && r.ctx.Err() == nil {
				zap.L().Debug("RDP分辨率调整失败", zap.Error(err))
			}
			return nil
		})
	})
}
func (r *remoteTab) activate(on bool) {
	on = on && r.surface != nil
	changed := r.live != on
	r.live = on
	if r.session != nil && changed {
		if !on {
			r.releaseInput()
		}
		r.send(func(s ds.Session) error { s.SetActive(on); return nil })
		if on {
			r.frame()
		}
	}
}
func (r *remoteTab) send(fn func(ds.Session) error) {
	if r.session == nil || r.ctx.Err() != nil {
		return
	}
	select {
	case r.input <- fn:
	default:
		r.failed(errors.New("远端输入阻塞，连接已断开"))
	}
}
func (r *remoteTab) releaseInput() {
	r.pendingKey = ""
	for k, v := range r.held {
		v.Down = false
		r.send(func(s ds.Session) error { return s.SendKey(v) })
		delete(r.held, k)
	}
	if r.buttons != 0 {
		r.buttons = 0
		pos := r.pos
		r.send(func(s ds.Session) error { return s.SendPointer(pos.X, pos.Y, 0) })
	}
}

var remoteKeys = map[string]ds.Key{"Enter": ds.KeyEnter, "Tab": ds.KeyTab, "Backspace": ds.KeyBackspace, "Escape": ds.KeyEscape, "Delete": ds.KeyDelete, "Insert": ds.KeyInsert, "Home": ds.KeyHome, "End": ds.KeyEnd, "PageUp": ds.KeyPageUp, "PageDown": ds.KeyPageDown, "ArrowLeft": ds.KeyLeft, "ArrowRight": ds.KeyRight, "ArrowUp": ds.KeyUp, "ArrowDown": ds.KeyDown, "Shift": ds.KeyShift, "Control": ds.KeyControl, "Alt": ds.KeyAlt, "Super": ds.KeyMeta}

// X11 reports the shifted symbol on key-down and the base symbol on key-up.
func physicalKey(name string) string {
	const base = "1234567890-=[]\\;',./"
	const shifted = "!@#$%^&*()_+{}|:\"<>?"
	if len(name) == 1 {
		if i := strings.Index(shifted, name); i >= 0 {
			return base[i : i+1]
		}
		if name == "~" {
			return "\x60"
		}
	}
	return name
}
func (r *remoteTab) keyDown(id string, key ds.KeyEvent) {
	key.Down = true
	_, key.Repeat = r.held[id]
	r.held[id] = key
	r.send(func(s ds.Session) error { return s.SendKey(key) })
}

func (r *remoteTab) keyUp(id string) {
	if key, ok := r.held[id]; ok {
		delete(r.held, id)
		key.Down, key.Repeat = false, false
		r.send(func(s ds.Session) error { return s.SendKey(key) })
	}
}

func (r *remoteTab) syncWindowsModifiers(e fego.Event) {
	// Fego's Windows backend reports these in the modifier flags without
	// assigning names to their physical key events.
	for _, modifier := range [...]struct {
		name string
		down bool
	}{{"Control", e.Control}, {"Alt", e.Alt}, {"Shift", e.Shift}, {"Super", e.Super}} {
		if modifier.name == e.Key {
			continue
		}
		_, held := r.held[modifier.name]
		switch {
		case modifier.down && !held:
			r.keyDown(modifier.name, ds.KeyEvent{Key: remoteKeys[modifier.name]})
		case !modifier.down && held:
			r.keyUp(modifier.name)
		}
	}
}

func (r *remoteTab) handle(e fego.Event) bool {
	if !r.live || !r.hasDisplay() {
		return false
	}
	switch e.Kind {
	case fego.Focus:
		if !e.Focused {
			r.releaseInput()
		}
		return false
	case fego.KeyDown, fego.KeyUp:
		if runtime.GOOS == "windows" {
			r.syncWindowsModifiers(e)
		}
		if e.Kind == fego.KeyDown && r.tab.profile.Clipboard && e.Control && strings.EqualFold(e.Key, "v") {
			value := r.a.w.Clipboard()
			r.send(func(s ds.Session) error { return s.SetClipboard(value) })
		}
		r.pendingKey = ""
		id := physicalKey(e.Key)
		if e.Kind == fego.KeyUp {
			r.keyUp(id)
			return true
		}
		key := ds.KeyEvent{Key: remoteKeys[e.Key]}
		if key.Key == 0 && strings.HasPrefix(e.Key, "F") {
			if n, err := strconv.Atoi(e.Key[1:]); err == nil && n >= 1 && n <= 12 {
				key.Key = ds.KeyF1 + ds.Key(n-1)
			}
		}
		if key.Key == 0 {
			if !e.Control && !e.Alt && !e.Super {
				r.pendingKey = id
				return true
			}
			if e.Key == "Space" {
				key.Rune = ' '
			} else if utf8.RuneCountInString(e.Key) == 1 {
				key.Rune, _ = utf8.DecodeRuneInString(e.Key)
			} else {
				return true
			}
		}
		r.keyDown(id, key)
		return true
	case fego.Text:
		id := r.pendingKey
		r.pendingKey = ""
		ch, n := utf8.DecodeRuneInString(e.Text)
		if id != "" && n == len(e.Text) && ch >= 32 && ch < 127 {
			// RDP servers can support physical scancodes without Unicode input.
			r.keyDown(id, ds.KeyEvent{Rune: ch, Typed: ch})
		} else {
			r.send(func(s ds.Session) error { return s.SendText(e.Text) })
		}
		return true
	case fego.PointerMove, fego.PointerDown, fego.PointerUp, fego.Scroll:
		pos := image.Pt(int(e.X), int(e.Y)).Sub(r.tab.bounds.Min)
		fit := r.surface.fit
		if fit.Empty() || (!pos.In(fit) && r.buttons == 0) {
			return false
		}
		if e.Kind == fego.PointerMove && r.buttons == 0 {
			r.a.view.Event(e)
		}
		pos = pos.Sub(fit.Min)
		size := r.surface.size
		r.pos = image.Pt(max(0, min(size.X-1, pos.X*size.X/fit.Dx())), max(0, min(size.Y-1, pos.Y*size.Y/fit.Dy())))
		pt := r.pos
		var mask ds.Buttons
		if e.Button >= 1 && e.Button <= 3 {
			mask = 1 << (e.Button - 1)
		}
		if e.Kind == fego.PointerDown {
			r.buttons |= mask
		} else if e.Kind == fego.PointerUp {
			r.buttons &^= mask
		}
		buttons := r.buttons
		if e.Kind == fego.PointerMove && len(r.input) > cap(r.input)/2 {
			return true
		}
		if e.Kind == fego.Scroll {
			wheel := ds.Wheel{X: sign(e.DX), Y: sign(e.DY)}
			r.send(func(s ds.Session) error { return s.SendWheel(pt.X, pt.Y, wheel, buttons) })
		} else {
			r.send(func(s ds.Session) error { return s.SendPointer(pt.X, pt.Y, buttons) })
		}
		return true
	}
	return false
}
func sign(v float32) int {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}
