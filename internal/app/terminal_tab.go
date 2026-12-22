package app

import (
	"bytes"
	"context"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/charset"
	"github.com/zatxm/sshsail/internal/mosh"
	"github.com/zatxm/sshsail/internal/telnet"
	"github.com/zatxm/sshsail/internal/term"
	"github.com/zatxm/sshsail/internal/termsize"
	"go.uber.org/zap"
)

const termPad = 8

type terminalRow struct {
	element *ui.Element
	id      uint64
	version uint32
	blinks  bool
}
type terminalTab struct {
	onNetworkResult                                      func(connected bool)
	latestJobID                                          string
	recording                                            *terminalRecording
	recordingPath                                        string
	cancelLines                                          func()
	firstColumn                                          int // horizontal offset when viewing a wide recording
	cellText                                             map[rune]string
	decoder                                              *charset.Decoder
	decoded                                              []byte
	a                                                    *workspace
	tab                                                  *tab
	screen                                               *term.Terminal
	link                                                 terminalLink
	ctx                                                  context.Context
	cancel                                               context.CancelFunc
	panel                                                *ui.Element
	rows                                                 []terminalRow
	cursor                                               term.Cursor
	cursorOff, textOff, hasBlink                         bool
	rowHeight                                            int
	colors                                               terminalColors
	reverse, ended, dragging, selected                   bool
	anchor, focus                                        term.Point
	dragLines                                            int
	cancelDragScroll                                     func()
	mouse                                                term.MouseEventButton
	held                                                 map[string]bool
	pending                                              term.KeyEvent
	lastClick                                            time.Time
	clickPoint                                           term.Point
	titleWake                                            chan struct{}
	localDir                                             string
	command                                              string
	shellBusy, shellMarkers, editingLine, promptAdvanced bool
	lastPrompt                                           string
	completion                                           *terminalCompletion
	redactCompletionOutput                               bool
	clicks                                               int
	lastPaint                                            time.Time
	timer                                                *time.Timer
}

func (a *workspace) openTerm(p *Profile) { a.openTermCommand(p, nil) }

func (p Profile) usesNetworkTerminal() bool {
	return p.Protocol == "Mosh" || p.Protocol == "Telnet" || p.Protocol == "SSH" && p.nativeSSH()
}

func (a *workspace) openTermCommand(p *Profile, cli *cliLaunch) *terminalTab {
	var startDir string
	title := a.tr("本地终端")
	if p != nil {
		if err := p.validate(); err != nil {
			a.problem(err)
			return nil
		}
		title = p.Name
	} else {
		startDir, _ = os.Getwd()
		if cli != nil && cli.Dir != "" {
			startDir = cli.Dir
		}
		if startDir != "" {
			title = displayDirectory(startDir)
		}
	}
	tab := &tab{title: title, profile: p}
	parent := a.connectionContext()
	if cli != nil {
		parent = context.WithValue(parent, cliLaunchKey{}, cli)
	}
	ctx, cancel := context.WithCancel(parent)
	t := &terminalTab{a: a, tab: tab, ctx: ctx, cancel: cancel, screen: term.New(80, 24, 2000), held: make(map[string]bool)}
	t.watchPrompt()
	if p != nil && p.Protocol == "SSH" {
		t.screen.SetCwdChange(func(term.Cwd) {
			if b := a.fileView; b != nil && b.owner == tab && b.visible() {
				b.syncDirectory()
			}
		})
	}
	t.screen.SetReply(func(b []byte) { t.writeInput(b, false) })
	t.panel = ui.Column().Gap(0).Padding(termPad).Fill().Clip()
	t.setTheme(a.cfg.colorTheme())
	tab.term = t
	if p != nil && p.Encoding != "" && p.Encoding != charset.UTF8 {
		t.decoder = charset.NewDecoder(p.Encoding)
	}
	if p != nil && p.usesNetworkTerminal() {
		a.add(tab)
		a.notice(a.trf("正在连接%s…", p.Address))
		go t.connectNetwork(*p)
		return t
	}

	stream, err := openLine(ctx, p, 80, 24)
	if err != nil {
		cancel()
		a.problem(err)
		return nil
	}
	t.link = stream
	if p == nil {
		t.localDir = startDir
		t.titleWake = make(chan struct{}, 1)
		if runtime.GOOS == "windows" {
			t.screen.SetCwdChange(func(c term.Cwd) { t.updateLocalTitle(c.Path, t.command) })
		}
		go t.trackLocalTitle(stream)
	}
	a.add(tab)
	if p != nil && p.Protocol == "ADB" && p.ADBMirror {
		if err := a.startADBMirror(t.ctx, p.Address); err != nil {
			a.noticeError(a.tr(err.Error()))
		}
	}
	go func() {
		err := stream.read(t.output)
		t.onUI(func() { t.finish(err) })
	}()
	return t
}

