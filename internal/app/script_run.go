package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/charset"
	"github.com/zatxm/sshsail/internal/sshconn"
	"github.com/zatxm/sshsail/internal/term"
	"go.uber.org/zap"
)

const scriptRunCols, scriptRunRows = 56, 16

type scriptRunTarget struct {
	ctx                  context.Context
	title, dir, encoding string
	owner                *terminalTab
	profile              *Profile
	conn                 *sshconn.Conn
	batch                bool
}

type scriptRun struct {
	summary      scriptReport
	target       scriptRunTarget
	grid         *term.Terminal
	cancel       context.CancelFunc
	send         func([]byte) bool
	result       string
	done, failed bool
	uploading    bool
	promptFrom   uint64
	secrets      []string
	outputTail   []byte
}

type scriptRunPanel struct {
	receipt      *operationReceipt
	run          scriptRun
	content      *ui.Element
	setup        *ui.Element
	cancelSetup  context.CancelFunc
	refresh      func()
	refreshReply func()
	refreshSetup func()
	setUpload    func(int)
}

func (t *terminalTab) scriptTarget() (scriptRunTarget, bool) {
	target := scriptRunTarget{ctx: t.ctx, title: t.tab.displayTitle(), owner: t, profile: t.tab.profile}
	if t.tab.profile == nil {
		target.dir = t.localDir
		if !filepath.IsAbs(target.dir) {
			target.dir, _ = os.Getwd()
		}
		return target, true
	}
	switch t.tab.profile.Protocol {
	case "SSH", "Mosh", "ADB":
	default:
		return target, false
	}
	if c, ok := t.link.(nativeShell); ok {
		target.conn = c.conn
	}
	if cwd, ok := t.screen.WorkingDirectory(); ok && path.IsAbs(cwd.Path) {
		target.dir = cwd.Path
	}
	target.encoding = t.tab.profile.Encoding
	return target, true
}

type scriptChannel struct {
	send  func([]byte) bool
	close func()
	read  func(func([]byte) bool) error
}

func (t scriptRunTarget) open(ctx context.Context, script, command, folder string) (scriptChannel, error) {
	if err := ctx.Err(); err != nil {
		return scriptChannel{}, err
	}
	launch := cliLaunch{Env: os.Environ()}
	if t.profile == nil {
		launch.Args = []string{"sh", "-c", "stty -echo 2>/dev/null || :\n" + script}
		if folder != "" {
			launch.Args = append(launch.Args, "sh", folder)
		}
		launch.Dir = t.dir
	} else {
		if folder != "" {
			command += " " + shellQuote(folder)
		}
		if t.dir != "" {
			command = "cd " + shellQuote(t.dir) + " && " + command
		}
		if len(command) > maxShellSnippetBytes {
			return scriptChannel{}, errors.New("脚本过长，无法在终端直接运行")
		}
		p := *t.profile
		switch {
		case t.conn != nil:
			return t.openSSH(ctx, t.conn, command, false)
		case p.Protocol == "Mosh" && p.nativeSSH():
			conn, _, err := nativeSSHConnect(ctx, p, false, true)
			if err != nil {
				return scriptChannel{}, err
			}
			return t.openSSH(ctx, conn, command, true)
		case p.Protocol == "ADB":
			args, _, err := ptyCommand(ctx, &p)
			if err != nil {
				return scriptChannel{}, err
			}
			launch.Args = append(args, command)
		default:
			args, dir, err := connectionArgs(p, false)
			if err != nil {
				return scriptChannel{}, err
			}
			launch.Args = []string{"ssh", "-tt"}
			if t.batch {
				launch.Args = append(launch.Args, "-o", "ConnectTimeout=15")
			}
			launch.Args = append(append(launch.Args, args...), "--", p.Address, command)
			launch.Dir = dir
		}
	}
	link, err := openLine(context.WithValue(ctx, cliLaunchKey{}, &launch), nil, scriptRunCols, scriptRunRows)
	if err != nil {
		return scriptChannel{}, err
	}
	return scriptChannel{link.send, link.close, link.read}, nil
}

