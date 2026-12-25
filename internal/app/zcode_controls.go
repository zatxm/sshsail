package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) zEffortLabel(level string) string {
	labels := map[string]string{"": "CLI默认", "off": "关闭", "minimal": "极低", "low": "低", "medium": "中", "high": "高", "xhigh": "极高", "max": "最高"}
	if label, ok := labels[strings.ToLower(level)]; ok {
		return a.tr(label)
	}
	return level
}
func (a *workspace) zSummary(o zCodeOptions) string {
	name := o.Model
	if name == "" {
		name = a.tr("CLI默认")
	}
	if o.Effort != "" {
		name += " · " + a.zEffortLabel(o.Effort)
	}
	if o.Permission >= zAsk && o.Permission <= zFull {
		name += " · " + a.tr(zPermissionNames[o.Permission])
	}
	if o.UseProxy {
		name += " · " + a.tr("代理")
	}
	return name
}

// The settings page and chat share controls. Only the settings page can
// update device defaults. Temporary overrides never enter savedChat.
func (a *workspace) zCodeConfigure(agent zCodeAgent, chat bool, changed func()) {
	id := agent.program
	agent.proxyURL = a.cfg.ProxyURL
	opts := a.cfg.ZCode.Defaults[id]
	title := agent.name + " · " + a.tr("默认设置")
	if chat {
		opts = a.cfg.ZCode.options(id, a.zCode.overrides)
		title = agent.name + " · " + a.tr("当前对话")
	}
	if opts.Permission < zAsk || opts.Permission > zFull {
		opts.Permission = zAsk
	}
	theme := a.cfg.colorTheme()
	var catalog zCodeCatalog
	ctx, cancel := context.WithCancel(a.ctx)
	var panel *ui.Element
	var stop context.CancelFunc
	models := ui.Column().Grow(1).FillWidth()
	effort := ui.Column().FillWidth()
	status := ui.WrappedText("").FontSize(12).FillWidth().Hidden(true)
	message := ui.WrappedText("").TextColor(theme.Danger).FillWidth().Hidden(true)
	worker := zCodeOptions{Model: opts.WorkerModel, Effort: opts.WorkerEffort}
	selected := &opts
	manual := ui.TextInput(selected.Model).FloatingLabel(a.tr("模型ID")).FillWidth().Hidden(true)
	showEffort := func() {
		model := selected.Model
		if selected == &worker && model == "" {
			effort.Children().Hidden(true)
			return
		}
		if model == "" {
			model = catalog.current
		}
		levels, listed := catalog.efforts[model]
		levels = slices.Clone(levels)
		customLevels := id == "codex" && selected.Model != "" && !listed
		if customLevels {
			// Custom provider IDs need not occur in model/list. Offer manual
			// overrides without presenting them as advertised capabilities.
			levels = []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
		}
		if selected.Effort != "" && !slices.Contains(levels, selected.Effort) {
			levels = append(levels, selected.Effort)
		}
		effort.Children().Hidden(len(levels) == 0)
		if len(levels) == 0 {
			return
		}
		levels = append([]string{""}, levels...)
		labels := make([]string, len(levels))
		for i, level := range levels {
			labels[i] = a.zEffortLabel(level)
		}
		choice := ui.Select(labels, slices.Index(levels, selected.Effort)).FloatingLabel(a.tr("推理强度")).FillWidth()
		choice.OnSelect(func(i int) { selected.Effort = levels[i] })
		effort.Append(choice)
		if customLevels && len(catalog.models) > 0 {
			effort.Gap(5).Append(ui.WrappedText(a.tr("自定义模型支持的推理强度以CLI为准。")).Muted().FontSize(12).FillWidth())
		}
	}
	manual.OnChange(func(text string) {
		model := strings.TrimSpace(text)
		if selected.Model != model {
			selected.Model = model
			selected.Effort = ""
			showEffort()
		}
	})
	refresh := iconButton("refresh", a.tr("刷新模型"), nil).Disabled(agent.path == "")
	var load, showPermissions func()
	custom := false
	showModels := func() {
		first := a.tr("CLI默认")
		if selected == &worker {
			first = a.tr("沿用此CLI的主Agent设置")
		}
		names := append([]string{first}, catalog.models...)
		index := 0
		if selected.Model != "" {
			index = slices.Index(catalog.models, selected.Model) + 1
			if index == 0 {
				index = len(names)
				names = append(names, selected.Model)
			}
		}
		if custom {
			index = len(names)
		}
		names = append(names, a.tr("自定义"))
		picker := ui.Select(names, index).FloatingLabel(a.tr("模型")).FillWidth()
		picker.OnSelect(func(i int) {
			previous := selected.Model
			custom = i == len(names)-1
			manual.Hidden(!custom)
			switch {
			case custom:
				manual.SetText(selected.Model)
			case i == 0:
				selected.Model = ""
			default:
				selected.Model = names[i]
			}
			if selected.Model != previous {
				selected.Effort = ""
			}
			showEffort()
			// ACP and Pi expose reasoning choices only for the active model.
			if !custom && id != "codex" && id != "claude" && agent.path != "" {
				load()
			}
		})
		models.Children(picker)
		showEffort()
	}
	load = func() {
		if stop != nil {
			stop()
		}
		if _, err := selectedProxy(opts.UseProxy, agent.proxyURL); err != nil {
			refresh.Busy(false).Disabled(agent.path == "")
			status.SetText(a.tr(err.Error())).TextColor(theme.Danger).Hidden(false)
			return
		}
		request, abort := context.WithCancel(ctx)
		stop = abort
		refresh.Busy(true).Disabled(true)
		status.SetText(a.tr("正在读取模型…")).TextColor(theme.Muted).Hidden(false)
		probe := agent
		probe.options = opts
		probe.options.Model, probe.options.Effort = selected.Model, selected.Effort
		go func() {
			result, err := probe.catalog(request)
			if request.Err() != nil {
				return
			}
			a.post(func() {
				if request.Err() != nil || a.currentDialog() != panel {
					return
				}
				refresh.Busy(false).Disabled(false)
				if err != nil {
					message := "未能读取模型，可使用CLI默认值或手动填写模型ID。"
					if err == errZLogin || err == errZModels {
						message = err.Error()
					}
					status.SetText(a.tr(message)).TextColor(theme.Danger)
					return
				}
				status.Hidden(true)
				catalog = result
				showModels()
				showPermissions()
			})
		}()
	}
	refresh.OnClick(load)
	showModels()
	role := ui.Segmented(a.trOptions([]string{"主Agent模型", "协作Agent模型"}), 0).OnSelect(func(i int) {
		if stop != nil {
			stop()
		}
		selected = &opts
		if i == 1 {
			selected = &worker
		}
		custom = false
		manual.Hidden(true).SetText(selected.Model)
		status.Hidden(true)
		message.Hidden(true)
		showModels()
		if agent.path != "" {
			load()
		}
	}).Width(416)
	permissionSlot := ui.Column().FillWidth()
	showPermissions = func() {
		permissions := []zPermission{zAsk, zEdit}
		if id == "claude" || id == "codex" || catalog.auto || id == "agy" && opts.Permission == zAuto {
			permissions = append(permissions, zAuto)
		}
		permissions = append(permissions, zFull)
		if !slices.Contains(permissions, opts.Permission) {
			opts.Permission = zAsk
		}
		labels := make([]string, len(permissions))
		for i, v := range permissions {
			labels[i] = a.tr(zPermissionNames[v])
		}
		permission := ui.Select(labels, slices.Index(permissions, opts.Permission)).FloatingLabel(a.tr("权限")).FillWidth()
		hint := ui.WrappedText("").FillWidth().FontSize(13)
		setHint := func() {
			text := [...]string{"CLI请求授权时，在对话中询问。", "自动接受文件编辑，其他授权请求仍会询问。", "由CLI自动审核操作，仍需确认时在对话中询问。", "自动允许所有授权请求，可能修改项目外的文件或执行命令。"}
			hint.SetText(a.tr(text[opts.Permission])).TextColor(a.cfg.statusColor(opts.Permission == zFull))
		}
		setHint()
		permission.OnSelect(func(i int) { opts.Permission = permissions[i]; setHint() })
		permissionSlot.Children(permission, hint).Gap(8)
	}
	showPermissions()
	proxy := ui.Switch(a.tr("代理"), opts.UseProxy)
	proxy.OnToggle(func(on bool) {
		opts.UseProxy = on
		message.Hidden(true)
		if agent.path != "" {
			load()
		}
	})
	body := ui.Column(role, ui.Row(models, refresh).Gap(6).FillWidth(), manual, status, effort, permissionSlot,
		ui.WrappedText(a.tr("协作Agent的权限受主Agent限制。")).Muted().FontSize(12).FillWidth(), proxy, message).Gap(10).FillWidth()
	save := func() {
		if _, err := selectedProxy(opts.UseProxy, agent.proxyURL); err != nil {
			message.SetText(a.tr(err.Error())).Hidden(false)
			return
		}
		opts.WorkerModel, opts.WorkerEffort = worker.Model, worker.Effort
		agent.options = opts
		if err := agent.validate(); err != nil {
			message.SetText(a.tr(err.Error())).Hidden(false)
			return
		}
		if chat {
			if a.zCode.overrides == nil {
				a.zCode.overrides = map[string]zCodeOptions{}
			}
			a.zCode.overrides[id] = opts
		} else {
			cfg := a.cfg
			cfg.ZCode.Defaults = maps.Clone(cfg.ZCode.Defaults)
			if cfg.ZCode.Defaults == nil {
				cfg.ZCode.Defaults = map[string]zCodeOptions{}
			}
			if opts == (zCodeOptions{}) {
				delete(cfg.ZCode.Defaults, id)
			} else {
				cfg.ZCode.Defaults[id] = opts
			}
			if !a.savePreferences(cfg) {
				return
			}
		}
		a.doc.CloseDialog()
		changed()
	}
	var buttons []*ui.Element
	if _, exists := a.zCode.overrides[id]; chat && exists {
		buttons = append(buttons, ui.Button(a.tr("跟随默认设置"), func() {
			delete(a.zCode.overrides, id)
			a.doc.CloseDialog()
			changed()
		}))
	}
	buttons = append(buttons, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save))
	panel = ui.Dialog(title, body, buttons...).Width(470)
	a.showDialog(panel, cancel)
	if agent.path != "" {
		load()
	}
}

