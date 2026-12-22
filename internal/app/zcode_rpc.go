package app

import (
	"encoding/json"
	"strconv"
	"strings"
)

func (s *zCodeWire) rpcSend(msg zObj) error {
	if s.agent.program != "codex" {
		msg["jsonrpc"] = "2.0"
	}
	return s.send(msg)
}

// Both ACP and Codex can issue requests to the client before returning the
// outstanding RPC response. Unknown requests must never grant permission.
func (s *zCodeWire) rpc(method string, params zObj) (zObj, error) {
	s.seq++
	if err := s.rpcSend(zObj{"id": s.seq, "method": method, "params": params}); err != nil {
		return nil, err
	}
	switch method {
	case "session/new", "thread/start":
		s.activity("正在建立会话", "")
	case "session/prompt", "turn/start":
		s.activity("已发送任务，等待响应", "")
	}
	for {
		m, err := s.next()
		if err != nil {
			return nil, err
		}
		if m["method"] == nil {
			if m["id"] != json.Number(strconv.Itoa(s.seq)) {
				return nil, errZCLI
			}
			if e := zChild(m, "error"); e != nil && (s.agent.program != "codex" && e["code"] == json.Number("-32000") || strings.Contains(strings.ToLower(zStr(e, "message")), "authentication required")) {
				return nil, errZLogin
			}
			if m["error"] != nil || zChild(m, "result") == nil {
				return nil, errZCLI
			}
			return zChild(m, "result"), nil
		}
		if err := s.handleRPC(m); err != nil {
			return nil, err
		}
	}
}
func (s *zCodeWire) handleRPC(m zObj) error {
	method, p := zStr(m, "method"), zChild(m, "params")
	if m["id"] == nil {
		if method == "session/update" && s.agent.program != "codex" {
			u := zChild(p, "update")
			if s.replaying {
				if s.session == 0 && s.live != nil && s.live.legacyQuestion != "" && u["sessionUpdate"] == "user_message_chunk" && s.replayUser.Len() < zCodeOutputLimit {
					s.replayUser.WriteString(zStr(zChild(u, "content"), "text"))
				}
				return nil
			}
			s.acpProgress(u)
			if u["sessionUpdate"] == "agent_message_chunk" && zChild(u, "content")["type"] == "text" {
				text := zStr(zChild(u, "content"), "text")
				s.liveText(text, false)
				return s.appendText(text)
			}
		}
		if s.agent.program == "codex" && !s.replaying {
			item := zChild(p, "item")
			switch method {
			case "thread/tokenUsage/updated":
				s.codexTokens(p)
			case "item/agentMessage/delta":
				s.liveText(zStr(p, "delta"), false)
			case "turn/plan/updated":
				s.planProgress(zList(p["plan"]))
			case "item/started":
				switch item["type"] {
				case "agentMessage":
					s.liveText("", true)
				case "reasoning":
					s.activity("正在思考", "")
				case "fileChange", "commandExecution", "mcpToolCall", "webSearch", "dynamicToolCall":
					s.startTool(zStr(item, "id"), zStr(item, "type"), "", zStr(item, "command"))
				}
				if item["type"] == "fileChange" {
					s.pendingEdit = item
				}
			case "item/completed":
				switch item["type"] {
				case "commandExecution", "fileChange", "mcpToolCall", "webSearch", "dynamicToolCall":
					code, _ := item["exitCode"].(json.Number)
					failed := item["status"] == "failed" || item["status"] == "declined" || code != "" && code != "0"
					s.finishTool(zStr(item, "id"), zStr(item, "command"), zStr(item, "aggregatedOutput"), failed)
				}
				if item["type"] == "fileChange" {
					s.pendingEdit = nil
				}
				if item["type"] == "agentMessage" {
					s.liveText(zStr(item, "text"), true)
					s.answer.Reset()
					return s.appendText(zStr(item, "text"))
				}
			}
		}
		return nil
	}
	response := zObj{"id": m["id"]}
	if s.agent.program == "codex" {
		response["result"] = s.codexApproval(method, p)
	} else if method == "session/request_permission" {
		response["result"] = s.acpApproval(p)
	}
	if response["result"] == nil {
		delete(response, "result")
		response["error"] = zObj{"code": -32601, "message": "Unsupported client request"}
	}
	return s.rpcSend(response)
}

