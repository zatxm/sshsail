package mobile

import (
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sshconn"
	"github.com/zatxm/sshsail/internal/term"
	"github.com/zatxm/sshsail/internal/termsize"
	"github.com/zatxm/sshsail/internal/termtransfer"
)

type session struct {
	transfer        *termtransfer.Filter
	a               *phone
	h               host
	conn            *sshconn.Conn
	shell           *sshconn.Shell
	screen          *term.Terminal
	canvas          *ui.Element
	phase           sshconn.Phase
	last            uint64
	opening, closed bool
	reason          string
	logins          loginSet
	queued          atomic.Bool
	buf             []byte
	draft           string
	scrollPixels    float32
	path            string
}

func (a *phone) connect(h host) {
	if err := h.validate(); err != nil {
		a.editHost(h.Name)
		a.fail(err)
		return
	}
	s := &session{a: a, h: h}
	cfg, logins, err := connectionConfig(h, a.Items, a.trustPath(), a.Proxy, func() { a.Post(s.update) })
	if err != nil {
		a.fail(err)
		return
	}
	s.logins = logins
	a.sessions = append(a.sessions, s)
	s.conn = sshconn.Dial(cfg)
	s.view()
}
func (a *phone) updateSessionService() {
	if a.sessionService == nil {
		return
	}
	active := slices.ContainsFunc(a.sessions, func(s *session) bool {
		return !s.closed && s.reason == "" && s.phase == sshconn.PhaseConnected
	})
	if active != a.serviceActive {
		a.serviceActive = active
		a.sessionService(active)
	}
}

