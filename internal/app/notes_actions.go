package app

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
)

func (n *notesView) importMenu(folder string) []ui.MenuItem {
	return []ui.MenuItem{
		n.item("导入Markdown", func() { n.importFile(folder, false) }),
		n.item("链接Markdown文件", func() { n.importFile(folder, true) }),
		{Label: n.a.tr("链接Markdown文件夹"), Disabled: folderDepth(folder) >= maxFolderLevels, Action: func() { n.linkFolder(folder) }},
	}
}

func (n *notesView) libraryMenu() []ui.MenuItem {
	if n.usesNotebook() {
		return []ui.MenuItem{n.item("打开笔记本", func() { n.openNotebook("") }), n.item("刷新", n.reload)}
	}
	return append(n.importMenu(""), n.item("导出ZIP", func() { n.export(true) }), n.item("刷新", n.reload))
}

func (n *notesView) folderMenu(folder string) []ui.MenuItem {
	if n.usesNotebook() {
		return []ui.MenuItem{
			n.item("打开笔记本", func() { n.openNotebook("") }),
			{Label: n.a.tr("粘贴"), Disabled: n.copied == nil, Action: func() { n.paste(n.defaultSection(folder)) }},
			n.item("删除", func() { n.removeFolder(folder) }),
		}
	}
	items := []ui.MenuItem{
		{Label: n.a.tr("新建文件夹"), Disabled: folderDepth(folder) >= maxFolderLevels, Action: func() { n.folderDialog(folder, false) }},
		n.item("重命名", func() { n.folderDialog(folder, true) }),
		{Label: n.a.tr("粘贴"), Disabled: n.copied == nil, Action: func() { n.paste(folder) }},
	}
	items = append(items, n.importMenu(folder)...)
	return append(items, n.item("删除", func() { n.removeFolder(folder) }))
}

func (n *notesView) noteMenu(id string) []ui.MenuItem {
	i := n.lib.index(id)
	if i < 0 {
		return nil
	}
	action := func(label string, fn func()) ui.MenuItem {
		return n.item(label, func() {
			if !n.flush() {
				return
			}
			n.restore(id)
			if n.base.ID == "" {
				return
			}
			n.folder = n.base.Folder
			fn()
		})
	}
	pin := "置顶"
	if n.lib.Notes[i].Pinned {
		pin = "取消置顶"
	}
	items := []ui.MenuItem{
		action("复制", func() { copy := n.base; n.copied = &copy }),
		action(pin, func() {
			n.draft.Pinned = !n.base.Pinned
			n.dirty = true
			if n.flush() {
				n.build()
			}
		}),
		action("移动", n.moveNote), action("关联", n.associate),
	}
	if !n.usesNotebook() {
		items = append(items, action("导出Markdown", func() { n.export(false) }))
	}
	return append(items, action("删除", n.remove))
}

func (n *notesView) paste(folder string) {
	if n.copied == nil || !n.flush() {
		return
	}
	copy := *n.copied
	copy.Folder, copy.ID, copy.Link = folder, rand.Text(), ""
	copy.LocalTerminal, copy.Pinned = false, false
	copy.Updated = time.Now().UTC()
	title := copy.Title
	if title == "" {
		title = n.a.tr("无标题笔记")
	}
	base := n.a.trf("%s副本", title)
	if n.change(func(l *noteLibrary) error {
		if !l.folderExists(folder) {
			if !copy.Canvas || folderDepth(folder) != 2 || !l.folderExists(folderParent(folder)) {
				return errors.New("目标文件夹不存在")
			}
			l.Folders = append(l.Folders, folder)
		}
		used := map[string]bool{}
		for _, x := range l.Notes {
			if x.Folder == folder {
				used[x.Title] = true
				copy.Order = max(copy.Order, x.Order+1)
			}
		}
		copy.Title = base
		for suffix := 2; used[copy.Title]; suffix++ {
			copy.Title = base + " " + strconv.Itoa(suffix)
		}
		if copy.Canvas {
			page, err := readNotebookPage(n.file, n.copied.ID)
			if err != nil {
				return err
			}
			page.Revision = rand.Text()
			if err := writeNotebookPage(n.file, copy.ID, page); err != nil {
				return err
			}
		}
		l.Notes = append(l.Notes, copy)
		return nil
	}) {
		n.revealFolder(folder)
		n.restore(copy.ID)
		delete(n.a.controlQueries, notesSection)
		n.build()
	}
}

