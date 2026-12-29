package app

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/hostmonitor"
)

func TestMonitorChartScrollsFromRight(t *testing.T) {
	var h monitorTrends
	h.add(&hostmonitor.Snapshot{CPU: 75})
	chart := h.chart(monitorCPU, 42)
	view := ui.NewTester(chart, 237, 42)
	defer view.Close()
	first := view.Snapshot()
	bg := first.RGBAAt(3, 3)
	if first.RGBAAt(3, 40) == bg || first.RGBAAt(3, 20) != bg || first.RGBAAt(235, 20) == bg {
		t.Fatal("first sample should appear at the right with a zero line to the left")
	}
	h.add(&hostmonitor.Snapshot{CPU: 0})
	chart.Refresh()
	second := view.Snapshot()
	if second.RGBAAt(232, 10) == bg || second.RGBAAt(235, 10) != bg {
		t.Fatal("previous sample did not move left")
	}
	for range monitorHistoryLength - 2 {
		h[monitorCPU].add(0)
	}
	chart.Refresh()
	if view.Snapshot().RGBAAt(0, 20) == bg {
		t.Fatal("oldest sample missing from the left edge of a full chart")
	}
	h[monitorCPU].add(0)
	chart.Refresh()
	if view.Snapshot().RGBAAt(0, 20) != bg {
		t.Fatal("expired sample still present after wrapping")
	}
}

