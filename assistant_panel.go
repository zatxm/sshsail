package main

import (
	"slices"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) updateAssistantEntries() {
	disabled := !a.cfg.assistantAvailable()
	for _, button := range []*ui.Element{a.aiNav, a.aiOpenAction} {
		if button != nil {
			button.Disabled(disabled)
		}
	}
}

func (a *workspace) assistant() {
	if a.cfg.assistantAvailable() {
		a.closeMonitor()
	}

	if a.cfg.assistantAvailable() && a.scriptPaneOpen {
		a.setScriptPaneVisible(false)
	}
	if !a.cfg.assistantAvailable() || a.aiPaneOpen && a.aiPanePage == "chat" {
		return
	}
	if a.aiPanePage != "chat" || a.aiPaneContext == nil {
		a.showChat()
		return
	}
	a.aiPaneOpen = true
	a.aiPane.Hidden(false)
	a.refreshRail()
}

func (a *workspace) setAssistantPanel(page string, content *ui.Element) {
	a.closeMonitor()
	a.aiPaneOpen = true
	a.aiPanePage = page
	if page != "chat" {
		if a.aiCancel != nil {
			a.aiCancel()
			a.aiCancel = nil
			a.aiGeneration++
		}
		a.aiPaneContext = nil
	}
	a.closeChatHistory()
	a.aiHistorySlot = ui.Box().Hidden(true)
	layers := ui.Stack(ui.Row(rule(), content).Gap(0).Fill(), a.aiHistorySlot).AlignItems(ui.End).Fill()
	a.aiPane.Children(layers).Hidden(a.scriptPaneOpen)
	a.refreshRail()
}

func (a *workspace) closeAssistant() {
	a.closeChatHistory()
	a.aiPaneOpen = false
	a.aiPaneDrag = false
	a.aiPane.Hidden(true)
	if a.aiCancel != nil {
		a.aiCancel()
	} else {
		a.releaseAssistantView()
	}
	a.refreshRail()
}

func (a *workspace) releaseAssistantView() {
	a.aiGeneration++
	a.aiPaneContext = nil
	a.aiHistorySlot = nil
	a.aiPane.Children()
}

func (a *workspace) assistantHeader(title string, actions ...*ui.Element) *ui.Element {
	left := []*ui.Element{glyph("ai"), ui.Text(title).Bold().FontSize(16).Grow(1).Clip()}
	left = append(left, actions...)
	left = append(left, iconButton("close", a.tr("关闭AI"), a.closeAssistant))
	return ui.Row(left...).Gap(4).FillWidth()
}

func (a *workspace) layoutAssistant() {
	if a.hostPanelOpen && a.stopSlide == nil && !a.panelDragging {
		w := a.hostPanelTarget()
		if w != a.hostPanelWidth {
			a.hostPanelWidth = w
			a.hostPanel.Width(w)
			a.panelContent.Width(w)
		}
	}
	if !a.aiPaneOpen || a.scriptPaneOpen || a.monitor != nil && a.monitor.visible {
		return
	}
	if width := a.aiRow.Bounds().W; width > 0 {
		want := min(float32(460), max(float32(286), width*.39))
		if a.aiPane.Bounds().W != want {
			a.aiPane.Width(want)
		}
	}
	if a.aiHistory != nil {
		a.layoutChatHistory()
	}
}

func (a *workspace) assistantPointer(e fego.Event) bool {
	if !a.aiPaneOpen || a.scriptPaneOpen || a.monitor != nil && a.monitor.visible {
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerMove, fego.PointerUp, fego.PointerCancel, fego.Scroll:
	default:
		return false
	}
	scale := a.contentScale()
	r := a.aiPane.Bounds()
	x, y := e.X/scale, e.Y/scale
	if !a.aiPaneDrag && (x < r.X || x >= r.X+r.W || y < r.Y || y >= r.Y+r.H) {
		return false
	}
	if a.active != nil && a.active.term != nil && a.active.term.dragging {
		return false
	}
	switch e.Kind {
	case fego.PointerDown:
		a.aiPaneDrag = e.Button == 1
	case fego.PointerUp, fego.PointerCancel:
		a.aiPaneDrag = false
	}
	a.setTextCursor(false)
	a.view.Event(e)
	return true
}

func (a *workspace) validChatTarget(t *tab) bool {
	return t != nil && t.term != nil && !t.term.ended && slices.Contains(a.tabs, t)
}

func (a *workspace) chatTargetName(t *tab) string {
	if t.customTitle != "" {
		return t.customTitle
	}
	if t.profile != nil {
		return t.profile.Name
	}
	if t.title != "" {
		return a.tr("本机") + " · " + t.title
	}
	return a.tr("本机")
}

func (a *workspace) chatUpload(t *tab) {
	if !a.validChatTarget(t) || t.profile == nil || t.profile.Protocol != "SSH" {
		return
	}
	a.openFilesFor(*t.profile, t)
	b := a.fileView
	if b == nil || b.owner != t {
		return
	}
	choose := func() {
		if a.aiTarget == t && b.visible() && a.validChatTarget(t) {
			b.upload(false)
		}
	}
	if b.loading {
		b.afterDraftList = choose
	} else {
		choose()
	}
}

func (a *workspace) chatContextDialog(edit *ui.Element) {
	var labels, bodies []string
	add := func(label, body string) { labels = append(labels, label); bodies = append(bodies, body) }
	if a.validChatTarget(a.aiTarget) {
		add(a.tr("附加终端文本"), a.terminalExcerpt(a.aiTarget))
	}
	for _, s := range a.cfg.Snippets {
		add(a.tr("指令集")+" · "+s.Name, s.Command)
	}
	var noteFile string
	noteIDs := make(map[int]string)
	if n := a.loadNotes(); n != nil {
		noteFile = n.file
		for _, v := range n.lib.Notes {
			if v.Canvas {
				noteIDs[len(labels)] = v.ID
			}
			add(a.tr("笔记")+" · "+n.displayTitle(v), v.Body)
		}
		a.releaseIdleNotes()
	}
	add(a.tr("命令草稿"), a.tr("只生成命令草稿并解释用途，交给用户自行检查。"))
	if a.validChatTarget(a.aiTarget) {
		add(a.tr("解释终端输出"), a.tr("解释以下终端输出，并列出有依据的排查建议。")+"\n"+a.terminalExcerpt(a.aiTarget))
	}
	pick := ui.Select(labels, 0).Label(a.tr("添加上下文")).FillWidth()
	insert := func() {
		i := pick.Selected()
		if i < 0 {
			return
		}
		s := bodies[i]
		if id, ok := noteIDs[i]; ok {
			page, err := readNotebookPage(noteFile, id)
			if err != nil {
				a.problem(err)
				return
			}
			s = page.text()
		}
		if !a.cfg.AI.ShowSecrets {
			s = redactSensitive(s)
		}
		a.doc.CloseDialog()
		edit.SetText(strings.TrimSpace(strings.TrimSuffix(edit.Text(), "@") + "\n" + s))
	}
	a.showDialog(ui.Dialog(a.tr("添加上下文"), pick, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("添加"), insert)).Width(400), nil)
}
