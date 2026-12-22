package app

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/charset"
	ds "github.com/zatxm/sshsail/internal/desktop"
	"github.com/zatxm/sshsail/internal/otp"
)

type hostFormOptions struct {
	proxyAddress                                            string
	transfer                                                *ui.Element
	general, route, authAdvanced, desktop, password         *ui.Element
	pass, seed                                              *secretEditor
	forgetOTP                                               *ui.Element
	encoding                                                *ui.Element
	proxy, jump, jumpSlot, systemJump                       *ui.Element
	algorithm, login, otpBox, x11, only, interactive        *ui.Element
	clipboard, console, legacy, standard, audio, chromeless *ui.Element
	depthV, depthR, pixel, vncFields, consoleFields         *ui.Element
	effects                                                 []*ui.Element
	hops                                                    []string
	legacyJump                                              string
	tunnel                                                  sshTunnel
	tunnelIndex                                             int
	tunnelPassword                                          string
	editTunnel                                              func()
	keepAlive, keepAliveRow                                 *ui.Element
	lineFields                                              bool
	resolution, resolutionWidth, resolutionHeight           *ui.Element
}

var pixelEncodings = []string{"", "zrle", "hextile", "raw"}

func selector(options []string, value string) *ui.Element {
	return ui.Select(options, max(0, slices.Index(options, value)))
}

