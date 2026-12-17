package app

import (
	"context"
	"crypto/rand"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const notebookPageID = "notebook"

type notebookTab struct {
	tab
	book, section, pageID  string
	content, sidebar, page *ui.Element
	selector, query, title *ui.Element
	pages                  *ui.VirtualListView
	pageIDs                []string
	pagesHeader            *ui.Element
	filter                 string
	x, y, zoom             float32
}

func (a *workspace) isNotebookTab(t *tab) bool {
	return a.notes != nil && a.notes.notebook != nil && t == &a.notes.notebook.tab
}

func (a *workspace) notebookVisible() bool {
	return a.page == notebookPageID && a.notes != nil && a.notes.notebook != nil
}

func (n *notesView) defaultSection(book string) string {
	for _, name := range n.lib.Folders {
		if folderParent(name) == book && book != "" {
			return name
		}
	}
	if book == "" {
		for _, name := range n.lib.Folders {
			if folderDepth(name) == 2 {
				return name
			}
		}
		book = n.a.tr("我的笔记")
	}
	return book + "/" + n.a.tr("常规")
}

func (n *notesView) newNotebookPage(folder string, session *tab) string {
	if !n.flush() {
		return ""
	}
	if folderDepth(folder) < 2 {
		folder = n.defaultSection(folder)
	}
	now := time.Now()
	note := libraryNote{ID: rand.Text(), Title: n.a.tr("无标题笔记"), Folder: folder, Updated: now.UTC(), Canvas: true}
	if session != nil {
		note.Title = now.Format(time.DateTime)
		note.LocalTerminal = session.profile == nil
		if session.profile != nil {
			note.Hosts = []string{session.profile.Name}
		}
	}
	if !n.change(func(l *noteLibrary) error {
		l.addNotebookPage(note)
		return nil
	}) {
		return ""
	}
	n.revealFolder(folder)
	return note.ID
}

func (l *noteLibrary) addNotebookPage(note libraryNote) {
	folder := note.Folder
	book := folderParent(folder)
	for _, f := range []string{book, folder} {
		if !l.folderExists(f) {
			l.Folders = append(l.Folders, f)
		}
	}
	note.Order = max(note.Order, l.nextNotebookOrder(folder))
	l.Notes = append(l.Notes, note)
}

func (l *noteLibrary) nextNotebookOrder(folder string) int {
	order := 0
	for _, other := range l.Notes {
		if other.Folder == folder {
			order = max(order, other.Order+1)
		}
	}
	return order
}

func (n *notesView) openNotebook(id string) {
	a := n.a
	if n.dialog != nil || !n.flush() {
		return
	}
	if n.notebook != nil {
		if !a.notebookVisible() {
			a.showPage(notebookPageID, n.notebook.content)
		}
		if id != "" || n.canvas == nil {
			if id == "" {
				id = n.notebook.pageID
			}
			n.chooseNotebookPage(id)
		}
		return
	}
	n.notebook = &notebookTab{sidebar: ui.Column().Gap(5).FillWidth().Padding(2),
		page: ui.Column().Fill().Gap(6), selector: ui.Box().Width(230)}
	window := n.notebook
	window.pagesHeader = ui.Box().FillWidth()
	window.pages = ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: 33}, func(i int) *ui.Element {
		id := window.pageIDs[i]
		label := n.displayTitle(n.lib.Notes[n.lib.index(id)])
		return ui.Row(ui.Text(label).Clip().Grow(1)).Height(33).Padding(0, 8).FillWidth()
	})
	window.pages.OnSelection(func(keys []int) {
		if len(keys) == 1 && keys[0] >= 0 && keys[0] < len(window.pageIDs) {
			n.chooseNotebookPage(window.pageIDs[keys[0]])
		}
	})
	bookAdd := iconButton("folder-add", a.tr("新建笔记本"), func() { n.notebookFolder(false, false) })
	bookImport := iconButton("import", a.tr("导入笔记本"), func() { n.notebookArchive(false) })
	bookExport := iconButton("export", a.tr("导出笔记本"), func() { n.notebookArchive(true) })
	n.status = ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	header := ui.Row(window.selector, bookAdd, bookImport, bookExport).Gap(8).FillWidth()
	window.query = ui.TextInput("").Height(34).FillWidth().Placeholder(a.tr("搜索页面")).Label(a.tr("搜索页面")).
		OnChange(func(q string) { window.filter = strings.TrimSpace(q); n.renderNotebookSidebar() })
	side := ui.Column(window.query, ui.ScrollView(window.sidebar).Height(180).FillWidth(),
		window.pagesHeader, window.pages.Element.Grow(1).FillWidth()).Width(224).FillHeight().Gap(6)
	body := ui.Column(n.status, ui.Row(side, rule(), window.page.Grow(1)).Grow(1).FillWidth().Gap(10)).Fill().Gap(4)
	window.content = ui.Column(header, body.Grow(1)).Gap(8).Padding(12).Fill().Clip()
	a.tabs = append(a.tabs, &window.tab)
	a.showPage(notebookPageID, window.content)
	if id == "" {
		for _, v := range n.lib.Notes {
			if v.Canvas {
				id = v.ID
				break
			}
		}
	}
	n.chooseNotebookPage(id)
}

