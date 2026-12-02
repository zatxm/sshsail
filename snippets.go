package main

import (
	"slices"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

type snippet struct {
	Name, Group, Command string
	Run, Lines           bool
}

func (a *workspace) snippetRows(rows []controlRow) []controlRow {
	start := len(rows)
	query := a.controlTerms(snippetSection)
	matches := make(map[string][]int)
	for i, c := range a.cfg.Snippets {
		text := strings.ToLower(c.Name + " " + c.Group + " " + c.Command)
		if !slices.ContainsFunc(query, func(word string) bool { return !strings.Contains(text, word) }) {
			matches[c.Group] = append(matches[c.Group], i)
		}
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
		rows = append(rows, controlRow{kind: controlNote, text: a.tr("暂无匹配的快捷命令")})
	}
	return rows
}

func (a *workspace) buildSnippetRow(row controlRow) *ui.Element {
	c := a.cfg.Snippets[row.index]
	edit := func() { a.snippetForm(row.index, c) }
	preview, _, _ := strings.Cut(c.Command, "\n")
	editButton := iconButton("edit", a.tr("编辑快捷命令"), edit).Tooltip("").Size(26, 28)
	remove := iconButton("trash", a.tr("删除快捷命令"), func() {
		msg := ui.Text("").Hidden(true)
		a.showDialog(a.deleteDialog(a.trf("快捷命令「%s」", c.Name), msg, a.deleteButton(func() {
			s := a.cfg
			i := slices.Index(s.Snippets, c)
			if i < 0 {
				return
			}
			s.Snippets = slices.Delete(slices.Clone(s.Snippets), i, i+1)
			msg.Hidden(false)
			a.savePanelChange(s, msg)
		})), nil)
	}).Size(26, 28)
	return controlItem(c.Name, c.Name, row.grouped, []*ui.Element{ui.Text(preview).FontSize(11).Muted().Clip().Tooltip(preview)}, []*ui.Element{editButton, remove}).OnClick(edit)
}

func (a *workspace) snippetForm(idx int, old snippet) {
	title := a.tr("新增快捷命令")
	if idx >= 0 {
		title = a.tr("编辑快捷命令")
	}
	name := ui.TextInput(old.Name).FloatingLabel(a.tr("名称")).FillWidth()
	groups, selected := a.snippetGroupPicker(a.tr("分组"), a.cfg.SnippetGroups, old.Group)
	command := ui.TextArea(old.Command).FloatingLabel(a.tr("命令")).Placeholder("echo {{name:world}}").FillWidth()
	run := ui.Switch(a.tr("立即执行"), idx < 0 || old.Run)
	lines := ui.Switch(a.tr("逐行发送"), old.Lines)
	msg := ui.Text("").Muted()
	save := func() {
		group, err := selected()
		if err != nil {
			msg.SetText(err.Error())
			return
		}
		c := snippet{Name: strings.TrimSpace(name.Text()), Group: group, Command: sanitizeSnippetCommand(command.Text()), Run: run.Checked(), Lines: lines.Checked()}
		if c.Name == "" || strings.TrimSpace(c.Command) == "" {
			msg.SetText(a.tr("请输入名称和命令"))
			return
		}
		s := a.cfg
		for i, v := range s.Snippets {
			if i != idx && v.Group == group && v.Name == c.Name {
				msg.SetText(a.tr("分组内已存在同名命令"))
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
	body := ui.Column(name, groups, command, ui.Row(run, lines).Gap(20), msg).Gap(10)
	a.showDialog(ui.Dialog(title, body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(540), nil)
}

func (a *workspace) pickSnippet(t *terminalTab) {
	if !t.canSendSnippet() {
		return
	}
	names := make([]string, len(a.cfg.Snippets))
	for i, s := range a.cfg.Snippets {
		names[i] = s.Name
		if s.Group != "" {
			names[i] = s.Group + " / " + s.Name
		}
	}
	picker := ui.Select(names, -1).FloatingLabel(a.tr("快捷命令")).FillWidth()
	input := ui.TextArea("").FloatingLabel(a.tr("命令")).FillWidth()
	run := ui.Switch(a.tr("立即执行"), true)
	lines := ui.Switch(a.tr("逐行发送"), false)
	msg := ui.Text("").Muted()
	picker.OnSelect(func(i int) {
		s := a.cfg.Snippets[i]
		input.SetText(s.Command)
		run.SetChecked(s.Run)
		lines.SetChecked(s.Lines)
	})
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
	target.OnSelect(func(i int) { list.Hidden(i != 2) })
	body := ui.Column(picker, input, target, list, ui.Row(run, lines).Gap(20), msg)
	send := func() {
		command := sanitizeSnippetCommand(input.Text())
		if strings.TrimSpace(command) == "" {
			msg.SetText(a.tr("请输入命令"))
			return
		}
		var targets []*terminalTab
		for _, tab := range a.tabs {
			term := tab.term
			if !term.canSendSnippet() {
				continue
			}
			check := chosen[term]
			if target.Selected() == 0 && term == t || target.Selected() == 1 || target.Selected() == 2 && check != nil && check.Checked() {
				targets = append(targets, term)
			}
		}
		if len(targets) == 0 {
			msg.SetText(a.tr("请选择空闲的终端"))
			return
		}
		defs := parseSnippetVariables(command)
		submit := func(value string) {
			for _, dest := range targets {
				if dest.ctx.Err() != nil || !dest.canSendSnippet() {
					a.notice("目标终端正忙或已断开")
					continue
				}
				dest.sendSnippet(value, run.Checked(), lines.Checked())
			}
		}
		if len(defs) == 0 {
			a.doc.CloseDialog()
			submit(command)
			return
		}
		fields := ui.Column().FillWidth()
		entries := make(map[string]*ui.Element)
		for _, d := range defs {
			e := ui.TextInput(d.DefaultValue).FloatingLabel(d.Name).FillWidth()
			entries[d.Name] = e
			fields.Append(e)
		}
		problem := ui.Text("").Muted()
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
			a.doc.CloseDialog()
			a.doc.CloseDialog()
			submit(sanitizeSnippetCommand(value))
		}
		a.showDialog(ui.Dialog(a.tr("命令变量"), ui.Column(ui.ScrollView(fields).Height(220), problem), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("发送"), confirm)).Width(480), nil)
	}
	a.showDialog(ui.Dialog(a.tr("发送快捷命令"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("发送"), send)).Width(540), nil)
}

func (t *terminalTab) sendSnippet(command string, run, byLine bool) {
	if t.cancelLines != nil {
		t.cancelLines()
		t.cancelLines = nil
	}
	if !byLine || !strings.Contains(command, "\n") {
		data := term.EncodePaste(command, strings.Contains(command, "\n") && t.screen.Modes().BracketedPaste)
		if run {
			data = append(data, '\r')
		}
		t.send(data)
		return
	}
	lines := strings.Split(strings.TrimSuffix(command, "\n"), "\n")
	var next func()
	next = func() {
		t.cancelLines = nil
		if t.ctx.Err() != nil || t.ended || t.link == nil {
			return
		}
		data := []byte(lines[0])
		lines = lines[1:]
		if len(lines) > 0 || run {
			data = append(data, '\r')
		}
		if len(data) > 0 && !t.send(data) {
			return
		}
		if len(lines) > 0 {
			t.cancelLines = t.a.w.After(100*time.Millisecond, next)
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
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	return strings.Map(func(character rune) rune {
		if character < 0x20 && character != '\n' || character == 0x7f {
			return -1
		}
		return character
	}, value)
}
