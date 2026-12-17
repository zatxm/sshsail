package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
)

// Only expose presentation and behavior preferences. Never serialize Settings,
// which also holds profiles, credentials and the assistant's own permissions.
type assistantPreference struct {
	label   string
	options map[string]string
	read    func(Settings) string
	write   func(*Settings, string)
}

var preferenceTools = sync.OnceValue(func() map[string]assistantPreference {
	themes := make(map[string]string, len(appThemes))
	for _, t := range appThemes {
		themes[t.id] = t.label
	}
	palettes := map[string]string{"SshSail": "SshSail"}
	for _, p := range terminalPalettes() {
		palettes[p.name] = p.name
	}
	toggle := map[string]string{"on": "已启用", "off": "已禁用"}
	onOff := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	spacingPreference := func(label string, field func(*terminalDisplay) *int) assistantPreference {
		values := make(map[string]string)
		steps := make(map[string]int)
		format := func(step int) string { return fmt.Sprintf("%.1f", float64(step)/10) }
		for i := 10; i <= 20; i++ {
			value := format(i)
			values[value] = value
			steps[value] = i
		}
		return assistantPreference{label, values, func(s Settings) string {
			return format(spacing(*field(&s.Terminal)))
		}, func(s *Settings, v string) { *field(&s.Terminal) = steps[v] }}
	}
	return map[string]assistantPreference{
		"line_spacing":   spacingPreference("行间距", func(d *terminalDisplay) *int { return &d.LineSpacing }),
		"column_spacing": spacingPreference("列间距", func(d *terminalDisplay) *int { return &d.ColumnSpacing }),
		"text_blink": {"闪烁文本", map[string]string{"never": "从不", "focused": "已聚焦", "unfocused": "未聚焦", "always": "始终"}, func(s Settings) string {
			if s.Terminal.TextBlink == "" {
				return "always"
			}
			return s.Terminal.TextBlink
		}, func(s *Settings, v string) {
			if v == "always" {
				v = ""
			}
			s.Terminal.TextBlink = v
		}},
		"theme":              {"主题", themes, func(s Settings) string { return appThemes[themeIndex(s.Theme)].id }, func(s *Settings, v string) { s.Theme = v }},
		"language":           {"语言", map[string]string{"zh-CN": "简体中文", "zh-TW": "繁體中文", "en": "English"}, Settings.language, func(s *Settings, v string) { s.Language = v }},
		"startup_window":     {"启动后窗口", map[string]string{"maximized": "最大化", "last": "上次关闭", "default": "默认"}, Settings.windowMode, func(s *Settings, v string) { s.StartupWindow = v; s.Maximized = nil }},
		"command_completion": {"命令补全", toggle, func(s Settings) string { return onOff(s.Terminal.Completion) }, func(s *Settings, v string) { s.Terminal.Completion = v == "on" }},
		"auto_update":        {"自动更新", toggle, func(s Settings) string { return onOff(s.AutoCheckUpdates) }, func(s *Settings, v string) { s.AutoCheckUpdates = v == "on" }},
		"cursor_shape": {"光标形状", map[string]string{"block": "方块", "bar": "I形", "underline": "下划线"}, func(s Settings) string {
			if s.Terminal.CursorShape == "" {
				return "block"
			}
			return s.Terminal.CursorShape
		}, func(s *Settings, v string) {
			if v == "block" {
				v = ""
			}
			s.Terminal.CursorShape = v
		}},
		"cursor_blink": {"光标闪烁", map[string]string{"system": "跟随系统", "on": "已启用", "off": "已禁用"}, func(s Settings) string {
			if s.Terminal.CursorBlink == "" {
				return "system"
			}
			return s.Terminal.CursorBlink
		}, func(s *Settings, v string) {
			if v == "system" {
				v = ""
			}
			s.Terminal.CursorBlink = v
		}},
		"terminal_palette": {"调色板", palettes, func(s Settings) string {
			if s.Terminal.Palette == "" {
				return "SshSail"
			}
			return s.Terminal.Palette
		}, func(s *Settings, v string) {
			if v == "SshSail" {
				v = ""
			}
			s.Terminal.Palette = v
		}},
	}
})

func validPreference(key, value string) bool {
	_, ok := preferenceTools()[key].options[value]
	return ok
}

func assistantPreferences(s Settings) map[string]string {
	values := map[string]string{}
	for k, p := range preferenceTools() {
		values[k] = p.read(s)
	}
	return values
}

func preferenceSummary(lang string, changes map[string]string) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(changes)) {
		p := preferenceTools()[k]
		parts = append(parts, localize(lang, p.label)+" → "+localize(lang, p.options[changes[k]]))
	}
	return strings.Join(parts, " · ")
}

func (a *workspace) applyAssistantPreferences(changes map[string]string) (string, error) {
	prev := a.cfg
	next := prev
	if len(changes) == 0 {
		return "", errors.New("助手请求了不支持的工具")
	}
	for key, v := range changes {
		if !validPreference(key, v) {
			return "", errors.New("助手请求了不支持的工具")
		}
		preferenceTools()[key].write(&next, v)
	}
	if !a.savePreferences(next) {
		return "", errors.New("保存设置失败")
	}
	if prev.Theme != next.Theme {
		a.applyTheme()
	}
	if prev.Language != next.Language {
		a.refreshLanguage()
	}
	if prev.Theme != next.Theme || prev.Language != next.Language {
		a.refreshNav()
	}
	if prev.AutoCheckUpdates != next.AutoCheckUpdates {
		if next.AutoCheckUpdates {
			a.checkAppUpdate(true)
		} else {
			a.update.prompt = false
		}
	}
	// A hidden settings tab otherwise resumes with the old picker values.
	if p := a.preferences; p != nil {
		var rebuild func()
		switch p.page {
		case "general":
			rebuild = a.generalSettings
		case "terminal-settings":
			rebuild = a.terminalSettings
		case "settings":
			rebuild = a.settings
		}
		if rebuild != nil {
			if a.settingsVisible() {
				rebuild()
			} else {
				p.resume = rebuild
			}
		}
	}
	for k, v := range changes {
		if preferenceTools()[k].read(a.cfg) != v {
			return "", errors.New("保存设置失败")
		}
	}
	return a.trf("已应用：%s", preferenceSummary(a.cfg.Language, changes)), nil
}
