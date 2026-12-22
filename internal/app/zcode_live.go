package app

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Only public progress is serialized. The bounded, redacted shell previews
// are transient UI data, never part of a saved chat or the resume prompt.
// Session belongs to the lead in this exact project, never to a worker.
type zCodeRecord struct {
	Lead                             string `json:",omitempty"`
	Commands, Searches, Reads, Edits int
	ByCLI                            []zCodeAgentUsage `json:",omitempty"`
	Usage                            zCodeUsage        `json:",omitzero"`
	Cache                            zCodeCache        `json:",omitzero"`
	Limit                            int               `json:",omitempty"`
	CodexTotal                       zCodeUsage        `json:",omitzero"`
	Compact                          bool              `json:",omitempty"`
	Bytes                            int               `json:",omitempty"`
	ReuseKey                         string            `json:",omitempty"`
	SkillKey                         string            `json:",omitempty"`
	Session                          string            `json:",omitempty"`
	Events                           []zCodeActivity   `json:",omitempty"`
}

type zCodeActivity struct {
	Second                  int
	Agent, Stage            string
	Detail                  string `json:",omitempty"`
	Status                  string `json:",omitempty"`
	serial                  uint64
	toolID, command, output string
}

func (e zCodeActivity) label(language string) string {
	text := e.Agent + " · " + localize(language, e.Stage)
	if e.Detail != "" {
		text += " · " + e.Detail
	}
	if e.Status != "" {
		text += " · " + localize(language, e.Status)
	}
	return text
}

