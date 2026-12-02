package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestLocalTitleTracksForegroundAndDirectory(t *testing.T) {
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	l, err := openLine(ctx, nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		l.close()
		// Bash may still be writing history in the temporary home on exit.
		select {
		case <-l.wait:
		case <-time.After(2 * time.Second):
			t.Error("local shell did not exit")
		}
	}()
	go io.Copy(io.Discard, l.file)
	dir := filepath.Join(os.Getenv("HOME"), "title fixture")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	wait := func(want func(string, []string) bool) {
		t.Helper()
		for ctx.Err() == nil {
			d, args := l.localState()
			if want(d, args) {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("local shell state did not change")
	}
	l.send([]byte("cd ~/\x27title fixture\x27 && sleep 1\n"))
	wait(func(d string, args []string) bool { return d == dir && slices.Equal(args, []string{"sleep", "1"}) })
	wait(func(d string, args []string) bool { return d == dir && len(args) == 0 })
	if displayDirectory(dir) != "~/title fixture" {
		t.Fatal(displayDirectory(dir))
	}
}
