package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
)

func page(title string, items ...*ui.Element) *ui.Element {
	content := ui.Column(append([]*ui.Element{ui.Text(title).FontSize(23).Bold()}, items...)...).Padding(24).Gap(16).MaxWidth(740)
	return ui.ScrollView(ui.Column(content.Width(740)).AlignItems(ui.Start).Gap(0)).Fill()
}
func (a *workspace) editHost(i int) {
	if a.hostBusy(a.cfg.Hosts[i].Name) {
		a.notice("请先断开主机连接")
		return
	}
	a.hostForm(i, a.cfg.Hosts[i])
}
func (a *workspace) newHost(group string) {
	a.hostForm(-1, Profile{Protocol: "SSH", Port: 22, Auth: "auto", Group: group})
}
func (a *workspace) hostForm(idx int, p Profile, onSaved ...func(Profile)) {
	title := a.tr("新增主机")
	if idx >= 0 {
		title = a.tr("编辑主机")
	}
	channel := len(onSaved) != 0
	if channel {
		title = a.tr("自定义SSH通道")
	}
	const (
		fieldGap          = 12
		endpointWidth     = 152
		keyActionWidth    = 112
		advancedMaxHeight = 600
	)
	fieldRow := func(left, right *ui.Element, width float32) *ui.Element {
		return ui.Row(left.Grow(1), right.Width(width)).AlignItems(ui.End).Gap(fieldGap).FillWidth()
	}
	name := ui.TextInput(p.Name).FloatingLabel(a.tr("名称")).Placeholder(a.tr("例如：开发服务器"))
	proto := ui.Select(a.trOptions(protocols), slices.Index(protocols, p.Protocol)).FloatingLabel(a.tr("协议")).Disabled(channel)
	address := ui.TextInput(p.Address)
	port := ui.TextInput(strconv.Itoa(p.Port)).FloatingLabel(a.tr("端口"))
	addressRow := fieldRow(address, port, endpointWidth)
	user := ui.TextInput(p.User).FloatingLabel(a.tr("用户名")).Placeholder(a.tr("使用系统默认用户"))
	methods := authLabels
	if channel {
		methods = methods[:len(methods)-1]
	}
	auth := ui.Select(a.trOptions(methods), max(0, slices.Index(authIDs[:len(methods)], p.authMethod()))).FloatingLabel(a.tr("认证方式"))
	msg := ui.WrappedText("").FillWidth().FontSize(13).TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	showStatus := func(text string) { msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(text)).Hidden(text == "") }
	var fillKeys func(string)
	key := ui.TextInput(p.Key).FloatingLabel(a.tr("私钥文件"))
	keyPath := fieldRow(key, ui.Button(a.tr("浏览…"), func() {
		home, _ := os.UserHomeDir()
		a.chooseFile(a.tr("选择身份文件"), a.tr("选择"), home, func(path string) {
			key.SetText(path)
			if channel {
				return
			}
			s := a.cfg
			if !slices.Contains(s.KeyFiles, path) {
				s.rememberKeyFile(path)
				if err := saveSettings(s); err != nil {
					showStatus(err.Error())
					return
				}
				a.cfg = s
			}
			fillKeys(path)
			a.keysExpanded = true
			a.reloadControlKeys()
			a.refreshControlRows()
		})
	}).Height(42), keyActionWidth)
	var form *ui.Element
	adbTarget := ui.TextInput(p.Address).FloatingLabel(a.tr("ADB设备")).Placeholder(a.tr("序列号或主机:端口"))
	if p.Protocol != "ADB" {
		adbTarget.SetText("")
	}
	adbFound := ui.Box().FillWidth().Hidden(true)
	adbMirror := ui.Switch(a.tr("连接时打开屏幕镜像"), p.ADBMirror)
	detect := iconButton("search", a.tr("检测ADB设备"), nil)
	detect.OnClick(func() {
		showStatus("")
		detect.Busy(true).Disabled(true)
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
			defer cancel()
			devices, err := adbDevices(ctx)
			a.post(func() {
				if a.currentDialog() != form {
					return
				}
				detect.Busy(false).Disabled(false)
				adbFound.Hidden(len(devices) == 0)
				if err != nil {
					showStatus(err.Error())
					return
				}
				if len(devices) == 0 {
					showStatus("未发现已授权的ADB设备")
					return
				}
				if len(devices) == 1 && strings.TrimSpace(adbTarget.Text()) == "" {
					adbTarget.SetText(devices[0])
				}
				adbFound.Children(ui.Select(devices, slices.Index(devices, adbTarget.Text())).
					FloatingLabel(a.tr("已发现的设备")).FillWidth().OnSelect(func(i int) { adbTarget.SetText(devices[i]) }))
			})
		}()
	})
	adbFields := ui.Column(ui.InputGroup(adbTarget, nil, detect).FillWidth(), adbFound, adbMirror).FillWidth()
	var choiceID []string
	var keyChoice *ui.Element
	keySlot := ui.Box().FillWidth()
	fillKeys = func(id string) {
		labels := []string{a.tr("自动尝试已保存密钥和默认身份文件"), a.tr("指定身份文件…")}
		choiceID = []string{"", "file"}
		ks, err := identities()
		if err != nil {
			showStatus(err.Error())
		}
		for _, k := range ks {
			labels = append(labels, k.Name)
			choiceID = append(choiceID, k.ID)
		}
		for _, path := range a.cfg.KeyFiles {
			labels = append(labels, filepath.Base(path)+" · "+path)
			choiceID = append(choiceID, path)
		}
		i := slices.Index(choiceID, id)
		if i < 0 {
			labels = append(labels, a.tr("已失效的密钥"))
			choiceID = append(choiceID, id)
			i = len(labels) - 1
		}
		keyChoice = ui.Select(labels, i).FloatingLabel(a.tr("SSH私钥"))
		keyChoice.OnSelect(func(i int) { keyPath.Hidden(i != 1) })
		keyPath.Hidden(i != 1)
		keySlot.Children(keyChoice.FillWidth())
	}
	start := p.Identity
	if p.Key != "" {
		start = p.Key
		if !slices.Contains(a.cfg.KeyFiles, p.Key) {
			start = "file"
		}
	}
	fillKeys(start)
	forward := ui.Switch(a.tr("转发系统SSH Agent"), p.ForwardAgent)
	keyPicker := fieldRow(keySlot, ui.Button(a.tr("添加密钥…"), func() {
		a.keyForm(func(k Identity) { fillKeys(k.ID) })
	}).Height(42), keyActionWidth)
	keyFields := ui.Column(keyPicker, keyPath).Gap(10)
	groupField, groupName := a.hostGroupPicker(a.tr("目录"), p.Group)
	groupField.Hidden(channel)
	extra := a.newHostFormOptions(p, a.cfg.Hosts)
	extra.editTunnel = func() {
		tunnel := extra.tunnel.profile()
		if tunnel.Port == 0 {
			tunnel.Port, tunnel.Auth = 22, "auto"
		}
		tunnel.trialPassword = extra.tunnelPassword
		a.hostForm(-1, tunnel, func(h Profile) {
			extra.tunnel = tunnelFromProfile(h)
			extra.tunnelPassword = h.trialPassword
			extra.setJumps(a, p.Name, "", a.cfg.Hosts, true)
		})
	}
	more := ui.Column(extra.route, extra.general, extra.authAdvanced, forward, extra.keepAliveRow, extra.desktop).FillWidth().Hidden(true)
	disclosure := ui.Switch(a.tr("高级设置"), false)
	setAdvanced := func(on bool) {
		more.Hidden(!on)
		if form != nil {
			var maxHeight float32
			if on {
				maxHeight = advancedMaxHeight
			}
			form.MaxHeight(maxHeight)
		}
	}
	disclosure.OnToggle(setAdvanced)

	baud := ui.TextInput(strconv.Itoa(p.Baud)).FloatingLabel(a.tr("波特率"))
	if p.Baud == 0 {
		baud.SetText("115200")
	}
	choice := func(opts []string, s, def string) *ui.Element {
		if s == "" {
			s = def
		}
		return ui.Select(opts, max(0, slices.Index(opts, s)))
	}
	bits := []string{"5", "6", "7", "8"}
	stops := []string{"1", "2"}
	parity := []string{"n", "e", "o"}
	flow := []string{"n", "h", "x"}
	data := choice(bits, p.DataBits, "8").FloatingLabel(a.tr("数据位"))
	stop := choice(stops, p.StopBits, "1").FloatingLabel(a.tr("停止位"))
	par := choice(parity, p.Parity, "n").FloatingLabel(a.tr("校验（无 / 偶 / 奇）"))
	flo := choice(flow, p.Flow, "n").FloatingLabel(a.tr("流控（无 / 硬件 / 软件）"))
	choices := slices.Clone(a.cfg.Credentials)
	credentialIDs := []string{""}
	credentialLabels := []string{a.tr("密码")}
	for _, c := range choices {
		credentialIDs = append(credentialIDs, c.ID)
		credentialLabels = append(credentialLabels, c.Name)
	}
	shared := ui.Select(credentialLabels, max(0, slices.Index(credentialIDs, p.Credential))).FloatingLabel(a.tr("登录凭证"))
	credentials := ui.Row(user.Grow(1), auth.Grow(1)).Gap(fieldGap)
	serial := ui.Column(baud.FillWidth(), ui.Row(data.Grow(1), stop.Grow(1)), ui.Row(par.Grow(1), flo.Grow(1)))
	manualUser := p.User
	usingShared := false
	extra.pass.bindKeyring(a, showStatus)
	extra.seed.bindKeyring(a, showStatus)
	var tunnelForgetPass *ui.Element
	if channel {
		tunnelForgetPass = ui.Switch(a.tr("移除已保存密码"), false)
		extra.password = ui.Column(extra.password, tunnelForgetPass)
	}
	forgetTunnelPassword := func() bool {
		return tunnelForgetPass != nil && tunnelForgetPass.Checked()
	}
	updateSecrets := func() {
		number, _ := strconv.Atoi(port.Text())
		same := sameAccount(p, Profile{Protocol: protocols[proto.Selected()], Address: strings.TrimSpace(address.Text()), Port: number, User: strings.TrimSpace(user.Text())})
		own := same && !usingShared && p.Credential == "" && p.Secret != "" && sharedAllowed(p.Protocol, authIDs[auth.Selected()])
		hasOTP := same && sshAuthProtocol(p.Protocol) && authIDs[auth.Selected()] != "openssh" && p.OTPRef != ""
		var passwordRef, otpRef string
		if own && !forgetTunnelPassword() {
			passwordRef = "password-" + p.Secret
		}
		if hasOTP && !extra.forgetOTP.Checked() {
			otpRef = "otp-" + p.OTPRef
		}
		extra.pass.savedRef(passwordRef, a.tr("留空时在连接时询问"))
		extra.seed.savedRef(otpRef, a.tr("Base32种子或otpauth:// 地址"))
		if tunnelForgetPass != nil {
			tunnelForgetPass.Hidden(!own)
		}
		extra.forgetOTP.Hidden(!hasOTP)
	}
	for _, field := range []*ui.Element{address, port, user} {
		field.OnChange(func(string) { updateSecrets() })
	}
	if tunnelForgetPass != nil {
		tunnelForgetPass.OnToggle(func(bool) { updateSecrets() })
	}
	extra.forgetOTP.OnToggle(func(bool) { updateSecrets() })
	update := func(k string) {
		ssh := sshAuthProtocol(k)
		adb := k == "ADB"
		if k == "FTP" {
			user.Placeholder(a.tr("留空使用匿名登录"))
		} else {
			user.Placeholder(a.tr("使用系统默认用户"))
		}
		serial.Hidden(k != "串口")
		port.Hidden(k == "串口")
		addressRow.Hidden(adb)
		adbFields.Hidden(!adb)
		credentials.Hidden(k == "串口" || adb)
		auth.Hidden(!ssh)
		method := authIDs[auth.Selected()]
		extra.update(k, method)
		if k == "Mosh" {
			extra.proxy.Tooltip(a.tr("代理和SSH通道用于SSH握手，Mosh的UDP流量直接连接远端"))
		} else {
			extra.proxy.Tooltip("")
		}
		allowed := sharedAllowed(k, method)
		shared.Hidden(!allowed || len(credentialIDs) < 2)
		selected := allowed && shared.Selected() > 0
		if selected {
			if !usingShared {
				manualUser = user.Text()
			}
			user.SetText(choices[shared.Selected()-1].User)
			extra.password.Hidden(true)
		} else if usingShared {
			user.SetText(manualUser)
		}
		usingShared = selected
		updateSecrets()
		user.Disabled(selected)
		disclosure.Hidden(adb || channel)
		setAdvanced(!adb && !channel && disclosure.Checked())
		keyFields.Hidden(!ssh || method != "key")
		forward.Hidden(k != "SSH")
		address.FloatingLabel(a.tr("主机地址")).Placeholder(a.tr("主机名或IP地址"))
		if k == "串口" {
			address.FloatingLabel(a.tr("串口设备"))
			switch runtime.GOOS {
			case "windows":
				address.Placeholder("COM3")
			case "darwin":
				address.Placeholder("/dev/cu.usbserial-…")
			default:
				address.Placeholder("/dev/ttyUSB0")
			}
		}
	}
	shared.OnSelect(func(int) { update(protocols[proto.Selected()]) })
	auth.OnSelect(func(int) { update(protocols[proto.Selected()]) })
	update(p.Protocol)
	if channel {
		extra.pass.SetText(p.trialPassword)
	}
	proto.OnSelect(func(i int) { k := protocols[i]; port.SetText(strconv.Itoa(ports[k])); update(k) })
	collect := func() (Profile, error) {
		h := Profile{Name: strings.TrimSpace(name.Text()), Protocol: protocols[proto.Selected()], Address: strings.TrimSpace(address.Text())}
		h.Tags = p.Tags
		if h.Protocol == "串口" {
			h.Baud, _ = strconv.Atoi(baud.Text())
			h.DataBits = bits[data.Selected()]
			h.StopBits = stops[stop.Selected()]
			h.Parity = parity[par.Selected()]
			h.Flow = flow[flo.Selected()]
		} else if h.Protocol == "ADB" {
			h.Address = strings.TrimSpace(adbTarget.Text())
			h.ADBMirror = adbMirror.Checked()
		} else {
			h.Port, _ = strconv.Atoi(port.Text())
			h.User = strings.TrimSpace(user.Text())
			if sshAuthProtocol(h.Protocol) {
				h.Auth = authIDs[auth.Selected()]
				if h.Auth == "key" {
					switch id := choiceID[keyChoice.Selected()]; id {
					case "file":
						h.Key = strings.TrimSpace(key.Text())
					default:
						if filepath.IsAbs(id) {
							h.Key = id
						} else {
							h.Identity = id
						}
					}
				} else {
					h.ForwardAgent = forward.Checked()
				}

			}
		}
		if !channel {
			if err := extra.collect(&h); err != nil {
				return h, err
			}
		}
		if sharedAllowed(h.Protocol, h.Auth) {
			h.Credential = credentialIDs[shared.Selected()]
		}
		if h.Name == "" {
			h.Name = h.Address
		}
		if h.Protocol == "SSH" {
			h.ForwardAgent = forward.Checked()
		}
		return h, nil
	}
	saving := false
	saveOnly := ui.Button(a.tr("保存"), nil)
	saveConnect := ui.PrimaryButton(a.tr("保存并连接"), nil).Hidden(channel)
	save := func(connect bool) {
		editIndex := -1
		if idx >= 0 {
			editIndex = slices.Index(a.cfg.Hosts, p)
			if editIndex < 0 {
				showStatus(a.tr("此主机配置已变更，请重新选择。"))
				return
			}
		}
		h, err := collect()
		if err != nil {
			showStatus(err.Error())
			return
		}
		if h.Auth == "key" && keyChoice.Selected() == 1 && h.Key == "" {
			showStatus(a.tr("请选择私钥文件"))
			return
		}
		if err := h.validate(); err != nil {
			showStatus(err.Error())
			return
		}
		if channel {
			if sharedAllowed(h.Protocol, h.Auth) && h.Credential == "" {
				h.trialPassword = extra.pass.replacement()
				if !forgetTunnelPassword() && sameAccount(p, h) {
					h.Secret = p.Secret
				}
			}
			a.doc.CloseDialog()
			onSaved[0](h)
			return
		}
		group, err := groupName()
		if err != nil {
			showStatus(err.Error())
			return
		}
		h.Group = group.path
		for i, other := range a.cfg.Hosts {
			if i != editIndex && other.Name == h.Name {
				showStatus(a.tr("已存在同名连接"))
				return
			}
		}
		if h.JumpHost != "" {
			if h.JumpHost == h.Name {
				showStatus(a.tr("不能选择自己作为跳板"))
				return
			}
			if _, err := hostRoute(h); err != nil {
				showStatus(err.Error())
				return
			}
		}
		passwordOK := sharedAllowed(h.Protocol, h.Auth)
		password, seed := "", ""
		if passwordOK {
			if h.Credential == "" {
				password = extra.pass.replacement()
			}
		}
		otpOK := h.Auth != "" && h.Auth != "openssh"
		if otpOK {
			seed = extra.seed.replacement()
		}
		forgetPass, forgetOTP := !passwordOK || h.Credential != "", !otpOK || extra.forgetOTP.Checked()
		if saving {
			return
		}
		saving = true
		showStatus("")
		saveOnly.Busy(!connect).Disabled(true)
		saveConnect.Busy(connect).Disabled(true)
		tunnelPassword := extra.tunnelPassword
		go func() {
			err := saveHostSecrets(p, &h, password, seed, forgetPass, forgetOTP)
			if err == nil && h.Tunnel.Address != "" && tunnelPassword != "" {
				hop := h.Tunnel.profile()
				err = saveHostSecrets(Profile{}, &hop, tunnelPassword, "", false, false)
				h.Tunnel.Secret = hop.Secret
			}
			a.post(func() {
				saving = false
				saveOnly.Busy(false).Disabled(false)
				saveConnect.Busy(false).Disabled(false)
				if err != nil || a.currentDialog() != form {
					go releaseHostSecrets(h, p)
					if err != nil {
						showStatus(err.Error())
					}
					return
				}
				newFileKey := h.Key != "" && !slices.Contains(a.cfg.KeyFiles, h.Key) ||
					h.Tunnel.Key != "" && !slices.Contains(a.cfg.KeyFiles, h.Tunnel.Key)
				s, err := updateHosts(func(s *Settings) error {
					if idx >= 0 && a.hostBusy(p.Name) {
						return errors.New("请先断开主机连接")
					}
					edit := -1
					if idx >= 0 {
						edit = slices.Index(s.Hosts, p)
						if edit < 0 {
							return errors.New("此主机配置已变更，请重新选择。")
						}
					}
					if other := s.hostIndex(h.Name); other >= 0 && other != edit {
						return errors.New("已存在同名连接")
					}
					if err := group.apply(s); err != nil {
						return err
					}
					if edit < 0 {
						s.Hosts = append(s.Hosts, h)
					} else {
						s.Hosts[edit] = h
						if p.Name != h.Name {
							for i := range s.Hosts {
								if s.Hosts[i].JumpHost == p.Name {
									s.Hosts[i].JumpHost = h.Name
								}
							}
							for i := range s.SyncServices {
								if target := &s.SyncServices[i]; target.isFileServer() && target.Server.Name == p.Name {
									target.Server.Name = h.Name
								}
							}
						}
					}
					s.rememberKeyFile(h.Key)
					s.rememberKeyFile(h.Tunnel.Key)
					return nil
				})
				if err != nil {
					go releaseHostSecrets(h, p)
					showStatus(err.Error())
					return
				}
				a.cfg = s
				a.revealHostGroup(h.Group)
				if idx >= 0 && a.copiedHostName == p.Name {
					a.copiedHostName = h.Name
				}
				a.refreshHostLogins()
				if newFileKey && a.keysExpanded {
					a.reloadControlKeys()
				}
				go releaseHostSecrets(p, h)
				extra.pass.SetText("")
				extra.seed.SetText("")
				a.doc.CloseDialog()
				a.refreshControlRows()
				if idx >= 0 && h.Name != p.Name {
					a.refreshBackupPage()
				}
				if connect {
					a.connect(h)
				}
			})
		}()

	}
	test := ui.Button(a.tr("测试连接"), nil)
	test.OnClick(func() {
		h, err := collect()
		if err != nil {
			showStatus(err.Error())
			return
		}
		if err := h.validate(); err != nil {
			showStatus(err.Error())
			return
		}
		if p.Credential == "" && h.Credential == "" && sameAccount(p, h) && !forgetTunnelPassword() {
			h.Secret = p.Secret
		}
		if h.Credential == "" {
			h.trialPassword = extra.pass.replacement()
		}
		h.trialTunnelPassword = extra.tunnelPassword
		showStatus("")
		test.Busy(true).Disabled(true)
		language := a.cfg.language()
		go func() {
			result, err := testConnection(a.ctx, h, language)
			a.post(func() {
				test.Busy(false).Disabled(false)
				if a.currentDialog() != form {
					return
				}
				if err != nil {
					showStatus(err.Error())
					return
				}
				msg.TextColor(a.cfg.colorTheme().Text).SetText(result).Hidden(false)
			})
		}()
	})
	remove := ui.Button(a.tr("删除"), func() { a.confirmDeleteHost(p, a.doc.CloseDialog) }).Hidden(idx < 0)
	footer := ui.Row(test, remove, ui.Box().Grow(1),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), saveOnly.OnClick(func() { save(false) }),
		saveConnect.OnClick(func() { save(true) })).Gap(8).FillWidth()

	fields := ui.Column(
		fieldRow(name, proto, endpointWidth).Hidden(channel),
		groupField,
		addressRow, adbFields,
		credentials, shared, keyFields, extra.password, serial,
		disclosure, more,
	).Gap(fieldGap).FillWidth().Padding(1, 10, 0, 0)
	actions := ui.Column(msg, footer).Gap(10).Grow(1)
	form = ui.Dialog(title, fields, actions).Width(780).Radius(12)
	a.showDialog(form, nil)
}
