package mobile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
)

func (a *phone) backups() {
	cfg := a.Sync
	endpoint := field("WebDAV 文件地址", cfg.URL)
	user := field("用户名", cfg.User)
	password := field("WebDAV 密码", cfg.Password).Password(true)
	pass := field("备份密码（至少 8 个字符）", cfg.Pass).Password(true)
	include := ui.Switch("包含登录凭据和私钥", cfg.Private)
	run := primary("立即同步", nil).FillWidth()
	export, restore := button("导出备份", nil).Grow(1), button("导入备份", nil).Grow(1)
	controls := col(run, row(export, restore))
	read := func() state {
		s := a.state
		s.Sync = config{endpoint.Text(), user.Text(), password.Text(), pass.Text(), include.Checked()}
		if cfg.URL != s.Sync.URL || cfg.User != s.Sync.User || cfg.Private != s.Sync.Private {
			s.Base = nil
		}
		return s
	}
	run.OnClick(func() {
		s := read()
		task(a, "正在同步…", controls, func(ctx context.Context) (state, error) {
			return syncState(ctx, s)
		}, func(s state) {
			if a.save(s) {
				a.backups()
				a.info("已同步")
			}
		})
	})
	export.OnClick(func() {
		s := read()
		task(a, "正在生成加密备份…", controls, func(ctx context.Context) (string, error) {
			data, e := backup.Seal(selected(s.Items, s.Sync.Private), s.Sync.Pass)
			if e != nil {
				return "", e
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			f, e := a.pick("sshsail-" + time.Now().Format("20060102-150405") + ".ssbak")
			if e != nil {
				return "", e
			}
			_, e = f.Write(data)
			if closeErr := f.Close(); e == nil {
				e = closeErr
			}
			return f.Name(), e
		}, func(name string) { a.info("已导出 · " + name) })
	})
	restore.OnClick(func() {
		s := read()
		if len([]rune(s.Sync.Pass)) < 8 {
			a.fail(errors.New("请先填写备份密码"))
			return
		}
		task(a, "正在读取备份…", controls, func(context.Context) (backup.Records, error) {
			f, e := a.pick("")
			if e != nil {
				return nil, e
			}
			defer f.Close()
			data, e := backup.Read(f)
			if e != nil {
				return nil, e
			}
			items, e := backup.Open(data, s.Sync.Pass)
			if e != nil {
				return nil, e
			}
			items = selected(items, s.Sync.Private)
			if len(items) == 0 {
				return nil, errors.New("没有可导入的记录")
			}
			return items, checkItems(items)
		}, func(items backup.Records) {
			a.confirm("导入加密备份", fmt.Sprintf("共 %d 条记录，包含 %d 台主机。同名记录将被替换，其他本地记录保留。", len(items), len(keys(items, "host"))), "导入", func() {
				a.change(func(r backup.Records) error { maps.Copy(r, items); return nil }, a.home)
			})
		})
	})
	a.show("备份和同步", a.settings, scroll(
		tile(title("加密备份"), pass, include, hint("支持主机、目录、普通指令和文本笔记。手机上的信任记录仅在本机使用。")),
		tile(title("WebDAV"), endpoint, hint("例如 https://example.com/SshSail/data.ssbak"), user, password),
		controls, hint("同步会合并本机和云端记录。遇到冲突时停止，不覆盖双方修改。")))
}
