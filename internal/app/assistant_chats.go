package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/filelock"
)

type savedChat struct {
	Source                     string `json:",omitempty"`
	ID, Title, Provider, Model string
	GeneralChat                bool `json:",omitempty"`
	Updated                    time.Time
	Turns                      []chatTurn
}

func readChats(file string) ([]savedChat, error) {
	f, e := os.Open(file)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := backup.Read(f)
	if e != nil {
		return nil, e
	}
	var c []savedChat
	e = json.Unmarshal(b, &c)
	return c, e
}
func chatFile() string { dir, _ := dataDirectory(); return filepath.Join(dir, "assistant-chats.json") }
func editChats(fn func([]savedChat) ([]savedChat, error)) error {
	f := chatFile()
	lock, e := filelock.Acquire(f+".lock", filelock.Write)
	if e != nil {
		return e
	}
	defer lock.Close()
	c, e := readChats(f)
	if e != nil {
		return e
	}
	c, e = fn(c)
	if e != nil {
		return e
	}
	b, e := json.Marshal(c)
	if e != nil {
		return e
	}
	if len(b) > backup.MaxSize {
		return errors.New("对话记录已满")
	}
	return writeAtomic(f, bytes.NewReader(b))
}
func (a *workspace) nameChat(c chatSummary, refresh func()) {
	title := ui.TextInput(c.Title).FloatingLabel(a.tr("对话名称"))
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger)
	save := func() {
		s := strings.TrimSpace(title.Text())
		if s == "" {
			msg.SetText(a.tr("请输入名称"))
			return
		}
		e := editChats(func(l []savedChat) ([]savedChat, error) {
			i := slices.IndexFunc(l, func(v savedChat) bool { return v.ID == c.ID })
			if i < 0 || !l[i].Updated.Equal(c.Updated) {
				return l, errors.New("本机数据已更改，请重试")
			}
			l[i].Title, l[i].Updated = s, time.Now().UTC()
			return l, nil
		})
		if e != nil {
			msg.SetText(a.tr(e.Error()))
			return
		}
		a.doc.CloseDialog()
		refresh()
	}
	title.OnSubmit(save)
	a.showDialog(ui.Dialog(a.tr("对话名称"), ui.Column(title, msg), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(430), nil)
}
func (a *workspace) savedChats() { a.chatHistory(1) }

func (a *workspace) chatHistory(initial int) {
	chats, e := chatSummaries(a.ctx, chatFile())
	if e != nil {
		a.noticeError(e.Error())
		return
	}
	list := ui.Column().FillWidth().Gap(8)
	const pageSize = 12
	var render func(int)
	render = func(page int) {
		page = min(page, max(1, (len(chats)+pageSize-1)/pageSize))
		if len(chats) == 0 {
			list.Children(settingsCard(ui.Box(ui.Text(a.tr("暂无记录")).Muted()).Height(68).Center().FillWidth()))
			return
		}
		var rows []*ui.Element
		start := (page - 1) * pageSize
		for _, c := range chats[start:min(start+pageSize, len(chats))] {
			open := func() {
				chat, err := readSavedChat(a.ctx, chatFile(), c.ID)
				if err != nil {
					a.noticeError(err.Error())
					return
				}
				a.resumeChat(chat)
			}
			del := func() {
				a.showDialog(a.deleteDialog(a.trf("对话「%s」", c.Title), nil, a.deleteButton(func() {
					e := editChats(func(l []savedChat) ([]savedChat, error) {
						return slices.DeleteFunc(l, func(x savedChat) bool { return x.ID == c.ID && x.Updated.Equal(c.Updated) }), nil
					})
					a.doc.CloseDialog()
					if e != nil {
						a.noticeError(e.Error())
						return
					}
					a.chatHistory(page)
				})), nil)
			}
			rows = append(rows, ui.Row(ui.Text(c.Title).Grow(1).Clip().OnClick(open), iconButton("open", a.tr("打开"), open), iconButton("edit", a.tr("重命名"), func() { a.nameChat(c, func() { a.chatHistory(page) }) }), iconButton("trash", a.tr("删除对话"), del)).Height(44).Padding(0, 14).Gap(8).FillWidth())
		}
		list.Children(settingsCard(rows...), listPagination(page, (len(chats)+pageSize-1)/pageSize, len(chats), render))
	}
	render(initial)
	a.settingsContent("assistant-saved", a.tr("对话历史"), a.settingsBackIcon(), list)
}