func (a *workspace) zCodeApprovalCard(slot *ui.Element, generation uint64) *zCodeApprovals {
	var active chan zDecision
	return newZCodeApprovals(func(ctx context.Context, r zCodeRequest) zDecision {
		answer := make(chan zDecision, 1)
		a.post(func() {
			if ctx.Err() != nil || generation != a.aiGeneration || !a.aiPaneOpen || a.isLocked() {
				answer <- zDeny
				return
			}
			active = answer
			choose := func(v zDecision) func() {
				return func() {
					if active != answer {
						return
					}
					active = nil
					slot.Children().Hidden(true)
					answer <- v
				}
			}
			theme := a.cfg.colorTheme()
			if r.Merge != "" {
				a.zCodeMergeCard(slot, r, choose)
				return
			}
			label := r.Agent + " · " + a.tr("请求授权")
			if r.Session > 0 {
				label += a.trf(" · 子会话%d", r.Session)
			}
			detail := r.Directory + "\n" + r.Tool + "\n" + r.Detail
			if !a.cfg.AI.ShowSecrets {
				detail = redactSensitive(detail)
			}
			actions := ui.Row(ui.Button(a.tr("拒绝"), choose(zDeny)).Grow(1),
				ui.Button(a.tr("始终允许"), choose(zAlways)).Grow(1).Disabled(r.Detail == ""),
				ui.PrimaryButton(a.tr("允许一次"), choose(zOnce)).Grow(1)).Gap(6).FillWidth()
			slot.Children(ui.Text(label).Bold().FillWidth().Clip(),
				ui.ScrollView(ui.WrappedText(detail).SelectableText().FontSize(13).FillWidth()).FillWidth().Height(84),
				ui.WrappedText(a.tr("始终允许仅对本次任务中该会话的相同操作生效。")).Muted().FontSize(12).FillWidth(),
				actions).Gap(7).Padding(10).Radius(12).Border(theme.Border).Background(theme.Raised).Hidden(false)
		})
		select {
		case decision := <-answer:
			return decision
		case <-ctx.Done():
			a.post(func() {
				if active == answer {
					active = nil
					slot.Children().Hidden(true)
				}
			})
			return zDeny
		}
	})
}