// The reader lends one chunk to the UI at a time. A slow renderer cannot
// accumulate an unbounded queue of PTY or UDP output.
func (t *terminalTab) onUI(fn func()) bool {
	if t.ctx.Err() != nil {
		return false
	}
	done := make(chan struct{})
	if !t.a.app.Post(func() {
		if t.ctx.Err() == nil {
			fn()
		}
		close(done)
	}) {
		return false
	}
	select {
	case <-done:
		return t.ctx.Err() == nil
	case <-t.ctx.Done():
		return false
	}
}
func (t *terminalTab) output(b []byte) bool { return t.onUI(func() { t.feedRemote(b) }) }
func (t *terminalTab) feedRemote(b []byte) {
	if t.decoder != nil {
		t.decoded = t.decoder.Append(t.decoded[:0], b)
		b = t.decoded
	}
	t.feed(b)
}
func (t *terminalTab) feed(b []byte) {
	if !t.redactCompletionOutput {
		t.capture(terminalRecordingOutput, b)
	} else if i := bytes.IndexByte(b, '\n'); i >= 0 {
		t.redactCompletionOutput = false
		t.capture(terminalRecordingOutput, b[i:])
	}
	wasReady, pasteBefore := t.canSendSnippet(), t.screen.Modes().BracketedPaste
	generation := t.screen.BufferGeneration()
	t.screen.Write(b)
	if generation != t.screen.BufferGeneration() {
		t.endSelectionDrag()
		t.selected = false
	}
	t.noteOutput(b, pasteBefore)
	t.completionOutput()
	t.syncSendAction(wasReady)
	t.repaint(false)
}
func (t *terminalTab) connectNetwork(p Profile) {
	start := time.Now()
	wake := make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(t.ctx, 90*time.Second)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	var client networkTerminal
	var err error
	if p.Protocol == "SSH" {
		client, err = startNativeShell(ctx, p, notify)
	} else if p.Protocol == "Mosh" {
		var c *mosh.Client
		c, err = dialMosh(ctx, p, 80, 24, notify)
		if err == nil {
			client = moshLink{c}
			if input := loginCommandInput(p.LoginCommand); len(input) != 0 {
				client.send(input)
			}
		}
	} else {
		var c *telnet.Session
		c, err = telnet.Dial(ctx, net.JoinHostPort(p.Address, strconv.Itoa(p.Port)), 12*time.Second, func(ctx context.Context, addr string) (net.Conn, error) {
			proxy, err := p.proxy()
			if err != nil {
				return nil, err
			}
			if proxy != nil {
				return proxy.Dial(ctx, 12*time.Second, addr)
			}
			d := net.Dialer{Timeout: 12 * time.Second}
			return d.DialContext(ctx, "tcp", addr)
		}, telnet.Config{Cols: 80, Rows: 24, Notify: notify, KeepAlive: time.Duration(p.KeepAlive) * time.Second})
		if err == nil {
			client = telnetLink{c}
		}
	}
	cancel()
	if err != nil {
		if t.ctx.Err() == nil {
			zap.L().Warn("终端连接失败", zap.String("protocol", p.Protocol), zap.Int64("elapsed_ms", time.Since(start).Milliseconds()), logError(err))
		}
		t.onUI(func() { t.finish(err) })
		return
	}
	zap.L().Debug("终端已连接", zap.String("protocol", p.Protocol), zap.Int64("elapsed_ms", time.Since(start).Milliseconds()))
	defer client.close()
	if !t.onUI(func() {
		t.link = client
		t.a.visitConnected(t.tab)
		t.reportNetworkResult(true)
		client.resize(t.screen.Size())
		if t.active() {
			t.a.refreshActions()
			t.a.notice("")
		}
	}) {
		return
	}
	var buf []byte
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-client.Done():
			buf = client.Drain(buf[:0])
			t.onUI(func() {
				if len(buf) > 0 {
					t.feedRemote(buf)
				}
				t.finish(client.Err())
			})
			return
		case <-wake:
			buf = client.Drain(buf[:0])
			if len(buf) > 0 && !t.output(buf) {
				return
			}
		}
	}
}

// Called only on the UI thread. A later disconnect or tab close must not
// complete the same connection request again.
func (t *terminalTab) reportNetworkResult(connected bool) {
	if notify := t.onNetworkResult; notify != nil {
		t.onNetworkResult = nil
		notify(connected)
	}
}

