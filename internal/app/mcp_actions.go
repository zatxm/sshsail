package app

import (
	"bytes"
	"context"
	"errors"

	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

const maxDraftBytes = 64 << 10

func actionSpecs(cfg mcpPrefs) []any {
	var tools []any
	field := func(kind string) map[string]any { return map[string]any{"type": kind} }
	spec := func(name, description string, props map[string]any, required []string, read bool) {
		if !cfg.allowsTool(name) {
			return
		}
		tools = append(tools, map[string]any{"name": name, "description": description, "annotations": map[string]bool{"readOnlyHint": read}, "inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}})
	}
	if cfg.LocalJobs || cfg.RemoteJobs && len(cfg.Hosts) > 0 {
		spec("terminal_start", "Start a background job in this session and return a job_id. With full access, a supplied command runs directly. Otherwise the user chooses or enters the command.", map[string]any{"session": field("string"), "command": field("string")}, []string{"session"}, false)
		spec("terminal_poll", "Read new output of an approved job by byte offset. Returns state, output, next_offset, skipped_bytes and exit_code.", map[string]any{"job_id": field("string"), "offset": field("integer"), "max_bytes": field("integer")}, []string{"job_id"}, true)
		spec("terminal_stop", "Cancel a previously approved job. Use terminal_poll to check the final state.", map[string]any{"job_id": field("string")}, []string{"job_id"}, false)
	}
	if cfg.WriteText && len(cfg.Hosts) > 0 {
		spec("sftp_write", "Write UTF-8 text in the open SFTP directory. Requires user review unless full access is enabled. Existing files require explicit overwrite.", map[string]any{"session": field("string"), "path": field("string"), "content": field("string"), "overwrite": field("boolean")}, []string{"session", "path", "content"}, false)
	}
	if cfg.Reports && len(cfg.Hosts) > 0 {
		spec("sftp_report", "Save a new UTF-8 report in the shared host login directory under .sshsail-reports. The filename is generated from its content. Returns its path.", map[string]any{"session": field("string"), "content": field("string")}, []string{"session", "content"}, false)
	}
	return tools
}
func argInt(args map[string]any, key string, fallback int64) (int64, bool) {
	value, ok := args[key]
	if !ok {
		return fallback, true
	}
	v, ok := value.(float64)
	return int64(v), ok && v >= 0 && v < 1<<53 && v == math.Trunc(v)
}
func (a *workspace) jobControl(r rpcRequest) (any, int, string) {
	if a.mcp == nil {
		return nil, -32000, "Unavailable"
	}
	a.mcp.pruneJobs()
	args := r.Params.Arguments
	id, _ := args["job_id"].(string)
	j := a.mcp.jobs[id]
	if j == nil {
		return nil, -32602, "Unknown or expired job"
	}
	if !j.shared(a.cfg.MCP) {
		return nil, -32001, "Session not shared"
	}
	if r.Params.Name == "terminal_stop" {
		j.stop()
		j.mu.Lock()
		state := j.state
		j.mu.Unlock()
		return mcpContent(map[string]string{"job_id": id, "state": state})
	}
	offset, ok := argInt(args, "offset", 0)
	limit, valid := argInt(args, "max_bytes", 16384)
	if !ok || !valid || limit > 65536 {
		return nil, -32602, "Invalid output range"
	}
	v, e := j.poll(offset, int(limit))
	if e != nil {
		return nil, -32602, e.Error()
	}
	return mcpContent(v)
}

func reviewable(s string, maxBytes int, multiline bool) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		if multiline && (r == '\n' || r == '\t') {
			return false
		}
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}
func draftPath(dir, input string) (string, error) {
	if !path.IsAbs(dir) || !reviewable(dir, 4096, false) || !reviewable(input, 4096, false) || strings.Contains(input, "\\") {
		return "", errors.New("请选择当前SFTP目录中的文件")
	}
	if path.IsAbs(input) {
		if path.Dir(input) != dir || path.Clean(input) != input {
			return "", errors.New("请选择当前SFTP目录中的文件")
		}
		input = path.Base(input)
	}
	if strings.TrimSpace(input) == "" || strings.Contains(input, "/") || input == "." || input == ".." {
		return "", errors.New("请输入文件名")
	}
	return path.Join(dir, input), nil
}

type actionResult struct {
	value  any
	code   int
	msg    string
	write  <-chan sftpclient.Result
	closed <-chan struct{}
}

func (a *workspace) reviewMCP(ctx context.Context, m *mcpService, r rpcRequest) (any, int, string) {
	result := make(chan actionResult, 1)
	var panel *ui.Element // UI thread only.
	respond := func(v actionResult) {
		select {
		case result <- v:
		default:
		}
	}
	alive := func() bool {
		return !a.closed && !a.isLocked() && a.mcp == m && ctx.Err() == nil && a.cfg.MCP.allowsTool(r.Params.Name)
	}
	if !a.app.Post(func() {
		if !a.cfg.MCP.allowsTool(r.Params.Name) {
			respond(actionResult{code: -32001, msg: "Read-only access"})
			return
		}
		if !alive() || a.currentDialog() != nil || a.fileDialogOpen {
			respond(actionResult{code: -32000, msg: "Workspace unavailable or busy"})
			return
		}
		args := r.Params.Arguments
		id, _ := args["session"].(string)
		t := a.actionTab(id)
		if t == nil {
			respond(actionResult{code: -32001, msg: "Session unavailable or not shared"})
			return
		}
		dismiss := func() { respond(actionResult{code: -32001, msg: "Permission denied"}) }
		if r.Params.Name == "terminal_start" {
			suggested, ok := args["command"].(string)
			if args["command"] != nil && !ok || !reviewable(suggested, 8192, true) {
				respond(actionResult{code: -32602, msg: "Invalid command suggestion"})
				return
			}
			target, ok := a.jobTarget(t)
			if !ok {
				respond(actionResult{code: -32001, msg: "Background tasks disabled for this session"})
				return
			}
			start := func(command string) error {
				current, ok := a.jobTarget(a.actionTab(id))
				if !alive() || !ok || current.host != target.host || current.dir != target.dir || a.actionTab(id) != t {
					return errors.New("会话或工作目录已变更")
				}
				j, e := m.startJob(t.term.ctx, current, command)
				if e != nil {
					return e
				}
				t.term.latestJobID = j.id
				respond(actionResult{value: map[string]string{"job_id": j.id, "command": command}})
				a.refreshActions()
				return nil
			}
			if a.cfg.MCP.needsAccessPrompt(r.Params.Name) || strings.TrimSpace(suggested) == "" {
				panel = a.reviewJob(target, suggested, start, dismiss)
			} else if err := start(suggested); err != nil {
				respond(actionResult{code: -32000, msg: err.Error()})
			}
			return
		}
		if r.Params.Name == "sftp_report" {
			body, ok := args["content"].(string)
			b := a.sharedBrowser()
			if !a.cfg.MCP.Reports || b == nil || b.owner != t || b.scp || b.loading {
				respond(actionResult{code: -32001, msg: "Reports disabled or shared SFTP panel unavailable"})
				return
			}
			if len(args) != 2 || !ok || body == "" || !reviewable(body, maxDraftBytes, true) {
				respond(actionResult{code: -32602, msg: "Invalid report"})
				return
			}
			if b.reviewedWrite != nil || !b.worker.StoreReport(body) {
				respond(actionResult{code: -32000, msg: "File operation busy"})
				return
			}
			b.reviewedWrite = make(chan sftpclient.Result, 1)
			respond(actionResult{write: b.reviewedWrite, closed: b.ctx.Done()})
			return
		}
		file, nameOK := args["path"].(string)
		body, textOK := args["content"].(string)
		replace, flagOK := args["overwrite"].(bool)
		if !nameOK || !textOK || !reviewable(body, maxDraftBytes, true) || args["overwrite"] != nil && !flagOK {
			respond(actionResult{code: -32602, msg: "Invalid text draft (up to 64 KiB of UTF-8 text)"})
			return
		}
		b := a.sharedBrowser()
		if !a.cfg.MCP.WriteText || b == nil || b.owner != t || b.scp || b.loading {
			respond(actionResult{code: -32001, msg: "Open the shared session's SFTP directory first"})
			return
		}
		dest, e := draftPath(b.dir, file)
		if e != nil {
			respond(actionResult{code: -32602, msg: "Choose a file in the visible directory"})
			return
		}
		dir := b.dir
		saved := func(name string, written <-chan sftpclient.Result) {
			respond(actionResult{value: map[string]string{"path": name}, write: written, closed: b.ctx.Done()})
		}
		if !a.cfg.MCP.needsAccessPrompt(r.Params.Name) {
			if err := b.storeDraft(dest, body, replace); err != nil {
				respond(actionResult{code: -32000, msg: err.Error()})
				return
			}
			saved(dest, b.reviewedWrite)
			return
		}
		panel = a.draftDialog(b, dir, path.Base(dest), body, replace, false, func() bool {
			return alive() && a.cfg.MCP.WriteText && a.sharedBrowser() == b && a.actionTab(id) == t
		}, saved, dismiss)
	}) {
		return nil, -32000, "Unavailable"
	}
	defer func() {
		a.post(func() {
			if panel != nil && a.currentDialog() == panel {
				a.doc.CloseDialog()
			}
		})
	}()
	select {
	case v := <-result:
		if v.code != 0 {
			return nil, v.code, v.msg
		}
		if v.write != nil {
			select {
			case saved := <-v.write:
				if saved.Err != nil {
					return nil, -32000, saved.Err.Error()
				}
				v.value = map[string]string{"path": saved.Path}
			case <-v.closed:
				return nil, -32000, "SFTP session closed"
			case <-ctx.Done():
				return nil, -32000, "Write result unavailable; check the destination before retrying"
			}
		}
		return mcpContent(v.value)
	case <-ctx.Done():
		return nil, -32000, "Request expired"
	}
}
func (a *workspace) reviewJob(target jobTarget, suggestion string, start func(string) error, dismiss func()) *ui.Element {
	names := []string{a.tr("手动输入命令")}
	commands := []string{""}
	selected := 0
	for _, s := range a.cfg.Snippets {
		if s.ShellScript || s.Command == "" || !reviewable(s.Command, 8192, true) || strings.Contains(s.Command, "{{") {
			continue
		}
		names = append(names, s.Name)
		commands = append(commands, s.Command)
		if s.Command == suggestion {
			selected = len(commands) - 1
		}
	}
	dir := target.dir
	if dir == "" {
		dir = a.tr("远程登录目录")
	}
	body := ui.Column(ui.Text(target.host), ui.Text(dir).Muted()).Gap(8).Fill()
	if suggestion != "" && selected == 0 {
		body.Append(ui.Text(a.tr("客户端建议命令")).Muted(), ui.ScrollView(ui.Text(suggestion).FillWidth()).Height(48))
	}
	edit := ui.TextArea(commands[selected]).FloatingLabel(a.tr("实际运行的命令")).FillWidth().Grow(1)
	choose := ui.Select(names, selected).FloatingLabel(a.tr("指令集")).OnSelect(func(i int) {
		if i >= 0 && i < len(commands) {
			edit.SetText(commands[i])
		}
	})
	msg := ui.Text(a.tr("启动后，客户端可读取此任务的输出并取消任务。")).Muted()
	body.Append(choose, edit, msg)
	panel := ui.Dialog(a.tr("请求启动后台任务"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("启动并共享输出"), func() {
		line := edit.Text()
		if strings.TrimSpace(line) == "" || !reviewable(line, 8192, true) {
			msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr("请输入有效的命令"))
			return
		}
		if e := start(line); e != nil {
			msg.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(e.Error()))
			return
		}
		a.doc.CloseDialog()
	})).Width(640).Height(420)
	a.showDialog(panel, dismiss)
	return panel
}
func (b *browser) storeDraft(dest, body string, overwrite bool) error {
	if b.ctx.Err() != nil || b.loading || b.scp {
		return errors.New("会话或工作目录已变更")
	}
	if b.reviewedWrite != nil {
		return errors.New("正在保存…")
	}
	if !overwrite && slices.ContainsFunc(b.entries, func(entry sftpclient.Entry) bool { return entry.Name == path.Base(dest) }) {
		return errors.New("文件已存在")
	}
	if !b.worker.StoreReviewedText(dest, body, overwrite) {
		return errors.New("操作队列已满")
	}
	b.reviewedWrite = make(chan sftpclient.Result, 1)
	return nil
}

