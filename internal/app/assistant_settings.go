package app

import (
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (s Settings) defaultAIProvider() string {
	first := ""
	for _, p := range s.Providers {
		if p.ID != "" && p.ID == s.AI.DefaultProvider {
			return p.ID
		}
		if first == "" && !p.Disabled {
			first = p.ID
		}
	}
	if first == "" && len(s.Providers) > 0 {
		return s.Providers[0].ID
	}
	return first
}

func (s Settings) assistantAvailable() bool {
	return s.ZCode.Enabled || slices.ContainsFunc(s.Providers, func(p aiProvider) bool { return !p.Disabled })
}

func (a *workspace) aiSettings() {
	a.aiOpenAction = iconButton("ai", a.tr("打开AI"), a.assistant)
	a.updateAssistantEntries()
	list := ui.Column().Gap(8).FillWidth()
	const pageSize = 8
	var render func(int)
	render = func(page int) {
		providers := a.cfg.Providers
		pages := (len(providers) + pageSize - 1) / pageSize
		page = max(1, min(page, pages))
		a.aiProviderPage = page
		if pages == 0 {
			list.Children(settingsCard(ui.Box(ui.Text(a.tr("暂无记录")).Muted()).Height(68).Center().FillWidth()))
			return
		}
		start := (page - 1) * pageSize
		selected := a.cfg.defaultAIProvider()
		var rows []*ui.Element
		for i := start; i < min(start+pageSize, len(providers)); i++ {
			p := providers[i]
			var title []*ui.Element
			if p.ID == selected {
				title = append(title, ui.Badge(a.tr("默认")))
			}
			title = append(title, ui.WrappedText(p.Name).Bold())
			details := []string{p.Kind}
			if p.Kind == "OpenAI" {
				format := p.Format
				if format == "" {
					format = "Chat Completions"
				}
				details = []string{a.tr("OpenAI兼容"), format}
			}
			if u, err := endpointURL(p.Endpoint); err == nil {
				u.RawQuery, u.ForceQuery = "", false
				details = append(details, u.String())
			}
			model := p.defaultModel()
			if model == "" {
				model = a.tr("尚未设置模型")
			}
			info := ui.Column(ui.Row(title...).Gap(8).FillWidth(), ui.WrappedText(strings.Join(details, " · ")).Muted(), ui.WrappedText(a.trf("默认模型：%s", model)).Muted()).Gap(4).Grow(1)
			enabled := ui.Switch("", !p.Disabled).Label(a.tr("启用服务商"))
			enabled.OnToggle(func(on bool) {
				if a.changeProvider(p.ID, func(v *aiProvider) { v.Disabled = !on }) {
					render(page)
				} else {
					enabled.SetChecked(!p.Disabled)
				}
			})
			var more *ui.Element
			more = iconButton("more", a.tr("更多"), func() {
				r := more.Bounds()
				a.doc.ContextMenu(more, r.X, r.Y+r.H,
					ui.MenuItem{Label: a.tr("修改"), Action: func() { a.modelForm(i) }},
					ui.MenuItem{Label: a.tr("模型"), Action: func() { a.modelCatalog(p.ID) }},
					ui.MenuItem{Label: a.tr("设置默认"), Disabled: p.ID == a.cfg.defaultAIProvider(), Action: func() {
						cfg := a.cfg
						cfg.AI.DefaultProvider = p.ID
						if a.savePreferences(cfg) {
							render(page)
						}
					}},
					ui.MenuItem{Label: a.tr("删除"), Action: func() { a.deleteAIProvider(p) }},
				)
			})
			rows = append(rows, ui.Row(info, enabled, more).AlignItems(ui.Start).Padding(12, 16).Gap(10).FillWidth())
		}
		list.Children(settingsCard(rows...), listPagination(page, pages, len(providers), render))
	}
	render(a.aiProviderPage)
	importButton := iconButton("import", a.tr("导入服务商"), nil)
	importButton.OnClick(func() { a.importProvider(importButton) })
	section := settingsSection(a.tr("服务商"), list, a.aiOpenAction, iconButton("plus", a.tr("添加服务商"), func() { a.modelForm(-1) }), importButton)
	mcp := settingsCard(a.settingsLink("mcp", "MCP", a.mcpPage))
	a.settingsContent("ai-settings", a.tr("AI"), a.settingsBackIcon(), section, a.zCodeEntry(true), a.aiBehavior(), mcp)
	a.preferences.resume = a.aiSettings
}

func (a *workspace) deleteAIProvider(p aiProvider) {
	a.showDialog(a.deleteDialog(a.trf("服务商「%s」", p.Name), nil, a.deleteButton(func() {
		cfg := a.cfg
		cfg.Providers = slices.DeleteFunc(slices.Clone(cfg.Providers), func(v aiProvider) bool { return v.ID == p.ID })
		if a.savePreferences(cfg) {
			if p.KeyRef != "" {
				_ = credentials.Delete(p.KeyRef)
			}
			a.doc.CloseDialog()
			a.aiSettings()
		}
	})), nil)
}
