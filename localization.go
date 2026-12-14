package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/zatxm/fego/v26/ui"
)

type connectionLocale struct{}

func (a *workspace) connectionContext() context.Context {
	return context.WithValue(a.ctx, connectionLocale{}, a.cfg.language())
}

func connectionText(ctx context.Context, message string) string {
	language, _ := ctx.Value(connectionLocale{}).(string)
	return localize(language, message)
}

//go:embed locales.json
var localeData []byte

var translations = func() map[string][2]string {
	var result map[string][2]string
	if err := json.Unmarshal(localeData, &result); err != nil {
		panic(err)
	}
	return result
}()

func (s Settings) language() string {
	switch s.Language {
	case "zh-TW", "en":
		return s.Language
	default:
		return "zh-CN"
	}
}

func (a *workspace) tr(message string) string {
	return localize(a.cfg.Language, message)
}

func localize(language, message string) string {
	if language == "en" || language == "zh-TW" {
		i := 0
		if language == "zh-TW" {
			i = 1
		}
		if translated := translations[message][i]; translated != "" {
			return translated
		}
	}
	return message
}

func (a *workspace) trf(message string, args ...any) string {
	return fmt.Sprintf(a.tr(message), args...)
}

func (a *workspace) trOptions(options []string) []string {
	out := make([]string, len(options))
	for i, option := range options {
		out[i] = a.tr(option)
	}
	return out
}

func (a *workspace) keysSectionLabel() string {
	if a.cfg.language() == "en" {
		return "Keys"
	}
	return a.tr("密钥")
}

func (a *workspace) relabelNavigation() {
	for _, item := range []struct {
		element *ui.Element
		label   string
	}{
		{a.hostsNav, "主机"}, {a.snippetsNav, "指令集"}, {a.notesNav, "笔记"}, {a.restartNav, "重启应用"}, {a.lockNav, "锁定工作区"}, {a.aiNav, "AI"}, {a.settingsNav, "设置"},
		{a.toolboxNav, "工具箱"},
	} {
		label := a.tr(item.label)
		item.element.Label(label).Tooltip(label)
	}
	keys := a.keysSectionLabel()
	a.keychainNav.Label(keys).Tooltip(keys)
	if p := a.toolbox; p != nil {
		p.content = nil
		clear(p.panels[:])
	}
	a.footer.Label(a.tr("操作栏"))
	if a.controlTitle != nil {
		a.controlTitle.SetText(a.tr("控制面板"))
		a.controlClose.Label(a.tr("关闭控制面板"))
		a.controlCollapse.Label(a.tr("全部折叠")).Tooltip(a.tr("全部折叠"))
	}
}
