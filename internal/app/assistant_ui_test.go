package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestProviderFormScrollbar(t *testing.T) {
	for _, scale := range []float32{1, 1.5} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			a := &workspace{w: &fego.Window{}}
			a.cfg.Providers = []aiProvider{{Kind: "OpenAI", Name: "Example"}}
			a.build()
			h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: int(1080 * scale), Height: int(640 * scale), Scale: scale}}
			view := a.doc.Mount(h)
			defer view.Close()
			paint := func() { view.Event(fego.Event{Kind: fego.Paint}) }
			for _, index := range []int{-1, 0} {
				a.modelForm(index)
				paint()
				save := h.node("保存").Bounds
				checkField := func(label string) {
					t.Helper()
					field := h.node(label).Bounds
					if field.Empty() || save.Max.X-field.Max.X < int(12*scale) {
						t.Fatalf("%s needs clearance for the scrollbar: field %v, footer %v", label, field, save)
					}
				}
				checkField("名称")
				checkField("请求格式")
				name := h.node("名称").Bounds
				x := float32(save.Max.X) - 4*scale
				top, bottom := float32(name.Min.Y+2), float32(save.Min.Y)-8*scale
				view.Event(fego.Event{Kind: fego.PointerDown, X: x, Y: top, Button: 1})
				view.Event(fego.Event{Kind: fego.PointerMove, X: x, Y: bottom})
				view.Event(fego.Event{Kind: fego.PointerUp, X: x, Y: bottom, Button: 1})
				paint()
				checkField("API密钥")
				if h.node("保存").Bounds != save {
					t.Fatal("scrolling moved the dialog actions")
				}
				a.doc.CloseDialog()
			}
		})
	}
}

func TestAssistantEntriesFollowSavedProviders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveSettings(Settings{}); err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	a.settings()
	a.aiSettings()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 720, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		v.Event(fego.Event{Kind: fego.Paint})
		a.layoutAssistant()
		v.Event(fego.Event{Kind: fego.Paint})
	}
	frame()
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	enter := func(disabled bool) {
		t.Helper()
		for _, label := range []string{"AI", "打开AI"} {
			n := h.node(label)
			if n.ID == 0 || n.Role == "text" || n.Disabled != disabled {
				t.Fatalf("%s disabled=%v, want %v (%s)", label, n.Disabled, disabled, n.Role)
			}
			if disabled {
				act(label, "press", "")
				if a.aiPaneOpen {
					t.Fatal("unconfigured entry opened chat")
				}
			}
		}
	}
	// The icons are drawn on canvases. Disabling just the hit target does not dim the glyph.
	ink := func(label string) uint8 {
		box := h.node(label).Bounds.Inset(7)
		frame := h.Snapshot()
		darkest := uint8(255)
		for y := box.Min.Y; y < box.Max.Y; y++ {
			for x := box.Min.X; x < box.Max.X; x++ {
				darkest = min(darkest, frame.RGBAAt(x, y).R)
			}
		}
		return darkest
	}
	enter(true)
	railGray, settingsGray := ink("AI"), ink("打开AI")
	act("添加服务商", "press", "")
	act("服务商", "select", "9")
	if h.node("CLI可执行文件").ID == 0 || h.node("服务地址").ID != 0 {
		t.Fatal("CLI fields")
	}
	act("保存", "press", "")
	if len(a.cfg.Providers) != 1 || a.cfg.Providers[0].Kind != "Claude Code" {
		t.Fatal("provider not saved")
	}
	enter(false)
	if ink("AI") >= railGray || ink("打开AI") >= settingsGray {
		t.Fatal("both icons must visibly darken when enabled in the light theme")
	}
	leftWidth := a.body.Bounds().W
	act("打开AI", "press", "")
	if !a.aiPaneOpen || a.page != "ai-settings" || a.aiPane.Bounds().X < a.body.Bounds().X+a.body.Bounds().W-1 || a.body.Bounds().W >= leftWidth {
		t.Fatalf("side by side: workspace %v, chat %v", a.body.Bounds(), a.aiPane.Bounds())
	}
	act("问题", "setValue", "draft")
	before := h.node("问题").ID
	if h.node("保存").ID != 0 {
		t.Fatal("manual save visible with automatic saving enabled")
	}
	cfg := a.cfg
	off := false
	cfg.AI.KeepHistory = &off
	a.applyPreferences(cfg)
	frame()
	if n := h.node("保存"); n.ID == 0 || !n.Disabled {
		t.Fatal("empty conversation must show a disabled save button in manual mode")
	}
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.aiCancel = cancel
	cfg.AI.KeepHistory = nil
	a.applyPreferences(cfg)
	frame()
	if h.node("保存").ID != 0 || ctx.Err() != nil || h.node("问题").ID != before || a.aiDraft != "draft" {
		t.Fatal("changing save mode must preserve the active request and draft")
	}
	a.aiCancel = nil
	act("AI", "press", "")
	if h.node("问题").ID != before || a.aiDraft != "draft" {
		t.Fatal("repeated entry rebuilt conversation")
	}
	act("关闭AI", "press", "")
	if a.aiPaneOpen || a.body.Bounds().W != leftWidth {
		t.Fatal("workspace width did not recover")
	}
	act("AI", "press", "")
	if a.aiDraft != "draft" || !a.aiPaneOpen {
		t.Fatal("rail lost conversation")
	}
	act("更多", "press", "")
	act("删除", "press", "")
	act("确定", "press", "")
	if len(a.cfg.Providers) != 0 || a.aiPaneOpen {
		t.Fatal("deleting last provider left the chat open")
	}
	enter(true)
	if h.node("添加服务商").Disabled {
		t.Fatal("provider setup must stay available")
	}
}

