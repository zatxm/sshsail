package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/otp"
)

var toolboxTools = [...]string{"时间戳", "编解码", "哈希", "加解密", "密码生成", "JSON", "XML", "UUID", "OpenSSL加解密", "Navicat", "正则表达式测试", "二维码解析"}

const (
	toolboxPasswordTool  = 4
	toolboxControlHeight = 42
)

type toolboxTab struct {
	tab
	content               *ui.Element
	panels                [len(toolboxTools)]*ui.Element
	selected              int
	layoutPasswordOptions func()
}

func (a *workspace) isToolboxTab(t *tab) bool { return a.toolbox != nil && t == &a.toolbox.tab }

func (a *workspace) openToolbox() {
	if a.toolbox == nil {
		a.toolbox = &toolboxTab{}
		a.tabs = append(a.tabs, &a.toolbox.tab)
	}
	p := a.toolbox
	if p.content == nil {
		p.layoutPasswordOptions = nil
		tool := ui.Select(a.trOptions(toolboxTools[:]), p.selected).Label(a.tr("工具")).FillWidth()
		slot := ui.Box().FillWidth()
		change := func(i int) {
			p.selected = i
			if p.panels[i] == nil {
				p.panels[i] = a.toolboxPanel(p, i)
			}
			slot.Children(p.panels[i])
		}
		tool.OnSelect(change)
		change(p.selected)
		p.content = settingsSurface(ui.Column(tool, slot).Gap(16).FillWidth().MaxWidth(880))
	}
	if a.page != "toolbox" {
		a.showPage("toolbox", p.content)
	}
}

// The result is a read-only editor to support mouse and keyboard selection.
func (a *workspace) toolboxResult(height float32) (*ui.Element, func(string, error)) {
	label := a.tr("结果")
	result := ui.TextArea("").ReadOnly(true).Label(label).Height(height).FillWidth()
	copyResult := iconButton("copy", a.tr("复制结果"), func() { a.w.SetClipboard(result.Text()) }).Disabled(true)
	status := ui.WrappedText("").SelectableText().TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	return ui.Column(ui.Row(ui.Text(label).Grow(1), copyResult), result, status).Gap(5).FillWidth(), func(text string, err error) {
		result.SetText(text)
		copyResult.Disabled(text == "")
		if err == nil {
			status.Hidden(true).SetText("")
		} else {
			status.SetText(a.tr(err.Error())).Hidden(false)
		}
	}
}

func (a *workspace) toolboxPanel(tab *toolboxTab, tool int) *ui.Element {
	if tool == 0 {
		return a.toolboxTimePanel()
	}
	if tool == toolboxPasswordTool {
		return a.toolboxPasswordPanel(tab)
	}
	if tool == 7 {
		result, show := a.toolboxResult(62)
		generate := func() { show(toolboxUUID(), nil) }
		generate()
		return ui.Column(ui.Button(a.tr("生成UUID v4"), generate), result).AlignItems(ui.Start).FillWidth()
	}
	if tool == 8 {
		return a.toolboxOpenSSLPanel()
	}
	if tool == 9 {
		return a.toolboxNavicatPanel()
	}
	if tool == 10 {
		return a.toolboxRegexPanel()
	}
	if tool == 11 {
		return a.toolboxQRPanel(tab)
	}
	input := ui.TextArea("").Label(a.tr("输入文本")).Placeholder(a.tr("输入文本")).Height(136).FillWidth()
	result, show := a.toolboxResult(122)
	apply := func(fn func(string) (string, error)) func() {
		return func() {
			s := input.Text()
			if len(s) > toolboxTextLimit {
				show("", errors.New("输入内容过长"))
				return
			}
			show(fn(s))
		}
	}
	button := func(label string, fn func(string) (string, error)) *ui.Element {
		return ui.Button(a.tr(label), apply(fn))
	}
	var controls []*ui.Element
	switch tool {
	case 1:
		format := ui.Select(a.trOptions([]string{"Base64", "Base64 URL", "URL查询参数", "Hex"}), 0).Label(a.tr("编码格式")).FillWidth()
		controls = []*ui.Element{format, input, ui.Row(
			button("编码", func(s string) (string, error) { return toolboxCodec(format.Selected(), s, false) }),
			button("解码", func(s string) (string, error) { return toolboxCodec(format.Selected(), s, true) }),
		).Gap(8)}
	case 2:
		algorithm := ui.Select([]string{"SHA-256", "SHA-512", "SHA-1", "MD5"}, 0).Label(a.tr("算法")).FillWidth()
		controls = []*ui.Element{algorithm, input, ui.Row(button("计算哈希", func(s string) (string, error) {
			return toolboxDigest(algorithm.Selected(), s), nil
		}))}
	case 3:
		algorithm := ui.Select([]string{"AES-256-GCM", "ChaCha20-Poly1305"}, 0).Label(a.tr("加密算法")).FillWidth()
		password := a.secretEditor(ui.TextInput("").Placeholder(a.tr("密码")).Label(a.tr("密码")).Height(toolboxControlHeight), "显示密码", "隐藏密码")
		var seal, open *ui.Element
		busy := false
		crypt := func(decrypt bool) {
			if busy {
				return
			}
			busy = true
			kind, value, secret := toolboxCipherIDs[algorithm.Selected()], input.Text(), password.Text()
			seal.Disabled(true).Busy(!decrypt)
			open.Disabled(true).Busy(decrypt)
			show("", nil)
			go func() {
				text, err := toolboxCrypt(kind, value, secret, decrypt)
				a.post(func() {
					if a.toolbox == tab {
						busy = false
						seal.Disabled(false).Busy(false)
						open.Disabled(false).Busy(false)
						show(text, err)
					}
				})
			}()
		}
		seal = ui.Button(a.tr("加密"), func() { crypt(false) }).Height(toolboxControlHeight)
		open = ui.Button(a.tr("解密"), func() { crypt(true) }).Height(toolboxControlHeight)
		controls = []*ui.Element{algorithm, input, ui.Row(password.row.Grow(1), seal, open).Gap(8).FillWidth()}
	case 5, 6:
		format := toolboxJSON
		if tool == 6 {
			format = toolboxXML
		}
		controls = []*ui.Element{input, ui.Row(
			button("格式化", func(s string) (string, error) { return format(s, false) }),
			button("压缩", func(s string) (string, error) { return format(s, true) }),
		).Gap(8)}
	}
	return ui.Column(append(controls, result)...).Gap(10).FillWidth()
}

