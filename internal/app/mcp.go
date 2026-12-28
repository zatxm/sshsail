package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/filelock"
	"github.com/zatxm/sshsail/internal/httpclient"
)

type mcpPrefs struct {
	Enabled, Terminal, Notes                  bool
	LocalJobs, RemoteJobs, WriteText, Reports bool `json:",omitempty"`
	Port                                      int
	Ask, Standalone                           bool     `json:",omitempty"`
	Hosts, Roots                              []string `json:",omitempty"`
	Client, Transport, Access                 string   `json:",omitempty"`
}

const defaultMCPPort = 11911

func (p mcpPrefs) listenPort() int {
	if p.Port == 0 {
		return defaultMCPPort
	}
	return p.Port
}

func (p mcpPrefs) accessLevel() string {
	switch p.Access {
	case "", "ask":
		return "ask"
	case "auto", "full":
		return p.Access
	case "allow":
		// Legacy "allow" still required command and file review.
		if p.Ask {
			return "ask"
		}
		return "auto"
	default:
		return "observe"
	}
}

func readOnlyMCPTool(name string) bool {
	switch name {
	case "list_hosts", "list_sessions", "terminal_read", "terminal_poll", "note_query", "sftp_list":
		return true
	}
	return false
}

func (p mcpPrefs) allowsTool(name string) bool {
	return p.accessLevel() != "observe" || readOnlyMCPTool(name)
}

func (p mcpPrefs) needsAccessPrompt(name string) bool {
	switch p.accessLevel() {
	case "observe":
		return p.Ask // Preserve the old read confirmation preference.
	case "full":
		return false
	case "auto":
		switch name {
		case "list_sessions", "list_hosts", "sftp_list":
			return false
		}
	}
	return true
}

type mcpService struct {
	jobs    map[string]*terminalJob
	server  *http.Server
	address string
}
type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		Name            string         `json:"name"`
		Arguments       map[string]any `json:"arguments"`
		ProtocolVersion string         `json:"protocolVersion"`
	} `json:"params"`
}
type mcpCall func(context.Context, *mcpService, rpcRequest) (any, int, string)

func mcpToken(dir string, rotate bool) (string, error) {
	file := filepath.Join(dir, "mcp-token")
	l, e := filelock.Acquire(file+".lock", filelock.Write)
	if e != nil {
		return "", e
	}
	defer l.Close()
	if !rotate {
		b, e := os.ReadFile(file)
		if e == nil && len(b) >= 32 {
			return string(b), nil
		}
		if e != nil && !os.IsNotExist(e) {
			return "", e
		}
	}
	token := rand.Text() + rand.Text()
	return token, writeAtomic(file, strings.NewReader(token))
}
func validMCPToken(dir, supplied string) bool {
	if len(supplied) < 32 {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "mcp-token"))
	return err == nil && subtle.ConstantTimeCompare(b, []byte(supplied)) == 1
}
func runMCP(port int, dir string, call mcpCall) (*mcpService, error) {
	if _, err := mcpToken(dir, false); err != nil {
		return nil, err
	}
	if port < 0 || port > 65535 {
		return nil, errors.New("无效端口")
	}
	ln, e := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if e != nil {
		return nil, e
	}
	m := &mcpService{address: "http://" + ln.Addr().String() + "/mcp"}
	m.server = &http.Server{ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 40 * time.Second, MaxHeaderBytes: 16 << 10}
	m.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != ln.Addr().String() || r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+ln.Addr().String() {
			w.WriteHeader(403)
			return
		}
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !bearer || !validMCPToken(dir, token) {
			w.WriteHeader(401)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		var req rpcRequest
		body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
		if e != nil {
			w.WriteHeader(413)
			return
		}
		result := map[string]any{"jsonrpc": "2.0", "id": nil}
		var value any
		code := 0
		msg := ""
		if e = json.Unmarshal(body, &req); e != nil {
			code, msg = -32700, "Parse error"
		} else if req.Version != "2.0" || req.Method == "" {
			code, msg = -32600, "Invalid Request"
		} else {
			if len(req.ID) == 0 {
				w.WriteHeader(202)
				return
			}
			result["id"] = req.ID
			switch req.Method {
			case "initialize":
				v := req.Params.ProtocolVersion
				if !slices.Contains([]string{"2025-03-26", "2025-06-18", "2025-11-25"}, v) {
					v = "2025-06-18"
				}
				value = map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]bool{}}, "serverInfo": map[string]string{"name": "SshSail", "version": version}}
			case "ping":
				value = map[string]bool{}
			default:
				ctx, cancel := context.WithTimeout(r.Context(), 65*time.Second)
				value, code, msg = call(ctx, m, req)
				cancel()
			}
		}
		if code != 0 {
			result["error"] = map[string]any{"code": code, "message": msg}
		} else {
			result["result"] = value
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(result)
	})
	go m.server.Serve(ln)
	return m, nil
}
func (a *workspace) stopMCP() {
	if a.mcp != nil {
		m := a.mcp
		a.mcp = nil
		for _, j := range m.jobs {
			j.stop()
		}
		for _, t := range a.tabs {
			if t.term != nil {
				t.term.latestJobID = ""
			}
		}
		_ = m.server.Close()
	}
}