func TestAssistantHistoryPaging(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveSettings(Settings{}); err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	a.settings()
	a.savedChats()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 1250, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	paint()
	if h.node("暂无记录").ID == 0 || h.node("Pagination").ID != 0 {
		t.Fatal("empty conversation history")
	}
	if err := editChats(func([]savedChat) ([]savedChat, error) {
		var chats []savedChat
		for i := range 13 {
			id := fmt.Sprintf("chat-%02d", i)
			chats = append(chats, savedChat{ID: id, Title: id, Updated: time.Unix(int64(i), 0)})
		}
		return append(chats, savedChat{ID: "gen", Title: "general-only", GeneralChat: true}, savedChat{ID: "cli", Title: "cli-only", ZCode: &zCodeSelection{}}), nil
	}); err != nil {
		t.Fatal(err)
	}
	a.savedChats()
	paint()
	if h.node("chat-12").ID == 0 || h.node("chat-00").ID != 0 || h.node("Pagination").ID == 0 {
		t.Fatal("first page in descending order")
	}
	checkRight := func() {
		t.Helper()
		bar, counts := h.node("Pagination").Bounds, h.node("2 pages, 13 records").Bounds
		if counts.Empty() || counts.Max.X < bar.Max.X-1 || counts.Max.X > bar.Max.X+1 {
			t.Fatalf("pagination counts %v must end at the list edge %v", counts, bar)
		}
	}
	checkRight()
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("Next page").ID, Action: "press"})
	paint()
	if h.node("chat-00").ID == 0 || h.node("chat-12").ID != 0 {
		t.Fatal("last page of history")
	}
	for _, label := range []string{"ZCode", "通用", "App"} {
		mode := h.node(label)
		if mode.ID == 0 {
			t.Fatal("missing history tab", label)
		}
		b := mode.Bounds
		h.Click(float32(b.Min.X+b.Dx()/2), float32(b.Min.Y+b.Dy()/2))
		paint()
		if (h.node("chat-12").ID != 0) != (label == "App") || (h.node("general-only").ID != 0) != (label == "通用") || (h.node("cli-only").ID != 0) != (label == "ZCode") {
			t.Fatal("wrong history group", label)
		}
	}

}

func TestEditProviderRestoresProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	p := aiProvider{ID: "fixture", Name: "Office", Kind: "OpenAI", Endpoint: "https://api.openai.com/v1", Format: "Responses", AuthHeader: "x-api-key", Model: "saved-model", ModelsURL: "https://api.openai.com/v1/models", UseProxy: true, KeyRef: "saved-reference"}
	if err := keyring.Set(credentialsService, p.KeyRef, "fixture-key"); err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, cfg: Settings{ProxyURL: "socks5://localhost:1090", Providers: []aiProvider{p}}}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1020, Height: 840, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	a.modelForm(0)
	v.Event(fego.Event{Kind: fego.Paint})
	for label, want := range map[string]string{"服务商": "OpenAI", "名称": p.Name, "服务地址": p.Endpoint, "请求格式": p.Format, "模型列表地址": p.ModelsURL} {
		if n := h.node(label); n.ID == 0 || n.Value != want {
			t.Fatalf("%s: got %q, want %q", label, n.Value, want)
		}
	}
	if h.node("认证方式").ID != 0 || h.node("API密钥").Value != strings.Repeat("•", len("fixture-key")) {
		t.Fatal("saved key must start masked")
	}
	toggle := func(label string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatal("missing key visibility button", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
		v.Event(fego.Event{Kind: fego.Paint})
	}
	toggle("显示API密钥")
	if h.node("API密钥").Value != "fixture-key" {
		t.Fatal("saved key not revealed")
	}
	toggle("隐藏API密钥")
	if h.node("API密钥").Value == "fixture-key" {
		t.Fatal("key not hidden")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("保存").ID, Action: "press"})
	got, err := loadSettings()
	if err != nil || len(got.Providers) != 1 {
		t.Fatal("provider save failed", err)
	}
	stored := got.Providers[0]
	if stored.KeyRef != p.KeyRef || stored.Model != p.Model || stored.UseProxy != p.UseProxy || stored.ModelsURL != p.ModelsURL || stored.AuthHeader != "Bearer" || stored.Preset != "OpenAI" {
		t.Fatal("unchanged preset fields or credential reference were lost")
	}
	a.modelForm(0)
	act := func(label, action, value string) {
		t.Helper()
		v.Event(fego.Event{Kind: fego.Paint})
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		v.Event(fego.Event{Kind: fego.Paint})
	}
	act("服务地址", "setValue", "https://gateway.example/v1")
	if h.node("API密钥").Value != "" {
		t.Fatal("saved key followed a changed endpoint")
	}
	act("服务地址", "setValue", p.Endpoint)
	toggle("显示API密钥")
	if h.node("API密钥").Value != "fixture-key" {
		t.Fatal("original provider key not restored")
	}
	act("服务商", "select", "0")
	if h.node("API密钥").Value != "" {
		t.Fatal("saved key followed a changed provider")
	}
	act("API密钥", "setValue", "claude-fixture")
	act("保存", "press", "")
	changed := a.cfg.Providers[0]
	actual, err := providerKey(changed)
	if err != nil || actual != "claude-fixture" || changed.KeyRef == p.KeyRef || changed.Kind != "Anthropic" || changed.AuthHeader == "Bearer" {
		t.Fatal("provider credential or authentication method not updated")
	}
	a.modelForm(0)
	act("API密钥", "setValue", "")
	act("保存", "press", "")
	if a.cfg.Providers[0].KeyRef != "" {
		t.Fatal("clearing the stored key failed")
	}
}