func (s *session) close() {
	if s.closed {
		return
	}
	s.closed = true
	s.a.updateSessionService()
	s.transfer.Close()
	s.logins, s.draft = nil, ""
	c, sh := s.conn, s.shell
	go func() {
		if c != nil {
			c.Close()
		}
		if sh != nil {
			sh.Close()
		}
	}()
}
func (a *phone) remove(s *session) {
	s.close()
	a.sessions = slices.DeleteFunc(a.sessions, func(t *session) bool { return t == s })
}
func (a *phone) disconnect(s *session) {
	close := func() { a.remove(s); a.sessionList() }
	if s.reason != "" || s.phase != sshconn.PhaseConnected {
		close()
		return
	}
	a.confirm("断开会话", s.h.Name+" 的远程会话将结束。", "断开", close)
}
func (a *phone) sessionList() {
	items := []*ui.Element{}
	if len(a.sessions) == 0 {
		items = append(items, tile(title("暂无会话"), hint("从主机列表选择一台远程主机开始连接。"), button("查看主机", a.home)))
	}
	for _, s := range a.sessions {
		text := "正在连接"
		switch s.phase {
		case sshconn.PhaseConnected:
			text = "已连接"
		case sshconn.PhaseHostKeyPrompt, sshconn.PhaseKeyPassphrasePrompt, sshconn.PhasePasswordPrompt:
			text = "等待确认"
		}
		if s.reason != "" {
			text = "连接已结束"
		}
		item := col(title(s.h.Name), hint(text+" · "+s.h.Address)).Gap(6).Grow(1).OnClick(s.view)
		items = append(items, tile(row(item, action("断开", func() { a.disconnect(s) }))))
	}
	a.show("会话", nil, scroll(items...), glyph("新增", a.home))
	a.listing = true
}
func (s *session) end(msg string) {
	if s.reason != "" {
		return
	}
	s.reason = msg
	s.a.updateSessionService()
	s.transfer.Close()
	s.logins = nil
	if s.a.active == s {
		s.view()
	} else if s.a.listing {
		s.a.sessionList()
	}
}
func (s *session) update() {
	if s.closed || s.reason != "" {
		return
	}
	st := s.conn.Status()
	if st.Version == s.last {
		return
	}
	prev := s.phase
	s.last = st.Version
	s.phase = st.Phase
	switch st.Phase {
	case sshconn.PhasePasswordPrompt, sshconn.PhaseKeyPassphrasePrompt:
		if s.logins.submit(s.conn, st) {
			return
		}
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		msg := "连接已结束"
		if st.Err != nil {
			msg = "连接失败，请检查主机地址、网络和认证信息"
			if errors.Is(st.Err, sshconn.ErrDisconnected) {
				msg = "与主机的连接已中断，请检查网络后重新连接"
			}
			if errors.Is(st.Err, sshconn.ErrHostKeyChanged) {
				msg = "主机密钥已变更，请核实后管理已知主机"
			}
			if errors.Is(st.Err, sshconn.ErrAuthFailed) {
				msg = "认证失败，请检查登录信息"
			}
		}
		s.end(msg)
		return
	case sshconn.PhaseConnected:
		if prev == st.Phase {
			return
		}
		s.a.updateSessionService()
		s.logins = nil
		if s.h.Protocol == "SSH" && !s.opening {
			s.opening = true
			go func() {
				sh, err := s.conn.OpenShell(sshconn.ShellConfig{Cols: 48, Rows: 25, Notify: s.wake})
				if !s.a.Post(func() {
					if s.closed || s.reason != "" {
						if sh != nil {
							go sh.Close()
						}
						return
					}
					if err != nil {
						s.end("无法打开远程终端")
						go s.conn.Close()
						return
					}
					s.shell = sh
					s.screen = term.New(48, 25, 1000)
					s.transfer = &termtransfer.Filter{
						Post: s.a.Post, Print: s.display, Send: sh.Write,
						Choose: s.pickTransfer, Notify: s.transferStatus,
					}
					s.screen.SetReply(func(data []byte) {
						if !s.transfer.Active() {
							sh.Write(data)
						}
					})
					if s.a.active == s {
						s.view()
					}
					s.drain()
				}) && sh != nil {
					sh.Close()
				}
			}()
		}
	}
	if s.a.active == s {
		s.view()
	} else if s.a.listing {
		s.a.sessionList()
	}
}
func (s *session) wake() {
	if !s.queued.Swap(true) {
		s.a.Post(func() { s.queued.Store(false); s.drain() })
	}
}
func (s *session) display(data []byte) {
	s.screen.Write(data)
	if s.a.active == s && s.canvas != nil {
		s.canvas.Refresh()
	}
}
func (s *session) drain() {
	if s.closed || s.shell == nil {
		return
	}
	s.buf = s.shell.Drain(s.buf[:0])
	if len(s.buf) > 0 {
		s.transfer.Feed(s.buf)
		if cap(s.buf) > 65536 {
			s.buf = nil
		}
	}
	select {
	case <-s.shell.Done():
		s.end("远程终端已关闭")
		go s.conn.Close()
	default:
	}
}
func (s *session) view() {
	a := s.a
	if s.closed {
		return
	}
	if s.reason != "" {
		reconnect := primary("重新连接", func() {
			h := get[host](a.Items, "host/"+s.h.Name)
			if h.Name == "" {
				a.fail(errors.New("主机已删除或重命名，请从主机列表重新选择"))
				return
			}
			a.remove(s)
			a.home()
			a.connect(h)
		})
		content := col(hint(s.reason), reconnect).Padding(12)
		var canvas *ui.Element
		if s.screen != nil {
			canvas = s.terminal()
			content.Children(canvas, hint(s.reason), reconnect)
		}
		a.show(s.h.Name, a.sessionList, content.Fill(), action("关闭", func() { a.disconnect(s) }))
		a.active, s.canvas = s, canvas
		return
	}
	if s.phase == sshconn.PhaseConnected {
		if s.h.Protocol == "SFTP" {
			s.files()
			return
		}
		if s.shell != nil {
			s.console()
			return
		}
	}
	st := s.conn.Status()
	var parts []*ui.Element
	server := s.h.User + "@" + net.JoinHostPort(s.h.Address, strconv.Itoa(s.h.Port))
	if st.EndpointRole == sshconn.EndpointProxyJump {
		server = "SSH 通道 · " + st.Endpoint.User + "@" + net.JoinHostPort(st.Endpoint.Host, strconv.Itoa(int(st.Endpoint.Port)))
	}
	parts = append(parts, title(s.h.Name), hint(server))
	switch st.Phase {
	case sshconn.PhaseHostKeyPrompt:
		key := st.HostKey
		if key.Changed {
			parts = append(parts, ui.WrappedText("主机密钥已变更，请先核实指纹。").TextColor(red), hint(key.Fingerprint))
		} else {
			parts = append(parts, title("首次连接"), hint("请与服务器管理员核实主机指纹后再信任。"), hint(key.Type), ui.WrappedText(key.Fingerprint).SelectableText(), primary("信任并连接", func() { s.conn.TrustHostKey(true) }), button("仅本次连接", func() { s.conn.TrustHostKey(false) }))
		}
	case sshconn.PhasePasswordPrompt, sshconn.PhaseKeyPassphrasePrompt:
		questions := st.Questions
		if st.Phase == sshconn.PhaseKeyPassphrasePrompt {
			questions = []sshconn.Question{{Text: "私钥口令", Secret: true}}
		}
		inputs := make([]*ui.Element, len(questions))
		if st.Attempt > 1 {
			parts = append(parts, hint("请继续完成身份验证"))
		}
		for i, q := range questions {
			label := strings.TrimSpace(q.Text)
			if label == "" {
				label = "密码"
			}
			in := ui.TextInput("").Password(q.Secret).FillWidth().Height(45)
			inputs[i] = in
			parts = append(parts, ui.WrappedText(label), in)
		}
		submit := func() {
			if st.Phase == sshconn.PhaseKeyPassphrasePrompt {
				s.conn.SubmitKeyPassphrase(inputs[0].Text())
				return
			}
			vals := make([]string, len(inputs))
			for i, x := range inputs {
				vals[i] = x.Text()
			}
			s.conn.SubmitAnswers(vals)
		}
		if len(inputs) > 0 {
			inputs[len(inputs)-1].OnSubmit(submit)
		}
		parts = append(parts, primary("确认", submit))
	default:
		parts = append(parts, hint("正在连接远程主机…"))
	}
	a.show(s.h.Name, a.sessionList, scroll(tile(parts...)), action("取消", func() { a.disconnect(s) }))
	a.active = s
}

