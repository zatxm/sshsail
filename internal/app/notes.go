package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
	"go.uber.org/zap"
)

type noteRow struct {
	name, id, folder string
	depth            int
}
type sessionNoteFields struct {
	note        libraryNote
	title, body *ui.Element
	reader      noteReader
}

type sessionNoteEdit struct {
	input, button, row   *ui.Element
	formatColumns        int
	toolbar, previewArea *ui.Element
	preview              *ui.MarkdownPreviewView
}

const (
	defaultSessionNoteWidth = 400
	minSessionNoteWidth     = 260
)

func (a *workspace) sessionNoteWidth(workspaceWidth float32) float32 {
	width := a.preferredNoteWidth
	if width == 0 {
		width = defaultSessionNoteWidth
	}
	return min(workspaceWidth/2, max(minSessionNoteWidth, width))
}

func (a *workspace) updateSessionNoteWidth() {
	if width := a.sessionNoteWidth(a.body.Bounds().W); width > 0 && a.noteLayer.Bounds().W != width {
		a.noteLayer.Width(width)
	}
}

type notesView struct {
	a                             *workspace
	file                          string
	lib                           noteLibrary
	base, draft                   libraryNote
	copied                        *libraryNote
	folder                        string
	folded                        map[string]bool
	dirty, scanning, findOpen     bool
	fileTasks                     int
	fileMenu                      *ui.Element
	mode                          int
	timer                         func()
	dialog, title, editor, status *ui.Element
	preview                       *ui.MarkdownPreviewView
	sessionDetail                 *sessionNoteFields
	sessionEditing                *sessionNoteEdit
	notebook                      *notebookTab
	canvas, compact               *notebookCanvas
	searchQuery                   string
	searchHits                    map[string]bool
	searchStop                    func()
}

func (n *notesView) usesNotebook() bool { return filepath.Base(n.file) == notebookIndex }

func (a *workspace) openSessionNotes() {
	if a.noteOwner != nil {
		a.closeSessionNotes()
		return
	}
	if a.active == nil || a.active.term == nil || a.page != "" {
		return
	}
	// A tab switch can hide a draft after a failed save. Let its owner reopen and correct it.
	n := a.notes
	session := a.noteSession()
	linked := func(note libraryNote) bool {
		return (!n.usesNotebook() || note.Canvas) && note.forSession(session)
	}
	if n == nil || !n.dirty || !linked(n.draft) {
		n = a.loadNotes()
		if n == nil {
			return
		}
		if n.usesNotebook() && !slices.ContainsFunc(n.lib.Notes, linked) {
			if n.newNotebookPage("", session) == "" {
				return
			}
		} else if !slices.ContainsFunc(n.lib.Notes, linked) && !n.change(func(book *noteLibrary) error {
			// Another window may have created a note before we acquired the library lock.
			if slices.ContainsFunc(book.Notes, linked) {
				return nil
			}
			now := time.Now()
			note := libraryNote{ID: rand.Text(), Title: now.Format(time.DateTime), Updated: now.UTC(), LocalTerminal: session.profile == nil}
			if session.profile != nil {
				note.Hosts = []string{session.profile.Name}
			}
			book.Notes = append(book.Notes, note)
			return nil
		}) {
			return
		}
	}
	a.noteOwner = a.active
	a.renderSessionNotes()
}

func (a *workspace) closeSessionNotes() {
	if !a.notes.flush() && a.noteOwner == a.active && a.page == "" {
		return
	}
	a.hideSessionNotes()
}

func (a *workspace) hideSessionNotes() {
	a.endNoteResize()
	a.noteOwner, a.noteDrag = nil, false
	a.notes.sessionDetail = nil
	a.notes.sessionEditing = nil
	if n := a.notes; n.compact != nil {
		n.compact.close()
		n.compact = nil
	}
	a.noteLayer.Children().Hidden(true)
	a.releaseIdleNotes()
}

