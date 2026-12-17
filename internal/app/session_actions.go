package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
	"go.uber.org/zap"
)

func (a *workspace) sessionAction(action string) func() {
	if a.page != "" || a.active == nil || a.active.term == nil {
		return nil
	}
	t := a.active.term
	switch action {
	case "send-snippet":
		if t.canSendSnippet() {
			return func() { a.pickSnippet(t) }
		}
	case "record":
		if t.recording == nil && t.link != nil && !t.ended {
			return func() { a.startRecording(t) }
		}
	case "stop-recording":
		if t.recording != nil {
			return t.stopRecording
		}
	case "files":
		if a.activeFileSession() {
			return func() { a.shortcut("files") }
		}
	case "session-notes":
		return a.openSessionNotes
	}
	return nil
}

func (a *workspace) refreshActions() {
	if a.page != "" || a.active == nil || a.active.term == nil {
		a.actions.Children().Hidden(true)
		return
	}
	t := a.active.term
	button := func(id, label string, action func()) *ui.Element {
		return iconButton(id, a.tr(label), action).Size(30, 28)
	}
	var actions []*ui.Element
	if run := a.sessionAction("send-snippet"); run != nil {
		actions = append(actions, button("command-set", "指令集", run))
	}
	if run := a.sessionAction("stop-recording"); run != nil {
		actions = append(actions, button("stop-recording", "停止录制", run).Background(a.cfg.colorTheme().Raised))
	} else if run := a.sessionAction("record"); run != nil {
		actions = append(actions, button("record", "录制", run))
	}
	if a.mcp != nil && t.tab.mcpID != "" {
		a.mcp.pruneJobs()
		if j := a.mcp.jobs[t.latestJobID]; j != nil && j.shared(a.cfg.MCP) {
			actions = append(actions, button("terminal", "后台任务", func() { a.showJob(j) }))
		}
	}
	if run := a.sessionAction("files"); run != nil {
		actions = append(actions, button("open-sftp", "SFTP", run))
	}
	actions = append(actions, button("notes", "笔记", a.openSessionNotes))
	if t.canMonitor() {
		actions = append(actions, button("host-monitor", "监控", a.toggleMonitor))
	}
	a.actions.Children(actions...).Hidden(false)
}

func (a *workspace) startRecording(t *terminalTab) {
	a.pickRecordingPath(t, nil)
}

func (a *workspace) pickRecordingPath(t *terminalTab, valid func() bool) {
	home, _ := os.UserHomeDir()
	file := filepath.Join(home, "sshsail-"+time.Now().Format("20060102-150405")+".cast")
	a.filePicker(a.tr("保存终端录制（包含键盘输入）"), a.tr("开始录制"), file, true, func(path string) {
		if t.ctx.Err() != nil || !t.active() || t.ended || t.link == nil || t.recording != nil || valid != nil && !valid() {
			return
		}
		if a.recordingPaths[path] {
			a.noticeError("此文件正在录制")
			return
		}
		if a.recordingPaths == nil {
			a.recordingPaths = make(map[string]bool)
		}
		a.recordingPaths[path] = true
		cols, rows := t.screen.Size()
		t.recording = &terminalRecording{wall: time.Now(), active: true, cols: cols, rows: rows}
		t.recordingPath = path
		a.refreshTabs()
		a.refreshActions()
	}, zenity.FileFilter{Name: "asciicast", Patterns: []string{"*.cast"}})
}

func (t *terminalTab) capture(direction terminalRecordingDirection, data []byte) {
	r := t.recording
	if r == nil {
		return
	}
	r.append(time.Since(r.wall), direction, data)
	if r.truncated {
		t.stopRecording()
	}
}

func (t *terminalTab) stopRecording() {
	t.finishRecording(nil)
}

func (t *terminalTab) finishRecording(receipt *operationReceipt) {
	r := t.recording
	if r == nil {
		return
	}
	path, title := t.recordingPath, t.tab.displayTitle()
	t.recording = nil
	t.recordingPath = ""
	r.stop()
	a := t.a
	if !a.closed {
		a.refreshTabs()
		if t.active() {
			a.refreshActions()
		}
	}
	a.recordingWrites.Add(1)
	go func() {
		defer a.recordingWrites.Done()
		label := "录制已保存"
		if r.truncated {
			label = "已达到录制上限，文件已保存"
		}
		data := encodeAsciicast(r, title)
		err := writeAtomic(path, bytes.NewReader(data))
		if err != nil {
			label = "已停止录制，文件保存失败"
			// Preserve the buffer if the selected volume was disconnected.
			if dir, e := dataDirectory(); e == nil {
				if f, e := os.CreateTemp(dir, "recovered-*.cast"); e == nil {
					_, writeErr := f.Write(data)
					closeErr := f.Close()
					if writeErr == nil && closeErr == nil {
						label = "录制未能保存到指定位置，已在本机保留恢复副本"
						pathSaved := f.Name()
						err = fmt.Errorf("%w · %s", err, pathSaved)
					} else {
						_ = os.Remove(f.Name())
					}
				}
			}
			zap.L().Error("保存终端录制失败", zap.Error(err))
		}
		receipt.finish(label, err != nil)
		a.post(func() {
			delete(a.recordingPaths, path)
			if err != nil {
				a.problem(err)
				return
			}
			a.notice(a.tr(label) + " · " + filepath.Base(path))
		})
	}()
}

