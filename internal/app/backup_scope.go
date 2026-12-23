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
	Omit                                                    []string `json:",omitempty"`
	PrivateKeys, Credentials, Trust, MCP, ZCode, ExportKeys bool     `json:",omitempty"`
	// Old settings opted into API keys separately. Reuse that consent for the combined AI category.
	AI bool `json:"ProviderKeys,omitempty"`
}

var backupSections = []struct{ id, title, icon string }{
	{"hosts", "主机", "hosts"}, {"commands", "指令集", "command-set"}, {"notes", "笔记", "notes"},
	{"preferences", "设置", "settings"}, {"ai", "AI", "ai"}, {"zcode", "ZCode", "terminal"}, {"mcp", "MCP", "mcp"}, {"bookmarks", "SFTP书签", "star"},
	{"trust", "SSH主机信任记录", "certificate"}, {"credentials", "登录凭据", "lock"}, {"keys", "SSH私钥", "copy-private"}, {"export-keys", "主机导出密钥", "keychain"},
}

func (s backupScope) enabled(id string) bool {
	if slices.Contains(s.Omit, id) {
		return false
	}
	switch id {
	case "ai", "api-keys":
		return s.AI
	case "zcode":
		return s.ZCode
	case "mcp":
		return s.MCP
	case "export-keys":
		return s.ExportKeys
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
	case "zcode":
		s.ZCode = on
		return
	case "mcp":
		s.MCP = on
		return
	case "export-keys":
		s.ExportKeys = on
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
	case "device", "proxy", "sync-route":
		return "preferences"
	case "api-key":
		return "api-keys"
	case "provider", "ai":
		return "ai"
	case "mcp", "zcode", "export-keys":
		return k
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
	for _, name := range []string{"StartupWindow", "WindowSizes", "WindowPreset", "Maximized", "GPU", "Display", "AutoCheckUpdates"} {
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
		} else if string(fields["CLIPath"]) == `""` {
			delete(fields, "CLIPath")
		}
	}
	return maps.EqualFunc(left, right, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
}

func portableProvider(p aiProvider) aiProvider {
	p.KeyRef = ""
	p.proxyURL = ""
	p.CLIPath = ""
	return p
}

// Distinguish an explicitly cleared CLI path from an omitted one.
type backupProvider struct {
	aiProvider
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
			p.CLIPath = v.CLIPath
			break
		}
	}
	if stored.CLIPath != nil {
		value := *stored.CLIPath
		if !validBackupPath(value) {
			return p, errors.New("请选择可执行文件")
		}
		p.CLIPath = value
	}
	return p, nil
}

// Paths may belong to a different operating system. Never stat or run them on import.
func validBackupPath(value string) bool {
	slash := strings.ReplaceAll(value, "\\", "/")
	windowsDrive := len(slash) >= 3 && slash[1:3] == ":/" && (slash[0] >= 'A' && slash[0] <= 'Z' || slash[0] >= 'a' && slash[0] <= 'z')
	return value == "" || !strings.ContainsAny(value, "\x00\r\n") && (strings.HasPrefix(slash, "/") || windowsDrive)
}

func (p zCodePrefs) validBackup() bool {
	if p.CacheMinutes < 0 || p.CacheMinutes > zCacheMaxMinutes {
		return false
	}
	if p.TokenLimit < 0 || p.TokenLimit > zTokenMax || !validBackupPath(p.Directory) || p.Parallel != nil && p.parallel() != *p.Parallel || p.minutes() != p.Minutes || p.Reports < 0 || p.Reports > zCodeMaxCount || p.Sessions < 0 || p.Sessions > zCodeMaxCount {
		return false
	}
	known := func(id string) bool {
		return slices.ContainsFunc(zCodeCLIs, func(a zCodeAgent) bool { return a.program == id })
	}
	for id, path := range p.Paths {
		if !known(id) || !validBackupPath(path) {
			return false
		}
	}
	for id, options := range p.Defaults {
		if !known(id) || (zCodeAgent{program: id, options: options}).validate() != nil {
			return false
		}
	}
	return true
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