func (t *terminalTab) finish(err error) {
	t.reportNetworkResult(false)
	if t.a.monitor != nil && t.a.monitor.owner == t {
		t.a.closeMonitor()
	}
	t.hideCompletion()
	if err == nil {
		t.a.removeTab(t.tab)
		return
	}
	if t.link != nil {
		t.link.close()
		t.link = nil
	}
	if t.a.mcp != nil {
		if j := t.a.mcp.jobs[t.latestJobID]; j != nil {
			j.cancel()
		}
	}
	t.a.endVisit(t.tab, "连接中断")
	t.ended = true
	if t.a.aiTarget == t.tab && t.a.aiPaneContext != nil {
		t.a.aiPaneContext()
	}
	t.stopRecording()
	if t.active() {
		t.a.refreshActions()
	}
	message := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, err.Error())
	t.feed([]byte("\r\n" + t.a.tr(message) + "\r\n" + t.a.tr("按回车关闭标签页。") + "\r\n"))
}
func (t *terminalTab) close() {
	t.reportNetworkResult(false)
	t.hideCompletion()
	t.completion = nil
	t.endSelectionDrag()
	if t.cancelLines != nil {
		t.cancelLines()
	}
	t.stopRecording()
	t.cancel()
	if t.timer != nil {
		t.timer.Stop()
	}
	if t.link != nil {
		t.link.close()
		t.link = nil
	}
	if t.panel != nil {
		t.panel.Children()
	}
	t.rows, t.decoded, t.cellText = nil, nil, nil
	if t.screen != nil {
		reclaimReleasedMemory(t.screen.ClearScrollback())
	}
}
func (t *terminalTab) active() bool       { return t.a.active == t.tab && t.a.page == "" && !t.a.closed }
func (t *terminalTab) send(b []byte) bool { return t.writeInput(b, true) }
func (t *terminalTab) writeInput(b []byte, userInput bool) bool {
	if !t.queueInput(b) {
		return false
	}
	if userInput {
		ready := t.canSendSnippet()
		if t.a != nil && t.a.cfg.Terminal.Completion {
			t.completionInput(b)
		}
		t.noteInput(b)
		t.syncSendAction(ready)
	}
	t.capture(terminalRecordingInput, b)
	if t.titleWake != nil && (bytes.ContainsAny(b, "\r\n\x03\x1a") || t.ended) {
		select {
		case t.titleWake <- struct{}{}:
		default:
		}
	}
	return true
}

func (t *terminalTab) queueInput(b []byte) bool {
	if len(b) == 0 || t.link == nil {
		return false
	}
	if t.decoder != nil {
		b = charset.EncodeInput(b, t.decoder.Name())
	}
	if !t.link.send(b) {
		t.a.noticeError("输入缓冲区已满")
		return false
	}
	return true
}
func (t *terminalTab) layout(scale float32) {
	face := t.fontStyle()
	cellW, cellH := face.cellWidth, face.cellHeight
	t.screen.SetCellPixels(int(float32(cellW)*scale+.5), int(float32(cellH)*scale+.5))
	r := t.panel.Bounds()
	if t.tab != nil && t.a.noteOwner == t.tab {
		r.W -= t.a.sessionNoteWidth(r.W)
	}
	if r.W <= 2*termPad || r.H <= 2*termPad {
		return
	}
	cols, rows := max(1, int(r.W-2*termPad)/cellW), max(1, int(r.H-2*termPad)/cellH)
	oldC, oldR := t.screen.Size()
	if oldC != cols || oldR != rows {
		t.screen.Resize(cols, rows)
		cols, rows = t.screen.Size()
		if t.link != nil {
			t.link.resize(cols, rows)
		}
	}
	if len(t.rows) != rows || t.rowHeight != cellH {
		t.rowHeight = cellH
		t.rows = make([]terminalRow, rows)
		elems := make([]*ui.Element, rows)
		for i := range rows {
			e := ui.Canvas(1, float32(cellH), func(p *ui.Painter) { t.drawRow(p, i) }).FillWidth()
			elems[i] = e
			t.rows[i].element = e
		}
		t.panel.Children(elems...)
		t.repaint(true)
	} else if oldC != cols {
		t.repaint(true)
	}
}
func (t *terminalTab) repaint(force bool) {
	if !t.active() {
		return
	}
	// The parser continues consuming output while presentation is rate limited.
	if !force {
		if t.timer != nil {
			return
		}
		if wait := time.Until(t.lastPaint.Add(time.Second / 60)); wait > 0 {
			t.timer = time.AfterFunc(wait, func() {
				t.a.post(func() {
					t.timer = nil
					if t.ctx.Err() == nil {
						t.repaint(false)
					}
				})
			})
			return
		}
	}
	t.lastPaint = time.Now()
	cursor, reverse := t.screen.Cursor(), t.screen.Modes().ReverseVideo
	t.hasBlink = false
	for y := range t.rows {
		row := t.screen.Row(y)
		old := &t.rows[y]
		if force || old.id != row.ID || old.version != row.Version || t.reverse != reverse ||
			(cursor != t.cursor && (y == cursor.Y || y == t.cursor.Y)) {
			if force || old.id != row.ID || old.version != row.Version {
				old.blinks = false
				for _, c := range row.Cells[:min(row.Used, len(row.Cells))] {
					if c.Attr&(term.Blink|term.Hidden) == term.Blink {
						old.blinks = true
						break
					}
				}
			}
			old.id, old.version = row.ID, row.Version
			old.element.Refresh()
		}
		t.hasBlink = t.hasBlink || old.blinks
	}
	t.cursor, t.reverse = cursor, reverse
	t.a.updateCursorBlink()
}

