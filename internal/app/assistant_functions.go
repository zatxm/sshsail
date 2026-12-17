package app

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

// Use the same registry for provider schemas, text-only models and execution.
func assistantFunctions(p aiProvider) []any {
	var tools []any
	for _, name := range slices.Sorted(maps.Keys(assistantTools)) {
		t := assistantTools[name]
		props := map[string]any{}
		required := []string{}
		description := localize("en", t.label)
		if t.host {
			props["host"] = map[string]string{"type": "string", "description": "Saved host name (partial name or address allowed for open_host)"}
			required = append(required, "host")
		}
		switch name {
		case "open_host":
			description = "Connect to a saved host. Pass the user's name, partial name or address in host. SshSail resolves it locally and lets the user choose between matches."
		case "restart_app":
			description = "Restart SshSail itself now. Closes local sessions. Never restart a host or a service."
		case "set_preferences":
			description = "Save and apply SshSail settings. Include only fields explicitly requested by the user. For black or dark mode use theme dark, white or light mode use theme light."
			for key, opt := range preferenceTools() {
				values := slices.Sorted(maps.Keys(opt.options))
				label := opt.label
				if key == "theme" {
					for _, id := range values {
						label += " " + id + "=" + opt.options[id]
					}
				}
				props[key] = map[string]any{"type": "string", "enum": values, "description": label}
			}
		case "get_preferences":
			description = "Read current appearance, language, terminal and update preferences."
		case "new_host", "new_snippet", "edit_host", "move_host", "delete_host":
			description = "Open form or confirmation for: " + description
		}
		schema := map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
		f := map[string]any{"name": name, "description": description}
		switch {
		case p.Kind == "Anthropic":
			f["input_schema"] = schema
		case p.Format == "Responses":
			f["type"], f["parameters"], f["strict"] = "function", schema, false
		default:
			f["parameters"] = schema
			f = map[string]any{"type": "function", "function": f}
		}
		tools = append(tools, f)
	}
	return tools
}

func textToolHistory(history []chatTurn) []chatTurn {
	var text strings.Builder
	text.WriteString(appInstructions)
	text.WriteString(` For a tool call, return only one JSON object {"sshsail_tool":"name"} plus any arguments inside the same object. Available tools: `)
	for _, name := range slices.Sorted(maps.Keys(assistantTools)) {
		text.WriteString(name)
		if assistantTools[name].host {
			text.WriteString("(host)")
		}
		text.WriteString(" ")
	}
	text.WriteString(`For set_preferences include only requested keys, e.g. {"sshsail_tool":"set_preferences","theme":"dark"}. Allowed values: `)
	for _, key := range slices.Sorted(maps.Keys(preferenceTools())) {
		choices, _ := json.Marshal(preferenceTools()[key].options)
		text.WriteString(key + "=" + string(choices) + " ")
	}
	history = slices.Clone(history)
	history[0].Content = text.String()
	return history
}

type modelFunction struct{ Name, Arguments string }
type modelContent struct {
	Type, Text, Name string
	Input            json.RawMessage
}
type modelReply struct {
	Usage  apiUsage
	Output []struct {
		Type, Name, Arguments string
		Content               []modelContent
	}
	Choices []struct {
		Message struct {
			Content string
			Calls   []struct{ Function modelFunction } `json:"tool_calls"`
		}
	}
	Content []modelContent
}

func (r modelReply) toolRequest() (string, error) {
	var calls []modelFunction
	if len(r.Choices) > 0 {
		for _, c := range r.Choices[0].Message.Calls {
			calls = append(calls, c.Function)
		}
	}
	for _, o := range r.Output {
		if o.Type == "function_call" {
			calls = append(calls, modelFunction{o.Name, o.Arguments})
		}
	}
	for _, part := range r.Content {
		if part.Type == "tool_use" {
			calls = append(calls, modelFunction{part.Name, string(part.Input)})
		}
	}
	if len(calls) == 0 {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if len(calls) != 1 || json.Unmarshal([]byte(calls[0].Arguments), &fields) != nil || fields == nil || fields["sshsail_tool"] != nil {
		return "", errors.New("助手请求了不支持的工具")
	}
	fields["sshsail_tool"], _ = json.Marshal(calls[0].Name)
	raw, err := json.Marshal(fields)
	return string(raw), err
}
