package mobile

import (
	"archive/zip"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestTerminalTransferDocuments(t *testing.T) {
	a := &phone{store: vault{dir: t.TempDir()}}
	dest := t.TempDir()
	a.pick = func(name string) (*os.File, error) { return os.Create(filepath.Join(dest, name)) }
	for _, dir := range []string{"", "nested"} {
		sel, err := a.transferDocuments(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(sel.Directory, dir, "测试.bin")
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte("abc"), 0600); err != nil {
			t.Fatal(err)
		}
		if err = sel.Finish(true); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(sel.Directory); !os.IsNotExist(err) {
			t.Fatal("temporary data left behind")
		}
	}
	if b, err := os.ReadFile(filepath.Join(dest, "测试.bin")); err != nil || string(b) != "abc" {
		t.Fatal(b, err)
	}
	z, err := zip.OpenReader(filepath.Join(dest, "SshSail.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if b, err := fs.ReadFile(z, "nested/测试.bin"); err != nil || string(b) != "abc" {
		t.Fatal(b, err)
	}
}
