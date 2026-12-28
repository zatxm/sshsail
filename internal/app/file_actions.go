package app

import (
	"bytes"
	"errors"
	"fmt"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/scpclient"
	"github.com/zatxm/sshsail/internal/sftpclient"
	"golang.org/x/crypto/ssh"
)

func (b *browser) bookmarkKey() string {
	return b.profile.bookmarkKey()
}
func (p Profile) bookmarkKey() string {
	return fmt.Sprintf("ssh://%s@%s:%d/%s", p.User, p.Address, p.Port, p.Name)
}
func (b *browser) renderCrumbs() {
	a := b.app
	parts := []*ui.Element{iconButton("up", a.tr("上级目录"), func() {
		b.read(path.Dir(b.dir))
	}).Size(25, 26).Disabled(b.dir == "")}
	sub := strings.FieldsFunc(b.dir, func(r rune) bool { return r == '/' })
	add := func(label, target string, last bool) {
		el := ui.Text(label).FontSize(13).Clip().Tooltip(target).OnClick(func() { b.read(target) })
		if last {
			el.Grow(1)
		} else {
			el.MaxWidth(70)
		}
		parts = append(parts, el)
	}
	add("/", "/", len(sub) == 0)
	p := "/"
	for i, v := range sub {
		p = path.Join(p, v)
		if len(sub) > 3 && i < len(sub)-2 {
			if i == 0 {
				parts = append(parts, ui.Text("…").OnClick(b.goTo))
			}
			continue
		}
		parts = append(parts, sizedGlyph("right", 14))
		add(v, p, i == len(sub)-1)
	}
	var book *ui.Element
	book = iconButton("star", a.tr("目录书签"), func() {
		labels := a.cfg.FileBookmarks[b.bookmarkKey()]
		items := []ui.MenuItem{{Label: a.tr("收藏当前目录"), Disabled: b.dir == "" || slices.Contains(labels, b.dir), Action: func() { b.bookmark(true) }}, {Label: a.tr("移除当前书签"), Disabled: !slices.Contains(labels, b.dir), Action: func() { b.bookmark(false) }}}
		for _, p := range labels {
			items = append(items, ui.MenuItem{Label: p, Action: func() { b.read(p) }})
		}
		b.menu(book, items)
	}).Size(26, 26)
	if slices.Contains(a.cfg.FileBookmarks[b.bookmarkKey()], b.dir) {
		book.Background(a.cfg.colorTheme().Raised)
	}
	parts = append(parts, iconButton("down", a.tr("转到目录"), b.goTo).Size(24, 26), book)
	b.crumbs.Children(parts...)
}

func (b *browser) bookmark(add bool) {
	key := b.bookmarkKey()
	cfg := b.app.cfg
	cfg.FileBookmarks = maps.Clone(cfg.FileBookmarks)
	if cfg.FileBookmarks == nil {
		cfg.FileBookmarks = make(map[string][]string)
	}
	values := slices.Clone(cfg.FileBookmarks[key])
	if add {
		if b.dir == "" || slices.Contains(values, b.dir) {
			return
		}
		values = append(values, b.dir)
	} else {
		values = slices.DeleteFunc(values, func(p string) bool { return p == b.dir })
	}
	cfg.FileBookmarks[key] = values
	if b.app.savePreferences(cfg) {
		b.renderCrumbs()
	}
}

