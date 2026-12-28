package app

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

type zReviewTab struct {
	tab
	changes  *zTurnChanges
	data     *zChangeData
	selected int
	preview  bool
}

func (a *workspace) isReviewTab(t *tab) bool {
	return a.zReview != nil && t == &a.zReview.tab
}

func zChangeColors(t ui.Theme) (ui.Color, ui.Color) {
	if darkColor(t.Background) {
		return ui.RGB(100, 219, 159), ui.RGB(255, 137, 137)
	}
	return ui.RGB(10, 121, 73), ui.RGB(196, 49, 58)
}

func zCounts(theme ui.Theme, add, del int, reverse bool) *ui.Element {
	green, red := zChangeColors(theme)
	if reverse {
		add, del = del, add
	}
	return ui.Row(ui.Text("+"+strconv.Itoa(add)).TextColor(green).FontSize(12),
		ui.Text("−"+strconv.Itoa(del)).TextColor(red).FontSize(12)).Gap(6)
}

func (a *workspace) zChangeCard(c *zTurnChanges) *ui.Element {
	t := a.cfg.colorTheme()
	arrow := ui.Box(sizedGlyph("right", 13)).Size(14, 14)
	title := a.trf("已编辑 %d 个文件", c.Count)
	files := ui.Column().FillWidth().Hidden(true)
	expanded := false
	toggle := ui.Row(arrow, ui.Column(ui.WrappedText(title).FontSize(13).FillWidth(), zCounts(t, c.Added, c.Deleted, false)).Gap(3).Grow(1)).Gap(4).Grow(1).Label(title)
	toggle.OnClick(func() {
		expanded = !expanded
		files.Children().Hidden(!expanded)
		if !expanded {
			arrow.Children(sizedGlyph("right", 13))
			return
		}
		arrow.Children(sizedGlyph("down", 13))
		files.Children(ui.Text(a.tr("正在加载")).Muted().FontSize(12))
		go func() {
			d, err := c.load()
			a.post(func() {
				if !expanded {
					return
				}
				if err != nil {
					files.Children(ui.WrappedText(a.tr(err.Error())).TextColor(t.Danger).FillWidth())
					return
				}
				items := d.files
				list := ui.VirtualList(ui.VirtualListOptions{Count: len(items), EstimatedHeight: 30, Name: func(i int) string { return items[i].Path }}, func(i int) *ui.Element {
					f := items[i]
					stats := zCounts(t, f.Added, f.Deleted, false)
					if f.Binary {
						stats = ui.Text(a.tr("二进制文件")).Muted().FontSize(12)
					}
					return ui.Row(ui.Text(f.Path).FontSize(12).Clip().Grow(1), stats).Height(30).Gap(6).FillWidth().Label(f.Path).Tooltip(f.Path).OnClick(func() { a.openReview(c, i, false) })
				})
				files.Children(ui.Separator(), list.Element.Height(float32(30*min(7, len(items)))).FillWidth())
			})
		}()
	})
	undo := iconButton("ink-undo", a.tr("撤销本轮修改"), func() { a.openReview(c, -1, true) }).Size(26, 28)
	if c.isUndone() {
		undo = ui.Text(a.tr("已撤销")).TextColor(SuccessColor(a.cfg.colorTheme().Background)).FontSize(12)
	}
	width := float32(72)
	if a.cfg.language() == "en" {
		width = 100
	}
	view := ui.Button(a.tr("查看变更"), func() { a.openReview(c, -1, false) }).FontSize(12).Size(width, 30).Padding(0, 6)
	return ui.Column(ui.Row(toggle, undo, view).Gap(5).FillWidth(), files).Gap(8).Padding(10).Radius(12).Border(t.Border).Background(t.Raised).FillWidth()
}