func TestAIProviderListDefaultsPagingAndSteps(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{w: &fego.Window{}}
	a.build()
	a.aiSettings()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1060, Height: 1150, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	find := func(label, role string) fego.AccessNode {
		for _, n := range h.nodes {
			if n.Label == label && (role == "" || role == n.Role) {
				return n
			}
		}
		return fego.AccessNode{}
	}
	act := func(label, role, action, val string) {
		t.Helper()
		n := find(label, role)
		if n.ID == 0 {
			t.Fatalf("missing %s (%s)", label, role)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: val})
		frame()
	}
	frame()
	if h.node("暂无记录").ID == 0 || h.node("Pagination").ID != 0 {
		t.Fatal("empty provider list")
	}
	steps := find("工具调用上限", "input")
	if steps.Value != "30" || find("权限", "button").Bounds.Dx() != steps.Bounds.Dx() || find("终端上下文行数", "button").Bounds.Dx() != steps.Bounds.Dx() {
		t.Fatalf("step or control geometry: %v, permission %v, select %v", steps, find("权限", "button").Bounds, find("终端上下文行数", "button").Bounds)
	}
	for _, n := range []int{0, 1000} {
		act("工具调用上限", steps.Role, "setValue", fmt.Sprint(n))
		if a.cfg.AI.stepLimit() != n {
			t.Fatal("valid tool limit rejected", n)
		}
	}
	if got := find("附件大小上限（MiB）", "button").Value; got != "2" {
		t.Fatal("initial attachment size", got)
	}
	act("附件大小上限（MiB）", "button", "select", "4")
	if a.cfg.AI.attachmentLimit() != 10 {
		t.Fatal("10 MiB limit not saved")
	}
	act("权限", "button", "select", "1")
	if a.cfg.AI.permission() != autoReview {
		t.Fatal("permission not saved")
	}
	act("工具调用上限", steps.Role, "setValue", "42")
	act("工具调用上限", steps.Role, "setValue", "1001")
	if a.cfg.AI.stepLimit() != 42 || h.node("请输入0到1000的整数").ID == 0 {
		t.Fatal("step validation")
	}
	for i := 1; i <= 9; i++ {
		id := fmt.Sprintf("p%d", i)
		a.cfg.Providers = append(a.cfg.Providers, aiProvider{ID: id, Name: id, Kind: "OpenAI", Endpoint: "https://example.test/v1", Model: "model-" + id, Models: []string{"another-model", "model-" + id}})
	}
	a.aiSettings()
	frame()
	if h.node("默认").ID == 0 || h.node("p9").ID != 0 {
		t.Fatal("initial default and pagination")
	}
	act("更多", "group", "press", "")
	if !h.node("设置默认").Disabled {
		t.Fatal("default provider can be selected again")
	}
	v.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
	frame()
	act("Next page", "button", "press", "")
	if h.node("p9").ID == 0 || h.node("默认模型：model-p9").ID == 0 {
		t.Fatal("missing provider details")
	}
	act("更多", "group", "press", "")
	act("设置默认", "button", "press", "")
	if a.cfg.AI.DefaultProvider != "p9" || h.node("默认").ID == 0 {
		t.Fatal("new default or page lost")
	}
	act("更多", "group", "press", "")
	act("删除", "button", "press", "")
	act("确定", "button", "press", "")
	if a.aiProviderPage != 1 || len(a.cfg.Providers) != 8 || a.cfg.AI.DefaultProvider != "p1" {
		t.Fatal("deletion did not update default and page")
	}
	copied := a.cfg
	copied.Providers = slices.Clone(copied.Providers)
	for i := range copied.Providers {
		copied.Providers[i].Disabled = true
	}
	a.applyPreferences(copied)
	frame()
	if !h.node("AI").Disabled || !h.node("打开AI").Disabled {
		t.Fatal("all providers disabled")
	}
}

func TestAIModelIDValidation(t *testing.T) {
	for _, id := range []string{"", " ", " leading", "trailing ", "a\tb", "a\nb", "a\x00b", "a\u2028b", "a\u202eb", strings.Repeat("a", 257)} {
		if validModelName(id) {
			t.Fatalf("accepted invalid model ID %q", id)
		}
	}
	for _, id := range []string{"Apex Atlas", "模型  2", strings.Repeat("a", 256)} {
		if !validModelName(id) {
			t.Fatalf("rejected model ID %q", id)
		}
	}
}

func TestAIModelCatalogControls(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := aiProvider{ID: "fixture", Name: "Fixture", Kind: "OpenAI", Model: "alpha", Models: []string{"alpha", "beta"}}
	a := &workspace{w: &fego.Window{}, ctx: context.Background(), cfg: Settings{Providers: []aiProvider{p}}}
	a.build()
	a.modelCatalog(p.ID)
	defer func() { a.modelCancel() }()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1020, Height: 840, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	action := func(label, verb, text string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: verb, Text: text})
		paint()
	}
	press := func(label string) { action(label, "press", "") }
	paint()
	search, sort, enabled := h.node("搜索模型").Bounds, h.node("排序").Bounds, h.node("只显示已启用").Bounds
	if search.Empty() || search.Min.Y != sort.Min.Y || search.Max.Y != sort.Max.Y || search.Min.Y+search.Max.Y != enabled.Min.Y+enabled.Max.Y {
		t.Fatalf("misaligned filters: %v, %v, %v", search, sort, enabled)
	}
	add, batch := h.node("添加模型").Bounds, h.node("测试全部模型").Bounds
	if add.Empty() || add.Min.X <= batch.Max.X || add.Min.Y != batch.Min.Y || h.node("模型ID").ID != 0 || h.node("推理强度").ID != 0 {
		t.Fatal("model actions outside the toolbar or more menu")
	}
	press("添加模型")
	action("模型ID", "setValue", "alpha")
	press("保存")
	if h.node("模型已存在").ID == 0 {
		t.Fatal("duplicate model accepted")
	}
	action("模型ID", "setValue", "  Apex Atlas  ")
	press("保存")
	if a.currentDialog() != nil || !slices.Contains(a.cfg.Providers[0].Models, "Apex Atlas") {
		t.Fatal("model creation failed")
	}
	action("搜索模型", "setValue", "  Apex Atlas  ")
	press("更多")
	if h.node("测试模型").ID == 0 || h.node("删除").ID == 0 {
		t.Fatal("missing model menu action")
	}
	press("设置默认")
	if a.cfg.Providers[0].Model != "Apex Atlas" {
		t.Fatal("default not saved")
	}
	press("更多")
	press("推理强度")
	// The dialog heading has the same label as the select.
	for _, n := range h.nodes {
		if n.Label == "推理强度" && n.Role == "button" {
			v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "select", Text: "3"})
			break
		}
	}
	press("保存")
	if a.cfg.Providers[0].Efforts["Apex Atlas"] != "medium" {
		t.Fatal("effort not saved")
	}
	press("更多")
	press("删除")
	press("确定")
	if slices.Contains(a.cfg.Providers[0].names(), "Apex Atlas") || a.cfg.Providers[0].Efforts["Apex Atlas"] != "" || h.node("Pagination").ID != 0 {
		t.Fatal("model deletion, settings cleanup or empty pagination failed")
	}
	a.cfg.Providers[0].Kind = "Codex CLI"
	a.modelCatalog(p.ID)
	paint()
	if h.node("添加模型").ID == 0 || h.node("CLI认证").ID == 0 {
		t.Fatal("CLI model controls missing")
	}
}