func (n *notesView) reload() {
	if !n.flush() {
		return
	}
	lib, err := readNoteLibrary(n.file)
	if err != nil {
		n.messageError(err.Error())
		return
	}
	n.lib = lib
	if n.compact != nil {
		id := n.compact.id
		n.compact.close()
		n.compact = nil
		if i := lib.index(id); i >= 0 && lib.Notes[i].forSession(n.a.noteSession()) {
			n.openCompactCanvas(lib.Notes[i])
		}
	} else if n.canvas != nil {
		id := n.canvas.id
		n.suspendNotebook()
		n.chooseNotebookPage(id)
	}
	n.a.renderSessionNotes()
	n.a.refreshActions()
	n.restore(n.base.ID)
	if !n.lib.folderExists(n.folder) {
		n.folder = ""
	}
	n.build()
	if !n.usesNotebook() {
		n.refreshLinks()
	}
}

func (n *notesView) folderDialog(old string, rename bool) {
	if !n.flush() {
		return
	}
	a := n.a
	name, title := "", "新建文件夹"
	if rename {
		if old == "" {
			return
		}
		name = path.Base(old)
		title = "重命名文件夹"
	}
	field := ui.TextInput(name).FloatingLabel(a.tr("文件夹名称")).FillWidth()
	body := ui.Column().FillWidth()
	if !rename && old != "" {
		body.Append(ui.Text(a.tr("上级文件夹") + " · " + old).Muted())
	}
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	ok := func() {
		parent := old
		if rename {
			parent = folderParent(old)
		}
		next := ""
		lib, err := changeNotes(n.file, func(l *noteLibrary) error {
			value := strings.TrimSpace(field.Text())
			if rename && value == path.Base(old) {
				next = old
				return nil
			}
			var e error
			if !rename {
				next, e = l.addFolder(parent, value)
				return e
			}
			if !validLeaf(value) || strings.ContainsAny(value, "/\\\r\n") {
				return errors.New("请输入有效的文件夹名称")
			}
			next = path.Join(parent, value)
			if l.folderExists(next) {
				return errors.New("文件夹已存在")
			}
			return l.moveFolder(old, next, false)
		})
		if err != nil {
			msg.SetText(a.tr(err.Error()))
			return
		}
		a.doc.CloseDialog()
		n.lib = lib
		n.folder = next
		delete(n.folded, parent)
		n.restore("")
		n.build()
	}
	field.OnSubmit(ok)
	a.showDialog(ui.Dialog(a.tr(title), body.Append(field, msg), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), ok)).Width(390), nil)
}
func (n *notesView) removeFolder(f string) {
	if !n.flush() || f == "" {
		return
	}
	a := n.a
	remove := func(all bool) {
		if !n.change(func(l *noteLibrary) error { return l.moveFolder(f, folderParent(f), all) }) {
			return
		}
		a.doc.CloseDialog()
		n.folder = folderParent(f)
		n.restore("")
		n.build()
	}
	if n.usesNotebook() {
		label := "笔记本「%s」"
		if folderDepth(f) == 2 {
			label = "分区「%s」"
		}
		detail := ui.WrappedText(a.tr("其中的页面也将删除。")).FillWidth()
		a.showDialog(a.deleteDialog(a.trf(label, path.Base(f)), detail, a.deleteButton(func() { remove(true) })).Width(430), nil)
		return
	}
	all := ui.Checkbox(a.tr("同时删除其中的笔记和子文件夹"), false)
	body := ui.Column(all, ui.Text(a.tr("未勾选时，笔记和子文件夹会移到上一级。"))).Gap(6)
	if n.lib.LinkedFolders[f] != "" {
		body.Append(ui.Button(a.tr("取消文件夹链接"), func() {
			if n.change(func(l *noteLibrary) error {
				root := l.LinkedFolders[f]
				if root == "" {
					return nil
				}
				delete(l.LinkedFolders, f)
				for i, entry := range l.Notes {
					if entry.Link == "" {
						continue
					}
					if rel, err := filepath.Rel(root, entry.Link); err == nil && filepath.IsLocal(rel) {
						l.Notes[i].Link = ""
						l.Notes[i].Updated = time.Now().UTC()
					}
				}
				return nil
			}) {
				a.doc.CloseDialog()
				n.restore(n.base.ID)
				n.build()
			}
		}))
	}
	a.showDialog(a.deleteDialog(a.trf("笔记文件夹「%s」", f), body, a.deleteButton(func() { remove(all.Checked()) })).Width(490), nil)
}
func (n *notesView) remove() {
	if !n.flush() {
		return
	}
	a := n.a
	orig := n.base
	a.showDialog(a.deleteDialog(a.trf("笔记「%s」", n.displayTitle(orig)), nil, a.deleteButton(func() {
		a.doc.CloseDialog()
		if n.change(func(l *noteLibrary) error {
			i := l.index(orig.ID)
			if i < 0 {
				return nil
			}
			if !l.Notes[i].Updated.Equal(orig.Updated) {
				return errors.New("笔记已更改，请刷新后重试")
			}
			l.ignoreLinked(l.Notes[i].Link)
			l.Notes = slices.Delete(l.Notes, i, i+1)
			return nil
		}) {
			n.restore("")
			n.build()
		}
	})).Width(390), nil)
}
func (n *notesView) moveNote() {
	a := n.a
	folders := slices.Clone(n.lib.Folders)
	slices.Sort(folders)
	label, title := "文件夹", "移动到文件夹"
	if n.base.Canvas {
		folders = slices.DeleteFunc(folders, func(f string) bool { return folderDepth(f) != 2 })
		label = "分区"
		title = "移动页面"
	} else {
		folders = append([]string{""}, folders...)
	}
	if len(folders) == 0 {
		return
	}
	names := slices.Clone(folders)
	if names[0] == "" {
		names[0] = a.tr("根目录")
	}
	choice := ui.Select(names, max(0, slices.Index(folders, n.draft.Folder))).FloatingLabel(a.tr(label)).FillWidth()
	a.showDialog(ui.Dialog(a.tr(title), choice, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), func() {
		n.draft.Folder = folders[choice.Selected()]
		n.dirty = true
		a.doc.CloseDialog()
		if n.flush() {
			n.revealFolder(n.base.Folder)
			n.build()
		}
	})).Width(400), nil)
}
func (n *notesView) associate() {
	a := n.a
	hosts, groups := slices.Clone(n.draft.Hosts), slices.Clone(n.draft.Groups)
	local := ui.Checkbox(a.tr("本地终端"), n.draft.LocalTerminal)
	rows := []*ui.Element{local}
	var linked *ui.Element
	if n.draft.Link != "" {
		linked = ui.Checkbox(a.tr("链接Markdown文件"), true).Tooltip(n.draft.Link)
		rows = append(rows, linked)
	}
	section := func(title string, values []string, selected *[]string) {
		if len(values) == 0 {
			return
		}
		rows = append(rows, ui.Text(a.tr(title)).Bold())
		for _, v := range values {
			rows = append(rows, ui.Checkbox(v, slices.Contains(*selected, v)).OnToggle(func(on bool) {
				if on && !slices.Contains(*selected, v) {
					*selected = append(*selected, v)
				} else if !on {
					*selected = slices.DeleteFunc(*selected, func(s string) bool { return s == v })
				}
			}))
		}
	}
	var names []string
	for _, p := range a.cfg.Hosts {
		names = append(names, p.Name)
	}
	section("主机", names, &hosts)
	section("目录", a.cfg.HostGroups, &groups)
	a.showDialog(ui.Dialog(a.tr("关联主机或目录"), ui.ScrollView(ui.Column(rows...).FillWidth().Gap(6)).Fill(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), func() {
		a.doc.CloseDialog()
		if linked != nil && !linked.Checked() {
			n.draft.Link = ""
		}
		n.draft.LocalTerminal = local.Checked()
		n.draft.Hosts, n.draft.Groups = hosts, groups
		n.dirty = true
		if n.flush() {
			n.build()
		}
	})).Width(400).Height(360), nil)
}
func (n *notesView) importFile(folder string, link bool) {
	if !n.flush() {
		return
	}
	a := n.a
	title := "导入Markdown"
	if link {
		title = "链接Markdown文件"
	}
	a.filePicker(a.tr(title), a.tr("打开"), "", false, func(p string) {
		var id string
		if n.change(func(l *noteLibrary) error { var e error; id, e = l.importNote(p, folder, link); return e }) {
			n.selectID(id)
		}
	}, zenity.FileFilter{Name: "Markdown", Patterns: []string{"*.md", "*.markdown", "*.mdown", "*.txt"}})
}
func (n *notesView) export(all bool) {
	if !n.flush() {
		return
	}
	var data []byte
	var err error
	file := noteFilename(n.draft.Title) + ".md"
	if all {
		data, err = n.lib.exportZIP()
		file = "notes.zip"
	} else {
		data = []byte(n.draft.Body)
	}
	if err != nil {
		n.messageError(err.Error())
		return
	}
	n.a.filePicker(n.a.tr("导出笔记"), n.a.tr("保存"), file, true, func(p string) {
		if err := writeAtomic(p, bytes.NewReader(data)); err != nil {
			n.messageError(err.Error())
		} else {
			n.setMessage(n.a.tr("已导出笔记"), SuccessColor(n.a.cfg.colorTheme().Background))
		}
	})
}

