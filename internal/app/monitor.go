package app

import (
	"context"
	"errors"
	"io"
	"runtime"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/hostmonitor"
	"github.com/zatxm/sshsail/internal/term"
	"go.uber.org/zap"
)

const (
	defaultMonitorWidth         = 374
	defaultMonitorIntervalIndex = 1
)

var monitorIntervals = [...]struct {
	label    string
	duration time.Duration
}{
	{"1秒", time.Second},
	{"2秒", 2 * time.Second},
	{"5秒", 5 * time.Second},
	{"10秒", 10 * time.Second},
	{"15秒", 15 * time.Second},
	{"20秒", 20 * time.Second},
	{"30秒", 30 * time.Second},
}

type monitorPageView struct {
	body    *ui.Element
	refresh func()
}

type monitorPanel struct {
	a                                                                      *workspace
	owner                                                                  *terminalTab
	stream                                                                 hostmonitor.Stream
	page                                                                   hostmonitor.Page
	interval                                                               int
	paused, visible                                                        bool
	dragging, resizeCursor, pointerDown                                    bool
	resizeOffset                                                           float32
	failure                                                                string
	snapshot                                                               hostmonitor.Snapshot
	history                                                                [5]monitorHistory
	status, statusRow, pause, retry, body                                  *ui.Element
	pauseIcon                                                              string
	tabs                                                                   *ui.Segments
	pages                                                                  [hostmonitor.Network + 1]monitorPageView
	processesReady, listenersReady, warming                                bool
	search                                                                 string
	sortBy                                                                 int
	allDisks, disksOpen, coresOpen, usersOpen, hardwareOpen, listenersOpen bool
}

type monitorWorker struct {
	cancel   context.CancelFunc
	stopping bool
}

func (t *terminalTab) canMonitor() bool {
	if t == nil || t.link == nil || t.ended {
		return false
	}
	profile := t.tab.profile
	if profile == nil {
		return runtime.GOOS == "linux"
	}
	ssh, native := t.link.(nativeShell)
	return profile.Protocol == "SSH" && !profile.InteractiveOnly && native && ssh.conn != nil
}

func (t *terminalTab) monitorStream() hostmonitor.Stream {
	if t.tab.profile == nil {
		return hostmonitor.Local
	}
	conn := t.link.(nativeShell).conn
	return func(ctx context.Context, exchange func(io.Writer, io.Reader) error) error {
		return conn.RunCommandPipes(ctx, hostmonitor.Command(), exchange)
	}
}

func (a *workspace) toggleMonitor() {
	if a.monitor != nil && a.monitor.visible {
		a.closeMonitor()
		return
	}
	if a.page != "" || a.active == nil {
		return
	}
	t := a.active.term
	if !t.canMonitor() {
		return
	}
	if a.noteOwner != nil {
		a.closeSessionNotes()
		if a.noteOwner != nil {
			return
		}
	}
	if a.scriptPaneOpen {
		a.setScriptPaneVisible(false)
	}
	a.closeChatPopup()
	p := &monitorPanel{a: a, owner: t, stream: t.monitorStream(), interval: defaultMonitorIntervalIndex, disksOpen: true, coresOpen: true, hardwareOpen: true, usersOpen: true, listenersOpen: true}
	a.closeMonitor()
	a.monitor = p
	p.build()
	a.syncMonitor()
}

func (a *workspace) closeMonitor() {
	p := a.monitor
	if p == nil {
		return
	}
	p.endResize()
	a.monitor = nil
	a.stopMonitorWorker()
	a.monitorPane.Children().Hidden(true)
	a.aiPane.Hidden(a.scriptPaneOpen || !a.aiPaneOpen)
}

func (a *workspace) stopMonitorWorker() {
	if w := a.monitorWorker; w != nil && !w.stopping {
		w.stopping = true
		w.cancel()
	}
}

func (a *workspace) syncMonitor() {
	p := a.monitor
	if p == nil {
		return
	}
	visible := !a.closed && !a.isLocked() && a.page == "" && a.active == p.owner.tab
	if p.visible != visible {
		p.visible = visible
		if !visible {
			p.endResize()
			p.pointerDown = false
		}
		a.monitorPane.Hidden(!visible)
		a.aiPane.Hidden(visible || a.scriptPaneOpen || !a.aiPaneOpen)
	}
	if !visible || a.monitorUnfocused || p.paused || p.failure != "" {
		a.stopMonitorWorker()
		return
	}
	if a.monitorWorker == nil {
		a.startMonitorWorker(p)
	}
}

func (a *workspace) startMonitorWorker(p *monitorPanel) {
	ctx, cancel := context.WithCancel(p.owner.ctx)
	w := &monitorWorker{cancel: cancel}
	a.monitorWorker = w
	p.warming = true
	page, interval, listeners := p.page, monitorIntervals[p.interval].duration, p.listenersOpen
	go func() {
		err := hostmonitor.Collect(ctx, p.stream, page, interval, listeners, func(snapshot hostmonitor.Snapshot) {
			// At most one snapshot waits for the UI. Closing a tab or window
			// unblocks delivery even when the application is no longer painting.
			applied := make(chan struct{})
			if a.app.Post(func() {
				defer close(applied)
				if !a.closed && a.monitor == p && a.monitorWorker == w && !w.stopping {
					p.apply(snapshot)
				}
			}) {
				select {
				case <-applied:
				case <-ctx.Done():
				}
			}
		})
		cancel()
		a.post(func() {
			if a.monitorWorker != w {
				return
			}
			a.monitorWorker = nil
			if a.monitor == p && !w.stopping {
				switch {
				case errors.Is(err, hostmonitor.ErrUnsupported):
					p.failure = "此主机暂不支持监控"
				case errors.Is(err, hostmonitor.ErrTimeout):
					p.failure = "获取监控数据超时"
				default:
					p.failure = "无法获取监控数据"
				}
				zap.L().Debug("主机监控已停止", zap.Error(err))
				p.refreshStatus()
			}
			a.syncMonitor()
		})
	}()
}

