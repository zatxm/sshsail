package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

func (s *zCodeWire) acpApproval(p zObj) zObj {
	call := zChild(p, "toolCall")
	title := zStr(call, "title")
	if title == "" {
		title = zStr(call, "kind")
	}
	input := call["rawInput"]
	if input == nil {
		input = call["content"]
	}
	want := "reject_once"
	if s.authorize(title, input, call["kind"] == "edit") {
		want = "allow_once"
	}
	for _, option := range zList(p["options"]) {
		v := zMap(option)
		if v["kind"] == want && zStr(v, "optionId") != "" {
			return zObj{"outcome": zObj{"outcome": "selected", "optionId": v["optionId"]}}
		}
	}
	return zObj{"outcome": zObj{"outcome": "cancelled"}}
}

func acpConfig(options []any, category string) zObj {
	for _, raw := range options {
		o := zMap(raw)
		id := strings.ToLower(zStr(o, "id"))
		if o["category"] == category || id == category || category == "thought_level" && slices.Contains([]string{"effort", "reasoning", "thinking", "reasoning_effort", "variant", "thinking_level"}, id) {
			return o
		}
	}
	return nil
}
func acpValues(option zObj) []string {
	var values []string
	for _, v := range zList(option["options"]) {
		if group := zList(zMap(v)["options"]); group != nil {
			values = append(values, zLevels(group, "value")...)
		} else if val := zStr(zMap(v), "value"); validModelName(val) {
			values = append(values, val)
		}
	}
	return values
}

// ACP mode IDs differ across servers. In particular, OpenCode uses modes
// to select agents, not to grant permission.
func acpModeID(values []string, mode string) string {
	for _, v := range values {
		key := strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(v))
		if key == mode {
			return v
		}
	}
	return ""
}

// A pre-checkpoint Antigravity failure has no saved session ID. Require
// one match in this project near the failure AND the original user prompt
// in the replay. Never pick the most recent global conversation.
func (s *zCodeWire) legacySession(init zObj) string {
	l := s.live
	if l == nil || s.session != 0 || s.agent.program != "agy" || s.resume != "" || l.legacyBefore.IsZero() || zChild(init, "agentCapabilities")["loadSession"] != true {
		return ""
	}
	before := l.legacyBefore
	l.legacyBefore = time.Time{}
	list, err := s.rpc("session/list", zObj{"cwd": s.dir})
	if err != nil {
		return ""
	}
	var id string
	for _, item := range zList(list["sessions"]) {
		m := zMap(item)
		updated, err := time.Parse(time.RFC3339, zStr(m, "updatedAt"))
		if err != nil || zStr(m, "cwd") != s.dir || updated.After(before) || before.Sub(updated) > 2*time.Minute {
			continue
		}
		if id != "" || !validZCodeID(zStr(m, "sessionId")) {
			return ""
		}
		id = zStr(m, "sessionId")
	}
	return id
}

// DeepSeek Harness encodes the provider and model in one opaque ACP value.
// Show readable names, but send back the exact value advertised by Harness.
func dshModelName(value string) string {
	var pair []string
	if json.Unmarshal([]byte(value), &pair) != nil || len(pair) != 2 || !validModelName(pair[0]) || !validModelName(pair[1]) {
		return value
	}
	if pair[0] == "deepseek-official" {
		return pair[1]
	}
	return pair[0] + "/" + pair[1]
}

