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
		label := "@note:" + n.Title
		items = append(items, ui.MenuItem{Label: label, Action: func() { done(reference{label: label, body: get[note](a.Items, "note/"+id).Text()}) }})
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
func chatIcon(id, label string, click func()) *ui.Element {
	return ui.Box(app.MobileIcon(id, 20, muted)).Size(40, 40).Radius(20).Center().Label(label).OnClick(click)
}

// Keep long names in their own measured area, clear of the disclosure arrow.
func chatChoice(label string) *ui.Element {
	return ui.Row().Height(40).AlignItems(ui.Center).Gap(5).Padding(0, 6).Radius(10).Clip().Label(label)
}

func choiceLabel(button *ui.Element, icon, label string) {
	var parts []*ui.Element
	if icon != "" {
		parts = append(parts, app.MobileIcon(icon, 17, muted))
	}
	button.Children(append(parts, treeText(label, 13, muted, false).Grow(1), app.MobileIcon("down", 13, muted))...)
}

func (a *phone) chatChoices(title string, labels, details []string, selected int, pick func(int)) {
	list := col().Gap(3)
	for i, label := range labels {
		text := col(ui.WrappedText(label).FillWidth()).Gap(4).Grow(1)
		if i < len(details) {
			text.Append(hint(details[i]))
		}
		item := row(text).MinHeight(46).Padding(10).Radius(10).Label(label).OnClick(func() {
			a.doc.CloseDialog()
			pick(i)
		})
		if i == selected {
			item.Background(pale).Append(app.MobileIcon("tick", 18, blue))
		}
		list.Append(item)
	}
	a.doc.ShowDialog(ui.Dialog(title, list).Width(360))
}

