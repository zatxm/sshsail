package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func TestNotebookCanvasEditingAndRelease(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	if a.notes != nil || testing.AllocsPerRun(100, a.layoutNotebook) != 0 {
		t.Fatal("an unopened notebook initialized storage or allocated during layout")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, notebookIndex)
	n := &notesView{a: a, file: file, folded: map[string]bool{}}
	a.notes = n
	id := n.newNotebookPage("", nil)
	if id == "" {
		t.Fatal("page creation failed")
	}
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1640, Height: 980, Scale: 1}}
	view := a.doc.Mount(host)
	a.view = view
	defer view.Close()
	frame := func() {
		view.Event(fego.Event{Kind: fego.Paint})
		a.layoutNotebook()
		view.Event(fego.Event{Kind: fego.Paint})
		a.layoutNotebook()
	}
	n.openNotebook(id)
	frame()
	c := n.canvas
	if c == nil || c.layer.Bounds().W < 300 || c.layer.Bounds().H < 300 {
		t.Fatal("notebook canvas did not receive the content area")
	}
	book := a.selectedTab()
	if !a.isNotebookTab(book) || a.doc.OverlayOpen() || n.notebook.content.Bounds() != a.body.Bounds() {
		t.Fatal("notebook did not open in the session area")
	}
	n.openNotebook("")
	if len(a.tabs) != 1 || a.selectedTab() != book || n.canvas != c {
		t.Fatal("opening notebooks again did not reuse the original tab and page")
	}
	r := c.layer.Bounds()
	point := func(kind fego.EventKind, x, y float32) {
		a.Event(fego.Event{Kind: kind, Button: 1, X: r.X + x, Y: r.Y + y})
		frame()
	}
	point(fego.PointerDown, 70, 60)
	point(fego.PointerUp, 70, 60)
	if len(c.page.Blocks) != 0 || c.dirty {
		t.Fatal("clicking the empty canvas created a saved block")
	}
	field := host.node("内容块").Bounds
	if field.Empty() || field.Min.X != int(r.X)+70 || field.Min.Y < int(r.Y)+60 {
		t.Fatalf("editor not positioned at the clicked location: canvas %v field %v", r, field)
	}
	point(fego.PointerDown, 410, 200)
	point(fego.PointerUp, 410, 200)
	if c.draft != nil || c.dirty || host.node("内容块").ID != 0 {
		t.Fatal("clicking away on the canvas did not dismiss the empty editor")
	}
	point(fego.PointerDown, 70, 60)
	point(fego.PointerUp, 70, 60)
	title := host.node("页面名称").Bounds
	x, y := float32(title.Min.X+16)-r.X, float32(title.Min.Y+10)-r.Y
	point(fego.PointerDown, x, y)
	point(fego.PointerUp, x, y)
	if c.draft != nil || !host.node("页面名称").Focused {
		t.Fatal("clicking the title did not dismiss the empty editor and focus the title")
	}
	point(fego.PointerDown, 70, 60)
	point(fego.PointerUp, 70, 60)
	a.Event(fego.Event{Kind: fego.Text, Text: "部署记录"})
	frame()
	if len(c.page.Blocks) != 1 {
		t.Fatal("typing did not create a canvas block")
	}
	first := c.page.Blocks[0]
	point(fego.PointerMove, 115, 71)
	if a.notebookCursor != "pointer" {
		t.Fatal("hovering over the grip did not show a hand cursor")
	}
	point(fego.PointerDown, 115, 71)
	if runtime.GOOS == "linux" && a.notebookCursor != "move" {
		t.Fatal("dragging did not show a move cursor")
	}
	point(fego.PointerMove, 195, 146)
	point(fego.PointerUp, 195, 146)
	if a.notebookCursor != "pointer" {
		t.Fatal("dropping on the grip did not restore the hand cursor")
	}
	point(fego.PointerMove, 195, 181)
	if a.notebookCursor != "" {
		t.Fatal("moving from the grip to the editor retained the drag cursor")
	}
	block := c.block(first.ID)
	if block.X != 150 || block.Y != 135 || block.Text != "部署记录" {
		t.Fatalf("editing or dragging failed: %+v", block)
	}
	point(fego.PointerDown, 426, 174)
	point(fego.PointerMove, 466, 194)
	point(fego.PointerUp, 466, 194)
	if block.Width != 320 || block.Height != first.Height {
		t.Fatalf("resize did not adjust only width: %+v", block)
	}
	c.insert(notebookBlock{Kind: "text", X: 2000, Y: 3000, Width: 280, Height: 112}, false)
	frame()
	if len(c.widgets) != 1 || len(c.page.Blocks) != 2 {
		t.Fatal("the canvas mounted an offscreen editor")
	}
	mainBar := c.horizontalBar.Bounds()
	if _, size, limit := c.horizontalBarMetrics(mainBar.W); limit <= 0 || size < notebookThumbMin {
		t.Fatalf("the main notebook lacks a usable horizontal thumb: size=%v limit=%v", size, limit)
	}
	point(fego.PointerDown, mainBar.X+mainBar.W-r.X-3, mainBar.Y+mainBar.H/2-r.Y)
	point(fego.PointerUp, mainBar.X+mainBar.W-r.X-3, mainBar.Y+mainBar.H/2-r.Y)
	if c.x <= 0 {
		t.Fatal("the main notebook did not scroll horizontally")
	}
	reset := host.node("回到页面起点").Bounds
	point(fego.PointerDown, float32(reset.Min.X+8)-r.X, float32(reset.Min.Y+10)-r.Y)
	point(fego.PointerUp, float32(reset.Min.X+8)-r.X, float32(reset.Min.Y+10)-r.Y)
	if c.x != 0 || c.y != 0 || c.zoom != 1 {
		t.Fatal("the main reset control did not restore the original view")
	}
	source := filepath.Join(dir, "large.png")
	if err := os.WriteFile(source, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(source, notebookCloudAttachmentLimit+1); err != nil {
		t.Fatal(err)
	}
	c.importFile(source, true, notebookCaret{})
	if c.status.Text() != errNotebookAttachmentTooLarge.Error() || a.doc.OverlayOpen() {
		t.Fatal("oversized image did not show its size error")
	}
	if err := os.Truncate(source, notebookLocalAttachmentLimit+1); err != nil {
		t.Fatal(err)
	}
	a.cfg.putSyncService(syncPrefs{ID: "test", Kind: "WebDAV", URL: "https://example.invalid/backup"})
	c.importFile(source, true, notebookCaret{})
	if a.currentDialog() == nil || !c.importing {
		t.Fatal("large image did not prompt for a cloud upload")
	}
	a.doc.CloseDialog()
	c.message("")
	frame()
	if c.importing || len(c.page.Blocks) != 2 {
		t.Fatal("cancelling an upload added an attachment")
	}
	parentBounds := c.layer.Bounds()
	child := ui.Dialog("Child", ui.Text("Child content")).Width(320)
	a.showDialog(child, nil)
	frame()
	if a.currentDialog() != child || c.layer.Bounds() != parentBounds {
		t.Fatalf("the notebook shifted or disappeared behind a child dialog: %v, want %v", c.layer.Bounds(), parentBounds)
	}
	a.doc.CloseDialog()
	frame()
	if a.doc.OverlayOpen() || a.selectedTab() != book {
		t.Fatal("dismissing the child did not return to the notebook")
	}
	c.setZoom(1.2, 0, 0)
	a.openSettings()
	frame()
	if !a.settingsVisible() || len(a.tabs) != 2 || n.canvas != nil || !c.closed {
		t.Fatal("switching from notebooks did not release the hidden canvas")
	}
	a.selectTab(book)
	frame()
	c = n.canvas
	if c == nil || c.id != id || c.zoom != 1.2 || a.doc.OverlayOpen() || a.selectedTab() != book {
		t.Fatal("returning to the notebook did not restore the current page and zoom")
	}
	closeTab := host.node("关闭笔记本")
	if closeTab.ID == 0 || closeTab.Bounds.Empty() {
		t.Fatal("the notebook tab does not have a close button")
	}
	a.Event(fego.Event{Kind: fego.AccessAction, AccessID: closeTab.ID, Action: "press"})
	frame()
	if a.notes != nil || c.widgets != nil || len(c.page.Blocks) != 0 || !a.settingsVisible() || len(a.tabs) != 1 {
		t.Fatal("closing the notebook retained page data or widgets")
	}
	p, err := readNotebookPage(file, id)
	if err != nil || p.Revision == "" || len(p.Blocks) != 2 || p.Blocks[0].Text != "部署记录" || p.Blocks[0].Width != 320 {
		t.Fatalf("saved page: %+v, error %v", p, err)
	}
	meta, err := readNoteLibrary(file)
	if err != nil || meta.Notes[0].Document != nil || meta.Notes[0].Body != "" {
		t.Fatal("the notebook index contains page contents", err)
	}
	second := notebookBlock{ID: rand.Text(), Kind: "text", Text: "另一处", X: 350, Y: 185, Width: 220, Height: 112}
	p.Blocks = append(p.Blocks, second)
	for range 120 {
		p.Blocks = append(p.Blocks, notebookBlock{ID: rand.Text(), Kind: "text", Y: 3500, Width: 280, Height: 112})
	}
	if _, err := saveNotebookPage(file, id, p); err != nil {
		t.Fatal(err)
	}
	a.showPage("", ui.Box())
	a.notes, n.lib, a.active = n, meta, &tab{}
	a.noteOwner = a.active
	n.openCompactCanvas(meta.Notes[0])
	frame()
	compact := n.compact
	if compact == nil || len(compact.widgets) == 0 || len(compact.widgets) > 12 {
		t.Fatal("the compact editor did not limit mounted blocks to its viewport")
	}
	if compact.zoom != .35 || compact.zoomTag.Text() != "35%" {
		t.Fatalf("wide notebook did not use its fitted right-pane zoom: %v, %q", compact.zoom, compact.zoomTag.Text())
	}
	w := compact.widgets[first.ID]
	if w == nil || w.editor.Bounds().W <= 0 {
		t.Fatal("compact editor was not laid out")
	}
	w2 := compact.widgets[second.ID]
	if w2 == nil {
		t.Fatal("the second block was not visible on the right canvas")
	}
	fieldRect, secondRect := w.editor.Bounds(), w2.editor.Bounds()
	if math.Abs(float64(secondRect.X-fieldRect.X-200*compact.zoom)) > .1 ||
		math.Abs(float64(secondRect.Y-fieldRect.Y-50*compact.zoom)) > .1 {
		t.Fatalf("right canvas changed the block positions: %v, %v", fieldRect, secondRect)
	}
	e := fego.Event{Kind: fego.PointerDown, Button: 1, X: fieldRect.X + 16, Y: fieldRect.Y + 15}
	a.Event(e)
	e.Kind = fego.PointerUp
	a.Event(e)
	a.Event(fego.Event{Kind: fego.Text, Text: "完成" + strings.Repeat(" 更新记录", 38)})
	frame()
	if w.editor.Bounds().H <= fieldRect.H || w.editor.Bounds().H < w.editor.WrappedContentHeight()-.1 {
		t.Fatal("wrapped text did not expand the content block")
	}
	a.Event(fego.Event{Kind: fego.Scroll, X: e.X, Y: e.Y, DY: 1200})
	frame()
	if compact.y <= float32(p.Blocks[0].Y) {
		t.Fatal("wheel scrolling over an editor did not move the right canvas")
	}
	track := compact.horizontalBar.Bounds()
	if _, size, limit := compact.horizontalBarMetrics(track.W); limit <= 0 || size < notebookThumbMin {
		t.Fatalf("expected a usable horizontal thumb for overflow, got size=%v limit=%v", size, limit)
	}
	e = fego.Event{Kind: fego.PointerDown, Button: 1, X: track.X + track.W - 3, Y: track.Y + track.H/2}
	a.Event(e)
	e.Kind = fego.PointerUp
	a.Event(e)
	frame()
	if compact.x <= float32(p.Blocks[0].X) {
		t.Fatal("the right canvas cannot scroll to blocks farther right")
	}
	a.closeSessionNotes()
	if a.notes != nil || compact.widgets != nil {
		t.Fatal("closing the compact editor retained the notebook")
	}
	p, err = readNotebookPage(file, id)
	if err != nil || !bytes.Contains([]byte(p.Blocks[0].Text), []byte("完成")) {
		t.Fatal("compact editor did not persist the change", err)
	}
}

