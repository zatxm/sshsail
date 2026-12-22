package app

import (
	"errors"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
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
	a.closeChatPopup()
	a.aiPopupSlot = ui.Box().Hidden(true)
	divider := ui.Canvas(2, 1, func(p *ui.Painter) {
		line := ui.Rect{W: 1, H: p.Bounds().H}
		color := p.Theme().Border
		if a.aiResizeCursor {
			line.W, color = 2, p.Theme().Accent
		}
		p.Rect(line, color)
	}).FillHeight()
	layers := ui.Stack(ui.Row(divider, content).Gap(0).Fill(), a.aiPopupSlot).AlignItems(ui.End).Fill()
	a.aiPane.Children(layers).Hidden(a.scriptPaneOpen)
	a.refreshRail()
}

func (a *workspace) closeAssistant() {
	a.closeChatPopup()
	a.endAssistantResize()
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
	a.aiRetry = nil
	a.aiGeneration++
	a.aiPaneContext = nil
	a.aiPopupSlot = nil
	a.resetChatLayout()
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
	if !a.assistantVisible() {
		a.endAssistantResize()
		return
	}
	if available := a.aiRow.Bounds().W; available > 0 {
		a.setAssistantWidth(a.assistantWidth(available))
	}
	for _, table := range a.aiTables {
		table.layout()
	}
	if a.aiPopup != nil {
		a.layoutChatPopup()
	}
}

func (a *workspace) resetChatLayout() {
	a.aiQuestions = nil
	a.aiTables = nil
}

func (a *workspace) assistantVisible() bool {
	return a.aiPaneOpen && !a.scriptPaneOpen && (a.monitor == nil || !a.monitor.visible)
}

const minAssistantWidth = 286

func (a *workspace) assistantWidth(available float32) float32 {
	width := a.preferredAIWidth
	if width == 0 {
		width = min(460, available*.39)
	}
	return min(available/2, max(minAssistantWidth, width))
}

func (a *workspace) setAssistantWidth(want float32) {
	current := a.aiPane.Bounds().W
	if current == want || want <= 0 {
		return
	}
	// Shrink-wrapped question bubbles need a fresh measurement on expansion.
	// Keep the composer, running tasks and expanded details mounted.
	if current < want {
		for _, q := range a.aiQuestions {
			q.reflow()
		}
	}
	a.aiPane.Width(want)
}

func (a *workspace) endAssistantResize() {
	if a.aiResizeCursor {
		a.aiResizing, a.aiResizeCursor = false, false
		a.setNotebookCursor("")
		a.aiPane.Refresh()
	}
}

func (a *workspace) handleAssistantResize(e fego.Event) bool {
	if e.Kind == fego.PointerCancel {
		a.endAssistantResize()
		return false // Let assistantPointer forward a cancelled text selection.
	}
	if !a.assistantVisible() || a.doc.OverlayOpen() || e.Kind == fego.Focus && !e.Focused {
		a.endAssistantResize()
		a.aiPaneDrag = false
		return false
	}
	if e.Kind != fego.PointerMove && e.Kind != fego.PointerDown && e.Kind != fego.PointerUp {
		return false
	}
	r, scale := a.aiPane.Bounds(), a.contentScale()
	x, y := e.X/scale, e.Y/scale
	if !a.aiResizing {
		if a.aiPaneDrag || a.noteResizing || a.noteDrag || a.panelDragging ||
			a.notes != nil && a.notes.compact != nil && a.notes.compact.drag.mode != "" ||
			a.active != nil && a.active.term != nil && (a.active.term.dragging || a.active.term.mouse != term.MouseButtonNone) ||
			x < r.X || x >= r.X+dividerHitWidth || y < r.Y || y >= r.Y+r.H {
			a.endAssistantResize()
			return false
		}
		if !a.aiResizeCursor {
			a.view.Event(fego.Event{Kind: fego.PointerMove, X: e.X, Y: e.Y})
			a.setTextCursor(false)
			a.setNotebookCursor(horizontalResizeCursor())
			a.aiResizeCursor = true
			a.aiPane.Refresh()
		}
		if e.Kind != fego.PointerDown || e.Button != 1 {
			return e.Kind == fego.PointerMove
		}
		a.aiResizing, a.aiResizeOffset = true, x-r.X
		return true
	}
	if e.Kind == fego.PointerMove || e.Kind == fego.PointerUp && e.Button == 1 {
		available := a.aiRow.Bounds().W
		a.preferredAIWidth = min(available/2, max(minAssistantWidth, r.X+r.W-x+a.aiResizeOffset))
		a.setAssistantWidth(a.preferredAIWidth)
		if e.Kind == fego.PointerUp {
			a.endAssistantResize()
		}
	}
	return true
}

