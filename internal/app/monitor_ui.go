package app

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/hostmonitor"
)

const (
	monitorCPU = iota
	monitorMemory
	monitorDisk
	monitorDiskWrite
	monitorNetwork
	monitorNetworkUpload
)

var monitorColors = [...]ui.Color{
	ui.RGB(22, 117, 143), ui.RGB(29, 133, 100), ui.RGB(173, 109, 27), ui.RGB(22, 117, 143),
	ui.RGB(113, 76, 178), ui.RGB(20, 123, 160),
}

const monitorHistoryLength = 60

type monitorHistory struct {
	data [monitorHistoryLength]float32
	next int
}

func (h *monitorHistory) add(value float64) {
	h.data[h.next] = float32(value)
	h.next = (h.next + 1) % len(h.data)
}

type monitorTrends [len(monitorColors)]monitorHistory

func (h *monitorTrends) add(s *hostmonitor.Snapshot) {
	if s.CPU >= 0 {
		h[monitorCPU].add(s.CPU)
	}
	if s.Memory.Total > 0 {
		h[monitorMemory].add(memoryUsage(s.Memory))
	}
	if io := mainDiskIO(s); io.Valid {
		h[monitorDisk].add(io.Read)
		h[monitorDiskWrite].add(io.Write)
	}
	if s.Network.Valid {
		h[monitorNetwork].add(s.Network.Read)
		h[monitorNetworkUpload].add(s.Network.Write)
	}
}

func (h *monitorTrends) chart(kind int, height float32) *ui.Element {
	var path ui.Path
	return ui.Canvas(1, height, func(painter *ui.Painter) {
		r := painter.Bounds()
		end, maxY := kind+1, float32(100)
		if kind == monitorDisk || kind == monitorNetwork {
			end++
			maxY = max(1, slices.Max(h[kind].data[:]), slices.Max(h[kind+1].data[:]))
		}
		bottom := r.H - 1
		step := max(0, r.W-1) / (monitorHistoryLength - 1)
		for index := kind; index < end; index++ {
			s := &h[index]
			path.Reset()
			// The next write slot is the oldest sample, or zero until the window fills.
			for i := range s.data {
				v := s.data[(s.next+i)%len(s.data)]
				y := bottom - min(1, v/maxY)*max(0, r.H-2)
				if i == 0 {
					path.MoveTo(0, y)
				} else {
					path.LineTo(float32(i)*step, y)
				}
			}
			color := monitorColors[index]
			painter.StrokePath(&path, 1.5, color)
			path.LineTo(r.W-1, bottom)
			path.LineTo(0, bottom)
			path.Close()
			color.A = 35
			painter.FillPath(&path, color)
		}
	}).Height(height).FillWidth()
}

func (p *monitorPanel) build() {
	a := p.a
	intervals := make([]string, len(monitorIntervals))
	for i, interval := range monitorIntervals {
		intervals[i] = a.tr(interval.label)
	}
	refresh := ui.Select(intervals, p.interval).Size(78, 29).Label(a.tr("刷新间隔")).OnSelect(func(i int) {
		if i != p.interval {
			p.interval = i
			a.stopMonitorWorker()
			a.syncMonitor()
		}
	})
	p.pause = iconButton("pause", a.tr("暂停监控"), func() {
		p.paused = !p.paused
		if p.paused {
			a.stopMonitorWorker()
		}
		p.refreshStatus()
		a.syncMonitor()
	}).Size(29, 29)
	close := iconButton("close", a.tr("关闭监控"), a.closeMonitor).Size(29, 29)
	header := ui.Row(glyph("host-monitor"), ui.Text(a.tr("监控")).Bold().Grow(1), refresh, p.pause, close).Gap(6).AlignItems(ui.Center).FillWidth()
	p.tabs = ui.Segmented(a.trOptions([]string{"概览", "进程", "网络"}), int(p.page)).OnSelect(func(i int) {
		page := hostmonitor.Page(i)
		if page != p.page {
			p.page = page
			a.stopMonitorWorker()
			p.showPage()
			a.syncMonitor()
		}
	})
	tabs := p.tabs.Width(defaultMonitorWidth - 22)
	p.status = ui.WrappedText("").FontSize(12).TextColor(a.cfg.colorTheme().Danger).Grow(1)
	p.retry = ui.Button(a.tr("重试"), func() {
		p.failure = ""
		p.paused = false
		p.refreshStatus()
		a.syncMonitor()
	}).Height(27)
	p.statusRow = ui.Row(p.status, p.retry).Gap(5).AlignItems(ui.Center).FillWidth()
	p.body = ui.Box().Grow(1).FillWidth().Clip()
	a.monitorPane.Children(ui.Column(header, tabs, p.statusRow, p.body).Fill().Padding(10, 11).Gap(8))
	p.buildPage()
	p.refreshStatus()
}