var mcpPermissionLabels = map[string]string{
	"terminal_start":        "请求启动后台任务",
	"terminal_stop":         "取消后台任务",
	"terminal_poll":         "读取后台任务输出",
	"sftp_report":           "保存构建报告",
	"sftp_write":            "保存远程文本文件",
	"list_sessions":         "读取已共享的会话列表",
	"terminal_read":         "读取会话中可见的终端文本",
	"note_query":            "查询笔记库中的笔记",
	"list_hosts":            "读取已共享的主机列表",
	"sftp_list":             "读取当前SFTP面板的文件列表",
	"sftp_request_upload":   "请求选择本地文件上传到当前SFTP目录",
	"sftp_request_download": "请求选择保存位置以下载选中的SFTP文件",
}

func (a *workspace) ensureMCP() {
	if a.isLocked() || a.closed || a.mcp != nil || !a.cfg.MCP.Enabled {
		return
	}
	m, err := a.startMCP(a.cfg.MCP.listenPort())
	if err != nil {
		a.noticeError(err.Error())
		return
	}
	a.mcp = m
}

func (a *workspace) startMCP(port int) (*mcpService, error) {
	dir, err := dataDirectory()
	if err != nil {
		return nil, err
	}
	service, err := runMCP(port, dir, func(ctx context.Context, m *mcpService, r rpcRequest) (value any, code int, reason string) {
		if r.Method == "tools/call" {
			defer func() { recordMCP(dir, "HTTP", r.Params.Name, code) }()
		}
		if r.Method == "tools/call" && (r.Params.Name == "terminal_start" || r.Params.Name == "sftp_write") {
			return a.reviewMCP(ctx, m, r)
		}
		type reply struct {
			value              any
			code               int
			msg                string
			ask, notes, report bool
		}
		dispatch := func(approved bool) reply {
			ch := make(chan reply, 1)
			if !a.app.Post(func() {
				if a.closed || a.isLocked() || a.mcp != m || ctx.Err() != nil {
					ch <- reply{code: -32000, msg: "Unavailable"}
					return
				}
				if r.Method == "tools/call" && !a.cfg.MCP.allowsTool(r.Params.Name) {
					ch <- reply{code: -32001, msg: "Read-only access"}
					return
				}
				// File selection itself is the approval for interactive transfers.
				chooseFile := r.Params.Name == "sftp_request_upload" || r.Params.Name == "sftp_request_download"
				if r.Method == "tools/call" && !approved && !chooseFile && a.cfg.MCP.needsAccessPrompt(r.Params.Name) {
					if a.currentDialog() != nil {
						ch <- reply{code: -32000, msg: "Workspace busy"}
						return
					}
					ch <- reply{ask: true}
					return
				}
				if r.Method == "tools/call" && r.Params.Name == "sftp_report" {
					ch <- reply{report: true}
					return
				}
				if r.Method == "tools/call" && r.Params.Name == "note_query" && a.cfg.MCP.Notes {
					ch <- reply{notes: true}
					return
				}
				v, c, s := a.callMCP(r)
				ch <- reply{value: v, code: c, msg: s}
			}) {
				return reply{code: -32000, msg: "Unavailable"}
			}
			select {
			case v := <-ch:
				return v
			case <-ctx.Done():
				return reply{code: -32000, msg: "Unavailable"}
			}
		}
		v := dispatch(false)
		if v.ask {
			detail, known := mcpPermissionLabels[r.Params.Name]
			if !known {
				return nil, -32602, "Unknown tool"
			}
			_, _, e := authDialog(context.WithValue(ctx, promptWorkspace{}, a), "MCP访问请求", detail, nil, []string{"允许本次访问"})
			if e != nil {
				v = reply{code: -32001, msg: "Permission denied"}
			} else {
				v = dispatch(true)
			}
		}
		if v.report {
			return a.reviewMCP(ctx, m, r)
		}
		if v.notes {
			v.value, v.code, v.msg = queryNotes(r)
			grant := make(chan bool, 1)
			if !a.app.Post(func() { grant <- !a.isLocked() && !a.closed && a.mcp == m && a.cfg.MCP.Notes }) {
				return nil, -32000, "Unavailable"
			}
			select {
			case allowed := <-grant:
				if !allowed {
					return nil, -32001, "Permission denied"
				}
			case <-ctx.Done():
				return nil, -32000, "Unavailable"
			}
		}
		return v.value, v.code, v.msg
	})
	// Winsock reports WSAEADDRINUSE instead of the POSIX error.
	if errors.Is(err, syscall.EADDRINUSE) || runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10048)) {
		return nil, errors.New(a.trf("端口%d已被占用，请更换端口。", port))
	}
	return service, err
}
func mcpTool(name, desc string, fields ...string) map[string]any {
	props := map[string]any{}
	for _, f := range fields {
		props[f] = map[string]string{"type": "string"}
	}
	return map[string]any{"name": name, "description": desc, "annotations": map[string]bool{"readOnlyHint": true}, "inputSchema": map[string]any{"type": "object", "properties": props, "additionalProperties": false}}
}
func (a *workspace) callMCP(req rpcRequest) (any, int, string) {
	cfg := a.cfg.MCP
	if req.Method == "tools/list" {
		tools := []any{mcpTool("list_sessions", "List open terminal sessions")}
		tools = append(tools, actionSpecs(cfg)...)
		if len(cfg.Hosts) > 0 {
			tools = append(tools, mcpTool("list_hosts", "List explicitly shared host profiles"))
		}
		if len(cfg.Hosts) > 0 {
			tools = append(tools, mcpTool("sftp_list", "List the visible directory in the currently shared SFTP panel"))
			if len(cfg.Roots) > 0 && cfg.allowsTool("sftp_request_upload") {
				for _, name := range []string{"sftp_request_upload", "sftp_request_download"} {
					t := mcpTool(name, "Ask the user to choose a file or destination in the SFTP panel")
					t["annotations"] = map[string]bool{"readOnlyHint": false, "destructiveHint": false}
					tools = append(tools, t)
				}
			}
		}
		if cfg.Terminal {
			tools = append(tools, mcpTool("terminal_read", "Read the visible text of a session", "session"))
		}
		if cfg.Notes {
			tools = append(tools, mcpTool("note_query", "Search notes, or read one by ID", "query", "id"))
		}
		return map[string]any{"tools": tools}, 0, ""
	}
	if req.Method != "tools/call" {
		return nil, -32601, "Method not found"
	}
	if !cfg.allowsTool(req.Params.Name) {
		return nil, -32001, "Read-only access"
	}
	var payload any
	switch req.Params.Name {
	case "terminal_poll",
		"terminal_stop":
		return a.jobControl(req)
	case "sftp_list", "sftp_request_upload", "sftp_request_download":
		return a.mcpFiles(req.Params.Name)
	case "list_hosts":
		if len(cfg.Hosts) == 0 {
			return nil, -32602, "Tool disabled"
		}
		return mcpContent(sharedHosts(a.cfg))
	case "list_sessions":
		items := []map[string]string{}
		for _, t := range a.tabs {
			if t.term == nil || t.profile != nil && !slices.Contains(cfg.Hosts, mcpHostID(*t.profile)) {
				continue
			}
			if t.mcpID == "" {
				t.mcpID = rand.Text()
			}
			kind := "local"
			title := "Local terminal"
			if t.profile != nil {
				kind = t.profile.Protocol
				title = t.profile.Name
			}
			items = append(items, map[string]string{"id": t.mcpID, "name": title, "type": kind})
		}
		payload = items
	case "terminal_read":
		if !cfg.Terminal {
			return nil, -32602, "Tool disabled"
		}
		id, _ := req.Params.Arguments["session"].(string)
		i := slices.IndexFunc(a.tabs, func(t *tab) bool {
			return id != "" && t.mcpID == id && t.term != nil && (t.profile == nil || slices.Contains(cfg.Hosts, mcpHostID(*t.profile)))
		})
		if i < 0 {
			return nil, -32602, "Unknown session"
		}
		screen := a.tabs[i].term.screen
		_, rows := screen.Size()
		var lines []string
		for i := max(0, rows-80); i < rows; i++ {
			lines = append(lines, strings.TrimRight(screen.RowText(i), " "))
		}
		payload = terminalContext(strings.Join(lines, "\n"))
	case "note_query":
		if !cfg.Notes {
			return nil, -32602, "Tool disabled"
		}
		return queryNotes(req)
	default:
		return nil, -32602, "Unknown tool"
	}
	return mcpContent(payload)
}
func queryNotes(req rpcRequest) (any, int, string) {
	var payload any
	file, e := settingsPath()
	if e != nil {
		return nil, -32603, "Notes unavailable"
	}
	index := filepath.Join(filepath.Dir(file), notebookIndex)
	l, e := readNoteLibrary(index)
	if e != nil {
		return nil, -32603, "Notes unavailable"
	}
	id, _ := req.Params.Arguments["id"].(string)
	q, _ := req.Params.Arguments["query"].(string)
	if id != "" {
		i := l.index(id)
		if i < 0 {
			return nil, -32602, "Unknown note"
		}
		n := l.Notes[i]
		body := n.Body
		if n.Canvas {
			p, err := readNotebookPage(index, n.ID)
			if err != nil {
				return nil, -32603, "Notes unavailable"
			}
			body = p.text()
		}
		payload = map[string]any{"id": n.ID, "title": n.Title, "body": body}
	} else {
		items := []map[string]string{}
		matches := noteSearch(q)
		for _, n := range l.Notes {
			if matches(n) {
				items = append(items, map[string]string{"id": n.ID, "title": n.Title})
				if len(items) == 100 {
					break
				}
			}
		}
		payload = items
	}
	return mcpContent(payload)
}
func mcpContent(payload any) (any, int, string) {
	text, ok := payload.(string)
	if !ok {
		v, _ := json.Marshal(payload)
		text = string(v)
	}
	return map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}, 0, ""
}
func (a *workspace) mcpPage() { a.mcpSettingsPage("") }

