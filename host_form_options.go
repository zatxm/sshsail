package main

import (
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
	transfer                                                 *ui.Element
	general, route, authAdvanced, desktop, password          *ui.Element
	pass, seed                                               *secretEditor
	forgetPass, forgetOTP                                    *ui.Element
	encoding                                                 *ui.Element
	proxy, proxyAddr, jump                                   *ui.Element
	algorithm, custom, login, otpBox, x11, only, interactive *ui.Element
	clipboard, console, legacy, standard, audio, chromeless  *ui.Element
	depthV, depthR, pixel, vncFields, consoleFields          *ui.Element
	effects                                                  []*ui.Element
	hops                                                     []string
}

var pixelEncodings = []string{"", "zrle", "hextile", "raw"}
var algorithmModes = []string{"默认", "兼容", "自定义"}
var proxyModes = []string{"直连", "SOCKS5", "HTTP CONNECT"}

func selector(options []string, value string) *ui.Element {
	return ui.Select(options, max(0, slices.Index(options, value)))
}

func (a *workspace) newHostFormOptions(p Profile, hosts []Profile) *hostFormOptions {
	f := &hostFormOptions{}
	f.encoding = selector(charset.Encodings, p.Encoding)
	f.encoding.FloatingLabel(a.tr("字符编码")).Grow(1)
	f.transfer = ui.Select([]string{a.tr("自动（SFTP / SCP）"), "SFTP", "SCP"}, max(0, slices.Index([]string{"", "sftp", "scp"}, p.Transfer)))
	f.transfer.FloatingLabel(a.tr("文件传输")).Grow(1)
	f.general = ui.Row(f.encoding, f.transfer).Gap(12)
	f.proxy = ui.Select(a.trOptions(proxyModes), max(0, slices.Index(proxyModes, p.ProxyType)))
	f.proxyAddr = ui.TextInput(p.ProxyAddress).FloatingLabel(a.tr("主机:端口"))
	f.proxyAddr.Hidden(f.proxy.Selected() == 0)
	f.proxy.OnSelect(func(i int) { f.proxyAddr.Hidden(i == 0) })
	f.hops = []string{""}
	labels := []string{a.tr("直连")}
	for _, h := range hosts {
		if h.Protocol == "SSH" && h.Name != p.Name {
			f.hops = append(f.hops, h.Name)
			labels = append(labels, h.Name+" · "+h.Address)
		}
	}
	if p.JumpHost != "" && !slices.Contains(f.hops, p.JumpHost) {
		f.hops = append(f.hops, p.JumpHost)
		labels = append(labels, p.JumpHost)
	}
	f.jump = ui.Select(labels, max(0, slices.Index(f.hops, p.JumpHost)))
	f.jump.FloatingLabel(a.tr("SSH跳板主机")).Grow(1)
	f.route = ui.Column(ui.Row(f.proxy.FloatingLabel(a.tr("出站代理")).Grow(1), f.jump).Gap(12), f.proxyAddr.FillWidth()).Gap(10)
	f.pass = a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("密码")), "显示密码", "隐藏密码")
	f.forgetPass = ui.Switch(a.tr("移除已保存密码"), false)
	f.password = ui.Column(f.pass.row, f.forgetPass)
	f.seed = a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("一次性验证码（TOTP / HOTP）")), "显示验证码种子", "隐藏验证码种子")
	f.forgetOTP = ui.Switch(a.tr("移除已保存验证码"), false)
	f.otpBox = ui.Column(f.seed.row, f.forgetOTP)
	otpNote := ui.Text("").Muted()
	applySeeds := func(seeds []otp.Secret, err error) {
		if err != nil {
			otpNote.SetText(a.tr(err.Error()))
			return
		}
		if len(seeds) == 0 {
			return
		}
		choose := func(index int) {
			f.seed.SetText(seeds[index].String())
			otpNote.SetText(a.tr("已读取验证码，保存主机后生效"))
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
	readCode := ui.Button(a.tr("读取二维码"), nil)
	f.otpBox.Append(ui.Row(readCode.OnClick(func() {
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
	}), ui.Button(a.tr("粘贴验证码种子"), func() {
		value := strings.TrimSpace(a.w.Clipboard())
		if !strings.HasPrefix(strings.ToLower(value), "otpauth") {
			seed, err := otp.Parse(value)
			applySeeds([]otp.Secret{seed}, err)
		} else {
			applySeeds(otp.FromQRText(value))
		}
	})), otpNote)
	f.algorithm = ui.Select(a.trOptions(algorithmModes), max(0, slices.Index(algorithmModes, p.AlgorithmMode)))
	f.custom = ui.TextInput(p.Algorithms).Placeholder(a.tr("例如curve25519-sha256,aes256-gcm@openssh.com"))
	customField := f.custom.FloatingLabel(a.tr("自定义算法")).FillWidth().Hidden(f.algorithm.Selected() != 2)
	f.algorithm.OnSelect(func(i int) { customField.Hidden(i != 2) })
	f.login = ui.TextInput(p.LoginCommand)
	f.login.FloatingLabel(a.tr("登录后命令")).FillWidth()
	f.x11 = ui.Switch(a.tr("转发X11"), p.X11)
	f.only = ui.Switch(a.tr("仅使用指定身份"), p.IdentitiesOnly)
	f.interactive = ui.Switch(a.tr("仅交互式登录"), p.InteractiveOnly)
	f.authAdvanced = ui.Column(f.algorithm.FloatingLabel(a.tr("SSH算法")).FillWidth(), customField, f.login, f.otpBox, f.x11, f.only, f.interactive)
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
	f.consoleFields = ui.Column(f.depthR.FloatingLabel(a.tr("色深")).FillWidth(), f.console, f.audio, f.legacy, f.standard)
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
	f.consoleFields.Append(toggle, visual)
	return f
}
func (f *hostFormOptions) update(proto, auth string) {
	ssh := sshAuthProtocol(proto)
	native := ssh && auth != "openssh"
	desk := proto == "RDP" || proto == "VNC"
	f.password.Hidden(!(native && (auth == "auto" || auth == "password") || desk || proto == "FTP"))
	f.transfer.Hidden(proto != "SSH" || !native)
	f.encoding.Hidden(desk || proto == "Mosh" || proto == "SFTP" || proto == "FTP")
	f.general.Hidden(desk || proto == "Mosh" || proto == "SFTP" || proto == "FTP")
	f.route.Hidden(proto == "串口" || ssh && !native)
	f.jump.Hidden(!native && !desk)
	f.authAdvanced.Hidden(!native)
	f.login.Hidden(proto != "SSH")
	f.x11.Hidden(proto != "SSH")
	f.only.Hidden(auth != "auto")
	f.interactive.Hidden(proto != "SSH")
	f.desktop.Hidden(!desk)
	f.consoleFields.Hidden(proto != "RDP")
	f.vncFields.Hidden(proto != "VNC")
}
func (f *hostFormOptions) collect(h *Profile) {
	proto := h.Protocol
	if proto == "SSH" && h.Auth != "openssh" {
		h.Transfer = []string{"", "sftp", "scp"}[f.transfer.Selected()]
	}
	if !slices.Contains([]string{"VNC", "RDP", "Mosh", "SFTP", "FTP"}, proto) {
		h.Encoding = charset.Encodings[f.encoding.Selected()]
	}
	if proto != "串口" && h.authMethod() != "openssh" || proto == "VNC" || proto == "RDP" || proto == "Telnet" || proto == "FTP" {
		if i := f.proxy.Selected(); i > 0 {
			h.ProxyType = proxyModes[i]
			h.ProxyAddress = strings.TrimSpace(f.proxyAddr.Text())
		}
		if proto != "Telnet" && proto != "FTP" {
			h.JumpHost = f.hops[f.jump.Selected()]
		}
	}
	if sshAuthProtocol(proto) && h.Auth != "openssh" {
		h.AlgorithmMode = algorithmModes[f.algorithm.Selected()]
		if h.AlgorithmMode == "自定义" {
			h.Algorithms = strings.TrimSpace(f.custom.Text())
		}
		if proto == "SSH" {
			h.LoginCommand = f.login.Text()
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
		h.ColorDepth = []int{32, 24, 16}[f.depthR.Selected()]
		h.Audio = f.audio.Checked()
		h.Effects = ds.Effects{Wallpaper: f.effects[0].Checked(), FontSmoothing: f.effects[1].Checked(), Composition: f.effects[2].Checked(), WindowDrag: f.effects[3].Checked(), Animations: f.effects[4].Checked(), Themes: f.effects[5].Checked(), CursorShadow: f.effects[6].Checked()}
		h.EffectsSet = h.Effects != ds.DefaultEffects()
		h.Console = f.console.Checked()
		h.LegacyTLS = f.legacy.Checked()
		h.StandardSecurity = f.standard.Checked()
	}
}
