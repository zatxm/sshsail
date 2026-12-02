package sftpclient

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTransferPathsAcrossPlatforms(t *testing.T) {
	for _, root := range []string{"/", ".", "folder"} {
		got, err := joinRemoteWithin(root, "one/two")
		if err != nil || filepath.ToSlash(got) != map[string]string{"/": "/one/two", ".": "one/two", "folder": "folder/one/two"}[root] {
			t.Fatalf("%q: %q, %v", root, got, err)
		}
	}
	for _, rel := range []string{"../escape", "sub/../x", "sub//x", "/absolute", "a\x00b"} {
		if _, err := joinLocalWithinFor("root", rel, true); !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("accepted %q", rel)
		}
	}
	root := t.TempDir()
	got, err := joinLocalWithinFor(root, `folder/..\name`, true)
	if err != nil || filepath.Dir(got) != filepath.Join(root, "folder") {
		t.Fatalf("backslash changed directory: %q, %v", got, err)
	}
}

func TestTransferPlanCancelAndSymlink(t *testing.T) {
	src := localTransferSource()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "content"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	visits := 0
	if _, err := src.plan(dir, true, func() bool { visits++; return visits == 3 }); !errors.Is(err, ErrCanceled) {
		t.Fatalf("scan did not stop: %v", err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := src.plan(link+string(filepath.Separator), true, func() bool { return false }); !errors.Is(err, ErrSymbolicLink) {
		t.Fatalf("walked a selected symlink: %v", err)
	}
}

func TestVerifyPrefixReadsExactFinalBlock(t *testing.T) {
	data := bytes.Repeat([]byte("abc"), 35000)
	src, dst := bytes.NewReader(data), bytes.NewReader(data)
	part := int64(len(data) - 3)
	w := &Worker{}
	if err := w.verifyPrefix(src, dst, part, 0, 0); err != nil || src.Len() != 3 || dst.Len() != 3 {
		t.Fatal(err, src.Len(), dst.Len())
	}
	other := bytes.Clone(data)
	other[part-1] = '!'
	if err := w.verifyPrefix(bytes.NewReader(data), bytes.NewReader(other), part, 0, 0); !errors.Is(err, ErrResumeMismatch) {
		t.Fatal("different last byte", err)
	}
}
