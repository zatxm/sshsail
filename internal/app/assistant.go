package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/httpclient"
)

type aiProvider struct {
	ID, Name, Kind, Endpoint, Model, KeyRef        string
	UseProxy                                       bool `json:",omitempty"`
	proxyURL                                       string
	mobile                                         bool
	Preset, ModelsURL, Format, AuthHeader, CLIPath string            `json:",omitempty"`
	Disabled                                       bool              `json:",omitempty"`
	Models, HiddenModels                           []string          `json:",omitempty"`
	Efforts                                        map[string]string `json:",omitempty"`
}

// A single failed submission can be restored locally. References and raw drafts
// must never enter saved conversation data or be replayed without user input.
type chatRetry struct {
	question chatTurn
	draft    string
	refs     []chatReference
	reason   string
	stopped  bool
	steps    chatSteps
}

type chatTurn struct {
	Changes      *zTurnChanges `json:"zcode_changes,omitempty"`
	ZCodeRun     *zCodeRecord  `json:"zcode_run,omitempty"`
	ZCodeJobs    []zCodeJob    `json:"zcode_jobs,omitempty"`
	ContextStart bool          `json:"context_start,omitempty"`
	Notice       string        `json:"notice,omitempty"`
	Interrupted  bool          `json:"interrupted,omitempty"`
	Steps        chatSteps     `json:"steps,omitempty"`
	Failed       bool          `json:"failed,omitempty"`
	Role         string        `json:"role"`
	Content      string        `json:"content"`
	Images       []chatImage   `json:"images,omitempty"`
	Usage        *tokenUsage   `json:"usage,omitempty"`
	ElapsedMS    int64         `json:"elapsed_ms,omitempty"`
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

func endpointURL(raw string) (*url.URL, error) { return httpclient.ParseURL(raw, false) }

func requestAnswer(ctx context.Context, p aiProvider, key string, history []chatTurn) (string, error) {
	return answerProgress(ctx, p, key, history, nil, nil)
}
func answerProgress(ctx context.Context, p aiProvider, key string, history []chatTurn, update func(string), usage *tokenUsage) (string, error) {
	return providerAnswer(ctx, p, key, history, update, usage, nil)
}

func (p aiProvider) chatRoute() string {
	if p.Kind == "Anthropic" {
		return "/messages"
	}
	if p.Format == "Responses" {
		return "/responses"
	}
	return "/chat/completions"
}

func providerAnswer(ctx context.Context, p aiProvider, key string, history []chatTurn, update func(string), usage *tokenUsage, tools *[]assistantCall) (string, error) {
	if p.cli() {
		if tools != nil {
			history = p.textToolHistory(history)
		}
		return cliReply(ctx, p, history, usage)
	}
	original := history
	var system string
	if p.Kind == "Anthropic" && len(history) > 0 && history[0].Role == "system" {
		system, history = history[0].Content, history[1:]
	}
	suffix := p.chatRoute()
	messages := chatMessages(history, p)
	body := map[string]any{"model": p.Model, "messages": messages, "max_tokens": 2048}
	if suffix == "/messages" {
		if system != "" {
			body["system"] = system
		}
	} else if suffix == "/responses" {
		body = map[string]any{"model": p.Model, "input": messages, "max_output_tokens": 2048, "store": false}
	}
	if tools != nil {
		body["tools"] = assistantFunctions(p)
		if p.Kind == "Anthropic" {
			body["tool_choice"] = map[string]any{"type": "auto", "disable_parallel_tool_use": true}
		} else {
			body["parallel_tool_calls"] = false
		}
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
			body["output_config"] = map[string]string{"effort": effort}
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
		return "", httpclient.RedactError(e)
	}
	defer res.Body.Close()
	if tools != nil && (res.StatusCode == 400 || res.StatusCode == 422) {
		// Some compatible endpoints only support text. Retry rejected schemas
		// without native tools, never repeat a successful request.
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
		msg := strings.ToLower(string(detail))
		if strings.Contains(msg, "tool") || strings.Contains(msg, "function") {
			res.Body.Close()
			return providerAnswer(ctx, p, key, p.textToolHistory(original), update, usage, nil)
		}
	}
	if res.StatusCode/100 != 2 {
		return "", &providerHTTPError{suffix, res.StatusCode}
	}
	if update != nil && strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		return streamedAnswer(res.Body, update, usage)
	}
	var result modelReply
	if e = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&result); e != nil {
		return "", e
	}
	usage.add(result.Usage)
	finishErr := result.finishError()
	if tools != nil {
		if finishErr != nil {
			return "", finishErr
		}
		*tools, e = result.toolRequests(suffix)
		if e != nil || len(*tools) > 0 {
			return "", e
		}
	}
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
	// A provider with native tools must identify calls separately from
	// ordinary assistant text, including quoted examples of JSON commands.
	if tools != nil {
		if call, err := parseAssistantCall(answer); err != nil || call.name != "" {
			return "", errors.New("模型未发起工具调用，未执行操作")
		}
	}
	if finishErr != nil {
		if errors.Is(finishErr, errOutputLimit) {
			return answer, finishErr
		}
		return "", finishErr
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
	proxy := ui.Switch(a.tr("代理"), p.UseProxy)
	formats := []string{"Chat Completions", "Responses"}
	format := ui.Select(formats, max(0, slices.Index(formats, p.Format))).FloatingLabel(a.tr("请求格式"))
	msg := ui.Text("").TextColor(a.cfg.colorTheme().Danger).FillWidth()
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
		q.UseProxy = proxy.Checked()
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
			q.ModelsURL, q.AuthHeader = "", ""
		}
		if q.ModelsURL != "" {
			if _, e := endpointURL(q.ModelsURL); e != nil {
				msg.SetText(a.tr(e.Error()))
				return
			}
		}
		if _, e := selectedProxy(q.UseProxy, a.cfg.ProxyURL); e != nil {
			msg.SetText(a.tr(e.Error()))
			return
		}
		if q.ID == "" {
			q.ID = rand.Text()
		}
		if q.cli() {
			q.Endpoint = ""
			q.ModelsURL = ""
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
			if e := credentials.Set(ref, entered); e != nil {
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
				_ = credentials.Delete(q.KeyRef)
			}
			return
		}
		if p.KeyRef != "" && p.KeyRef != q.KeyRef {
			_ = credentials.Delete(p.KeyRef)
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
	a.resetChatLayout()
	a.aiPaneContext = nil
	if a.aiCancel != nil {
		a.aiCancel()
		a.aiCancel = nil
	}
	a.aiGeneration++
	models := availableModels(a.cfg.Providers)
	a.zCodeMode = a.cfg.ZCode.Enabled && (a.zCodeMode || len(models) == 0)
	if a.zCodeMode {
		a.showZCode()
		return
	}
	historyButton := a.chatHistoryButton(a.chatMode())
	status := ui.WrappedText("").Muted().FontSize(12).Hidden(true)
	feedback := func(s string) { status.Muted().SetText(s).Hidden(s == "") }
	showError := func(s string) { status.TextColor(a.cfg.colorTheme().Danger).SetText(s).Hidden(s == "") }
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
					showError(a.tr(err.Error()))
				} else {
					a.noticeError(err.Error())
				}
			} else if generation == a.aiGeneration && a.aiCancel == nil {
				status.TextColor(SuccessColor(a.cfg.colorTheme().Background)).SetText(a.tr("已保存")).Hidden(false)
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
	for _, v := range a.cfg.Providers {
		if !v.Disabled && slices.ContainsFunc(models, func(m aiProvider) bool { return m.ID == v.ID }) {
			providers = append(providers, v)
		}
	}
	providerIndex := max(0, slices.IndexFunc(providers, func(v aiProvider) bool { return v.ID == a.aiProviderID }))
	provider := providers[providerIndex]
	if provider.ID != a.aiProviderID {
		a.aiEffort = nil
	}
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
	if a.aiModel != "" && a.aiModel != p.Model && len(a.aiChat) > 0 {
		feedback(a.trf("原模型不可用，已选择%s", p.Model))
	}
	if a.aiModel != p.Model {
		a.aiEffort = nil
	}
	a.aiModel = p.Model
	theme := a.cfg.colorTheme()
	modelButton := a.chatModelButton(providers, providerIndex, names, modelIndex)
	view := ui.Column().FillWidth().Gap(14).Padding(4, 6, 4, 0)
	hintTitle := ui.Text("").Bold().FontSize(16)
	hintText := ui.WrappedText("").Muted().FillWidth()
	welcome := ui.Column(hintTitle, hintText).Gap(7).Padding(16, 8).FillWidth()
	var draftActions []*ui.Element
	var retryEdit, resume *ui.Element
	var restore, continueReply func()
	canSaveDraft := func() bool {
		t := a.aiTarget
		return !a.aiGeneralChat && a.validChatTarget(t) && t.profile != nil && t.profile.Protocol == "SSH" && t.term != nil && !t.term.ended
	}
	paint := func() {
		draftActions = nil
		retryEdit, resume = nil, nil
		a.resetChatLayout()
		var blocks []*ui.Element
		for i, m := range a.aiChat {
			if m.Role == "user" {
				if m.ContextStart {
					blocks = append(blocks, ui.Text(a.tr("从这里开始新上下文")).Muted().FontSize(12))
				}
				blocks = append(blocks, a.chatQuestion(m))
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
				if i == len(a.aiChat)-1 && m.Interrupted && a.aiRetry == nil {
					resume = ui.Button(a.tr("继续生成"), continueReply)
					actions.Append(resume)
				}
				blocks = append(blocks, ui.Column(reply, actions).Gap(4).FillWidth())
			}
		}
		if retry := a.aiRetry; retry != nil {
			blocks = append(blocks, a.chatQuestion(retry.question))
			if len(retry.steps) > 0 {
				blocks = append(blocks, a.chatStepList(retry.steps))
			}
			message := ui.WrappedText(retry.reason).FillWidth().FontSize(13)
			if retry.stopped {
				message.Muted()
			} else {
				message.TextColor(theme.Danger)
			}
			retryEdit = ui.Button(a.tr("重新编辑"), restore)
			blocks = append(blocks, ui.Column(message, ui.Row(retryEdit)).Gap(6).FillWidth())
		}
		if len(blocks) == 0 {
			blocks = append(blocks, welcome)
		}
		view.Children(blocks...)
	}
	edit := ui.WrappedTextArea(a.aiDraft).Label(a.tr("问题")).Placeholder(a.tr("输入问题，@添加上下文")).Height(72)
	mode, modeName := a.chatModeButton()
	permission, updatePermission := a.chatPermissionButton()
	images := slices.Clone(a.aiImages)
	chips := ui.Column().FillWidth().Gap(3)
	attachments := ui.ScrollView(chips).Padding(0, 8).FillWidth().Hidden(true)
	var send, stop *ui.Element
	source := p.chatSource()
	share := ui.Checkbox(a.tr("附带之前的对话和图片"), false)
	destination := ui.Column(ui.Text(a.trf("服务商已切换至%s", p.Name)).Muted().FontSize(13).Clip().Tooltip(p.Name).FillWidth(), share).FillWidth().Gap(4)
	includesHistory := func() bool { return !a.differentChatSource(source) || share.Checked() }
	sendTheme := theme
	readingAttachment := false
	canRestore := func() bool {
		return edit.Text() == "" && len(images) == 0 && len(a.aiReferences) == 0 && !readingAttachment && a.aiCancel == nil
	}
	updateSend := func() {
		destination.Hidden(!a.differentChatSource(source))
		share.Disabled(a.aiCancel != nil)
		if retryEdit != nil {
			retryEdit.Disabled(!canRestore())
		}
		if resume != nil {
			resume.Hidden(!a.aiGeneralChat).Disabled(!canRestore() || !includesHistory())
		}
		if send != nil {
			disabled := a.aiCancel != nil || readingAttachment || strings.TrimSpace(edit.Text()) == "" && len(images) == 0 && len(a.aiReferences) == 0
			bg := theme.Accent
			sendTheme.Muted = theme.AccentText
			if disabled {
				bg.A = 42
				sendTheme.Muted = theme.Text
			}
			send.Disabled(disabled).Background(bg)
		}
	}
	share.OnToggle(func(bool) { updateSend() })
	var refresh func()
	refresh = func() {
		updateSend()
		a.aiImages = slices.Clone(images)
		var items []*ui.Element
		chip := func(label string, remove func()) {
			button := sizedIconButton("close", a.tr("移除附件"), 14, remove).Size(24, 24).Disabled(a.aiCancel != nil)
			items = append(items, ui.Row(ui.Text(label).FontSize(13).Clip().Grow(1).Tooltip(label), button).Padding(0, 3, 0, 8).FillWidth().Height(26).Background(theme.Raised).Radius(7))
		}
		for i, ref := range a.aiReferences {
			chip(ref.label, func() { a.aiReferences = slices.Delete(a.aiReferences, i, i+1); refresh() })
		}
		for i, img := range images {
			chip(img.Name, func() { images = slices.Delete(images, i, i+1); refresh() })
		}
		chips.Children(items...)
		attachments.Height(float32(min(3, len(items)) * 29)).Hidden(len(items) == 0)
	}
	refresh()
	actionTheme := theme
	actionTheme.Muted = theme.AccentText
	stop = sizedIconButton("stop", a.tr("停止"), 16, func() {
		if a.aiCancel != nil {
			a.aiCancel()
		}
	}, &actionTheme).Size(34, 34).Radius(17).Background(theme.Accent).Hidden(true)
	submit := func() {
		prompt := strings.TrimSpace(edit.Text())
		if prompt == "" && len(images) == 0 && len(a.aiReferences) == 0 || a.aiCancel != nil || readingAttachment {
			return
		}
		provider := p
		provider.proxyURL = a.cfg.ProxyURL
		if a.aiEffort != nil {
			provider.Efforts = map[string]string{p.Model: *a.aiEffort}
		}
		appMode := !a.aiGeneralChat
		target, prefs, lang := a.aiTarget, a.cfg.AI, a.cfg.Language
		prefs.Permission = a.chatPermission()
		history, turns, err := a.prepareChat(prompt, images, includesHistory())
		if err != nil {
			showError(a.tr(err.Error()))
			return
		}
		ctx, cancel := context.WithCancel(a.ctx)
		a.aiCancel = cancel
		a.aiPolicyStopped = false
		generation, backupRevision := a.aiGeneration, a.backupRevision
		binding := chatBinding{cancel: cancel}
		if appMode && target != nil {
			binding.bind(assistantSession{target, a.assistantSessionLabel(target)})
			if b := a.fileView; b != nil && b.owner == target && b.visible() && !b.loading {
				binding.directory = chatDirectory{view: b, listID: b.listID, dir: b.dir}
			}
		}
		// History and the request now own the submitted turn. The editor belongs
		// to the next draft, including while a response is streaming.
		if a.aiRetry != nil {
			a.aiRetry = nil
			paint()
		}
		if resume != nil {
			resume.Hidden(true)
			resume = nil
		}
		draft, refs := edit.Text(), a.aiReferences
		edit.SetText("")
		a.aiDraft = ""
		a.aiReferences = nil
		images = nil
		send.Disabled(true)
		stop.Hidden(false)
		send.Hidden(true)
		refresh()
		modelButton.Disabled(true)
		mode.Disabled(true)
		permission.Disabled(true)
		a.aiPaneContext()
		feedback("")
		started := time.Now()
		partial := ui.WrappedText("").SelectableText().FillWidth()
		if len(a.aiChat) == 0 {
			view.Children()
		}
		view.Append(a.chatQuestion(history[len(history)-1]), partial)
		var progress chatProgress
		go func() {
			defer binding.release()
			key := ""
			var e error
			if provider.KeyRef != "" {
				key, e = credentials.Get(provider.KeyRef)
			}
			answer := ""
			var usage tokenUsage
			var steps chatSteps
			if e == nil && appMode {
				binding.choose = func(call assistantCall) (assistantSession, error) {
					return a.chooseChatTerminal(ctx, generation, call, provider.Name)
				}
				confirm := func(call assistantCall) error {
					// The close dialog always confirms the exact tab before removal.
					if call.name == "close_session" {
						return nil
					}
					label := call.title(lang)
					if assistantTools[call.name].terminal {
						label += " · " + binding.label
					}
					detail := fmt.Sprintf(localize(lang, "允许将「%s」发送给%s？"), label, provider.Name)
					button := "允许本次访问"
					if call.name == "restart_app" {
						button = "重启"
						detail = localize(lang, "确定重启SshSail？当前会话将关闭。")
					} else if assistantTools[call.name].action {
						button = "允许本次执行"
						detail = fmt.Sprintf(localize(lang, "允许执行「%s」？"), label)
					}
					_, _, err := authDialogWithPreview(context.WithValue(ctx, promptWorkspace{}, a), localize(lang, "确认操作"), detail, call.content, nil, []string{button})
					return err
				}
				var receipts []string
				execute := func(call assistantCall) (value string, err error) {
					step := steps.next()
					defer func() { steps.record(call.name, err) }()
					title := fmt.Sprintf(localize(lang, "第%d/%d步 · %s"), step, prefs.stepLimit(), call.title(lang))
					if prefs.stepLimit() == 0 {
						title = fmt.Sprintf(localize(lang, "第%d步 · %s"), step, call.title(lang))
					}
					a.post(func() {
						if generation == a.aiGeneration && ctx.Err() == nil {
							feedback(title)
						}
					})
					call.backupRevision = backupRevision
					if call.usesDirectory() {
						call.directory = &binding.directory
					}
					if assistantTools[call.name].files {
						call.progress = func(text string) {
							if generation == a.aiGeneration && ctx.Err() == nil && a.aiPaneOpen {
								feedback(text)
							}
						}
					}
					if call.name == "close_session" {
						binding.beforeClose(call)
					}
					value, err = a.runAssistantTool(ctx, binding.tab, call, generation)
					if err == nil {
						binding.applied(call)
					}
					if err == nil && call.more {
						receipts = append(receipts, value)
						text := strings.Join(receipts, "\n")
						a.post(func() {
							if generation == a.aiGeneration && ctx.Err() == nil && a.aiPaneOpen {
								partial.SetText(text)
							}
						})
					}
					return value, err
				}
				answer, e = binding.runAppChat(ctx, turns, prefs, provider.appRequest(key), confirm, execute, &usage)
			} else if e == nil {
				answer, e = answerProgress(ctx, provider, key, turns, func(text string) {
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
			elapsed := time.Since(started)
			if e != nil {
				operation := "general"
				if appMode {
					operation = "app"
				}
				logAIFailure(operation, provider, elapsed, e)
			}
			elapsedMS := max(int64(1), elapsed.Milliseconds())
			a.post(func() {
				if generation != a.aiGeneration {
					return
				}
				if e == nil && answer == "" {
					e = ctx.Err()
				}
				cancel()
				a.aiCancel = nil
				send.Hidden(false)
				stop.Hidden(true)
				refresh()
				modelButton.Disabled(false)
				mode.Disabled(false)
				permission.Disabled(false)
				defer func() {
					if !a.aiPaneOpen {
						a.releaseAssistantView()
					} else if a.aiPaneContext != nil {
						a.aiPaneContext()
					}
				}()
				turn := chatTurn{Role: "assistant", Content: answer, Steps: steps, ElapsedMS: elapsedMS}
				stopped := false
				if e != nil {
					var job assistantJobFailure
					keep := answer != "" || errors.As(e, &job)
					var reason string
					reason, stopped = a.chatFailure(e)
					if stopped && a.aiPolicyStopped {
						reason = a.tr("权限或隐私设置已更改，已停止后续操作")
					}
					if !keep {
						if a.aiPaneOpen {
							a.aiRetry = &chatRetry{
								question: history[len(history)-1], draft: draft, refs: refs,
								reason: reason, stopped: stopped, steps: steps,
							}
							feedback("")
							paint()
							updateSend()
						}
						return
					}
					if turn.Content == "" {
						turn.Content = reason
					} else {
						turn.Notice = reason
						turn.Interrupted = !appMode && !errors.Is(e, errFiltered)
					}
					turn.Failed = !stopped
				}
				if usage.Input > 0 || usage.Output > 0 {
					turn.Usage = &usage
				}
				a.aiChat = append(history, turn)
				a.aiChatSource = source
				refresh()
				if a.cfg.AI.savesChats() {
					a.persistConversation(nil)
				}
				if stopped && turn.Notice == "" {
					feedback(a.tr("已停止"))
				} else {
					feedback("")
				}
				if a.aiPaneOpen && (theme != a.cfg.colorTheme() || lang != a.cfg.Language) {
					a.showChat()
				} else if a.aiPaneOpen {
					paint()
				}
			})
		}()
	}
	send = sizedIconButton("up", a.tr("发送"), 20, submit, &sendTheme).Size(34, 34).Radius(17)
	restore = func() {
		retry := a.aiRetry
		if retry == nil || !canRestore() {
			return
		}
		a.aiRetry = nil
		a.aiDraft, a.aiReferences = retry.draft, retry.refs
		images = slices.Clone(retry.question.Images)
		edit.SetText(retry.draft)
		paint()
		feedback("")
		refresh()
	}
	continueReply = func() {
		if !a.aiGeneralChat || resume == nil || !canRestore() || !includesHistory() {
			return
		}
		prompt := a.tr("请从上一条回复中断的位置继续，不要重复已有内容。")
		// A large partial reply may be outside the provider's history window.
		if len(chatContext(append(slices.Clone(a.aiChat), chatTurn{Role: "user", Content: prompt}))) < 3 {
			showError(a.tr("上条回复过长，请复制末尾内容后继续提问"))
			return
		}
		edit.SetText(prompt)
		submit()
	}
	paint()
	targetName := ui.Text("").FontSize(13).Muted().Grow(1).Clip()
	connection := ui.Row(sizedGlyph("terminal", 16), targetName).Label(a.tr("选择连接")).Height(28).Padding(0, 7).Gap(5).Radius(8).Clip()
	connection.OnClick(func() {
		items := []ui.MenuItem{{Label: a.tr("不关联终端"), Action: func() {
			a.linkChatTerminal(nil)
		}}}
		for _, t := range a.tabs {
			if a.validChatTarget(t) {
				items = append(items, ui.MenuItem{Label: a.chatTargetName(t), Action: func() { a.linkChatTerminal(t) }})
			}
		}
		r := connection.Bounds()
		a.doc.ContextMenu(connection, r.X, r.Y+r.H, items...)
	})
	edit.OnChange(func(s string) {
		a.aiDraft = s
		updateSend()
		if strings.HasSuffix(s, "@") && a.currentDialog() == nil && a.aiCancel == nil && a.aiPaneOpen {
			a.chatContextDialog(edit, refresh)
		}
	})
	add := iconButton("plus", a.tr("添加"), nil).Size(32, 32).Radius(16)
	add.OnClick(func() {
		items := []ui.MenuItem{
			{Label: a.tr("添加附件"), Action: func() {
				a.attachChatFile(showError, func(b bool) {
					readingAttachment = b
					add.Busy(b).Disabled(b || a.aiCancel != nil)
					mode.Disabled(b || a.aiCancel != nil)
					updateSend()
				}, &images, refresh)
			}},
			{Label: a.tr("添加上下文"), Action: func() { a.chatContextDialog(edit, refresh) }},
			{Label: a.tr("发送预览"), Action: func() {
				_, turns, err := a.prepareChat(edit.Text(), images, includesHistory())
				if err != nil {
					showError(a.tr(err.Error()))
					return
				}
				feedback("")
				a.showDialog(a.chatPreview(p, turns), nil)
			}},
		}
		if canSaveDraft() {
			items = append(items, ui.MenuItem{Label: a.tr("上传文件到SSH主机"), Action: func() {
				if err := a.chatUpload(a.aiTarget, false); err != nil {
					showError(a.tr(err.Error()))
				}
			}})
		}
		r := add.Bounds()
		a.doc.ContextMenu(add, r.X, r.Y+r.H, items...)
	})
	sessionRow := ui.Row(mode, ui.Column(connection).AlignItems(ui.Start).Grow(1)).Gap(4).FillWidth()
	reopenScript := ui.Button(a.tr("查看脚本运行"), func() { a.setScriptPaneVisible(true) }).FillWidth()
	a.aiPaneContext = func() {
		waiting := a.scriptPanel != nil && a.scriptPanel.receipt != nil || a.scriptBatch != nil && a.scriptBatch.receipt != nil
		reopenScript.Hidden(a.aiGeneralChat || a.aiCancel == nil || !waiting)
		connection.Hidden(a.aiGeneralChat)
		if a.aiGeneralChat {
			modeName.SetText(a.tr("通用"))
			hintTitle.SetText(a.tr("通用"))
			hintText.SetText(a.tr("直接与模型对话，不调用应用工具。"))
		} else {
			modeName.SetText("App")
			hintTitle.SetText(a.tr("需要我做什么？"))
			hintText.SetText(a.tr("试试“关联测试机并查看内存占用”，或“打开主机列表”。"))
		}
		updatePermission()
		updateSave()
		if !a.validChatTarget(a.aiTarget) {
			a.aiTarget = nil
		}
		title := a.tr("选择连接")
		if a.aiTarget != nil {
			title = a.chatTargetName(a.aiTarget)
		}
		busy := a.aiCancel != nil
		targetName.SetText(title)
		connection.Tooltip(title).Disabled(busy)
		add.Disabled(busy || readingAttachment)
		updateSend()
		for _, b := range draftActions {
			b.Hidden(!canSaveDraft())
		}
	}
	a.aiPaneContext()
	clear := iconButton("plus", a.tr("新对话"), func() {
		a.aiChat = nil
		a.aiChatSource = ""
		a.aiRetry = nil
		a.chatID = ""
		a.aiDraft = ""
		a.aiImages = nil
		a.aiProviderID, a.aiModel = "", ""
		a.aiReferences = nil
		a.aiPermission = nil
		a.aiEffort = nil
		a.aiTarget = nil
		a.showChat()
	})
	head := a.assistantHeader(a.tr("AI"), clear, saveButton, historyButton, iconButton("settings", a.tr("模型服务商"), a.aiSettings))
	tools := ui.Row(add, permission, ui.Column(modelButton).AlignItems(ui.End).Grow(1), stop, send).Gap(3).Padding(0, 5).FillWidth()
	field := ui.InputGroup(edit, nil, nil).FillWidth().Border(theme.Surface).Background(theme.Surface).Radius(18)
	composer := ui.Column(attachments, field, tools).Padding(6, 5, 10, 5).Gap(2).FillWidth().Radius(24).Border(theme.Border).Background(theme.Surface)
	footer := ui.Column(destination, sessionRow, composer).Gap(5).FillWidth()
	a.setAssistantPanel("chat", ui.Column(head, ui.ScrollView(view).Grow(1).FillWidth(), status, reopenScript, footer).Padding(10).Gap(8).Fill())
}