type commandSend struct {
	input, button *ui.Element
	submit        func()
	pressed       bool
}

// Focusing the button on touch-down hides the keyboard and moves the button before touch-up.
func (c *commandSend) tap(e fego.Event, scale float32) bool {
	r := c.button.Bounds()
	x, y := e.X/scale, e.Y/scale
	inside := x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
	if e.Kind == fego.PointerDown {
		c.pressed = inside
		return inside
	}
	if !c.pressed {
		return false
	}
	c.pressed = false
	if inside {
		c.submit()
	}
	return true
}

func (s *session) console() {
	a := s.a
	input := ui.TextInput(s.draft).Placeholder("输入命令").Grow(1).Height(44)
	mode := ui.Checkbox("隐藏", false).OnToggle(func(on bool) {
		input.Password(on)
		if on {
			s.draft = ""
		} else {
			s.draft = input.Text()
		}
	})
	input.OnChange(func(t string) {
		if !mode.Checked() {
			s.draft = t
		}
	})
	send := func() {
		if s.transfer.Active() {
			s.transfer.Cancel()
			return
		}
		if !s.shell.Write([]byte(input.Text() + "\r")) {
			a.fail(errors.New("发送失败，请检查连接"))
			return
		}
		if !mode.Checked() {
			s.transfer.Command(input.Text())
		}
		input.SetText("")
		s.draft = ""
		s.screen.ScrollToBottom()
	}
	input.OnSubmit(send)

	canvas := s.terminal()
	button := primary("发送", send)
	area := col(canvas, row(input, mode, button).Padding(8)).Gap(0).Fill()
	a.show(s.h.Name, a.sessionList, area, action("文件", s.files).Hidden(s.h.InteractiveOnly), glyph("更多", s.menu))
	a.command = commandSend{input: input, button: button, submit: send}
	a.active, s.canvas = s, canvas
	s.transferControls()
}
func (s *session) menu() {
	a := s.a
	open := func(fn func()) func() { return func() { a.doc.CloseDialog(); fn() } }
	a.doc.ShowDialog(ui.Dialog("会话", col(
		button("指令集", open(func() { a.commands(s) })),
		button("笔记", open(func() { a.sessionNotes(s) })),
		button("AI", open(func() { a.newChat(false, s) })),
		button("主机监控", open(s.monitor)).Hidden(s.h.InteractiveOnly),
		button("断开连接", open(func() { a.disconnect(s) })).TextColor(red),
	), button("取消", a.doc.CloseDialog)).Width(300))
}