const cursorBlinkInterval = 500 * time.Millisecond

func (a *workspace) updateCursorBlink() { a.advanceBlink(false) }

func (a *workspace) advanceBlink(tick bool) {
	var next *terminalTab
	interval := cursorBlinkInterval
	cursor, text := false, false
	if a.w != nil && !a.closed && a.page == "" && a.active != nil && !a.doc.OverlayOpen() && !a.isLocked() {
		if t := a.active.term; t != nil {
			text = t.hasBlink && a.cfg.Terminal.blinkText(a.focused)
			if c := t.screen.Cursor(); a.focused && !t.ended && c.Visible && !c.Steady && t.screen.ViewOffset() == 0 {
				var duration time.Duration
				cursor, duration = a.cfg.Terminal.blinkCursor(a.caretPeriod)
				if cursor {
					interval = duration
				}
			}
			if cursor || text {
				next = t
			}
		}
	}
	if a.blinking != next {
		a.stopCursorBlink()
		a.blinking = next
	}
	if next == nil {
		return
	}
	if tick || !text {
		next.setTextOff(text && !next.textOff)
	}
	if tick || !cursor {
		next.setCursorOff(cursor && !next.cursorOff)
	}
	if a.stopBlink == nil {
		a.stopBlink = a.w.After(interval, func() {
			a.stopBlink = nil
			a.advanceBlink(true)
		})
	}
}

func (a *workspace) stopCursorBlink() {
	if a.stopBlink != nil {
		a.stopBlink()
		a.stopBlink = nil
	}
	if a.blinking != nil {
		a.blinking.setCursorOff(false)
		a.blinking.setTextOff(false)
		a.blinking = nil
	}
}

func (t *terminalTab) setTextOff(off bool) {
	if t.textOff == off {
		return
	}
	t.textOff = off
	for _, r := range t.rows {
		if r.blinks {
			r.element.Refresh()
		}
	}
}

func (t *terminalTab) setCursorOff(off bool) {
	if t.cursorOff == off {
		return
	}
	t.cursorOff = off
	if y := t.screen.Cursor().Y; t.active() && y < len(t.rows) {
		t.rows[y].element.Refresh()
	}
}

func (t *terminalTab) setTheme(theme ui.Theme) {
	d := terminalDisplay{}
	if t.a != nil {
		d = t.a.cfg.Terminal
	}
	t.colors = displayColors(d.Palette, theme)
	ink, paper := t.colors.ink, t.colors.paper
	t.screen.SetDefaultCursor(d.shape())
	t.screen.SetDefaultColors([3]uint8{ink.R, ink.G, ink.B}, [3]uint8{paper.R, paper.G, paper.B})
	t.panel.Background(paper)
}

var lightANSI = [16][3]uint8{
	{31, 35, 40}, {183, 48, 60}, {27, 112, 73}, {145, 99, 13}, {39, 91, 164}, {144, 65, 154}, {12, 115, 127}, {202, 207, 210},
	{94, 103, 110}, {211, 60, 67}, {45, 144, 87}, {172, 124, 18}, {66, 119, 202}, {167, 84, 178}, {23, 142, 156}, {242, 244, 245},
}

var darkANSI = [16][3]uint8{
	{48, 52, 59}, {235, 107, 115}, {143, 201, 118}, {222, 177, 100}, {105, 166, 242}, {197, 121, 224}, {91, 191, 203}, {209, 214, 222},
	{120, 131, 144}, {255, 146, 151}, {181, 229, 155}, {248, 211, 137}, {157, 198, 255}, {227, 163, 247}, {139, 223, 233}, {250, 250, 250},
}

func termColor(c term.Color, fallback ui.Color, palette *[16][3]uint8) ui.Color {
	switch c.Kind() {
	case term.PaletteColor:
		r, g, b := term.Resolve(c.Index(), palette)
		return ui.RGB(r, g, b)
	case term.TrueColor:
		r, g, b := c.Components()
		return ui.RGB(r, g, b)
	}
	return fallback
}
func pointBefore(a, b term.Point) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Column < b.Column
}