func (a *workspace) zCodeMergeCard(slot *ui.Element, r zCodeRequest, choose func(zDecision) func()) {
	theme := a.cfg.colorTheme()
	title := a.tr("待合并文件") + " · " + r.Agent + a.trf(" · 子会话%d", r.Session)
	help := a.tr("仅对本次冲突生效。自动合并由主助手处理。")
	left, right := a.tr("手动合并"), a.tr("自动合并")
	header := ui.Row(ui.Text(title).Bold().Grow(1).Clip()).FillWidth()
	if r.Merge == "manual" {
		left, right = a.tr("稍后处理"), a.tr("完成合并")
		help = a.tr("在临时工作树中编辑并保存冲突文件，然后点击完成合并。稍后处理会保留补丁。")
		header.Append(iconButton("folder", a.tr("打开临时工作树"), func() {
			go func() {
				if err := openDirectory(r.Directory); err != nil {
					a.post(func() { a.noticeError(a.trf("无法打开文件夹：%s", err.Error())) })
				}
			}()
		}))
	}
	detail := r.Detail
	if !a.cfg.AI.ShowSecrets {
		detail = redactSensitive(detail)
	}
	slot.Children(header,
		ui.ScrollView(ui.WrappedText(detail).SelectableText().FontSize(13).FillWidth()).FillWidth().Height(78),
		ui.WrappedText(help).Muted().FontSize(12).FillWidth(),
		ui.Row(ui.Button(left, choose(zManual)).Grow(1), ui.PrimaryButton(right, choose(zOnce)).Grow(1)).Gap(6).FillWidth(),
	).Gap(7).Padding(10).Radius(12).Border(theme.Border).Background(theme.Raised).Hidden(false)
}
