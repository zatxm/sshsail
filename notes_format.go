package main

import "github.com/zatxm/fego/v26/ui"

var noteFormats = [...]struct{ action, icon, label string }{
	{"heading", "format-heading", "段落标题"}, {"bold", "format-bold", "加粗"}, {"italic", "format-italic", "斜体"},
	{"code", "format-code", "行内代码"}, {"fence", "format-fence", "代码块"}, {"bullets", "format-bullets", "无序列表"},
	{"numbers", "format-numbers", "有序列表"}, {"tasks", "check-list", "任务列表"}, {"quote", "format-quote", "引用"},
	{"link", "file-link", "插入链接"}, {"table", "format-table", "插入表格"}, {"rule", "format-rule", "分隔线"},
}

const (
	sessionFormatWidth = 24
	formatGap          = 2
)

func (n *notesView) layoutSessionFormats() {
	field := n.sessionEditing
	if field == nil || field.toolbar == nil {
		return
	}
	columns := min(len(noteFormats), max(1, int((field.row.Bounds().W+formatGap)/(sessionFormatWidth+formatGap))))
	if columns != field.formatColumns {
		field.formatColumns = columns
		field.toolbar.Children(n.formatToolbar(field.input, columns, true))
	}
}

func (n *notesView) formatToolbar(input *ui.Element, columns int, compact bool) *ui.Element {
	iconSize, buttonWidth := float32(20), float32(26)
	if compact {
		iconSize, buttonWidth = 16, sessionFormatWidth
	}
	buttons := make([]*ui.Element, 0, len(noteFormats))
	for _, tool := range noteFormats {
		button := sizedIconButton(tool.icon, n.a.tr(tool.label), iconSize, func() {
			if input.FormatMarkdown(tool.action, n.a.tr("文本")) {
				n.paintPreview()
			}
		}).Size(buttonWidth, 26)
		buttons = append(buttons, button)
	}
	return ui.Grid(columns, buttons...).Gap(formatGap)
}
