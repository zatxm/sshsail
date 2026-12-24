package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/httpclient"
)

type aiPrefs struct {
	Permission                  int
	MaxSteps                    *int `json:",omitempty"`
	DefaultProvider             string
	ContextLines, AttachmentMiB int
	ShowSecrets                 bool
	KeepHistory                 *bool `json:",omitempty"`
}

func (p aiPrefs) savesChats() bool { return p.KeepHistory == nil || *p.KeepHistory }

func (p aiPrefs) lines() int {
	if p.ContextLines <= 0 {
		return 80
	}
	return min(p.ContextLines, 500)
}
func (p aiPrefs) attachmentLimit() int {
	if p.AttachmentMiB <= 0 {
		return 2
	}
	return min(p.AttachmentMiB, 10)
}
func (p aiProvider) names() []string {
	names := slices.Clone(p.Models)
	if p.Model != "" {
		names = slices.DeleteFunc(names, func(n string) bool { return n == p.Model })
		names = append([]string{p.Model}, names...)
	}
	return names
}

func (p aiProvider) defaultModel() string {
	if p.Model != "" {
		return p.Model
	}
	for _, name := range p.Models {
		if !slices.Contains(p.HiddenModels, name) {
			return name
		}
	}
	return ""
}

func (p *aiProvider) removeModel(name string) {
	match := func(n string) bool { return n == name }
	p.Models = slices.DeleteFunc(p.names(), match)
	p.HiddenModels = slices.DeleteFunc(slices.Clone(p.HiddenModels), match)
	p.Efforts = cloneEfforts(p.Efforts)
	delete(p.Efforts, name)
	if p.Model == name {
		p.Model = ""
		p.Model = p.defaultModel()
	}
}

func availableModels(providers []aiProvider) []aiProvider {
	var models []aiProvider
	for _, p := range providers {
		if p.Disabled {
			continue
		}
		for _, name := range p.names() {
			if !slices.Contains(p.HiddenModels, name) {
				v := p
				v.Model = name
				models = append(models, v)
			}
		}
	}
	return models
}
func providerBasePath(path string) string {
	path = strings.TrimRight(path, "/")
	for _, ending := range []string{"/chat/completions", "/responses", "/messages", "/models"} {
		if strings.HasSuffix(path, ending) {
			return strings.TrimSuffix(path, ending)
		}
	}
	return path
}

func providerURL(p aiProvider, suffix string) (*url.URL, error) {
	raw := p.Endpoint
	if suffix == "/models" && p.ModelsURL != "" {
		raw = p.ModelsURL
	}
	u, e := endpointURL(raw)
	if e != nil {
		return nil, e
	}
	if suffix == "/models" && p.ModelsURL != "" {
		return u, nil
	}
	root := providerBasePath(u.Path)
	if root == "" && (p.Kind == "Anthropic" || officialOpenAI(u)) {
		root = "/v1"
	}
	u.Path = root + suffix
	return u, nil
}
func (p aiProvider) client() (*http.Client, error) {
	tr, err := proxyTransport(p.UseProxy, p.proxyURL)
	if err != nil {
		return nil, err
	}
	c := httpclient.New(2 * time.Minute)
	c.Transport = tr
	return c, nil
}

func officialOpenAI(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "api.openai.com") && (u.Port() == "" || u.Port() == "443")
}

func providerOrigin(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	} else if u.Scheme == "http" {
		host = strings.TrimSuffix(host, ":80")
	}
	return u.Scheme + "://" + host
}

func officialBearer(kind string, u *url.URL) bool {
	if officialOpenAI(u) {
		return true
	}
	if kind != "OpenAI" || u == nil || u.Scheme != "https" {
		return false
	}
	base := providerOrigin(u) + providerBasePath(u.Path)
	for _, preset := range providerPresets {
		if preset.kind == "OpenAI" && (base == preset.endpoint || base == preset.chinaEndpoint) {
			return true
		}
	}
	return base == "https://api.deepseek.com"
}

func (p aiProvider) authorize(r *http.Request, key string) {
	if p.Kind == "Anthropic" {
		r.Header.Set("anthropic-version", "2023-06-01")
	}
	if key == "" {
		return
	}
	if !officialBearer(p.Kind, r.URL) && (p.AuthHeader == "x-api-key" || p.Kind == "Anthropic" && p.AuthHeader != "Bearer") {
		r.Header.Set("x-api-key", key)
	} else {
		r.Header.Set("Authorization", "Bearer "+key)
	}
}

