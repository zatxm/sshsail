package scpclient

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type transaction struct {
	bytes.Buffer
	committed bool
	aborted   bool
}

func (t *transaction) Commit() error { t.committed = true; return nil }
func (t *transaction) Abort()        { t.aborted = true }

type received struct {
	dirs     []string
	files    map[string]*transaction
	modified map[string]time.Time
	mode     map[string]fs.FileMode
}

func capture() *received {
	return &received{files: make(map[string]*transaction), modified: make(map[string]time.Time), mode: make(map[string]fs.FileMode)}
}

func (r *received) Dir(name string, _ fs.FileMode, _ time.Time) error {
	r.dirs = append(r.dirs, name)
	return nil
}
func (r *received) File(name string, mode fs.FileMode, mtime time.Time, _ int64) (FileWriter, error) {
	f := new(transaction)
	r.files[name], r.modified[name], r.mode[name] = f, mtime, mode
	return f, nil
}

// Run the installed OpenSSH peer in source or sink mode without requiring
// a network listener, credentials, or access to the user's home directory.
type processChannel struct {
	*exec.Cmd
	io.Reader
	stdin  io.WriteCloser
	stderr bytes.Buffer
}

func (p *processChannel) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *processChannel) CloseWrite() error           { return p.stdin.Close() }
func (p *processChannel) Stderr() string              { return p.stderr.String() }
func (p *processChannel) Close() error {
	p.stdin.Close()
	if p.ProcessState == nil {
		p.Process.Kill()
		p.Wait()
	}
	return nil
}

func TestOpenSSHFilesystemRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	if _, err := exec.LookPath("scp"); err != nil {
		t.Skip("OpenSSH scp not installed")
	}
	root := t.TempDir()
	c := New(func(command string) (Channel, error) {
		p := &processChannel{Cmd: exec.CommandContext(t.Context(), "sh", "-c", command)}
		p.Dir = root
		p.Cmd.Stderr = &p.stderr
		var err error
		if p.stdin, err = p.StdinPipe(); err != nil {
			return nil, err
		}
		if p.Reader, err = p.StdoutPipe(); err != nil {
			return nil, err
		}
		return p, p.Start()
	})
	base, filename := "Sail's files", "报告 draft.bin"
	content := bytes.Repeat([]byte{0, 10, 255, 13, 42}, 65537)
	mtime := time.Unix(1720000099, 0)
	err := c.Upload(root, true, func(s *Sender) error {
		if err := s.EnterDir(base, 0750, mtime); err != nil {
			return err
		}
		if err := s.EnterDir("data", 0750, mtime); err != nil {
			return err
		}
		return s.File(filename, 0640, mtime, int64(len(content)), bytes.NewReader(content))
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, base, "data", filename)
	onDisk, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(content, onDisk) {
		t.Fatalf("upload mismatch: %v", err)
	}
	got := capture()
	stats, err := c.Download(filepath.Join(root, base), true, got)
	if err != nil {
		t.Fatal(err)
	}
	name := "data/" + filename
	file := got.files[name]
	if stats.Files != 1 || stats.Bytes != int64(len(content)) || file == nil || !file.committed || file.aborted || !bytes.Equal(file.Bytes(), content) {
		t.Fatalf("download mismatch: %+v", stats)
	}
	if strings.Join(got.dirs, "/") != "./data" || got.mode[name] != 0640 || !mtime.Equal(got.modified[name]) {
		t.Fatalf("metadata mismatch: %v %v %v", got.dirs, got.mode, got.modified)
	}
	items, err := c.List(filepath.Dir(path))
	if err != nil || len(items) != 1 || items[0].Name != filename {
		t.Fatalf("list: %+v %v", items, err)
	}
	entry, err := c.Stat(path, true)
	if err != nil || entry.Size != int64(len(content)) || entry.Name != filename {
		t.Fatalf("stat: %+v %v", entry, err)
	}
	if _, err := c.Stat(filepath.Join(root, "missing"), false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}

type transcript struct {
	*strings.Reader
	sent           bytes.Buffer
	closed, waited bool
}

func (c *transcript) Write(b []byte) (int, error) { return c.sent.Write(b) }
func (c *transcript) Close() error                { c.closed = true; return nil }
func (c *transcript) CloseWrite() error           { return nil }
func (c *transcript) Wait() error                 { c.waited = true; return nil }
func (c *transcript) Stderr() string              { return "" }
func scripted(input string) (*Client, *transcript) {
	peer := &transcript{Reader: strings.NewReader(input)}
	return New(func(string) (Channel, error) { return peer, nil }), peer
}

func TestReceiveTransactions(t *testing.T) {
	tests := []struct {
		label, frames string
		want          error
		files         int
		abort         bool
	}{
		{"single", "T100 3300 101 1\nC0600 1 f\nA\x00", nil, 1, false},
		{"zero bytes", "C0644 0 empty\n\x00", nil, 1, false},
		{"short payload", "C0600 4 f\nAB", io.ErrUnexpectedEOF, 0, true},
		{"missing confirmation", "C0600 1 f\nA", io.ErrUnexpectedEOF, 0, true},
		{"remote read error", "C0600 1 f\nA\x01permission denied\n", fs.ErrPermission, 0, true},
		{"over file limit", "C0600 9 f\n", ErrTooLarge, 0, false},
		{"directory size", "D0700 1 d\n", ErrProtocol, 0, false},
		{"unsigned size", "C0600 -2 f\n", ErrProtocol, 0, false},
		{"invalid mode", "C9999 0 f\n", ErrProtocol, 0, false},
		{"missing root", "", ErrProtocol, 0, false},
		{"second root", "C0600 0 x\n\x00C0600 0 y\n", ErrProtocol, 1, false},
		{"unclosed directory", "D0700 0 top\n", io.ErrUnexpectedEOF, 0, false},
		{"directory depth", "D0700 0 a\nD0700 0 b\n", ErrTooLarge, 0, false},
		{"time range", "T1 1000000 1 0\n", ErrProtocol, 0, false},
		{"missing path", "\x02no such file or directory\n", fs.ErrNotExist, 0, false},
		{"end without directory", "E\n", ErrProtocol, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			c, ch := scripted(tc.frames)
			c.SetLimits(Limits{MaxFileSize: 8, MaxDepth: 1})
			got := capture()
			stats, err := c.Download("source", true, got)
			if !errors.Is(err, tc.want) || stats.Files != tc.files || !ch.closed || ch.waited != (err == nil) {
				t.Fatalf("%+v, err %v, closed %t, waited %t", stats, err, ch.closed, ch.waited)
			}
			if tc.abort {
				if f := got.files["."]; f == nil || !f.aborted || f.committed {
					t.Fatal("partial file was not discarded")
				}
			}
			if tc.label == "single" && got.modified["."].Nanosecond() != 3300000 {
				t.Fatal("lost fractional timestamp")
			}
		})
	}
}