func (s *zCodeWire) codexApproval(method string, p zObj) any {
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		edit := method == "item/fileChange/requestApproval"
		tool := "command"
		if edit {
			tool = "fileChange"
			if item := s.pendingEdit; item != nil && zStr(item, "id") == zStr(p, "itemId") && item["changes"] != nil {
				p["changes"] = item["changes"]
				delete(p, "itemId")
			}
		}
		// Drop transport IDs, keeping the command, working directory, reasons
		// and any additional permissions visible in the review.
		for _, k := range []string{"threadId", "turnId", "approvalId", "commandActions", "availableDecisions"} {
			delete(p, k)
		}
		if !edit && zStr(p, "command") != "" {
			delete(p, "itemId")
		}
		for k, v := range p {
			if v == nil {
				delete(p, k)
			}
		}
		decision := "decline"
		if s.authorize(tool, p, edit && p["grantRoot"] == nil) {
			decision = "accept"
		}
		return zObj{"decision": decision}
	case "item/permissions/requestApproval":
		var permissions any = zObj{}
		if p["permissions"] != nil && s.authorize("permissions", p, false) {
			permissions = p["permissions"]
		}
		return zObj{"scope": "turn", "permissions": permissions}
	}
	return nil
}

func (s *zCodeWire) codex(prompt string) error {
	if _, err := s.rpc("initialize", zObj{"clientInfo": zObj{"name": "sshsail", "title": "SshSail", "version": "1.0.0"}}); err != nil {
		return err
	}
	if err := s.send(zObj{"method": "initialized"}); err != nil {
		return err
	}
	if c := s.probe; c != nil {
		page := zObj{"limit": 100}
		for range 10 {
			r, err := s.rpc("model/list", page)
			if err != nil {
				return err
			}
			for _, item := range zList(r["data"]) {
				v := zMap(item)
				if v["hidden"] == true {
					continue
				}
				id := zStr(v, "model")
				if id == "" {
					id = zStr(v, "id")
				}
				if v["isDefault"] == true {
					c.current = id
				}
				c.add(id, zLevels(zList(v["supportedReasoningEfforts"]), "reasoningEffort"))
			}
			if zStr(r, "nextCursor") == "" {
				break
			}
			page["cursor"] = r["nextCursor"]
		}
		return nil
	}
	o := s.agent.options
	thread := zObj{"cwd": s.dir, "ephemeral": true, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": "read-only"}
	switch o.Permission {
	case zEdit:
		thread["sandbox"] = "workspace-write"
	case zAuto:
		thread["sandbox"] = "workspace-write"
		thread["approvalPolicy"] = "on-request"
		thread["approvalsReviewer"] = "auto_review"
	case zFull:
		thread["sandbox"] = "danger-full-access"
		thread["approvalPolicy"] = "never"
	}
	if o.Model != "" {
		thread["model"] = o.Model
	}
	var r zObj
	var err error
	if s.persistent() {
		delete(thread, "ephemeral")
		if s.resume != "" {
			s.activity("正在恢复原会话", "")
			thread["threadId"] = s.resume
			s.replaying = true
			r, err = s.rpc("thread/resume", thread)
			s.replaying = false
			if err == nil && zStr(zChild(r, "thread"), "id") != s.resume {
				return errZCLI
			}
			delete(thread, "threadId")
			if err == errZLogin {
				return err
			}
			if err != nil {
				s.activity("原会话不可用，按执行记录继续", "")
			} else {
				s.activity("已恢复原会话", "")
			}
		}
	}
	if r == nil {
		s.resume = ""
		r, err = s.rpc("thread/start", thread)
	}
	if err != nil {
		return err
	}
	id := zStr(zChild(r, "thread"), "id")
	if id == "" {
		return errZCLI
	}
	s.remember(id)
	turn := zObj{"threadId": id, "input": []zObj{{"type": "text", "text": s.delivery(prompt)}}}
	if o.Effort != "" {
		turn["effort"] = o.Effort
	}
	if _, err = s.rpc("turn/start", turn); err != nil {
		return err
	}
	for {
		m, err := s.next()
		if err != nil {
			return err
		}
		if m["method"] == "turn/completed" {
			if zChild(zChild(m, "params"), "turn")["status"] != "completed" {
				return errZCLI
			}
			return nil
		}
		if err := s.handleRPC(m); err != nil {
			return err
		}
	}
}
