package mobile

import (
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/sshconn"
	"github.com/zatxm/sshsail/internal/term"
	"github.com/zatxm/sshsail/internal/termsize"
)

type session struct {
	a                *phone
	h                host
	conn             *sshconn.Conn
	shell            *sshconn.Shell
	screen           *term.Terminal
	canvas           *ui.Element
	phase            sshconn.Phase
	last             uint64
	opening, closed  bool
	reason           string
	password, phrase string
	queued           atomic.Bool
	buf              []byte
	draft            string
	scrollPixels     float32
	path             string
}

func (a *phone) connect(h host) {
	if err := h.validate(); err != nil {
		a.editHost(h.Name)
		a.fail(err)
		return
	}
	if h.UseProxy || h.Jump != "" || h.JumpHost != "" || h.Tunnel.Address != "" {
		a.fail(errors.New("此主机需要代理或 SSH 通道，手机端暂不支持此连接方式"))
		return
	}
	auth := sshconn.Authentication{IdentityFiles: []string{}}
	switch h.Auth {
	case "auto", "":
	case "password":
		auth.Methods = sshconn.AuthPassword | sshconn.AuthKeyboardInteractive
	case "key":
		if h.identity(a.Items) == "" {
			a.fail(errors.New("请先为此主机关联私钥"))
			return
		}
		auth.Methods = sshconn.AuthPublicKey | sshconn.AuthKeyboardInteractive
		auth.RequirePublicKey = true
	case "interactive":
		auth.Methods = sshconn.AuthKeyboardInteractive
	default:
		a.fail(errors.New("此主机使用桌面专属认证方式，请修改认证方式后再连接"))
		return
	}
	s := &session{a: a, h: h}
	login := h.login(a.Items)
	s.password = login.Password
	if login.Shared != "" {
		c := get[backup.Credential](a.Items, "credential/"+login.Shared)
		if c.User == "" || c.User == h.User {
			s.password = c.Password
		}
	}
	cfg := sshconn.Config{Host: h.Address, Port: uint16(h.Port), User: h.User, KnownHostsPath: a.trustPath(), InteractiveOnly: h.InteractiveOnly, NoProbes: true, DialTimeout: 15 * time.Second, Notify: func() { a.Post(s.update) }}
	if h.KeepAlive > 0 {
		cfg.KeepAlive.Interval = time.Duration(h.KeepAlive) * time.Second
	}
	if id := h.identity(a.Items); id != "" {
		key := get[backup.Identity](a.Items, "identity/"+id)
		if len(key.Material.Private) == 0 {
			a.fail(errors.New("未找到关联的私钥"))
			return
		}
		auth.IdentityFiles = []string{sshconn.StoredKeyPrefix + id}
		cfg.StoredKey = func(string) ([]byte, error) { return slices.Clone(key.Material.Private), nil }
		cfg.StoredCertificate = func(string) ([]byte, error) { return []byte(key.Certificate), nil }
		s.phrase = string(key.Material.Passphrase)
	}
	endpoint := sshconn.Endpoint{Host: cfg.Host, Port: cfg.Port, User: cfg.User}
	cfg.Authentication = map[sshconn.Endpoint]sshconn.Authentication{endpoint: auth}
	a.sessions = append(a.sessions, s)
	s.conn = sshconn.Dial(cfg)
	s.view()
}
func (s *session) close() {
	if s.closed {
		return
	}
	s.closed = true
	s.password, s.phrase, s.draft = "", "", ""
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
	s.password, s.phrase = "", ""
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
	case sshconn.PhasePasswordPrompt:
		if s.password != "" && len(st.Questions) == 1 && st.Questions[0].Secret && st.Questions[0].Text == "" {
			s.conn.SubmitPassword(s.password)
			s.password = ""
			return
		}
	case sshconn.PhaseKeyPassphrasePrompt:
		if s.phrase != "" {
			s.conn.SubmitKeyPassphrase(s.phrase)
			s.phrase = ""
			return
		}
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		msg := "连接已结束"
		if st.Err != nil {
			msg = "连接失败，请检查主机地址、网络和认证信息"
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
		s.password, s.phrase = "", ""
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
					s.screen.SetReply(func(data []byte) { sh.Write(data) })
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
func (s *session) drain() {
	if s.closed || s.shell == nil {
		return
	}
	s.buf = s.shell.Drain(s.buf[:0])
	if len(s.buf) > 0 {
		s.screen.Write(s.buf)
		if cap(s.buf) > 65536 {
			s.buf = nil
		}
		if s.a.active == s && s.canvas != nil {
			s.canvas.Refresh()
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
		if s.screen != nil {
			content.Children(s.terminal(), hint(s.reason), reconnect)
		}
		a.show(s.h.Name, a.sessionList, content.Fill(), action("关闭", func() { a.disconnect(s) }))
		a.active = s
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
		if !s.shell.Write([]byte(input.Text() + "\r")) {
			a.fail(errors.New("发送失败，请检查连接"))
			return
		}
		input.SetText("")
		s.draft = ""
		s.screen.ScrollToBottom()
	}
	input.OnSubmit(send)

	area := col(s.terminal(), row(input, mode, primary("发送", send)).Padding(8)).Gap(0).Fill()
	a.show(s.h.Name, a.sessionList, area, action("文件", s.files).Hidden(s.h.InteractiveOnly), glyph("更多", s.menu))
	a.active = s
}
func (s *session) menu() {
	a := s.a
	open := func(fn func()) func() { return func() { a.doc.CloseDialog(); fn() } }
	a.doc.ShowDialog(ui.Dialog("会话", col(button("指令集", open(func() { a.commands(s) })), button("主机监控", open(s.monitor)).Hidden(s.h.InteractiveOnly), button("断开连接", open(func() { a.disconnect(s) })).TextColor(red)), button("取消", a.doc.CloseDialog)).Width(300))
}

var dark = ui.RGB(14, 24, 42)
var palette = [16][3]uint8{{22, 32, 54}, {255, 118, 126}, {107, 219, 170}, {247, 203, 119}, {115, 177, 255}, {211, 156, 255}, {92, 213, 230}, {222, 230, 246}, {115, 132, 158}, {255, 147, 141}, {130, 231, 175}, {255, 222, 133}, {153, 200, 255}, {224, 186, 254}, {128, 231, 245}, {255, 255, 255}}

func ansi(c term.Color, fallback ui.Color) ui.Color {
	if c.Kind() == term.DefaultColor {
		return fallback
	}
	r, g, b := c.Components()
	if c.Kind() == term.PaletteColor {
		r, g, b = term.Resolve(c.Index(), &palette)
	}
	return ui.RGB(r, g, b)
}
func (s *session) terminal() *ui.Element {
	s.canvas = ui.Canvas(1, 1, func(p *ui.Painter) {
		bounds := p.Bounds()
		p.Rect(bounds, dark)
		w, h := max(1, int(bounds.W-12)/8), max(1, int(bounds.H-12)/18)
		screen := s.screen
		if cols, rows := screen.Size(); cols != w || rows != h {
			screen.Resize(w, h)
			if s.shell != nil {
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
				fg, bg := ansi(c.FG, ui.RGB(222, 230, 246)), ansi(c.BG, dark)
				if c.Attr&term.Inverse != 0 {
					fg, bg = bg, fg
				}
				if bg != dark {
					p.Rect(area, bg)
				}
				if c.R != 0 && c.R != ' ' && c.Attr&term.Hidden == 0 {
					text := string(c.R)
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
					p.Rect(ui.Rect{X: area.X, Y: area.Y + 16, W: 8, H: 2}, white)
				}
			}
		}
	}).Fill().Clip()
	return s.canvas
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
