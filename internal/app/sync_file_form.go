package app

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (p syncPrefs) fileCredentialRef(host Profile) string {
	old := p.Server
	if host.Name != "" || old.Name != "" || host.Credential != "" || old.Credential != "" || !sameAccount(old, host) {
		return ""
	}
	if sharedAllowed(host.Protocol, host.authMethod()) && sharedAllowed(old.Protocol, old.authMethod()) {
		return p.KeyRef
	}
	if host.authMethod() == "key" && old.authMethod() == "key" && host.Key != "" && host.Key == old.Key {
		return p.KeyRef
	}
	return ""
}

func (a *workspace) syncFileFields(p syncPrefs, showError func(string)) (*ui.Element, func() (Profile, string, error)) {
	input := func(label, value string) *ui.Element {
		return ui.TextInput(value).FloatingLabel(a.tr(label)).FillWidth()
	}
	start := p.Server
	if start.Port == 0 {
		start.Port = ports[p.Kind]
	}
	hosts := []Profile{{}}
	labels := []string{a.tr("手动填写")}
	selected := 0
	for _, host := range a.cfg.Hosts {
		if acceptsSyncHost(p.Kind, host.Protocol) {
			hosts = append(hosts, host)
			labels = append(labels, host.Name+" · "+host.Protocol)
			if host.Name == start.Name {
				login, err := a.cfg.credentialProfile(host)
				if err == nil && sameAccount(login, start) {
					selected = len(hosts) - 1
				}
			}
		}
	}
	if start.Name != "" && selected == 0 {
		hosts = append(hosts, Profile{})
		labels = append(labels, start.Name+" · "+a.tr("主机不可用"))
		selected = len(hosts) - 1
	}
	source := ui.Select(labels, selected).FloatingLabel(a.tr("选择主机")).FillWidth()
	address := input("主机地址", start.Address).Grow(1)
	port := input("端口", strconv.Itoa(start.Port)).Width(112)
	user := input("用户名", start.User)
	method := max(0, slices.Index(authIDs, start.authMethod()))
	if start.Protocol == "" || start.Name != "" {
		method = 0
	}
	auth := ui.Select(a.trOptions(authLabels), method).FloatingLabel(a.tr("认证方式")).Grow(1)
	ssh := p.Kind != "FTP"
	loginPassword := a.secretEditor(input("密码", "").Grow(1), "显示密码", "隐藏密码")
	loginPassword.bindKeyring(a, showError)
	credentialIDs, credentialLabels := []string{""}, []string{a.tr("密码")}
	credentialsList := slices.Clone(a.cfg.Credentials)
	for _, login := range credentialsList {
		credentialIDs = append(credentialIDs, login.ID)
		credentialLabels = append(credentialLabels, login.Name)
	}
	credential := ui.Select(credentialLabels, max(0, slices.Index(credentialIDs, start.Credential))).FloatingLabel(a.tr("登录凭证")).FillWidth()
	personalUser := start.User
	usingShared := false
	keyIDs := []string{"", "file"}
	keyLabels := a.trOptions([]string{"自动尝试已保存密钥和默认身份文件", "指定身份文件…"})
	if ssh {
		keys, _ := identities()
		for _, key := range keys {
			keyIDs = append(keyIDs, key.ID)
			keyLabels = append(keyLabels, key.Name)
		}
	}
	keyValue := start.Identity
	if start.Key != "" {
		keyValue = "file"
	}
	if keyValue != "" && !slices.Contains(keyIDs, keyValue) {
		keyIDs = append(keyIDs, keyValue)
		keyLabels = append(keyLabels, a.tr("已失效的密钥"))
	}
	key := ui.Select(keyLabels, max(0, slices.Index(keyIDs, keyValue))).FloatingLabel(a.tr("SSH私钥")).FillWidth()
	keyFile := input("私钥文件", start.Key)
	keyPass, updateKeyPass := a.filePassphrase(showError)
	var updateSavedPassword func()
	keyRow := a.privateKeyField(keyFile, func(string) { updateSavedPassword() })
	credentials := user.FillWidth()
	if ssh {
		credentials = ui.Row(user.Grow(1), auth).Gap(10).FillWidth()
	}
	manual := ui.Column(ui.Row(address, port).Gap(10).FillWidth(), credentials, credential, loginPassword.row, key, keyRow, keyPass.row).Gap(10).FillWidth()
	read := func() Profile {
		n, _ := strconv.Atoi(strings.TrimSpace(port.Text()))
		host := Profile{Protocol: p.Kind, Address: strings.TrimSpace(address.Text()), Port: n, User: strings.TrimSpace(user.Text())}
		if ssh {
			host.Auth = authIDs[auth.Selected()]
			if host.Auth == "key" {
				id := keyIDs[key.Selected()]
				if id == "file" {
					host.Key = strings.TrimSpace(keyFile.Text())
				} else {
					host.Identity = id
				}
			}
		}
		if sharedAllowed(host.Protocol, host.Auth) && usingShared {
			host.Credential = credentialIDs[credential.Selected()]
		}
		return host
	}
	updateSavedPassword = func() {
		host := read()
		var passwordRef, keyRef string
		if source.Selected() == 0 {
			if host.Key != "" {
				keyRef = p.fileCredentialRef(host)
			} else {
				passwordRef = p.fileCredentialRef(host)
			}
		}
		loginPassword.savedRef(passwordRef, "")
		updateKeyPass(host.Key, keyRef)
	}
	update := func() {
		manual.Hidden(source.Selected() != 0)
		allowed := sharedAllowed(p.Kind, authIDs[auth.Selected()])
		shared := allowed && credential.Selected() > 0
		if shared {
			if !usingShared {
				personalUser = user.Text()
			}
			user.SetText(credentialsList[credential.Selected()-1].User)
		} else if usingShared {
			user.SetText(personalUser)
		}
		usingShared = shared
		user.Disabled(shared)
		credential.Hidden(!allowed || len(credentialIDs) < 2)
		loginPassword.row.Hidden(!allowed || shared)
		usesKey := ssh && authIDs[auth.Selected()] == "key"
		key.Hidden(!usesKey)
		keyRow.Hidden(!usesKey || key.Selected() != 1)
		keyPass.row.Hidden(!usesKey || key.Selected() != 1)
		updateSavedPassword()
	}
	source.OnSelect(func(int) { update() })
	auth.OnSelect(func(int) { update() })
	credential.OnSelect(func(int) { update() })
	key.OnSelect(func(int) { update() })
	for _, field := range []*ui.Element{address, port, user, keyFile} {
		field.OnChange(func(string) { updateSavedPassword() })
	}
	update()
	return ui.Column(source, manual).Gap(10).FillWidth(), func() (Profile, string, error) {
		if source.Selected() != 0 {
			host := hosts[source.Selected()]
			if host.Name == "" {
				return Profile{}, "", errors.New("找不到已选主机，请重新选择")
			}
			current := a.cfg.hostIndex(host.Name)
			if current < 0 || !acceptsSyncHost(p.Kind, a.cfg.Hosts[current].Protocol) {
				return Profile{}, "", errors.New("找不到已选主机，请重新选择")
			}
			host, err := a.cfg.credentialProfile(a.cfg.Hosts[current])
			if err != nil {
				return Profile{}, "", err
			}
			return Profile{Name: host.Name, Protocol: host.Protocol, Address: host.Address, Port: host.Port, User: host.User}, "", nil
		}
		host := read()
		if host.Auth == "key" && key.Selected() == 1 && host.Key == "" {
			return Profile{}, "", errors.New("请选择私钥文件")
		}
		if host.Key != "" {
			return host, keyPass.replacement(), nil
		}
		if sharedAllowed(host.Protocol, host.Auth) && host.Credential == "" {
			return host, loginPassword.replacement(), nil
		}
		return host, "", nil
	}
}
