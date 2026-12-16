package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

type backupScope struct {
	Omit                                 []string `json:",omitempty"`
	PrivateKeys, Credentials, Trust, MCP bool     `json:",omitempty"`
	// Old settings opted into API keys separately. Reuse that consent for the combined AI category.
	AI bool `json:"ProviderKeys,omitempty"`
}

var backupSections = []struct{ id, title, icon string }{
	{"hosts", "主机", "hosts"}, {"commands", "指令集", "command-set"}, {"notes", "笔记", "notes"},
	{"preferences", "设置", "settings"}, {"ai", "AI", "ai"}, {"mcp", "MCP", "mcp"}, {"bookmarks", "SFTP书签", "star"},
	{"trust", "SSH主机信任记录", "certificate"}, {"credentials", "登录凭据", "lock"}, {"keys", "SSH私钥", "copy-private"},
}

func (s backupScope) enabled(id string) bool {
	if slices.Contains(s.Omit, id) {
		return false
	}
	switch id {
	case "ai", "api-keys":
		return s.AI
	case "mcp":
		return s.MCP
	case "keys":
		return s.PrivateKeys
	case "credentials":
		return s.Credentials
	case "trust":
		return s.Trust
	}
	return true
}
func (s *backupScope) set(id string, on bool) {
	switch id {
	case "mcp":
		s.MCP = on
		return
	case "keys":
		s.PrivateKeys = on
		return
	case "credentials":
		s.Credentials = on
		return
	case "trust":
		s.Trust = on
		return
	case "ai":
		s.AI = on
	}
	s.Omit = slices.DeleteFunc(slices.Clone(s.Omit), func(v string) bool { return v == id })
	if !on {
		s.Omit = append(s.Omit, id)
	}
}
func backupCategory(key string) string {
	k, _, _ := strings.Cut(key, "/")
	switch k {
	case "host", "host-group":
		return "hosts"
	case "command", "shell-script", "command-group":
		return "commands"
	case "note", "note-image", "note-file", "folder":
		return "notes"
	case "device":
		return "preferences"
	case "api-key":
		return "api-keys"
	case "provider", "ai":
		return "ai"
	case "mcp":
		return "mcp"
	case "bookmark":
		return "bookmarks"
	case "trust":
		if key == sshTrustBackupKey {
			return "trust"
		}
	case "identity", "key-link", "tunnel-key-link":
		return "keys"
	case "credential", "login", "tunnel-login":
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

// Copy hardware and startup settings from this device. A nil source strips
// those fields before comparing or uploading cloud records.
func copyBackupDeviceSettings(records, source portableRecords) error {
	const key = "device/preferences"
	if records[key] == nil {
		return nil
	}
	var fields, local map[string]json.RawMessage
	if json.Unmarshal(records[key], &fields) != nil || fields == nil {
		return errors.New("备份包含无效记录")
	}
	if source[key] != nil && json.Unmarshal(source[key], &local) != nil {
		return errors.New("备份包含无效记录")
	}
	for _, name := range []string{"StartupWindow", "WindowSizes", "WindowPreset", "Maximized", "GPU", "Display", "AutoCheckUpdates", "UpdateProxy"} {
		if value, ok := local[name]; ok {
			fields[name] = value
		} else {
			delete(fields, name)
		}
	}
	if source[key] != nil && maps.EqualFunc(fields, local, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
		records[key] = source[key]
		return nil
	}
	var err error
	records[key], err = json.Marshal(fields)
	return err
}

// Added fields at their defaults are equivalent to their absence in an older archive.
func sameBackupRecord(key string, a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if a == nil || b == nil || key != "device/preferences" && !strings.HasPrefix(key, "provider/") {
		return false
	}
	var left, right map[string]json.RawMessage
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil || left == nil || right == nil {
		return false
	}
	for _, fields := range []map[string]json.RawMessage{left, right} {
		if key == "device/preferences" {
			if string(fields["AutoCheckUpdates"]) == "false" {
				delete(fields, "AutoCheckUpdates")
			}
			if string(fields["UpdateProxy"]) == `""` {
				delete(fields, "UpdateProxy")
			}
		} else {
			for _, name := range []string{"Proxy", "CLIPath"} {
				if string(fields[name]) == `""` {
					delete(fields, name)
				}
			}
		}
	}
	return maps.EqualFunc(left, right, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
}

func portableProvider(p aiProvider) aiProvider { p.KeyRef = ""; p.Proxy = ""; p.CLIPath = ""; return p }

// Pointers distinguish an explicitly cleared value from a legacy archive without these fields.
type backupProvider struct {
	aiProvider
	Proxy   *string `json:",omitempty"`
	CLIPath *string `json:",omitempty"`
}

func restoreProvider(raw json.RawMessage, id string, previous []aiProvider) (aiProvider, error) {
	var stored backupProvider
	e := json.Unmarshal(raw, &stored)
	p := portableProvider(stored.aiProvider)
	if e != nil || p.ID != id || !safeID(id) || p.Name == "" || (p.Kind != "OpenAI" && p.Kind != "Anthropic" && !p.cli()) {
		return p, errors.New("无效的服务商配置")
	}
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
	if stored.Proxy != nil {
		p.Proxy = *stored.Proxy
		if p.Proxy != "" {
			if _, err := p.client(); err != nil {
				return p, err
			}
		}
	}
	if stored.CLIPath != nil {
		value := *stored.CLIPath
		// Backups can move between Windows and Unix without resolving a path on the source machine.
		slash := strings.ReplaceAll(value, `\`, "/")
		windowsDrive := len(slash) >= 3 && slash[1:3] == ":/" && (slash[0] >= 'A' && slash[0] <= 'Z' || slash[0] >= 'a' && slash[0] <= 'z')
		if value != "" && (strings.ContainsRune(value, 0) || !strings.HasPrefix(slash, "/") && !windowsDrive) {
			return p, errors.New("请选择可执行文件")
		}
		p.CLIPath = value
	}
	return p, nil
}

const backupScopeRecord = "scope/categories"

func (s backupScope) categories() []string {
	var ids []string
	for _, cat := range backupSections {
		if s.enabled(cat.id) {
			ids = append(ids, cat.id)
		}
	}
	// Archives keep the old boundary so a config-only backup preserves local API keys.
	if s.enabled("api-keys") {
		ids = append(ids, "api-keys")
	}
	return ids
}

func (s backupScope) describe(r portableRecords) portableRecords {
	r[backupScopeRecord], _ = json.Marshal(s.categories())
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
	selectedCategories := wanted.categories()
	wanted.Omit = slices.Clone(wanted.Omit)
	for _, c := range selectedCategories {
		if !slices.Contains(present, c) {
			wanted.Omit = append(wanted.Omit, c)
		}
	}
	selected := wanted.part(archive, true)
	r := wanted.overlay(local, selected)
	_, _, e := restorePortable(r, Settings{}, noteLibrary{})
	return r, wanted, len(selected), e
}
