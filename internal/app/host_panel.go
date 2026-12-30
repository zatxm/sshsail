package app

import (
	"cmp"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const minPanelWidth, maxPanelWidth = 336, 640
const dividerHitWidth = 8
const controlRowHeight = 40

type controlKind uint8

const (
	hostSection controlKind = iota
	keySection
	groupRow
	hostRow
	keyRow
	controlNote
	snippetSection
	snippetRow
	fileKeyRow
	filesSection
	notesSection
	libraryNoteRow
	sectionSearchRow
)

type controlRow struct {
	kind       controlKind
	section    controlKind
	note       *noteRow
	text       string
	index      int
	grouped    bool
	canToggle  bool
	emptyGroup bool
}

func (a *workspace) toggleControlSection(section controlKind) {
	if a.hostPanelOpen && a.panelSection == section {
		return
	}
	if section == notesSection {
		if a.openPanelNotes() == nil {
			return
		}
	} else {
		a.setFilesExpanded(false)
	}
	a.panelSection = section
	a.hostsCollapsed = section != hostSection
	a.keysExpanded = section == keySection
	a.snippetsExpanded = section == snippetSection
	a.notesExpanded = section == notesSection
	a.releaseIdleNotes()
	if a.keysExpanded {
		a.reloadControlKeys()
	}
	if a.hostPanelOpen {
		a.refreshRail()
	} else {
		a.setHostPanel(true)
	}
	a.refreshControlRows()
	a.scrollToSection(section)
}

func (a *workspace) scrollToSection(section controlKind) {
	if index := slices.IndexFunc(a.controlRows, func(r controlRow) bool { return r.kind == section }); index >= 0 {
		a.controlList.ScrollTo(index)
	}
}

func (a *workspace) hostPanelTarget() float32 {
	if !a.hostPanelOpen {
		return 0
	}
	return min(a.preferredPanelWidth, a.hostPanelLimit())
}
func (a *workspace) hostPanelLimit() float32 {
	if a.aiPaneOpen && a.navWidth > 0 {
		return min(maxPanelWidth, max(float32(minPanelWidth), float32(a.navWidth)-46-600))
	}
	return maxPanelWidth
}

func (a *workspace) setHostPanel(open bool) {
	if a.hostPanelOpen == open {
		return
	}
	a.hostPanelOpen = open
	if !open {
		a.notesExpanded = false
		a.releaseIdleNotes()
		a.refreshControlRows()
	}
	a.endPanelResize()
	if a.stopSlide != nil {
		a.stopSlide()
		a.stopSlide = nil
	}
	if open {
		if a.controlList == nil {
			a.buildControlPanel()
		}
		a.hostPanel.Hidden(false)
		if a.fileView != nil {
			a.fileView.refreshUploadStatus()
		}
	}
	a.refreshNav()
	from, to := a.hostPanelWidth, a.hostPanelTarget()
	if open {
		a.panelContent.Width(to)
	}
	if a.active != nil && a.active.remote != nil && a.page == "" {
		// Resize the remote framebuffer view once when the panel changes.
		a.hostPanelWidth = to
		a.hostPanel.Width(to).Hidden(!open)
		return
	}
	start := time.Now()
	var step func()
	step = func() {
		fraction := min(1, float32(time.Since(start))/float32(140*time.Millisecond))
		remain := 1 - fraction
		a.hostPanelWidth = to + (from-to)*remain*remain
		a.hostPanel.Width(a.hostPanelWidth)
		if fraction < 1 {
			a.stopSlide = a.w.After(16*time.Millisecond, step)
			return
		}
		a.stopSlide = nil
		if !open {
			a.hostPanel.Hidden(true)
		}
	}
	step()
}

func (a *workspace) buildControlPanel() {
	a.controlQueries = make(map[controlKind]string)
	a.collapsedGroups = make(map[string]bool)
	a.collapsedSnippets = make(map[string]bool)
	a.controlList = ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: controlRowHeight}, a.buildControlRow)
	a.controlList.OnSelection(func(keys []int) {
		if len(keys) == 1 && keys[0] >= 0 && keys[0] < len(a.controlRows) {
			if r := a.controlRows[keys[0]].note; r != nil {
				a.notes.chooseRow(*r)
			}
		}
	})
	a.controlList.OnSubmit(func(i int) {
		if r := a.controlRows[i].note; r != nil && r.id != "" {
			a.notes.selectID(r.id)
		}
	})
	a.controlTitle = ui.Text(a.tr("控制面板")).FontSize(15).Bold().Grow(1)
	a.controlCollapse = iconButton("collapse-all", a.tr("全部折叠"), a.collapseControlSections).Size(30, 32)
	a.controlClose = iconButton("close", a.tr("关闭控制面板"), func() { a.setHostPanel(false) }).Tooltip("").Size(30, 32)
	header := ui.Row(glyph("sidebar"), a.controlTitle, a.controlCollapse, a.controlClose).Height(49).Gap(6).Padding(0, 8, 0, 10)
	a.fileSlot = ui.Column().Gap(0).FillWidth().Hidden(true)
	a.controlList.Element.Grow(1).FillWidth()
	a.controlBody = ui.Column(a.controlList.Element, a.fileSlot).Grow(1).FillWidth().Gap(0)
	panel := ui.Column(header, ui.Separator(), a.controlBody).Grow(1).FillHeight().Gap(0)
	a.preferredPanelWidth = minPanelWidth
	a.panelContent = ui.Row(panel, rule()).Gap(0).Width(a.preferredPanelWidth).FillHeight()
	a.hostPanel.Children(a.panelContent)
	a.refreshControlRows()
	if a.keysExpanded {
		a.reloadControlKeys()
	}
}