func (a *workspace) renderSessionNotes() {
	if a.noteOwner == nil || a.noteOwner != a.active {
		return
	}
	n := a.notes
	session := a.noteSession()
	if c := n.compact; c != nil {
		if i := n.lib.index(c.id); i >= 0 && n.lib.Notes[i].forSession(session) {
			return
		}
		c.close()
		n.compact = nil
	}
	if f := n.sessionDetail; f != nil {
		if i := n.lib.index(f.note.ID); i >= 0 && n.lib.Notes[i].forSession(session) {
			// Autosave must keep the current inputs, selection and undo history mounted.
			note := n.lib.Notes[i]
			if f.note.Title != note.Title {
				f.title.SetText(note.Title)
			}
			if f.note.Body != note.Body {
				f.body.SetText(note.Body)
			}
			f.note = note
			return
		}
		n.sessionDetail, n.sessionEditing = nil, nil
	}

	var linked []libraryNote
	for _, note := range n.lib.Notes {
		if (!n.usesNotebook() || note.Canvas) && note.forSession(session) {
			linked = append(linked, note)
		}
	}
	if len(linked) == 0 {
		a.hideSessionNotes()
		return
	}
	slices.SortStableFunc(linked, compareNoteTitles)
	open := func(i int) { n.openSessionNote(linked[i].ID) }
	list := ui.VirtualList(ui.VirtualListOptions{
		Count: len(linked), EstimatedHeight: 36, ScrollbarLeft: true,
		Name: func(i int) string { return n.displayTitle(linked[i]) },
	}, func(i int) *ui.Element {
		note := linked[i]
		title := n.displayTitle(note)
		row := ui.Row(ui.Text(title).Grow(1).Clip()).FillWidth().Height(36).Gap(6).Padding(0, 6)
		if note.Folder != "" {
			row.Append(ui.Text(note.Folder).Muted().FontSize(12).Clip())
		}
		return row.Append(glyph("right")).Label(a.trf("打开笔记：%s", title)).OnClick(func() { open(i) })
	})
	list.OnSubmit(open)
	a.showSessionNotePanel(list.Element.Fill())
}

func (n *notesView) openSessionNote(id string) {
	a := n.a
	if a.noteOwner == nil || a.noteOwner != a.active || n.dirty && n.draft.ID != id && !n.flush() {
		return
	}
	i := n.lib.index(id)
	if i < 0 || !n.lib.Notes[i].forSession(a.noteSession()) {
		a.renderSessionNotes()
		return
	}
	if note := n.lib.Notes[i]; note.Canvas {
		if n.flush() {
			n.openCompactCanvas(note)
		}
		return
	}
	f := &sessionNoteFields{note: n.lib.Notes[i]}
	note := f.note
	if n.dirty && n.draft.ID == id {
		note = n.draft
	}
	f.title = ui.TextInput(note.Title).Label(a.tr("标题")).Placeholder(a.tr("无标题笔记"))
	f.body = ui.TextArea(note.Body).Label(a.tr("笔记内容")).Fill()
	n.sessionDetail = f
	titleRow := n.sessionNoteRow(f, f.title, a.tr("修改标题"))
	bodyRow := n.sessionNoteRow(f, f.body, a.tr("修改正文"))
	a.showSessionNotePanel(ui.Column(titleRow, bodyRow.Grow(1)).Gap(6).Fill())
}

func (a *workspace) showSessionNotePanel(content *ui.Element) {
	a.closeMonitor()
	n := a.notes
	header := ui.Row().Gap(6).FillWidth()
	if n.sessionDetail != nil || n.compact != nil {
		header.Append(iconButton("back", a.tr("返回笔记列表"), func() {
			if n.compact != nil {
				if !n.flush() {
					return
				}
				n.compact.close()
				n.compact = nil
				a.renderSessionNotes()
				return
			}
			if n.finishSessionEdit() {
				n.sessionDetail = nil
				a.renderSessionNotes()
			}
		}).Size(26, 26))
	}
	header.Append(ui.Text(a.tr("笔记")).Bold().Grow(1),
		iconButton("close", a.tr("关闭笔记"), a.closeSessionNotes).Size(26, 26))
	a.updateSessionNoteWidth()
	a.noteLayer.Children(header, content).Hidden(false)
}

