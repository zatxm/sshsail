package app

import (
	"os"
	"path/filepath"
	"strings"
)

// Pi does not request approval for built-in tools on its own. Load a
// temporary, task-local hook and require a handshake before sending text.
const zPiGuard = `export default function (pi) {
  pi.on("session_start", async (_, ctx) => ctx.ui.notify("sshsail-ready"));
  pi.on("tool_call", async (event, ctx) => {
    const allowed = await ctx.ui.confirm(event.toolName, JSON.stringify(event.input));
    if (!allowed) return {block:true, reason:"Permission denied"};
  });
}`

func (s *zCodeWire) runPi(prompt string) error {
	args := []string{"--mode", "rpc"}
	if !s.persistent() {
		args = append(args, "--no-session")
	} else if s.resume != "" {
		s.activity("正在恢复原会话", "")
		args = append(args, "--session-id", s.resume)
	}
	o := s.agent.options
	if o.Model != "" {
		args = append(args, "--model", o.Model)
	}
	if o.Effort != "" {
		args = append(args, "--thinking", o.Effort)
	}
	if s.probe == nil && o.Permission != zFull {
		tmp, err := os.MkdirTemp("", "sshsail-pi-*")
		if err != nil {
			return errZCLI
		}
		defer os.RemoveAll(tmp)
		hook := filepath.Join(tmp, "approval.mjs")
		if os.WriteFile(hook, []byte(zPiGuard), 0600) != nil {
			return errZCLI
		}
		args = append(args, "--extension", hook)
	}
	return s.connect(args, prompt, s.pi)
}
func (s *zCodeWire) pi(prompt string) error {
	ready := s.agent.options.Permission == zFull
	if err := s.send(zObj{"type": "get_state"}); err != nil {
		return err
	}
	for {
		m, err := s.next()
		if err != nil {
			return err
		}
		switch m["type"] {
		case "response":
			data := zChild(m, "data")
			if m["success"] != true {
				if s.probe != nil && m["command"] == "get_available_thinking_levels" {
					return nil
				}
				return errZCLI
			}
			switch m["command"] {
			case "get_state":
				if c := s.probe; c != nil {
					model := zChild(data, "model")
					c.current = piModel(model)
					err = s.send(zObj{"type": "get_available_models"})
				} else if !ready {
					return errZCLI
				} else {
					s.piWindow, _ = zCount(zChild(data, "model"), "contextWindow")
					id := zStr(data, "sessionId")
					if s.resume != "" && s.persistent() && id != s.resume {
						return errZCLI
					}
					if s.persistent() {
						s.remember(id)
					}
					err = s.send(zObj{"type": "prompt", "message": s.delivery(prompt)})
					s.activity("已发送任务，等待响应", "")
				}
			case "get_available_models":
				if s.probe == nil {
					return errZCLI
				}
				for _, raw := range zList(data["models"]) {
					s.probe.add(piModel(zMap(raw)), nil)
				}
				err = s.send(zObj{"type": "get_available_thinking_levels"})
			case "get_available_thinking_levels":
				if s.probe == nil {
					return errZCLI
				}
				levels := zLevels(zList(data["levels"]), "")
				if len(levels) > 1 {
					s.probe.add(s.probe.current, levels)
				}
				return nil
			case "prompt":
				if data["disposition"] == "handled" {
					return errZEmpty
				}
			}
			if err != nil {
				return err
			}
		case "extension_ui_request":
			r := zObj{"type": "extension_ui_response", "id": m["id"]}
			switch m["method"] {
			case "notify":
				if m["message"] == "sshsail-ready" {
					ready = true
				}
				continue
			case "confirm":
				name := zStr(m, "title")
				r["confirmed"] = s.authorize(name, zStr(m, "message"), name == "edit" || name == "write")
			case "select", "input", "editor":
				r["cancelled"] = true
			default:
				continue
			}
			if err := s.send(r); err != nil {
				return err
			}
		case "message_update":
			event := zChild(m, "assistantMessageEvent")
			switch event["type"] {
			case "thinking_start":
				s.activity("正在思考", "")
			case "text_start":
				s.liveText("", true)
			case "text_delta":
				s.liveText(zStr(event, "delta"), false)
			}
		case "tool_execution_start":
			s.startTool(zStr(m, "toolCallId"), zStr(m, "toolName"), "", zStr(zChild(m, "args"), "command"))
		case "tool_execution_end":
			s.finishTool(zStr(m, "toolCallId"), "", zShellOutput(zChild(m, "result")["content"]), m["isError"] == true)
		case "message_end":
			msg := zChild(m, "message")
			if msg["role"] != "assistant" {
				continue
			}
			if u, ok := zReadTokens(zChild(msg, "usage"), "input", "output", "cacheRead", "cacheWrite"); ok {
				s.window(u.tokens(), s.piWindow)
				sum := s.meter
				sum.add(u)
				s.usage(sum)
			}
			s.answer.Reset()
			for _, raw := range zList(msg["content"]) {
				part := zMap(raw)
				if part["type"] == "text" {
					if err := s.appendText(zStr(part, "text")); err != nil {
						return err
					}
				}
			}
			s.liveText(s.answer.String(), true)
		case "agent_settled":
			return nil
		}
	}
}
func piModel(m zObj) string {
	id := zStr(m, "id")
	if id == "" {
		return ""
	}
	return strings.TrimPrefix(zStr(m, "provider")+"/"+id, "/")
}