func (a *workspace) toolboxQRPanel(tab *toolboxTab) *ui.Element {
	result, show := a.toolboxResult(122)
	choose := ui.Button(a.tr("选择图片"), nil)
	choose.OnClick(func() {
		a.filePicker(a.tr("选择图片"), a.tr("读取"), "", false, func(path string) {
			choose.Busy(true).Disabled(true)
			show("", nil)
			go func() {
				text, err := otp.ReadQRTextFile(path)
				a.post(func() {
					if a.toolbox == tab {
						choose.Busy(false).Disabled(false)
						show(text, err)
					}
				})
			}()
		}, zenity.FileFilter{
			Name:     a.tr("图片文件"),
			Patterns: []string{"*.png", "*.jpg", "*.jpeg", "*.gif", "*.webp", "*.bmp", "*.tif", "*.tiff"},
			CaseFold: true,
		})
	})
	return ui.Column(choose, result).AlignItems(ui.Start).Gap(10).FillWidth()
}

func (a *workspace) toolboxOpenSSLPanel() *ui.Element {
	methods := make([]string, len(toolboxOpenSSLCiphers))
	for i, method := range toolboxOpenSSLCiphers {
		methods[i] = method.name
	}
	algorithm := ui.Select(methods, 0).Label(a.tr("算法")).Grow(1)
	format := ui.Select([]string{"Base64", "Hex"}, 0).Label(a.tr("密文格式")).Grow(1)
	inputLabel := a.tr("明文或密文")
	input := ui.TextArea("").Label(inputLabel).Placeholder(inputLabel).Height(136).FillWidth()
	keyLabel := a.tr("密钥")
	key := a.secretEditor(ui.TextInput("").Label(keyLabel).Placeholder(keyLabel).Grow(1), "显示密钥", "隐藏密钥")
	iv := ui.TextInput("").FloatingLabel(a.tr("IV（16字节）")).Grow(1)
	result, show := a.toolboxResult(122)
	action := func(decrypt bool) func() {
		return func() {
			show(toolboxOpenSSLCrypt(algorithm.Selected(), format.Selected() == 1, input.Text(), key.Text(), iv.Text(), decrypt))
		}
	}
	return ui.Column(
		ui.Row(algorithm, format).Gap(10).FillWidth(),
		ui.Row(key.row.Grow(1), iv).Gap(10).FillWidth(),
		ui.WrappedText(a.tr("密钥和IV按PHP规则补零或截断，空格参与计算。")).Muted().FillWidth(),
		input,
		ui.Row(ui.Button(a.tr("加密"), action(false)), ui.Button(a.tr("解密"), action(true))).Gap(8),
		result,
	).Gap(10).FillWidth()
}