func TestConversationPersistenceAndHistoryScan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(chatFile()), 0700); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		data string
		save bool
	}{{"{}", true}, {`{"KeepHistory":false}`, false}, {`{"KeepHistory":true}`, true}} {
		var p aiPrefs
		if err := json.Unmarshal([]byte(fixture.data), &p); err != nil || p.savesChats() != fixture.save {
			t.Fatalf("history preference %s: %v", fixture.data, err)
		}
	}
	a := &workspace{aiModel: "alpha", aiProviderID: "one"}
	a.aiChat = []chatTurn{{Role: "user", Content: "First question"}}
	for i := 0; i < 32; i++ {
		a.aiChat = append(a.aiChat, chatTurn{Role: "assistant", Content: fmt.Sprint(i)}, chatTurn{Role: "user", Content: "Next question"})
		a.persistConversation(nil)
	}
	<-a.chatWriteDone
	if len(chatContext(a.aiChat)) > 24 {
		t.Fatal("oversize model context")
	}
	var got []chatSummary
	err := scanChats(context.Background(), chatFile(), func(raw json.RawMessage) (bool, error) {
		var h chatSummary
		err := json.Unmarshal(raw, &h)
		got = append(got, h)
		return false, err
	})
	if err != nil || len(got) != 1 || got[0].Title != "First question" || got[0].ID != a.chatID {
		t.Fatalf("index: %+v %v", got, err)
	}
	chats, err := readChats(chatFile())
	if err != nil || len(chats) != 1 || len(chats[0].Turns) != len(a.aiChat) || chats[0].Model != "alpha" {
		t.Fatalf("saved conversation lost updates: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := scanChats(ctx, chatFile(), func(json.RawMessage) (bool, error) { t.Fatal("visited after cancel"); return false, nil }); err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestChatProgressKeepsOnePendingUpdate(t *testing.T) {
	var progress chatProgress
	if !progress.update("first") || progress.update("second") || progress.update("third") {
		t.Fatal("stream updates queued multiple renders")
	}
	if got := progress.latest(); got != "third" {
		t.Fatalf("render received %q instead of the latest content", got)
	}
	if !progress.update("next") {
		t.Fatal("stream could not request another render")
	}
}

func TestClosingAssistantReleasesViewAndKeepsConversation(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.cfg.Providers = []aiProvider{{ID: "example", Name: "Example", Kind: "OpenAI", Models: []string{"model"}}}
	a.aiDraft = "draft"
	a.aiChat = []chatTurn{{Role: "user", Content: "question"}}
	a.build()
	a.showChat()
	a.closeAssistant()
	if a.aiPaneOpen || a.aiPaneContext != nil || a.aiPopupSlot != nil || a.aiDraft != "draft" || len(a.aiChat) != 1 {
		t.Fatal("closing the panel kept the view or discarded conversation state")
	}
	a.assistant()
	if !a.aiPaneOpen || a.aiPaneContext == nil || a.aiDraft != "draft" || len(a.aiChat) != 1 {
		t.Fatal("reopening did not restore the conversation")
	}
}

func TestChatHistoryAnchoredInPane(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: context.Background(), chatWriteDone: make(chan struct{})}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1280, Height: 800, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		for range 2 {
			v.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
		v.Event(fego.Event{Kind: fego.Paint})
	}
	frame()
	button := h.node("聊天历史记录")
	v.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: button.ID})
	defer a.closeChatPopup()
	for _, width := range []int{1280, 1036, 1500} {
		h.Width = width
		v.Event(fego.Event{Kind: fego.Resize})
		frame()
		if a.aiPopup == nil || a.doc.OverlayOpen() || a.currentDialog() != nil {
			t.Fatal("history must be an inline popup")
		}
		card, anchor := a.aiPopup.card.Bounds(), a.aiPopup.anchor.Bounds()
		pane := a.aiPane.Bounds()
		if card.Y != anchor.Y+anchor.H+4 || card.X+card.W != anchor.X+anchor.W || card.X < pane.X || card.W <= 0 || card.H <= 0 || card.Y+card.H > pane.Y+pane.H {
			t.Fatalf("card %v anchor %v pane %v", card, anchor, pane)
		}
		if h.node("搜索最近聊天").ID == 0 {
			t.Fatal("missing search")
		}
	}
	if !a.chatPopupEvent(fego.Event{Kind: fego.KeyDown, Key: "Escape"}) || a.aiPopup != nil {
		t.Fatal("escape did not dismiss history")
	}
}

