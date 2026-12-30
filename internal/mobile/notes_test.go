package mobile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
)

type noteTester struct {
	*ui.Tester
	a *phone
}

func (h noteTester) SetAccessibility(nodes []fego.AccessNode) {
	if h.a.editor != nil {
		h.a.editor.Selection(nodes)
	}
}

func TestPhoneNotebookTouchAndSave(t *testing.T) {
	dir, key := t.TempDir(), make([]byte, 32)
	v, s, err := openVault(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	n := app.NewNote(s.Items, "", "安卓笔记")
	n.Groups = []string{"Lab"}
	if err = app.StoreNote(s.Items, n); err != nil {
		t.Fatal(err)
	}
	a := &phone{store: v, state: s}
	a.init(nil)
	defer func() { a.leave() }()
	h := noteTester{&ui.Tester{Width: 720, Height: 1440, Scale: 2, Document: a.doc}, a}
	view := a.Mount(h)
	defer view.Close()
	paint := func() {
		for range 4 {
			view.Event(fego.Event{Kind: fego.Paint})
		}
	}
	tap := func(x, y float32) {
		for _, k := range []fego.EventKind{fego.PointerDown, fego.PointerUp} {
			view.Event(fego.Event{Kind: k, X: 2 * x, Y: 2 * y, Button: 1})
			paint()
		}
	}
	a.editNote(n.ID, a.notes)
	paint()
	tap(30, 190)
	view.Event(fego.Event{Kind: fego.Text, Text: "Hello"})
	paint()
	tap(21, 79)
	view.Event(fego.Event{Kind: fego.Text, Text: "hostname"})
	paint()
	tap(337, 79)
	view.Event(fego.Event{Kind: fego.PointerDown, X: 220, Y: 860, Button: 1})
	view.Event(fego.Event{Kind: fego.PointerCancel})
	for range 4 {
		view.Event(fego.Event{Kind: fego.Scroll, X: 220, Y: 860, DY: -24, ScrollPhase: 1})
	}
	view.Event(fego.Event{Kind: fego.Scroll, X: 220, Y: 860, ScrollPhase: 2})
	paint()
	a.back()
	if a.editor != nil {
		t.Fatal("did not return to the list")
	}
	_, s, err = openVault(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	page := get[note](s.Items, "note/"+n.ID)
	data, _ := json.Marshal(page.Document)
	if page.Text() != "Hello\nhostname" || !bytes.Contains(data, []byte(`"Kind":"code"`)) || !bytes.Contains(data, []byte(`"Ink":`)) || !linkedNote(page, sampleHost()) {
		t.Fatalf("saved page: %s", data)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "vault"))
	if err != nil || bytes.Contains(raw, []byte("hostname")) {
		t.Fatal("plaintext vault", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Fatal("unexpected files", files)
	}
	if err = checkItems(s.Items); err != nil {
		t.Fatal(err)
	}
}

func TestNotebookCloudUsesSelectedService(t *testing.T) {
	a := &phone{}
	a.Sync = config{URL: "invalid"}
	a.Others = []config{{URL: "https://backup.example.test/test.ssbak"}}
	if _, _, object := a.noteCloud(""); object != nil {
		t.Fatal("upload fell back to a different profile")
	}
	want := a.Others[0].target()
	if err := want.Prepare(); err != nil {
		t.Fatal(err)
	}
	if p, _, object := a.noteCloud(want.NoteTarget()); object == nil || p.URL != want.URL {
		t.Fatal("cannot resolve the original download profile")
	}
}

func TestMoveNotebookPageKeepsContent(t *testing.T) {
	r := make(map[string]json.RawMessage)
	var pages []note
	for _, name := range []string{"A", "B"} {
		n := app.NewNote(r, "Work/Test", name)
		n.AppendText(name + " body")
		if err := app.StoreNote(r, n); err != nil {
			t.Fatal(err)
		}
		n.Document = nil
		pages = append(pages, n)
	}
	if err := movePage(r, pages, 1, 0); err != nil {
		t.Fatal(err)
	}
	for i, n := range pages {
		got := get[note](r, "note/"+n.ID)
		if got.Order != 1-i || got.Text() != n.Title+" body" {
			t.Fatal("reorder changed page content or lost order")
		}
	}
}
