package app

import (
	"crypto/rand"
	"errors"
	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26/ui"
	"slices"
	"strings"
)

type sharedCredential struct{ ID, Name, User, Secret string }

func (s Settings) credentialProfile(p Profile) (Profile, error) {
	if p.Credential == "" {
		return p, nil
	}
	i := slices.IndexFunc(s.Credentials, func(c sharedCredential) bool { return c.ID == p.Credential })
	if i < 0 || !safeID(s.Credentials[i].Secret) {
		return p, errors.New("找不到共享凭据")
	}
	c := s.Credentials[i]
	p.User = c.User
	p.Secret = c.Secret
	return p, nil
}

// A reconnect or a new file channel may start from a tab opened before the
// saved login was forgotten. Only refresh credentials for the same endpoint.
func (s Settings) currentHostLogin(p Profile) Profile {
	for _, saved := range s.Hosts {
		if saved.Name != p.Name || saved.Address != p.Address || saved.Port != p.Port || saved.Protocol != p.Protocol {
			continue
		}
		if p.User == saved.User || p.Credential != "" && (p.User == "" || p.Credential == saved.Credential) {
			p.Credential, p.Secret, p.OTPRef = saved.Credential, saved.Secret, saved.OTPRef
			if p.Key == saved.Key {
				p.KeyPassRef = saved.KeyPassRef
			} else {
				p.KeyPassRef = ""
			}
			p.User = saved.User
		} else if p.Credential != "" {
			// A stale tab must not reuse a revoked login or another account's OTP.
			p.Credential, p.Secret, p.OTPRef = "", "", ""
			p.User = saved.User
		}
		break
	}
	return p
}

func loadCredentialProfile(p Profile, refresh bool) (Profile, error) {
	if p.Credential == "" && (!refresh || p.Secret == "" && p.OTPRef == "" && p.KeyPassRef == "") {
		return p, nil
	}
	s, e := loadSettings()
	if e != nil {
		return p, e
	}
	if refresh {
		p = s.currentHostLogin(p)
	}
	return s.credentialProfile(p)
}
func sharedAllowed(proto, method string) bool {
	return proto == "FTP" || proto == "RDP" || proto == "VNC" || sshAuthProtocol(proto) && (method == "auto" || method == "password")
}
func (a *workspace) sharedCredentials() *ui.Element {
	var shared, hosts []*ui.Element
	names := make(map[string]string, len(a.cfg.Credentials))
	for _, c := range a.cfg.Credentials {
		names[c.ID] = c.Name
		caption := ui.Column(ui.Text(c.Name).Bold().Clip().Tooltip(c.Name), ui.Text(c.User).FontSize(12).Muted().Clip().Tooltip(c.User)).Gap(4).Grow(1)
		shared = append(shared, ui.Row(caption, iconButton("edit", a.tr("编辑凭据"), func() { a.credentialForm(c) }), iconButton("trash", a.tr("删除凭据"), func() { a.removeCredential(c) })).Padding(6, 8).Gap(4))
	}
	canForget := false
	for _, p := range a.cfg.Hosts {
		canForget = canForget || p.Credential != "" || p.Secret != "" || p.OTPRef != "" ||
			p.Tunnel.Credential != "" || p.Tunnel.Secret != "" || p.KeyPassRef != "" || p.Tunnel.KeyPassRef != ""
		name, linked := names[p.Credential]
		if !linked || p.Credential == "" {
			continue
		}
		detail := p.Protocol + " · " + p.Address + " · " + name
		hosts = append(hosts, ui.Column(ui.Text(p.Name).Bold().Clip(), ui.Text(detail).FontSize(12).Muted().Clip()).Gap(4).FillWidth().Label(p.Name).OnClick(a.openHostOnDoubleClick(p, "credentials")))
	}
	grid := func(entries []*ui.Element, empty string) *ui.Element {
		if len(entries) == 0 {
			return ui.Text(a.tr(empty)).Muted()
		}
		return ui.Grid(2, entries...).Gap(10).FillWidth()
	}
	add := iconButton("plus", a.tr("新增凭据"), func() { a.credentialForm(sharedCredential{}) })
	forget := iconButton("forget-login", a.tr("忘记主机登录凭证"), a.forgetLogins).Disabled(!canForget)
	header := ui.Row(glyph("credential-card"), ui.Text(a.tr("共享登录凭证")).Bold().Grow(1), add, forget).Gap(8)
	box := ui.Box(grid(hosts, "暂无主机应用凭证记录")).Padding(12).Border(a.cfg.colorTheme().Border).Radius(8).FillWidth()
	return ui.Card(header, grid(shared, "暂无共享登录凭证"), box).Padding(14, 18).Gap(12).Radius(12).FillWidth()
}
func (a *workspace) refreshHostLogins() {
	if a.loginCard != nil {
		a.loginCard.Children(a.sharedCredentials())
	}
}

