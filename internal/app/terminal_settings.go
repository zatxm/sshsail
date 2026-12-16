package app

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) saveDisplay(d terminalDisplay) bool {
	if d == a.cfg.Terminal {
		return true
	}
	s := a.cfg
	s.Terminal = d
	return a.savePreferences(s)
}

func (a *workspace) terminalSettings() {
	system := ui.Switch("", !a.cfg.Terminal.CustomFont).Label(a.tr("使用系统字体"))
	value := ui.Text("").Clip()
	custom := ui.Row().Gap(6)
	refreshFont := func() {
		f := a.termFace
		label := fmt.Sprintf("%s %g", strings.TrimSpace(f.family+" "+f.style), f.points)
		value.SetText(label).Tooltip(label)
		custom.Hidden(!a.cfg.Terminal.CustomFont)
	}
	custom.Children(value, iconButton("edit", a.tr("选择字体"), func() { a.terminalFontDialog(refreshFont) }).Size(28, 28))
	refreshFont()
	system.OnToggle(func(on bool) {
		d := a.cfg.Terminal
		d.CustomFont = !on
		a.saveDisplay(d)
		system.SetChecked(!a.cfg.Terminal.CustomFont)
		refreshFont()
	})
	systemLabel := ui.Text(a.tr("使用系统字体"))
	fontIcon := glyph("font")
	font := ui.Row(fontIcon, systemLabel, system, custom).Gap(8)
	choice := func(icon, label string, labels, ids []string, field func(*terminalDisplay) *string) *ui.Element {
		value := field(&a.cfg.Terminal)
		get := func() int { return max(0, slices.Index(ids, *value)) }
		picker := ui.Select(a.trOptions(labels), get()).Label(a.tr(label)).Width(144)
		picker.OnSelect(func(i int) {
			d := a.cfg.Terminal
			*field(&d) = ids[i]
			if !a.saveDisplay(d) {
				picker.SetSelected(get())
			}
		})
		return settingControl(icon, a.tr(label), picker)
	}
	text := choice("text-blink", "闪烁文本", []string{"从不", "已聚焦", "未聚焦", "始终"}, []string{"never", "focused", "unfocused", ""}, func(d *terminalDisplay) *string { return &d.TextBlink })
	shape := choice("caret", "光标形状", []string{"方块", "I形", "下划线"}, []string{"", "bar", "underline"}, func(d *terminalDisplay) *string { return &d.CursorShape })
	blink := choice("caret-blink", "光标闪烁", []string{"跟随系统", "已启用", "已禁用"}, []string{"", "on", "off"}, func(d *terminalDisplay) *string { return &d.CursorBlink })
	var layouts []func()
	line, fitLine := a.spacingRow(true)
	column, fitColumn := a.spacingRow(false)
	var fontRow *ui.Element
	var fontWidth float32
	pair := func(left, right *ui.Element) *ui.Element {
		row, layout := settingsPair(left, right, 54, 16)
		if left == font {
			fontRow = row
		}
		layouts = append(layouts, layout)
		return row
	}
	group := func(title string, rows ...*ui.Element) *ui.Element {
		return settingsSection(a.tr(title), settingsCard(rows...))
	}
	a.featurePage("terminal-settings", "终端", a.paletteSettings(),
		group("字体", pair(font, text), pair(line, column)),
		group("光标", pair(shape, blink)), a.commandCompletionSettings())
	a.preferences.pairLayouts = append(layouts, func() {
		width := fontRow.Bounds().W - 32
		if width <= 0 {
			return
		}
		fitLine(width)
		fitColumn(width)
		if !a.cfg.Terminal.CustomFont {
			return
		}
		// Reserve the pencil even for a long installed font name in a narrow workspace.
		available := max(1, width-fontIcon.Bounds().W-systemLabel.Bounds().W-system.Bounds().W-24-6-28)
		if fontWidth != available {
			fontWidth = available
			value.MaxWidth(available)
		}
	})
}

func (a *workspace) commandCompletionSettings() *ui.Element {
	label := a.tr("命令补全")
	toggle := ui.Switch("", a.cfg.Terminal.Completion).Label(label)
	toggle.OnToggle(func(on bool) {
		a.setCommandCompletion(on)
		toggle.SetChecked(a.cfg.Terminal.Completion)
	})
	return settingsSection(label, settingsCard(settingsRow("check-list", label, toggle)))
}

