package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
)

// A dollar word only opens a picker. Pasting a shell variable or a prompt
// containing a skill name cannot attach local files.
func zSkillQuery(text string) (string, bool) {
	i := strings.LastIndexByte(text, '$')
	if i < 0 {
		return "", false
	}
	if i > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:i])
		if !unicode.IsSpace(r) {
			return "", false
		}
	}
	q := text[i+1:]
	return q, len(q) <= 128 && strings.IndexFunc(q, func(r rune) bool { return !zSkillChar(r) }) < 0
}

func (a *workspace) zSkillPicker(edit *ui.Element, notify func(string, bool), changed func()) (button, chips *ui.Element, onChange func(string)) {
	z := &a.zCode
	button = ui.Row(ui.Text("$").Bold().Muted()).Height(28).Padding(0, 9).Radius(8).Label(a.tr("技能与插件")).Tooltip(a.tr("技能与插件"))
	chips = ui.Row().Gap(4).FillWidth()
	var draw func()
	draw = func() {
		chips.Children().Hidden(len(z.skills) == 0)
		for i, skill := range z.skills {
			remove := func() {
				z.skills = slices.Delete(z.skills, i, i+1)
				draw()
				changed()
			}
			label := "$" + skill.name
			chips.Append(ui.Row(ui.Text(label).FontSize(12).Grow(1).Clip(), sizedIconButton("close", a.trf("移除 %s", label), 13, remove).Size(23, 23)).
				Gap(3).Grow(1).Padding(0, 3, 0, 8).Radius(10).Background(a.cfg.colorTheme().Raised).Tooltip(label + " · " + a.tr(skill.source)))
		}
	}
	draw()
	var filter func(string)
	open := func(query string, typed bool) {
		a.closeChatPopup()
		ctx, cancel := context.WithCancel(context.Background())
		items := slices.Clone(zBuiltinSkills)
		var matches []int
		plugins := false
		var choose func(int)
		list := ui.VirtualList(ui.VirtualListOptions{}, func(i int) *ui.Element {
			s := items[matches[i]]
			name := "$" + s.name
			if s.plugin {
				name = s.name
			}
			src := a.tr(s.source)
			if cli, ok := strings.CutPrefix(src, "项目 · "); ok {
				src = a.tr("项目") + " · " + cli
			}
			row := ui.Column(ui.Text(name).FontSize(13).FillWidth().Clip(), ui.Text(src).Muted().FontSize(12).FillWidth().Clip()).Gap(2).Padding(4, 9).Height(46).FillWidth().Label(name)
			if s.file != "" {
				row.Tooltip(filepath.Join(s.root, s.file))
			}
			if !s.plugin {
				row.OnClick(func() { choose(i) })
			}
			return row
		})
		msg := ui.WrappedText("").FontSize(12).Muted().FillWidth()
		search := ui.TextInput(query).Placeholder(a.tr("搜索技能或插件")).Height(34).FillWidth().Hidden(typed)
		filter = func(q string) {
			query = q
			q = strings.ToLower(strings.TrimSpace(q))
			matches = matches[:0]
			for i, s := range items {
				if s.plugin == plugins && strings.Contains(strings.ToLower(s.name+" "+a.tr(s.source)), q) {
					matches = append(matches, i)
				}
			}
			list.SetOptions(ui.VirtualListOptions{Count: len(matches), EstimatedHeight: 46, Key: func(i int) int { return matches[i] }, Name: func(i int) string { return items[matches[i]].name }})
			if len(matches) > 0 {
				list.ScrollTo(0)
			}
			hint := "仅发送点选的技能说明，请确认来源可信。"
			if plugins {
				hint = "仅列出本机发现的插件，是否启用由各 CLI 决定。"
			}
			if len(matches) == 0 {
				hint = "未找到匹配项"
			}
			msg.SetText(a.tr(hint))
		}
		search.OnChange(filter)
		choose = func(i int) {
			if ctx.Err() != nil || plugins || i < 0 || i >= len(matches) {
				return
			}
			s := items[matches[i]]
			if !slices.ContainsFunc(z.skills, func(v zSkill) bool { return v.name == s.name }) {
				if len(z.skills) >= 3 {
					a.closeChatPopup()
					notify(a.tr("每次最多选择 3 个技能"), true)
					return
				}
				loaded, err := s.load()
				if err != nil {
					a.closeChatPopup()
					notify(a.tr(err.Error()), true)
					return
				}
				z.skills = append(z.skills, loaded)
			}
			if typed {
				z.draft = strings.TrimSuffix(edit.Text(), "$"+query)
				edit.SetText(z.draft)
			}
			a.closeChatPopup()
			notify("", false)
			draw()
			changed()
		}
		list.OnSubmit(choose)
		tabs := ui.Segmented(a.trOptions([]string{"技能", "插件"}), 0).OnSelect(func(i int) { plugins = i == 1; filter(query) }).Height(32).FillWidth()
		body := ui.Column(tabs, search, list.Element.Grow(1).FillWidth(), msg).Padding(10).Gap(6).Fill()
		filter(query)
		a.showChatPicker(edit, 348, body)
		a.aiPopup.cancel = cancel
		project := z.Directory
		home, _ := os.UserHomeDir()
		data, _ := dataDirectory()
		go func() {
			extra := zDiscoverSkills(ctx, project, home, data)
			if ctx.Err() != nil {
				return
			}
			a.post(func() {
				if ctx.Err() == nil {
					items = append(items, extra...)
					filter(query)
				}
			})
		}()
	}
	button.OnClick(func() { open("", false) })
	onChange = func(text string) {
		z.draft = text
		changed()
		q, ok := zSkillQuery(text)
		if a.aiPopup != nil && a.aiPopup.anchor == edit {
			if ok {
				filter(q)
			} else {
				a.closeChatPopup()
			}
		} else if ok {
			open(q, true)
		}
	}
	return
}