func (b *browser) input(title, label, value string, run func(string) error) {
	a := b.app
	entry := ui.TextInput(value).FloatingLabel(a.tr(label)).FillWidth()
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	ok := func() {
		if b.ctx.Err() != nil {
			return
		}
		if err := run(entry.Text()); err != nil {
			msg.SetText(a.tr(err.Error()))
			return
		}
		a.doc.CloseDialog()
	}
	entry.OnSubmit(ok)
	a.showDialog(ui.Dialog(a.tr(title), ui.Column(entry, msg).FillWidth(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("确定"), ok)).Width(410), nil)
}
func (b *browser) goTo() {
	b.input("转到目录", "路径", b.dir, func(v string) error {
		if v == "" {
			return errors.New("请输入路径")
		}
		b.read(v)
		return nil
	})
}
func (b *browser) find() {
	b.filter.Hidden(false)
	b.input("筛选文件", "名称", b.filterText, func(v string) error { b.filter.SetText(v); b.filter.Hidden(v == ""); return nil })
}
func validLeaf(v string) bool {
	return v != "" && v != "." && v != ".." && path.Base(v) == v && !strings.ContainsRune(v, 0)
}
func (b *browser) create(kind string) {
	if b.dir == "" || b.loading {
		return
	}
	dir := b.dir
	a := b.app
	if kind == "link" {
		name := ui.TextInput("").FloatingLabel(a.tr("链接名称"))
		target := ui.TextInput("").FloatingLabel(a.tr("目标路径"))
		msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
		a.showDialog(ui.Dialog(a.tr("新建符号链接"), ui.Column(name, target, msg).FillWidth(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("创建"), func() {
			if !validLeaf(name.Text()) || target.Text() == "" {
				msg.SetText(a.tr("请输入有效名称和目标路径"))
				return
			}
			if !b.worker.Symlink(path.Join(dir, name.Text()), target.Text()) {
				msg.SetText(a.tr("操作队列已满"))
				return
			}
			a.doc.CloseDialog()
		})).Width(420), nil)
		return
	}
	label := "新建文件"
	if kind == "folder" {
		label = "新建文件夹"
	}
	b.input(label, "名称", "", func(v string) error {
		if !validLeaf(v) {
			return errors.New("请输入有效名称")
		}
		remote := path.Join(dir, v)
		ok := false
		if kind == "folder" {
			ok = b.worker.CreateDirectory(remote)
		} else {
			ok = b.worker.CreateFile(remote)
		}
		if !ok {
			return errors.New("操作队列已满")
		}
		return nil
	})
}

func (b *browser) locateTerminal() {
	t := b.owner
	if t == nil || b.dir == "" || !b.visible() || t != b.app.active || !t.term.canSendSnippet() || t.term.editingLine {
		b.messageError(b.app.tr("请在对应SSH终端的空闲提示符下操作"))
		return
	}
	if strings.IndexFunc(b.dir, unicode.IsControl) >= 0 {
		b.messageError(b.app.tr("无效的远程目录"))
		return
	}
	if !t.term.screen.AtPrompt() {
		cursor := t.term.screen.Cursor()
		prefix, ok := t.term.screen.AppendCellText(nil, cursor.Y, 0, cursor.X)
		line := strings.TrimSpace(string(prefix))
		last, _ := utf8.DecodeLastRuneInString(line)
		if !ok || line == "" || strings.TrimSpace(t.term.screen.RowText(cursor.Y)) != line || !strings.ContainsRune("$#%❯➜", last) {
			b.messageError(b.app.tr("请在对应SSH终端的空闲提示符下操作"))
			return
		}
	}
	q, err := scpclient.Quote(b.dir)
	if err != nil {
		b.messageError(err.Error())
		return
	}
	t.term.send([]byte("command cd -- " + q + "\r"))
	b.keyboard = false
}

func (b *browser) upload(folder bool) { b.pickUpload(folder, nil, nil) }

func (b *browser) pickUpload(folder bool, valid func() bool, watch *chatTransfer) {
	if b.dir == "" {
		watch.reject(errChatDirectoryChanged.Error())
		return
	}
	dir := b.dir
	title := "上传文件"
	var opts []zenity.Option
	if folder {
		title = "上传文件夹"
		opts = append(opts, zenity.Directory())
	}
	home, _ := os.UserHomeDir()
	title = b.app.tr(title)
	if valid != nil {
		title += " · " + b.profile.Name + " · " + dir
	}
	b.app.pickFile(title, b.app.tr("上传"), home, false, func(local string) {
		if !b.visible() || !watch.valid() || valid != nil && (!valid() || b.dir != dir) {
			watch.reject(errChatDirectoryChanged.Error())
			return
		}
		id, ok := b.worker.QueueUpload(local, path.Join(dir, filepath.Base(local)), folder, sftpclient.ExistingFail)
		b.queued(ok)
		watch.started(id, ok, sftpclient.ExistingFail)
		if ok {
			b.messageSuccess(b.app.tr("已加入传输队列"))
		}
	}, watch.reject, opts...)
}
func (b *browser) download() {
	b.pickDownload(b.selection(), nil, nil)
}