func (a *workspace) spacingRow(line bool) (*ui.Element, func(float32)) {
	icon, title := "column-spacing", "列间距"
	read := func() int { return spacing(a.cfg.Terminal.ColumnSpacing) }
	if line {
		icon, title = "line-spacing", "行间距"
		read = func() int { return spacing(a.cfg.Terminal.LineSpacing) }
	}
	steps, slider := a.displayStepper(title, 10, 20, read, func(n int) {
		d := a.cfg.Terminal
		if line {
			d.LineSpacing = n
		} else {
			d.ColumnSpacing = n
		}
		a.saveDisplay(d)
	}, func(n int) string { return fmt.Sprintf("%.1f", float64(n)/10) })
	row := settingControl(icon, a.tr(title), steps)
	width := float32(100)
	return row, func(available float32) {
		if row.Bounds().W == 0 {
			return
		}
		next := min(100, max(20, available-(row.Bounds().W-slider.Bounds().W)))
		if next != width {
			width = next
			slider.Width(width)
		}
	}
}

// Both dragging and the keyboard buttons move in whole steps.
func (a *workspace) displayStepper(label string, low, high int, read func() int, change func(int), format func(int) string) (*ui.Element, *ui.Element) {
	slider := ui.Slider(float64(read()), float64(low), float64(high)).Label(a.tr(label)).Width(100)
	value := ui.Text("").Width(36)
	minus := ui.Button("−", nil).Width(32).Label(a.trf("减小%s", a.tr(label)))
	plus := ui.Button("+", nil).Width(32).Label(a.trf("增大%s", a.tr(label)))
	refresh := func() {
		n := read()
		value.SetText(format(n))
		slider.SetValue(float64(n))
		minus.Disabled(n <= low)
		plus.Disabled(n >= high)
	}
	set := func(n int) {
		n = min(high, max(low, n))
		if n != read() {
			change(n)
		}
		refresh()
	}
	slider.OnValue(func(v float64) { set(int(math.Round(v))) })
	minus.OnClick(func() { set(read() - 1) })
	plus.OnClick(func() { set(read() + 1) })
	refresh()
	return ui.Row(slider, value, minus, plus).Gap(6), slider
}

func (a *workspace) paletteSettings() *ui.Element {
	var names [2][]string
	names[0] = append(names[0], "") // The SshSail default belongs to the original palettes.
	for _, p := range terminalPalettes() {
		if p.classic {
			names[1] = append(names[1], p.name)
		} else {
			names[0] = append(names[0], p.name)
		}
	}
	initialGroup := 0
	if slices.Contains(names[1], a.cfg.Terminal.Palette) {
		initialGroup = 1
	}
	group := ui.Select(a.trOptions([]string{"原创", "经典"}), initialGroup).Label(a.tr("调色板类别")).Width(128)
	expanded := false
	grid := ui.Grid(3).Gap(10).Padding(0, 0, ui.CardShadowHeight, 0).FillWidth()
	toggle := ui.Button("", nil)
	theme := a.cfg.colorTheme()
	var refresh func()
	refresh = func() {
		active := a.cfg.Terminal.Palette
		if !slices.Contains(names[0], active) && !slices.Contains(names[1], active) {
			active = ""
		}
		var cards []*ui.Element
		card := func(name string) {
			c := displayColors(name, theme)
			title := a.tr(name)
			if title == "" {
				title = "SshSail"
			}
			selected := name == active
			sample := ui.Canvas(1, 64, func(p *ui.Painter) {
				p.UseMonospace()
				p.Label("The quick brown", 0, 0, 14, c.ink, false)
				p.Label("fox jumps over", 0, 18, 14, c.ink, false)
				p.Label("the lazy dog", 0, 36, 14, c.ink, false)
			}).FillWidth()
			var swatches []*ui.Element
			for _, rgb := range c.ansi[1:7] {
				swatches = append(swatches, ui.Box().Grow(1).Height(12).Radius(4).Background(ui.RGB(rgb[0], rgb[1], rgb[2])))
			}
			border := theme.Border
			if selected {
				border = theme.Accent
			}
			head := ui.Row(ui.Text(title).Bold().TextColor(c.ink).Clip().Grow(1), ui.Text("✓").TextColor(c.ink).Hidden(!selected)).Gap(2)
			e := ui.Card(head, sample, ui.Row(swatches...).Gap(3)).Gap(6).Padding(12).Radius(10).Border(border).Background(c.paper).Clip().Label(title)
			e.OnClick(func() {
				d := a.cfg.Terminal
				d.Palette = name
				if a.saveDisplay(d) {
					refresh()
				}
			})
			cards = append(cards, e)
		}
		shown := names[group.Selected()]
		if !expanded && len(shown) > 6 {
			first := shown[:6]
			if slices.Contains(shown[6:], active) {
				first = append(slices.Clone(first[:5]), active)
			}
			shown = first
		}
		for _, name := range shown {
			card(name)
		}
		grid.Children(cards...)
		caption := "显示更多调色板"
		if expanded {
			caption = "显示较少调色板"
		}
		toggle.SetText(a.tr(caption))
	}
	group.OnSelect(func(int) { expanded = false; refresh() })
	toggle.OnClick(func() { expanded = !expanded; refresh() })
	refresh()
	return ui.Column(ui.Row(ui.Text(a.tr("调色板")).Bold().Grow(1), group, toggle).Gap(8), grid).Gap(10).FillWidth()
}

