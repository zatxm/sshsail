package app

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestPortableUpdateLeavesUserDataAlone(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(t.TempDir(), "portable.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	files := map[string]string{
		"SshSail.exe": "new executable", "SshSail-notices.zip": "new notices",
		"user-data/settings.json": "archive settings",
	}
	for name, content := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data := portableDataDirectory(filepath.Join(dir, "SshSail.exe"))
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(data, "settings.json")
	if err := os.WriteFile(settings, []byte("existing settings"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := unpackPortableUpdate(archive, dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"SshSail.exe":             "new executable",
		"SshSail-notices.zip":     "new notices",
		"user-data/settings.json": "existing settings",
	} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Fatalf("unexpected %s after staging update: %q (%v)", name, got, err)
		}
	}
	if got := updatePackage("26.1215.162600", "windows", "arm64", "portable"); got != "SshSail-26.1215.162600-windows-arm64-portable.zip" {
		t.Fatalf("portable update asset: %s", got)
	}
}