func (n *notesView) suspendNotebook() {
	if c := n.canvas; c != nil {
		n.notebook.x, n.notebook.y, n.notebook.zoom = c.x, c.y, c.zoom
		c.close()
		n.canvas, n.notebook.title = nil, nil
		n.notebook.page.Children()
	}
}

func (n *notesView) closeNotebook() {
	n.suspendNotebook()
	n.notebook, n.status = nil, nil
	if n.a.page == notebookPageID {
		n.restore("")
	}
	n.a.releaseIdleNotes()
}

func (n *notesView) chooseNotebookPage(id string) {
	if n.notebook == nil || !n.flush() {
		return
	}
	if n.canvas != nil && n.canvas.id == id {
		return
	}
	if n.canvas != nil {
		n.canvas.close()
		n.canvas = nil
	}
	window, a := n.notebook, n.a
	if window.pageID != id {
		window.x, window.y, window.zoom = 0, 0, 0
	}
	window.pageID = id
	previousSection := window.section
	n.restore(id)
	window.title = nil
	window.page.Background(ui.Color{})
	if n.base.ID == "" || !n.base.Canvas {
		window.pageID = ""
		window.page.Children(ui.Box(ui.WrappedText(a.tr("新建或选择一个页面")).Muted()).Center().Fill().Grow(1))
		n.renderNotebookSidebar()
		return
	}
	window.section, window.book = n.base.Folder, folderParent(n.base.Folder)
	canvas, err := n.newCanvas(id, false)
	if err != nil {
		n.messageError(a.tr(err.Error()))
		window.page.Children()
		n.renderNotebookSidebar()
		return
	}
	n.canvas = canvas
	if window.zoom > 0 {
		canvas.x, canvas.y, canvas.zoom = window.x, window.y, window.zoom
	}
	selectNote := func() bool {
		if n.base.ID != id {
			if !n.flush() {
				return false
			}
			n.restore(id)
		}
		return n.base.ID == id
	}
	title := ui.TextInput(n.base.Title).Label(a.tr("页面名称")).Grow(1).
		OnChange(func(value string) {
			if selectNote() {
				n.draft.Title = value
				n.changed()
			}
		})
	window.title = title
	action := func(icon, label string, run func()) *ui.Element {
		return iconButton(icon, a.tr(label), func() {
			if selectNote() {
				run()
			}
		})
	}
	rename := ui.Row(title, action("file-link", "关联主机或目录", n.associate),
		action("folder-move", "移动页面", n.moveNote), action("trash", "删除", n.remove)).Gap(5).FillWidth()
	canvas.pageArea = window.page
	window.page.Children(rename, canvas.content().Grow(1))
	canvas.paintPageColor()
	if window.section != previousSection || !slices.Contains(window.pageIDs, id) {
		n.renderNotebookSidebar()
	} else {
		window.pages.SetSelectedKeys(slices.Index(window.pageIDs, id))
	}
}