func (a *workspace) collapseControlSections() {
	a.setFilesExpanded(false)
	a.notesExpanded = false
	a.releaseIdleNotes()
	a.hostsCollapsed, a.keysExpanded, a.snippetsExpanded = true, false, false
	for _, group := range a.cfg.HostGroups {
		a.collapsedGroups[group] = true
	}
	for _, group := range a.cfg.SnippetGroups {
		a.collapsedSnippets[group] = true
	}
	a.refreshControlRows()
	a.controlList.ScrollTo(0)
}

func horizontalResizeCursor() string {
	if runtime.GOOS == "linux" {
		return "ew-resize"
	}
	return "resize-ew"
}

func (a *workspace) endPanelResize() {
	if a.panelDragging {
		a.panelDragging = false
		a.refreshTabs()
	}
	if a.panelResizeCursor {
		a.panelResizeCursor = false
		a.restoreUICursor()
	}
}

func (a *workspace) handlePanelResize(e fego.Event) bool {
	if !a.hostPanelOpen || a.stopSlide != nil {
		return false
	}
	if e.Kind == fego.PointerCancel || e.Kind == fego.Focus && !e.Focused || a.doc.OverlayOpen() {
		a.endPanelResize()
		return false
	}
	if e.Kind != fego.PointerMove && e.Kind != fego.PointerDown && e.Kind != fego.PointerUp {
		return false
	}
	scale := a.contentScale()
	r := a.hostPanel.Bounds()
	x, y := e.X/scale-r.X, e.Y/scale-r.Y
	edge := x >= r.W-dividerHitWidth && x < r.W && y >= 0 && y < r.H
	if !a.panelDragging && !edge {
		a.endPanelResize()
		return false
	}
	if !a.panelResizeCursor {
		// Let Fego dismiss the previous hover before taking over the divider.
		a.view.Event(fego.Event{Kind: fego.PointerMove, X: e.X, Y: e.Y})
		a.setTextCursor(false)
		a.w.SetCursor(horizontalResizeCursor())
		a.panelResizeCursor = true
	}
	switch e.Kind {
	case fego.PointerDown:
		if e.Button != 1 {
			return false
		}
		a.panelDragging = true
		a.panelDragOffset = r.W - x
	case fego.PointerMove, fego.PointerUp:
		if !a.panelDragging {
			return e.Kind == fego.PointerMove
		}
		if e.Kind == fego.PointerUp && e.Button != 1 {
			return false
		}
		width := min(a.hostPanelLimit(), max(minPanelWidth, x+a.panelDragOffset))
		if width != a.preferredPanelWidth {
			a.preferredPanelWidth, a.hostPanelWidth = width, width
			a.panelContent.Width(width)
			a.hostPanel.Width(width)
		}
		if e.Kind == fego.PointerUp {
			a.endPanelResize()
		}
	}
	return true
}