var dark = ui.RGB(14, 24, 42)
var palette = [16][3]uint8{{22, 32, 54}, {255, 118, 126}, {107, 219, 170}, {247, 203, 119}, {115, 177, 255}, {211, 156, 255}, {92, 213, 230}, {222, 230, 246}, {115, 132, 158}, {255, 147, 141}, {130, 231, 175}, {255, 222, 133}, {153, 200, 255}, {224, 186, 254}, {128, 231, 245}, {255, 255, 255}}

func ansi(c term.Color, fallback ui.Color, palette *[16][3]uint8) ui.Color {
	if c.Kind() == term.DefaultColor {
		return fallback
	}
	r, g, b := c.Components()
	if c.Kind() == term.PaletteColor {
		r, g, b = term.Resolve(c.Index(), palette)
	}
	return ui.RGB(r, g, b)
}
func (s *session) terminal() *ui.Element {
	fgDefault, background, cursorColor, colors := s.a.terminalColors()
	var glyphs term.GlyphCache
	return ui.Canvas(1, 1, func(p *ui.Painter) {
		bounds := p.Bounds()
		p.Rect(bounds, background)
		w, h := max(1, int(bounds.W-12)/8), max(1, int(bounds.H-12)/18)
		screen := s.screen
		if cols, rows := screen.Size(); cols != w || rows != h {
			screen.Resize(w, h)
			if s.shell != nil && !s.transfer.Active() {
				s.shell.Resize(termsize.Size{Cols: w, Rows: h, PixelWidth: w * 8, PixelHeight: h * 18})
			}
		}
		p.UseMonospace()
		cursor := screen.Cursor()
		for y := 0; y < h; y++ {
			line := screen.Row(y)
			mark := 0
			for x, c := range line.Cells {
				if c.Attr&term.WideTail != 0 {
					continue
				}
				area := ui.Rect{X: float32(6 + x*8), Y: float32(6 + y*18), W: 8, H: 18}
				if c.Attr&term.WideHead != 0 {
					area.W = 16
				}
				fg, bg := ansi(c.FG, fgDefault, &colors), ansi(c.BG, background, &colors)
				if c.Attr&term.Inverse != 0 {
					fg, bg = bg, fg
				}
				if bg != background {
					p.Rect(area, bg)
				}
				if c.R != 0 && c.R != ' ' && c.Attr&term.Hidden == 0 {
					text := glyphs.Text(c.R)
					for mark < len(line.Marks) && int(line.Marks[mark].Col) < x {
						mark++
					}
					for mark < len(line.Marks) && int(line.Marks[mark].Col) == x {
						text += string(line.Marks[mark].R)
						mark++
					}
					p.Label(text, area.X, area.Y+1, 13, fg, c.Attr&term.Bold != 0)
				}
				if cursor.Visible && x == cursor.X && y == cursor.Y && screen.ViewOffset() == 0 {
					p.Rect(ui.Rect{X: area.X, Y: area.Y + 16, W: 8, H: 2}, cursorColor)
				}
			}
		}
	}).Fill().Clip()
}
func (s *session) scroll(e fego.Event) bool {
	if s.screen == nil || s.a.win == nil {
		return false
	}
	_, _, scale := s.a.win.Size()
	bounds := s.canvas.Bounds()
	if e.Y/scale < bounds.Y || e.Y/scale >= bounds.Y+bounds.H {
		return false
	}
	s.scrollPixels -= e.DY / scale
	lines := int(s.scrollPixels / 18)
	s.scrollPixels -= float32(lines * 18)
	if lines != 0 && s.screen.Scroll(lines) {
		s.canvas.Refresh()
	}
	return true
}
