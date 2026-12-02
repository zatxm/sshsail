package sftpclient

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
)

type linkOperations struct {
	stat   func(string) (fs.FileInfo, error)
	read   func(string) (string, error)
	create func(string, string) error
	unlink func(string) error
}

// If replacement is supported, prepare the new link alongside the old one.
// Otherwise restore the old target if the server rejects the replacement.
func (ops linkOperations) put(name, target string, policy ExistingPolicy, replace func(string, string) error, temp func(string) string) error {
	info, err := ops.stat(name)
	if IsPathNotFound(err) {
		return ops.create(target, name)
	}
	if err != nil {
		return err
	}
	if policy == ExistingFail || info.Mode()&fs.ModeSymlink == 0 {
		return &ConflictError{Path: name}
	}
	if policy == ExistingSkip {
		return nil
	}
	old, err := ops.read(name)
	if err != nil || old == target {
		return err
	}
	if replace != nil {
		stage := temp(name)
		if err := ops.create(target, stage); err != nil {
			return err
		}
		if err := replace(stage, name); err != nil {
			return errors.Join(err, ops.unlink(stage))
		}
		return nil
	}
	if err := ops.unlink(name); err != nil {
		return err
	}
	if err := ops.create(target, name); err != nil {
		return errors.Join(err, ops.create(old, name))
	}
	return nil
}

func putRemoteLink(r Remote, name, target string, policy ExistingPolicy) error {
	ops, ok := r.(interface {
		Lstat(string) (fs.FileInfo, error)
		ReadLink(string) (string, error)
		Symlink(string, string) error
		Remove(string) error
	})
	if !ok {
		return ErrUnsupported
	}
	var replace func(string, string) error
	if t, ok := r.(transferRemote); ok && supportsPosixRename(t) {
		replace = t.PosixRename
	}
	sink := linkOperations{ops.Lstat, ops.ReadLink, ops.Symlink, ops.Remove}
	return sink.put(name, target, policy, replace, func(name string) string {
		return path.Join(path.Dir(name), ".sshsail-link-"+rand.Text())
	})
}

func putLocalLink(name, target string, policy ExistingPolicy) error {
	sink := linkOperations{os.Lstat, os.Readlink, os.Symlink, os.Remove}
	// Windows cannot rename over an existing directory symlink.
	if runtime.GOOS == "windows" {
		return sink.put(name, target, policy, nil, nil)
	}
	return sink.put(name, target, policy, os.Rename, func(name string) string {
		return filepath.Join(filepath.Dir(name), ".sshsail-link-"+rand.Text())
	})
}
