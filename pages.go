package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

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
func (a *workspace) hostForm(idx int, p Profile) {
	title := a.tr("新增主机")
	if idx >= 0 {
		title = a.tr("编辑主机")
	}
	const (
		fieldGap       = 12
		endpointWidth  = 152
		keyActionWidth = 112
	)
	fieldRow := func(left, right *ui.Element, width float32) *ui.Element {
		return ui.Row(left.Grow(1), right.Width(width)).AlignItems(ui.End).Gap(fieldGap).FillWidth()
	}
	name := ui.TextInput(p.Name).FloatingLabel(a.tr("名称")).Placeholder(a.tr("例如：开发服务器"))
	proto := ui.Select(a.trOptions(protocols), slices.Index(protocols, p.Protocol)).FloatingLabel(a.tr("协议"))
	address := ui.TextInput(p.Address)
	port := ui.TextInput(strconv.Itoa(p.Port)).FloatingLabel(a.tr("端口"))
	user := ui.TextInput(p.User).FloatingLabel(a.tr("用户名")).Placeholder(a.tr("使用系统默认用户"))
	auth := ui.Select(a.trOptions(authLabels), max(0, slices.Index(authIDs, p.authMethod()))).FloatingLabel(a.tr("认证方式"))
	msg := ui.Text("").FontSize(13).TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	showStatus := func(text string) { msg.SetText(a.tr(text)).Hidden(text == "") }
	var fillKeys func(string)
	key := ui.TextInput(p.Key).FloatingLabel(a.tr("私钥文件"))
	keyPath := fieldRow(key, ui.Button(a.tr("浏览…"), func() {
		home, _ := os.UserHomeDir()
		a.chooseFile(a.tr("选择身份文件"), a.tr("选择"), home, func(path string) {
			key.SetText(path)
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
	var choiceID []string
	var keyChoice *ui.Element
	keySlot := ui.Box().FillWidth()
	fillKeys = func(id string) {
		labels := []string{a.tr("自动尝试密钥链和默认身份文件"), a.tr("指定身份文件…")}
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
	groupField, groupName := a.hostGroupPicker(a.tr("分组"), p.Group)
	jump := ui.TextInput(p.Jump).FloatingLabel(a.tr("手动指定跳板（OpenSSH别名）")).Placeholder(a.tr("主机名或OpenSSH别名"))
	alive := ui.TextInput("").FloatingLabel(a.tr("保活间隔（秒）")).Placeholder(a.tr("0表示关闭"))
	if idx >= 0 || p.KeepAlive != 0 {
		alive.SetText(strconv.Itoa(p.KeepAlive))
	}
	extra := a.newHostFormOptions(p, a.cfg.Hosts)
	routing := ui.Row(jump.Grow(1), alive.Grow(1))
	more := ui.Column(extra.authAdvanced, routing, forward).Hidden(true)
	disclosure := ui.Switch(a.tr("高级设置"), false)
	disclosure.OnToggle(func(on bool) { more.Hidden(!on) })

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
	credentialLabels := []string{a.tr("此主机的密码")}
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
	updateSecrets := func() {
		number, _ := strconv.Atoi(port.Text())
		same := sameAccount(p, Profile{Protocol: protocols[proto.Selected()], Address: strings.TrimSpace(address.Text()), Port: number, User: strings.TrimSpace(user.Text())})
		own := same && !usingShared && p.Credential == "" && p.Secret != "" && sharedAllowed(p.Protocol, authIDs[auth.Selected()])
		hasOTP := same && sshAuthProtocol(p.Protocol) && authIDs[auth.Selected()] != "openssh" && p.OTPRef != ""
		var passwordRef, otpRef string
		if own && !extra.forgetPass.Checked() {
			passwordRef = "password-" + p.Secret
		}
		if hasOTP && !extra.forgetOTP.Checked() {
			otpRef = "otp-" + p.OTPRef
		}
		extra.pass.savedRef(passwordRef, a.tr("留空时在连接时询问"))
		extra.seed.savedRef(otpRef, a.tr("Base32种子或otpauth:// 地址"))
		extra.forgetPass.Hidden(!own)
		extra.forgetOTP.Hidden(!hasOTP)
	}
	for _, field := range []*ui.Element{address, port, user} {
		field.OnChange(func(string) { updateSecrets() })
	}
	extra.forgetPass.OnToggle(func(bool) { updateSecrets() })
	extra.forgetOTP.OnToggle(func(bool) { updateSecrets() })
	update := func(k string) {
		ssh := sshAuthProtocol(k)
		if k == "FTP" {
			user.Placeholder(a.tr("留空使用匿名登录"))
		} else {
			user.Placeholder(a.tr("使用系统默认用户"))
		}
		routing.Hidden(!ssh)
		serial.Hidden(k != "串口")
		port.Hidden(k == "串口")
		credentials.Hidden(k == "串口")
		auth.Hidden(!ssh)
		method := authIDs[auth.Selected()]
		extra.update(k, method)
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
		disclosure.Hidden(!ssh)
		more.Hidden(!ssh || !disclosure.Checked())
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
	proto.OnSelect(func(i int) { k := protocols[i]; port.SetText(strconv.Itoa(ports[k])); update(k) })
	collect := func() Profile {
		h := Profile{Name: strings.TrimSpace(name.Text()), Protocol: protocols[proto.Selected()], Address: strings.TrimSpace(address.Text())}
		h.Tags = p.Tags
		if h.Protocol == "串口" {
			h.Baud, _ = strconv.Atoi(baud.Text())
			h.DataBits = bits[data.Selected()]
			h.StopBits = stops[stop.Selected()]
			h.Parity = parity[par.Selected()]
			h.Flow = flow[flo.Selected()]
		} else {
			h.Port, _ = strconv.Atoi(port.Text())
			h.User = strings.TrimSpace(user.Text())
			if sshAuthProtocol(h.Protocol) {
				h.Auth = authIDs[auth.Selected()]
				h.Jump = strings.TrimSpace(jump.Text())
				if value := strings.TrimSpace(alive.Text()); value != "" {
					n, err := strconv.Atoi(value)
					if err != nil {
						n = -1
					}
					h.KeepAlive = n
				}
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
		extra.collect(&h)
		if sharedAllowed(h.Protocol, h.Auth) {
			h.Credential = credentialIDs[shared.Selected()]
		}
		if h.Name == "" {
			h.Name = h.Address
		}
		if h.Protocol == "SSH" {
			h.ForwardAgent = forward.Checked()
		}
		return h
	}
	saving := false
	saveOnly := ui.Button(a.tr("保存"), nil)
	saveConnect := ui.PrimaryButton(a.tr("保存并连接"), nil)
	save := func(connect bool) {
		editIndex := -1
		if idx >= 0 {
			editIndex = slices.Index(a.cfg.Hosts, p)
			if editIndex < 0 {
				showStatus(a.tr("此主机配置已变更，请重新选择。"))
				return
			}
		}
		h := collect()
		group, err := groupName()
		if err != nil {
			showStatus(err.Error())
			return
		}
		h.Group = group.path
		if h.Auth == "key" && keyChoice.Selected() == 1 && h.Key == "" {
			showStatus(a.tr("请选择私钥文件"))
			return
		}
		if err := h.validate(); err != nil {
			showStatus(err.Error())
			return
		}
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
		forgetPass, forgetOTP := !passwordOK || h.Credential != "" || extra.forgetPass.Checked(), !otpOK || extra.forgetOTP.Checked()
		if saving {
			return
		}
		saving = true
		showStatus("")
		saveOnly.Busy(!connect).Disabled(true)
		saveConnect.Busy(connect).Disabled(true)
		go func() {
			err := saveHostSecrets(p, &h, password, seed, forgetPass, forgetOTP)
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
				newFileKey := h.Key != "" && !slices.Contains(a.cfg.KeyFiles, h.Key)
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
						}
					}
					s.rememberKeyFile(h.Key)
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
				if connect {
					a.connect(h)
				}
			})
		}()

	}
	test := ui.Button(a.tr("测试连接"), nil)
	test.OnClick(func() {
		h := collect()
		if err := h.validate(); err != nil {
			showStatus(err.Error())
			return
		}
		if p.Credential == "" && h.Credential == "" && sameAccount(p, h) && !extra.forgetPass.Checked() {
			h.Secret = p.Secret
		}
		if h.Credential == "" {
			h.trialPassword = extra.pass.replacement()
		}
		showStatus("")
		test.Busy(true).Disabled(true)
		language := a.cfg.language()
		go func() {
			result := testConnection(a.ctx, h, language)
			a.post(func() { test.Busy(false).Disabled(false); showStatus(result) })
		}()
	})
	remove := ui.Button(a.tr("删除"), func() { a.confirmDeleteHost(p, a.doc.CloseDialog) }).Hidden(idx < 0)
	footer := ui.Row(test, remove, ui.Box().Grow(1),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), saveOnly.OnClick(func() { save(false) }),
		saveConnect.OnClick(func() { save(true) })).Gap(8).FillWidth()

	fields := ui.Column(
		fieldRow(name, proto, endpointWidth),
		groupField,
		fieldRow(address, port, endpointWidth),
		credentials, shared, keyFields, extra.password, serial,
		extra.general, extra.route, disclosure, more, extra.desktop,
	).Gap(fieldGap).FillWidth().Padding(1, 10, 12, 0)
	body := ui.Column(ui.ScrollView(fields).Grow(1).FillWidth(), msg, footer).
		Grow(1).FillWidth().Gap(10)
	form = ui.Dialog(title, body).Width(672).Height(614).Radius(12)
	a.showDialog(form, nil)
}
