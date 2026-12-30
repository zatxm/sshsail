package mobile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

func (a *phone) ask(ctx context.Context, name, text, yes string) error {
	reply := make(chan bool, 1)
	if !a.Post(func() {
		if ctx.Err() != nil || a.locked || a.doc.OverlayOpen() {
			reply <- false
			return
		}
		accepted := false
		a.doc.ShowDialogWithDismiss(ui.Dialog(name, ui.WrappedText(text), button("取消", a.doc.CloseDialog), primary(yes, func() { accepted = true; a.doc.CloseDialog() })).Width(320), func() { reply <- accepted })
	}) {
		return context.Canceled
	}
	select {
	case ok := <-reply:
		if ok {
			return nil
		}
		return errors.New("已取消操作")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *phone) backups() {
	cfg := a.Sync
	active := cfg.target().Kind != ""
	local := section(entry("export", "导出加密备份", func() { a.localBackup(false) }), entry("import", "恢复备份", func() { a.localBackup(true) }))
	services := []*ui.Element{}
	if active {
		services = append(services, a.serviceRow(cfg, true))
	}
	for _, v := range a.Others {
		services = append(services, a.serviceRow(v, false))
	}
	services = append(services, entry("plus", "添加同步服务", func() { a.syncForm(config{}) }))
	content := []*ui.Element{title("本地备份"), local, title("云备份"), section(services...)}
	if active {
		auto := ui.Switch("自动同步", a.Auto).OnToggle(func(on bool) {
			s := a.state
			s.Auto = on
			if a.save(s) && on {
				a.runCloud("sync", cfg)
			}
		})
		content = append(content, tile(auto, hint("应用解锁并在前台时，每 5 分钟同步一次，编辑期间暂停。"), hint(a.LastSync).Hidden(a.LastSync == ""),
			primary("立即同步", func() { a.runCloud("sync", cfg) }),
			row(button("覆盖云端备份", func() { a.overwrite(cfg) }).Grow(1), button("从云端恢复", func() { a.runCloud("restore", cfg) }).Grow(1))))
	}
	var opts []*ui.Element
	for _, o := range app.BackupOptions() {
		id := o[0]
		sw := ui.Switch("", a.scope().Enabled(id)).Label(o[1]).OnToggle(func(on bool) {
			s := a.state
			s.Scope = s.scope()
			s.Sync.Private = false
			s.Scope.Set(id, on)
			if a.save(s) {
				a.info("")
			}
		})
		opts = append(opts, row(ui.Text(o[1]).Grow(1), sw).Height(49))
	}
	a.show("备份和同步", a.settings, scroll(append(content, title("备份内容"), section(opts...))...))
}
func (a *phone) overwrite(c config) {
	a.confirm("覆盖云端备份", "云端现有备份将被本机选中的内容替换，未选中的内容也会从云端备份移除。", "覆盖", func() { a.runCloud("overwrite", c) })
}
func (a *phone) serviceRow(c config, active bool) *ui.Element {
	p := c.target()
	label := row(title(p.Kind).Grow(1), badge("已启用").Hidden(!active))
	edit := func() { a.syncForm(c) }
	menu := a.more(ui.MenuItem{Label: "修改", Action: edit},
		ui.MenuItem{Label: "测试连接", Action: func() { a.runCloud("test", c) }},
		ui.MenuItem{Label: "启用", Disabled: active, Action: func() {
			s := a.state
			s.activate(c)
			if a.save(s) {
				a.backups()
			}
		}},
		ui.MenuItem{Label: "备份到此处", Disabled: active, Action: func() { a.overwrite(c) }},
		ui.MenuItem{Label: "删除", Action: func() {
			a.confirm("删除同步服务", "仅删除此设备的同步配置，保留云端文件。", "删除", func() {
				s := a.state
				if active {
					s.Sync = config{}
					s.Base = nil
					s.Auto = false
					s.LastSync = ""
				} else {
					s.Others = slices.DeleteFunc(slices.Clone(a.Others), func(v config) bool { return v.target().ID == p.ID })
				}
				if a.save(s) {
					a.backups()
				}
			})
		}})
	return row(col(label, hint(p.Label())).Gap(5).Grow(1).Clip().OnClick(edit), menu).Padding(11, 0)
}
func (a *phone) localBackup(restore bool) {
	label := "导出加密备份"
	if restore {
		label = "恢复备份"
	}
	pass := field("备份密码（至少 8 个字符）", "").Password(true)
	run := primary(label, nil)
	run.OnClick(func() {
		s, err := a.snapshot()
		if err != nil {
			a.fail(err)
			return
		}
		revision := a.revision
		prior := get[string](s.Items, trustKey)
		password := pass.Text()
		if len([]rune(password)) < 8 {
			a.fail(errors.New("备份密码至少需要 8 个字符"))
			return
		}
		if !restore {
			task(a, "正在生成加密备份…", run, func(ctx context.Context) (string, error) {
				b, err := backup.Seal(s.scope().Describe(s.scope().SelectRecords(s.Items)), password)
				if err != nil {
					return "", err
				}
				return a.writeDocument(ctx, "sshsail-", ".ssbak", b)
			}, func(name string) { a.backups(); a.success("已导出 · " + name) })
			return
		}
		task(a, "正在读取备份…", run, func(ctx context.Context) (backup.Records, error) {
			file, e := a.readDocument(backup.MaxSize)
			if e != nil {
				return nil, e
			}
			raw, e := app.OpenArchiveInPlace(file.data, password)
			if e != nil {
				return nil, e
			}
			selected := s.scope().SelectRecords(raw)
			if len(selected) == 0 {
				return nil, errors.New("没有可恢复的记录")
			}
			return selected, checkItems(selected)
		}, func(items backup.Records) {
			a.confirm("恢复备份", fmt.Sprintf("将恢复 %d 条记录，包含 %d 台主机。同名记录将被替换，其他本地记录保留。", len(items), len(keys(items, "host"))), "恢复", func() {
				if revision != a.revision {
					a.fail(errors.New("本地数据已更改，请重新读取备份"))
					return
				}
				maps.Copy(s.Items, items)
				s.Base = nil
				if a.commitBackup(s, prior) {
					a.backups()
					a.success("已恢复备份")
				}
			})
		})
	})
	a.show(label, a.backups, scroll(tile(pass, hint("仅处理在「备份内容」中选中的项目。")), run))
}

func (a *phone) autoSync() {
	a.win.After(5*time.Minute, a.autoSync)
	if !a.Auto || (!a.rootPage && a.active == nil) || a.background || a.locked || a.busy || a.syncing || a.doc.OverlayOpen() || a.Sync.target().Kind == "" {
		return
	}
	a.runCloud("auto", a.Sync)
}
func (a *phone) runCloud(mode string, c config) {
	if a.syncing || a.busy {
		a.info("正在处理，请稍候")
		return
	}
	s, err := a.snapshot()
	if err != nil {
		a.fail(err)
		return
	}
	automatic := mode == "auto"
	if automatic {
		mode = "sync"
	}
	current := a.page
	prior := get[string](s.Items, trustKey)
	active := s.Sync.target().ID == c.target().ID
	if !active {
		s.Base = nil
	}
	s.Sync = c
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	revision := a.revision
	a.syncing = true
	if !automatic {
		a.info("正在处理…")
	}
	client := a.cloudConnection(ctx, s, &c, &revision)
	go func() {
		defer cancel()
		next, err := client.transfer(ctx, mode)
		a.Post(func() {
			a.syncing = false
			visible := current.Err() == nil && !a.locked
			if err != nil {
				if visible {
					a.fail(err)
				}
				return
			}
			if mode == "test" || !active {
				if visible {
					if mode == "test" {
						a.success("连接成功")
					} else {
						a.success("已备份到云端")
					}
				}
				return
			}
			commit := func() {
				if a.revision != revision || a.locked || automatic && !a.rootPage && a.active == nil {
					if visible {
						a.fail(errors.New("本地配置已更改，请再次同步"))
					}
					return
				}
				next.Sync.Password = c.Password
				next.LastSync = "上次同步 " + time.Now().Format("2006-01-02 15:04")
				if a.commitBackup(next, prior) {
					if visible && !automatic {
						a.backups()
						a.success("操作完成")
					} else if visible && a.back == nil {
						a.home()
					}
				}
			}
			if mode == "restore" {
				if visible {
					a.confirm("从云端恢复", "将以云端的同名记录替换本机内容，其他记录保留。", "恢复", commit)
				}
			} else {
				commit()
			}
		})
	}()
}

func (a *phone) cloudConnection(ctx context.Context, s state, c *config, revision *uint64) cloudClient {
	client := cloudClient{s: s, trust: a.syncTrustPath(*c)}
	client.challenge = func(msg string) error { return a.ask(ctx, "请核实备份主机指纹", msg, "信任并保存") }
	client.saveToken = func(value string) error {
		result := make(chan error, 1)
		if !a.Post(func() {
			next := a.state
			if next.Sync.target().ID == c.target().ID && next.Sync.Password == c.Password {
				next.Sync.Password = value
			} else {
				i := slices.IndexFunc(next.Others, func(v config) bool { return v.target().ID == c.target().ID && v.Password == c.Password })
				if i < 0 {
					result <- errors.New("授权已变更，请重新授权")
					return
				}
				next.Others = slices.Clone(next.Others)
				next.Others[i].Password = value
			}
			same := a.revision == *revision
			if !a.save(next) {
				result <- errors.New("无法保存授权")
				return
			}
			if same {
				*revision = a.revision
			}
			c.Password = value
			result <- nil
		}) {
			return context.Canceled
		}
		select {
		case e := <-result:
			return e
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return client
}