func (a *workspace) controlTerms(section controlKind) []string {
	return strings.Fields(strings.ToLower(a.controlQueries[section]))
}

func (a *workspace) refreshControlRows() {
	if a.controlList == nil {
		return
	}
	rows := a.controlRows[:0]
	for _, section := range []struct {
		kind     controlKind
		title    string
		expanded bool
	}{
		{hostSection, a.tr("主机"), !a.hostsCollapsed},
		{keySection, a.keysSectionLabel(), a.keysExpanded},
		{snippetSection, a.tr("指令集"), a.snippetsExpanded},
		{notesSection, a.tr("笔记"), a.notesExpanded && a.notes != nil},
	} {
		rows = append(rows, controlRow{kind: section.kind, text: section.title})
		if section.expanded {
			rows = append(rows, controlRow{kind: sectionSearchRow, section: section.kind})
			rows = a.sectionResults(rows, section.kind)
		}
	}
	if len(rows) < len(a.controlRows) {
		clear(a.controlRows[len(rows):])
	}
	a.controlRows = rows
	a.controlList.SetOptions(ui.VirtualListOptions{Count: len(rows), EstimatedHeight: controlRowHeight,
		Name:       func(i int) string { return a.controlRows[i].text },
		Selectable: func(i int) bool { return a.controlRows[i].note != nil }})
	a.syncControlNoteSelection()
}

// The list uses row indices. Reapply the note identity when filtering or
// rebuilding the tree, without discarding the measured row heights on click.
func (a *workspace) syncControlNoteSelection() {
	if a.controlList == nil {
		return
	}
	if n := a.notes; a.notesExpanded && n != nil {
		for i := len(a.controlRows) - 1; i >= 0; i-- {
			r := a.controlRows[i].note
			if r == nil {
				break
			}
			if r.id == n.base.ID && (r.id != "" || r.folder == n.folder) {
				a.controlList.SetSelectedKeys(i)
				return
			}
		}
	}
	a.controlList.SetSelectedKeys()
}

func (a *workspace) sectionResults(rows []controlRow, section controlKind) []controlRow {
	switch section {
	case hostSection:
		return a.hostRows(rows, a.controlTerms(section))
	case snippetSection:
		return a.snippetRows(rows)
	case notesSection:
		return a.appendNoteResults(rows)
	case keySection:
		terms := a.controlTerms(section)
		before := len(rows)
		matches := func(text string) bool {
			text = strings.ToLower(text)
			return !slices.ContainsFunc(terms, func(word string) bool { return !strings.Contains(text, word) })
		}
		for i, k := range a.controlKeys {
			if matches(k.Name) {
				rows = append(rows, controlRow{kind: keyRow, text: k.Name, index: i})
			}
		}
		for i, path := range a.cfg.KeyFiles {
			if matches(path) {
				rows = append(rows, controlRow{kind: fileKeyRow, text: path, index: i})
			}
		}
		if len(rows) == before {
			message := a.tr("暂无密钥")
			if !a.controlKeysLoaded {
				rows = append(rows, controlRow{kind: controlNote})
				return rows
			} else if a.controlKeyError != "" {
				message = a.controlKeyError
			} else if len(terms) != 0 {
				message = a.tr("没有匹配的密钥")
			}
			rows = append(rows, controlRow{kind: controlNote, text: message})
		}
	}
	return rows
}

func (row controlRow) isSectionHeader() bool {
	switch row.kind {
	case hostSection, keySection, snippetSection, notesSection:
		return true
	default:
		return false
	}
}

func (a *workspace) refreshSearchResults(index int) {
	section := a.controlRows[index].section
	first, end := index+1, index+1
	for end < len(a.controlRows) && !a.controlRows[end].isSectionHeader() {
		end++
	}
	// Preserve the mounted search field, caret and ongoing IME composition.
	a.controlRows = slices.Replace(a.controlRows, first, end, a.sectionResults(nil, section)...)
	a.controlList.SetCount(len(a.controlRows), false)
	a.controlList.RefreshFrom(first)
	a.syncControlNoteSelection()
}

