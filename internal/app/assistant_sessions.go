package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

// References live for one prompt. Never use an index alone after a model round trip.
type assistantSession struct {
	tab   *tab
	label string
}

func (a *workspace) assistantSessionLabel(t *tab) string {
	if t.customTitle != "" {
		return t.customTitle
	}
	if t.profile != nil {
		return t.profile.Name
	}
	// Shell-supplied titles may contain command arguments or working directories.
	return a.tr("本机")
}

// An external client can be waiting at a login prompt even with a live PTY.
func (t *tab) assistantSessionState() string {
	if r := t.remote; r != nil {
		if r.failure != "" {
			return "ended"
		}
		if r.session == nil {
			return "connecting"
		}
		return "connected"
	}
	if t.term.ended || t.term.ctx != nil && t.term.ctx.Err() != nil {
		return "ended"
	}
	if t.profile != nil && t.profile.usesNetworkTerminal() {
		if t.term.link == nil {
			return "connecting"
		}
		return "connected"
	}
	return "open"
}

func (a *workspace) assistantSessionAction(c assistantCall, d *assistantDispatch) (string, error) {
	if c.name == "list_sessions" {
		clear(c.sessions)
		if c.sessions == nil {
			c.sessions = make(map[string]assistantSession)
		}
		type item struct {
			ID, Name, Protocol, State string
			Active, Linked, CanLink   bool
		}
		items := []item{}
		for i, t := range a.tabs {
			if !t.canRename() {
				continue
			}
			id := strconv.Itoa(i + 1)
			label := a.assistantSessionLabel(t)
			proto := "local"
			if t.profile != nil {
				proto = t.profile.Protocol
			}
			c.sessions[id] = assistantSession{t, label}
			items = append(items, item{id, label, proto, t.assistantSessionState(), t == a.selectedTab(), t == a.aiTarget, a.canChooseTerminal(t, "select_chat_session")})
		}
		data, _ := json.Marshal(items)
		return string(data), nil
	}
	ref := c.sessions[c.session]
	t := ref.tab
	matches := func() bool {
		return t != nil && t.canRename() && strconv.Itoa(slices.Index(a.tabs, t)+1) == c.session && a.assistantSessionLabel(t) == ref.label
	}
	if !matches() {
		return "", errors.New("会话列表已变更，请重新选择")
	}
	switch c.name {
	case "switch_session":
		a.selectTab(t)
		if a.selectedTab() != t {
			return "", errors.New("无法切换到该会话")
		}
		return a.trf("已切换到会话「%s」", ref.label), nil
	case "select_chat_session":
		if !a.canChooseTerminal(t, "select_chat_session") {
			return "", errors.New("请先选择终端连接")
		}
		a.linkChatTerminal(t)
		return a.trf("已关联终端「%s」", ref.label), nil
	case "rename_session":
		t.customTitle = strings.TrimSpace(c.destination)
		c.sessions[c.session] = assistantSession{t, t.customTitle}
		a.refreshTabs()
		if a.aiPaneContext != nil {
			a.aiPaneContext()
		}
		return a.trf("会话「%s」已改名为「%s」", ref.label, t.customTitle), nil
	case "close_session":
		label := c.session + " · " + ref.label
		review := a.newAssistantReview(d, nil)
		closeTab := func() {
			valid := review.active() && matches()
			job := review.take()
			a.doc.CloseDialog()
			if !valid {
				job.finish("对话或会话已变更，未关闭会话", true)
				return
			}
			a.removeTab(t)
			job.finish("已关闭会话", false)
		}
		a.showDialog(ui.Dialog(a.tr("关闭会话"), ui.WrappedText(a.trf("确定关闭会话「%s」？正在运行的任务可能会中断。", label)).FillWidth(),
			ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("确认关闭"), closeTab)).Width(420), func() {
			review.take().finish("已取消，未关闭会话", true)
		})
		return "", nil
	}
	return "", errors.New("助手请求了不支持的工具")
}
