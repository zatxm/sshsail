package app

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

// Use the same anchored menu as the notes section; resolve state at click time.
func (a *workspace) controlMenu(label string, items func() []ui.MenuItem) *ui.Element {
	var button *ui.Element
	button = iconButton("more", label, func() {
		b := button.Bounds()
		menu := items()
		if len(menu) > 0 {
			a.doc.ContextMenu(a.controlList.Element, b.X, b.Y+b.H, menu...)
		}
	}).Size(28, 30)
	return button
}

func (s Settings) hostIndex(name string) int {
	return slices.IndexFunc(s.Hosts, func(h Profile) bool { return h.Name == name })
}

func (a *workspace) hostBusy(name string) bool {
	inUse := func(w *workspace) bool {
		for _, t := range w.tabs {
			if t.profile != nil && t.profile.Name == name && (t.term != nil && !t.term.ended || t.remote != nil && t.remote.failure == "") {
				return true
			}
		}
		for _, b := range w.fileViews {
			if b.profile.Name == name && (b.loading || b.dir != "") {
				return true
			}
		}
		return false
	}
	if inUse(a) {
		return true
	}
	if a.guard != nil {
		for w := range a.guard.windows {
			if w != a && inUse(w) {
				return true
			}
		}
	}
	return false
}

func (a *workspace) hostMenu(p Profile) []ui.MenuItem {
	var items []ui.MenuItem
	if p.supportsFiles() {
		label := "打开SFTP"
		if p.Protocol == "FTP" {
			label = "打开FTP"
		}
		items = append(items, ui.MenuItem{Label: a.tr(label), Action: func() { a.openFiles(p) }})
	}
	busy := a.hostBusy(p.Name)
	endpoint := HostEndpoint(p.Protocol, p.Address, p.Port)
	removeLabel := a.tr("移除已保存密码")
	if p.KeyPassRef != "" {
		removeLabel = a.tr("移除已保存的私钥口令")
	}
	return append(items,
		ui.MenuItem{Label: a.tr("修改"), Disabled: busy, Action: func() {
			if i := a.cfg.hostIndex(p.Name); i >= 0 {
				a.editHost(i)
			}
		}},
		ui.MenuItem{Label: a.tr("移动到目录"), Action: func() { a.moveHostToGroup(p, nil) }},
		ui.MenuItem{Label: a.tr("复制"), Action: func() { a.copiedHostName = p.Name }},
		ui.MenuItem{Label: a.tr("复制IP"), Disabled: endpoint == "", Action: func() {
			a.w.SetClipboard(endpoint)
			a.noticeSuccess("已复制")
		}},
		a.hostExportItem("", p.Name),
		ui.MenuItem{Label: removeLabel, Disabled: busy || (p.Secret == "" && p.KeyPassRef == "") || p.Credential != "", Action: func() {
			a.confirmRemoveHostPassword(p)
		}},
		ui.MenuItem{Label: a.tr("删除"), Disabled: busy, Action: func() { a.confirmDeleteHost(p, nil, nil) }},
	)
}

func (a *workspace) confirmRemoveHostPassword(p Profile) {
	status := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).FillWidth().Hidden(true)
	showError := func(message string) { status.SetText(a.tr(message)).Hidden(false) }
	confirm := a.deleteButton(func() {
		if a.hostBusy(p.Name) {
			showError("请先断开主机连接")
			return
		}
		next := p
		if p.KeyPassRef != "" {
			next.KeyPassRef = ""
		} else {
			next.Secret = ""
		}
		cfg, err := updateSettings(func(s *Settings) error {
			i := slices.Index(s.Hosts, p)
			if i < 0 {
				return errors.New("此主机配置已变更，请重新选择。")
			}
			s.Hosts[i] = next
			return nil
		})
		if err != nil {
			showError(err.Error())
			return
		}
		a.cfg = cfg
		releaseHostSecrets(p, next)
		a.doc.CloseDialog()
		a.refreshHostLogins()
		a.refreshControlRows()
	})
	target := a.trf("主机「%s」的已保存密码", p.Name)
	message := a.tr("下次使用密码连接此主机时，需要重新输入密码。")
	if p.KeyPassRef != "" {
		target = a.trf("主机「%s」的私钥口令", p.Name)
		message = a.tr("原私钥文件会保留。")
	}
	detail := ui.Column(ui.WrappedText(message).FillWidth(), status).FillWidth()
	a.showDialog(a.deleteDialog(target, detail, confirm), nil)
}