func (b *browser) pickDownload(sel []sftpclient.Entry, valid func() bool, watch *chatTransfer) {
	if len(sel) == 0 {
		return
	}
	dir := b.dir
	home, _ := os.UserHomeDir()
	title := b.app.tr("选择下载目录")
	if valid != nil {
		title += " · " + b.profile.Name + " · " + path.Join(dir, sel[0].Name)
	}
	b.app.pickFile(title, b.app.tr("下载"), home, false, func(local string) {
		if !b.visible() || !watch.valid() || valid != nil && !valid() {
			watch.reject(errChatDirectoryChanged.Error())
			return
		}
		for _, e := range sel {
			base := sftpclient.SafeLocalName(e.Name)
			if !filepath.IsLocal(base) || filepath.Base(base) != base {
				watch.reject("请输入有效名称")
				b.messageError(b.app.tr("请输入有效名称"))
				return
			}
			id, ok := b.worker.QueueDownload(path.Join(dir, e.Name), filepath.Join(local, base), e.IsDir(), sftpclient.ExistingFail)
			watch.started(id, ok, sftpclient.ExistingFail)
			if !ok {
				b.queued(false)
				return
			}
		}
		b.messageSuccess(b.app.tr("已加入传输队列"))
	}, watch.reject, zenity.Directory())
}

func (b *browser) menuItems() []ui.MenuItem {
	a := b.app
	sel := b.selection()
	n := len(sel)
	item := func(label string, enabled bool, fn func()) ui.MenuItem {
		return ui.MenuItem{Label: a.tr(label), Disabled: !enabled, Action: fn}
	}
	items := []ui.MenuItem{item("打开", n == 1, func() { b.openEntry(sel[0]) }), item("筛选文件", true, b.find), item("搜索子目录", b.dir != "", b.searchTree), item("转到目录", true, b.goTo), item("传输队列", true, b.transfers)}
	selectedPaths := make([]string, 0, n)
	for _, e := range sel {
		selectedPaths = append(selectedPaths, path.Join(b.dir, e.Name))
	}
	items = append(items,
		item("复制选中文件", n > 0 && !b.scp, func() {
			a.fileCopy = &fileCopySelection{profile: b.profile, dir: b.dir, paths: selectedPaths}
			b.messageSuccess(a.tr("已复制文件，可前往目标目录粘贴"))
		}),
		item("粘贴文件", a.fileCopy != nil && !b.scp && b.dir != "", b.pasteFiles),
		item("移动到目录", n > 0, func() {
			b.input("移动到目录", "目标路径", b.dir, func(v string) error {
				if v == "" {
					return errors.New("请输入路径")
				}
				if !path.IsAbs(v) {
					v = path.Join(b.dir, v)
				}
				if !b.worker.MoveSelection(selectedPaths, v) {
					return errors.New("操作队列已满")
				}
				return nil
			})
		}),
		item("更改所有者", n > 0 && !b.scp && b.profile.Protocol != "FTP", func() { b.changeOwner(selectedPaths) }))
	if n == 1 && b.profile.nativeSSH() {
		if sel[0].Mode.IsDir() {
			items = append(items, item("压缩文件夹", true, func() { b.archive(sel[0].Name, true) }))
		} else if archiveKindOf(sel[0].Name) != archiveNone {
			items = append(items, item("解压到新目录", true, func() { b.archive(sel[0].Name, false) }))
		}
	}
	items = append(items, item("下载选中项", n > 0, b.download), item("复制路径", n > 0, func() {
		paths := make([]string, 0, n)
		for _, e := range sel {
			paths = append(paths, path.Join(b.dir, e.Name))
		}
		a.w.SetClipboard(strings.Join(paths, "\n"))
	}),
		item("重命名", n == 1, func() {
			old := path.Join(b.dir, sel[0].Name)
			b.input("重命名", "名称", sel[0].Name, func(v string) error {
				if !validLeaf(v) {
					return errors.New("请输入有效名称")
				}
				b.queued(b.worker.Rename(old, path.Join(path.Dir(old), v)))
				return nil
			})
		}),
		item("修改权限", n > 0, func() {
			b.input("修改权限", "八进制权限", fmt.Sprintf("%03o", sel[0].Mode.Perm()), func(v string) error {
				m, err := strconv.ParseUint(v, 8, 9)
				if err != nil {
					return errors.New("请输入000至777的八进制权限")
				}
				var paths []string
				for _, e := range sel {
					paths = append(paths, path.Join(b.dir, e.Name))
				}
				b.queued(b.worker.ChmodSelection(paths, os.FileMode(m), false))
				return nil
			})
		}),
		item("删除选中项", n > 0, func() {
			dir := b.dir
			names := make([]string, 0, n)
			for _, e := range sel {
				names = append(names, e.Name)
			}
			a.showDialog(a.deleteDialog(a.trf("选中的%d个远程项目", n), ui.Text(strings.Join(names, "、")+"\n"+a.tr("选中文件夹中的内容也会删除。")), a.deleteButton(func() {
				a.doc.CloseDialog()
				for _, e := range sel {
					p := path.Join(dir, e.Name)
					var ok bool
					if e.Mode.IsDir() {
						ok = b.worker.RemoveDirectory(p)
					} else {
						ok = b.worker.RemoveFile(p)
					}
					if !ok {
						b.queued(false)
						break
					}
				}
			})).Width(450), nil)
		}))
	return items
}

