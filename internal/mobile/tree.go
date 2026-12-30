package mobile

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

func parent(f string) string {
	i := strings.LastIndexByte(f, '/')
	if i < 0 {
		return ""
	}
	return f[:i]
}
func hostFolders(r backup.Records) []string {
	seen := map[string]bool{}
	var folders []string
	add := func(f string) {
		for ; f != "" && !seen[f]; f = parent(f) {
			seen[f] = true
			folders = append(folders, f)
		}
	}
	for k := range r {
		if f, ok := strings.CutPrefix(k, "host-group/"); ok {
			add(f)
		}
		if strings.HasPrefix(k, "host/") {
			add(get[struct{ Group string }](r, k).Group)
		}
	}
	slices.Sort(folders)
	return folders
}

type hostRow struct {
	folder, name string
	depth, count int
}

func hostTree(r backup.Records, query string, collapsed map[string]bool) []hostRow {
	query = strings.ToLower(strings.TrimSpace(query))
	children := map[string][]string{}
	counts := map[string]int{}
	grouped := map[string][]string{}
	for _, f := range hostFolders(r) {
		p := parent(f)
		children[p] = append(children[p], f)
	}
	for _, name := range keys(r, "host") {
		h := get[struct{ Protocol, Group, User, Address string }](r, "host/"+name)
		if query != "" && !strings.Contains(strings.ToLower(strings.Join([]string{name, h.Protocol, h.Group, h.User, h.Address}, " ")), query) {
			continue
		}
		grouped[h.Group] = append(grouped[h.Group], name)
		for f := h.Group; f != ""; f = parent(f) {
			counts[f]++
		}
	}
	var rows []hostRow
	var visit func(string, int)
	visit = func(group string, depth int) {
		for _, f := range children[group] {
			if query != "" && counts[f] == 0 && !strings.Contains(strings.ToLower(f), query) {
				continue
			}
			rows = append(rows, hostRow{folder: f, depth: depth, count: counts[f]})
			if !collapsed[f] || query != "" {
				visit(f, depth+1)
			}
		}
		for _, name := range grouped[group] {
			rows = append(rows, hostRow{name: name, depth: depth})
		}
	}
	visit("", 0)
	return rows
}
func (a *phone) reveal(f string) {
	for ; f != ""; f = parent(f) {
		delete(a.collapsed, f)
	}
}
func (a *phone) more(items ...ui.MenuItem) *ui.Element {
	btn := glyph("更多", nil)
	return btn.OnClick(func() { r := btn.Bounds(); a.doc.ContextMenu(btn, r.X, r.Y+r.H, items...) })
}
func (a *phone) folderActions(f string, empty bool) *ui.Element {
	items := []ui.MenuItem{}
	if f != "" {
		items = append(items, ui.MenuItem{Label: "新增主机", Action: func() { a.hostForm("", f) }})
	}
	items = append(items, ui.MenuItem{Label: "新增目录", Action: func() { a.folderForm("", f) }},
		ui.MenuItem{Label: "导入", Action: func() { a.importHosts(f) }},
		ui.MenuItem{Label: "导出", Disabled: empty, Action: func() { a.exportHosts(f, "") }})
	if f == "" {
		items = append(items, ui.MenuItem{Label: "已知主机", Action: a.known})
	} else {
		items = append(items, ui.MenuItem{Label: "修改目录", Action: func() { a.folderForm(f, parent(f)) }},
			ui.MenuItem{Label: "删除目录", Action: func() {
				a.confirm("删除目录", "将删除「"+f+"」及子目录，主机保留并移至上一级。", "删除", func() {
					a.change(func(r backup.Records) error { return app.ChangeHostFolder(r, f, "", "", true) }, a.home)
				})
			}})
	}
	return a.more(items...)
}