func (p *monitorPanel) apply(snapshot hostmonitor.Snapshot) {
	if snapshot.CPU >= 0 {
		p.history[0].add(snapshot.CPU)
	}
	if snapshot.Memory.Total > 0 {
		p.history[1].add(memoryUsage(snapshot.Memory))
	}
	if len(snapshot.Disks) != 0 {
		p.history[2].add(diskUsage(snapshot.Disks[0]))
	}
	if snapshot.Network.Valid {
		p.history[3].add(snapshot.Network.Read)
		p.history[4].add(snapshot.Network.Write)
	}
	// Each request omits the other tabs' detail fields. Keep only their last
	// rows for this panel, without feeding cached values back into the charts.
	previous := &p.snapshot
	if p.warming && previous.Memory.Total != 0 {
		// Rates need two samples on a fresh stream.
		if !snapshot.Network.Valid {
			snapshot.Network = previous.Network
		}
		if snapshot.CPU < 0 && len(snapshot.Cores) == len(previous.Cores) {
			snapshot.CPU, snapshot.Cores = previous.CPU, previous.Cores
		}
	}
	p.warming = false
	if p.page != hostmonitor.Overview {
		snapshot.Disks, snapshot.Users, snapshot.System = previous.Disks, previous.Users, previous.System
	}
	if p.page == hostmonitor.Processes || snapshot.Processes != nil {
		p.processesReady = true
	} else {
		snapshot.Processes, snapshot.ProcessLimit = previous.Processes, previous.ProcessLimit
	}
	if p.page != hostmonitor.Network && len(previous.Interfaces) > 0 {
		snapshot.Interfaces = previous.Interfaces
	}
	if (p.page == hostmonitor.Network && p.listenersOpen) || (!p.listenersReady && snapshot.ListenersAvailable) {
		p.listenersReady = true
	} else {
		snapshot.Listeners, snapshot.ListenersAvailable = previous.Listeners, previous.ListenersAvailable
	}
	p.snapshot = snapshot
	p.refreshStatus()
	p.pages[p.page].refresh()
}

func (a *workspace) layoutMonitor() {
	if p := a.monitor; p != nil && p.visible {
		p.setWidth(a.monitorWidth)
	}
}

func (p *monitorPanel) setWidth(width float32) {
	if width == 0 {
		width = defaultMonitorWidth
	}
	a := p.a
	if limit := a.aiRow.Bounds().W * .5; limit > 0 {
		width = min(limit, max(260, width))
	}
	if width > 0 && a.monitorPane.Bounds().W != width {
		a.monitorPane.Width(width)
		p.tabs.Width(max(0, width-22))
	}
}

func (p *monitorPanel) endResize() {
	p.dragging = false
	if p.resizeCursor {
		p.resizeCursor = false
		p.a.setNotebookCursor("")
	}
}

func (a *workspace) monitorPointer(e fego.Event) bool {
	p := a.monitor
	if p == nil || !p.visible {
		return false
	}
	if e.Kind == fego.Focus && !e.Focused || a.doc.OverlayOpen() {
		p.pointerDown = false
		p.endResize()
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerUp, fego.PointerMove, fego.PointerCancel, fego.Scroll:
	default:
		return false
	}
	if p.owner.dragging || p.owner.mouse != term.MouseButtonNone {
		return false
	}
	r, scale := a.monitorPane.Bounds(), a.contentScale()
	x, y := e.X/scale, e.Y/scale
	inside := x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
	edge := inside && x < r.X+dividerHitWidth
	if p.dragging || edge && !p.pointerDown && e.Kind != fego.Scroll && e.Kind != fego.PointerCancel {
		if !p.resizeCursor {
			p.resizeCursor = true
			a.setTextCursor(false)
			a.setNotebookCursor(horizontalResizeCursor())
		}
		switch e.Kind {
		case fego.PointerDown:
			if e.Button == 1 {
				p.dragging, p.resizeOffset = true, x-r.X
			}
		case fego.PointerMove, fego.PointerUp:
			if p.dragging {
				a.monitorWidth = max(260, min(a.aiRow.Bounds().W*.5, r.X+r.W-x+p.resizeOffset))
				p.setWidth(a.monitorWidth)
			}
			if e.Kind == fego.PointerUp {
				p.endResize()
			}
		case fego.PointerCancel:
			p.endResize()
		}
		return true
	}
	p.endResize()
	if !inside && !p.pointerDown {
		return false
	}
	switch e.Kind {
	case fego.PointerDown:
		p.pointerDown = e.Button == 1
	case fego.PointerUp, fego.PointerCancel:
		p.pointerDown = false
	}
	a.setTextCursor(false)
	a.view.Event(e)
	return true
}