func fetchModelList(ctx context.Context, p aiProvider, key string) ([]string, error) {
	if p.Kind == antigravityCLI {
		return agyModels(ctx, p)
	}
	u, e := providerURL(p, "/models")
	if e != nil {
		return nil, e
	}
	client, e := p.client()
	if e != nil {
		return nil, e
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	base, _ := endpointURL(p.Endpoint)
	var ids []string
	seen := map[string]bool{}
	for page := 0; page < 50; page++ {
		req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if e != nil {
			return nil, e
		}
		if base != nil && providerOrigin(base) == providerOrigin(u) {
			p.authorize(req, key)
		}
		res, e := client.Do(req)
		if e != nil {
			return nil, httpclient.RedactError(e)
		}
		var list struct {
			Data []struct{ ID string }
			More bool   `json:"has_more"`
			Last string `json:"last_id"`
		}
		if res.StatusCode/100 != 2 {
			res.Body.Close()
			return nil, &providerHTTPError{"/models", res.StatusCode}
		}
		e = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&list)
		res.Body.Close()
		if e != nil {
			return nil, e
		}
		if list.Data == nil {
			return nil, errors.New("服务未返回有效的模型列表，请检查模型列表地址和认证设置")
		}
		for _, m := range list.Data {
			if validModelName(m.ID) && !seen[m.ID] {
				ids = append(ids, m.ID)
				seen[m.ID] = true
			}
		}
		if !list.More || p.Kind != "Anthropic" {
			break
		}
		if list.Last == "" || u.Query().Get("after_id") == list.Last {
			return nil, errors.New("无效的模型分页")
		}
		q := u.Query()
		q.Set("after_id", list.Last)
		u.RawQuery = q.Encode()
	}
	slices.Sort(ids)
	return ids, nil
}
func validModelName(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && reviewable(s, 256, false)
}
func (a *workspace) changeProvider(id string, fn func(*aiProvider)) bool {
	s := a.cfg
	i := slices.IndexFunc(s.Providers, func(p aiProvider) bool { return p.ID == id })
	if i < 0 {
		return false
	}
	s.Providers = slices.Clone(s.Providers)
	fn(&s.Providers[i])
	return a.savePreferences(s)
}
func (a *workspace) modelCatalog(id string) {
	i := slices.IndexFunc(a.cfg.Providers, func(p aiProvider) bool { return p.ID == id })
	if i < 0 {
		return
	}
	if a.modelCancel != nil {
		a.modelCancel()
	}
	catalog, stop := context.WithCancel(a.ctx)
	a.modelCancel = stop
	p := a.cfg.Providers[i]
	p.proxyURL = a.cfg.ProxyURL
	search := ui.TextInput("").Placeholder(a.tr("搜索模型")).Label(a.tr("搜索模型")).Height(38).Grow(1)
	sortBy := ui.Select(a.trOptions([]string{"名称", "默认优先"}), 1).Label(a.tr("排序")).Size(144, 38)
	only := ui.Switch(a.tr("只显示已启用"), false)
	view := ui.Column().Gap(8).FillWidth()
	models := p.names()
	offset := 0
	const count = 12
	var render func()
	save := func(f func(*aiProvider)) bool {
		if !a.changeProvider(id, f) {
			return false
		}
		p = a.cfg.Providers[slices.IndexFunc(a.cfg.Providers, func(x aiProvider) bool { return x.ID == id })]
		p.proxyURL = a.cfg.ProxyURL
		models = p.names()
		render()
		return true
	}

	type testResult struct {
		text    string
		color   ui.Color
		running bool
	}
	results := make(map[string]*testResult)
	visibleButtons := make(map[string]*ui.Element)
	visibleResults := make(map[string]*ui.Element)
	refreshResult := func(name string, result *testResult) {
		if b := visibleButtons[name]; b != nil {
			b.Busy(result.running).Disabled(result.running)
		}
		if line := visibleResults[name]; line != nil {
			line.SetText(result.text).TextColor(result.color).Hidden(result.running)
		}
	}
	theme := a.cfg.colorTheme()
	green := ui.RGB(21, 128, 61)
	if darkColor(theme.Background) {
		green = ui.RGB(74, 222, 128)
	}
	probe := func(ctx context.Context, name string, next func()) {
		provider := p
		result := &testResult{running: true}
		results[name] = result
		refreshResult(name, result)
		go func() {
			elapsed, err := testProviderModel(ctx, provider, name)
			logAIFailure("test", provider, elapsed, err)
			a.post(func() {
				if catalog.Err() != nil {
					return
				}
				if results[name] == result {
					result.running = false
					switch {
					case ctx.Err() != nil:
						result.text, result.color = a.tr("已取消"), theme.Muted
					case err != nil:
						result.text, result.color = a.trf("测试失败：%s", a.tr(aiFailureMessage(err))), theme.Danger
					default:
						result.text, result.color = fmt.Sprintf("%dms", elapsed.Milliseconds()), green
					}
					refreshResult(name, result)
				}
				if next != nil {
					next()
				}
			})
		}()
	}
	var cancelBatch context.CancelFunc
	batch := iconButton("connection-test", a.tr("测试全部模型"), nil)
	render = func() {
		list := slices.Clone(models)
		query := strings.ToLower(strings.TrimSpace(search.Text()))
		list = slices.DeleteFunc(list, func(n string) bool {
			return !strings.Contains(strings.ToLower(n), query) || only.Checked() && slices.Contains(p.HiddenModels, n)
		})
		slices.Sort(list)
		defaultName := p.defaultModel()
		if sortBy.Selected() == 1 {
			if j := slices.Index(list, defaultName); j >= 0 {
				copy(list[1:j+1], list[:j])
				list[0] = defaultName
			}
		}
		offset = min(offset, max(0, (len(list)-1)/count*count))
		clear(visibleResults)
		clear(visibleButtons)
		batch.Disabled(len(models) == 0 || cancelBatch != nil)
		var rows []*ui.Element
		for _, name := range list[offset:min(len(list), offset+count)] {
			title := ui.WrappedText(name).Bold()
			if name == defaultName {
				title = ui.Row(ui.Badge(a.tr("默认")), title).AlignItems(ui.Center).Gap(8).FillWidth()
			}
			line := ui.WrappedText("").Hidden(true)
			visibleResults[name] = line

			info := ui.Column(title, line).Gap(4).Grow(1)
			active := !slices.Contains(p.HiddenModels, name)
			enabled := ui.Switch("", active).Label(a.tr("启用模型"))
			enabled.OnToggle(func(on bool) {
				if !save(func(v *aiProvider) {
					v.HiddenModels = slices.Clone(v.HiddenModels)
					if on {
						v.HiddenModels = slices.DeleteFunc(v.HiddenModels, func(n string) bool { return n == name })
					} else {
						v.HiddenModels = append(v.HiddenModels, name)
					}
				}) {
					enabled.SetChecked(active)
				}
			})
			var more *ui.Element
			more = iconButton("more", a.tr("更多"), func() {
				r := more.Bounds()
				result := results[name]
				a.doc.ContextMenu(more, r.X, r.Y+r.H,
					ui.MenuItem{Label: a.tr("测试模型"), Disabled: cancelBatch != nil || result != nil && result.running, Action: func() { probe(catalog, name, nil) }},
					ui.MenuItem{Label: a.tr("推理强度"), Disabled: !p.supportsEffort(), Action: func() { a.modelEffortDialog(p, name, save) }},
					ui.MenuItem{Label: a.tr("设置默认"), Disabled: name == defaultName && active, Action: func() {
						save(func(v *aiProvider) {
							v.Models = v.names()
							v.Model = name
							v.HiddenModels = slices.DeleteFunc(slices.Clone(v.HiddenModels), func(n string) bool { return n == name })
						})
					}},
					ui.MenuItem{Label: a.tr("删除"), Action: func() {
						a.showDialog(a.deleteDialog(a.trf("模型「%s」", name), nil, a.deleteButton(func() {
							if save(func(v *aiProvider) { v.removeModel(name) }) {
								delete(results, name)
								a.doc.CloseDialog()
							}
						})), nil)
					}},
				)
			})
			visibleButtons[name] = more
			if result := results[name]; result != nil {
				refreshResult(name, result)
			}
			rows = append(rows, ui.Row(info, enabled, more).AlignItems(ui.Center).Padding(8, 16).Gap(10).FillWidth())
		}
		if len(rows) == 0 {
			empty := "未找到匹配项"
			if len(models) == 0 {
				empty = "暂无记录"
			}
			view.Children(settingsCard(ui.Box(ui.Text(a.tr(empty)).Muted()).Height(68).Center().FillWidth()))
			return
		}
		view.Children(settingsCard(rows...), listPagination(1+offset/count, (len(list)+count-1)/count, len(list), func(page int) {
			offset = (page - 1) * count
			render()
		}))
	}
	search.OnChange(func(string) { offset = 0; render() })
	only.OnToggle(func(bool) { offset = 0; render() })
	sortBy.OnSelect(func(int) { offset = 0; render() })
	status := ui.WrappedText("").Grow(1).Hidden(true)
	fetch := iconButton("cloud-download", a.tr("获取模型"), nil)
	fetch.OnClick(func() {
		fetch.Busy(true).Disabled(true)
		status.Hidden(true)
		v := p
		go func() {
			started := time.Now()
			key, e := providerKey(v)
			var found []string
			if e == nil {
				found, e = fetchModelList(catalog, v, key)
			}
			logAIFailure("models", v, time.Since(started), e)
			a.post(func() {
				fetch.Busy(false).Disabled(false)
				if catalog.Err() != nil || a.isLocked() || a.page != "ai-models" {
					return
				}
				if e != nil {
					status.SetText(a.tr(aiFailureMessage(e))).TextColor(theme.Danger).Hidden(false)
					return
				}
				if save(func(p *aiProvider) {
					l := p.names()
					for _, n := range found {
						if !slices.Contains(l, n) {
							l = append(l, n)
						}
					}
					p.Models = l
				}) {
					status.SetText(a.trf("%d项", len(found))).TextColor(theme.Muted).Hidden(false)
				} else {
					status.Hidden(true)
				}
			})
		}()
	})
	cancelTests := iconButton("stop", a.tr("停止测试"), func() {
		if cancelBatch != nil {
			cancelBatch()
		}
	}).Hidden(true)
	batch.OnClick(func() {
		if cancelBatch != nil {
			cancelBatch()
			return
		}
		ctx, cancel := context.WithCancel(catalog)
		cancelBatch = cancel
		cancelTests.Hidden(false)
		batch.Busy(true).Disabled(true)
		queue := slices.Clone(models)
		var next func()
		next = func() {
			for len(queue) > 0 && ctx.Err() == nil {
				name := queue[0]
				queue = queue[1:]
				if result := results[name]; (result != nil && result.running) || !slices.Contains(models, name) {
					continue
				}
				probe(ctx, name, next)
				return
			}
			cancel()
			cancelBatch = nil
			cancelTests.Hidden(true)
			batch.Busy(false)
			batch.Disabled(len(models) == 0)
		}
		next()
	})
	add := iconButton("plus", a.tr("添加模型"), func() {
		entry := ui.TextInput("").FloatingLabel(a.tr("模型ID")).FillWidth()
		msg := ui.WrappedText("").TextColor(theme.Danger).Hidden(true)
		create := func() {
			name := strings.TrimSpace(entry.Text())
			switch {
			case !validModelName(name):
				msg.SetText(a.tr("请输入有效的模型ID")).Hidden(false)
			case slices.Contains(models, name):
				msg.SetText(a.tr("模型已存在")).Hidden(false)
			default:
				if save(func(v *aiProvider) {
					v.Models = append(v.names(), name)
					v.Model = v.defaultModel()
				}) {
					a.doc.CloseDialog()
				}
			}
		}
		entry.OnSubmit(create)
		a.showDialog(ui.Dialog(a.tr("添加模型"), ui.Column(entry, msg).Gap(8).FillWidth(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), create)).Width(420), nil)
	})
	render()
	tools := ui.Row().Gap(8).AlignItems(ui.Center).FillWidth()
	if p.cli() {
		tools.Children(a.cliAccess(p).Grow(1))
		if p.Kind == antigravityCLI {
			tools.Append(fetch)
		}
		tools.Append(add)
		if p.Kind == antigravityCLI {
			tools = ui.Column(tools, status.Grow(0).FillWidth()).FillWidth()
		}
	} else {
		tools.Children(fetch, batch, cancelTests, add, status)
	}
	filters := ui.Row(search, sortBy, only).AlignItems(ui.Center).Gap(10).FillWidth()
	a.settingsContent("ai-models", p.Name, a.settingsBackIcon(), tools, filters, view)
	a.preferences.resume = func() { a.modelCatalog(id) }
}

