package app

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

type snippet struct {
	Name, Group  string
	Command      string `json:",omitempty"`
	Run, Lines   bool
	ShellScript  bool   `json:",omitempty"`
	ScriptFile   string `json:",omitempty"`
	SelectFolder bool   `json:",omitempty"`
	LocalFolder  string `json:",omitempty"`
}

func (a *workspace) snippetRows(rows []controlRow) []controlRow {
	start := len(rows)
	query := a.controlTerms(snippetSection)
	matches := make(map[string][]int)
	for i, c := range a.cfg.Snippets {
		if len(query) != 0 {
			text := strings.ToLower(c.Name + " " + c.Group + " " + c.Command)
			if slices.ContainsFunc(query, func(word string) bool { return !strings.Contains(text, word) }) {
				continue
			}
		}
		matches[c.Group] = append(matches[c.Group], i)
	}
	add := func(i int) {
		c := a.cfg.Snippets[i]
		rows = append(rows, controlRow{kind: snippetRow, text: c.Name, index: i, grouped: c.Group != ""})
	}
	for _, i := range matches[""] {
		add(i)
	}
	for _, group := range a.cfg.SnippetGroups {
		members := matches[group]
		if len(query) > 0 && len(members) == 0 {
			continue
		}
		rows = append(rows, controlRow{kind: groupRow, section: snippetSection, text: group, canToggle: len(query) == 0 && len(members) > 0, emptyGroup: len(members) == 0})
		if len(query) == 0 && a.collapsedSnippets[group] {
			continue
		}
		for _, i := range members {
			add(i)
		}
	}
	if len(rows) == start {
		rows = append(rows, controlRow{kind: controlNote, text: a.tr("暂无匹配的指令集")})
	}
	return rows
}

func (a *workspace) buildSnippetRow(row controlRow) *ui.Element {
	c := a.cfg.Snippets[row.index]
	preview, _, _ := strings.Cut(c.Command, "\n")
	if c.ShellScript {
		preview = a.tr("Shell脚本") + " · " + preview
	}
	more := a.controlMenu(a.trf("%s的更多操作", c.Name), func() []ui.MenuItem {
		var run func()
		if c.ShellScript {
			run = func() { a.pickScriptBatch(c) }
		} else if a.page == "" && a.active != nil && a.active.term.canSendSnippet() {
			t := a.active.term
			run = func() {
				if i := slices.Index(a.cfg.Snippets, c); i >= 0 && t.active() {
					a.showSnippetPicker(t, i, nil)
				}
			}
		}
		return []ui.MenuItem{
			{Label: a.tr("运行"), Disabled: run == nil, Action: run},
			{Label: a.tr("修改"), Action: func() { a.snippetForm(row.index, c) }},
			{Label: a.tr("删除"), Action: func() { a.confirmDeleteSnippet(c, nil) }},
		}
	})
	return controlItem(c.Name, c.Name, row.grouped, []*ui.Element{ui.Text(preview).FontSize(11).Muted().Clip().Tooltip(preview)}, more)
}

func (a *workspace) confirmDeleteSnippet(c snippet, review *assistantReview) {
	folder := c.Group
	if folder == "" {
		folder = a.tr("根目录")
	}
	a.confirmSnippetRemoval(a.trf("目录「%s」中的指令集「%s」", folder, c.Name), "已删除指令集", review, func(s *Settings) error {
		i := slices.Index(s.Snippets, c)
		if i < 0 {
			return errors.New("指令集已变更，请重新选择")
		}
		s.Snippets = slices.Delete(s.Snippets, i, i+1)
		return nil
	})
}

func (a *workspace) confirmSnippetRemoval(target, success string, review *assistantReview, change func(*Settings) error) {
	status := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	var confirm *ui.Element
	remove := func() {
		if !review.active() {
			review.take().finish("对话已变更，未执行删除", true)
			a.doc.CloseDialog()
			return
		}
		s, err := updateSettings(change)
		if err != nil {
			status.SetText(a.tr(err.Error())).Hidden(false)
			if review != nil {
				confirm.Disabled(true)
				review.take().finish("删除失败，请检查本地指令集", true)
			}
			return
		}
		a.cfg = s
		review.take().finish(success, false)
		a.doc.CloseDialog()
		a.refreshControlRows()
	}
	confirm = a.deleteButton(remove)
	a.showDialog(a.deleteDialog(target, status, confirm).Width(420), func() {
		review.take().finish("已取消删除", true)
	})
}

