package app

import (
	"regexp"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

// Keep the original Markdown for history, copying and follow-ups. Apply the
// compact typography only in the transcript, including restored conversations.
var (
	chatCodeSpan = regexp.MustCompile("`([^`\\n]+)`")
	chatEmphasis = regexp.MustCompile(chatCodeSpan.String() + `|\*\*[^*\n]+\*\*`)
	chatLiteral  = regexp.MustCompile("`[^`\\n]*[*_\\[][^`\\n]*`")
	chatHeading  = regexp.MustCompile(`^(#{1,6})[ \t]+([0-9]{1,3}\. )?(.+)$`)
	chatDivider  = regexp.MustCompile(`^:?-+:?$`)
	chatBullet   = regexp.MustCompile(`^[-*+] +(.+)$`)
)

func chatPlain(text string) string {
	if !strings.ContainsAny(text, "`*") {
		return text
	}
	return chatEmphasis.ReplaceAllStringFunc(text, func(span string) string {
		if span[0] == '`' {
			return span[1 : len(span)-1]
		}
		return chatCodeSpan.ReplaceAllString(span[2:len(span)-2], "$1")
	})
}

func (a *workspace) chatMarkdown(source string) *ui.Element {
	return renderChatMarkdown(source, a.cfg.colorTheme(), a.tr, func(code string) { a.w.SetClipboard(code) }, a.chatDataTable)
}

func MobileChatMarkdown(source string, copyText func(string)) *ui.Element {
	return renderChatMarkdown(source, ui.Light, func(s string) string { return s }, copyText, func(rows [][]string) *ui.Element {
		t := newChatTable(rows, ui.Light)
		t.compact = t.useCards(300)
		t.render()
		return t.root
	})
}

func renderChatMarkdown(source string, theme ui.Theme, tr func(string) string, copyText func(string), table func([][]string) *ui.Element) *ui.Element {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	body := ui.Column().Gap(8).SelectableText().FillWidth()
	var blocks []*ui.Element
	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		i++
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~"):
			tag := line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			start := i
			for i < len(lines) {
				end := strings.TrimSpace(lines[i])
				if strings.HasPrefix(end, tag) && strings.Trim(end, tag[:1]) == "" {
					break
				}
				i++
			}
			code := strings.Join(lines[start:i], "\n")
			i++
			lang := strings.TrimSpace(line[len(tag):])
			if lang == "" {
				lang = tr("代码块")
			}
			copyCode := iconButton("copy", tr("复制代码"), func() { copyText(code) }).Size(24, 24)
			header := ui.Row(ui.Text(lang).FontSize(12).Muted().Grow(1).Clip(), copyCode).FillWidth()
			blocks = append(blocks, ui.Column(header, ui.WrappedText(code).FontSize(13)).Gap(5).Padding(6, 11, 11, 11).Radius(10).Background(theme.Raised).FillWidth())
		case chatHeading.MatchString(line):
			heading := chatHeading.FindStringSubmatch(line)
			size := max(15, 18-len(heading[1]))
			label := ui.WrappedText(chatPlain(heading[3])).Bold().FontSize(float32(size))
			if heading[2] != "" {
				number := ui.Text(strings.TrimSpace(heading[2])).Bold().FontSize(float32(size))
				label = ui.Row(number, label).Gap(5).FillWidth().AlignItems(ui.Start)
			}
			blocks = append(blocks, ui.Box(label).Padding(5, 0, 1, 0).FillWidth())
		case i < len(lines) && strings.Contains(line, "|") && isChatDivider(lines[i]):
			rows := [][]string{chatCells(line)}
			i++
			for i < len(lines) && strings.Contains(lines[i], "|") {
				rows = append(rows, chatCells(lines[i]))
				i++
			}
			blocks = append(blocks, table(rows))
		case line == "---" || line == "***":
			blocks = append(blocks, ui.Separator())
		default:
			// Fego treats inline code as strong emphasis. Use normal weight
			// for identifiers so explicit emphasis still stands out.
			bullet := chatBullet.FindStringSubmatch(line)
			if bullet != nil && !strings.HasPrefix(bullet[1], "[") {
				indent := min(3, (len(lines[i-1])-len(strings.TrimLeft(lines[i-1], " \t")))/2)
				item := ui.Row(ui.Text("•").Muted().Width(10), chatProse(bullet[1])).Gap(6).AlignItems(ui.Start).FillWidth()
				blocks = append(blocks, item.Padding(0, 0, 0, float32(indent*14)))
			} else {
				blocks = append(blocks, chatProse(line))
			}
		}
	}
	return body.Children(blocks...)
}