func (s *zCodeWire) acp(prompt string) error {
	init, err := s.rpc("initialize", zObj{"protocolVersion": 1, "clientCapabilities": zObj{}, "clientInfo": zObj{"name": "sshsail", "version": "1.0.0"}})
	if err != nil {
		return err
	}
	var session zObj
	legacy := s.legacySession(init)
	if legacy != "" {
		s.resume = legacy
	}
	caps := zChild(init, "agentCapabilities")
	resumeMethod := ""
	if caps["loadSession"] == true {
		resumeMethod = "session/load"
	} else if zChild(zChild(caps, "sessionCapabilities"), "resume") != nil {
		// DeepSeek Harness resumes the session without replaying old messages.
		resumeMethod = "session/resume"
	}
	if s.resume != "" && resumeMethod != "" {
		s.activity("正在恢复原会话", "")
		s.replaying = true
		session, err = s.rpc(resumeMethod, zObj{"sessionId": s.resume, "cwd": s.dir, "mcpServers": []any{}})
		s.replaying = false
		if err == errZLogin {
			return err
		}
		if legacy != "" && !strings.Contains(s.replayUser.String(), "Original user request:\n"+s.live.legacyQuestion+"\n") {
			session, err = nil, errZCLI
		}
		s.replayUser.Reset()
		if err == nil {
			if id := zStr(session, "sessionId"); id != "" && id != s.resume {
				return errZCLI
			}
			session["sessionId"] = s.resume
			s.activity("已恢复原会话", "")
		} else {
			s.activity("原会话不可用，按执行记录继续", "")
		}
	}
	if session == nil {
		s.resume = ""
		session, err = s.rpc("session/new", zObj{"cwd": s.dir, "mcpServers": []any{}})
	}
	if err != nil {
		return err
	}
	id := zStr(session, "sessionId")
	if id == "" {
		return errZCLI
	}
	s.remember(id)
	opts := zList(session["configOptions"])
	set := func(option zObj, value string) error {
		if zStr(option, "id") == "" {
			return errZCLI
		}
		r, err := s.rpc("session/set_config_option", zObj{"sessionId": id, "configId": option["id"], "value": value})
		if update := zList(r["configOptions"]); update != nil {
			opts = update
		}
		return err
	}
	model := acpConfig(opts, "model")
	current := zStr(model, "currentValue")
	models := acpValues(model)
	if model == nil {
		m := zChild(session, "models")
		models = zLevels(zList(m["availableModels"]), "modelId")
		current = zStr(m, "currentModelId")
	}
	wireModels := models
	if s.agent.program == "dsh" {
		current = dshModelName(current)
		models = make([]string, len(wireModels))
		for i, value := range wireModels {
			models[i] = dshModelName(value)
		}
	}
	o := s.agent.options
	if o.Model != "" && current != o.Model && (s.probe == nil || slices.Contains(models, o.Model)) {
		if model != nil {
			value := o.Model
			if i := slices.Index(models, o.Model); i >= 0 {
				value = wireModels[i]
			}
			err = set(model, value)
		} else {
			_, err = s.rpc("session/set_model", zObj{"sessionId": id, "modelId": o.Model})
		}
		if err != nil {
			return err
		}
		current = o.Model
	}
	effort := acpConfig(opts, "thought_level")
	levels := acpValues(effort)
	if c := s.probe; c != nil {
		c.current = current
		c.auto = s.agent.program == "agy" && acpModeID(acpValues(acpConfig(opts, "mode")), "auto") != ""
		for _, name := range models {
			c.add(name, nil)
		}
		c.add(current, levels)
		return nil
	}
	if o.Effort != "" && zStr(effort, "currentValue") != o.Effort {
		if !slices.Contains(levels, o.Effort) {
			return errors.New("请选择可用的推理强度")
		}
		if err = set(effort, o.Effort); err != nil {
			return err
		}
	}
	// Respect the server's policy. Don't keep a previously selected bypass
	// mode when the user has requested interactive approval.
	if o.Permission != zFull {
		mode := acpConfig(opts, "mode")
		selected := zStr(mode, "currentValue")
		if mode == nil {
			selected = zStr(zChild(session, "modes"), "currentModeId")
		}
		values := acpValues(mode)
		target := ""
		if s.agent.program == "agy" {
			switch o.Permission {
			case zAuto:
				target = acpModeID(values, "auto")
				if target == "" {
					return errors.New("请选择可用的权限")
				}
			case zEdit:
				target = acpModeID(values, "acceptedits")
			}
			if target == "" {
				target = acpModeID(values, "default")
			}
		}
		if target == "" {
			switch strings.ToLower(selected) {
			case "yolo", "bypasspermissions", "bypass-permissions", "bypass_permissions", "full-access", "acceptedits", "accept_edits", "auto":
				if s.agent.program != "opencode" {
					target = "default"
				}
			}
		}
		if target != "" && target != selected {
			if mode != nil {
				err = set(mode, target)
			} else {
				_, err = s.rpc("session/set_mode", zObj{"sessionId": id, "modeId": target})
			}
			if err != nil {
				return err
			}
		}
	}
	s.answer.Reset()
	result, err := s.rpc("session/prompt", zObj{"sessionId": id, "prompt": []zObj{{"type": "text", "text": s.delivery(prompt)}}})
	if err == nil {
		s.acpTokens(zChild(result, "usage"))
	}
	if err == nil && result["stopReason"] != "end_turn" {
		return errZCLI
	}
	return err
}