func TestNotebookAttachmentFinishesAfterTabSwitch(t *testing.T) {
	a := &workspace{ctx: t.Context()}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	id := n.newNotebookPage("", nil)
	n.openNotebook(id)
	book, c := a.selectedTab(), n.canvas
	if c == nil || !c.insert(notebookBlock{Kind: "text", Text: "报告", Width: 280, Height: 112}, false) {
		t.Fatal("could not set up the note")
	}
	b := c.page.Blocks[0]
	at := notebookCaret{block: b.ID, item: b.ID, text: b.Text, offset: 2}
	c.importing = true
	a.openSettings()
	if !a.settingsVisible() || c.closed {
		t.Fatal("leaving the notebook interrupted a pending import")
	}
	c.importing = false
	asset := rand.Text()
	if err := writeNotebookFile(n.file, notebookFiles, asset, []byte("report")); err != nil {
		t.Fatal(err)
	}
	if !c.placeAttachment(notebookBlock{Kind: "file", Text: "report.txt", Asset: asset, Width: 280, Height: 90}, at) {
		t.Fatal("the pending attachment could not be inserted")
	}
	c.releaseAfterImport()
	if n.canvas != nil || !c.closed || !a.settingsVisible() {
		t.Fatal("finishing the import retained the hidden canvas or selected its tab")
	}
	a.selectTab(book)
	if n.canvas == nil || len(n.canvas.page.Blocks) != 1 {
		t.Fatal("returning to the notebook did not restore the page")
	}
	objects := n.canvas.page.Blocks[0].Objects
	if len(objects) != 1 || objects[0].Block.Asset != asset {
		t.Fatal("the attachment was lost after returning to the notebook")
	}
}

func TestNotebookHorizontalThumbScalesWithContent(t *testing.T) {
	c := notebookCanvas{zoom: 1, lastViewport: ui.Rect{W: 400}, pageRight: 800, x: 200}
	const barWidth = 400 + 2*notebookScrollInset
	start, size, limit := c.horizontalBarMetrics(barWidth)
	if start != 100 || size != 200 || limit != 400 {
		t.Fatalf("half-visible content should use half the track: offset=%v size=%v limit=%v", start, size, limit)
	}
	c.pageRight = 1600
	if _, size, _ := c.horizontalBarMetrics(barWidth); size != 100 {
		t.Fatalf("doubling the content width should halve the thumb, got %v", size)
	}
	c.pageRight = 20000
	if _, size, _ := c.horizontalBarMetrics(barWidth); size != notebookThumbMin {
		t.Fatalf("wide content should retain a draggable minimum width, got %v", size)
	}
}

func TestNotebookDeletionFitsRemainingContent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		compact bool
		zoom    float32
	}{
		{name: "dialog", zoom: 1},
		{name: "sidebar auto fit", compact: true, zoom: 1},
		{name: "sidebar manual zoom", compact: true, zoom: .7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &workspace{w: &fego.Window{}, ctx: t.Context()}
			a.build()
			n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
			a.notes = n
			id := n.newNotebookPage("", nil)
			keep := notebookBlock{ID: rand.Text(), Kind: "text", X: 20, Y: 24, Width: 180, Height: 112, Text: "保留内容"}
			remove := notebookBlock{ID: rand.Text(), Kind: "text", X: 2300, Y: 24, Width: 280, Height: 112, Text: "删除内容"}
			if _, err := saveNotebookPage(n.file, id, notebookPage{Blocks: []notebookBlock{keep, remove}}); err != nil {
				t.Fatal(err)
			}
			host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1640, Height: 980, Scale: 1}}
			a.view = a.doc.Mount(host)
			defer a.view.Close()
			frame := func() {
				for range 3 {
					a.view.Event(fego.Event{Kind: fego.Paint})
					a.layoutNotebook()
				}
			}
			var c *notebookCanvas
			if tc.compact {
				a.active = &tab{}
				a.noteOwner = a.active
				n.openCompactCanvas(n.lib.Notes[n.lib.index(id)])
				c = n.compact
			} else {
				n.openNotebook(id)
				c = n.canvas
			}
			frame()
			if tc.zoom != 1 {
				c.setZoom(tc.zoom, 0, 0)
			}
			_, _, limit := c.horizontalBarMetrics(c.horizontalBar.Bounds().W)
			if limit <= 0 {
				t.Fatal("the wide page did not overflow")
			}
			c.x = limit
			c.layout()
			frame()
			press := func(label string) {
				t.Helper()
				button := host.node(label)
				if button.ID == 0 || button.Bounds.Empty() {
					t.Fatalf("missing %q button", label)
				}
				a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: button.ID, Action: "press"})
				frame()
			}
			press("删除内容块")
			press("确定")
			_, _, limit = c.horizontalBarMetrics(c.horizontalBar.Bounds().W)
			w := c.widgets[keep.ID]
			if len(c.page.Blocks) != 1 || limit != 0 || c.x != 0 || c.zoom != tc.zoom || w == nil || w.editor.Bounds().W <= 0 {
				t.Fatalf("content did not fit after deletion: blocks=%d limit=%v x=%v zoom=%v want zoom=%v", len(c.page.Blocks), limit, c.x, c.zoom, tc.zoom)
			}
		})
	}
}

func TestNotebookBackupRoundTrip(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, notebookIndex)
	pageID, assetID, attachment := rand.Text(), rand.Text(), rand.Text()
	_, err := changeNotes(file, func(l *noteLibrary) error {
		l.Folders = []string{"Work", "Work/Deploy"}
		l.Notes = []libraryNote{{ID: pageID, Title: "部署记录", Folder: "Work/Deploy", Hosts: []string{"server"}, Canvas: true}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 3840, 2160))); err != nil {
		t.Fatal(err)
	}
	if err := writeNotebookFile(file, notebookImages, assetID, pngData.Bytes()); err != nil {
		t.Fatal(err)
	}
	fileData := []byte{0, 1, 3, 255}
	if err := writeNotebookFile(file, notebookFiles, attachment, fileData); err != nil {
		t.Fatal(err)
	}
	doc := notebookPage{Blocks: []notebookBlock{
		{ID: rand.Text(), Kind: "heading", Text: "Deploy", X: 45, Y: 18, Width: 260, Height: 100},
		{ID: rand.Text(), Kind: "image", X: 380, Y: 40, Width: 420, Height: 240, Asset: assetID},
		{ID: rand.Text(), Kind: "file", Text: "报告.pdf", X: 320, Y: 320, Width: 280, Height: 90, Asset: attachment},
	}}
	version, err := saveNotebookPage(file, pageID, doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saveNotebookPage(file, pageID, doc); err == nil {
		t.Fatal("a stale editor was allowed to overwrite a page")
	}
	book, err := loadNotebookBackup(file)
	if err != nil {
		t.Fatal(err)
	}
	r := portable(Settings{}, book, false)
	if !bytes.Contains(r["note/"+pageID], []byte("Deploy")) || len(r["note-image/"+assetID]) == 0 {
		t.Fatal("backup is missing the page or its image")
	}
	_, restored, err := restorePortable(r, Settings{}, noteLibrary{})
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err = stageJournal(out, restoreJournal{Notes: restored}); err != nil {
		t.Fatal(err)
	}
	if err = finishRestore(out); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(out, notebookIndex)
	p, err := readNotebookPage(dest, pageID)
	if err != nil || p.Revision != version || p.Blocks[1].Asset != assetID || p.Blocks[1].X != 380 {
		t.Fatalf("restored page mismatch: %+v, %v", p, err)
	}
	img, err := readNotebookThumbnail(dest, assetID)
	if err != nil || img.Bounds() != image.Rect(0, 0, 768, 432) {
		t.Fatal("restored image thumbnail was not bounded", err)
	}
	raw, err := os.ReadFile(notebookPath(dest, notebookImages, assetID))
	if err != nil || !bytes.Equal(raw, pngData.Bytes()) {
		t.Fatal("original image differs after restore", err)
	}
	if raw, err := readNotebookFile(notebookPath(dest, notebookFiles, attachment)); err != nil || !bytes.Equal(raw, fileData) {
		t.Fatal("restored attachment does not match the original", err)
	}
	archive := filepath.Join(dir, "export.ssnotes")
	if err = writeNotebookArchive(file, archive); err != nil {
		t.Fatal(err)
	}
	imported, err := readNotebookArchive(dest, archive)
	if err != nil || len(imported.Notes) != 2 || !imported.folderExists("Work (2)/Deploy") {
		t.Fatal("archive import did not create a separate notebook", err)
	}
	for _, note := range imported.Notes {
		if note.ID == pageID {
			continue
		}
		doc, err := readNotebookPage(dest, note.ID)
		if err != nil || len(doc.Blocks) != 3 || doc.Blocks[1].Asset == assetID || doc.Blocks[2].Asset == attachment || len(note.Hosts) != 1 || note.Hosts[0] != "server" {
			t.Fatal("archive import lost a page, image or host association", err)
		}
		if raw, err := readNotebookImage(dest, doc.Blocks[1].Asset); err != nil || !bytes.Equal(raw, pngData.Bytes()) {
			t.Fatal("archive import lost the original image", err)
		}
		if raw, err := readNotebookFile(notebookPath(dest, notebookFiles, doc.Blocks[2].Asset)); err != nil || !bytes.Equal(raw, fileData) {
			t.Fatal("archive import lost the attachment", err)
		}
	}
	delete(r, "note-image/"+assetID)
	if _, _, err = restorePortable(r, Settings{}, noteLibrary{}); err == nil {
		t.Fatal("accepted a backup with a missing image")
	}
}

func TestNotebookCloudAttachmentUsesBackupDirectory(t *testing.T) {
	const folder = "aaa/备份"
	for _, p := range []syncPrefs{
		{Kind: googleDrive, User: "client", GoogleVisible: true},
		{Kind: oneDrive, User: "client"},
		{Kind: baiduDrive, User: "app-key", URL: "app"},
		{Kind: "WebDAV", Endpoint: "https://dav.example/dav"},
		{Kind: "S3", Endpoint: "https://s3.example", Region: "local", User: "key", Bucket: "test-bucket"},
		{Kind: "Gitea", URL: "owner/repo"},
		{Kind: "GitLab", URL: "owner/repo"},
	} {
		t.Run(p.Kind, func(t *testing.T) {
			p.File = folder + "/backup.ssbak"
			if p.describesObjectURL() {
				if err := p.buildObjectURL(); err != nil {
					t.Fatal(err)
				}
			}
			b := notebookBlock{Asset: rand.Text(), Cloud: &notebookCloudFile{Target: notebookAttachmentTarget(p)}}
			target, err := notebookAttachmentObject(p, b)
			if err != nil || path.Dir(target.File) != folder || notebookAttachmentTarget(p) != notebookAttachmentTarget(target) {
				t.Fatal("attachment does not share the backup directory", target, err)
			}
		})
	}
}

