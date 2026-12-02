package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestExistingNoteLibraryArchiveAndFolderCollision(t *testing.T) {
	name := filepath.Join(t.TempDir(), "notes.json")
	const saved = "{\"Folders\":[\"lab\",\"lab/daily\",\"daily\"],\"Notes\":[{\"ID\":\"1\",\"Title\":\"Readme\",\"Body\":\"一\",\"Folder\":\"lab/daily\",\"Hosts\":[\"A\"]},{\"ID\":\"2\",\"Title\":\"README\",\"Body\":\"二\",\"Folder\":\"lab/daily\",\"LocalTerminal\":true},{\"ID\":\"3\",\"Title\":\"README (2)\",\"Body\":\"三\",\"Folder\":\"lab/daily\"}],\"LinkedFolders\":{\"lab/daily\":\"/docs\"}}"
	if err := os.WriteFile(name, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readNoteLibrary(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.moveFolder("lab", "", false); err == nil {
		t.Fatal("promotion into existing folder succeeded")
	}
	original, err := readNoteLibrary(name)
	if err != nil || !reflect.DeepEqual(original, loaded) {
		t.Fatal("failed move changed notes or links")
	}
	book, err := changeNotes(name, func(l *noteLibrary) error { return l.moveFolder("lab", "work", false) })
	if err != nil || len(book.Notes) != 3 || book.LinkedFolders["work/daily"] != "/docs" || !book.Notes[1].LocalTerminal || book.Notes[0].Hosts[0] != "A" {
		t.Fatal("lost links on rename", err)
	}
	exported, err := book.exportZIP()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(exported), int64(len(exported)))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"work/daily/Readme.md": "一", "work/daily/README (2).md": "二", "work/daily/README (2) (2).md": "三"} {
		f, err := z.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(b) != want {
			t.Fatal(path, string(b), err)
		}
	}
}