func (a *workspace) pasteHostItem(group string) ui.MenuItem {
	return ui.MenuItem{Label: a.tr("粘贴"), Disabled: a.copiedHostName == "" || a.cfg.hostIndex(a.copiedHostName) < 0, Action: func() {
		updated, err := updateSettings(func(s *Settings) error {
			i := s.hostIndex(a.copiedHostName)
			if i < 0 || !s.hasHostGroup(group) {
				return errors.New("主机或目录已变更，请重新选择")
			}
			p := s.Hosts[i]
			base := a.trf("%s副本", p.Name)
			p.Name = base
			for n := 2; s.hostIndex(p.Name) >= 0; n++ {
				p.Name = base + " " + strconv.Itoa(n)
			}
			p.Group = group
			s.Hosts = append(s.Hosts, p)
			return nil
		})
		if err != nil {
			a.noticeError(err.Error())
			return
		}
		a.cfg = updated
		a.revealHostGroup(group)
		a.refreshHostLogins()
		a.refreshControlRows()
	}}
}

func (a *workspace) hostGroupMenu(group string) []ui.MenuItem {
	return []ui.MenuItem{
		{Label: a.tr("修改"), Action: func() { a.groupNameDialog(group, folderParent(group)) }},
		a.pasteHostItem(group),
		a.hostImportItem(group),
		a.hostExportItem(group, ""),
		{Label: a.tr("新建目录"), Disabled: folderDepth(group) >= maxFolderLevels, Action: func() { a.groupNameDialog("", group) }},
		{Label: a.tr("移动目录"), Action: func() { a.moveGroupDialog(group) }},
		{Label: a.tr("删除"), Action: func() { a.deleteHostGroup(group, nil) }},
	}
}

func (a *workspace) hostRows(rows []controlRow, terms []string) []controlRow {
	start := len(rows)
	children := make(map[string][]string)
	members := make(map[string][]int)
	visible := map[string]bool{}
	mark := func(group string) {
		for group != "" && !visible[group] {
			visible[group] = true
			group = folderParent(group)
		}
	}
	matches := func(value string) bool {
		value = strings.ToLower(value)
		return !slices.ContainsFunc(terms, func(q string) bool { return !strings.Contains(value, q) })
	}
	for _, g := range a.cfg.HostGroups {
		parent := folderParent(g)
		children[parent] = append(children[parent], g)
		if len(terms) != 0 && matches(g) {
			mark(g)
		}
	}
	for i, p := range a.cfg.Hosts {
		if len(terms) != 0 {
			if !matches(p.Name + " " + p.Address + ":" + strconv.Itoa(p.Port) + " " + p.Group + " " + p.Protocol + " " + a.tr(p.Protocol)) {
				continue
			}
			mark(p.Group)
		}
		members[p.Group] = append(members[p.Group], i)
	}
	var walk func(string)
	walk = func(group string) {
		for _, i := range members[group] {
			rows = append(rows, controlRow{kind: hostRow, text: a.cfg.Hosts[i].Name, index: i})
		}
		for _, g := range children[group] {
			if len(terms) != 0 && !visible[g] {
				continue
			}
			toggle := len(terms) == 0 && (len(children[g]) > 0 || len(members[g]) > 0)
			rows = append(rows, controlRow{kind: groupRow, text: g, canToggle: toggle})
			if len(terms) != 0 || !a.collapsedGroups[g] {
				walk(g)
			}
		}
	}
	walk("")
	if len(rows) == start {
		label := "暂无主机"
		if len(terms) > 0 {
			label = "未找到匹配的主机"
		}
		rows = append(rows, controlRow{kind: controlNote, text: a.tr(label)})
	}
	return rows
}