func TestNotebookCloudAttachment(t *testing.T) {
	raw := bytes.Repeat([]byte("notebook"), notebookLocalAttachmentLimit/8+1)
	var encrypted []byte
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasPrefix(r.URL.Path, "/section/sshsail-attachment-") {
			t.Error("request did not target a separate attachment")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Method {
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("upload may overwrite an existing object")
			}
			var err error
			encrypted, err = io.ReadAll(r.Body)
			if err != nil || bytes.Contains(encrypted, raw[:1024]) {
				t.Error("attachment was not uploaded as ciphertext", err)
			}
			w.WriteHeader(http.StatusCreated)
		case "GET":
			w.Header().Set("ETag", `"attachment"`)
			_, _ = w.Write(encrypted)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	target := syncPrefs{Kind: "WebDAV", URL: server.URL + "/section/backup.ssbak", AllowHTTP: true}
	if _, err := uploadNotebookAttachment(ctx, target, "small.png", raw[:notebookLocalAttachmentLimit]); err == nil || calls != 0 {
		t.Fatal("a local-size attachment was sent to the cloud")
	}
	if _, err := uploadNotebookAttachment(ctx, target, "huge.zip", make([]byte, notebookCloudAttachmentLimit+1)); !errors.Is(err, errNotebookAttachmentTooLarge) || calls != 0 {
		t.Fatal("an oversized attachment reached the sync service", err)
	}
	block, err := uploadNotebookAttachment(ctx, target, "大图片.png", raw)
	if err != nil || block.Kind != "cloud-file" {
		t.Fatalf("cloud upload failed: %v", err)
	}
	dest := target
	dest.ID, dest.URL = rand.Text(), server.URL+"/section/other.ssbak"
	got, err := downloadNotebookAttachment(ctx, dest, block)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatal("downloaded attachment differs", err)
	}
	encrypted[0] ^= 1
	if _, err := downloadNotebookAttachment(ctx, dest, block); err == nil {
		t.Fatal("corrupted cloud attachment was accepted")
	}
	dest.URL = server.URL + "/another/backup.ssbak"
	if _, err := downloadNotebookAttachment(ctx, dest, block); err == nil || calls != 3 {
		t.Fatal("attempted to download an attachment from a different target", err)
	}

	block.ID = rand.Text()
	dir := t.TempDir()
	file := filepath.Join(dir, notebookIndex)
	page := rand.Text()
	_, err = changeNotes(file, func(l *noteLibrary) error {
		l.Folders = []string{"Work", "Work/Attachments"}
		l.Notes = []libraryNote{{ID: page, Title: "Attachments", Folder: "Work/Attachments", Canvas: true}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = saveNotebookPage(file, page, notebookPage{Blocks: []notebookBlock{block}}); err != nil {
		t.Fatal(err)
	}
	book, err := loadNotebookBackup(file)
	if err != nil {
		t.Fatal(err)
	}
	r := portable(Settings{}, book, false)
	if len(r["note-file/"+block.Asset]) != 0 || len(r["note-image/"+block.Asset]) != 0 {
		t.Fatal("cloud attachment was embedded in the backup")
	}
	_, restored, err := restorePortable(r, Settings{}, noteLibrary{})
	if err != nil || *restored.Notes[0].Document.Blocks[0].Cloud != *block.Cloud {
		t.Fatal("backup did not preserve the cloud attachment reference", err)
	}
	archive := filepath.Join(dir, "export.ssnotes")
	if err := writeNotebookArchive(file, archive); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(t.TempDir(), notebookIndex)
	imported, err := readNotebookArchive(fresh, archive)
	if err != nil {
		t.Fatal(err)
	}
	importedPage, err := readNotebookPage(fresh, imported.Notes[0].ID)
	if err != nil || importedPage.Blocks[0].Asset != block.Asset || *importedPage.Blocks[0].Cloud != *block.Cloud {
		t.Fatal("archive import changed the location of the cloud attachment", err)
	}
}

func TestNotebookAttachmentSnippetParts(t *testing.T) {
	data := bytes.Repeat([]byte("original"), notebookSnippetPart/8+1)
	var saved map[string]snippetFile
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/gists":
			var payload remoteSnippet
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			saved = payload.Files
			if payload.Public || len(saved) != 2 {
				t.Error("attachment was not split into a private snippet")
			}
			for name, part := range saved {
				if len(part.Content) > 7<<20 || !strings.HasPrefix(name, "attachment-") {
					t.Error("wrong snippet attachment part")
				}
			}
			_, _ = io.WriteString(w, `{"id":"attachment123","public":false}`)
		case r.Method == "GET" && r.URL.Path == "/gists/attachment123":
			files := make(map[string]snippetFile, len(saved))
			for name := range saved {
				files[name] = snippetFile{Truncated: true, RawURL: "https://" + r.Host + "/raw/" + name}
			}
			_ = json.NewEncoder(w).Encode(remoteSnippet{Files: files})
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/raw/"):
			_, _ = io.WriteString(w, saved[strings.TrimPrefix(r.URL.Path, "/raw/")].Content)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	original := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = original })
	keyring.MockInit()
	if err := keyring.Set(credentialsService, "notebook-test-token", "test-secret"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keyring.Delete(credentialsService, "notebook-test-token") })
	p := syncPrefs{Kind: "GitHub Gist", API: srv.URL, URL: "backup123", KeyRef: "notebook-test-token"}
	b, err := uploadNotebookAttachment(t.Context(), p, "large.pdf", data)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := downloadNotebookAttachment(t.Context(), p, b)
	if err != nil || !bytes.Equal(decoded, data) {
		t.Fatal("downloading the split snippet did not recover the file", err)
	}
}

type notebookInputHost struct {
	*historyTestHost
	a *workspace
}

func (h notebookInputHost) SetAccessibility(nodes []fego.AccessNode) {
	h.historyTestHost.SetAccessibility(nodes)
	h.a.captureNotebookCaret(nodes)
}

func (h notebookInputHost) TextInput(active bool, caret image.Rectangle) {
	h.a.setUIInput(h.Tester, active, caret)
}

// Simulate a desktop where no screen reader has requested the native tree.
type notebookLazyHost struct{ notebookInputHost }

func (h notebookLazyHost) AccessibilityActive() bool {
	return h.a.needsNotebookSelection()
}

// Look for the face itself, ignoring the blue caret and focus outline.
func notebookHasSmiley(img *image.RGBA, bounds image.Rectangle) bool {
	b := bounds.Intersect(img.Rect)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if int(c.R) > int(c.B)+40 && int(c.G) > int(c.B)+20 {
				return true
			}
		}
	}
	return false
}

func TestNotebookCaretWithoutScreenReader(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sidebar bool
		scale   int
	}{
		{"tab", false, 1}, {"sidebar", true, 1},
		{"tab 2x", false, 2}, {"sidebar 2x", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scale := float32(tc.scale)
			a := &workspace{w: &fego.Window{}, ctx: t.Context(), windowContentScale: scale}
			a.build()
			n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
			a.notes = n
			id := n.newNotebookPage("", nil)
			b := notebookBlock{ID: rand.Text(), Kind: "text", X: 20, Y: 20, Width: 280, Height: 112, Text: "第一行\n甲🙂乙"}
			plain := notebookBlock{ID: rand.Text(), Kind: "text", X: 20, Y: 160, Width: 280, Height: 112, Text: "甲乙\n丙丁"}
			if _, err := saveNotebookPage(n.file, id, notebookPage{Blocks: []notebookBlock{b, plain}}); err != nil {
				t.Fatal(err)
			}
			host := notebookLazyHost{notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
				Document: a.doc, Width: 1440 * tc.scale, Height: 920 * tc.scale, Scale: scale,
			}}, a: a}}
			a.view = a.doc.Mount(host)
			defer a.view.Close()
			if tc.sidebar {
				a.active = &tab{}
				a.noteOwner = a.active
				n.openCompactCanvas(n.lib.Notes[n.lib.index(id)])
			} else {
				n.openNotebook(id)
			}
			c := a.editingNotebookCanvas()
			defer c.close()
			if tc.scale == 2 {
				// Force a screen with a grayscale-only font in the high-DPI cases.
				c.emojiFont = &notebookEmojiFont{
					system: notebookTestEmojiSource{image.NewGray(image.Rect(0, 0, 20, 20))},
					cache:  make(map[rune]image.Image),
				}
			}
			frame := func() {
				for range 4 {
					a.Event(fego.Event{Kind: fego.Paint})
				}
			}
			click := func(x, y float32) {
				e := fego.Event{Kind: fego.PointerDown, Button: 1, X: x, Y: y}
				a.Event(e)
				frame()
				e.Kind = fego.PointerUp
				a.Event(e)
				frame()
			}
			frame()
			if host.AccessibilityActive() {
				t.Fatal("idle notebook requested the accessibility tree")
			}
			row := c.widgets[plain.ID].editor.Bounds()
			click((row.X+row.W-20)*scale, (row.Y+row.H-12)*scale)
			if c.caret.item != plain.ID || c.caret.offset != 5 {
				t.Fatalf("plain text click lost its caret: %+v", c.caret)
			}
			w := c.widgets[b.ID]
			field := w.richText.Bounds()
			pos := w.flow.caretRect(6)
			click((field.X+pos.X)*scale, (field.Y+pos.Y+pos.H/2)*scale)
			if c.caret.item != b.ID || w.flow.caret.offset != 6 || w.accessID == 0 {
				t.Fatalf("second-line click lost its caret: %+v", c.caret)
			}
			for _, label := range []string{"表情符号", "😀"} {
				r := host.node(label).Bounds
				if r.Empty() {
					t.Fatalf("missing %s", label)
				}
				if label == "😀" && !notebookHasSmiley(host.Snapshot(), r) {
					t.Fatal("monochrome emoji in picker")
				}
				click(float32(r.Min.X+r.Dx()/2), float32(r.Min.Y+r.Dy()/2))
			}
			start, end := w.flow.caretRect(6), w.flow.caretRect(7)
			emojiRect := image.Rect(int((field.X+start.X)*scale), int((field.Y+start.Y)*scale),
				int((field.X+end.X)*scale), int((field.Y+start.Y+start.H)*scale))
			if !notebookHasSmiley(host.Snapshot(), emojiRect) {
				t.Fatal("monochrome emoji in note text")
			}
			if w.editor.Text() != "第一行\n甲🙂😀乙" || w.flow.caret.offset != 7 || !w.editor.ContainsFocus() {
				t.Fatalf("emoji inserted at wrong position: %+v", c.caret)
			}
			a.Event(fego.Event{Kind: fego.Text, Text: "好"})
			frame()
			if got := c.block(b.ID).Text; got != "第一行\n甲🙂😀好乙" {
				t.Fatalf("typing after emoji: %q", got)
			}
		})
	}
}

