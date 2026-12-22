package app

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) zCodeCounts(r *zCodeRecord) string {
	var parts []string
	for _, entry := range []struct {
		n     int
		label string
	}{
		{r.Commands, "命令 %d"}, {r.Searches, "搜索 %d"}, {r.Reads, "读取 %d"}, {r.Edits, "编辑 %d"},
	} {
		if entry.n > 0 {
			parts = append(parts, a.trf(entry.label, entry.n))
		}
	}
	return strings.Join(parts, " · ")
}

func (a *workspace) zCodeLog(r *zCodeRecord) *ui.Element {
	panel, update := a.zCodeTimeline(false)
	update(r)
	return panel
}

// During a run show only recent actions. Full history and individual tool
// output are independent disclosures, keyed by event rather than list index.
func (a *workspace) zCodeTimeline(live bool) (*ui.Element, func(*zCodeRecord)) {
	title := ui.WrappedText("").Muted().FontSize(12).Grow(1)
	arrow := ui.Box().Size(14, 14)
	header := ui.Row(sizedGlyph("terminal", 15), title, arrow).Gap(7).MinHeight(28).Padding(4, 0).FillWidth().Label(a.tr("执行记录"))
	list := ui.Column().Gap(3).Padding(0, 0, 0, 13).FillWidth()
	panel := ui.Column(header, list).Gap(2).FillWidth()
	var events []zCodeActivity
	var showAll bool
	var expanded uint64
	var render func()
	render = func() {
		list.Children()
		direction := "right"
		if showAll {
			direction = "down"
		}
		arrow.Children(sizedGlyph(direction, 13))
		if !live && !showAll {
			list.Hidden(true)
			return
		}
		var indices []int
		for i, e := range events {
			switch e.Stage {
			case "正在执行命令", "正在搜索", "正在读取文件", "正在修改文件", "正在调用工具", "当前步骤", "工具执行失败":
				indices = append(indices, i)
			default:
				if showAll {
					indices = append(indices, i)
				}
			}
		}
		list.Hidden(len(indices) == 0)
		for pos, i := range indices {
			e := events[i]
			key := e.serial
			if key == 0 {
				key = uint64(i + 1)
			}
			if !showAll && pos < len(indices)-4 && key != expanded {
				continue
			}
			if e.Stage == "正在执行命令" && (e.command != "" || e.output != "") {
				list.Append(a.zCodeCommandRow(e, live, key == expanded, func() {
					if expanded == key {
						expanded = 0
					} else {
						expanded = key
					}
					render()
				}))
				continue
			}
			label := e.label(a.cfg.language())
			if e.Stage == "正在执行命令" && (e.Status != "" || !live) {
				label = e.Agent + " · " + a.tr("执行命令")
				if e.Status != "" {
					label += " · " + a.tr(e.Status)
				}
			}
			line := ui.WrappedText(label).FontSize(12).Muted().FillWidth()
			if e.Stage == "工具执行失败" || e.Status == "工具执行失败" {
				line.TextColor(a.cfg.colorTheme().Danger)
			}
			list.Append(ui.Row(ui.Text(zClock(e.Second)).FontSize(12).Muted(), line.Grow(1)).Gap(7).Padding(4, 0).FillWidth())
		}
	}
	header.OnClick(func() { showAll = !showAll; expanded = 0; render() })
	return panel, func(r *zCodeRecord) {
		if slices.Equal(events, r.Events) {
			return
		}
		events = r.Events
		label := a.zCodeCounts(r)
		if label == "" {
			label = a.tr("执行记录")
		}
		title.SetText(label)
		render()
	}
}

