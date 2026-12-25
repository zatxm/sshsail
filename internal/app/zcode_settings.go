package app

import (
	"context"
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
		for _, agent := range a.cfg.ZCode.agents() {
			path := agent.path
			if path == "" {
				path = a.zCodePathStatus(agent)
			}
			invalid := agent.path == "" && a.cfg.ZCode.Paths[agent.program] != ""
			info := ui.Column(ui.Text(agent.name).Bold(), ui.Text(path).FontSize(13).Clip().FillWidth().TextColor(a.cfg.statusColor(invalid))).Gap(4).Grow(1)
			edit := iconButton("edit", a.trf("查找或选择 %s", agent.name), func() { a.zCodePath(agent) }).Tooltip("")
			summary := a.zSummary(a.cfg.ZCode.Defaults[agent.program])
			info.Append(ui.Text(summary).FontSize(12).Muted().FillWidth().Clip())
			gear := iconButton("settings", a.trf("配置%s", agent.name), func() { a.zCodeConfigure(agent, false, refresh) }).Tooltip("")
			rows = append(rows, ui.Row(info, edit, gear).Gap(10).Padding(10, 16).FillWidth())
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
		if maximum == zCacheMaxMinutes {
			input.Placeholder(a.tr("自动"))
			message = a.tr("请输入1到1440的整数或留空")
		}
		if maximum == zTokenMax {
			message = a.tr("请输入1到10亿的整数或留空")
		}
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
	shared := iconButton("folder", a.tr("打开共享技能目录"), func() {
		go func() {
			base, err := dataDirectory()
			dir := filepath.Join(base, "skills")
			if err == nil {
				err = os.MkdirAll(dir, 0700)
			}
			if err == nil {
				err = openDirectory(dir)
			}
			if err != nil {
				a.post(func() { a.noticeError(a.trf("无法打开文件夹：%s", err.Error())) })
			}
		}()
	})
	behavior := settingsCard(
		ui.Row(ui.Text(a.tr("默认项目目录")), directory, choose, clear).Gap(9).Padding(0, 16).Height(52).FillWidth(),
		ui.Row(ui.Column(ui.Text(a.tr("共享技能")), ui.WrappedText(a.tr("每个技能放在独立文件夹中，说明写入 SKILL.md。在对话里输入 $ 选择。")).Muted().FontSize(13).FillWidth()).Gap(4).Grow(1), shared).Gap(12).Padding(12, 16).FillWidth(),
		toggle("运行前确认", "确认项目目录和参与的CLI后再执行。", !cfg.SkipConfirmation, func(p *zCodePrefs, b bool) { p.SkipConfirmation = !b }),
		toggle("自动合并", "开启后，主助手自动处理子任务的文件冲突。关闭时，每次冲突都可选择自动或手动合并。", cfg.AutoMerge, func(p *zCodePrefs, b bool) { p.AutoMerge = b }),
		limit("最大并行数", "同时运行的子任务数，超出后排队。仅Git项目根目录支持并行。", cfg.parallel(), zCodeMaxCount, func(p *zCodePrefs, n int) { p.Parallel = new(n) }),
		limit("自动回报次数上限", "子任务完成后自动唤起主Agent的次数，追加要求后重新计数。", cfg.Reports, zCodeMaxCount, func(p *zCodePrefs, n int) { p.Reports = n }),
		limit("子会话数量上限", "每次任务可创建的子会话数，复用已有会话不重复计数。", cfg.Sessions, zCodeMaxCount, func(p *zCodePrefs, n int) { p.Sessions = n }),
		limit("单次任务Token上限", "按所有助手返回的输入和输出合计。达到上限后不再发起新调用，已发出的调用仍会完成。未返回用量的调用无法计入。", cfg.TokenLimit, zTokenMax, func(p *zCodePrefs, n int) { p.TokenLimit = n }),
		limit("缓存时间估算（分钟）", "主助手未报告缓存时长时，按此值估算倒计时。留空只显示已报告的时长。", cfg.CacheMinutes, zCacheMaxMinutes, func(p *zCodePrefs, n int) { p.CacheMinutes = n }),
		limit("单步超时（分钟）", "每次调用CLI的等待时长，留空不限制。", cfg.minutes(), zCodeMaxMinutes, func(p *zCodePrefs, n int) { p.Minutes = n }))
	description := ui.WrappedText(a.tr("请先安装并登录要使用的助手。点击铅笔选择程序，点击齿轮设置模型和权限。助手可能调用在线模型、读写文件和执行命令。")).Muted().FontSize(13).FillWidth()
	a.settingsContent("zcode-settings", "ZCode", a.settingsBackIcon(), a.zCodeEntry(false),
		settingsSection(a.tr("本机CLI"), ui.Column(description, paths).Gap(10).FillWidth()), behavior)
	a.preferences.resume = a.zCodeSettings
}

func (a *workspace) zCodePathStatus(agent zCodeAgent) string {
	if a.cfg.ZCode.Paths[agent.program] != "" {
		return a.tr("路径无效")
	}
	return a.tr("未设置")
}

func (a *workspace) zCodePath(agent zCodeAgent) {
	ctx, cancel := context.WithCancel(a.ctx)
	input := ui.TextInput(a.cfg.ZCode.Paths[agent.program]).FloatingLabel(a.tr("程序路径")).Placeholder(agent.program).Grow(1)
	msg := ui.WrappedText("").FillWidth().TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	selectFile := iconButton("folder", a.tr("选择程序"), func() {
		start, _ := os.UserHomeDir()
		if agent.path != "" {
			start = filepath.Dir(agent.path)
		}
		a.chooseFile(a.tr("选择程序"), a.tr("选择"), start, func(path string) { msg.Hidden(true); input.SetText(path) })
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
				msg.SetText(a.tr("这个路径不可用，请检查路径或重新选择程序。")).Hidden(false)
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
	input.OnChange(func(string) { msg.Hidden(true) }).OnSubmit(save)
	detect := iconButton("search", a.tr("自动查找"), nil)
	submit := ui.PrimaryButton(a.tr("保存"), save)
	var panel *ui.Element
	detect.OnClick(func() {
		before := input.Text()
		msg.Hidden(true)
		detect.Busy(true).Disabled(true)
		submit.Disabled(true)
		input.Disabled(true)
		selectFile.Disabled(true)
		apply := func(path string) {
			if ctx.Err() != nil || a.currentDialog() != panel {
				return
			}
			detect.Busy(false).Disabled(false)
			submit.Disabled(false)
			input.Disabled(false)
			selectFile.Disabled(false)
			if input.Text() != before {
				return
			}
			if path == "" {
				msg.SetText(a.tr("没有找到这个程序，请点击文件夹手动选择。")).Hidden(false)
				return
			}
			input.SetText(path)
		}
		if a.app == nil {
			apply(findZCodeCLI(ctx, agent.program))
			return
		}
		go func() {
			path := findZCodeCLI(ctx, agent.program)
			a.post(func() { apply(path) })
		}()
	})
	// Match the space the input reserves above its floating label.
	actions := ui.Row(selectFile, detect).Gap(2).Padding(10, 0, 0, 0)
	body := ui.Column(ui.Row(input, actions).Gap(6).FillWidth()).Gap(8).FillWidth()
	// Offer existing provider paths for explicit reuse. Never execute a path
	// restored by cloud sync automatically with access to a local project.
	paths := []string{""}
	names := []string{a.tr("使用已配置的程序")}
	for _, provider := range a.cfg.Providers {
		if cliPrograms[provider.Kind] == agent.program && filepath.IsAbs(provider.CLIPath) && !slices.Contains(paths, provider.CLIPath) {
			paths = append(paths, provider.CLIPath)
			names = append(names, provider.Name)
		}
	}
	if len(paths) > 1 {
		body.Append(ui.Select(names, 0).FillWidth().Label(names[0]).OnSelect(func(i int) {
			if i > 0 {
				msg.Hidden(true)
				input.SetText(paths[i])
			}
		}))
	}
	body.Append(msg)
	panel = ui.Dialog(a.trf("查找或选择 %s", agent.name), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), submit).Width(540)
	a.showDialog(panel, cancel)
}
