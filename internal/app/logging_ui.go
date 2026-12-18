package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) logsPage() {
	p := a.cfg.Logs.normalized()
	level := ui.Select(a.trOptions([]string{"调试", "信息", "警告", "错误"}), slices.Index(logLevels, p.Level)).Width(140).Label(a.tr("日志级别"))
	level.OnSelect(func(i int) {
		next := a.cfg
		next.Logs.Level = logLevels[i]
		if !a.savePreferences(next) {
			level.SetSelected(slices.Index(logLevels, a.cfg.Logs.normalized().Level))
		}
	})
	compress := ui.Switch("", p.Compress).Label(a.tr("压缩归档"))
	compress.OnToggle(func(on bool) {
		next := a.cfg
		next.Logs.Compress = on
		if !a.savePreferences(next) {
			compress.SetChecked(!on)
		}
	})
	options := []string{a.tr("关闭"), a.tr("1天")}
	for _, d := range retentionDays[2:] {
		options = append(options, a.trf("%d天", d))
	}
	keep := ui.Select(options, slices.Index(retentionDays, p.Days)).Width(140).Label(a.tr("自动删除"))
	keep.OnSelect(func(i int) {
		next := a.cfg
		next.Logs.Days = retentionDays[i]
		if !a.savePreferences(next) {
			keep.SetSelected(slices.Index(retentionDays, a.cfg.Logs.normalized().Days))
		}
	})
	option := func(icon, title, hint string, control *ui.Element) *ui.Element {
		text := ui.Column(ui.Text(a.tr(title)), ui.WrappedText(a.tr(hint)).Muted().FontSize(13).FillWidth()).Gap(4).Grow(1)
		return ui.Row(glyph(icon), text, control).Gap(10).Padding(12, 18).FillWidth()
	}
	card := settingsCard(settingsRow("logs", a.tr("日志级别"), level),
		option("folder", "压缩归档", "自动压缩7天前的日志，归档后不再显示在列表中。", compress),
		option("history", "自动删除", "按日志日期清理到期文件，包括已压缩的归档。", keep))
	list := ui.Column().Gap(10).FillWidth()
	current := 1
	var refresh func()
	refresh = func() {
		dir, err := dataDirectory()
		var files []logFile
		if err == nil {
			files, err = listLogs(filepath.Join(dir, logsFolder), false)
		}
		if err != nil {
			list.Children(ui.Text(a.tr("无法打开日志目录")).TextColor(a.cfg.statusColor(true)))
			return
		}
		if len(files) == 0 {
			list.Children(settingsCard(ui.Box(ui.Text(a.tr("暂无记录")).Muted()).Height(64).Center().FillWidth()))
			return
		}
		const size = 10
		pages := (len(files) + size - 1) / size
		var show func(int)
		show = func(page int) {
			current = page
			var rows []*ui.Element
			start := (page - 1) * size
			for _, file := range files[start:min(start+size, len(files))] {
				open := func() { a.logViewer(filepath.Join(dir, logsFolder, file.name)) }
				remove := iconButton("trash", a.trf("删除%s", file.name), func() {
					a.confirmLogRemoval(file, refresh)
				})
				entry := ui.Row(glyph("file-item"), ui.Text(file.name).Grow(1).Clip(), ui.Text(sizeText(file.info.Size())).Muted()).
					Gap(10).Grow(1).Height(52).Label(file.name).OnClick(open)
				rows = append(rows, ui.Row(entry, iconButton("eye", a.tr("查看日志"), open), remove).Gap(6).Padding(0, 12, 0, 18).FillWidth())
			}
			list.Children(settingsCard(rows...))
			if len(files) > size {
				list.Append(listPagination(page, pages, len(files), show))
			}
		}
		show(min(current, pages))
	}
	refresh()
	a.featurePage("logs", "日志", card, settingsSection(a.tr("日志文件"), list, iconButton("refresh", a.tr("刷新"), refresh)))
	a.preferences.refreshLogs = refresh
}

func (a *workspace) confirmLogRemoval(file logFile, refresh func()) {
	if a.logs == nil || !file.matches(a.logs.writer.dir) {
		refresh()
		a.noticeError(a.tr("无法删除日志文件，请刷新列表后重试"))
		return
	}
	confirm := a.deleteButton(func() {
		err := a.logs.writer.remove(file)
		a.doc.CloseDialog()
		refresh()
		if err != nil {
			a.noticeError(a.tr("无法删除日志文件，请刷新列表后重试"))
		}
	})
	a.showDialog(a.deleteDialog(file.name, nil, confirm).Width(420), nil)
}