func chatProse(line string) *ui.Element {
	if strings.Contains(line, "```") {
		return ui.WrappedText(line)
	}
	if strings.Contains(line, "`") {
		remainder := chatCodeSpan.ReplaceAllString(line, "")
		// A code literal such as `---` or `*ptr` is not Markdown syntax.
		if !strings.ContainsAny(remainder, "[*_>") && !strings.Contains(remainder, ". ") {
			return ui.WrappedText(chatCodeSpan.ReplaceAllString(line, "$1"))
		}
		// Keep delimiters around operators mixed with actual emphasis or links.
		if !chatLiteral.MatchString(line) {
			line = chatCodeSpan.ReplaceAllString(line, "$1")
		}
	}
	return ui.WrappedMarkdown(line, nil).FillWidth()
}

func isChatDivider(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	for _, part := range strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|") {
		if !chatDivider.MatchString(strings.TrimSpace(part)) {
			return false
		}
	}
	return true
}

func chatCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if !strings.HasSuffix(line, `\|`) {
		line = strings.TrimSuffix(line, "|")
	}
	var cells []string
	start := 0
	inCode := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '`':
			inCode = !inCode
		case '|':
			if !inCode {
				cells = append(cells, chatPlain(strings.TrimSpace(strings.ReplaceAll(line[start:i], `\|`, "|"))))
				start = i + 1
			}
		}
	}
	return append(cells, chatPlain(strings.TrimSpace(strings.ReplaceAll(line[start:], `\|`, "|"))))
}

// A chat table scrolls with the answer. Cells wrap to their actual width and
// the tallest cell determines each row's height. Switch layout only when the
// available width crosses the column threshold, not on every drag event.
type chatTable struct {
	root    *ui.Element
	rows    [][]string
	theme   ui.Theme
	compact bool
}

func newChatTable(rows [][]string, theme ui.Theme) *chatTable {
	return &chatTable{root: ui.Column().Gap(0).FillWidth().Border(theme.Border).Background(theme.Surface).Radius(10).Padding(1), rows: rows, theme: theme}
}

func (a *workspace) chatDataTable(rows [][]string) *ui.Element {
	t := newChatTable(rows, a.cfg.colorTheme())
	width := float32(minAssistantWidth)
	if a.aiPane != nil && a.aiPane.Bounds().W > 0 {
		width = a.aiPane.Bounds().W
	}
	t.compact = t.useCards(width)
	a.aiTables = append(a.aiTables, t)
	t.render()
	return t.root
}

func (t *chatTable) useCards(width float32) bool {
	return len(t.rows) > 1 && width < float32(len(t.rows[0]))*96+20
}

func (t *chatTable) layout() {
	w := t.root.Bounds().W
	if w <= 0 {
		return
	}
	compact := t.useCards(w)
	if compact != t.compact {
		t.compact = compact
		t.render()
	}
}

func (t *chatTable) render() {
	head := t.rows[0]
	var items []*ui.Element
	for i, cells := range t.rows {
		if i == 0 && t.compact {
			continue
		}
		if len(items) > 0 {
			items = append(items, ui.Separator().FillWidth())
		}
		if t.compact {
			// Keep a long name on its own line and pair values with labels.
			card := ui.Column().Gap(7).Padding(10, 12).FillWidth()
			var pair *ui.Element
			for j, text := range cells {
				key := ""
				if j < len(head) {
					key = head[j]
				}
				label := ui.WrappedText(key).FontSize(12).Muted()
				value := ui.WrappedText(text).FontSize(13)
				if j == 0 {
					card.Append(ui.Row(label.Grow(1), value.Bold().Grow(4)).Gap(8).AlignItems(ui.Start).FillWidth())
					continue
				}
				if j%2 == 1 {
					pair = ui.Row().Gap(10).AlignItems(ui.Start).FillWidth()
					card.Append(pair)
				}
				pair.Append(ui.Column(label, value).Gap(2).Grow(1))
			}
			items = append(items, card)
			continue
		}
		row := ui.Row().Padding(8, 10).Gap(10).FillWidth().AlignItems(ui.Start)
		if i == 0 {
			row.Background(t.theme.Raised).Radius(8)
		}
		for j, text := range cells {
			cell := ui.WrappedText(text).FontSize(13).Grow(1)
			if j == 0 {
				cell.Grow(1.35)
			}
			if i == 0 {
				cell.Bold()
			}
			row.Append(cell)
		}
		if missing := len(head) - len(cells); missing > 0 {
			row.Append(ui.Box().Grow(float32(missing)))
		}
		items = append(items, row)
	}
	t.root.Children(items...)
}
