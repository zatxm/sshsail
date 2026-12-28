package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
)

type keyDetails struct {
	algorithm, fingerprint, public string
}

func displayKey(pub ssh.PublicKey) keyDetails {
	return keyDetails{algorithm: pub.Type(), fingerprint: ssh.FingerprintSHA256(pub), public: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))}
}

func inspectFileKey(path string) keyDetails {
	unavailable := keyDetails{algorithm: "不可用", fingerprint: "不可用"}
	info, err := keyidentity.Inspect(path)
	if err != nil {
		return unavailable
	}
	if info.Fingerprint != "" {
		return keyDetails{algorithm: info.Algorithm, fingerprint: info.Fingerprint, public: info.PublicKey}
	}
	if info.Encrypted {
		return keyDetails{algorithm: "需解锁", fingerprint: "需解锁"}
	}
	return unavailable
}

func (a *workspace) keyListRow(name, source string, details keyDetails, certificate bool, more *ui.Element) *ui.Element {
	algorithm := a.tr(details.algorithm)
	if certificate {
		algorithm += a.tr(" · 已关联证书")
	}
	fp := a.tr(details.fingerprint)
	lines := []*ui.Element{ui.Text(algorithm).Muted().FontSize(12), ui.Text(fp).Muted().FontSize(11).Clip().Tooltip(fp)}
	return controlItem(name, source, false, lines, more).Label(name + " · " + algorithm + " · " + fp)
}

func (a *workspace) copyPublicItem(public string) ui.MenuItem {
	return ui.MenuItem{Label: a.tr("复制公钥"), Disabled: public == "", Action: func() {
		a.w.SetClipboard(public)
		a.noticeSuccess(a.tr("已复制公钥"))
	}}
}

func (a *workspace) copyPrivateItem(b *ui.Element, load func() ([]byte, error)) ui.MenuItem {
	return ui.MenuItem{Label: a.tr("复制私钥"), Action: func() {
		b.Busy(true).Disabled(true)
		go func() {
			data, err := load()
			a.post(func() {
				b.Busy(false).Disabled(false)
				defer clear(data)
				if err != nil {
					a.noticeError(err.Error())
					return
				}
				a.w.SetClipboard(string(data))
				a.noticeSuccess(a.tr("已复制私钥"))
			})
		}()
	}}
}

func (a *workspace) buildKeyRow(k Identity) *ui.Element {
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k.Public))
	details := keyDetails{algorithm: "无效的公钥", fingerprint: "不可用"}
	if err == nil {
		details = displayKey(pub)
	}
	loadPrivate := func() ([]byte, error) {
		_, secret, err := identityMaterial(k.ID)
		clear(secret.Passphrase)
		return secret.Private, err
	}
	var more *ui.Element
	associate := func() {
		if err != nil {
			a.noticeError(err.Error())
			return
		}
		home, _ := os.UserHomeDir()
		a.chooseFile(a.tr("选择OpenSSH用户证书"), a.tr("关联证书"), home, func(path string) {
			more.Busy(true).Disabled(true)
			go func() {
				b, err := keyidentity.ReadFile(path)
				if err == nil {
					err = validateCert(pub, string(b))
				}
				if err == nil {
					r, readErr := readIdentity(k.ID)
					err = readErr
					if err == nil {
						r.Certificate = string(b)
						err = saveRecord(r)
					}
				}
				a.post(func() {
					more.Busy(false).Disabled(false)
					if err != nil {
						a.noticeError(err.Error())
						return
					}
					a.reloadControlKeys()
					if k.Certificate != "" {
						a.noticeSuccess(a.tr("已关联证书"))
					}
				})
			}()
		})
	}
	more = a.controlMenu(a.trf("%s的更多操作", k.Name), func() []ui.MenuItem {
		return []ui.MenuItem{
			a.copyPublicItem(k.Public),
			a.copyPrivateItem(more, loadPrivate),
			{Label: a.tr("关联证书"), Action: associate},
			{Label: a.tr("删除"), Action: func() { a.confirmDeleteKey(k) }},
		}
	})
	return a.keyListRow(k.Name, k.Name, details, k.Certificate != "", more)
}