// Block characters must meet at cell edges, even with font padding and spacing.
func paintTerminalBlock(p *ui.Painter, ch rune, cell ui.Rect, ink ui.Color) bool {
	switch ch {
	case '▀':
		cell.H /= 2
	case '▄':
		cell.H /= 2
		cell.Y += cell.H
	case '█':
	default:
		return false
	}
	p.Rect(cell, ink)
	return true
}

// Single-character cell labels, so repainting a screen does not allocate.
var asciiCellText = func() (text [utf8.RuneSelf]string) {
	for i := range text {
		text[i] = string(rune(i))
	}
	return
}()

const maxCellText = 4096

func (t *terminalTab) runeText(r rune) string {
	if r >= 0 && r < utf8.RuneSelf {
		return asciiCellText[r]
	}
	if s, ok := t.cellText[r]; ok {
		return s
	}
	if t.cellText == nil || len(t.cellText) >= maxCellText {
		t.cellText = make(map[rune]string)
	}
	s := string(r)
	t.cellText[r] = s
	return s
}

func (t *terminalTab) drawRow(p *ui.Painter, y int) {
	_, rows := t.screen.Size()
	if y >= rows {
		return
	}
	row := t.screen.Row(y)
	p.UseMonospace()
	face := t.fontStyle()
	cellW, cellH := face.cellWidth, float32(face.cellHeight)
	cursor := t.screen.Cursor()
	colors := &t.colors
	if colors.ink.A == 0 {
		fallback := displayColors("", p.Theme())
		colors = &fallback
	}
	ink, paper := colors.ink, colors.paper
	palette := &colors.ansi
	cursorInk, cursorText := colors.cursor, colors.cursorText
	showCursor := cursor.Visible && !t.cursorOff && cursor.Y == y
	blockColumn := -1
	if showCursor && cursor.Style == term.CursorBlock {
		blockColumn = cursor.X
		// Paint the whole character when the cursor lands on a wide cell.
		if blockColumn > 0 && blockColumn < len(row.Cells) && row.Cells[blockColumn].Attr&term.WideTail != 0 {
			blockColumn--
		}
	}
	reverse := t.screen.Modes().ReverseVideo
	if reverse {
		p.Rect(p.Bounds(), ink)
	}
	line := t.screen.LineNumber(y)
	a, b := t.anchor, t.focus
	if pointBefore(b, a) {
		a, b = b, a
	}
	mark := 0
	for x, c := range row.Cells {
		if c.Attr&term.WideTail != 0 {
			continue
		}
		fg, bg := termColor(c.FG, ink, palette), termColor(c.BG, paper, palette)
		if (c.Attr&term.Inverse != 0) != reverse {
			fg, bg = bg, fg
		}
		width := float32(cellW)
		if c.Attr&term.WideHead != 0 {
			width *= 2
		}
		left := float32((x - t.firstColumn) * cellW)
		pos := term.Point{Line: line, Column: x}
		if t.selected && !pointBefore(pos, a) && !pointBefore(b, pos) {
			bg = colors.selection
			fg = colors.selectedText
		}
		if x == blockColumn {
			fg, bg = cursorText, cursorInk
		}
		if bg != paper || reverse {
			p.Rect(ui.Rect{X: left, W: width, H: cellH}, bg)
		}
		if t.textOff && c.Attr&term.Blink != 0 {
			continue
		}
		if c.Attr&term.Dim != 0 && x != blockColumn {
			fg = ui.RGB(uint8((uint16(fg.R)+uint16(bg.R))/2), uint8((uint16(fg.G)+uint16(bg.G))/2), uint8((uint16(fg.B)+uint16(bg.B))/2))
		}
		if c.R != 0 && c.R != ' ' && c.Attr&term.Hidden == 0 {
			for mark < len(row.Marks) && int(row.Marks[mark].Col) < x {
				mark++
			}
			hasMarks := mark < len(row.Marks) && int(row.Marks[mark].Col) == x
			cell := ui.Rect{X: left, W: width, H: cellH}
			if hasMarks || !paintTerminalBlock(p, c.R, cell, fg) {
				glyph := t.runeText(c.R)
				if hasMarks {
					var s strings.Builder
					s.WriteRune(c.R)
					for mark < len(row.Marks) && int(row.Marks[mark].Col) == x {
						s.WriteRune(row.Marks[mark].R)
						mark++
					}
					glyph = s.String()
				}
				bold := c.Attr&term.Bold != 0
				p.Label(glyph, left+face.left, face.top, face.pixels, fg, bold)
				if bold && c.R < utf8.RuneSelf && face.regular != nil && face.bold == nil {
					// SFNT cannot open the named bold instance of a variable face.
					p.Label(glyph, left+face.left+0.6, face.top, face.pixels, fg, true)
				}
			}
		}
		if c.Attr&term.Underline != 0 {
			p.Rect(ui.Rect{X: left, Y: cellH - 2, W: width, H: 1}, fg)
		}
		if c.Attr&term.Strike != 0 {
			p.Rect(ui.Rect{X: left, Y: cellH / 2, W: width, H: 1}, fg)
		}
	}
	if showCursor {
		x := float32((cursor.X - t.firstColumn) * cellW)
		switch cursor.Style {
		case term.CursorBar:
			p.Rect(ui.Rect{X: x, W: 2, H: cellH}, cursorInk)
		case term.CursorUnderline:
			p.Rect(ui.Rect{X: x, Y: cellH - 2, W: float32(cellW), H: 2}, cursorInk)
		}
	}
	if s := t.completion; s != nil && s.ghost != "" && cursor == s.cursor && cursor.Y == y {
		x := float32((cursor.X - t.firstColumn) * cellW)
		dim := ui.RGB(uint8((uint16(ink.R)+uint16(paper.R))/2), uint8((uint16(ink.G)+uint16(paper.G))/2), uint8((uint16(ink.B)+uint16(paper.B))/2))
		if blockColumn == cursor.X {
			p.Rect(ui.Rect{X: x, W: float32(cellW), H: cellH}, paper)
		}
		p.Label(s.ghost, x+face.left, face.top, face.pixels, dim, false)
	}
}
func (t *terminalTab) handle(e fego.Event) bool {
	switch e.Kind {
	case fego.Focus:
		if !e.Focused {
			clear(t.held)
			t.pending = term.KeyEvent{}
			t.endSelectionDrag()
			t.mouse = term.MouseButtonNone
		}
		if t.screen.Modes().FocusReporting {
			if e.Focused {
				t.send([]byte("\x1b[I"))
			} else {
				t.send([]byte("\x1b[O"))
			}
		}
	case fego.Text:
		if e.Text != "" && !t.ended {
			t.bottom()
			if t.pending.Text != "" && utf8.RuneCountInString(e.Text) == 1 {
				t.pending.Typed = e.Text
				t.send(term.EncodeKeyEvent(t.pending, t.screen.KeyboardFlags(), t.screen.Modes().AppCursorKeys))
			} else {
				t.send([]byte(e.Text))
			}
			t.pending = term.KeyEvent{}
		}
		return true
	case fego.KeyDown, fego.KeyUp:
		t.pending = term.KeyEvent{}
		if t.completionKey(e) {
			return true
		}
		down := e.Kind == fego.KeyDown
		if t.ended {
			if down && e.Key == "Enter" {
				t.a.removeTab(t.tab)
			}
			return true
		}
		var mods term.Modifiers
		if e.Shift {
			mods |= term.ModifierShift
		}
		if e.Control {
			mods |= term.ModifierControl
		}
		if e.Alt {
			mods |= term.ModifierAlt
		}
		if e.Super {
			mods |= term.ModifierMeta
		}
		key, text := e.Key, ""
		if utf8.RuneCountInString(key) == 1 || key == "Space" {
			text = key
			if key == "Space" {
				text = " "
			}
			key = ""
		}
		repeat := down && t.held[e.Key]
		if down {
			t.held[e.Key] = true
		} else {
			delete(t.held, e.Key)
		}
		if key == "Shift" || key == "Control" || key == "Alt" {
			key += "Left"
		} else if key == "Super" {
			key = "MetaLeft"
		}
		event := term.KeyEvent{Key: key, Text: text, Typed: text, Modifiers: mods, Release: !down, Repeat: repeat}
		if down && text != "" && !e.Control && !e.Alt && !e.Super {
			// Native text input delivers the committed character after the key event.
			t.pending = event
		} else {
			data := term.EncodeKeyEvent(event, t.screen.KeyboardFlags(), t.screen.Modes().AppCursorKeys)
			if down && len(data) > 0 && e.Key != "Control" && e.Key != "Shift" && e.Key != "Alt" && e.Key != "Super" {
				t.bottom()
			}
			t.send(data)
		}
		return true
	case fego.PointerDown, fego.PointerMove, fego.PointerUp, fego.Scroll:
		return t.pointer(e)
	}
	return false
}
func (t *terminalTab) shortcut(action string) {
	t.pending = term.KeyEvent{}
	switch action {
	case "select-all":
		t.endSelectionDrag()
		t.anchor, t.focus, t.selected = t.screen.AllTextRange()
		t.repaint(true)
	case "copy":
		t.copySelection()
	case "paste":
		t.pasteClipboard()
	case "scroll-up", "scroll-down":
		_, lines := t.screen.Size()
		if action == "scroll-down" {
			lines = -lines
		}
		t.screen.Scroll(lines)
		t.repaint(true)
	}
}
func (t *terminalTab) bottom() {
	t.endSelectionDrag()
	changed := t.screen.ScrollToBottom()
	if t.selected {
		changed = true
		t.selected = false
	}
	if changed {
		t.repaint(true)
	}
	if t.a != nil && t.a.blinking == t {
		t.a.stopCursorBlink()
		t.a.updateCursorBlink()
	}
}
func (t *terminalTab) contextMenu() []ui.MenuItem {
	p := t.tab.profile
	local := ui.MenuItem{Label: t.a.tr("打开所在文件夹"), Disabled: true}
	if p == nil && t.localDir != "" {
		local.Disabled = false
		local.Action = t.openLocalFolder
	}
	files := ui.MenuItem{Label: t.a.tr("文件"), Disabled: true}
	if p != nil && p.supportsFiles() {
		files.Disabled = false
		files.Action = func() {
			if t.active() {
				t.a.shortcut("files")
			}
		}
	}
	return []ui.MenuItem{
		{Label: t.a.tr("复制"), Disabled: !t.selected, Action: t.copySelection},
		{Label: t.a.tr("粘贴"), Disabled: t.ended, Action: t.pasteClipboard},
		local, files,
		{Label: t.a.tr("清除滚动历史"), Action: func() {
			reclaimReleasedMemory(t.screen.ClearScrollback())
			t.selected = false
			t.repaint(true)
		}},
		{Label: t.a.tr("新建本地终端"), Action: func() { t.a.openTerm(nil) }},
		{Label: t.a.tr("关闭标签页"), Action: func() { t.a.removeTab(t.tab) }},
	}
}