func TestNamesAndCommandArguments(t *testing.T) {
	for _, name := range []string{"", ".", "..", "sub/file", "carriage\rreturn", "line\nbreak", "zero\x00"} {
		if err := checkName(name); !errors.Is(err, ErrUnsafeName) {
			t.Errorf("accepted filename %q", name)
		}
	}
	if _, err := Command("chmod {} {}", "one"); err == nil {
		t.Error("missing argument")
	}
	if _, err := Command("touch {}", "a", "b"); err == nil {
		t.Error("extra argument")
	}
	cmd, err := Command("cp -- {} {}", "a'b", "{} is text")
	if err != nil || cmd != "cp -- 'a'\\''b' '{} is text'" {
		t.Fatalf("quote: %q %v", cmd, err)
	}
}

func TestUploadAndOutputLimits(t *testing.T) {
	for _, tc := range []struct {
		label string
		size  int64
		data  string
		want  error
	}{
		{"short", 4, "a", ErrSourceChanged}, {"oversized", 11, "", ErrTooLarge}, {"ok", 3, "abc", nil},
	} {
		t.Run(tc.label, func(t *testing.T) {
			c, ch := scripted("\x00\x00\x00")
			c.SetLimits(Limits{MaxTotalSize: 10})
			err := c.Upload("dest", false, func(out *Sender) error { return out.File("f", 0640, time.Time{}, tc.size, strings.NewReader(tc.data)) })
			if !errors.Is(err, tc.want) || !ch.closed || ch.waited != (err == nil) {
				t.Fatalf("result: %v", err)
			}
			if err == nil && ch.sent.String() != "C0640 3 f\nabc\x00" {
				t.Fatalf("transmitted: %q", ch.sent.String())
			}
		})
	}
	c, _ := scripted("abcdef")
	if _, err := c.Run("pwd", 4); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

func TestListingFormats(t *testing.T) {
	const listing = "lrwxrwxrwx@ 1 501 20 6 Feb  1 08:17 my  link -> target\ncrw-rw---- 1 1 2 14, 8 1000 console\n-rwsr-Sr-t 1 5 9 23 Jan 20 2022 helper\n"
	items, err := ParseListing([]byte(listing), time.Date(2026, 1, 18, 0, 0, 0, 0, time.UTC))
	if err != nil || len(items) != 3 {
		t.Fatalf("%+v %v", items, err)
	}
	if items[0].Name != "my  link" || items[0].LinkTarget != "target" || items[0].ModTime.Year() != 2025 || items[0].UID != 501 || items[0].GID != 20 {
		t.Fatal(items[0])
	}
	if items[1].Mode&fs.ModeCharDevice == 0 || items[1].Size != 0 {
		t.Fatal(items[1])
	}
	if items[2].Mode != fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky|0745 || items[2].ModTime.Year() != 2022 {
		t.Fatal(items[2])
	}
}

func FuzzEntry(f *testing.F) {
	f.Add("0640 0 file.txt")
	f.Fuzz(func(t *testing.T, fields string) {
		h, err := readHeader(fields)
		if err == nil && (h.size < 0 || checkName(h.name) != nil || h.mode != h.mode.Perm()) {
			t.Fatalf("invalid entry: %+v", h)
		}
	})
}
