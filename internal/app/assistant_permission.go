package app

import "github.com/zatxm/fego/v26/ui"

func (a *workspace) chatPermission() int {
	if a.aiPermission != nil {
		return *a.aiPermission
	}
	return a.cfg.AI.permission()
}

func (a *workspace) chatPermissionButton() (*ui.Element, func()) {
	icon := func(i int) *ui.Element {
		palette := a.cfg.colorTheme()
		palette.Muted = []ui.Color{ui.RGB(13, 163, 78), ui.RGB(220, 126, 0), palette.Danger}[i]
		return sizedGlyph([]string{"shield-check", "eye", "unlock"}[i], 18, &palette)
	}
	button := ui.Row().Label(a.tr("本次对话权限")).Size(32, 32).Radius(16).Justify(ui.Center)
	last := -1
	update := func() {
		level := a.chatPermission()
		button.Hidden(a.aiGeneralChat)
		if level != last {
			last = level
			button.Children(icon(level)).Tooltip(a.tr(permissionNames[level]))
		}
	}
	a.bindChatPicker(button, 198, func() *ui.Element {
		theme := a.cfg.colorTheme()
		check := theme
		check.Muted = ui.RGB(47, 133, 246)
		hints := []string{"每次调用工具前都征求你的同意", "常规诊断自动执行，敏感操作询问", "直接执行，包括重启应用。删除主机仍需确认"}
		list := ui.Column().Gap(0).Padding(6).FillWidth()
		for i, name := range permissionNames {
			title := ui.Text(a.tr(name)).FontSize(14)
			hint := ui.WrappedText(a.tr(hints[i])).Muted().FontSize(12).FillWidth()
			if i == allowAll {
				title.TextColor(theme.Danger)
				hint.TextColor(theme.Danger)
			}
			mark := ui.Box().Size(16, 16)
			if i == a.chatPermission() {
				mark.Children(sizedGlyph("tick", 16, &check))
			}
			row := ui.Row(icon(i), ui.Column(title, hint).Gap(3).Grow(1), mark).Label(a.tr(name)).FillWidth().Height(62).Gap(8).Padding(0, 9).Radius(8)
			list.Append(row.OnClick(func() {
				a.aiPermission = new(i)
				a.closeChatPopup()
				update()
			}))
		}
		return list
	})
	return button, update
}
