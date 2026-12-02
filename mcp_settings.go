package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
)

func mcpHostID(p Profile) string {
	b, _ := json.Marshal([]any{p.Name, p.Protocol, p.Address, p.Port, p.User})
	return shaText(b)
}
func sharedHosts(s Settings) []map[string]string {
	list := []map[string]string{}
	for _, p := range s.Hosts {
		if slices.Contains(s.MCP.Hosts, mcpHostID(p)) {
			list = append(list, map[string]string{"id": mcpHostID(p), "name": p.Name, "protocol": p.Protocol, "address": p.Address, "port": strconv.Itoa(p.Port), "group": p.Group})
		}
	}
	return list
}
func (a *workspace) mcpHosts() {
	allowed := slices.Clone(a.cfg.MCP.Hosts)
	var rows []*ui.Element
	for _, p := range a.cfg.Hosts {
		id := mcpHostID(p)
		rows = append(rows, ui.Switch(p.Name+" · "+p.Address, slices.Contains(allowed, id)).OnToggle(func(on bool) {
			allowed = slices.DeleteFunc(allowed, func(v string) bool { return v == id })
			if on {
				allowed = append(allowed, id)
			}
		}))
	}
	if len(rows) == 0 {
		rows = append(rows, ui.Text(a.tr("尚无主机")).Muted())
	}
	a.showDialog(ui.Dialog(a.tr("允许访问的主机"), ui.ScrollView(ui.Column(rows...).Gap(8).FillWidth()).Fill(), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("保存"), func() {
		s := a.cfg
		s.MCP.Hosts = allowed
		if a.savePreferences(s) {
			a.doc.CloseDialog()
			a.mcpPage()
		}
	})).Width(450).Height(360), nil)
}

var mcpClients = []string{"Claude Code", "Antigravity", "Cursor", "CodeBuddy Code CLI", "ZCode", "TRAE", "VS Code", "Windsurf", "Codex", "DeepSeek Harness", "OpenCode", "Cherry Studio", "Qoder", "WorkBuddy", "Pi Coding Agent"}

func mcpClientConfig(client, mode, exe, address, token string) string {
	http := mode == "HTTP"
	auth := "Bearer " + token
	args := []string{"mcp-bridge"}
	env := map[string]string{"SSHSAIL_MCP_TOKEN": token}
	if mode == "stdio" {
		env["SSHSAIL_MCP_URL"] = address
	} else if !http {
		args = []string{"mcp-directory"}
	}
	if client == "Claude Code" && http {
		return fmt.Sprintf("claude mcp add --transport http sshsail %s --header %q", address, "Authorization: "+auth)
	}
	if client == "Codex" {
		if http {
			return fmt.Sprintf("[mcp_servers.sshsail]\nurl = %q\nhttp_headers = { Authorization = %q }", address, auth)
		}
		var lines []string
		for _, key := range []string{"SSHSAIL_MCP_TOKEN", "SSHSAIL_MCP_URL"} {
			if v, ok := env[key]; ok {
				lines = append(lines, fmt.Sprintf("%s = %q", key, v))
			}
		}
		return fmt.Sprintf("[mcp_servers.sshsail]\ncommand = %q\nargs = [%q]\n\n[mcp_servers.sshsail.env]\n%s", exe, args[0], strings.Join(lines, "\n"))
	}
	if client == "DeepSeek Harness" {
		quote := strconv.Quote
		result := "- insert:\n    - id: mcp-sshsail\n      name: '@deepseek-ai/dsh-mcp-client'\n      config:\n        serverName: sshsail\n"
		if http {
			return result + fmt.Sprintf("        transport: streamable-http\n        url: %s\n        headers:\n          Authorization: %s", quote(address), quote(auth))
		}
		se, _ := json.Marshal(env)
		return result + fmt.Sprintf("        transport: stdio\n        command: %s\n        args: [%s]\n        env: %s", quote(exe), quote(args[0]), se)
	}
	root := "mcpServers"
	server := map[string]any{"command": exe, "args": args, "env": env}
	if http {
		server = map[string]any{"type": "http", "url": address, "headers": map[string]string{"Authorization": auth}}
	}
	switch client {
	case "VS Code":
		root = "servers"
	case "Antigravity", "Windsurf":
		if http {
			delete(server, "url")
			server["serverUrl"] = address
			delete(server, "type")
		}
	case "OpenCode":
		root = "mcp"
		if http {
			server["type"] = "remote"
			server["oauth"] = false
		} else {
			server = map[string]any{"type": "local", "command": []string{exe, args[0]}, "environment": env}
		}
		server["enabled"] = true
	case "Cherry Studio":
		if http {
			delete(server, "url")
			server["baseUrl"] = address
			server["type"] = "streamableHttp"
		}
	case "Pi Coding Agent":
		server["exposure"] = "direct"
	}
	var target any = map[string]any{root: map[string]any{"sshsail": server}}
	if client == "ZCode" {
		target = map[string]any{"mcp": map[string]any{"servers": map[string]any{"sshsail": server}}}
	}
	b, _ := json.MarshalIndent(target, "", "  ")
	return string(b)
}
func mcpSection(title string, rows ...*ui.Element) *ui.Element {
	return settingsSection(title, settingsCard(rows...))
}

