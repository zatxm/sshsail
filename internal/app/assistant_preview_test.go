package app

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestChatPreviewMatchesOutboundContext(t *testing.T) {
	a := &workspace{aiChat: []chatTurn{
		{Role: "user", Content: "API-KEY=secret-one", Images: []chatImage{{Name: "old.png", MIME: "image/png", Base64: "old-pixels"}}},
		{Role: "assistant", Content: "Authorization: Basic secret-two", Notice: "local notice"},
	}, aiReferences: []chatReference{{label: "@note:demo", body: "Token=secret-three"}}}
	hist, turns, err := a.prepareChat("Please check password=secret-four", nil, true)
	if err != nil || len(turns) != 3 || len(hist) != 3 {
		t.Fatal(err)
	}
	for _, p := range []aiProvider{{Kind: "OpenAI"}, {Kind: "OpenAI", Format: "Responses"}, {Kind: "Anthropic"}} {
		raw, err := json.Marshal(chatMessages(turns, p))
		if err != nil || strings.Contains(string(raw), "secret-") || strings.Contains(string(raw), "local notice") || !strings.Contains(string(raw), "old-pixels") || !strings.Contains(string(raw), "@note:demo") {
			t.Error("outgoing context differs from preview", p.Kind, p.Format)
		}
	}
	if !strings.Contains(hist[0].Content, "secret-one") || !strings.Contains(a.aiChat[1].Content, "secret-two") || strings.Contains(hist[2].Content, "secret-three") || strings.Contains(hist[2].Content, "Referenced content") {
		t.Fatal("preview rewrote history or included the reference body")
	}
	a.cfg.AI.ShowSecrets = true
	_, explicit, err := a.prepareChat("ok", nil, true)
	if err != nil || !strings.Contains(explicit[0].Content, "secret-one") || !strings.Contains(explicit[2].Content, "secret-three") {
		t.Fatal("lost original text")
	}
	history, isolated, err := a.prepareChat("new subject", nil, false)
	if err != nil || len(isolated) != 1 || len(isolated[0].Images) != 0 || !isolated[0].ContextStart {
		t.Fatal("old messages in new context")
	}
	raw, err := json.Marshal(savedChat{Turns: append(history, chatTurn{Role: "assistant", Content: "reply"})})
	if err != nil {
		t.Fatal(err)
	}
	var saved savedChat
	if err = json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	a.aiChat = saved.Turns
	_, again, err := a.prepareChat("follow up", nil, true)
	if err != nil || len(again) != 3 || !strings.Contains(again[0].Content, "new subject") {
		t.Fatal("reopened history crossed context boundary")
	}
}

func TestChatPreviewUI(t *testing.T) {
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	p := aiProvider{ID: "demo", Endpoint: "https://fixture.invalid/v1", Name: "Example", Kind: "OpenAI", Model: "demo"}
	a.cfg.Providers = []aiProvider{p}
	a.build()
	a.resumeChat(savedChat{Provider: "missing", Model: "retired", Turns: []chatTurn{{Role: "user", Content: "password=private"}, {Role: "assistant", Content: "older reply"}}})
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 850, Height: 650, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	frame := func() {
		for range 3 {
			view.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
	}
	frame()
	if a.aiPanePage != "chat" || a.aiProviderID != p.ID || !a.differentChatSource(p.chatSource()) || h.node("附带之前的对话和图片").ID == 0 {
		t.Fatal("unavailable original provider did not offer a safe way to continue")
	}
	_, turns, err := a.prepareChat("sample question", []chatImage{{Name: "test.png", Base64: "private pixels"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	a.showDialog(a.chatPreview(p, turns), nil)
	frame()
	for _, label := range []string{"已开启文本脱敏", "历史消息2条 · 图片1张", "图片 · test.png", "sample question", "预览消息"} {
		if h.node(label).ID == 0 {
			t.Error("missing preview element", label)
		}
	}
	view.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("预览消息").ID, Action: "select", Text: "0"})
	frame()
	if h.node("password=[redacted]").ID == 0 || h.node("password=private").ID != 0 {
		t.Error("preview not masked")
	}
	if a.aiCancel != nil || len(a.aiChat) != 2 {
		t.Error("preview started a request or modified history")
	}
}

func TestChatPreviewPagingAndDestination(t *testing.T) {
	text := strings.Repeat("字符串😀hello\n", 8192)
	parts := chatPreviewPages(text)
	if len(parts) < 2 || strings.Join(parts, "") != text {
		t.Fatal("lost page content")
	}
	for _, v := range parts {
		if !utf8.ValidString(v) || len(v) > 4096 {
			t.Fatal("invalid text page")
		}
	}
	p := aiProvider{ID: "one", Kind: "OpenAI", Endpoint: "https://example.invalid/v1", Model: "first"}
	original := p.chatSource()
	p.Model = "next"
	if p.chatSource() != original {
		t.Error("model change lost conversation")
	}
	p.Endpoint = "https://other.invalid/v1"
	if p.chatSource() == original {
		t.Error("endpoint change ignored")
	}
}