func (n *notesView) sessionNoteRow(owner *sessionNoteFields, input *ui.Element, label string) *ui.Element {
	a := n.a
	field := &sessionNoteEdit{input: input}
	input.Grow(1).ReadOnly(true).Border(a.cfg.colorTheme().Surface)
	input.OnChange(func(value string) {
		if n.sessionEditing != field || n.sessionDetail != owner {
			return
		}
		if !n.dirty {
			n.base, n.draft = owner.note, owner.note
		}
		if input == owner.title {
			n.draft.Title = value
		} else {
			n.draft.Body = value
		}
		n.changed()
	})
	field.button = iconButton("edit", label, func() {
		if n.sessionEditing != nil || n.dirty && n.draft.ID != owner.note.ID {
			if !n.finishSessionEdit() || n.sessionDetail != owner {
				return
			}
		}
		n.sessionEditing = field
		input.ReadOnly(false).Border(a.cfg.colorTheme().InputBorder)
		if field.toolbar != nil {
			n.layoutSessionFormats()
			field.toolbar.Hidden(false)
			input.SetText(owner.note.Body)
			field.preview = ui.MarkdownPreview(input.Text(), nil)
			field.previewArea.Children(field.preview.Fill()).Hidden(false)
		}
		if a.view != nil && field.button.ContainsFocus() {
			// The input is the tab stop immediately before its pencil.
			a.view.Event(fego.Event{Kind: fego.KeyDown, Key: "Tab", Shift: true})
		}
		field.button.Hidden(true)
	}).Size(26, 26)
	content := input
	if input == owner.body {
		content = ui.Stack(n.noteReaderCanvas(owner), input).Grow(1).FillHeight()
	}
	row := ui.Row(content, field.button).FillWidth().Gap(4)
	field.row = row
	if input == owner.body {
		row.AlignItems(ui.Start)
		field.toolbar = ui.Column().AlignItems(ui.Start).FillWidth().Hidden(true)
		field.previewArea = ui.Box().Height(110).FillWidth().Hidden(true)
		return ui.Column(field.toolbar, row.FillHeight(), field.previewArea).Gap(3).FillWidth()
	}
	input.OnSubmit(func() {
		if n.sessionEditing == field {
			n.finishSessionEdit()
		}
	})
	return row
}

func (n *notesView) finishSessionEdit() bool {
	if !n.flush() {
		return false
	}
	if field := n.sessionEditing; field != nil {
		if field.toolbar != nil {
			field.toolbar.Hidden(true).Children()
			field.formatColumns = 0
			field.previewArea.Hidden(true).Children()
			field.preview = nil
			n.sessionDetail.reader.width = 0
			field.input.SetText(n.sessionDetail.note.Body)
		}
		field.input.ReadOnly(true).Border(n.a.cfg.colorTheme().Surface)
		field.button.Hidden(false)
		n.sessionEditing = nil
	}
	return true
}

func (a *workspace) endNoteResize() {
	if a.noteResizing {
		a.noteResizing = false
		a.noteLayer.Refresh()
	}
	if a.noteResizeCursor {
		a.noteResizeCursor = false
		a.setNotebookCursor("")
	}
}

func (a *workspace) handleNoteResize(e fego.Event) bool {
	if a.noteOwner == nil || a.doc.OverlayOpen() || e.Kind == fego.PointerCancel || e.Kind == fego.Focus && !e.Focused {
		a.endNoteResize()
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove, fego.PointerUp:
	default:
		return false
	}
	terminal := a.noteOwner.term
	if !a.noteResizing && (a.panelDragging || a.noteDrag ||
		a.notes != nil && a.notes.compact != nil && a.notes.compact.drag.mode != "" ||
		terminal != nil && (terminal.dragging || terminal.mouse != term.MouseButtonNone)) {
		return false
	}
	scale := a.contentScale()
	r := a.noteLayer.Bounds()
	x, y := e.X/scale, e.Y/scale
	edge := x >= r.X && x < r.X+dividerHitWidth && y >= r.Y && y < r.Y+r.H
	if !a.noteResizing && !edge {
		a.endNoteResize()
		return false
	}
	if !a.noteResizeCursor {
		a.view.Event(fego.Event{Kind: fego.PointerMove, X: e.X, Y: e.Y})
		a.setTextCursor(false)
		a.setNotebookCursor(horizontalResizeCursor())
		a.noteResizeCursor = true
	}
	switch e.Kind {
	case fego.PointerDown:
		if e.Button != 1 {
			return false
		}
		a.noteResizing = true
		a.noteResizeOffset = x - r.X
		if a.notes != nil && a.notes.compact != nil {
			a.notes.compact.clickedAway = nil
		}
	case fego.PointerMove, fego.PointerUp:
		if !a.noteResizing {
			return e.Kind == fego.PointerMove
		}
		if e.Kind == fego.PointerUp && e.Button != 1 {
			return false
		}
		limit := a.body.Bounds().W / 2
		width := min(limit, max(minSessionNoteWidth, r.X+r.W-x+a.noteResizeOffset))
		if width > 0 && width != a.sessionNoteWidth(a.body.Bounds().W) {
			a.preferredNoteWidth = width
			a.updateSessionNoteWidth()
		}
		if e.Kind == fego.PointerUp {
			a.endNoteResize()
		}
	}
	return true
}