func (a *workspace) openReview(c *zTurnChanges, index int, preview bool) {
	if a.zUndoBusy || preview && a.aiCancel != nil {
		a.noticeError(a.tr("请等待当前任务结束后再撤销"))
		return
	}
	if a.zReview == nil {
		a.zReview = &zReviewTab{}
		a.tabs = append(a.tabs, &a.zReview.tab)
	}
	r := a.zReview
	r.title = a.tr("文件变更")
	r.changes, r.selected, r.preview, r.data = c, index, preview, nil
	a.showReview()
	go func() {
		d, err := c.load()
		a.post(func() {
			if a.zReview != r || r.changes != c {
				return
			}
			if err != nil {
				a.removeTab(&r.tab)
				a.noticeError(a.tr(err.Error()))
				return
			}
			r.data = d
			if a.selectedTab() == &r.tab {
				a.showReview()
			}
		})
	}()
}

func (a *workspace) showReview() {
	r := a.zReview
	d, c := r.data, r.changes
	t := a.cfg.colorTheme()
	if d == nil {
		a.showPage("zcode-review", ui.Box(ui.Text(a.tr("正在加载")).Muted()).Center().Fill())
		return
	}
	names := []string{a.trf("全部文件（%d）", len(d.files))}
	for _, f := range d.files {
		names = append(names, f.Path)
	}
	body := ui.Box().Fill()
	stats := ui.Box()
	display := func() {
		add, del := c.Added, c.Deleted
		if r.selected >= 0 {
			f := d.files[r.selected]
			add, del = f.Added, f.Deleted
		}
		stats.Children(zCounts(t, add, del, r.preview))
		body.Children(a.zDiffView(d, r.selected, r.preview))
	}
	display()
	files := ui.Select(names, r.selected+1).Label(a.tr("选择变更文件")).Height(36).MaxWidth(340).Grow(1).OnSelect(func(index int) {
		r.selected = index - 1
		display()
	})
	switchMode := func() {
		if !r.preview {
			if a.aiCancel != nil || a.zUndoBusy {
				a.noticeError(a.tr("请等待当前任务结束后再撤销"))
				return
			}
			r.selected = -1
		}
		r.preview = !r.preview
		a.showReview()
	}
	actions := ui.Row().Gap(8)
	folder := ui.Row(sizedGlyph("folder", 14), ui.Text(d.Root).Muted().SelectableText().Clip().FontSize(12).Grow(1)).Gap(6).FillWidth().Tooltip(d.Root)
	note := ui.WrappedText("").FontSize(13).FillWidth().Hidden(true)
	if c.isUndone() {
		actions.Append(ui.Text(a.tr("已撤销")).TextColor(SuccessColor(a.cfg.colorTheme().Background)))
	} else if !r.preview {
		actions.Append(ui.Button(a.tr("撤销本轮修改"), switchMode))
	} else {
		folder = ui.Row(ui.Text(a.tr("撤销预览")).Bold().FontSize(13), folder.Grow(1)).Gap(10).FillWidth()
		cancel := ui.Button(a.tr("取消"), switchMode)
		confirm := ui.PrimaryButton(a.tr("确认撤销"), nil).Disabled(true)
		actions.Append(cancel, confirm)
		note.SetText(a.trf("将撤销本轮全部 %d 个文件的修改，包括任务期间的手动编辑。保留对话和暂存区。", len(d.files))).Hidden(false)
		check := func(apply bool) {
			if a.aiCancel != nil || a.zUndoBusy || a.isLocked() {
				a.noticeError(a.tr("请等待当前任务结束后再撤销"))
				return
			}
			if apply {
				a.zUndoBusy = true
			}
			confirm.Disabled(true).Busy(true)
			cancel.Disabled(apply)
			go func() {
				conflicts, err := c.undo(a.ctx, apply)
				a.post(func() {
					if apply {
						a.zUndoBusy = false
						if err == nil && a.zCodeMode && a.aiPaneOpen && a.aiPanePage == "chat" && a.aiCancel == nil {
							a.showChat()
						}
					}
					if a.zReview != r || r.data != d || !r.preview {
						return
					}
					cancel.Disabled(false)
					confirm.Busy(false)
					if err != nil {
						text := a.tr(err.Error())
						if len(conflicts) > 0 {
							text += "\n" + strings.Join(conflicts[:min(len(conflicts), 3)], " · ")
						}
						note.TextColor(t.Danger).SetText(text)
						return
					}
					if !apply {
						confirm.Disabled(false)
						return
					}
					r.preview = false
					if a.selectedTab() == &r.tab {
						a.showReview()
					}
					a.noticeSuccess(a.tr("已撤销本轮修改"))
				})
			}()
		}
		confirm.OnClick(func() { check(true) })
		check(false)
	}
	head := ui.Row(ui.Row(files, stats).Gap(10).Grow(1), actions).Gap(12).FillWidth()
	a.showPage("zcode-review", ui.Column(head, folder, note, body).Gap(10).Padding(14).Fill())
}

