package app

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func sessionButton(host *historyTestHost, label string) fego.AccessNode {
	footer := host.node("操作栏").Bounds
	for _, node := range host.nodes {
		if node.Label == label && !node.Bounds.Empty() && node.Bounds.In(footer) {
			return node
		}
	}
	return fego.AccessNode{}
}

func TestTerminalFileMenuTargets(t *testing.T) {
	a := &workspace{hostPanelOpen: true}
	a.build()
	a.buildControlPanel()
	for _, protocol := range []string{"Local", "SSH", "SFTP", "Telnet", "Mosh", "串口"} {
		t.Run(protocol, func(t *testing.T) {
			tab := &tab{}
			shell := &terminalTab{tab: tab, a: a, localDir: t.TempDir(), screen: term.New(16, 4, 0)}
			tab.term = shell
			if protocol != "Local" {
				tab.profile = &Profile{Name: "fixture", Address: "localhost", Port: 22, Protocol: protocol}
			}
			a.active = tab
			menu := shell.contextMenu()
			for _, label := range []string{"打开所在文件夹", "文件"} {
				i := slices.IndexFunc(menu, func(item ui.MenuItem) bool { return item.Label == label })
				if i < 0 {
					t.Fatalf("missing %s", label)
				}
				item := menu[i]
				enabled := label == "打开所在文件夹" && protocol == "Local" || label == "文件" && (protocol == "SSH" || protocol == "SFTP" || protocol == "Mosh")
				if item.Disabled == enabled || (item.Action != nil) != enabled {
					t.Fatal(label, item.Disabled)
				}
				if enabled && label == "文件" {
					key := fileSession{profile: *tab.profile, owner: tab}
					b := &browser{app: a, ctx: context.Background(), fileSession: key, dir: "/remote"}
					b.initUI()
					a.fileViews = map[fileSession]*browser{key: b}
					item.Action()
					if a.fileView != b || !a.filesExpanded || a.active != tab || a.page != "" {
						t.Fatal("file menu did not open this session's SFTP panel")
					}
				}
			}
		})
	}
}

func TestFilePanelDoesNotPadHostsHeader(t *testing.T) {
	a := &workspace{hostPanelOpen: true, hostsCollapsed: true}
	a.build()
	a.buildControlPanel()
	a.hostPanel.Width(minPanelWidth).Hidden(false)
	b := &browser{app: a, dir: "/home"}
	b.initUI()
	a.fileView = b
	a.setFilesExpanded(true)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1280, Height: 900, Scale: 1.25}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	headers := a.controlList.Element.Bounds()
	check := func() {
		t.Helper()
		files := b.list.Element.Bounds()
		if headers.H != 4*controlRowHeight || headers.Y-files.Y-files.H != 1 {
			t.Fatalf("expected only the divider between files and the four headers: files %v, headers %v", files, headers)
		}
	}
	check()
	b.message("3项")
	frame()
	if b.note.Bounds().H == 0 || a.controlList.Element.Bounds() != headers {
		t.Fatal("file status missing or displaced the headers")
	}
	b.message("")
	frame()
	check()
}

