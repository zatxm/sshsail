package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type backupScope struct {
	Omit                                          []string `json:",omitempty"`
	PrivateKeys, Credentials, Trust, ProviderKeys bool     `json:",omitempty"`
}

var backupSections = []struct{ id, title, icon string }{
	{"hosts", "主机及分组", "hosts"}, {"commands", "快捷命令及分组", "snippets"}, {"notes", "笔记及文件夹", "notes"}, {"preferences", "应用偏好设置", "settings"}, {"bookmarks", "SFTP书签", "star"}, {"ai", "AI服务商及模型", "ai"}, {"api-keys", "AI服务密钥", "keychain"}, {"trust", "SSH主机信任记录", "certificate"}, {"credentials", "登录凭据", "lock"}, {"keys", "托管SSH私钥", "copy-private"},
}

func (s backupScope) enabled(id string) bool {
	switch id {
	case "api-keys":
		return s.ProviderKeys
	case "keys":
		return s.PrivateKeys
	case "credentials":
		return s.Credentials
	case "trust":
		return s.Trust
	}
	return !slices.Contains(s.Omit, id)
}
func (s *backupScope) set(id string, on bool) {
	switch id {
	case "api-keys":
		s.ProviderKeys = on
	case "keys":
		s.PrivateKeys = on
	case "credentials":
		s.Credentials = on
	case "trust":
		s.Trust = on
	default:
		s.Omit = slices.DeleteFunc(slices.Clone(s.Omit), func(v string) bool { return v == id })
		if !on {
			s.Omit = append(s.Omit, id)
		}
	}
}
func backupCategory(key string) string {
	k, _, _ := strings.Cut(key, "/")
	switch k {
	case "host", "host-group":
		return "hosts"
	case "command", "command-group":
		return "commands"
	case "note", "folder":
		return "notes"
	case "device":
		return "preferences"
	case "api-key":
		return "api-keys"
	case "provider", "ai":
		return "ai"
	case "bookmark":
		return "bookmarks"
	case "trust":
		return "trust"
	case "identity", "key-link":
		return "keys"
	case "credential", "login":
		return "credentials"
	}
	return ""
}
func (s backupScope) part(r portableRecords, on bool) portableRecords {
	out := portableRecords{}
	for k, v := range r {
		if cat := backupCategory(k); cat != "" && s.enabled(cat) == on {
			out[k] = v
		}
	}
	return out
}

// Keep unchecked categories on their own device, including records from newer clients.
func (s backupScope) overlay(original, selected portableRecords) portableRecords {
	out := portableRecords{}
	for k, v := range original {
		if cat := backupCategory(k); cat == "" || !s.enabled(cat) {
			out[k] = v
		}
	}
	for k, v := range selected {
		if cat := backupCategory(k); cat != "" && s.enabled(cat) {
			out[k] = v
		}
	}
	return out
}
func portableProvider(p aiProvider) aiProvider { p.KeyRef = ""; p.Proxy = ""; p.CLIPath = ""; return p }
func restoreProvider(raw json.RawMessage, id string, previous []aiProvider) (aiProvider, error) {
	var p aiProvider
	if e := json.Unmarshal(raw, &p); e != nil || p.ID != id || !safeID(id) || p.Name == "" || (p.Kind != "OpenAI" && p.Kind != "Anthropic" && !p.cli()) {
		return p, errors.New("无效的服务商配置")
	}
	p = portableProvider(p)
	if _, e := endpointURL(p.Endpoint); e != nil && !p.cli() {
		return p, e
	}
	if p.ModelsURL != "" {
		if _, e := endpointURL(p.ModelsURL); e != nil {
			return p, e
		}
	}
	for _, m := range p.names() {
		if !validModelName(m) {
			return p, errors.New("请输入有效的模型ID")
		}
	}
	for _, v := range previous {
		if v.ID == id && v.Endpoint == p.Endpoint && v.Kind == p.Kind {
			p.KeyRef = v.KeyRef
			p.Proxy = v.Proxy
			p.CLIPath = v.CLIPath
			break
		}
	}
	return p, nil
}

const backupScopeRecord = "scope/categories"

func (s backupScope) describe(r portableRecords) portableRecords {
	var ids []string
	for _, cat := range backupSections {
		if s.enabled(cat.id) {
			ids = append(ids, cat.id)
		}
	}
	r[backupScopeRecord], _ = json.Marshal(ids)
	return r
}
func restoreSelection(wanted backupScope, archive, local portableRecords) (portableRecords, backupScope, int, error) {
	var present []string
	if b, ok := archive[backupScopeRecord]; ok {
		if e := json.Unmarshal(b, &present); e != nil {
			return nil, wanted, 0, e
		}
	} else {
		// Version 0.1.32 exported these categories even when they were empty.
		present = []string{"hosts", "commands", "notes"}
		for k := range archive {
			if c := backupCategory(k); c != "" && !slices.Contains(present, c) {
				present = append(present, c)
			}
		}
	}
	for _, c := range backupSections {
		if !slices.Contains(present, c.id) {
			wanted.set(c.id, false)
		}
	}
	selected := wanted.part(archive, true)
	r := wanted.overlay(local, selected)
	_, _, e := restorePortable(r, Settings{}, noteLibrary{})
	return r, wanted, len(selected), e
}
