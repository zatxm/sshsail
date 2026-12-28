package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
	"golang.org/x/crypto/ssh"
)

type fileSession struct {
	profile Profile
	owner   *tab
}

// Moving a saved host between groups does not change its file connection.
func fileProfile(p Profile) Profile {
	p.Group = ""
	return p
}

type browser struct {
	chatTransfer  *chatTransfer
	afterChatList func()
	changeID      uint64
	chatChange    *chatFileChange
	fileSession
	shared                                                      *ssh.Client
	selectAfter                                                 string
	app                                                         *workspace
	ctx                                                         context.Context
	cancel                                                      context.CancelFunc
	worker                                                      *sftpclient.Worker
	panel, tools, crumbs, columns, note, filter, reload         *ui.Element
	list                                                        *ui.VirtualListView
	drawn                                                       map[int]*ui.Element
	entries, shown                                              []sftpclient.Entry
	dir, filterText                                             string
	lastFollow                                                  string
	archiveJobs                                                 int
	archiveIndicator, uploadStatus                              *ui.Element
	stopUploadRefresh                                           func()
	uploadID                                                    uint64
	uploadState                                                 sftpclient.TransferState
	uploadPercent                                               int
	listID                                                      uint64
	listReady                                                   chan struct{}
	listFailed                                                  bool
	savingPath                                                  string
	savedText                                                   func(error)
	afterDraftList                                              func()
	reviewedWrite                                               chan sftpclient.Result
	sortBy                                                      int
	desc, hidden, follow, pendingFollow, keyboard, loading, scp bool
}

func (a *workspace) openFiles(p Profile) { a.openFilesFor(p, a.active) }
func (a *workspace) openFilesFor(p Profile, target *tab) {
	if !p.supportsFiles() {
		return
	}
	if err := p.validate(); err != nil {
		a.problem(err)
		return
	}
	a.setHostPanel(true)
	a.collapseControlSections()
	key := fileSession{profile: fileProfile(p)}
	if target != nil && target.term != nil && !target.term.ended && target.profile != nil && fileProfile(*target.profile) == key.profile {
		key.owner = target
	} else {
		for _, t := range a.tabs {
			if t.profile != nil && fileProfile(*t.profile) == key.profile && t.term != nil && !t.term.ended {
				key.owner = t
				break
			}
		}
	}
	b := a.fileViews[key]
	if b == nil && key.owner != nil {
		standalone := fileSession{profile: key.profile}
		if b = a.fileViews[standalone]; b != nil {
			delete(a.fileViews, standalone)
			b.fileSession = key
			a.fileViews[key] = b
		}
	}
	if b == nil {
		ctx, cancel := context.WithCancel(a.connectionContext())
		b = &browser{app: a, fileSession: key, ctx: ctx, cancel: cancel, hidden: true, follow: true}
		if a.fileViews == nil {
			a.fileViews = make(map[fileSession]*browser)
		}
		a.fileViews[key] = b

		if b.owner != nil {
			if shell, ok := b.owner.term.link.(nativeShell); ok {
				b.shared = shell.conn.Client()
			}
		}
		b.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return openFileBrowserRemote(ctx, p, b.shared) }, nil)
		b.initUI()
		go b.receive()
	}
	a.fileView = b
	a.panelSection = filesSection
	a.setFilesExpanded(true)
	a.refreshRail()
	b.syncDirectory()
	if b.dir == "" && !b.loading {
		b.read("")
	}
}

func (b *browser) hide() {
	a := b.app
	for _, t := range b.worker.Transfers(nil) {
		if t.State == sftpclient.TransferRunning || t.State == sftpclient.TransferQueued || t.State == sftpclient.TransferPaused {
			a.fileView = nil
			a.filesExpanded = false
			b.keyboard = false
			a.updateFileSlot()
			return
		}
	}
	a.closeFiles(b)
}