func treeText(text string, size float32, color ui.Color, bold bool) *ui.Element {
	return ui.Canvas(1, size+4, func(p *ui.Painter) {
		width := p.Bounds().W
		label := text
		if w, _ := p.Measure(text, size, bold); w > width {
			r := []rune(text)
			end := sort.Search(len(r), func(i int) bool { w, _ := p.Measure(string(r[:i])+"…", size, bold); return w > width })
			label = string(r[:max(0, end-1)]) + "…"
		}
		p.Label(label, 0, 1, size, color, bold)
	}).FillWidth().Label(text)
}
func (a *phone) home() {
	if a.collapsed == nil {
		a.collapsed = map[string]bool{}
	}
	search := ui.TextInput("").Placeholder("搜索主机、地址或目录").Height(43).FillWidth()
	list := ui.Column().Fill().Gap(0)
	var render func(string)
	render = func(q string) {
		rows := hostTree(a.Items, q, a.collapsed)
		if len(rows) == 0 {
			if q != "" {
				list.Children(hint("没有匹配的主机").Padding(18))
				return
			}
			search.Hidden(true)
			list.Children(ui.ScrollView(col(tile(title("连接你的第一台主机").FontSize(19), hint("添加 SSH、SFTP 主机或导入配置。"),
				primary("新增主机", func() { a.editHost("") }), row(button("导入主机", func() { a.importHosts("") }).Grow(1), button("备份和同步", a.backups).Grow(1))).Padding(20).Gap(14)).Padding(14)).Fill())
			return
		}
		list.Children(virtual(len(rows), 60, func(i int) *ui.Element {
			v := rows[i]
			inset := float32(14 + min(v.depth, 6)*13)
			if f := v.folder; f != "" {
				caret, folder := "down", "folder-open"
				if a.collapsed[f] && q == "" {
					caret, folder = "right", "folder"
				}
				toggle := func() {
					if q != "" {
						search.SetText("")
						a.collapsed[f] = true
					} else {
						a.collapsed[f] = !a.collapsed[f]
					}
					render("")
				}
				label := row(app.MobileIcon(caret, 16, muted), app.MobileIcon(folder, 20, blue), treeText(path.Base(f), 16, ink, true).Grow(1), ui.Text(strconv.Itoa(v.count)).FontSize(13).Muted()).Gap(7).Height(48).Grow(1).Clip().OnClick(toggle).Label(f)
				return row(label, a.folderActions(f, v.count == 0)).Gap(4).Padding(0, 10, 0, inset).Height(48).Background(paper).Radius(0)
			}
			h := get[host](a.Items, "host/"+v.name)
			endpoint := app.HostEndpoint(h.Protocol, h.Address, h.Port)
			address := cmp.Or(endpoint, h.Address)
			if h.User != "" {
				address = h.User + "@" + address
			}
			mark := "terminal"
			if h.Protocol == "SFTP" {
				mark = "folder"
			}
			open := func() {
				if !h.mobileProtocol() {
					a.fail(errors.New("此协议仅在桌面端可连接"))
					return
				}
				a.connect(h)
			}
			label := col(treeText(h.Name, 15, ink, true), treeText(h.Protocol+"  ·  "+address, 12, muted, false)).Gap(5).Grow(1).Clip()
			main := row(app.MobileIcon(mark, 19, muted), label).Height(61).Grow(1).Clip().OnClick(open).Label(h.Name)
			return col(row(main, a.hostActions(h, endpoint)).Padding(0, 10, 0, inset+4).Gap(2).Height(61), ui.Separator()).Gap(0)
		}))
	}
	search.OnChange(render)
	render("")
	a.show("主机", nil, col(col(search).Padding(10, 14), list).Gap(0).Fill(), a.folderActions("", len(keys(a.Items, "host")) == 0), glyph("新增", func() { a.editHost("") }).Background(pale))
}

func (a *phone) hostActions(h host, endpoint string) *ui.Element {
	name := h.Name
	return a.more(ui.MenuItem{Label: "连接", Disabled: !h.mobileProtocol(), Action: func() { a.connect(h) }},
		ui.MenuItem{Label: "修改", Disabled: !h.mobileProtocol(), Action: func() { a.editHost(name) }},
		ui.MenuItem{Label: "复制IP", Disabled: endpoint == "", Action: func() {
			a.win.SetClipboard(endpoint)
			a.transferSuccess("已复制")
		}},
		ui.MenuItem{Label: "导出", Action: func() { a.exportHosts("", name) }},
		ui.MenuItem{Label: "移除已保存密码", Disabled: h.login(a.Items).Password == "", Action: func() {
			a.confirm("移除已保存密码", name, "移除", func() {
				a.change(func(r backup.Records) error {
					l := h.login(r)
					l.Password = ""
					if l.OTP == "" && l.Shared == "" {
						delete(r, "login/"+name)
					} else {
						put(r, "login/"+name, l)
					}
					return nil
				}, a.home)
			})
		}},
		ui.MenuItem{Label: "删除", Action: func() {
			a.confirm("删除主机", fmt.Sprintf("删除「%s」及其保存的登录信息？", name), "删除", func() { a.change(func(r backup.Records) error { return dropHost(r, name) }, a.home) })
		}})
}

func (a *phone) groups() { a.folderForm("", "") }
func (a *phone) folderForm(old, group string) {
	heading, leaf := "新增目录", ""
	if old != "" {
		heading, leaf = "修改目录", path.Base(old)
	}
	dirs := []string{""}
	for _, f := range hostFolders(a.Items) {
		if old == "" || f != old && !strings.HasPrefix(f, old+"/") {
			dirs = append(dirs, f)
		}
	}
	labels := slices.Clone(dirs)
	labels[0] = "根目录"
	folder := ui.Select(labels, max(0, slices.Index(dirs, group))).FloatingLabel("上级目录").Height(46).FillWidth()
	name := field("目录名称", leaf)
	save := func() {
		dest := dirs[folder.Selected()]
		a.change(func(r backup.Records) error { return app.ChangeHostFolder(r, old, dest, name.Text(), false) }, func() { a.reveal(dest); a.home() })
	}
	a.show(heading, a.home, scroll(tile(name, folder).Gap(18), primary("保存", save)))
}
