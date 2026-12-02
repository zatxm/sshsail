package main

import (
	"errors"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) snippetGroupPicker(label string, groups []string, current string) (*ui.Element, func() (string, error)) {
	labels := make([]string, 0, len(groups)+2)
	labels = append(labels, a.tr("不分组"))
	labels = append(labels, groups...)
	labels = append(labels, a.tr("新建分组…"))
	newIndex := len(labels) - 1
	picker := ui.Select(labels, slices.Index(groups, strings.TrimSpace(current))+1)
	name := ui.TextInput("").FloatingLabel(a.tr("新分组名称")).Hidden(true)
	picker.OnSelect(func(i int) { name.Hidden(i != newIndex) })
	field := ui.Column(picker.FloatingLabel(label).FillWidth(), name.FillWidth()).Gap(10).FillWidth()
	return field, func() (string, error) {
		switch i := picker.Selected(); i {
		case 0:
			return "", nil
		case newIndex:
			group := strings.TrimSpace(name.Text())
			if group == "" {
				return "", errors.New(a.tr("请输入分组名称"))
			}
			return group, nil
		default:
			return groups[i-1], nil
		}
	}
}

func (a *workspace) editSnippetGroup(old string) {
	title := "新建分组"
	if old != "" {
		title = "编辑分组"
	}
	name := ui.TextInput(old).FloatingLabel(a.tr("分组名称")).FillWidth()
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	save := func() {
		group := strings.TrimSpace(name.Text())
		s := a.cfg
		switch {
		case group == "":
			status.SetText(a.tr("请输入分组名称"))
			return
		case group == old:
			a.doc.CloseDialog()
			return
		case slices.Contains(s.SnippetGroups, group):
			status.SetText(a.tr("已存在同名分组"))
			return
		}
		if old == "" {
			s.SnippetGroups = append(slices.Clip(s.SnippetGroups), group)
		} else {
			i := slices.Index(s.SnippetGroups, old)
			if i < 0 {
				status.SetText(a.tr("分组已变更，请重新选择"))
				return
			}
			s.SnippetGroups = slices.Clone(s.SnippetGroups)
			s.SnippetGroups[i] = group
			s.Snippets = slices.Clone(s.Snippets)
			for i := range s.Snippets {
				if s.Snippets[i].Group == old {
					s.Snippets[i].Group = group
				}
			}
		}
		if a.savePanelChange(s, status) {
			delete(a.collapsedSnippets, old)
		}
	}
	a.showDialog(ui.Dialog(a.tr(title), ui.Column(name.OnSubmit(save), status), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(420), nil)
}

func (a *workspace) deleteSnippetGroup(group string) {
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	remove := func() {
		s := a.cfg
		if slices.ContainsFunc(s.Snippets, func(c snippet) bool { return c.Group == group }) {
			status.SetText(a.tr("请先移出分组内的快捷命令"))
			return
		}
		i := slices.Index(s.SnippetGroups, group)
		if i < 0 {
			status.SetText(a.tr("分组已变更，请重新选择"))
			return
		}
		s.SnippetGroups = slices.Delete(slices.Clone(s.SnippetGroups), i, i+1)
		if a.savePanelChange(s, status) {
			delete(a.collapsedSnippets, group)
		}
	}
	a.showDialog(a.deleteDialog(a.trf("快捷命令分组「%s」", group), status, a.deleteButton(remove)).Width(420), nil)
}

func (a *workspace) moveHostToGroup(p Profile) {
	field, selectedGroup := a.hostGroupPicker(a.tr("目标分组"), p.Group)
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	move := func() {
		group, err := selectedGroup()
		if err != nil {
			status.SetText(a.tr(err.Error()))
			return
		}
		s, err := updateHosts(func(s *Settings) error {
			i := slices.Index(s.Hosts, p)
			if i < 0 {
				return errors.New("主机配置已变更，请重新选择")
			}
			if err := group.apply(s); err != nil {
				return err
			}
			s.Hosts[i].Group = group.path
			return nil
		})
		if err != nil {
			status.SetText(a.tr(err.Error()))
			return
		}
		a.cfg = s
		a.doc.CloseDialog()
		a.revealHostGroup(group.path)
		a.refreshControlRows()
	}
	body := ui.Column(ui.Text(p.Name).Bold(), field, status)
	a.showDialog(ui.Dialog(a.tr("移动主机到分组"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("移动"), move)).Width(420), nil)
}

func (a *workspace) savePanelChange(s Settings, status *ui.Element) bool {
	if err := saveSettings(s); err != nil {
		status.SetText(a.tr(err.Error()))
		return false
	}
	a.cfg = s
	a.doc.CloseDialog()
	a.refreshControlRows()
	return true
}

type hostGroupChoice struct {
	path   string
	create bool
}

func (g hostGroupChoice) apply(s *Settings) error {
	if !g.create {
		if !s.hasHostGroup(g.path) {
			return errors.New("分组已变更，请重新选择")
		}
		return nil
	}
	return s.changeHostGroup(nil, "", g.path, false)
}

func (a *workspace) hostGroupPicker(label, current string) (*ui.Element, func() (hostGroupChoice, error)) {
	groups := slices.Clone(a.cfg.HostGroups)
	slices.Sort(groups)
	labels := append([]string{a.tr("不分组")}, groups...)
	labels = append(labels, a.tr("新建分组…"))
	pick := ui.Select(labels, slices.Index(groups, current)+1).FloatingLabel(label).FillWidth()

	parents := []string{""}
	for _, group := range groups {
		if folderDepth(group) < maxFolderLevels {
			parents = append(parents, group)
		}
	}
	parentLabels := slices.Clone(parents)
	parentLabels[0] = a.tr("顶级")
	parent := ui.Select(parentLabels, max(0, slices.Index(parents, current))).FloatingLabel(a.tr("上级分组")).FillWidth()
	name := ui.TextInput("").FloatingLabel(a.tr("新分组名称")).FillWidth()
	create := ui.Column(parent, name).Gap(10).FillWidth().Hidden(true)
	newIndex := len(labels) - 1
	pick.OnSelect(func(i int) { create.Hidden(i != newIndex) })
	return ui.Column(pick, create).Gap(10).FillWidth(), func() (hostGroupChoice, error) {
		switch i := pick.Selected(); i {
		case 0:
			return hostGroupChoice{}, nil
		case newIndex:
			group, err := childGroup(parents[parent.Selected()], name.Text())
			return hostGroupChoice{path: group, create: true}, err
		default:
			return hostGroupChoice{path: groups[i-1]}, nil
		}
	}
}

func (a *workspace) groupNameDialog(old, parent string) {
	title, initial := "新增分组", ""
	if old != "" {
		title, initial = "编辑分组", groupLeaf(old)
	}
	name := ui.TextInput(initial).FloatingLabel(a.tr("分组名称")).FillWidth()
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	save := func() {
		dest, err := childGroup(parent, name.Text())
		if err != nil {
			msg.SetText(a.tr(err.Error()))
			return
		}
		a.applyHostGroup(old, dest, false, msg)
	}
	body := ui.Column().FillWidth()
	if parent != "" {
		body.Append(ui.Text(a.tr("上级分组") + " · " + parent).Muted())
	}
	body.Append(name.OnSubmit(save), msg)
	a.showDialog(ui.Dialog(a.tr(title), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(420), nil)
}

func (a *workspace) moveGroupDialog(old string) {
	var paths, labels []string
	for _, parent := range append([]string{""}, a.cfg.HostGroups...) {
		if a.cfg.canMoveGroup(old, parent) {
			paths = append(paths, parent)
			label := parent
			if label == "" {
				label = a.tr("顶级")
			}
			labels = append(labels, label)
		}
	}
	if len(paths) == 0 {
		a.notice("没有可转移的目标分组")
		return
	}
	pick := ui.Select(labels, 0).FloatingLabel(a.tr("上级分组")).FillWidth()
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	move := func() {
		dest, err := childGroup(paths[pick.Selected()], groupLeaf(old))
		if err != nil {
			msg.SetText(a.tr(err.Error()))
			return
		}
		a.applyHostGroup(old, dest, false, msg)
	}
	a.showDialog(ui.Dialog(a.tr("转移分组"), ui.Column(ui.Text(old).Bold(), pick, msg), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("移动"), move)).Width(420), nil)
}

func (a *workspace) deleteHostGroup(group string) {
	count := 0
	for _, h := range a.cfg.Hosts {
		if noteInFolder(h.Group, group) {
			count++
		}
	}
	subgroups := 0
	for _, g := range a.cfg.HostGroups {
		if g != group && noteInFolder(g, group) {
			subgroups++
		}
	}
	lines := ui.Column()
	if subgroups > 0 {
		lines.Append(ui.Text(a.trf("此分组下的%d个子分组也会删除。", subgroups)))
	}
	if count > 0 {
		dest := folderParent(group)
		if dest == "" {
			dest = a.tr("不分组")
		}
		lines.Append(ui.Text(a.trf("将把%d台主机移出此分组，放入「%s」。", count, dest)))
	}
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	lines.Append(msg)
	a.showDialog(a.deleteDialog(a.trf("主机分组「%s」", group), lines,
		a.deleteButton(func() { a.applyHostGroup(group, "", true, msg) })).Width(460), nil)
}

func (a *workspace) applyHostGroup(old, dest string, remove bool, msg *ui.Element) {
	s, err := persistHostGroup(old, dest, remove)
	if err != nil {
		msg.SetText(a.tr(err.Error()))
		return
	}
	a.cfg = s
	a.doc.CloseDialog()
	if old != "" && old != dest {
		for group := range a.collapsedGroups {
			if noteInFolder(group, old) {
				delete(a.collapsedGroups, group)
				if !remove {
					a.collapsedGroups[dest+strings.TrimPrefix(group, old)] = true
				}
			}
		}
	}
	a.revealHostGroup(dest)
	if a.notes != nil {
		a.notes.reload()
	}
	a.refreshControlRows()
}

func (a *workspace) revealHostGroup(group string) {
	for g := group; g != ""; g = folderParent(g) {
		delete(a.collapsedGroups, g)
	}
}
