package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/scpclient"
)

func TestSCPPublish(t *testing.T) {
	for _, tc := range []struct {
		name        string
		policy      ExistingPolicy
		late, abort bool
		want        string
		conflict    bool
	}{
		{"new", ExistingFail, false, false, "new", false},
		{"concurrent create", ExistingFail, true, false, "old", true},
		{"skip concurrent", ExistingSkip, true, false, "old", false},
		{"replace", ExistingReplace, true, false, "new", false},
		{"interrupt", ExistingReplace, true, true, "old", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "file.txt")
			job := scpJob{worker: &Worker{}, req: request{local: dst, policy: tc.policy}}
			stamp := time.Unix(1700000420, 0)
			f, err := job.File(".", 0600, stamp, 3)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write([]byte("new")); err != nil {
				t.Fatal(err)
			}
			if tc.late {
				if err = os.WriteFile(dst, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.abort {
				f.Abort()
			} else {
				err = f.Commit()
				var conflict *ConflictError
				if (err != nil) != tc.conflict || errors.As(err, &conflict) != tc.conflict {
					t.Fatalf("commit: %v", err)
				}
			}
			got, err := os.ReadFile(dst)
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %q, %v", got, err)
			}
			if tc.want == "new" {
				info, err := os.Stat(dst)
				if err != nil || !info.ModTime().Equal(stamp) {
					t.Fatalf("mtime: %v %v", info, err)
				}
			}
			entries, err := os.ReadDir(filepath.Dir(dst))
			if err != nil || len(entries) != 1 {
				t.Fatalf("staging left behind: %v, %v", entries, err)
			}
		})
	}
}

// A server may accept an exec request but take time to produce any output.
type waitingChannel struct {
	in      *io.PipeReader
	out     *io.PipeWriter
	reading chan struct{}
	once    sync.Once
	closes  atomic.Int32
}

func (w *waitingChannel) Read(b []byte) (int, error) {
	w.once.Do(func() { close(w.reading) })
	return w.in.Read(b)
}
func (w *waitingChannel) Write(b []byte) (int, error) { return len(b), nil }
func (w *waitingChannel) Wait() error                 { return nil }
func (w *waitingChannel) CloseWrite() error           { return nil }
func (w *waitingChannel) Stderr() string              { return "" }
func (w *waitingChannel) Close() error                { w.closes.Add(1); w.out.Close(); return w.in.Close() }

func TestCancelSCPPreviewBeforeFirstByte(t *testing.T) {
	ch := &waitingChannel{reading: make(chan struct{})}
	ch.in, ch.out = io.Pipe()
	var released atomic.Int32
	r := NewSCP(func(string) (scpclient.Channel, error) { return ch, nil }, func() { released.Add(1) })
	f, err := r.Open("file")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch.reading:
	case <-time.After(5 * time.Second):
		t.Fatal("download did not start")
	}
	done := make(chan struct{})
	go func() { f.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("preview did not close")
	}
	if released.Load() != 0 {
		t.Fatal("preview disconnected the session")
	}
	r.Close()
	r.Close()
	if released.Load() != 1 || ch.closes.Load() != 1 {
		t.Fatalf("release %d, close %d", released.Load(), ch.closes.Load())
	}
}

type listingTranscript struct {
	io.Reader
	bytes.Buffer
}

func (c *listingTranscript) Read(b []byte) (int, error) { return c.Reader.Read(b) }
func (c *listingTranscript) Wait() error                { return nil }
func (c *listingTranscript) CloseWrite() error          { return nil }
func (c *listingTranscript) Close() error               { return nil }
func (c *listingTranscript) Stderr() string             { return "" }

func TestSCPDirectoryView(t *testing.T) {
	responses := []string{"lrwxrwxrwx 1 42 3 4 1700000000 view -> docs\n", "/srv/project \n", "banner\n/srv/project\n"}
	r := NewSCP(func(string) (scpclient.Channel, error) {
		if len(responses) == 0 {
			return nil, errors.New("unexpected remote command")
		}
		rep := responses[0]
		responses = responses[1:]
		return &listingTranscript{Reader: bytes.NewBufferString(rep)}, nil
	}, nil).(*scpRemote)
	defer r.Close()
	rows, err := r.ReadDir("/srv")
	if err != nil || len(rows) != 1 || rows[0].Name() != "view" {
		t.Fatalf("listing: %v %v", rows, err)
	}
	target, err := r.ReadLink("/srv/view")
	if err != nil || target != "docs" {
		t.Fatalf("symlink: %s %v", target, err)
	}
	if pwd, err := r.Getwd(); err != nil || pwd != "/srv/project " {
		t.Fatalf("pwd: %q %v", pwd, err)
	}
	if _, err := r.Getwd(); !errors.Is(err, ErrChannelNoise) {
		t.Fatalf("banner: %v", err)
	}
}

func TestSCPEmptyDirectoryProbe(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires a Unix shell and filenames")
	}
	dir := t.TempDir()
	r := NewSCP(func(command string) (scpclient.Channel, error) {
		data, err := exec.CommandContext(t.Context(), "sh", "-c", command).Output()
		if err != nil {
			return nil, err
		}
		return &listingTranscript{Reader: bytes.NewReader(data)}, nil
	}, nil).(*scpRemote)
	defer r.Close()
	if empty, err := r.directoryEmpty(dir); !empty || err != nil {
		t.Fatalf("empty directory: %t, %v", empty, err)
	}
	for _, name := range []string{".hidden", "\n", "..entry"} {
		item := filepath.Join(dir, name)
		if err := os.WriteFile(item, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if empty, err := r.directoryEmpty(dir); empty || err != nil {
			t.Fatalf("directory with %q: %t, %v", name, empty, err)
		}
		if err := os.Remove(item); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("missing", filepath.Join(dir, ".link")); err != nil {
		t.Fatal(err)
	}
	if empty, err := r.directoryEmpty(dir); empty || err != nil {
		t.Fatalf("directory with dangling link: %t, %v", empty, err)
	}
}
