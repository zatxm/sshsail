package app

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

// Keep provider schemas, text-only prompts and the local allowlist in sync.
type assistantParameter struct {
	key, help string
	value     *string
	optional  bool
}

func (c *assistantCall) parameters() []assistantParameter {
	t := assistantTools[c.name]
	var args []assistantParameter
	add := func(key, help string, value *string, optional bool) {
		args = append(args, assistantParameter{key, help, value, optional})
	}
	switch {
	case t.session:
		add("session", "Session ID string from list_sessions in this request", &c.session, false)
	case t.host:
		add("host", "Exact saved host name (partial name or address only for open_host and connect_chat_host)", &c.host, false)
	case c.name == "create_notebook":
		add("folder", "New notebook name, without slashes", &c.folder, false)
	case c.name == "create_note_section":
		add("folder", "Full new section path, e.g. Ops/Checks. Notebook must exist.", &c.folder, false)
	case c.name == "list_notes":
		add("filter", "Case-insensitive title substring", &c.filter, true)
		add("folder", "Exact existing notebook/section path", &c.folder, true)
		add("host", "Exact saved host name to list its direct and inherited notes", &c.host, true)
	case t.note:
		add("title", "Exact note title", &c.noteTitle, false)
		add("folder", "Existing notebook/section path, required for ambiguous titles", &c.folder, true)
		if c.name == "create_note" || c.name == "append_note" {
			add("content", "Plain text, up to 32 KiB", &c.content, false)
		}
	case t.snippet:
		add("snippet", "Exact saved command or script name", &c.snippetName, false)
		add("folder", "Source folder, / for root. Required when names repeat.", &c.folder, true)
	}
	switch c.name {
	case "sync_now", "test_sync_service", "restore_cloud_backup", "overwrite_cloud_backup":
		add("provider", "If the user names a provider, supply its exact type. Must match the active service.", &c.provider, true)
	case "list_remote_files":
		add("filter", "Optional case-insensitive substring of a visible file name", &c.filter, true)
		add("kind", "Optional type: file, folder, or link", &c.fileKind, true)
		add("sort", "largest for regular files by bytes, newest by modification time. Omit to keep panel order.", &c.fileOrder, true)
		add("limit", "Maximum results, decimal string 1 to 100. Use the requested number.", &c.fileLimit, true)
	case "enter_remote_folder", "prepare_download", "rename_remote_file", "delete_remote_file", "create_remote_folder":
		add("name", "One exact name in the current SSH file panel, never a path or pattern", &c.fileName, false)
		if c.name == "rename_remote_file" {
			add("new_name", "New name in the same directory, no overwrite", &c.destination, false)
		}
	case "create_host", "set_host_options":
		if c.name == "create_host" {
			add("host", "New display name", &c.host, false)
			add("address", "Hostname or IP address without protocol or credentials", &c.options.Address, false)
			add("protocol", "SSH (default), Mosh, SFTP, FTP, Telnet, RDP or VNC", &c.options.Protocol, true)
			add("port", "Decimal port as a string, defaults to the protocol port", &c.options.Port, true)
			add("user", "Login name, no password", &c.options.User, true)
			add("folder", "Existing host folder, / for root", &c.folder, true)
		}
		add("keepalive", "Interval in seconds as a decimal string, 0 to disable", &c.options.KeepAlive, true)
		add("encoding", "Terminal character encoding, e.g. UTF-8, GBK, GB18030", &c.options.Encoding, true)
		add("transfer", "SSH or Mosh file transfer mode: auto, sftp, scp", &c.options.Transfer, true)
	case "rename_host", "rename_session":
		add("new_name", "New display name", &c.destination, false)
	case "list_hosts", "move_hosts_to_folder":
		add("folder", "Exact source folder, / for root. Direct members only. Omit to list all folders.", &c.folder, c.name == "list_hosts")
		add("filter", "Case-insensitive substring of the saved host name", &c.filter, true)
		add("protocol", "Exact protocol of saved hosts", &c.options.Protocol, true)
		if c.name == "move_hosts_to_folder" {
			add("destination", "Existing destination folder, / for root", &c.destination, false)
		}
	case "move_host_to_folder":
		add("folder", "Exact existing host folder path, or / for root", &c.folder, false)
	case "create_host_folder", "relocate_host_folder", "delete_host_folder":
		add("folder", "Full host folder path, e.g. Team/Web. Parent must exist.", &c.folder, false)
		if c.name == "relocate_host_folder" {
			add("destination", "Full new path including final folder name", &c.destination, false)
		}
	case "list_snippets":
		add("folder", "Exact folder, / for root. Omit to search all folders.", &c.folder, true)
		add("filter", "Case-insensitive substring of the snippet name", &c.filter, true)
		add("kind", "command or script", &c.snippetKind, true)
	case "rename_snippet_folder", "delete_snippet_folder":
		add("folder", "Exact existing snippet folder name, never root", &c.folder, false)
		if c.name == "rename_snippet_folder" {
			add("new_name", "New folder name, preserves all items", &c.destination, false)
		}
	case "create_snippet_folder":
		add("folder", "New snippet folder name", &c.folder, false)
	case "move_note":
		add("destination", "Full existing destination notebook/section path", &c.destination, false)
	case "rename_note":
		add("new_name", "New page title, up to 512 bytes", &c.destination, false)
	case "link_note_host", "unlink_note_host":
		add("host", "Exact saved host name", &c.host, false)
	case "move_snippet":
		add("destination", "Existing target snippet folder, / for root", &c.destination, false)
	case "rename_snippet":
		add("new_name", "New snippet name", &c.destination, false)
	}
	return args
}