func (a *workspace) draftDialog(b *browser, dir, file, body string, overwrite, choose bool, allowed func() bool, saved func(string, <-chan sftpclient.Result), dismiss func()) *ui.Element {
	name := ui.TextInput(file).FloatingLabel(a.tr("文件名")).FillWidth().Disabled(!choose)
	editor := ui.TextArea(body).FloatingLabel(a.tr("即将写入的内容")).FillWidth().Grow(1)
	replace := ui.Switch(a.tr("替换已有文件"), false).Disabled(!overwrite)
	info := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	panel := ui.Dialog(a.tr("保存远程文本文件"), ui.Column(ui.Text(jobHostLabel(b.profile)), ui.Text(dir).Muted(), name, editor, replace, info).Fill().Gap(8),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), func() {
			if !allowed() || b.dir != dir || b.ctx.Err() != nil || b.loading || b.scp {
				info.SetText(a.tr("会话或工作目录已变更"))
				return
			}
			dest, e := draftPath(dir, name.Text())
			if e != nil {
				info.SetText(a.tr(e.Error()))
				return
			}
			if !reviewable(editor.Text(), maxDraftBytes, true) {
				info.SetText(a.tr("请输入64KiB以内的纯文本"))
				return
			}
			if err := b.storeDraft(dest, editor.Text(), overwrite && replace.Checked()); err != nil {
				info.SetText(a.tr(err.Error()))
				return
			}
			saved(dest, b.reviewedWrite)
			a.doc.CloseDialog()
		})).Width(710).Height(510)
	a.showDialog(panel, dismiss)
	return panel
}

