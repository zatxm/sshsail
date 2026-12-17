package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	label     string
	auto      bool
	action    bool
	session   bool
	files     bool
	backup    bool
	recording bool
	terminal  bool // Requires a live terminal linked to this conversation.
	host      bool
	snippet   bool
	note      bool
	chain     bool // Further actions are allowed after confirmed success.
}

// Only registered actions can change the UI. Model output is never shell input.
var assistantTools = map[string]assistantTool{
	"utc_time":               {label: "UTC时间", auto: true, terminal: true},
	"uptime":                 {label: "系统运行时间", auto: true, terminal: true},
	"resource_usage":         {label: "CPU、内存、系统盘和网络用量", auto: true, terminal: true},
	"top_processes":          {label: "高占用进程的名称、PID和资源用量", terminal: true},
	"disk_free":              {label: "系统盘可用空间", auto: true, terminal: true},
	"terminal_size":          {label: "终端尺寸", auto: true, terminal: true},
	"session_type":           {label: "会话类型", auto: true, terminal: true},
	"session_name":           {label: "会话名称", auto: true, terminal: true},
	"pwd":                    {label: "工作目录", terminal: true},
	"terminal_output":        {label: "终端可见文本", terminal: true},
	"remote_directory":       {label: "文件面板当前路径", terminal: true, files: true},
	"enter_remote_folder":    {label: "进入远程文件夹", terminal: true, files: true, action: true, chain: true},
	"parent_remote_folder":   {label: "返回远程上级目录", terminal: true, files: true, action: true, chain: true},
	"refresh_remote_files":   {label: "刷新远程目录", terminal: true, files: true, action: true, chain: true},
	"list_remote_files":      {label: "远程文件列表", terminal: true, files: true},
	"prepare_download":       {label: "下载远程文件或文件夹", action: true, terminal: true, files: true},
	"create_remote_folder":   {chain: true, label: "新建远程文件夹", action: true, terminal: true, files: true},
	"rename_remote_file":     {chain: true, label: "重命名远程文件或文件夹", action: true, terminal: true, files: true},
	"delete_remote_file":     {label: "删除远程文件或文件夹", action: true, terminal: true, files: true},
	"prepare_retry":          {label: "重试传输", action: true, terminal: true, files: true},
	"open_session_files":     {label: "打开SSH文件面板", action: true, terminal: true, files: true, chain: true},
	"open_transfer_queue":    {label: "查看传输队列", action: true, terminal: true, files: true, auto: true},
	"transfer_status":        {label: "传输进度和任务统计", terminal: true, files: true, auto: true},
	"prepare_upload":         {label: "上传文件", action: true, terminal: true, files: true},
	"prepare_folder_upload":  {label: "上传文件夹", action: true, terminal: true, files: true},
	"list_sessions":          {label: "已打开的会话"},
	"switch_session":         {label: "切换会话", session: true, action: true, chain: true, auto: true},
	"rename_session":         {label: "修改会话名称", session: true, action: true, chain: true},
	"close_session":          {label: "关闭会话", session: true, action: true},
	"unlink_chat_session":    {label: "取消关联终端", action: true, auto: true, chain: true},
	"select_chat_session":    {label: "设置对话关联终端", session: true, action: true, chain: true},
	"create_host":            {label: "保存新主机", action: true, chain: true},
	"get_host_options":       {label: "主机连接选项", host: true},
	"set_host_options":       {label: "修改主机连接选项", host: true, action: true, chain: true},
	"rename_host":            {label: "重命名主机", host: true, action: true, chain: true},
	"list_hosts":             {label: "主机名称、协议和目录"},
	"list_host_folders":      {label: "主机目录"},
	"create_host_folder":     {label: "新建主机目录", action: true, chain: true},
	"relocate_host_folder":   {label: "移动或重命名主机目录", action: true, chain: true},
	"delete_host_folder":     {label: "删除主机目录", action: true},
	"list_snippets":          {label: "指令集名称、类型和目录"},
	"create_snippet_folder":  {label: "新建指令集目录", action: true, chain: true},
	"rename_snippet_folder":  {label: "重命名指令集目录", action: true, chain: true},
	"delete_snippet_folder":  {label: "删除指令集目录", action: true},
	"read_snippet":           {label: "读取指令集", snippet: true},
	"rename_snippet":         {label: "重命名指令集", snippet: true, action: true, chain: true},
	"move_snippet":           {label: "移动指令集", snippet: true, action: true, chain: true},
	"edit_snippet":           {label: "编辑指令集", snippet: true, action: true, auto: true},
	"delete_snippet":         {label: "删除指令集", snippet: true, action: true},
	"script_status":          {label: "最近一次脚本运行状态", auto: true},
	"open_script_panel":      {label: "查看脚本运行", action: true, auto: true},
	"prepare_snippet":        {label: "准备运行指令集", snippet: true, action: true, terminal: true},
	"prepare_script_batch":   {label: "准备批量运行脚本", snippet: true, action: true},
	"move_hosts_to_folder":   {label: "批量移动主机", action: true},
	"move_host_to_folder":    {label: "移动主机到目录", host: true, action: true, chain: true},
	"list_notes":             {label: "笔记标题和分区", note: true},
	"create_notebook":        {label: "新建笔记本", note: true, action: true, chain: true},
	"create_note_section":    {label: "新建分区", note: true, action: true, chain: true},
	"rename_note":            {label: "重命名笔记", note: true, action: true, chain: true},
	"move_note":              {label: "移动笔记到分区", note: true, action: true, chain: true},
	"link_note_host":         {label: "将笔记关联到主机", note: true, action: true, chain: true},
	"unlink_note_host":       {label: "取消笔记与主机的直接关联", note: true, action: true, chain: true},
	"read_note":              {label: "读取笔记", note: true},
	"open_note":              {label: "打开笔记", note: true, action: true, chain: true},
	"create_note":            {label: "新建笔记", note: true, action: true, chain: true},
	"append_note":            {label: "追加笔记", note: true, action: true, chain: true},
	"connect_chat_host":      {label: "连接SSH主机并关联到对话", action: true, host: true, chain: true},
	"open_host":              {label: "连接主机", action: true, host: true},
	"edit_host":              {label: "编辑主机", action: true, host: true, auto: true},
	"move_host":              {label: "移动到目录", action: true, host: true, auto: true},
	"delete_host":            {label: "删除主机", action: true, host: true},
	"new_host":               {label: "新增主机", action: true, auto: true},
	"open_hosts":             {chain: true, label: "主机", action: true, auto: true},
	"open_settings":          {chain: true, label: "设置", action: true, auto: true},
	"open_toolbox":           {chain: true, label: "工具箱", action: true, auto: true},
	"open_notes":             {chain: true, label: "笔记", action: true, auto: true},
	"restart_app":            {label: "重启应用", action: true},
	"get_preferences":        {label: "应用偏好设置", auto: true},
	"set_preferences":        {chain: true, label: "修改设置", action: true},
	"open_keys":              {chain: true, label: "密钥", action: true, auto: true},
	"open_snippets":          {chain: true, label: "指令集", action: true, auto: true},
	"open_known_hosts":       {chain: true, label: "已知主机", action: true, auto: true},
	"open_general":           {chain: true, label: "通用", action: true, auto: true},
	"open_terminal_settings": {chain: true, label: "终端设置", action: true, auto: true},
	"open_security":          {chain: true, label: "安全", action: true, auto: true},
	"backup_status":          {label: "备份和同步状态", backup: true, auto: true},
	"sync_now":               {label: "立即同步", backup: true, action: true},
	"test_sync_service":      {chain: true, label: "测试当前同步服务", backup: true, action: true},
	"export_backup":          {label: "导出加密备份", backup: true, action: true},
	"restore_backup":         {label: "从本地恢复备份", backup: true, action: true},
	"restore_cloud_backup":   {label: "从云端恢复", backup: true, action: true},
	"overwrite_cloud_backup": {label: "覆盖云端备份", backup: true, action: true},
	"recording_status":       {label: "终端录制状态", terminal: true, recording: true, auto: true},
	"start_recording":        {label: "开始录制终端（包含键盘输入）", terminal: true, recording: true, action: true},
	"stop_recording":         {chain: true, label: "停止录制", terminal: true, recording: true, action: true},
	"open_recording":         {label: "查看录制", recording: true, action: true},
	"open_backup":            {chain: true, label: "备份和同步", action: true, auto: true},
	"open_shortcuts":         {chain: true, label: "键盘快捷键", action: true, auto: true},
	"open_ai_settings":       {chain: true, label: "AI", action: true, auto: true},
	"open_mcp":               {chain: true, label: "MCP", action: true, auto: true},
	"open_about":             {label: "关于", action: true, auto: true},
	"new_terminal":           {chain: true, label: "新建本地终端", action: true},
	"new_snippet":            {label: "新增指令集", action: true, auto: true},
	"check_updates":          {label: "检查更新", action: true},
}