func (a *workspace) openRecording(button *ui.Element) {
	home, _ := os.UserHomeDir()
	a.filePicker(a.tr("查看录制"), a.tr("打开"), home, false, func(path string) {
		if button != nil {
			button.Busy(true).Disabled(true)
		}
		go func() {
			file, err := readRecording(path)
			a.post(func() {
				if button != nil {
					button.Busy(false).Disabled(false)
				}
				if err != nil {
					a.problem(err)
					return
				}
				a.playRecording(file, filepath.Base(path))
			})
		}()
	}, zenity.FileFilter{Name: "asciicast", Patterns: []string{"*.cast"}})
}

func readRecording(path string) (*recordingFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > recordingFileMaxBytes {
		return nil, fmt.Errorf("无效的录制文件")
	}
	data, err := io.ReadAll(io.LimitReader(f, recordingFileMaxBytes+1))
	if err != nil {
		return nil, err
	}
	return decodeRecordingFile(data)
}

// The playback terminal has no shell, callback for replies or clipboard.
func (a *workspace) playRecording(file *recordingFile, name string) {
	t := &terminalTab{a: a}
	reset := func() { t.screen = term.New(file.cols, file.rows, 0); t.setTheme(a.cfg.colorTheme()) }
	t.panel = ui.Column().Gap(0)
	reset()
	rows := make([]*ui.Element, file.rows)
	for i := range rows {
		rows[i] = ui.Canvas(1, float32(t.fontStyle().cellHeight), func(p *ui.Painter) { t.drawRow(p, i) }).FillWidth()
	}
	t.panel.Children(rows...)
	width, height, _ := a.w.Size()
	scale := a.contentScale()
	dialogWidth := float32(width)/scale - 48
	visible := max(1, int(dialogWidth-72)/t.fontStyle().cellWidth)
	pan := ui.Slider(0, 0, float64(max(1, file.cols-visible))).Label(a.tr("水平滚动")).Grow(1)
	pan.OnValue(func(v float64) {
		t.firstColumn = int(v + .5)
		for _, row := range rows {
			row.Refresh()
		}
	})
	span := file.duration()
	at := time.Duration(0)
	idx := 0
	rate := 1.0
	playing := false
	var cancel func()
	stop := func() {
		playing = false
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	clock := ui.Text("")
	track := ui.Slider(0, 0, max(.001, span.Seconds())).Grow(1).Label(a.tr("播放进度"))
	toggle := ui.Button(a.tr("播放"), nil)
	seek := func(pos time.Duration) {
		pos = min(span, max(0, pos))
		changed := false
		if pos < at {
			reset()
			idx = 0
			changed = true
		}
		for idx < len(file.events) && file.events[idx].at <= pos {
			ev := file.events[idx]
			if ev.direction == terminalRecordingOutput {
				t.screen.Write(ev.data)
				changed = true
			}
			idx++
		}
		at = pos
		if changed {
			for _, row := range rows {
				row.Refresh()
			}
		}
		clock.SetText(fmt.Sprintf("%d:%02d / %d:%02d", int(at.Minutes()), int(at.Seconds())%60, int(span.Minutes()), int(span.Seconds())%60))
		track.SetValue(pos.Seconds())
	}
	var anchor time.Time
	var from time.Duration
	var tick func()
	tick = func() {
		if !playing {
			return
		}
		seek(from + time.Duration(float64(time.Since(anchor))*rate))
		if at >= span {
			stop()
			toggle.SetText(a.tr("播放"))
			return
		}
		cancel = a.w.After(60*time.Millisecond, tick)
	}
	play := func() {
		if playing {
			stop()
			toggle.SetText(a.tr("播放"))
			return
		}
		if at >= span {
			seek(0)
		}
		playing = true
		anchor = time.Now()
		from = at
		toggle.SetText(a.tr("暂停"))
		tick()
	}
	toggle.OnClick(play)
	track.OnValue(func(v float64) { seek(time.Duration(v * float64(time.Second))); anchor = time.Now(); from = at })
	speed := ui.Select([]string{"0.5×", "1×", "2×", "4×"}, 1).Width(94).OnSelect(func(i int) { rate = []float64{.5, 1, 2, 4}[i]; anchor = time.Now(); from = at })
	panRow := ui.Row(ui.Text(a.tr("水平滚动")).Muted(), pan).Gap(10).Hidden(file.cols <= visible)
	progressRow := ui.Row(ui.Text(a.tr("播放进度")).Muted(), track).Gap(10)
	body := ui.Column(ui.ScrollView(t.panel).FillWidth().Grow(1), panRow, progressRow, ui.Row(toggle, clock.Grow(1), speed)).Fill()
	if file.truncated {
		name += " · " + a.tr("录制已截断")
	}
	a.showDialog(ui.Dialog(name, body).Width(dialogWidth).Height(float32(height)/scale-48), stop)
	seek(0)
	if span > 0 {
		play()
	}
}