func (a *workspace) saveAssistantDraft(t *tab, content string) {
	if a.isLocked() || t != a.aiTarget || t == nil || t.term == nil || t.term.ended || t.profile == nil || t.profile.Protocol != "SSH" {
		return
	}
	if len(content) > maxDraftBytes {
		a.noticeError("请输入64KiB以内的纯文本")
		return
	}
	a.openFilesFor(*t.profile, t)
	b := a.fileView
	if b == nil || b.owner != t {
		return
	}
	open := func() {
		valid := func() bool { return !a.isLocked() && a.aiTarget == t && a.fileView == b && !t.term.ended }
		if !valid() || a.currentDialog() != nil {
			return
		}
		if b.scp {
			a.noticeError("此操作需要SFTP连接")
			return
		}
		a.draftDialog(b, b.dir, "", content, true, true, valid, func(dest string, done <-chan sftpclient.Result) {
			go func() {
				select {
				case r := <-done:
					a.post(func() {
						if !a.isLocked() {
							if r.Err != nil {
								a.noticeError(r.Err.Error())
							} else {
								a.noticeSuccess(a.tr("已保存") + " · " + dest)
							}
						}
					})
				case <-b.ctx.Done():
				}
			}()
		}, nil)
	}
	if b.loading {
		b.afterDraftList = open
	} else if b.dir != "" {
		open()
	}
}

