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

func (a *phone) editHost(old string) {
	h := get[host](a.Items, "host/"+old)
	heading := "修改主机"
	if old == "" {
		h.Protocol = "SSH"
		h.Port = 22
		heading = "新增主机"
	}
	protocols := []string{"SSH", "SFTP"}
	protocol := ui.Select(protocols, max(0, slices.Index(protocols, h.Protocol))).FloatingLabel("协议").Width(118).Height(46)
	name := field("名称", h.Name)
	groups := append([]string{""}, keys(a.Items, "host-group")...)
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
	ids := append([]string{""}, keys(a.Items, "identity")...)
	labels := []string{"不使用私钥"}
	for _, id := range ids[1:] {
		labels = append(labels, get[backup.Identity](a.Items, "identity/"+id).Name)
	}
	key := ui.Select(labels, max(0, slices.Index(ids, h.identity(a.Items)))).FloatingLabel("私钥").Height(46).FillWidth()
	fields := tile(row(name.Grow(1), protocol), group, row(address.Grow(1), port), row(user.Grow(1), auth), password, keep, key).Gap(18).Padding(15, 14)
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
			a.fail(errors.New("请选择私钥，或先到「我的」导入私钥"))
			return
		}
		next.Group = groups[group.Selected()]
		a.change(func(r backup.Records) error {
			return writeHost(r, old, next, password.Text(), ids[key.Selected()], keep.Checked())
		}, func() {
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
			a.confirm("删除主机", fmt.Sprintf("删除“%s”及其保存的登录信息？", old), "删除", func() { a.change(func(r backup.Records) error { dropHost(r, old); return nil }, a.home) })
		}).TextColor(red).FillWidth())
	}
	a.show(heading, a.home, scroll(content...))
}

func (a *phone) groups() {
	input := field("新目录", "")
	content := []*ui.Element{row(input.Grow(1), primary("新增", func() {
		name := strings.TrimSpace(input.Text())
		if !validName(name) {
			a.fail(errors.New("请输入目录名称"))
			return
		}
		a.change(func(r backup.Records) error { put(r, "host-group/"+name, name); return nil }, a.groups)
	}))}
	for _, name := range keys(a.Items, "host-group") {
		n := 0
		for _, id := range keys(a.Items, "host") {
			if get[host](a.Items, "host/"+id).Group == name {
				n++
			}
		}
		content = append(content, tile(row(title(name).Grow(1), badge(fmt.Sprintf("%d 台", n)), button("删除", func() {
			a.confirm("删除目录", "仅可删除空目录。", "删除", func() { a.change(func(r backup.Records) error { delete(r, "host-group/"+name); return nil }, a.groups) })
		}).Disabled(n != 0))))
	}
	a.show("目录", a.home, scroll(content...))
}

func (a *phone) identities() {
	views := []*ui.Element{primary("导入私钥", a.addKey).FillWidth(), hint("私钥仅保存在本机加密存储中。备份时可选择是否包含私钥。")}
	for _, id := range keys(a.Items, "identity") {
		key := get[backup.Identity](a.Items, "identity/"+id)
		views = append(views, tile(row(title(key.Name).Grow(1), button("删除", func() {
			for _, name := range keys(a.Items, "key-link") {
				if get[backup.KeyLink](a.Items, "key-link/"+name).Identity == id {
					a.fail(fmt.Errorf("主机 %s 正在使用该私钥", name))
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