func TestControlPanelKeyMenus(t *testing.T) {
	a := &workspace{hostPanelOpen: true, hostsCollapsed: true}
	a.build()
	a.buildControlPanel()
	a.hostPanel.Width(minPanelWidth).Hidden(false)
	a.controlKeys = []Identity{{ID: "id", Name: "Managed", Public: "test"}}
	a.cfg.KeyFiles = []string{"FileKey"}
	a.controlKeysLoaded, a.keysExpanded = true, true
	a.refreshControlRows()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	press := func(label string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 || n.Disabled {
			t.Fatalf("missing action %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		frame()
	}
	frame()
	for _, name := range []string{"Managed", "FileKey"} {
		for _, label := range []string{"复制公钥", "复制私钥", "关联证书", "删除"} {
			if h.node(label).ID != 0 {
				t.Fatalf("%s shown outside the key menu", label)
			}
		}
		press(a.trf("%s的更多操作", name))
		public := h.node("复制公钥")
		if public.ID == 0 || public.Disabled != (name == "FileKey") || h.node("复制私钥").ID == 0 ||
			(h.node("关联证书").ID != 0) != (name == "Managed") {
			t.Fatalf("incorrect actions for %s", name)
		}
		press("删除")
		if a.currentDialog() == nil || (h.node("FileKey\n原私钥文件会保留。").ID != 0) != (name == "FileKey") {
			t.Fatalf("unexpected deletion confirmation for %s", name)
		}
		press("取消")
	}
}

func TestControlPanelSnippetMenus(t *testing.T) {
	a := &workspace{ctx: t.Context(), hostPanelOpen: true, hostsCollapsed: true, snippetsExpanded: true}
	a.cfg.SnippetGroups = []string{"Tools", "Empty"}
	a.cfg.Snippets = []snippet{
		{Name: "Status", Command: "uptime"},
		{Name: "Deploy", Command: "echo ok", Group: "Tools", ShellScript: true},
	}
	a.build()
	a.buildControlPanel()
	a.hostPanel.Width(a.hostPanelTarget()).Hidden(false)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1300, Height: 1000, Scale: 1.25}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	for _, label := range []string{"运行", "修改", "删除", "批量运行"} {
		if h.node(label).ID != 0 {
			t.Fatalf("unexpected inline action %q", label)
		}
	}
	press := func(n fego.AccessNode) {
		t.Helper()
		if n.ID == 0 || n.Disabled || n.Bounds.Empty() {
			t.Fatalf("missing or disabled control %q", n.Label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		frame()
	}
	open := func(name string, want ...string) fego.AccessNode {
		t.Helper()
		more := h.node(a.trf("%s的更多操作", name))
		press(more)
		var labels []string
		parent := h.node("修改").Parent
		for _, n := range h.nodes {
			if n.Parent == parent && n.Role == "button" {
				labels = append(labels, n.Label)
			}
		}
		if !slices.Equal(labels, want) {
			t.Fatalf("%s actions = %v, want %v", name, labels, want)
		}
		return more
	}
	closeMenu := func() {
		v.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
		frame()
	}
	for _, name := range []string{"Tools", "Empty"} {
		more := open(name, "修改", "删除")
		add := slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool {
			return n.Parent == more.Parent && n.Label == "新增指令集" && n.Bounds.Max.X <= more.Bounds.Min.X
		})
		if !add || h.node("删除").Disabled != (name == "Tools") {
			t.Fatalf("wrong folder actions for %s", name)
		}
		closeMenu()
	}
	open("Status", "运行", "修改", "删除")
	if !h.node("运行").Disabled {
		t.Fatal("command requires an idle terminal")
	}
	closeMenu()
	open("Deploy", "运行", "修改", "删除")
	press(h.node("运行"))
	if h.node("选择批量运行的主机").ID == 0 {
		t.Fatal("script did not open host selection")
	}
	press(h.node("取消"))

	dest := &tab{title: "Shell"}
	dest.term = &terminalTab{a: a, tab: dest, ctx: t.Context(), screen: term.New(80, 24, 0), link: &displaySizeLink{}}
	a.tabs, a.active = []*tab{dest}, dest
	open("Status", "运行", "修改", "删除")
	press(h.node("运行"))
	if h.node("命令").Value != "uptime" || h.node("发送").ID == 0 {
		t.Fatal("command did not open the prefilled sender")
	}
}

func TestControlPanelSectionSearch(t *testing.T) {
	a := &workspace{hostPanelOpen: true}
	a.cfg.Hosts = []Profile{{Name: "Production", Address: "prod.local"}, {Name: "Staging", Address: "stage.local"}}
	a.controlKeys = []Identity{{Name: "Work key"}, {Name: "Personal key"}}
	a.cfg.Snippets = []snippet{{Name: "Disk usage", Command: "df"}, {Name: "List files", Command: "ls"}}
	a.build()
	a.buildControlPanel()
	a.notes = &notesView{a: a, lib: noteLibrary{Notes: []libraryNote{{ID: "1", Title: "Runbook", Body: "deploy"}, {ID: "2", Title: "Journal"}}}}
	a.controlKeysLoaded, a.keysExpanded, a.snippetsExpanded, a.notesExpanded = true, true, true, true
	a.refreshControlRows()
	a.hostPanel.Width(minPanelWidth).Hidden(false)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 960, Height: 1600, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	panel, list := a.hostPanel.Bounds(), a.controlList.Element.Bounds()
	if list.X != panel.X || list.W != panel.W-1 || list.Y != a.bar.Bounds().Y+a.bar.Bounds().H+1 {
		t.Fatalf("expected full-width content aligned below the tab bar, excluding the dividers: panel %v, list %v", panel, list)
	}
	cases := []struct{ label, headerAction, query, keep, hide string }{
		{"搜索主机", "新增主机", "prod.local", "Production", "Staging"},
		{"搜索密钥", "添加密钥", "work", "Work key", "Personal key"},
		{"搜索指令集", "新增指令集", "df", "Disk usage", "List files"},
		{"搜索笔记标题或正文", "新建笔记", "deploy", "Runbook", "Journal"},
	}
	for _, tc := range cases {
		field := h.node(tc.label)
		header, first := h.node(tc.headerAction), h.node(tc.keep)
		if field.ID == 0 || header.ID == 0 || first.ID == 0 || field.Bounds.Min.Y-header.Bounds.Max.Y < 8 {
			t.Fatalf("%s missing space after header: %v, %v", tc.label, header.Bounds, field.Bounds)
		}
		for _, text := range []string{tc.query[:1], tc.query} {
			v.Event(fego.Event{Kind: fego.AccessAction, AccessID: field.ID, Action: "setValue", Text: text})
			frame()
			if got := h.node(tc.label); got.ID != field.ID || got.Value != text {
				t.Fatalf("%s remounted during search: %+v", tc.label, got)
			}
		}
		if h.node(tc.hide).ID != 0 || h.node(tc.keep).Bounds.Min.Y-field.Bounds.Max.Y < 8 {
			t.Fatalf("%s filter or spacing before first result failed", tc.label)
		}
	}
	// All filters coexist. Clearing hosts only restores the host results.
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node(cases[0].label).ID, Action: "setValue", Text: ""})
	frame()
	for i, tc := range cases {
		if h.node(tc.keep).ID == 0 || (h.node(tc.hide).ID != 0) != (i == 0) || (i != 0 && h.node(tc.label).Value != tc.query) {
			t.Fatalf("clearing hosts changed the wrong section: %s", tc.label)
		}
	}
}