// The PTY receives pointer events directly. Let the top layer own hits and
// retain a selection drag until release, even if it crosses the layer edge.
func (a *workspace) handleNoteLayerPointer(e fego.Event) bool {
	if a.noteOwner == nil {
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove, fego.PointerUp, fego.PointerCancel, fego.Scroll:
	default:
		return false
	}
	t := a.noteOwner.term
	if t != nil && (t.dragging || t.mouse != term.MouseButtonNone) {
		return false
	}
	scale := a.contentScale()
	r := a.noteLayer.Bounds()
	x, y := e.X/scale, e.Y/scale
	var canvas *notebookCanvas
	if a.notes != nil {
		canvas = a.notes.compact
	}
	if !a.noteDrag && (canvas == nil || canvas.drag.mode == "") && (x < r.X || y < r.Y || x >= r.X+r.W || y >= r.Y+r.H) {
		return false
	}
	switch e.Kind {
	case fego.PointerDown:
		a.noteDrag = e.Button == 1
	case fego.PointerUp, fego.PointerCancel:
		a.noteDrag = false
	}
	a.setTextCursor(false)
	if canvas == nil || !canvas.pointer(e) {
		a.view.Event(e)
	}
	return true
}

func (n *notesView) displayTitle(note libraryNote) string {
	if strings.TrimSpace(note.Title) == "" {
		return n.a.tr("无标题笔记")
	}
	return note.Title
}

func (a *workspace) openPanelNotes() *notesView {
	n := a.loadNotes()
	if n == nil {
		return nil
	}
	a.setFilesExpanded(false)
	a.setHostPanel(true)
	a.panelSection, a.notesExpanded = notesSection, true
	n.searchNotebook(a.controlQueries[notesSection])
	n.build()
	a.refreshRail()
	if !n.usesNotebook() {
		n.refreshLinks()
	}
	return n
}

func (a *workspace) loadNotes() *notesView {
	if a.notes == nil {
		dir, e := dataDirectory()
		if e != nil {
			a.noticeError(e.Error())
			return nil
		}
		a.notes = &notesView{a: a, file: filepath.Join(dir, notebookIndex), folded: map[string]bool{}}
	}
	n := a.notes
	if !n.flush() {
		return nil
	}
	lib, e := readNoteLibrary(n.file)
	if e != nil {
		a.noticeError(e.Error())
		a.releaseIdleNotes()
		return nil
	}
	n.lib = lib
	n.restore(n.base.ID)
	if !lib.folderExists(n.folder) {
		n.folder = ""
	}
	return n
}

// Organizational edits apply immediately even to sessions opened in an old group.
func (a *workspace) noteSession() *tab {
	t := a.active
	if t != nil && t.profile != nil {
		if i := a.cfg.hostIndex(t.profile.Name); i >= 0 {
			return &tab{profile: &a.cfg.Hosts[i]}
		}
	}
	return t
}
func (n *notesView) restore(id string) {
	n.base = libraryNote{}
	if i := n.lib.index(id); i >= 0 {
		n.base = n.lib.Notes[i]
	}
	n.draft = n.base
}
func (n *notesView) message(s string)      { n.setMessage(s, n.a.cfg.colorTheme().Muted) }
func (n *notesView) messageError(s string) { n.setMessage(s, n.a.cfg.colorTheme().Danger) }
func (n *notesView) setMessage(s string, color ui.Color) {
	if n.status != nil {
		n.status.TextColor(color).SetText(s).Tooltip(s).Hidden(s == "")
	}
	if n.dialog == nil && !n.a.notebookVisible() && s != "" {
		n.a.setNotice(s, color)
	}
}
func (n *notesView) change(fn func(*noteLibrary) error) bool {
	if err := n.applyLibraryEdit(fn); err != nil {
		n.messageError(n.a.tr(err.Error()))
		return false
	}
	return true
}