func (p *monitorPanel) refreshStatus() {
	a := p.a
	message := p.failure
	icon, label := "pause", "暂停监控"
	if p.paused {
		icon, label = "play", "继续监控"
	}
	if p.pauseIcon != icon {
		p.pauseIcon = icon
		p.pause.Children(glyph(icon)).Label(a.tr(label)).Tooltip(a.tr(label))
	}
	p.status.SetText(a.tr(message))
	p.retry.Hidden(p.failure == "")
	p.statusRow.Hidden(message == "")
}

// A new panel or theme starts with fresh widgets. During tab switches keep
// each visited page's scroll position, but only mount and update the active one.
func (p *monitorPanel) buildPage() {
	clear(p.pages[:])
	p.showPage()
}

func (p *monitorPanel) showPage() {
	view := &p.pages[p.page]
	if view.body == nil {
		switch p.page {
		case hostmonitor.Processes:
			view.body, view.refresh = p.processPage()
		case hostmonitor.Network:
			view.body, view.refresh = p.networkPage()
		default:
			view.body, view.refresh = p.overviewPage()
		}
	}
	p.body.Children(view.body)
	view.refresh()
}

func (p *monitorPanel) card(children ...*ui.Element) *ui.Element {
	theme := p.a.cfg.colorTheme()
	return ui.Column(children...).FillWidth().Padding(9).Gap(5).Radius(8).
		Background(theme.Background).Border(theme.Border)
}

// Static placeholders reserve space without timers, animation or status text.
func (p *monitorPanel) placeholder(rows int) *ui.Element {
	color := p.a.cfg.colorTheme().Border
	lines := ui.Column().Gap(4).FillWidth()
	for i := range rows {
		bar := func(w float32) *ui.Element {
			return ui.Box().Background(color).Radius(3).Height(6).Width(w)
		}
		lines.Append(ui.Row(bar(float32(76+i%3*22)), ui.Box().Grow(1), bar(42)).Height(34).AlignItems(ui.Center).FillWidth())
	}
	return lines
}

func monitorLine(label string) (*ui.Element, *ui.Element) {
	value := ui.Text("—").FontSize(12).Clip()
	return ui.Row(ui.Text(label).FontSize(12).Muted().Grow(1).Clip(), value).Gap(5).FillWidth(), value
}

func monitorPercent(value float64) string {
	if value < 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", value)
}

func memoryUsage(m hostmonitor.Memory) float64 {
	if m.Total == 0 {
		return -1
	}
	return float64(m.Total-min(m.Available, m.Total)) * 100 / float64(m.Total)
}

func diskUsage(d hostmonitor.Disk) float64 {
	capacity := float64(d.Used) + float64(d.Available)
	if capacity == 0 {
		return -1
	}
	return float64(d.Used) * 100 / capacity
}

func monitorRate(n float64) string {
	if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return "—"
	}
	return sizeText(int64(min(n, math.MaxInt64/2))) + "/s"
}

func monitorTransfer(t hostmonitor.Transfer) (read, write string) {
	if !t.Valid {
		return "—", "—"
	}
	return monitorRate(t.Read), monitorRate(t.Write)
}

