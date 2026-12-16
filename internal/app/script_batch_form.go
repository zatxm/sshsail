package app

import (
	"context"
	"net"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func scriptBatchHostLabel(p Profile) string {
	address := p.Address
	if p.Port != 0 && p.Port != 22 {
		address = net.JoinHostPort(address, strconv.Itoa(p.Port))
	}
	if p.User != "" {
		address = p.User + "@" + address
	}
	return p.Name + " · " + address
}

func batchScriptHosts(hosts []Profile) []Profile {
	available := make([]Profile, 0, len(hosts))
	for _, p := range hosts {
		if (p.Protocol == "SSH" || p.Protocol == "Mosh") && !p.InteractiveOnly {
			available = append(available, p)
		}
	}
	return available
}

func (a *workspace) pickScriptBatch(s snippet) {
	if a.isLocked() {
		return
	}
	if strings.TrimSpace(s.Command) == "" {
		a.notice("请输入脚本")
		return
	}
	if b := a.scriptBatch; b != nil && b.running {
		a.setScriptPaneVisible(true)
		return
	}
	if a.scriptPanel != nil && a.scriptPanel.run.cancel != nil {
		a.notice("请先结束正在运行的脚本")
		return
	}
	command := shellSnippetCommand(s.Command)
	if s.SelectFolder {
		command = shellSnippetFolderCommand(s.Command)
	}
	if len(command) > maxShellSnippetBytes {
		a.notice("脚本过长，无法在终端直接运行")
		return
	}

	ctx, cancel := context.WithCancel(a.ctx)
	var panel *ui.Element
	hosts := batchScriptHosts(a.cfg.Hosts)
	labels := make([]string, len(hosts))
	searchable := make([]string, len(hosts))
	for i, p := range hosts {
		labels[i] = scriptBatchHostLabel(p)
		searchable[i] = strings.ToLower(labels[i] + " " + p.Group + " " + p.Protocol)
	}
	var filtered []int
	selected := make(map[int]bool)
	search := ui.TextInput("").FloatingLabel(a.tr("搜索主机")).FillWidth()
	empty := ui.WrappedText("").Muted().FillWidth().Hidden(true)
	count := ui.Text("").Muted().Grow(1)
	message := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true).FillWidth()
	choose := ui.Button(a.tr("选择本地文件夹"), nil)
	localPath := ui.WrappedText("").Muted().SelectableText().FillWidth().Hidden(true)
	destination := ui.TextInput("").FloatingLabel(a.tr("远端接收目录")).FillWidth()
	runLabel := "批量运行"
	if s.SelectFolder {
		runLabel = "上传并运行"
	}
	run := ui.PrimaryButton(a.tr(runLabel), nil)
	all := ui.Checkbox(a.tr("选择所有匹配主机"), false)
	var folder string
	var inspectCancel context.CancelFunc
	update := func() {
		count.SetText(a.trf("已选%d台主机", len(selected)))
		allChecked := len(filtered) != 0
		for _, i := range filtered {
			if !selected[i] {
				allChecked = false
				break
			}
		}
		all.SetChecked(allChecked).Disabled(len(filtered) == 0)
		run.Disabled(len(selected) == 0 || s.SelectFolder && (folder == "" || !validScriptDestination(destination.Text())))
	}
	list := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: 36}, func(index int) *ui.Element {
		i := filtered[index]
		p := hosts[i]
		check := ui.Checkbox(labels[i], selected[i]).Tooltip(labels[i]).Grow(1)
		check.OnToggle(func(on bool) {
			if on {
				selected[i] = true
			} else {
				delete(selected, i)
			}
			update()
		})
		return ui.Row(check, ui.Text(p.Protocol).Muted().FontSize(12)).AlignItems(ui.Center).Gap(8).Padding(0, 8).Height(36).FillWidth()
	})
	list.Element.Height(180).FillWidth().Border(a.cfg.colorTheme().Border).Radius(8)
	filter := func() {
		filtered = filtered[:0]
		terms := strings.Fields(strings.ToLower(search.Text()))
		for i, value := range searchable {
			match := true
			for _, term := range terms {
				if !strings.Contains(value, term) {
					match = false
					break
				}
			}
			if match {
				filtered = append(filtered, i)
			}
		}
		emptyText := "未找到匹配项"
		if len(hosts) == 0 {
			emptyText = "没有可用于脚本批量运行的SSH或Mosh主机"
		}
		empty.SetText(a.tr(emptyText)).Hidden(len(filtered) != 0)
		list.Element.Hidden(len(filtered) == 0)
		list.SetCount(len(filtered), false).Refresh()
		if len(filtered) > 0 {
			list.ScrollTo(0)
		}
		update()
	}
	all.OnToggle(func(on bool) {
		for _, i := range filtered {
			if on {
				selected[i] = true
			} else {
				delete(selected, i)
			}
		}
		list.Refresh()
		update()
	})
	clearSelection := ui.Button(a.tr("清空选择"), func() {
		clear(selected)
		list.Refresh()
		update()
	})
	search.OnChange(func(string) { filter() })
	form := ui.Column(
		ui.WrappedText(s.Name).Bold().FillWidth(),
		ui.WrappedText(a.tr("按列表顺序逐台运行，单台失败后继续。")).Muted().FillWidth(),
		search, ui.Row(all, count, clearSelection).Gap(6).AlignItems(ui.Center).FillWidth(), empty, list.Element,
	).Gap(9).FillWidth()
	selectFolder := func(local string) {
		if inspectCancel != nil {
			inspectCancel()
		}
		folder = ""
		inspectCtx, stop := context.WithCancel(ctx)
		inspectCancel = stop
		choose.Busy(true).Disabled(true)
		localPath.SetText(local).Hidden(false)
		message.Hidden(true)
		update()
		go func() {
			files, bytes, err := inspectScriptFolder(inspectCtx, local, true)
			a.post(func() {
				if inspectCtx.Err() != nil {
					return
				}
				stop()
				inspectCancel = nil
				choose.Busy(false).Disabled(false)
				if err != nil {
					message.SetText(a.trf("无法读取文件夹：%s", a.tr(err.Error()))).Hidden(false)
				} else {
					folder = local
					localPath.SetText(local + " · " + a.trf("%d 个文件 · %s", files, sizeText(bytes)))
					if destination.Text() == "" {
						name := filepath.Base(local)
						if !validScriptDestination(name) {
							name = "upload"
						}
						destination.SetText(name)
					}
				}
				update()
			})
		}()
	}
	if s.SelectFolder {
		choose.OnClick(func() {
			start := folder
			if start == "" {
				start = s.LocalFolder
			}
			a.chooseScriptFolder(start, selectFolder)
		})
		destination.OnChange(func(string) { update() })
		form.Append(choose, localPath, destination,
			ui.WrappedText(a.tr("相对路径以远端登录目录为准")).Muted().FontSize(12).FillWidth())
	}
	form.Append(message)
	run.OnClick(func() {
		if len(selected) == 0 || a.currentDialog() != panel || a.isLocked() {
			return
		}
		if a.scriptPanel != nil && a.scriptPanel.run.cancel != nil {
			message.SetText(a.tr("请先结束正在运行的脚本")).Hidden(false)
			return
		}
		remote := ""
		if s.SelectFolder {
			if folder == "" || !validScriptDestination(destination.Text()) {
				return
			}
			remote = path.Clean(destination.Text())
			if len(command)+1+len(shellQuote(remote)) > maxShellSnippetBytes {
				message.SetText(a.tr("脚本过长，无法在终端直接运行")).Hidden(false)
				return
			}
		}
		chosen := make([]Profile, 0, len(selected))
		for i, p := range hosts {
			if selected[i] {
				chosen = append(chosen, p)
			}
		}
		a.doc.CloseDialog()
		a.startScriptBatch(s.Name, s.Command, command, folder, remote, chosen)
	})
	actions := []*ui.Element{ui.Button(a.tr("取消"), a.doc.CloseDialog), run}
	if a.scriptBatch != nil {
		last := ui.Button(a.tr("查看上次结果"), func() {
			a.doc.CloseDialog()
			a.setScriptPaneVisible(true)
		})
		actions = append([]*ui.Element{last}, actions...)
	}
	panel = ui.Dialog(a.tr("选择批量运行的主机"), form, actions...).Width(560)
	filter()
	a.showDialog(panel, cancel)
	if s.SelectFolder && s.LocalFolder != "" {
		selectFolder(s.LocalFolder)
	}
}