func (a *workspace) resumeChat(c savedChat) {
	a.aiRetry = nil
	a.aiTarget = nil
	a.aiGeneralChat = c.GeneralChat
	a.aiPermission = nil
	a.aiEffort = nil
	a.aiReferences = nil
	a.aiDraft = ""
	a.aiImages = nil
	a.aiChat = slices.Clone(c.Turns)
	a.aiChatSource = c.Source
	if a.aiChatSource == "" {
		// Older histories only identify their original provider by ID.
		a.aiChatSource = "unknown"
		for _, provider := range a.cfg.Providers {
			if provider.ID == c.Provider {
				a.aiChatSource = provider.chatSource()
				break
			}
		}
	}
	a.aiQuestions = nil
	a.aiProviderID = c.Provider
	a.aiModel = c.Model
	a.chatID = c.ID
	if len(availableModels(a.cfg.Providers)) == 0 {
		blocks := []*ui.Element{ui.Text(a.tr("未找到对应的模型服务商")).Muted()}
		for _, turn := range c.Turns {
			if turn.Role == "user" {
				blocks = append(blocks, a.chatQuestion(turn))
			} else {
				blocks = append(blocks, a.chatReply(turn))
			}
		}
		head := a.assistantHeader(c.Title, a.chatHistoryButton())
		a.setAssistantPanel("detail", ui.Column(head, ui.Separator(), ui.ScrollView(ui.Column(blocks...).Gap(10).FillWidth()).Fill()).Padding(8).Gap(6).Fill())
		return
	}
	a.showChat()
}

type chatBubble struct {
	body *ui.Element
	turn chatTurn
}

func (a *workspace) chatQuestion(turn chatTurn) *ui.Element {
	body := ui.Column().Background(a.cfg.colorTheme().Raised).Radius(21).Padding(11, 16).Gap(4)
	q := chatBubble{body: body, turn: turn}
	q.reflow()
	a.aiQuestions = append(a.aiQuestions, q)
	return ui.Column(body).AlignItems(ui.End).Padding(0, 0, 0, 36).FillWidth()
}

func (q chatBubble) reflow() {
	labels := make([]*ui.Element, 0, 1+len(q.turn.Images))
	if q.turn.Content != "" {
		labels = append(labels, ui.WrappedText(q.turn.Content).SelectableText())
	}
	for _, img := range q.turn.Images {
		labels = append(labels, ui.WrappedText(img.Name).Muted().SelectableText())
	}
	q.body.Children(labels...)
}

// Usage and elapsed time belong to this reply, including after reopening a chat.
func (a *workspace) chatReply(turn chatTurn) *ui.Element {
	var reply *ui.Element
	if turn.Notice != "" {
		note := ui.WrappedText(turn.Notice).SelectableText().FillWidth()
		if turn.Failed {
			note.TextColor(a.cfg.colorTheme().Danger)
		} else {
			note.Muted()
		}
		reply = ui.Column(ui.WrappedMarkdown(turn.Content, nil).SelectableText().FillWidth(), note).Gap(6).FillWidth()
	} else if turn.Failed {
		// Only the final status is an error. Earlier receipts remain readable.
		i := strings.LastIndex(turn.Content, "\n\n")
		message := turn.Content
		if i >= 0 {
			message = turn.Content[i+2:]
		}
		reply = ui.WrappedText(message).TextColor(a.cfg.colorTheme().Danger).SelectableText().FillWidth()
		if i >= 0 {
			reply = ui.Column(ui.WrappedMarkdown(turn.Content[:i], nil).SelectableText().FillWidth(), reply).Gap(6).FillWidth()
		}
	} else {
		reply = ui.WrappedMarkdown(turn.Content, nil).SelectableText().FillWidth()
	}
	if len(turn.Steps) > 0 {
		reply = ui.Column(reply, a.chatStepList(turn.Steps)).Gap(4).FillWidth()
	}
	var details []string
	if u := turn.Usage; u != nil {
		details = append(details, a.trf("Token用量 · 输入%d · 输出%d", u.Input, u.Output))
	}
	if ms := turn.ElapsedMS; ms > 0 {
		var elapsed string
		switch {
		case ms < 1000:
			elapsed = a.trf("%d毫秒", ms)
		case ms < 60000:
			elapsed = a.trf("%.1f秒", float64(ms)/1000)
		default:
			elapsed = a.trf("%d分%d秒", ms/60000, ms/1000%60)
		}
		details = append(details, a.trf("用时%s", elapsed))
	}
	if len(details) == 0 {
		return reply
	}
	return ui.Column(reply, ui.WrappedText(strings.Join(details, " · ")).FontSize(12).Muted().FillWidth()).Gap(4).FillWidth()
}