func TestControlPanelOpenLastNote(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context(), hostPanelOpen: true, notesExpanded: true}
	a.build()
	for range 11 {
		a.cfg.Hosts = append(a.cfg.Hosts, Profile{Name: rand.Text(), Protocol: "SSH", Address: "localhost", Port: 22})
	}
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	for _, name := range []string{"AI", "Flatpak", "golang", "安装", "杂笔"} {
		n.lib.addNotebookPage(libraryNote{ID: rand.Text(), Folder: "我的笔记/常规", Title: name, Canvas: true})
	}
	last := n.lib.Notes[len(n.lib.Notes)-1].ID
	a.notes = n
	a.buildControlPanel()
	a.hostPanel.Width(minPanelWidth).Hidden(false)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1200, Height: 880, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	a.controlList.ScrollToEnd()
	frame()
	row := h.node("杂笔").Bounds
	if row.Empty() || !a.controlList.AtEnd() {
		t.Fatalf("last note not visible at end: %v", row)
	}
	click := func() {
		for _, kind := range []fego.EventKind{fego.PointerDown, fego.PointerUp} {
			v.Event(fego.Event{Kind: kind, Button: 1, X: float32(row.Min.X + 74), Y: float32(row.Min.Y + row.Dy()/2)})
		}
		frame()
	}
	click()
	if n.base.ID != last || a.notebookVisible() || h.node("杂笔").Bounds != row {
		t.Fatalf("single click moved or opened the last note: %v -> %v", row, h.node("杂笔").Bounds)
	}
	click()
	if !a.notebookVisible() || n.canvas == nil || n.canvas.id != last {
		t.Fatal("double click did not open the last note")
	}
	if got := h.node("杂笔").Bounds; got != row {
		t.Fatalf("opening the notebook shifted the control panel: %v -> %v", row, got)
	}
	search := h.node("搜索笔记标题或正文")
	for _, query := range []string{"AI", "杂笔", ""} {
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: search.ID, Action: "setValue", Text: query})
		frame()
		keys := a.controlList.SelectedKeys()
		if query == "AI" {
			if len(keys) != 0 {
				t.Fatal("filtering out the selected note highlighted a different row")
			}
		} else if len(keys) != 1 || a.controlRows[keys[0]].text != "杂笔" {
			t.Fatalf("lost selected note after search %q", query)
		}
	}
}

