package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

const (
	askEveryTime = iota
	autoReview
	allowAll
)

var permissionNames = []string{"询问", "自动审核", "完全允许"}

func (p aiPrefs) permission() int {
	if p.Permission < askEveryTime || p.Permission > allowAll {
		return askEveryTime
	}
	return p.Permission
}

const maxToolCalls = 1000

func (p aiPrefs) stepLimit() int {
	if p.MaxSteps == nil || *p.MaxSteps < 0 {
		return 30
	}
	return min(maxToolCalls, *p.MaxSteps)
}

type assistantTool struct {
	label  string
	auto   bool
	action bool
	host   bool
}

// Only registered actions can change the UI. Model output is never shell input.
var assistantTools = map[string]assistantTool{
	"utc_time":               {label: "UTC时间", auto: true},
	"uptime":                 {label: "系统运行时间", auto: true},
	"disk_free":              {label: "系统盘可用空间", auto: true},
	"terminal_size":          {label: "终端尺寸", auto: true},
	"session_type":           {label: "会话类型", auto: true},
	"session_name":           {label: "会话名称", auto: true},
	"pwd":                    {label: "工作目录"},
	"terminal_output":        {label: "终端可见文本"},
	"list_hosts":             {label: "主机名称和协议"},
	"open_host":              {label: "连接主机", action: true, host: true},
	"edit_host":              {label: "编辑主机", action: true, host: true, auto: true},
	"move_host":              {label: "移动到目录", action: true, host: true, auto: true},
	"delete_host":            {label: "删除主机", action: true, host: true},
	"new_host":               {label: "新增主机", action: true, auto: true},
	"open_hosts":             {label: "主机", action: true, auto: true},
	"open_settings":          {label: "设置", action: true, auto: true},
	"open_toolbox":           {label: "工具箱", action: true, auto: true},
	"open_notes":             {label: "笔记", action: true, auto: true},
	"restart_app":            {label: "重启应用", action: true},
	"get_preferences":        {label: "应用偏好设置", auto: true},
	"set_preferences":        {label: "修改设置", action: true},
	"open_keys":              {label: "密钥", action: true, auto: true},
	"open_snippets":          {label: "指令集", action: true, auto: true},
	"open_known_hosts":       {label: "已知主机", action: true, auto: true},
	"open_general":           {label: "通用", action: true, auto: true},
	"open_terminal_settings": {label: "终端设置", action: true, auto: true},
	"open_security":          {label: "安全", action: true, auto: true},
	"open_backup":            {label: "备份和同步", action: true, auto: true},
	"open_shortcuts":         {label: "键盘快捷键", action: true, auto: true},
	"open_ai_settings":       {label: "AI", action: true, auto: true},
	"open_mcp":               {label: "MCP", action: true, auto: true},
	"open_about":             {label: "关于", action: true, auto: true},
	"new_terminal":           {label: "新建本地终端", action: true},
	"new_snippet":            {label: "新增指令集", action: true, auto: true},
	"check_updates":          {label: "检查更新", action: true},
}

type assistantCall struct {
	name, host string
	changes    map[string]string
}

func (c assistantCall) title(lang string) string {
	title := localize(lang, assistantTools[c.name].label)
	if c.host != "" {
		title += " · " + c.host
	}
	if len(c.changes) > 0 {
		title += " · " + preferenceSummary(lang, c.changes)
	}
	return title
}

func (c assistantCall) needsConsent(permission int) bool {
	return permission == askEveryTime || permission == autoReview && !assistantTools[c.name].auto
}

func parseAssistantCall(answer string) (assistantCall, error) {
	raw := strings.TrimSpace(answer)
	if strings.HasPrefix(raw, "```json") && strings.HasSuffix(raw, "```") {
		raw = strings.TrimSpace(raw[7 : len(raw)-3])
	}
	var fields map[string]json.RawMessage
	if !strings.HasPrefix(raw, "{") || json.Unmarshal([]byte(raw), &fields) != nil || fields["sshsail_tool"] == nil {
		return assistantCall{}, nil
	}
	var c assistantCall
	invalid := errors.New("助手请求了不支持的工具")
	if json.Unmarshal(fields["sshsail_tool"], &c.name) != nil {
		return c, invalid
	}
	tool, ok := assistantTools[c.name]
	if !ok {
		return c, invalid
	}
	if tool.host {
		if len(fields) != 2 || json.Unmarshal(fields["host"], &c.host) != nil || strings.TrimSpace(c.host) == "" || !reviewable(c.host, 512, false) {
			return c, invalid
		}
	} else if c.name == "set_preferences" {
		delete(fields, "sshsail_tool")
		if len(fields) == 0 {
			return c, invalid
		}
		c.changes = make(map[string]string, len(fields))
		for key, raw := range fields {
			var value string
			if json.Unmarshal(raw, &value) != nil || value == "" || !validPreference(key, value) {
				return c, invalid
			}
			c.changes[key] = value
		}
	} else if len(fields) != 1 {
		return c, invalid
	}
	return c, nil
}