func (a *phone) assistant() {
	a.migrateAI()
	models := app.AIModels(a.providers())
	if len(models) == 0 {
		a.show("AI", a.tools, scroll(title("添加 AI 服务商"), hint("设置模型后即可使用 App 和通用对话。"), primary("设置服务商", a.aiSettings)), chatIcon("settings", "AI 设置", a.aiSettings))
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
	modes := []string{"App", "通用"}
	modeButton := ui.Row(app.MobileIcon("laptop", 17, muted), hint(modes[mode]), app.MobileIcon("down", 13, muted)).
		Height(40).Gap(5).AlignItems(ui.Center).Padding(0, 6).Label("对话模式").OnClick(func() {
		a.chatChoices("对话模式", modes, []string{"管理主机、笔记和当前会话", "直接与模型对话，不调用应用工具"}, mode, func(i int) {
			if i != mode {
				a.newChat(i == 1, nil)
			}
		})
	})
	pane := ui.Column().Fill()
	stats := hint("").Hidden(true)
	render := func(extra string) {
		chat := a.chat
		if extra != "" {
			chat = append(slices.Clone(chat), message{"assistant", extra})
		}
		if len(chat) == 0 {
			heading, prompt := "需要我做什么？", "试试“列出我的主机”，或“打开安全设置”。"
			if a.general {
				heading, prompt = "通用", "直接与模型对话，不调用应用工具。"
			}
			pane.Children(col(title(heading).FontSize(17), ui.WrappedText(prompt).Muted().FillWidth()).Gap(8).Padding(22, 18))
			return
		}
		list := ui.VirtualList(ui.VirtualListOptions{Count: len(chat), EstimatedHeight: 84}, func(i int) *ui.Element {
			m := chat[i]
			if m.Role == "user" {
				body := ui.Column(ui.WrappedText(m.Content).SelectableText()).Background(pale).Radius(21).Padding(11, 16)
				return ui.Column(body).AlignItems(ui.End).FillWidth().Padding(10, 14, 8, 46)
			}
			if extra != "" && i == len(chat)-1 {
				return col(ui.WrappedText(m.Content).FillWidth()).Padding(10, 16)
			}
			copyText := func(text string) { a.win.SetClipboard(text) }
			reply := app.MobileChatMarkdown(m.Content, copyText)
			copyReply := chatIcon("copy", "复制回复", func() { copyText(m.Content) }).Size(34, 34)
			return col(reply, ui.Row(copyReply).FillWidth()).Gap(3).Padding(10, 16, 3, 16)
		})
		pane.Children(list.Element.Fill())
		list.ScrollToEnd()
	}
	var ref reference
	chip := row().Padding(0, 8).Hidden(true)
	setRef := func(r reference) {
		ref = r
		chip.Hidden(r.label == "")
		if r.label != "" {
			chip.Children(app.MobileIcon("paperclip", 16, muted), treeText(r.label, 13, blue, false).Grow(1),
				chatIcon("close", "移除", func() { ref = reference{}; chip.Hidden(true) }).Size(32, 32))
		}
	}
	add := chatIcon("plus", "添加附件或引用", nil)
	add.OnClick(func() { a.referenceMenu(add, mib<<20, setRef) })
	input := ui.WrappedTextArea("").Label("问题").Placeholder("输入问题").Height(62)
	choose := chatChoice("模型").Grow(1)
	effort := ui.Row().Gap(2).Height(40).AlignItems(ui.Center).Label("推理强度")
	var effortIndex int
	var levels, names []string
	setEffort := func(i int) {
		effortIndex = i
		effort.Children(hint(names[i]), app.MobileIcon("down", 13, muted))
	}
	setModel := func(i int) {
		index = i
		p := models[i]
		a.modelID = p.ID + "/" + p.Model
		choiceLabel(choose, "", p.Model)
		var idx int
		names, levels, idx = p.ReasoningChoices(p.Efforts[p.Model], true)
		setEffort(idx)
	}
	setModel(index)
	choose.OnClick(func() { a.chatChoices("选择模型", labels, nil, index, setModel) })
	effort.OnClick(func() { a.chatChoices("推理强度", names, nil, effortIndex, setEffort) })
	sessions := []string{"不关联终端"}
	linked := []*session{nil}
	for _, s := range a.sessions {
		if !s.closed && s.phase == sshconn.PhaseConnected && s.reason == "" {
			linked = append(linked, s)
			sessions = append(sessions, s.h.Name)
		}
	}
	sessionPicker := chatChoice("选择连接").Grow(1).Hidden(a.general || len(linked) == 1)
	setSession := func(i int) {
		a.chatSession = linked[i]
		name := "选择连接"
		if i > 0 {
			name = sessions[i]
		}
		choiceLabel(sessionPicker, "terminal", name)
	}
	setSession(max(0, slices.Index(linked, a.chatSession)))
	sessionPicker.OnClick(func() {
		a.chatChoices("选择连接", sessions, nil, slices.Index(linked, a.chatSession), setSession)
	})
	perm := prefs.PermissionIndex()
	permission := ui.Box().Size(40, 40).Center().Radius(20).Hidden(a.general)
	setPermission := func(i int) {
		perm = i
		icon := []string{"shield-check", "eye", "unlock"}[i]
		color := []ui.Color{green, ui.RGB(202, 115, 8), red}[i]
		permission.Label("权限 · " + permissions[i]).Children(app.MobileIcon(icon, 19, color))
	}
	setPermission(perm)
	permission.OnClick(func() { a.chatChoices("权限", permissions, permissionNotes, perm, setPermission) })
	targets := row(modeButton, sessionPicker).Gap(6)
	controls := row(add, permission, choose, effort).Gap(2).Grow(1)
	send := ui.Box(app.MobileIcon("up", 21, white)).Size(40, 40).Radius(20).Center().Label("发送")
	var stop context.CancelFunc
	updateSend := func() {
		empty := strings.TrimSpace(input.Text()) == ""
		color := blue
		if empty {
			color = ui.RGB(169, 193, 237)
		}
		send.Disabled(empty).Background(color)
	}
	input.OnChange(func(string) { updateSend() })
	updateSend()
	submit := func() {
		if stop != nil {
			stop()
			return
		}
		q := strings.TrimSpace(input.Text())
		if q == "" || a.busy {
			return
		}
		provider := models[index]
		provider.Efforts = map[string]string{provider.Model: levels[effortIndex]}
		if err := provider.ValidateMobile(a.Proxy, false); err != nil {
			a.fail(err)
			return
		}
		settings := prefs
		settings.Permission = perm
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
			controls.Disabled(b)
			targets.Disabled(b)
			input.Disabled(b)
		}
		busy(true)
		send.Disabled(false).Label("停止").Background(ink).Children(app.MobileIcon("stop", 21, white))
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
				send.Label("发送").Children(app.MobileIcon("up", 21, white))
				updateSend()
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
					updateSend()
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
	send.OnClick(submit)
	field := ui.InputGroup(input, nil, nil).FillWidth().Border(white).Background(white).Radius(18)
	composer := col(chip, field, row(controls, send).Gap(9).Padding(0, 5)).Gap(2).Padding(6, 5, 9, 5).Radius(24).Border(edge).Background(white)
	footer := col(stats, targets, composer).Gap(3).Padding(0, 12, 12, 12)
	a.show("", a.tools, col(pane, footer).Gap(0).Fill().Background(white).Radius(0),
		ui.Row(app.MobileIcon("ai", 24, ink)).Grow(1).Label("AI"),
		chatIcon("plus", "新对话", func() { a.newChat(a.general, nil) }),
		chatIcon("history", "历史记录", a.histories), chatIcon("settings", "AI 设置", a.aiSettings))
	a.command = commandSend{input: input, button: send, submit: submit}
	render("")
}
