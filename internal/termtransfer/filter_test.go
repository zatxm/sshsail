package termtransfer

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testFilter(t *testing.T) (*Filter, chan func()) {
	queue := make(chan func(), 32)
	ctx := t.Context()
	f := &Filter{Post: func(fn func()) bool {
		select {
		case queue <- fn:
			return true
		case <-ctx.Done():
			return false
		}
	}, Print: func([]byte) {}, Notify: func(Status) {}}
	t.Cleanup(f.Close)
	return f, queue
}

func TestPlainTerminal(t *testing.T) {
	f, queue := testFilter(t)
	var got bytes.Buffer
	f.Print = func(b []byte) { got.Write(b) }
	f.Choose = func(context.Context, Request) (Selection, error) {
		t.Error("unexpected picker")
		return Selection{}, context.Canceled
	}
	const text = "rz\r\nsz foo\n**\x18B01000000000000\r\n::TRZSZ:TRANSFER:R:invalid\n$ *"
	for i := 0; i < len(text); i++ {
		f.Feed([]byte(text[i : i+1]))
	}
	deadline := time.After(time.Second)
	for got.Len() < len(text) {
		select {
		case fn := <-queue:
			fn()
		case <-deadline:
			t.Fatal("did not flush partial marker")
		}
	}
	if got.String() != text || f.Active() {
		t.Fatalf("unexpected output %q", got.String())
	}
}

func TestNoImplicitFileAccess(t *testing.T) {
	f, _ := testFilter(t)
	f.Send = func(b []byte) bool { return bytes.Equal(b, action(false)) }
	f.Choose = func(context.Context, Request) (Selection, error) {
		t.Error("unexpected file chooser")
		return Selection{}, context.Canceled
	}
	f.Feed([]byte("CC\x15::TRZSZ:TRANSFER:F:1.2.1:123\r\n"))
	for _, line := range []string{"rz", "sz file", "rx --help", "echo sb", "sx", "sb foo | cat", "ls", "rx"} {
		f.Command(line)
		if f.Active() {
			t.Fatalf("unexpected transfer for %q", line)
		}
	}
}

func TestDownloadSafety(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	if err := os.WriteFile(existing, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../escape", "/tmp/file", "a\\b", "C:file", "existing", "bad-checksum", "valid"} {
		t.Run(name, func(t *testing.T) {
			f, q := testFilter(t)
			f.Send = func([]byte) bool { return true }
			f.Choose = func(context.Context, Request) (Selection, error) { return Selection{Directory: dir}, nil }
			var status Status
			f.Notify = func(s Status) { status = s }
			data := []byte("abc")
			sum := md5.Sum(data)
			if name == "bad-checksum" {
				sum[0] ^= 1
			}
			f.Feed(bytes.Join([][]byte{
				[]byte("::TRZSZ:TRANSFER:S:1.2.1:123:8\r\n"), frame("CFG", []byte("{}")),
				[]byte("#NUM:1\n"), frame("NAME", []byte(name)), []byte("#SIZE:3\n"),
				frame("DATA", data), frame("MD5", sum[:]),
			}, nil))
			deadline := time.After(2 * time.Second)
			for !status.Done {
				select {
				case fn := <-q:
					fn()
				case <-deadline:
					t.Fatal("transfer did not complete")
				}
			}
			if (status.Err == nil) != (name == "valid") {
				t.Fatal(status)
			}
		})
	}
	for name, want := range map[string]string{"existing": "original", "valid": "abc"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Fatalf("%s got %q %v", name, b, err)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatalf("unexpected files %v %v", files, err)
	}
}

func TestCancel(t *testing.T) {
	for _, offer := range []string{"**\x18B00000000000000\r\x8a\x11", "**\x18B0100000023be50\r\n", "::TRZSZ:TRANSFER:R:1.2.1:123:8\r\n"} {
		f, q := testFilter(t)
		var got, wire bytes.Buffer
		f.Print = func(b []byte) { got.Write(b) }
		f.Send = func(b []byte) bool { wire.Write(b); return true }
		f.Choose = func(ctx context.Context, r Request) (Selection, error) { <-ctx.Done(); return Selection{}, ctx.Err() }
		f.Notify = func(s Status) {
			if !s.Done || !errors.Is(s.Err, context.Canceled) {
				t.Error(s)
			}
		}
		f.Feed([]byte("echo "))
		for i := range len(offer) {
			f.Feed([]byte(offer[i : i+1]))
		}
		if !f.Active() {
			t.Fatalf("missed offer %q", offer)
		}
		f.Cancel()
		select {
		case fn := <-q:
			fn()
		case <-time.After(time.Second):
			t.Fatal("timeout")
		}
		f.Feed([]byte("prompt$ "))
		if f.Active() || got.String() != "echo prompt$ " || wire.Len() == 0 {
			t.Fatalf("%q %x", got.String(), wire.Bytes())
		}
	}
}

