package mobile

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

type note = app.Note

func linkedNote(n note, h host) bool {
	return h.Name != "" && (slices.Contains(n.Hosts, h.Name) || h.Group != "" && slices.Contains(n.Groups, h.Group))
}

func (a *phone) notes()                  { a.noteList("", nil) }
func (a *phone) sessionNotes(s *session) { a.noteList("", s) }

func (a *phone) noteList(folder string, s *session) {
	name, back := "笔记", a.tools
	if s != nil {
		name, back = s.h.Name+" 的笔记", s.view
	} else if folder != "" {
		name, back = path.Base(folder), func() { a.noteList(parent(folder), nil) }
	}
	here := func() { a.noteList(folder, s) }
	add := func() {
		n := app.NewNote(a.Items, folder, "")
		if s != nil {
			n.Hosts = []string{s.h.Name}
			n.Title = time.Now().Format(time.DateTime)
		}
		a.noteForm(n, here)
	}
	search := ui.TextInput("").Placeholder("搜索标题和正文").Height(43).FillWidth()
	list := ui.Column().Fill().Gap(0)
	dirs := keys(a.Items, "folder")
	ids := keys(a.Items, "note")
	counts := map[string]int{}
	// Keep only list metadata in memory while browsing.
	var pages []note
	for _, id := range ids {
		n := get[note](a.Items, "note/"+id)
		if s != nil && !linkedNote(n, s.h) {
			continue
		}
		if folder != "" && n.Folder != folder && !strings.HasPrefix(n.Folder, folder+"/") {
			continue
		}
		for f := n.Folder; f != ""; f = parent(f) {
			if _, ok := counts[f]; !ok && !slices.Contains(dirs, f) {
				dirs = append(dirs, f)
			}
			counts[f]++
		}
		n.Document, n.Body = nil, ""
		pages = append(pages, n)
	}
	slices.Sort(dirs)
	slices.SortStableFunc(pages, func(a, b note) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		if a.Folder == b.Folder && a.Order != b.Order {
			return cmp.Compare(a.Order, b.Order)
		}
		if a.Folder != b.Folder {
			return cmp.Compare(a.Folder, b.Folder)
		}
		return b.Updated.Compare(a.Updated)
	})
	render := func(q string) {
		q = strings.ToLower(strings.TrimSpace(q))
		var folders []string
		if s == nil && q == "" {
			for _, f := range dirs {
				if parent(f) == folder {
					folders = append(folders, f)
				}
			}
		}
		var matches []note
		for _, n := range pages {
			if q == "" && s == nil && n.Folder != folder {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(n.Title), q) && !strings.Contains(strings.ToLower(get[note](a.Items, "note/"+n.ID).Text()), q) {
				continue
			}
			matches = append(matches, n)
		}
		if len(matches)+len(folders) == 0 {
			if q != "" {
				list.Children(hint("没有匹配的笔记").Padding(20))
				return
			}
			text := "暂无页面"
			if s != nil {
				text = "暂无关联笔记"
			}
			list.Children(col(title(text), primary("新增页面", add)).Padding(22).AlignItems(ui.Center))
			return
		}
		list.Children(virtual(len(matches)+len(folders), 62, func(i int) *ui.Element {
			if i < len(folders) {
				f := folders[i]
				kind := "笔记本"
				if folder != "" {
					kind = "分区"
				}
				open := row(app.MobileIcon("folder", 21, blue), treeText(path.Base(f), 16, ink, true).Grow(1), ui.Text(strconv.Itoa(counts[f])).Muted(), icon("进入", muted)).Height(56).Grow(1).OnClick(func() { a.noteList(f, nil) }).Label(f)
				menu := a.more(ui.MenuItem{Label: "重命名", Action: func() { a.noteFolder(f, folder, kind, here) }},
					ui.MenuItem{Label: "删除" + kind, Action: func() {
						a.confirm("删除"+kind, "删除「"+f+"」及其中的 "+strconv.Itoa(counts[f])+" 个页面？", "删除", func() {
							a.change(func(r backup.Records) error { return app.ChangeNoteFolder(r, f, "", "", true) }, here)
						})
					}})
				return col(row(open, menu).Height(60).Padding(0, 9, 0, 16).Gap(3), ui.Separator()).Gap(0)
			}
			n := matches[i-len(folders)]
			detail := n.Updated.Local().Format("2006-01-02 15:04")
			if n.Folder != "" && (q != "" || s != nil) {
				detail = n.Folder + "  ·  " + detail
			}
			if n.Pinned {
				detail = "置顶  ·  " + detail
			}
			if len(n.Hosts)+len(n.Groups) > 0 {
				detail += "  ·  已关联"
			}
			label := cmp.Or(n.Title, "无标题笔记")
			open := row(app.MobileIcon("notes", 20, muted), col(treeText(label, 15, ink, true), treeText(detail, 12, muted, false)).Gap(4).Grow(1)).Height(62).Grow(1).Label(label).OnClick(func() { a.editNote(n.ID, here) })
			return col(row(open, a.noteActions(matches, i-len(folders), label, q == "" && s == nil && folder != "", here)).Padding(0, 9, 0, 16).Height(62), ui.Separator()).Gap(0).Background(white).Radius(0)
		}))
	}
	search.OnChange(render)
	render("")
	var actions []*ui.Element
	if s == nil {
		var items []ui.MenuItem
		if parent(folder) == "" {
			kind := "笔记本"
			if folder != "" {
				kind = "分区"
			}
			items = append(items, ui.MenuItem{Label: "新增" + kind, Action: func() { a.noteFolder("", folder, kind, here) }})
		}
		if folder == "" {
			items = append(items, ui.MenuItem{Label: "导入笔记本", Action: func() { a.noteArchive(false) }}, ui.MenuItem{Label: "导出笔记本", Disabled: len(dirs) == 0 && len(pages) == 0, Action: func() { a.noteArchive(true) }})
		}
		if len(items) > 0 {
			actions = append(actions, a.more(items...))
		}
	}
	actions = append(actions, glyph("新增", add).Background(pale).Label("新增页面"))
	a.show(name, back, col(col(search).Padding(10, 14), list).Gap(0).Fill(), actions...)
}