func testProviderModel(ctx context.Context, p aiProvider, name string) (time.Duration, error) {
	key, err := providerKey(p)
	if err != nil {
		return 0, err
	}
	p.Model = name
	request, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	start := time.Now()
	_, err = requestAnswer(request, p, key, []chatTurn{{Role: "user", Content: "Reply OK"}})
	return time.Since(start), err
}

func (p aiProvider) supportsEffort() bool { return !p.cli() || p.Kind == antigravityCLI }

func (a *workspace) effortOptions(p aiProvider, current string, compact bool) ([]string, []string, int) {
	labels, levels, index := p.ReasoningChoices(current, compact)
	return a.trOptions(labels), levels, index
}
func (p aiProvider) ReasoningChoices(current string, compact bool) ([]string, []string, int) {
	levels := []string{"", "minimal", "low", "medium", "high", "xhigh", "max"}
	labels := []string{"服务默认", "极低", "低", "中", "高", "极高", "最高"}
	if compact {
		labels[0] = "默认"
	}
	if p.Kind == "Anthropic" || p.Kind == antigravityCLI {
		levels = slices.Delete(levels, 1, 2)
		labels = slices.Delete(labels, 1, 2)
	}
	return labels, levels, max(0, slices.Index(levels, current))
}

func (a *workspace) modelEffortDialog(p aiProvider, name string, save func(func(*aiProvider)) bool) {
	labels, levels, index := a.effortOptions(p, p.Efforts[name], false)
	choice := ui.Select(labels, index).Label(a.tr("推理强度"))
	choice.FloatingLabel(a.tr("推理强度")).FillWidth()
	apply := func() {
		if save(func(v *aiProvider) {
			v.Efforts = cloneEfforts(v.Efforts)
			if level := levels[choice.Selected()]; level != "" {
				v.Efforts[name] = level
			} else {
				delete(v.Efforts, name)
			}
		}) {
			a.doc.CloseDialog()
		}
	}
	a.showDialog(ui.Dialog(a.tr("推理强度"), ui.Column(ui.WrappedText(name).Bold(), choice).Gap(10).FillWidth(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), apply)).Width(420), nil)
}