func (t scriptRunTarget) openSSH(ctx context.Context, conn *sshconn.Conn, command string, owned bool) (scriptChannel, error) {
	wake := make(chan struct{}, 1)
	shell, err := conn.OpenShell(sshconn.ShellConfig{
		Cols: scriptRunCols, Rows: scriptRunRows, Term: "xterm-256color", Command: command,
		AgentForward: t.profile.ForwardAgent, SkipUTF8Locale: t.encoding != "" && t.encoding != charset.UTF8,
		Notify: func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		if owned {
			conn.Close()
		}
		return scriptChannel{}, err
	}
	closeChannel := func() {
		shell.Close()
		if owned {
			conn.Close()
		}
	}
	read := func(output func([]byte) bool) error {
		var buf []byte
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-shell.Done():
				buf = shell.Drain(buf[:0])
				if len(buf) > 0 {
					output(buf)
				}
				return shell.Err()
			case <-wake:
				buf = shell.Drain(buf[:0])
				if len(buf) > 0 && !output(buf) {
					return context.Canceled
				}
			}
		}
	}
	return scriptChannel{shell.Write, closeChannel, read}, nil
}

func (a *workspace) startScriptPanel(selected snippet, command string, target scriptRunTarget, job *operationReceipt) {
	panel := a.buildScriptPanel(selected.Name, target)
	panel.receipt = job
	if selected.SelectFolder {
		a.prepareScriptFolder(panel, selected.Command, command, selected.LocalFolder)
	} else {
		a.launchScript(panel, selected.Command, command, "", "")
	}
	a.setScriptPaneVisible(true)
}

func (a *workspace) activeScriptSession(panel *scriptRunPanel) bool {
	if a.scriptPanel != panel || !a.scriptPaneOpen || a.isLocked() {
		return false
	}
	if batch := a.scriptBatch; batch != nil {
		return batch.active == panel && batch.selected == batch.activeIndex && batch.ctx.Err() == nil
	}
	owner := panel.run.target.owner
	return owner != nil && owner.active() && owner.tab.term == owner && owner.ctx.Err() == nil
}

func (a *workspace) buildScriptPanel(name string, target scriptRunTarget) *scriptRunPanel {
	a.discardScriptSetup()
	a.scriptBatch = nil
	panel := a.newScriptPanel(name, target)
	a.scriptPanel = panel
	a.scriptPane.Children(panel.content)
	return panel
}