func (a *workspace) terminalFontDialog(saved func()) {
	d := a.cfg.Terminal
	size := int(math.Round(a.termFace.points))
	size = min(72, max(6, size))
	search := ui.TextInput("").Placeholder(a.tr("搜索字体名")).Label(a.tr("搜索字体名"))
	status := ui.Text("").Muted().Hidden(true)
	accept := ui.PrimaryButton(a.tr("选择"), nil).Busy(true).Disabled(true)
	var choices []fontChoice
	var filtered []int
	selected := -1
	var panel *ui.Element
	var list *ui.VirtualListView
	list = ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: 36, Key: func(i int) int { return filtered[i] }, Name: func(i int) string { return choices[filtered[i]].label() }}, func(i int) *ui.Element {
		f := choices[filtered[i]]
		return ui.Row(ui.Text(f.label()).Clip().Grow(1)).Padding(0, 10).Height(36).FillWidth()
	})
	list.OnSelection(func(keys []int) {
		if len(keys) > 0 {
			selected = keys[0]
			accept.Disabled(false)
		}
	})
	filter := func() {
		q := strings.ToLower(strings.TrimSpace(search.Text()))
		filtered = filtered[:0]
		for i, v := range choices {
			if strings.Contains(strings.ToLower(v.label()), q) {
				filtered = append(filtered, i)
			}
		}
		list.SetCount(len(filtered), false)
		list.Refresh()
		match := slices.Index(filtered, selected)
		if match < 0 && len(filtered) > 0 {
			selected = filtered[0]
			match = 0
		}
		accept.Disabled(match < 0)
		if match >= 0 {
			list.SetSelectedKeys(selected)
			list.ScrollIntoView(match)
		} else {
			list.SetSelectedKeys()
		}

		status.SetText(a.tr("没有匹配的字体")).Hidden(len(filtered) > 0)
	}
	search.OnChange(func(string) { filter() })
	steps, _ := a.displayStepper("大小", 6, 72, func() int { return size }, func(n int) { size = n }, func(n int) string { return fmt.Sprint(n) })
	accept.OnClick(func() {
		if !slices.Contains(filtered, selected) {
			return
		}
		f := choices[selected]
		d.Family, d.Style, d.Points, d.CustomFont = f.family, f.style, size, true
		if a.saveDisplay(d) {
			a.doc.CloseDialog()
			saved()
		}
	})
	body := ui.Column(search, status, list.Element.FillWidth().Grow(1), settingControl("font", a.tr("大小"), steps)).Gap(10).FillWidth().Grow(1)
	panel = ui.Dialog(a.tr("选择字体"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), accept).Width(560).Height(470)
	a.showDialog(panel, nil)
	go func() {
		fonts := installedTerminalFonts()
		a.post(func() {
			if a.currentDialog() != panel {
				return
			}
			accept.Busy(false)
			choices = fonts
			selected = slices.IndexFunc(fonts, func(f fontChoice) bool { return f.family == a.termFace.family && f.style == a.termFace.style })
			if selected < 0 {
				selected = slices.IndexFunc(fonts, func(f fontChoice) bool { return f.family == a.termFace.family })
			}
			if selected < 0 && len(fonts) > 0 {
				selected = 0
			}
			filter()
		})
	}()
}