func (a *workspace) showJob(j *terminalJob) {
	status := ui.Text("").Muted()
	output := ui.Text("").FillWidth()
	var shown int64 = -1
	stop := ui.Button(a.tr("取消后台任务"), j.stop)
	var timer *time.Timer
	var dialog *ui.Element
	var refresh func()
	refresh = func() {
		if a.currentDialog() != dialog || a.isLocked() {
			return
		}
		j.mu.Lock()
		end := j.offset + int64(len(j.data))
		changed := end != shown
		var text string
		if changed {
			n := min(len(j.data), 65536)
			text = string(bytes.ToValidUTF8(j.chunk(len(j.data)-n, n), []byte("�")))
			shown = end
		}
		state := j.state
		detail := j.diagnostic
		if j.exit != nil {
			detail = a.trf("退出码%d", *j.exit)
		}
		j.mu.Unlock()
		if changed {
			output.SetText(text)
		}
		status.TextColor(a.cfg.taskColor(state == "completed", state == "failed" || state == "disconnected")).SetText(strings.TrimSpace(a.tr(jobStateText[state]) + "  " + detail))
		stop.Disabled(state != "running")
		if state == "running" || state == "stopping" {
			timer = time.AfterFunc(350*time.Millisecond, func() { a.post(refresh) })
		}
	}
	dialog = ui.Dialog(a.tr("后台任务"), ui.Column(ui.Text(j.command).Clip().Tooltip(j.command), status, ui.ScrollView(output).Fill()).Fill().Gap(8), stop, ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(730).Height(470)
	a.showDialog(dialog, func() {
		if timer != nil {
			timer.Stop()
		}
	})
	refresh()
}

var jobStateText = map[string]string{"running": "运行中", "stopping": "正在取消", "cancelled": "已取消", "completed": "已完成", "failed": "失败", "disconnected": "连接已断开"}
