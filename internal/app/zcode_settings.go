package app

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) pickZCodeFolder(dir string, chosen func(string)) {
	if dir != "" && !isZCodeDir(dir) {
		dir = ""
	}
	a.chooseScriptFolder(dir, chosen)
}

func (a *workspace) zCodeEntry(link bool) *ui.Element {
	enabled := ui.Switch("", a.cfg.ZCode.Enabled).Label(a.tr("启用ZCode"))
	enabled.OnToggle(func(on bool) {
		cfg := a.cfg
		cfg.ZCode.Enabled = on
		if !a.savePreferences(cfg) {
			enabled.SetChecked(!on)
		}
	})
	info := ui.Column(ui.Text("ZCode").Bold(), ui.WrappedText(a.tr("由主Agent协调本机CLI，共同完成项目任务。")).Muted().FontSize(13).FillWidth()).Gap(4).Grow(1)
	return settingsCard(ui.Row(glyph("terminal"), info, enabled, iconButton("settings", a.tr("ZCode设置"), a.zCodeSettings).Hidden(!link)).Padding(12, 16).Gap(10).FillWidth())
}

func zCodeNumber(text string, maximum int) (int, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	n, err := strconv.ParseUint(text, 10, 32)
	return int(n), err == nil && n > 0 && n <= uint64(maximum)
}

func (a *workspace) zCodeSettings() {
	cfg := a.cfg.ZCode
	update := func(fn func(*zCodePrefs)) bool {
		s := a.cfg
		fn(&s.ZCode)
		return a.savePreferences(s)
	}
	directory := ui.Text("").Muted().Clip().Grow(1)
	showDir := func() {
		d := a.cfg.ZCode.Directory
		if d == "" {
			d = a.tr("每次新对话时选择")
		}
		directory.SetText(d).Tooltip(d)
	}
	showDir()
	choose := iconButton("folder", a.tr("选择项目目录"), func() {
		a.pickZCodeFolder(a.cfg.ZCode.Directory, func(dir string) {
			if update(func(p *zCodePrefs) { p.Directory = dir }) {
				showDir()
			}
		})
	})
	clear := iconButton("reset", a.tr("清除默认目录"), func() {
		if update(func(p *zCodePrefs) { p.Directory = "" }) {
			showDir()
		}
	})
	paths := ui.Column().FillWidth()
	var refresh func()
	refresh = func() {
		rows := make([]*ui.Element, 0, len(zCodeCLIs))
		for _, agent := range a.zCodeAgents(refresh) {
			manual := a.cfg.ZCode.Paths[agent.program]
			path := agent.path
			status := a.tr("自动查找")
			if manual != "" {
				status = a.tr("自定义")
			}
			if agent.checking {
				path = a.tr("正在比较CLI版本…")
			} else if path == "" {
				path = a.tr("未找到")
				if manual != "" {
					path = manual
					status = a.tr("路径无效")
				}
			}
			info := ui.Column(ui.Text(agent.name).Bold(), ui.Text(path).FontSize(13).Clip().Tooltip(path).FillWidth().TextColor(a.cfg.statusColor(agent.path == "" && manual != ""))).Gap(4).Grow(1)
			edit := iconButton("edit", a.trf("设置%s路径", agent.name), func() { a.zCodePath(agent) })
			summary := a.zSummary(a.cfg.ZCode.Defaults[agent.program])
			info.Append(ui.Text(summary).Tooltip(summary).FontSize(12).Muted().FillWidth().Clip())
			gear := iconButton("settings", a.trf("配置%s", agent.name), func() { a.zCodeConfigure(agent, false, refresh) }).Disabled(agent.checking)
			rows = append(rows, ui.Row(info, ui.Text(status).Muted().FontSize(13), edit, gear).Gap(10).Padding(10, 16).FillWidth())
		}
		paths.Children(settingsCard(rows...))
	}
	refresh()
	toggle := func(title, desc string, on bool, change func(*zCodePrefs, bool)) *ui.Element {
		sw := ui.Switch("", on).Label(a.tr(title))
		sw.OnToggle(func(b bool) {
			if !update(func(p *zCodePrefs) { change(p, b) }) {
				sw.SetChecked(!b)
			}
		})
		return ui.Row(ui.Column(ui.Text(a.tr(title)), ui.WrappedText(a.tr(desc)).FillWidth().Muted().FontSize(13)).Gap(4).Grow(1), sw).Gap(12).Padding(12, 18).FillWidth()
	}
	limit := func(title, help string, current, maximum int, apply func(*zCodePrefs, int)) *ui.Element {
		value := func() string {
			if current == 0 {
				return ""
			}
			return strconv.Itoa(current)
		}
		input := ui.TextInput(value()).Placeholder(a.tr("不限制")).Width(130).Label(a.tr(title))
		message := a.tr("请输入1到100的整数或留空")
		if maximum == zCodeMaxMinutes {
			message = a.tr("请输入有效的正整数分钟数或留空")
		}
		warning := ui.WrappedText(message).FillWidth().FontSize(13).TextColor(a.cfg.colorTheme().Danger).Hidden(true)
		input.OnChange(func(text string) {
			n, valid := zCodeNumber(text, maximum)
			warning.Hidden(valid)
			if valid && n != current {
				if update(func(p *zCodePrefs) { apply(p, n) }) {
					current = n
				} else {
					input.SetText(value())
				}
			}
		}).OnSubmit(func() {
			input.SetText(value())
			warning.Hidden(true)
		})
		detail := ui.Column(ui.Text(a.tr(title)), ui.WrappedText(a.tr(help)).FillWidth().Muted().FontSize(13), warning).Gap(4).Grow(1)
		return ui.Row(detail, input).Gap(12).Padding(12, 18).FillWidth()
	}
	behavior := settingsCard(
		ui.Row(ui.Text(a.tr("默认项目目录")), directory, choose, clear).Gap(9).Padding(0, 16).Height(52).FillWidth(),
		toggle("运行前确认", "确认项目目录和参与的CLI后再执行。", !cfg.SkipConfirmation, func(p *zCodePrefs, b bool) { p.SkipConfirmation = !b }),
		limit("最大并行数", "同时运行的子任务数，超出后排队。仅Git项目根目录支持并行。", cfg.parallel(), zCodeMaxCount, func(p *zCodePrefs, n int) { p.Parallel = new(n) }),
		limit("自动回报次数上限", "子任务完成后自动唤起主Agent的次数，追加要求后重新计数。", cfg.Reports, zCodeMaxCount, func(p *zCodePrefs, n int) { p.Reports = n }),
		limit("子会话数量上限", "每次任务可创建的子会话数，复用已有会话不重复计数。", cfg.Sessions, zCodeMaxCount, func(p *zCodePrefs, n int) { p.Sessions = n }),
		limit("单步超时（分钟）", "每次调用CLI的等待时长，留空不限制。", cfg.minutes(), zCodeMaxMinutes, func(p *zCodePrefs, n int) { p.Minutes = n }))
	description := ui.WrappedText(a.tr("请先在终端登录。点击齿轮设置各CLI的模型、推理强度和权限。CLI可能调用在线模型、读写文件并执行命令。")).Muted().FontSize(13).FillWidth()
	a.settingsContent("zcode-settings", "ZCode", a.settingsBackIcon(), a.zCodeEntry(false),
		settingsSection(a.tr("本机CLI"), ui.Column(description, paths).Gap(10).FillWidth(), iconButton("refresh", a.tr("重新查找"), func() {
			a.zCodex = nil
			refresh()
			if a.zCodeMode && a.aiPaneOpen && a.aiCancel == nil {
				a.showChat()
			}
		})), behavior)
	a.preferences.resume = a.zCodeSettings
}

