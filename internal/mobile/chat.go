package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/sshconn"
)

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type conversation struct {
	ID, Source string
	General    bool
	Messages   []message
}
type reference struct {
	label, body string
	image       *app.AIImage
}

func short(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	r := []rune(text)
	return string(r[:n-1]) + "…"
}
func (a *phone) newChat(general bool, target *session) {
	a.general = general
	a.chatID = ""
	a.chat = nil
	a.chatSession = target
	a.chatSource = ""
	a.assistant()
}
func (a *phone) remember() {
	if !a.preferences().SaveHistory() || len(a.chat) == 0 {
		return
	}
	if a.chatID == "" {
		a.chatID = rand.Text()
	}
	next := a.state
	next.History = []conversation{{a.chatID, a.chatSource, a.general, slices.Clone(a.chat)}}
	for _, c := range a.History {
		if c.ID != a.chatID {
			next.History = append(next.History, c)
		}
	}
	a.save(next)
}
func (a *phone) histories() {
	mode := "App"
	if a.general {
		mode = "通用"
	}
	var rows []*ui.Element
	for i, c := range a.History {
		if c.General != a.general || len(c.Messages) == 0 {
			continue
		}
		open := func() {
			a.chatID, a.chatSource, a.chat = c.ID, c.Source, slices.Clone(c.Messages)
			a.chatSession = nil
			a.assistant()
		}
		del := func() {
			a.confirm("删除对话", short(c.Messages[0].Content, 60), "删除", func() {
				next := a.state
				next.History = slices.Delete(slices.Clone(next.History), i, i+1)
				if a.save(next) {
					if a.chatID == c.ID {
						a.chat = nil
						a.chatID = ""
					}
					a.histories()
				}
			})
		}
		rows = append(rows, row(ui.Text(short(strings.ReplaceAll(c.Messages[0].Content, "\n", " "), 40)).Grow(1).Clip().Height(48).OnClick(open), a.more(ui.MenuItem{Label: "删除", Action: del})))
	}
	if len(rows) == 0 {
		rows = append(rows, hint("暂无记录").Padding(16))
	}
	a.show(mode+" 历史记录", a.assistant, scroll(section(rows...)))
}
func (a *phone) referenceMenu(anchor *ui.Element, maxBytes int, done func(reference)) {
	file := func() {
		task(a, "正在读取附件…", nil, func(ctx context.Context) (reference, error) {
			d, e := a.readDocument(maxBytes)
			if e != nil {
				return reference{}, e
			}
			text, img, e := app.ParseAttachment(d.name, io.NewSectionReader(bytes.NewReader(d.data), 0, int64(len(d.data))), maxBytes)
			return reference{label: filepath.Base(d.name), body: text, image: img}, e
		}, done)
	}
	items := []ui.MenuItem{{Label: "添加附件", Action: file}}
	for _, id := range keys(a.Items, "note") {
		n := get[note](a.Items, "note/"+id)
		if !n.plain() {
			continue
		}
		label := "@note:" + n.Title
		items = append(items, ui.MenuItem{Label: label, Action: func() { done(reference{label: label, body: n.Body}) }})
	}
	for _, id := range keys(a.Items, "command") {
		cmd := get[command](a.Items, "command/"+id)
		if cmd.Command == "" || cmd.ScriptFile != "" {
			continue
		}
		label := "@cmd:" + id
		items = append(items, ui.MenuItem{Label: label, Action: func() { done(reference{label: label, body: cmd.Command}) }})
	}
	r := anchor.Bounds()
	a.doc.ContextMenu(anchor, r.X, r.Y, items...)
}
func (a *phone) assistant() {
	a.migrateAI()
	models := app.AIModels(a.providers())
	if len(models) == 0 {
		a.show("AI", a.tools, scroll(tile(title("添加 AI 服务商"), hint("设置模型后即可使用 App 和通用对话。"), primary("设置", a.aiSettings))))
		return
	}
	prefs := a.preferences()
	_, lines, mib := prefs.Limits()
	labels := make([]string, len(models))
	index := 0
	for i, p := range models {
		labels[i] = p.Name + " · " + p.Model
		if a.modelID == p.ID+"/"+p.Model || a.modelID == "" && p.ID == prefs.DefaultProvider && models[index].ID != p.ID {
			index = i
		}
	}
	mode := 0
	if a.general {
		mode = 1
	}
	tabs := ui.Segmented([]string{"App", "通用"}, mode).Width(220).Height(40)
	tabs.OnSelect(func(i int) {
		if i != mode {
			a.newChat(i == 1, nil)
		}
	})
	toolbar := row(tabs).Center().Padding(10, 14, 6, 14)
	pane := ui.Column().Fill()
	stats := hint("").Hidden(true)
	render := func(extra string) {
		chat := a.chat
		if extra != "" {
			chat = append(slices.Clone(chat), message{"assistant", extra})
		}
		if len(chat) == 0 {
			prompt := "试试「列出我的主机」或「打开安全设置」"
			if a.general {
				prompt = "向当前模型提问，或添加文件和笔记"
			}
			pane.Children(col(app.MobileIcon("ai", 34, blue), ui.Text(prompt).Muted().FontSize(13)).Center().Fill().Padding(26))
			return
		}
		list := ui.VirtualList(ui.VirtualListOptions{Count: len(chat), EstimatedHeight: 80}, func(i int) *ui.Element {
			m := chat[i]
			text := ui.WrappedText(m.Content).SelectableText()
			if m.Role == "user" {
				return row(ui.Box().Grow(1), text.Padding(11, 14).Radius(15).Background(pale).MaxWidth(264)).Padding(6, 14)
			}
			return text.Padding(10, 16).FillWidth()
		})
		pane.Children(list.Element.Fill())
		list.ScrollToEnd()
	}
	var ref reference
	chip := row().Hidden(true)
	setRef := func(r reference) {
		ref = r
		chip.Hidden(r.label == "")
		if r.label != "" {
			chip.Children(ui.Text(r.label).Grow(1).Clip().TextColor(blue), action("移除", func() { ref = reference{}; chip.Hidden(true) }))
		}
	}
	add := glyph("新增", nil).Label("添加附件或引用")
	add.OnClick(func() { a.referenceMenu(add, mib<<20, setRef) })
	input := ui.TextInput("").Placeholder("输入问题").FillWidth().Height(44)
	choose := ui.Select(labels, index).Height(42).Grow(1).Label("模型")
	effortBox := ui.Column().Width(86)
	var effort *ui.Element
	var levels []string
	setEffort := func(i int) {
		p := models[i]
		a.modelID = p.ID + "/" + p.Model
		names, values, idx := p.ReasoningChoices(p.Efforts[p.Model], true)
		levels = values
		effort = ui.Select(names, idx).Height(42).FillWidth().Label("推理强度")
		effortBox.Children(effort)
	}
	choose.OnSelect(setEffort)
	setEffort(index)
	sessions := []string{"选择会话"}
	var linked []*session
	for _, s := range a.sessions {
		if !s.closed && s.phase == sshconn.PhaseConnected && s.reason == "" {
			linked = append(linked, s)
			sessions = append(sessions, s.h.Name)
		}
	}
	selected := slices.Index(linked, a.chatSession) + 1
	if selected == 0 {
		a.chatSession = nil
	}
	sessionPicker := ui.Select(sessions, selected).Height(38).Grow(1).Hidden(len(linked) == 0).OnSelect(func(i int) {
		a.chatSession = nil
		if i > 0 {
			a.chatSession = linked[i-1]
		}
	})
	permission := ui.Select(permissions, prefs.PermissionIndex()).Height(38).Grow(1).Label("权限")
	targets := row(permission, sessionPicker).Hidden(a.general)
	send := primary("发送", nil).Width(68).Height(42)
	controls := row(add, choose, effortBox).Gap(6)
	var stop context.CancelFunc
	submit := func() {
		if stop != nil {
			stop()
			return
		}
		q := strings.TrimSpace(input.Text())
		if q == "" || a.busy {
			return
		}
		provider := models[choose.Selected()]
		provider.Efforts = map[string]string{provider.Model: levels[effort.Selected()]}
		if err := provider.ValidateMobile(a.Proxy, false); err != nil {
			a.fail(err)
			return
		}
		settings := prefs
		settings.Permission = permission.Selected()
		key, route, general := a.apiKey(provider), a.Proxy, a.general
		source := provider.ID + " " + provider.Kind + " " + provider.Endpoint
		display := q
		question := app.AIMessage{Role: "user", Content: q}
		if ref.label != "" {
			display = ref.label + "\n" + q
			question.Content += "\n\n[引用资料 · " + ref.label + "]\n" + ref.body
			if ref.image != nil {
				question.Images = []app.AIImage{*ref.image}
			}
		}
		var turns []app.AIMessage
		if a.chatSource == source {
			for _, m := range a.chat[max(0, len(a.chat)-23):] {
				turns = append(turns, app.AIMessage{Role: m.Role, Content: m.Content})
			}
		} else if a.chatSource != "" && len(a.chat) > 0 {
			a.chatID = ""
			a.chat = nil
		}
		turns = append(turns, question)
		a.chatSource = source
		a.chat = append(a.chat, message{"user", display})
		input.SetText("")
		setRef(reference{})
		stats.Hidden(true)
		render("")
		page := a.page
		ctx, cancel := context.WithCancel(page)
		stop = cancel
		busy := func(b bool) {
			a.busy = b
			tabs.Disabled(b)
			controls.Disabled(b)
			targets.Disabled(b)
			input.Disabled(b)
		}
		busy(true)
		send.SetText("停止")
		a.info("正在等待回复…")
		job := aiTask{a: a, session: a.chatSession, lines: lines}
		go func() {
			defer cancel()
			var last time.Time
			update := func(text string) {
				if time.Since(last) < 120*time.Millisecond {
					return
				}
				last = time.Now()
				a.Post(func() {
					if ctx.Err() == nil {
						a.info("")
						render(text)
					}
				})
			}
			answer, usage, err := provider.MobileAnswer(ctx, key, route, general, turns, settings, update, func(v app.AIAction) error { return job.confirm(ctx, v) }, func(v app.AIAction) (string, error) { return job.execute(ctx, v) })
			a.Post(func() {
				if page.Err() != nil {
					return
				}
				busy(false)
				stop = nil
				send.SetText("发送")
				a.info("")
				if answer != "" {
					a.chat = append(a.chat, message{"assistant", answer})
				}
				render("")
				a.remember()
				if err != nil {
					if errors.Is(err, context.Canceled) {
						a.info("已停止")
					} else {
						a.fail(err)
					}
					input.SetText(q)
					return
				}
				if usage.Input+usage.Output > 0 {
					stats.SetText(fmt.Sprintf("Token · 输入 %d · 输出 %d", usage.Input, usage.Output)).Hidden(false)
				}
				if job.navigate != nil {
					job.navigate()
				}
			})
		}()
	}
	input.OnSubmit(submit)
	send.OnClick(submit)
	menu := a.more(ui.MenuItem{Label: "历史记录", Action: a.histories}, ui.MenuItem{Label: "AI 设置", Action: a.aiSettings})
	composer := col(stats, targets, chip, row(input.Grow(1), send).Gap(6), controls).Padding(10, 12).Gap(8).Background(white).Radius(0)
	a.show("AI", a.tools, col(toolbar, pane, ui.Separator(), composer).Gap(0).Fill(), glyph("新增", func() { a.newChat(a.general, nil) }).Label("新对话"), menu)
	render("")
}