func (t *terminalTab) pointer(e fego.Event) bool {
	scale := t.a.contentScale()
	r := t.panel.Bounds()
	px, py := e.X/scale-r.X, e.Y/scale-r.Y
	inside := px >= 0 && py >= 0 && px < r.W && py < r.H
	if e.Kind == fego.PointerMove {
		if inside && !t.a.textCursor {
			t.a.view.Event(e)
		}
		t.a.setTextCursor(inside)
	}
	if !inside && !t.dragging && t.mouse == term.MouseButtonNone {
		return false
	}
	cols, rows := t.screen.Size()
	face := t.fontStyle()
	cellW, cellH := face.cellWidth, face.cellHeight
	pos := term.Position{Column: min(cols-1, max(0, int(px-termPad)/cellW)), Row: min(rows-1, max(0, int(py-termPad)/cellH))}
	modes := t.screen.Modes()
	if inside && !t.dragging && (e.Button == 3 || runtime.GOOS == "darwin" && e.Control && e.Button == 1) && (modes.Mouse == term.MouseOff || e.Shift) {
		if e.Kind == fego.PointerUp {
			t.a.setTextCursor(false)
			t.a.doc.ContextMenu(t.panel, e.X/scale, e.Y/scale, t.contextMenu()...)
		}
		return true
	}
	if modes.Mouse != term.MouseOff && !e.Shift && !t.dragging {
		ev := term.MouseEvent{Column: pos.Column, Row: pos.Row, Button: term.MouseEventButton(e.Button)}
		if e.Control {
			ev.Modifiers |= term.MouseModifierControl
		}
		if e.Alt {
			ev.Modifiers |= term.MouseModifierMeta
		}
		switch e.Kind {
		case fego.PointerDown:
			ev.Kind = term.MousePress
			t.mouse = ev.Button
		case fego.PointerUp:
			ev.Kind = term.MouseRelease
			ev.Button = t.mouse
			t.mouse = term.MouseButtonNone
		case fego.PointerMove:
			ev.Kind = term.MouseMotion
			ev.Button = t.mouse
		case fego.Scroll:
			ev.Kind = term.MouseWheel
			ev.Button = term.MouseWheelDown
			if e.DY < 0 {
				ev.Button = term.MouseWheelUp
			}
		}
		if data, ok := term.AppendMouse(nil, modes, ev); ok {
			t.send(data)
		}
		return true
	}
	point := t.screen.PointAt(pos)
	switch e.Kind {
	case fego.PointerDown:
		if e.Button == 1 {
			t.endSelectionDrag()
			t.anchor, t.focus = point, point
			t.selected = false
			now := time.Now()
			if point == t.clickPoint && now.Sub(t.lastClick) <= 400*time.Millisecond {
				t.clicks = t.clicks%3 + 1
			} else {
				t.clicks = 1
			}
			t.lastClick, t.clickPoint = now, point
			t.dragging = t.clicks == 1
			switch t.clicks {
			case 2:
				t.anchor, t.focus = t.screen.WordRange(point)
				t.selected = true
			case 3:
				t.anchor, t.focus = t.screen.LineRange(point)
				t.selected = true
			}
			t.repaint(true)
		}
	case fego.PointerMove, fego.PointerUp:
		if !t.dragging {
			return inside
		}
		if e.Kind == fego.PointerUp {
			if e.Button != 1 {
				return true
			}
			t.endSelectionDrag()
		} else {
			t.dragLines = selectionScrollLines(py, rows, cellH)
			t.scheduleDragScroll()
		}
		if t.focus != point {
			t.focus = point
			t.selected = t.anchor != point
			t.repaint(true)
		}
	case fego.Scroll:
		if e.DY == 0 {
			return true
		}
		lines := -3
		if e.DY < 0 {
			lines = 3
		}
		if modes.AltScreen && modes.AlternateScroll {
			key := "ArrowDown"
			if lines > 0 {
				key = "ArrowUp"
			}
			t.send(term.EncodeKey(key, 0, "", modes.AppCursorKeys))
		} else if t.screen.Scroll(lines) {
			if t.dragging {
				t.focus = t.screen.PointAt(pos)
				t.selected = t.anchor != t.focus
				t.scheduleDragScroll()
			}
			t.repaint(true)
		}
	}
	return true
}