// The pane can be resized while commands are running. Measure in the current
// font and scale instead of cutting a command between glyphs at the right edge.
func zActionLabel(summary string, failed bool) *ui.Element {
	return ui.Canvas(1, 24, func(p *ui.Painter) {
		r := p.Bounds()
		text := summary
		w, h := p.Measure(text, 13, false)
		if w > r.W {
			runes := []rune(text)
			n := sort.Search(len(runes), func(i int) bool {
				w, _ := p.Measure(string(runes[:i+1])+"…", 13, false)
				return w > r.W
			})
			text = string(runes[:n]) + "…"
		}
		ink := p.Theme().Muted
		if failed {
			ink = p.Theme().Danger
		}
		p.Label(text, 0, (r.H-h)/2, 13, ink, false)
	}).Grow(1).Clip()
}

func (a *workspace) zCodeCommandRow(e zCodeActivity, live, open bool, toggle func()) *ui.Element {
	theme := a.cfg.colorTheme()
	label, result := "正在执行命令", "运行中"
	switch e.Status {
	case "工具执行完成":
		label, result = "已运行", "成功"
	case "工具执行失败":
		label, result = "执行失败", "失败"
	case "":
		if !live {
			label, result = "执行命令", "未返回结果"
		}
	}
	summary := a.tr(label)
	if e.command != "" {
		summary += " " + strings.Join(strings.Fields(e.command), " ")
	}
	summary = zCodeLimit(summary, 240)
	text := zActionLabel(summary, result == "失败")
	direction := "right"
	if open {
		direction = "down"
	}
	button := ui.Row(sizedGlyph("terminal", 14), text, sizedGlyph(direction, 12)).Gap(7).Height(28).FillWidth().Label(summary).OnClick(toggle)
	if !open {
		return button
	}
	body := ui.Column(ui.Row(ui.Text("Shell").Muted().FontSize(12), ui.Text(e.Agent+" · "+zClock(e.Second)).FontSize(12).Muted().Clip().Grow(1)).Gap(10).FillWidth()).Gap(8).Padding(11, 12).Radius(12).Background(theme.Raised).FillWidth()
	content := ui.Column().Gap(8).FillWidth()
	if e.command != "" {
		content.Append(ui.WrappedText("$ " + e.command).FontSize(13).SelectableText().FillWidth())
	}
	if e.output != "" {
		content.Append(ui.WrappedText(e.output).FontSize(13).SelectableText().FillWidth())
	}
	if len(e.command)+len(e.output) > 320 || strings.Count(e.command, "\n")+strings.Count(e.output, "\n") >= 7 {
		body.Append(ui.ScrollView(content.Padding(0, 8, 0, 0)).Height(140).FillWidth())
	} else {
		body.Append(content)
	}
	status := ui.Text(a.tr(result)).FontSize(12).Muted()
	if result == "失败" {
		status.TextColor(theme.Danger)
	}
	footer := ui.Row(ui.Box().Grow(1))
	if result == "成功" {
		footer.Append(sizedGlyph("tick", 13))
	}
	body.Append(footer.Append(status).Gap(4).FillWidth())
	return ui.Column(button, body).Gap(4).Padding(0, 0, 6, 0).FillWidth()
}

// The resume instruction is explicit. Unrelated questions never attach to a
// prior CLI session, even in the same working directory.
func zResumeRequest(text string) bool {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(text), "。.!！")) {
	case "继续", "继续执行", "继续上次任务", "繼續", "繼續執行", "continue", "resume":
		return true
	}
	return false
}

