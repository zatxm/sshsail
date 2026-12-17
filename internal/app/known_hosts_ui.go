package app

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sshconn"
	"golang.org/x/crypto/ssh"
)

func (a *workspace) knownHostsPage() {
	dir, err := dataDirectory()
	if err != nil {
		a.noticeError(err.Error())
		return
	}
	file := sshTrustPath(dir)
	theme := a.cfg.colorTheme()
	searchLabel := a.tr("搜索主机、类型、指纹或注释")
	query := ui.TextInput("").Placeholder(searchLabel).Label(searchLabel)
	search := ui.InputGroup(query, glyph("search"), nil).Grow(1)
	status := ui.WrappedText("").FillWidth().Hidden(true)
	emptyLabel := ui.Text("").Muted()
	empty := ui.Box(emptyLabel).Height(50).Padding(6, 0, 0, 0).Center().FillWidth()
	var entries, filtered []sshconn.KnownHostEntry
	selected := make(map[int]bool)
	setStatus := func(text string, failure bool) {
		color := theme.Muted
		if failure {
			color = theme.Danger
		}
		status.SetText(text).TextColor(color).Hidden(text == "")
	}
	refresh := ui.Button(a.tr("刷新"), nil)
	retrust := ui.Button(a.tr("重新信任"), nil)
	remove := ui.Button(a.tr("删除"), nil)
	all := ui.Checkbox("", false).Label(a.tr("选择所有匹配记录")).Width(28)
	updateSelection := func() {
		canRetrust := len(selected) != 0
		for _, entry := range entries {
			if selected[entry.Line] && entry.Address == "" {
				canRetrust = false
				break
			}
		}
		allChecked := len(filtered) != 0
		for _, entry := range filtered {
			if !selected[entry.Line] {
				allChecked = false
				break
			}
		}
		all.SetChecked(allChecked).Disabled(len(filtered) == 0)
		retrust.Disabled(!canRetrust)
		remove.Disabled(len(selected) == 0)
	}
	cell := func(text string, grow float32) *ui.Element {
		return ui.Text(text).Clip().Tooltip(text).Grow(grow)
	}
	const rowHeight = 40
	row := func(check *ui.Element, line, hosts, marker, keyType, fingerprint, comment string, details *ui.Element) *ui.Element {
		return ui.Row(check, ui.Text(line).Width(34).Clip(), cell(hosts, 1.5), cell(marker, 0.9), cell(keyType, 1.15),
			cell(fingerprint, 1.8), cell(comment, 1), details).Gap(8).Padding(0, 8).Height(rowHeight).AlignItems(ui.Center).FillWidth()
	}
	header := row(all, a.tr("行"), a.tr("主机模式"), a.tr("标记 / 哈希"), a.tr("密钥类型"), a.tr("指纹"), a.tr("注释"), ui.Box().Width(28))
	list := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: rowHeight}, func(i int) *ui.Element {
		e := filtered[i]
		mark := a.knownHostMarker(e)
		check := ui.Checkbox("", selected[e.Line]).Label(a.trf("选择第%d行主机记录", e.Line)).Width(28)
		check.OnToggle(func(on bool) {
			if on {
				selected[e.Line] = true
			} else {
				delete(selected, e.Line)
			}
			updateSelection()
		})
		detail := iconButton("eye", a.tr("查看主机指纹"), func() {
			body := ui.Column(ui.WrappedText(e.Hosts).SelectableText().FillWidth(), ui.Text(e.Type).Muted(),
				ui.WrappedText(e.Fingerprint).SelectableText().FillWidth(),
				ui.WrappedText(mark).Muted().Hidden(mark == ""), ui.WrappedText(e.Comment).SelectableText().FillWidth().Hidden(e.Comment == "")).Gap(8)
			a.showDialog(ui.Dialog(a.tr("SSH主机指纹"), body, ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(540), nil)
		}).Size(28, 28)
		return row(check, strconv.Itoa(e.Line), e.Hosts, mark, e.Type, e.Fingerprint, e.Comment, detail)
	})
	list.Element.Fill()
	filter := func() {
		filtered = filtered[:0]
		terms := strings.Fields(strings.ToLower(query.Text()))
		for _, entry := range entries {
			text := strings.ToLower(entry.Hosts + " " + entry.Type + " " + entry.Fingerprint + " " + entry.Comment + " " + a.knownHostMarker(entry))
			matched := true
			for _, term := range terms {
				matched = matched && strings.Contains(text, term)
			}
			if matched {
				filtered = append(filtered, entry)
			}
		}
		label := "暂无记录"
		if len(entries) != 0 {
			label = "没有匹配的主机记录"
		}
		emptyLabel.SetText(a.tr(label))
		empty.Hidden(len(filtered) != 0)
		list.Element.Height(float32(len(filtered)) * rowHeight).Hidden(len(filtered) == 0)
		list.SetCount(len(filtered), false).Refresh()
		if len(filtered) != 0 {
			list.ScrollTo(0)
		}
		updateSelection()
	}
	reload := func() bool {
		loaded, invalid, err := sshconn.ListKnownHosts(file)
		clear(selected)
		entries = loaded
		filter()
		if err != nil {
			setStatus(a.knownHostsError(err), true)
			return false
		}
		if invalid > 0 {
			setStatus(a.trf("已跳过%d条无法识别的记录", invalid), false)
		} else {
			setStatus("", false)
		}
		return true
	}
	selectedEntries := func() []sshconn.KnownHostEntry {
		rows := make([]sshconn.KnownHostEntry, 0, len(selected))
		for _, entry := range entries {
			if selected[entry.Line] {
				rows = append(rows, entry)
			}
		}
		return rows
	}
	updated := func(err error) {
		if err != nil {
			if errors.Is(err, sshconn.ErrKnownHostsChanged) {
				reload()
			}
			setStatus(a.knownHostsError(err), true)
			return
		}
		reload()
	}
	all.OnToggle(func(on bool) {
		for _, entry := range filtered {
			if on {
				selected[entry.Line] = true
			} else {
				delete(selected, entry.Line)
			}
		}
		list.Refresh()
		updateSelection()
	})
	query.OnChange(func(string) { filter() })
	refresh.OnClick(func() { reload() })
	remove.OnClick(func() {
		rows := selectedEntries()
		title := a.trf("%d条主机信任记录", len(rows))
		detail := ui.Column(ui.WrappedText(a.tr("删除仅影响以后建立的连接。请核对所选记录。"))).Gap(8)
		for _, row := range rows {
			if row.Marker == "revoked" {
				detail.Append(ui.WrappedText(a.tr("所选记录包含撤销规则，删除后该规则将失效。")))
				break
			}
		}
		a.showDialog(a.deleteDialog(title, detail, a.deleteButton(func() {
			err := sshconn.EditKnownHosts(file, rows, nil)
			a.doc.CloseDialog()
			updated(err)
		})), nil)
	})
	retrust.Tooltip(a.tr("核对具体地址的现有主机指纹")).OnClick(func() { a.retrustKnownHosts(file, selectedEntries(), updated) })
	reload()
	backLabel := a.tr("返回安全设置")
	back := ui.Row(glyph("back"), ui.Text(a.tr("安全"))).Gap(6).Label(backLabel).OnClick(a.securityPage)
	head := ui.Row(back, ui.Text(a.tr("已知主机")).Bold().FontSize(20)).Gap(14).FillWidth()
	toolbar := ui.Row(search, refresh, retrust, remove).Gap(8).FillWidth()
	// Inset the opaque list so it cannot paint over the card's rounded border.
	table := ui.Card(header, ui.Separator().FillWidth(), list.Element, empty).Padding(0, 2, 6, 2).Gap(0).Radius(10).FillWidth()
	a.showSettingsPage("known-hosts", ui.Column(head, toolbar, status, ui.Stack(table).Fill()).Gap(12).Padding(20, 24).Fill())
}