func (a *workspace) snippetForm(idx int, old snippet) {
	title := a.tr("新增指令集")
	if idx >= 0 {
		title = a.tr("编辑指令集")
	}
	name := ui.TextInput(old.Name).FloatingLabel(a.tr("名称")).FillWidth()
	groups, selected := a.snippetGroupPicker(a.tr("目录"), a.cfg.SnippetGroups, old.Group)
	kindIndex := 0
	if old.ShellScript {
		kindIndex = 1
	}
	kind := ui.Select(a.trOptions([]string{"命令", "Shell脚本"}), kindIndex).FloatingLabel(a.tr("指令类型")).FillWidth()
	command := ui.TextArea(old.Command).FillWidth()
	msg := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger)
	importLabel := a.tr("导入Shell脚本")
	importScript := iconButton("import", importLabel, nil)
	importScript.OnClick(func() {
		a.filePicker(importLabel, a.tr("导入"), "", false, func(path string) {
			dialog, previous := a.currentDialog(), command.Text()
			importScript.Busy(true).Disabled(true)
			go func() {
				script, err := readShellSnippet(path)
				a.post(func() {
					if a.currentDialog() != dialog {
						return
					}
					importScript.Busy(false).Disabled(false)
					if a.isLocked() || kind.Selected() != 1 || command.Text() != previous {
						return
					}
					if err != nil {
						msg.SetText(a.tr(err.Error()))
						return
					}
					command.SetText(script)
					if strings.TrimSpace(name.Text()) == "" {
						base := filepath.Base(path)
						name.SetText(strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base))))
					}
					msg.SetText("")
				})
			}()
		}, zenity.FileFilter{Name: a.tr("Shell脚本") + " (*.sh)", Patterns: []string{"*.sh"}, CaseFold: true})
	})
	run := ui.Switch(a.tr("立即执行"), idx < 0 || old.Run)
	lines := ui.Switch(a.tr("逐行发送"), old.Lines)
	folder := ui.Switch(a.tr("上传文件"), old.SelectFolder).Tooltip(a.tr("脚本通过 $1 读取文件夹路径"))
	localFolder := old.LocalFolder
	folderPath := ui.Text("").Muted().FontSize(12).Clip().SelectableText().FillWidth()
	clearFolder := iconButton("close", a.tr("清除预选文件夹"), nil).Size(28, 28)
	chooseFolder := iconButton("folder", a.tr("选择本地文件夹"), nil)
	showFolder := func() {
		enabled := folder.Checked()
		chooseFolder.Hidden(!enabled)
		showPath := enabled && localFolder != ""
		folderPath.SetText(localFolder).Tooltip(localFolder).Hidden(!showPath)
		clearFolder.Hidden(!showPath)
	}
	folder.OnToggle(func(bool) { showFolder() })
	clearFolder.OnClick(func() {
		localFolder = ""
		showFolder()
	})
	chooseFolder.OnClick(func() {
		a.chooseScriptFolder(localFolder, func(path string) {
			if kind.Selected() == 1 && folder.Checked() {
				localFolder = path
				showFolder()
			}
		})
	})
	showFolder()
	folderOptions := ui.Column(ui.Row(folder, chooseFolder, clearFolder).Gap(8).AlignItems(ui.Center).FillWidth(), folderPath).Gap(4).FillWidth()
	sendOptions := ui.Row(run, lines).Gap(20)
	setKind := func(i int) {
		if i == 1 {
			command.FloatingLabel(a.tr("Shell脚本")).Placeholder("#!/bin/sh")
		} else {
			command.FloatingLabel(a.tr("命令")).Placeholder("echo {{name:world}}")
		}
		sendOptions.Hidden(i == 1)
		folderOptions.Hidden(i != 1)
		importScript.Hidden(i != 1)
	}
	kind.OnSelect(setKind)
	setKind(kindIndex)
	save := func() {
		group, err := selected()
		if err != nil {
			msg.SetText(err.Error())
			return
		}
		script := kind.Selected() == 1
		c := snippet{Name: strings.TrimSpace(name.Text()), Group: group, Command: sanitizeSnippetText(command.Text(), script), Run: script || run.Checked(), Lines: !script && lines.Checked(), ShellScript: script}
		c.SelectFolder = script && folder.Checked()
		if script {
			c.LocalFolder = localFolder
		}
		if c.Name == "" || strings.TrimSpace(c.Command) == "" {
			if script {
				msg.SetText(a.tr("请输入名称和脚本"))
			} else {
				msg.SetText(a.tr("请输入名称和命令"))
			}
			return
		}
		s := a.cfg
		for i, v := range s.Snippets {
			if i != idx && v.Group == group && v.Name == c.Name {
				msg.SetText(a.tr("目录内已存在同名命令"))
				return
			}
		}
		s.Snippets = slices.Clone(s.Snippets)
		if idx < 0 {
			s.Snippets = append(s.Snippets, c)
		} else if idx < len(s.Snippets) && s.Snippets[idx] == old {
			s.Snippets[idx] = c
		} else {
			return
		}
		if group != "" && !slices.Contains(s.SnippetGroups, group) {
			s.SnippetGroups = append(slices.Clip(s.SnippetGroups), group)
		}
		a.savePanelChange(s, msg)
	}
	body := ui.Column(name, groups, ui.Row(kind.Grow(1), importScript).Gap(6).FillWidth(), command, sendOptions, folderOptions, msg).Gap(10)
	a.showDialog(ui.Dialog(title, body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(540), nil)
}