func (a *workspace) buildFileKeyRow(path string) *ui.Element {
	name := filepath.Base(path)
	details := a.controlFileKeys[path]
	loadPrivate := func() ([]byte, error) {
		data, err := keyidentity.ReadFile(path)
		if err == nil {
			_, err = keyidentity.InspectData(path, data)
		}
		return data, err
	}
	remove := func() {
		if a.showKeyInUse(path) {
			return
		}
		message := ui.Text(path + "\n" + a.tr("原私钥文件会保留。"))
		forget := func() {
			if a.showKeyInUse(path) {
				return
			}
			s := a.cfg
			s.KeyFiles = slices.DeleteFunc(slices.Clone(s.KeyFiles), func(file string) bool { return file == path })
			a.savePanelChange(s, message)
		}
		a.showDialog(a.deleteDialog(a.trf("密钥文件引用「%s」", name), message, a.deleteButton(forget)), nil)
	}
	var more *ui.Element
	more = a.controlMenu(a.trf("%s的更多操作", name), func() []ui.MenuItem {
		return []ui.MenuItem{
			a.copyPublicItem(details.public),
			a.copyPrivateItem(more, loadPrivate),
			{Label: a.tr("删除"), Action: remove},
		}
	})
	return a.keyListRow(name, path, details, false, more)
}

// A managed reference is an ID and a file reference is an absolute path.
func (a *workspace) showKeyInUse(ref string) bool {
	for _, h := range a.cfg.Hosts {
		if h.Identity == ref || h.Key == ref || h.Tunnel.Identity == ref || h.Tunnel.Key == ref {
			a.showDialog(ui.Dialog(a.tr("删除"), ui.Text(a.trf("此密钥已被主机「%s」使用，不能删除。", h.Name)),
				ui.Button(a.tr("关闭"), a.doc.CloseDialog)), nil)
			return true
		}
	}
	return false
}

func (a *workspace) confirmDeleteKey(k Identity) {
	if a.showKeyInUse(k.ID) {
		return
	}
	message := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	button := a.deleteButton(nil)
	var panel *ui.Element
	button.OnClick(func() {
		if a.showKeyInUse(k.ID) {
			return
		}
		button.Busy(true).Disabled(true)
		go func() {
			dir, err := identityDirectory()
			if err == nil {
				err = credentials.Delete("key-" + k.ID)
				if err == nil || errors.Is(err, keyring.ErrNotFound) {
					err = os.Remove(filepath.Join(dir, k.ID+".json"))
				}
			}
			a.post(func() {
				button.Busy(false).Disabled(false)
				if err != nil {
					message.SetText(a.tr(err.Error()))
					return
				}
				if a.currentDialog() == panel {
					a.doc.CloseDialog()
				}
				a.reloadControlKeys()
			})
		}()
	})
	panel = a.deleteDialog(a.trf("密钥「%s」", k.Name), message, button)
	a.showDialog(panel, nil)
}

func (a *workspace) privateKeyField(file *ui.Element, picked func(string)) *ui.Element {
	browse := iconButton("folder-open", a.tr("浏览…"), func() {
		dir, _ := os.UserHomeDir()
		if path := file.Text(); filepath.IsAbs(path) {
			dir = filepath.Dir(path)
		}
		a.chooseFile(a.tr("选择私钥文件"), a.tr("选择"), dir, func(path string) {
			file.SetText(path)
			picked(path)
		})
	})
	return ui.InputGroup(file.Grow(1), nil, browse).FillWidth()
}