func (a *workspace) appendNoteResults(rows []controlRow) []controlRow {
	before := len(rows)
	noteRows := a.notes.treeRows(a.controlQueries[notesSection])
	for i := range noteRows {
		r := &noteRows[i]
		rows = append(rows, controlRow{kind: libraryNoteRow, text: r.name, note: r})
	}
	if len(rows) == before {
		message := "暂无笔记"
		if strings.TrimSpace(a.controlQueries[notesSection]) != "" {
			message = "没有匹配的笔记"
		}
		rows = append(rows, controlRow{kind: controlNote, text: a.tr(message)})
	}
	return rows
}

func (a *workspace) reloadControlKeys() {
	if a.controlList == nil {
		return
	}
	a.controlKeyRequest++
	request := a.controlKeyRequest
	paths := slices.Clone(a.cfg.KeyFiles)
	go func() {
		keys, err := identities()
		files := make(map[string]keyDetails, len(paths))
		for _, path := range paths {
			files[path] = inspectFileKey(path)
		}
		a.post(func() {
			if request != a.controlKeyRequest {
				return
			}
			a.controlFileKeys = files
			a.controlKeys, a.controlKeyError, a.controlKeysLoaded = keys, "", true
			if err != nil {
				a.controlKeyError = err.Error()
			}
			if i := slices.IndexFunc(a.controlRows, func(r controlRow) bool { return r.kind == sectionSearchRow && r.section == keySection }); i >= 0 {
				a.refreshSearchResults(i)
			}
		})
	}()
}

func disclosureGlyph(expanded bool) *ui.Element {
	if expanded {
		return glyph("down")
	}
	return glyph("right")
}