// Only disclose names and protocols, never serialize profiles or credential references.
func (a *workspace) runAssistantAction(c assistantCall) (string, error) {
	if c.name == "get_preferences" {
		data, _ := json.Marshal(assistantPreferences(a.cfg))
		return string(data), nil
	}
	if c.name == "list_hosts" {
		type item struct{ Name, Protocol string }
		list := make([]item, 0, len(a.cfg.Hosts))
		for _, p := range a.cfg.Hosts {
			list = append(list, item{p.Name, p.Protocol})
		}
		data, _ := json.Marshal(list)
		text := string(data)
		if !a.cfg.AI.ShowSecrets {
			text = redactSensitive(text)
		}
		return text, nil
	}
	if a.currentDialog() != nil {
		return "", errors.New("请先关闭当前弹窗")
	}
	if assistantTools[c.name].host {
		i := a.cfg.hostIndex(c.host)
		if i < 0 && c.name == "open_host" {
			matches := a.cfg.assistantHostMatches(c.host)
			switch len(matches) {
			case 0:
				return "", errors.New("未找到匹配的主机")
			case 1:
				i = matches[0]
			default:
				a.chooseAssistantHost(matches)
				return a.tr("匹配到多台主机，请选择要连接的主机。"), nil
			}
		}
		if i < 0 {
			return "", errors.New("未找到同名主机，请使用完整主机名称")
		}
		p := a.cfg.Hosts[i]
		switch c.name {
		case "open_host":
			if err := p.validate(); err != nil {
				return "", err
			}
			a.connect(p)
			return a.trf("已发起连接：%s", p.Name), nil
		case "edit_host":
			if a.hostBusy(p.Name) {
				return "", errors.New("请先断开主机连接")
			}
			a.editHost(i)
		case "move_host":
			a.moveHostToGroup(p)
		case "delete_host":
			if a.hostBusy(p.Name) {
				return "", errors.New("请先断开主机连接")
			}
			a.confirmDeleteHost(p, nil)
		}
	} else {
		switch c.name {
		case "restart_app":
			if err := a.restartApplication(); err != nil {
				return "", err
			}
			return a.tr("正在重启SshSail。"), nil
		case "set_preferences":
			return a.applyAssistantPreferences(c.changes)
		case "open_keys":
			a.toggleControlSection(keySection)
		case "open_snippets":
			a.toggleControlSection(snippetSection)
		case "open_known_hosts":
			a.knownHostsPage()
		case "open_general":
			a.generalSettings()
		case "open_terminal_settings":
			a.terminalSettings()
		case "open_security":
			a.securityPage()
		case "open_backup":
			a.backupPage()
		case "open_shortcuts":
			a.shortcutSettings()
		case "open_ai_settings":
			a.aiSettings()
		case "open_mcp":
			a.mcpPage()
		case "open_about":
			a.about()
		case "new_terminal":
			a.openTerm(nil)
		case "new_snippet":
			a.snippetForm(-1, snippet{})
		case "check_updates":
			if !a.update.canCheck() {
				return "", errors.New("已有更新任务")
			}
			a.checkAppUpdate(false)
			return a.tr("正在检查更新"), nil
		case "new_host":
			a.newHost("")
		case "open_hosts":
			a.toggleControlSection(hostSection)
		case "open_settings":
			a.settings()
		case "open_toolbox":
			a.openToolbox()
		case "open_notes":
			a.toggleControlSection(notesSection)
		default:
			return "", errors.New("助手请求了不支持的工具")
		}
	}
	return a.trf("已打开：%s", c.title(a.cfg.Language)), nil
}

func (a *workspace) runAssistantTool(ctx context.Context, target *tab, c assistantCall, generation uint64) (string, error) {
	if !assistantTools[c.name].action && c.name != "list_hosts" && c.name != "get_preferences" {
		if target == nil {
			return "", errors.New("请先选择终端连接")
		}
		return a.readDiagnostic(ctx, target, c.name)
	}
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	if !a.app.Post(func() {
		if a.closed || a.isLocked() || generation != a.aiGeneration || ctx.Err() != nil {
			done <- result{err: context.Canceled}
			return
		}
		text, err := a.runAssistantAction(c)
		done <- result{text, err}
	}) {
		return "", context.Canceled
	}
	select {
	case r := <-done:
		return r.text, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c assistantCall) execute(ctx context.Context, prefs aiPrefs, confirm func(assistantCall) error, run func(assistantCall) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.needsConsent(prefs.permission()) {
		if err := confirm(c); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return run(c)
}