func (n *notesView) renderNotebookSidebar() {
	window := n.notebook
	if window == nil {
		return
	}
	a := n.a
	var books []string
	for _, f := range n.lib.Folders {
		if folderDepth(f) == 1 {
			books = append(books, f)
		}
	}
	slices.Sort(books)
	if !slices.Contains(books, window.book) {
		window.book, window.section = "", ""
		if len(books) > 0 {
			window.book = books[0]
		}
	}
	if len(books) == 0 {
		window.selector.Children(ui.Text(a.tr("暂无笔记本")).Muted())
		window.sidebar.Children(ui.WrappedText(a.tr("新建笔记本后添加分区和页面")).Muted())
		window.pagesHeader.Children()
		window.pages.SetCount(0, false)
		return
	}
	picker := ui.Select(books, slices.Index(books, window.book)).FillWidth().Label(a.tr("选择笔记本"))
	picker.OnSelect(func(i int) {
		if !n.flush() {
			picker.SetSelected(slices.Index(books, window.book))
			return
		}
		window.book, window.section = books[i], ""
		n.chooseNotebookPage("")
	})
	window.selector.Children(picker)
	heading := func(title string, actions ...*ui.Element) *ui.Element {
		return ui.Row(append([]*ui.Element{ui.Text(a.tr(title)).Bold().Grow(1)}, actions...)...).Height(33).Gap(4).FillWidth()
	}
	sideButton := func(icon, label string, fn func()) *ui.Element {
		return iconButton(icon, a.tr(label), fn).Size(26, 28)
	}
	rows := []*ui.Element{heading("分区",
		sideButton("plus", "新建分区", func() { n.notebookFolder(true, false) }),
		sideButton("edit", "重命名笔记本", func() { n.notebookFolder(false, true) }),
		sideButton("trash", "删除笔记本", func() { n.removeFolder(window.book) }))}
	var sections []string
	for _, folder := range n.lib.Folders {
		if folderParent(folder) == window.book {
			sections = append(sections, folder)
		}
	}
	slices.Sort(sections)
	if !slices.Contains(sections, window.section) {
		window.section = ""
		if len(sections) > 0 {
			window.section = sections[0]
		}
	}
	row := func(label string, selected bool, action func()) *ui.Element {
		el := ui.Row(ui.Text(label).Clip().Grow(1)).Height(32).Padding(0, 8).FillWidth().Radius(6).OnClick(action).Label(label)
		if selected {
			el.Background(a.cfg.colorTheme().Raised)
		}
		return el
	}
	for _, section := range sections {
		el := row(path.Base(section), window.section == section, func() {
			if n.flush() {
				window.section = section
				n.chooseNotebookPage("")
			}
		})
		if section == window.section {
			el.Append(sideButton("edit", "重命名分区", func() { n.notebookFolder(true, true) }),
				sideButton("trash", "删除分区", func() { n.removeFolder(section) }))
		}
		rows = append(rows, el)
	}
	window.sidebar.Children(rows...)
	window.pagesHeader.Children(ui.Separator(), heading("页面", sideButton("plus", "新建页面", func() {
		folder := window.section
		if folder == "" {
			folder = window.book
		}
		if id := n.newNotebookPage(folder, nil); id != "" {
			window.filter = ""
			window.query.SetText("")
			n.chooseNotebookPage(id)
		}
	})))
	var notes []libraryNote
	for _, page := range n.lib.Notes {
		if !page.Canvas || page.Folder != window.section || !strings.Contains(strings.ToLower(n.displayTitle(page)), strings.ToLower(window.filter)) {
			continue
		}
		notes = append(notes, page)
	}
	slices.SortStableFunc(notes, func(a, b libraryNote) int { return a.Order - b.Order })
	window.pageIDs = window.pageIDs[:0]
	for _, note := range notes {
		window.pageIDs = append(window.pageIDs, note.ID)
	}
	opts := ui.VirtualListOptions{Count: len(notes), EstimatedHeight: 33, Name: func(i int) string {
		return n.displayTitle(n.lib.Notes[n.lib.index(window.pageIDs[i])])
	}}
	if window.filter == "" {
		opts.Reorder = n.reorderNotebookPages
	}
	window.pages.SetOptions(opts)
	if window.pageID != "" {
		if at := slices.Index(window.pageIDs, window.pageID); at >= 0 {
			window.pages.SetSelectedKeys(at)
		}
	}
}

func (n *notesView) reorderNotebookPages(indices []int, before int) {
	if !n.flush() || len(indices) != 1 {
		return
	}
	ordered := slices.Clone(n.notebook.pageIDs)
	i := indices[0]
	if i < 0 || i >= len(ordered) || before < 0 || before > len(ordered) || before == i || before == i+1 {
		return
	}
	id := ordered[i]
	ordered = slices.Delete(ordered, i, i+1)
	if before > i {
		before--
	}
	ordered = slices.Insert(ordered, before, id)
	if n.change(func(l *noteLibrary) error {
		for order, id := range ordered {
			if i := l.index(id); i >= 0 && l.Notes[i].Folder == n.notebook.section {
				l.Notes[i].Order = order
			}
		}
		return nil
	}) {
		n.renderNotebookSidebar()
	}
}

func (n *notesView) notebookFolder(section, rename bool) {
	window, a := n.notebook, n.a
	if window == nil || !n.flush() {
		return
	}
	parent, old, title := "", "", "新建笔记本"
	if section {
		parent, title = window.book, "新建分区"
	}
	if rename {
		old, title = window.book, "重命名笔记本"
		if section {
			old, title = window.section, "重命名分区"
		}
	}
	initial := ""
	if old != "" {
		initial = path.Base(old)
	}
	field := ui.TextInput(initial).FloatingLabel(a.tr("名称")).FillWidth()
	msg := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	save := func() {
		name := strings.TrimSpace(field.Text())
		next := path.Join(parent, name)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\r\n\x00") || !validNoteFolder(next) {
			msg.SetText(a.tr("请输入有效名称")).Hidden(false)
			return
		}
		lib, err := changeNotes(n.file, func(l *noteLibrary) error {
			if old == next {
				return nil
			}
			if l.folderExists(next) {
				return errors.New("已存在同名分区或笔记本")
			}
			if old != "" {
				return l.moveFolder(old, next, false)
			}
			l.Folders = append(l.Folders, next)
			return nil
		})
		if err != nil {
			msg.SetText(a.tr(err.Error())).Hidden(false)
			return
		}
		n.lib = lib
		if section {
			window.section = next
		} else {
			window.book, window.section = next, ""
		}
		a.doc.CloseDialog()
		if old == "" {
			n.chooseNotebookPage("")
		} else {
			n.restore(n.base.ID)
			if n.base.Canvas {
				window.section = n.base.Folder
			}
			n.renderNotebookSidebar()
		}
		a.refreshControlRows()
	}
	field.OnSubmit(save)
	a.showDialog(ui.Dialog(a.tr(title), ui.Column(field, msg).FillWidth(),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(380), nil)
}