func (n *notesView) applyLibraryEdit(fn func(*noteLibrary) error) error {
	lib, err := changeNotes(n.file, fn)
	if err != nil {
		return err
	}
	n.lib = lib
	n.a.renderSessionNotes()
	n.a.refreshActions()
	if n.a.notesExpanded {
		n.a.refreshControlRows()
	}
	return nil
}
func (n *notesView) flush() bool {
	if n.canvas != nil && !n.canvas.flush() || n.compact != nil && !n.compact.flush() {
		return false
	}
	if n.timer != nil {
		n.timer()
		n.timer = nil
	}
	if !n.dirty {
		return true
	}
	var saved libraryNote
	if !n.change(func(l *noteLibrary) error {
		var e error
		saved, e = l.saveDraft(n.base, n.draft, n.a.tr("冲突副本"))
		return e
	}) {
		return false
	}
	conflict := n.base.ID != saved.ID
	n.base, n.draft, n.dirty = saved, saved, false
	n.message("")
	if conflict {
		n.build()
		n.messageError(n.a.tr("笔记已被其他窗口或文件修改，当前编辑已保存为冲突副本"))
	}
	if n.a.notebookVisible() && !conflict {
		n.renderNotebookSidebar()
	}
	return true
}
func (n *notesView) changed() {
	n.dirty = true
	if n.timer != nil {
		n.timer()
	}
	if n.usesNotebook() && (n.a.app == nil || n.a.w == nil) {
		n.timer = nil
		return
	}
	n.timer = n.a.w.After(550*time.Millisecond, func() {
		n.timer = nil
		if n.flush() {
			n.paintPreview()
		}
	})
}
func (n *notesView) close() {
	n.searchNotebook("")
	if n.canvas != nil {
		n.canvas.close()
		n.canvas = nil
	}
	if n.compact != nil {
		n.compact.close()
		n.compact = nil
	}
	if n.flush() {
		return
	}
	data, err := json.Marshal(n.draft)
	if err == nil {
		f, e := os.CreateTemp(filepath.Dir(n.file), "recovered-note-*.json")
		err = e
		if e == nil {
			_, e = f.Write(data)
			err = errors.Join(e, f.Close())
		}
	}
	zap.L().Error("笔记保存失败，已尝试保留草稿", logError(err))
}

func (n *notesView) selectID(id string) {
	if !n.flush() {
		return
	}
	n.restore(id)
	if n.base.ID != "" {
		n.revealFolder(n.base.Folder)
		n.openEditor()
	}
}
func (n *notesView) revealFolder(folder string) {
	n.folder = folder
	for f := folder; f != ""; f = folderParent(f) {
		delete(n.folded, f)
	}
}

func (n *notesView) newNote(folder string) {
	if n.usesNotebook() {
		if id := n.newNotebookPage(folder, nil); id != "" {
			n.openNotebook(id)
		}
		return
	}
	if !n.flush() {
		return
	}
	x := libraryNote{ID: rand.Text(), Title: n.a.tr("无标题笔记"), Folder: folder, Updated: time.Now().UTC()}
	if !n.change(func(l *noteLibrary) error {
		if !l.folderExists(x.Folder) {
			return errors.New("目标文件夹不存在")
		}
		l.Notes = append(l.Notes, x)
		return nil
	}) {
		return
	}
	n.restore(x.ID)
	n.revealFolder(x.Folder)
	delete(n.a.controlQueries, notesSection)
	n.openEditor()
}
func (n *notesView) action(icon, label string, fn func()) *ui.Element {
	return iconButton(icon, n.a.tr(label), fn).Size(29, 30)
}
func (n *notesView) item(label string, fn func()) ui.MenuItem {
	return ui.MenuItem{Label: n.a.tr(label), Action: fn}
}
func compareNoteTitles(a, b libraryNote) int {
	if a.Pinned != b.Pinned {
		if a.Pinned {
			return -1
		}
		return 1
	}
	return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
}

