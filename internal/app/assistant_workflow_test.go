package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestAppMultiStepActions(t *testing.T) {
	previous := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previous })
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.build()
	h := ui.NewDocumentTester(a.doc, 1080, 720)
	defer h.Close()
	a.cfg.Hosts = []Profile{{Name: "test-db", Address: "example.org", Protocol: "SSH", Port: 22}}
	a.cfg.HostGroups = []string{"开发"}
	if err := saveSettings(a.cfg); err != nil {
		t.Fatal(err)
	}
	requests := []string{
		`{"sshsail_tool":"list_host_folders"}`,
		`{"sshsail_tool":"move_host_to_folder","host":"test-db","folder":"开发","more":true}`,
		`{"sshsail_tool":"set_preferences","line_spacing":"1.4","column_spacing":"1.2","text_blink":"never","more":true}`,
		`{"sshsail_tool":"create_note","title":"变更","content":"已移动主机","more":true}`,
		`{"sshsail_tool":"open_note","title":"变更","more":true}`,
		`{"sshsail_tool":"append_note","title":"变更","content":"测试\nTOKEN=private"}`,
	}
	i, asked := 0, 0
	req := func(_ context.Context, turns []chatTurn, _ *tokenUsage) (string, error) {
		if i >= len(requests) {
			t.Fatal("extra request")
		}
		msg := turns[len(turns)-1].Content
		if i > 0 && !strings.Contains(msg, "开发") || i > 1 && !strings.Contains(msg, "completed_actions") || i > 3 && !strings.Contains(msg, "1.4") {
			t.Fatal(msg)
		}
		i++
		return requests[i-1], nil
	}
	prompt := []chatTurn{{Role: "user", Content: "移动主机，调整间距，记录并打开笔记"}}
	out, err := runAppChat(t.Context(), prompt, aiPrefs{Permission: autoReview}, req, func(c assistantCall) error { asked++; return nil }, a.runAssistantAction, &tokenUsage{})
	if err != nil || asked != 6 || i != 6 || !strings.Contains(out, "变更") || strings.Contains(out, "private") || strings.Count(out, "\n") != 4 {
		t.Fatal(out, err, asked, i)
	}
	h.Step()
	s, err := loadSettings()
	if err != nil || s.Hosts[0].Group != "开发" || s.Terminal.LineSpacing != 14 || s.Terminal.ColumnSpacing != 12 || s.Terminal.TextBlink != "never" {
		t.Fatal("saved settings", err)
	}
	if !a.notebookVisible() || a.notes.canvas.page.text() != "已移动主机\n测试\nTOKEN=private" {
		t.Fatal("editor did not refresh")
	}
	list, err := a.runAssistantAction(assistantCall{name: "list_notes"})
	if err != nil || !strings.Contains(list, "变更") || strings.Contains(list, "已移动主机") {
		t.Fatal(list, err)
	}
	text, err := a.runAssistantAction(assistantCall{name: "read_note", noteTitle: "变更"})
	if err != nil || !strings.Contains(text, "测试") || strings.Contains(text, "private") {
		t.Fatal(text, err)
	}
	for _, raw := range []string{requests[3], `{"sshsail_tool":"move_host_to_folder","host":"test","folder":"开发"}`, `{"sshsail_tool":"move_host_to_folder","host":"test-db","folder":"missing"}`} {
		c, err := parseAssistantCall(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = a.runAssistantAction(c); err == nil {
			t.Fatal("unexpected success", raw)
		}
	}
	if _, err := a.runAssistantAction(assistantCall{name: "move_host_to_folder", host: "test-db", folder: "/"}); err != nil || a.cfg.Hosts[0].Group != "" {
		t.Fatal("root folder", err)
	}
}

func TestAssistantNoteResolution(t *testing.T) {
	previous := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = previous })
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.build()
	h := ui.NewDocumentTester(a.doc, 1080, 720)
	defer h.Close()
	n := a.loadNotes()
	if err := n.applyLibraryEdit(func(l *noteLibrary) error { l.Folders = []string{"book", "book/a", "book/b"}; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"book/a", "book/b"} {
		if _, err := a.runAssistantAction(assistantCall{name: "create_note", folder: folder, noteTitle: "test", content: folder}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.runAssistantAction(assistantCall{name: "append_note", noteTitle: "test", content: "bad"}); err == nil {
		t.Fatal("ambiguous write")
	}
	if _, err := a.runAssistantAction(assistantCall{name: "append_note", folder: "book/b", noteTitle: "test", content: "ok"}); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{"book/a": "book/a", "book/b": "book/b\nok"} {
		got, err := a.runAssistantAction(assistantCall{name: "read_note", folder: folder, noteTitle: "test"})
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	if a.notes != nil {
		t.Fatal("idle notes were retained")
	}
	page := notebookPage{Blocks: []notebookBlock{{ID: strings.Repeat("A", 26), Kind: "code", Text: "foo", Width: 240, Height: 90, X: 120, Y: 88}}}
	page.appendPlainText("bar")
	page.appendPlainText("baz")
	if err := page.validate(); err != nil || page.text() != "foo\nbar\nbaz" || page.Blocks[0].X != 120 || page.Blocks[0].Items[0].Kind != "code" {
		t.Fatal(page, err)
	}
}

func TestAssistantStopAfterPartialSuccess(t *testing.T) {
	for _, reason := range []string{"cancel", "limit", "duplicate"} {
		t.Run(reason, func(t *testing.T) {
			prefs := aiPrefs{}
			if reason == "limit" {
				prefs.MaxSteps = new(1)
			}
			calls, asks, runs := 0, 0, 0
			req := func(context.Context, []chatTurn, *tokenUsage) (string, error) {
				calls++
				if calls == 1 {
					return `{"sshsail_tool":"append_note","title":"abc","content":"abc","more":true}`, nil
				}
				if reason == "duplicate" {
					return `{"sshsail_tool":"append_note","content":"abc","title":"abc"}`, nil
				}
				return `{"sshsail_tool":"open_toolbox"}`, nil
			}
			confirm := func(c assistantCall) error {
				asks++
				if asks > 1 {
					return context.Canceled
				}
				return nil
			}
			run := func(c assistantCall) (string, error) { runs++; return "first done", nil }
			got, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "task"}}, prefs, req, confirm, run, &tokenUsage{})
			if got != "first done" || runs != 1 || err == nil || errors.Is(err, context.Canceled) != (reason == "cancel") {
				t.Fatal(got, err, runs)
			}
			var step *appStepError
			if !errors.As(err, &step) || step.step != 2 || step.tool == "" {
				t.Fatalf("missing failed step: %#v", err)
			}
			message, stopped := (&workspace{}).chatFailure(err)
			if !strings.Contains(message, "第2步") || strings.Contains(message, "abc") || stopped != (reason == "cancel") {
				t.Fatal(message)
			}

		})
	}
}

