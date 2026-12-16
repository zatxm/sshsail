package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/toolbox"
)

const (
	regexIPv4Octet = `(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])`
	regexIPv4      = `(?:` + regexIPv4Octet + `\.){3}` + regexIPv4Octet
	regexIPv6Group = `[0-9A-Fa-f]{1,4}`
	regexIPv6Tail  = `(?:` + regexIPv6Group + `:` + regexIPv6Group + `|` + regexIPv4 + `)`
)

// Match whole address lines so an invalid address cannot match by its prefix.
// The alternatives follow the IPv6address grammar in RFC 3986 section 3.2.2.
const regexIPv6 = `(?m)^(?:(?:` + regexIPv6Group + `:){6}` + regexIPv6Tail +
	`|::(?:` + regexIPv6Group + `:){5}` + regexIPv6Tail +
	`|(?:` + regexIPv6Group + `)?::(?:` + regexIPv6Group + `:){4}` + regexIPv6Tail +
	`|(?:(?:` + regexIPv6Group + `:){0,1}` + regexIPv6Group + `)?::(?:` + regexIPv6Group + `:){3}` + regexIPv6Tail +
	`|(?:(?:` + regexIPv6Group + `:){0,2}` + regexIPv6Group + `)?::(?:` + regexIPv6Group + `:){2}` + regexIPv6Tail +
	`|(?:(?:` + regexIPv6Group + `:){0,3}` + regexIPv6Group + `)?::` + regexIPv6Group + `:` + regexIPv6Tail +
	`|(?:(?:` + regexIPv6Group + `:){0,4}` + regexIPv6Group + `)?::` + regexIPv6Tail +
	`|(?:(?:` + regexIPv6Group + `:){0,5}` + regexIPv6Group + `)?::` + regexIPv6Group +
	`|(?:(?:` + regexIPv6Group + `:){0,6}` + regexIPv6Group + `)?::)(?:%[0-9A-Za-z_.-]+)?\r?$`

var toolboxRegexPresets = [...]struct{ label, pattern string }{
	{"自定义", ""},
	{"邮箱地址", `(?i)\b[A-Z0-9._%+-]+@[A-Z0-9-]+(?:\.[A-Z0-9-]+)*\.[A-Z]{2,}\b`},
	{"HTTP/HTTPS网址", `(?i)\bhttps?://[^\s<>"']+`},
	{"IPv4地址", `\b` + regexIPv4 + `\b`},
	{"IPv6地址", regexIPv6},
	{"手机号", `\b1[3-9][0-9]{9}\b`},
	{"日期（YYYY-MM-DD）", `\b[0-9]{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12][0-9]|3[01])\b`},
	{"数字", `[+-]?[0-9]+(?:\.[0-9]+)?`},
	{"汉字", `\p{Han}+`},
	{"空白字符", `[\p{Z}\t\n\r\f\v]+`},
}

func (a *workspace) toolboxRegexPanel() *ui.Element {
	const maxMatches = 500
	labels := make([]string, len(toolboxRegexPresets))
	for i, preset := range toolboxRegexPresets {
		labels[i] = a.tr(preset.label)
	}
	mode := ui.Select(labels, 0).Label(a.tr("常用正则表达式")).FillWidth()
	pattern := ui.TextInput("").FloatingLabel(a.tr("正则表达式（Go / RE2）")).FillWidth()
	mode.OnSelect(func(i int) {
		if i != 0 {
			pattern.SetText(toolboxRegexPresets[i].pattern)
		}
	})
	pattern.OnChange(func(string) { mode.SetSelected(0) })
	input := ui.TextArea("").Label(a.tr("测试文本")).Placeholder(a.tr("测试文本")).Height(136).FillWidth()
	status := ui.WrappedText("").FillWidth().Hidden(true)
	table := ui.Table([]ui.ColumnDef{
		{Title: "#", Width: 56},
		{Title: a.tr("字节范围"), Width: 132},
		{Title: a.tr("匹配内容")},
	}, nil).Label(a.tr("匹配结果")).Height(208).FillWidth().Hidden(true)
	detail, showDetail := a.toolboxResult(94)
	detail.Hidden(true)

	var sample string
	var matches [][]int
	var names []string
	showMatch := func(i int) {
		indices := matches[i]
		var text strings.Builder
		if indices[0] == indices[1] {
			text.WriteString(`""`)
		} else {
			text.WriteString(sample[indices[0]:indices[1]])
		}
		for group := 1; group < len(names); group++ {
			text.WriteByte('\n')
			label := strconv.Itoa(group)
			if names[group] != "" {
				label += " (" + names[group] + ")"
			}
			start, end := indices[group*2], indices[group*2+1]
			value := a.tr("未匹配")
			if start >= 0 {
				value = toolboxRegexPreview(sample[start:end])
			}
			fmt.Fprintf(&text, "%s  %s", a.trf("捕获组%s", label), value)
		}
		showDetail(text.String(), nil)
		detail.Hidden(false)
	}
	table.OnSelect(showMatch)
	run := func() {
		sample, matches, names = "", nil, nil
		table.SetRows(nil).Hidden(true)
		showDetail("", nil)
		detail.Hidden(true)
		theme := a.cfg.colorTheme()
		status.TextColor(theme.Danger).Hidden(false)
		if len(pattern.Text()) > 4096 || len(input.Text()) > toolbox.TextLimit {
			status.SetText(a.tr("输入内容过长"))
			return
		}
		compiled, err := regexp.Compile(pattern.Text())
		if err != nil {
			status.SetText(a.tr("正则表达式无效") + "\n" + err.Error())
			return
		}
		status.TextColor(theme.Muted)
		sample = input.Text()
		matches = compiled.FindAllStringSubmatchIndex(sample, maxMatches+1)
		if len(matches) == 0 {
			status.SetText(a.tr("没有匹配结果"))
			return
		}
		if len(matches) > maxMatches {
			matches = matches[:maxMatches]
			status.SetText(a.trf("显示前%d处匹配", maxMatches))
		} else {
			status.SetText(a.trf("共%d处匹配", len(matches)))
		}
		names = compiled.SubexpNames()
		rows := make([][]string, len(matches))
		for i, match := range matches {
			start, end := match[0], match[1]
			rows[i] = []string{strconv.Itoa(i + 1), fmt.Sprintf("[%d, %d)", start, end), toolboxRegexPreview(sample[start:end])}
		}
		table.SetRows(rows).SetSelected(0).Hidden(false)
		showMatch(0)
	}
	pattern.OnSubmit(run)
	return ui.Column(mode, pattern, input, ui.Row(ui.Button(a.tr("测试"), run)), status, table, detail).Gap(10).FillWidth()
}

func toolboxRegexPreview(text string) string {
	const maxRunes = 120
	remaining := maxRunes
	for byteIndex := range text {
		if remaining == 0 {
			return strconv.Quote(text[:byteIndex]) + "…"
		}
		remaining--
	}
	return strconv.Quote(text)
}
