package app

import (
	"errors"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) snippetGroupPicker(label string, groups []string, current string) (*ui.Element, func() (string, error)) {
	labels := make([]string, 0, len(groups)+2)
	labels = append(labels, a.tr("根目录"))
	labels = append(labels, groups...)
	labels = append(labels, a.tr("新建目录…"))
	newIndex := len(labels) - 1
	picker := ui.Select(labels, slices.Index(groups, strings.TrimSpace(current))+1)
	name := ui.TextInput("").FloatingLabel(a.tr("新目录名称")).Hidden(true)
	picker.OnSelect(func(i int) { name.Hidden(i != newIndex) })
	field := ui.Column(picker.FloatingLabel(label).FillWidth(), name.FillWidth()).Gap(10).FillWidth()
	return field, func() (string, error) {
		switch i := picker.Selected(); i {
		case 0:
			return "", nil
		case newIndex:
			group := strings.TrimSpace(name.Text())
			if group == "" || group == "/" {
				return "", errors.New(a.tr("请输入有效的目录名称"))
			}
			return group, nil
		default:
			return groups[i-1], nil
		}
	}
}

func (a *workspace) editSnippetGroup(old string) {
	title := "新建目录"
	if old != "" {
		title = "编辑目录"
	}
	name := ui.TextInput(old).FloatingLabel(a.tr("目录名称")).FillWidth()
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	save := func() {
		group := strings.TrimSpace(name.Text())
		if group != "" && group == old {
			a.doc.CloseDialog()
			return
		}
		if err := a.saveSnippetGroup(old, group); err != nil {
			status.SetText(a.tr(err.Error()))
			return
		}
		a.doc.CloseDialog()
	}
	a.showDialog(ui.Dialog(a.tr(title), ui.Column(name.OnSubmit(save), status), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(420), nil)
}

func (a *workspace) saveSnippetGroup(old, group string) error {
	if group == "" || group == "/" {
		return errors.New("请输入有效的目录名称")
	}
	s, err := updateSettings(func(s *Settings) error {
		if slices.Contains(s.SnippetGroups, group) {
			return errors.New("已存在同名目录")
		}
		if old == "" {
			s.SnippetGroups = append(s.SnippetGroups, group)
			return nil
		}
		i := slices.Index(s.SnippetGroups, old)
		if i < 0 {
			return errors.New("目录已变更，请重新选择")
		}
		s.SnippetGroups[i] = group
		for i := range s.Snippets {
			if s.Snippets[i].Group == old {
				s.Snippets[i].Group = group
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.cfg = s
	delete(a.collapsedSnippets, old)
	delete(a.collapsedSnippets, group)
	a.refreshControlRows()
	return nil
}

func (s Settings) checkEmptySnippetGroup(group string) error {
	if group == "" || !slices.Contains(s.SnippetGroups, group) {
		return errors.New("目录已变更，请重新选择")
	}
	if slices.ContainsFunc(s.Snippets, func(c snippet) bool { return c.Group == group }) {
		return errors.New("请先移出目录内的指令集")
	}
	return nil
}

func (a *workspace) deleteSnippetGroup(group string, review *assistantReview) {
	a.confirmSnippetRemoval(a.trf("指令集目录「%s」", group), "已删除指令集目录", review, func(s *Settings) error {
		if err := s.checkEmptySnippetGroup(group); err != nil {
			return err
		}
		i := slices.Index(s.SnippetGroups, group)
		s.SnippetGroups = slices.Delete(s.SnippetGroups, i, i+1)
		return nil
	})
}

// Manual and chat actions share the same dialog. Only a committed write can
// complete a chat action successfully. Detailed storage errors stay local.
func (a *workspace) showHostChange(panel, confirm, status *ui.Element, review *assistantReview, success string, apply func() error, after func()) {
	confirm.OnClick(func() {
		if !review.active() {
			review.take().finish("对话已变更，未修改主机或目录", true)
			a.doc.CloseDialog()
			return
		}
		if err := apply(); err != nil {
			status.SetText(a.tr(err.Error())).Hidden(false)
			if review != nil {
				confirm.Disabled(true)
				review.take().finish("操作失败，请查看主机窗口中的提示", true)
			}
			return
		}
		review.take().finish(success, false)
		a.doc.CloseDialog()
		if after != nil {
			after()
		}
	})
	a.showDialog(panel, func() { review.take().finish("已取消，未修改主机或目录", true) })
}

func (a *workspace) moveHostToGroup(p Profile, review *assistantReview) {
	field, selectedGroup := a.hostGroupPicker(a.tr("目标目录"), p.Group)
	status := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	move := func() error {
		group, err := selectedGroup()
		if err != nil {
			return err
		}
		return a.assignHostFolder(p, group)
	}
	confirm := ui.PrimaryButton(a.tr("移动"), nil)
	body := ui.Column(ui.Text(p.Name).Bold(), field, status)
	panel := ui.Dialog(a.tr("移动主机到目录"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(420)
	a.showHostChange(panel, confirm, status, review, "已保存主机所在目录", move, nil)
}

func (a *workspace) assignHostFolder(p Profile, group hostGroupChoice) error {
	s, err := updateSettings(func(s *Settings) error {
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
		return err
	}
	a.cfg = s
	a.revealHostGroup(group.path)
	a.refreshControlRows()
	return nil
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
			return errors.New("目录已变更，请重新选择")
		}
		return nil
	}
	return s.changeHostGroup(nil, "", g.path, false)
}

func (a *workspace) hostGroupPicker(label, current string) (*ui.Element, func() (hostGroupChoice, error)) {
	groups := slices.Clone(a.cfg.HostGroups)
	slices.Sort(groups)
	labels := append([]string{a.tr("根目录")}, groups...)
	labels = append(labels, a.tr("新建目录…"))
	pick := ui.Select(labels, slices.Index(groups, current)+1).FloatingLabel(label).FillWidth()

	parents := []string{""}
	for _, group := range groups {
		if folderDepth(group) < maxFolderLevels {
			parents = append(parents, group)
		}
	}
	parentLabels := slices.Clone(parents)
	parentLabels[0] = a.tr("根目录")
	parent := ui.Select(parentLabels, max(0, slices.Index(parents, current))).FloatingLabel(a.tr("上级目录")).FillWidth()
	name := ui.TextInput("").FloatingLabel(a.tr("新目录名称")).FillWidth()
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
	title, initial := "新建目录", ""
	if old != "" {
		title, initial = "编辑目录", groupLeaf(old)
	}
	name := ui.TextInput(initial).FloatingLabel(a.tr("目录名称")).FillWidth()
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	save := func() {
		dest, err := childGroup(parent, name.Text())
		if err != nil {
			msg.SetText(a.tr(err.Error()))
			return
		}
		a.applyHostGroup(old, dest, msg)
	}
	body := ui.Column().FillWidth()
	if parent != "" {
		body.Append(ui.Text(a.tr("上级目录") + " · " + parent).Muted())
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
				label = a.tr("根目录")
			}
			labels = append(labels, label)
		}
	}
	if len(paths) == 0 {
		a.noticeError("没有可用的目标目录")
		return
	}
	pick := ui.Select(labels, 0).FloatingLabel(a.tr("上级目录")).FillWidth()
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	move := func() {
		dest, err := childGroup(paths[pick.Selected()], groupLeaf(old))
		if err != nil {
			msg.SetText(a.tr(err.Error()))
			return
		}
		a.applyHostGroup(old, dest, msg)
	}
	a.showDialog(ui.Dialog(a.tr("移动目录"), ui.Column(ui.Text(old).Bold(), pick, msg), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("移动"), move)).Width(420), nil)
}

type groupedHost struct{ name, group string }

func (s Settings) hostGroupContents(group string) ([]string, []groupedHost) {
	var subgroups []string
	var hosts []groupedHost
	for _, g := range s.HostGroups {
		if g != group && noteInFolder(g, group) {
			subgroups = append(subgroups, g)
		}
	}
	for _, h := range s.Hosts {
		if noteInFolder(h.Group, group) {
			hosts = append(hosts, groupedHost{h.Name, h.Group})
		}
	}
	return subgroups, hosts
}

func (a *workspace) deleteHostGroup(group string, review *assistantReview) {
	subgroups, hosts := a.cfg.hostGroupContents(group)
	lines := ui.Column()
	if len(subgroups) > 0 {
		lines.Append(ui.Text(a.trf("此目录下的%d个子目录也会删除。", len(subgroups))))
	}
	if len(hosts) > 0 {
		dest := folderParent(group)
		if dest == "" {
			dest = a.tr("根目录")
		}
		lines.Append(ui.Text(a.trf("此目录中的%d台主机会移到「%s」。", len(hosts), dest)))
	}
	lines.Append(ui.WrappedText(a.tr("将解除这些目录与笔记的关联，保留笔记内容。")).Muted())
	msg := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	lines.Append(msg)
	confirm := a.deleteButton(nil)
	panel := a.deleteDialog(a.trf("主机目录「%s」", group), lines, confirm).Width(460)
	var saved Settings
	remove := func() error {
		if a.notes != nil && !a.notes.flush() {
			return errors.New("笔记正在编辑，请稍后重试")
		}
		var err error
		saved, err = updateSettingsWithNotes(func(s *Settings, notes *noteLibrary) error {
			currentGroups, currentHosts := s.hostGroupContents(group)
			if !slices.Equal(subgroups, currentGroups) || !slices.Equal(hosts, currentHosts) {
				return errors.New("目录已变更，请重新选择")
			}
			return s.changeHostGroup(notes, group, "", true)
		})
		return err
	}
	a.showHostChange(panel, confirm, msg, review, "已删除主机目录，保留了所有主机", remove, func() {
		a.refreshHostGroup(saved, group, "", true)
	})
}

func (a *workspace) applyHostGroup(old, dest string, msg *ui.Element) {
	s, err := persistHostGroup(old, dest, false)
	if err != nil {
		msg.SetText(a.tr(err.Error()))
		return
	}
	a.doc.CloseDialog()
	a.refreshHostGroup(s, old, dest, false)
}

func (a *workspace) refreshHostGroup(s Settings, old, dest string, remove bool) {
	a.cfg = s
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