func providerKey(p aiProvider) (string, error) {
	if p.KeyRef == "" {
		return "", nil
	}
	return credentials.Get(p.KeyRef)
}
func cloneEfforts(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}
func (a *workspace) aiBehavior() *ui.Element {
	cfg := a.cfg.AI
	const controlWidth = 212
	choices := func(icon, title string, options []int, val int, update func(*aiPrefs, int)) *ui.Element {
		names := make([]string, len(options))
		for i, x := range options {
			names[i] = strconv.Itoa(x)
		}
		picker := ui.Select(names, max(0, slices.Index(options, val))).Label(a.tr(title)).Width(controlWidth)
		picker.OnSelect(func(i int) { s := a.cfg; update(&s.AI, options[i]); a.savePreferences(s) })
		return settingsRow(icon, a.tr(title), picker)
	}
	toggle := func(icon, title string, on bool, update func(*aiPrefs, bool)) *ui.Element {
		sw := ui.Switch("", on).Label(a.tr(title))
		sw.OnToggle(func(b bool) {
			s := a.cfg
			update(&s.AI, b)
			if !a.savePreferences(s) {
				sw.SetChecked(!b)
			}
		})
		return settingsRow(icon, a.tr(title), sw)
	}
	clearHistory := func() {
		a.showDialog(a.deleteDialog(a.tr("本机保存的所有对话"), nil, a.deleteButton(func() {
			if e := editChats(func([]savedChat) ([]savedChat, error) { return nil, nil }); e != nil {
				a.noticeError(e.Error())
				return
			}
			a.aiChat = nil
			a.otherChat = modelChatState{}
			a.zCode = zCodeSession{}
			a.aiRetry = nil
			a.chatID = ""
			a.doc.CloseDialog()
			if a.aiPaneOpen && a.aiPanePage == "chat" {
				a.showChat()
			} else if a.aiPaneContext != nil {
				a.aiPaneContext()
			}
		})), nil)
	}
	permission := ui.Select(a.trOptions(permissionNames), cfg.permission()).Label(a.tr("权限")).Width(controlWidth)
	permission.OnSelect(func(i int) {
		s := a.cfg
		s.AI.Permission = i
		if !a.savePreferences(s) {
			permission.SetSelected(a.cfg.AI.permission())
		}
	})
	steps := ui.TextInput(strconv.Itoa(cfg.stepLimit())).Label(a.tr("工具调用上限")).Width(controlWidth)
	stepError := ui.Text(a.tr("请输入0到1000的整数")).TextColor(a.cfg.colorTheme().Danger).Hidden(true)
	steps.OnChange(func(text string) {
		n, err := strconv.Atoi(strings.TrimSpace(text))
		valid := err == nil && n >= 0 && n <= maxToolCalls
		stepError.Hidden(valid)
		if valid && n != a.cfg.AI.stepLimit() {
			s := a.cfg
			s.AI.MaxSteps = new(n)
			if !a.savePreferences(s) {
				steps.SetText(strconv.Itoa(a.cfg.AI.stepLimit()))
			}
		}
	}).OnSubmit(func() {
		steps.SetText(strconv.Itoa(a.cfg.AI.stepLimit()))
		stepError.Hidden(true)
	})
	detail := func(icon, title, hint string, control *ui.Element) *ui.Element {
		return ui.Row(glyph(icon), ui.Column(ui.Text(a.tr(title)), ui.WrappedText(a.tr(hint)).Muted()).Gap(3).Grow(1), control).Gap(10).Padding(10, 18).FillWidth()
	}
	return settingsSection(a.tr("行为"), settingsCard(
		settingsRow("shield-check", a.tr("权限"), permission),
		detail("check-list", "工具调用上限", "每次回答可调用工具的次数（0–1000），0表示不限制。", ui.Column(steps, stepError).Width(controlWidth).Gap(3)),
		choices("context-lines", "终端上下文行数", []int{20, 40, 80, 160, 320}, cfg.lines(), func(p *aiPrefs, n int) { p.ContextLines = n }),
		choices("paperclip", "附件大小上限（MiB）", []int{1, 2, 4, 8, 10}, cfg.attachmentLimit(), func(p *aiPrefs, n int) { p.AttachmentMiB = n }),
		toggle("eye-off", "隐藏敏感信息", !cfg.ShowSecrets, func(p *aiPrefs, b bool) { p.ShowSecrets = !b }),
		toggle("save", "保存对话", cfg.savesChats(), func(p *aiPrefs, b bool) { p.KeepHistory = &b }),
		settingsRow("chat", a.tr("对话历史"),
			iconButton("history", a.tr("对话历史"), a.savedChats).Tooltip(""),
			iconButton("trash", a.tr("清空对话记录"), clearHistory))))
}