func TestNotebookDeletesBlankRowBesideInlineAttachment(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1280, Height: 800, Scale: 1,
	}}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	n.openNotebook(n.newNotebookPage("", nil))
	c := n.canvas
	text := notebookBlock{ID: rand.Text(), Kind: "text", Width: 420, Height: 112}
	token, _ := text.addObject(notebookBlock{Kind: "file", Text: "report.pdf", Asset: rand.Text(), Width: 280, Height: 90})
	text.Text = "正文 " + string(token)
	blank := notebookBlock{ID: rand.Text(), Kind: "text", Text: "\n", Width: 420, Height: 112}
	c.insert(notebookBlock{Kind: "group", X: 28, Y: 40, Width: 420, Height: 112, Items: []notebookBlock{text, blank}}, false)
	group := &c.page.Blocks[0]
	frame := func() {
		for range 4 {
			a.Event(fego.Event{Kind: fego.Paint})
		}
	}
	click := func(x, y float32) {
		e := fego.Event{Kind: fego.PointerDown, X: x, Y: y, Button: 1}
		a.Event(e)
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	frame()
	w := c.widgets[group.ID]
	row := w.items[1].editor.Bounds()
	edge := w.frame.Bounds().X + 1
	click(edge, row.Y+14)
	if c.caret.item != blank.ID || c.caret.offset != 0 {
		t.Fatalf("clicking the blank row's edge did not focus it: %+v", c.caret)
	}
	secondLine := w.items[1].flow.caretRect(1)
	click(edge, row.Y+secondLine.Y+secondLine.H/2)
	if c.caret.item != blank.ID || c.caret.offset != 1 {
		t.Fatalf("clicking the second empty line put the caret in the wrong line: %+v", c.caret)
	}
	click(edge, row.Y+14)
	originalHeight := c.blockHeight(*group)
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Backspace"})
	frame()
	if len(group.Items) != 2 || group.Items[1].Text != "" {
		t.Fatalf("Backspace should remove only one of the two empty lines: %+v", group.Items)
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Backspace"})
	frame()
	if len(group.Items) != 1 || group.Items[0].Text != text.Text || group.Items[0].object(token) == nil {
		t.Fatalf("Backspace should remove the empty row and preserve the attachment and text: %+v", group.Items)
	}
	if c.blockHeight(*group) >= originalHeight || c.caret.item != text.ID || c.caret.offset != utf8.RuneCountInString(text.Text) {
		t.Fatalf("did not collapse the group and put the caret after the attachment: %+v", c.caret)
	}

	c.insertLineBesideItem(group.ID, text.ID, false)
	frame()
	if len(group.Items) != 2 {
		t.Fatalf("could not add a blank row: %+v", group.Items)
	}
	editor := c.widgets[group.ID].items[0].editor.Bounds()
	click(editor.X+editor.W-16, editor.Y+editor.H/2)
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Delete"})
	frame()
	if len(group.Items) != 1 || group.Items[0].Text != text.Text || group.Items[0].object(token) == nil {
		t.Fatalf("Delete from the attachment line should remove the following blank row: %+v", group.Items)
	}
	if !c.flush() {
		t.Fatal(c.status.Text())
	}
	saved, err := readNotebookPage(n.file, c.id)
	if err != nil || len(saved.Blocks) != 1 || len(saved.Blocks[0].Items) != 1 ||
		saved.Blocks[0].Items[0].Text != text.Text || saved.Blocks[0].Items[0].object(token) == nil {
		t.Fatalf("saved note lost text or the attachment, or kept a blank row: %+v (%v)", saved, err)
	}
}

func TestNotebookTableMenuInsertsOnePlainLine(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context(), cfg: Settings{Theme: "dark"}}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1280, Height: 800, Scale: 1,
	}}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	n.openNotebook(n.newNotebookPage("", nil))
	c := n.canvas
	table := func() notebookBlock {
		return notebookBlock{ID: rand.Text(), Kind: "table", Width: 280, Height: 112, Table: [][]string{{"", ""}}}
	}
	first, second := table(), table()
	c.insert(notebookBlock{Kind: "group", X: 28, Y: 40, Width: 420, Height: 112, Items: []notebookBlock{first, second}}, false)
	frame := func() {
		for range 4 {
			a.view.Event(fego.Event{Kind: fego.Paint})
			a.layoutNotebook()
		}
	}
	click := func(node fego.AccessNode) {
		t.Helper()
		if node.Bounds.Empty() {
			t.Fatalf("missing notebook control: %q", node.Label)
		}
		x, y := node.Bounds.Min.X+node.Bounds.Dx()/2, node.Bounds.Min.Y+node.Bounds.Dy()/2
		a.Event(fego.Event{Kind: fego.PointerDown, X: float32(x), Y: float32(y), Button: 1})
		a.Event(fego.Event{Kind: fego.PointerUp, X: float32(x), Y: float32(y), Button: 1})
		frame()
	}
	group := &c.page.Blocks[0]
	menu := func(label string, disabled ...bool) {
		t.Helper()
		i := slices.IndexFunc(group.Items, func(b notebookBlock) bool { return b.ID == second.ID })
		r := c.widgets[group.ID].items[i].slot.Bounds()
		for _, node := range host.nodes {
			if node.Label == "更多" && float32(node.Bounds.Min.Y) >= r.Y && float32(node.Bounds.Min.Y) < r.Y+r.H {
				click(node)
				for _, item := range host.nodes {
					if item.Parent == node.ID && item.Label == label {
						wantDisabled := len(disabled) > 0 && disabled[0]
						if item.Disabled != wantDisabled {
							t.Fatalf("%q disabled = %v, want %v", label, item.Disabled, wantDisabled)
						}
						click(item)
						if wantDisabled {
							a.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
							frame()
						}
						return
					}
				}
			}
		}
		t.Fatalf("missing table menu entry %q", label)
	}
	frame()
	menu("前回车")
	menu("后回车")
	if len(group.Items) != 4 || group.Items[0].ID != first.ID || group.Items[2].ID != second.ID {
		t.Fatalf("line insertion moved or replaced the tables: %+v", group.Items)
	}
	for _, i := range []int{1, 3} {
		if group.Items[i].Kind != "text" || group.Items[i].Text != "" {
			t.Errorf("one menu click created more than one line: %+v", group.Items[i])
		}
	}
	click(host.node("页面名称"))
	widgets := c.widgets[group.ID].items
	snapshot := host.Snapshot()
	for _, i := range []int{1, 3} {
		r := widgets[i].slot.Bounds()
		if height := widgets[i].editor.WrappedContentHeight(); r.H != height {
			t.Errorf("blank row height = %v, want %v", r.H, height)
		}
		if got := snapshot.RGBAAt(int(r.X+r.W/2), int(r.Y+r.H/2)); got != ui.Light.Background {
			t.Errorf("the blank row painted a dark fill: %v", got)
		}
	}
	menu("后回车")
	if len(group.Items) != 4 || group.Items[3].Text != "\n" {
		t.Fatalf("the second click did not add exactly one line: %+v", group.Items)
	}
	menu("删除后空行")
	if len(group.Items) != 4 || group.Items[3].Text != "" {
		t.Fatalf("one click should remove only one of two blank lines: %+v", group.Items)
	}
	menu("删除后空行")
	menu("删除前空行")
	menu("删除前空行", true)
	menu("删除后空行", true)
	if len(group.Items) != 2 || group.Items[0].ID != first.ID || group.Items[1].ID != second.ID {
		t.Fatalf("removing blank lines moved or removed a table: %+v", group.Items)
	}
}

func TestNotebookCodeEditingSurface(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1360, Height: 850, Scale: 1,
	}}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	n.openNotebook(n.newNotebookPage("", nil))
	c := n.canvas
	text := "echo hello\n\t" + strings.Repeat("log ", 15) + "\nexit"
	c.insert(notebookBlock{Kind: "group", X: 28, Y: 30, Width: 320, Items: []notebookBlock{
		{ID: rand.Text(), Kind: "text", Text: "示例"},
		{ID: rand.Text(), Kind: "code", Text: text},
	}}, false)
	frame := func() {
		for range 4 {
			a.view.Event(fego.Event{Kind: fego.Paint})
			a.layoutNotebook()
		}
	}
	frame()
	group := c.widgets[c.page.Blocks[0].ID]
	w := group.items[1]
	bounds := w.richText.Bounds()
	normal := host.Snapshot()
	if len(w.flow.lines) <= 3 || len(w.flow.runs) < 2 || !strings.HasPrefix(w.flow.runs[1].text, "    ") {
		t.Fatal("missing soft wrap or tab expansion")
	}
	for _, theme := range []string{"light", "dark"} {
		a.cfg.Theme = theme
		a.applyTheme()
		a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: host.node("代码块").ID, Action: "setCaret", Text: "4"})
		frame()
		if !w.editor.ContainsFocus() || w.richText.Bounds() != bounds || w.flow.caret.offset != 4 {
			t.Fatalf("%s: focusing code moved the block or lost the caret", theme)
		}
		edited := host.Snapshot()
		r := remotePixelBounds(bounds, 1)
		caret := w.flow.caretRect(4)
		for y := 0; y < r.Dy(); y++ {
			for x := 0; x < r.Dx(); x++ {
				if math.Abs(float64(x)-float64(caret.X)) <= 2 {
					continue
				}
				pos := r.Min.Add(image.Pt(x, y))
				if normal.RGBAAt(pos.X, pos.Y) != edited.RGBAAt(pos.X, pos.Y) {
					t.Fatalf("%s: focus changed code at %v", theme, pos)
				}
			}
		}
		plain := group.items[0].editor.Bounds()
		if edited.RGBAAt(int(plain.X+plain.W-18), int(plain.Y+plain.H/2)) != ui.Light.Background {
			t.Fatal("plain text above the code gained an inner frame")
		}
	}
	a.Event(fego.Event{Kind: fego.Text, Text: "!"})
	frame()
	if w.editor.Text() != "echo!"+text[4:] {
		t.Fatal("text not inserted at the visible caret")
	}
}