func (a *workspace) knownHostMarker(e sshconn.KnownHostEntry) string {
	marker := e.Marker
	if marker != "" {
		marker = "@" + marker
	}
	if e.Hashed {
		if marker != "" {
			marker += " · "
		}
		marker += a.tr("哈希")
	}
	return marker
}

func (a *workspace) knownHostsError(err error) string {
	if errors.Is(err, sshconn.ErrKnownHostsChanged) {
		return a.tr("已知主机记录已更改，请重新选择")
	}
	return err.Error()
}

func (a *workspace) retrustKnownHosts(file string, rows []sshconn.KnownHostEntry, updated func(error)) {
	profiles := make(map[string]Profile)
	var addresses []string
	for _, row := range rows {
		if row.Address == "" {
			return
		}
		if _, exists := profiles[row.Address]; exists {
			continue
		}
		host, port, _ := net.SplitHostPort(row.Address)
		p, _ := strconv.Atoi(port)
		profile := Profile{Name: host, Address: host, Port: p, Protocol: "SSH"}
		for _, candidate := range a.cfg.Hosts {
			if sshAuthProtocol(candidate.Protocol) && candidate.Port == p && strings.EqualFold(candidate.Address, host) {
				profile = candidate
				break
			}
		}
		profiles[row.Address] = profile
		addresses = append(addresses, row.Address)
	}
	if len(addresses) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(a.connectionContext())
	msg := ui.WrappedText(a.tr("正在获取主机指纹…")).FillWidth()
	details := ui.Column().Gap(10).FillWidth()
	results := ui.ScrollView(details).Height(250).FillWidth().Hidden(true)
	save := ui.PrimaryButton(a.tr("信任并保存"), nil).Hidden(true)
	view := ui.Dialog(a.tr("重新信任"), ui.Column(msg, results).Gap(12), ui.Button(a.tr("取消"), a.doc.CloseDialog), save).Width(620)
	a.showDialog(view, cancel)
	go func() {
		keys := make(map[string]ssh.PublicKey, len(addresses))
		var failure error
		for _, address := range addresses {
			probe, stop := context.WithTimeout(ctx, 15*time.Second)
			conn, _, err := nativeSSHConnection(probe, profiles[address], false, false, address)
			if conn != nil {
				conn.Close()
			}
			stop()
			var observed *sshconn.ObservedHostKey
			if !errors.As(err, &observed) {
				if err == nil {
					err = errors.New(connectionText(ctx, "未获取到主机指纹"))
				}
				failure = err
				break
			}
			if !strings.EqualFold(address, observed.Address) {
				failure = errors.New(connectionText(ctx, "实际连接地址与所选主机不一致"))
				break
			}
			keys[address] = observed.Key
		}
		a.post(func() {
			if a.currentDialog() != view || a.isLocked() || ctx.Err() != nil {
				return
			}
			if failure != nil {
				msg.SetText(a.trf("无法重新验证主机：%s", failure.Error())).TextColor(a.cfg.colorTheme().Danger)
				return
			}
			msg.SetText(a.tr("请核对服务器当前指纹，再确认是否替换所选记录。"))
			for _, address := range addresses {
				details.Append(ui.Text(address).Bold().Clip().Tooltip(address))
				for _, entry := range rows {
					if entry.Address == address {
						details.Append(ui.WrappedText(a.trf("已保存：%s %s", entry.Type, entry.Fingerprint)).Muted().SelectableText().FillWidth())
					}
				}
				key := keys[address]
				details.Append(ui.WrappedText(a.trf("当前：%s %s", key.Type(), ssh.FingerprintSHA256(key))).SelectableText().FillWidth(), ui.Separator())
			}
			results.Hidden(false)
			save.Hidden(false).OnClick(func() {
				err := sshconn.EditKnownHosts(file, rows, keys)
				a.doc.CloseDialog()
				updated(err)
			})
		})
	}()
}