func (n *notesView) openCompactCanvas(note libraryNote) {
	a := n.a
	if n.canvas != nil && n.canvas.id == note.ID {
		n.suspendNotebook()
	}
	c, err := n.newCanvas(note.ID, true)
	if err != nil {
		n.messageError(a.tr(err.Error()))
		return
	}
	if n.compact != nil {
		n.compact.close()
	}
	n.compact = c
	n.restore(note.ID)
	title := ui.TextInput(note.Title).Label(a.tr("页面名称")).Placeholder(a.tr("页面名称")).FillWidth().
		OnChange(func(value string) { n.draft.Title = value; n.changed() })
	c.pageArea = ui.Column(title, c.content().Grow(1)).Fill().Gap(6)
	a.showSessionNotePanel(c.pageArea)
	c.paintPageColor()
	if len(c.page.Blocks) == 0 {
		c.insert(notebookBlock{Kind: "text", X: 20, Y: 20, Width: 280, Height: 112}, true)
	} else {
		c.layout()
	}
}

func (a *workspace) releaseIdleNotes() {
	if n := a.notes; n != nil && (!a.hostPanelOpen || !a.notesExpanded) {
		n.searchNotebook("")
		if n.notebook == nil && n.dialog == nil && a.noteOwner == nil && !n.dirty {
			a.notes = nil
		}
	}
}

func (n *notesView) searchNotebook(query string) {
	a := n.a
	query = strings.TrimSpace(query)
	if query == n.searchQuery {
		return
	}
	if n.searchStop != nil {
		n.searchStop()
		n.searchStop = nil
	}
	n.searchQuery, n.searchHits = query, nil
	if query == "" || !n.usesNotebook() || a.app == nil || a.w == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop := a.w.After(180*time.Millisecond, func() {
		notes := slices.Clone(n.lib.Notes)
		go func() {
			matches := noteSearch(query)
			hits := make(map[string]bool)
			for _, note := range notes {
				if ctx.Err() != nil {
					return
				}
				if !note.Canvas || matches(note) {
					continue
				}
				if p, err := readNotebookPage(n.file, note.ID); err == nil {
					note.Body = p.text()
					if matches(note) {
						hits[note.ID] = true
					}
				}
			}
			a.post(func() {
				if ctx.Err() != nil || a.notes != n {
					return
				}
				cancel()
				n.searchStop, n.searchHits = nil, hits
				if i := slices.IndexFunc(a.controlRows, func(r controlRow) bool {
					return r.kind == sectionSearchRow && r.section == notesSection
				}); i >= 0 {
					a.refreshSearchResults(i)
				}
			})
		}()
	})
	n.searchStop = func() { stop(); cancel() }
}

func (n *notesView) notebookEvent(e fego.Event) bool {
	switch e.Kind {
	case fego.KeyDown, fego.KeyUp, fego.TextPreedit:
		if n.a.hostPanel.ContainsFocus() || n.a.aiPane.ContainsFocus() {
			return false
		}
	}
	return n.canvas != nil && n.canvas.key(e)
}

func (a *workspace) layoutNotebook() {
	if n := a.notes; n != nil {
		if a.notebookVisible() && n.canvas != nil && !a.doc.OverlayOpen() {
			n.canvas.layoutToolbar()
			n.canvas.layoutPopup()
			if n.canvas.lastViewport != n.canvas.layer.Bounds() {
				n.canvas.layout()
			}
			n.canvas.fitTextBlocks()
			n.canvas.focusEditor()
			n.canvas.loadVisibleThumbnail()
		}
		if c := n.compact; c != nil && a.noteOwner != nil && !a.doc.OverlayOpen() {
			c.layoutToolbar()
			c.layoutPopup()
			if c.lastViewport != c.layer.Bounds() {
				c.layout()
			}
			c.fitTextBlocks()
			c.focusEditor()
			c.loadVisibleThumbnail()
		}
	}
}