func TestNotebookTableLinksAndCharacters(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context(), cfg: Settings{Theme: "dark"}}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1360, Height: 850, Scale: 1,
	}}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	n.openNotebook(n.newNotebookPage("", nil))
	c := n.canvas
	code := notebookBlock{ID: rand.Text(), Kind: "code", Text: "  echo hi", Width: 280, Height: 112}
	c.insert(notebookBlock{Kind: "group", X: 28, Y: 30, Width: 440, Height: 112, Items: []notebookBlock{code}}, false)
	frame := func() {
		for range 4 {
			a.view.Event(fego.Event{Kind: fego.Paint})
			a.layoutNotebook()
		}
	}
	clickNode := func(node fego.AccessNode) {
		t.Helper()
		if node.Bounds.Empty() {
			t.Fatalf("missing notebook control: %q", node.Label)
		}
		e := fego.Event{Kind: fego.PointerDown, Button: 1, X: float32(node.Bounds.Min.X + node.Bounds.Dx()/2),
			Y: float32(node.Bounds.Min.Y + node.Bounds.Dy()/2)}
		a.Event(e)
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	click := func(label string) {
		t.Helper()
		node := host.node(label)
		if node.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		clickNode(node)
	}
	typeText := func(value string) {
		a.Event(fego.Event{Kind: fego.Text, Text: value})
		frame()
	}
	frame()
	group := &c.page.Blocks[0]
	if host.node("代码块前插入").ID != 0 || host.node("代码块后插入").ID != 0 {
		t.Fatal("the code still has individual side inputs")
	}
	click("更多")
	click("前回车")
	if len(group.Items) != 2 || group.Items[0].Text != "" || !host.node("内容块").Focused {
		t.Fatalf("the menu did not insert a line before the code: %+v", group.Items)
	}
	click("更多")
	click("后回车")
	typeText("前文后文")
	if len(group.Items) != 3 || group.Items[1].ID != code.ID || group.Items[1].Text != code.Text ||
		group.Items[2].Text != "前文后文" {
		t.Fatalf("the menu did not add a line after the code: %+v", group.Items)
	}

	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: c.widgets[group.ID].items[2].accessID, Action: "setCaret", Text: "2"})
	frame()
	click("插入表格")
	choice := host.node("7 列 × 3 行")
	a.Event(fego.Event{Kind: fego.PointerMove, X: float32(choice.Bounds.Min.X + choice.Bounds.Dx()/2),
		Y: float32(choice.Bounds.Min.Y + choice.Bounds.Dy()/2)})
	frame()
	clickNode(choice)
	if len(c.page.Blocks) != 1 || len(group.Items) != 5 || group.Items[3].Kind != "table" ||
		group.Items[2].Text != "前文" || group.Items[4].Text != "后文" || !host.node("单元格 1，1").Focused {
		t.Fatalf("the table was not inserted at the caret in the same block: %+v", group.Items)
	}
	if got := len(group.Items[3].Table); got != 3 {
		t.Fatalf("selected 3 rows, got %d", got)
	}
	grid := c.widgets[group.ID].items[3].table
	emptyHeight := grid.rows[0].row.Bounds().H
	for _, row := range grid.rows {
		if len(row.fields) != 7 {
			t.Fatalf("selected 7 columns, got %d", len(row.fields))
		}
		for _, field := range row.fields {
			cell, first := field.Bounds(), grid.rows[0].fields[0].Bounds()
			if cell.W != first.W || cell.H != first.H || cell.H < c.tableMinRowHeight() {
				t.Fatalf("uneven empty table cells: first %v, other %v", first, cell)
			}
		}
	}
	snapshot := host.Snapshot()
	for _, field := range grid.rows[0].fields[1:] {
		cell := field.Bounds()
		x, y := int(cell.X), int(cell.Y+cell.H/2)
		if snapshot.RGBAAt(x, y) != ui.Light.InputBorder && snapshot.RGBAAt(x-1, y) != ui.Light.InputBorder {
			t.Errorf("missing visible column divider near x=%d", x)
		}
	}
	typeText("单元格内容")
	firstRow := grid.rows[0]
	if firstRow.row.Bounds().H < firstRow.fields[0].WrappedContentHeight() ||
		grid.rows[1].row.Bounds().H != emptyHeight || grid.rows[2].row.Bounds().H != emptyHeight {
		t.Fatalf("one wrapped cell changed the wrong row heights: %v, %v, %v",
			firstRow.row.Bounds().H, grid.rows[1].row.Bounds().H, grid.rows[2].row.Bounds().H)
	}
	click("单元格 3，7")
	typeText("末格")
	tableMenu := func() uint64 {
		t.Helper()
		bounds := c.widgets[group.ID].items[3].slot.Bounds()
		for _, node := range host.nodes {
			if node.Label == "更多" && float32(node.Bounds.Min.Y) >= bounds.Y && float32(node.Bounds.Min.Y) < bounds.Y+bounds.H {
				clickNode(node)
				return node.ID
			}
		}
		t.Fatal("the table is missing a menu")
		return 0
	}
	tableMenu()
	click("前回车")
	tableMenu()
	click("后回车")
	if group.Items[2].Text != "前文\n" || group.Items[4].Text != "\n后文" ||
		group.Items[3].Table[0][0] != "单元格内容" || group.Items[3].Table[2][6] != "末格" {
		t.Fatalf("the table lost its cells or surrounding text: %+v", group.Items)
	}
	tableMenu()
	click("删除前空行")
	tableMenu()
	click("删除后空行")
	if group.Items[2].Text != "前文" || group.Items[4].Text != "后文" {
		t.Fatalf("deleting blank lines changed adjacent text: %+v", group.Items)
	}
	tableMenu()
	for _, label := range []string{"删除前空行", "删除后空行"} {
		if node := host.node(label); node.ID == 0 || !node.Disabled {
			t.Errorf("%q should be disabled with adjacent text", label)
		}
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
	frame()

	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: c.widgets[group.ID].items[4].accessID, Action: "setSelection", Text: "0:2"})
	frame()
	click("插入链接")
	linkField := func(label string) fego.AccessNode {
		for _, node := range host.nodes {
			if node.Role == "input" && node.Label == label {
				return node
			}
		}
		return fego.AccessNode{}
	}
	if linkField("显示文字").Value != "后文" {
		t.Fatal("the link form did not prefill the selected text")
	}
	address := linkField("链接地址")
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: address.ID, Action: "setValue", Text: "file:///etc/hosts"})
	click("插入")
	if a.currentDialog() == nil {
		t.Fatal("a non-web link was accepted")
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: address.ID, Action: "setValue", Text: "https://example.com/docs"})
	click("插入")
	part := &group.Items[4]
	if len(part.Objects) != 1 || part.Objects[0].Block.URL != "https://example.com/docs" ||
		part.Text != string(part.Objects[0].Token) {
		t.Fatalf("the selected text was not replaced by an inline link: %+v", part)
	}

	click("符号")
	click("₹")
	click("表情符号")
	click("动物和自然")
	click("🐸")
	if got := a.filterNotebookClipboard(part.Text, true); got != "后文₹🐸" {
		t.Fatalf("the link or characters did not copy as text: %q", got)
	}
	runs := c.widgets[group.ID].items[4].flow.runs
	if !slices.ContainsFunc(runs, func(run notebookTextRun) bool { return notebookEmojiHasColor(run.emoji) }) {
		t.Fatal("the inserted frog was not rendered in color")
	}

	click("页面颜色")
	click("#E8F1F8")
	paper := c.layer.Bounds()
	if got := host.Snapshot().RGBAAt(int(paper.X+5), int(paper.Y+5)); got != ui.RGB(232, 241, 248) {
		t.Fatalf("the page color did not paint the canvas: %v", got)
	}
	if !c.flush() {
		t.Fatal(c.status.Text())
	}
	saved, err := readNotebookPage(n.file, c.id)
	if err != nil || len(saved.Blocks) != 1 || len(saved.Blocks[0].Items) != 5 || saved.Color != 0xE8F1F8 ||
		saved.Blocks[0].Items[3].Table[2][6] != "末格" || !strings.Contains(saved.text(), "单元格内容") ||
		!strings.HasSuffix(saved.Blocks[0].Items[4].Text, "₹🐸") || saved.Blocks[0].Items[4].Objects[0].Block.URL != "https://example.com/docs" {
		t.Fatalf("the saved note did not retain the table and page color: %+v, %v", saved, err)
	}
	click("页面颜色")
	click("无颜色")
	if c.page.Color != 0 || host.Snapshot().RGBAAt(int(paper.X+5), int(paper.Y+5)) != ui.Light.Background {
		t.Fatal("clearing the page color did not restore the white background")
	}
	menu := tableMenu()
	for _, node := range host.nodes {
		if node.Parent == menu && node.Label == "删除" {
			clickNode(node)
			break
		}
	}
	click("确定")
	if len(group.Items) != 4 || group.Items[1].Text != code.Text {
		t.Fatal("deleting the table affected its surrounding content")
	}
}

