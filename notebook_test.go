package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
	if n.dialog.Bounds().W != 1520 {
		t.Fatalf("notebook dialog width = %v", n.dialog.Bounds().W)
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
	c.importFile(source, true)
	if c.status.Text() != errNotebookAttachmentTooLarge.Error() || a.currentDialog() != n.dialog {
		t.Fatal("oversized image did not show its size error")
	}
	if err := os.Truncate(source, notebookLocalAttachmentLimit+1); err != nil {
		t.Fatal(err)
	}
	a.cfg.putSyncService(syncPrefs{ID: "test", Kind: "WebDAV", URL: "https://example.invalid/backup"})
	c.importFile(source, true)
	if a.currentDialog() == n.dialog || !c.importing {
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
	if a.currentDialog() != n.dialog {
		t.Fatal("dismissing the child did not return to the notebook")
	}
	a.doc.CloseDialog()
	frame()
	if a.notes != nil || c.widgets != nil || len(c.page.Blocks) != 0 {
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

func (h notebookInputHost) TextInput(active bool, caret image.Rectangle) {
	h.a.setUIInput(h.Tester, active, caret)
}

func TestSessionNotebookOpensWritableBody(t *testing.T) {
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	file := filepath.Join(t.TempDir(), notebookIndex)
	n := &notesView{a: a, file: file, folded: map[string]bool{}}
	a.notes = n
	terminal := &terminalTab{a: a, screen: term.New(80, 24, 0), panel: ui.Box().Fill()}
	active := &tab{term: terminal, profile: &Profile{Name: "server", Protocol: "SSH"}}
	terminal.tab, a.active = active, active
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
		e.Kind = fego.PointerUp
		a.Event(e)
		frame()
	}
	frame()
	click(sessionButton(host.historyTestHost, "笔记"))
	title := n.lib.Notes[n.lib.index(page)].Title
	terminal.mouse = term.MouseButtonLeft
	a.Event(fego.Event{Kind: fego.PointerCancel})
	click(host.node("打开笔记：" + title))
	body := host.node("内容块")
	if host.node("在笔记本中打开页面").ID != 0 {
		t.Fatal("the right editor still offers a modal editing entry point")
	}
	if a.doc.OverlayOpen() || !body.Focused || !a.uiTyping || !host.Editing {
		t.Fatal("the linked blank note did not open with an editable body", body)
	}
	if p, err := readNotebookPage(file, page); err != nil || len(p.Blocks) != 0 {
		t.Fatal("opening the editor saved an empty block", err)
	}
	click(host.node("页面名称"))
	if n.compact.draft != nil || host.node("内容块").ID != 0 || !host.node("页面名称").Focused {
		t.Fatal("clicking the title did not dismiss the blank sidebar editor")
	}
	click(host.node("添加文本框"))
	if host.node("内容块").ID == 0 || !host.node("内容块").Focused {
		t.Fatal("the sidebar could not reopen an editor after dismissing the blank one")
	}
	a.Event(fego.Event{Kind: fego.TextPreedit, Text: "ji lu", Start: 5})
	a.Event(fego.Event{Kind: fego.Text, Text: "记录"})
	frame()
	if host.node("内容块").Value != "记录" {
		t.Fatal("the terminal intercepted the note body")
	}
	click(host.node("页面名称"))
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "a", Control: true})
	a.Event(fego.Event{Kind: fego.Text, Text: "部署"})
	frame()
	click(host.node("返回笔记列表"))
	click(host.node("打开笔记：部署"))
	click(host.node("添加文本框"))
	existing := host.node("内容块")
	click(existing)
	if n.compact.draft != nil || !host.node("内容块").Focused || host.node("内容块").ID != existing.ID {
		t.Fatal("dismissing the empty sidebar editor interrupted the clicked existing block")
	}
	a.Event(fego.Event{Kind: fego.KeyDown, Key: "End"})
	a.Event(fego.Event{Kind: fego.Text, Text: "已更新"})
	frame()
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
	click(host.node("关闭笔记"))
	p, err := readNotebookPage(file, page)
	if err != nil || len(p.Blocks) != 1 || p.Blocks[0].Text != "记录已更新" {
		t.Fatalf("editing the linked note did not persist: %+v, %v", p, err)
	}
	if a.uiTyping || !host.Editing || !a.sessionWantsTextInput() {
		t.Fatal("closing notes did not return native input to the terminal")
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
