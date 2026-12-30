package mobile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

type document struct {
	name string
	data []byte
}

func (a *phone) readDocument(limit int) (document, error) {
	f, err := a.pick("")
	if err != nil {
		return document{}, err
	}
	defer f.Close()
	// Regular files have a known length. Document providers may also return a pipe.
	if info, e := f.Stat(); e == nil && info.Mode().IsRegular() && info.Size() > 0 {
		if info.Size() > int64(limit) {
			return document{}, errors.New("所选文件过大")
		}
		b := make([]byte, info.Size()+1)
		n, e := io.ReadFull(f, b)
		if e != io.ErrUnexpectedEOF || n != len(b)-1 {
			return document{}, errors.New("文件读取失败或大小已变化，请重新选择")
		}
		return document{f.Name(), b[:n]}, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if len(b) > limit {
		return document{}, errors.New("所选文件过大")
	}
	return document{f.Name(), b}, err
}
func (a *phone) writeDocument(ctx context.Context, prefix, ext string, data []byte) (string, error) {
	return a.saveDocument(ctx, prefix+time.Now().Format("20060102-150405")+ext, data)
}
func (a *phone) saveDocument(ctx context.Context, name string, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := a.pick(name)
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return f.Name(), err
}

func keyFields(k app.HostKeys) (*ui.Element, func() app.HostKeys, func()) {
	key, secret, data := field("Key", k.Key).Password(true), field("Secret", k.Secret).Password(true), field("数据加密密钥", k.DataKey).Password(true)
	return col(key, secret, data).Gap(17), func() app.HostKeys { return app.HostKeys{Key: key.Text(), Secret: secret.Text(), DataKey: data.Text()} }, func() { x := app.NewHostKeys(); key.SetText(x.Key); secret.SetText(x.Secret); data.SetText(x.DataKey) }
}

func (a *phone) exportHosts(folder, name string) {
	n := 0
	for _, id := range keys(a.Items, "host") {
		h := get[host](a.Items, "host/"+id)
		if (name == "" || h.Name == name) && (folder == "" || h.Group == folder || strings.HasPrefix(h.Group, folder+"/")) {
			n++
		}
	}
	k := get[app.HostKeys](a.Items, "export-keys/hosts")
	plain, encrypted := button("原文导出", nil), primary("加密导出", nil).Disabled(!k.Valid())
	save := func(key *app.HostKeys) {
		r := a.Items
		task(a, "正在导出…", nil, func(ctx context.Context) (string, error) {
			b, e := app.ExportHostRecords(r, folder, name, key)
			if e != nil {
				return "", e
			}
			return a.writeDocument(ctx, "sshsail-hosts-", ".json", b)
		}, func(file string) { a.home(); a.success("已导出 · " + file) })
	}
	plain.OnClick(func() { save(nil) })
	encrypted.OnClick(func() { save(&k) })
	a.show("导出主机", a.home, scroll(tile(title(fmt.Sprintf("%d 台主机", n)), hint("原文导出不包含密码、验证码、私钥和登录后命令。"), hint("加密导出包含关联的登录信息。导入时需要相同的三项密钥。"), link("前往安全设置", "先配置主机导出密钥", a.security).Hidden(k.Valid())), row(plain.Grow(1), encrypted.Grow(1))))
}

func (a *phone) importHosts(folder string) {
	types := app.HostFileTypes()
	kind := ui.Select(types, 0).FloatingLabel("导入类型").Height(46).Grow(1)
	selected := hint("请选择主机配置文件")
	data := document{}
	choose := ui.Row(app.MobileIcon("folder-open", 23, blue)).Size(46, 46).Padding(10, 0, 0, 0).Center().Label("选择文件")
	fields, read, _ := keyFields(app.HostKeys{})
	pass := field("导出密码（如有）", "").Password(true)
	save := ui.Checkbox("同时保存登录密码", false)
	skip := ui.Checkbox("跳过受密码保护的登录信息", false)
	run := primary("读取文件", nil).Disabled(true)
	refresh := func(i int) {
		a.info("")
		data = document{}
		run.Disabled(true)
		selected.SetText("请选择主机配置文件")
		fields.Hidden(true)
		pass.Hidden(i == 0).SetText("")
		save.Hidden(i == 0).SetChecked(false)
		skip.Hidden(i == 0).SetChecked(false)
	}
	choose.OnClick(func() {
		task(a, "选择文件", choose, func(context.Context) (document, error) { return a.readDocument(app.HostFileLimit) }, func(d document) {
			data = d
			selected.SetText(d.name)
			run.Disabled(false)
		})
	})
	kind.OnSelect(refresh)
	target := "保留文件中的目录，跳过重复连接。"
	if folder != "" {
		target = "导入到「" + folder + "」，跳过重复连接。"
	}
	run.OnClick(func() {
		typ, doc, secret, saved, ignore := types[kind.Selected()], data, pass.Text(), save.Checked(), skip.Checked()
		keys := read()
		if keys == (app.HostKeys{}) {
			keys = get[app.HostKeys](a.Items, "export-keys/hosts")
		}
		r := a.Items
		type preview struct {
			records        backup.Records
			count, skipped int
			err            error
		}
		rev := a.revision
		task(a, "正在检查主机配置…", kind, func(ctx context.Context) (preview, error) {
			b, skipped, e := app.ReadHostDocument(typ, doc.name, doc.data, keys, secret, ignore)
			if e != nil {
				return preview{err: e}, nil
			}
			next := maps.Clone(r)
			count, e := b.ImportRecords(next, folder, typ, saved)
			if e == nil {
				e = checkItems(next)
			}
			return preview{next, count, skipped + len(b.Hosts) - count, nil}, e
		}, func(p preview) {
			if p.err != nil {
				fields.Hidden(typ != "SshSail")
				a.fail(p.err)
				return
			}
			if p.count == 0 {
				a.info("没有新增主机，重复连接已跳过")
				return
			}
			a.confirm("导入主机", fmt.Sprintf("新增 %d 台主机，跳过 %d 台。", p.count, p.skipped), "导入", func() {
				if rev != a.revision {
					a.fail(errors.New("本地数据已更改，请重新读取文件"))
					return
				}
				s := a.state
				s.Items = p.records
				if a.save(s) {
					a.reveal(folder)
					a.home()
					a.success(fmt.Sprintf("已导入 %d 台主机", p.count))
				}
			})
		})
	})
	a.show("导入主机", a.home, scroll(tile(row(kind, choose), selected, hint(target), fields, pass, skip, save), run))
	refresh(0)
}