func TestNotebookFormatsAndInlineObjectsAtCaret(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context(), cfg: Settings{Theme: "dark"}}
	a.build()
	n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
	a.notes = n
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1480, Height: 880, Scale: 1,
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
		if node.Bounds.Empty() {
			t.Fatalf("missing %q", label)
		}
		r := node.Bounds
		e := fego.Event{Kind: fego.PointerDown, Button: 1, X: float32(r.Min.X + r.Dx()/2), Y: float32(r.Min.Y + r.Dy()/2)}
		a.Event(e)
		frame()
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	frame()
	paper := c.layer.Bounds()
	if got := host.Snapshot().RGBAAt(int(paper.X+5), int(paper.Y+5)); got != ui.Light.Background {
		t.Fatalf("dark theme changed the modal notebook paper: %v", got)
	}
	if host.node("添加文本框").ID != 0 || host.node("粘贴截图").ID != 0 || host.node("添加标题").ID != 0 {
		t.Fatal("the redundant toolbar buttons are still present")
	}
	for _, action := range []string{"添加代码块", "添加任务", "插入图片", "添加附件"} {
		click(action)
		if c.status.Text() != "请先在内容块内选择插入位置" || len(c.page.Blocks) != 0 || c.draft != nil || a.fileDialogOpen {
			t.Fatalf("%s started an insertion without a caret", action)
		}
	}
	c.message("")
	c.insert(notebookBlock{Kind: "text", Text: "前文命令后文", X: 24, Y: 24, Width: 400, Height: 112}, false)
	frame()
	first := host.node("内容块")
	if host.node("字号").ID == 0 || host.node("文字颜色").ID == 0 || host.node("加粗").ID == 0 ||
		host.node("斜体").ID == 0 || host.node("下划线").ID == 0 {
		t.Fatal("formatting actions are missing without a selection")
	}
	firstID := c.page.Blocks[0].ID
	beforeFormat := c.widgets[firstID]
	x, y := c.x, c.y
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: first.ID, Action: "setSelection", Text: "0:2"})
	frame()
	click("字号")
	click("24")
	click("文字颜色")
	for _, label := range []string{"自动", "#FFFFFF", "#FDEADA", "标准颜色", "#7030A0"} {
		if host.node(label).ID == 0 {
			t.Fatalf("missing %q in the palette", label)
		}
	}
	click("#FF0000")
	click("加粗")
	click("斜体")
	click("下划线")
	click("删除线")
	style := notebookFormat{Start: 0, End: 2, notebookTextStyle: notebookTextStyle{
		Size: 24, Color: notebookColorRGB | 0xFF0000, Bold: true, Italic: true, Underline: true, Strikethrough: true,
	}}
	if formats := c.page.Blocks[0].Formats; len(formats) != 1 || formats[0] != style {
		t.Fatalf("formatting was not applied only to the selection: %+v", formats)
	}
	if c.widgets[firstID] != beforeFormat || c.x != x || c.y != y || beforeFormat.previewHeight <= 20 {
		t.Fatal("formatting rebuilt, moved or failed to paint the block")
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: first.ID, Action: "setCaret", Text: "1"})
	frame()
	if !beforeFormat.editor.ContainsFocus() || beforeFormat.italicLayer == nil ||
		!slices.ContainsFunc(beforeFormat.flow.runs, func(run notebookTextRun) bool {
			return run.text == "前文" && run.size == 24 && run.bold && run.italic && run.underline &&
				run.strikethrough && run.ink == ui.RGB(255, 0, 0)
		}) {
		t.Fatal("the formatted text vanished when the caret entered the block")
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: first.ID, Action: "setSelection", Text: "2:4"})
	click("添加代码块")
	if len(c.page.Blocks) != 1 {
		t.Fatal("the code uses a separate canvas block")
	}
	block := &c.page.Blocks[0]
	items := block.Items
	if len(items) != 3 || items[0].Text != "前文" || items[1].Kind != "code" ||
		items[1].Text != "命令" || items[2].Text != "后文" {
		t.Fatalf("incorrect selection split: %+v", items)
	}
	if len(items[0].Formats) != 1 || items[0].Formats[0] != style {
		t.Fatal("inserting code lost styles in the remaining text")
	}
	w := c.widgets[block.ID]
	firstLine, codeLine, nextLine := w.items[0].editor.Bounds(), w.items[1].editor.Bounds(), w.items[2].editor.Bounds()
	if codeLine.Y < firstLine.Y+firstLine.H || nextLine.Y < codeLine.Y+codeLine.H || !w.items[1].editor.ContainsFocus() {
		t.Fatal("the code did not open on its own line with focus")
	}
	for _, key := range []string{"Home", "Tab", "End", "Enter"} {
		a.Event(fego.Event{Kind: fego.KeyDown, Key: key})
	}
	frame()
	if items[1].Text != "    命令\n    " {
		t.Fatalf("code indentation not retained: %q", items[1].Text)
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: host.node("内容块").ID, Action: "focus"})
	frame()
	if !w.items[0].editor.ContainsFocus() {
		t.Fatal("text above the code did not accept focus")
	}
	for _, theme := range []string{"light", "dark"} {
		a.cfg.Theme = theme
		a.applyTheme()
		frame()
		textBounds := w.items[0].editor.Bounds()
		screenshot := host.Snapshot()
		for dy := -2; dy <= 1; dy++ {
			if got := screenshot.RGBAAt(int(textBounds.X+textBounds.W/2), int(textBounds.Y)+dy); got != ui.Light.Background {
				t.Fatalf("text gained its own border when focused in %s theme: %v", theme, got)
			}
		}
	}
	var codeMenu fego.AccessNode
	codeSlot := w.items[1].slot.Bounds()
	for _, node := range host.nodes {
		if node.Role == "text" && node.Label == "代码块" {
			t.Fatal("the code block still has a title bar")
		}
		if node.Label == "更多" {
			if float32(node.Bounds.Min.Y) < codeSlot.Y-1 || float32(node.Bounds.Max.Y) > codeSlot.Y+codeSlot.H+1 {
				t.Fatal("text inside the content block has its own item menu")
			}
			codeMenu = node
		}
	}
	a.Event(fego.Event{Kind: fego.AccessAction, AccessID: codeMenu.ID, Action: "press"})
	frame()
	if codeMenu.ID == 0 || host.node("复制").ID == 0 || host.node("删除").ID == 0 {
		t.Fatalf("the code block is missing the internal copy/delete menu: %+v", codeMenu)
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
	frame()
	var next fego.AccessNode
	for _, node := range host.nodes {
		if node.Role == "input" && node.Value == "后文" {
			next = node
			break
		}
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: next.ID, Action: "setCaret", Text: "1"})
	click("添加任务")
	tail := &block.Items[2]
	if len(c.page.Blocks) != 1 || len(block.Items) != 3 || len(tail.Objects) != 1 ||
		tail.Text != "后\n"+string(tail.Objects[0].Token)+"文" || tail.Objects[0].Block.Kind != "task" || c.caret.offset != 3 {
		t.Fatalf("the checkbox did not start a new line in the original block: %+v", tail)
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter", Alt: true})
	frame()
	if !tail.Objects[0].Block.Checked {
		t.Fatal("the inline checkbox is not accessible from the caret")
	}
	host.SetClipboard("待办")
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "v", Control: true})
	frame()
	if tail.Text != "后\n"+string(tail.Objects[0].Token)+"待办文" {
		t.Fatal("text paste did not follow the checkbox")
	}
	for i, run := range w.items[2].flow.runs {
		if run.kind == "task" {
			next := w.items[2].flow.runs[i+1]
			if next.kind != "" || math.Abs(float64(run.y+run.height/2-next.y-next.height/2)) > .01 {
				t.Fatal("the checkbox and its task text are vertically misaligned")
			}
		}
	}
	attachment := notebookBlock{Kind: "file", Text: strings.Repeat("report-", 12) + "backup.pdf", Asset: rand.Text(), Width: 280, Height: 90}
	// Simulate returning from the file picker after frames have painted with the toolbar focused.
	choose := func(button int, label string, asset notebookBlock) {
		t.Helper()
		var at notebookCaret
		c.insertButtons[button].OnClick(func() { at = c.caret })
		click(label)
		if at.block != block.ID || at.item != tail.ID || !c.placeAttachment(asset, at) {
			t.Fatalf("%s lost the insertion point: %+v", label, at)
		}
		frame()
	}
	choose(3, "添加附件", attachment)
	if len(c.page.Blocks) != 1 || len(block.Items) != 3 || len(tail.Objects) != 2 ||
		tail.Objects[1].Block.Asset != attachment.Asset {
		t.Fatal("the file was not inserted into the text")
	}
	if err := writeNotebookFile(n.file, notebookFiles, attachment.Asset, []byte("test attachment")); err != nil {
		t.Fatal(err)
	}
	frame()
	picture := notebookBlock{Kind: "image", Asset: rand.Text(), Width: 120, Height: 84}
	choose(2, "插入图片", picture)
	if len(c.page.Blocks) != 1 || len(block.Items) != 3 || len(tail.Objects) != 3 ||
		tail.Objects[2].Block.Asset != picture.Asset {
		t.Fatal("the image was not inserted into the text")
	}
	frame()
	orig := tail.Text
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Backspace"})
	frame()
	if strings.ContainsRune(tail.Text, tail.Objects[2].Token) || !strings.HasSuffix(tail.Text, "文") {
		t.Fatal("backspace did not delete just the image")
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "z", Control: true})
	frame()
	if tail.Text != orig {
		t.Fatal("undo did not recover the inline image")
	}
	c.flowSelect(utf8.RuneCountInString(tail.Text)-1, utf8.RuneCountInString(tail.Text)-1)
	frame()
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Delete"})
	frame()
	if strings.ContainsRune(tail.Text, tail.Objects[2].Token) || !strings.HasSuffix(tail.Text, "文") {
		t.Fatal("delete did not remove the image beside the caret")
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "z", Control: true})
	frame()
	img := image.NewRGBA(image.Rect(0, 0, 120, 60))
	captionColor := color.RGBA{R: 102, G: 160, B: 224, A: 255}
	draw.Draw(img, img.Bounds(), image.NewUniform(captionColor), image.Point{}, draw.Src)
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, img); err != nil {
		t.Fatal(err)
	}
	if err := writeNotebookFile(n.file, notebookImages, picture.Asset, pngData.Bytes()); err != nil {
		t.Fatal(err)
	}
	w = c.widgets[block.ID]
	field := w.items[2]
	field.flow.images = map[rune]image.Image{tail.Objects[2].Token: img}
	field.richText.Refresh()
	frame()
	if len(field.flow.lines) != 2 ||
		field.flow.caretRect(utf8.RuneCountInString(tail.Text)-1).X <= field.flow.caretRect(utf8.RuneCountInString(tail.Text)-2).X {
		t.Fatal("media forced a new line before running out of width")
	}
	var pictureRun, attachmentRun notebookTextRun
	for _, run := range field.flow.runs {
		switch run.kind {
		case "image":
			pictureRun = run
		case "file":
			attachmentRun = run
		}
	}
	anchor := field.richText.Bounds()
	x, y = anchor.X+field.flow.left+attachmentRun.x+4, anchor.Y+field.flow.top+attachmentRun.y+4
	tipX := int(x - 4 + attachmentRun.w/2)
	tipY := int(y - 4 + attachmentRun.height + 10)
	beforeTip := host.Snapshot().RGBAAt(tipX, tipY)
	a.Event(fego.Event{Kind: fego.PointerMove, X: x, Y: y})
	frame()
	ink := color.RGBA(a.cfg.colorTheme().Text)
	if got := host.Snapshot().RGBAAt(tipX, tipY); got != ink || got == beforeTip {
		t.Fatalf("attachment tooltip did not paint just below the attachment: %v", got)
	}
	e := fego.Event{Kind: fego.PointerDown, Button: 1, X: x, Y: y}
	a.Event(e)
	e.Kind = fego.PointerUp
	a.Event(e)
	frame()
	if host.node("下载").ID == 0 || host.node("删除").ID == 0 {
		t.Fatal("the inline attachment does not open its actions")
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
	frame()
	bounds := w.frame.Bounds()
	for _, item := range w.items {
		r := item.slot.Bounds()
		if r.W <= 0 || r.H <= 0 || r.X <= bounds.X || r.X+r.W >= bounds.X+bounds.W ||
			r.Y <= bounds.Y || r.Y+r.H >= bounds.Y+bounds.H {
			t.Fatalf("item rendered outside the common outline: item %v frame %v", r, bounds)
		}
	}
	screenshot := host.Snapshot()
	if got := screenshot.RGBAAt(int(anchor.X+field.flow.left+pictureRun.x+8), int(anchor.Y+field.flow.top+pictureRun.y+8)); got != captionColor {
		t.Fatalf("the image preview did not paint inside the common outline: %v", got)
	}
	block.Width = 180
	c.layout()
	frame()
	if len(field.flow.lines) <= 2 {
		t.Fatal("the inline objects did not wrap at a narrower width")
	}
	if !c.flush() {
		t.Fatal(c.status.Text())
	}
	library, err := loadNotebookBackup(n.file)
	if err != nil || !bytes.Equal(library.Files[attachment.Asset], []byte("test attachment")) {
		t.Fatal("the backup omitted the inline file", err)
	}
	archive := filepath.Join(t.TempDir(), "note.ssnotes")
	if err := writeNotebookArchive(n.file, archive); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), notebookIndex)
	imported, err := readNotebookArchive(dest, archive)
	if err != nil || len(imported.Notes) != 1 {
		t.Fatal("the notebook did not import", err)
	}
	copy, err := readNotebookPage(dest, imported.Notes[0].ID)
	if err != nil || len(copy.Blocks) != 1 || len(copy.Blocks[0].Items) != 3 ||
		len(copy.Blocks[0].Items[2].Objects) != 3 || copy.Blocks[0].Items[2].Objects[1].Block.Asset == attachment.Asset {
		t.Fatal("import did not retain the grouped items and remap the attachment", err)
	}
	if restored := copy.Blocks[0].Items[0].Formats; len(restored) != 1 || restored[0] != style {
		t.Fatal("the archive lost the selected word's formatting")
	}
	if raw, err := readNotebookFile(notebookPath(dest, notebookFiles, copy.Blocks[0].Items[2].Objects[1].Block.Asset)); err != nil ||
		!bytes.Equal(raw, []byte("test attachment")) {
		t.Fatal("the imported inline file is missing", err)
	}

	c.insert(notebookBlock{Kind: "text", X: 490, Y: 24, Width: 260, Height: 112}, false)
	frame()
	var second fego.AccessNode
	for _, node := range host.nodes {
		if node.Role == "input" && node.Label == "内容块" && node.Value == "" {
			second = node
			break
		}
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: second.ID, Action: "setCaret", Text: "0"})
	frame()
	click("加粗")
	click("删除线")
	click("字号")
	click("28")
	click("文字颜色")
	click("#4F81BD")
	if !c.formatStyle.Bold || !c.formatStyle.Strikethrough || c.formatSize.Text() != "28" || c.formatStyle.Color != notebookColorRGB|0x4F81BD {
		t.Fatalf("the toolbar did not indicate the pending style: %+v", c.formatStyle)
	}
	a.Event(fego.Event{Kind: fego.Text, Text: "新 文字"})
	frame()
	if b := c.page.Blocks[1]; b.Text != "新 文字" || len(b.Formats) != 1 ||
		b.Formats[0] != (notebookFormat{0, 4, notebookTextStyle{Size: 28, Color: notebookColorRGB | 0x4F81BD, Bold: true, Strikethrough: true}}) {
		t.Fatalf("typing without a selection did not use the selected style: %+v", b)
	}
	styled := c.widgets[c.page.Blocks[1].ID]
	flow, painted := &styled.flow, styled.richText.Bounds()
	if len(flow.runs) != 1 || len(flow.x) < 3 {
		t.Fatalf("the struck text did not paint as one run: %+v", flow.runs)
	}
	run := flow.runs[0]
	strike := host.Snapshot().RGBAAt(int(painted.X+flow.left+(flow.x[1]+flow.x[2])/2),
		int(painted.Y+flow.top+run.y+run.height*.58))
	if strike.R > 200 || strike.B <= strike.R {
		t.Fatalf("the strike did not extend through the middle of the text: %v", strike)
	}
	var other fego.AccessNode
	for _, node := range host.nodes {
		if node.Role == "input" && strings.HasSuffix(node.Value, "文") && strings.ContainsRune(node.Value, tail.Objects[0].Token) {
			other = node
			break
		}
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: other.ID, Action: "setCaret", Text: "0"})
	frame()
	a.Event(fego.Event{Kind: fego.Text, Text: "普通"})
	frame()
	tail = &c.page.Blocks[0].Items[2]
	if c.pending.item != "" || !strings.HasPrefix(tail.Text, "普通") || len(tail.Formats) != 0 {
		t.Fatal("the previous content block's typing style leaked into another block")
	}

	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: second.ID, Action: "setCaret", Text: "4"})
	frame()
	click("编号库")
	click("a.    b.    c.")
	press := func(key string) {
		a.Event(fego.Event{Kind: fego.KeyDown, Key: key})
		frame()
	}
	typeText := func(value string) {
		a.Event(fego.Event{Kind: fego.Text, Text: value})
		frame()
	}
	press("Enter")
	typeText("第二项")
	press("Enter")
	copyBody := func() string {
		return a.filterNotebookClipboard(styled.editor.Text(), true)
	}
	if got := copyBody(); got != "a. 新 文字\nb. 第二项\nc. " {
		t.Fatalf("numbering did not advance after Enter: %q", got)
	}
	press("Backspace")
	typeText("正文")
	press("Enter")
	if got := copyBody(); got != "a. 新 文字\nb. 第二项\n正文\n" {
		t.Fatalf("Backspace on the empty item did not stop numbering: %q", got)
	}
	click("项目符号库")
	click("○")
	typeText("第一项")
	press("Enter")
	typeText("第二项")
	press("Enter")
	press("Backspace")
	if got := copyBody(); got != "a. 新 文字\nb. 第二项\n正文\n○ 第一项\n○ 第二项\n" {
		t.Fatalf("the selected bullet did not continue and stop: %q", got)
	}
	lineAdvance := func() float32 {
		return styled.flow.lines[1].y - styled.flow.lines[0].y
	}
	baseline := lineAdvance()
	click("行距")
	for _, label := range []string{"默认", "1", "1.15", "1.5", "2", "2.5", "3"} {
		if host.node(label).ID == 0 {
			t.Fatalf("line spacing menu is missing %q", label)
		}
	}
	click("2")
	if got := lineAdvance(); math.Abs(float64(got-2*baseline)) > .01 || c.page.Blocks[1].LineSpacing != 200 {
		t.Fatalf("double spacing advanced by %v from a baseline of %v", got, baseline)
	}
	if !c.flush() {
		t.Fatal(c.status.Text())
	}
	persisted, err := readNotebookPage(n.file, c.id)
	if err != nil || len(persisted.Blocks) != 2 {
		t.Fatalf("the page did not save the new list: %v", err)
	}
	savedList := persisted.Blocks[1]
	if got := notebookPlainText(savedList.Text, "", savedList.inlineLabels()); got != copyBody() || savedList.LineSpacing != 200 {
		t.Fatalf("the page lost its list or line spacing after saving: %q, %v", got, savedList.LineSpacing)
	}
	click("行距")
	click("默认")
	if lineAdvance() != baseline || c.page.Blocks[1].LineSpacing != 0 {
		t.Fatal("resetting line spacing did not restore the original line positions")
	}
}