func (n *notesView) treeRows(query string) []noteRow {
	children := map[string][]string{}
	for _, f := range n.lib.Folders {
		p := folderParent(f)
		children[p] = append(children[p], f)
	}
	entries := map[string][]libraryNote{}
	query = strings.TrimSpace(query)
	searching := query != ""
	hits := map[string]bool{}
	matches := noteSearch(query)
	for _, x := range n.lib.Notes {
		if n.usesNotebook() && !x.Canvas || !matches(x) && (query != n.searchQuery || !n.searchHits[x.ID]) {
			continue
		}
		entries[x.Folder] = append(entries[x.Folder], x)
		for f := x.Folder; f != ""; f = folderParent(f) {
			hits[f] = true
		}
	}
	var rows []noteRow
	var walk func(string, int)
	walk = func(p string, depth int) {
		folders := children[p]
		slices.Sort(folders)
		for _, f := range folders {
			if searching && !hits[f] {
				continue
			}
			rows = append(rows, noteRow{folder: f, name: path.Base(f), depth: depth})
			if !n.folded[f] || searching {
				walk(f, depth+1)
			}
		}
		v := entries[p]
		slices.SortStableFunc(v, compareNoteTitles)
		for _, x := range v {
			rows = append(rows, noteRow{name: n.displayTitle(x), id: x.ID, folder: p, depth: depth})
		}
	}
	walk("", 0)
	return rows
}

func (n *notesView) chooseRow(r noteRow) {
	if !n.flush() {
		return
	}
	n.folder = r.folder
	if r.id == "" {
		n.folded[r.folder] = !n.folded[r.folder]
		n.restore("")
		n.build()
		return
	}
	n.restore(r.id)
	n.a.controlList.Refresh()
}

func (n *notesView) treeRow(r noteRow) *ui.Element {
	left := float32(5 + min(r.depth, 8)*21)
	row := ui.Row().FillWidth().Height(33).Gap(5).Padding(0, 8, 0, left)
	if r.id == "" {
		row.Append(disclosureGlyph(!n.folded[r.folder] || strings.TrimSpace(n.a.controlQueries[notesSection]) != ""), glyph("folder-item"))
	} else {
		row.Padding(0, 8, 0, left+5)
	}
	row.Append(ui.Text(r.name).FontSize(13).Clip().Grow(1))
	if r.id == "" {
		row.Append(n.action("plus", "新建笔记", func() { n.newNote(r.folder) }),
			n.a.controlMenu(n.a.trf("%s的更多操作", r.folder), func() []ui.MenuItem { return n.folderMenu(r.folder) }))
	} else {
		row.Append(n.a.controlMenu(n.a.trf("%s的更多操作", r.name), func() []ui.MenuItem { return n.noteMenu(r.id) }))
	}
	if r.id != "" && r.id == n.base.ID || r.id == "" && r.folder == n.folder && n.base.ID == "" {
		row.Background(n.a.cfg.colorTheme().Raised)
	}
	return row
}

func (n *notesView) openEditor() {
	if n.base.Canvas || n.usesNotebook() {
		n.openNotebook(n.base.ID)
		return
	}
	if n.base.ID == "" || n.dialog != nil {
		return
	}
	n.findOpen, n.mode = false, 2
	n.editor = ui.Column().Gap(8).Fill()
	n.status = ui.Text("").FontSize(12).FillWidth().Hidden(true)
	n.title = ui.TextInput(n.draft.Title).Label(n.a.tr("标题")).Placeholder(n.a.tr("标题")).Grow(1).OnChange(func(s string) {
		n.draft.Title = s
		n.changed()
	})
	closeButton := iconButton("close", n.a.tr("关闭"), n.a.doc.CloseDialog).Size(28, 28)
	header := ui.Row(ui.Text(n.a.tr("编辑笔记")).FontSize(18).Bold(), n.title, closeButton).FillWidth().Gap(12)
	content := ui.Column(n.status, n.editor).Gap(6).Fill()
	// Use an editable title in the dialog header, keeping the body for note content.
	n.dialog = ui.Dialog("", ui.Box()).Children(header, ui.Box(content).Fill()).Size(1160, 800)
	n.build()
	n.a.showDialog(n.dialog, func() {
		if !n.flush() && !n.a.closed {
			// Reopen with the original draft and error after the modal stack has unwound.
			message := n.status.Text()
			n.a.post(func() {
				n.openEditor()
				n.messageError(message)
			})
		}
		n.dialog, n.title, n.editor, n.status, n.preview = nil, nil, nil, nil, nil
	})
}