func (b *browser) editText(r sftpclient.Result) {
	a := b.app
	doc := r.Document
	editor := ui.TextArea(doc.Text).FillWidth().Grow(1)
	status := ui.Text("").Muted().Clip()
	var panel *ui.Element
	save := ui.PrimaryButton(a.tr("保存"), nil).Disabled(b.scp || b.profile.Protocol == "FTP")
	save.OnClick(func() {
		if b.savingPath != "" {
			status.Muted().SetText(a.tr("正在保存…"))
			return
		}
		if !b.worker.SaveText(r.Path, editor.Text(), doc.Revision, doc.UTF8BOM) {
			status.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr("操作队列已满"))
			return
		}
		save.Busy(true).Disabled(true)
		status.SetText("")
		b.savingPath = r.Path
		b.savedText = func(err error) {
			if a.currentDialog() != panel {
				return
			}
			if err != nil {
				save.Busy(false).Disabled(false)
				status.TextColor(a.cfg.colorTheme().Danger).SetText(err.Error())
				return
			}
			a.doc.CloseDialog()
		}
	})
	panel = ui.Dialog(path.Base(r.Path), ui.Column(editor, status).Fill().Gap(4), ui.Button(a.tr("关闭"), a.doc.CloseDialog), save).Width(720).Height(490)
	a.showDialog(panel, func() { b.savedText = nil })
}

func (b *browser) retryDialog(id uint64, dest string, resumed func()) {
	b.retryOptions(ui.Text(dest).TextColor(b.app.cfg.colorTheme().Danger).Clip().Tooltip(dest), func() (uint64, uint64) { return id, 0 }, resumed, nil)
}

