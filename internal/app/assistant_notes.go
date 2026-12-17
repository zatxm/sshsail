package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

func (c assistantCall) validNoteRequest() bool {
	validFolder := func(folder string, depth int) bool {
		if !validNoteFolder(folder) || folderDepth(folder) != depth {
			return false
		}
		for part := range strings.SplitSeq(folder, "/") {
			if strings.TrimSpace(part) != part {
				return false
			}
		}
		return true
	}
	if c.name == "create_notebook" {
		return validFolder(c.folder, 1)
	}
	if c.folder != "" && !validFolder(c.folder, 2) {
		return false
	}
	switch c.name {
	case "create_note_section":
		return c.folder != ""
	case "move_note":
		return validFolder(c.destination, 2)
	case "rename_note":
		return len(c.destination) <= 512 && strings.TrimSpace(c.destination) == c.destination && c.destination != ""
	}
	return !strings.ContainsFunc(c.content, notebookObjectRune)
}

// Only load the notebook index on demand. Listing never reads a page or its assets.
func (a *workspace) assistantNote(c assistantCall) (string, error) {
	var host *Profile
	if c.host != "" {
		i := a.cfg.hostIndex(c.host)
		if i < 0 {
			return "", errors.New("未找到同名主机，请使用完整主机名称")
		}
		host = &a.cfg.Hosts[i]
	}
	n := a.loadNotes()
	if n == nil {
		return "", errors.New("无法打开笔记")
	}
	defer a.releaseIdleNotes()
	switch c.name {
	case "list_notes":
		return n.assistantNoteList(c, host)
	case "create_notebook", "create_note_section":
		return n.createAssistantFolder(c)
	case "create_note":
		return n.createAssistantNote(c)
	}
	i, err := n.assistantNoteIndex(&n.lib, c)
	if err != nil {
		return "", err
	}
	id := n.lib.Notes[i].ID
	switch c.name {
	case "rename_note", "move_note", "link_note_host", "unlink_note_host":
		return n.organizeAssistantNote(c, n.lib.Notes[i], host)
	}
	if c.name == "open_note" {
		n.openNotebook(id)
		if n.canvas == nil || n.canvas.id != id {
			return "", errors.New("无法打开笔记")
		}
		return a.trf("已打开：%s", c.noteTitle), nil
	}
	page, err := readNotebookPage(n.file, id)
	if err != nil {
		return "", err
	}
	if c.name == "read_note" {
		text := page.text()
		if len(text) > 32<<10 {
			return "", errors.New("笔记正文超过32KiB，请选取部分内容发送")
		}
		return text, nil
	}
	if c.name != "append_note" {
		return "", errors.New("助手请求了不支持的工具")
	}
	active := n.canvas != nil && n.canvas.id == id
	if n.compact != nil && n.compact.id == id || active && (n.canvas.importing || n.canvas.drawing != nil) {
		return "", errors.New("笔记正在编辑，请稍后重试")
	}
	page.appendPlainText(c.content)
	if _, err = saveNotebookPage(n.file, id, page); err != nil {
		return "", err
	}
	if active {
		n.suspendNotebook()
		n.chooseNotebookPage(id)
	}
	return a.trf("已追加到笔记「%s」", c.noteTitle), nil
}

func (n *notesView) createAssistantNote(c assistantCall) (string, error) {
	folder := c.folder
	if folder == "" {
		folder = n.defaultSection("")
	}
	note := libraryNote{ID: rand.Text(), Title: c.noteTitle, Folder: folder, Updated: time.Now().UTC(), Canvas: true}
	page := notebookPage{Revision: rand.Text()}
	page.appendPlainText(c.content)
	written := false
	err := n.applyLibraryEdit(func(l *noteLibrary) error {
		if c.folder != "" && !l.folderExists(folder) {
			return errors.New("未找到笔记分区")
		}
		if err := n.checkAssistantNoteTitle(l, note); err != nil {
			return err
		}
		if err := writeNotebookPage(n.file, note.ID, page); err != nil {
			return err
		}
		written = true
		l.addNotebookPage(note)
		return nil
	})
	if err != nil {
		if written {
			_ = os.Remove(notebookPath(n.file, notebookPages, note.ID+".json"))
		}
		return "", err
	}
	n.renderNotebookSidebar()
	return n.a.trf("已新建笔记「%s」", note.Title), nil
}

// Follow the last block in document order without flattening rich text, tables or images.
func (p *notebookPage) appendPlainText(text string) {
	item := notebookBlock{ID: rand.Text(), Kind: "text", Width: 480, Height: 112, Text: text}
	if len(p.Blocks) == 0 {
		item.X, item.Y = 28, 28
		p.Blocks = append(p.Blocks, item)
		return
	}
	last := &p.Blocks[len(p.Blocks)-1]
	if last.Kind == "text" && !last.Bold && last.Color == 0 {
		if last.Text != "" {
			last.Text += "\n"
		}
		last.Text += text
		return
	}
	item.Width = last.Width
	if last.Kind != "group" {
		original := *last
		original.ID = rand.Text()
		*last = notebookBlock{ID: last.ID, Kind: "group", X: last.X, Y: last.Y, Width: last.Width, Height: last.Height, Items: []notebookBlock{original}}
	}
	last.Items = append(last.Items, item)
}