type assistantCall struct {
	connected                             *assistantSession // Published by the UI before the connection receipt completes.
	progress                              func(string)
	provider                              string
	backupRevision                        uint64
	name, host                            string
	session                               string
	sessions                              map[string]assistantSession
	fileName, filter                      string
	fileKind, fileOrder, fileLimit        string
	directory                             *chatDirectory
	options                               assistantHostOptions
	noteTitle, folder, content            string
	snippetName, snippetKind, destination string
	more                                  bool
	changes                               map[string]string
}

func (c assistantCall) title(lang string) string {
	title := localize(lang, assistantTools[c.name].label)
	if c.provider != "" {
		title += " · " + c.provider
	}
	if c.fileName != "" {
		title += " · " + c.fileName
	}
	if c.filter != "" {
		title += " · " + c.filter
	}
	if (c.name == "list_hosts" || c.name == "move_hosts_to_folder") && c.options.Protocol != "" {
		title += " · " + localize(lang, c.options.Protocol)
	}
	if c.snippetKind != "" {
		title += " · " + localize(lang, chatSnippetKinds[c.snippetKind])
	}
	if c.name == "list_remote_files" {
		if c.fileKind != "" {
			title += " · " + localize(lang, chatFileKinds[c.fileKind])
		}
		if c.fileOrder != "" {
			title += " · " + localize(lang, chatFileOrders[c.fileOrder])
		}
		if c.fileLimit != "" {
			title += " · " + fmt.Sprintf(localize(lang, "最多%s项"), c.fileLimit)
		}
	}
	if c.host != "" && !assistantTools[c.name].note {
		title += " · " + c.host
	}
	if c.session != "" {
		title += " · " + c.session + " · " + c.sessions[c.session].label
	}
	if c.name == "create_host" || c.name == "set_host_options" {
		title += " · " + c.options.summary(lang)
	}
	if c.noteTitle != "" {
		title += " · " + c.noteTitle
	}
	if c.snippetName != "" {
		title += " · " + c.snippetName
	}
	if c.folder != "" {
		if c.name == "move_host_to_folder" {
			title += " → " + c.folder
		} else {
			title += " · " + c.folder
		}
	}
	if c.destination != "" {
		title += " → " + c.destination
	}
	if c.host != "" && assistantTools[c.name].note {
		title += " · " + localize(lang, "主机") + " " + c.host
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
	var name string
	if json.Unmarshal(fields["sshsail_tool"], &name) != nil {
		return assistantCall{}, errors.New("助手请求了不支持的工具")
	}
	delete(fields, "sshsail_tool")
	return parseToolFields(name, fields)
}

func parseToolFields(name string, fields map[string]json.RawMessage) (assistantCall, error) {
	c := assistantCall{name: name}
	invalid := errors.New("助手请求了不支持的工具")
	tool, ok := assistantTools[c.name]
	if !ok {
		return c, invalid
	}
	if flag, ok := fields["more"]; ok {
		if !tool.chain || string(flag) != "true" && string(flag) != "false" {
			return c, invalid
		}
		c.more = string(flag) == "true"
		delete(fields, "more")
	}
	for _, param := range c.parameters() {
		field, ok := fields[param.key]
		if !ok && param.optional {
			continue
		}
		delete(fields, param.key)
		multiline := param.key == "content"
		limit := 512
		if multiline {
			limit = 32 << 10
		} else if param.key == "folder" || param.key == "destination" {
			limit = 1024
		}
		if json.Unmarshal(field, param.value) != nil || strings.TrimSpace(*param.value) == "" || !reviewable(*param.value, limit, multiline) {
			return c, invalid
		}
	}
	if c.name == "list_remote_files" && !c.validFileQuery() {
		return c, invalid
	}
	if c.snippetKind != "" && chatSnippetKinds[c.snippetKind] == "" {
		return c, invalid
	}
	switch c.name {
	case "list_hosts", "move_hosts_to_folder":
		if c.options.Protocol != "" && !slices.Contains(protocols, c.options.Protocol) {
			return c, errors.New("未知协议")
		}
		if c.name == "move_hosts_to_folder" && c.folder == c.destination {
			return c, errors.New("请选择不同的目标目录")
		}
	case "create_snippet_folder", "rename_snippet_folder", "delete_snippet_folder":
		if c.folder == "/" || strings.TrimSpace(c.folder) != c.folder || c.destination == "/" || strings.TrimSpace(c.destination) != c.destination {
			return c, invalid
		}
	}
	if c.provider != "" && !slices.Contains(syncKinds, c.provider) {
		return c, invalid
	}
	if c.fileName != "" && (!chatFileName(c.fileName) || c.destination != "" && (!chatFileName(c.destination) || c.destination == c.fileName)) {
		return c, errors.New("请输入当前目录中的单个文件或文件夹名称")
	}
	if c.name == "create_host" || c.name == "set_host_options" {
		if err := c.options.validate(c.name == "create_host"); err != nil {
			return c, err
		}
	}
	if tool.note && !c.validNoteRequest() {
		return c, invalid
	}
	if c.name == "set_preferences" {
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
		return c, nil
	}
	if len(fields) != 0 {
		return c, invalid
	}
	return c, nil
}

// A receipt belongs to one job. Its producer publishes only local feedback,
// never a provider error, a path or a recording. Closing done releases all waiters.
type operationReceipt struct {
	done    chan struct{}
	message string
	failed  bool
}

func newOperationReceipt() *operationReceipt {
	return &operationReceipt{done: make(chan struct{})}
}

func (r *operationReceipt) finish(message string, failed bool) {
	if r != nil {
		r.message, r.failed = message, failed
		close(r.done)
	}
}

// A local confirmation belongs to one conversation and, for terminal actions,
// the original active terminal. Only one callback can claim its receipt.
type assistantReview struct {
	job   *operationReceipt
	valid func() bool
}

func (a *workspace) newAssistantReview(d *assistantDispatch, target *terminalTab) *assistantReview {
	ctx, generation := d.ctx, a.aiGeneration
	d.job = newOperationReceipt()
	return &assistantReview{job: d.job, valid: func() bool {
		if ctx.Err() != nil || a.closed || a.isLocked() || generation != a.aiGeneration {
			return false
		}
		return target == nil || a.aiTarget == target.tab && target.active() && target.tab.term == target &&
			target.ctx.Err() == nil && target.canSendSnippet()
	}}
}

func (r *assistantReview) active() bool {
	return r == nil || r.job != nil && r.valid()
}

func (r *assistantReview) take() *operationReceipt {
	if r == nil {
		return nil
	}
	job := r.job
	r.job = nil
	return job
}

// Only these fixed, local messages may be kept as failures in chat history.
type assistantJobFailure string

func (f assistantJobFailure) Error() string { return string(f) }

type assistantDispatch struct {
	ctx   context.Context
	text  string
	err   error
	ready <-chan struct{}   // Directory preparation only. Retry after revalidation.
	job   *operationReceipt // Already started. Never dispatch the action again.
	lang  string
}

func (d assistantDispatch) outcome(ctx context.Context) (string, error) {
	if d.err != nil || d.job == nil {
		return d.text, d.err
	}
	select {
	case <-d.job.done:
		if d.job.failed {
			return "", assistantJobFailure(d.job.message)
		}
		return localize(d.lang, d.job.message), nil
	case <-ctx.Done():
		return localize(d.lang, "已停止等待，后台任务可能仍在运行"), ctx.Err()
	}
}

func (a *workspace) startAssistantAction(ctx context.Context, c assistantCall) assistantDispatch {
	d := assistantDispatch{lang: a.cfg.Language, ctx: ctx}
	d.text, d.err = a.dispatchAssistantAction(c, &d)
	return d
}

// Apply the same disclosure setting to both observations and action receipts.
func (a *workspace) dispatchAssistantAction(c assistantCall, d *assistantDispatch) (result string, err error) {
	defer func() {
		if !a.cfg.AI.ShowSecrets {
			result = redactSensitive(result)
		}
	}()
	if c.name == "get_preferences" {
		data, _ := json.Marshal(assistantPreferences(a.cfg))
		return string(data), nil
	}
	if c.name == "list_host_folders" {
		data, _ := json.Marshal(append([]string{}, a.cfg.HostGroups...))
		return string(data), nil
	}
	if c.name == "list_hosts" {
		return a.cfg.assistantHostList(c)
	}
	if a.currentDialog() != nil {
		return "", errors.New("请先关闭当前弹窗")
	}
	if assistantTools[c.name].backup {
		return a.assistantBackup(c, d)
	}
	if assistantTools[c.name].recording {
		return a.assistantRecording(c.name, d)
	}
	if assistantTools[c.name].files {
		return a.assistantTransfer(c, d)
	}
	if assistantTools[c.name].session || c.name == "list_sessions" {
		return a.assistantSessionAction(c, d)
	}
	switch c.name {
	case "create_host":
		return a.assistantSaveHost(c, nil)
	case "create_host_folder", "relocate_host_folder", "delete_host_folder":
		return a.assistantHostFolder(c, d)
	case "move_hosts_to_folder":
		return "", a.reviewHostMove(c, d)
	case "script_status", "open_script_panel":
		return a.assistantScriptPanel(c.name)
	case "list_snippets", "create_snippet_folder", "rename_snippet_folder", "delete_snippet_folder":
		return a.assistantSnippet(c, d)
	}
	if assistantTools[c.name].snippet {
		return a.assistantSnippet(c, d)
	}
	if assistantTools[c.name].note {
		return a.assistantNote(c)
	}
	if assistantTools[c.name].host {
		if c.name == "open_host" || c.name == "connect_chat_host" {
			return a.assistantConnect(c, d)
		}
		i := a.cfg.hostIndex(c.host)
		if i < 0 {
			return "", errors.New("未找到同名主机，请使用完整主机名称")
		}
		p := a.cfg.Hosts[i]
		switch c.name {
		case "get_host_options":
			return p.assistantOptions(), nil
		case "rename_host", "set_host_options":
			return a.assistantSaveHost(c, &p)
		case "edit_host":
			if a.hostBusy(p.Name) {
				return "", errors.New("请先断开主机连接")
			}
			a.editHost(i)
		case "move_host_to_folder":
			group := c.folder
			if group == "/" {
				group = ""
			}
			if err := a.assignHostFolder(p, hostGroupChoice{path: group}); err != nil {
				return "", err
			}
			return a.trf("已移动主机「%s」到「%s」", p.Name, c.folder), nil
		case "move_host":
			a.moveHostToGroup(p, a.newAssistantReview(d, nil))
		case "delete_host":
			if a.hostBusy(p.Name) {
				return "", errors.New("请先断开主机连接")
			}
			a.confirmDeleteHost(p, nil, a.newAssistantReview(d, nil))
		}
	} else {
		switch c.name {
		case "unlink_chat_session":
			a.linkChatTerminal(nil)
			return a.tr("已取消终端关联"), nil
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
	if tool := assistantTools[c.name]; tool.terminal && !tool.action && !tool.files && !tool.recording {
		if target == nil {
			return "", errors.New("请先选择终端连接")
		}
		return a.readDiagnostic(ctx, target, c.name)
	}
	done := make(chan assistantDispatch, 1)
	step := func() {
		if a.closed || a.isLocked() || generation != a.aiGeneration || ctx.Err() != nil {
			done <- assistantDispatch{err: context.Canceled}
			return
		}
		if assistantTools[c.name].terminal && (target == nil || target != a.aiTarget) {
			done <- assistantDispatch{err: errors.New("会话已关闭或切换")}
			return
		}
		if c.usesDirectory() {
			ready, err := a.prepareChatDirectory(c.directory)
			if err != nil || ready != nil {
				done <- assistantDispatch{ready: ready, err: err}
				return
			}
		}
		done <- a.startAssistantAction(ctx, c)
	}
	for a.app.Post(step) {
		select {
		case r := <-done:
			if r.ready == nil {
				return r.outcome(ctx)
			}
			select {
			case <-r.ready:
				// Revalidate the terminal and the exact listing on the UI thread.
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", context.Canceled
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
