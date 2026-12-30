package mobile

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"github.com/zatxm/sshsail/internal/sshconn"
)

func (a *phone) editHost(old string) { a.hostForm(old, "") }
func (a *phone) hostForm(old, folder string) {
	h := get[host](a.Items, "host/"+old)
	heading := "修改主机"
	if old == "" {
		h.Protocol = "SSH"
		h.Port = 22
		h.Group = folder
		heading = "新增主机"
	}
	protocols := []string{"SSH", "SFTP"}
	protocol := ui.Select(protocols, max(0, slices.Index(protocols, h.Protocol))).FloatingLabel("协议").Width(118).Height(46)
	name := field("名称", h.Name)
	groups := append([]string{""}, hostFolders(a.Items)...)
	if !slices.Contains(groups, h.Group) {
		groups = append(groups, h.Group)
	}
	options := slices.Clone(groups)
	options[0] = "不使用目录"
	group := ui.Select(options, slices.Index(groups, h.Group)).FloatingLabel("目录").FillWidth().Height(46)
	address := field("主机地址", h.Address)
	port := ui.TextInput(strconv.Itoa(h.Port)).FloatingLabel("端口").Width(118).Height(46)
	user := field("用户名", h.User)
	methods := []string{"auto", "password", "key", "interactive"}
	labelsAuth := []string{"自动", "密码", "私钥", "交互式"}
	if h.Auth == "" {
		h.Auth = "auto"
	}
	if !slices.Contains(methods, h.Auth) {
		methods = append(methods, h.Auth)
		labelsAuth = append(labelsAuth, "桌面专属")
	}
	auth := ui.Select(labelsAuth, slices.Index(methods, h.Auth)).FloatingLabel("认证方式").Height(46).Width(118)
	password := field("密码", "").Password(true)
	login := h.login(a.Items)
	keep := ui.Checkbox("保留已保存的密码", true).Hidden(login.Password == "" && login.Shared == "")
	credential, shared := a.loginPicker(login, user, password, keep)
	ids := append([]string{""}, keys(a.Items, "identity")...)
	labels := []string{"不使用私钥"}
	for _, id := range ids[1:] {
		labels = append(labels, get[backup.Identity](a.Items, "identity/"+id).Name)
	}
	key := ui.Select(labels, max(0, slices.Index(ids, h.identity(a.Items)))).FloatingLabel("私钥").Height(46).FillWidth()
	keepAlive := field("保活间隔（秒，0 使用 "+strconv.Itoa(mobileKeepAliveSeconds)+" 秒）", strconv.Itoa(h.KeepAlive))
	interactive := ui.Switch("仅交互式登录", h.InteractiveOnly)
	proxy := ui.Switch("出站代理", h.UseProxy)
	hops := []string{"不使用通道"}
	for _, id := range keys(a.Items, "host") {
		if id != old && get[host](a.Items, "host/"+id).Protocol == "SSH" {
			hops = append(hops, id)
		}
	}
	preserved := -1
	start := max(0, slices.Index(hops, h.JumpHost))
	if h.Tunnel.Address != "" || h.Jump != "" || h.JumpHost != "" && start == 0 {
		preserved = len(hops)
		start = preserved
		hops = append(hops, "保留原 SSH 通道")
	}
	hop := ui.Select(hops, start).FloatingLabel("SSH 通道").FillWidth().Height(46)
	advanced := col(keepAlive, interactive, proxy, hop).Hidden(true)
	toggle := ui.Switch("高级设置", false).OnToggle(func(on bool) { advanced.Hidden(!on) })
	fields := tile(row(name.Grow(1), protocol), group, row(address.Grow(1), port), row(user.Grow(1), auth), credential, password, keep, key, toggle, advanced).Gap(18).Padding(15, 14)
	save := func(open bool) {
		next := h
		next.Name = strings.TrimSpace(name.Text())
		next.Address = strings.TrimSpace(address.Text())
		if next.Name == "" {
			next.Name = next.Address
		}
		next.Port, _ = strconv.Atoi(strings.TrimSpace(port.Text()))
		next.Protocol = protocols[protocol.Selected()]
		next.User = strings.TrimSpace(user.Text())
		next.Auth = methods[auth.Selected()]
		if next.Auth == "key" && key.Selected() == 0 {
			a.fail(errors.New("请选择私钥，或先到「设置」导入私钥"))
			return
		}
		next.Group = groups[group.Selected()]
		if i := hop.Selected(); i != preserved {
			next.JumpHost, next.Tunnel, next.Jump = "", tunnel{}, ""
			if i > 0 {
				next.JumpHost = hops[i]
			}
		}

		var err error
		next.KeepAlive, err = strconv.Atoi(strings.TrimSpace(keepAlive.Text()))
		if err != nil {
			a.fail(errors.New("请输入有效的保活间隔"))
			return
		}
		next.InteractiveOnly, next.UseProxy = interactive.Checked(), proxy.Checked()
		if next.UseProxy && a.Proxy == "" {
			a.fail(errors.New("请先在设置中填写代理地址"))
			return
		}
		a.change(func(r backup.Records) error {
			pass := password.Text()
			id := shared()
			if id != "" {
				pass = ""
			}
			if err := writeHost(r, old, next, pass, ids[key.Selected()], keep.Checked() && login.Shared == ""); err != nil {
				return err
			}
			if next.JumpHost != "" && hop.Selected() != preserved {
				seen := map[string]bool{next.Name: true}
				for id := next.JumpHost; id != ""; {
					p := get[host](r, "host/"+id)
					if seen[id] || p.Protocol != "SSH" {
						return errors.New("SSH 通道无效或形成循环")
					}
					seen[id] = true
					id = p.JumpHost
				}
			}
			if id != "" {
				c := get[backup.Credential](r, "credential/"+id)
				if c.Password == "" || c.User != "" && c.User != next.User {
					return errors.New("登录凭证已更改，请重新选择")
				}
				put(r, "login/"+next.Name, backup.Login{Shared: id, Account: next.Account})
			}
			return nil
		}, func() {
			a.reveal(next.Group)
			a.home()
			if open {
				a.connect(get[host](a.Items, "host/"+next.Name))
			}
		})
	}
	buttons := row(button("保存", func() { save(false) }).Grow(1), primary("保存并连接", func() { save(true) }).Grow(1))
	content := []*ui.Element{fields, buttons, hint("密码留空可在连接时输入。更改连接地址或用户后需重新输入密码。")}
	if old != "" {
		content = append(content, button("删除主机", func() {
			a.confirm("删除主机", fmt.Sprintf("删除“%s”及其保存的登录信息？", old), "删除", func() { a.change(func(r backup.Records) error { return dropHost(r, old) }, a.home) })
		}).TextColor(red).FillWidth())
	}
	a.show(heading, a.home, scroll(content...))
}

