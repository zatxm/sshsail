package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

// Resolve only connection requests by partial name or address. Maintenance
// operations still need an exact name. No profile data leaves this workspace.
func (s Settings) assistantHostMatches(query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var exact, partial []int
	for i, p := range s.Hosts {
		name := strings.ToLower(p.Name)
		addr := strings.ToLower(p.Address)
		switch {
		case p.Name == query:
			return []int{i}
		case name == q || addr == q:
			exact = append(exact, i)
		case strings.Contains(name, q) || strings.Contains(addr, q):
			partial = append(partial, i)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

// The result belongs to this request and this specific tab, even if another
// connection with the same name opens while authentication is in progress.
type assistantConnection struct {
	ctx        context.Context
	generation uint64
	previous   *tab
	job        *operationReceipt
	link       *assistantSession
}

func (a *workspace) assistantConnect(c assistantCall, d *assistantDispatch) (string, error) {
	matches := a.cfg.assistantHostMatches(c.host)
	if len(matches) == 0 {
		return "", errors.New("未找到匹配的主机")
	}
	d.job = newOperationReceipt()
	r := assistantConnection{ctx: d.ctx, generation: a.aiGeneration, previous: a.aiTarget, job: d.job}
	if c.name == "connect_chat_host" {
		r.link = c.connected
		if r.link == nil {
			return "", errors.New("请重新发起连接请求")
		}
	}
	if len(matches) > 1 {
		a.chooseAssistantHost(matches, r)
		return a.tr("匹配到多台主机，请选择要连接的主机。"), nil
	}
	return r.start(a, a.cfg.Hosts[matches[0]])
}

func (r assistantConnection) valid(a *workspace) bool {
	return r.ctx.Err() == nil && !a.closed && !a.isLocked() && a.aiGeneration == r.generation &&
		(r.link == nil || a.aiTarget == r.previous)
}

func (r assistantConnection) start(a *workspace, p Profile) (string, error) {
	if !r.valid(a) {
		return "", errors.New("对话已变更，已停止连接操作")
	}
	if r.link != nil && (p.Protocol != "SSH" || !p.nativeSSH()) {
		return "", errors.New("连接并关联对话仅支持内置SSH")
	}
	if err := p.validate(); err != nil {
		return "", errors.New("主机配置无效，请检查连接设置")
	}
	text := a.trf("已发起连接：%s", p.Name)
	if !p.usesNetworkTerminal() {
		a.connect(p)
		if !a.cfg.AI.ShowSecrets {
			text = redactSensitive(text)
		}
		r.job.finish(text, false)
		return text, nil
	}
	t := a.openTermCommand(&p, nil)
	if t == nil {
		return "", errors.New("无法打开终端")
	}
	r.watch(t)
	return text, nil
}

func (r assistantConnection) watch(t *terminalTab) {
	a := t.a
	t.onNetworkResult = func(connected bool) {
		if !connected || !a.validChatTarget(t.tab) || t.tab.term != t || t.ctx.Err() != nil || t.link == nil {
			r.job.finish("连接失败或会话已关闭，请查看终端", true)
			return
		}
		if !r.valid(a) || r.link != nil && !t.active() {
			r.job.finish("连接已建立，但对话或会话已变更，后续操作已停止", true)
			return
		}
		if r.link != nil {
			*r.link = assistantSession{tab: t.tab, label: a.assistantSessionLabel(t.tab)}
			a.linkChatTerminal(t.tab)
			r.job.finish("SSH已连接并关联到当前对话", false)
			return
		}
		// A Telnet transport can be established before interactive login.
		if t.tab.profile.Protocol == "Telnet" {
			r.job.finish("Telnet连接已建立，请在终端确认登录状态", false)
		} else {
			r.job.finish("已建立终端连接", false)
		}
	}
}

func (a *workspace) chooseAssistantHost(matches []int, request assistantConnection) {
	choices := make([]Profile, len(matches))
	for i, index := range matches {
		choices[i] = a.cfg.Hosts[index]
	}
	theme := a.cfg.colorTheme()
	const height = 54
	chosen := false
	list := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: height}, func(i int) *ui.Element {
		p := choices[i]
		address := scriptBatchHostAddress(p)
		row := ui.Column(ui.RichText(ui.Span{Text: p.Name, Bold: true}).Clip(), ui.RichText(ui.Span{Text: p.Protocol + " · " + address, Color: theme.Muted}).FontSize(12).Clip()).Gap(3).Padding(6, 10).FillWidth().Height(height)
		return row.Label(p.Name).Tooltip(p.Name + " · " + address).OnClick(func() {
			if chosen {
				return
			}
			chosen = true
			a.doc.CloseDialog()
			idx := a.cfg.hostIndex(p.Name)
			if idx < 0 || a.cfg.Hosts[idx] != p {
				request.job.finish("主机配置已变更，请重新选择", true)
				return
			}
			if _, err := request.start(a, p); err != nil {
				request.job.finish(err.Error(), true)
			}
		})
	})
	list.SetCount(len(choices), false)
	body := ui.Box(list.Element.Fill()).FillWidth().Height(float32(min(5, len(choices))*height + 2)).Padding(1).Border(theme.Border)
	a.showDialog(ui.Dialog(a.tr("选择连接"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog)).Width(480), func() {
		if !chosen {
			chosen = true
			request.job.finish("已取消，未连接主机", true)
		}
	})
}

// A folder filter is deliberately non-recursive. Preview and commit use the
// same predicate so a batch cannot silently flatten nested folders.
func (s Settings) matchingHostIndices(c assistantCall) ([]int, error) {
	folder := c.folder
	if folder == "/" {
		folder = ""
	}
	if !s.hasHostGroup(folder) {
		return nil, errors.New("目录已变更，请重新选择")
	}
	filter := strings.ToLower(c.filter)
	var matches []int
	for i, p := range s.Hosts {
		if c.folder != "" && p.Group != folder || c.options.Protocol != "" && p.Protocol != c.options.Protocol {
			continue
		}
		if filter == "" || strings.Contains(strings.ToLower(p.Name), filter) {
			matches = append(matches, i)
		}
	}
	return matches, nil
}

func (s Settings) assistantHostList(c assistantCall) (string, error) {
	indices, err := s.matchingHostIndices(c)
	if err != nil {
		return "", err
	}
	type item struct{ Name, Protocol, Folder string }
	list := make([]item, 0, len(indices))
	for _, i := range indices {
		p := s.Hosts[i]
		folder := p.Group
		if folder == "" {
			folder = "/"
		}
		list = append(list, item{p.Name, p.Protocol, folder})
	}
	data, _ := json.Marshal(list)
	if len(data) > 64<<10 {
		return "", errors.New("主机过多，请按名称、目录或协议筛选")
	}
	return string(data), nil
}

func (a *workspace) reviewHostMove(c assistantCall, d *assistantDispatch) error {
	if c.folder == "" || c.destination == "" || c.folder == c.destination {
		return errors.New("请选择不同的目标目录")
	}
	dest := c.destination
	if dest == "/" {
		dest = ""
	}
	if !a.cfg.hasHostGroup(dest) {
		return errors.New("目录已变更，请重新选择")
	}
	indices, err := a.cfg.matchingHostIndices(c)
	if err != nil {
		return err
	}
	if len(indices) == 0 {
		return errors.New("未找到匹配的主机")
	}
	preview := make([]Profile, len(indices))
	for i, index := range indices {
		preview[i] = a.cfg.Hosts[index]
	}
	const height = 36
	list := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: height}, func(i int) *ui.Element {
		p := preview[i]
		return ui.Row(ui.Text(p.Name).Grow(1).Clip().Tooltip(p.Name), ui.Text(a.tr(p.Protocol)).Muted()).Gap(10).AlignItems(ui.Center).Padding(0, 10).FillWidth().Height(height)
	})
	list.SetCount(len(preview), false)
	status := ui.WrappedText("").Hidden(true).TextColor(a.cfg.colorTheme().Danger)
	confirm := ui.PrimaryButton(a.tr("移动"), nil)
	body := ui.Column(
		ui.WrappedText(a.trf("将「%s」中的%d台主机移到「%s」，不包含子目录。", c.folder, len(preview), c.destination)),
		ui.Box(list.Element.Fill()).FillWidth().Height(float32(min(7, len(preview))*height+2)).Padding(1).Border(a.cfg.colorTheme().Border),
		status,
	).Gap(10).FillWidth()
	panel := ui.Dialog(a.tr("批量移动主机"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm).Width(480)
	apply := func() error {
		s, err := updateSettings(func(s *Settings) error {
			if !s.hasHostGroup(dest) {
				return errors.New("目录已变更，请重新选择")
			}
			current, err := s.matchingHostIndices(c)
			if err != nil {
				return err
			}
			if !slices.EqualFunc(current, preview, func(i int, p Profile) bool { return s.Hosts[i] == p }) {
				return errors.New("主机列表已变更，请重新选择")
			}
			for _, i := range current {
				s.Hosts[i].Group = dest
			}
			return nil
		})
		if err == nil {
			a.cfg = s
			a.revealHostGroup(dest)
		}
		return err
	}
	a.showHostChange(panel, confirm, status, a.newAssistantReview(d, nil), a.trf("已移动%d台主机", len(preview)), apply, a.refreshControlRows)
	return nil
}
