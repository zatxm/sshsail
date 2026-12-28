package app

import (
	"fmt"

	"github.com/zatxm/fego/v26/ui"
)

func zCodeName(program string) string {
	for _, agent := range zCodeCLIs {
		if agent.program == program {
			return agent.name
		}
	}
	return program
}

// Keep agent rows compact even for multi-page instructions. Only mount the
// full text when the reader explicitly asks for that round's assignment/report.
func (a *workspace) zCodeProgress(list *ui.Element) func(zCodeEvent) {
	type row struct {
		title, state, arrow, details, stop *ui.Element
		expanded                           bool
		jobs                               []zCodeJob
	}
	rows := map[int]*row{}
	detailButton := func(label, content string) *ui.Element {
		return ui.Row(ui.Text(a.tr(label)).FontSize(12), sizedGlyph("right", 12)).Gap(3).Height(26).Label(a.tr(label)).OnClick(func() {
			body := ui.WrappedText(content).FontSize(13).SelectableText().FillWidth()
			a.showDialog(ui.Dialog(a.tr(label), ui.ScrollView(body).Fill(), ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(550).Height(390), nil)
		})
	}
	render := func(c *row) {
		c.details.Children().Hidden(!c.expanded)
		if !c.expanded {
			c.arrow.Children(sizedGlyph("right", 12))
			return
		}
		c.arrow.Children(sizedGlyph("down", 12))
		for _, j := range c.jobs {
			label := "共享目录，依次执行"
			if j.Isolated {
				label = "独立工作树"
			}
			meta := ui.Text(a.trf("第%d次分派", j.Round) + " · " + a.tr(label)).FontSize(12).Muted().FillWidth().Clip()
			links := ui.Row(detailButton("查看分工", j.Task)).Gap(16).FillWidth()
			if j.Report != "" {
				links.Append(detailButton("查看结果", j.Report))
			}
			if j.Recovery != "" {
				links.Append(detailButton("恢复补丁", a.tr("子任务改动保存在本机，请检查后手动合并。")+"\n\n"+j.Recovery+"\n\n"+j.Conflicts))
			}
			c.details.Append(ui.Column(meta, links).Gap(4).FillWidth())
		}
	}
	return func(e zCodeEvent) {
		j := e.job
		c := rows[j.Session]
		if c == nil {
			name := fmt.Sprintf("%s #%d", zCodeName(j.Agent), j.Session)
			c = &row{
				title:   ui.Text("").Muted().FontSize(12).Clip().Grow(1),
				state:   ui.Text("").FontSize(12),
				arrow:   ui.Box().Size(14, 14),
				details: ui.Column().Gap(6).Padding(9, 12).Radius(10).Background(a.cfg.colorTheme().Raised).FillWidth().Hidden(true),
				stop:    iconButton("stop", a.tr("停止子任务"), nil).Size(24, 24),
			}
			rows[j.Session] = c
			toggle := ui.Row(c.arrow, ui.Text(name).FontSize(13), c.title, c.state).Gap(7).Height(28).Grow(1).Radius(7).Label(name)
			toggle.OnClick(func() { c.expanded = !c.expanded; render(c) })
			list.Append(ui.Column(ui.Row(toggle, c.stop).Gap(3).FillWidth(), c.details).Gap(4).FillWidth())
		}
		if n := len(c.jobs); n > 0 && c.jobs[n-1].Round == j.Round {
			c.jobs[n-1] = j
		} else {
			c.jobs = append(c.jobs, j)
		}
		label := "等待中"
		switch j.State {
		case "running":
			label = "运行中"
		case "ready":
			label = "等待合并"
		case "merging":
			label = "正在合并"
		case "choosing":
			label = "等待选择合并方式"
		case "manual":
			label = "手动合并"
		case "deferred":
			label = "待手动合并"
		case "resolving":
			label = "正在解决冲突"
		case "verifying":
			label = "正在验证合并结果"
		case "repairing":
			label = "正在修复合并问题"
		case "done":
			label = "已完成"
		case "failed":
			label = "失败"
		case "stopped":
			label = "已停止"
		}
		c.state.SetText(a.tr(label)).TextColor(a.cfg.taskColor(j.State == "done", j.State == "failed"))
		title := j.Title
		if title == "" {
			title = a.trf("第%d次分派", j.Round)
		}
		c.title.SetText(title)
		canStop := e.cancel != nil && j.pending()
		c.stop.Hidden(!canStop)
		if canStop {
			c.stop.OnClick(e.cancel)
		}
		render(c)
	}
}

func (a *workspace) zCodeHistory(jobs []zCodeJob) *ui.Element {
	arrow := ui.Box(sizedGlyph("right", 14)).Size(14, 14)
	title := a.trf("子任务记录 · %d项", len(jobs))
	button := ui.Row(sizedGlyph("check-list", 15), ui.Text(title).Muted().FontSize(12).Grow(1).Clip(), arrow).Gap(7).Height(28).Label(title).FillWidth()
	list := ui.Column().Gap(6).FillWidth().Hidden(true)
	open := false
	button.OnClick(func() {
		open = !open
		list.Children().Hidden(!open)
		if !open {
			arrow.Children(sizedGlyph("right", 14))
			return
		}
		arrow.Children(sizedGlyph("down", 14))
		update := a.zCodeProgress(list)
		for i, j := range jobs {
			if j.pending() {
				j.State = "stopped"
			}
			update(zCodeEvent{index: i, job: j})
		}
	})
	return ui.Column(button, list).Gap(4).FillWidth()
}