func (t *terminalTab) endSelectionDrag() {
	t.dragging = false
	t.dragLines = 0
	if t.cancelDragScroll != nil {
		t.cancelDragScroll()
		t.cancelDragScroll = nil
	}
}

// The entire first and last text rows scroll, including the padding and space beyond them.
func selectionScrollLines(y float32, rows, cellHeight int) int {
	height := float32(cellHeight)
	edge := height
	if rows == 1 {
		edge = height / 2
	}
	top := termPad + edge
	bottom := termPad + float32(rows*cellHeight) - edge
	switch {
	case y < top:
		return min(8, 1+int((top-y)/height))
	case y >= bottom:
		return -min(8, 1+int((y-bottom)/height))
	default:
		return 0
	}
}

func (t *terminalTab) scheduleDragScroll() {
	offset := t.screen.ViewOffset()
	if t.dragLines == 0 || t.screen.Modes().AltScreen || t.dragLines > 0 && offset >= t.screen.Scrollback() || t.dragLines < 0 && offset == 0 {
		if t.cancelDragScroll != nil {
			t.cancelDragScroll()
			t.cancelDragScroll = nil
		}
		return
	}
	if t.cancelDragScroll == nil {
		t.cancelDragScroll = t.a.w.After(40*time.Millisecond, t.scrollSelection)
	}
}