func (a *phone) noteFolder(old, folder, kind string, back func()) {
	name, leaf := "新增"+kind, ""
	if old != "" {
		name, leaf = "重命名"+kind, path.Base(old)
	}
	input := field(kind+"名称", leaf)
	save := func() {
		if old != "" && strings.TrimSpace(input.Text()) == leaf {
			back()
			return
		}
		a.change(func(r backup.Records) error { return app.ChangeNoteFolder(r, old, folder, input.Text(), false) }, back)
	}
	input.OnSubmit(save)
	a.show(name, back, scroll(input, primary("保存", save)))
}

func (a *phone) noteActions(pages []note, at int, label string, reorder bool, back func()) *ui.Element {
	id := pages[at].ID
	items := []ui.MenuItem{
		{Label: "页面设置", Action: func() { a.noteForm(get[note](a.Items, "note/"+id), back) }},
		{Label: "关联主机或目录", Action: func() { a.noteLinks(id, back) }},
	}
	if reorder && len(pages) > 1 {
		move := func(label string, to int) {
			if to >= 0 && to < len(pages) && pages[at].Pinned == pages[to].Pinned {
				items = append(items, ui.MenuItem{Label: label, Action: func() {
					a.change(func(r backup.Records) error { return movePage(r, pages, at, to) }, back)
				}})
			}
		}
		move("上移", at-1)
		move("下移", at+1)
	}
	return a.more(append(items, ui.MenuItem{Label: "删除页面", Action: func() {
		a.confirm("删除页面", "确定删除「"+label+"」？", "删除", func() {
			a.change(func(r backup.Records) error {
				old := get[note](r, "note/"+id)
				delete(r, "note/"+id)
				app.PruneNoteAssets(r, note{}, old)
				return nil
			}, back)
		})
	}})...)
}

func movePage(r backup.Records, pages []note, at, to int) error {
	ordered := slices.Clone(pages)
	ordered[at], ordered[to] = ordered[to], ordered[at]
	for i, page := range ordered {
		if page.Order == i {
			continue
		}
		n := get[note](r, "note/"+page.ID)
		n.Order = i
		if err := app.StoreNote(r, n); err != nil {
			return err
		}
	}
	return nil
}

func (a *phone) noteForm(n note, back func()) {
	creating := a.Items["note/"+n.ID] == nil
	heading := "页面设置"
	if creating {
		heading = "新增页面"
	}
	name := field("页面标题", n.Title)
	sections := []string{n.Folder}
	for _, f := range keys(a.Items, "folder") {
		if strings.Count(f, "/") == 1 && f != n.Folder {
			sections = append(sections, f)
		}
	}
	folder := ui.Select(sections, 0).FloatingLabel("分区").Height(46).FillWidth().Hidden(!n.Canvas)
	pin := ui.Switch("置顶", n.Pinned).OnToggle(func(on bool) { n.Pinned = on })
	save := func() {
		n.Title = strings.TrimSpace(name.Text())
		if n.Title == "" {
			n.Title = "无标题笔记"
		}
		if dest := sections[folder.Selected()]; dest != n.Folder {
			n.Folder = dest
			n.Order = app.NewNote(a.Items, dest, "").Order
		}
		a.change(func(r backup.Records) error { return storeNote(r, n) }, func() {
			if creating {
				a.editNote(n.ID, back)
			} else {
				back()
			}
		})
	}
	name.OnSubmit(save)
	a.show(heading, back, scroll(tile(name, folder, pin).Gap(18), primary("保存", save)))
}

