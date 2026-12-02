package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26/ui"
)

type providerImport struct {
	p   aiProvider
	key string
}

func switchCandidate(app, name string, raw []byte) (providerImport, bool) {
	var v struct {
		Env, Auth map[string]string
		Config    string
		Options   struct{ BaseURL, APIKey string }
		Models    map[string]json.RawMessage
		Npm       string
	}
	if json.Unmarshal(raw, &v) != nil {
		return providerImport{}, false
	}
	p := aiProvider{Name: name, Kind: "OpenAI"}
	key := ""
	switch app {
	case "claude":
		p.Kind = "Anthropic"
		p.Endpoint = v.Env["ANTHROPIC_BASE_URL"]
		key = v.Env["ANTHROPIC_API_KEY"]
		if key == "" {
			key = v.Env["ANTHROPIC_AUTH_TOKEN"]
			p.AuthHeader = "Bearer"
		}
		p.Model = v.Env["ANTHROPIC_MODEL"]
		if p.Endpoint == "" {
			p.Endpoint = "https://api.anthropic.com/v1"
		}
	case "codex":
		key = v.Auth["OPENAI_API_KEY"]
		if strings.EqualFold(v.Auth["auth_mode"], "chatgpt") {
			return providerImport{}, false
		}
		// Resolve the selected provider table only, so its key cannot move to a different endpoint.
		fields := map[string]map[string]string{"": {}}
		section := ""
		for line := range strings.SplitSeq(v.Config, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				section = strings.Trim(line, "[] ")
				if fields[section] == nil {
					fields[section] = map[string]string{}
				}
				continue
			}
			k, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			value = strings.TrimSpace(value)
			val, e := strconv.Unquote(value)
			if e != nil && len(value) > 1 && value[0] == '\'' && value[len(value)-1] == '\'' {
				val = value[1 : len(value)-1]
			}
			fields[section][strings.TrimSpace(k)] = val
		}
		root := fields[""]
		p.Model = root["model"]
		id := root["model_provider"]
		cfg := root
		if id != "" {
			cfg = fields["model_providers."+id]
			if cfg == nil {
				cfg = fields["model_providers."+strconv.Quote(id)]
			}
		}
		p.Endpoint = cfg["base_url"]
		if p.Endpoint == "" {
			if id != "" && id != "openai" {
				return providerImport{}, false
			}
			p.Endpoint = "https://api.openai.com/v1"
		}
		if cfg["wire_api"] != "chat" {
			p.Format = "Responses"
		}
	case "opencode":
		p.Endpoint = v.Options.BaseURL
		key = v.Options.APIKey
		p.Models = slices.Sorted(maps.Keys(v.Models))
		if strings.Contains(v.Npm, "anthropic") {
			p.Kind = "Anthropic"
		}
	case "gemini":
		p.Endpoint = "https://generativelanguage.googleapis.com/v1beta/openai"
		key = v.Env["GEMINI_API_KEY"]
		p.Model = v.Env["GEMINI_MODEL"]
	default:
		return providerImport{}, false
	}
	if strings.Contains(key, "${") || strings.HasPrefix(key, "{env:") || strings.HasPrefix(key, "{file:") {
		key = ""
	}
	_, e := endpointURL(p.Endpoint)
	return providerImport{p, key}, e == nil
}
func importCandidates(file string) ([]providerImport, error) {
	f, e := os.Open(file)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > 128<<20 {
		return nil, errors.New("配置文件过大")
	}
	var header [16]byte
	_, _ = f.ReadAt(header[:], 0)
	if string(header[:]) == "SQLite format 3\x00" {
		return readSwitchDatabase(file)
	}
	data, e := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if e != nil || len(data) > 8<<20 {
		return nil, errors.New("配置文件过大")
	}
	var direct aiProvider
	if json.Unmarshal(data, &direct) == nil && direct.Name != "" && (direct.Kind == "Anthropic" || direct.Kind == "OpenAI") {
		direct = portableProvider(direct)
		direct.ID = rand.Text()
		raw, _ := json.Marshal(direct)
		p, e := restoreProvider(raw, direct.ID, nil)
		if e != nil {
			return nil, e
		}
		return []providerImport{{p: p}}, nil
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(data, &root) != nil {
		return nil, errors.New("无效的服务商配置")
	}
	var list []providerImport
	if b := bytes.TrimSpace(root["providers"]); len(b) > 0 && b[0] == '[' {
		var providers []struct {
			ID, Name, Key, Chat, Anthropic, Responses, AuthHeader string
			Models                                                []json.RawMessage
			Off                                                   json.RawMessage
		}
		if json.Unmarshal(b, &providers) != nil || len(providers) > 512 {
			return nil, errors.New("无效的服务商配置")
		}
		gateway := aiProvider{Name: "Magpie", Kind: "Anthropic", Endpoint: "http://127.0.0.1:3425"}
		for _, v := range providers {
			p := aiProvider{Name: v.Name, AuthHeader: v.AuthHeader}
			if p.Name == "" {
				p.Name = v.ID
			}
			for _, m := range v.Models {
				var n string
				if json.Unmarshal(m, &n) != nil {
					var x struct{ ID, Name string }
					_ = json.Unmarshal(m, &x)
					n = x.ID
					if n == "" {
						n = x.Name
					}
				}
				if validModelName(n) {
					p.Models = append(p.Models, n)
					if v.ID != "" && string(v.Off) != "true" {
						gateway.Models = append(gateway.Models, v.ID+"/"+n)
					}
				}
			}
			for _, route := range []struct{ kind, url, format string }{{"OpenAI", v.Chat, "Chat Completions"}, {"Anthropic", v.Anthropic, ""}, {"OpenAI", v.Responses, "Responses"}} {
				if _, e := endpointURL(route.url); e == nil {
					p.Kind, p.Endpoint, p.Format = route.kind, route.url, route.format
					list = append(list, providerImport{p, v.Key})
					break
				}
			}
		}
		if len(gateway.Models) > 0 {
			list = append(list, providerImport{gateway, "magpie"})
		}
	} else {
		if a := root["apps"]; a != nil {
			if json.Unmarshal(a, &root) != nil {
				return nil, errors.New("无效的服务商配置")
			}
		}
		for _, app := range []string{"claude", "codex", "opencode", "gemini"} {
			var manager struct {
				Providers map[string]struct {
					Name           string
					SettingsConfig json.RawMessage
				}
			}
			block := root[app]
			if app == "claude" && block == nil && root["providers"] != nil {
				block = data
			}
			if json.Unmarshal(block, &manager) != nil {
				continue
			}
			for _, id := range slices.Sorted(maps.Keys(manager.Providers)) {
				v := manager.Providers[id]
				if v.Name == "" {
					v.Name = id
				}
				if candidate, ok := switchCandidate(app, v.Name, v.SettingsConfig); ok {
					list = append(list, candidate)
				}
			}
		}
	}
	if len(list) == 0 || len(list) > 512 {
		return nil, errors.New("无可导入的服务商")
	}
	return list, nil
}
func (a *workspace) importProvider(button *ui.Element) {
	preview := func(file string) { a.previewProviders(file, button) }
	choose := func() { a.chooseFile(a.tr("导入服务商"), a.tr("打开"), "", preview) }
	home, _ := os.UserHomeDir()
	cfg, _ := os.UserConfigDir()
	rows := []*ui.Element{}
	for _, p := range []string{filepath.Join(cfg, "magpie", "providers.json"), filepath.Join(home, ".config", "magpie", "providers.json"), filepath.Join(home, ".cc-switch", "cc-switch.db"), filepath.Join(home, ".cc-switch", "config.json")} {
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() {
			rows = append(rows, ui.Button(p, func() { a.doc.CloseDialog(); preview(p) }))
		}
	}
	rows = append(rows, ui.Button(a.tr("选择配置文件"), func() { a.doc.CloseDialog(); choose() }))
	a.showDialog(ui.Dialog(a.tr("导入服务商"), ui.Column(rows...).Gap(8), ui.Button(a.tr("取消"), a.doc.CloseDialog)).Width(530), nil)
}
func (a *workspace) previewProviders(file string, button *ui.Element) {
	button.Busy(true).Disabled(true)
	generation := a.aiGeneration
	go func() {
		list, e := importCandidates(file)
		a.post(func() {
			button.Busy(false).Disabled(false)
			if a.isLocked() || a.page != "ai-settings" || generation != a.aiGeneration {
				return
			}
			if e != nil {
				a.notice(a.tr(e.Error()))
				return
			}
			var rows []*ui.Element
			flags := make([]bool, len(list))
			for i, v := range list {
				flags[i] = true
				rows = append(rows, ui.Checkbox(v.p.Name+" · "+v.p.Endpoint, true).OnToggle(func(b bool) { flags[i] = b }))
			}
			submit := func() {
				cfg := a.cfg
				cfg.Providers = slices.Clone(cfg.Providers)
				var added, replaced []string
				undo := func() {
					for _, k := range added {
						_ = keyring.Delete(credentialsService, k)
					}
				}
				for i, v := range list {
					if !flags[i] {
						continue
					}
					p := v.p
					idx := slices.IndexFunc(cfg.Providers, func(old aiProvider) bool {
						return old.Name == p.Name && old.Kind == p.Kind && old.Endpoint == p.Endpoint
					})
					if idx >= 0 {
						old := cfg.Providers[idx]
						p.ID = old.ID
						p.KeyRef = old.KeyRef
						for _, m := range old.names() {
							if !slices.Contains(p.Models, m) {
								p.Models = append(p.Models, m)
							}
						}
					} else {
						p.ID = rand.Text()
					}
					if v.key != "" {
						ref := "ai-" + rand.Text()
						if e := keyring.Set(credentialsService, ref, v.key); e != nil {
							undo()
							a.notice(e.Error())
							return
						}
						if p.KeyRef != "" {
							replaced = append(replaced, p.KeyRef)
						}
						added = append(added, ref)
						p.KeyRef = ref
					}
					if p.Model == "" && len(p.Models) > 0 {
						p.Model = p.Models[0]
					}
					if idx < 0 {
						cfg.Providers = append(cfg.Providers, p)
					} else {
						cfg.Providers[idx] = p
					}
				}
				if !a.savePreferences(cfg) {
					undo()
					return
				}
				for _, k := range replaced {
					_ = keyring.Delete(credentialsService, k)
				}
				a.doc.CloseDialog()
				a.aiSettings()
			}
			a.showDialog(ui.Dialog(a.tr("导入服务商"), ui.ScrollView(ui.Column(rows...).Gap(8)).Fill(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("导入"), submit)).Width(590).Height(430), nil)
		})
	}()
}
