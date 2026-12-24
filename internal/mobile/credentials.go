package mobile

import (
	"crypto/rand"
	"errors"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
)

func (a *phone) credentials() {
	var rows []*ui.Element
	for _, id := range keys(a.Items, "credential") {
		c := get[backup.Credential](a.Items, "credential/"+id)
		rows = append(rows, entry("keychain", c.Name, func() { a.credentialForm(id) }))
	}
	rows = append(rows, entry("plus", "新增凭据", func() { a.credentialForm("") }))
	a.show("登录凭证", a.security, scroll(section(rows...), hint("主机可以共用一份登录凭证。在备份内容中勾选「登录凭据」后才会同步密码。")))
}
func (a *phone) credentialForm(id string) {
	original := get[backup.Credential](a.Items, "credential/"+id)
	name, user, pass := field("名称", original.Name), field("用户名（可选）", original.User), field("密码", "").Password(true)
	editing := id != ""
	if editing {
		pass.FloatingLabel("密码（留空保留）")
	}
	save := func(remove bool) {
		c := backup.Credential{Name: strings.TrimSpace(name.Text()), User: strings.TrimSpace(user.Text()), Password: pass.Text()}
		if c.Password == "" {
			c.Password = original.Password
		}
		key := id
		if key == "" {
			key = rand.Text()
		}
		a.change(func(r backup.Records) error {
			for k := range r {
				if strings.HasPrefix(k, "login/") || strings.HasPrefix(k, "tunnel-login/") {
					l := get[backup.Login](r, k)
					if l.Shared == key && (remove || c.User != "" && c.User != l.Account.User) {
						return errors.New("主机仍关联此凭证，请先解除关联")
					}
				}
				if !remove && k != "credential/"+key && strings.HasPrefix(k, "credential/") && get[backup.Credential](r, k).Name == c.Name {
					return errors.New("凭证名称已存在")
				}
			}
			if remove {
				delete(r, "credential/"+key)
				return nil
			}
			if !validName(c.Name) || c.Password == "" || c.User != "" && !userPattern.MatchString(c.User) {
				return errors.New("请填写凭证名称、有效的用户名和密码")
			}
			put(r, "credential/"+key, c)
			return nil
		}, a.credentials)
	}
	a.show("登录凭证", a.credentials, scroll(tile(name, user, pass).Gap(17), primary("保存", func() { save(false) }), button("删除凭证", func() { a.confirm("删除凭证", original.Name, "删除", func() { save(true) }) }).TextColor(red).Hidden(!editing)))
}

func (a *phone) loginPicker(login backup.Login, user, password, keep *ui.Element) (*ui.Element, func() string) {
	ids := append([]string{""}, keys(a.Items, "credential")...)
	labels := []string{"密码"}
	selected := 0
	for i, id := range ids[1:] {
		labels = append(labels, get[backup.Credential](a.Items, "credential/"+id).Name)
		if id == login.Shared {
			selected = i + 1
		}
	}
	picker := ui.Select(labels, selected).FloatingLabel("登录凭证").Height(46).FillWidth().Hidden(len(ids) == 1)
	choose := func(i int) {
		c := get[backup.Credential](a.Items, "credential/"+ids[i])
		user.Disabled(c.User != "")
		if c.User != "" {
			user.SetText(c.User)
		}
		password.Hidden(i > 0)
		keep.Hidden(i > 0 || login.Password == "")
	}
	picker.OnSelect(choose)
	choose(selected)
	return picker, func() string { return ids[picker.Selected()] }
}