func (a *workspace) mcpSettingsPage(message string) {
	cfg := a.cfg.MCP
	save := func(next mcpPrefs) {
		var candidate *mcpService
		if next.Enabled && (a.mcp == nil || cfg.listenPort() != next.listenPort()) {
			var err error
			candidate, err = a.startMCP(next.listenPort())
			if err != nil {
				a.mcpSettingsPage(err.Error())
				return
			}
		}
		s := a.cfg
		s.MCP = next
		if a.savePreferences(s) {
			if candidate != nil || !next.Enabled {
				a.stopMCP()
				a.mcp = candidate
			}
		} else if candidate != nil {
			_ = candidate.server.Close()
		}
		a.mcpPage()
	}
	toggle := func(label string, on bool, fn func(*mcpPrefs, bool)) *ui.Element {
		return ui.Switch("", on).Label(a.tr(label)).OnToggle(func(b bool) { v := a.cfg.MCP; fn(&v, b); save(v) })
	}
	switchRow := func(icon, label string, on bool, fn func(*mcpPrefs, bool)) *ui.Element {
		return settingsRow(icon, a.tr(label), toggle(label, on, fn))
	}
	port := ui.TextInput(strconv.Itoa(cfg.listenPort())).Width(82).Label(a.tr("监听端口")).
		Tooltip(a.tr("双击编辑端口，按回车生效")).ReadOnly(true).Border(a.cfg.colorTheme().Surface)
	var lastClick time.Time
	editing := false
	port.OnClick(func() {
		if !editing && time.Since(lastClick) < 450*time.Millisecond {
			editing = true
			port.ReadOnly(false).Border(a.cfg.colorTheme().InputBorder)
			if a.view != nil {
				a.view.Event(fego.Event{Kind: fego.TextSelection, Start: 0, End: len(port.Text())})
			}
		}
		lastClick = time.Now()
	})
	port.OnSubmit(func() {
		if !editing {
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(port.Text()))
		if err != nil || n < 1 || n > 65535 {
			a.mcpSettingsPage(a.tr("端口范围是1到65535。"))
			return
		}
		v := a.cfg.MCP
		v.Port = n
		save(v)
	})
	start := toggle("启动MCP服务", cfg.Enabled, func(p *mcpPrefs, b bool) { p.Enabled = b })
	first, fit := settingsPair(settingControl("mcp", a.tr("启动MCP服务"), start),
		settingControl("port", a.tr("监听端口"), port), 54, 18)
	levels := []string{"observe", "ask", "auto", "full"}
	level := ui.Select(a.trOptions(append([]string{"只读"}, permissionNames...)), slices.Index(levels, cfg.accessLevel())).Label(a.tr("权限")).Width(212)
	level.OnSelect(func(i int) {
		access := levels[i]
		apply := func() {
			v := a.cfg.MCP
			v.Access, v.Ask = access, false
			save(v)
		}
		if access != "full" {
			apply()
			return
		}
		level.SetSelected(slices.Index(levels, a.cfg.MCP.accessLevel()))
		confirm := ui.PrimaryButton(a.tr("确定"), func() {
			a.doc.CloseDialog()
			apply()
		}).Background(a.cfg.colorTheme().Danger)
		a.showDialog(ui.Dialog(a.tr("开启完全允许？"),
			ui.WrappedText(a.tr("MCP客户端将能在授权范围内直接执行命令、停止任务或写入文件，不再逐次询问。请仅对可信客户端开启。")).FillWidth(),
			ui.Button(a.tr("取消"), a.doc.CloseDialog), confirm), nil)
	})
	details := map[string]string{
		"observe": "仅允许读取已共享的数据。",
		"ask":     "每次调用工具前都需要你确认。",
		"auto":    "自动允许查看主机、会话和文件列表，其他操作需确认。",
		"full":    "在授权范围内直接执行所有操作。",
	}
	if cfg.accessLevel() == "observe" && cfg.Ask {
		details["observe"] = "仅允许读取已共享的数据，每次读取前需确认。"
	}
	tokens := func(rotate bool) {
		dir, err := dataDirectory()
		if err != nil {
			a.problem(err)
			return
		}
		token, err := mcpToken(dir, rotate)
		if err != nil {
			a.problem(err)
			return
		}
		if rotate {
			a.stopMCP()
			a.ensureMCP()
			a.mcpPage()
		} else {
			a.w.SetClipboard(token)
			a.noticeSuccess("已复制")
		}
	}
	tokenEnabled := a.mcp != nil || cfg.Standalone && !a.canLock()
	firstRow := ui.Column(first).Gap(0).FillWidth()
	if message != "" {
		firstRow.Append(ui.Column(ui.Text(message).TextColor(a.cfg.colorTheme().Danger).FillWidth()).Padding(0, 18, 8, 18).FillWidth())
	}
	server := mcpSection(a.tr("本机服务"), firstRow, ui.Column(settingsRow("shield-check", a.tr("权限"), level),
		ui.Column(ui.WrappedText(a.tr(details[cfg.accessLevel()])).Muted().FontSize(13).FillWidth()).Padding(0, 18, 8, 48).FillWidth()).Gap(0).FillWidth(),
		ui.Column(settingsRow("keychain", a.tr("访问令牌"), iconButton("copy", a.tr("复制令牌"), func() { tokens(false) }).Disabled(!tokenEnabled),
			iconButton("refresh", a.tr("重置令牌"), func() { tokens(true) }).Disabled(!tokenEnabled)), ui.Column(ui.Text(a.tr("重置后，客户端需重新配置令牌。")).Muted().FontSize(13).FillWidth()).Padding(0, 18, 8, 48).FillWidth()).Gap(0).FillWidth())
	access := mcpSection(a.tr("访问权限"),
		switchRow("terminal", "允许读取终端可见文本", cfg.Terminal, func(p *mcpPrefs, b bool) { p.Terminal = b }),
		switchRow("notes", "允许查询笔记", cfg.Notes, func(p *mcpPrefs, b bool) { p.Notes = b }),
		settingsRow("hosts", a.tr("允许访问的主机"), ui.Text(strconv.Itoa(len(sharedHosts(a.cfg)))).Muted(), iconButton("check-list", a.tr("选择主机"), a.mcpHosts)))
	actionRows := []*ui.Element{
		switchRow("remote-job", "SSH后台任务", cfg.RemoteJobs, func(p *mcpPrefs, b bool) { p.RemoteJobs = b }),
		switchRow("local-job", "本地后台任务", cfg.LocalJobs, func(p *mcpPrefs, b bool) { p.LocalJobs = b }),
		settingsRow("file-item", a.tr("自动保存报告到专用目录"), ui.Text("~/.sshsail-reports/*.txt").Muted(), ui.Switch("", cfg.Reports).Label(a.tr("自动保存报告到专用目录")).OnToggle(func(b bool) { v := a.cfg.MCP; v.Reports = b; save(v) })),
		switchRow("edit", "允许请求写入远程文本", cfg.WriteText, func(p *mcpPrefs, b bool) { p.WriteText = b }),
	}
	actionRows = append(actionRows, a.transferRootRows()...)
	actions := mcpSection(a.tr("任务与文件"), actionRows...)
	standalone := toggle("启用独立主机目录", cfg.Standalone, func(p *mcpPrefs, b bool) { p.Standalone = b }).Disabled(a.canLock())
	a.settingsContent("mcp", "MCP", a.settingsBackIcon(), server, a.mcpClientSettings(standalone), access, actions)
	a.preferences.pairLayouts = []func(){fit}
}
func mcpBridge(in io.Reader, out io.Writer) error {
	raw, tok := os.Getenv("SSHSAIL_MCP_URL"), os.Getenv("SSHSAIL_MCP_TOKEN")
	u, e := endpointURL(raw)
	if e != nil || u.Hostname() != "127.0.0.1" || u.Path != "/mcp" || tok == "" {
		return errors.New("invalid local MCP configuration")
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 4096), 128<<10)
	client := httpclient.New(75 * time.Second)
	for sc.Scan() {
		req, e := http.NewRequest(http.MethodPost, raw, bytes.NewReader(sc.Bytes()))
		if e != nil {
			return e
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		res, e := client.Do(req)
		if e != nil {
			return e
		}
		b, e := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		if e != nil {
			return e
		}
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("MCP HTTP %d", res.StatusCode)
		}
		if len(bytes.TrimSpace(b)) > 0 {
			if _, e = fmt.Fprintln(out, string(bytes.TrimSpace(b))); e != nil {
				return e
			}
		}
	}
	return sc.Err()
}