func (a *workspace) closeFiles(b *browser) {
	b.cancel()
	b.notifyListReady()
	if watch := b.chatTransfer; watch != nil {
		watch.finish("文件面板已关闭，无法确认传输结果", true)
	}
	if b.chatChange != nil {
		b.chatChange.receipt.finish("文件面板已关闭，无法确认远程操作结果", true)
		b.chatChange = nil
	}
	if b.stopUploadRefresh != nil {
		b.stopUploadRefresh()
		b.stopUploadRefresh = nil
	}
	go b.worker.Close()
	delete(a.fileViews, b.fileSession)
	if a.fileView == b {
		a.fileView = nil
		a.filesExpanded = false
		if !a.closed {
			a.updateFileSlot()
		}
	}
	if b.list != nil {
		b.list.SetOptions(ui.VirtualListOptions{})
	}
	b.entries, b.shown, b.drawn = nil, nil, nil
}

func (a *workspace) setFilesExpanded(open bool) {
	if a.fileView == nil {
		return
	}
	a.filesExpanded = open
	a.fileView.keyboard = false
	a.updateFileSlot()
}

func (a *workspace) updateFileSlot() {
	if a.fileSlot == nil {
		return
	}
	b := a.fileView
	if a.filesExpanded && b != nil {
		a.controlBody.Children(a.fileSlot, a.controlList.Element)
	} else {
		a.controlBody.Children(a.controlList.Element, a.fileSlot)
	}
	if b == nil {
		a.controlList.Element.Grow(1)
		a.fileSlot.Children().Hidden(true)
		return
	}
	open := a.filesExpanded
	header := a.controlSection(a.tr("文件"), "files", open, func() {
		if a.filesExpanded {
			a.setFilesExpanded(false)
		} else {
			a.openFiles(b.profile)
		}
	},
		ui.Text(b.profile.Name).FontSize(12).MaxWidth(190).Muted().Clip().Tooltip(b.profile.Name),
		iconButton("close", a.tr("关闭文件面板"), b.hide).Tooltip("").Size(26, 28))
	a.fileSlot.Hidden(false)
	if open {
		// Keep the four collapsed section headers visible below the browser.
		a.controlList.Element.Grow(0).Height(4 * controlRowHeight)
		a.fileSlot.Grow(1).Children(header, b.panel)
		b.refreshUploadStatus()
		b.render()
	} else {
		a.controlList.Element.Grow(1)
		a.fileSlot.Grow(0).Children(header)
	}
}

func (b *browser) receive() {
	for {
		var r sftpclient.Result
		select {
		case <-b.ctx.Done():
			return
		case result, ok := <-b.worker.Results():
			if !ok {
				return
			}
			r = result
		}
		done := make(chan struct{})
		if !b.app.app.Post(func() {
			defer close(done)
			if b.ctx.Err() == nil && !b.app.closed {
				b.result(r)
			}
		}) {
			return
		}
		select {
		case <-done:
		case <-b.ctx.Done():
			return
		}
	}
}

func (b *browser) result(r sftpclient.Result) {
	if r.TransferID != 0 && b.handleChatTransfer(r) {
		return
	}
	if r.ChangeID != 0 {
		b.finishChatChange(r)
		return
	}
	if r.Operation == sftpclient.OperationList {
		if r.ListID != b.listID {
			return
		}
		b.loading = false
		defer b.notifyListReady()
		if b.reload != nil {
			b.reload.Busy(false).Disabled(false)
		}
		afterList := b.afterDraftList
		b.afterDraftList = nil
		if r.Err != nil {
			b.messageError(r.Err.Error())
			return
		}
		if !path.IsAbs(r.Path) {
			b.messageError(b.app.tr("无效的远程目录"))
			return
		}
		b.listFailed = false
		b.scp = r.Approximate
		changed := b.dir != r.Path
		b.dir, b.entries = r.Path, r.Entries
		b.showEntries(changed)
		b.selectPending()
		if changed {
			b.render()
		}
		b.message(b.app.trf("%d项", len(b.shown)))
		if b.pendingFollow {
			b.pendingFollow = false
			if b.follow && b.lastFollow != b.dir {
				// Wait for the final directory before asking for a file or draft.
				b.read(b.lastFollow)
				if b.loading {
					b.afterDraftList = afterList
				}
				return
			}
		}
		if afterList != nil {
			afterList()
		}
		return
	}
	if (r.Operation == sftpclient.OperationStoreText || r.Operation == sftpclient.OperationStoreReport) && b.reviewedWrite != nil {
		b.reviewedWrite <- r
		b.reviewedWrite = nil
		if r.Err == nil && (r.Operation == sftpclient.OperationStoreText || path.Dir(r.Path) == b.dir) {
			b.read(b.dir)
		}
		return
	}
	if r.Operation == sftpclient.OperationSaveText && r.Path == b.savingPath {
		saved := b.savedText
		b.savedText, b.savingPath = nil, ""
		if saved != nil {
			saved(r.Err)
		}
	}
	if r.Err != nil {
		if r.TransferID != 0 && errors.Is(r.Err, sftpclient.ErrDestinationExists) && b.visible() && !b.app.doc.OverlayOpen() {
			b.retryDialog(r.TransferID, r.Err.Error(), nil)
		}
		b.messageError(r.Err.Error())
		return
	}
	switch r.Operation {
	case sftpclient.OperationOpenDocument:
		if b.visible() {
			b.previewImage(r)
		}
	case sftpclient.OperationOpenText:
		if b.visible() {
			b.editText(r)
		}
	case sftpclient.OperationDownload:
		b.messageSuccess(b.app.tr("下载完成") + " · " + filepath.Base(r.LocalPath))
	default:
		if !b.loading {
			b.read(b.dir)
		}
	}
}

