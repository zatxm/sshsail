package mobile

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

type aiConfig struct{ URL, Model, Key string }

func (s *state) migrateAI() {
	if s.AI.URL == "" {
		return
	}
	p := app.AIProvider{ID: rand.Text(), Name: "OpenAI", Kind: "OpenAI", Endpoint: s.AI.URL, Model: s.AI.Model}
	storeProvider(s.Items, p, s.AI.Key)
	s.AI = aiConfig{}
}
func storeProvider(r backup.Records, p app.AIProvider, key string) {
	p.KeyRef, p.CLIPath = "", ""
	put(r, "provider/"+p.ID, p)
	if key == "" {
		delete(r, "api-key/"+p.ID)
	} else {
		put(r, "api-key/"+p.ID, app.AIKey{Endpoint: p.Endpoint, Kind: p.Kind, Value: key})
	}
}
func (s state) apiKey(p app.AIProvider) string {
	k := get[app.AIKey](s.Items, "api-key/"+p.ID)
	if k.Endpoint == p.Endpoint && k.Kind == p.Kind {
		return k.Value
	}
	return ""
}
func (s state) providers() []app.AIProvider {
	var out []app.AIProvider
	for _, id := range keys(s.Items, "provider") {
		p := get[app.AIProvider](s.Items, "provider/"+id)
		if p.ID == id && p.WebProvider() {
			out = append(out, p)
		}
	}
	return out
}
func (s state) preferences() app.AIPreferences {
	return get[app.AIPreferences](s.Items, "ai/preferences")
}

var permissions = []string{"询问", "自动审核", "完全允许"}
var permissionNotes = []string{"每次读取或操作前都询问。", "基础查询自动执行，其他操作先询问。", "所有可用操作直接执行，包括修改和删除主机。"}

func (a *phone) aiSettings() {
	a.migrateAI()
	prefs := a.preferences()
	labels := []string{"自动选择"}
	ids := []string{""}
	var links []*ui.Element
	for _, p := range a.providers() {
		label := p.Name
		if p.Disabled {
			label += " · 已停用"
		} else {
			labels = append(labels, p.Name)
			ids = append(ids, p.ID)
		}
		links = append(links, entry("ai", label, func() { a.providerForm(p) }))
	}
	links = append(links, entry("plus", "添加服务商", func() { a.providerForm(app.AIProvider{}) }))
	provider := ui.Select(labels, max(0, slices.Index(ids, prefs.DefaultProvider))).FloatingLabel("默认服务商").Height(46).FillWidth()
	permission := ui.Select(permissions, prefs.PermissionIndex()).FloatingLabel("权限").Height(46).FillWidth()
	desc := hint(permissionNotes[prefs.PermissionIndex()])
	permission.OnSelect(func(i int) { desc.SetText(permissionNotes[i]) })
	steps, lines, mib := prefs.Limits()
	limit, count := field("工具调用上限", strconv.Itoa(steps)), field("终端上下文行数", strconv.Itoa(lines))
	sizes := []int{1, 2, 5, 10}
	size := ui.Select([]string{"1 MiB", "2 MiB", "5 MiB", "10 MiB"}, max(0, slices.Index(sizes, mib))).FloatingLabel("附件大小上限").Height(46).FillWidth()
	history := ui.Switch("保存对话历史", prefs.SaveHistory())
	save := primary("保存", func() {
		n, e := strconv.Atoi(strings.TrimSpace(limit.Text()))
		if e != nil || n < 0 || n > 1000 {
			a.fail(errors.New("工具调用上限应为 0 至 1000"))
			return
		}
		m, e := strconv.Atoi(strings.TrimSpace(count.Text()))
		if e != nil || m < 1 || m > 500 {
			a.fail(errors.New("终端上下文行数应为 1 至 500"))
			return
		}
		keep := history.Checked()
		prefs.MaxSteps, prefs.ContextLines, prefs.AttachmentMiB = &n, m, sizes[size.Selected()]
		prefs.DefaultProvider, prefs.Permission, prefs.KeepHistory = ids[provider.Selected()], permission.Selected(), &keep
		a.change(func(r backup.Records) error { put(r, "ai/preferences", prefs); return nil }, func() { a.modelID = ""; a.settings() })
	})
	a.show("AI", a.settings, scroll(title("服务商"), section(links...), title("行为"), tile(provider, col(permission, desc).Gap(6), col(limit, hint("每次回答可调用的工具次数，0 表示不限。")).Gap(6), count, size, history).Gap(17), save))
}