func (a *workspace) buildControlRow(i int) *ui.Element {
	row := a.controlRows[i]
	switch row.kind {
	case notesSection:
		if a.notes == nil || a.notes.usesNotebook() {
			open := func() {
				if n := a.openPanelNotes(); n != nil {
					n.openNotebook("")
				}
			}
			return a.controlSection(row.text, "notes", a.notesExpanded, func() {
				if a.notesExpanded {
					a.notesExpanded = false
					a.releaseIdleNotes()
					a.refreshControlRows()
				} else {
					a.openPanelNotes()
				}
			}, iconButton("open", a.tr("打开笔记本"), open).Size(28, 30),
				iconButton("plus", a.tr("新建页面"), func() {
					if n := a.openPanelNotes(); n != nil {
						n.newNote("")
					}
				}).Size(28, 30))
		}
		more := a.controlMenu(a.tr("更多操作"), func() []ui.MenuItem {
			if n := a.openPanelNotes(); n != nil {
				return n.libraryMenu()
			}
			return nil
		})
		if n := a.notes; n != nil {
			n.fileMenu = more
			more.Busy(n.fileTasks > 0).Disabled(n.fileTasks > 0)
		}
		return a.controlSection(row.text, "notes", a.notesExpanded, func() {
			if a.notesExpanded {
				a.notesExpanded = false
				a.releaseIdleNotes()
				a.refreshControlRows()
			} else {
				a.openPanelNotes()
			}
		}, iconButton("plus", a.tr("新建笔记"), func() {
			if n := a.openPanelNotes(); n != nil {
				n.newNote("")
			}
		}).Size(28, 30), iconButton("folder-add", a.tr("新建笔记本"), func() {
			if n := a.openPanelNotes(); n != nil {
				n.openNotebook("")
				n.notebookFolder(false, false)
			}
		}).Size(28, 30), more)
	case sectionSearchRow:
		labels := [...]string{hostSection: "搜索主机", keySection: "搜索密钥", snippetSection: "搜索指令集", notesSection: "搜索笔记标题或正文"}
		label := a.tr(labels[row.section])
		field := ui.TextInput(a.controlQueries[row.section]).Placeholder(label).Label(label).FillWidth().OnChange(func(query string) {
			a.controlQueries[row.section] = query
			if row.section == notesSection && a.notes != nil {
				a.notes.searchNotebook(query)
			}
			a.refreshSearchResults(i)
		})
		theme := a.cfg.colorTheme()
		search := ui.InputGroup(field.FontSize(13), sizedGlyph("search", 16), nil).
			FillWidth().Padding(0, 10).Radius(0).Background(theme.Surface).Border(theme.Surface)
		return ui.Column(search, ui.Separator()).FillWidth().Gap(3).Padding(4, 0, 5, 0)
	case libraryNoteRow:
		return a.notes.treeRow(*row.note)
	case hostSection:
		return a.controlSection(row.text, "hosts", !a.hostsCollapsed, func() {
			a.setFilesExpanded(false)
			a.hostsCollapsed = !a.hostsCollapsed
			a.refreshControlRows()
		}, iconButton("plus", a.tr("新增主机"), func() { a.newHost("") }).Size(28, 30),
			a.controlMenu(a.tr("主机更多操作"), func() []ui.MenuItem {
				return []ui.MenuItem{
					{Label: a.tr("新建目录"), Action: func() { a.groupNameDialog("", "") }},
					a.pasteHostItem(""),
					a.hostImportItem(""),
					a.hostExportItem("", ""),
					{Label: a.tr("已知主机"), Action: a.knownHostsPage},
				}
			}))
	case snippetSection:
		return a.controlSection(row.text, "command-set", a.snippetsExpanded, func() {
			a.setFilesExpanded(false)
			a.snippetsExpanded = !a.snippetsExpanded
			a.refreshControlRows()
		}, iconButton("folder-add", a.tr("新建目录"), func() { a.editSnippetGroup("") }).Size(28, 30),
			iconButton("plus", a.tr("新增指令集"), func() { a.snippetForm(-1, snippet{}) }).Size(28, 30))
	case fileKeyRow:
		return a.buildFileKeyRow(row.text)
	case keySection:
		return a.controlSection(row.text, "keychain", a.keysExpanded, func() {
			a.setFilesExpanded(false)
			a.keysExpanded = !a.keysExpanded
			a.refreshControlRows()
			if a.keysExpanded {
				a.reloadControlKeys()
			}
		}, iconButton("plus", a.tr("添加密钥"), func() { a.keyForm(nil) }).Size(28, 30))
	case snippetRow:
		return a.buildSnippetRow(row)
	case groupRow:
		section := row.section
		collapsed := a.collapsedGroups
		if section == snippetSection {
			collapsed = a.collapsedSnippets
		}
		expanded := !collapsed[row.text]
		disclosure := ui.Box().Size(20, 20)
		if row.canToggle {
			disclosure = disclosureGlyph(expanded)
		}
		title := row.text
		left := float32(5)
		if section == hostSection {
			title = groupLeaf(row.text)
			left += float32(min(8, folderDepth(row.text)-1) * 21)
		}
		label := ui.Row(disclosure, glyph("folder-item"), ui.Text(title).FontSize(13).Bold().Grow(1).Clip()).
			Grow(1).Height(controlRowHeight).Gap(5).Label(a.trf("目录%s", row.text)).Tooltip(row.text)
		if row.canToggle {
			label.OnClick(func() {
				if expanded {
					collapsed[row.text] = true
				} else {
					delete(collapsed, row.text)
				}
				a.refreshControlRows()
			})
		}
		var add, more *ui.Element
		menuLabel := a.trf("%s的更多操作", row.text)
		if section == hostSection {
			add = iconButton("plus", a.tr("在此目录新增主机"), func() { a.newHost(row.text) })
			more = a.controlMenu(menuLabel, func() []ui.MenuItem { return a.hostGroupMenu(row.text) })
		} else {
			add = iconButton("plus", a.tr("新增指令集"), func() { a.snippetForm(-1, snippet{Group: row.text}) })
			more = a.controlMenu(menuLabel, func() []ui.MenuItem {
				return []ui.MenuItem{
					{Label: a.tr("修改"), Action: func() { a.editSnippetGroup(row.text) }},
					{Label: a.tr("删除"), Disabled: !row.emptyGroup, Action: func() { a.deleteSnippetGroup(row.text, nil) }},
				}
			})
		}
		return ui.Row(label, add.Size(28, 30), more).Height(controlRowHeight).Padding(0, 8, 0, left).Gap(5)
	case hostRow:
		return a.buildHostRow(row.index)
	case keyRow:
		return a.buildKeyRow(a.controlKeys[row.index])
	default:
		if row.kind == controlNote && row.text == "" {
			return ui.Row(ui.Box().Size(22, 22).Busy(true)).Height(controlRowHeight).Padding(0, 10)
		}
		return ui.Row(ui.Text(row.text).Muted().FontSize(12).Grow(1).Clip()).Padding(0, 10).Height(controlRowHeight)
	}
}