func monitorUptime(seconds float64) string {
	if seconds < 0 || seconds > float64((1<<63-1)/int64(time.Second)) {
		return "—"
	}
	if seconds >= 86400 {
		days := int(seconds) / 86400
		return strconv.Itoa(days) + "d " + strconv.Itoa((int(seconds)/3600)%24) + "h"
	}
	return (time.Duration(seconds) * time.Second).Truncate(time.Minute).String()
}

type monitorTile struct {
	card, value, detail, chart *ui.Element
}

func (p *monitorPanel) tile(label string, kind int, height float32) monitorTile {
	value := ui.Text("—").FontSize(22).Bold().TextColor(monitorColors[kind]).Clip()
	detail := ui.Text("—").FontSize(11).Muted().Clip()
	chart := p.history.chart(kind, height)
	return monitorTile{p.card(ui.Text(label).FontSize(13).Muted().Clip(), value, detail, chart), value, detail, chart}
}

func (p *monitorPanel) cpuMemoryTiles(height float32) (*ui.Element, func()) {
	a := p.a
	cpu := p.tile("CPU", monitorCPU, height)
	memory := p.tile(a.tr("内存"), monitorMemory, height)
	row := ui.Row(cpu.card.Grow(1), memory.card.Grow(1)).FillWidth().Gap(8)
	return row, func() {
		s := &p.snapshot
		if s.Memory.Total == 0 {
			return
		}
		cpu.value.SetText(monitorPercent(s.CPU))
		cores := s.CPUCount()
		if s.CPU >= 0 && cores > 0 {
			cpu.detail.SetText(fmt.Sprintf("%.1f / %d", s.CPU*float64(cores)/100, cores))
		} else if cores > 0 {
			cpu.detail.SetText(fmt.Sprintf("— / %d", cores))
		} else {
			cpu.detail.SetText("")
		}
		memory.value.SetText(monitorPercent(memoryUsage(s.Memory)))
		memory.detail.SetText(sizeText(int64(s.Memory.Total-min(s.Memory.Total, s.Memory.Available))) + " / " + sizeText(int64(s.Memory.Total)))
		cpu.chart.Refresh()
		memory.chart.Refresh()
	}
}

func mainDiskIO(s *hostmonitor.Snapshot) hostmonitor.Transfer {
	if len(s.Disks) > 0 {
		d := s.Disks[0]
		if d.Mount == "/" || d.SystemVolume {
			return d.IO
		}
	}
	return hostmonitor.Transfer{}
}

func (p *monitorPanel) transferTile(label string, kind int, height float32) (*ui.Element, func()) {
	read := "—"
	value := ui.Canvas(1, 27, func(painter *ui.Painter) {
		r := painter.Bounds()
		// Keep the unit visible when the panel is narrowed or the rate gains digits.
		size := float32(22)
		w, h := painter.Measure(read, size, true)
		if w > r.W {
			size = max(1, float32(math.Floor(float64(size*r.W/w))))
			_, h = painter.Measure(read, size, true)
		}
		painter.Label(read, 0, (r.H-h)/2, size, monitorColors[kind], true)
	}).FillWidth().Label(read)
	detail := ui.Text("—").FontSize(11).TextColor(monitorColors[kind+1]).Clip()
	chart := p.history.chart(kind, height)
	card := p.card(ui.Text(p.a.tr(label)).FontSize(13).Muted().Clip(), value, detail, chart)
	if kind == monitorDisk {
		value.Tooltip(p.a.tr("读取"))
		detail.Tooltip(p.a.tr("写入"))
	}
	return card, func() {
		rate := p.snapshot.Network
		if kind == monitorDisk {
			rate = mainDiskIO(&p.snapshot)
		}
		down, up := monitorTransfer(rate)
		read = "↓ " + down
		value.Label(read)
		detail.SetText("↑ " + up)
		chart.Refresh()
	}
}