// Only user-linked Markdown roots are scanned. Never follow symbolic links.
type linkedDoc struct{ file, folder, body string }

func scanNoteFolder(root, folder string) ([]linkedDoc, error) {
	var docs []linkedDoc
	total := 0
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root && !e.IsDir() {
			return errors.New("请选择文件夹")
		}
		if p != root && e.IsDir() && strings.HasPrefix(e.Name(), ".") {
			return filepath.SkipDir
		}
		if !e.Type().IsRegular() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".md", ".markdown", ".mdown":
		default:
			return nil
		}
		body, err := readNoteFile(p)
		if err != nil {
			return err
		}
		total += len(body)
		if len(docs) >= 4096 || total > 32<<20 {
			return errors.New("关联目录超过4096篇笔记或32MiB")
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil {
			return err
		}
		target := path.Join(folder, filepath.ToSlash(rel))
		if folderDepth(target) > maxFolderLevels {
			return errors.New("文件夹最多支持五级")
		}
		docs = append(docs, linkedDoc{file: p, folder: target, body: body})
		return nil
	})
	return docs, err
}
func (l *noteLibrary) ignoreLinked(file string) {
	if file == "" {
		return
	}
	for _, root := range l.LinkedFolders {
		rel, err := filepath.Rel(root, file)
		if err == nil && filepath.IsLocal(rel) {
			if !slices.Contains(l.Ignored, file) {
				l.Ignored = append(l.Ignored, file)
			}
			return
		}
	}
}
func (l *noteLibrary) addLinked(docs []linkedDoc) {
	known := map[string]bool{}
	for _, n := range l.Notes {
		if n.Link != "" {
			known[n.Link] = true
		}
	}
	dirs := map[string]bool{}
	for _, f := range l.Folders {
		dirs[f] = true
	}
	for _, d := range docs {
		if known[d.file] || slices.Contains(l.Ignored, d.file) {
			continue
		}
		for f := d.folder; f != ""; f = folderParent(f) {
			if dirs[f] {
				break
			}
			l.Folders = append(l.Folders, f)
			dirs[f] = true
		}
		l.Notes = append(l.Notes, libraryNote{ID: rand.Text(), Folder: d.folder, Link: d.file, Title: strings.TrimSuffix(filepath.Base(d.file), filepath.Ext(d.file)), Body: d.body, Updated: time.Now().UTC()})
		known[d.file] = true
	}
}
func (n *notesView) fileActivity(delta int) {
	n.fileTasks += delta
	if n.fileMenu != nil {
		n.fileMenu.Busy(n.fileTasks > 0).Disabled(n.fileTasks > 0)
	}
}

