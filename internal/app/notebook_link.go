package app

import (
	"net/url"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

func validNotebookLinkURL(target string) bool {
	if len(target) > 4096 || strings.TrimSpace(target) != target {
		return false
	}
	u, err := url.Parse(target)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func validNotebookLinkText(text string) bool {
	return len(text) <= 4096 && strings.TrimSpace(text) != "" &&
		!strings.ContainsAny(text, "\r\n") && !strings.ContainsFunc(text, notebookObjectRune)
}

func (c *notebookCanvas) insertLink(at notebookCaret) {
	if c.formatTarget(at) == nil {
		c.message(c.host.tr("请先在内容块内选择插入位置"))
		return
	}
	text := ""
	if at.start < at.end {
		selected := []rune(at.text)[at.start:at.end]
		text = strings.Join(strings.Fields(string(selected)), " ")
		if !validNotebookLinkText(text) {
			text = ""
		}
	}
	c.linkDialog(text, "", "插入", func(text, address string) {
		c.insertObject(at, notebookBlock{Kind: "link", Text: text, URL: address, Width: 120, Height: 60})
	})
}

func (c *notebookCanvas) editLink(w *notebookWidget, token rune, link notebookBlock) {
	c.linkDialog(link.Text, link.URL, "保存", func(text, address string) {
		if b := c.block(w.id); b != nil && strings.ContainsRune(b.Text, token) {
			if object := b.object(token); object != nil && object.Kind == "link" {
				object.Text, object.URL = text, address
				for visible := range c.visibleWidgets {
					if visible.id == w.id && visible.richText != nil {
						visible.styleRevision++
						visible.richText.Refresh()
						break
					}
				}
				c.changed()
			}
		}
	})
}

func (c *notebookCanvas) linkDialog(text, address, action string, accept func(string, string)) {
	a := c.host
	label := ui.TextInput(text).Label(a.tr("显示文字")).FillWidth()
	target := ui.TextInput(address).Label(a.tr("链接地址")).Placeholder("https://example.com").FillWidth()
	status := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	commit := func() {
		text, address := strings.TrimSpace(label.Text()), strings.TrimSpace(target.Text())
		if text == "" {
			text = address
		}
		if !validNotebookLinkURL(address) || !validNotebookLinkText(text) {
			status.SetText(a.tr("请输入有效的 HTTP 或 HTTPS 地址及显示文字")).Hidden(false)
			return
		}
		a.doc.CloseDialog()
		accept(text, address)
	}
	target.OnSubmit(commit)
	form := ui.Column(ui.Text(a.tr("显示文字")), label, ui.Text(a.tr("链接地址")), target, status).Gap(8).FillWidth()
	a.showDialog(ui.Dialog(a.tr("链接"), form,
		ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr(action), commit)).Width(520), nil)
}

func (c *notebookCanvas) openLink(target string) {
	if validNotebookLinkURL(target) {
		if c.mobile != nil {
			if !c.mobile.Browse(target) {
				c.message("无法打开链接")
			}
		} else if err := openBrowserURL(target); err != nil {
			c.message(c.host.tr("无法打开链接"))
		}
	}
}

func wrapNotebookLink(p *ui.Painter, text string, width, size float32) []string {
	var lines []string
	start, used := 0, float32(0)
	for i, r := range text {
		advance, _ := p.Measure(string(r), size, false)
		if i > start && used+advance > width {
			lines = append(lines, text[start:i])
			start, used = i, 0
		}
		used += advance
	}
	return append(lines, text[start:])
}

func paintNotebookLinkLine(p *ui.Painter, text string, x, y, size, height, width float32, ink ui.Color) {
	p.Label(text, x, y, size, ink, false)
	line := y + height - max(2, size*.18)
	p.Line(x, line, x+width, line, max(1, size/16), ink)
}