func (a *workspace) mcpClientSettings(standalone *ui.Element) *ui.Element {
	modes := []string{"HTTP", "stdio", "stdio-directory"}
	clients := ui.Select(mcpClients, max(0, slices.Index(mcpClients, a.cfg.MCP.Client))).Label(a.tr("客户端"))
	transport := ui.Select(a.trOptions([]string{"当前会话（HTTP）", "当前会话（stdio桥接）", "独立主机目录（stdio）"}),
		max(0, slices.Index(modes, a.cfg.MCP.Transport))).Label(a.tr("传输方式")).Width(252)
	preview := ui.TextArea("").ReadOnly(true).Label(a.tr("配置预览")).Height(92).FillWidth()
	description := ui.Text("").Muted().FillWidth()
	dirRow := settingsRow("folder", a.tr("启用独立主机目录"), standalone)
	mode := func() string { return modes[transport.Selected()] }
	config := func(token string) (string, error) {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		address := fmt.Sprintf("http://127.0.0.1:%d/mcp", a.cfg.MCP.listenPort())
		return mcpClientConfig(mcpClients[clients.Selected()], mode(), exe, address, token), nil
	}
	copyConfig := iconButton("copy", a.tr("复制配置"), func() {
		if (mode() == "stdio-directory" && (!a.cfg.MCP.Standalone || a.canLock())) || (mode() != "stdio-directory" && a.mcp == nil) {
			return
		}
		dir, err := dataDirectory()
		if err != nil {
			a.notice(err.Error())
			return
		}
		token, err := mcpToken(dir, false)
		if err != nil {
			a.notice(err.Error())
			return
		}
		value, err := config(token)
		if err != nil {
			a.problem(err)
			return
		}
		a.w.SetClipboard(value)
		a.notice("已复制")
	})
	update := func() {
		directory := mode() == "stdio-directory"
		dirRow.Hidden(!directory)
		hint := "连接当前已共享的会话，需要打开SshSail并启动MCP服务。"
		if directory {
			hint = "客户端按需启动独立进程，只读访问已共享的主机目录。启用主密码时此模式停用。"
		}
		description.SetText(a.tr(hint))
		copyConfig.Disabled(directory && (!a.cfg.MCP.Standalone || a.canLock()) || !directory && a.mcp == nil)
		value, err := config("••••••••")
		if err != nil {
			value = err.Error()
		}
		preview.SetText(value)
	}
	save := func(int) {
		s := a.cfg
		s.MCP.Client, s.MCP.Transport = mcpClients[clients.Selected()], mode()
		if !a.savePreferences(s) {
			a.mcpPage()
			return
		}
		update()
	}
	clients.OnSelect(save)
	transport.OnSelect(save)
	update()
	return mcpSection(a.tr("客户端配置"),
		settingsRow("window", a.tr("客户端"), clients),
		ui.Column(settingsRow("sync", a.tr("传输方式"), transport), dirRow).Gap(0).FillWidth(),
		ui.Column(ui.Row(description.Grow(1), copyConfig).Gap(10).FillWidth(), preview, ui.Text(a.tr("预览已隐藏令牌，复制的配置包含访问令牌。")).Muted().FontSize(13).FillWidth()).Padding(8, 18).Gap(6).FillWidth(),
		settingsRow("history", a.tr("工具调用记录"), iconButton("eye", a.tr("查看记录"), a.settingsChild(a.mcpPage, a.mcpActivityPage))))
}

func mcpDirectory(in io.Reader, out io.Writer) error {
	dir, e := dataDirectory()
	if e != nil {
		return e
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 4096), 128<<10)
	enc := json.NewEncoder(out)
	var nextPrune time.Time
	for sc.Scan() {
		cfg, e := loadSettings()
		if e != nil {
			return e
		}
		lock, e := loadLock(filepath.Join(dir, "app-lock.json"))
		if e != nil || len(lock.Hash) > 0 || !cfg.MCP.Standalone {
			return errors.New("独立服务已关闭或应用锁已启用")
		}
		if !validMCPToken(dir, os.Getenv("SSHSAIL_MCP_TOKEN")) {
			return errors.New("无效的MCP令牌")
		}
		if now := time.Now(); !now.Before(nextPrune) {
			pruneMCPActivity(dir)
			nextPrune = now.Add(24 * time.Hour)
		}
		var r rpcRequest
		v := map[string]any{"jsonrpc": "2.0", "id": nil}
		code, msg := 0, ""
		if e = json.Unmarshal(sc.Bytes(), &r); e != nil {
			code, msg = -32700, "Parse error"
		} else if r.Version != "2.0" || r.Method == "" {
			code, msg = -32600, "Invalid Request"
		} else if len(r.ID) == 0 {
			continue
		} else {
			v["id"] = r.ID
			switch r.Method {
			case "initialize":
				v["result"] = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": appName, "version": version}}
			case "ping":
				v["result"] = map[string]any{}
			case "tools/list":
				v["result"] = map[string]any{"tools": []any{mcpTool("list_hosts", "List explicitly shared host profiles")}}
			case "tools/call":
				if r.Params.Name != "list_hosts" {
					code, msg = -32602, "Unknown tool"
				} else {
					v["result"], _, _ = mcpContent(sharedHosts(cfg))
				}
				recordMCP(dir, "stdio", r.Params.Name, code)
			default:
				code, msg = -32601, "Method not found"
			}
		}
		if code != 0 {
			v["error"] = map[string]any{"code": code, "message": msg}
		}
		if e = enc.Encode(v); e != nil {
			return e
		}
	}
	return sc.Err()
}