func (a *workspace) newHostFormOptions(p Profile, hosts []Profile) *hostFormOptions {
	f := &hostFormOptions{}
	f.encoding = selector(charset.Encodings, p.Encoding)
	f.encoding.FloatingLabel(a.tr("字符编码")).Grow(1)
	f.transfer = ui.Select([]string{a.tr("自动（SFTP / SCP）"), "SFTP", "SCP"}, max(0, slices.Index([]string{"", "sftp", "scp"}, p.Transfer)))
	f.transfer.FloatingLabel(a.tr("文件传输")).Grow(1)
	f.general = ui.Row(f.encoding, f.transfer).Gap(12).FillWidth()
	f.keepAlive = ui.TextInput("").FloatingLabel(a.tr("保活间隔（秒）")).Placeholder(a.tr("0表示关闭")).Grow(1).FillWidth()
	if p.KeepAlive != 0 {
		f.keepAlive.SetText(strconv.Itoa(p.KeepAlive))
	}
	f.keepAliveRow = ui.Box(f.keepAlive).FillWidth()
	f.proxy = ui.Switch(a.tr("出站代理"), p.UseProxy)
	f.proxyAddress = a.cfg.ProxyURL
	f.legacyJump = p.Jump
	f.tunnel = p.Tunnel
	f.jumpSlot = ui.Box().FillWidth()
	f.setJumps(a, p.Name, p.JumpHost, hosts, p.Tunnel.Address != "")
	f.route = ui.Column(f.proxy, f.jumpSlot).FillWidth()
	if p.Jump != "" {
		f.systemJump = ui.Select([]string{a.tr("系统OpenSSH配置"), p.Jump}, 1).
			FloatingLabel(a.tr("SSH通道")).FillWidth().Hidden(true)
		f.route.Append(f.systemJump)
	}
	f.pass = a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("密码")), "显示密码", "隐藏密码")
	f.password = f.pass.row
	f.seed = a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("一次性验证码（TOTP / HOTP）")), "显示验证码种子", "隐藏验证码种子")
	f.forgetOTP = ui.Switch(a.tr("移除已保存验证码"), false)
	otpNote := ui.Text("").Muted()
	applySeeds := func(seeds []otp.Secret, err error) {
		if err != nil {
			otpNote.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(err.Error()))
			return
		}
		if len(seeds) == 0 {
			return
		}
		choose := func(index int) {
			f.seed.SetText(seeds[index].String())
			otpNote.Muted().SetText(a.tr("已读取验证码，保存主机后生效"))
		}
		if len(seeds) == 1 {
			choose(0)
			return
		}
		labels := make([]string, len(seeds))
		for i, k := range seeds {
			labels[i] = strings.TrimSpace(k.Issuer + " " + k.Account)
			if labels[i] == "" {
				labels[i] = a.trf("账户%d", i+1)
			}
		}
		pick := ui.Select(labels, 0)
		a.showDialog(ui.Dialog(a.tr("选择验证码账户"), pick, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("选择"), func() { choose(pick.Selected()); a.doc.CloseDialog() })), nil)
	}
	readCode := iconButton("qr-code", a.tr("读取二维码"), nil)
	readCode.OnClick(func() {
		home, _ := os.UserHomeDir()
		a.chooseFile(a.tr("选择验证码二维码"), a.tr("读取"), home, func(path string) {
			form := a.currentDialog()
			readCode.Busy(true).Disabled(true)
			go func() {
				seeds, err := otp.FromImageFile(path)
				a.post(func() {
					readCode.Busy(false).Disabled(false)
					if a.currentDialog() == form {
						applySeeds(seeds, err)
					}
				})
			}()
		})
	})
	pasteSeed := iconButton("clipboard-paste", a.tr("粘贴验证码种子"), func() {
		value := strings.TrimSpace(a.w.Clipboard())
		if !strings.HasPrefix(strings.ToLower(value), "otpauth") {
			seed, err := otp.Parse(value)
			applySeeds([]otp.Secret{seed}, err)
		} else {
			applySeeds(otp.FromQRText(value))
		}
	})
	f.seed.row.Append(readCode, pasteSeed)
	f.otpBox = ui.Column(f.seed.row, f.forgetOTP, otpNote)
	var algorithms string
	switch p.AlgorithmMode {
	case "兼容":
		algorithms = "compat"
	case "自定义":
		algorithms = p.Algorithms
	}
	f.algorithm = ui.TextInput(algorithms).FloatingLabel(a.tr("SSH算法")).
		Placeholder(a.tr("留空使用默认，可填 compat 或逗号分隔的算法名")).PersistentPlaceholder(true).FillWidth()
	f.login = ui.TextArea(p.LoginCommand).FloatingLabel(a.tr("登录后命令")).
		Placeholder(a.tr("每行一条命令，登录后按顺序执行")).PersistentPlaceholder(true).FillWidth()
	f.x11 = ui.Switch(a.tr("转发X11"), p.X11)
	f.only = ui.Switch(a.tr("仅使用指定身份"), p.IdentitiesOnly)
	f.interactive = ui.Switch(a.tr("仅交互式登录"), p.InteractiveOnly)
	f.authAdvanced = ui.Column(f.algorithm, f.login, f.otpBox, f.x11, f.only, f.interactive)
	f.audio = ui.Switch(a.tr("播放远程音频"), p.Audio)
	f.chromeless = ui.Switch(a.trf("隐藏工具栏（%s切换）", a.shortcutLabel("chrome")), p.HideBars)
	f.clipboard = ui.Switch(a.tr("共享文本剪贴板"), p.Clipboard)
	f.console = ui.Switch(a.tr("连接管理会话"), p.Console)
	f.legacy = ui.Switch(a.tr("允许旧版TLS套件"), p.LegacyTLS)
	f.standard = ui.Switch(a.tr("使用传统RDP安全层"), p.StandardSecurity)
	f.depthV = selector([]string{"32", "16", "8"}, strconv.Itoa(p.ColorDepth))
	f.depthR = selector([]string{"32", "24", "16"}, strconv.Itoa(p.ColorDepth))
	f.pixel = ui.Select([]string{a.tr("自动"), "ZRLE", "Hextile", "Raw"}, max(0, slices.Index(pixelEncodings, p.PixelEncoding)))
	f.vncFields = ui.Row(f.depthV.FloatingLabel(a.tr("色深")).Grow(1), f.pixel.FloatingLabel(a.tr("画面编码")).Grow(1))
	f.consoleFields = ui.Column(f.console, f.audio, f.legacy, f.standard)
	f.desktop = ui.Column(f.clipboard, f.chromeless, f.vncFields, f.consoleFields)
	base := ds.DefaultEffects()
	if p.EffectsSet {
		base = p.Effects
	}
	values := []bool{base.Wallpaper, base.FontSmoothing, base.Composition, base.WindowDrag, base.Animations, base.Themes, base.CursorShadow}
	visual := ui.Column().Hidden(true)
	toggle := ui.Switch(a.tr("RDP桌面视觉效果"), false)
	toggle.OnToggle(func(on bool) { visual.Hidden(!on) })
	for i, label := range []string{a.tr("桌面背景"), a.tr("字体平滑"), a.tr("桌面合成"), a.tr("拖动时显示窗口内容"), a.tr("菜单动画"), a.tr("主题"), a.tr("光标阴影")} {
		e := ui.Switch(label, values[i])
		f.effects = append(f.effects, e)
		visual.Append(e)
	}
	labels := []string{a.tr("自动（跟随窗口）"), a.tr("远程分辨率")}
	for _, preset := range rdpResolutions[2 : len(rdpResolutions)-1] {
		labels = append(labels, strings.Replace(preset, "x", " × ", 1))
	}
	labels = append(labels, a.tr("自定义…"))
	selection := slices.Index(rdpResolutions, p.RDPResolution)
	if selection < 0 {
		selection = len(rdpResolutions) - 1
	}
	f.resolution = ui.Select(labels, selection).FloatingLabel(a.tr("分辨率")).Grow(1)
	width, height, _ := strings.Cut(p.RDPResolution, "x")
	if p.RDPResolution == "remote" {
		width = ""
	}
	f.resolutionWidth = ui.TextInput(width).FloatingLabel(a.tr("宽度")).Grow(1)
	f.resolutionHeight = ui.TextInput(height).FloatingLabel(a.tr("高度")).Grow(1)
	custom := ui.Row(f.resolutionWidth, f.resolutionHeight).Gap(12).FillWidth().Hidden(selection != len(rdpResolutions)-1)
	f.resolution.OnSelect(func(i int) { custom.Hidden(i != len(rdpResolutions)-1) })
	f.consoleFields.Append(toggle, visual, ui.Row(f.depthR.FloatingLabel(a.tr("色深")).Grow(1), f.resolution).Gap(12).FillWidth(), custom)
	return f
}
func (f *hostFormOptions) setJumps(a *workspace, current, selected string, hosts []Profile, custom bool) {
	f.hops = []string{""}
	labels := []string{a.tr("直连")}
	for _, h := range hosts {
		if h.Protocol == "SSH" && h.Name != current {
			f.hops = append(f.hops, h.Name)
			labels = append(labels, h.Name+" · "+h.Address)
		}
	}
	index := slices.Index(f.hops, selected)
	if f.legacyJump != "" {
		if index == 0 {
			index = len(labels)
		}
		labels = append(labels, f.legacyJump)
	}
	f.tunnelIndex = len(labels)
	tunnelLabel := a.tr("自定义SSH通道")
	if f.tunnel.Address != "" {
		tunnelLabel += " · " + f.tunnel.Address
		if custom {
			index = f.tunnelIndex
		}
	}
	labels = append(labels, tunnelLabel)
	f.jump = ui.Select(labels, index).FloatingLabel(a.tr("SSH通道")).
		Placeholder(a.tr("请选择有效的SSH通道")).PersistentPlaceholder(true).FillWidth().OnSelect(func(i int) {
		if i != f.tunnelIndex {
			index = i
			return
		}
		f.jump.SetSelected(index)
		if f.editTunnel != nil {
			f.editTunnel()
		}
	})
	f.jumpSlot.Children(f.jump)
}