func TestControlPanelNoteEditing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes.json")
	_, err := changeNotes(file, func(l *noteLibrary) error {
		l.Folders = []string{"work", "work/empty"}
		l.Notes = []libraryNote{{ID: "1", Folder: "work", Title: "Runbook", Body: "steps", Hosts: []string{"fixture"}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, hostPanelOpen: true}
	a.build()
	a.notes = &notesView{a: a, file: file, folded: map[string]bool{}}
	a.buildControlPanel()
	a.hostPanel.Width(minPanelWidth).Hidden(false)
	shell := ui.Text("visible session")
	a.body.Children(shell)
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 900, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	press := func(label string) {
		t.Helper()
		n := host.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		frame()
	}
	a.toggleControlSection(notesSection)
	frame()
	search := host.node("搜索笔记标题或正文")
	global := host.node("搜索主机、密钥和指令集")
	section := host.node("新建笔记")
	if search.ID == 0 || global.ID != 0 || section.ID == 0 || search.Bounds.Min.Y-section.Bounds.Max.Y < 8 || host.node("work").Bounds.Min.Y-search.Bounds.Max.Y < 8 {
		t.Fatal("missing notes search")
	}
	for _, tc := range []struct {
		query string
		match bool
	}{{"sTePs", true}, {"RUNBOOK", true}, {"fixture", false}, {"work", false}, {"", true}} {
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: search.ID, Action: "setValue", Text: tc.query})
		frame()
		if got := host.node("Runbook").ID != 0; got != tc.match {
			t.Fatalf("search %q matched %v", tc.query, got)
		}
	}
	row := host.node("Runbook").Bounds
	clickNote := func() {
		x, y := float32(row.Min.X+65), float32((row.Min.Y+row.Max.Y)/2)
		view.Event(fego.Event{Kind: fego.PointerDown, X: x, Y: y, Button: 1})
		view.Event(fego.Event{Kind: fego.PointerUp, X: x, Y: y, Button: 1})
		frame()
	}
	clickNote()
	if a.currentDialog() != nil || a.notes.base.ID != "1" {
		t.Fatal("single click should only select the note")
	}
	clickNote()
	editor := a.currentDialog()
	body := host.node("笔记正文")
	if editor == nil || editor != a.notes.dialog || body.Value != "steps" || body.Bounds.Dx() < 400 || body.Bounds.Dy() < 400 || !a.hostPanelOpen {
		t.Fatalf("note editor not mounted in a large dialog: %+v", body)
	}
	if host.node("steps").Bounds.Min.X < body.Bounds.Max.X {
		t.Fatal("missing side-by-side Markdown preview")
	}
	view.Event(fego.Event{Kind: fego.AccessAction, AccessID: body.ID, Action: "setSelection", Text: "0:5"})
	press("加粗")
	if host.node("笔记正文").Value != "**steps**" || host.node("steps").ID == 0 {
		t.Fatal("bold did not update the source and preview")
	}
	view.Event(fego.Event{Kind: fego.KeyDown, Key: "z", Control: true})
	frame()
	for _, label := range []string{"置顶", "移动到文件夹", "关联主机或目录", "导出Markdown", "删除笔记", "标签", "编辑", "保存", "确定", "已保存", "待保存", "fixture"} {
		if host.node(label).ID != 0 {
			t.Fatal("duplicate editor action", label)
		}
	}
	press("预览")
	if host.node("笔记正文").ID != 0 || host.node("steps").ID == 0 {
		t.Fatal("preview did not render body")
	}
	press("预览")
	press("分栏")
	press("查找和替换")
	set := func(label, value string) {
		node := host.node(label)
		if node.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: "setValue", Text: value})
		frame()
	}
	set("查找", "steps")
	set("替换为", "updated")
	press("下一个")
	press("全部替换")
	press("关闭查找和替换")
	press("分栏")
	heading, title := host.node("编辑笔记"), host.node("标题")
	if title.Value != "Runbook" || heading.ID == 0 || title.Bounds.Min.Y >= heading.Bounds.Max.Y || heading.Bounds.Min.Y >= title.Bounds.Max.Y {
		t.Fatalf("the editable title should be in the dialog header: %v, %v", heading.Bounds, title.Bounds)
	}
	set("标题", "Runbook v2")
	press("关闭")
	lib, err := readNoteLibrary(file)
	if err != nil || lib.Notes[0].Body != "updated" || lib.Notes[0].Title != "Runbook v2" {
		t.Fatal("panel edit not saved", err)
	}
	if a.currentDialog() != nil || host.node("笔记正文").ID != 0 || host.node("visible session").ID == 0 || host.node("Runbook v2").ID == 0 || !a.hostPanelOpen {
		t.Fatal("closing the editor changed the workspace")
	}
	press("Runbook v2的更多操作")
	press("关联")
	if a.currentDialog() == nil || host.node("本地终端").ID == 0 {
		t.Fatal("missing association dialog")
	}
	press("取消")
	if a.currentDialog() != nil {
		t.Fatal("association left an editor open")
	}
	press("新建笔记")
	if a.notes.base.ID == "" || a.notes.base.Folder != "" || host.node("笔记正文").ID == 0 {
		t.Fatal("new note did not open in its folder in the panel")
	}
	// Dismissing before the autosave timer fires must persist the draft.
	newID := a.notes.base.ID
	a.notes.draft.Body, a.notes.dirty = "saved on close", true
	press("关闭")
	lib, err = readNoteLibrary(file)
	if err != nil || lib.index(newID) < 0 || lib.Notes[lib.index(newID)].Body != "saved on close" {
		t.Fatalf("dismissal lost the draft: %v", err)
	}
	press("无标题笔记的更多操作")
	press("删除")
	if host.node("确定删除笔记「无标题笔记」？").ID == 0 {
		t.Fatal("missing named deletion prompt")
	}
	press("取消")
	press("无标题笔记的更多操作")
	press("删除")
	press("确定")
	if a.currentDialog() != nil || host.node("Runbook v2").ID == 0 || host.node("无标题笔记").ID != 0 {
		t.Fatal("deleting a note did not return to the panel list")
	}
	// Editing session notes keeps the terminal mounted at its full width.
	a.view = view
	a.active = &tab{term: &terminalTab{}}
	a.refreshActions()
	frame()
	noteButton := sessionButton(host, "笔记")
	if noteButton.ID == 0 || noteButton.Disabled || sessionButton(host, "录制").ID != 0 || sessionButton(host, "指令集").ID != 0 {
		t.Fatal("notes must be available in a session without linked notes")
	}
	view.Event(fego.Event{Kind: fego.AccessAction, AccessID: noteButton.ID, Action: "press"})
	frame()
	lib, err = readNoteLibrary(file)
	i := slices.IndexFunc(lib.Notes, func(note libraryNote) bool { return note.LocalTerminal })
	if err != nil || i < 0 {
		t.Fatal("empty session did not create a linked note", err)
	}
	local := lib.Notes[i]
	if _, err := time.Parse(time.DateTime, local.Title); err != nil || local.Body != "" || !local.forSession(&tab{}) {
		t.Fatalf("unexpected initial session note: %+v", local)
	}
	if a.doc.OverlayOpen() || host.node("打开笔记："+local.Title).ID == 0 || host.node("笔记内容").ID != 0 {
		t.Fatal("new note did not appear in the existing session list")
	}
	press("关闭笔记")
	if !a.notes.change(func(l *noteLibrary) error {
		note := &l.Notes[l.index(local.ID)]
		note.Title, note.Body = "Local log", "Local body"
		return nil
	}) {
		t.Fatal("fixture")
	}
	frame()
	if note := sessionButton(host, "笔记"); note.ID == 0 || note.Disabled {
		t.Fatal("association did not enable action")
	}
	for _, tc := range []struct {
		profile         *Profile
		id, title, body string
	}{{nil, local.ID, "Local log", "Local body"}, {&Profile{Name: "fixture"}, "1", "Runbook v2", "updated"}} {
		a.active.profile = tc.profile
		a.refreshActions()
		frame()
		before := a.body.Bounds()
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: sessionButton(host, "笔记").ID, Action: "press"})
		frame()
		if host.node("标题").ID != 0 || host.node("笔记内容").ID != 0 {
			t.Fatal("session notes should open on the linked list even for one note")
		}
		press("打开笔记：" + tc.title)
		title, content := host.node("标题"), host.node("笔记内容")
		if a.doc.OverlayOpen() || title.Value != tc.title || content.ID == 0 || content.Bounds.Min.X < 550 || content.Value != tc.body || a.notes.sessionDetail == nil || host.node("编辑笔记").ID != 0 || !a.hostPanelOpen || a.body.Bounds() != before {
			t.Fatal("unexpected session layer", content, before, a.body.Bounds())
		}
		for _, field := range []fego.AccessNode{title, content} {
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: field.ID, Action: "setSelection", Text: "0:3"})
			view.Event(fego.Event{Kind: fego.KeyDown, Key: "c", Control: true})
			if host.Clipboard() != field.Value[:3] {
				t.Fatal("cannot copy selected note text", field.Label, host.Clipboard())
			}
			view.Event(fego.Event{Kind: fego.Text, Text: "unexpected"})
			set(field.Label, "unexpected")
			if host.node(field.Label).Value != field.Value || a.notes.dirty {
				t.Fatal("note opened writable", field.Label)
			}
		}
		press("修改标题")
		if host.node("加粗").ID != 0 {
			t.Fatal("body toolbar visible during title edit")
		}
		if !host.node("标题").Focused || host.node("修改标题").ID != 0 || host.node("完成修改").ID != 0 {
			t.Fatal("title pencil did not focus title")
		}
		set("标题", tc.title+"修订")
		if tc.profile == nil {
			view.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
			frame()
			if host.node("修改标题").ID == 0 || a.notes.dirty {
				t.Fatal("submitting the title did not save it and restore its pencil")
			}
		}
		set("笔记内容", "unexpected")
		if host.node("笔记内容").Value != tc.body {
			t.Fatal("editing the title unlocked the body")
		}
		press("修改正文")
		if !host.node("笔记内容").Focused || host.node("修改正文").ID != 0 || host.node("完成修改").ID != 0 {
			t.Fatal("body pencil did not focus body")
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: content.ID, Action: "setSelection", Text: "0:3"})
		if tc.profile == nil {
			originalWidth := a.noteLayer.Bounds().W
			for _, width := range []float32{400, 200, 400, originalWidth} {
				a.noteLayer.Width(width)
				frame()
				a.notes.layoutSessionFormats()
				frame()
				first := host.node(noteFormats[0].label).Bounds
				columns := min(len(noteFormats), int((width-24+2)/26))
				for i, tool := range noteFormats {
					button := host.node(tool.label)
					r := button.Bounds
					if button.ID == 0 || r.Dx() < 24 || r.Dx() > 25 || r.Dy() < 26 || r.Dy() > 27 ||
						r.Min.X != first.Min.X+(i%columns)*26 || r.Min.Y != first.Min.Y+(i/columns)*28 {
						t.Fatalf("format %q at width %.0f: %v, first %v", tool.action, width, r, first)
					}
				}
				if !host.node("笔记内容").Focused || host.node("笔记内容").ID != content.ID {
					t.Fatal("wrapping the toolbar remounted the body or lost focus")
				}
			}
		}
		press("斜体")
		if host.node("笔记内容").Value != "*"+tc.body[:3]+"*"+tc.body[3:] || !host.node("笔记内容").Focused {
			t.Fatal("inline rich text action lost the selection or focus")
		}
		set("标题", "unexpected")
		if host.node("标题").Value != tc.title+"修订" {
			t.Fatal("editing the body unlocked the title")
		}
		set("笔记内容", "第一行\n第二行")
		a.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
		frame()
		set("笔记内容", "unexpected")
		if host.node("笔记内容").Value != "第一行\n第二行" || a.notes.dirty || host.node("修改正文").ID == 0 {
			t.Fatal("finishing the edit did not restore read mode")
		}
		if host.node("笔记内容").ID != content.ID || host.node("标题").ID != title.ID {
			t.Fatal("autosave remounted the inline editor")
		}
		press("修改正文")
		set("笔记内容", "第一行\n第二行！")
		press("关闭笔记")
		if a.body.Bounds() != before || host.node("笔记内容").ID != 0 {
			t.Fatal("closing notes changed session")
		}
		lib, err := readNoteLibrary(file)
		if err != nil || lib.index(tc.id) < 0 || lib.Notes[lib.index(tc.id)].Title != tc.title+"修订" || lib.Notes[lib.index(tc.id)].Body != "第一行\n第二行！" {
			t.Fatal("closing the session notes lost the last edit", err)
		}
	}
	// Open by host or group and save the selected ID before switching.
	a.active.profile.Group = "ops"
	if !a.notes.change(func(l *noteLibrary) error {
		l.Notes[l.index("1")].Groups = []string{"ops"}
		l.Notes = append(l.Notes,
			libraryNote{ID: "two", Title: "Second", Body: "another", Groups: []string{"ops"}},
			libraryNote{ID: "other", Title: "Unrelated", Body: "untouched", Hosts: []string{"another host"}})
		return nil
	}) {
		t.Fatal("fixture")
	}
	frame()
	if !a.handleShortcut(fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: "n"}) {
		t.Fatal("notes shortcut did not open the session notes")
	}
	frame()
	first := "打开笔记：Runbook v2修订"
	second := "打开笔记：Second"
	if n := slices.IndexFunc(host.nodes, func(node fego.AccessNode) bool { return node.Label == first }); n < 0 ||
		slices.ContainsFunc(host.nodes[n+1:], func(node fego.AccessNode) bool { return node.Label == first }) ||
		host.node(second).ID == 0 || host.node("打开笔记：Unrelated").ID != 0 || host.node("打开笔记：Local log修订").ID != 0 {
		t.Fatal("session list should contain exactly the distinct matching notes")
	}
	// A single pointer click opens the row; no editor for a sibling is mounted.
	rect := host.node(first).Bounds
	x, y := float32(rect.Min.X+12), float32((rect.Min.Y+rect.Max.Y)/2)
	view.Event(fego.Event{Kind: fego.PointerDown, X: x, Y: y, Button: 1})
	view.Event(fego.Event{Kind: fego.PointerUp, X: x, Y: y, Button: 1})
	frame()
	if host.node("笔记内容").Value != "第一行\n第二行！" || host.node(second).ID != 0 {
		t.Fatal("single click did not open the selected note")
	}
	press("修改正文")
	set("笔记内容", "first edited")
	a.notes.file = filepath.Join(file, "invalid")
	press("返回笔记列表")
	if host.node("笔记内容").Value != "first edited" || !a.notes.dirty {
		t.Fatal("failed save discarded the edit")
	}
	a.notes.file = file
	press("返回笔记列表")
	press(second)
	if host.node("笔记内容").Value != "another" || host.node("标题").Value != "Second" {
		t.Fatal("opening another note picked up the previous draft")
	}
	press("修改标题")
	set("标题", "Renamed")
	press("返回笔记列表")
	if host.node("打开笔记：Renamed").ID == 0 || host.node(first).ID == 0 || host.node(second).ID != 0 {
		t.Fatal("back did not restore the list with updated titles")
	}
	press("关闭笔记")
	lib, err = readNoteLibrary(file)
	if err != nil || len(lib.Notes) != 4 {
		t.Fatal("session navigation lost notes", err)
	}
	for _, want := range []struct{ id, title, body string }{
		{"1", "Runbook v2修订", "first edited"}, {"two", "Renamed", "another"},
		{"other", "Unrelated", "untouched"}, {local.ID, "Local log修订", "第一行\n第二行！"},
	} {
		idx := lib.index(want.id)
		if idx < 0 || lib.Notes[idx].Title != want.title || lib.Notes[idx].Body != want.body {
			t.Fatalf("lost or mixed edits for %s", want.id)
		}
	}
	if host.node("全部笔记").ID != 0 || host.node("本地终端").ID != 0 {
		t.Fatal("duplicate scope controls in the library")
	}
	press("更多操作")
	if host.node("导入Markdown").ID == 0 || host.node("导出ZIP").ID == 0 {
		t.Fatal("missing library operations in control panel")
	}
}