func (t *terminalTab) scrollSelection() {
	t.cancelDragScroll = nil
	if !t.dragging || !t.active() || t.a.isLocked() || t.a.doc.OverlayOpen() {
		t.endSelectionDrag()
		return
	}
	if !t.screen.Scroll(t.dragLines) {
		return
	}
	cols, rows := t.screen.Size()
	pos := term.Position{Column: min(t.focus.Column, cols-1)}
	if t.dragLines < 0 {
		pos.Row = rows - 1
	}
	t.focus = t.screen.PointAt(pos)
	t.selected = t.anchor != t.focus
	t.repaint(true)
	t.scheduleDragScroll()
}

type networkTerminal interface {
	terminalLink
	Done() <-chan struct{}
	Err() error
	Drain([]byte) []byte
}
type telnetLink struct{ *telnet.Session }

func (l telnetLink) send(b []byte) bool { return l.Write(b) }
func (l telnetLink) resize(c, r int)    { l.Resize(termsize.Size{Cols: c, Rows: r}) }
func (l telnetLink) close()             { l.Close() }

func (t *terminalTab) copySelection() {
	if t.selected {
		t.a.w.SetClipboard(t.screen.SelectedRange(t.anchor, t.focus))
	}
}
func (t *terminalTab) pasteClipboard() {
	t.bottom()
	t.send(term.EncodePaste(t.a.w.Clipboard(), t.screen.Modes().BracketedPaste))
}
func (a *workspace) setTextCursor(on bool) {
	if a.textCursor == on {
		return
	}
	a.textCursor = on
	if on {
		a.w.SetCursor("text")
	} else {
		a.restoreUICursor()
	}
}

func (a *workspace) restoreUICursor() {
	cursor := a.notebookCursor
	if cursor == "" {
		cursor = a.uiCursor
	}
	if cursor == "" {
		cursor = "default"
	}
	a.w.SetCursor(cursor)
}