func (p *monitorPanel) section(title string, open *bool, content *ui.Element) *ui.Element {
	return p.disclosureSection(title, open, content, nil)
}

func (p *monitorPanel) disclosureSection(title string, open *bool, content *ui.Element, changed func(*ui.Element)) *ui.Element {
	label := ui.Text(title).FontSize(13).Bold().Grow(1).Clip()
	arrow := ui.Box().Size(16, 16).Center()
	div := ui.Separator().FillWidth()
	refresh := func() {
		icon := "right"
		if *open {
			icon = "down"
		}
		arrow.Children(sizedGlyph(icon, 14))
		content.Hidden(!*open)
		div.Hidden(!*open)
	}
	heading := ui.Row(label, arrow).FillWidth().Height(24).Gap(4).AlignItems(ui.Center).Label(title)
	card := p.card(heading, div, content)
	heading.OnClick(func() {
		*open = !*open
		refresh()
		if changed != nil {
			changed(card)
		}
	})
	refresh()
	return card
}

func monitorList(height float32, row func(int) *ui.Element) *ui.VirtualListView {
	l := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: height}, row)
	l.FillWidth()
	return l
}

func monitorRows(list *ui.VirtualListView, count int, height float32, name func(int) string, key func(int) int) {
	list.SetOptions(ui.VirtualListOptions{Count: count, EstimatedHeight: height, Name: name, Key: key,
		Selectable: func(int) bool { return false }})
}

func (p *monitorPanel) coreSection(open *bool) (*ui.Element, func()) {
	l := monitorList(32, func(i int) *ui.Element {
		core := p.snapshot.Cores[i]
		return ui.Row(ui.Text("CPU "+strconv.Itoa(core.ID)).FontSize(12).Width(55),
			ui.Progress(max(0, core.Usage)/100).Height(5).Grow(1),
			ui.Text(monitorPercent(core.Usage)).FontSize(12).Width(52)).Gap(8).AlignItems(ui.Center).FillWidth()
	})
	card := p.section(p.a.tr("CPU核心分布"), open, l.Element)
	return card, func() {
		n := len(p.snapshot.Cores)
		l.Height(float32(min(5, max(1, n)) * 32))
		monitorRows(l, n, 32, func(i int) string { return "CPU " + strconv.Itoa(p.snapshot.Cores[i].ID) }, func(i int) int { return p.snapshot.Cores[i].ID })
	}
}

func (p *monitorPanel) overviewPage() (*ui.Element, func()) {
	a := p.a
	pair, refreshCPU := p.cpuMemoryTiles(28)
	disk, refreshDisk := p.transferTile("主磁盘", monitorDisk, 28)
	net, refreshNetwork := p.transferTile("网络", monitorNetwork, 28)
	top := ui.Row(disk.Grow(1), net.Grow(1)).Gap(8).FillWidth()
	name := a.tr("本机")
	if p.owner.tab.profile != nil {
		name = p.owner.tab.displayTitle()
	}
	host := ui.Text(name).Bold().FontSize(13).FillWidth().Clip()
	memory, available := monitorLine(a.tr("可用内存"))
	load, averages := monitorLine(a.tr("负载（1 / 5 / 15分钟）"))
	up, uptime := monitorLine(a.tr("运行时长"))
	details := p.card(host, memory, load, up)
	cores, refreshCores := p.coreSection(&p.coresOpen)
	disks, refreshDisks := p.diskSection()
	hardware, refreshHardware := p.hardwareSection()
	usersText := ui.WrappedText("—").FontSize(12).FillWidth()
	users := p.section(a.tr("登录用户"), &p.usersOpen, usersText)
	content := ui.Column(details, pair, top, cores, disks, hardware, users).Gap(8).Padding(0, 1, 5, 0).FillWidth()

	update := func() {
		s := &p.snapshot
		if s.Memory.Total == 0 {
			return
		}
		refreshCPU()
		refreshNetwork()
		refreshDisk()
		available.SetText(sizeText(int64(s.Memory.Available)))
		load.Hidden(s.Load[0] == "")
		up.Hidden(s.Uptime < 0)
		cores.Hidden(len(s.Cores) == 0)
		disks.Hidden(len(s.Disks) == 0)
		averages.SetText(strings.Join(s.Load[:], " / "))
		uptime.SetText(monitorUptime(s.Uptime))
		refreshCores()
		refreshDisks()
		refreshHardware()
		login := s.Users
		if s.System.User != "" && !slices.Contains(login, s.System.User) {
			login = append(slices.Clone(login), s.System.User)
		}
		users.Hidden(len(login) == 0)
		usersText.SetText(defaultMonitorText(strings.Join(login, " · "), "—"))
	}
	return ui.ScrollView(content).Grow(1).FillWidth(), update
}