func (a *phone) providerForm(original app.AIProvider) {
	choices := app.ProviderChoices()
	var presets []string
	for _, v := range choices {
		presets = append(presets, v.Name)
	}
	p := original
	idx := slices.Index(presets, p.Preset)
	if p.ID == "" {
		idx = 1
		p = choices[idx]
		p.ID = rand.Text()
	} else if idx < 0 {
		idx = len(presets) - 1
	}
	preset := ui.Select(presets, idx).Height(46).FillWidth().FloatingLabel("服务商")
	name, addr := field("名称", p.Name), field("服务地址", p.Endpoint)
	key := field("API Key", a.apiKey(p)).Password(true)
	model := field("模型 ID", p.Model)
	kinds := []string{"OpenAI", "Anthropic"}
	kind := ui.Select(kinds, max(0, slices.Index(kinds, p.Kind))).Height(46).FillWidth().FloatingLabel("接口类型")
	formats := []string{"Chat Completions", "Responses"}
	format := ui.Select(formats, max(0, slices.Index(formats, p.Format))).Height(46).FillWidth().FloatingLabel("请求格式").Hidden(p.Kind == "Anthropic")
	proxy := ui.Switch("代理", p.UseProxy)
	enabled := ui.Switch("启用", !p.Disabled)
	list, effort := col(), col()
	var levels []string
	var reasoning *ui.Element
	renderEffort := func() {
		q := p
		q.Kind = kinds[kind.Selected()]
		labels, values, i := q.ReasoningChoices(p.Efforts[model.Text()], false)
		levels = values
		reasoning = ui.Select(labels, i).FloatingLabel("推理强度").Height(46).FillWidth()
		effort.Children(reasoning)
	}
	renderEffort()
	showModels := func(names []string) {
		list.Hidden(len(names) == 0)
		if len(names) == 0 {
			return
		}
		list.Children(ui.Select(append([]string{"选择模型"}, names...), slices.Index(names, model.Text())+1).Height(46).FillWidth().OnSelect(func(i int) {
			if i > 0 {
				model.SetText(names[i-1])
				renderEffort()
			}
		}))
	}
	showModels(p.Models)
	reset := func() {
		key.SetText("")
		model.SetText("")
		p.Models = nil
		p.HiddenModels = nil
		p.Efforts = nil
		p.ModelsURL = ""
		p.AuthHeader = ""
		showModels(nil)
		format.Hidden(kind.Selected() == 1)
		renderEffort()
	}
	addr.OnChange(func(string) {
		if addr.Text() != p.Endpoint {
			key.SetText("")
			p.ModelsURL = ""
		}
	})
	kind.OnSelect(func(int) { reset() })
	preset.OnSelect(func(i int) {
		v := choices[i]
		name.SetText(v.Name)
		addr.SetText(v.Endpoint)
		kind.SetSelected(slices.Index(kinds, v.Kind))
		format.SetSelected(0)
		reset()
	})
	read := func() (app.AIProvider, string) {
		q := p
		q.Preset = presets[preset.Selected()]
		q.Kind = kinds[kind.Selected()]
		q.Name, q.Endpoint, q.Model = strings.TrimSpace(name.Text()), strings.TrimSpace(addr.Text()), strings.TrimSpace(model.Text())
		q.Disabled, q.UseProxy = !enabled.Checked(), proxy.Checked()
		q.Format = ""
		if q.Kind == "OpenAI" {
			q.Format = formats[format.Selected()]
		}
		return q, strings.TrimSpace(key.Text())
	}
	refresh := button("获取模型", nil)
	refresh.OnClick(func() {
		q, secret := read()
		route := a.Proxy
		task(a, "正在获取模型…", refresh, func(ctx context.Context) ([]string, error) { return q.MobileModels(ctx, secret, route) }, func(names []string) {
			if now, k := read(); now.Endpoint != q.Endpoint || now.Kind != q.Kind || k != secret {
				return
			}
			p.Models = names
			showModels(names)
		})
	})
	save := primary("保存", func() {
		if a.busy {
			return
		}
		q, secret := read()
		if e := q.ValidateMobile(a.Proxy, false); e != nil {
			a.fail(e)
			return
		}
		q.Efforts = maps.Clone(q.Efforts)
		if q.Efforts == nil {
			q.Efforts = map[string]string{}
		}
		if v := levels[reasoning.Selected()]; v != "" {
			q.Efforts[q.Model] = v
		} else {
			delete(q.Efforts, q.Model)
		}
		q.HiddenModels = slices.DeleteFunc(q.HiddenModels, func(v string) bool { return v == q.Model })
		a.change(func(r backup.Records) error { storeProvider(r, q, secret); return nil }, a.aiSettings)
	})
	controls := []*ui.Element{tile(preset, name, kind, format, addr, key, row(model.Grow(1), ui.Box(refresh).Padding(10, 0, 0, 0)), list, effort, row(enabled, ui.Box().Grow(1), proxy)).Gap(17), save}
	if original.ID != "" {
		controls = append(controls, button("删除服务商", func() {
			a.confirm("删除服务商", original.Name, "删除", func() {
				a.change(func(r backup.Records) error { delete(r, "provider/"+p.ID); delete(r, "api-key/"+p.ID); return nil }, a.aiSettings)
			})
		}).TextColor(red))
	}
	a.show("AI 服务商", a.aiSettings, scroll(controls...))
}