func (b *browser) visible() bool {
	return b.ctx.Err() == nil && b.app.hostPanelOpen && b.app.filesExpanded && b.app.fileView == b
}
func (b *browser) message(s string) { b.note.Muted().SetText(s).Tooltip(s).Hidden(s == "") }
func (b *browser) messageSuccess(s string) {
	b.note.TextColor(SuccessColor(b.app.cfg.colorTheme().Background)).SetText(s).Tooltip(s).Hidden(s == "")
}
func (b *browser) messageError(s string) {
	b.note.TextColor(b.app.cfg.colorTheme().Danger).SetText(s).Tooltip(s).Hidden(s == "")
}
func (b *browser) queued(ok bool) {
	if !ok {
		b.messageError(b.app.tr("操作队列已满"))
	} else {
		b.refreshUploadStatus()
	}
}

// Wake chat on completion, close or replacement of the pending listing.
func (b *browser) notifyListReady() {
	if finish := b.afterChatList; finish != nil {
		b.afterChatList = nil
		finish()
	}
	if b.listReady != nil {
		close(b.listReady)
		b.listReady = nil
	}
}

func (b *browser) read(dir string) {
	// Invalidate the old request first. Following the terminal can replace a
	// listing from inside its own result handler before chat sees it.
	b.listID++
	b.loading = true
	b.listFailed = true
	b.notifyListReady()
	b.message("")
	if b.reload != nil {
		b.reload.Busy(true).Disabled(true)
	}
	if dir != "" && !path.IsAbs(dir) {
		dir = path.Join(b.dir, dir)
	}
	if !b.worker.ListWithID(dir, b.listID) {
		b.loading = false
		if b.reload != nil {
			b.reload.Busy(false).Disabled(false)
		}
		b.queued(false)
	}
}

func (b *browser) initUI() {
	b.tools = ui.Row().Gap(2).FillWidth().Padding(0, 8).Height(34)
	b.crumbs = ui.Row().Gap(2).FillWidth().Padding(0, 8).Height(31)
	b.columns = ui.Row().FillWidth().Gap(4).Padding(0, 10).Height(25)
	b.uploadStatus = ui.Text("").FontSize(11).Hidden(true)
	b.archiveIndicator = ui.Box().Size(18, 18).Hidden(true)
	b.note = ui.Text("").FontSize(11).Muted().Clip().Hidden(true)
	b.filter = ui.TextInput("").Hidden(true).FillWidth().OnChange(func(s string) { b.filterText = s; b.showEntries(true) })
	b.drawn = make(map[int]*ui.Element)
	b.list = ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: 27}, b.fileRow)
	b.list.OnSubmit(func(i int) {
		if i >= 0 && i < len(b.shown) {
			b.openEntry(b.shown[i])
		}
	})
	header := ui.Column(b.tools, b.crumbs, b.filter, ui.Separator(), b.columns, ui.Separator()).Gap(2)
	status := ui.Row(b.archiveIndicator, b.uploadStatus, b.note.Grow(1)).Gap(4).Padding(0, 10)
	b.panel = ui.Column(header, b.list.Element.Grow(1).FillWidth(), status, ui.Separator()).
		Grow(1).FillWidth().Clip().Gap(0)
}