func (p *monitorPanel) hardwareSection() (*ui.Element, func()) {
	a := p.a
	hardware := ui.Column().Gap(8).FillWidth()
	system := ui.Column().Gap(8).FillWidth()
	labelWidth := float32(62)
	if a.cfg.language() == "en" {
		labelWidth = 94
	}
	field := func(group *ui.Element, label string) func(string) {
		key := ui.Box(ui.WrappedText(a.tr(label)).FontSize(12).Muted()).Width(labelWidth)
		value := ui.WrappedText("").FontSize(12).Grow(1)
		row := ui.Row(key, value).Gap(8).AlignItems(ui.Start).FillWidth()
		group.Append(row.Hidden(true))
		return func(text string) {
			row.Hidden(text == "")
			if text != "" {
				value.SetText(text)
			}
		}
	}
	model := field(hardware, "设备型号")
	processor := field(hardware, "处理器")
	memory := field(hardware, "物理内存")
	disk := field(hardware, "磁盘容量")
	graphics := field(hardware, "显卡")
	systemName := field(system, "系统")
	architecture := field(system, "架构")
	kernel := field(system, "内核版本")
	divider := ui.Separator().FillWidth()
	content := ui.Column(hardware, divider, system).Gap(9).Padding(3, 2, 1, 2).FillWidth()
	return p.section(a.tr("硬件信息"), &p.hardwareOpen, content), func() {
		s := &p.snapshot
		h := s.System
		name := h.Model
		if name != "" && h.Manufacturer != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(h.Manufacturer)) {
			name = h.Manufacturer + " " + name
		}
		model(name)
		cpu := h.Processor
		if cpu != "" && s.CPUCount() > 0 {
			cpu += " × " + strconv.Itoa(s.CPUCount())
		}
		processor(cpu)
		memory(sizeText(int64(s.Memory.Total)))
		disk(hardwareCapacity(h.DiskCapacity))
		graphics(strings.Join(h.GPU, "\n"))
		hasSystem := h.Name != "" || h.Architecture != "" || h.Kernel != ""
		system.Hidden(!hasSystem)
		divider.Hidden(!hasSystem)
		systemName(h.Name)
		architecture(h.Architecture)
		kernel(h.Kernel)
	}
}

