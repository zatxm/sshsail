package app

import (
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
)

// A large attachment can contain several MiB of text. Keep the original strings
// and only lay out the visible page. Never embed image data into a text widget.
func chatPreviewPages(text string) []string {
	const pageBytes = 4096
	var pages []string
	for len(text) > pageBytes {
		end := pageBytes
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == 0 {
			end = pageBytes
		}
		pages = append(pages, text[:end])
		text = text[end:]
	}
	return append(pages, text)
}

func (a *workspace) chatPreview(p aiProvider, turns []chatTurn) *ui.Element {
	mode := a.tr("通用")
	if !a.aiGeneralChat {
		mode = "App · " + a.tr(permissionNames[a.chatPermission()])
	}
	source := p.Name + " · " + p.Model
	labels := make([]string, len(turns))
	images := 0
	for i, t := range turns {
		images += len(t.Images)
		if i == len(turns)-1 {
			labels[i] = a.tr("本次提问")
		} else if t.Role == "user" {
			labels[i] = a.trf("历史提问 · %d", i/2+1)
		} else {
			labels[i] = a.trf("历史回复 · %d", i/2+1)
		}
	}
	summary := a.trf("历史消息%d条 · 图片%d张", len(turns)-1, images)
	mask := ui.Text(a.tr("已开启文本脱敏")).FontSize(13).Muted()
	if a.cfg.AI.ShowSecrets {
		mask.SetText(a.tr("未开启文本脱敏")).TextColor(a.cfg.colorTheme().Danger)
	}
	pick := ui.Select(labels, len(labels)-1).Label(a.tr("预览消息")).FillWidth()
	panel := ui.Column().FillWidth().Grow(1).Gap(6)
	show := func(i int) {
		t := turns[i]
		pages := chatPreviewPages(t.Content)
		var page func(int)
		page = func(index int) {
			text := ui.Column().Gap(6).FillWidth()
			for _, im := range t.Images {
				text.Append(ui.WrappedText(a.trf("图片 · %s", im.Name)).Muted().FillWidth())
			}
			if part := pages[index-1]; part != "" {
				text.Append(ui.WrappedText(part).SelectableText().FillWidth())
			}
			panel.Children(ui.ScrollView(text).Grow(1).FillWidth())
			if len(pages) > 1 {
				panel.Append(ui.Pagination(index, len(pages), page).Justify(ui.End))
			}
		}
		page(1)
	}
	pick.OnSelect(show)
	show(len(labels) - 1)
	body := ui.Column(
		ui.Row(ui.Text(source).Bold().Clip().Grow(1).Tooltip(source), ui.Text(mode).Muted()).Gap(10).FillWidth(),
		ui.Row(ui.Text(summary).FontSize(13).Muted().Grow(1), mask).Gap(6).FillWidth(),
		pick, panel,
	).Gap(10).Fill()
	if !a.aiGeneralChat {
		body.Append(ui.WrappedText(a.tr("此处预览首轮消息，后续工具结果按权限发送。")).Muted().FontSize(12).FillWidth())
	}
	if images > 0 {
		body.Append(ui.WrappedText(a.tr("图片仅列出文件名，发送时包含图片内容。")).Muted().FontSize(12).FillWidth())
	}
	return ui.Dialog(a.tr("发送预览"), body, ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(560).Height(450)
}