func TestMonitorPanelTabsAndRelease(t *testing.T) {
	a := &workspace{monitorUnfocused: true}
	a.build()
	owner := &terminalTab{ctx: t.Context(), tab: &tab{title: "Monitor fixture"}}
	owner.tab.term = owner
	a.active = owner.tab
	p := &monitorPanel{a: a, owner: owner, interval: defaultMonitorIntervalIndex, paused: true, disksOpen: true, coresOpen: true, hardwareOpen: true, listenersOpen: true}
	a.monitor = p
	p.build()
	a.syncMonitor()
	host := &historyTestHost{Tester: &ui.Tester{Width: minWindowWidth, Height: minWindowHeight, Scale: 1, Document: a.doc}}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	paint := func() { a.view.Event(fego.Event{Kind: fego.Paint}) }
	act := func(name string) {
		t.Helper()
		paint()
		node := host.node(name)
		if node.ID == 0 || node.Bounds.Empty() {
			t.Fatalf("monitor control missing: %s", name)
		}
		a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: "press"})
	}
	checkPauseLayout := func() {
		t.Helper()
		act("继续监控")
		paint()
		before := p.body.Bounds()
		act("暂停监控")
		paint()
		if !p.paused || host.node("继续监控").Bounds.Empty() || host.node("监控已暂停").ID != 0 || p.body.Bounds() != before {
			t.Fatal("pausing should only change the control and leave the body in place")
		}
	}
	checkPauseLayout()

	p.apply(hostmonitor.Snapshot{
		CPU: 5, Cores: []hostmonitor.CPU{{ID: 0, Usage: 5}, {ID: 1, Usage: 5}}, Memory: hostmonitor.Memory{Total: 1000, Available: 400},
		Disks: []hostmonitor.Disk{
			{Mount: "/", Total: 20, Used: 6, Available: 14, IO: hostmonitor.Transfer{Valid: true, Read: 512, Write: 1024}},
			{Mount: "/run", Total: 20, Used: 1, Available: 19},
			{Mount: "/dev/shm", Total: 20, Available: 20},
		},
		Processes:  []hostmonitor.Process{{PID: 1, Name: "fixtureProcess", CPU: 30, RSS: 10}},
		Interfaces: []hostmonitor.Interface{{Name: "eth0", Addresses: "192.0.2.10"}},
		Listeners:  []hostmonitor.Listener{{Address: "127.0.0.1:22", Protocol: "tcp"}}, ListenersAvailable: true,
		System: hostmonitor.System{Manufacturer: "Fixture Brand", Model: "Fixture Board", Processor: "Fixture Processor",
			DiskCapacity: 512110190592, Kernel: "7.0-fixture", Name: "Fixture Linux"},
	})
	checkPauseLayout()
	if host.node("本机").Bounds.Empty() {
		t.Fatal("local monitor should identify the machine independently of the terminal title")
	}
	if got := host.node("刷新间隔").Value; got != "2秒" {
		t.Fatalf("default monitor interval is %q, want 2秒", got)
	}
	available, cpu := host.node("可用内存"), host.node("CPU")
	if available.ID == 0 || cpu.ID == 0 || available.Bounds.Min.Y >= cpu.Bounds.Min.Y || host.node("0.1 / 2").ID == 0 {
		t.Fatal("overview is missing the top host details or CPU core ratio")
	}
	scroll := func(dy float32) {
		r := p.body.Bounds()
		a.view.Event(fego.Event{Kind: fego.Scroll, X: r.X + 20, Y: r.Y + 30, DY: dy})
		paint()
	}
	scroll(385)
	if host.node("磁盘挂载分区").ID == 0 || host.node("磁盘").ID != 0 {
		t.Fatal("disk metrics should be part of the scrollable overview")
	}
	if host.node("6 B / 20 B").ID == 0 || host.node("30.0%").ID == 0 || host.node("读取 512 B/s   写入 1.0 KiB/s").ID != 0 {
		t.Fatal("disk mounts should show capacity and usage without repeating transfer speeds")
	}
	act("展开（2）")
	paint()
	if !p.allDisks || host.node("/run").ID == 0 || host.node("/dev/shm").ID == 0 {
		t.Fatal("expanding the disk card did not show the extra mounts")
	}
	act("收起")
	paint()
	if p.allDisks || host.node("/run").ID != 0 {
		t.Fatal("collapsing the disk details did not hide extra mounts")
	}
	scroll(900)
	for _, label := range []string{"Fixture Brand Fixture Board", "Fixture Processor × 2", "512.1 GB", "7.0-fixture"} {
		if host.node(label).Bounds.Empty() {
			t.Fatalf("hardware information missing %q", label)
		}
	}
	if host.node("显卡").ID != 0 || host.node("架构").ID != 0 {
		t.Fatal("unknown hardware fields were rendered")
	}
	act("硬件信息")
	paint()
	if p.hardwareOpen || host.node("内核版本").ID != 0 {
		t.Fatal("the hardware header did not collapse its contents")
	}
	beforeSwitch := host.node("硬件信息").Bounds
	act("进程")
	paint()
	if p.page != hostmonitor.Processes || host.node("按名称或PID搜索").Bounds.Empty() || host.node("fixtureProcess").Bounds.Empty() ||
		host.node("CPU").ID != 0 || host.node("内存").ID != 0 || host.node("CPU核心分布").ID != 0 {
		t.Fatal("the process tab must show its list without overview metrics")
	}
	act("网络")
	paint()
	if p.page != hostmonitor.Network || host.node("127.0.0.1:22").Bounds.Empty() {
		t.Fatal("network listening ports are unavailable")
	}
	if host.node("监听端口 · 1").ID != 0 {
		t.Fatal("the listening ports header should not include a count")
	}
	act("监听端口")
	paint()
	if p.listenersOpen || host.node("127.0.0.1:22").ID != 0 || host.node("监听端口 · 0").ID != 0 ||
		host.node("监听端口 · 1").ID != 0 {
		t.Fatal("collapsing listening ports kept the list visible")
	}
	act("监听端口")
	paint()
	if !p.listenersOpen || host.node("127.0.0.1:22").Bounds.Empty() {
		t.Fatal("listening ports could not be expanded again")
	}
	act("概览")
	paint()
	if pos := host.node("硬件信息").Bounds; pos.Empty() || pos != beforeSwitch {
		t.Fatalf("overview lost scroll position: %v -> %v", beforeSwitch, pos)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.monitorWorker = &monitorWorker{cancel: cancel}
	a.active = &tab{}
	a.syncMonitor()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("monitor did not stop when leaving its session")
	}
	if p.visible {
		t.Fatal("monitor remained visible in a different session")
	}
	a.active = owner.tab
	a.syncMonitor()
	act("关闭监控")
	paint()
	if a.monitor != nil || host.node("关闭监控").ID != 0 {
		t.Fatal("closed monitor kept its panel")
	}
}