// Read backwards from a fixed offset so concurrent appends never shift a page.
// Cap both bytes and rows.
func readLogPage(path string, end int64) ([]string, int64, error) {
	if strings.HasSuffix(path, ".gz") {
		return nil, 0, os.ErrInvalid
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if end < 0 || end > st.Size() {
		end = st.Size()
	}
	start := max(0, end-32768)
	buf := make([]byte, end-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	buf = buf[:n]
	var lines []string
	for len(buf) > 0 && len(lines) < 20 {
		line := bytes.TrimSuffix(buf, []byte("\n"))
		i := bytes.LastIndexByte(line, '\n') + 1
		if i == 0 && start > 0 {
			if len(lines) > 0 {
				break
			}
			for i < len(line) && !utf8.RuneStart(line[i]) {
				i++
			}
		}
		if text := strings.TrimSpace(string(line[i:])); text != "" {
			lines = append(lines, text)
		}
		buf = buf[:i]
	}
	return lines, start + int64(len(buf)), nil
}

func (a *workspace) logRow(line string) *ui.Element {
	var fields map[string]any
	var record struct{ Ts, Level, Msg string }
	if json.Unmarshal([]byte(line), &record) != nil || record.Msg == "" {
		return ui.WrappedText(redactSensitive(line)).SelectableText().Padding(12, 18).FillWidth()
	}
	stamp := record.Ts
	if t, err := time.Parse("2006-01-02T15:04:05.000Z0700", stamp); err == nil {
		stamp = t.Local().Format("15:04:05.000")
	}
	title := ui.Text(strings.ToUpper(record.Level)).Bold().FontSize(13)
	if record.Level == "error" || record.Level == "fatal" || record.Level == "panic" {
		title.TextColor(a.cfg.statusColor(true))
	}
	row := ui.Column(ui.Row(ui.Text(stamp).Muted().FontSize(13), title).Gap(12),
		ui.WrappedText(redactSensitive(record.Msg)).SelectableText().FillWidth()).Gap(4).Padding(12, 18).FillWidth()
	if json.Unmarshal([]byte(line), &fields) == nil {
		for _, k := range []string{"ts", "level", "msg"} {
			delete(fields, k)
		}
		if len(fields) > 0 {
			raw, _ := json.Marshal(fields)
			row.Append(ui.WrappedText(redactSensitive(string(raw))).SelectableText().Muted().FontSize(13).FillWidth())
		}
	}
	return row
}

func (a *workspace) logViewer(path string) {
	var newer []int64
	var show func(int64)
	show = func(end int64) {
		lines, prev, err := readLogPage(path, end)
		back := ui.Row(glyph("back"), ui.Text(a.tr("日志"))).Gap(6).OnClick(a.logsPage)
		head := ui.Row(back, ui.Text(filepath.Base(path)).Bold().Grow(1).Clip(),
			iconButton("refresh", a.tr("刷新"), func() { newer = nil; show(-1) })).Gap(12).FillWidth()
		var rows []*ui.Element
		for _, line := range lines {
			rows = append(rows, a.logRow(line))
		}
		if err != nil {
			rows = append(rows, ui.Text(a.tr("无法读取日志文件，请刷新列表后重试")).TextColor(a.cfg.statusColor(true)).Padding(16))
		} else if len(lines) == 0 {
			rows = append(rows, ui.Box(ui.Text(a.tr("暂无记录")).Muted()).Height(64).Center().FillWidth())
		}
		parts := []*ui.Element{head}
		if len(newer) > 0 || prev > 0 {
			later := ui.Button(a.tr("上一页"), func() {
				i := len(newer) - 1
				offset := newer[i]
				newer = newer[:i]
				show(offset)
			}).Disabled(len(newer) == 0)
			earlier := ui.Button(a.tr("下一页"), func() { newer = append(newer, end); show(prev) }).Disabled(prev == 0)
			parts = append(parts, ui.Row(later, earlier).Gap(8).Justify(ui.End).FillWidth())
		}
		a.showSettingsPage("log-viewer", settingsSurface(append(parts, settingsCard(rows...))...))
	}
	show(-1)
}