func (a *workspace) newScriptPanel(name string, target scriptRunTarget) *scriptRunPanel {
	panel := &scriptRunPanel{
		run:   scriptRun{target: target, grid: term.New(scriptRunCols, scriptRunRows, 120)},
		setup: ui.Column().Gap(8).FillWidth().Hidden(true),
	}
	run := &panel.run
	output := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: 18, ScrollbarLeft: true}, func(i int) *ui.Element {
		return ui.WrappedText(run.grid.RowText(i - run.grid.Scrollback())).FontSize(13).SelectableText().FillWidth()
	})
	output.Height(0).Grow(1).FillWidth()
	status := ui.WrappedText("").Muted().FillWidth()
	bar := ui.Progress(0).Label(a.tr("上传进度")).Height(5).Grow(1)
	percent := ui.Text("0%").Muted().FontSize(12).MinWidth(34)
	progress := ui.Row(bar, percent).Gap(8).AlignItems(ui.Center).FillWidth().Hidden(true)
	panel.setUpload = func(value int) {
		bar.SetValue(float64(value) / 100)
		percent.SetText(strconv.Itoa(value) + "%")
	}
	reply := a.secretEditor(ui.TextInput(""), "显示密码", "隐藏密码")
	passwordMode := false
	canReply := func() bool {
		return run.send != nil && a.activeScriptSession(panel)
	}
	sendReply := func() {
		if !canReply() {
			return
		}
		text := strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, reply.Text())
		if run.reply(text, passwordMode) {
			reply.SetText("")
			panel.refresh()
		}
	}
	reply.OnSubmit(sendReply)
	send := iconButton("send", a.tr("发送"), sendReply)
	stop := iconButton("stop", a.tr("停止脚本"), func() {
		if run.cancel != nil {
			run.cancel()
		}
	})
	closePane := iconButton("close", a.tr("关闭"), func() { a.setScriptPaneVisible(false) })
	reply.row.Children(reply.Element, reply.eye, send).AlignItems(ui.Center)
	response := ui.Column(ui.Separator(), reply.row).Gap(8).FillWidth()
	panel.refreshReply = func() {
		if panel.refreshSetup != nil {
			panel.refreshSetup()
		}
		ready := canReply()
		passwordPrompt := run.send != nil && run.waitingForPassword()
		// Keep a masked draft private if the script changes its prompt while
		// the user types. Fresh prompts can still update an empty field.
		passwordMode = passwordPrompt || passwordMode && reply.Text() != ""
		if reply.visible && (!ready || !passwordMode) {
			reply.setVisible(false)
		}
		label := "脚本输入"
		if passwordMode {
			label = "输入密码"
		}
		reply.Label(a.tr(label)).Password(passwordMode && !reply.visible).Disabled(!ready)
		reply.eye.Hidden(!passwordMode).Disabled(!ready)
		send.Disabled(!ready)
		response.Hidden(run.done || panel.refreshSetup != nil || run.uploading)
		if run.done {
			reply.SetText("")
		}
	}
	panel.refresh = func() {
		grid := run.grid
		count := grid.Scrollback() + grid.Cursor().Y + 1
		follow := output.AtEnd()
		output.SetCount(count, false).Refresh()
		if follow {
			output.ScrollToEnd()
		}
		status.SetText(run.result)
		color := a.cfg.colorTheme().Muted
		if run.failed {
			color = a.cfg.colorTheme().Danger
		}
		status.TextColor(color)
		progress.Hidden(!run.uploading || panel.refreshSetup != nil)
		stopLabel := a.tr("停止脚本")
		if run.uploading {
			stopLabel = a.tr("取消上传")
		}
		stop.Hidden(run.cancel == nil).Label(stopLabel).Tooltip(stopLabel)
		panel.refreshReply()
	}
	header := ui.Row(glyph("terminal"), ui.Text(a.tr("脚本运行")).Bold().Grow(1), stop, closePane).Gap(4).FillWidth()
	session := ui.WrappedText(target.title).Muted().FontSize(13).FillWidth()
	details := ui.Column(ui.WrappedText(name).Bold().FillWidth(), session).Gap(4).FillWidth()
	panel.content = ui.Column().Height(0).Grow(1).FillWidth().Gap(8)
	if !target.batch {
		panel.content.Append(header, details)
	}
	panel.content.Append(status, panel.setup, progress, ui.Separator(), output.Element, response)
	return panel
}

func (r *scriptRun) waitingForPassword() bool {
	grid := r.grid
	last := grid.Cursor().Y
	if grid.LineNumber(last) < r.promptFrom {
		return false
	}
	oldest := -grid.Scrollback()
	if strings.TrimSpace(grid.RowText(last)) == "" && last > oldest && grid.LineNumber(last-1) >= r.promptFrom {
		last--
	}
	first := last
	for first > oldest && grid.Row(first-1).Wrapped {
		first--
		if last-first >= 8 || grid.LineNumber(first) < r.promptFrom {
			return false
		}
	}
	if first == last {
		return isScriptPasswordPrompt(grid.RowText(last))
	}
	var prompt strings.Builder
	for y := first; y <= last; y++ {
		prompt.WriteString(grid.RowText(y))
		row := grid.Row(y)
		if y != last && row.Used > 0 && row.Cells[row.Used-1].R == ' ' {
			prompt.WriteByte(' ')
		}
	}
	return isScriptPasswordPrompt(prompt.String())
}

var (
	scriptEnglishPassword = regexp.MustCompile(`(?i)^(?:(?:please\s+)?(?:enter|type|input|re-enter|retype|confirm)\s+)?` +
		`(?:(?:your|the|a|new|old|current|test|unix|ssh|root|sudo|private|key)\s+)*(?:password|passphrase)` +
		`(?:\s+for\s+.+|\s+again|\s*\([^()]+\))?$`)
	scriptPossessivePassword = regexp.MustCompile(`(?i)^\S+['’]s\s+(?:password|passphrase)$`)
	scriptChinesePassword    = regexp.MustCompile(`(?i)^(?:(?:请|請)?(?:再次|重新)?(?:输入|輸入|键入|鍵入|确认|確認)\s*)?` +
		`(?:(?:当前|當前|目前|原|旧|舊|新(?:的)?|测试|測試|登录|登入|验证|驗證|用户|使用者|私钥|私鑰|UNIX|SSH)\s*)*` +
		`(?:密\s*[码碼]|口令)(?:\s*[（(][^（）()]+[)）])?$`)
)