func (b *browser) showEntries(reset bool) {
	var names map[string]bool
	if !reset {
		names = map[string]bool{}
		for _, e := range b.selection() {
			names[e.Name] = true
		}
	}
	b.shown = b.shown[:0]
	query := strings.ToLower(b.filterText)
	for _, e := range b.entries {
		if !b.hidden && strings.HasPrefix(e.Name, ".") || !strings.Contains(strings.ToLower(e.Name), query) {
			continue
		}
		b.shown = append(b.shown, e)
	}
	slices.SortStableFunc(b.shown, func(a, c sftpclient.Entry) int {
		if a.IsDir() != c.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		n := 0
		switch b.sortBy {
		case 1:
			n = cmp.Compare(a.Size, c.Size)
		case 2:
			n = a.ModTime.Compare(c.ModTime)
		}
		if n == 0 {
			n = cmp.Compare(a.Name, c.Name)
		}
		if b.desc {
			return -n
		}
		return n
	})
	clear(b.drawn)
	b.list.SetOptions(ui.VirtualListOptions{Count: len(b.shown), EstimatedHeight: 27, MultiSelect: true, Name: func(i int) string { return b.shown[i].Name }})
	var selected []int
	for i, e := range b.shown {
		if names[e.Name] {
			selected = append(selected, i)
		}
	}
	b.list.SetSelectedKeys(selected...)
	if reset {
		b.list.ScrollTo(0)
	}
}

func sizeText(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, u := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}
	return fmt.Sprint(n)
}
func (b *browser) selection() []sftpclient.Entry {
	var out []sftpclient.Entry
	for _, i := range b.list.SelectedKeys() {
		if i >= 0 && i < len(b.shown) {
			out = append(out, b.shown[i])
		}
	}
	return out
}
func (b *browser) selectPending() {
	if b.selectAfter == "" {
		return
	}
	for i, e := range b.shown {
		if e.Name == b.selectAfter {
			b.list.SetSelectedKeys(i)
			b.list.ScrollIntoView(i)
			break
		}
	}
	b.selectAfter = ""
}
func (b *browser) fileRow(i int) *ui.Element {
	e := b.shown[i]
	icon := "file-item"
	size := sizeText(e.Size)
	if e.IsDir() {
		icon = "folder-item"
		size = "—"
	} else if e.IsLink() {
		icon = "file-link"
	}
	name := ui.Text(e.Name).FontSize(13).Grow(1).Clip().Tooltip(e.Name)
	row := ui.Row(glyph(icon), name, ui.Text(size).Muted().FontSize(11).Width(60), ui.Text(e.ModTime.Local().Format("01/02 15:04")).Muted().FontSize(11).Width(80)).FillWidth().Height(27).Gap(4).Padding(0, 10)
	if len(b.drawn) > 100 {
		first, last := b.list.Visible()
		for k := range b.drawn {
			if k < first || k > last {
				delete(b.drawn, k)
			}
		}
	}
	b.drawn[i] = row
	return row
}