func TestReplyDetailsSurviveHistory(t *testing.T) {
	turn := chatTurn{Role: "assistant", Content: strings.Repeat("长消息", 40), Usage: &tokenUsage{Input: 11, Output: 7}, ElapsedMS: 1350}
	raw, err := json.Marshal(savedChat{Turns: []chatTurn{turn}})
	if err != nil {
		t.Fatal(err)
	}
	var history savedChat
	if err = json.Unmarshal(raw, &history); err != nil {
		t.Fatal(err)
	}
	a := &workspace{}
	doc := ui.View(a.chatReply(history.Turns[0]))
	h := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: 218, Height: 900, Scale: 1}}
	v := doc.Mount(h)
	defer v.Close()
	v.Event(fego.Event{Kind: fego.Paint})
	if h.node("Token用量 · 输入11 · 输出7 · 用时1.4秒").ID == 0 {
		t.Fatalf("missing reply metadata")
	}
}

func TestChatQuestionAlignment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const short, file = "查看日志", "日志截图.png"
	// Keep the question multiline even when CI uses narrow fallback glyphs for Chinese.
	long := strings.Repeat("请查看最近的日志 Check the latest logs. ", 4)
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.cfg.Providers = []aiProvider{{ID: "demo", Kind: "OpenAI", Name: "Example", Models: []string{"example"}}}
	a.aiChat = []chatTurn{
		{Role: "user", Content: short},
		{Role: "user", Content: long},
		{Role: "user", Images: []chatImage{{Name: file}}},
		{Role: "assistant", Content: "回复"},
	}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1310, Height: 800, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	var heights []int
	for _, width := range []int{1310, 730, 1310} {
		h.Width = width
		v.Event(fego.Event{Kind: fego.Resize})
		for range 3 {
			v.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
		question, wrapped, reply := h.node(short).Bounds, h.node(long).Bounds, h.node("回复").Bounds
		if question.Min.X < reply.Min.X+reply.Dx()/2 || question.Max.X != wrapped.Max.X || question.Max.X != h.node(file).Bounds.Max.X || question.Max.X >= width {
			t.Fatal("questions must fit their contents and share a right inset", question, wrapped)
		}
		if wrapped.Dy() <= question.Dy() || wrapped.Min.X <= reply.Min.X || reply.Empty() {
			t.Fatal("long questions must wrap and remain offset from replies", wrapped)
		}
		heights = append(heights, wrapped.Dy())
	}
	if heights[1] <= heights[0] || heights[2] != heights[0] {
		t.Fatal("question did not reflow when resizing", heights)
	}
}