func isScriptPasswordPrompt(line string) bool {
	prompt := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line), ":：?？"))
	if strings.HasPrefix(prompt, "[sudo]") || strings.HasPrefix(prompt, "[sudo:") {
		_, suffix, _ := strings.Cut(prompt, "]")
		prompt = strings.TrimSpace(suffix)
	}
	return scriptEnglishPassword.MatchString(prompt) || scriptPossessivePassword.MatchString(prompt) || scriptChinesePassword.MatchString(prompt)
}

func (r *scriptRun) reply(text string, secret bool) bool {
	data := charset.EncodeInput([]byte(text+"\r"), r.target.encoding)
	if !r.send(data) {
		return false
	}
	if secret && text != "" {
		if !slices.Contains(r.secrets, text) {
			r.secrets = append(r.secrets, text)
		}
		text = strings.Repeat("*", utf8.RuneCountInString(text))
	}
	r.grid.Write([]byte(text + "\r\n"))
	r.promptFrom = r.grid.LineNumber(r.grid.Cursor().Y)
	return true
}

// Scrub submitted secrets even if a script echoes them back in several reads.
func (r *scriptRun) writeOutput(data []byte, final bool) {
	if len(r.secrets) == 0 {
		r.grid.Write(data)
		return
	}
	if len(r.outputTail) > 0 {
		data = append(r.outputTail, data...)
		r.outputTail = nil
	}
	start := 0
	for i := 0; i < len(data); {
		length, maskLength := 0, 0
		for _, secret := range r.secrets {
			if data[i] != secret[0] {
				continue
			}
			if len(data)-i < len(secret) && bytes.HasPrefix([]byte(secret), data[i:]) {
				if !final {
					r.grid.Write(data[start:i])
					r.outputTail = bytes.Clone(data[i:])
					return
				}
				length, maskLength = len(data)-i, utf8.RuneCount(data[i:])
				break
			}
			if len(secret) > length && bytes.HasPrefix(data[i:], []byte(secret)) {
				length, maskLength = len(secret), utf8.RuneCountInString(secret)
			}
		}
		if length == 0 {
			i++
			continue
		}
		r.grid.Write(data[start:i])
		r.grid.Write([]byte(strings.Repeat("*", maskLength)))
		i += length
		start = i
	}
	r.grid.Write(data[start:])
}

func (a *workspace) executeScript(ctx context.Context, panel *scriptRunPanel, target scriptRunTarget, script, command, folder string) error {
	run := &panel.run
	channel, err := target.open(ctx, script, command, folder)
	if err == nil {
		closeChannel := context.AfterFunc(ctx, channel.close)
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			run.send = channel.send
			run.grid.SetReply(func(data []byte) { channel.send(data) })
			run.result = a.tr("脚本运行中，请按输出提示输入")
			panel.refresh()
		})
		decode := charset.NewDecoder(target.encoding)
		var decoded []byte
		err = channel.read(func(data []byte) bool {
			done := make(chan struct{})
			if !a.app.Post(func() {
				defer close(done)
				if a.scriptPanel != panel || a.closed {
					return
				}
				decoded = decode.Append(decoded[:0], data)
				run.writeOutput(decoded, false)
				if a.scriptPaneOpen && (a.scriptBatch == nil || a.scriptBatch.selected == a.scriptBatch.activeIndex) {
					panel.refresh()
				}
			}) {
				return false
			}
			select {
			case <-done:
				return true
			case <-ctx.Done():
				return false
			}
		})
		if closeChannel() {
			channel.close()
		}
	}
	return err
}

func (a *workspace) finishScript(panel *scriptRunPanel, err error, stopped, upload bool) {
	a.post(func() { a.completeScript(panel, err, stopped, upload) })
}