func (b *browser) render() {
	a := b.app
	btn := func(icon, label string, fn func()) *ui.Element { return iconButton(icon, a.tr(label), fn).Size(28, 28) }
	follow := btn("follow-dir", "跟随终端目录", func() {
		b.follow = !b.follow
		if b.follow {
			b.syncDirectory()
		}
		b.render()
	}).Disabled(b.owner == nil)
	if b.follow && b.owner != nil {
		follow.Background(a.cfg.colorTheme().Raised)
	}
	eye := btn("eye", "显示隐藏文件", func() { b.hidden = !b.hidden; b.showEntries(false); b.render() })
	if b.hidden {
		eye.Background(a.cfg.colorTheme().Raised)
	}
	var more *ui.Element
	more = btn("more", "更多操作", func() { b.menu(more, b.menuItems()) })
	b.reload = btn("refresh", "刷新", func() { b.read(b.dir) }).Busy(b.loading).Disabled(b.loading)
	b.tools.Children(
		btn("upload-file", "上传文件", func() { b.upload(false) }),
		btn("upload-folder", "上传文件夹", func() { b.upload(true) }),
		btn("file-add", "新建文件", func() { b.create("file") }).Disabled(b.profile.Protocol == "FTP"),
		btn("folder-add", "新建文件夹", func() { b.create("folder") }),
		btn("file-link", "新建符号链接", func() { b.create("link") }).Disabled(b.profile.Protocol == "FTP"),
		b.reload,
		follow, btn("terminal", "在终端中定位", b.locateTerminal).Disabled(b.owner == nil),
		eye, ui.Box().Grow(1), more,
	)
	b.filter.Placeholder(a.tr("筛选文件"))
	b.renderCrumbs()
	var cols []*ui.Element
	for i, label := range []string{"名称", "大小", "修改时间"} {
		title := a.tr(label)
		if b.sortBy == i {
			if b.desc {
				title += " ↓"
			} else {
				title += " ↑"
			}
		}
		el := ui.Text(title).Muted().FontSize(12).Clip().OnClick(func() {
			if b.sortBy == i {
				b.desc = !b.desc
			} else {
				b.sortBy = i
				b.desc = false
			}
			b.showEntries(false)
			b.render()
		})
		if i == 0 {
			el.Grow(1)
		} else if i == 1 {
			el.Width(60)
		} else {
			el.Width(80)
		}
		cols = append(cols, el)
	}
	b.columns.Children(cols...)
}

func (b *browser) menu(anchor *ui.Element, items []ui.MenuItem) {
	r := anchor.Bounds()
	b.app.doc.ContextMenu(anchor, r.X, r.Y+r.H, items...)
}
func (b *browser) openEntry(e sftpclient.Entry) {
	p := path.Join(b.dir, e.Name)
	if e.IsDir() {
		b.read(p)
	} else if isImageFile(e.Name) {
		b.queued(b.worker.OpenDocument(p, 20<<20))
	} else {
		b.queued(b.worker.OpenText(p))
	}
}
func (b *browser) syncDirectory() {
	if !b.follow || b.owner == nil {
		return
	}
	if cwd, ok := b.owner.term.screen.WorkingDirectory(); ok && path.IsAbs(cwd.Path) && cwd.Path != b.lastFollow {
		b.lastFollow = cwd.Path
		if b.loading {
			b.pendingFollow = true
		} else if b.dir != cwd.Path {
			b.read(cwd.Path)
		}
	}
}
func (b *browser) handleEvent(e fego.Event) bool {
	if !b.visible() {
		return false
	}
	a := b.app
	if e.Kind == fego.PointerDown || e.Kind == fego.PointerUp && e.Button == 3 {
		scale := a.contentScale()
		x, y := e.X/scale, e.Y/scale
		r := b.list.Bounds()
		inside := x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
		b.keyboard = inside
		if inside && e.Button == 3 {
			if e.Kind == fego.PointerUp {
				first, last := b.list.Visible()
				for i, row := range b.drawn {
					if i < first || i > last {
						continue
					}
					rr := row.Bounds()
					if y >= rr.Y && y < rr.Y+rr.H {
						if !slices.Contains(b.list.SelectedKeys(), i) {
							b.list.SetSelectedKeys(i)
						}
						break
					}
				}
				a.doc.ContextMenu(b.list.Element, x, y, b.menuItems()...)
			}
			return true
		}
	}
	if b.keyboard && !a.uiTyping {
		switch e.Kind {
		case fego.KeyDown, fego.KeyUp, fego.Text, fego.TextEdit, fego.TextSelection:
			if e.Control && strings.EqualFold(e.Key, "f") {
				if e.Kind == fego.KeyDown {
					b.find()
				}
				return true
			}
			if e.Key == "Escape" {
				b.keyboard = false
				return true
			}
			if e.Control || e.Super || e.Alt {
				if a.handleShortcut(e) {
					return true
				}
			}
			a.view.Event(e)
			return true
		}
	}
	return false
}
