//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestServerArchiveRoundTrip(t *testing.T) {
	for _, tool := range []string{"sh", "zip", "unzip", "tar", "gzip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("missing %s", tool)
		}
	}
	const folder = "组 '01"
	const filename = "测 试.txt"
	const message = "archive content\n"
	for _, ext := range []string{".ZIP", ".tar.gz", ".tgz"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, folder), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, folder, filename), []byte(message), 0600); err != nil {
				t.Fatal(err)
			}
			run := func(pack bool, name, target string, wantOK bool) {
				t.Helper()
				script, err := archiveCommand(dir, name, target, pack)
				if err != nil {
					t.Fatal(err)
				}
				output, err := exec.Command("sh", "-c", script).CombinedOutput()
				if (err == nil) != wantOK {
					t.Fatalf("archive operation: %v %s", err, output)
				}
			}
			archive := "archive" + ext
			run(true, folder, archive, true)
			run(true, folder, archive, false)
			run(false, archive, "opened", true)
			got, err := os.ReadFile(filepath.Join(dir, "opened", folder, filename))
			if err != nil || string(got) != message {
				t.Fatal("extracted content mismatch", err)
			}
			run(false, archive, "opened", false)
			link := "dangling" + ext
			if err := os.Symlink("missing", filepath.Join(dir, link)); err != nil {
				t.Fatal(err)
			}
			run(true, folder, link, false)
			if _, err := os.Readlink(filepath.Join(dir, link)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