func TestMonitorHardwareAlignment(t *testing.T) {
	for _, tc := range []struct {
		language string
		width    int
	}{
		{"zh-CN", 374},
		{"zh-CN", 260},
		{"en", 260},
	} {
		t.Run(tc.language+strconv.Itoa(tc.width), func(t *testing.T) {
			a := &workspace{cfg: Settings{Language: tc.language}}
			const processor = "AMD Ryzen 7 7840HS w/ Radeon 780M Graphics"
			const graphics = "Phoenix1 [Radeon 740M / 760M / 780M Graphics]"
			p := &monitorPanel{a: a, hardwareOpen: true, snapshot: hostmonitor.Snapshot{
				Memory: hostmonitor.Memory{Total: 14 << 30},
				System: hostmonitor.System{Model: "WOOKING X14 SD", Processor: processor, DiskCapacity: 512110190592,
					GPU: []string{graphics}, Architecture: "x86_64", Name: "Ubuntu Tenacious T-Rex (development branch)", Kernel: "7.3.0-10-generic"},
			}}
			card, update := p.hardwareSection()
			update()
			doc := ui.View(ui.Column(card).Fill().Padding(8))
			host := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: tc.width, Height: 460, Scale: 1}}
			view := doc.Mount(host)
			defer view.Close()
			view.Event(fego.Event{Kind: fego.Paint})
			x := -1
			lastBottom := 0
			labelWidth := 62
			if tc.language == "en" {
				labelWidth = 94
			}
			pairs := [][2]string{
				{"设备型号", "WOOKING X14 SD"},
				{"处理器", processor},
				{"物理内存", "14.0 GiB"},
				{"磁盘容量", "512.1 GB"},
				{"显卡", graphics},
				{"系统", "Ubuntu Tenacious T-Rex (development branch)"},
				{"架构", "x86_64"},
				{"内核版本", "7.3.0-10-generic"},
			}
			for _, pair := range pairs {
				key, value := host.node(a.tr(pair[0])).Bounds, host.node(pair[1]).Bounds
				if key.Empty() || value.Empty() || key.Dx() > labelWidth+1 || key.Max.X >= value.Min.X || key.Min.Y != value.Min.Y || value.Min.Y < lastBottom || value.Max.X > tc.width {
					t.Fatalf("hardware row %q wraps or overlaps its bounds: label %v, value %v", pair[0], key, value)
				}
				if x >= 0 && x != value.Min.X {
					t.Fatalf("hardware value %q is outside the value column: %v", pair[1], value)
				}
				x, lastBottom = value.Min.X, max(key.Max.Y, value.Max.Y)
			}
			if tc.width == 260 && host.node(processor).Bounds.Dy() <= host.node("14.0 GiB").Bounds.Dy() {
				t.Fatal("the long processor value did not wrap")
			}
		})
	}
}