func (t *zCodeTask) recoverTurn(z *zCodeSession) {
	n := len(z.turns)
	if n < 2 || !zResumeRequest(t.question) || z.source != t.source() {
		return
	}
	last := z.turns[n-1]
	if last.Role != "assistant" || !last.Interrupted && !last.Failed && !strings.HasSuffix(last.Content, " · 已停止") {
		return
	}
	// Repeated interruptions must not turn the original goal into "continue".
	i := n - 2
	for i >= 2 && zResumeRequest(z.turns[i].Content) && z.turns[i-2].Role == "user" {
		i -= 2
	}
	q := z.turns[i].Content
	var log strings.Builder
	fmt.Fprintf(&log, "Previous request: %s\n", q)
	if r := last.ZCodeRun; r != nil {
		if validZCodeID(r.Session) && t.live.persist {
			t.live.resume = r.Session
			t.live.record.Session = r.Session
		}
		for _, e := range r.Events[max(0, len(r.Events)-20):] {
			fmt.Fprintln(&log, e.label(t.language))
		}
	} else if q != "" && t.live.persist {
		t.live.legacyBefore = z.updated
		t.live.legacyQuestion = q
	}
	for _, j := range last.ZCodeJobs {
		fmt.Fprintf(&log, "Worker %s %s: %s\n%s\n", j.Agent, j.State, zCodeLimit(j.Task, 1024), zCodeLimit(j.Report, 2048))
	}
	t.recovery = t.clean(log.String())
}

// One outstanding callback at a time, independent of the CLI token rate.
// Only the UI thread mutates conversation history or touches Fego elements.
func (a *workspace) watchZCode(ctx context.Context, live *zCodeLive, slot *ui.Element, scroll *ui.VirtualListView, generation uint64, checkpoint func(*zCodeRecord, string)) {
	clock := ui.Text("00:00").FontSize(12).Muted()
	phase := ui.WrappedText(a.tr("正在启动CLI")).FontSize(13).Muted().Grow(1)
	timeline, updateLog := a.zCodeTimeline(true)
	timeline.Hidden(true)
	preview := ui.WrappedText("").Hidden(true).SelectableText().FillWidth()
	silence := ui.WrappedText("").FontSize(12).Muted().Hidden(true).FillWidth()
	slot.Children(preview, ui.Row(phase, clock).Gap(7).FillWidth(), timeline, silence)
	var rev, saved uint64
	var second int
	lastSave := live.start
	var record zCodeRecord
	var text, session string
	var tick func()
	tick = func() {
		if ctx.Err() != nil || generation != a.aiGeneration || !a.aiPaneOpen {
			return
		}
		now := time.Now()
		r, p, next, last := live.snapshot(rev)
		follow := scroll.AtEnd()
		if next != rev {
			record, text, rev = r, p, next
			if n := len(r.Events); n > 0 {
				e := r.Events[n-1]
				stage := e.Stage
				if e.Status != "" {
					stage = e.Status
				}
				phase.SetText(e.Agent + " · " + a.tr(stage)).TextColor(a.cfg.statusColor(stage == "工具执行失败"))
			}
			timeline.Hidden(r.Commands+r.Reads+r.Edits+r.Searches == 0 && len(r.Events) < 4)
			updateLog(&r)
			preview.SetText(p).Hidden(p == "")
			silence.Hidden(true)
			if follow {
				scroll.ScrollToEnd()
			}
		}
		if sec := int(now.Sub(live.start).Seconds()); sec != second {
			second = sec
			clock.SetText(zClock(sec))
			if idle := int(now.Sub(last).Seconds()); idle >= 30 {
				silence.SetText(a.trf("已%d秒未收到CLI新进展", idle)).Hidden(false)
			} else {
				silence.Hidden(true)
			}
		}
		if saved != rev && (record.Session != session || now.Sub(lastSave) >= 10*time.Second) {
			snapshot := record
			checkpoint(&snapshot, text)
			saved, session, lastSave = rev, record.Session, now
		}
		time.AfterFunc(240*time.Millisecond, func() {
			if ctx.Err() == nil {
				a.post(tick)
			}
		})
	}
	tick()
}

func (a *workspace) zCodeCheckpoint(question chatTurn, turn chatTurn) {
	// Replace both turns as values. Already queued writes own their slices.
	z := &a.zCode
	n := len(z.turns)
	if n < 2 || !z.turns[n-1].Interrupted {
		return
	}
	turn.ZCodeJobs = slices.Clone(turn.ZCodeJobs)
	z.turns[n-2], z.turns[n-1] = question, turn
	if a.cfg.AI.savesChats() {
		a.saveZCode(nil)
	}
}
