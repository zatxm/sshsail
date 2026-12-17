package app

import (
	"context"
	"errors"
	"strconv"

	"github.com/zatxm/fego/v26/ui"
)

// Owned by one chat request. Switching the visible tab never changes its target.
type chatBinding struct {
	assistantSession
	directory chatDirectory
	choose    func(assistantCall) (assistantSession, error)
	stop      func() bool
	cancel    context.CancelFunc
}

func (b *chatBinding) release() {
	if b.stop != nil {
		b.stop()
		b.stop = nil
	}
}

func (b *chatBinding) bind(ref assistantSession) {
	b.release()
	if ref.tab != b.tab {
		b.directory = chatDirectory{}
	}
	b.assistantSession = ref
	if ref.tab != nil {
		b.stop = context.AfterFunc(ref.tab.term.ctx, b.cancel)
	}
}

// Closing the linked tab cancels its terminal context. This final operation
// waits for its own close receipt, while the chat itself remains cancellable.
func (b *chatBinding) beforeClose(c assistantCall) {
	if b.tab != nil && c.sessions[c.session].tab == b.tab {
		b.release()
	}
}

// The action has completed on the UI thread and validated the tab reference.
func (b *chatBinding) applied(c assistantCall) {
	switch c.name {
	case "connect_chat_host":
		b.bind(*c.connected)
	case "unlink_chat_session":
		b.bind(assistantSession{})
	case "select_chat_session":
		b.bind(c.sessions[c.session])
	case "rename_session":
		if ref := c.sessions[c.session]; ref.tab == b.tab {
			b.label = ref.label
		}
	}
}

func (a *workspace) linkChatTerminal(t *tab) {
	a.aiTarget = t
	if a.aiPaneContext != nil {
		a.aiPaneContext()
	}
}

func (a *workspace) canChooseTerminal(t *tab, tool string) bool {
	if !a.validChatTarget(t) || t.term.ctx == nil || t.term.ctx.Err() != nil || t.assistantSessionState() == "connecting" {
		return false
	}
	if assistantTools[tool].files {
		return t.profile != nil && t.profile.Protocol == "SSH" && t.term.link != nil
	}
	switch tool {
	case "start_recording":
		return t.term.active() && t.term.link != nil && t.term.recording == nil
	case "stop_recording":
		return t.term.recording != nil
	case "resource_usage", "top_processes":
		return t.term.canMonitor()
	case "utc_time", "uptime", "disk_free":
		if t.profile != nil {
			link, ok := t.term.link.(nativeShell)
			return ok && link.conn != nil && !t.profile.InteractiveOnly
		}
	case "prepare_snippet":
		return t.term.active() && t.term.canSendSnippet()
	}
	return true
}

func (a *workspace) chooseChatTerminal(ctx context.Context, generation uint64, c assistantCall, provider string) (assistantSession, error) {
	var selected assistantSession
	err := a.waitForDialog(ctx, func() (*ui.Element, error) {
		return a.chatTerminalDialog(ctx, generation, c, provider, func(ref assistantSession) { selected = ref })
	})
	if err != nil {
		return assistantSession{}, err
	}
	if selected.tab == nil {
		return assistantSession{}, context.Canceled
	}
	return selected, nil
}

// The picker also requests consent for the pending operation. Neither the choices
// nor the terminal title are sent to the model as a side effect of selecting it.
func (a *workspace) chatTerminalDialog(ctx context.Context, generation uint64, c assistantCall, provider string, accept func(assistantSession)) (*ui.Element, error) {
	valid := func() bool {
		return ctx.Err() == nil && !a.closed && !a.isLocked() && a.aiGeneration == generation && a.aiTarget == nil
	}
	if !valid() {
		return nil, context.Canceled
	}
	var choices []assistantSession
	var names []string
	initial := 0
	for i, t := range a.tabs {
		if !a.canChooseTerminal(t, c.name) {
			continue
		}
		if t == a.selectedTab() {
			initial = len(choices)
		}
		label := a.assistantSessionLabel(t)
		name := strconv.Itoa(i+1) + " · " + label
		if t.profile != nil {
			name += " · " + t.profile.Protocol
		}
		choices = append(choices, assistantSession{t, label})
		names = append(names, name)
	}
	if len(choices) == 0 {
		if assistantTools[c.name].files {
			return nil, errors.New("请先关联已连接的SSH终端")
		}
		switch c.name {
		case "start_recording":
			return nil, errors.New("请切换到已连接且未录制的终端")
		case "stop_recording":
			return nil, errors.New("没有正在录制的终端")
		case "resource_usage", "top_processes":
			return nil, errors.New("请先打开本地Linux终端或使用内置SSH连接Linux主机")
		case "prepare_snippet":
			return nil, errors.New("请先切换到空闲的终端会话")
		}
		return nil, errors.New("没有可用的终端，请先打开终端连接")
	}
	title := c.title(a.cfg.Language)
	detail := a.trf("选择要关联的终端，并允许将「%s」发送给%s。", title, provider)
	if assistantTools[c.name].action {
		detail = a.trf("选择要关联的终端并继续「%s」。", title)
	}
	picker := ui.Select(names, initial).FloatingLabel(a.tr("选择连接")).FillWidth()
	message := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).FillWidth().Hidden(true)
	confirm := func() {
		if !valid() {
			a.doc.CloseDialog()
			return
		}
		i := picker.Selected()
		if i < 0 || i >= len(choices) {
			return
		}
		ref := choices[i]
		if !a.canChooseTerminal(ref.tab, c.name) || a.assistantSessionLabel(ref.tab) != ref.label {
			message.SetText(a.tr("会话列表已变更，请重新选择")).Hidden(false)
			return
		}
		a.linkChatTerminal(ref.tab)
		accept(ref)
		a.doc.CloseDialog()
	}
	body := ui.Column(ui.WrappedText(detail).FillWidth(), picker, message).FillWidth().Gap(12)
	return ui.Dialog(a.tr("关联终端"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("关联并继续"), confirm)).Width(440), nil
}