func (n *notesView) assistantNoteList(c assistantCall, host *Profile) (string, error) {
	if !n.lib.folderExists(c.folder) {
		return "", errors.New("未找到笔记分区")
	}
	type entry struct {
		Title, Folder string
		Direct        bool `json:",omitempty"`
		ViaGroup      bool `json:",omitempty"`
	}
	filter := strings.ToLower(c.filter)
	entries := []entry{}
	for _, v := range n.lib.Notes {
		if !v.Canvas || c.folder != "" && c.folder != v.Folder {
			continue
		}
		item := entry{Title: n.displayTitle(v), Folder: v.Folder}
		if filter != "" && !strings.Contains(strings.ToLower(item.Title), filter) {
			continue
		}
		if host != nil {
			item.Direct, item.ViaGroup = v.hostLinks(host)
			if !item.Direct && !item.ViaGroup {
				continue
			}
		}
		entries = append(entries, item)
	}
	result := map[string]any{"notes": entries}
	// Filtered results must not disclose unrelated notebooks or sections.
	if c.folder == "" && filter == "" && host == nil {
		books, sections := []string{}, []string{}
		for _, f := range n.lib.Folders {
			switch folderDepth(f) {
			case 1:
				books = append(books, f)
			case 2:
				sections = append(sections, f)
			}
		}
		result["notebooks"], result["sections"] = books, sections
	} else {
		result["query"] = map[string]string{"host": c.host, "folder": c.folder, "filter": c.filter}
	}
	data, err := json.Marshal(result)
	if len(data) > 64<<10 {
		return "", errors.New("笔记列表过长，请直接指定笔记名称")
	}
	return string(data), err
}

func (n *notesView) assistantNoteIndex(l *noteLibrary, c assistantCall) (int, error) {
	index := -1
	for i, v := range l.Notes {
		if !v.Canvas || n.displayTitle(v) != c.noteTitle || c.folder != "" && v.Folder != c.folder {
			continue
		}
		if index >= 0 {
			return -1, errors.New("存在同名笔记，请指定分区或修改笔记名称")
		}
		index = i
	}
	if index < 0 {
		return -1, errors.New("未找到对应的笔记")
	}
	return index, nil
}

func (n *notesView) createAssistantFolder(c assistantCall) (string, error) {
	err := n.applyLibraryEdit(func(l *noteLibrary) error {
		if !l.folderExists(folderParent(c.folder)) {
			return errors.New("未找到笔记本")
		}
		if l.folderExists(c.folder) {
			return errors.New("已存在同名分区或笔记本")
		}
		_, err := l.addFolder(folderParent(c.folder), groupLeaf(c.folder))
		return err
	})
	if err != nil {
		return "", err
	}
	n.renderNotebookSidebar()
	if c.name == "create_notebook" {
		return n.a.trf("已新建笔记本「%s」", c.folder), nil
	}
	return n.a.trf("已新建分区「%s」", c.folder), nil
}

func (n *notesView) checkAssistantNoteTitle(l *noteLibrary, page libraryNote) error {
	title := n.displayTitle(page)
	for _, other := range l.Notes {
		if other.Canvas && other.ID != page.ID && other.Folder == page.Folder && n.displayTitle(other) == title {
			return errors.New("该分区已存在同名笔记")
		}
	}
	return nil
}

// Resolve the title again under the library write lock. A concurrent move,
// rename or replacement must not redirect an approved edit to a different page.
func (n *notesView) organizeAssistantNote(c assistantCall, original libraryNote, host *Profile) (string, error) {
	id := original.ID
	if n.compact != nil && n.compact.id == id {
		return "", errors.New("笔记正在编辑，请稍后重试")
	}
	var result string
	a := n.a
	err := n.applyLibraryEdit(func(l *noteLibrary) error {
		i, err := n.assistantNoteIndex(l, c)
		if err != nil {
			return err
		}
		v := &l.Notes[i]
		if v.ID != id || v.Folder != original.Folder {
			return errors.New("笔记页面已在其他窗口修改")
		}
		switch c.name {
		case "rename_note", "move_note":
			title, folder := v.Title, v.Folder
			if c.name == "rename_note" {
				title = c.destination
				result = a.trf("笔记「%s」已改名为「%s」", c.noteTitle, title)
			} else {
				folder = c.destination
				if !l.folderExists(folder) {
					return errors.New("未找到笔记分区")
				}
				result = a.trf("笔记「%s」已移至「%s」", c.noteTitle, folder)
			}
			if title == v.Title && folder == v.Folder {
				return nil
			}
			if folder != v.Folder {
				v.Order = l.nextNotebookOrder(folder)
			}
			v.Title, v.Folder = title, folder
			if err := n.checkAssistantNoteTitle(l, *v); err != nil {
				return err
			}
		case "link_note_host":
			result = a.trf("笔记「%s」已关联主机「%s」", c.noteTitle, c.host)
			if slices.Contains(v.Hosts, c.host) {
				return nil
			}
			v.Hosts = append(v.Hosts, c.host)
		case "unlink_note_host":
			if !slices.Contains(v.Hosts, c.host) {
				return errors.New("笔记与该主机没有直接关联")
			}
			v.Hosts = slices.DeleteFunc(v.Hosts, func(name string) bool { return name == c.host })
			result = a.trf("已取消笔记「%s」与主机「%s」的直接关联", c.noteTitle, c.host)
			if _, viaGroup := v.hostLinks(host); viaGroup {
				result += "\n" + a.tr("该笔记仍通过主机目录关联")
			}
		}
		v.Updated = time.Now().UTC()
		return nil
	})
	if err != nil {
		return "", err
	}
	if n.base.ID == id {
		n.restore(id)
	}
	if w := n.notebook; w != nil && w.pageID == id {
		page := n.lib.Notes[n.lib.index(id)]
		w.book, w.section = folderParent(page.Folder), page.Folder
		if w.title != nil {
			w.title.SetText(page.Title)
		}
	}
	n.renderNotebookSidebar()
	return result, nil
}
