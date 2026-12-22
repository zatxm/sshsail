package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestChatResizeAndResultLayout(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const result = "## 验证结果\n\n| 基准 | 优化前 | 优化后 | 变化 | 内存 |\n| --- | ---: | ---: | :---: | --- |\n" +
		"| `BenchmarkCachedDraw` | 9117 ns/op | 8616 ns/op | **−5.5%** | 58 B → 16 B |\n" +
		"\n```sh\necho 'x | y'\n```"
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.cfg.Providers = []aiProvider{{ID: "demo", Name: "Demo", Kind: "OpenAI", Models: []string{"example"}}}
	a.aiChat = []chatTurn{{Role: "user", Content: "继续"}, {Role: "assistant", Content: result}}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1500, Height: 1000, Scale: 1}}
	a.view = a.doc.Mount(h)
	defer a.view.Close()
	frame := func() {
		for range 4 {
			a.view.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
	}
	frame()
	edit := h.node("问题").ID
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: edit, Action: "setValue", Text: "下一步"})
	frame()
	check := func(compact bool) {
		t.Helper()
		if len(a.aiTables) != 1 || a.aiTables[0].compact != compact {
			t.Fatalf("expected one table, compact=%t at width %v", compact, a.aiPane.Bounds().W)
		}
		for _, key := range []string{"验证结果", "BenchmarkCachedDraw", "−5.5%", "58 B → 16 B", "复制代码", "echo 'x | y'"} {
			if h.node(key).ID == 0 {
				t.Errorf("missing %q in result, compact=%t", key, compact)
			}
		}
		if a.aiDraft != "下一步" || h.node("问题").ID != edit || a.aiChat[1].Content != result {
			t.Fatal("resizing lost the draft, replaced the composer or changed the source Markdown")
		}
	}
	check(true)
	drag := func(dx float32) {
		t.Helper()
		r, scale := a.aiPane.Bounds(), a.contentScale()
		e := fego.Event{Kind: fego.PointerDown, Button: 1, X: (r.X + 3) * scale, Y: (r.Y + 42) * scale}
		a.Event(e)
		if !a.aiResizing || a.notebookCursor != horizontalResizeCursor() {
			t.Fatal("left edge did not start resizing")
		}
		e.Kind, e.X = fego.PointerMove, e.X+dx*scale
		a.Event(e)
		frame()
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
		if a.aiResizing || a.aiResizeCursor || a.aiPaneDrag {
			t.Fatal("pointer still captured after release")
		}
	}
	drag(-10000)
	wide := a.aiPane.Bounds().W
	if wide != a.aiRow.Bounds().W/2 || wide <= 460 {
		t.Fatalf("expanded width %v, expected half the session area %v", wide, a.aiRow.Bounds().W)
	}
	check(false)
	a.hostPanel.Width(320).Hidden(false)
	frame()
	if w := a.aiPane.Bounds().W; w >= wide || w != a.aiRow.Bounds().W/2 {
		t.Fatalf("width limit did not follow the available workspace: %v", w)
	}
	a.hostPanel.Hidden(true)
	frame()
	if a.aiPane.Bounds().W != wide {
		t.Fatal("lost preferred width when space became available again")
	}
	a.windowContentScale = 1.25
	drag(wide - 460)
	if a.aiPane.Bounds().W != 460 {
		t.Fatalf("scaled drag lost the grab offset: %v", a.aiPane.Bounds().W)
	}
	drag(10000)
	a.windowContentScale = 1
	if a.aiPane.Bounds().W != minAssistantWidth {
		t.Fatalf("unexpected minimum width %v", a.aiPane.Bounds().W)
	}
	check(true)
	r := a.aiPane.Bounds()
	a.Event(fego.Event{Kind: fego.PointerDown, Button: 1, X: r.X + 3, Y: r.Y + 42})
	a.Event(fego.Event{Kind: fego.PointerCancel})
	if a.aiResizing || a.aiResizeCursor {
		t.Fatal("cancel did not release the divider")
	}
}

func TestChatResultTable(t *testing.T) {
	if got := chatCells("| `a|b` | x\\|y | **100%** |  |"); !slices.Equal(got, []string{"a|b", "x|y", "100%", ""}) {
		t.Fatalf("pipe escapes or inline formatting lost: %q", got)
	}
	if got := chatPlain("**示例** `**/*.go`"); got != "示例 **/*.go" {
		t.Fatalf("changed literal code in a table: %q", got)
	}
	a := &workspace{}
	body := a.chatMarkdown("**检查** `a*b*c`\n```\n| a | b |\n| - | - |\n```\n\n名称 | 数值\n--- | ---\n" + strings.Repeat("x | 1\n", 9) + "长名称 | 结束")
	h := &historyTestHost{Tester: &ui.Tester{Document: ui.View(body), Width: 320, Height: 1200, Scale: 1}}
	view := h.Document.Mount(h)
	defer view.Close()
	view.Event(fego.Event{Kind: fego.Paint})
	if h.node("检查 a*b*c").ID == 0 {
		t.Fatal("literal multiplication operators treated as emphasis")
	}
	if len(a.aiTables) != 1 || len(a.aiTables[0].rows) != 11 || a.aiTables[0].compact || h.node("结束").ID == 0 {
		t.Fatal("fenced text parsed as a table or the full two-column table was not displayed")
	}
}
