package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"image"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/sshsail/internal/backup"
)

func TestNotebookPhoneArchiveRoundTrip(t *testing.T) {
	r := backup.Records{}
	n := NewNote(r, "Work/Ops", "巡检")
	n.Hosts, n.Groups, n.Pinned, n.LocalTerminal = []string{"prod"}, []string{"机房"}, true, true
	makeBlock := func(kind, text string) notebookBlock {
		return notebookBlock{ID: rand.Text(), Kind: kind, Text: text, Width: 280, Height: 110}
	}
	text := makeBlock("text", "红色")
	text.Formats = []notebookFormat{{Start: 0, End: 2, notebookTextStyle: notebookTextStyle{Bold: true}}}
	imageBlock := makeBlock("image", "")
	imageBlock.Asset = rand.Text()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 9, 7))); err != nil {
		t.Fatal(err)
	}
	r["note-image/"+imageBlock.Asset], _ = json.Marshal(buf.Bytes())
	token, ok := text.addObject(imageBlock)
	if !ok {
		t.Fatal("image")
	}
	text.Text += string(token)
	table := makeBlock("table", "")
	table.Table = [][]string{{"名称", "状态"}, {"server", "正常"}}
	group := makeBlock("group", "")
	group.Items = []notebookBlock{text, table, makeBlock("code", "hostname")}
	file := makeBlock("file", "说明.txt")
	file.Asset = rand.Text()
	r["note-file/"+file.Asset], _ = json.Marshal([]byte("Data"))
	n.Document.Blocks = []notebookBlock{group, file}
	n.Document.Ink = []notebookStroke{{Color: 0xabcdef, Width: 2, Points: []notebookInkPoint{{1, 2}, {4, 7}}}}
	if err := StoreNote(r, n); err != nil {
		t.Fatal(err)
	}
	encoded, err := ExportNotebook(r)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "demo.ssnotes")
	if err = os.WriteFile(archive, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	desktop := filepath.Join(t.TempDir(), notebookIndex)
	if _, err = readNotebookArchive(desktop, archive); err != nil {
		t.Fatal(err)
	}
	if err = writeNotebookArchive(desktop, archive); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	original := maps.Clone(r)
	if err = ImportNotebook(r, data); err != nil {
		t.Fatal(err)
	}
	for k, v := range original {
		if !bytes.Equal(v, r[k]) {
			t.Fatal("overwrote", k)
		}
	}
	_, restored, err := restorePortable(r, Settings{}, noteLibrary{})
	if err != nil || len(restored.Notes) != 2 || len(restored.Images) != 2 || len(restored.Files) != 2 {
		t.Fatalf("missing page or attachments: %v", err)
	}
	for _, page := range restored.Notes {
		if !page.Pinned || !page.LocalTerminal || !slices.Equal(n.Hosts, page.Hosts) || !slices.Equal(n.Groups, page.Groups) || !strings.Contains(page.Text(), "正常") || !strings.Contains(page.Text(), "hostname") || len(page.Document.Ink) != 1 || !page.Document.Blocks[0].Items[0].Formats[0].Bold {
			t.Fatal("lost content or links")
		}
		if page.ID != n.ID && page.Folder != "Work (2)/Ops" {
			t.Fatal("archive collision", page.Folder)
		}
	}
	if err = ChangeNoteFolder(r, "Work", "", "Work (2)", false); err == nil {
		t.Fatal("overwrote existing notebook")
	}
	if err = ChangeNoteFolder(r, "Work", "", "Test", false); err != nil {
		t.Fatal(err)
	}
	if err = ChangeNoteFolder(r, "Test", "", "", true); err != nil {
		t.Fatal(err)
	}
	_, restored, err = restorePortable(r, Settings{}, noteLibrary{})
	if err != nil || len(restored.Notes) != 1 || len(restored.Images) != 1 || len(restored.Files) != 1 || r["note/"+n.ID] != nil {
		t.Fatal("wrong deletion", err)
	}
}

func TestPhoneExportTextNoteAndReferencedAssetsOnly(t *testing.T) {
	n := Note{ID: rand.Text(), Title: "原笔记", Body: "first\nsecond"}
	r := backup.Records{"note-file/" + rand.Text(): json.RawMessage(`"cHJpdmF0ZQ=="`)}
	if err := StoreNote(r, n); err != nil {
		t.Fatal(err)
	}
	raw, err := ExportNotebook(r)
	if err != nil {
		t.Fatal(err)
	}
	lib, err := decodeNotebookArchive(raw)
	if err != nil || len(lib.Files) != 0 || len(lib.Notes) != 1 || lib.Notes[0].Text() != n.Body || lib.Notes[0].Folder != "我的笔记/常规" {
		t.Fatal("text note not exported as a notebook page", err)
	}
	var original Note
	if json.Unmarshal(r["note/"+n.ID], &original) != nil || original.Canvas || original.Body != n.Body {
		t.Fatal("export changed source")
	}
}

func TestNotebookSharedFilePruning(t *testing.T) {
	asset := rand.Text()
	key := "note-file/" + asset
	r := backup.Records{key: json.RawMessage(`"YQ=="`)}
	var pages []Note
	for _, title := range []string{"A", "B"} {
		n := NewNote(r, "Work/Test", title)
		n.Document.Blocks = []notebookBlock{{ID: rand.Text(), Kind: "file", Text: "a.txt", Asset: asset, Width: 280, Height: 90}}
		if err := StoreNote(r, n); err != nil {
			t.Fatal(err)
		}
		pages = append(pages, n)
	}
	for i, n := range pages {
		delete(r, "note/"+n.ID)
		PruneNoteAssets(r, Note{}, n)
		if (r[key] == nil) != (i == 1) {
			t.Fatal("invalid shared file cleanup")
		}
	}
}