func TestMonitorSwitchKeepsOnlyRequestedDetails(t *testing.T) {
	a := &workspace{monitorUnfocused: true}
	a.build()
	owner := &terminalTab{ctx: t.Context(), tab: &tab{title: "test"}}
	owner.tab.term = owner
	a.active = owner.tab
	p := &monitorPanel{a: a, owner: owner, disksOpen: true, listenersOpen: true}
	a.monitor = p
	p.build()
	a.syncMonitor()
	h := &historyTestHost{Tester: &ui.Tester{Width: minWindowWidth, Height: minWindowHeight, Scale: 1, Document: a.doc}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() {
		t.Helper()
		v.Event(fego.Event{Kind: fego.Paint})
		for _, label := range []string{"未获取到磁盘信息", "未获取到监听端口", "没有监听端口", "没有匹配的进程", "等待监控数据…"} {
			if h.node(label).ID != 0 {
				t.Fatal("transient message", label)
			}
		}
	}
	switchTab := func(label string) {
		t.Helper()
		id := h.node(label).ID
		if id == 0 {
			t.Fatal("missing tab", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: id, Action: "press"})
		paint()
	}
	paint()
	m := hostmonitor.Memory{Total: 1000, Available: 500}
	p.apply(hostmonitor.Snapshot{Memory: m, CPU: 12, LogicalCPUs: 8, Disks: []hostmonitor.Disk{{Mount: "/", Total: 120, Used: 30, Available: 90, IO: hostmonitor.Transfer{Valid: true, Read: 512, Write: 1024}}}, System: hostmonitor.System{Processor: "test cpu"}})
	paint()
	if h.node("1.0 / 8").ID == 0 || h.node("CPU核心分布").ID != 0 || h.node("负载（1 / 5 / 15分钟）").ID != 0 {
		t.Fatal("logical CPU count requires neither a per-core breakdown nor load averages")
	}
	overview := p.pages[hostmonitor.Overview].body
	if h.node("↓ 512 B/s").ID == 0 || h.node("↑ 1.0 KiB/s").ID == 0 ||
		p.history[monitorDisk].data[0] != 512 || p.history[monitorDiskWrite].data[0] != 1024 {
		t.Fatal("main disk should show and chart read and write speeds")
	}
	if overview == nil || p.pages[hostmonitor.Processes].body != nil || p.pages[hostmonitor.Network].body != nil {
		t.Fatal("inactive pages were built eagerly")
	}
	switchTab("进程")
	if p.processesReady || h.node("进程 · 0").ID != 0 {
		t.Fatal("premature process count")
	}
	p.warming = true
	p.apply(hostmonitor.Snapshot{Memory: m, CPU: -1, Processes: []hostmonitor.Process{{Name: "cachedProc", PID: 7}}})
	if p.snapshot.CPU != 12 || p.history[monitorCPU].next != 1 || p.history[monitorDisk].next != 1 {
		t.Fatal("stream restart replaced or double-counted cached samples")
	}
	paint()
	switchTab("网络")
	if p.listenersReady {
		t.Fatal("listeners have not been collected")
	}
	p.apply(hostmonitor.Snapshot{Memory: m, ListenersAvailable: true, Listeners: []hostmonitor.Listener{{Address: "127.0.0.1:8765"}}, Interfaces: []hostmonitor.Interface{{Name: "fixture", Addresses: "192.0.2.1"}}})
	paint()
	switchTab("概览")
	if overview != p.pages[hostmonitor.Overview].body || len(p.snapshot.Disks) != 1 || p.snapshot.System.Processor != "test cpu" {
		t.Fatal("overview details were lost")
	}
	p.apply(hostmonitor.Snapshot{Memory: m})
	if len(p.snapshot.Disks) != 0 {
		t.Fatal("removed mount retained after a new overview sample")
	}
	paint()
	if h.node("30 B / 120 B").ID != 0 {
		t.Fatal("removed disk still shown in overview")
	}
	switchTab("进程")
	if h.node("cachedProc").ID == 0 {
		t.Fatal("last process list was not shown")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("按名称或PID搜索").ID, Action: "setValue", Text: "no-such-process"})
	paint()
	if h.node("进程 · 0 / 1").ID == 0 {
		t.Fatal("filter should change the count in place")
	}
	switchTab("网络")
	if h.node("127.0.0.1:8765").ID == 0 || h.node("192.0.2.1").ID == 0 {
		t.Fatal("last network details were not shown")
	}
	p.apply(hostmonitor.Snapshot{Memory: m, ListenersAvailable: true})
	paint()
	if h.node("127.0.0.1:8765").ID != 0 {
		t.Fatal("closed listener retained")
	}
	p.buildPage()
	paint()
	if p.pages[hostmonitor.Overview].body != nil || p.pages[hostmonitor.Processes].body != nil {
		t.Fatal("theme change kept stale page widgets")
	}
	switchTab("进程")
	if h.node("进程 · 0 / 1").ID == 0 {
		t.Fatal("filter lost after rebuilding theme")
	}
	p.failure = "获取监控数据超时"
	p.refreshStatus()
	paint()
	if h.node("获取监控数据超时").ID == 0 || h.node("重试").ID == 0 {
		t.Fatal("real failures should remain actionable")
	}
}
