package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/sshsail/internal/backup"
)

func TestImportedSnippetStoredInUserDirectory(t *testing.T) {
	old := runningDataDir
	t.Cleanup(func() { runningDataDir = old })
	source := t.TempDir()
	runningDataDir = source
	const command = "#!/bin/sh\nprintf '%s\\n' 'saved script'\n"
	original := filepath.Join(t.TempDir(), "example.sh")
	if err := os.WriteFile(original, []byte(command), 0600); err != nil {
		t.Fatal(err)
	}
	imported, err := readShellSnippet(original)
	if err != nil || imported != command {
		t.Fatalf("import script: %q, %v", imported, err)
	}
	s := Settings{Snippets: []snippet{
		{Name: "Example", Command: imported, ShellScript: true},
		{Name: "Another", Command: imported, ShellScript: true},
		{Name: "Print path", Command: "pwd"},
	}}
	if err = saveSettings(s); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(original); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(source, scriptsDirectory, scriptFilename(command))
	data, err := os.ReadFile(file)
	if err != nil || string(data) != command {
		t.Fatalf("managed script: %q, %v", data, err)
	}
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("managed script permissions: %v, %v", info, err)
	}
	raw, err := os.ReadFile(filepath.Join(source, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk Settings
	if err = json.Unmarshal(raw, &disk); err != nil || len(disk.Snippets) != 3 || disk.Snippets[0].Command != "" || disk.Snippets[0].ScriptFile != filepath.Base(file) || disk.Snippets[2] != s.Snippets[2] || strings.Contains(string(raw), filepath.Base(original)) {
		t.Fatal("settings should contain only the managed reference for a script", err)
	}
	runningDataDir = t.TempDir()
	if err = importData(source, runningDataDir); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadSettings()
	if err != nil || !slices.Equal(loaded.Snippets, s.Snippets) {
		t.Fatalf("read scripts after moving the data directory: %+v, %v", loaded.Snippets, err)
	}
	file = filepath.Join(runningDataDir, scriptsDirectory, scriptFilename(command))
	s.Snippets = s.Snippets[1:]
	if err = saveSettings(s); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(file); err != nil {
		t.Fatal("deleting one entry removed a shared file", err)
	}
	s.Snippets[0].Command = "printf '%s\\n' updated\n"
	if err = saveSettings(s); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreferenced script was kept", err)
	}
	loaded, err = loadSettings()
	if err != nil || !slices.Equal(loaded.Snippets, s.Snippets) {
		t.Fatalf("read after editing script: %+v, %v", loaded.Snippets, err)
	}
}

func TestLegacyInlineScriptBackupUsesCurrentSyncKey(t *testing.T) {
	script := snippet{Name: "Job", Group: "Tests", Command: "exit 7\n", ShellScript: true}
	record, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	const pass = "temporary fixture password"
	legacy, err := backup.Seal(portableRecords{"command/Job": record}, pass)
	if err != nil {
		t.Fatal(err)
	}
	base, err := unsealBackup(legacy, pass)
	if err != nil || base["command/Job"] != nil || base["shell-script/"+scriptBackupID(script)] == nil {
		t.Fatalf("read legacy archive: %v, %v", base, err)
	}
	script.Command = "exit 0\n"
	local := backupScope{}.part(portable(Settings{Snippets: []snippet{script}}, noteLibrary{}, false), true)
	merged, err := mergePortable(base, local, base)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := restorePortable(merged, Settings{}, noteLibrary{})
	if err != nil || !slices.Equal(got.Snippets, []snippet{script}) {
		t.Fatalf("merge with legacy baseline: %+v, %v", got.Snippets, err)
	}
}