func (a *workspace) chatModelButton(providers []aiProvider, providerIndex int, names []string, modelIndex int) *ui.Element {
	p := providers[providerIndex]
	modelName := names[modelIndex]
	current := p.Efforts[modelName]
	if a.aiEffort != nil {
		current = *a.aiEffort
	}
	labels, levels, index := a.effortOptions(p, current, true)
	strength := ui.Text(labels[index]).FontSize(13).Muted().Hidden(!p.supportsEffort())
	model := ui.Text(modelName).FontSize(13).Muted().Grow(1).Clip()
	button := ui.Row(model, strength, sizedGlyph("down", 12)).Height(32).Gap(5).Padding(0, 6).Radius(12).Clip().Label(a.tr("选择模型")).Tooltip(p.Name + " · " + modelName)
	height := float32(124)
	if p.supportsEffort() {
		height += 54
	}
	return a.bindChatPicker(button, height, func() *ui.Element {
		var providerNames []string
		for _, provider := range providers {
			providerNames = append(providerNames, provider.Name)
		}
		field := func(title string, options []string, selected int, choose func(int)) *ui.Element {
			return ui.Select(options, selected).Label(a.tr(title)).FloatingLabel(a.tr(title)).FillWidth().Height(42).OnSelect(choose)
		}
		list := ui.Column(
			field("服务商", providerNames, providerIndex, func(i int) {
				if i != providerIndex {
					a.aiProviderID = providers[i].ID
					a.aiModel = ""
					a.aiEffort = nil
					a.showChat()
				}
			}),
			field("模型", names, modelIndex, func(i int) {
				if i != modelIndex {
					a.aiModel = names[i]
					a.aiEffort = nil
					a.showChat()
				}
			}),
		).Gap(12).Padding(14).FillWidth()
		if p.supportsEffort() {
			list.Append(field("推理强度", labels, index, func(i int) {
				index = i
				a.aiEffort = new(levels[i])
				strength.SetText(labels[i])
				a.closeChatPopup()
			}))
		}
		return list
	})
}