func (a *workspace) controlSection(title, icon string, expanded bool, toggle func(), actions ...*ui.Element) *ui.Element {
	theme := a.cfg.colorTheme()
	background := theme.Sidebar
	if expanded {
		background = theme.Raised
	}
	label := ui.Row(disclosureGlyph(expanded), sizedGlyph(icon, 18), ui.Text(title).FontSize(14).Bold().Grow(1).Clip()).
		Grow(1).FillHeight().Gap(5).Label(title).OnClick(toggle)
	bar := ui.Row(append([]*ui.Element{label}, actions...)...).
		Height(controlRowHeight-1).Padding(0, 8, 0, 5).Gap(5).Radius(0).Background(background)
	return ui.Column(bar, ui.Separator()).Gap(0).FillWidth().Height(controlRowHeight)
}

func controlItem(name, titleHint string, grouped bool, details []*ui.Element, more *ui.Element) *ui.Element {
	left := float32(10)
	if grouped {
		left = 31
	}
	title := ui.Text(name).FontSize(13).Bold().Grow(1).Clip().Tooltip(titleHint)
	header := ui.Row(title, more).FillWidth().Height(30).Gap(5)
	return ui.Column(append([]*ui.Element{header}, details...)...).FillWidth().Padding(3, 8, 7, left).Gap(2).Label(name)
}

func (a *workspace) buildHostRow(i int) *ui.Element {
	p := a.cfg.Hosts[i]
	detail := a.tr(p.Protocol) + " · " + cmp.Or(HostEndpoint(p.Protocol, p.Address, p.Port), p.Address)
	if p.JumpHost != "" {
		detail += " · " + a.trf("经由%s", p.JumpHost)
	}
	more := a.controlMenu(a.trf("%s的更多操作", p.Name), func() []ui.MenuItem { return a.hostMenu(p) })
	left := float32(10 + min(8, folderDepth(p.Group))*21)
	return controlItem(p.Name, p.Name, false, []*ui.Element{ui.Text(detail).FontSize(11).Muted().Clip().Tooltip(detail)}, more).Padding(3, 8, 7, left).
		OnClick(a.openHostOnDoubleClick(p, "panel"))
}

func (a *workspace) openHostOnDoubleClick(p Profile, list string) func() {
	key := list + "/" + p.Name
	return func() {
		now := time.Now()
		if a.lastHostName == key && now.Sub(a.lastHostClick) <= 450*time.Millisecond {
			a.lastHostName = ""
			a.connect(p)
			return
		}
		a.lastHostName, a.lastHostClick = key, now
	}
}

func (a *workspace) confirmDeleteHost(p Profile, done func(), review *assistantReview) {
	if a.hostBusy(p.Name) {
		a.noticeError("请先断开主机连接")
		return
	}
	message := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	remove := func() error {
		if a.hostBusy(p.Name) {
			return errors.New("请先断开主机连接")
		}
		s, err := updateSettings(func(s *Settings) error {
			index := slices.Index(s.Hosts, p)
			if index < 0 {
				return errors.New(a.tr("此主机配置已变更，请重新选择。"))
			}
			for _, h := range s.Hosts {
				if h.JumpHost == p.Name {
					return errors.New(a.trf("此主机仍被用作%s的跳板", h.Name))
				}
			}
			s.Hosts = slices.Delete(s.Hosts, index, index+1)
			return nil
		})
		if err != nil {
			return err
		}
		a.cfg = s
		if a.copiedHostName == p.Name {
			a.copiedHostName = ""
		}
		a.refreshHostLogins()
		go releaseHostSecrets(p, Profile{})
		return nil
	}
	confirm := a.deleteButton(nil)
	panel := a.deleteDialog(a.trf("主机「%s」", p.Name), message, confirm)
	a.showHostChange(panel, confirm, message, review, "已删除主机", remove, func() {
		if done != nil {
			done()
		}
		a.refreshControlRows()
	})
}