func (f *hostFormOptions) update(proto, auth string) {
	ssh := sshAuthProtocol(proto)
	system := ssh && auth == "openssh"
	native := ssh && !system
	desk := proto == "RDP" || proto == "VNC"
	f.password.Hidden(!(native && (auth == "auto" || auth == "password") || desk || proto == "FTP"))
	lines := proto == "Telnet" || proto == "串口"
	if lines != f.lineFields {
		if lines {
			f.keepAliveRow.Children()
			f.general.Append(f.keepAlive)
		} else {
			f.general.Children(f.encoding, f.transfer)
			f.keepAliveRow.Children(f.keepAlive)
		}
		f.lineFields = lines
	}
	f.transfer.Hidden(!native || proto == "SFTP")
	f.general.Hidden(!ssh && !lines)
	f.keepAliveRow.Hidden(lines || !ssh && proto != "FTP")
	f.route.Hidden(proto == "串口" || proto == "ADB" || system && f.systemJump == nil)
	f.proxy.Hidden(system)
	f.jumpSlot.Hidden(!native && !desk)
	if f.systemJump != nil {
		f.systemJump.Hidden(!system)
	}
	f.authAdvanced.Hidden(!native)
	f.login.Hidden(proto != "SSH" && proto != "Mosh")
	f.x11.Hidden(proto != "SSH")
	f.only.Hidden(auth != "auto")
	f.interactive.Hidden(proto != "SSH")
	f.desktop.Hidden(!desk)
	f.consoleFields.Hidden(proto != "RDP")
	f.vncFields.Hidden(proto != "VNC")
}
func (f *hostFormOptions) collect(h *Profile) error {
	proto := h.Protocol
	ssh := sshAuthProtocol(proto)
	if (proto == "SSH" || proto == "Mosh") && h.Auth != "openssh" {
		h.Transfer = []string{"", "sftp", "scp"}[f.transfer.Selected()]
	}
	if ssh || proto == "Telnet" || proto == "串口" {
		h.Encoding = charset.Encodings[f.encoding.Selected()]
	}
	if ssh && h.Auth != "openssh" || proto == "VNC" || proto == "RDP" || proto == "Telnet" || proto == "FTP" {
		h.UseProxy = f.proxy.Checked()
		if _, err := selectedProxy(h.UseProxy, f.proxyAddress); err != nil {
			return err
		}
	}
	if ssh || proto == "Telnet" || proto == "串口" || proto == "FTP" {
		if value := strings.TrimSpace(f.keepAlive.Text()); value != "" {
			var err error
			h.KeepAlive, err = strconv.Atoi(value)
			if err != nil {
				h.KeepAlive = -1
			}
		}
	}
	if ssh && h.Auth == "openssh" {
		if f.systemJump != nil && f.systemJump.Selected() == 1 {
			h.Jump = f.legacyJump
		}
	} else if ssh || proto == "VNC" || proto == "RDP" {
		i := f.jump.Selected()
		switch {
		case i < 0:
			return errors.New("请选择有效的SSH通道")
		case i == f.tunnelIndex:
			h.Tunnel = f.tunnel
		case i == len(f.hops):
			h.Jump = f.legacyJump
		default:
			h.JumpHost = f.hops[i]
		}
	}
	if ssh && h.Auth != "openssh" {
		algorithms := strings.TrimSpace(f.algorithm.Text())
		h.Algorithms = ""
		switch {
		case algorithms == "":
			h.AlgorithmMode = "默认"
		case strings.EqualFold(algorithms, "compat"):
			h.AlgorithmMode = "兼容"
		default:
			h.AlgorithmMode, h.Algorithms = "自定义", algorithms
		}
		if proto == "SSH" || proto == "Mosh" {
			h.LoginCommand = f.login.Text()
		}
		if proto == "SSH" {
			h.X11 = f.x11.Checked()
			h.InteractiveOnly = f.interactive.Checked()
		}
		h.IdentitiesOnly = h.Auth == "auto" && f.only.Checked()
	}
	if proto == "VNC" || proto == "RDP" {
		h.Clipboard = f.clipboard.Checked()
		h.HideBars = f.chromeless.Checked()
	}
	if proto == "VNC" {
		h.ColorDepth = []int{32, 16, 8}[f.depthV.Selected()]
		h.PixelEncoding = pixelEncodings[f.pixel.Selected()]
	}
	if proto == "RDP" {
		h.RDPResolution = rdpResolutions[f.resolution.Selected()]
		if h.RDPResolution == "custom" {
			h.RDPResolution = strings.TrimSpace(f.resolutionWidth.Text()) + "x" + strings.TrimSpace(f.resolutionHeight.Text())
		}
		h.ColorDepth = []int{32, 24, 16}[f.depthR.Selected()]
		h.Audio = f.audio.Checked()
		h.Effects = ds.Effects{Wallpaper: f.effects[0].Checked(), FontSmoothing: f.effects[1].Checked(), Composition: f.effects[2].Checked(), WindowDrag: f.effects[3].Checked(), Animations: f.effects[4].Checked(), Themes: f.effects[5].Checked(), CursorShadow: f.effects[6].Checked()}
		h.EffectsSet = h.Effects != ds.DefaultEffects()
		h.Console = f.console.Checked()
		h.LegacyTLS = f.legacy.Checked()
		h.StandardSecurity = f.standard.Checked()
	}
	return nil
}
