package sftpclient

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type editFixture struct {
	transferRemote
	blockStage, failWrite bool
}

func (r editFixture) Open(name string) (io.ReadCloser, error)   { return os.Open(name) }
func (r editFixture) Lstat(name string) (os.FileInfo, error)    { return os.Lstat(name) }
func (r editFixture) Chmod(name string, mode os.FileMode) error { return os.Chmod(name, mode) }
func (r editFixture) Remove(name string) error                  { return os.Remove(name) }
func (r editFixture) PosixRename(src, dst string) error         { return os.Rename(src, dst) }

func (r editFixture) OpenTransferFile(name string, flags int) (TransferFile, error) {
	if flags&os.O_CREATE != 0 && r.blockStage {
		return nil, os.ErrPermission
	}
	f, err := os.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, err
	}
	if r.failWrite {
		return &failOneWrite{File: f}, nil
	}
	return f, nil
}

type failOneWrite struct {
	*os.File
	failed bool
}

func (f *failOneWrite) Write(p []byte) (int, error) {
	if f.failed {
		return f.File.Write(p)
	}
	f.failed = true
	n, err := f.File.Write(p[:1])
	if err != nil {
		return n, err
	}
	return n, io.ErrUnexpectedEOF
}

func TestDocumentSave(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		blockStage, failWrite, concurrent bool
	}{
		{name: "publish"},
		{name: "writable file only", blockStage: true},
		{name: "external change", concurrent: true},
		{name: "external change in place", concurrent: true, blockStage: true},
		{name: "failed staged write", failWrite: true},
		{name: "failed in-place write", failWrite: true, blockStage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &Worker{}
			r := editFixture{blockStage: tc.blockStage, failWrite: tc.failWrite}
			dir := t.TempDir()
			name := filepath.Join(dir, "notes")
			want := documentBOM + "初始文件"
			if err := os.WriteFile(name, []byte(want), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := w.openText(r, name, 0)
			if err != nil || !doc.UTF8BOM || doc.Text != "初始文件" {
				t.Fatalf("open: %v, %v", doc, err)
			}
			var wantErr error
			switch {
			case tc.concurrent:
				want = "external"
				if err := os.WriteFile(name, []byte(want), 0600); err != nil {
					t.Fatal(err)
				}
				wantErr = ErrRemoteChanged
			case tc.failWrite:
				wantErr = io.ErrUnexpectedEOF
			default:
				want = documentBOM + "新"
			}
			_, err = w.saveText(r, name, "新", doc.Revision, doc.UTF8BOM, 0)
			if !errors.Is(err, wantErr) {
				t.Fatalf("save: got %v, want %v", err, wantErr)
			}
			got, err := os.ReadFile(name)
			if err != nil || string(got) != want {
				t.Fatalf("on disk: %q, %v", got, err)
			}
			after, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if tc.blockStage && !os.SameFile(before, after) {
				t.Error("in-place save replaced the inode")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("temporary files: %v, %v", entries, err)
			}
		})
	}
}
