package app

import (
	"context"

	"github.com/zatxm/fego/v26/ui"
)

const scriptBatchOutputBudget = 2 << 20

type scriptBatchState string

const (
	scriptBatchQueued    scriptBatchState = "已排队"
	scriptBatchRunning   scriptBatchState = "运行中"
	scriptBatchSucceeded scriptBatchState = "已完成"
	scriptBatchFailed    scriptBatchState = "失败"
	scriptBatchCanceled  scriptBatchState = "已取消"
)

type scriptBatchHost struct {
	profile Profile
	state   scriptBatchState
	result  string
	output  []string
	cost    int
	evicted bool
}

type scriptBatch struct {
	receipt             *operationReceipt
	ctx                 context.Context
	cancel              context.CancelFunc
	running             bool
	script, command     string
	folder, destination string
	hosts               []scriptBatchHost
	next, selected      int
	shownIndex          int
	shownState          scriptBatchState
	activeIndex         int
	active              *scriptRunPanel
	succeeded, failed   int
	canceled            int
	outputCost, oldest  int
	list                *ui.VirtualListView
	summary, stop, body *ui.Element
}

func (a *workspace) startScriptBatch(name, script, command, folder, destination string, hosts []Profile, job *operationReceipt) {
	a.discardScriptSetup()
	ctx, cancel := context.WithCancel(a.connectionContext())
	b := &scriptBatch{
		receipt: job,
		ctx:     ctx, cancel: cancel, running: true,
		script: script, command: command, folder: folder, destination: destination,
		hosts: make([]scriptBatchHost, len(hosts)), selected: -1, shownIndex: -1, activeIndex: -1,
	}
	for i, p := range hosts {
		b.hosts[i] = scriptBatchHost{profile: p, state: scriptBatchQueued}
	}
	a.scriptPanel, a.scriptBatch = nil, b
	b.stop = iconButton("stop", a.tr("停止批量运行"), func() {
		b.cancel()
		b.stop.Disabled(true)
		if b.active != nil {
			b.active.refreshReply()
		}
	})
	close := iconButton("close", a.tr("关闭"), func() { a.setScriptPaneVisible(false) })
	header := ui.Row(glyph("terminal"), ui.Text(a.tr("批量运行")).Bold().Grow(1), b.stop, close).Gap(4).FillWidth()
	b.summary = ui.WrappedText("").Muted().FontSize(12).FillWidth()
	b.body = ui.Column().Height(0).Grow(1).FillWidth().Gap(6)
	b.list = ui.VirtualList(ui.VirtualListOptions{Count: len(hosts), EstimatedHeight: 30, Name: func(i int) string {
		h := b.hosts[i]
		return h.profile.Name + " · " + a.tr(string(h.state))
	}}, func(i int) *ui.Element {
		h := b.hosts[i]
		color := a.cfg.taskColor(h.state == scriptBatchSucceeded, h.state == scriptBatchFailed)
		return ui.Row(ui.Text(h.profile.Name).Clip().Grow(1), ui.Text(a.tr(string(h.state))).TextColor(color).FontSize(12)).
			Gap(6).Padding(0, 6).Height(30).AlignItems(ui.Center).FillWidth()
	})
	listFrame := ui.Box(b.list.Element.Fill()).Padding(4, 2).Height(float32(min(4, len(hosts))*30 + 8)).
		FillWidth().Border(a.cfg.colorTheme().Border).Radius(8)
	b.list.OnSelection(func(keys []int) {
		if len(keys) == 1 {
			a.selectBatchHost(b, keys[0])
		}
	})
	b.list.OnSubmit(func(i int) { a.selectBatchHost(b, i) })
	a.scriptPane.Children(header, ui.WrappedText(name).Bold().FillWidth(), b.summary, listFrame, b.body)
	a.setScriptPaneVisible(true)
	a.nextBatchHost(b, true)
}

func (a *workspace) refreshScriptBatch(b *scriptBatch) {
	b.summary.TextColor(a.cfg.taskColor(b.succeeded == len(b.hosts), b.failed > 0)).SetText(a.trf("%d/%d · 完成%d · 失败%d · 取消%d", b.succeeded+b.failed+b.canceled, len(b.hosts),
		b.succeeded, b.failed, b.canceled))
	b.stop.Disabled(!b.running || b.ctx.Err() != nil)
	b.list.Refresh()
}

func (a *workspace) selectBatchHost(b *scriptBatch, index int) {
	if index < 0 || index >= len(b.hosts) {
		return
	}
	b.selected = index
	b.list.SetSelectedKeys(index).ScrollIntoView(index)
	if b.active != nil {
		b.active.refreshReply()
	}
	a.showBatchHost(b)
}