func (b *browser) retryOptions(detail *ui.Element, selected func() (uint64, uint64), resumed func(), watch *chatTransfer) {
	a := b.app
	confirmed := false
	retry := func(policy sftpclient.ExistingPolicy) {
		confirmed = true
		id, order := selected()
		a.doc.CloseDialog()
		if id == 0 || !watch.valid() || !b.worker.RetryAttempt(id, order, policy) {
			if watch != nil {
				watch.reject("无法重试，请检查会话和传输队列")
			} else {
				a.noticeError("无法重试，请检查会话和传输队列")
			}
			return
		}
		watch.started(id, true, policy)
		b.refreshUploadStatus()
		if resumed != nil {
			resumed()
		}
	}
	a.showDialog(ui.Dialog(a.tr("传输冲突或重试"), detail, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.Button(a.tr("跳过已有文件"), func() { retry(sftpclient.ExistingSkip) }), ui.Button(a.tr("续传"), func() { retry(sftpclient.ExistingResume) }), ui.Button(a.tr("替换"), func() { retry(sftpclient.ExistingReplace) })).Width(520), func() {
		if !confirmed {
			watch.reject("已取消重试")
		}
	})
}

func (b *browser) refreshUploadStatus() {
	if b.worker == nil || b.uploadStatus == nil || !b.visible() {
		return
	}
	t, exists := b.worker.PanelUpload()
	pct, known := t.UploadPercent()
	if !known {
		pct = -1
	}
	if t.ID != b.uploadID || t.State != b.uploadState || pct != b.uploadPercent {
		b.uploadID, b.uploadState, b.uploadPercent = t.ID, t.State, pct
		show := exists && (t.State == sftpclient.TransferRunning || t.State == sftpclient.TransferQueued || t.State == sftpclient.TransferPaused || t.State == sftpclient.TransferCompleted)
		b.uploadStatus.Hidden(!show)
		if show {
			label := b.app.tr("上传")
			if t.State == sftpclient.TransferPaused {
				label += " · " + b.app.tr("已暂停")
			} else if t.State == sftpclient.TransferQueued {
				label += " · " + b.app.tr("已排队")
			}
			if known {
				label += " " + strconv.Itoa(pct) + "%"
			}
			b.uploadStatus.SetText(label).Tooltip(t.Source)
		}
	}
	if b.stopUploadRefresh == nil && (t.State == sftpclient.TransferQueued || t.State == sftpclient.TransferRunning) {
		b.stopUploadRefresh = b.app.w.After(350*time.Millisecond, func() {
			b.stopUploadRefresh = nil
			b.refreshUploadStatus()
		})
	}
}

func (b *browser) transfers() {
	a := b.app
	rows := ui.Column().FillWidth().Gap(5)
	panel := ui.Dialog(a.tr("传输队列"), ui.ScrollView(rows).Height(280).FillWidth(), ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(590)
	var stop func()
	var tasks []sftpclient.TransferSnapshot
	var refresh func()
	refresh = func() {
		if a.currentDialog() != panel || b.ctx.Err() != nil {
			return
		}
		tasks = b.worker.Transfers(tasks)
		entries := make([]*ui.Element, 0, len(tasks))
		active := false
		for _, t := range tasks {
			names := []string{"", "已排队", "传输中", "已完成", "失败", "已取消", "已暂停", "已中断"}
			state := a.tr(names[t.State])
			running := t.State == sftpclient.TransferRunning || t.State == sftpclient.TransferQueued
			label := ui.Text(path.Base(filepath.ToSlash(t.Source)) + " · " + state).Grow(1).Clip().Tooltip(t.Source + " → " + t.Destination + " " + t.Error)
			if t.State == sftpclient.TransferFailed || t.State == sftpclient.TransferInterrupted {
				label.TextColor(a.cfg.colorTheme().Danger)
			} else if t.State == sftpclient.TransferCompleted {
				label.TextColor(a.cfg.resultColor(false))
			}
			button := func(id, title string, action func()) *ui.Element {
				return iconButton(id, a.tr(title), func() {
					action()
					b.refreshUploadStatus()
					if stop != nil {
						stop()
					}
					refresh()
				}).Size(26, 26)
			}
			size := sizeText(t.BytesDone) + " / " + sizeText(t.BytesTotal)
			if pct, ok := t.UploadPercent(); ok {
				size = strconv.Itoa(pct) + "% · " + size
			}
			items := []*ui.Element{label, ui.Text(size).FontSize(11).Muted()}
			switch {
			case running:
				active = true
				items = append(items, button("pause", "暂停", func() { b.worker.Pause(t.ID) }), button("close", "取消", func() { b.worker.CancelTransfer(t.ID) }))
			case t.State == sftpclient.TransferPaused:
				items = append(items, button("play", "继续", func() { b.worker.Resume(t.ID) }), button("close", "取消", func() { b.worker.CancelTransfer(t.ID) }))
			default:
				if t.Retryable {
					items = append(items, button("refresh", "重试", func() { b.retryDialog(t.ID, t.Error, refresh) }))
				}
				items = append(items, button("close", "移除", func() { b.worker.ForgetTransfer(t.ID) }))
			}
			entries = append(entries, ui.Row(items...).FillWidth().Gap(6).Height(30))
		}
		if len(entries) == 0 {
			entries = append(entries, ui.Text(a.tr("暂无传输任务")).Muted())
		}
		rows.Children(entries...)
		if active {
			stop = a.w.After(350*time.Millisecond, refresh)
		}
	}
	a.showDialog(panel, func() {
		if stop != nil {
			stop()
		}
	})
	refresh()
}

func isImageFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp", ".tif", ".tiff":
		return true
	}
	return false
}