func TestNotebookFontSizeBadge(t *testing.T) {
	for _, scale := range []float32{1, 1.25, 1.75, 2} {
		a := &workspace{}
		c := &notebookCanvas{host: a.notebookHost(), page: notebookPage{
			Blocks: []notebookBlock{{ID: "block", Kind: "text", Text: "笔记"}},
		}}
		c.caret = notebookCaret{block: "block", item: "block", text: "笔记"}
		doc := ui.View(c.selectionTools())
		host := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: int(300 * scale), Height: int(100 * scale), Scale: scale}}
		view := doc.Mount(host)
		paint := func() { view.Event(fego.Event{Kind: fego.Paint}) }
		paint()
		button := host.node("字号").Bounds
		if button.Empty() || host.node("14").ID != 0 {
			t.Errorf("scale %g: the default size should only show the icon", scale)
		}
		c.pending = notebookTypingStyle{item: "block", style: notebookTextStyle{Size: 24}}
		c.updateSelectionTools()
		paint()
		badge := host.node("24").Bounds
		if badge.Empty() || !badge.In(button) || badge.Min.Y < button.Min.Y+button.Dy()/2 || badge.Dy() < int(12*scale) {
			t.Errorf("scale %g: the size is clipped or misplaced: badge %v button %v", scale, badge, button)
		}
		c.pending.clear()
		c.updateSelectionTools()
		paint()
		if host.node("24").ID != 0 || host.node("字号").Bounds != button {
			t.Errorf("scale %g: returning to the default size did not hide the value in place", scale)
		}
		view.Close()
	}
}

func TestNotebookTextStyleTracksEdits(t *testing.T) {
	style := notebookTextStyle{Size: 24, Color: 2, Bold: true}
	block := notebookBlock{Text: "甲乙丙丁", Formats: []notebookFormat{{1, 3, style}}}
	block.replaceText("甲新乙丙丁", nil)
	if len(block.Formats) != 1 || block.Formats[0] != (notebookFormat{2, 4, style}) {
		t.Fatalf("inserting before the range did not move the style: %+v", block.Formats)
	}
	block.replaceText("甲新乙字丙丁", nil)
	if len(block.Formats) != 1 || block.Formats[0] != (notebookFormat{2, 5, style}) {
		t.Fatalf("inserting within the range did not inherit its style: %+v", block.Formats)
	}
	block.replaceText("甲新丁", nil)
	if len(block.Formats) != 0 {
		t.Fatalf("deleting the selection left its style behind: %+v", block.Formats)
	}
}