func (n *notesView) build() {
	n.a.refreshControlRows()
	if n.a.notebookVisible() {
		if n.canvas != nil {
			i := n.lib.index(n.canvas.id)
			if i < 0 {
				n.chooseNotebookPage("")
				return
			}
			folder := n.lib.Notes[i].Folder
			n.notebook.section, n.notebook.book = folder, folderParent(folder)
		}
		n.renderNotebookSidebar()
		return
	}
	if n.dialog == nil {
		return
	}
	if n.base.ID == "" {
		if n.a.currentDialog() == n.dialog {
			n.a.doc.CloseDialog()
		}
		return
	}
	n.preview = nil
	n.buildEditor()
}

func (n *notesView) paintPreview() {
	if n.dialog != nil && n.preview != nil {
		n.preview.SetMarkdown(n.draft.Body)
	} else if field := n.sessionEditing; n.dialog == nil && field != nil && field.preview != nil {
		field.preview.SetMarkdown(field.input.Text())
	}
}
func (n *notesView) buildEditor() {
	a := n.a
	n.title.SetText(n.draft.Title)
	findAction := n.action("search", "查找和替换", n.toggleFind)
	if n.findOpen {
		findAction.Background(a.cfg.colorTheme().Raised)
	}
	toolbar := ui.Row(findAction).Gap(3)
	for i, opt := range []struct{ id, title string }{{"eye", "预览"}, {"split", "分栏"}} {
		mode := i + 1
		b := n.action(opt.id, opt.title, func() {
			if !n.flush() {
				return
			}
			if n.mode == mode {
				n.mode = 0
			} else {
				n.mode = mode
			}
			if n.mode == 1 {
				n.findOpen = false
			}
			n.build()
		})
		if n.mode == mode {
			b.Background(a.cfg.colorTheme().Raised)
		}
		toolbar.Append(b)
	}
	var views []*ui.Element
	var find *ui.Element
	if n.mode != 1 {
		source := ui.Editor(n.draft.Body)
		source.Children()
		source.OnChange(func(s string) { n.draft.Body = s; n.changed() })
		views = append(views, source.Input.Label(a.tr("笔记正文")).FillHeight().Grow(1))
		if n.findOpen {
			query := ui.TextInput("").Placeholder(a.tr("查找")).Grow(1)
			repl := ui.TextInput("").Placeholder(a.tr("替换为")).Grow(1)
			next := func() {
				if !source.FindNext(query.Text()) {
					n.message(a.tr("未找到匹配项"))
				}
			}
			query.OnSubmit(next)
			find = ui.Row(query, n.action("down", "下一个", next), repl, n.action("replace", "全部替换", func() {
				if query.Text() != "" {
					source.ReplaceAll(query.Text(), repl.Text())
				}
			}), n.action("close", "关闭查找和替换", n.toggleFind)).Gap(5).FillWidth()
		}
	}
	if n.mode != 0 {
		n.preview = ui.MarkdownPreview(n.draft.Body, nil)
		if n.mode == 2 {
			views = append(views, rule())
		}
		views = append(views, n.preview.FillHeight().Grow(1))
	}
	if n.mode != 1 {
		toolbar = ui.Row(n.formatToolbar(views[0], len(noteFormats), false), ui.Box().Grow(1), toolbar).Gap(6).FillWidth()
	}
	n.editor.Children(toolbar)
	if find != nil {
		n.editor.Append(find)
	}
	n.editor.Append(ui.Row(views...).Gap(6).Grow(1).FillWidth())
}