func (a *phone) noteLinks(id string, back func()) {
	n := get[note](a.Items, "note/"+id)
	var parts []*ui.Element
	for _, group := range []bool{true, false} {
		names, selected, label := keys(a.Items, "host"), &n.Hosts, "主机"
		if group {
			names, selected, label = hostFolders(a.Items), &n.Groups, "主机目录"
		}
		for _, v := range *selected {
			if !slices.Contains(names, v) {
				names = append(names, v)
			}
		}
		if len(names) == 0 {
			continue
		}
		parts = append(parts, title(label))
		for _, v := range names {
			parts = append(parts, ui.Checkbox(v, slices.Contains(*selected, v)).Height(42).OnToggle(func(on bool) {
				*selected = slices.DeleteFunc(*selected, func(x string) bool { return x == v })
				if on {
					*selected = append(*selected, v)
				}
			}))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, hint("暂无可关联的主机或目录"))
	}
	a.show("关联主机或目录", back, scroll(parts...), action("保存", func() {
		a.change(func(r backup.Records) error { return app.StoreNote(r, n) }, back)
	}))
}

func (a *phone) editNote(id string, back func()) {
	n := get[note](a.Items, "note/"+id).Page()
	if !n.Canvas {
		body := ui.TextArea(n.Body).Placeholder("输入笔记").Fill()
		a.show(n.Title, back, col(body).Padding(14).Fill(), action("保存", func() { n.Body = body.Text(); a.change(func(r backup.Records) error { return storeNote(r, n) }, back) }))
		return
	}
	slot, zoom := ui.Box().Fill(), ui.Box()
	leave := func(next func()) func() {
		return func() {
			if a.editor != nil {
				if !a.editor.Close() {
					return
				}
				a.editor = nil
			}
			next()
		}
	}
	reopen := func() { a.editNote(id, back) }
	a.show(cmp.Or(n.Title, "无标题笔记"), leave(back), slot, zoom, a.more(
		ui.MenuItem{Label: "页面设置", Action: leave(func() { a.noteForm(get[note](a.Items, "note/"+id), reopen) })},
		ui.MenuItem{Label: "关联主机或目录", Action: leave(func() { a.noteLinks(id, reopen) })}))
	m := &app.MobileNotebook{Items: a.Items, Browse: a.browse, Cloud: a.noteCloud}
	m.Read = func(limit int) (string, []byte, error) { d, err := a.readDocument(limit); return d.name, d.data, err }
	m.Write = func(ctx context.Context, name string, data []byte) error {
		_, err := a.saveDocument(ctx, name, data)
		return err
	}
	m.Save = func(previous, next note, assets backup.Records) error {
		key := "note/" + id
		if !bytes.Equal(a.Items[key], m.Items[key]) {
			return errors.New("页面已在其他位置修改")
		}
		s := a.state
		s.Items = maps.Clone(s.Items)
		maps.Copy(s.Items, assets)
		if err := app.StoreNote(s.Items, next); err != nil {
			return err
		}
		app.PruneNoteAssets(s.Items, next, previous)
		if !a.save(s) {
			return errors.New("笔记保存失败，请检查存储空间后重试")
		}
		m.Items = s.Items
		return nil
	}
	content, err := m.Open(a.page, a.Application, a.win, a.doc, a.documentView, n)
	if err != nil {
		a.fail(err)
		return
	}
	a.editor = m
	zoom.Children(m.Zoom())
	slot.Children(content)
}

func (a *phone) noteArchive(save bool) {
	if save {
		items := a.Items
		a.confirm("导出笔记本", "导出的 .ssnotes 文件包含所有笔记本和本地附件，文件未加密，请妥善保管。", "导出", func() {
			task(a, "正在导出…", nil, func(ctx context.Context) (string, error) {
				data, err := app.ExportNotebook(items)
				if err != nil {
					return "", err
				}
				return a.writeDocument(ctx, "SshSail-", ".ssnotes", data)
			}, func(string) { a.success("笔记本已导出") })
		})
		return
	}
	task(a, "请选择 .ssnotes 文件", nil, func(ctx context.Context) (document, error) { return a.readDocument(backup.MaxSize) }, func(d document) {
		a.change(func(r backup.Records) error { return app.ImportNotebook(r, d.data) }, func() { a.notes(); a.success("笔记本已导入") })
	})
}

func (a *phone) noteCloud(target string) (app.SyncTarget, string, app.NotebookObject) {
	configs := []config{a.Sync}
	if target != "" {
		configs = append(configs, a.Others...)
	}
	for _, cfg := range configs {
		p := cfg.target().WithRoute(a.Proxy)
		if p.Prepare() != nil || target != "" && p.NoteTarget() != target {
			continue
		}
		s := a.state
		s.Sync = cfg
		s.Items = maps.Clone(s.Items)
		rev := a.revision
		client := a.cloudConnection(a.page, s, &cfg, &rev)
		return p, cfg.Password, func(ctx context.Context, obj app.SyncTarget, method string, data []byte) ([]byte, error) {
			client.s.Sync.Target = obj
			raw, _, err := client.object(ctx, method, data, "")
			return raw, err
		}
	}
	return app.SyncTarget{}, "", nil
}