// Use the same registry for provider schemas, text-only models and execution.
func assistantFunctions(p aiProvider) []any {
	var tools []any
	for _, name := range slices.Sorted(maps.Keys(assistantTools)) {
		if p.mobile && !mobileTool(name) {
			continue
		}
		t := assistantTools[name]
		props := map[string]any{}
		required := []string{}
		description := localize("en", t.label)
		call := assistantCall{name: name}
		for _, arg := range call.parameters() {
			if p.mobile && (arg.key == "transfer" || arg.key == "encoding") {
				continue
			}
			props[arg.key] = map[string]string{"type": "string", "description": arg.help}
			var choices []string
			switch arg.key {
			case "protocol":
				if p.mobile && name == "create_host" {
					choices = []string{"SSH", "SFTP"}
					arg.help = "SSH (default) or SFTP"
				} else if name == "list_hosts" || name == "move_hosts_to_folder" {
					choices = protocols
				}
			case "provider":
				choices = syncKinds
			case "kind":
				if name == "list_snippets" {
					choices = slices.Sorted(maps.Keys(chatSnippetKinds))
					if p.mobile {
						choices = []string{"command"}
					}
				} else {
					choices = slices.Sorted(maps.Keys(chatFileKinds))
				}
			case "sort":
				choices = slices.Sorted(maps.Keys(chatFileOrders))
			}
			if len(choices) > 0 {
				props[arg.key] = map[string]any{"type": "string", "description": arg.help, "enum": choices}
			}
			if !arg.optional {
				required = append(required, arg.key)
			}
		}
		if t.chain {
			props["more"] = map[string]string{"type": "boolean", "description": "Set true only if more steps are required after this action."}
		}
		switch name {
		case "backup_status":
			description = "Read active sync provider type, enabled backup categories, automatic sync, current operation and recent results in this app session. No credentials or paths."
		case "sync_now":
			description = "Run and report the result of the standard two-way merge with the currently enabled sync service, using the existing backup selection. Never forces overwrite."
		case "test_sync_service":
			description = "Test the active backup service and wait for success before continuing. Does not sync."
		case "export_backup":
			description = "Open the local encrypted backup export. User chooses password and file locally."
		case "restore_backup":
			description = "Prepare restoration from a local encrypted backup, with local file selection and final confirmation."
		case "restore_cloud_backup":
			description = "Prepare restoration from the active cloud service. Requires local confirmation before replacing local data."
		case "overwrite_cloud_backup":
			description = "Only for explicit replacement of the entire active cloud backup with selected local categories. Opens a destructive confirmation."
		case "recording_status":
			description = "Report whether the linked terminal is recording and elapsed seconds and byte count only."
		case "start_recording":
			description = "Open local save picker for the active linked terminal. Recording includes keyboard input and starts only after local file selection."
		case "stop_recording":
			description = "Stop recording the linked terminal and wait for the local save to complete."
		case "open_recording":
			description = "Open a local picker for terminal recording playback. Never reads recording content into chat."
		case "remote_directory":
			description = "Report the SSH file panel's current remote path only when explicitly requested. This can differ from the terminal working directory."
		case "enter_remote_folder":
			description = "Enter one visible child folder by exact name in the linked SSH file panel. No links or paths. Wait for the new listing before continuing."
		case "parent_remote_folder":
			description = "Go up one level in the linked SSH file panel when requested. Wait for the new listing."
		case "refresh_remote_files":
			description = "Reload the linked SSH file panel's current directory. Follow with list_remote_files if the user asks for its contents."
		case "list_remote_files":
			description = "Filter and rank all visible entries before returning up to 100 names, types and byte sizes. newest includes modification times in UTC. No contents or recursion."
		case "prepare_download":
			description = "Ask the user to choose a local folder to download one visible remote file or directory. Wait for completion. Never supply a local path."
		case "create_remote_folder":
			description = "Create one new folder in the current SSH file panel and wait for the result."
		case "rename_remote_file":
			description = "Rename one visible remote file or folder in place without overwriting. Wait for the result."
		case "delete_remote_file":
			description = "Delete one visible file or folder after mandatory local confirmation. Wait for the result and end the turn."
		case "prepare_retry":
			description = "Let the user select a retryable transfer and resolve any conflict locally. Wait for their decision and the result."
		case "open_session_files":
			description = "Open the linked SSH terminal's file browser. Does not read files into chat."
		case "open_transfer_queue":
			description = "Show the linked SSH session's existing transfer queue in SshSail."
		case "transfer_status":
			description = "Read counts by state, speed and active bytes for the linked SSH session. No file names. If UnknownSize is positive, do not infer an overall percent."
		case "prepare_upload", "prepare_folder_upload":
			kind := "file"
			if name == "prepare_folder_upload" {
				kind = "folder"
			}
			description = "Ask the user to choose a local " + kind + " for upload to the linked SSH session's current file panel directory. The user chooses and confirms locally. Wait for the result."
		case "resource_usage":
			description = "Read CPU %, load, memory, root disk space and throughput, network rates and uptime on the linked Linux, Windows or macOS terminal. No process list."
		case "top_processes":
			description = "Read up to five leading CPU and five leading resident memory consumers on the linked Linux, Windows or macOS terminal. CPU is percent of one logical core. Includes process names and PIDs, no arguments."
		case "create_host":
			description = "Save a new connection using only user-supplied connection details. Never accepts credentials or connects automatically."
		case "set_host_options":
			description = "Save only the requested keepalive, encoding or transfer settings for a disconnected host. Use edit_host for other changes."
		case "get_host_options":
			description = "Read the protocol, folder, port and applicable keepalive, encoding and transfer settings. No account details."
		case "list_sessions":
			description = "List terminal and remote desktop tabs with session IDs, state, active status and chat selection. Open only confirms the local process, connected confirms transport, not Telnet login."
		case "switch_session":
			description = "Switch the visible tab. Does not change the terminal linked to chat."
		case "unlink_chat_session":
			description = "Unlink the terminal from this conversation without closing or switching any tab."
		case "select_chat_session":
			description = "Link the requested CanLink terminal to chat. Use more=true to run further requested diagnostics on it in this turn."
		case "close_session":
			description = "Ask the user to confirm closing one open session."
		case "list_notes":
			description = "Find note titles and sections without reading content. Unfiltered results also include empty notebooks and sections. Optional filters combine."
		case "link_note_host":
			description = "Link one note to one saved host without changing any other associations."
		case "unlink_note_host":
			description = "Remove only the direct link between a note and a saved host. Host folder associations still apply."
		case "script_status":
			description = "Read the latest script panel state in this workspace, including exit code if known or batch counts. No script name, host details, input or output. Not specific to the linked terminal."
		case "open_script_panel":
			description = "Show the current or most recent script panel for local interaction or inspection. Does not start a script."
		case "prepare_snippet":
			description = "Request local review of a saved snippet on the linked active terminal. Wait for script completion or command submission. Submission cannot confirm shell execution."
		case "prepare_script_batch":
			description = "Open the host chooser to run a saved shell script in batch. User selects and confirms targets. Wait for final counts."
		case "open_host":
			description = "Open a saved host without changing the chat target. End the turn. Pass the user's full or partial name or address for local resolution."
		case "connect_chat_host":
			description = "Connect to a saved built-in SSH host and link this chat only after the shell opens. Use more=true for requested follow-up work such as checking memory or opening the file panel. Ambiguous matches prompt a local choice."
		case "restart_app":
			description = "Restart SshSail itself now. Closes local sessions. Never restart a host or a service."
		case "set_preferences":
			description = "Save and apply SshSail settings. Include only fields explicitly requested by the user. For black or dark mode use theme dark, white or light mode use theme light."
			if p.mobile {
				description = "Apply a terminal color palette. Use SshSail to restore the default."
			}
			for key, opt := range preferenceTools() {
				if p.mobile && key != "terminal_palette" {
					continue
				}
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
			if p.mobile {
				description = "Read the terminal color palette."
			}
		case "list_hosts":
			description = "Find saved host names, protocols and folders without reading addresses or credentials."
		case "move_hosts_to_folder":
			description = "Move all matching direct members of one folder to another, after local preview and confirmation. No subfolders. Ends the turn."
		case "delete_host_folder":
			description = "Remove the folder tree after confirmation. All hosts move to the parent, and folder links to notes are removed."
		case "delete_host":
			description = "Delete a saved host by exact name after local confirmation."
		case "move_host":
			description = "Ask the user to choose the target folder locally. Wait for confirmation."
		case "delete_snippet_folder":
			description = "Delete an empty snippet folder after local confirmation. Never removes its contents."
		case "delete_snippet":
			description = "Delete one saved snippet after local confirmation."
		case "new_host", "new_snippet", "edit_host", "edit_snippet":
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

func (p aiProvider) textToolHistory(history []chatTurn) []chatTurn {
	var text strings.Builder
	text.WriteString(history[0].Content)
	text.WriteString(` For a tool call, return only one JSON object {"sshsail_tool":"name"} with arguments in the same object. Use strings for all arguments except boolean more. Example: {"sshsail_tool":"create_host","host":"Lab","address":"lab.example","port":"2222","keepalive":"30"}. Available tools: `)
	for _, name := range slices.Sorted(maps.Keys(assistantTools)) {
		if p.mobile && !mobileTool(name) {
			continue
		}
		text.WriteString(name)
		t := assistantTools[name]
		call := assistantCall{name: name}
		var args []string
		for _, arg := range call.parameters() {
			if p.mobile && (arg.key == "transfer" || arg.key == "encoding") {
				continue
			}
			key := arg.key
			if arg.optional {
				key += "?"
			}
			args = append(args, key)
		}
		if len(args) > 0 {
			text.WriteString("(" + strings.Join(args, ",") + ")")
		}
		if t.chain {
			text.WriteString("[more?]")
		}
		text.WriteString(" ")
	}
	if p.mobile {
		text.WriteString("For set_preferences use terminal_palette only. Allowed values: " + strings.Join(slices.Sorted(maps.Keys(preferenceTools()["terminal_palette"].options)), ", "))
	} else {
		text.WriteString(`For set_preferences include only requested keys, e.g. {"sshsail_tool":"set_preferences","theme":"dark"}. Allowed values: `)
		for _, key := range slices.Sorted(maps.Keys(preferenceTools())) {
			choices, _ := json.Marshal(preferenceTools()[key].options)
			text.WriteString(key + "=" + string(choices) + " ")
		}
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
	Status     string
	StopReason string            `json:"stop_reason"`
	Incomplete incompleteDetails `json:"incomplete_details"`
	Error      json.RawMessage
	Usage      apiUsage
	Output     []struct {
		Type, Name, Arguments string
		Content               []modelContent
	}
	Choices []struct {
		Finish  string `json:"finish_reason"`
		Message struct {
			Content string
			Calls   []struct{ Function modelFunction } `json:"tool_calls"`
		}
	}
	Content []modelContent
}

func (r modelReply) finishError() error {
	if len(r.Error) > 0 && string(r.Error) != "null" {
		return errStreamInterrupted
	}
	reason := r.StopReason
	if len(r.Choices) > 0 {
		reason = r.Choices[0].Finish
	}
	if r.Incomplete.Reason != "" {
		reason = r.Incomplete.Reason
	}
	return modelFinishError(r.Status, reason)
}

// Some gateways return several tool calls even when parallel calls are disabled.
// Validate the entire response before asking for access or reading any data.
func (r modelReply) toolRequests(route string) ([]assistantCall, error) {
	invalid := errors.New("助手请求了不支持的工具")
	var calls []modelFunction
	if len(r.Choices) > 0 {
		for _, c := range r.Choices[0].Message.Calls {
			if route != "/chat/completions" {
				return nil, invalid
			}
			calls = append(calls, c.Function)
		}
	}
	for _, o := range r.Output {
		if o.Type == "function_call" {
			if route != "/responses" {
				return nil, invalid
			}
			calls = append(calls, modelFunction{o.Name, o.Arguments})
		}
	}
	for _, part := range r.Content {
		if part.Type == "tool_use" {
			if route != "/messages" {
				return nil, invalid
			}
			calls = append(calls, modelFunction{part.Name, string(part.Input)})
		}
	}
	if len(calls) == 0 {
		return nil, nil
	}
	batchErr := errors.New("一次最多查询8项不同内容，修改操作请逐步执行")
	if len(calls) > 8 {
		return nil, batchErr
	}
	seen := make(map[string]bool)
	result := make([]assistantCall, 0, len(calls))
	for _, f := range calls {
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(f.Arguments), &fields) != nil || fields == nil || fields["sshsail_tool"] != nil {
			return nil, invalid
		}
		call, err := parseToolFields(f.Name, fields)
		if err != nil {
			return nil, err
		}
		if len(calls) > 1 {
			key := call.observationKey()
			if assistantTools[call.name].action || seen[key] {
				return nil, batchErr
			}
			seen[key] = true
		}
		result = append(result, call)
	}
	return result, nil
}