func (a *workspace) pickSnippet(t *terminalTab) {
	a.showSnippetPicker(t, -1, nil)
}

func (a *workspace) showSnippetPicker(t *terminalTab, initial int, review *assistantReview) {
	if !t.canSendSnippet() {
		return
	}
	snippets := a.cfg.Snippets
	names := make([]string, len(snippets))
	for i, s := range snippets {
		names[i] = s.Name
		if s.Group != "" {
			names[i] = s.Group + " / " + s.Name
		}
	}
	picker := ui.Select(names, initial).Disabled(review != nil).FloatingLabel(a.tr("指令集")).FillWidth()
	input := ui.TextArea("").FloatingLabel(a.tr("命令")).FillWidth()
	run := ui.Switch(a.tr("立即执行"), true)
	lines := ui.Switch(a.tr("逐行发送"), false)
	sendOptions := ui.Row(run, lines).Gap(20)
	action := ui.PrimaryButton(a.tr("发送"), nil)
	batch := ui.Button(a.tr("批量运行"), nil).Hidden(true)
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	script := false
	target := ui.Select(a.trOptions([]string{"当前会话", "所有终端会话", "指定会话"}), 0).FloatingLabel(a.tr("发送到")).FillWidth()
	chosen := make(map[*terminalTab]*ui.Element)
	choices := ui.Column()
	for _, tab := range a.tabs {
		if term := tab.term; term.canSendSnippet() {
			check := ui.Checkbox(tab.displayTitle(), false)
			chosen[term] = check
			choices.Append(check)
		}
	}
	list := ui.ScrollView(choices).Height(90).FillWidth().Hidden(true)
	target.OnSelect(func(i int) { list.Hidden(script || i != 2) })
	selectSnippet := func(i int) {
		if i < 0 || i >= len(snippets) {
			return
		}
		s := snippets[i]
		script = s.ShellScript
		label, button := "命令", "发送"
		if script {
			label, button = "Shell脚本", "运行脚本"
		}
		input.FloatingLabel(a.tr(label))
		input.SetText(s.Command)
		run.SetChecked(s.Run)
		lines.SetChecked(s.Lines)
		sendOptions.Hidden(script)
		target.Hidden(script || review != nil)
		list.Hidden(script || target.Selected() != 2)
		action.SetText(a.tr(button))
		batch.Hidden(!script || review != nil)
		msg.SetText("")
	}
	picker.OnSelect(selectSnippet)
	selectSnippet(initial)
	body := ui.Column(picker, input, target, list, sendOptions, msg)
	if review != nil {
		body.Append(ui.WrappedText(a.tr("发送到") + " · " + a.chatTargetName(t.tab)).Muted().FillWidth())
	}
	send := func() {
		if !review.readyToRun() {
			a.doc.CloseDialog()
			return
		}
		command := sanitizeSnippetText(input.Text(), script)
		if strings.TrimSpace(command) == "" {
			if script {
				msg.SetText(a.tr("请输入脚本"))
			} else {
				msg.SetText(a.tr("请输入命令"))
			}
			return
		}
		if script {
			if !t.active() || t.tab.term != t {
				msg.SetText(a.tr("请在当前会话重新打开指令集"))
				return
			}
			if t.ctx.Err() != nil || !t.canSendSnippet() {
				msg.SetText(a.tr("目标终端正忙或已断开"))
				return
			}
			if a.scriptPanel != nil && a.scriptPanel.run.cancel != nil {
				msg.SetText(a.tr("请先结束正在运行的脚本"))
				return
			}
			current, ok := t.scriptTarget()
			if !ok {
				msg.SetText(a.tr("脚本支持本地终端、SSH、Mosh和ADB会话"))
				return
			}
			if len(command) > maxShellSnippetBytes {
				msg.SetText(a.tr("脚本过长，无法在终端直接运行"))
				return
			}
			selected := snippets[picker.Selected()]
			line := shellSnippetCommand(command)
			if selected.SelectFolder && current.profile != nil {
				line = shellSnippetFolderCommand(command)
			}
			if len(line) > maxShellSnippetBytes {
				msg.SetText(a.tr("脚本过长，无法在终端直接运行"))
				return
			}
			if selected.SelectFolder && current.profile != nil && !current.profile.supportsFiles() {
				msg.SetText(a.tr("此会话不支持上传脚本文件夹"))
				return
			}
			job := review.take()
			a.doc.CloseDialog()
			selected.Command = command
			a.startScriptPanel(selected, line, current, job)
			return
		}
		var targets []*terminalTab
		for _, tab := range a.tabs {
			term := tab.term
			if !term.canSendSnippet() {
				continue
			}
			check := chosen[term]
			if review != nil && term != t {
				continue
			}
			if target.Selected() == 0 && term == t || target.Selected() == 1 || target.Selected() == 2 && check != nil && check.Checked() {
				targets = append(targets, term)
			}
		}
		if len(targets) == 0 {
			msg.SetText(a.tr("请选择空闲的终端"))
			return
		}
		runNow, byLine := run.Checked(), lines.Checked()
		submit := func(value string, job *operationReceipt) {
			for _, dest := range targets {
				if dest.ctx.Err() != nil || !dest.canSendSnippet() {
					job.finish("目标终端正忙或已断开", true)
					a.noticeError("目标终端正忙或已断开")
					continue
				}
				dest.submitSnippet(value, runNow, byLine, job)
			}
		}
		defs := parseSnippetVariables(command)
		if len(defs) == 0 {
			job := review.take()
			a.doc.CloseDialog()
			submit(command, job)
			return
		}
		fields := ui.Column().FillWidth()
		entries := make(map[string]*ui.Element)
		for _, d := range defs {
			e := ui.TextInput(d.DefaultValue).FloatingLabel(d.Name).FillWidth()
			entries[d.Name] = e
			fields.Append(e)
		}
		problem := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
		confirm := func() {
			values := make(map[string]string, len(entries))
			for name, e := range entries {
				values[name] = e.Text()
			}
			value, ok := applySnippetVariables(command, values)
			if !ok {
				problem.SetText(a.tr("请填写命令变量"))
				return
			}
			if !review.readyToRun() {
				a.doc.CloseDialog()
				a.doc.CloseDialog()
				return
			}
			job := review.take()
			a.doc.CloseDialog()
			a.doc.CloseDialog()
			submit(sanitizeSnippetCommand(value), job)
		}
		a.showDialog(ui.Dialog(a.tr("命令变量"), ui.Column(ui.ScrollView(fields).Height(220), problem), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("发送"), confirm)).Width(480), nil)
	}
	action.OnClick(send)
	batch.OnClick(func() {
		i := picker.Selected()
		if !script || i < 0 || i >= len(snippets) {
			return
		}
		s := snippets[i]
		s.Command = sanitizeSnippetText(input.Text(), true)
		if strings.TrimSpace(s.Command) == "" {
			msg.SetText(a.tr("请输入脚本"))
			return
		}
		a.doc.CloseDialog()
		a.pickScriptBatch(s)
	})
	a.showDialog(ui.Dialog(a.tr("指令集"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), batch, action).Width(540), review.dismissRun)
}

