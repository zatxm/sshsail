package main

import (
	"path/filepath"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestNotebookDrawingTools(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1280, Height: 800, Scale: 1,
	}}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	id := n.newNotebookPage("", nil)
	n.openNotebook(id)
	c := n.canvas
	frame := func() {
		for range 3 {
			a.view.Event(fego.Event{Kind: fego.Paint})
			a.layoutNotebook()
		}
	}
	click := func(label string) {
		t.Helper()
		node := host.node(label)
		if node.Bounds.Empty() || node.Disabled {
			t.Fatalf("missing or disabled control %q: %+v", label, node)
		}
		x, y := node.Bounds.Min.X+node.Bounds.Dx()/2, node.Bounds.Min.Y+node.Bounds.Dy()/2
		a.Event(fego.Event{Kind: fego.PointerDown, X: float32(x), Y: float32(y), Button: 1})
		a.Event(fego.Event{Kind: fego.PointerUp, X: float32(x), Y: float32(y), Button: 1})
		frame()
	}
	point := func(kind fego.EventKind, x, y float32) {
		r := c.layer.Bounds()
		a.Event(fego.Event{Kind: kind, X: r.X + x, Y: r.Y + y, Button: 1})
		frame()
	}
	pixel := func(x, y float32) ui.Color {
		r := c.layer.Bounds()
		return host.Snapshot().RGBAAt(int(r.X+x), int(r.Y+y))
	}
	frame()
	if c.drawing != nil {
		t.Fatal("a page without strokes initialized the drawing renderer")
	}
	click("绘图")
	click("绘图颜色")
	click("#2259AC")
	click("粗细")
	click("粗细 6")
	point(fego.PointerDown, 70, 74)
	point(fego.PointerMove, 125, 74)
	if len(c.page.Ink) != 0 {
		t.Fatal("a stroke changed the saved page before release")
	}
	point(fego.PointerUp, 172, 74)
	if len(c.page.Ink) != 1 || c.page.Ink[0].Highlight || c.page.Ink[0].Width != 6 || c.page.Ink[0].Color != 0x2259AC {
		t.Fatalf("the selected pen style was not used: %+v", c.page.Ink)
	}
	if got := pixel(105, 74); got != ui.RGB(34, 89, 172) {
		t.Fatalf("the pen was not opaque: %v", got)
	}

	click("荧光笔")
	point(fego.PointerDown, 70, 128)
	point(fego.PointerMove, 164, 128)
	point(fego.PointerMove, 120, 128)
	point(fego.PointerUp, 200, 128)
	if len(c.page.Ink) != 2 || !c.page.Ink[1].Highlight || c.page.Ink[1].Width != 16 || c.page.Ink[1].Color != 0xF6DF21 {
		t.Fatalf("the highlighter did not have its own style: %+v", c.page.Ink)
	}
	if got := pixel(138, 128); got.B < 150 || got.B > 210 || got != pixel(90, 128) {
		t.Fatalf("the highlighter did not remain uniformly translucent across its overlap: %v", got)
	}
	if got := pixel(67, 128); got != ui.Light.Background {
		t.Fatalf("the highlighter painted beyond its flat cap: %v", got)
	}

	click("橡皮擦")
	point(fego.PointerDown, 105, 52)
	point(fego.PointerMove, 105, 151)
	if len(c.page.Ink) != 2 || pixel(90, 128) != ui.Light.Background {
		t.Fatal("erasing did not preview whole strokes without changing the saved page")
	}
	point(fego.PointerCancel, 105, 151)
	if len(c.page.Ink) != 2 || pixel(90, 128) == ui.Light.Background {
		t.Fatal("cancelling an eraser gesture lost a stroke")
	}
	point(fego.PointerDown, 105, 52)
	point(fego.PointerUp, 105, 151)
	if len(c.page.Ink) != 0 {
		t.Fatal("the eraser did not remove both crossed strokes")
	}
	click("撤销笔迹")
	if len(c.page.Ink) != 2 || c.page.Ink[0].Highlight || !c.page.Ink[1].Highlight {
		t.Fatal("undo did not restore the erased strokes and their painting order")
	}
	click("重做笔迹")
	if len(c.page.Ink) != 0 {
		t.Fatal("redo did not erase both strokes again")
	}
	click("撤销笔迹")
	click("笔")
	if c.drawing.styles[notebookPen] != (notebookInkStyle{color: 0x2259AC, width: 6}) {
		t.Fatal("switching tools lost the pen style")
	}
	click("绘图")
	if c.drawing.mode || len(c.page.Blocks) != 0 {
		t.Fatal("drawing created a content block or could not return to editing")
	}

	c.setZoom(1.25, 0, 0)
	c.x, c.y = 20, 25
	c.layout()
	frame()
	if got := pixel(100, 61); got != ui.RGB(34, 89, 172) {
		t.Fatalf("the stroke did not follow the viewport's pan and zoom: %v", got)
	}
	if !c.flush() {
		t.Fatal(c.status.Text())
	}
	saved, err := readNotebookPage(n.file, id)
	if err != nil || len(saved.Ink) != 2 || saved.Ink[0].Points[0] != (notebookInkPoint{70, 74}) || !saved.Ink[1].Highlight {
		t.Fatalf("the saved page lost its ink coordinates or tools: %+v, %v", saved.Ink, err)
	}
	library, err := loadNotebookBackup(n.file)
	if err != nil || library.index(id) < 0 || len(library.Notes[library.index(id)].Document.Ink) != 2 {
		t.Fatalf("the notebook backup lost its ink: %v", err)
	}

	book := a.selectedTab()
	a.openSettings()
	a.selectTab(book)
	a.removeTab(book)
	a.notes = n
	n.openNotebook(id)
	c = n.canvas
	frame()
	if c.drawing == nil || c.drawing.mode || pixel(105, 74) != ui.RGB(34, 89, 172) {
		t.Fatal("reopening the page did not show its saved drawing in editing mode")
	}
}