func (a *workspace) credentialForm(c sharedCredential) {
	name := ui.TextInput(c.Name).FloatingLabel(a.tr("名称"))
	user := ui.TextInput(c.User).FloatingLabel(a.tr("用户名"))
	pass := a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("密码")), "显示密码", "隐藏密码")
	if c.Secret != "" {
		pass.savedRef("password-"+c.Secret, "")
	}
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	pass.bindKeyring(a, func(text string) { msg.SetText(text) })
	save := func() {
		next := c
		next.Name = strings.TrimSpace(name.Text())
		next.User = strings.TrimSpace(user.Text())
		if next.Name == "" || next.User != "" && !userName.MatchString(next.User) || pass.Text() == "" && c.ID == "" {
			msg.SetText(a.tr("请检查凭据名称、用户名和密码"))
			return
		}
		cfg := a.cfg
		cfg.Credentials = slices.Clone(cfg.Credentials)
		if slices.ContainsFunc(cfg.Credentials, func(v sharedCredential) bool { return v.ID != c.ID && v.Name == next.Name }) {
			msg.SetText(a.tr("名称已存在"))
			return
		}
		if next.ID == "" {
			next.ID = rand.Text()
		}
		if value := pass.replacement(); value != "" {
			next.Secret = rand.Text()
			if e := credentials.Set("password-"+next.Secret, value); e != nil {
				msg.SetText(e.Error())
				return
			}
		}
		i := slices.IndexFunc(cfg.Credentials, func(v sharedCredential) bool { return v.ID == next.ID })
		if i < 0 {
			cfg.Credentials = append(cfg.Credentials, next)
		} else {
			cfg.Credentials[i] = next
		}
		if !a.savePreferences(cfg) {
			if next.Secret != c.Secret {
				credentials.Delete("password-" + next.Secret)
			}
			return
		}
		if c.Secret != "" && c.Secret != next.Secret {
			credentials.Delete("password-" + c.Secret)
		}
		a.doc.CloseDialog()
		a.securityPage()
	}
	a.showDialog(ui.Dialog(a.tr("共享登录凭证"), ui.Column(name, user, pass.row, msg).Gap(9), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(450), nil)
}

// Detach only hosts using this credential. Their separate OTP seeds and key
// identities remain usable, and other hosts may still own an older keyring ref.
func deleteSharedCredential(cfg Settings, c sharedCredential, remove func(string) error) (Settings, error) {
	i := slices.IndexFunc(cfg.Credentials, func(v sharedCredential) bool { return v.ID == c.ID })
	if i < 0 || cfg.Credentials[i] != c {
		return cfg, errors.New("凭证已变更，请重新选择")
	}
	next := cfg
	next.Hosts = slices.Clone(cfg.Hosts)
	next.Credentials = slices.Delete(slices.Clone(cfg.Credentials), i, i+1)
	for i := range next.Hosts {
		p := &next.Hosts[i]
		if p.Credential == c.ID {
			p.User = c.User
			p.Credential, p.Secret = "", ""
		}
		if p.Tunnel.Credential == c.ID {
			p.Tunnel.User = c.User
			p.Tunnel.Credential, p.Tunnel.Secret = "", ""
		}
	}
	keep := savedLoginRefs(next)
	for key := range savedLoginRefs(cfg) {
		if !keep[key] {
			if err := remove(key); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return cfg, err
			}
		}
	}
	return next, nil
}

func (a *workspace) removeCredential(c sharedCredential) {
	body := ui.Column().Gap(6)
	if slices.ContainsFunc(a.cfg.Hosts, func(p Profile) bool { return p.Credential == c.ID || p.Tunnel.Credential == c.ID }) {
		body.Append(ui.Text(a.tr("使用此凭证的主机会解除关联。下次使用密码登录时，需要重新输入密码。")))
	}
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	confirm := func() {
		var cfg Settings
		err := writeSettings(func(dir string) (Settings, error) {
			current, err := readSettings(dir)
			if err != nil {
				return current, err
			}
			cfg, err = deleteSharedCredential(current, c, func(key string) error { return credentials.Delete(key) })
			return cfg, err
		})
		if err != nil {
			status.SetText(a.tr(err.Error())).Hidden(false)
			return
		}
		a.applyPreferences(cfg)
		a.refreshControlRows()
		a.doc.CloseDialog()
		a.securityPage()
	}
	body.Append(status)
	a.showDialog(a.deleteDialog(a.trf("共享登录凭证「%s」", c.Name), body, a.deleteButton(confirm)).Width(480), nil)
}