// Linux limits one exec argument, including its terminator, to 128 KiB on 4 KiB pages.
const maxShellSnippetBytes = 128<<10 - 1

func readShellSnippet(path string) (string, error) {
	if !strings.EqualFold(filepath.Ext(path), ".sh") {
		return "", errors.New("请选择.sh文件")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("请选择普通文件")
	}
	if info.Size() > maxShellSnippetBytes {
		return "", errors.New("脚本过长，无法在终端直接运行")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxShellSnippetBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxShellSnippetBytes {
		return "", errors.New("脚本过长，无法在终端直接运行")
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", errors.New("请选择UTF-8编码的Shell脚本")
	}
	script := sanitizeSnippetText(string(raw), true)
	if strings.TrimSpace(script) == "" {
		return "", errors.New("脚本文件为空")
	}
	if len(shellSnippetCommand(script)) > maxShellSnippetBytes {
		return "", errors.New("脚本过长，无法在终端直接运行")
	}
	return script, nil
}

var shellSnippetEscapes = strings.NewReplacer("\\", "\\0134", "'", "\\0047", "\n", "\\n", "\t", "\\t")

const shellSnippetStart = `sh -c 'stty -echo 2>/dev/null || :; script=$(printf "%b." "$1"); `

// Quote the script as a single argument to the remote shell. The sentinel
// retains trailing newlines through command substitution.
func shellSnippetCommand(script string) string {
	return shellSnippetStart + `exec sh -c "${script%.}"' sh '` + shellSnippetEscapes.Replace(script) + "'"
}

func shellSnippetFolderCommand(script string) string {
	return shellSnippetStart + `shift; exec sh -c "${script%.}" sh "$@"' sh '` + shellSnippetEscapes.Replace(script) + "'"
}

func (t *terminalTab) sendSnippet(command string, run, byLine bool) {
	t.submitSnippet(command, run, byLine, nil)
}

func (t *terminalTab) submitSnippet(command string, run, byLine bool, job *operationReceipt) {
	finish := func(ok bool) {
		if job == nil {
			return
		}
		if !ok {
			job.finish("命令未完整发送，请检查终端", true)
		} else if run {
			job.finish("命令已发送，执行结果请查看终端", false)
		} else {
			job.finish("命令已发送，未追加回车", false)
		}
		job = nil
	}
	if t.cancelLines != nil {
		t.cancelLines()
		t.cancelLines = nil
	}
	if !byLine || !strings.Contains(command, "\n") {
		data := term.EncodePaste(command, strings.Contains(command, "\n") && t.screen.Modes().BracketedPaste)
		if run {
			data = append(data, '\r')
		}
		finish(t.send(data))
		return
	}
	lines := strings.Split(strings.TrimSuffix(command, "\n"), "\n")
	var next func()
	next = func() {
		t.cancelLines = nil
		if t.ctx.Err() != nil || t.ended || t.link == nil {
			finish(false)
			return
		}
		data := []byte(lines[0])
		lines = lines[1:]
		if len(lines) > 0 || run {
			data = append(data, '\r')
		}
		if len(data) > 0 && !t.send(data) {
			finish(false)
			return
		}
		if len(lines) > 0 {
			cancel := t.a.w.After(100*time.Millisecond, next)
			t.cancelLines = func() { cancel(); finish(false) }
		} else {
			finish(true)
		}
	}
	next()
}

// sanitizeSnippetCommand makes what was typed safe to send: CRLF and lone CR
// become the newline the editor shows, and a control character is dropped
// because sending it would be a key the user never meant. It keeps the
// surrounding space: "cd " or "ssh " is sent to be finished by hand, and a
// leading space keeps a command out of the shell's history.
func sanitizeSnippetCommand(value string) string {
	return sanitizeSnippetText(value, false)
}

func sanitizeSnippetText(value string, script bool) string {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	if script {
		value = strings.TrimPrefix(value, "\uFEFF")
	}
	return strings.Map(func(character rune) rune {
		if character < 0x20 && character != '\n' && !(script && character == '\t') || character == 0x7f {
			return -1
		}
		return character
	}, value)
}