func TestChatMessagesCanBeSelectedAndCopied(t *testing.T) {
	const prompt = "怎么查看日志？"
	const rendered = "请查看 日志"
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.cfg.Providers = []aiProvider{{ID: "example", Name: "Example", Kind: "OpenAI", Models: []string{"model"}}}
	a.aiChat = []chatTurn{{Role: "user", Content: prompt}, {Role: "assistant", Content: "请查看 **日志**"}}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 720, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	v.Event(fego.Event{Kind: fego.Paint})
	a.layoutAssistant()
	v.Event(fego.Event{Kind: fego.Paint})
	for _, text := range []string{prompt, rendered} {
		node := h.node(text)
		if node.Bounds.Empty() {
			t.Fatalf("chat message %q is missing", text)
		}
		h.Click(float32(node.Bounds.Min.X+4), float32(node.Bounds.Min.Y+4))
		a.Event(fego.Event{Kind: fego.KeyDown, Key: "a", Control: true})
		a.Event(fego.Event{Kind: fego.KeyDown, Key: "c", Control: true})
		if got := h.Clipboard(); got != text {
			t.Fatalf("copying %q produced %q", text, got)
		}
	}
}

func TestChatModesReferencesAndOptions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.cfg.Providers = []aiProvider{{ID: "demo", Kind: "OpenAI", Name: "Example", Models: []string{"first", "second"}, Efforts: map[string]string{"first": "high", "second": "low"}}}
	a.cfg.Snippets = []snippet{{Name: "检查", Command: "check status"}}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 740, Height: 640, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		for range 3 {
			v.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
	}
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatal("missing control", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	frame()
	if h.node("推理强度").ID != 0 || h.node("选择连接").ID == 0 || h.node("对话模式").Bounds.Max.Y > h.node("问题").Bounds.Min.Y {
		t.Fatal("mode and connection should sit above the compact composer")
	}
	act("选择模型", "press", "")
	if a.aiGeneralChat || h.node("推理强度").Value != "高" || h.node("本次对话权限").ID == 0 {
		t.Fatalf("unexpected defaults: %+v", h.node("推理强度"))
	}
	a.closeChatPopup()
	frame()
	act("本次对话权限", "press", "")
	if a.aiPopup == nil || a.aiPopup.card.Bounds().Y+a.aiPopup.card.Bounds().H > a.aiPopup.anchor.Bounds().Y {
		t.Fatal("permissions must open above their anchor")
	}
	act("完全允许", "press", "")
	if a.chatPermission() != allowAll || a.aiPopup != nil || a.cfg.AI.permission() != askEveryTime {
		t.Fatal("per-chat override")
	}
	act("问题", "setValue", "App draft")
	a.chatID = "app-id"
	act("对话模式", "press", "")
	v.Event(fego.Event{Kind: fego.KeyDown, Key: "ArrowDown"})
	v.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
	frame()
	if a.chatID != "" || a.aiDraft != "" || h.node("问题").Value != "" || !a.aiGeneralChat || h.node("本次对话权限").ID != 0 || h.node("选择连接").ID != 0 {
		t.Fatal("app tools in general mode")
	}
	act("选择模型", "press", "")
	act("推理强度", "select", "3")
	if a.aiEffort == nil || *a.aiEffort != "medium" || a.cfg.Providers[0].Efforts["first"] != "high" {
		t.Fatal("override changed stored model")
	}
	act("问题", "setValue", "解释@")
	act("添加", "press", "")
	if a.aiDraft != "解释" || h.node("@snippet:检查").ID == 0 || h.node("check status").ID != 0 {
		t.Fatal("reference not shown as a label", a.aiDraft)
	}
	act("选择模型", "press", "")
	act("模型", "select", "1")
	act("选择模型", "press", "")
	if a.aiEffort != nil || h.node("推理强度").Value != "低" || len(a.aiReferences) != 1 {
		t.Fatal("model switch")
	}
	a.closeChatPopup()
	frame()
	act("移除附件", "press", "")
	if len(a.aiReferences) != 0 {
		t.Fatal("removed reference retained")
	}
	a.aiReferences = []chatReference{{"@note:运维", "check disk\nPASSWORD=secret"}}
	display, request := a.chatPrompt("解释")
	if display != "@note:运维\n解释" || !strings.Contains(request, "check disk") || strings.Contains(request, "secret") {
		t.Fatal("hidden context or redaction")
	}
	act("新对话", "press", "")
	if !a.aiGeneralChat || a.aiReferences != nil || a.aiPermission != nil || a.aiEffort != nil || a.aiDraft != "" {
		t.Fatal("draft settings leaked")
	}
	act("对话模式", "press", "")
	act("App", "press", "")
	if a.chatID != "app-id" || a.aiGeneralChat || h.node("问题").Value != "App draft" || a.chatPermission() != allowAll {
		t.Fatal("new General conversation lost the App draft or permissions")
	}
}