func (b *browser) previewImage(r sftpclient.Result) {
	go func() {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(r.Data))
		var img image.Image
		if err == nil {
			if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (16<<20)/cfg.Height {
				err = errors.New("图片超过1600万像素")
			} else {
				img, _, err = image.Decode(bytes.NewReader(r.Data))
			}
		}
		b.app.post(func() {
			if !b.visible() {
				return
			}
			if err != nil {
				b.messageError(b.app.tr(err.Error()))
				return
			}
			w, h := float32(cfg.Width), float32(cfg.Height)
			scale := min(float32(1), 640/w, 420/h)
			b.app.showDialog(ui.Dialog(path.Base(r.Path), ui.Box(ui.Image(img).Size(w*scale, h*scale)).Center(), ui.Button(b.app.tr("关闭"), b.app.doc.CloseDialog)).Width(max(320, w*scale+64)), nil)
		})
	}()
}

type fileCopySelection struct {
	profile Profile
	dir     string
	paths   []string
}

func (b *browser) pasteFiles() {
	src := b.app.fileCopy
	if src == nil || b.dir == "" {
		return
	}
	if src.profile == b.profile {
		for _, p := range src.paths {
			if b.dir == src.dir || b.dir == p || strings.HasPrefix(b.dir, p+"/") {
				b.messageError(b.app.tr("请选择其他目标目录"))
				return
			}
		}
	}
	var shared *ssh.Client
	for _, other := range b.app.fileViews {
		if other.profile == src.profile && other.shared != nil {
			shared = other.shared
			break
		}
	}
	request := sftpclient.RemoteCopyRequest{Source: func() (sftpclient.Remote, error) { return openFileBrowserRemote(b.ctx, src.profile, shared) }, SourceRoot: src.dir, Sources: src.paths, Destination: b.dir, Recursive: true, Policy: sftpclient.ExistingFail}
	_, ok := b.worker.QueueRemoteCopy(request)
	b.queued(ok)
	if ok {
		b.messageSuccess(b.app.tr("已加入传输队列"))
	}
}
func (b *browser) changeOwner(paths []string) {
	a := b.app
	owner := ui.TextInput("").FloatingLabel(a.tr("所有者"))
	group := ui.TextInput("").FloatingLabel(a.tr("用户组"))
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	a.showDialog(ui.Dialog(a.tr("更改所有者"), ui.Column(owner, group, msg).FillWidth(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), func() {
		o, g := strings.TrimSpace(owner.Text()), strings.TrimSpace(group.Text())
		if o == "" || g == "" {
			msg.SetText(a.tr("请输入所有者和用户组"))
			return
		}
		a.doc.CloseDialog()
		for _, p := range paths {
			if !b.worker.Chown(p, o, g) {
				b.queued(false)
				return
			}
		}
	})).Width(420), nil)
}