// Run with lrzsz and trzsz-go on PATH for end-to-end interoperability tests.
func TestCommandTransfers(t *testing.T) {
	for _, args := range [][]string{
		{"rz"}, {"sz"}, {"rz", "-e"}, {"sz", "-e"},
		{"trz"}, {"tsz"}, {"trz", "-d"}, {"tsz", "-d"},
		{"rx"}, {"rx", "-c"}, {"sx"}, {"rb"}, {"sb"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			name := args[0]
			exe, err := exec.LookPath(name)
			if err != nil {
				t.Skip(err)
			}
			upload := strings.Contains(name, "r")
			directory := len(args) > 1 && args[1] == "-d"
			src, dst := t.TempDir(), t.TempDir()
			base := ""
			if directory {
				base = "sample dir"
				if err := os.MkdirAll(filepath.Join(src, base, "nested"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			random := rand.New(rand.NewPCG(23, 71))
			data := make([]byte, 360123)
			for i := range data {
				data[i] = byte(random.Uint32())
			}
			files := map[string][]byte{filepath.Join(base, "中文 file.bin"): data, filepath.Join(base, "empty.txt"): nil}
			if name == "rx" || name == "sx" {
				files = map[string][]byte{"payload.bin": data[:128*32]}
			}
			if directory {
				files[filepath.Join(base, "nested", "test.txt")] = []byte("abc")
			}
			var paths []string
			for file, contents := range files {
				path := filepath.Join(src, file)
				if err := os.WriteFile(path, contents, 0600); err != nil {
					t.Fatal(err)
				}
				paths = append(paths, path)
			}
			if directory {
				paths = []string{filepath.Join(src, base)}
			}
			cmdArgs := args[1:]
			if name == "rx" {
				cmdArgs = append(cmdArgs, "payload.bin")
			}
			if !upload {
				cmdArgs = append(cmdArgs, paths...)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, cmdArgs...)
			cmd.Dir = dst
			in, _ := cmd.StdinPipe()
			out, _ := cmd.StdoutPipe()
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				in.Close()
				out.Close()
				cmd.Wait()
				if t.Failed() {
					t.Log(stderr.String()[:min(stderr.Len(), 350)])
				}
			}()
			f, queue := testFilter(t)
			f.Send = func(b []byte) bool { _, err := in.Write(b); return err == nil }
			f.Choose = func(_ context.Context, r Request) (Selection, error) {
				if r.Upload != upload || r.Directory != (upload && directory) {
					return Selection{}, errors.New("incorrect direction")
				}
				if upload {
					return Selection{Files: paths}, nil
				}
				return Selection{Directory: dst}, nil
			}
			var status Status
			var screen bytes.Buffer
			f.Print = func(b []byte) { screen.Write(b) }
			f.Notify = func(s Status) { status = s }
			chunks := make(chan []byte)
			go func() {
				defer close(chunks)
				buf := make([]byte, 3331)
				for {
					n, err := out.Read(buf)
					if n > 0 {
						select {
						case chunks <- bytes.Clone(buf[:n]):
						case <-ctx.Done():
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
			f.Command(strings.Join(append([]string{name}, cmdArgs...), " "))
			for !status.Done || chunks != nil {
				select {
				case b, ok := <-chunks:
					if !ok {
						chunks = nil
						continue
					}
					f.Feed(b)
				case fn := <-queue:
					fn()
				case <-ctx.Done():
					t.Fatalf("timeout %+v %q", status, screen.Bytes()[:min(screen.Len(), 95)])
				}
			}
			if status.Err != nil || status.Completed != len(files) || screen.Len() > 1024 {
				t.Fatalf("%+v terminal bytes %d", status, screen.Len())
			}
			for file, want := range files {
				got, err := os.ReadFile(filepath.Join(dst, file))
				if err != nil || !bytes.Equal(want, got) {
					t.Errorf("mismatch %s: %d %v", file, len(got), err)
				}
			}
		})
	}
}
