package app

import (
	"context"
	"os"
	"path"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

// Search owns a separate directory reader. Typing filters the index already
// received; closing the dialog also interrupts an outstanding network read.
func (b *browser) searchTree() {
	a := b.app
	root, hidden := b.dir, b.hidden
	ctx, cancel := context.WithCancel(b.ctx)
	type match struct {
		name, parent string
		folder       bool
	}
	var index, matches []match
	search := ui.TextInput("").FloatingLabel(a.tr("名称")).FillWidth()
	loading := ui.Box().Size(24, 24).Busy(true)
	status := ui.Text("").FontSize(12).Muted()
	var list *ui.VirtualListView
	list = ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: 34}, func(i int) *ui.Element {
		m := matches[i]
		return ui.Column(ui.Text(m.name).FontSize(13).Clip(), ui.Text(m.parent).Muted().FontSize(11).Clip()).Height(34).Gap(0)
	})
	list.OnSubmit(func(i int) {
		if i < 0 || i >= len(matches) || !b.visible() {
			return
		}
		m := matches[i]
		a.doc.CloseDialog()
		b.filter.SetText("")
		b.filter.Hidden(true)
		dir := path.Join(root, m.parent)
		if m.folder {
			dir = path.Join(dir, m.name)
		} else {
			b.selectAfter = m.name
		}
		b.read(dir)
	})
	summary := ""
	update := func() {
		q := strings.ToLower(search.Text())
		matches = matches[:0]
		if q != "" {
			for _, m := range index {
				if strings.Contains(strings.ToLower(m.name), q) {
					matches = append(matches, m)
					if len(matches) == 5000 {
						break
					}
				}
			}
		}
		list.SetOptions(ui.VirtualListOptions{Count: len(matches), EstimatedHeight: 34, Name: func(i int) string { return matches[i].name }})
		list.SetSelectedKeys()
		if summary != "" {
			status.SetText(a.trf("显示%d个匹配项", len(matches)) + " · " + summary)
		}
	}
	search.OnChange(func(string) { update() })
	a.showDialog(ui.Dialog(a.tr("搜索子目录"), ui.Column(search, list.Element.FillWidth().Grow(1), ui.Row(loading, status).Gap(6)).Fill(), ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(530).Height(420), cancel)
	go func() {
		reader, err := openFileBrowserRemote(ctx, b.profile, b.shared)
		if err != nil {
			a.post(func() {
				if ctx.Err() == nil {
					loading.Busy(false).Hidden(true)
					status.TextColor(a.cfg.colorTheme().Danger).SetText(err.Error())
				}
			})
			return
		}
		stop := context.AfterFunc(ctx, func() { reader.Close() })
		defer func() {
			if stop() {
				reader.Close()
			}
		}()
		var batch []match
		flush := func() {
			if len(batch) == 0 || ctx.Err() != nil {
				return
			}
			part := batch
			batch = nil
			done := make(chan struct{})
			a.post(func() {
				defer close(done)
				if ctx.Err() == nil {
					index = append(index, part...)
					update()
				}
			})
			select {
			case <-ctx.Done():
			case <-done:
			}
		}
		s := sftpclient.Walk(ctx, reader, root, sftpclient.WalkOptions{Parallel: 3, MaxEntries: 200000, MaxDepth: 32,
			Skip: func(f os.FileInfo) bool {
				return f == nil || !validLeaf(f.Name()) || !hidden && strings.HasPrefix(f.Name(), ".")
			},
			Prune: func(p string) bool { return root == "/" && (p == "/proc" || p == "/sys" || p == "/dev") },
		}, func(found []sftpclient.Found) {
			for _, v := range found {
				batch = append(batch, match{v.Entry.Name, v.Dir, v.Entry.Mode.IsDir()})
			}
			if len(batch) >= 2048 {
				flush()
			}
		})
		flush()
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			loading.Busy(false).Hidden(true)
			if s.RootErr != nil {
				status.TextColor(a.cfg.colorTheme().Danger).SetText(s.RootErr.Error())
				return
			}
			summary = a.trf("已扫描%d项", s.Entries)
			if s.Truncated {
				summary += " · " + a.tr("已达到搜索上限")
			}
			if s.Failed > 0 {
				status.TextColor(a.cfg.colorTheme().Danger)
				summary += " · " + a.trf("%d个目录无法读取", s.Failed)
			}
			update()
		})
	}()
}