func (a *workspace) showBatchHost(b *scriptBatch) {
	h := b.hosts[b.selected]
	if b.shownIndex == b.selected && b.shownState == h.state {
		return
	}
	b.shownIndex, b.shownState = b.selected, h.state
	host := ui.WrappedText(scriptBatchHostLabel(h.profile)).Bold().FillWidth()
	if b.selected == b.activeIndex {
		b.body.Children(host, b.active.content)
		b.active.refresh()
		return
	}
	status := a.tr(string(h.state))
	if h.result != "" {
		status = h.result
	}
	result := ui.WrappedText(status).TextColor(a.cfg.taskColor(h.state == scriptBatchSucceeded, h.state == scriptBatchFailed)).FillWidth()
	detail := ui.Column(host, result).Gap(6).Fill()
	if h.evicted {
		detail.Append(ui.WrappedText(a.tr("早期输出已释放")).Muted().FillWidth())
	}
	if rows := h.output; len(rows) != 0 {
		output := ui.VirtualList(ui.VirtualListOptions{Count: len(rows), EstimatedHeight: 18, ScrollbarLeft: true}, func(i int) *ui.Element {
			return ui.WrappedText(rows[i]).FontSize(13).SelectableText().FillWidth()
		})
		detail.Append(ui.Separator(), output.Element.Height(0).Grow(1).FillWidth())
		output.ScrollToEnd()
	}
	b.body.Children(detail)
}

func (a *workspace) nextBatchHost(b *scriptBatch, follow bool) {
	for b.next < len(b.hosts) && b.ctx.Err() == nil && !a.isLocked() {
		index := b.next
		b.next++
		h := &b.hosts[index]
		i := a.cfg.hostIndex(h.profile.Name)
		if i < 0 || a.cfg.Hosts[i] != h.profile {
			h.state = scriptBatchFailed
			h.result = a.tr("主机配置已修改或删除，本次未运行")
			b.failed++
			continue
		}
		p := &h.profile
		if !p.nativeSSH() && (p.UseProxy || p.JumpHost != "" || p.Tunnel.Address != "" ||
			p.Algorithms != "" || p.AlgorithmMode == "兼容") {
			h.state = scriptBatchFailed
			h.result = a.tr("系统OpenSSH无法使用此主机配置的应用内代理、通道或算法")
			b.failed++
			continue
		}
		h.state = scriptBatchRunning
		target := scriptRunTarget{
			ctx: b.ctx, title: h.profile.Name, profile: &h.profile,
			encoding: h.profile.Encoding, batch: true,
		}
		panel := a.newScriptPanel("", target)
		b.active, b.activeIndex, a.scriptPanel = panel, index, panel
		a.refreshScriptBatch(b)
		if follow {
			a.selectBatchHost(b, index)
		} else {
			a.showBatchHost(b)
		}
		a.launchScript(panel, b.script, b.command, b.folder, b.destination)
		return
	}
	b.running = false
	b.cancel()
	for i := b.next; i < len(b.hosts); i++ {
		b.hosts[i].state = scriptBatchCanceled
		b.canceled++
	}
	b.script, b.command, b.folder, b.destination = "", "", "", ""
	if b.receipt != nil {
		b.receipt.finish(a.trf("批量运行结束，成功%d台，失败%d台，取消%d台", b.succeeded, b.failed, b.canceled), b.failed > 0 || b.canceled > 0)
		b.receipt = nil
	}
	a.refreshScriptBatch(b)
	if b.selected == -1 {
		a.selectBatchHost(b, 0)
	} else {
		a.showBatchHost(b)
	}
}

func (a *workspace) finishBatchHost(b *scriptBatch, panel *scriptRunPanel, stopped bool) {
	index := b.activeIndex
	h, run := &b.hosts[index], &panel.run
	h.result = run.result
	switch {
	case stopped:
		h.state = scriptBatchCanceled
		b.canceled++
	case run.failed:
		h.state = scriptBatchFailed
		b.failed++
	default:
		h.state = scriptBatchSucceeded
		b.succeeded++
	}
	b.rememberOutput(index, run)
	b.active, b.activeIndex, a.scriptPanel = nil, -1, nil
	a.nextBatchHost(b, b.selected == index)
}

func (b *scriptBatch) rememberOutput(index int, run *scriptRun) {
	h := &b.hosts[index]
	for y := -run.grid.Scrollback(); y <= run.grid.Cursor().Y; y++ {
		line := run.grid.RowText(y)
		h.output = append(h.output, line)
		h.cost += len(line)
	}
	for len(h.output) > 0 && h.output[len(h.output)-1] == "" {
		h.output = h.output[:len(h.output)-1]
	}
	if len(h.output) == 0 {
		h.output = nil
	}
	h.cost += cap(h.output) * 16
	b.outputCost += h.cost
	for b.outputCost > scriptBatchOutputBudget {
		old := &b.hosts[b.oldest]
		b.oldest++
		b.outputCost -= old.cost
		old.evicted = len(old.output) != 0
		old.output, old.cost = nil, 0
	}
}