type chatSummary struct {
	ID, Title string
	Updated   time.Time
	search    string
}

// Read one JSON record at a time. History search keeps only titles and timestamps,
// including when the saved turns contain large image attachments.
func scanChats(ctx context.Context, file string, visit func(json.RawMessage) (bool, error)) error {
	f, err := os.Open(file)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() > backup.MaxSize {
		return errors.New("对话记录已满")
	}
	d := json.NewDecoder(io.LimitReader(f, backup.MaxSize+1))
	start, err := d.Token()
	if err != nil {
		return err
	}
	if start == nil {
		return nil
	}
	if start != json.Delim('[') {
		return errors.New("无效的对话记录")
	}
	var raw json.RawMessage
	for d.More() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := d.Decode(&raw); err != nil {
			return err
		}
		stop, err := visit(raw)
		if err != nil || stop {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func chatSummaries(ctx context.Context, file string) ([]chatSummary, error) {
	var chats []chatSummary
	err := scanChats(ctx, file, func(raw json.RawMessage) (bool, error) {
		var summary chatSummary
		if err := json.Unmarshal(raw, &summary); err != nil {
			return false, err
		}
		summary.search = strings.ToLower(summary.Title)
		chats = append(chats, summary)
		return false, nil
	})
	slices.SortStableFunc(chats, func(x, y chatSummary) int { return y.Updated.Compare(x.Updated) })
	return chats, err
}

func readSavedChat(ctx context.Context, file, id string) (savedChat, error) {
	var chat savedChat
	err := scanChats(ctx, file, func(raw json.RawMessage) (bool, error) {
		var header struct{ ID string }
		if err := json.Unmarshal(raw, &header); err != nil {
			return false, err
		}
		if header.ID != id {
			return false, nil
		}
		return true, json.Unmarshal(raw, &chat)
	})
	if err == nil && chat.ID == "" {
		err = errors.New("本机数据已更改，请重试")
	}
	return chat, err
}

type chatPopup struct {
	anchor, card *ui.Element
	cancel       context.CancelFunc
	geometry     ui.Rect
	aboveHeight  float32
}

func (a *workspace) chatHistoryButton() *ui.Element {
	button := iconButton("history", a.tr("聊天历史记录"), nil)
	return button.OnClick(func() {
		if a.aiPopup != nil {
			a.closeChatPopup()
			return
		}
		a.openChatHistory(button)
	})
}

func (a *workspace) closeChatPopup() {
	if a.aiPopup == nil {
		return
	}
	if a.aiPopup.cancel != nil {
		a.aiPopup.cancel()
	}
	a.aiPopup = nil
	a.aiPopupSlot.Children().Hidden(true)
}

func (a *workspace) bindChatPicker(button *ui.Element, height float32, content func() *ui.Element) *ui.Element {
	return button.OnClick(func() {
		same := a.aiPopup != nil && a.aiPopup.anchor == button
		a.closeChatPopup()
		if same {
			return
		}
		theme := a.cfg.colorTheme()
		card := ui.Stack(ui.Box().Fill().Disabled(true), ui.ScrollView(content()).Fill()).Background(theme.Surface).Radius(14).Border(theme.Border).Clip()
		a.aiPopup = &chatPopup{anchor: button, card: card, aboveHeight: height}
		a.aiPopupSlot.Children(card).Hidden(false)
		a.layoutChatPopup()
	})
}

func (a *workspace) layoutChatPopup() {
	p := a.aiPopup
	pane, anchor := a.aiPane.Bounds(), p.anchor.Bounds()
	if anchor.H == 0 || pane.W == 0 {
		return
	}
	// Right-align the card to the history button and leave room at the pane edges.
	right := max(float32(8), pane.X+pane.W-anchor.X-anchor.W)
	top := anchor.Y + anchor.H - pane.Y + 4
	w := max(float32(0), min(360, pane.W-right-8))
	h := max(float32(0), min(396, pane.H-top-8))
	if p.aboveHeight > 0 {
		w = min(346, pane.W-16)
		right = max(8, pane.X+pane.W-anchor.X-w)
		h = min(p.aboveHeight, anchor.Y-pane.Y-12)
		top = anchor.Y - pane.Y - h - 4
	}
	geometry := ui.Rect{X: right, Y: top, W: w, H: h}
	if geometry != p.geometry {
		p.geometry = geometry
		a.aiPopupSlot.Size(w+right, h+top).Padding(top, right, 0, 0)
		p.card.Size(w, h)
	}
}

func (a *workspace) chatPopupEvent(e fego.Event) bool {
	if a.doc.OverlayOpen() && (e.Kind == fego.PointerDown || e.Kind == fego.KeyDown) {
		return false
	}
	switch e.Kind {
	case fego.KeyDown:
		if e.Key == "Escape" {
			a.closeChatPopup()
			return true
		}
	case fego.Focus:
		if !e.Focused {
			a.closeChatPopup()
		}
	case fego.PointerDown:
		scale := a.contentScale()
		x, y := e.X/scale, e.Y/scale
		inside := func(r ui.Rect) bool { return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H }
		if !inside(a.aiPopup.card.Bounds()) && !inside(a.aiPopup.anchor.Bounds()) {
			a.closeChatPopup()
		}
	}
	return false
}

func (a *workspace) openChatHistory(anchor *ui.Element) {
	ctx, cancel := context.WithCancel(a.ctx)
	search := ui.TextInput("").Placeholder(a.tr("搜索最近聊天")).Label(a.tr("搜索最近聊天")).FillWidth()
	var entries []chatSummary
	var matches []int
	loading := ui.Box().Size(26, 26).Busy(true)
	message := ui.WrappedText("").Muted().Hidden(true)
	opening := false
	open := func(i int) {
		if opening || i < 0 || i >= len(matches) {
			return
		}
		opening = true
		id := entries[matches[i]].ID
		loading.Hidden(false).Busy(true)
		go func() {
			chat, err := readSavedChat(ctx, chatFile(), id)
			a.post(func() {
				if ctx.Err() != nil {
					return
				}
				opening = false
				loading.Busy(false).Hidden(true)
				if err != nil {
					message.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(err.Error())).Hidden(false)
					return
				}
				a.closeChatPopup()
				a.resumeChat(chat)
			})
		}()
	}
	now := time.Now()
	list := ui.VirtualList(ui.VirtualListOptions{}, func(i int) *ui.Element {
		entry := entries[matches[i]]
		age := now.Sub(entry.Updated)
		stamp := entry.Updated.Local().Format("2006-01-02")
		switch {
		case age < time.Minute:
			stamp = a.tr("刚刚")
		case age < time.Hour:
			stamp = a.trf("%d分钟前", int(age.Minutes()))
		case age < 24*time.Hour:
			stamp = a.trf("%d小时前", int(age.Hours()))
		case age < 7*24*time.Hour:
			stamp = a.trf("%d天前", int(age.Hours()/24))
		}
		row := ui.Row(ui.Text(entry.Title).Grow(1).Clip(), ui.Text(stamp).Muted().FontSize(12).Width(78).Clip()).Height(38).Gap(8).Padding(0, 10).FillWidth()
		return row.OnClick(func() { open(i) })
	})
	list.OnSubmit(open)
	update := func() {
		query := strings.ToLower(strings.TrimSpace(search.Text()))
		matches = matches[:0]
		for i := range entries {
			if strings.Contains(entries[i].search, query) {
				matches = append(matches, i)
			}
		}
		list.SetOptions(ui.VirtualListOptions{Count: len(matches), EstimatedHeight: 38, Key: func(i int) int { return matches[i] }, Name: func(i int) string { return entries[matches[i]].Title }})
		if len(matches) > 0 {
			list.ScrollTo(0)
		}
		empty := "暂无记录"
		if query != "" {
			empty = "未找到匹配项"
		}
		message.Muted().SetText(a.tr(empty)).Hidden(len(matches) > 0)
	}
	search.OnChange(func(string) { update() })
	body := ui.Column(search, loading, message, list.Element.Grow(1).FillWidth()).Padding(10).Gap(8).Fill()
	theme := a.cfg.colorTheme()
	// The back of the card absorbs hits between rows, leaving the rest of the workspace interactive.
	card := ui.Stack(ui.Box().Fill().Disabled(true), body).Radius(10).Background(theme.Surface).Border(theme.Border).Clip().Label(a.tr("聊天历史记录"))
	a.aiPopup = &chatPopup{anchor: anchor, card: card, cancel: cancel}
	a.aiPopupSlot.Children(card).Hidden(false)
	a.layoutChatPopup()
	pending := a.chatWriteDone
	go func() {
		if pending != nil {
			select {
			case <-pending:
			case <-ctx.Done():
				return
			}
		}
		records, err := chatSummaries(ctx, chatFile())
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			loading.Busy(false).Hidden(true)
			if err != nil {
				message.TextColor(a.cfg.colorTheme().Danger).SetText(a.tr(err.Error())).Hidden(false)
				return
			}
			entries = records
			update()
		})
	}()
}
