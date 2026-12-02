package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type stageRenamePeer struct {
	transferRemote
	failOn string
}

func (*stageRenamePeer) HasExtension(string) (string, bool) { return "", false }
func (*stageRenamePeer) Remove(name string) error           { return os.Remove(name) }
func (p *stageRenamePeer) Rename(src, dst string) error {
	if src == p.failOn {
		return errors.New("write refused")
	}
	return os.Rename(src, dst)
}

func TestStagedReplacementRollback(t *testing.T) {
	root := t.TempDir()
	dst, stage := filepath.Join(root, "target"), filepath.Join(root, "stage")
	for name, data := range map[string]string{dst: "original", stage: "replacement"} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := &stageRenamePeer{failOn: stage}
	if err := commitRemote(p, stage, dst, true); err == nil {
		t.Fatal("expected commit failure")
	}
	assertContent := func(name, want string) {
		t.Helper()
		b, err := os.ReadFile(name)
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q, %v", name, b, err)
		}
	}
	assertContent(dst, "original")
	assertContent(stage, "replacement")
	p.failOn = ""
	if err := commitRemote(p, stage, dst, true); err != nil {
		t.Fatal(err)
	}
	assertContent(dst, "replacement")
	names, err := os.ReadDir(root)
	if err != nil || len(names) != 1 {
		t.Fatalf("leftover stages: %v, %v", names, err)
	}
}

func TestStageRejectsAliasAndInterveningDestination(t *testing.T) {
	dir := t.TempDir()
	original, stage := filepath.Join(dir, "unchanged"), filepath.Join(dir, "partial")
	if err := os.WriteFile(original, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(original, stage); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if f, err := openLocalStage(stage, os.O_RDWR); err == nil {
		f.Close()
		t.Fatal("opened a staging file shared with another name")
	}
	if err := os.Remove(stage); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stage, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := moveLocal(stage, original, false); err == nil {
		t.Fatal("overwrote a file that appeared during transfer")
	}
	data, err := os.ReadFile(original)
	if err != nil || string(data) != "old" {
		t.Fatalf("destination changed: %q, %v", data, err)
	}
}