func TestNotebookCombinesLegacyMediaInExistingNotes(t *testing.T) {
	item := func(kind, text string) notebookBlock {
		return notebookBlock{ID: rand.Text(), Kind: kind, Text: text, Width: 280, Height: 112}
	}
	asset := item("file", "report.pdf")
	asset.Asset = rand.Text()
	task := item("task", "任务")
	task.Checked = true
	group := item("group", "")
	group.Items = []notebookBlock{item("text", "前"), asset, item("text", "后"), item("code", "echo"), task}
	page := notebookPage{Blocks: []notebookBlock{group}}
	page.combineInlineRows()
	parts := page.Blocks[0].Items
	if len(parts) != 3 || parts[0].Text != "前"+string(notebookObjectFirst)+"后" ||
		parts[0].Objects[0].Block.Asset != asset.Asset || parts[1].Text != "echo" ||
		parts[2].Text != string(notebookObjectFirst)+"任务" || !parts[2].Objects[0].Block.Checked {
		t.Fatalf("opening the old page changed its content: %+v", parts)
	}
	if err := page.saved().validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionNotebookOpensWritableBody(t *testing.T) {
	a := &workspace{ctx: t.Context(), cfg: Settings{Theme: "dark"}}
	a.build()
	file := filepath.Join(t.TempDir(), notebookIndex)
	n := &notesView{a: a, file: file, folded: map[string]bool{}}
	a.notes = n
	terminal := &terminalTab{a: a, screen: term.New(80, 24, 0), panel: ui.Box().Fill()}
	active := &tab{term: terminal, profile: &Profile{Name: "server", Protocol: "SSH"}}
	terminal.tab, a.active = active, active
	a.tabs = []*tab{active}
	page := n.newNotebookPage("", active)
	a.body.Children(terminal.panel)
	a.refreshActions()
	host := notebookInputHost{historyTestHost: &historyTestHost{Tester: &ui.Tester{
		Document: a.doc, Width: 1050, Height: 640, Scale: 1,
	}}, a: a}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	frame := func() {
		for range 3 {
			a.view.Event(fego.Event{Kind: fego.Paint})
			a.layoutNotebook()
		}
		a.syncSessionInput(host.Tester, host.Scale)
	}
	click := func(node fego.AccessNode) {
		t.Helper()
		if node.ID == 0 || node.Bounds.Empty() {
			t.Fatalf("control is missing: %+v", node)
		}
		e := fego.Event{Kind: fego.PointerDown, Button: 1, X: float32(node.Bounds.Min.X + node.Bounds.Dx()/2), Y: float32(node.Bounds.Min.Y + node.Bounds.Dy()/2)}
		a.Event(e)
		frame()
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	clickCanvas := func(dy float32) {
		r := n.compact.layer.Bounds()
		e := fego.Event{Kind: fego.PointerDown, Button: 1, X: r.X + 20, Y: r.Y + dy}
		a.Event(e)
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	frame()
	a.hostPanelOpen = true
	a.buildControlPanel()
	a.hostPanelWidth = a.hostPanelTarget()
	a.hostPanel.Width(a.hostPanelWidth).Hidden(false)
	if a.openPanelNotes() != n {
		t.Fatal("could not open the notes section of the control panel")
	}
	frame()
	click(host.node("打开笔记本"))
	book := a.selectedTab()
	if !a.isNotebookTab(book) || a.doc.OverlayOpen() || n.canvas == nil || n.canvas.id != page {
		t.Fatal("the control panel did not open a notebook tab")
	}
	paper, spacing := n.canvas.popupArea.Bounds(), host.node("行距").Bounds
	if spacing.Empty() || spacing.Max.X > int(paper.X+paper.W) {
		t.Fatal("the notebook toolbar was clipped next to the control panel")
	}
	a.hostPanelOpen, a.notesExpanded, a.hostPanelWidth = false, false, 0
	a.hostPanel.Width(0).Hidden(true)
	a.selectTab(active)
	frame()
	click(sessionButton(host.historyTestHost, "笔记"))
	title := n.lib.Notes[n.lib.index(page)].Title
	terminal.mouse = term.MouseButtonLeft
	a.Event(fego.Event{Kind: fego.PointerCancel})
	click(host.node("打开笔记：" + title))
	paper = n.compact.layer.Bounds()
	if got := host.Snapshot().RGBAAt(int(paper.X+5), int(paper.Y+5)); got != ui.Light.Background {
		t.Fatalf("dark theme changed the session notebook paper: %v", got)
	}
	body := host.node("内容块")
	if host.node("在笔记本中打开页面").ID != 0 {
		t.Fatal("the right editor still offers a modal editing entry point")
	}
	if a.doc.OverlayOpen() || !body.Focused || !a.uiTyping || !host.Editing {
		t.Fatal("the linked blank note did not open with an editable body", body)
	}
	checkNoteEditorCorners(t, host.Snapshot(), body.Bounds, n.compact.paperColor())
	if p, err := readNotebookPage(file, page); err != nil || len(p.Blocks) != 0 {
		t.Fatal("opening the editor saved an empty block", err)
	}
	click(host.node("页面名称"))
	if n.compact.draft != nil || host.node("内容块").ID != 0 || !host.node("页面名称").Focused {
		t.Fatal("clicking the title did not dismiss the blank sidebar editor")
	}
	clickCanvas(22)
	if host.node("内容块").ID == 0 || !host.node("内容块").Focused {
		t.Fatal("the sidebar could not reopen an editor after dismissing the blank one")
	}
	a.Event(fego.Event{Kind: fego.TextPreedit, Text: "ji lu", Start: 5})
	a.Event(fego.Event{Kind: fego.Text, Text: "记录"})
	frame()
	body = host.node("内容块")
	if body.Value != "记录" {
		t.Fatal("the terminal intercepted the note body")
	}
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: body.ID, Action: "setSelection", Text: "0:1"})
	frame()
	w := n.compact.widgets[n.compact.page.Blocks[0].ID]
	if len(w.flow.runs) != 1 || w.flow.runs[0].text != "记录" || w.flow.runs[0].ink != ui.Light.Text {
		t.Fatalf("editing on light paper did not retain dark text: %+v", w.flow.runs)
	}
	field, f := w.richText.Bounds(), &w.flow
	screenshot := host.Snapshot()
	selection := screenshot.RGBAAt(int(field.X+f.left+1), int(field.Y+f.top+1))
	if selection.R < 180 || selection.R >= 255 {
		t.Fatalf("selection on white paper lost contrast: %v", selection)
	}
	for _, x := range []int{int(field.X) + 2, int(field.X+field.W) - 3} {
		for _, y := range []int{int(field.Y) + 2, int(field.Y+field.H) - 3} {
			if got := screenshot.RGBAAt(x, y); got.R >= 240 {
				t.Errorf("editing in dark theme erased the rounded border at %d,%d: %v", x, y, got)
			}
		}
	}
	click(host.node("页面名称"))
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "a", Control: true})
	a.Event(fego.Event{Kind: fego.Text, Text: "部署"})
	frame()
	click(host.node("返回笔记列表"))
	click(host.node("打开笔记：部署"))
	clickCanvas(138)
	existing := host.node("内容块")
	click(existing)
	if n.compact.draft != nil || !host.node("内容块").Focused || host.node("内容块").ID != existing.ID {
		t.Fatal("dismissing the empty sidebar editor interrupted the clicked existing block")
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "End"})
	a.Event(fego.Event{Kind: fego.Text, Text: "已更新"})
	frame()
	click(host.node("添加任务"))
	a.Event(fego.Event{Kind: fego.Text, Text: "备注"})
	frame()
	task := host.node("内容块")
	a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: task.ID, Action: "setSelection", Text: "7:8"})
	frame()
	click(host.node("加粗"))
	click(host.node("缩小画布"))
	if n.compact.zoom >= 1 || n.compact.zoomTag.Text() != "83%" {
		t.Fatal("the right zoom-out button did not update the canvas")
	}
	click(host.node("放大画布"))
	r := n.compact.layer.Bounds()
	a.Event(fego.Event{Kind: fego.Scroll, X: r.X + 32, Y: r.Y + 32, DY: -120, Control: true})
	frame()
	if n.compact.zoom <= 1 {
		t.Fatal("Ctrl+wheel did not zoom the right canvas")
	}
	click(host.node("回到页面起点"))
	if c := n.compact; c.zoom != 1 || c.x != 0 || c.y != 0 || a.doc.OverlayOpen() {
		t.Fatal("the right reset button did not restore the canvas origin and original scale")
	}
	a.preferredNoteWidth = minSessionNoteWidth
	a.updateSessionNoteWidth()
	frame()
	panel, spacing := a.noteLayer.Bounds(), host.node("行距").Bounds
	if spacing.Empty() || spacing.Max.X > int(panel.X+panel.W) || n.compact.formatColumns >= len(n.compact.formatButtons) {
		t.Fatalf("the formatting toolbar did not wrap inside the compact pane: %v, %v", panel, spacing)
	}
	click(host.node("绘图"))
	r = n.compact.layer.Bounds()
	a.Event(fego.Event{Kind: fego.PointerDown, Button: 1, X: r.X + 40, Y: r.Y + 100})
	a.Event(fego.Event{Kind: fego.PointerUp, Button: 1, X: r.X + 80, Y: r.Y + 100})
	frame()
	if len(n.compact.page.Ink) != 1 {
		t.Fatal("the right note pane did not accept a stroke")
	}
	click(host.node("关闭笔记"))
	p, err := readNotebookPage(file, page)
	if err != nil || len(p.Ink) != 1 || len(p.Blocks) != 1 || len(p.Blocks[0].Objects) != 1 ||
		p.Blocks[0].Text != "记录已更新\n"+string(p.Blocks[0].Objects[0].Token)+"备注" || p.Blocks[0].Objects[0].Block.Kind != "task" {
		t.Fatalf("editing the linked note did not persist: %+v, %v", p, err)
	}
	if formats := p.Blocks[0].Formats; len(formats) != 1 || formats[0].Start != 7 || formats[0].End != 8 || !formats[0].Bold {
		t.Fatalf("editing the linked note did not save its selected style: %+v", formats)
	}
	if a.uiTyping || !host.Editing || !a.sessionWantsTextInput() {
		t.Fatal("closing notes did not return native input to the terminal")
	}
	a.selectTab(book)
	frame()
	if n.canvas == nil || n.canvas.id != page || len(n.canvas.page.Ink) != 1 ||
		len(n.canvas.page.Blocks) != 1 || n.canvas.page.Blocks[0].Text != p.Blocks[0].Text {
		t.Fatal("the notebook tab did not reload the edits made in the right-side panel")
	}
	a.selectTab(active)
	frame()
	click(sessionButton(host.historyTestHost, "笔记"))
	click(host.node("打开笔记：部署"))
	compact := n.compact
	a.removeTab(book)
	frame()
	if a.selectedTab() != active || n.notebook != nil || n.compact != compact || compact == nil ||
		a.noteOwner != active || host.node("页面名称").Bounds.Empty() {
		t.Fatal("closing the inactive notebook tab affected the right-side note editor")
	}
}

func TestSessionNoteResizeUsesHalfTheVisibleWorkspace(t *testing.T) {
	a := &workspace{w: &fego.Window{}}
	a.build()
	a.notes, a.noteOwner = &notesView{a: a}, &tab{}
	host := &ui.Tester{Document: a.doc, Width: 1460, Height: 700, Scale: 1}
	a.view = a.doc.Mount(host)
	defer a.view.Close()
	frame := func() {
		a.view.Event(fego.Event{Kind: fego.Paint})
		a.layoutTerminal()
		a.view.Event(fego.Event{Kind: fego.Paint})
	}
	frame()
	a.showSessionNotePanel(ui.Text("Notes"))
	frame()
	drag := func(delta float32) {
		r := a.noteLayer.Bounds()
		pointer := fego.Event{Kind: fego.PointerDown, Button: 1, X: r.X + 3, Y: r.Y + 36}
		a.Event(pointer)
		if !a.noteResizing || a.notebookCursor != horizontalResizeCursor() {
			t.Fatal("the left edge did not take the resize gesture")
		}
		pointer.Kind, pointer.X = fego.PointerMove, pointer.X+delta
		a.Event(pointer)
		frame()
		pointer.Kind = fego.PointerUp
		a.Event(pointer)
		frame()
		if a.noteResizing || a.noteResizeCursor {
			t.Fatal("the divider retained pointer capture after release")
		}
	}
	drag(-10000)
	if got, limit := a.noteLayer.Bounds().W, a.body.Bounds().W/2; got != limit || got <= defaultSessionNoteWidth {
		t.Fatalf("expanded note width %v, want half of the visible pane %v", got, limit)
	}
	a.hostPanel.Width(320).Hidden(false)
	frame()
	if got, limit := a.noteLayer.Bounds().W, a.body.Bounds().W/2; got != limit {
		t.Fatalf("opening another panel did not update the note width limit: %v, want %v", got, limit)
	}
	drag(10000)
	if a.noteLayer.Bounds().W != minSessionNoteWidth {
		t.Fatalf("the note panel collapsed below its minimum width: %v", a.noteLayer.Bounds().W)
	}
}

func checkNoteEditorCorners(t *testing.T, shot *image.RGBA, r image.Rectangle, paper ui.Color) {
	t.Helper()
	for _, x := range []int{r.Min.X, r.Max.X - 1} {
		for _, y := range []int{r.Min.Y, r.Max.Y - 1} {
			if got := shot.RGBAAt(x, y); got != paper {
				t.Errorf("editor %v corner %d,%d: got %v, want paper %v", r, x, y, got, paper)
			}
		}
	}
}

func TestNotebookEditorCorners(t *testing.T) {
	for _, tc := range []struct {
		theme string
		scale float32
		color uint32
	}{
		{"light", 1, 0}, {"dark", 1.25, 0}, {"light", 1.5, 0xe6f1fc},
	} {
		t.Run(tc.theme, func(t *testing.T) {
			a := &workspace{w: &fego.Window{}, ctx: t.Context(), cfg: Settings{Theme: tc.theme}}
			a.build()
			n := &notesView{a: a, file: filepath.Join(t.TempDir(), notebookIndex), folded: map[string]bool{}}
			a.notes = n
			h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1680, Height: 1050, Scale: tc.scale}}
			a.view = a.doc.Mount(h)
			defer a.view.Close()
			n.openNotebook(n.newNotebookPage("", nil))
			c := n.canvas
			c.page.Color = tc.color
			c.paintPageColor()
			c.insert(notebookBlock{Kind: "text", X: 34, Y: 46, Width: 280, Text: "第一行\nsecond line"}, false)
			frame := func() {
				for range 4 {
					a.view.Event(fego.Event{Kind: fego.Paint})
					a.layoutNotebook()
				}
			}
			frame()
			w := c.widgets[c.page.Blocks[0].ID]
			r := remotePixelBounds(w.editor.Bounds(), tc.scale)
			for _, label := range []string{"内容块", "页面名称", "内容块"} {
				a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node(label).ID, Action: "setCaret", Text: "1"})
				frame()
				if w.editor.ContainsFocus() != (label == "内容块") || remotePixelBounds(w.editor.Bounds(), tc.scale) != r {
					t.Fatal("unexpected focus or layout change", label, w.editor.Bounds(), r)
				}
				checkNoteEditorCorners(t, h.Snapshot(), r, c.paperColor())
			}
		})
	}
}