func TestAssistantActionArguments(t *testing.T) {
	for _, s := range []string{
		`{"sshsail_tool":"open_host","host":"db","more":true}`,
		`{"sshsail_tool":"restart_app","more":true}`,
		`{"sshsail_tool":"set_preferences","more":true}`,
		`{"sshsail_tool":"open_general","more":"true"}`,
		`{"sshsail_tool":"read_note","title":"x","content":"bad"}`,
		`{"sshsail_tool":"append_note","title":"x","content":"bad","folder":"../b"}`,
		`{"sshsail_tool":"create_note","title":"test"}`,
		`{"sshsail_tool":"move_host_to_folder","host":"x"}`,
	} {
		if _, err := parseAssistantCall(s); err == nil {
			t.Fatal(s)
		}
	}
	for _, p := range []aiProvider{{Kind: "OpenAI"}, {Kind: "OpenAI", Format: "Responses"}, {Kind: "Anthropic"}} {
		raw, _ := json.Marshal(assistantFunctions(p))
		for _, key := range []string{`"title"`, `"content"`, `"folder"`, `"more"`, `"line_spacing"`, `"append_note"`} {
			if !strings.Contains(string(raw), key) {
				t.Fatal(key)
			}
		}
	}
}

func TestAssistantProviderContinuation(t *testing.T) {
	for _, p := range []aiProvider{{Kind: "OpenAI", Format: "Chat Completions"}, {Kind: "OpenAI", Format: "Responses"}, {Kind: "Anthropic"}} {
		t.Run(p.Kind+p.Format, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil || !strings.Contains(string(raw), "save and open") || strings.Contains(string(raw), "private note body") {
					t.Error("lost prompt or resent write payload", err)
				}
				name, args := "create_note", map[string]any{"title": "memo", "content": "private note body", "more": true}
				if strings.Contains(string(raw), "created memo") {
					var body struct{ Messages, Input []chatTurn }
					if err := json.Unmarshal(raw, &body); err != nil {
						t.Error(err)
						return
					}
					turns := append(body.Messages, body.Input...)
					n := len(turns)
					if n < 3 || turns[n-3].Content != "save and open" ||
						turns[n-2].Role != "assistant" || !strings.Contains(turns[n-2].Content, "create_note") ||
						turns[n-1].Role != "user" || !strings.Contains(turns[n-1].Content, "created memo") ||
						strings.Contains(turns[n-1].Content, "save and open") {
						t.Error("expected the original request, completed tool and result as separate turns")
					}
					name, args = "open_note", map[string]any{"title": "memo"}
				}
				data, _ := json.Marshal(args)
				var reply any
				switch r.URL.Path {
				case "/v1/messages":
					reply = map[string]any{"content": []any{map[string]any{"type": "tool_use", "name": name, "input": args}}}
				case "/responses":
					reply = map[string]any{"output": []any{map[string]any{"type": "function_call", "name": name, "arguments": string(data)}}}
				case "/chat/completions":
					call := map[string]any{"type": "function", "function": modelFunction{name, string(data)}}
					reply = map[string]any{"choices": []any{map[string]any{"message": map[string]any{"tool_calls": []any{call}}}}}
				default:
					t.Error(r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(reply)
			}))
			defer server.Close()
			p.Endpoint, p.Model = server.URL, "test"
			request := p.appRequest("")
			run := func(c assistantCall) (string, error) {
				if c.name == "create_note" && c.content == "private note body" {
					return "created memo", nil
				}
				if c.name == "open_note" && c.noteTitle == "memo" {
					return "opened memo", nil
				}
				return "", errors.New("unexpected call")
			}
			answer, err := (&chatBinding{}).runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "save and open"}}, aiPrefs{Permission: allowAll}, request, nil, run, &tokenUsage{})
			if err != nil || answer != "created memo\nopened memo" {
				t.Fatal(answer, err)
			}
		})
	}
}