func (a *workspace) assistantPointer(e fego.Event) bool {
	if !a.assistantVisible() {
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

func (a *workspace) chatUpload(t *tab, folder bool) error {
	if a.fileDialogOpen {
		return errors.New("请先关闭当前弹窗")
	}
	b, err := a.chatFileBrowser(t, true)
	if err != nil {
		return err
	}
	if b.afterDraftList != nil || !b.loading && (b.dir == "" || b.listFailed) {
		return errors.New("请等待远程目录加载完成后重试")
	}
	linked := a.chatBrowserGuard(b)
	valid := func() bool {
		return linked() && b.visible() && !b.loading && !b.listFailed && !b.pendingFollow
	}
	choose := func() {
		if valid() && !a.fileDialogOpen && a.currentDialog() == nil {
			b.pickUpload(folder, valid, nil)
		}
	}
	if b.loading {
		b.afterDraftList = choose
	} else {
		choose()
	}
	return nil
}

func (a *workspace) chatContextDialog(edit *ui.Element, refresh func()) {
	var labels []string
	var refs []chatReference
	add := func(label, tag, body string) {
		labels = append(labels, label)
		refs = append(refs, chatReference{tag, body})
	}
	if a.validChatTarget(a.aiTarget) {
		add(a.tr("附加终端文本"), "@terminal:"+a.chatTargetName(a.aiTarget), a.terminalExcerpt(a.aiTarget))
	}
	for _, s := range a.cfg.Snippets {
		add(a.tr("指令集")+" · "+s.Name, "@snippet:"+s.Name, s.Command)
	}
	var noteFile string
	noteIDs := make(map[int]string)
	if n := a.loadNotes(); n != nil {
		noteFile = n.file
		for _, v := range n.lib.Notes {
			if v.Canvas {
				noteIDs[len(labels)] = v.ID
			}
			add(a.tr("笔记")+" · "+n.displayTitle(v), "@note:"+n.displayTitle(v), v.Body)
		}
		a.releaseIdleNotes()
	}
	add(a.tr("命令草稿"), "@"+a.tr("命令草稿"), a.tr("只生成命令草稿并解释用途，交给用户自行检查。"))
	if a.validChatTarget(a.aiTarget) {
		add(a.tr("解释终端输出"), "@"+a.tr("解释终端输出"), a.tr("解释以下终端输出，并列出有依据的排查建议。")+"\n"+a.terminalExcerpt(a.aiTarget))
	}
	pick := ui.Select(labels, 0).Label(a.tr("添加上下文")).FillWidth()
	insert := func() {
		i := pick.Selected()
		if i < 0 {
			return
		}
		ref := refs[i]
		if id, ok := noteIDs[i]; ok {
			page, err := readNotebookPage(noteFile, id)
			if err != nil {
				a.problem(err)
				return
			}
			ref.body = page.text()
		}
		if !a.cfg.AI.ShowSecrets {
			ref.body = redactSensitive(ref.body)
		}
		a.doc.CloseDialog()
		a.aiDraft = strings.TrimSuffix(edit.Text(), "@")
		edit.SetText(a.aiDraft)
		a.aiReferences = append(a.aiReferences, ref)
		refresh()
	}
	a.showDialog(ui.Dialog(a.tr("添加上下文"), pick, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("添加"), insert)).Width(400), nil)
}

// ZCode owns a separate conversation. Never forward an App prompt, terminal
// excerpt, attachment or model history when switching into a local project.
func (a *workspace) chatModeButton() (*ui.Element, *ui.Element) {
	name := ui.Text("App").FontSize(13).Muted()
	if a.zCodeMode {
		name.SetText("ZCode")
	}
	mode := ui.Row(sizedGlyph("laptop", 17), name, sizedGlyph("down", 12)).Gap(5).Padding(0, 7).Height(28).Radius(8).Label(a.tr("对话模式"))
	mode.OnClick(func() {
		r := mode.Bounds()
		noModels := len(availableModels(a.cfg.Providers)) == 0
		choose := func(zcode, general bool) func() {
			return func() {
				if a.aiCancel != nil || zcode && !a.cfg.ZCode.Enabled || !zcode && len(availableModels(a.cfg.Providers)) == 0 {
					return
				}
				rebuild := zcode != a.zCodeMode || !zcode && general != a.aiGeneralChat
				a.zCodeMode = zcode
				if !zcode {
					a.switchModelChat(general)
				}
				if rebuild {
					a.showChat()
				} else if a.aiPaneContext != nil {
					a.aiPaneContext()
				}
			}
		}
		a.doc.ContextMenu(mode, r.X, r.Y+r.H,
			ui.MenuItem{Label: "App", Disabled: noModels, Action: choose(false, false)},
			ui.MenuItem{Label: a.tr("通用"), Disabled: noModels, Action: choose(false, true)},
			ui.MenuItem{Label: "ZCode", Disabled: !a.cfg.ZCode.Enabled, Action: choose(true, false)})
	})
	return mode, name
}
