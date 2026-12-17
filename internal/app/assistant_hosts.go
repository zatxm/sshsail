package app

import (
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

func (a *workspace) chooseAssistantHost(matches []int) {
	type choice struct{ name, address, protocol string }
	choices := make([]choice, len(matches))
	for i, index := range matches {
		p := a.cfg.Hosts[index]
		choices[i] = choice{p.Name, scriptBatchHostAddress(p), p.Protocol}
	}
	theme := a.cfg.colorTheme()
	const height = 54
	list := ui.VirtualList(ui.VirtualListOptions{EstimatedHeight: height}, func(i int) *ui.Element {
		c := choices[i]
		row := ui.Column(ui.RichText(ui.Span{Text: c.name, Bold: true}).Clip(), ui.RichText(ui.Span{Text: c.protocol + " · " + c.address, Color: theme.Muted}).FontSize(12).Clip()).Gap(3).Padding(6, 10).FillWidth().Height(height)
		return row.Label(c.name).Tooltip(c.name + " · " + c.address).OnClick(func() {
			if a.isLocked() || a.closed {
				return
			}
			a.doc.CloseDialog()
			idx := a.cfg.hostIndex(c.name)
			if idx < 0 || a.cfg.Hosts[idx].Protocol != c.protocol || scriptBatchHostAddress(a.cfg.Hosts[idx]) != c.address {
				a.notice("未找到匹配的主机")
				return
			}
			a.connect(a.cfg.Hosts[idx])
		})
	})
	list.SetCount(len(choices), false)
	body := ui.Box(list.Element.Fill()).FillWidth().Height(float32(min(5, len(choices))*height + 2)).Padding(1).Border(theme.Border)
	a.showDialog(ui.Dialog(a.tr("选择连接"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog)).Width(480), nil)
}