func (a *workspace) filePassphrase(showError func(string)) (*secretEditor, func(path, ref string)) {
	pass := a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("私钥口令")).Grow(1), "显示私钥口令", "隐藏私钥口令")
	pass.bindKeyring(a, showError)
	var lastPath string
	return pass, func(path, ref string) {
		if lastPath != path {
			pass.setVisible(false)
			pass.SetText("")
			lastPath = path
		}
		pass.savedRef(ref, a.tr("未加密的私钥可留空"))
	}
}

func (a *workspace) keyForm(done func(Identity)) {
	name := ui.TextInput("").FloatingLabel(a.tr("密钥名称"))
	mode := ui.Select([]string{a.tr("从文件导入"), a.tr("粘贴私钥"), a.tr("生成Ed25519密钥")}, 0)
	file := ui.TextInput("").FloatingLabel(a.tr("私钥文件"))
	paste := ui.TextArea("").Password(true).FloatingLabel(a.tr("私钥内容")).FillWidth()
	pass := a.secretEditor(ui.TextInput("").FloatingLabel(a.tr("原私钥口令")), "显示私钥口令", "隐藏私钥口令")
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	showStatus := func(text string) { msg.SetText(a.tr(text)).Hidden(text == "") }
	fileField := a.privateKeyField(file, func(path string) {
		if name.Text() == "" {
			name.SetText(filepath.Base(path))
		}
	})
	passField := ui.Column(pass.row, ui.Text(a.tr("未加密的私钥可留空")).FontSize(12).Muted()).Gap(6)
	var panel *ui.Element
	update := func(i int) {
		fileField.Hidden(i != 0)
		paste.Hidden(i != 1)
		pass.setVisible(false)
		passField.Hidden(i == 2)
		heights := [...]float32{414, 498, 238}
		panel.Height(heights[i])
	}
	save := ui.PrimaryButton(a.tr("保存"), nil)
	save.OnClick(func() {
		n, method, path, raw, pw := strings.TrimSpace(name.Text()), mode.Selected(), file.Text(), paste.Text(), pass.Text()
		if n == "" {
			showStatus(a.tr("请输入密钥名称"))
			return
		}
		save.Busy(true).Disabled(true)
		showStatus("")
		go func() {
			var data []byte
			var cert string
			var err error
			switch method {
			case 0:
				data, err = keyidentity.ReadFile(path)
				if err == nil {
					b, e := keyidentity.ReadFile(path + "-cert.pub")
					if e == nil {
						cert = string(b)
					} else if !errors.Is(e, os.ErrNotExist) {
						err = e
					}
				}
			case 1:
				data, err = keyidentity.Normalize(raw)
			case 2:
				var g keyidentity.Generated
				g, err = keyidentity.Generate(n, nil)
				data = g.Private
				pw = ""
			}
			var k Identity
			if err == nil {
				k, err = storeIdentity(n, data, []byte(pw), cert)
			}
			clear(data)
			a.post(func() {
				save.Busy(false).Disabled(false)
				if err != nil {
					showStatus(err.Error())
					return
				}
				a.keysExpanded = true
				a.reloadControlKeys()
				if a.currentDialog() != panel {
					return
				}
				pass.SetText("")
				paste.SetText("")
				if method == 2 {
					a.w.SetClipboard(k.Public)
				}
				a.doc.CloseDialog()
				if done != nil {
					done(k)
				}
				if method == 2 {
					a.noticeSuccess(a.tr("已生成Ed25519密钥并复制公钥"))
				}
			})
		}()
	})
	top := ui.Row(name.Grow(1), mode.FloatingLabel(a.tr("方式")).Width(176)).Gap(12)
	fields := ui.Column(top, fileField, paste, passField).Gap(12).FillWidth().Padding(1, 10, 6, 0)
	body := ui.Column(ui.ScrollView(fields).Grow(1).FillWidth(), msg).Grow(1).FillWidth().Gap(6)
	panel = ui.Dialog(a.tr("添加SSH密钥"), body,
		ui.Button(a.tr("取消"), a.doc.CloseDialog), save).Width(552).Radius(12)
	update(0)
	mode.OnSelect(update)
	a.showDialog(panel, nil)
}