func zClock(sec int) string {
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

// Coalesce parallel agents and token deltas. The UI samples the latest state
// at a bounded rate and snapshots never share mutable slices with disk writes.
type zCodeLive struct {
	mu             sync.Mutex
	start, last    time.Time
	record         zCodeRecord
	preview        strings.Builder
	revision       uint64
	resume         string
	legacyBefore   time.Time
	legacyQuestion string
	persist        bool
	limit          int
	threads        map[int]zNativeThread
	previous       zCodeCache
	cacheMinutes   int
}

func (s *zCodeWire) activity(stage, detail string) {
	s.logActivity(zCodeActivity{Stage: stage, Detail: detail}, false)
}

func (s *zCodeWire) activityName() string {
	name := s.agent.name
	if s.session != 0 {
		name += fmt.Sprintf(" #%d", s.session)
	}
	return name
}

func (s *zCodeWire) logActivity(event zCodeActivity, tool bool) {
	l := s.live
	if l == nil || s.replaying {
		return
	}
	event.Agent = s.activityName()
	if event.Detail != "" {
		event.Detail = zCodeLimit(strings.Join(strings.Fields(redactSensitive(zCodeLimit(event.Detail, 1024))), " "), 180)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.last = now
	events := l.record.Events
	if n := len(events); n > 0 {
		prev := events[n-1]
		if !tool && prev.Stage == event.Stage && prev.Agent == event.Agent && prev.Detail == event.Detail {
			return
		}
		// Preserve a short public update before the next tool or phase.
		if prev.Stage == "正在回复" && prev.Agent == s.agent.name && s.session == 0 {
			events[n-1].Detail = zCodeLimit(zCodePublicText(l.preview.String()), 360)
		}
		if n >= 96 {
			events = events[1:]
		}
	}
	switch event.Stage {
	case "正在执行命令":
		l.record.Commands++
	case "正在搜索":
		l.record.Searches++
	case "正在读取文件":
		l.record.Reads++
	case "正在修改文件":
		l.record.Edits++
	}
	l.revision++
	event.Second, event.serial = int(now.Sub(l.start).Seconds()), l.revision
	l.record.Events = append(events, event)
}

func (s *zCodeWire) remember(id string) {
	l := s.live
	if !s.persistent() || !validZCodeID(id) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.threads == nil {
		l.threads = make(map[int]zNativeThread)
	}
	if id != s.resume {
		s.native = zNativeThread{bytes: s.promptBytes}
	}
	s.native.id, s.native.dir = id, s.dir
	l.threads[s.session] = s.native
	if s.session == 0 {
		l.record.Session = id
		l.record.CodexTotal = s.native.codexTotal
		l.record.Compact = s.native.compact
		l.record.Bytes = s.native.bytes
		l.revision++
	}
}
func validZCodeID(id string) bool {
	if id == "" || len(id) > 256 || id[0] == '-' {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *zCodeWire) liveText(text string, reset bool) {
	l := s.live
	if l == nil || s.replaying {
		return
	}
	s.activity("正在回复", "")
	if s.session != 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if reset {
		l.preview.Reset()
	}
	if remaining := (16 << 10) - l.preview.Len(); remaining > 0 {
		l.preview.WriteString(zCodeLimit(text, remaining))
		l.revision++
	}
}

func (l *zCodeLive) snapshot(since uint64) (zCodeRecord, string, uint64, time.Time) {
	l.mu.Lock()
	last, rev := l.last, l.revision
	if rev == since {
		l.mu.Unlock()
		return zCodeRecord{}, "", rev, last
	}
	r := l.record
	r.Events = slices.Clone(r.Events)
	r.ByCLI = slices.Clone(r.ByCLI)
	text := l.preview.String()
	l.mu.Unlock()
	return r, zCodePublicText(text), rev, last
}

func zCodePublicText(text string) string {
	text = strings.TrimSpace(text)
	// An incomplete delegation envelope isn't a reply to the user.
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "```") || strings.Contains(text, `"zcode":"delegate"`) {
		text = ""
	}
	return redactSensitive(text)
}

func (s *zCodeWire) tool(kind, path string) {
	s.startTool("", kind, path, "")
}

func (s *zCodeWire) startTool(id, kind, path, command string) {
	stage := "正在调用工具"
	switch strings.ToLower(kind) {
	case "read", "read_file", "view_file", "list_dir":
		stage = "正在读取文件"
	case "edit", "filechange", "write", "multiedit", "delete", "move":
		stage = "正在修改文件"
	case "bash", "command", "commandexecution", "execute", "shell", "run_command", "run_shell_command":
		stage = "正在执行命令"
	case "search", "grep", "glob", "websearch", "fetch":
		stage = "正在搜索"
	}
	if path != "" {
		path = filepath.Base(path)
	}
	e := zCodeActivity{Stage: stage, Detail: path, toolID: id}
	if stage == "正在执行命令" {
		e.command = zShellPreview(command)
	}
	s.logActivity(e, true)
}

// Update only the corresponding tool row. Providers can interleave results
// across agents and return several tool calls out of order.
func (s *zCodeWire) updateTool(id, command, output, status string) bool {
	l := s.live
	if l == nil || s.replaying || id == "" {
		return false
	}
	name := s.activityName()
	command, output = zShellPreview(command), zShellPreview(output)
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.record.Events) - 1; i >= 0; i-- {
		e := &l.record.Events[i]
		if e.Agent != name || e.toolID != id {
			continue
		}
		if e.Status != "" {
			return true
		}
		if e.Stage == "正在执行命令" {
			if command != "" {
				e.command = command
			}
			if output != "" {
				e.output = output
			}
		}
		e.Status = status
		l.revision++
		l.last = time.Now()
		return true
	}
	return false
}

func (s *zCodeWire) finishTool(id, command, output string, failed bool) {
	status := "工具执行完成"
	if failed {
		status = "工具执行失败"
	}
	if !s.updateTool(id, command, output, status) {
		s.activity(status, "")
	}
}

var zSecretFlag = regexp.MustCompile(`(?i)(--(?:password|passwd|token|secret|api[-_]?key|access[-_]?token|client[-_]?secret)|-u|--user)\s+("[^"\n]*"|'[^'\n]*'|\S+)`)

func zShellPreview(text string) string {
	if text == "" {
		return ""
	}
	text = strings.TrimSpace(redactSensitive(zCodeLimit(text, 4096)))
	text = zSecretFlag.ReplaceAllString(text, "$1 [redacted]")
	text = strings.Map(func(c rune) rune {
		if c < ' ' && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, text)
	return zCodeLimit(text, 1024)
}

// Accept text blocks only. Never render arbitrary JSON, thinking, or binaries.
func zShellOutput(content any) string {
	if str, ok := content.(string); ok {
		return str
	}
	var out strings.Builder
	for _, raw := range zList(content) {
		block := zMap(raw)
		if block["type"] == "content" {
			block = zChild(block, "content")
		}
		if block["type"] != "text" {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(zCodeLimit(zStr(block, "text"), 4096))
		if out.Len() >= 4096 {
			break
		}
	}
	return out.String()
}

func (s *zCodeWire) planProgress(entries []any) {
	for _, raw := range entries {
		o := zMap(raw)
		if o["status"] == "in_progress" || o["status"] == "inProgress" {
			step := zStr(o, "content")
			if step == "" {
				step = zStr(o, "step")
			}
			s.activity("当前步骤", step)
			return
		}
	}
}

func (s *zCodeWire) acpProgress(u zObj) {
	switch u["sessionUpdate"] {
	case "usage_update":
		used, _ := zCount(u, "used")
		size, _ := zCount(u, "size")
		s.window(used, size)
	case "agent_thought_chunk":
		s.activity("正在思考", "")
	case "plan":
		s.planProgress(zList(u["entries"]))
	case "tool_call", "tool_call_update":
		id := zStr(u, "toolCallId")
		command := zStr(zChild(u, "rawInput"), "command")
		if u["sessionUpdate"] == "tool_call" {
			var path string
			if loc := zList(u["locations"]); len(loc) > 0 {
				path = zStr(zMap(loc[0]), "path")
			}
			s.startTool(id, zStr(u, "kind"), path, command)
		}
		output := zShellOutput(u["content"])
		switch u["status"] {
		case "completed", "failed":
			s.finishTool(id, command, output, u["status"] == "failed")
		case "in_progress", nil:
			if command != "" || output != "" {
				s.updateTool(id, command, output, "")
			}
		}
	}
}