func TestChatComposerNarrowPane(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.cfg.Providers = []aiProvider{
		{ID: "one", Kind: "OpenAI", Name: "One", Models: []string{strings.Repeat("long-model-", 6)}},
		{ID: "two", Kind: "OpenAI", Name: "Two", Models: []string{"second"}},
	}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 960, Scale: 1.5}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		for range 3 {
			v.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
	}
	press := func(label string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 {
			t.Fatal("missing control", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: "press"})
		frame()
	}
	frame()
	model, send := h.node("选择模型").Bounds, h.node("发送").Bounds
	if model.Empty() || send.Empty() || model.Min.X < h.node("本次对话权限").Bounds.Max.X || model.Max.X > send.Min.X || send.Max.X > h.Width || max(send.Dx(), send.Dy())-min(send.Dx(), send.Dy()) > 1 || !h.node("发送").Disabled {
		t.Fatal("invalid composer layout or initial send state", model, send)
	}
	press("添加")
	v.Event(fego.Event{Kind: fego.KeyDown, Key: "ArrowDown"})
	v.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
	frame()
	if h.node("添加上下文").ID == 0 {
		t.Fatal("context missing from add menu")
	}
	press("添加")
	if len(a.aiReferences) != 1 || h.node("发送").Disabled {
		t.Fatal("reference must enable sending")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("问题").ID, Action: "setValue", Text: "保留草稿"})
	frame()
	press("选择模型")
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("服务商").ID, Action: "select", Text: "1"})
	frame()
	if a.aiProviderID != "two" || a.aiModel != "second" || h.node("问题").Value != "保留草稿" || len(a.aiReferences) != 1 || a.aiPopup != nil {
		t.Fatal("provider selection lost draft or did not update model")
	}
}

func TestChatModeHistoryIsolation(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	defer func() { runningDataDir = old }()
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.aiProviderID, a.aiModel = "first", "example"
	a.aiChat = []chatTurn{{Role: "user", Content: "ZCode · misleading title"}}
	a.aiDraft = "app draft"
	a.aiImages = []chatImage{{Name: "app.png"}}
	a.aiReferences = []chatReference{{label: "app"}}
	a.aiRetry = &chatRetry{}
	a.persistConversation(nil)
	appID := a.chatID
	a.switchModelChat(true)
	if a.aiDraft != "" || a.chatID != "" || a.aiRetry != nil || a.aiChat != nil || a.aiImages != nil || a.aiReferences != nil {
		t.Fatal("General inherited App history")
	}
	a.aiChat = []chatTurn{{Role: "user", Content: "general"}}
	a.aiDraft = "general draft"
	a.persistConversation(nil)
	generalID := a.chatID
	a.switchModelChat(false)
	if a.chatID != appID || generalID == appID || a.aiRetry == nil || a.aiDraft != "app draft" || len(a.aiChat) != 1 || len(a.aiReferences) != 1 || len(a.aiImages) != 1 {
		t.Fatal("App conversation was not restored")
	}
	a.aiChat = append(a.aiChat, chatTurn{Role: "assistant", Content: "reply"})
	a.persistConversation(nil)
	a.writeConversation(savedChat{ID: "z", Title: "renamed", GeneralChat: true, ZCode: &zCodeSelection{}}, nil)
	<-a.chatWriteDone
	groups, err := chatSummaries(t.Context(), chatFile())
	if err != nil {
		t.Fatal(err)
	}
	for mode, id := range []string{appID, generalID, "z"} {
		if len(groups[mode]) != 1 || groups[mode][0].ID != id {
			t.Fatal("history leaked across modes", groups)
		}
		if _, err := readModeChat(t.Context(), chatFile(), id, chatMode(mode)); err != nil {
			t.Fatal(err)
		}
		if _, err := readModeChat(t.Context(), chatFile(), id, chatMode((mode+1)%3)); err == nil {
			t.Fatal("opened a stale entry from another mode")
		}
	}
}
