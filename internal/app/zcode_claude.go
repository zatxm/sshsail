package app

func (s *zCodeWire) claudeArgs() []string {
	o := s.agent.options
	modes := [...]string{"default", "acceptEdits", "auto", "bypassPermissions"}
	args := []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--permission-prompt-tool", "stdio", "--permission-mode", modes[o.Permission]}
	if !s.persistent() {
		args = append(args, "--no-session-persistence")
	} else if s.resume != "" {
		s.activity("正在恢复原会话", "")
		args = append(args, "--resume", s.resume)
	}
	if s.probe == nil {
		args = append(args, "--include-partial-messages")
	}
	if o.Model != "" && s.probe == nil {
		args = append(args, "--model", o.Model)
	}
	if o.Effort != "" {
		args = append(args, "--effort", o.Effort)
	}
	return args
}
func (s *zCodeWire) claude(prompt string) error {
	init := zObj{"type": "control_request", "request_id": "init", "request": zObj{"subtype": "initialize", "hooks": zObj{}, "askWhenAutoModeCannotCheck": true}}
	if err := s.send(init); err != nil {
		return err
	}
	started := false
	for {
		msg, err := s.next()
		if err != nil {
			return err
		}
		switch msg["type"] {
		case "control_response":
			r := zChild(msg, "response")
			if r["request_id"] != "init" || started {
				continue
			}
			if r["subtype"] != "success" {
				return errZCLI
			}
			if c := s.probe; c != nil {
				for _, item := range zList(zChild(r, "response")["models"]) {
					m := zMap(item)
					levels := zLevels(zList(m["supportedEffortLevels"]), "")
					if len(levels) == 0 && m["supportsEffort"] == true {
						levels = []string{"low", "medium", "high"}
					}
					id := zStr(m, "value")
					if id == "default" {
						c.current = id
					}
					c.add(id, levels)
				}
				return nil
			}
			started = true
			if err := s.send(zObj{"type": "user", "message": zObj{"role": "user", "content": s.delivery(prompt)}, "parent_tool_use_id": nil, "session_id": ""}); err != nil {
				return err
			}
			s.activity("已发送任务，等待响应", "")
		case "system":
			if msg["subtype"] == "init" && s.persistent() {
				s.remember(zStr(msg, "session_id"))
			}
		case "stream_event":
			e := zChild(msg, "event")
			switch e["type"] {
			case "content_block_start":
				b := zChild(e, "content_block")
				switch b["type"] {
				case "thinking":
					s.activity("正在思考", "")
				case "tool_use":
					s.startTool(zStr(b, "id"), zStr(b, "name"), "", zStr(zChild(b, "input"), "command"))
				case "text":
					s.liveText(zStr(b, "text"), true)
				}
			case "content_block_delta":
				if d := zChild(e, "delta"); d["type"] == "text_delta" {
					s.liveText(zStr(d, "text"), false)
				}
			}
		case "assistant", "user":
			if started && msg["type"] == "assistant" {
				s.claudeTokens(zChild(msg, "message"), false)
			}
			for _, raw := range zList(zChild(msg, "message")["content"]) {
				b := zMap(raw)
				switch b["type"] {
				case "text":
					if msg["type"] == "assistant" {
						s.liveText(zStr(b, "text"), true)
					}
				case "tool_use":
					id, command := zStr(b, "id"), zStr(zChild(b, "input"), "command")
					if id != "" && !s.updateTool(id, command, "", "") {
						s.startTool(id, zStr(b, "name"), "", command)
					}
				case "tool_result":
					s.finishTool(zStr(b, "tool_use_id"), "", zShellOutput(b["content"]), b["is_error"] == true)
				}
			}
		case "control_request":
			req := zChild(msg, "request")
			result := zObj{"behavior": "deny", "message": "Permission denied"}
			// Native acceptEdits already handled permitted edits. A callback
			// here still requires approval, for example outside the workspace.
			if started && req["subtype"] == "can_use_tool" && s.authorize(zStr(req, "tool_name"), req["input"], false) {
				result = zObj{"behavior": "allow", "updatedInput": req["input"]}
			}
			reply := zObj{"subtype": "success", "request_id": msg["request_id"], "response": result}
			if err := s.send(zObj{"type": "control_response", "response": reply}); err != nil {
				return err
			}
		case "result":
			s.claudeTokens(msg, true)
			if !started || msg["is_error"] == true {
				return errZCLI
			}
			return s.appendText(zStr(msg, "result"))
		}
	}
}