func (n *notesView) linkFolder(parent string) {
	if !n.flush() {
		return
	}
	n.a.filePicker(n.a.tr("链接Markdown文件夹"), n.a.tr("打开"), "", false, func(root string) {
		name := filepath.Base(root)
		folder := path.Join(parent, name)
		n.fileActivity(1)
		go func() {
			docs, err := scanNoteFolder(root, folder)
			n.a.post(func() {
				n.fileActivity(-1)
				if err != nil {
					n.messageError(err.Error())
					return
				}
				if !n.flush() {
					return
				}
				if n.change(func(l *noteLibrary) error {
					if _, err := l.addFolder(parent, name); err != nil {
						return err
					}
					for _, v := range l.LinkedFolders {
						if v == root {
							return errors.New("文件夹已关联")
						}
					}
					if l.LinkedFolders == nil {
						l.LinkedFolders = map[string]string{}
					}
					l.LinkedFolders[folder] = root
					l.addLinked(docs)
					return nil
				}) {
					n.revealFolder(folder)
					n.build()
				}
			})
		}()
	}, zenity.Directory())
}
func (n *notesView) refreshLinks() {
	if n.scanning {
		return
	}
	snap := n.lib
	if len(snap.LinkedFolders) == 0 && !slices.ContainsFunc(snap.Notes, func(v libraryNote) bool { return v.Link != "" }) {
		return
	}
	n.scanning = true
	n.fileActivity(1)
	go func() {
		updates := map[string]string{}
		var scanned []linkedDoc
		var scanErr error
		for folder, root := range snap.LinkedFolders {
			items, e := scanNoteFolder(root, folder)
			if e != nil {
				scanErr = e
				continue
			}
			scanned = append(scanned, items...)
		}
		byFile := map[string]string{}
		for _, d := range scanned {
			byFile[d.file] = d.body
		}
		known := map[string]bool{}
		for _, x := range snap.Notes {
			if x.Link == "" {
				continue
			}
			known[x.Link] = true
			s, ok := byFile[x.Link]
			if !ok {
				var e error
				s, e = readNoteFile(x.Link)
				if e != nil {
					scanErr = e
					continue
				}
			}
			if s != x.Body {
				updates[x.ID] = s
			}
		}
		scanned = slices.DeleteFunc(scanned, func(d linkedDoc) bool { return known[d.file] || slices.Contains(snap.Ignored, d.file) })
		n.a.post(func() {
			n.scanning = false
			n.fileActivity(-1)
			if len(updates) > 0 || len(scanned) > 0 {
				if !n.flush() {
					return
				}
				if n.change(func(l *noteLibrary) error {
					for _, base := range snap.Notes {
						body, ok := updates[base.ID]
						if !ok {
							continue
						}
						i := l.index(base.ID)
						if i >= 0 && l.Notes[i].Updated.Equal(base.Updated) {
							l.Notes[i].Body = body
							l.Notes[i].Updated = time.Now().UTC()
						}
					}
					live := scanned[:0]
					for _, d := range scanned {
						for f, p := range l.LinkedFolders {
							if p == snap.LinkedFolders[f] && noteInFolder(d.folder, f) {
								live = append(live, d)
								break
							}
						}
					}
					l.addLinked(live)
					return nil
				}) {
					n.restore(n.base.ID)
					n.build()
				}
			}
			if scanErr != nil {
				n.messageError(scanErr.Error())
			}
		})
	}()
}