func (a *workspace) toolboxNavicatPanel() *ui.Element {
	ciphertext := ui.TextInput("").FloatingLabel(a.tr("Navicat密文")).Grow(1)
	result, show := a.toolboxResult(84)
	decrypt := func() { show(toolboxNavicatDecrypt(ciphertext.Text())) }
	ciphertext.OnSubmit(decrypt)
	row := ui.Row(ciphertext, ui.Button(a.tr("解密"), decrypt).Height(toolboxControlHeight)).AlignItems(ui.End).FillWidth()
	return ui.Column(row, result).Gap(10).FillWidth()
}

func (a *workspace) toolboxTimePanel() *ui.Element {
	kinds := []string{"Unix秒", "Unix毫秒", "日期时间"}
	unit := ui.Select(a.trOptions(kinds), 0).Label(a.tr("时间格式")).FillWidth()
	input := ui.TextInput("").Label(a.tr("待转换时间")).FillWidth()
	result, show := a.toolboxResult(124)
	output := func(t time.Time) {
		if year := t.UTC().Year(); year < 1 || year > 9999 {
			show("", errors.New("时间超出可显示范围"))
			return
		}
		show(strings.Join([]string{
			a.tr("Unix秒") + "  " + strconv.FormatInt(t.Unix(), 10),
			a.tr("Unix毫秒") + "  " + strconv.FormatInt(t.UnixMilli(), 10),
			a.tr("本地时间") + "  " + t.Local().Format(time.RFC3339Nano),
			"UTC  " + t.UTC().Format(time.RFC3339Nano),
		}, "\n"), nil)
	}
	now := func() {
		t := time.Now()
		switch unit.Selected() {
		case 0:
			input.SetText(strconv.FormatInt(t.Unix(), 10))
		case 1:
			input.SetText(strconv.FormatInt(t.UnixMilli(), 10))
		default:
			input.SetText(t.Format(time.RFC3339Nano))
		}
		output(t)
	}
	convert := func() {
		t, err := parseToolboxTime(input.Text(), unit.Selected())
		if err != nil {
			show("", err)
			return
		}
		output(t)
	}
	input.OnSubmit(convert)
	now()
	return ui.Column(unit, input, ui.Row(ui.Button(a.tr("当前时间"), now), ui.Button(a.tr("转换"), convert)).Gap(8), result).Gap(10).FillWidth()
}

func (a *workspace) toolboxPasswordPanel(tab *toolboxTab) *ui.Element {
	length := ui.TextInput("24").FloatingLabel(a.tr("密码长度")).Width(200)
	options := []struct {
		button *ui.Element
		chars  string
	}{
		{ui.Checkbox(a.tr("小写字母"), true), "abcdefghijklmnopqrstuvwxyz"},
		{ui.Checkbox(a.tr("大写字母"), true), "ABCDEFGHIJKLMNOPQRSTUVWXYZ"},
		{ui.Checkbox(a.tr("数字"), true), "0123456789"},
		{ui.Checkbox(a.tr("符号"), true), "!@#$%^&*()-_=+[]{}:,.?"},
	}
	result, show := a.toolboxResult(84)
	generate := func() {
		n, _ := strconv.Atoi(strings.TrimSpace(length.Text()))
		var sets []string
		for _, option := range options {
			if option.button.Checked() {
				sets = append(sets, option.chars)
			}
		}
		show(toolboxPassword(n, sets))
	}
	length.OnSubmit(generate)
	row := ui.Row(length, ui.Button(a.tr("生成密码"), generate).Height(toolboxControlHeight)).AlignItems(ui.End).FillWidth()
	const optionGap, optionWidth = 8, 152
	checks := make([]*ui.Element, len(options))
	for i, option := range options {
		checks[i] = option.button
	}
	columns := len(checks)
	grid := ui.Grid(columns, checks...).Gap(optionGap).FillWidth()
	optionBox := ui.Box(grid).FillWidth()
	tab.layoutPasswordOptions = func() {
		width := optionBox.Bounds().W
		if width <= 0 {
			return
		}
		next := min(len(checks), max(1, int((width+optionGap)/(optionWidth+optionGap))))
		if next != columns {
			columns = next
			grid.Children()
			grid = ui.Grid(columns, checks...).Gap(optionGap).FillWidth()
			optionBox.Children(grid)
		}
	}
	return ui.Column(row, optionBox, result).Gap(12).FillWidth()
}