func TestNewSessionNoteLinksToHost(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir, err := dataDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := &workspace{}
	a.build()
	host := Profile{Name: "server", Group: "ops", Protocol: "SSH"}
	key := fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: "n"}
	for range 2 {
		a.active = &tab{profile: &host, term: &terminalTab{}}
		if !a.handleShortcut(key) || a.noteOwner != a.active || a.notes.sessionDetail != nil {
			t.Fatal("notes shortcut should open the existing list for the current connection")
		}
		a.closeSessionNotes()
		if a.notes != nil {
			t.Fatal("the closed notebook must release its library state")
		}
	}
	book, err := readNoteLibrary(filepath.Join(dir, notebookIndex))
	if err != nil || len(book.Notes) != 1 {
		t.Fatalf("reconnecting should reuse the linked note: %+v, %v", book.Notes, err)
	}
	note := book.Notes[0]
	if !slices.Equal(note.Hosts, []string{host.Name}) || note.LocalTerminal || len(note.Groups) != 0 || !note.Canvas {
		t.Fatalf("note should be blank and linked only to the host: %+v", note)
	}
}

func TestScopedNoteMenus(t *testing.T) {
	const folder = "Work/Inner"
	src := libraryNote{ID: "src", Title: "First", Body: "markdown", Hosts: []string{"server"}, Folder: "Work", Link: "/example.md", LocalTerminal: true, Pinned: true}
	a := &workspace{}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), "notes.json"), folded: map[string]bool{folder: true}}
	if !n.change(func(l *noteLibrary) error {
		l.Notes = []libraryNote{src, {ID: "other", Title: "Second"}}
		l.Folders = []string{"Work", folder}
		return nil
	}) {
		t.Fatal("fixture")
	}
	n.folder = "Work"
	n.restore("other")
	labels := func(items []ui.MenuItem) []string {
		var result []string
		for _, entry := range items {
			result = append(result, entry.Label)
		}
		return result
	}
	if got := labels(n.libraryMenu()); !slices.Equal(got, []string{"导入Markdown", "链接Markdown文件", "链接Markdown文件夹", "导出ZIP", "刷新"}) {
		t.Fatal("library menu", got)
	}
	folders := n.folderMenu(folder)
	if got := labels(folders); !slices.Equal(got, []string{"新建文件夹", "重命名", "粘贴", "导入Markdown", "链接Markdown文件", "链接Markdown文件夹", "删除"}) || !folders[2].Disabled {
		t.Fatal("folder menu", got)
	}
	deep := n.folderMenu("A/1/2/3/4")
	if !deep[0].Disabled || !deep[5].Disabled || deep[3].Disabled {
		t.Fatal("depth restrictions affect wrong actions")
	}
	menu := n.noteMenu("src")
	if got := labels(menu); !slices.Equal(got, []string{"复制", "取消置顶", "移动", "关联", "导出Markdown", "删除"}) {
		t.Fatal("note menu", got)
	}
	menu[0].Action()
	n.restore("other")
	paste := n.folderMenu(folder)[2]
	if paste.Disabled {
		t.Fatal("paste disabled after copy")
	}
	paste.Action()
	paste.Action()
	lib, err := readNoteLibrary(n.file)
	if err != nil || len(lib.Notes) != 4 {
		t.Fatal("paste", err)
	}
	for i, title := range []string{"First副本", "First副本 2"} {
		note := lib.Notes[2+i]
		if note.ID == "src" || note.ID == "" || note.Folder != folder || note.Body != src.Body || !slices.Equal(note.Hosts, src.Hosts) || note.Title != title || note.Link != "" || note.LocalTerminal || note.Pinned {
			t.Fatalf("invalid independent copy: %+v", note)
		}
	}
	menu[1].Action()
	if n.lib.Notes[0].Pinned || n.noteMenu("src")[1].Label != "置顶" || n.lib.Notes[1].Pinned {
		t.Fatal("pin affected wrong note")
	}
}