func (a *phone) identities() {
	views := []*ui.Element{primary("导入私钥", a.addKey).FillWidth(), hint("私钥仅保存在本机加密存储中。备份时可选择是否包含私钥。")}
	for _, id := range keys(a.Items, "identity") {
		key := get[backup.Identity](a.Items, "identity/"+id)
		views = append(views, tile(row(title(key.Name).Grow(1), button("删除", func() {
			for k := range a.Items {
				kind, name, _ := strings.Cut(k, "/")
				if (kind == "key-link" || kind == "tunnel-key-link") && get[backup.KeyLink](a.Items, k).Identity == id {
					a.fail(fmt.Errorf("主机 %s 正在使用该私钥", name))
					return
				}
			}
			for _, c := range append(slices.Clone(a.Others), a.Sync) {
				if c.KeyID == id {
					a.fail(errors.New("同步服务正在使用该私钥"))
					return
				}
			}
			a.confirm("删除私钥", key.Name, "删除", func() { a.change(func(r backup.Records) error { delete(r, "identity/"+id); return nil }, a.identities) })
		}).TextColor(red))))
	}
	a.show("密钥", a.settings, scroll(views...))
}

func (a *phone) addKey() {
	name := field("名称", "")
	phrase := field("私钥口令（可选）", "").Password(true)
	material := ui.TextArea("").Placeholder("粘贴私钥或选择文件").Password(true).Height(134).FillWidth()
	choose := button("选择私钥文件", nil).FillWidth()
	choose.OnClick(func() {
		type file struct{ name, body string }
		task(a, "选择私钥文件", choose, func(context.Context) (file, error) {
			f, e := a.pick("")
			if e != nil {
				return file{}, e
			}
			defer f.Close()
			b, e := io.ReadAll(io.LimitReader(f, (2<<20)+1))
			if len(b) > 2<<20 {
				return file{}, errors.New("私钥文件不能超过 2 MiB")
			}
			return file{f.Name(), string(b)}, e
		}, func(f file) { name.SetText(f.name); material.SetText(f.body) })
	})
	save := primary("保存", nil).FillWidth()
	save.OnClick(func() {
		label := strings.TrimSpace(name.Text())
		if !validName(label) {
			a.fail(errors.New("请输入密钥名称"))
			return
		}
		private := []byte(material.Text())
		var pass []byte
		if phrase.Text() != "" {
			pass = []byte(phrase.Text())
		}
		task(a, "正在验证私钥", save, func(context.Context) (backup.Identity, error) {
			if _, err := keyidentity.Parse(private, pass); err != nil {
				return backup.Identity{}, errors.New("请检查私钥内容和口令")
			}
			return backup.Identity{Name: label, Material: backup.IdentitySecret{Private: private, Passphrase: pass}}, nil
		}, func(k backup.Identity) {
			a.change(func(r backup.Records) error { put(r, "identity/"+rand.Text(), k); return nil }, a.identities)
		})
	})
	a.show("导入私钥", a.identities, scroll(tile(choose, name, material, phrase), save))
}
func (a *phone) trustPath() string { return filepath.Join(a.store.dir, "known_hosts") }
func (a *phone) known() {
	entries, _, err := sshconn.ListKnownHosts(a.trustPath())
	var rows []*ui.Element
	if len(entries) == 0 {
		rows = append(rows, hint("暂无记录"))
	}
	for _, entry := range entries {
		rows = append(rows, tile(row(title(entry.Hosts).Grow(1), action("删除", func() {
			a.confirm("删除信任记录", entry.Hosts+" 下次连接时将重新验证主机密钥。", "删除", func() {
				if err := sshconn.EditKnownHosts(a.trustPath(), []sshconn.KnownHostEntry{entry}, nil); err != nil {
					a.fail(err)
					return
				}
				a.known()
			})
		})), hint(entry.Type+"  "+entry.Fingerprint)))
	}
	a.show("已知主机", a.settings, scroll(rows...))
	if err != nil {
		a.fail(err)
	}
}
