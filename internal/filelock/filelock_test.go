package filelock

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestReadersAndWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.lock")
	hold := func(mode Mode) *Lease {
		t.Helper()
		l, err := Acquire(path, mode)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	read := hold(Read)
	otherRead := hold(Read)
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	if l, err := Acquire(path, TryWrite); !errors.Is(err, ErrBusy) {
		t.Fatalf("writer while another reader holds the file: %v, %v", l, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := WriteContext(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("contending writer got %v", err)
	}
	if err := otherRead.Close(); err != nil {
		t.Fatal(err)
	}
	writer := hold(TryWrite)
	if _, err := Acquire(path, TryWrite); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent writers: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := hold(Write).Close(); err != nil {
		t.Fatal(err)
	}
}
