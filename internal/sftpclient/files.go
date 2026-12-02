package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"

	"github.com/pkg/sftp"
)

var (
	ErrUnsupported = errors.New("sftp: operation not supported by this connection")
	ErrExists      = errors.New("sftp: file already exists")
)

func IsPathNotFound(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	var status *sftp.StatusError
	// SFTP versions after v3 distinguish a missing path component (10).
	return errors.As(err, &status) && (status.Code == 2 || status.Code == 10)
}

func ReadAll(r Remote, name string, limit int) ([]byte, bool, error) {
	if limit < 0 {
		return nil, false, fs.ErrInvalid
	}
	f, err := r.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)))
	if err != nil {
		return nil, false, err
	}
	if len(data) < limit {
		return data, false, nil
	}
	var probe [1]byte
	n, err := io.ReadFull(f, probe[:])
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return data, n != 0, err
}

// A number of v3 servers report "failure" rather than "already exists".
func creationError(r Remote, name string, err error) error {
	if err == nil {
		return nil
	}
	if existsAt(r, name) || errors.Is(err, fs.ErrExist) {
		return &ConflictError{Path: name}
	}
	return err
}

func existsAt(r Remote, name string) bool {
	if stat, ok := r.(remoteLinker); ok {
		_, err := stat.Lstat(name)
		return err == nil
	}
	_, err := r.ReadDir(name)
	return err == nil
}

func createDirectory(r Remote, name string) error {
	if name == "" {
		return fs.ErrInvalid
	}
	op, ok := r.(remoteDirectoryCreator)
	if !ok {
		return ErrUnsupported
	}
	return creationError(r, name, op.Mkdir(name))
}

func createDirectories(r Remote, name string) error {
	if name == "" {
		return fs.ErrInvalid
	}
	if op, ok := r.(interface{ MkdirAll(string) error }); ok {
		return op.MkdirAll(name)
	}
	// Walk upward to the first readable ancestor, then create only its missing suffix.
	dir := path.Clean(name)
	var missing []string
	for {
		_, err := r.ReadDir(dir)
		if err == nil {
			break
		}
		parent := path.Dir(dir)
		if !IsPathNotFound(err) || dir == parent {
			return err
		}
		missing = append(missing, dir)
		dir = parent
	}
	for i := len(missing) - 1; i >= 0; i-- {
		dir = missing[i]
		if err := createDirectory(r, dir); err != nil {
			if _, check := r.ReadDir(dir); check != nil {
				return err
			}
		}
	}
	return nil
}

func createFile(r Remote, name string) error {
	if name == "" {
		return fs.ErrInvalid
	}
	if op, ok := r.(interface{ CreateFile(string) error }); ok {
		return creationError(r, name, op.CreateFile(name))
	}
	// A basic Create may truncate. Only use it after checking the destination.
	op, ok := r.(remoteCreator)
	if !ok {
		return ErrUnsupported
	}
	var check error
	if stat, ok := r.(remoteLinker); ok {
		_, check = stat.Lstat(name)
	} else {
		var f io.ReadCloser
		f, check = r.Open(name)
		if check == nil {
			_ = f.Close()
		}
	}
	if check == nil {
		return &ConflictError{Path: name}
	}
	if !IsPathNotFound(check) {
		return check
	}
	f, err := op.Create(name)
	if err != nil {
		return creationError(r, name, err)
	}
	return f.Close()
}

func rename(r Remote, src, dst string) error {
	if src == "" || dst == "" {
		return fs.ErrInvalid
	}
	op, ok := r.(remoteRenamer)
	if !ok {
		return ErrUnsupported
	}
	return op.Rename(src, dst)
}

func removeFile(r Remote, name string, force bool) (bool, error) {
	if name == "" {
		return false, fs.ErrInvalid
	}
	op, ok := r.(remoteFileRemover)
	if !ok {
		return false, ErrUnsupported
	}
	err := op.Remove(name)
	if force && IsPathNotFound(err) {
		err = nil
	}
	return err == nil, err
}

func chmod(r Remote, name string, mode fs.FileMode) error {
	if name == "" {
		return fs.ErrInvalid
	}
	op, ok := r.(remoteChmod)
	if !ok {
		return ErrUnsupported
	}
	return op.Chmod(name, mode)
}

func (w *Worker) chown(r Remote, name, user, group string, gen uint64) error {
	if name == "" || user == "" || group == "" {
		return fs.ErrInvalid
	}
	op, ok := r.(remoteChown)
	if !ok {
		return ErrUnsupported
	}
	var names IDNames
	lookup := func(s string, isGroup bool) (uint32, error) {
		if number, err := strconv.ParseUint(s, 10, 32); err == nil {
			return uint32(number), nil
		}
		if names.Users == nil && names.Groups == nil {
			names = w.listingAccounts(r, gen)
		}
		entries, kind := names.Users, "user"
		if isGroup {
			entries, kind = names.Groups, "group"
		}
		for id, label := range entries {
			if label == s {
				return id, nil
			}
		}
		return 0, fmt.Errorf("sftp: the server has no %s named %q", kind, s)
	}
	uid, err := lookup(user, false)
	if err != nil {
		return err
	}
	gid, err := lookup(group, true)
	if err != nil {
		return err
	}
	if w.canceled(gen) {
		return ErrCanceled
	}
	return op.Chown(name, uid, gid)
}

func symlink(r Remote, name, target string) error {
	if name == "" || target == "" {
		return fs.ErrInvalid
	}
	op, ok := r.(interface{ Symlink(string, string) error })
	if !ok {
		return ErrUnsupported
	}
	return op.Symlink(target, name)
}