func TestControlPanelStaysOpenAcrossNavigation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{w: &fego.Window{}, hostPanelOpen: true, uiTyping: true}
	a.build()
	a.buildControlPanel()
	a.hostPanel.Width(maxPanelWidth).Hidden(false)
	a.panelContent.Width(maxPanelWidth)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: 1500, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		v.Event(fego.Event{Kind: fego.Paint})
		a.layoutTerminal()
		v.Event(fego.Event{Kind: fego.Paint})
	}
	a.toggleControlSection(snippetSection)
	if !a.snippetsExpanded || !a.hostsCollapsed {
		t.Fatal("selecting command sets should fold the hosts section")
	}
	a.controlQueries[snippetSection] = "needle"
	a.toggleControlSection(snippetSection)
	if !a.hostPanelOpen || a.controlQueries[snippetSection] != "needle" || !a.snippetsExpanded {
		t.Fatal("repeated sidebar click changed panel state")
	}
	a.snippetsExpanded = false
	a.toggleControlSection(snippetSection)
	if a.snippetsExpanded || a.controlQueries[snippetSection] != "needle" {
		t.Fatal("same sidebar item reopened a folded section")
	}
	a.notes = &notesView{a: a, folded: map[string]bool{}}
	a.notesExpanded, a.panelSection = true, notesSection
	a.toggleControlSection(notesSection)
	if !a.notesExpanded || a.controlQueries[snippetSection] != "needle" {
		t.Fatal("same notes item reset the notes search")
	}
	a.keysExpanded, a.snippetsExpanded = true, true
	a.toggleControlSection(hostSection)
	if a.panelSection != hostSection || a.controlQueries[hostSection] != "" || a.controlQueries[snippetSection] != "needle" || !a.hostPanelOpen {
		t.Fatal("different sidebar item did not switch sections")
	}
	if a.hostsCollapsed || a.keysExpanded || a.snippetsExpanded || a.notesExpanded {
		t.Fatal("selecting hosts should leave only the hosts section expanded")
	}
	a.openSettings()
	frame()
	if !a.hostPanelOpen || h.node("关闭控制面板").ID == 0 || h.node("会话").ID != 0 {
		t.Fatal("incorrect panel or sidebar when viewing settings")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("通用").ID, Action: "press"})
	frame()
	right := h.node("主题")
	if right.ID == 0 || right.Bounds.Max.X > minWindowWidth {
		t.Fatal("theme out of bounds", right.Bounds)
	}
	a.terminalSettings()
	frame()
	for _, size := range []int{minWindowWidth, 2300} {
		h.Width = size
		v.Event(fego.Event{Kind: fego.Resize, Width: size, Height: h.Height})
		frame()
		left, right := h.node("行间距"), h.node("列间距")
		plus := h.node("增大列间距")
		if plus.ID == 0 || size-plus.Bounds.Max.X != 48 || !a.hostPanelOpen {
			t.Fatalf("spacing clipped at %d: %v", size, plus.Bounds)
		}
		if (left.Bounds.Min.Y == right.Bounds.Min.Y) != (size == 2300) {
			t.Fatalf("settings pair did not adapt at %d: %v, %v", size, left.Bounds, right.Bounds)
		}
	}
	a.selectTab(nil)
	frame()
	if !a.hostPanelOpen || h.node("关闭控制面板").ID == 0 {
		t.Fatal("switching to the session closed the panel")
	}
}