func (a *workspace) completeScript(panel *scriptRunPanel, err error, stopped, upload bool) {
	run := &panel.run
	run.summary = scriptCompletion(err, stopped, upload)
	// Never record the command, terminal output or interactive input.
	if !stopped && err != nil {
		zap.L().Error("脚本运行失败", zap.String("stage", run.summary.State), zap.Bool("batch", run.target.batch), zap.Intp("exit_code", run.summary.ExitCode))
	} else {
		zap.L().Debug("脚本运行结束", zap.String("state", run.summary.State), zap.Bool("batch", run.target.batch))
	}
	if run.cancel != nil {
		run.cancel()
	}
	run.cancel, run.send, run.done = nil, nil, true
	run.uploading = false
	if panel.refreshSetup != nil {
		panel.cancelSetup, panel.refreshSetup = nil, nil
		panel.setup.Hidden(true).Children()
	}
	run.target.owner = nil
	run.grid.SetReply(nil)
	run.writeOutput(nil, true)
	run.outputTail, run.secrets = nil, nil
	switch {
	case upload && stopped:
		run.result, run.failed = a.tr("已取消上传，脚本未运行"), false
	case upload:
		if err != nil {
			run.result, run.failed = a.trf("上传失败：%s", a.tr(err.Error())), true
		}
	default:
		run.result, run.failed = a.scriptRunResult(err, stopped)
	}
	if batch := a.scriptBatch; batch != nil && batch.active == panel {
		a.finishBatchHost(batch, panel, stopped)
	} else {
		if panel.receipt != nil {
			panel.receipt.finish(run.summary.receipt(a))
			panel.receipt = nil
		}
		panel.refresh()
	}
}

func (a *workspace) scriptRunResult(err error, stopped bool) (string, bool) {
	if stopped {
		return a.tr("脚本已停止"), false
	}
	if err == nil {
		return a.tr("脚本执行成功"), false
	}
	if code := scriptExitCode(err); code != nil {
		return a.trf("脚本执行失败（退出码 %d）", *code), true
	}
	return a.trf("脚本执行失败：%s", a.tr(err.Error())), true
}

// Closing an AI folder review before launch cancels the pending request.
// Hiding an active script, including an upload conflict, leaves it running.
func (a *workspace) discardScriptSetup() {
	p := a.scriptPanel
	if p == nil || p.run.cancel != nil || p.refreshSetup == nil {
		return
	}
	if p.cancelSetup != nil {
		p.cancelSetup()
	}
	if p.receipt != nil {
		a.completeScript(p, nil, true, true)
	}
}

func (a *workspace) stopScriptRun() {
	if a.scriptBatch != nil {
		a.scriptBatch.cancel()
	}
	if p := a.scriptPanel; p != nil {
		if p.cancelSetup != nil {
			p.cancelSetup()
		}
		if p.run.cancel != nil {
			p.run.cancel()
		}
	}
}

func (a *workspace) setScriptPaneVisible(visible bool) {
	if visible {
		a.closeMonitor()
	}

	a.scriptPaneOpen, a.scriptPaneDrag = visible, false
	a.scriptPane.Hidden(!visible)
	a.aiPane.Hidden(visible || !a.aiPaneOpen)
	if a.scriptPanel != nil {
		if visible {
			a.scriptPanel.refresh()
		} else {
			if a.scriptPanel.receipt != nil {
				a.discardScriptSetup()
			}
			a.scriptPanel.refreshReply()
		}
	}
	if !visible && a.aiPaneContext != nil {
		a.aiPaneContext()
	}
	a.refreshActions()
}

func (a *workspace) scriptPointer(e fego.Event) bool {
	if !a.scriptPaneOpen {
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove, fego.PointerUp, fego.PointerCancel, fego.Scroll:
	default:
		return false
	}
	r := a.scriptPane.Bounds()
	scale := a.contentScale()
	x, y := e.X/scale, e.Y/scale
	if !a.scriptPaneDrag && (x < r.X || x >= r.X+r.W || y < r.Y || y >= r.Y+r.H) {
		return false
	}
	switch e.Kind {
	case fego.PointerDown:
		a.scriptPaneDrag = e.Button == 1
	case fego.PointerUp, fego.PointerCancel:
		a.scriptPaneDrag = false
	}
	a.setTextCursor(false)
	a.view.Event(e)
	return true
}