func (a *workspace) zCodePath(agent zCodeAgent) {
	input := ui.TextInput(a.cfg.ZCode.Paths[agent.program]).FloatingLabel(a.tr("CLI可执行文件")).Placeholder(agent.program).Grow(1)
	msg := ui.WrappedText("").FillWidth().TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	selectFile := iconButton("folder", a.tr("选择可执行文件"), func() {
		start, _ := os.UserHomeDir()
		if agent.path != "" {
			start = filepath.Dir(agent.path)
		}
		a.chooseFile(a.tr("选择可执行文件"), a.tr("选择"), start, func(path string) { input.SetText(path) })
	})
	save := func() {
		path := strings.TrimSpace(input.Text())
		if path != "" {
			if filepath.IsAbs(path) {
				path = zCodeExecutable(path)
			} else {
				path = ""
			}
			if path == "" {
				msg.SetText(a.tr("请输入可执行文件的绝对路径")).Hidden(false)
				return
			}
		}
		s := a.cfg
		s.ZCode.Paths = maps.Clone(s.ZCode.Paths)
		if path == "" {
			delete(s.ZCode.Paths, agent.program)
		} else {
			if s.ZCode.Paths == nil {
				s.ZCode.Paths = make(map[string]string)
			}
			s.ZCode.Paths[agent.program] = path
		}
		if a.savePreferences(s) {
			a.doc.CloseDialog()
			a.zCodeSettings()
		}
	}
	input.OnSubmit(save)
	body := ui.Column(ui.Row(input, selectFile).Gap(6).FillWidth(), ui.WrappedText(a.tr("留空自动查找，仅保存在本机。")).Muted().FontSize(13)).Gap(8).FillWidth()
	// Offer existing provider paths for explicit reuse. Never execute a path
	// restored by cloud sync automatically with access to a local project.
	paths := []string{""}
	names := []string{a.tr("从服务商选择路径")}
	for _, provider := range a.cfg.Providers {
		if cliPrograms[provider.Kind] == agent.program && filepath.IsAbs(provider.CLIPath) && !slices.Contains(paths, provider.CLIPath) {
			paths = append(paths, provider.CLIPath)
			names = append(names, provider.Name)
		}
	}
	if len(paths) > 1 {
		body.Append(ui.Select(names, 0).FillWidth().Label(names[0]).OnSelect(func(i int) {
			if i > 0 {
				input.SetText(paths[i])
			}
		}))
	}
	body.Append(msg)
	a.showDialog(ui.Dialog(a.trf("设置%s路径", agent.name), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(520), nil)
}