func hardwareCapacity(bytes uint64) string {
	if bytes == 0 {
		return ""
	}
	if bytes < 1000 {
		return strconv.FormatUint(bytes, 10) + " B"
	}
	value := float64(bytes)
	for _, unit := range []string{"kB", "MB", "GB", "TB", "PB", "EB"} {
		value /= 1000
		if value < 1000 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return ""
}

func (p *monitorPanel) diskSection() (*ui.Element, func()) {
	a := p.a
	const rowHeight = 40
	l := monitorList(rowHeight, func(i int) *ui.Element {
		d := p.snapshot.Disks[i]
		usage := diskUsage(d)
		size := sizeText(int64(d.Used)) + " / " + sizeText(int64(d.Total))
		mount := ui.Row(ui.Text(d.Mount).FontSize(12).Grow(1).Clip(), ui.Text(size).FontSize(11).Muted()).Gap(5)
		gauge := ui.Row(ui.Progress(max(0, usage)/100).Height(4).Grow(1),
			ui.Text(monitorPercent(usage)).FontSize(11).Muted().Width(46)).Gap(5).AlignItems(ui.Center)
		return ui.Column(mount, gauge).Height(rowHeight).Gap(2).Padding(2, 1).FillWidth()
	})
	empty := ui.Text("—").FontSize(12).Muted().Hidden(true)
	moreLabel := ui.Text("").FontSize(12).Muted().Grow(1)
	more := ui.Row(moreLabel).Height(24).FillWidth().AlignItems(ui.Center).Hidden(true)
	update := func() {
		total := len(p.snapshot.Disks)
		active := total
		if !p.allDisks {
			active = min(1, total)
		}
		l.Height(float32(min(12, max(1, active)) * rowHeight)).Hidden(active == 0)
		monitorRows(l, active, rowHeight, func(i int) string { return p.snapshot.Disks[i].Mount }, nil)
		label := a.trf("展开（%d）", total-1)
		if p.allDisks {
			label = a.tr("收起")
		}
		moreLabel.SetText(label)
		more.Label(label).Hidden(total <= 1)
		empty.Hidden(active != 0)
	}
	more.OnClick(func() {
		p.allDisks = !p.allDisks
		update()
		l.ScrollTo(0)
	})
	content := ui.Column(l.Element, empty, more).Gap(2).FillWidth()
	return p.section(a.tr("磁盘挂载分区"), &p.disksOpen, content), update
}

func defaultMonitorText(text, fallback string) string {
	if text == "" {
		return fallback
	}
	return text
}

func (p *monitorPanel) processPage() (*ui.Element, func()) {
	a := p.a
	var matches []int
	count := ui.Text(a.tr("进程")).Bold().FontSize(13).Grow(1).Clip()
	list := monitorList(40, func(i int) *ui.Element {
		proc := p.snapshot.Processes[matches[i]]
		name := proc.Name + " · " + strconv.Itoa(proc.PID)
		mem := monitorPercent(float64(proc.RSS) * 100 / float64(max(1, p.snapshot.Memory.Total)))
		return ui.Column(ui.Row(ui.Text(name).FontSize(12).Grow(1).Clip(), ui.Text(monitorPercent(proc.CPU)).FontSize(12).TextColor(monitorColors[monitorCPU])).Gap(5),
			ui.Row(ui.Text(sizeText(int64(proc.RSS))).FontSize(11).Muted().Grow(1), ui.Text(mem).FontSize(11).TextColor(monitorColors[monitorMemory])).Gap(5)).
			Padding(2, 4).Gap(1).FillWidth().Tooltip(name)
	})
	list.Height(0).Grow(1)
	placeholder := p.placeholder(3)
	updateRows := func() {
		placeholder.Hidden(p.processesReady)
		if !p.processesReady {
			return
		}
		matches = matches[:0]
		query := strings.ToLower(strings.TrimSpace(p.search))
		pid, isPID := strconv.Atoi(query)
		for i, proc := range p.snapshot.Processes {
			if query == "" || isPID == nil && pid == proc.PID || strings.Contains(strings.ToLower(proc.Name), query) {
				matches = append(matches, i)
			}
		}
		slices.SortFunc(matches, func(i, j int) int {
			x, y := p.snapshot.Processes[i], p.snapshot.Processes[j]
			var order int
			switch p.sortBy {
			case 0:
				order = cmp.Compare(y.CPU, x.CPU)
			case 1:
				order = cmp.Compare(y.RSS, x.RSS)
			}
			if order != 0 {
				return order
			}
			return cmp.Compare(x.PID, y.PID)
		})
		countText := a.tr("进程") + " · "
		if query != "" {
			countText += strconv.Itoa(len(matches)) + " / "
		}
		countText += strconv.Itoa(len(p.snapshot.Processes))
		if p.snapshot.ProcessLimit {
			countText += "+"
		}
		count.SetText(countText)
		monitorRows(list, len(matches), 40, func(i int) string { return p.snapshot.Processes[matches[i]].Name },
			func(i int) int { return p.snapshot.Processes[matches[i]].PID })
	}
	search := ui.TextInput(p.search).Placeholder(a.tr("按名称或PID搜索")).Label(a.tr("按名称或PID搜索")).Height(30).FillWidth().OnChange(func(value string) {
		p.search = value
		updateRows()
		list.ScrollTo(0)
	})
	order := ui.Select(a.trOptions([]string{"CPU排序", "内存排序", "PID排序"}), p.sortBy).Label(a.tr("排序")).Size(100, 28).OnSelect(func(i int) {
		p.sortBy = i
		updateRows()
		list.ScrollTo(0)
	})
	processes := p.card(ui.Row(count, order).FillWidth().AlignItems(ui.Center), search, placeholder, list.Element).Grow(1).Clip()
	return processes.Fill(), updateRows
}

func (p *monitorPanel) networkPage() (*ui.Element, func()) {
	a := p.a
	graph, refreshNetwork := p.transferTile("网络", monitorNetwork, 48)
	ifaces := monitorList(39, func(i int) *ui.Element {
		face := p.snapshot.Interfaces[i]
		read, write := monitorTransfer(face.Traffic)
		return ui.Column(ui.Row(ui.Text(face.Name).FontSize(12).Bold().Grow(1).Clip(),
			ui.Text("↓ "+read+"  ↑ "+write).FontSize(11).Muted()).Gap(4),
			ui.Text(defaultMonitorText(face.Addresses, "—")).FontSize(11).Muted().Clip()).Gap(2).
			Padding(2, 3).FillWidth().Tooltip(face.Addresses)
	})
	interfaceCard := p.card(ui.Text(a.tr("网络接口")).FontSize(13).Bold(), ifaces.Element)
	placeholder := p.placeholder(3)
	empty := ui.Text("—").FontSize(12).Muted().Hidden(true)
	ports := monitorList(39, func(i int) *ui.Element {
		row := p.snapshot.Listeners[i]
		return ui.Column(ui.Row(ui.Text(strings.ToUpper(row.Protocol)).FontSize(11).TextColor(monitorColors[monitorNetwork]).Width(35),
			ui.Text(row.Address).FontSize(12).Grow(1).Clip()).Gap(5),
			ui.Text(defaultMonitorText(row.Process, "—")).FontSize(11).Muted().Clip()).
			Padding(2, 3).Gap(1).FillWidth().Tooltip(row.Address)
	})
	ports.Height(0).Grow(1)
	body := ui.Column(placeholder, empty, ports.Element).Gap(4).Grow(1).FillWidth().Clip()
	listeners := p.disclosureSection(a.tr("监听端口"), &p.listenersOpen, body, func(card *ui.Element) {
		if p.listenersOpen {
			card.Grow(1)
		} else {
			card.Grow(0)
		}
		a.stopMonitorWorker()
		a.syncMonitor()
	})
	if p.listenersOpen {
		listeners.Grow(1)
	}
	listeners.Clip()
	var previous []hostmonitor.Listener
	update := func() {
		refreshNetwork()
		s := &p.snapshot
		n := len(s.Interfaces)
		ifaces.Height(float32(min(4, max(1, n)) * 39))
		monitorRows(ifaces, n, 39, func(i int) string { return s.Interfaces[i].Name }, nil)
		n = len(s.Listeners)
		placeholder.Hidden(p.listenersReady)
		empty.Hidden(!p.listenersReady || n != 0)
		if !slices.Equal(previous, s.Listeners) {
			previous = s.Listeners
			monitorRows(ports, n, 39, func(i int) string { return p.snapshot.Listeners[i].Address }, nil)
		}
	}
	return ui.Column(graph, interfaceCard, listeners).Fill().Gap(7), update
}