func TestBusyTerminalCompactActions(t *testing.T) {
	a := &workspace{app: fego.NewApp(), w: &fego.Window{}}
	a.build()
	a.notes = &notesView{a: a}
	shell := &terminalTab{a: a, screen: term.New(80, 24, 0), link: &displaySizeLink{}}
	a.active = &tab{term: shell, profile: &Profile{Name: "test", Protocol: "SSH"}}
	shell.tab = a.active
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 960, Height: 600, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	draw := func() { a.refreshActions(); v.Event(fego.Event{Kind: fego.Paint}) }
	draw()
	send := sessionButton(h, "指令集")
	if send.ID == 0 {
		t.Fatal("idle shell missing command action")
	}
	shell.shellBusy = true
	draw()
	record, files := sessionButton(h, "录制"), sessionButton(h, "SFTP")
	if sessionButton(h, "指令集").ID != 0 || sessionButton(h, "笔记").ID == 0 || record.ID == 0 || files.ID == 0 || record.Bounds.Min.X != send.Bounds.Min.X || files.Bounds.Min.X-record.Bounds.Max.X != 3 {
		t.Fatalf("unexpected action layout: command %v, record %v, files %v", send.Bounds, record.Bounds, files.Bounds)
	}
	key := fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: "k"}
	if a.handleShortcut(key) {
		t.Fatal("busy shell accepted the command set shortcut")
	}
	shell.shellBusy = false
	draw()
	if sessionButton(h, "指令集").ID == 0 {
		t.Fatal("command action did not return after busy shell became idle")
	}
	if !a.handleShortcut(key) || a.currentDialog() == nil {
		t.Fatal("idle shell did not open the command set dialog")
	}
	a.doc.CloseDialog()
	shell.recording = &terminalRecording{}
	path := filepath.Join(t.TempDir(), "terminal.cast")
	shell.recordingPath = path
	draw()
	if sessionButton(h, "录制").ID != 0 || sessionButton(h, "停止录制").ID == 0 || a.handleShortcut(fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: "d"}) {
		t.Fatal("active recording still exposes the start action")
	}
	if !a.handleShortcut(fego.Event{Kind: fego.KeyDown, Control: true, Shift: true, Key: "x"}) || shell.recording != nil {
		t.Fatal("stop shortcut did not finish the recording")
	}
	a.recordingWrites.Wait()
	if _, err := readRecording(path); err != nil {
		t.Fatal("recording not saved", err)
	}
}