func (a *workspace) zDiffView(d *zChangeData, selected int, reverse bool) *ui.Element {
	t := a.cfg.colorTheme()
	green, red := zChangeColors(t)
	// Keep offsets only. Materialize text and widgets for visible rows.
	var lines []int32
	for i, f := range d.files {
		if selected >= 0 && selected != i {
			continue
		}
		lines = append(lines, -int32(i)-1)
		if f.Binary {
			continue
		}
		n := bytes.Index(d.patch[f.start:f.end], []byte("\n@@ "))
		if n < 0 {
			continue
		}
		for off := f.start + n + 1; off < f.end; {
			lines = append(lines, int32(off))
			n = bytes.IndexByte(d.patch[off:f.end], '\n')
			if n < 0 {
				break
			}
			off += n + 1
		}
	}
	list := ui.VirtualList(ui.VirtualListOptions{Count: len(lines), EstimatedHeight: 22, Selectable: func(int) bool { return false }}, func(i int) *ui.Element {
		off := lines[i]
		if off < 0 {
			f := d.files[-off-1]
			stats := zCounts(t, f.Added, f.Deleted, reverse)
			if f.Binary {
				stats = ui.Text(a.tr("二进制文件")).Muted().FontSize(12)
			}
			title := ui.Row(sizedGlyph("format-code", 15), ui.Text(f.Path).FontSize(14).Bold().Clip().Tooltip(f.Path).Grow(1))
			header, _, _ := bytes.Cut(d.patch[f.start:f.end], []byte("\n@@ "))
			add := bytes.Contains(header, []byte("\nnew file mode "))
			del := bytes.Contains(header, []byte("\ndeleted file mode "))
			if reverse {
				add, del = del, add
			}
			switch {
			case add:
				title.Append(ui.Text(a.tr("新增")).TextColor(green).FontSize(12))
			case del:
				title.Append(ui.Text(a.tr("删除")).TextColor(red).FontSize(12))
			case bytes.Contains(header, []byte("\nold mode ")):
				title.Append(ui.Text(a.tr("权限变更")).Muted().FontSize(12))
			}
			return title.Append(stats).Gap(8).Padding(0, 10).Height(38).Background(t.Raised).FillWidth()
		}
		b, _, _ := bytes.Cut(d.patch[off:], []byte{'\n'})
		line := string(b)
		if reverse && len(line) > 0 {
			switch line[0] {
			case '+':
				line = "-" + line[1:]
			case '-':
				line = "+" + line[1:]
			case '@':
				p := strings.SplitN(line, " ", 4)
				if len(p) == 4 {
					line = "@@ -" + strings.TrimPrefix(p[2], "+") + " +" + strings.TrimPrefix(p[1], "-") + " " + p[3]
				}
			}
		}
		text := ui.WrappedText(strings.ReplaceAll(line, "\t", "    ")).SelectableText().FontSize(13).FillWidth()
		row := ui.Box(text).Padding(2, 10).Radius(0).FillWidth()
		if len(line) == 0 {
			return row
		}
		switch line[0] {
		case '+', '-':
			color := green
			if line[0] == '-' {
				color = red
			}
			text.TextColor(color)
			row.Background(ui.RGBA(color.R, color.G, color.B, 22))
		case '@':
			text.TextColor(t.Accent)
		default:
			text.Muted()
		}
		return row
	})
	return list.Element.Fill().Border(t.Border).Radius(10)
}
