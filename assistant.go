package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26/ui"
)

type aiProvider struct {
	ID, Name, Kind, Endpoint, Model, KeyRef               string
	Preset, ModelsURL, Proxy, Format, AuthHeader, CLIPath string            `json:",omitempty"`
	Disabled                                              bool              `json:",omitempty"`
	Models, HiddenModels                                  []string          `json:",omitempty"`
	Efforts                                               map[string]string `json:",omitempty"`
}
type chatTurn struct {
	Role      string      `json:"role"`
	Content   string      `json:"content"`
	Images    []chatImage `json:"images,omitempty"`
	Usage     *tokenUsage `json:"usage,omitempty"`
	ElapsedMS int64       `json:"elapsed_ms,omitempty"`
}

type chatProgress struct {
	mu      sync.Mutex
	text    string
	pending bool
}

func (p *chatProgress) update(text string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text = text
	if p.pending {
		return false
	}
	p.pending = true
	return true
}

func (p *chatProgress) latest() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = false
	return p.text
}

func endpointURL(raw string) (*url.URL, error) { return serviceURL(raw, false) }

func serviceURL(raw string, remoteHTTP bool) (*url.URL, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("请输入有效的服务地址")
	}
	for key := range u.Query() {
		switch strings.ToLower(key) {
		case "api-key", "api_key", "apikey", "access_token", "token", "key", "password":
			return nil, errors.New("请在密钥字段中填写凭据")
		}
	}
	if u.Scheme == "https" {
		return u, nil
	}
	if u.Scheme == "http" && (remoteHTTP || u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		return u, nil
	}
	return nil, errors.New("远程服务需要HTTPS，本机服务可使用HTTP")
}
func privateClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func requestAnswer(ctx context.Context, p aiProvider, key string, history []chatTurn) (string, error) {
	return answerProgress(ctx, p, key, history, nil, nil)
}
func answerProgress(ctx context.Context, p aiProvider, key string, history []chatTurn, update func(string), usage *tokenUsage) (string, error) {
	if p.cli() {
		return cliReply(ctx, p, history)
	}
	suffix := "/chat/completions"
	body := map[string]any{"model": p.Model, "messages": chatMessages(history, p), "max_tokens": 2048}
	if p.Kind == "Anthropic" {
		suffix = "/messages"
	} else if p.Format == "Responses" {
		suffix = "/responses"
		body = map[string]any{"model": p.Model, "input": chatMessages(history, p), "max_output_tokens": 2048, "store": false}
	}
	if effort := p.Efforts[p.Model]; effort != "" {
		if suffix == "/responses" {
			body["reasoning"] = map[string]string{"effort": effort}
		} else if p.Kind != "Anthropic" {
			body["reasoning_effort"] = effort
			delete(body, "max_tokens")
			body["max_completion_tokens"] = 2048
		} else if effort != "minimal" {
			body["max_tokens"] = 4096
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": 2048}
		}
	}
	if update != nil {
		body["stream"] = true
		if suffix == "/chat/completions" && usage != nil {
			body["stream_options"] = map[string]bool{"include_usage": true}
		}
	}
	u, e := providerURL(p, suffix)
	if e != nil {
		return "", e
	}
	buf, e := json.Marshal(body)
	if e != nil {
		return "", e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(buf))
	if e != nil {
		return "", e
	}
	req.Header.Set("Content-Type", "application/json")
	p.authorize(req, key)
	client, e := p.client()
	if e != nil {
		return "", e
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	res, e := client.Do(req)
	if e != nil {
		return "", redactTransport(e)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return "", fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if update != nil && strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		return streamedAnswer(res.Body, update, usage)
	}
	var result struct {
		Usage   apiUsage
		Output  []struct{ Content []struct{ Type, Text string } }
		Choices []struct{ Message chatTurn }
		Content []struct{ Type, Text string }
	}
	if e = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&result); e != nil {
		return "", e
	}
	usage.add(result.Usage)
	var answer string
	if p.Kind == "Anthropic" {
		var text []string
		for _, x := range result.Content {
			if x.Type == "text" {
				text = append(text, x.Text)
			}
		}
		answer = strings.Join(text, "\n")
	} else if suffix == "/responses" {
		for _, o := range result.Output {
			for _, part := range o.Content {
				if part.Type == "output_text" {
					answer += part.Text
				}
			}
		}
	} else if len(result.Choices) > 0 {
		answer = result.Choices[0].Message.Content
	}
	if strings.TrimSpace(answer) == "" {
		return "", errors.New("服务未返回文本")
	}
	return answer, nil
}
func (a *workspace) modelForm(idx int) {
	p := aiProvider{Name: "OpenAI", Kind: "OpenAI", Endpoint: providerPresets[1].endpoint}
	if idx >= 0 {
		p = a.cfg.Providers[idx]
	}
	name := ui.TextInput(p.Name).FloatingLabel(a.tr("名称"))
	kinds := []string{"OpenAI", "Anthropic"}
	kind := ui.Select([]string{a.tr("OpenAI兼容"), "Anthropic"}, max(0, slices.Index(kinds, p.Kind))).FloatingLabel(a.tr("服务类型"))
	addr := ui.TextInput(p.Endpoint).FloatingLabel(a.tr("服务地址"))
	model := ui.TextInput(p.Model).FloatingLabel(a.tr("模型ID"))
	var savedKey string
	var keyErr error
	if idx >= 0 && !p.cli() {
		savedKey, keyErr = providerKey(p)
	}
	key := a.secretEditor(ui.TextInput(savedKey).FloatingLabel(a.tr("API密钥")), "显示API密钥", "隐藏API密钥")
	keyRow := key.row
	modelsURL := ui.TextInput(p.ModelsURL).FloatingLabel(a.tr("模型列表地址"))
	proxy := ui.TextInput(p.Proxy).FloatingLabel(a.tr("代理地址"))
	formats := []string{"Chat Completions", "Responses"}
	format := ui.Select(formats, max(0, slices.Index(formats, p.Format))).FloatingLabel(a.tr("请求格式"))
	msg := ui.Text("").Muted().FillWidth()
	cliPath := ui.TextInput(p.CLIPath).FloatingLabel(a.tr("CLI可执行文件"))
	selectedKind := p.Kind
	originalPreset := p.presetIndex()
	presetIndex := originalPreset
	sameProfile := func() bool {
		return idx >= 0 && selectedKind == p.Kind && presetIndex == originalPreset && strings.TrimSpace(addr.Text()) == strings.TrimSpace(p.Endpoint)
	}
	keyAddress, keyKind, keyPreset := strings.TrimSpace(p.Endpoint), p.Kind, originalPreset
	protocol := ui.Row().Gap(8).FillWidth()
	updateEndpoint := func() {
		address := strings.TrimSpace(addr.Text())
		if address != keyAddress || selectedKind != keyKind || presetIndex != keyPreset {
			key.setVisible(false)
			key.SetText("")
			if sameProfile() {
				key.SetText(savedKey)
			}
			keyAddress, keyKind, keyPreset = address, selectedKind, presetIndex
		}
		modelsHint := ""
		if u, err := providerURL(aiProvider{Kind: selectedKind, Endpoint: address}, "/models"); err == nil {
			modelsHint = u.String()
		}
		modelsURL.Placeholder(modelsHint).PersistentPlaceholder(idx >= 0)
	}
	addr.OnChange(func(string) { updateEndpoint() })
	fields := func() {
		cli := cliPrograms[selectedKind] != ""
		claude := selectedKind == "Anthropic"
		kind.Grow(1)
		protocol.Children(kind)
		if !cli && !claude {
			protocol.Append(format.Grow(1))
		}
		protocol.Hidden(cli)
		cliPath.Hidden(!cli).Placeholder(cliPrograms[selectedKind]).PersistentPlaceholder(idx >= 0)
		addr.Hidden(cli)
		keyRow.Hidden(cli)
		modelsURL.Hidden(cli)
		proxy.Hidden(cli).Placeholder(a.tr("跟随系统代理")).PersistentPlaceholder(idx >= 0)
		updateEndpoint()
	}
	kind.OnSelect(func(i int) {
		selectedKind = kinds[i]
		if addr.Text() == "" || addr.Text() == providerPresets[0].endpoint || addr.Text() == providerPresets[1].endpoint {
			addr.SetText(providerPresets[1-i].endpoint)
		}
		fields()
	})
	names := make([]string, len(providerPresets))
	for i, v := range providerPresets {
		names[i] = a.tr(v.name)
	}
	previousName := p.Name
	preset := ui.Select(names, presetIndex).FloatingLabel(a.tr("服务商"))
	preset.OnSelect(func(i int) {
		v := providerPresets[i]
		presetIndex = i
		suggested := v.name
		if i == len(providerPresets)-1 {
			suggested = ""
		}
		if name.Text() == "" || name.Text() == previousName {
			name.SetText(suggested)
		}
		previousName = suggested
		selectedKind = v.kind
		kind.SetSelected(max(0, slices.Index(kinds, v.kind)))
		addr.SetText(v.address(a.cfg.language()))
		modelsURL.SetText("")
		format.SetSelected(0)
		cliPath.SetText("")
		model.SetText("")
		if cliPrograms[v.kind] != "" {
			model.SetText("default")
		}
		msg.SetText("")
		fields()
	})
	fields()
	if keyErr != nil {
		msg.SetText(a.tr("无法读取已保存的API密钥，可重新输入"))
	}
	save := func() {
		q := p
		q.Preset = providerPresets[preset.Selected()].name
		if providerPresets[preset.Selected()].kind != selectedKind {
			q.Preset = "自定义"
		}
		q.Name = strings.TrimSpace(name.Text())
		q.Kind = selectedKind
		q.Endpoint = strings.TrimSpace(addr.Text())
		q.Model = strings.TrimSpace(model.Text())
		q.ModelsURL = strings.TrimSpace(modelsURL.Text())
		q.Proxy = strings.TrimSpace(proxy.Text())
		q.Format = formats[format.Selected()]
		if !sameProfile() {
			q.AuthHeader = ""
		}
		if u, _ := endpointURL(q.Endpoint); officialBearer(q.Kind, u) {
			q.AuthHeader = "Bearer"
		}
		if q.Kind != "OpenAI" {
			q.Format = ""
		}
		if q.cli() {
			q.Proxy, q.ModelsURL, q.AuthHeader = "", "", ""
		}
		if q.ModelsURL != "" {
			if _, e := endpointURL(q.ModelsURL); e != nil {
				msg.SetText(a.tr(e.Error()))
				return
			}
		}
		if _, e := q.client(); e != nil {
			msg.SetText(a.tr(e.Error()))
			return
		}
		if q.ID == "" {
			q.ID = rand.Text()
		}
		if q.cli() {
			q.Endpoint = ""
			q.ModelsURL = ""
			q.Proxy = ""
			q.CLIPath = strings.TrimSpace(cliPath.Text())
			if q.CLIPath != "" && !filepath.IsAbs(q.CLIPath) {
				msg.SetText(a.tr("请选择可执行文件"))
				return
			}
			if q.Model == "" {
				q.Model = "default"
			}
		} else if _, e := endpointURL(q.Endpoint); e != nil {
			msg.SetText(a.tr(e.Error()))
			return
		}
		if q.Name == "" || (q.Model != "" && !validModelName(q.Model)) {
			msg.SetText(a.tr("请输入名称和模型ID"))
			return
		}
		if idx >= 0 && q.Preset != providerPresets[p.presetIndex()].name && (q.Endpoint != p.Endpoint || q.Kind != p.Kind) {
			q.Models, q.HiddenModels, q.Efforts = nil, nil, nil
		}
		entered := strings.TrimSpace(key.Text())
		if !sameProfile() || q.cli() || keyErr == nil && entered == "" {
			q.KeyRef = ""
		}
		if !q.cli() && entered != "" && (q.KeyRef == "" || entered != savedKey) {
			ref := "ai-" + rand.Text()
			if e := keyring.Set(credentialsService, ref, entered); e != nil {
				msg.SetText(e.Error())
				return
			}
			q.KeyRef = ref
		}
		cfg := a.cfg
		cfg.Providers = slices.Clone(cfg.Providers)
		if idx < 0 {
			cfg.Providers = append(cfg.Providers, q)
		} else {
			cfg.Providers[idx] = q
		}
		if !a.savePreferences(cfg) {
			if q.KeyRef != "" && q.KeyRef != p.KeyRef {
				_ = keyring.Delete(credentialsService, q.KeyRef)
			}
			return
		}
		if p.KeyRef != "" && p.KeyRef != q.KeyRef {
			_ = keyring.Delete(credentialsService, p.KeyRef)
		}
		a.doc.CloseDialog()
		if a.page == "ai-settings" {
			a.aiSettings()
		}
	}
	form := ui.Column(preset, name, protocol, addr, keyRow, cliPath, modelsURL, proxy, model, msg).
		FillWidth().Gap(8).Padding(2, 16, 6, 2)
	title := "添加服务商"
	if idx >= 0 {
		title = "编辑服务商"
	}
	a.showDialog(ui.Dialog(a.tr(title), ui.ScrollView(form).Fill(),
		ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), save)).Width(540).Height(570), nil)
}
func (a *workspace) terminalExcerpt(t *tab) string {
	if t == nil || t.term == nil || t.term.ended {
		return ""
	}
	s := t.term.screen
	_, rows := s.Size()
	lines := make([]string, 0, rows)
	for i := max(0, rows-a.cfg.AI.lines()); i < rows; i++ {
		lines = append(lines, strings.TrimRight(s.RowText(i), " "))
	}
	v := strings.Join(lines, "\n")
	if a.cfg.AI.ShowSecrets {
		return v
	}
	return terminalContext(v)
}
func (a *workspace) showChat() {
	a.aiPaneContext = nil
	if a.aiCancel != nil {
		a.aiCancel()
		a.aiCancel = nil
	}
	a.aiGeneration++
	models := availableModels(a.cfg.Providers)
	historyButton := a.chatHistoryButton()
	status := ui.WrappedText("").Muted().FontSize(12).Hidden(true)
	feedback := func(s string) { status.SetText(s).Hidden(s == "") }
	saveButton := iconButton("save", a.tr("保存"), nil)
	saving := false
	updateSave := func() {
		saveButton.Hidden(a.cfg.AI.savesChats()).Disabled(saving || len(a.aiChat) == 0 || a.aiCancel != nil).Busy(saving)
	}
	saveButton.OnClick(func() {
		if saving || a.cfg.AI.savesChats() || len(a.aiChat) == 0 || a.aiCancel != nil {
			return
		}
		saving = true
		updateSave()
		generation := a.aiGeneration
		a.persistConversation(func(err error) {
			saving = false
			updateSave()
			if err != nil {
				if generation == a.aiGeneration {
					feedback(a.tr(err.Error()))
				} else {
					a.notice(err.Error())
				}
			} else if generation == a.aiGeneration && a.aiCancel == nil {
				feedback(a.tr("已保存"))
			}
		})
	})
	updateSave()
	if len(models) == 0 {
		a.aiPaneContext = updateSave
		a.setAssistantPanel("chat", ui.Column(a.assistantHeader(a.tr("AI"), saveButton, historyButton), ui.Separator(), ui.Text(a.tr("请添加服务商并启用模型。")).Muted().FillWidth(), ui.Row(iconButton("plus", a.tr("添加服务商"), func() { a.modelForm(-1) }), iconButton("settings", a.tr("模型服务商"), a.aiSettings)).Gap(4), status).Fill().Padding(12).Gap(10))
		return
	}
	if a.aiProviderID == "" {
		a.aiProviderID = a.cfg.defaultAIProvider()
	}
	var providers []aiProvider
	var providerNames []string
	for _, v := range a.cfg.Providers {
		if !v.Disabled && slices.ContainsFunc(models, func(m aiProvider) bool { return m.ID == v.ID }) {
			providers = append(providers, v)
			providerNames = append(providerNames, v.Name)
		}
	}
	providerIndex := max(0, slices.IndexFunc(providers, func(v aiProvider) bool { return v.ID == a.aiProviderID }))
	provider := providers[providerIndex]
	a.aiProviderID = provider.ID
	var names []string
	for _, v := range models {
		if v.ID == provider.ID {
			names = append(names, v.Model)
		}
	}
	modelIndex := slices.Index(names, a.aiModel)
	if modelIndex < 0 {
		modelIndex = max(0, slices.Index(names, provider.defaultModel()))
	}
	p := provider
	p.Model = names[modelIndex]
	a.aiModel = p.Model
	selectProvider := ui.Select(providerNames, providerIndex).Label(a.tr("服务商")).Tooltip(provider.Name).Grow(1).Height(32).Clip()
	selectModel := ui.Select(names, modelIndex).Label(a.tr("模型")).Tooltip(p.Model).Grow(1).Height(32).Clip()
	selectProvider.OnSelect(func(i int) { a.aiProviderID = providers[i].ID; a.aiModel = ""; a.showChat() })
	selectModel.OnSelect(func(i int) { a.aiModel = names[i]; a.showChat() })
	view := ui.Column().FillWidth().Gap(12)
	var draftActions []*ui.Element
	canSaveDraft := func() bool {
		t := a.aiTarget
		return a.validChatTarget(t) && t.profile != nil && t.profile.Protocol == "SSH" && t.term != nil && !t.term.ended
	}
	paint := func() {
		draftActions = nil
		var blocks []*ui.Element
		for _, m := range a.aiChat {
			if m.Role == "user" {
				card := ui.Card(ui.WrappedText(m.Content).SelectableText().FillWidth()).Padding(10).FillWidth()
				for _, im := range m.Images {
					card.Append(ui.WrappedText(im.Name).Muted())
				}
				blocks = append(blocks, card)
			} else {
				reply := a.chatReply(m)
				actions := ui.Row(iconButton("copy", a.tr("复制回复"), func() { a.w.SetClipboard(m.Content) }))
				save := iconButton("save", a.tr("保存远程文本文件"), func() {
					if canSaveDraft() {
						a.saveAssistantDraft(a.aiTarget, m.Content)
					}
				}).Hidden(!canSaveDraft())
				draftActions = append(draftActions, save)
				actions.Append(save)
				blocks = append(blocks, ui.Column(reply, actions).FillWidth())
			}
		}
		view.Children(blocks...)
	}
	paint()
	edit := ui.TextArea(a.aiDraft).Label(a.tr("问题")).Placeholder(a.tr("输入问题，@添加上下文")).FillWidth().Height(78)
	style := ui.Select(a.trOptions([]string{"问答", "托管"}), 0).Label(a.tr("回答方式")).Width(110).Height(32)
	if a.aiAgent {
		style.SetSelected(1)
	}
	risk := ui.Select(a.trOptions([]string{"低风险", "中风险", "高风险"}), a.cfg.AI.riskLevel()).Label(a.tr("风险级别")).Width(90).Height(32).Hidden(!a.aiAgent)
	if a.aiRisk != nil {
		risk.SetSelected(*a.aiRisk)
	}
	risk.OnSelect(func(i int) { a.aiRisk = &i })
	style.OnSelect(func(i int) { a.aiAgent = i == 1; risk.Hidden(!a.aiAgent) })
	images := slices.Clone(a.aiImages)
	attachments := ui.Row().Gap(4).Hidden(true)
	var send, stop *ui.Element
	readingAttachment := false
	updateSend := func() {
		if send != nil {
			send.Disabled(a.aiCancel != nil || readingAttachment || strings.TrimSpace(edit.Text()) == "" && len(images) == 0)
		}
	}
	var refresh func()
	refresh = func() {
		updateSend()
		a.aiImages = slices.Clone(images)
		var items []*ui.Element
		for i, img := range images {
			removeLabel := a.tr("移除附件")
			remove := iconButton("close", removeLabel, func() { images = slices.Delete(images, i, i+1); refresh() }).Tooltip(removeLabel)
			items = append(items, ui.Row(ui.Text(img.Name).Clip(), remove).Gap(2))
		}
		attachments.Children(items...).Hidden(len(items) == 0)
	}
	refresh()
	stop = iconButton("stop", a.tr("停止"), func() {
		if a.aiCancel != nil {
			a.aiCancel()
		}
	}).Disabled(true)
	send = iconButton("send", a.tr("发送"), func() {
		prompt := strings.TrimSpace(edit.Text())
		if prompt == "" && len(images) == 0 || a.aiCancel != nil {
			return
		}
		diagnostics := a.aiAgent
		target, prefs, lang := a.aiTarget, a.cfg.AI, a.cfg.Language
		prefs.AutoRisk = risk.Selected()
		if diagnostics && !a.validChatTarget(target) {
			feedback(a.tr("请先选择终端连接"))
			return
		}
		if !a.cfg.AI.ShowSecrets {
			prompt = redactSensitive(prompt)
		}
		if len(prompt) > (a.cfg.AI.attachmentLimit()<<20)+65536 {
			feedback(a.tr("问题过长"))
			return
		}
		history := append(slices.Clone(a.aiChat), chatTurn{Role: "user", Content: prompt, Images: slices.Clone(images)})
		for len(history) > 1 && history[0].Role != "user" {
			history = history[1:]
		}
		ctx, cancel := context.WithCancel(a.ctx)
		a.aiCancel = cancel
		generation := a.aiGeneration
		send.Disabled(true).Busy(true)
		stop.Disabled(false)
		selectModel.Disabled(true)
		selectProvider.Disabled(true)
		style.Disabled(true)
		risk.Disabled(true)
		edit.ReadOnly(true)
		a.aiPaneContext()
		feedback("")
		started := time.Now()
		partial := ui.WrappedText("").SelectableText().FillWidth()
		view.Append(ui.WrappedText(prompt).SelectableText().Muted().FillWidth(), partial)
		var progress chatProgress
		go func() {
			if diagnostics {
				stopSession := context.AfterFunc(target.term.ctx, cancel)
				defer stopSession()
			}
			key := ""
			var e error
			if p.KeyRef != "" {
				key, e = keyring.Get(credentialsService, p.KeyRef)
			}
			answer := ""
			var usage tokenUsage
			if e == nil && diagnostics {
				request := func(ctx context.Context, turns []chatTurn, count *tokenUsage) (string, error) {
					return answerProgress(ctx, p, key, turns, nil, count)
				}
				confirm := func(label string) error {
					title := localize(lang, "确认会话诊断")
					detail := fmt.Sprintf(localize(lang, "允许将「%s」发送给%s？"), localize(lang, label), p.Name)
					_, _, err := authDialog(context.WithValue(ctx, promptWorkspace{}, a), title, detail, nil, []string{"允许本次访问"})
					return err
				}
				step := 0
				answer, e = diagnoseSession(ctx, chatContext(history), prefs, request, confirm, func(name string) (string, error) {
					step++
					title := fmt.Sprintf(localize(lang, "第%d/%d步 · %s"), step, prefs.stepLimit(), localize(lang, diagnosticTools[name].label))
					a.post(func() {
						if generation == a.aiGeneration && ctx.Err() == nil {
							feedback(title)
						}
					})
					return a.readDiagnostic(ctx, target, name)
				}, &usage)
			} else if e == nil {
				answer, e = answerProgress(ctx, p, key, chatContext(history), func(text string) {
					if !progress.update(text) {
						return
					}
					a.post(func() {
						text := progress.latest()
						if generation == a.aiGeneration && ctx.Err() == nil && a.aiPaneOpen {
							partial.SetText(text)
						}
					})
				}, &usage)
			}
			elapsedMS := max(int64(1), time.Since(started).Milliseconds())
			a.post(func() {
				if generation != a.aiGeneration {
					return
				}
				if ctx.Err() != nil {
					e = ctx.Err()
				}
				cancel()
				a.aiCancel = nil
				send.Busy(false).Disabled(false)
				stop.Disabled(true)
				selectModel.Disabled(false)
				selectProvider.Disabled(false)
				style.Disabled(false)
				risk.Disabled(false)
				edit.ReadOnly(false)
				defer func() {
					if !a.aiPaneOpen {
						a.releaseAssistantView()
					} else if a.aiPaneContext != nil {
						a.aiPaneContext()
					}
				}()
				stopped := errors.Is(e, context.Canceled)
				if stopped {
					if answer == "" {
						answer = progress.latest()
					}
					if answer != "" {
						e = nil
					}
				}
				if e != nil {
					if stopped {
						feedback(a.tr("已取消"))
					} else {
						feedback(a.tr(e.Error()))
					}
					if a.aiPaneOpen {
						paint()
					}
					return
				}
				turn := chatTurn{Role: "assistant", Content: answer, ElapsedMS: elapsedMS}
				if usage.Input > 0 || usage.Output > 0 {
					turn.Usage = &usage
				}
				a.aiChat = append(history, turn)
				edit.SetText("")
				a.aiDraft = ""
				images = nil
				refresh()
				if a.cfg.AI.savesChats() {
					a.persistConversation(nil)
				}
				if stopped {
					feedback(a.tr("已停止"))
				} else {
					feedback("")
				}
				if a.aiPaneOpen {
					paint()
				}
			})
		}()
	})
	connection := ui.Button("", nil).Label(a.tr("选择连接")).Height(32).Grow(1).Clip()
	connection.OnClick(func() {
		items := []ui.MenuItem{{Label: a.tr("未选择连接（普通问答）"), Action: func() {
			a.aiTarget = nil
			a.aiAgent = false
			style.SetSelected(0)
			risk.Hidden(true)
			a.aiPaneContext()
		}}}
		for _, t := range a.tabs {
			if a.validChatTarget(t) {
				items = append(items, ui.MenuItem{Label: a.chatTargetName(t), Action: func() { a.aiTarget = t; a.aiPaneContext() }})
			}
		}
		r := connection.Bounds()
		a.doc.ContextMenu(connection, r.X, r.Y+r.H, items...)
	})
	contextBtn := iconButton("mention", a.tr("添加上下文"), func() { a.chatContextDialog(edit) })
	edit.OnChange(func(s string) {
		a.aiDraft = s
		updateSend()
		if strings.HasSuffix(s, "@") && a.currentDialog() == nil && a.aiCancel == nil && a.aiPaneOpen {
			a.chatContextDialog(edit)
		}
	})
	var attach *ui.Element
	attach = iconButton("paperclip", a.tr("添加附件"), func() {
		a.attachChatFile(edit, feedback, func(b bool) {
			readingAttachment = b
			attach.Busy(b).Disabled(b || a.aiCancel != nil)
			updateSend()
		}, &images, refresh)
	})
	upload := iconButton("upload-file", a.tr("上传文件到SSH主机"), func() { a.chatUpload(a.aiTarget) })
	a.aiPaneContext = func() {
		updateSave()
		if !a.validChatTarget(a.aiTarget) {
			a.aiTarget = nil
		}
		title := a.tr("选择连接")
		if a.aiTarget != nil {
			title = a.chatTargetName(a.aiTarget)
		}
		busy := a.aiCancel != nil
		connection.SetText(title).Tooltip(title).Disabled(busy)
		contextBtn.Disabled(busy)
		attach.Disabled(busy || readingAttachment)
		updateSend()
		upload.Disabled(busy || !canSaveDraft())
		for _, b := range draftActions {
			b.Hidden(!canSaveDraft())
		}
	}
	a.aiPaneContext()
	clear := iconButton("plus", a.tr("新对话"), func() {
		a.aiChat = nil
		a.chatID = ""
		a.aiDraft = ""
		a.aiImages = nil
		a.aiProviderID, a.aiModel = "", ""
		a.aiRisk = nil
		a.aiAgent = false
		a.aiTarget = nil
		a.showChat()
	})
	head := a.assistantHeader(a.tr("AI"), clear, saveButton, historyButton, iconButton("settings", a.tr("模型服务商"), a.aiSettings))
	pickers := ui.Row(selectProvider, selectModel).Gap(6).FillWidth()
	tools := ui.Row(style, ui.Box().Grow(1), attach.Size(26, 30), upload.Size(26, 30), stop.Size(26, 30), send.Size(26, 30)).Gap(2).FillWidth()
	composer := ui.Card(ui.Row(connection, risk, contextBtn.Size(28, 30)).Gap(4).FillWidth(), attachments, edit, pickers, tools).Padding(6).Gap(5).FillWidth()
	a.setAssistantPanel("chat", ui.Column(head, ui.Separator(), ui.ScrollView(view).Grow(1).FillWidth(), composer, status).Padding(8).Gap(6).Fill())
}
