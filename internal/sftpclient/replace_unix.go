//go:build !windows

package sftpclient

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openLocalStage(name string, flags int) (*os.File, error) {
	f, err := os.OpenFile(name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(f.Fd()), &st); err == nil && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1) {
		err = &os.PathError{Op: "resume", Path: name, Err: fs.ErrInvalid}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func moveLocal(source, dest string, overwrite bool) error {
	commit := publishNew
	if overwrite {
		commit = os.Rename
	}
	if err := commit(source, dest); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(dest))
	if err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func publishLink(source, dest string) error {
	if err := os.Link(source, dest); err != nil {
		return err
	}
	err := os.Remove(source)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
